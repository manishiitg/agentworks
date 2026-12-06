import { lazy, Suspense, useEffect, useMemo, useState } from 'react'
import { ChevronRight, ExternalLink } from 'lucide-react'
import api from '../../services/api'
import { FileDiffIcon, GitPullRequestIcon } from '../icons/octicons'
import { PRWatcherControls } from './PRWatcherControls'
import { ReviewPRButton } from './ReviewPRButton'
import { openPullRequest, pullRequestClick } from '../workspace/chatFileNavigation'
import { reviewEndpoint } from '../workspace/chatFileReviewData'
import type { DiffLineAnchor, DiffLineSelection } from '../ui/DiffRenderer'
import { useChatStore } from '../../stores/useChatStore'
import {
  deliverDiffReviewBatch,
  selectDiffReviewBatch,
  useDiffReviewBatchStore,
} from '../../stores/useDiffReviewBatchStore'
import { diffReviewBatchKey, type DiffReviewComment } from '../../utils/diffReviewBatch'
import {
  FileCommentCountBadge,
  InlineDiffCommentCard,
  InlineDiffCommentEditor,
  type InlineDiffDraft,
} from '../workspace/DiffReviewBatch'
import type { ReplyFileGroup, ReplyLinkedPullRequest } from '../../utils/replyFileChanges'

const DiffRenderer = lazy(() => import('../ui/DiffRenderer'))

type PRFile = {
  path: string
  previous_path?: string
  status: string
  additions: number
  deletions: number
  patch?: string
}

type PRReviewDetails = {
  repository: string
  number: number
  url: string
  title: string
  head: string
  base: string
  additions: number
  deletions: number
  file_count: number
  status?: { state?: string }
  files: PRFile[]
  more_files?: boolean
  can_ask?: boolean
}

const plural = (n: number) => `${n} file${n === 1 ? '' : 's'}`

const statusLabel = (status: string) => {
  if (status === 'added') return 'added'
  if (status === 'removed') return 'deleted'
  if (status === 'renamed') return 'renamed'
  return ''
}

const errorText = (cause: unknown, fallback: string) => {
  const res = (cause as { response?: { data?: { error?: { message?: string }; message?: string } } })?.response?.data
  return res?.error?.message || res?.message || (cause instanceof Error ? cause.message : fallback)
}

