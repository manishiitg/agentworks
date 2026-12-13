// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, expect, it, vi } from 'vitest'
import type { ReplyFileChangesRef } from '../../utils/replyFileChanges'

const apiMock = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn() }))
vi.mock('../../services/api', async (importOriginal) => ({
  ...(await importOriginal<object>()),
  default: apiMock,
}))
vi.mock('./PRWatcherControls', () => ({ PRWatcherControls: () => null }))
vi.mock('./ReviewPRButton', () => ({ ReviewPRButton: () => null }))
vi.mock('./ChatCheckoutsList', () => ({ ChatCheckoutsList: () => null, chatCheckoutsLabel: () => 'This chat' }))
vi.mock('./NewCheckoutsCard', () => ({ NewCheckoutsCard: () => null }))
vi.mock('../../utils/chatChangedPaths', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../utils/chatChangedPaths')>()
  return { ...actual, useChatCheckouts: () => null }
})
vi.mock('../workspace/chatFileReviewData', () => ({ useReviewRevision: () => [0] }))
vi.mock('../workspace/chatFileNavigation', () => ({ openChatFiles: vi.fn(), openReplyChanges: vi.fn(), pullRequestClick: vi.fn() }))
vi.mock('../../utils/workspacePaneChat', () => ({ sendWorkspacePaneMessageToChat: vi.fn(), openWorkspacePaneChatWithDraft: vi.fn() }))
vi.mock('../../utils/projectIntegrationNavigation', () => ({ openProjectIntegrations: vi.fn() }))
vi.mock('../../stores/useAuthStore', () => ({ useAuthStore: (select: (s: { user?: { id: string } }) => unknown) => select({ user: { id: 'u1' } }) }))
vi.mock('../../stores/useWorkspaceConnectionStore', () => ({
  getWorkspaceScopedStorageKey: (key: string) => key,
  getRawActiveWorkspaceId: () => 'local',
  getActiveWorkspaceProfile: () => ({ id: 'local', name: 'Local', type: 'local', apiBaseUrl: '' }),
  useWorkspaceConnectionStore: (select: (s: { activeWorkspaceId: string }) => unknown) => select({ activeWorkspaceId: 'local' }),
}))
vi.mock('../../stores/useChatStore', () => ({
  waitForChatStoreHydration: vi.fn(),
  useChatStore: Object.assign(
    (select: (s: { chatTabs: Record<string, { sessionId: string; tabId: string }> }) => unknown) => select({ chatTabs: { t1: { sessionId: 's1', tabId: 't1' } } }),
    { getState: () => ({ chatTabs: { t1: { sessionId: 's1', tabId: 't1' } } }) },
  ),
}))
vi.mock('../../hooks/useMobileViewport', () => ({ useMobileViewport: () => false }))

import { ReplyFileChanges } from './ReplyFileChanges'
import { resetUnsupportedSnapshotSessionsForTest } from '../../utils/chatChangedPaths'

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
  vi.useRealTimers()
  vi.clearAllMocks()
  resetUnsupportedSnapshotSessionsForTest()
})

const flush = async () => {
  for (let i = 0; i < 6; i++) {
    await act(async () => { await Promise.resolve() })
  }
}

it('settles a pending zero-file card and triggers GitHub PR lookup once settled groups arrive (#5821)', async () => {
  vi.useFakeTimers()
  const settledGroup = {
    checkout_id: 'repo-1',
    kind: 'repo' as const,
    root: 'app',
    name: 'app',
    branch: 'feat/fix',
    github_repo: 'example/app',
    new_checkout: false,
    files: [{ path: 'app/main.go', status: 'M', added: 4, removed: 1 }],
    total_files: 1,
    more_count: 0,
  }
  apiMock.get
    .mockResolvedValueOnce({
      data: {
        groups: [],
        actions: [],
        can_edit: true,
        summary: { files: 0, added: 0, removed: 0 },
        attribution: { others: ['app/main.go'], others_count: 1, pending: true },
      },
    })
    .mockResolvedValueOnce({
      data: {
        groups: [settledGroup],
        actions: [],
        can_edit: true,
        summary: { files: 1, added: 4, removed: 1 },
        attribution: { others: [], others_count: 0, pending: false },
      },
    })
    .mockResolvedValueOnce({
      data: {
        groups: [{ ...settledGroup, pr: { number: 42, url: 'https://github.com/example/app/pull/42', state: 'open' } }],
        actions: [],
        can_edit: true,
        summary: { files: 1, added: 4, removed: 1 },
        attribution: { others: [], others_count: 0, pending: false },
      },
    })

  const reference: ReplyFileChangesRef = {
    snapshotId: 'snap-1',
    workspacePath: 'Crew/example',
    sessionId: 's1',
    summary: { files: 0, added: 0, removed: 0, groups: [] },
  }

  host = document.createElement('div')
  document.body.appendChild(host)
  root = createRoot(host)
  await act(async () => { root!.render(<ReplyFileChanges reference={reference} />) })
  await flush()

  // While pending with 0 files, no card is rendered yet.
  expect(host.querySelector('[data-testid="reply-file-changes"]')).toBeNull()
  expect(apiMock.get).toHaveBeenCalledTimes(1)
  expect(apiMock.get.mock.calls[0][1]?.params).toMatchObject({ op: 'reply_card', snapshot_id: 'snap-1' })
  expect(apiMock.get.mock.calls[0][1]?.params?.pull_requests).toBeUndefined()

  // Advance 15s to settle; once settled with a GitHub repo group, card renders and fetches PR status.
  await act(async () => { vi.advanceTimersByTime(15_000) })
  await flush()

  const card = host.querySelector('[data-testid="reply-file-changes"]')
  expect(card).not.toBeNull()
  expect(card?.getAttribute('data-files')).toBe('1')
  expect(card?.textContent).toContain('1 file')
  expect(apiMock.get).toHaveBeenCalledTimes(3)
  expect(apiMock.get.mock.calls[2][1]?.params).toMatchObject({ op: 'reply_card', pull_requests: true, snapshot_id: 'snap-1' })
})

