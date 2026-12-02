import { useState } from 'react'
import { Loader2, MessageSquare } from 'lucide-react'
import { useChatStore } from '../../stores/useChatStore'
import { deliverDiffReviewBatch, selectDiffReviewBatch, useDiffReviewBatchStore } from '../../stores/useDiffReviewBatchStore'
import { diffReviewBatchKey } from '../../utils/diffReviewBatch'
import { openChatFiles } from '../workspace/chatFileNavigation'

const plural = (n: number, word: string) => `${n} ${word}${n === 1 ? '' : 's'}`

/** Review comments written on diffs (in a reply card or the Changes pane) that
 * have not been sent yet, shown above the message box so they are not forgotten.
 * Same per-chat pending list as the Changes pane's review tray. */
export function ComposerReviewChip({ tabId, sessionId, canSend = true }: { tabId: string; sessionId: string; canSend?: boolean }) {
  const batch = useDiffReviewBatchStore(selectDiffReviewBatch(diffReviewBatchKey(tabId, sessionId)))
  const isStreaming = useChatStore(state => Boolean(state.chatTabs[tabId]?.isStreaming))
  const [busy, setBusy] = useState<'send' | 'composer' | null>(null)
  const [error, setError] = useState('')
  const count = batch.comments.length
  if (count === 0) return null
  const files = new Set(batch.comments.map(comment => comment.filePath)).size

  const deliver = async (mode: 'send' | 'composer') => {
    if (!canSend || busy) return
    setBusy(mode)
    setError('')
    try {
      const result = await deliverDiffReviewBatch({ tabId, sessionId, comments: batch.comments, overallNote: batch.overallNote, mode, clearAfter: true })
      if (mode === 'send' && result.queuedBehindRunningTurn) {
        useChatStore.getState().addToast(`Queued ${plural(count, 'review comment')} for the next turn`, 'info')
      }
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not send review comments to this chat.')
    } finally {
      setBusy(null)
    }
  }

  return <div role="group" aria-label="Review comments not sent" data-testid="composer-review-chip" className="mx-3 mb-1.5 rounded-lg border border-warning/35 bg-warning/10 px-2.5 py-1.5 text-xs">
    <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
      <MessageSquare className="h-3.5 w-3.5 shrink-0 text-warning" aria-hidden="true" />
      <span className="font-medium text-foreground">{plural(count, 'review comment')} not sent</span>
      <span className="text-muted-foreground">on {plural(files, 'file')}</span>
      <span className="ml-auto flex items-center gap-1">
        <button type="button" onClick={() => openChatFiles(sessionId)} className="rounded px-2 py-0.5 text-muted-foreground hover:bg-muted hover:text-foreground">Show</button>
        {canSend && <button type="button" disabled={!!busy} onClick={() => void deliver('composer')} title="Put the comments in the message box to add to them before sending" className="rounded px-2 py-0.5 text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50">Add to message</button>}
        {canSend && <button type="button" disabled={!!busy} onClick={() => void deliver('send')} className="inline-flex items-center gap-1 rounded bg-primary px-2.5 py-0.5 font-medium text-primary-foreground hover:bg-primary/90 disabled:opacity-50">
          {busy === 'send' && <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />}
          {isStreaming ? 'Queue review' : 'Send review'}
        </button>}
      </span>
    </div>
    {error && <p role="alert" className="mt-1 text-destructive">{error}</p>}
  </div>
}
