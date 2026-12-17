import { memo, useEffect, useMemo, useState } from 'react'
import { CheckCheck, Loader2, MessageSquare } from 'lucide-react'
import { useChatStore } from '../../stores/useChatStore'
import {
  deliverDiffReviewBatch,
  loadReviewThreads,
  reviewThreadAction,
  selectDiffReviewBatch,
  selectReviewThreads,
  useDiffReviewBatchStore,
  type ReviewThread,
} from '../../stores/useDiffReviewBatchStore'
import { useWorkspaceGitStore } from '../../stores/useWorkspaceGitStore'
import type { GitRepo } from '../../services/workspaceGit'
import { diffReviewBatchKey } from '../../utils/diffReviewBatch'
import { openChatFiles } from '../workspace/chatFileNavigation'
import { ChangesCommit } from '../workspace/ChangesCommit'

const plural = (n: number, word: string) => `${n} ${word}${n === 1 ? '' : 's'}`

/** The repository a finished review is about: the one most threads name,
 * else the only one with uncommitted files. */
export function reviewShipRepo(threads: ReviewThread[], repos: GitRepo[]): GitRepo | null {
  const counts = new Map<string, number>()
  for (const thread of threads) if (thread.repo_root !== undefined) counts.set(thread.repo_root, (counts.get(thread.repo_root) ?? 0) + 1)
  const named = [...counts.entries()].sort((a, b) => b[1] - a[1]).map(([root]) => repos.find(repo => repo.root === root)).find(Boolean)
  if (named) return named.files.length > 0 ? named : null
  const changed = repos.filter(repo => repo.files.length > 0)
  return changed.length === 1 ? changed[0] : null
}

/** What the chip shows for a chat's review (#5302). */
const SHIP_WINDOW_MS = 12 * 60 * 60 * 1000

export function reviewChipState(drafts: number, threads: ReviewThread[], now = Date.now()): 'drafts' | 'open' | 'done' | 'none' {
  if (drafts > 0) return 'drafts'
  if (threads.some(thread => thread.state === 'sent' || thread.state === 'addressed' || thread.state === 'replied')) return 'open'
  // A review finished long ago no longer offers to ship whatever is uncommitted now.
  const last = Math.max(0, ...threads.map(thread => Date.parse(thread.updated_at) || 0))
  return threads.length > 0 && now - last < SHIP_WINDOW_MS ? 'done' : 'none'
}

/** Above the message box: review comments not sent yet; once sent, how many
 * are open or addressed (Resolve addressed); once all are resolved and the
 * repository has uncommitted files, Commit (ready to ship). */
