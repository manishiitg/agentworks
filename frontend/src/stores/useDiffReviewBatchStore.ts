import { create } from 'zustand'
import api from '../services/api'
import { useChatStore } from './useChatStore'
import { assertChatIdentityCurrent, captureChatIdentity, onChatIdentityInvalidate } from '../utils/chatIdentity'
import { openWorkspacePaneChatWithDraft, sendWorkspacePaneMessageToChat } from '../utils/workspacePaneChat'
import { reviewEndpoint } from '../components/workspace/chatFileReviewData'
import { onReviewThreadsChanged } from '../utils/reviewThreadSignals'
import {
  clearUnsupportedSnapshotSessions,
  isSnapshotPollingForbidden,
  isSnapshotSessionUnsupported,
  markSnapshotSessionUnsupported,
  runSnapshotSessionRequest,
} from '../utils/chatChangedPaths'
import {
  diffReviewBatchKey,
  formatDiffReviewBatchMessage,
  type DiffReviewComment,
} from '../utils/diffReviewBatch'
import type {
  ReviewThread,
  ReviewThreadReply,
  ReviewThreadRequest,
  ReviewThreadsResponse,
} from '../generated/workspace-git'

interface BatchEntry {
  comments: DiffReviewComment[]
  overallNote: string
}

const EMPTY_BATCH: BatchEntry = { comments: [], overallNote: '' }

/** A review comment saved on the server for its chat (#5302). Drafts are the
 * pending comments above; the other states are after sending. */
export type { ReviewThread, ReviewThreadReply, ReviewThreadRequest, ReviewThreadsResponse }
export type ReviewThreadState = ReviewThread['state']
export type ReviewThreadAction = 'resolve' | 'reopen' | 'reply'
export interface SessionReviewThreads {
  workspacePath: string
  threads: ReviewThread[]
  canReview: boolean
}

const EMPTY_THREADS: ReviewThread[] = []

interface DiffReviewBatchState {
  batches: Record<string, BatchEntry>
  /** Server threads per chat session (sent and later; drafts live in batches). */
  sessions: Record<string, SessionReviewThreads>
  /** Pending comment ids the server has saved as drafts. */
  saved: Record<string, true>
  addComment: (
    key: string,
    input: Omit<DiffReviewComment, 'id' | 'createdAt'>,
  ) => DiffReviewComment
  updateComment: (key: string, id: string, body: string) => void
  removeComment: (key: string, id: string) => void
  setOverallNote: (key: string, note: string) => void
  clearBatch: (key: string) => void
}

let nextCommentSeq = 1

// Batch keys are `${tabId}:${sessionId}`; tab ids never contain a colon.
const sessionOfKey = (key: string) => key.slice(key.indexOf(':') + 1)

type ThreadsResponse = Partial<ReviewThreadsResponse> & { snapshots_supported?: boolean }

async function postThread(sessionId: string, workspacePath: string, body: ReviewThreadRequest): Promise<void> {
  const { data } = await api.post<ThreadsResponse>(reviewEndpoint, body, {
    params: { workspace_path: workspacePath, session_id: sessionId, op: 'review_thread' },
  })
  applyThreads(sessionId, workspacePath, data)
}

function applyThreads(sessionId: string, workspacePath: string, data: ThreadsResponse) {
  const threads = Array.isArray(data.threads) ? data.threads : []
  useDiffReviewBatchStore.setState((state) => ({
    sessions: {
      ...state.sessions,
      [sessionId]: { workspacePath, threads: threads.filter((thread) => thread.state !== 'draft'), canReview: Boolean(data.can_review) },
    },
  }))
  return threads
}

const workspaceFor = (sessionId: string, comment?: Pick<DiffReviewComment, 'snapshotParams'>) =>
  useDiffReviewBatchStore.getState().sessions[sessionId]?.workspacePath || comment?.snapshotParams?.workspace_path || ''

