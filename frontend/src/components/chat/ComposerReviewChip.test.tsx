// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { ComposerReviewChip, reviewChipState, reviewShipRepo } from './ComposerReviewChip'
import { useDiffReviewBatchStore, type ReviewThread } from '../../stores/useDiffReviewBatchStore'
import type { GitRepo } from '../../services/workspaceGit'
import { diffReviewBatchKey } from '../../utils/diffReviewBatch'

const sendMock = vi.fn()
const draftMock = vi.fn()
const openFilesMock = vi.fn()

const { postMock, gitState } = vi.hoisted(() => ({
  postMock: vi.fn(),
  gitState: { workspacePath: null as string | null, repos: [] as unknown[], refresh: vi.fn(async () => {}) },
}))
vi.mock('../../services/api', () => ({ default: { get: vi.fn(), post: postMock } }))
vi.mock('../../stores/useWorkspaceGitStore', () => ({
  useWorkspaceGitStore: Object.assign((selector: (s: typeof gitState) => unknown) => selector(gitState), { getState: () => gitState }),
}))
vi.mock('../workspace/ChangesCommit', () => ({ ChangesCommit: ({ repo }: { repo: { root: string } }) => <button type="button">Commit {repo.root}</button> }))
vi.mock('../workspace/chatFileNavigation', () => ({ openChatFiles: (...args: unknown[]) => openFilesMock(...args) }))
vi.mock('../../utils/workspacePaneChat', () => ({
  sendWorkspacePaneMessageToChat: (...args: unknown[]) => sendMock(...args),
  openWorkspacePaneChatWithDraft: (...args: unknown[]) => draftMock(...args),
}))
vi.mock('../../stores/useChatStore', () => ({
  useChatStore: Object.assign(
    (selector: (s: { chatTabs: Record<string, { sessionId: string; isStreaming: boolean }> }) => unknown) =>
      selector({ chatTabs: { 'tab-1': { sessionId: 'sess-1', isStreaming: false } } }),
    { getState: () => ({ chatTabs: { 'tab-1': { sessionId: 'sess-1', isStreaming: false } }, addToast: vi.fn() }) },
  ),
}))

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

const key = diffReviewBatchKey('tab-1', 'sess-1')
const addComment = (filePath: string, body: string) => useDiffReviewBatchStore.getState().addComment(key, {
  filePath, scopeLabel: 'changes in this chat', side: 'after', startLine: 3, endLine: 3, body,
})

function mount(canSend = true) {
  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  act(() => root.render(<ComposerReviewChip tabId="tab-1" sessionId="sess-1" canSend={canSend} />))
  return { host, root }
}
const button = (host: HTMLElement, label: string) => [...host.querySelectorAll('button')].find(item => item.textContent?.includes(label))

