// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'

const git = vi.hoisted(() => ({
  status: vi.fn(),
  branchCompare: vi.fn(),
  act: vi.fn(),
}))
vi.mock('../../services/api', () => ({ default: { get: async () => ({ data: {} }), post: async () => ({ data: {} }) } }))
vi.mock('../../services/workspaceGit', async importOriginal => {
  const actual = await importOriginal<typeof import('../../services/workspaceGit')>()
  return { ...actual, workspaceGitApi: { ...actual.workspaceGitApi, status: git.status, branchCompare: git.branchCompare, act: git.act } }
})
// The commit control has its own tests; here only what the widget hands it.
vi.mock('../workspace/ChangesCommit', () => ({
  ChangesCommit: ({ repo, chatPaths }: { repo: { root: string } | null; chatPaths?: Set<string> }) => repo ? <span data-testid="commit">Commit {repo.root} [{[...(chatPaths ?? [])].join(',')}]</span> : null,
}))
import { ChatCheckoutsList } from './ChatCheckoutsList'
import type { ChatCheckouts } from '../../utils/chatChangedPaths'

const flush = async () => { for (let i = 0; i < 5; i++) await act(async () => { await Promise.resolve() }) }

// Owner, 2 Dec: the chat widget is primary. A checkout opens right in the chat
// with its files not committed (the chat's own tagged), Commit for this chat's
// files, a Branch view of what its pull request shows, and Discard per file.
// There is no "Open in Changes" in the widget.
it('a checkout row opens a working view in the chat', async () => {
  ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  const root = 'app/.worktrees/fix'
  git.status.mockResolvedValue([{ root, branch: 'fix', ahead: 1, behind: 0, files: [
    { path: 'README.md', status: 'modified', index_status: '', worktree_status: 'modified' },
    { path: 'notes.md', status: 'untracked', index_status: '', worktree_status: 'untracked' },
  ] }])
  git.branchCompare.mockResolvedValue({ branch: 'fix', base: 'main', base_sha: 'b', head_sha: 'h', unpushed: 0, truncated: false, note: '',
    files: [{ path: 'prices.py', status: 'modified', added: 4, removed: 1 }], pr: { number: 12, url: 'https://github.com/example/app/pull/12', base: 'main' } })
  git.act.mockResolvedValue({})
  const data: ChatCheckouts = { replies: 2, pending: false, outside: { count: 0, paths: [] }, others: [], checkouts: [{
    root, name: 'fix', repository: 'app', worktree: true, branch: 'fix', not_committed: 2, unpushed: 0, sync: 'up to date',
    files: ['README.md'], files_count: 1, changed: [{ path: 'README.md', status: 'modified' }],
  }] }
  const host = document.createElement('div')
  document.body.appendChild(host)
  const view = createRoot(host)
  act(() => view.render(<ChatCheckoutsList data={data} workspacePath="Crew/example" sessionId="s1" tabId="t1" />))
  expect(host.textContent).not.toContain('Open in Changes')
  const row = host.querySelector<HTMLButtonElement>('[data-testid="reply-chat-checkout"] button[aria-expanded]')!
  act(() => row.click())
  await flush()
  const panel = () => host.querySelector('[data-testid="reply-chat-checkout-files"]')!
  expect(panel().textContent).toContain('README.md')
  expect(panel().textContent).toContain('this chat')
  expect(panel().textContent).toContain('notes.md')
  expect(panel().textContent).toContain('new')
  expect(host.querySelector('[data-testid="commit"]')!.textContent).toBe(`Commit ${root} [README.md]`)
  expect(host.textContent).not.toContain('Open in Changes')

  // Discard one file, after a confirm.
  act(() => host.querySelector<HTMLButtonElement>('[aria-label="Discard changes to notes.md"]')!.click())
  expect(panel().textContent).toContain('Delete this new file?')
  const confirm = [...panel().querySelectorAll('button')].find(button => button.textContent === 'Discard')!
  act(() => confirm.click())
  await flush()
  expect(git.act).toHaveBeenCalledWith('Crew/example', root, { op: 'discard', files: ['notes.md'] })
  expect(git.status).toHaveBeenCalledTimes(2)

  // Branch: what the pull request shows.
  act(() => [...panel().querySelectorAll('button')].find(button => button.textContent === 'Branch')!.click())
  await flush()
  expect(git.branchCompare).toHaveBeenCalledWith('Crew/example', root)
  expect(panel().textContent).toContain('prices.py')
  expect(panel().textContent).toContain('+4')
  expect(panel().textContent).toContain('vs main')
  expect(panel().querySelector('a')!.getAttribute('href')).toBe('https://github.com/example/app/pull/12')
  expect(panel().querySelector('[aria-label^="Discard"]')).toBeNull()

  act(() => row.click())
  expect(host.querySelector('[data-testid="reply-chat-checkout-files"]')).toBeNull()
  act(() => view.unmount())
}, 15_000)
