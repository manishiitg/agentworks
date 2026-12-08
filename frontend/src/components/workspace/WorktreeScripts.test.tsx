// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import api from '../../services/api'
import { WORKTREE_SAMPLE_CONFIG, WorktreeScripts } from './WorktreeScripts'

vi.mock('../../services/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../services/api')>()
  return { ...actual, default: { post: vi.fn(), get: vi.fn() } }
})
const draft = vi.hoisted(() => vi.fn().mockResolvedValue({ tabId: 'chat' }))
vi.mock('../../utils/workspacePaneChat', () => ({ openWorkspacePaneChatWithDraft: draft, sendWorkspacePaneMessageToChat: vi.fn() }))
vi.mock('../../stores/useChatStore', () => ({ useChatStore: { getState: () => ({ activeTabId: 'chat' }) } }))
Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

it('asks to approve the exact commands before a button runs them, then runs with their hash', async () => {
  const calls: Record<string, unknown>[] = []
  let approved = false
  vi.mocked(api.post).mockImplementation(async (_path, body) => {
    const request = body as Record<string, unknown>
    calls.push(request)
    if (request.op === 'worktree_status') return { data: { read_from: 'main', commands: 'Actions:\n  checks: npm test', hash: 'h1', approval: approved ? 'approved 2026-11-29' : 'not approved', action_list: [{ name: 'checks', background: false }], jobs: [] } } as never
    if (request.op === 'worktree_run') {
      if (request.approve_hash === 'h1') { approved = true; return { data: { name: 'checks', state: 'done', output: 'ok' } } as never }
      return { data: { status: 'needs_approval' } } as never
    }
    throw Error('unexpected')
  })
  const host = document.createElement('div'), root = createRoot(host)
  document.body.appendChild(host)
  try {
    await act(async () => root.render(<WorktreeScripts workspacePath="Crew/example" repo=".worktrees/agent" />))
    expect(host.textContent).toContain('Not approved')
    const checks = [...host.querySelectorAll('button')].find(b => b.textContent === 'checks') as HTMLButtonElement
    await act(async () => checks.click())
    // Nothing was sent yet: the person sees the commands first.
    expect(calls.filter(c => c.op === 'worktree_run')).toHaveLength(0)
    expect(host.querySelector('[aria-label="Approve repo setup commands"]')?.textContent).toContain('checks: npm test')
    const approve = [...host.querySelectorAll('button')].find(b => b.textContent === 'Approve and run') as HTMLButtonElement
    await act(async () => approve.click())
    expect(calls.find(c => c.op === 'worktree_run')).toMatchObject({ name: 'checks', approve_hash: 'h1', repo: '.worktrees/agent' })
    expect(host.textContent).toContain('Approved on this computer')
  } finally {
    act(() => root.unmount())
    host.remove()
  }
})

it('hides itself when the repository lists no commands', async () => {
  vi.mocked(api.post).mockResolvedValue({ data: { file: 'none' } } as never)
  const host = document.createElement('div'), root = createRoot(host)
  await act(async () => root.render(<WorktreeScripts workspacePath="Crew/example" repo=".worktrees/agent" />))
  expect(host.querySelector('[data-testid="worktree-scripts"]')).toBeNull()
  act(() => root.unmount())
})

it('on a copy without commands, explains the feature and Add drafts the ask in the chat', async () => {
  window.localStorage.clear()
  vi.mocked(api.post).mockResolvedValue({ data: { file: 'none', repository: 'web-app' } } as never)
  const host = document.createElement('div'), root = createRoot(host)
  await act(async () => root.render(<WorktreeScripts workspacePath="Crew/example" repo=".worktrees/agent" />))
  expect(host.querySelector('[data-testid="worktree-hint"]')?.textContent).toContain('No setup commands for copies.')
  const add = [...host.querySelectorAll('button')].find(b => b.textContent === 'Add') as HTMLButtonElement
  await act(async () => add.click())
  expect(draft).toHaveBeenCalledWith({ tabId: 'chat', message: expect.stringContaining('web-app (.agentworks/worktree.json)') })
  expect(draft).toHaveBeenCalledWith({ tabId: 'chat', message: expect.stringContaining('crew-builder') })
  // × hides it for that repository, also after a reload.
  await act(async () => (host.querySelector('[aria-label="Don\'t show for web-app"]') as HTMLButtonElement).click())
  expect(host.querySelector('[data-testid="worktree-hint"]')).toBeNull()
  act(() => root.unmount())
  const again = createRoot(host)
  await act(async () => again.render(<WorktreeScripts workspacePath="Crew/example" repo=".worktrees/agent" />))
  expect(host.querySelector('[data-testid="worktree-hint"]')).toBeNull()
  act(() => again.unmount())
})

