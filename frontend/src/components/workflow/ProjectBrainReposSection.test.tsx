// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { BrainRepoItem, BrainRepoSource, BrainSearchResponse } from '../../services/knowledgebaseApi'
import { ProjectKnowledgebasePanel } from './ProjectKnowledgebasePanel'
import { ProjectBrainReposSection } from './ProjectBrainReposSection'

const app = vi.hoisted(() => ({
  brainRepos: vi.fn(), searchBrainRepos: vi.fn(), syncBrainRepo: vi.fn(),
  cite: vi.fn(), send: vi.fn(), connect: vi.fn(),
}))
vi.mock('../../stores/useAuthStore', () => ({ useAuthStore: () => 'viewer' }))
vi.mock('../../stores/useWorkspaceConnectionStore', () => ({ useWorkspaceConnectionStore: () => 'server' }))
vi.mock('../../services/knowledgebaseApi', () => ({ knowledgebaseApi: app }))
vi.mock('../../utils/brainCitation', () => ({ useBrainCitation: app.cite, clearBrainCitation: vi.fn() }))
vi.mock('../../utils/agentPurposeDraft', () => ({ sendToOpenChat: app.send }))
vi.mock('../../utils/projectIntegrationNavigation', () => ({ openProjectIntegrations: app.connect }))
vi.mock('../../products/work/TeamBrainActions', () => ({
  TeamBrainActions: ({ repo, query }: { repo?: string; query?: string }) =>
    <div data-team={repo || 'home'} data-query={query}>Saved Team links</div>,
}))

const source = (repo: string, source: BrainRepoSource, pull = true): BrainRepoItem => ({
  repo, source, synced: true, local_path: '/mirror/' + repo, github_url: 'https://github.com/' + repo,
  head_sha: 'abc1234', fts_doc_count: 3, readme_summary: 'Summary of ' + repo,
  access: { repo, pull, push: false },
})
const catalog = (...repos: BrainRepoItem[]) => ({ repos, can_manage: true, github_connected: true })
const hit = (repo: string, title: string) => ({ repo, path: 'docs/release plan.md', title, snippet: 'Excerpt of ' + title })
let host: HTMLElement
let root: Root
const render = async () => {
  await act(async () => root.render(<ProjectBrainReposSection projectId="project" workspacePath="space" connection="remote" />))
}
const click = async (text: string) => {
  const button = [...host.querySelectorAll('button')].find(b => b.textContent?.includes(text))
  expect(button, text).toBeDefined()
  await act(async () => button!.click())
}
const search = async (query: string) => {
  const input = host.querySelector('input')!
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, query)
    input.dispatchEvent(new Event('input', { bubbles: true }))
  })
  await act(async () => { await vi.advanceTimersByTimeAsync(300) })
}

beforeEach(() => {
  vi.resetAllMocks()
  vi.useFakeTimers()
  host = document.createElement('div')
  document.body.appendChild(host)
  root = createRoot(host)
})
afterEach(async () => {
  await act(async () => root.unmount())
  host.remove()
  vi.useRealTimers()
})

