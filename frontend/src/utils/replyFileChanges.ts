import type { PollingEvent } from '../services/api-types'
import { normalizeTranscriptChunkEvents } from './transcriptChunkUpdates'

export type ReplyFileChange = { path: string; key?: string; at?: string; edits?: ReplyFileChange[]; checkout?: { id: string; root: string; name: string; branch?: string }; status: string; added?: number; removed?: number; binary?: boolean }
export type ReplyPullRequest = { number?: number; url?: string; state: string; checks?: string; review?: string; failing_checks?: string[]; conflicts?: boolean }
export type ReplyFileGroup = { checkout_id?: string; working_tree?: 'clean' | 'dirty'; kind: 'repo' | 'crew_files'; root: string; name: string; branch?: string; github_repo?: string; repository?: string; worktree?: boolean; new_checkout: boolean; files: ReplyFileChange[]; total_files: number; more_count: number; pr?: ReplyPullRequest }
// One card action, decided by the server for the viewer. icon is "octicon:<id>" or a Lucide name;
// prompt is sent to the chat's agent as is (Review opens Review; Add button puts it in the composer).
export type ReplyCardAction = { id: string; kind: 'builtin' | 'git_step' | 'fix' | 'command'; label: string; aria_label?: string; description?: string; icon?: string; placement: 'row' | 'more' | 'pr_line'; prompt?: string; group?: string; editors_only?: boolean }
// Computed by the server when the reply's files were captured; the card renders from it without a request.
// actions are the ones every viewer gets, shown until the card's own request returns this viewer's list.
export type ReplyFileSummary = { files: number; added: number; removed: number; groups: ReplyFileGroup[]; note?: string; actions?: ReplyCardAction[] }

/** A Crew's own files live under _files/; that folder name is noise on screen. */
export const shownFilePath = (path: string) => path.startsWith('_files/') ? path.slice('_files/'.length) : path

export interface ReplyFileChangesRef {
  snapshotId: string
  historyScope?: 'project'
  checkoutId?: string
  workspacePath: string
  sessionId: string
  latestSnapshotId?: string
  summary?: ReplyFileSummary
  // Files another chat's turn also changed while this reply ran (and this chat's edit tools did not write);
  // the server leaves them off the card and out of Revert.
  others?: { paths: string[]; count: number }
  // The server's one line when this reply's file changes were not saved (no snapshot).
  unavailable?: string
  // Worktrees and clones this reply made (#5428); a reply that changed no file
  // but made one still gets a card naming it.
  newCheckouts?: ReplyNewCheckout[]
}

export type ReplyNewCheckout = { root: string; name: string; repository?: string; branch?: string; worktree?: boolean; base?: string }

export const newCheckoutsOf = (value: unknown): ReplyNewCheckout[] | undefined => {
  if (!Array.isArray(value)) return undefined
  const out = value.filter((item): item is ReplyNewCheckout => !!item && typeof item.root === 'string' && !!item.root && typeof item.name === 'string')
  return out.length ? out : undefined
}

export const othersOf = (value: unknown): ReplyFileChangesRef['others'] => {
  const attribution = value as { others?: unknown; others_count?: unknown } | undefined
  const paths = Array.isArray(attribution?.others) ? attribution.others.filter((p): p is string => typeof p === 'string') : []
  const count = typeof attribution?.others_count === 'number' ? attribution.others_count : paths.length
  return count > 0 ? { paths, count } : undefined
}

const summaryOf = (value: unknown): ReplyFileSummary | undefined => {
  const summary = value as ReplyFileSummary | undefined
  return summary && typeof summary.files === 'number' && Array.isArray(summary.groups) ? summary : undefined
}

// The last reply of the turn whose server sequence bounds an event carries.
const boundReply = (replies: PollingEvent[], event: PollingEvent, data: Record<string, unknown>) =>
  replies.filter(candidate => candidate.session_id === event.session_id
    && typeof candidate.sequence === 'number' && candidate.sequence > (data.start_sequence as number)
    && candidate.sequence <= (data.end_sequence as number))
    .sort((a, b) => (b.sequence ?? 0) - (a.sequence ?? 0))[0]

// A pull request the server linked to a turn because the turn's own tool
// calls opened or pushed to it (no file change needed).
export type ReplyLinkedPullRequest = {
  repository: string
  number: number
  url: string
  title?: string
  branch?: string
  state: string
  workspace_path?: string
  files?: number
  additions?: number
  deletions?: number
}

