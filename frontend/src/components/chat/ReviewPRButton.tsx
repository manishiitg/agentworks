import { useReviewRemoved } from '../../commands/defaultPlugins'
import { Sparkles } from 'lucide-react'
import { openReviewPicker, reviewUnavailableReason, tabForSession } from '../../utils/secondOpinionReview'

/** "Review with…" on a pull request (#5449): opens the second-opinion picker in the chat above the composer,
 * aimed at this PR. The review never gates merging; posting its findings to GitHub is a separate confirm. */
export function ReviewPRButton({ repository, number, sessionId, compact = false }: { repository?: string; number?: number; sessionId: string; compact?: boolean }) {
  const tabId = tabForSession(sessionId)
  const reviewRemoved = useReviewRemoved(tabId)
  if (reviewRemoved || !repository || !number || !tabId || reviewUnavailableReason(tabId)) return null
  return (
    <button
      type="button"
      data-testid="review-pr-open"
      className="inline-flex items-center gap-1 text-muted-foreground underline hover:text-foreground"
      title={`Ask another model to review PR #${number}`}
      onClick={() => openReviewPicker(tabId, { target: 'pr', pr: { repository, number } })}
    >
      <Sparkles className="h-3 w-3" aria-hidden="true" />{compact ? 'Review…' : 'Review with…'}
    </button>
  )
}
