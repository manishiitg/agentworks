// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'

const git = vi.hoisted(() => ({ status: vi.fn(), branchCompare: vi.fn(), act: vi.fn() }))
vi.mock('../../services/api', () => ({ default: { get: async () => ({ data: {} }), post: async () => ({ data: {} }) } }))
vi.mock('../../services/workspaceGit', async importOriginal => {
  const actual = await importOriginal<typeof import('../../services/workspaceGit')>()
  return { ...actual, workspaceGitApi: { ...actual.workspaceGitApi, status: git.status, branchCompare: git.branchCompare, act: git.act } }
})
vi.mock('../workspace/ChangesCommit', () => ({ ChangesCommit: () => null }))
import { NewCheckoutsCard, newCheckoutsTitle } from './NewCheckoutsCard'
import { newCheckoutsOf } from '../../utils/replyFileChanges'
import { fileChangesAfter } from '../../utils/editResend'
import type { PollingEvent } from '../../services/api-types'

const flush = async () => { for (let i = 0; i < 5; i++) await act(async () => { await Promise.resolve() }) }
const made = { root: 'review-loop-check/.worktrees/maker-label-test', name: 'maker-label-test', repository: 'review-loop-check', branch: 'maker-label-test', worktree: true, base: 'main' }

// #5428: a reply that made a worktree and changed no file still gets a card
// naming it; the row opens it right here, and there is nothing to revert.
it('names the new worktree and opens it in the chat', async () => {
  ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  git.status.mockResolvedValue([{ root: made.root, branch: made.branch, ahead: 0, behind: 0, files: [] }])
  const host = document.createElement('div')
  document.body.appendChild(host)
  const view = createRoot(host)
  act(() => view.render(<NewCheckoutsCard checkouts={[made]} workspacePath="Crew/example" sessionId="s1" tabId="t1" interactive chatLink={<span>This chat</span>} />))
  const card = host.querySelector('[data-testid="reply-new-checkouts"]')!
  expect(card.textContent).toContain('New worktree')
  expect(card.textContent).toContain('in review-loop-check')
  expect(card.textContent).toContain('maker-label-test')
  expect(card.textContent).toContain('from main')
  expect(card.textContent).toContain('no changes yet')
  expect(card.textContent).toContain('This chat')
  expect(card.textContent).not.toContain('Revert')
  act(() => card.querySelector<HTMLButtonElement>('button[aria-expanded]')!.click())
  await flush()
  expect(host.querySelector('[data-testid="reply-chat-checkout-files"]')!.textContent).toContain('Nothing changed here yet.')

  // Removed since: Git no longer lists it.
  git.status.mockResolvedValue([])
  act(() => view.render(<></>))
  act(() => view.render(<NewCheckoutsCard checkouts={[made]} workspacePath="Crew/example" sessionId="s1" tabId="t1" interactive />))
  act(() => host.querySelector<HTMLButtonElement>('[data-testid="reply-new-checkouts"] button[aria-expanded]')!.click())
  await flush()
  expect(host.querySelector('[data-testid="reply-chat-checkout-gone"]')!.textContent).toContain('no longer here')

  // A shared viewer sees the names only: no opener, no menu.
  act(() => view.render(<NewCheckoutsCard checkouts={[made]} workspacePath="Crew/example" sessionId="s1" tabId="" interactive={false} />))
  expect(host.querySelector('[data-testid="reply-new-checkouts"] button')).toBeNull()
  expect(host.textContent).toContain('maker-label-test')
  act(() => view.unmount())
  host.remove()
})

it('titles and parses new checkouts; a card with none to revert is skipped', () => {
  const clone = { root: 'site', name: 'site' }
  expect(newCheckoutsTitle([made])).toBe('New worktree')
  expect(newCheckoutsTitle([clone])).toBe('New repository')
  expect(newCheckoutsTitle([made, { ...made, root: 'x/.worktrees/b', name: 'b' }])).toBe('2 new worktrees')
  expect(newCheckoutsTitle([made, clone])).toBe('2 new checkouts')
  expect(newCheckoutsOf([made, { root: '' }, null, 'x'])).toEqual([made])
  expect(newCheckoutsOf([])).toBeUndefined()
  const event = (id: string, files: number) => ({ id, type: 'reply_file_changes', session_id: 's1', data: { data: {
    snapshot_id: id, workspace_path: 'Crew/example', start_sequence: 10, end_sequence: 20, summary: { files, added: 0, removed: 0, groups: [] },
  } } }) as unknown as PollingEvent
  expect(fileChangesAfter([event('made', 0), event('edited', 2)], 5).map(ref => ref.snapshotId)).toEqual(['edited'])
})
