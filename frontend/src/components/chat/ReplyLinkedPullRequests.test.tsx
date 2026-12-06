// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, expect, it, vi } from 'vitest'
import type { ReplyFileGroup, ReplyLinkedPullRequest } from '../../utils/replyFileChanges'

const apiMock = vi.hoisted(() => ({ get: vi.fn() }))
vi.mock('../../services/api', () => ({ default: apiMock }))
vi.mock('./PRWatcherControls', () => ({ PRWatcherControls: () => null }))
vi.mock('./ReviewPRButton', () => ({ ReviewPRButton: () => null }))
vi.mock('../ui/DiffRenderer', () => ({
  default: ({ content }: { content: string }) => <pre data-testid="mock-diff">{content}</pre>,
}))
vi.mock('../../stores/useChatStore', () => ({
  useChatStore: Object.assign(
    (select: (s: { chatTabs: Record<string, { sessionId: string; tabId: string }> }) => unknown) =>
      select({ chatTabs: { t1: { sessionId: 's1', tabId: 't1' } } }),
    { getState: () => ({ chatTabs: { t1: { sessionId: 's1', tabId: 't1' } } }) },
  ),
}))

import { ReplyLinkedPullRequests } from './ReplyLinkedPullRequests'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

let host: HTMLDivElement | null = null
let root: Root | null = null

afterEach(() => {
  if (root) {
    act(() => root!.unmount())
    root = null
  }
  host?.remove()
  host = null
  vi.clearAllMocks()
})

const flush = async () => {
  for (let i = 0; i < 6; i++) {
    await act(async () => {
      await Promise.resolve()
    })
  }
}

it('renders a compact PR changes card without fetching until expanded, then shows files and inline diff', async () => {
  apiMock.get.mockResolvedValueOnce({
    data: {
      repository: 'example/app',
      number: 42,
      url: 'https://github.com/example/app/pull/42',
      title: 'Fix PR changes card',
      head: 'feat/pr-card',
      base: 'main',
      additions: 12,
      deletions: 3,
      file_count: 2,
      status: { state: 'merged' },
      can_ask: true,
      files: [
        {
          path: 'src/app.tsx',
          status: 'modified',
          additions: 10,
          deletions: 3,
          patch: '@@ -1 +1 @@\n-old\n+new',
        },
        {
          path: 'src/new.ts',
          status: 'added',
          additions: 2,
          deletions: 0,
          patch: '@@ -0,0 +1,2 @@\n+export const a = 1',
        },
      ],
    },
  })

  const pr: ReplyLinkedPullRequest = {
    repository: 'example/app',
    number: 42,
    url: 'https://github.com/example/app/pull/42',
    branch: 'feat/pr-card',
    state: 'merged',
    workspace_path: 'Crew/example',
    files: 2,
    additions: 12,
    deletions: 3,
  }

  host = document.createElement('div')
  document.body.appendChild(host)
  root = createRoot(host)
  await act(async () => {
    root!.render(<ReplyLinkedPullRequests pullRequests={[pr]} sessionId="s1" />)
  })
  await flush()

  // Renders compact card with saved counts and zero eager GitHub requests.
  const card = host.querySelector('[data-testid="reply-pr-changes"]')
  expect(card).not.toBeNull()
  expect(card?.textContent).toContain('2 files')
  expect(card?.textContent).toContain('+12')
  expect(card?.textContent).toContain('−3')
  expect(card?.textContent).toContain('PR #42 merged · example/app')
  expect(apiMock.get).not.toHaveBeenCalled()

  // Expanding fetches op=pull_request on demand and lists changed files.
  const toggle = card?.querySelector('button[aria-expanded="false"]') as HTMLButtonElement
  await act(async () => {
    toggle.click()
  })
  await flush()

  expect(apiMock.get).toHaveBeenCalledTimes(1)
  expect(apiMock.get.mock.calls[0][1]?.params).toEqual({
    workspace_path: 'Crew/example',
    session_id: 's1',
    op: 'pull_request',
    repository: 'example/app',
    number: 42,
  })
  expect(host.textContent).toContain('src/app.tsx')
  expect(host.textContent).toContain('src/new.ts')

  // Clicking a file expands its inline diff.
  const fileBtn = Array.from(host.querySelectorAll('button')).find(btn => btn.textContent?.includes('src/app.tsx'))
  expect(fileBtn).toBeTruthy()
  await act(async () => {
    fileBtn!.click()
  })
  await flush()

  expect(host.querySelector('[data-testid="mock-diff"]')?.textContent).toContain('+new')
})

it('shows the PR card when the local snapshot group has zero files, and hides it when already covered', async () => {
  const pr: ReplyLinkedPullRequest = {
    repository: 'example/app',
    number: 7,
    url: 'https://github.com/example/app/pull/7',
    branch: 'fix/x',
    state: 'open',
    workspace_path: 'Crew/example',
  }
  const emptyGroup: ReplyFileGroup = {
    kind: 'repo',
    root: 'app',
    name: 'app',
    branch: 'fix/x',
    github_repo: 'example/app',
    new_checkout: false,
    files: [],
    total_files: 0,
    more_count: 0,
  }
  const nonEmptyGroup: ReplyFileGroup = {
    ...emptyGroup,
    files: [{ path: 'app/a.go', status: 'M', added: 1, removed: 0 }],
    total_files: 1,
  }

  host = document.createElement('div')
  document.body.appendChild(host)
  root = createRoot(host)

  // Zero-file group does not cover the PR: card renders with "Changes" label for legacy PR events without saved counts.
  await act(async () => {
    root!.render(<ReplyLinkedPullRequests pullRequests={[pr]} sessionId="s1" cardGroups={[emptyGroup]} />)
  })
  expect(host.querySelector('[data-testid="reply-pr-changes"]')?.textContent).toContain('Changes')

  // Non-empty group for the same repo+branch covers the PR: no duplicate card.
  await act(async () => {
    root!.render(<ReplyLinkedPullRequests pullRequests={[pr]} sessionId="s1" cardGroups={[nonEmptyGroup]} />)
  })
  expect(host.querySelector('[data-testid="reply-pr-changes"]')).toBeNull()
})