function commentFromDraft(thread: ReviewThread): DiffReviewComment {
  return {
    id: thread.id,
    filePath: thread.file,
    repoRoot: thread.repo_root,
    scopeLabel: thread.scope_label ?? '',
    viewKey: thread.view_key,
    side: thread.side,
    startLine: thread.start_line,
    endLine: thread.end_line,
    snippet: thread.snippet,
    body: thread.body,
    snapshotParams: thread.snapshot_params,
    createdAt: Date.parse(thread.created_at) || Date.now(),
  }
}

/** Saves a pending comment as a server draft. A chat the server cannot keep
 * threads for keeps the comment in this window only, as before. */
async function saveDraft(sessionId: string, comment: DiffReviewComment): Promise<boolean> {
  const workspacePath = workspaceFor(sessionId, comment)
  if (!sessionId || !workspacePath) return false
  try {
    await postThread(sessionId, workspacePath, {
      action: 'create', id: comment.id, file: comment.filePath, repo_root: comment.repoRoot, scope_label: comment.scopeLabel,
      view_key: comment.viewKey, side: comment.side, start_line: comment.startLine, end_line: comment.endLine,
      snippet: comment.snippet, snapshot_params: comment.snapshotParams, body: comment.body,
    })
    useDiffReviewBatchStore.setState((state) => ({ saved: { ...state.saved, [comment.id]: true } }))
    return true
  } catch {
    return false
  }
}

export const useDiffReviewBatchStore = create<DiffReviewBatchState>((set, get) => ({
  batches: {},
  sessions: {},
  saved: {},
  addComment: (key, input) => {
    const startLine = Math.min(input.startLine, input.endLine)
    const endLine = Math.max(input.startLine, input.endLine)
    const created: DiffReviewComment = {
      ...input,
      startLine,
      endLine,
      body: input.body.trim(),
      id: `drc-${Date.now()}-${nextCommentSeq++}`,
      createdAt: Date.now(),
    }
    set((state) => {
      const current = state.batches[key] ?? EMPTY_BATCH
      return {
        batches: {
          ...state.batches,
          [key]: { ...current, comments: [...current.comments, created] },
        },
      }
    })
    void saveDraft(sessionOfKey(key), created)
    return created
  },
  updateComment: (key, id, body) => {
    const trimmed = body.trim()
    if (!trimmed) return
    set((state) => {
      const current = state.batches[key]
      if (!current) return state
      return {
        batches: {
          ...state.batches,
          [key]: {
            ...current,
            comments: current.comments.map((item) =>
              item.id === id ? { ...item, body: trimmed } : item,
            ),
          },
        },
      }
    })
    const sessionId = sessionOfKey(key)
    const workspacePath = workspaceFor(sessionId)
    if (get().saved[id] && workspacePath) void postThread(sessionId, workspacePath, { action: 'edit', id, body: trimmed }).catch(() => {})
  },
  removeComment: (key, id) => {
    set((state) => {
      const current = state.batches[key]
      if (!current) return state
      const remaining = current.comments.filter((item) => item.id !== id)
      if (remaining.length === 0) {
        const next = { ...state.batches }
        delete next[key]
        return { batches: next }
      }
      return {
        batches: {
          ...state.batches,
          [key]: { ...current, comments: remaining },
        },
      }
    })
    const sessionId = sessionOfKey(key)
    const workspacePath = workspaceFor(sessionId)
    if (get().saved[id] && workspacePath) void postThread(sessionId, workspacePath, { action: 'delete', id }).catch(() => {})
  },
  setOverallNote: (key, note) => {
    set((state) => {
      const current = state.batches[key] ?? EMPTY_BATCH
      return {
        batches: {
          ...state.batches,
          [key]: { ...current, overallNote: note },
        },
      }
    })
  },
  clearBatch: (key) => {
    const comments = get().batches[key]?.comments ?? []
    set((state) => {
      if (!state.batches[key]) return state
      const next = { ...state.batches }
      delete next[key]
      return { batches: next }
    })
    // Clear all removes the saved drafts too.
    const sessionId = sessionOfKey(key)
    const workspacePath = workspaceFor(sessionId)
    for (const comment of comments) {
      if (get().saved[comment.id] && workspacePath) void postThread(sessionId, workspacePath, { action: 'delete', id: comment.id }).catch(() => {})
    }
  },
}))