describe('ComposerReviewChip', () => {
  afterEach(() => {
    useDiffReviewBatchStore.getState().clearBatch(key)
    useDiffReviewBatchStore.setState({ sessions: {}, saved: {} })
    gitState.workspacePath = null; gitState.repos = []; postMock.mockReset()
    sendMock.mockReset(); draftMock.mockReset(); openFilesMock.mockReset()
    document.body.innerHTML = ''
  })

  it('shows nothing when no review comments are waiting', () => {
    const { host } = mount()
    expect(host.textContent).toBe('')
  })

  it('counts pending comments and files, and Show opens the chat changes', () => {
    addComment('src/a.ts', 'one'); addComment('src/a.ts', 'two'); addComment('src/b.ts', 'three')
    const { host } = mount()
    expect(host.textContent).toContain('3 review comments not sent')
    expect(host.textContent).toContain('on 2 files')
    act(() => button(host, 'Show')!.click())
    expect(openFilesMock).toHaveBeenCalledWith('sess-1')
  })

  it('Send review sends one message and clears the pending list', async () => {
    sendMock.mockResolvedValue({ queuedBehindRunningTurn: false })
    addComment('src/a.ts', 'Use the shared error type')
    const { host } = mount()
    await act(async () => { button(host, 'Send review')!.click() })
    expect(sendMock).toHaveBeenCalledTimes(1)
    expect(sendMock.mock.calls[0][0].message).toContain('Use the shared error type')
    expect(useDiffReviewBatchStore.getState().batches[key]).toBeUndefined()
  })

  it('without send rights only offers Show', () => {
    addComment('src/a.ts', 'one')
    const { host } = mount(false)
    expect(button(host, 'Send review')).toBeUndefined()
    expect(button(host, 'Add to message')).toBeUndefined()
    expect(button(host, 'Show')).toBeDefined()
  })

  it('after sending, counts open and addressed comments and resolves the addressed ones', async () => {
    useDiffReviewBatchStore.setState({ sessions: { 'sess-1': { workspacePath: 'Crew/p', canReview: true, threads: [thread('a', 'addressed'), thread('b', 'replied'), thread('c', 'sent')] } } })
    postMock.mockResolvedValue({ data: { threads: [thread('a', 'resolved'), thread('b', 'replied'), thread('c', 'sent')], can_review: true } })
    const { host } = mount()
    expect(host.textContent).toContain('Review · 3 open')
    expect(host.textContent).toContain('1 addressed')
    expect(host.textContent).toContain('1 asked you')
    await act(async () => { button(host, 'Resolve addressed')!.click() })
    expect(postMock.mock.calls[0][1]).toEqual({ action: 'resolve', ids: ['a'] })
    expect(host.textContent).toContain('Review · 2 open')
    expect(button(host, 'Resolve addressed')).toBeUndefined()
  })

  it('offers Commit once every comment is resolved and the repository has uncommitted files', () => {
    const now = new Date().toISOString()
    useDiffReviewBatchStore.setState({ sessions: { 'sess-1': { workspacePath: 'Crew/p', canReview: true, threads: [{ ...thread('a', 'resolved'), repo_root: 'app', updated_at: now }] } } })
    gitState.workspacePath = 'Crew/p'
    gitState.repos = [repo('app', 2, 'feature'), repo('other', 5, 'main')]
    const { host } = mount()
    expect(host.textContent).toContain('All 1 comment done')
    expect(host.textContent).toContain('2 files not committed on feature')
    expect(button(host, 'Commit app')).toBeDefined()
    act(() => button(host, 'Not now')!.click())
    expect(host.textContent).toBe('')
  })
})

function thread(id: string, state: ReviewThread['state']): ReviewThread {
  return { id, file: 'src/a.ts', side: 'after', start_line: 1, end_line: 1, body: id, state, created_at: '2026-12-02T00:00:00Z', updated_at: '2026-12-02T00:00:00Z' }
}
function repo(root: string, files: number, branch: string): GitRepo {
  return { root, branch, ahead: 0, behind: 0, files: Array.from({ length: files }, (_, i) => ({ path: `f${i}`, status: 'modified' })) } as unknown as GitRepo
}

describe('review chip rules', () => {
  it('drafts first, then open, then done for a recent finished review only', () => {
    const now = Date.parse('2026-12-02T06:00:00Z')
    expect(reviewChipState(1, [thread('a', 'sent')], now)).toBe('drafts')
    expect(reviewChipState(0, [thread('a', 'resolved'), thread('b', 'addressed')], now)).toBe('open')
    expect(reviewChipState(0, [thread('a', 'resolved')], now)).toBe('done')
    expect(reviewChipState(0, [thread('a', 'resolved')], now + 24 * 3600 * 1000)).toBe('none')
    expect(reviewChipState(0, [], now)).toBe('none')
  })

  it('ships the repository the comments name, else the only changed one', () => {
    const repos = [repo('app', 1, 'x'), repo('lib', 0, 'y')]
    expect(reviewShipRepo([{ ...thread('a', 'resolved'), repo_root: 'app' }], repos)?.root).toBe('app')
    expect(reviewShipRepo([{ ...thread('a', 'resolved'), repo_root: 'lib' }], repos)).toBeNull()
    expect(reviewShipRepo([thread('a', 'resolved')], repos)?.root).toBe('app')
    expect(reviewShipRepo([thread('a', 'resolved')], [repo('app', 1, 'x'), repo('lib', 2, 'y')])).toBeNull()
  })
})
