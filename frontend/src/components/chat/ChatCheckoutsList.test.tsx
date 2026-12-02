// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'

vi.mock('../../services/api', () => ({ default: { get: async () => ({ data: {} }), post: async () => ({ data: {} }) } }))
import { ChatCheckoutsList } from './ChatCheckoutsList'
import type { ChatCheckouts } from '../../utils/chatChangedPaths'

// Owner, 2 Dec: a checkout opens right in the chat, not the side pane. The row
// expands to Git's files not committed, the chat's own tagged.
it('a checkout row expands its files not committed in the chat', () => {
  ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  const data: ChatCheckouts = { replies: 2, pending: false, outside: { count: 0, paths: [] }, checkouts: [{
    root: 'app/.worktrees/fix', name: 'fix', repository: 'app', worktree: true, branch: 'fix', not_committed: 3, unpushed: 0, sync: 'up to date',
    files: ['README.md'], files_count: 1, changed: [{ path: 'README.md', status: 'modified' }, { path: 'notes.md', status: 'untracked' }],
  }] }
  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  act(() => root.render(<ChatCheckoutsList data={data} workspacePath="Crew/example" sessionId="s1" tabId="t1" />))
  expect(host.querySelector('[data-testid="reply-chat-checkout-files"]')).toBeNull()
  const row = host.querySelector<HTMLButtonElement>('[data-testid="reply-chat-checkout"] button[aria-expanded]')!
  act(() => row.click())
  const files = host.querySelector('[data-testid="reply-chat-checkout-files"]')!
  expect(files.textContent).toContain('README.md')
  expect(files.textContent).toContain('this chat')
  expect(files.textContent).toContain('notes.md')
  expect(files.textContent).toContain('new')
  expect(files.textContent).toContain('+ 1 more file')
  act(() => row.click())
  expect(host.querySelector('[data-testid="reply-chat-checkout-files"]')).toBeNull()
  act(() => root.unmount())
}, 15_000)