it('stops polling and suppresses sibling requests when backend signals snapshots_supported=false or 403', async () => {
  vi.useFakeTimers()
  apiMock.get.mockResolvedValueOnce({
    data: { snapshots_supported: false, reason: 'paired_mac_session', can_edit: false, groups: [], actions: [] },
  })

  const githubGroup = {
    checkout_id: 'repo-1',
    kind: 'repo' as const,
    root: 'app',
    name: 'app',
    branch: 'feat/fix',
    github_repo: 'example/app',
    new_checkout: false,
    total_files: 1,
    files: [{ path: 'app/a.ts', status: 'M' as const, added: 1, removed: 0 }],
    more_count: 0,
  }
  const ref1: ReplyFileChangesRef = {
    snapshotId: 'snap-a',
    workspacePath: 'Crew/team-proj',
    sessionId: 'sess-backend-unsupported',
    summary: { files: 1, added: 1, removed: 0, groups: [githubGroup] },
  }
  const ref2: ReplyFileChangesRef = { ...ref1, snapshotId: 'snap-b' }

  host = document.createElement('div')
  document.body.appendChild(host)
  root = createRoot(host)
  await act(async () => { root!.render(<ReplyFileChanges reference={ref1} />) })
  await flush()

  expect(apiMock.get).toHaveBeenCalledTimes(1)

  // Advancing 3 minutes + firing window focus must not trigger further PR polling.
  await act(async () => {
    vi.advanceTimersByTime(180_000)
    window.dispatchEvent(new Event('focus'))
  })
  await flush()
  expect(apiMock.get).toHaveBeenCalledTimes(1)

  // A sibling card in the same (workspacePath, sessionId) makes zero additional requests.
  await act(async () => { root!.render(<ReplyFileChanges reference={ref2} />) })
  await flush()
  expect(apiMock.get).toHaveBeenCalledTimes(1)

  // Same stop behavior when the backend returns HTTP 403.
  apiMock.get.mockRejectedValueOnce({ response: { status: 403 } })
  const ref403: ReplyFileChangesRef = {
    snapshotId: 'snap-403',
    workspacePath: 'Crew/private-proj',
    sessionId: 'sess-forbidden',
    summary: { files: 1, added: 1, removed: 0, groups: [githubGroup] },
  }
  await act(async () => { root!.render(<ReplyFileChanges reference={ref403} />) })
  await flush()
  expect(apiMock.get).toHaveBeenCalledTimes(2)

  await act(async () => {
    vi.advanceTimersByTime(180_000)
    window.dispatchEvent(new Event('focus'))
  })
  await flush()
  expect(apiMock.get).toHaveBeenCalledTimes(2)
})

it('gates simultaneous sibling cards on a 403 session into a single request across workspacePaths (#7364)', async () => {
  apiMock.get.mockRejectedValue({ response: { status: 403 } })
  const githubGroup = {
    checkout_id: 'repo-1',
    kind: 'repo' as const,
    root: 'app',
    name: 'app',
    branch: 'feat/fix',
    github_repo: 'example/app',
    new_checkout: false,
    total_files: 1,
    files: [{ path: 'app/a.ts', status: 'M' as const, added: 1, removed: 0 }],
    more_count: 0,
  }
  const refA: ReplyFileChangesRef = {
    snapshotId: 'snap-1',
    workspacePath: 'Crew/server-slug',
    sessionId: 'paired-mac-burst',
    summary: { files: 1, added: 1, removed: 0, groups: [githubGroup] },
  }
  const refB: ReplyFileChangesRef = { ...refA, snapshotId: 'snap-2', workspacePath: 'Crew/mac-slug' }
  const refC: ReplyFileChangesRef = { ...refA, snapshotId: 'snap-3', workspacePath: 'Crew/mac-slug' }

  host = document.createElement('div')
  document.body.appendChild(host)
  root = createRoot(host)
  await act(async () => {
    root!.render(<>
      <ReplyFileChanges reference={refA} />
      <ReplyFileChanges reference={refB} />
      <ReplyFileChanges reference={refC} />
    </>)
  })
  await flush()

  expect(apiMock.get).toHaveBeenCalledTimes(1)
})
