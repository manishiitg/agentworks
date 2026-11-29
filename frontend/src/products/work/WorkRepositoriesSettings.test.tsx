// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import api from '../../services/api'
import { WorkRepositoriesSettings } from './WorkRepositoriesSettings'

vi.mock('../../services/api', () => ({ default: { post: vi.fn(), get: vi.fn() } }))
const draft = vi.hoisted(() => vi.fn().mockResolvedValue({ tabId: 'chat' }))
vi.mock('../../utils/workspacePaneChat', () => ({ openWorkspacePaneChatWithDraft: draft }))
vi.mock('../../stores/useChatStore', () => ({ useChatStore: { getState: () => ({ activeTabId: 'chat' }) } }))
Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

it('lists repositories with their approval, approves the shown hash, revokes, and adds with the agent', async () => {
  const calls: Record<string, unknown>[] = []
  const web = { root: 'web', name: 'web', has_file: true, commands: 'Actions:\n  checks: npm test', hash: 'h1', read_from: 'origin/main', approval: 'changed', approved_commands: 'Actions:\n  checks: npm run test', copies: 2 }
  vi.mocked(api.post).mockImplementation(async (_path, body) => {
    const request = body as Record<string, unknown>
    calls.push(request)
    if (request.op === 'worktree_repos') return { data: { repos: [web, { root: 'api', name: 'api', has_file: false, approval: 'none', copies: 0 }] } } as never
    if (request.op === 'worktree_approve') return { data: { ...web, approval: 'approved', approved_at: '2026-11-29T00:00:00Z' } } as never
    if (request.op === 'worktree_revoke') return { data: { ...web, approval: 'not_approved' } } as never
    throw Error('unexpected')
  })
  const host = document.createElement('div'), root = createRoot(host)
  const button = (label: string) => [...host.querySelectorAll('button')].find(b => b.textContent === label) as HTMLButtonElement
  try {
    await act(async () => root.render(<WorkRepositoriesSettings workspacePath="Crew/example" />))
    expect(host.textContent).toContain('Changed since you approved')
    expect(host.textContent).toContain('+ checks: npm test')
    expect(host.textContent).toContain('2 copies')
    await act(async () => button('Approve change').click())
    expect(calls.find(c => c.op === 'worktree_approve')).toMatchObject({ repo: 'web', approve_hash: 'h1' })
    expect(host.textContent).toContain('Approved')
    await act(async () => button('Revoke').click())
    expect(host.textContent).toContain('Not approved')
    await act(async () => button('Add with the agent').click())
    expect(draft).toHaveBeenCalledWith({ tabId: 'chat', message: expect.stringContaining('api (.agentworks/worktree.json)') })
  } finally {
    act(() => root.unmount())
  }
})