it('shows external localhost link only on local workspaces while keeping Preview chip everywhere', async () => {
  vi.mocked(api.post).mockResolvedValue({
    data: {
      read_from: 'main',
      commands: 'Actions:\n  dev: npm run dev',
      hash: 'h1',
      approval: 'approved 2026-11-29',
      action_list: [{ name: 'dev', background: true }],
      jobs: [{ id: 'j1', name: 'dev', state: 'running', port: 5174, ready: true, url: 'http://localhost:5174' }],
    },
  } as never)

  const win = window as Window & { __APP_RUNTIME_CONFIG__?: { deploymentMode?: string } }
  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  try {
    win.__APP_RUNTIME_CONFIG__ = { deploymentMode: 'local' }
    await act(async () => root.render(<WorktreeScripts workspacePath="Crew/example" repo=".worktrees/agent" />))
    expect(host.textContent).toContain('localhost:5174 · Preview')
    expect(host.querySelector('a[href="http://localhost:5174"]')).not.toBeNull()

    win.__APP_RUNTIME_CONFIG__ = { deploymentMode: 'server' }
    await act(async () => root.render(<WorktreeScripts workspacePath="Crew/example" repo=".worktrees/agent" />))
    expect(host.textContent).toContain('localhost:5174 · Preview')
    expect(host.querySelector('a[href="http://localhost:5174"]')).toBeNull()
  } finally {
    delete win.__APP_RUNTIME_CONFIG__
    act(() => root.unmount())
    host.remove()
  }
})

it('distinguishes API errors from missing config when showWhenEmpty is enabled', async () => {
  vi.mocked(api.post).mockRejectedValueOnce({ response: { data: { error: 'backend restart required' } } })
  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  try {
    await act(async () => root.render(<WorktreeScripts workspacePath="Crew/example" repo="web-app" showWhenEmpty />))
    expect(host.querySelector('[data-testid="worktree-scripts-error"]')?.textContent).toContain('backend restart required')
    expect(host.querySelector('[data-testid="worktree-setup-empty"]')).toBeNull()

    vi.mocked(api.post).mockResolvedValueOnce({ data: { file: 'none', is_main: true, repository: 'web-app' } } as never)
    const retry = [...host.querySelectorAll('[data-testid="worktree-scripts-error"] button')].find(b => b.textContent?.includes('Retry')) as HTMLButtonElement
    await act(async () => retry.click())
    const emptyCard = host.querySelector('[data-testid="worktree-setup-empty"]')
    expect(emptyCard).not.toBeNull()
    expect(emptyCard?.textContent).toContain('No .agentworks/worktree.json yet')
    const askBtn = [...host.querySelectorAll('[data-testid="worktree-setup-empty"] button')].find(b => b.textContent?.includes('Ask agent to set up')) as HTMLButtonElement
    await act(async () => askBtn.click())
    expect(draft).toHaveBeenCalledWith({ tabId: 'chat', message: expect.stringContaining('web-app (.agentworks/worktree.json)') })
    expect(draft).toHaveBeenCalledWith({ tabId: 'chat', message: expect.stringContaining('crew-builder') })
  } finally {
    act(() => root.unmount())
    host.remove()
  }
})

// Real bug: the sample listed actions as an array with a port field, which the
// server rejects ("not valid JSON"). The server reads a name -> command map.
it('shows a sample worktree.json in the format the server reads', () => {
  const sample = JSON.parse(WORKTREE_SAMPLE_CONFIG)
  expect(Array.isArray(sample.actions)).toBe(false)
  for (const action of Object.values(sample.actions)) {
    expect(typeof action === 'string' || typeof (action as { command?: unknown }).command === 'string').toBe(true)
  }
})
