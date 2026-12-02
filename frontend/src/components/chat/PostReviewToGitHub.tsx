import { useEffect, useState } from 'react'
import { AlertTriangle, ExternalLink, Github, Loader2 } from 'lucide-react'
import api from '../../services/api'
import { reviewEndpoint } from '../workspace/chatFileReviewData'
import { openProjectIntegrations } from '../../utils/projectIntegrationNavigation'
import {
  buildPRReviewPost,
  defaultPRReviewSummary,
  markReviewPosted,
  parseFindingLocation,
  reviewSessionId,
  type PRReviewEvent,
  type ReviewItem,
} from '../../utils/secondOpinionReview'

const buttonClass = 'rounded-md border border-border bg-background px-2.5 py-1 text-xs font-medium text-foreground hover:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50'
const primaryButtonClass = 'rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground hover:bg-primary/90 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50'

type Account = { state: 'loading' } | { state: 'ready'; login: string } | { state: 'connect' } | { state: 'error'; message: string }

function errorMessage(cause: unknown, fallback: string): string {
  const detail = (cause as { response?: { data?: { error?: string | { message?: string }; message?: string } } })?.response?.data
  const error = detail?.error
  return (typeof error === 'string' ? error : error?.message) || detail?.message || fallback
}

/** Confirm sheet for posting a PR review's chosen findings to GitHub (#5449). The person confirms every post:
 * Comment or Request changes (never Approve), an editable summary, and which findings land as line comments. */
