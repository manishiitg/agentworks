import { useState } from 'react'
import { Check, CircleHelp, Loader2, RotateCcw } from 'lucide-react'
import { formatDiffLineRangeLabel } from '../../utils/diffReviewBatch'
import { reviewThreadAction, type ReviewThread, type ReviewThreadState } from '../../stores/useDiffReviewBatchStore'
import { sendWorkspacePaneMessageToChat } from '../../utils/workspacePaneChat'

export const reviewThreadStateLabel: Record<ReviewThreadState, string> = {
  draft: 'In your review · not sent',
  sent: 'Sent',
  addressed: 'Addressed',
  replied: 'Agent asked you',
  resolved: 'Resolved',
}

const stateStyle: Record<ReviewThreadState, string> = {
  draft: 'bg-warning/15 text-warning',
  sent: 'bg-primary/10 text-primary',
  addressed: 'bg-success/15 text-success',
  replied: 'bg-warning/15 text-warning',
  resolved: 'bg-muted text-muted-foreground',
}

const lineRef = (thread: ReviewThread) => `${thread.file}:${thread.start_line === thread.end_line ? thread.start_line : `${thread.start_line}-${thread.end_line}`}`

/** A sent review comment on its diff lines (#5302): its state, the agent's
 * notes and the person's replies, with Resolve, Reply and Reopen. */
export function ReviewThreadCard({ thread, sessionId, tabId, canReview }: { thread: ReviewThread; sessionId: string; tabId?: string; canReview: boolean }) {
  const [replying, setReplying] = useState(false)
  const [text, setText] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const label = formatDiffLineRangeLabel({ side: thread.side, startLine: thread.start_line, endLine: thread.end_line })

  const act = async (action: 'resolve' | 'reopen' | 'reply') => {
    if (busy) return
    setBusy(true); setError('')
    try {
      const reply = text.trim()
      await reviewThreadAction(sessionId, action, [thread.id], action === 'reply' ? reply : undefined)
      // Clear draft immediately once the thread reply is saved so a chat-delivery error cannot submit a duplicate reply (#5777).
      if (action === 'reply') { setText(''); setReplying(false) }
      if (action === 'reply' && tabId) {
        // The agent reads replies in the chat, like the review itself.
        await sendWorkspacePaneMessageToChat({ tabId, message: `Re \`${lineRef(thread)}\` (${thread.body.trim().slice(0, 80)}): ${reply}` })
      }
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'This review comment could not be changed. Try again.')
    } finally { setBusy(false) }
  }

  const open = thread.state === 'sent' || thread.state === 'addressed' || thread.state === 'replied'
  return <div data-testid="review-thread-card" className={`space-y-1.5 rounded-md border border-border border-l-2 bg-background px-2.5 py-2 font-sans ${thread.state === 'addressed' ? 'border-l-success' : thread.state === 'replied' ? 'border-l-warning' : thread.state === 'resolved' ? 'border-l-border opacity-80' : 'border-l-primary'}`}>
    <div className="flex flex-wrap items-center gap-1.5 text-[11px] text-muted-foreground">
      <span className={`rounded px-1.5 py-0.5 text-[10px] font-semibold uppercase tracking-wide ${stateStyle[thread.state]}`}>{reviewThreadStateLabel[thread.state]}</span>
      <span className="rounded bg-muted px-1.5 py-0.5 font-mono text-[10.5px] text-foreground">{label}</span>
      {canReview && <span className="ml-auto flex items-center gap-0.5">
        {open && <button type="button" disabled={busy} onClick={() => setReplying(value => !value)} className="rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50">{thread.state === 'replied' ? 'Answer' : 'Not quite — reply'}</button>}
        {open && <button type="button" disabled={busy} onClick={() => void act('resolve')} className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] font-medium text-success hover:bg-success/10 disabled:opacity-50">
          {busy && !replying ? <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" /> : <Check className="h-3 w-3" aria-hidden="true" />}Resolve
        </button>}
        {thread.state === 'resolved' && <button type="button" disabled={busy} onClick={() => void act('reopen')} className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50">
          <RotateCcw className="h-3 w-3" aria-hidden="true" />Reopen
        </button>}
      </span>}
    </div>
    <p className="whitespace-pre-wrap break-words text-xs text-foreground">{thread.body}</p>
    {(thread.replies ?? []).map((reply, index) => <div key={`${reply.at}-${index}`} className={`flex gap-1.5 rounded px-2 py-1 text-xs ${reply.who === 'agent' ? 'bg-muted/60' : 'bg-primary/5'}`}>
      {reply.who === 'agent'
        ? reply.status === 'asked' ? <CircleHelp className="mt-0.5 h-3 w-3 shrink-0 text-warning" aria-label="Agent asked" /> : <Check className="mt-0.5 h-3 w-3 shrink-0 text-success" aria-label="Agent" />
        : <span className="shrink-0 text-[10.5px] font-medium text-muted-foreground">You</span>}
      <span className="min-w-0 whitespace-pre-wrap break-words text-foreground">{reply.text}</span>
    </div>)}
    {replying && canReview && <div className="space-y-1.5">
      <textarea
        aria-label="Reply to review comment"
        autoFocus
        rows={2}
        value={text}
        disabled={busy}
        onChange={event => setText(event.target.value)}
        onKeyDown={event => {
          if ((event.metaKey || event.ctrlKey) && event.key === 'Enter' && text.trim()) { event.preventDefault(); void act('reply') }
          else if (event.key === 'Escape') { event.preventDefault(); setReplying(false) }
        }}
        placeholder="What is still missing?"
        className="block w-full resize-y rounded border border-input bg-card px-2 py-1.5 text-xs text-foreground placeholder:text-muted-foreground focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring"
      />
      <div className="flex justify-end gap-1.5">
        <button type="button" disabled={busy} onClick={() => setReplying(false)} className="rounded px-2 py-0.5 text-xs text-muted-foreground hover:bg-muted">Cancel</button>
        <button type="button" disabled={busy || !text.trim()} onClick={() => void act('reply')} className="inline-flex items-center gap-1 rounded bg-primary px-2.5 py-0.5 text-xs font-medium text-primary-foreground disabled:opacity-50">
          {busy && <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />}Send reply
        </button>
      </div>
    </div>}
    {error && <p role="alert" className="text-xs text-destructive">{error}</p>}
  </div>
}