function ReplyLinkedPullRequestCard({
  pr,
  sessionId,
  workspacePath,
}: {
  pr: ReplyLinkedPullRequest
  sessionId: string
  workspacePath: string
}) {
  const [expanded, setExpanded] = useState(false)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [details, setDetails] = useState<PRReviewDetails | null>(null)
  const [loadRevision, setLoadRevision] = useState(0)
  const [openFiles, setOpenFiles] = useState<ReadonlySet<string>>(() => new Set())
  const [inlineDraft, setInlineDraft] = useState<InlineDiffDraft | null>(null)

  const chatTabId = useChatStore(state => Object.values(state.chatTabs).find(tab => tab.sessionId === sessionId)?.tabId)
  const batchKey = chatTabId ? diffReviewBatchKey(chatTabId, sessionId) : ''
  const batch = useDiffReviewBatchStore(selectDiffReviewBatch(batchKey))
  const addComment = useDiffReviewBatchStore(state => state.addComment)
  const updateComment = useDiffReviewBatchStore(state => state.updateComment)
  const removeComment = useDiffReviewBatchStore(state => state.removeComment)

  const pendingByFile = useMemo(() => {
    const map = new Map<string, DiffReviewComment[]>()
    for (const comment of batch.comments) {
      const list = map.get(comment.filePath) ?? []
      list.push(comment)
      map.set(comment.filePath, list)
    }
    return map
  }, [batch.comments])

  const effectiveWorkspacePath = pr.workspace_path || workspacePath
  const canExpand = Boolean(effectiveWorkspacePath && sessionId)

  // Fetch PR files and patches only when the person expands the card.
  useEffect(() => {
    if (!expanded || !canExpand || details) return
    const controller = new AbortController()
    setLoading(true)
    setError('')
    void api
      .get<PRReviewDetails>(reviewEndpoint, {
        params: {
          workspace_path: effectiveWorkspacePath,
          session_id: sessionId,
          op: 'pull_request',
          repository: pr.repository,
          number: pr.number,
        },
        signal: controller.signal,
      })
      .then(({ data }) => {
        if (controller.signal.aborted) return
        setDetails(data)
        setLoading(false)
      })
      .catch((cause: unknown) => {
        if (controller.signal.aborted) return
        setError(errorText(cause, 'Could not load PR changes. Try again.'))
        setLoading(false)
      })
    return () => controller.abort()
  }, [expanded, canExpand, details, loadRevision, effectiveWorkspacePath, sessionId, pr.repository, pr.number])

  const toggleFile = (path: string) =>
    setOpenFiles(current => {
      const next = new Set(current)
      if (next.has(path)) next.delete(path)
      else next.add(path)
      return next
    })

  const fileCount = details ? details.file_count : typeof pr.files === 'number' && pr.files > 0 ? pr.files : undefined
  const additions = details ? details.additions : pr.additions
  const deletions = details ? details.deletions : pr.deletions
  const state = details?.status?.state || pr.state
  const hasCounts = typeof fileCount === 'number'
  const prScopeLabel = details
    ? `PR #${details.number} in ${details.repository}, branch ${details.head} → ${details.base}`
    : `PR #${pr.number} in ${pr.repository}`

  const handleLineAction = (filePath: string, sel: DiffLineSelection, event: { shiftKey: boolean }) => {
    setInlineDraft(current => {
      if (event.shiftKey && current && current.filePath === filePath && current.side === sel.side) {
        return { ...current, endLine: sel.line }
      }
      return {
        filePath,
        side: sel.side,
        startLine: sel.line,
        endLine: sel.line,
        snippet: sel.text,
      }
    })
  }

  const handleAddComment = (body: string) => {
    if (!inlineDraft || !batchKey) return
    addComment(batchKey, {
      filePath: inlineDraft.filePath,
      scopeLabel: prScopeLabel,
      side: inlineDraft.side,
      startLine: inlineDraft.startLine,
      endLine: inlineDraft.endLine,
      snippet: inlineDraft.snippet,
      body,
    })
    setInlineDraft(null)
  }

  const handleSendNow = async (body: string) => {
    if (!inlineDraft || !chatTabId) return
    await deliverDiffReviewBatch({
      tabId: chatTabId,
      sessionId,
      comments: [
        {
          id: `now-${Date.now()}`,
          filePath: inlineDraft.filePath,
          scopeLabel: prScopeLabel,
          side: inlineDraft.side,
          startLine: inlineDraft.startLine,
          endLine: inlineDraft.endLine,
          snippet: inlineDraft.snippet,
          body,
          createdAt: Date.now(),
        },
      ],
      mode: 'send',
      clearAfter: false,
    })
    setInlineDraft(null)
  }

  const renderFileExtras = (filePath: string) => (anchor: DiffLineAnchor) => {
    if (!chatTabId) return null
    const filePending = pendingByFile.get(filePath) ?? []
    const anchored = filePending.filter(c => c.side === anchor.side && c.endLine === anchor.line)
    const showDraft = Boolean(
      inlineDraft &&
        inlineDraft.filePath === filePath &&
        inlineDraft.side === anchor.side &&
        Math.max(inlineDraft.startLine, inlineDraft.endLine) === anchor.line,
    )
    if (anchored.length === 0 && !showDraft) return null
    return (
      <>
        {anchored.length > 0 && (
          <div className="space-y-1.5 border-y border-border bg-card p-2">
            {anchored.map(item => (
              <InlineDiffCommentCard
                key={item.id}
                comment={item}
                onUpdate={nextBody => updateComment(batchKey, item.id, nextBody)}
                onRemove={() => removeComment(batchKey, item.id)}
              />
            ))}
          </div>
        )}
        {showDraft && inlineDraft && (
          <InlineDiffCommentEditor
            draft={inlineDraft}
            batchCount={batch.comments.length}
            canSend={details?.can_ask !== false}
            onAdd={handleAddComment}
            onSendNow={details?.can_ask !== false ? handleSendNow : undefined}
            onCancel={() => setInlineDraft(null)}
          />
        )}
      </>
    )
  }

  return (
    <section
      data-testid="reply-pr-changes"
      data-pr={`${pr.repository}#${pr.number}`}
      data-files={hasCounts ? String(fileCount) : undefined}
      className="reply-file-toolbar my-2 rounded-md border border-border px-2.5 py-1 text-xs"
      aria-label={`Changes in PR #${pr.number}`}
    >
      <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
        {canExpand ? (
          <button
            type="button"
            aria-expanded={expanded}
            aria-label={hasCounts ? `Show ${plural(fileCount)} in PR #${pr.number}` : `Show file changes in PR #${pr.number}`}
            onClick={() => setExpanded(value => !value)}
            className="flex shrink-0 items-center gap-1.5 whitespace-nowrap text-left font-medium text-muted-foreground hover:text-foreground [&_svg]:h-3.5 [&_svg]:w-3.5"
          >
            <ChevronRight className={`!h-3 !w-3 shrink-0 transition-transform ${expanded ? 'rotate-90' : ''}`} aria-hidden="true" />
            <FileDiffIcon />
            <span>{hasCounts ? plural(fileCount) : 'Changes'}</span>
            {hasCounts && typeof additions === 'number' && typeof deletions === 'number' && (
              <span className="reply-toolbar-line-counts font-normal">
                <span className="text-diff-add">+{additions}</span>{' '}
                <span className="text-diff-del">−{deletions}</span>
              </span>
            )}
          </button>
        ) : (
          <span className="flex shrink-0 items-center gap-1.5 whitespace-nowrap font-medium text-muted-foreground [&_svg]:h-3.5 [&_svg]:w-3.5">
            <FileDiffIcon />
            <span>{hasCounts ? plural(fileCount) : 'Changes'}</span>
          </span>
        )}
        <a
          className="inline-flex min-w-0 items-center gap-1 text-muted-foreground underline hover:text-foreground"
          href={pr.url}
          target="_blank"
          rel="noreferrer"
          title={details?.title || pr.title || `PR #${pr.number}`}
          onClick={pullRequestClick(sessionId, pr.repository, pr.number)}
        >
          <GitPullRequestIcon className="h-3.5 w-3.5 shrink-0" />
          <span className="truncate">
            PR #{pr.number}{state === 'open' ? '' : ` ${state}`} · {pr.repository}
          </span>
        </a>
        <div className="ml-auto flex shrink-0 items-center gap-x-3 text-muted-foreground">
          <PRWatcherControls compact group={{ root: '', github_repo: pr.repository, pr: { number: pr.number, url: pr.url, state } }} sessionId={sessionId} />
          <ReviewPRButton compact repository={pr.repository} number={pr.number} sessionId={sessionId} />
        </div>
      </div>
      {expanded && (
        <div className="mt-1 border-t border-border pt-1" data-testid="reply-pr-inline-diffs">
          {loading && <p className="px-1 py-1 text-muted-foreground">Loading PR changes…</p>}
          {!loading && error && (
            <div className="flex flex-wrap items-center gap-x-3 gap-y-1 px-1 py-1 text-muted-foreground">
              <span>{error}</span>
              <button type="button" className="underline hover:text-foreground" onClick={() => setLoadRevision(n => n + 1)}>Try again</button>
              <a className="inline-flex items-center gap-0.5 underline hover:text-foreground" href={pr.url} target="_blank" rel="noreferrer">
                GitHub<ExternalLink className="h-3 w-3" />
              </a>
            </div>
          )}
          {!loading && !error && details && (
            <>
              <div className="mb-1 flex flex-wrap items-center gap-x-2 gap-y-0.5 px-1 text-muted-foreground">
                {details.title && (
                  <span className="min-w-0 truncate font-medium text-foreground" title={details.title}>
                    {details.title}
                  </span>
                )}
                {details.head && details.base && (
                  <span className="shrink-0 font-mono text-[11px]">
                    {details.head} → {details.base}
                  </span>
                )}
                <button
                  type="button"
                  className="ml-auto shrink-0 underline hover:text-foreground"
                  onClick={() => openPullRequest(sessionId, pr.repository, pr.number)}
                >
                  Open PR
                </button>
              </div>
              {details.files.length === 0 ? (
                <p className="px-1 py-0.5 text-muted-foreground">No file changes in this pull request.</p>
              ) : (
                details.files.map(file => {
                  const isOpen = openFiles.has(file.path)
                  const label = statusLabel(file.status)
                  const pendingCount = (pendingByFile.get(file.path) ?? []).length
                  return (
                    <div key={file.path}>
                      <button
                        type="button"
                        aria-expanded={isOpen}
                        onClick={() => toggleFile(file.path)}
                        className="flex w-full min-w-0 items-center gap-1.5 rounded px-1 py-0.5 text-left hover:bg-muted"
                      >
                        <ChevronRight className={`h-3 w-3 shrink-0 text-muted-foreground transition-transform ${isOpen ? 'rotate-90' : ''}`} aria-hidden="true" />
                        <span
                          className="min-w-0 flex-1 truncate font-mono"
                          title={file.previous_path ? `${file.previous_path} → ${file.path}` : file.path}
                        >
                          {file.path}
                        </span>
                        {label && <span className="shrink-0 text-muted-foreground">{label}</span>}
                        <FileCommentCountBadge count={pendingCount} />
                        <span className="shrink-0" aria-label={`${file.additions} lines added, ${file.deletions} lines removed`}>
                          <span className="text-diff-add">+{file.additions}</span>{' '}
                          <span className="text-diff-del">−{file.deletions}</span>
                        </span>
                      </button>
                      {isOpen && (
                        <div className="my-1 max-h-[480px] overflow-auto rounded border border-border">
                          {file.patch ? (
                            <Suspense fallback={<p className="p-2 text-muted-foreground">Loading…</p>}>
                              <DiffRenderer
                                content={`--- a/${file.previous_path || file.path}\n+++ b/${file.path}\n${file.patch}`}
                                onLineAction={chatTabId ? (sel, event) => handleLineAction(file.path, sel, event) : undefined}
                                selectedRange={
                                  inlineDraft?.filePath === file.path
                                    ? { side: inlineDraft.side, startLine: inlineDraft.startLine, endLine: inlineDraft.endLine }
                                    : null
                                }
                                renderLineExtras={chatTabId ? renderFileExtras(file.path) : undefined}
                                showCommentHint={Boolean(chatTabId)}
                              />
                            </Suspense>
                          ) : (
                            <p className="p-2 text-muted-foreground">
                              No text diff to show here{file.status === 'removed' ? '' : '; open it on GitHub'}.
                            </p>
                          )}
                        </div>
                      )}
                    </div>
                  )
                })
              )}
              {details.more_files && (
                <div className="mt-1 px-1 text-muted-foreground">
                  More files not shown —{' '}
                  <button
                    type="button"
                    className="underline hover:text-foreground"
                    onClick={() => openPullRequest(sessionId, pr.repository, pr.number)}
                  >
                    Open full PR
                  </button>
                </div>
              )}
            </>
          )}
        </div>
      )}
    </section>
  )
}