export function selectDiffReviewBatch(key: string) {
  return (state: DiffReviewBatchState): BatchEntry => state.batches[key] ?? EMPTY_BATCH
}

export function selectReviewThreads(sessionId: string) {
  return (state: DiffReviewBatchState): ReviewThread[] => state.sessions[sessionId]?.threads ?? EMPTY_THREADS
}

const loading = new Map<string, Promise<void>>()

onChatIdentityInvalidate(() => {
  loading.clear()
  clearUnsupportedSnapshotSessions()
  useDiffReviewBatchStore.setState({ batches: {}, sessions: {}, saved: {} })
})

/** Loads a chat's saved review threads; its saved drafts join the tab's
 * pending comments. Concurrent calls for one chat share one request. */
export function loadReviewThreads(tabId: string, sessionId: string, workspacePath: string): Promise<void> {
  if (!sessionId || !workspacePath || isSnapshotSessionUnsupported(workspacePath, sessionId)) return Promise.resolve()
  const inFlight = loading.get(sessionId)
  if (inFlight) return inFlight
  const request = runSnapshotSessionRequest(workspacePath, sessionId, undefined, () =>
    api.get<ThreadsResponse>(reviewEndpoint, { params: { workspace_path: workspacePath, session_id: sessionId, op: 'review_threads' } }),
  )
    .then((outcome) => {
      if (outcome.skipped || !outcome.response.data) return
      const data = outcome.response.data
      const threads = applyThreads(sessionId, workspacePath, data)
      const drafts = threads.filter((thread) => thread.state === 'draft')
      if (drafts.length === 0) return
      const key = diffReviewBatchKey(tabId, sessionId)
      useDiffReviewBatchStore.setState((state) => {
        const current = state.batches[key] ?? EMPTY_BATCH
        const known = new Set(current.comments.map((comment) => comment.id))
        const added = drafts.filter((thread) => !known.has(thread.id)).map(commentFromDraft)
        const saved = { ...state.saved }
        for (const thread of drafts) saved[thread.id] = true
        return {
          saved,
          batches: added.length === 0 ? state.batches : { ...state.batches, [key]: { ...current, comments: [...current.comments, ...added] } },
        }
      })
    })
    .catch((cause) => {
      if (isSnapshotPollingForbidden(cause)) {
        markSnapshotSessionUnsupported(workspacePath, sessionId)
      }
      /* No saved threads for this chat (or not yet): pending comments stay local. */
    })
    .finally(() => { loading.delete(sessionId) })
  loading.set(sessionId, request)
  return request
}

/** Resolve, reopen or reply on sent threads. Waits for the server. */
export async function reviewThreadAction(sessionId: string, action: ReviewThreadAction, ids: string[], text?: string): Promise<void> {
  const workspacePath = workspaceFor(sessionId)
  if (!workspacePath || ids.length === 0) throw new Error('Review comments are not loaded for this chat. Refresh and try again.')
  await postThread(sessionId, workspacePath, { action, ids, ...(text ? { text } : {}) })
}

// A review_thread or reply_review_outcome event in the chat stream reloads the
// chat's threads (the agent's turn marked some addressed).
onReviewThreadsChanged((sessionId) => {
  const session = useDiffReviewBatchStore.getState().sessions[sessionId]
  if (!session || isSnapshotSessionUnsupported(session.workspacePath, sessionId)) return
  void runSnapshotSessionRequest(session.workspacePath, sessionId, undefined, () =>
    api.get<ThreadsResponse>(reviewEndpoint, { params: { workspace_path: session.workspacePath, session_id: sessionId, op: 'review_threads' } }),
  )
    .then((outcome) => {
      if (outcome.skipped || !outcome.response.data) return
      applyThreads(sessionId, session.workspacePath, outcome.response.data)
    })
    .catch((cause) => {
      if (isSnapshotPollingForbidden(cause)) {
        markSnapshotSessionUnsupported(session.workspacePath, sessionId)
      }
    })
})

