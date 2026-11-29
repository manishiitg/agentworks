// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import api from '../../services/api'
import { WorktreeScripts } from './WorktreeScripts'

vi.mock('../../services/api', () => ({ default: { post: vi.fn(), get: vi.fn() } }))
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