describe('One Brain', () => {
  it('groups multiple sources, dedupes mixed scope and retains exact Team actions', async () => {
    app.brainRepos.mockResolvedValue(catalog(
      source('example/policy', 'organization'), source('EXAMPLE/Policy', 'team'),
      source('example/launch', 'project'), source('example/notes', 'personal'),
      source('example/checklist', 'team'), source('example/manual', 'project'),
    ))
    await render()
    const sections = [...host.querySelectorAll('section[aria-label="Brain"] section')]
    expect(sections.map(section => section.getAttribute('aria-label'))).toEqual(['Personal', 'Project', 'Team', 'Organization'])
    expect(sections[0].querySelector('h3')?.textContent).toContain('Only you')
    expect(host.textContent?.match(/example\/policy/gi)).toHaveLength(1)
    expect(host.querySelectorAll('[data-team]')).toHaveLength(1)
    await click('example/policy')
    expect(host.querySelector('[data-team]')?.getAttribute('data-team')).toBe('example/policy')
    expect(host.textContent).toContain('Team · Organization')
    expect(host.textContent).toContain('FTS5: 3 docs')
    await click('Brain')
    await click('example/notes')
    expect(host.textContent).toContain('Only you')
    expect(host.textContent).not.toContain('Ask in chat')
    expect(host.querySelector('[data-team]')).toBeNull()
    expect(app.send).not.toHaveBeenCalled()
  })

  it('uses the selected connection, ignores late results and never sends a snippet or query', async () => {
    app.brainRepos.mockResolvedValue(catalog(source('example/manual', 'project')))
    let finish!: (value: BrainSearchResponse) => void
    app.searchBrainRepos.mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
      .mockResolvedValueOnce({ hits: [hit('example/manual', 'Current')] })
    await render()
    await search('first')
    await search('second')
    expect(app.searchBrainRepos.mock.calls[0][2].aborted).toBe(true)
    expect(app.searchBrainRepos).toHaveBeenLastCalledWith('space', 'second', expect.anything(), 'remote')
    await act(async () => finish({ hits: [hit('example/manual', 'Obsolete')] }))
    expect(host.textContent).not.toContain('Obsolete')
    expect(host.querySelector('[data-query]')?.getAttribute('data-query')).toBe('second')
    await click('Current')
    expect(host.querySelector('a')?.href).toBe('https://github.com/example/manual/blob/abc1234/docs/release%20plan.md')
    await click('Ask in chat')
    expect(app.send).toHaveBeenCalledWith('project', expect.stringContaining('example/manual'))
    expect(app.send.mock.calls[0][1]).not.toMatch(/second|Excerpt|Current/)
    await click('Brain')
    expect(host.querySelector('input')?.value).toBe('second')
  })

  it('withholds revoked, skipped and unknown content, even after clearing a search', async () => {
    app.brainRepos.mockResolvedValue(catalog(source('example/revoked', 'personal'), source('example/blocked', 'team', false)))
    app.searchBrainRepos.mockResolvedValue({
      skipped_repos: [{ repo: 'EXAMPLE/revoked', reason: 'no_github_token' }],
      hits: [hit('example/revoked', 'Hidden'), hit('example/blocked', 'Hidden'), hit('unknown/repo', 'Hidden')],
    })
    await render()
    await search('release')
    expect(host.textContent).not.toContain('Hidden')
    await search('')
    expect(host.textContent).toContain('Request access')
    expect(host.textContent).not.toMatch(/Summary|mirror|FTS5/)
    await click('Connect GitHub')
    expect(app.connect).toHaveBeenCalledWith('github')
  })

  it('opens only admitted citations and rechecks on another click', async () => {
    app.brainRepos.mockResolvedValueOnce(catalog(source('example/guide', 'team')))
      .mockResolvedValueOnce(catalog(source('example/guide', 'team', false)))
      .mockResolvedValueOnce(catalog())
    const target = { repo: 'example/guide', path: 'runbook.md' }
    app.cite.mockReturnValue(target)
    await render()
    expect(host.querySelector('a')?.href).toContain('/blob/abc1234/runbook.md')
    app.cite.mockReturnValue({ ...target })
    await render()
    expect(host.textContent).not.toContain('runbook.md')
    expect(host.textContent).toContain('No GitHub access')
    app.cite.mockReturnValue({ repo: 'unknown/notes' })
    await render()
    expect(host.textContent).toContain('isn’t available')
    expect(host.textContent).not.toContain('unknown/notes')
    expect(app.send).not.toHaveBeenCalled()
  })

  it('drops the previous project and aborts stale loads across connections', async () => {
    let finish!: (value: ReturnType<typeof catalog>) => void
    app.brainRepos.mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
      .mockResolvedValueOnce(catalog(source('example/current', 'project')))
    const panel = (connection: string) => <ProjectKnowledgebasePanel workspacePath="same" projectId="same" connection={connection} />
    await act(async () => root.render(panel('before')))
    await act(async () => root.render(panel('after')))
    expect(app.brainRepos.mock.calls[0][1].aborted).toBe(true)
    await act(async () => finish(catalog(source('example/stale', 'personal'))))
    expect(host.textContent).toContain('example/current')
    expect(host.textContent).not.toContain('example/stale')
  })

  it('recovers from error with setup and links available without a Team repo', async () => {
    app.brainRepos.mockRejectedValueOnce(new Error('offline')).mockResolvedValue(catalog())
    await render()
    await click('Try again')
    expect(host.textContent).toContain('Saved Team links')
    await click('Set up with AI')
    expect(app.send).toHaveBeenCalledWith('project', expect.stringContaining('brain_repos'))
  })
})