async function resolveSavedComparisonContexts(
  comments: DiffReviewComment[],
): Promise<Record<string, string>> {
  const entries = await Promise.all(
    comments
      .filter((c) => Boolean(c.snapshotParams))
      .map(async (c) => {
        const { data } = await api.get<{ context?: string }>(reviewEndpoint, {
          params: {
            ...c.snapshotParams,
            op: 'snapshot_compare',
            side: c.side,
            line: c.startLine,
          },
        })
        if (!data.context) {
          throw new Error(`Could not verify saved line ${c.startLine} in ${c.filePath}. Refresh and try again.`)
        }
        return [c.id, data.context] as const
      }),
  )
  return Object.fromEntries(entries)
}

/** Marks the comments sent on the server before the message goes, so the
 * turn that reads the message checks them. A comment the server could not
 * keep is still sent in the message. */
async function markThreadsSent(sessionId: string, comments: DiffReviewComment[]): Promise<void> {
  const ids: string[] = []
  for (const comment of comments) {
    if (useDiffReviewBatchStore.getState().saved[comment.id] || await saveDraft(sessionId, comment)) ids.push(comment.id)
  }
  const workspacePath = workspaceFor(sessionId, comments[0])
  if (ids.length === 0 || !workspacePath) return
  try {
    await postThread(sessionId, workspacePath, { action: 'send', ids })
    useDiffReviewBatchStore.setState((state) => {
      const saved = { ...state.saved }
      for (const id of ids) delete saved[id]
      return { saved }
    })
  } catch { /* The message still goes; these stay drafts on the server. */ }
}

/**
 * Validates any saved-comparison anchors on the server, formats the batch into
 * one message, and delivers it to the target chat (or loads it into the
 * composer). Pending comments are cleared only after delivery succeeds.
 */
export async function deliverDiffReviewBatch(options: {
  tabId: string
  sessionId: string
  comments: DiffReviewComment[]
  overallNote?: string
  mode: 'send' | 'composer'
  clearAfter?: boolean
}): Promise<{ queuedBehindRunningTurn: boolean }> {
  const { tabId, sessionId, comments, overallNote, mode, clearAfter = true } = options
  if (comments.length === 0) return { queuedBehindRunningTurn: false }
  const identity = captureChatIdentity()
  const resolvedContexts = await resolveSavedComparisonContexts(comments)
  assertChatIdentityCurrent(identity)
  if (sessionId && useChatStore.getState().chatTabs[tabId]?.sessionId !== sessionId) {
    throw new Error('This chat changed. Reopen the file before sending, or copy your comments.')
  }
  const message = formatDiffReviewBatchMessage(comments, overallNote, resolvedContexts)
  if (!message.trim()) return { queuedBehindRunningTurn: false }
  let queuedBehindRunningTurn = false
  if (mode === 'composer') {
    await openWorkspacePaneChatWithDraft({ tabId, message })
    await markThreadsSent(sessionId, comments)
  } else {
    await markThreadsSent(sessionId, comments)
    const result = await sendWorkspacePaneMessageToChat({ tabId, message })
    queuedBehindRunningTurn = result.queuedBehindRunningTurn
  }
  if (clearAfter) {
    // Local only: the server already holds these as sent.
    useDiffReviewBatchStore.setState((state) => {
      const key = diffReviewBatchKey(tabId, sessionId)
      if (!state.batches[key]) return state
      const next = { ...state.batches }
      delete next[key]
      return { batches: next }
    })
  }
  return { queuedBehindRunningTurn }
}
