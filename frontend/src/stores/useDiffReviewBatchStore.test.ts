import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const { get, post, sendMock } = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn(), sendMock: vi.fn() }))
vi.mock('../services/api', () => ({ default: { get, post } }))
vi.mock('../utils/workspacePaneChat', () => ({
  sendWorkspacePaneMessageToChat: (...args: unknown[]) => sendMock(...args),
  openWorkspacePaneChatWithDraft: vi.fn(),
}))
vi.mock('./useChatStore', () => ({
  useChatStore: { getState: () => ({ chatTabs: { tab: { sessionId: 'chat' } } }) },
}))

import { deliverDiffReviewBatch, loadReviewThreads, reviewThreadAction, useDiffReviewBatchStore, type ReviewThread } from './useDiffReviewBatchStore'
import { diffReviewBatchKey } from '../utils/diffReviewBatch'
import { resetUnsupportedSnapshotSessionsForTest } from '../utils/chatChangedPaths'

const key = diffReviewBatchKey('tab', 'chat')
const thread = (id: string, state: ReviewThread['state']): ReviewThread => ({
  id, file: 'src/a.ts', side: 'after', start_line: 3, end_line: 3, body: `Fix ${id}`, state, created_at: '2026-12-02T00:00:00Z', updated_at: '2026-12-02T00:00:00Z',
})
const flush = () => new Promise(resolve => setTimeout(resolve, 0))

describe('server-saved review threads (#5302)', () => {
  beforeEach(() => {
    useDiffReviewBatchStore.setState({ batches: {}, sessions: {}, saved: {} })
    resetUnsupportedSnapshotSessionsForTest()
    get.mockReset(); post.mockReset(); sendMock.mockReset()
  })
  afterEach(() => { vi.clearAllMocks() })

  it('loads sent threads into the chat and saved drafts into the pending list', async () => {
    get.mockResolvedValue({ data: { threads: [thread('d1', 'draft'), thread('s1', 'sent')], can_review: true } })
    await loadReviewThreads('tab', 'chat', 'Crew/p')
    expect(get).toHaveBeenCalledWith('/api/workspace-snapshots', { params: { workspace_path: 'Crew/p', session_id: 'chat', op: 'review_threads' } })
    const state = useDiffReviewBatchStore.getState()
    expect(state.sessions.chat.threads.map(item => item.id)).toEqual(['s1'])
    expect(state.sessions.chat.canReview).toBe(true)
    expect(state.batches[key].comments.map(item => item.id)).toEqual(['d1'])
    expect(state.saved.d1).toBe(true)
  })

  it('saves a new comment as a draft, and edits and removes it on the server', async () => {
    useDiffReviewBatchStore.setState({ sessions: { chat: { workspacePath: 'Crew/p', threads: [], canReview: true } } })
    post.mockResolvedValue({ data: { threads: [], can_review: true } })
    const created = useDiffReviewBatchStore.getState().addComment(key, { filePath: 'src/a.ts', scopeLabel: 'changes', side: 'after', startLine: 4, endLine: 2, body: ' Rename ' })
    await flush()
    expect(post.mock.calls[0][1]).toMatchObject({ action: 'create', id: created.id, file: 'src/a.ts', start_line: 2, end_line: 4, body: 'Rename' })
    expect(useDiffReviewBatchStore.getState().saved[created.id]).toBe(true)
    useDiffReviewBatchStore.getState().updateComment(key, created.id, 'Rename it')
    useDiffReviewBatchStore.getState().removeComment(key, created.id)
    await flush()
    expect(post.mock.calls.map(call => call[1].action)).toEqual(['create', 'edit', 'delete'])
  })

  it('keeps a comment local when the chat cannot save threads', async () => {
    useDiffReviewBatchStore.setState({ sessions: { chat: { workspacePath: 'Crew/p', threads: [], canReview: true } } })
    post.mockRejectedValue(new Error('history_unavailable'))
    const created = useDiffReviewBatchStore.getState().addComment(key, { filePath: 'a.ts', scopeLabel: 'x', side: 'after', startLine: 1, endLine: 1, body: 'x' })
    await flush()
    expect(useDiffReviewBatchStore.getState().batches[key].comments.map(item => item.id)).toEqual([created.id])
    expect(useDiffReviewBatchStore.getState().saved[created.id]).toBeUndefined()
  })

  it('marks comments sent before the message goes, so the turn that reads it checks them', async () => {
    useDiffReviewBatchStore.setState({ sessions: { chat: { workspacePath: 'Crew/p', threads: [], canReview: true } } })
    const order: string[] = []
    post.mockImplementation(async (_url: string, body: { action: string }) => { order.push(body.action); return { data: { threads: body.action === 'send' ? [thread('x', 'sent')] : [], can_review: true } } })
    sendMock.mockImplementation(async () => { order.push('message'); return { queuedBehindRunningTurn: false } })
    const created = useDiffReviewBatchStore.getState().addComment(key, { filePath: 'a.ts', scopeLabel: 'x', side: 'after', startLine: 1, endLine: 1, body: 'x' })
    await flush()
    await deliverDiffReviewBatch({ tabId: 'tab', sessionId: 'chat', comments: useDiffReviewBatchStore.getState().batches[key].comments, mode: 'send' })
    expect(order).toEqual(['create', 'send', 'message'])
    expect(post.mock.calls[1][1]).toEqual({ action: 'send', ids: [created.id] })
    expect(useDiffReviewBatchStore.getState().batches[key]).toBeUndefined()
    expect(useDiffReviewBatchStore.getState().sessions.chat.threads.map(item => item.state)).toEqual(['sent'])
  })

  it('resolve waits for the server and shows its answer; a refusal is reported', async () => {
    useDiffReviewBatchStore.setState({ sessions: { chat: { workspacePath: 'Crew/p', threads: [thread('a', 'addressed')], canReview: true } } })
    post.mockResolvedValueOnce({ data: { threads: [thread('a', 'resolved')], can_review: true } })
    await reviewThreadAction('chat', 'resolve', ['a'])
    expect(post.mock.calls[0][1]).toEqual({ action: 'resolve', ids: ['a'] })
    expect(useDiffReviewBatchStore.getState().sessions.chat.threads[0].state).toBe('resolved')
    post.mockRejectedValueOnce(new Error('Only resolved comments can be reopened.'))
    await expect(reviewThreadAction('chat', 'reopen', ['a'])).rejects.toThrow('reopened')
    expect(useDiffReviewBatchStore.getState().sessions.chat.threads[0].state).toBe('resolved')
  })

  it('stops loading review_threads after 403 or snapshots_supported=false (#7364)', async () => {
    get.mockRejectedValueOnce({ response: { status: 403 } })
    await loadReviewThreads('tab', 'paired-mac-403', 'Crew/server-slug')
    expect(get).toHaveBeenCalledTimes(1)

    // Subsequent call (even with a different workspacePath) makes zero requests.
    await loadReviewThreads('tab', 'paired-mac-403', 'Crew/mac-slug')
    expect(get).toHaveBeenCalledTimes(1)

    get.mockResolvedValueOnce({ data: { snapshots_supported: false, threads: [], can_review: false } })
    await loadReviewThreads('tab', 'paired-mac-unsupported', 'Crew/server-slug')
    expect(get).toHaveBeenCalledTimes(2)
    await loadReviewThreads('tab', 'paired-mac-unsupported', 'Crew/server-slug')
    expect(get).toHaveBeenCalledTimes(2)
  })
})