export function PostReviewToGitHub({ tabId, item, workspacePath, onBack }: { tabId: string; item: ReviewItem; workspacePath: string; onBack: () => void }) {
  const [event, setEvent] = useState<PRReviewEvent>('COMMENT')
  const [summary, setSummary] = useState(() => defaultPRReviewSummary(item))
  const [account, setAccount] = useState<Account>({ state: 'loading' })
  const [posting, setPosting] = useState(false)
  const [failure, setFailure] = useState('')
  const sessionId = reviewSessionId(tabId)
  const pr = item.pr

  useEffect(() => {
    if (!pr || !sessionId) return
    const controller = new AbortController()
    void api.get<{ post_as?: string }>(reviewEndpoint, { params: { workspace_path: workspacePath, session_id: sessionId, op: 'pull_request', repository: pr.repository, number: pr.number }, signal: controller.signal })
      .then(({ data }) => { if (!controller.signal.aborted) setAccount(data.post_as ? { state: 'ready', login: data.post_as } : { state: 'error', message: 'Only people who can run this chat can post its review.' }) })
      .catch((cause: unknown) => {
        if (controller.signal.aborted) return
        const status = (cause as { response?: { status?: number } })?.response?.status
        setAccount(status === 409 ? { state: 'connect' } : { state: 'error', message: errorMessage(cause, 'Could not check this pull request on GitHub.') })
      })
    return () => controller.abort()
  }, [pr, sessionId, workspacePath])

  const chosen = item.structured ? item.findings.filter(f => f.checked) : []
  const onLines = chosen.filter(f => parseFindingLocation(f.where)).length
  const count = item.structured ? chosen.length : 0
  if (!pr) return null

  const post = async () => {
    const payload = buildPRReviewPost(item, summary, event)
    if (!payload || !sessionId) return
    setPosting(true)
    setFailure('')
    try {
      const { data } = await api.post<{ url: string; event: string; line_comments: number; in_summary: number; posted_as?: string }>(reviewEndpoint, payload, { params: { workspace_path: workspacePath, session_id: sessionId, op: 'post_pr_review' } })
      markReviewPosted(tabId, item.id, { url: data.url, event: data.event, lineComments: data.line_comments, inSummary: data.in_summary, postedAs: data.posted_as })
      onBack()
    } catch (cause) {
      setFailure(errorMessage(cause, 'GitHub did not take the review. Try again.'))
    } finally {
      setPosting(false)
    }
  }

  const title = count > 0
    ? `Post ${count} finding${count === 1 ? '' : 's'} as a review on PR #${pr.number}?`
    : `Post this review on PR #${pr.number}?`
  return (
    <div data-testid="post-review-github" className="min-h-0 flex-1 space-y-2 overflow-y-auto overscroll-contain px-3 pb-2 text-xs">
      <p className="font-semibold text-foreground">{title}</p>
      <p className="flex items-start gap-1.5 rounded-md border border-amber-500/40 bg-amber-500/10 px-2 py-1.5 text-amber-800 dark:text-amber-200">
        <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
        Everyone who can see {pr.repository} sees this review. Check it has no private details.
      </p>
      <fieldset className="flex flex-wrap items-center gap-3">
        <legend className="sr-only">Review type</legend>
        <label className="inline-flex items-center gap-1.5"><input type="radio" name={`review-event-${item.id}`} checked={event === 'COMMENT'} onChange={() => setEvent('COMMENT')} className="accent-primary" />Comment</label>
        <label className="inline-flex items-center gap-1.5"><input type="radio" name={`review-event-${item.id}`} checked={event === 'REQUEST_CHANGES'} onChange={() => setEvent('REQUEST_CHANGES')} className="accent-primary" />Request changes</label>
        <span className="text-muted-foreground">Never posted as an approval.</span>
      </fieldset>
      <label className="block">
        <span className="mb-1 block font-medium text-foreground">Summary</span>
        <textarea aria-label="Review summary" value={summary} onChange={e => setSummary(e.target.value)} rows={4}
          className="w-full rounded-md border border-border bg-background px-2 py-1.5 text-xs text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring" />
      </label>
      {count > 0 && <p className="text-muted-foreground">
        {onLines > 0 ? `${onLines} with a file and line become line comments` : 'None point at a line'}
        {count - onLines > 0 ? `; ${count - onLines} go in the summary` : ''}. A line outside the PR&apos;s diff also goes in the summary.
      </p>}
      {account.state === 'loading' && <p className="flex items-center gap-1.5 text-muted-foreground"><Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />Checking the GitHub connection…</p>}
      {account.state === 'ready' && <p className="text-muted-foreground">Posts as <strong className="text-foreground">{account.login}</strong> (this project&apos;s GitHub connection).</p>}
      {account.state === 'connect' && <p className="text-muted-foreground">No GitHub connection in this project. <button type="button" className="font-medium text-primary underline" onClick={() => openProjectIntegrations('github', sessionId)}>Connect GitHub to post</button></p>}
      {account.state === 'error' && <p className="text-destructive">{account.message}</p>}
      {failure && <p role="alert" className="text-destructive">{failure}</p>}
      <div className="flex flex-wrap items-center gap-1.5 pt-1">
        <button type="button" className={primaryButtonClass} disabled={account.state !== 'ready' || posting || (!summary.trim() && count === 0)} aria-busy={posting} onClick={() => void post()}>
          <span className="inline-flex items-center gap-1">{posting ? <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" /> : <Github className="h-3 w-3" aria-hidden="true" />}{posting ? 'Posting…' : 'Post review'}</span>
        </button>
        <button type="button" className={buttonClass} disabled={posting} onClick={onBack}>Back</button>
      </div>
    </div>
  )
}

/** "Posted on PR #N · View on GitHub" once a review went out. */
export function PostedReviewNote({ item }: { item: ReviewItem }) {
  if (!item.posted || !item.pr) return null
  const { posted } = item
  const kind = posted.event === 'REQUEST_CHANGES' ? 'Requested changes' : 'Posted'
  const parts = [posted.lineComments ? `${posted.lineComments} line comment${posted.lineComments === 1 ? '' : 's'}` : '', posted.inSummary ? `${posted.inSummary} in the summary` : ''].filter(Boolean).join(' · ')
  return (
    <p data-testid="post-review-done" className="flex flex-wrap items-center gap-1.5 px-3 pb-1.5 text-xs text-emerald-700 dark:text-emerald-400">
      <Github className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
      {kind} on PR #{item.pr.number}{parts ? ` · ${parts}` : ''}{posted.postedAs ? ` · as ${posted.postedAs}` : ''}
      {posted.url && <a className="inline-flex items-center gap-0.5 font-medium underline" href={posted.url} target="_blank" rel="noreferrer">View on GitHub<ExternalLink className="h-3 w-3" aria-hidden="true" /></a>}
    </p>
  )
}
