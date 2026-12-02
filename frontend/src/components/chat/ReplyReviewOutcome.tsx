import { useEffect, useState } from 'react'
import { Check, CircleHelp, Loader2 } from 'lucide-react'
import { useChatStore } from '../../stores/useChatStore'
import { loadReviewThreads, reviewThreadAction, selectReviewThreads, useDiffReviewBatchStore, type ReviewThread } from '../../stores/useDiffReviewBatchStore'
import { openChatFiles } from '../workspace/chatFileNavigation'
import { shownFilePath, type ReplyReviewOutcome as Outcome } from '../../utils/replyFileChanges'

const agentNote = (thread: ReviewThread) => [...(thread.replies ?? [])].reverse().find(reply => reply.who === 'agent')?.text
const lines = (thread: ReviewThread) => thread.start_line === thread.end_line ? `${thread.start_line}` : `${thread.start_line}-${thread.end_line}`

/** Under the agent's reply: which of the person's review comments this turn
 * addressed (✓) and which it asked about (?), with Resolve (#5302). */
export function ReplyReviewOutcome({ outcome }: { outcome: Outcome }) {
  const { sessionId, workspacePath } = outcome
  const tabId = useChatStore(state => Object.values(state.chatTabs).find(tab => tab.sessionId === sessionId)?.tabId)
  const threads = useDiffReviewBatchStore(selectReviewThreads(sessionId))
  const canReview = useDiffReviewBatchStore(state => Boolean(state.sessions[sessionId]?.canReview))
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  useEffect(() => {
    if (tabId && workspacePath) void loadReviewThreads(tabId, sessionId, workspacePath)
  }, [tabId, sessionId, workspacePath])

  const rows = outcome.threads.map(item => ({ item, thread: threads.find(thread => thread.id === item.id) })).filter(row => row.thread)
  if (rows.length === 0) return null
  const addressed = rows.filter(row => row.item.status === 'addressed').length
  const asked = rows.length - addressed
  // Resolve applies to what is still open; a resolved thread shows as done.
  const resolvable = rows.filter(row => row.thread && row.thread.state !== 'resolved' && row.thread.state !== 'draft').map(row => row.item.id)

  const resolve = async (ids: string[]) => {
    if (busy || ids.length === 0) return
    setBusy(true); setError('')
    try { await reviewThreadAction(sessionId, 'resolve', ids) } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not resolve. Try again.')
    } finally { setBusy(false) }
  }
  const see = (thread: ReviewThread) => openChatFiles(sessionId, outcome.snapshotId
    ? { reference: { snapshotId: outcome.snapshotId, workspacePath, sessionId }, change: { path: thread.file, status: 'modified' } }
    : undefined)

  return <div data-testid="reply-review-outcome" className="mt-2 rounded-lg border border-border bg-card px-3 py-2 text-xs">
    <div className="mb-1 flex flex-wrap items-center gap-2">
      <span className="font-medium text-foreground">Your review</span>
      <span className="text-muted-foreground">
        {addressed > 0 && `${addressed} addressed`}{addressed > 0 && asked > 0 && ' · '}{asked > 0 && `${asked} asked you`}
      </span>
      {canReview && resolvable.length > 1 && <button type="button" disabled={busy} onClick={() => void resolve(resolvable)} className="ml-auto inline-flex items-center gap-1 rounded px-2 py-0.5 text-success hover:bg-success/10 disabled:opacity-50">
        {busy && <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />}Resolve all
      </button>}
    </div>
    <ul className="space-y-1">
      {rows.map(({ item, thread }) => thread && <li key={item.id} className="flex items-start gap-1.5">
        {item.status === 'addressed'
          ? <Check className="mt-0.5 h-3.5 w-3.5 shrink-0 text-success" aria-label="Addressed" />
          : <CircleHelp className="mt-0.5 h-3.5 w-3.5 shrink-0 text-warning" aria-label="Asked you" />}
        <div className="min-w-0 flex-1">
          <button type="button" onClick={() => see(thread)} title="See the change" className="font-mono text-[11px] text-primary hover:underline">{shownFilePath(thread.file)}:{lines(thread)}</button>
          <span className="ml-1.5 text-foreground">{thread.body.length > 120 ? `${thread.body.slice(0, 120)}…` : thread.body}</span>
          {agentNote(thread) && <p className="text-muted-foreground">{agentNote(thread)}</p>}
        </div>
        {thread.state === 'resolved'
          ? <span className="shrink-0 text-[11px] text-muted-foreground">Resolved</span>
          : canReview && thread.state !== 'draft' && <span className="flex shrink-0 gap-0.5">
            {item.status === 'asked' && <button type="button" onClick={() => see(thread)} className="rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground">Answer</button>}
            <button type="button" disabled={busy} onClick={() => void resolve([item.id])} className="rounded px-1.5 py-0.5 text-[11px] text-success hover:bg-success/10 disabled:opacity-50">Resolve</button>
          </span>}
      </li>)}
    </ul>
    {error && <p role="alert" className="mt-1 text-destructive">{error}</p>}
  </div>
}