// Pull requests the server linked to this reply's turn (its tool calls opened
// or pushed to them), shown as an expandable changes card even when the reply
// has no local snapshot card (for example worktree PRs cleaned up in the same
// turn). A PR whose repository and branch the reply's file card already covers
// with changed files is left to that card.
export function ReplyLinkedPullRequests({
  pullRequests,
  sessionId,
  workspacePath = '',
  cardGroups,
}: {
  pullRequests: ReplyLinkedPullRequest[]
  sessionId: string
  workspacePath?: string
  cardGroups?: ReplyFileGroup[]
}) {
  const covered = (pr: ReplyLinkedPullRequest) =>
    !!pr.branch &&
    !!cardGroups?.some(
      group =>
        (group.total_files > 0 || group.files.length > 0) &&
        group.branch === pr.branch &&
        group.github_repo?.toLowerCase() === pr.repository.toLowerCase(),
    )
  const shown = pullRequests.filter(pr => pr.number && pr.url && !covered(pr))
  if (!shown.length) return null
  return (
    <div aria-label="Pull requests from this turn">
      {shown.map(pr => (
        <ReplyLinkedPullRequestCard
          key={`${pr.repository}#${pr.number}`}
          pr={pr}
          sessionId={sessionId}
          workspacePath={workspacePath}
        />
      ))}
    </div>
  )
}
