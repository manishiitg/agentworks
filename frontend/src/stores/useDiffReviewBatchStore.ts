import { create } from 'zustand'
import api from '../services/api'
import { useChatStore } from './useChatStore'
import { assertChatIdentityCurrent, captureChatIdentity } from '../utils/chatIdentity'
import { openWorkspacePaneChatWithDraft, sendWorkspacePaneMessageToChat } from '../utils/workspacePaneChat'
import { reviewEndpoint } from '../components/workspace/chatFileReviewData'
import {
  diffReviewBatchKey,
  formatDiffReviewBatchMessage,
  type DiffReviewComment,
} from '../utils/diffReviewBatch'

interface BatchEntry {
  comments: DiffReviewComment[]
  overallNote: string
}

const EMPTY_BATCH: BatchEntry = { comments: [], overallNote: '' }

interface DiffReviewBatchState {
  batches: Record<string, BatchEntry>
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

export const useDiffReviewBatchStore = create<DiffReviewBatchState>((set) => ({
  batches: {},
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
    set((state) => {
      if (!state.batches[key]) return state
      const next = { ...state.batches }
      delete next[key]
      return { batches: next }
    })
  },
}))

export function selectDiffReviewBatch(key: string) {
  return (state: DiffReviewBatchState): BatchEntry => state.batches[key] ?? EMPTY_BATCH
}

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
  } else {
    const result = await sendWorkspacePaneMessageToChat({ tabId, message })
    queuedBehindRunningTurn = result.queuedBehindRunningTurn
  }
  if (clearAfter) {
    useDiffReviewBatchStore.getState().clearBatch(diffReviewBatchKey(tabId, sessionId))
  }
  return { queuedBehindRunningTurn }
}