export function replyPullRequestsByMessage(events: PollingEvent[], replyIds: ReadonlySet<string>): Map<string, ReplyLinkedPullRequest[]> {
  const replies = normalizeTranscriptChunkEvents(events).filter(event => replyIds.has(event.id))
  const result = new Map<string, ReplyLinkedPullRequest[]>()
  for (const event of events) {
    if (event.type !== 'reply_pull_requests') continue
    const data = event.data?.data as Record<string, unknown> | undefined
    if (!data || !Array.isArray(data.pull_requests) || typeof data.start_sequence !== 'number' || typeof data.end_sequence !== 'number') continue
    const reply = boundReply(replies, event, data)
    const workspacePath = typeof data.workspace_path === 'string' && data.workspace_path ? data.workspace_path : undefined
    if (reply) {
      result.set(
        reply.id,
        (data.pull_requests as ReplyLinkedPullRequest[]).map(pr => (workspacePath && !pr.workspace_path ? { ...pr, workspace_path: workspacePath } : pr)),
      )
    }
  }
  return result
}

// What one turn did with the review comments sent before it (#5302), bound
// to the turn's last reply by the same server sequence bounds.
export type ReplyReviewOutcomeItem = { id: string; status: 'addressed' | 'asked' }
export type ReplyReviewOutcome = { sessionId: string; workspacePath: string; snapshotId?: string; decidedBy?: string; threads: ReplyReviewOutcomeItem[] }

export function replyReviewOutcomeByMessage(events: PollingEvent[], replyIds: ReadonlySet<string>): Map<string, ReplyReviewOutcome> {
  const replies = normalizeTranscriptChunkEvents(events).filter(event => replyIds.has(event.id))
  const result = new Map<string, ReplyReviewOutcome>()
  for (const event of events) {
    if (event.type !== 'reply_review_outcome') continue
    const data = event.data?.data as Record<string, unknown> | undefined
    if (!data || !Array.isArray(data.threads) || typeof data.start_sequence !== 'number' || typeof data.end_sequence !== 'number') continue
    const threads = (data.threads as Array<Record<string, unknown>>)
      .filter(item => typeof item?.id === 'string' && (item.status === 'addressed' || item.status === 'asked'))
      .map(item => ({ id: item.id as string, status: item.status as ReplyReviewOutcomeItem['status'] }))
    const reply = boundReply(replies, event, data)
    if (!reply || threads.length === 0) continue
    result.set(reply.id, {
      sessionId: event.session_id || '', workspacePath: typeof data.workspace_path === 'string' ? data.workspace_path : '',
      snapshotId: typeof data.snapshot_id === 'string' ? data.snapshot_id : undefined, decidedBy: typeof data.decided_by === 'string' ? data.decided_by : undefined, threads,
    })
  }
  return result
}

// Capture finishes asynchronously, sometimes after the next reply. Bind by
// server sequence bounds, never by arrival position or the latest message.
export function replyFileChangesByMessage(events: PollingEvent[], replyIds: ReadonlySet<string>): Map<string, ReplyFileChangesRef> {
  const replies = normalizeTranscriptChunkEvents(events).filter(event => replyIds.has(event.id))
  const result = new Map<string, ReplyFileChangesRef>()
  for (const event of events) {
    if (event.type !== 'reply_file_changes') continue
    const data = event.data?.data as Record<string, unknown> | undefined
    const unavailable = data?.status === 'unavailable' && typeof data.message === 'string' ? data.message : undefined
    if (!data || (typeof data.snapshot_id !== 'string' && !unavailable) || typeof data.workspace_path !== 'string'
      || typeof data.start_sequence !== 'number' || typeof data.end_sequence !== 'number') continue
    const reply = boundReply(replies, event, data)
    if (reply && unavailable) result.set(reply.id, { snapshotId: '', workspacePath: data.workspace_path, sessionId: event.session_id || '', unavailable })
    else if (reply) result.set(reply.id, { snapshotId: data.snapshot_id as string, workspacePath: data.workspace_path, sessionId: event.session_id || '', summary: summaryOf(data.summary), others: othersOf(data.attribution), newCheckouts: newCheckoutsOf(data.new_checkouts) })
  }
  const newest = (type: string) => {
    const found = new Map<string, { id: string; end: number }>()
    for (const event of events) {
      if (event.type !== type) continue
      const data = event.data?.data as Record<string, unknown> | undefined
      if (!data || typeof data.snapshot_id !== 'string' || typeof data.end_sequence !== 'number') continue
      const session = event.session_id || ''
      if (data.end_sequence > (found.get(session)?.end ?? -1)) found.set(session, { id: data.snapshot_id, end: data.end_sequence })
    }
    return found
  }
  const latest = newest('reply_file_changes')
  for (const ref of result.values()) {
    ref.latestSnapshotId = latest.get(ref.sessionId)?.id
  }
  return result
}