export const ComposerReviewChip = memo(function ComposerReviewChip({ tabId, sessionId, workspacePath = '', canSend = true }: { tabId: string; sessionId: string; workspacePath?: string; canSend?: boolean }) {
  const batch = useDiffReviewBatchStore(selectDiffReviewBatch(diffReviewBatchKey(tabId, sessionId)))
  const threads = useDiffReviewBatchStore(selectReviewThreads(sessionId))
  const canReview = useDiffReviewBatchStore(state => Boolean(state.sessions[sessionId]?.canReview))
  const threadsWorkspace = useDiffReviewBatchStore(state => state.sessions[sessionId]?.workspacePath || '')
  const isStreaming = useChatStore(state => Boolean(state.chatTabs[tabId]?.isStreaming))
  const gitWorkspace = useWorkspaceGitStore(state => state.workspacePath)
  const repos = useWorkspaceGitStore(state => state.repos)
  const [busy, setBusy] = useState<'send' | 'composer' | 'resolve' | null>(null)
  const [error, setError] = useState('')
  const [shipDismissed, setShipDismissed] = useState('')
  const project = workspacePath || threadsWorkspace

  useEffect(() => {
    setBusy(null)
    setError('')
    setShipDismissed('')
  }, [tabId, sessionId])

  useEffect(() => {
    if (workspacePath) void loadReviewThreads(tabId, sessionId, workspacePath)
  }, [tabId, sessionId, workspacePath])

  const count = batch.comments.length
  const state = reviewChipState(count, threads)
  const addressed = useMemo(() => threads.filter(thread => thread.state === 'addressed').map(thread => thread.id), [threads])
  const open = threads.filter(thread => thread.state === 'sent' || thread.state === 'addressed' || thread.state === 'replied').length
  const asked = threads.filter(thread => thread.state === 'replied').length

  // Ready to ship reads the project's Git state; it never switches the side
  // panel to another project.
  useEffect(() => {
    if (state === 'done' && project && (!gitWorkspace || gitWorkspace === project)) void useWorkspaceGitStore.getState().refresh(project).catch(() => {})
  }, [state, project, gitWorkspace])
  const shipRepo = state === 'done' && canReview && gitWorkspace === project ? reviewShipRepo(threads, repos) : null
  const shipKey = `${sessionId}:${threads.length}:${shipRepo?.root ?? ''}:${shipRepo?.files.length ?? 0}`

  if (state === 'none' || (state === 'done' && (!shipRepo || shipDismissed === shipKey))) return null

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
  const resolveAddressed = async () => {
    if (busy || addressed.length === 0) return
    setBusy('resolve'); setError('')
    try { await reviewThreadAction(sessionId, 'resolve', addressed) } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not resolve these comments. Try again.')
    } finally { setBusy(null) }
  }

  if (state === 'done' && shipRepo) {
    return <div role="group" aria-label="Review done" data-testid="composer-review-ship" className="mx-3 mb-1.5 rounded-lg border border-success/35 bg-success/10 px-2.5 py-1.5 text-xs">
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
        <CheckCheck className="h-3.5 w-3.5 shrink-0 text-success" aria-hidden="true" />
        <span className="font-medium text-foreground">All {plural(threads.length, 'comment')} done</span>
        <span className="text-muted-foreground">· {plural(shipRepo.files.length, 'file')} not committed{shipRepo.branch ? ` on ${shipRepo.branch}` : ''}</span>
        <button type="button" onClick={() => setShipDismissed(shipKey)} className="rounded px-2 py-0.5 text-muted-foreground hover:bg-muted hover:text-foreground">Not now</button>
        <ChangesCommit workspacePath={project} repo={shipRepo} onDone={() => { void useWorkspaceGitStore.getState().refresh(project).catch(() => {}) }} />
      </div>
    </div>
  }

  if (state === 'open') {
    return <div role="group" aria-label="Review in progress" data-testid="composer-review-chip" className="mx-3 mb-1.5 rounded-lg border border-border bg-card px-2.5 py-1.5 text-xs">
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
        <MessageSquare className="h-3.5 w-3.5 shrink-0 text-primary" aria-hidden="true" />
        <span className="font-medium text-foreground">Review · {open} open</span>
        {addressed.length > 0 && <span className="text-success">· {addressed.length} addressed</span>}
        {asked > 0 && <span className="text-warning">· {asked} asked you</span>}
        <span className="ml-auto flex items-center gap-1">
          <button type="button" onClick={() => openChatFiles(sessionId)} className="rounded px-2 py-0.5 text-muted-foreground hover:bg-muted hover:text-foreground">Show</button>
          {canReview && addressed.length > 0 && <button type="button" disabled={!!busy} onClick={() => void resolveAddressed()} className="inline-flex items-center gap-1 rounded bg-primary px-2.5 py-0.5 font-medium text-primary-foreground hover:bg-primary/90 disabled:opacity-50">
            {busy === 'resolve' && <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />}
            Resolve addressed
          </button>}
        </span>
      </div>
      {error && <p role="alert" className="mt-1 text-destructive">{error}</p>}
    </div>
  }

  const files = new Set(batch.comments.map(comment => comment.filePath)).size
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
})
