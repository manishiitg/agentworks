import { openProjectIntegrations } from '../../utils/projectIntegrationNavigation'
import { githubConnectionChanged } from '../../utils/githubConnectionEvents'
import { ProjectChangesPanel } from './ProjectChangesPanel'
import { ReplyFileActions, ReplyFileChanges } from '../chat/ReplyFileChanges'
import { pullRequestClick } from './chatFileNavigation'
import { PRWatcherControls } from '../chat/PRWatcherControls'
import type { ReplyCardAction, ReplyFileChangesRef, ReplyFileGroup } from '../../utils/replyFileChanges'
import { useEffect, useMemo, useState, type ReactNode } from 'react'
import { AlertTriangle, ChevronDown, ChevronLeft, ChevronRight, History, Info, PanelLeft, RefreshCw } from 'lucide-react'
import { HideTestsSwitch } from './HideTestsSwitch'
import { chatFileDragProps } from '../../utils/chatFileDrag'
import { isTestPath, useHideTests } from '../../utils/hideTests'
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from '../ui/tooltip'
import { gitActionError, workspaceGitApi, type GitRepo, type VersionHistoryStatus } from '../../services/workspaceGit'
import { GitReview, type Scope as GitScope } from './GitReview'
import { VersionHistoryPanel } from './VersionHistoryPanel'
import { WorkspaceViewHeader } from '../workflow/WorkspaceViewHeader'
import { shownFilePath } from '../../utils/replyFileChanges'
import api from '../../services/api'
import { ReplyFileViewer } from './ReplyFileViewer'
import { reviewEndpoint as endpoint, useReviewRevision, type ReviewResult as Result, type ReviewHistory, type FileChange as Change } from './chatFileReviewData'
import { useLiveRefetch } from '../../hooks/useLiveRefetch'
import type { DiffLineAnchor } from '../ui/DiffRenderer'
import { selectDiffReviewBatch, useDiffReviewBatchStore } from '../../stores/useDiffReviewBatchStore'
import { diffReviewBatchKey, type DiffReviewComment } from '../../utils/diffReviewBatch'
import { DiffReviewBatchTray, FileCommentCountBadge } from './DiffReviewBatch'

// Older replies' saved copies are cleared to save space; name the message the comparison starts from.
const startedFrom = (message?: { text: string; at?: string }) => {
  if (!message?.text) return ' since the oldest reply still saved'
  const at = message.at ? new Date(message.at).toLocaleString(undefined, { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' }) : ''
  return ` since your message “${message.text}”${at ? ` (${at})` : ''}. Earlier changes are no longer saved.`
}

const iconButton = 'rounded p-1 text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'

type ReviewProps = { inCard?: boolean; projectHistory?: boolean; initialCheckoutId?: string; initialRepoRoot?: string; initialScope?: GitScope; initialHistoryTab?: 'unsaved' | 'history' | 'backup'; projectDisplayName?: string; developerToolsActive?: boolean; onSwitchDeveloperMode?: (mode: 'on' | 'off') => Promise<unknown>; toolbar?: ReactNode; reply?: ReplyFileChangesRef; allChat?: boolean; outsideGit?: boolean; workspacePath: string; sessionId: string; tabId: string; onBrowse: () => void; onAsk?: (message: string) => void | Promise<unknown> }

/** Mounted with an account/server/chat key by its owner. A folder holding Git
 * repositories is reviewed with Git (Not committed or Branch), or
 * with simple Version history when turned on for a non-git project (#4941);
 * any other folder keeps "Changes in this chat" plus an opt-in Version history banner. */
export function ChatFileReview(props: ReviewProps) {
  if (props.projectHistory) return <ProjectChangesPanel {...props} />
  return <CheckoutFileReview {...props} />
}

function VersionHistoryOptInBanner({
  workspacePath,
  status,
  onEnabled,
}: {
  workspacePath: string
  status: VersionHistoryStatus
  onEnabled: (next: VersionHistoryStatus) => void
}) {
  const [busy, setBusy] = useState(false)
  const [showDetails, setShowDetails] = useState(false)
  const [error, setError] = useState('')

  if (status.state === 'blocked') {
    return (
      <div data-testid="vh-safety-guard-banner" className="mx-2.5 mt-2 rounded-lg border border-amber-500/40 bg-amber-500/10 p-2.5 text-xs">
        <div className="flex flex-wrap items-center gap-1.5 font-medium">
          <span>Backup &amp; history unavailable for {status.folder_name}</span>
          <span className="rounded-full bg-amber-500/20 px-2 py-0.5 text-[10px] text-amber-700 dark:text-amber-300">Safety check</span>
        </div>
        <p className="mt-1 text-[11.5px] text-muted-foreground">{status.blocked_reason}</p>
      </div>
    )
  }

  if (status.state !== 'off' || !status.can_write) return null

  const turnOn = async () => {
    setBusy(true)
    setError('')
    try {
      const result = await workspaceGitApi.versionHistoryInit(workspacePath)
      if (result.version_history) onEnabled(result.version_history)
    } catch (cause) {
      setError(gitActionError(cause))
    } finally {
      setBusy(false)
    }
  }

  return (
    <div data-testid="vh-optin-banner" className="mx-2.5 mt-2 rounded-lg border border-primary/30 bg-primary/5 p-2.5 text-xs">
      <div className="flex flex-wrap items-center gap-1.5 font-medium">
        <span>Turn on Backup &amp; history</span>
        <span className="rounded-full bg-primary/15 px-2 py-0.5 text-[10px] text-primary">Optional backup</span>
      </div>
      <p className="mt-1 text-[11.5px] text-muted-foreground">
        Save restore points of your project files across chats so you can see what changed, undo back to any version, and optionally back up privately online.
      </p>
      <div className="mt-2 flex flex-wrap items-center gap-1.5">
        <button
          type="button"
          data-testid="vh-optin-turn-on"
          disabled={busy}
          onClick={() => void turnOn()}
          className="rounded-md bg-primary px-2.5 py-1 text-[11px] font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
        >
          {busy ? 'Turning on…' : 'Turn on Backup & history'}
        </button>
        <button
          type="button"
          onClick={() => setShowDetails(open => !open)}
          className="rounded-md border border-border bg-background px-2 py-1 text-[11px] hover:bg-muted"
        >
          {showDetails ? 'Hide details' : 'How it works'}
        </button>
      </div>
      {showDetails && (
        <ul className="mt-2 list-disc space-y-0.5 pl-4 text-[11px] text-muted-foreground">
          <li>Saves lightweight snapshots inside this project folder (no cloud account required unless you turn on Private online backup).</li>
          <li>Automatically skips secrets (<code>.env</code>), temporary files, and large files over 25 MB.</li>
          <li>Never modifies files outside this project folder.</li>
        </ul>
      )}
      {error && <p role="alert" className="mt-1.5 text-[11px] text-destructive">{error}</p>}
    </div>
  )
}

function CheckoutFileReview(props: ReviewProps) {
  const [repos, setRepos] = useState<GitRepo[] | null>(null)
  const [recentRepos, setRecentRepos] = useState<string[]>([])
  const [vhStatus, setVhStatus] = useState<VersionHistoryStatus | null>(null)
  const [revision, setRevision] = useState(0)
  const [vhBannerOpen, setVhBannerOpen] = useState(false)
  useEffect(() => {
    let live = true
    if (props.outsideGit || props.reply) { setRepos([]); setRecentRepos([]); setVhStatus(null); return }
    void Promise.all([
      workspaceGitApi.status(props.workspacePath),
      api.get<ReviewHistory>(endpoint, { params: { workspace_path: props.workspacePath, session_id: props.sessionId, op: 'snapshots' } })
        .then(({ data }) => data.recent_repos ?? []).catch(() => [] as string[]),
      workspaceGitApi.versionHistoryStatus(props.workspacePath).catch(() => null),
    ]).then(([found, recent, vh]) => { if (live) { setRecentRepos(recent); setRepos(found); setVhStatus(vh) } })
      .catch(() => { if (live) setRepos(current => current ?? []) })
    return () => { live = false }
  }, [props.workspacePath, props.sessionId, revision, props.outsideGit, props.reply?.snapshotId])
  if (props.reply) return <SnapshotReview {...props} />
  if (!repos) return <section className="flex h-full min-h-0 flex-col" aria-label="Review changes">
    <p className="p-3 text-sm text-muted-foreground">Loading…</p>
  </section>

  const rootRepo = repos.find(r => r.root === '')
  if (vhStatus?.state === 'simple' && rootRepo && !props.outsideGit && !props.developerToolsActive) {
    return (
      <VersionHistoryPanel
        workspacePath={props.workspacePath}
        projectDisplayName={props.projectDisplayName}
        sessionId={props.sessionId}
        tabId={props.tabId}
        repo={rootRepo}
        status={vhStatus}
        initialTab={props.initialHistoryTab}
        onStatusChange={next => {
          setVhStatus(next)
          if (next.state !== 'simple') setRevision(v => v + 1)
        }}
        onSwitchToDeveloperMode={props.onSwitchDeveloperMode ? () => props.onSwitchDeveloperMode!('on') : undefined}
        onRefresh={() => setRevision(value => value + 1)}
        onBrowse={props.onBrowse}
        renderChat={bar => <SnapshotReview {...props} allChat bar={bar} />}
      />
    )
  }

  const switchToSimple = (vhStatus?.has_history_config || vhStatus?.state === 'simple') && vhStatus.can_write
    ? async () => {
        const res = await workspaceGitApi.versionHistorySettings(props.workspacePath, { mode: 'simple' })
        if (res.version_history) setVhStatus(res.version_history)
        if (props.onSwitchDeveloperMode && props.developerToolsActive) {
          await props.onSwitchDeveloperMode('off')
        }
        setRevision(value => value + 1)
      }
    : undefined

  const canShowVhOptIn = Boolean(
    vhStatus &&
      !props.outsideGit &&
      (vhStatus.state === 'blocked' || (vhStatus.state === 'off' && vhStatus.can_write)),
  )
  const vhHeaderToggle = canShowVhOptIn && vhStatus ? (
    <button
      type="button"
      data-testid="vh-optin-toggle"
      aria-expanded={vhBannerOpen}
      onClick={() => setVhBannerOpen(open => !open)}
      title="Save restore points and optional private online backup"
      className={`inline-flex items-center gap-1 rounded-md border px-2 py-0.5 text-[11px] font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring ${
        vhBannerOpen
          ? 'border-primary/40 bg-primary/10 text-primary'
          : 'border-border bg-background text-muted-foreground hover:bg-muted hover:text-foreground'
      }`}
    >
      <History className="h-3 w-3 shrink-0" aria-hidden="true" />
      <span>Backup &amp; history · {vhStatus.state === 'blocked' ? 'Unavailable' : 'Off'}</span>
      <ChevronDown className={`h-3 w-3 shrink-0 transition-transform ${vhBannerOpen ? 'rotate-180' : ''}`} aria-hidden="true" />
    </button>
  ) : null

  // The Changes tab always has the same bar (Not committed · Branch, Commit); git decides (owner, 2 Dec).
  return repos.length && !props.outsideGit
    ? <GitReview initialRepoRoot={props.initialRepoRoot} initialScope={props.initialScope} workspacePath={props.workspacePath} sessionId={props.sessionId} tabId={props.tabId} repos={repos} recentRepos={recentRepos} onRefresh={() => setRevision(value => value + 1)} onBrowse={props.onBrowse} onAsk={props.onAsk} onSwitchToSimpleHistory={switchToSimple} />
    : <SnapshotReview
        {...props}
        headerExtra={vhHeaderToggle}
        toolbar={canShowVhOptIn && vhBannerOpen && vhStatus ? <VersionHistoryOptInBanner workspacePath={props.workspacePath} status={vhStatus} onEnabled={next => { setVhBannerOpen(false); setVhStatus(next); setRevision(value => value + 1) }} /> : props.toolbar}
      />
}

/** All requests and sends stay with that chat; the server resolves and
 * authorizes its saved boundaries. */
function SnapshotReview({ inCard = false, reply, allChat = false, outsideGit = false, workspacePath, sessionId, tabId, onBrowse, bar, toolbar, headerExtra }: ReviewProps & { bar?: ReactNode; headerExtra?: ReactNode }) {
  const reviewId = ''
  const [result, setResult] = useState<Result | null>(null)
  const [revision, refresh] = useReviewRevision()
  const [error, setError] = useState('')
  const [selectedKey, setSelectedKey] = useState('')
  const [railOpen, setRailOpen] = useState(true)
  const [highlightedLine, setHighlightedLine] = useState<DiffLineAnchor | null>(null)
  const [pullRequests, setPullRequests] = useState<ReplyFileGroup[]>([])
  const [canEdit, setCanEdit] = useState(false)
  const [actions, setActions] = useState<ReplyCardAction[]>([])
  const [loadingMore, setLoadingMore] = useState(false)
  const [chatStatusRevision, setChatStatusRevision] = useState(0)

  const batch = useDiffReviewBatchStore(selectDiffReviewBatch(diffReviewBatchKey(tabId, sessionId)))
  const commentCountByFile = useMemo(() => {
    const counts = new Map<string, number>()
    for (const c of batch.comments) {
      counts.set(c.filePath, (counts.get(c.filePath) ?? 0) + 1)
    }
    return counts
  }, [batch.comments])

  useEffect(() => { window.addEventListener(githubConnectionChanged, refresh); return () => window.removeEventListener(githubConnectionChanged, refresh) }, [refresh])
  useLiveRefetch(() => setChatStatusRevision(value => value + 1), { kinds: ['crew_panel'], fallbackMs: 0, safetyMs: 0, minIntervalMs: 1000, enabled: !outsideGit && !reply })
  const baseline = (reply || allChat) ? 'start' : result?.history.baseline_snapshot_id
  const groupParams: Record<string, string> = reply ? { snapshot_id: reply.snapshotId, ...(reply.historyScope ? { history_scope: reply.historyScope } : {}), ...(reply.checkoutId ? { checkout_id: reply.checkoutId } : {}) } : outsideGit ? { group_kind: 'crew_files' } : {}
  const params = { ...groupParams, workspace_path: workspacePath, session_id: sessionId, review_id: reviewId, baseline_snapshot_id: baseline }
  useEffect(() => {
    if (outsideGit || reply) {
      setPullRequests([])
      setCanEdit(false)
      return
    }
    const controller = new AbortController()
    void api.get<{ groups?: ReplyFileGroup[]; can_edit?: boolean }>(endpoint, { params: { workspace_path: workspacePath, session_id: sessionId, op: 'chat_status' }, signal: controller.signal })
      .then(({ data }) => { if (!controller.signal.aborted) { setPullRequests((data.groups ?? []).filter(group => group.kind === 'repo' && (!!group.pr?.number || group.pr?.state === 'connect_github' || group.pr?.state === 'unavailable'))); setCanEdit(data.can_edit === true) } })
      .catch(() => { /* The saved comparison loads independently of GitHub status. */ })
    return () => controller.abort()
  }, [workspacePath, sessionId, revision, chatStatusRevision, outsideGit, reply])
  useEffect(() => {
    const controller = new AbortController()
    setResult(null); setError('')
    void api.get<Result>(endpoint, { params: { ...groupParams, workspace_path: workspacePath, session_id: sessionId, review_id: reviewId, op: 'snapshot_compare', ...((reply || allChat) ? { baseline_snapshot_id: 'start' } : {}) }, signal: controller.signal })
      .then(({ data }) => { if (!controller.signal.aborted) setResult(data) })
      .catch(() => { if (!controller.signal.aborted) setError('Could not load this saved comparison. Refresh and try again.') })
    return () => controller.abort()
  }, [workspacePath, sessionId, reviewId, revision, outsideGit, allChat, reply?.snapshotId, reply?.historyScope, reply?.checkoutId])
  const through = reply?.snapshotId || result?.history.last_snapshot_id
  useEffect(() => {
    setActions([])
    if (reply || !through || !result?.comparison) return
    const controller = new AbortController()
    // Use the displayed saved span, never the latest reply's action context.
    void api.get<{ actions?: ReplyCardAction[] }>(endpoint, { params: { ...params, through_snapshot_id: through, op: 'reply_card', pull_requests: true }, signal: controller.signal })
      .then(({ data }) => { if (!controller.signal.aborted) setActions(data.actions ?? []) })
      .catch(() => { /* Do not invent owner actions when the server cannot return them. */ })
    return () => controller.abort()
  }, [workspacePath, sessionId, reviewId, revision, outsideGit, allChat, reply?.snapshotId, through, baseline, !!result?.comparison])
  const loadMore = async () => {
    if (!result?.next_offset || !result.comparison) return
    const shown = result
    setLoadingMore(true)
    try {
      const { data } = await api.get<Result>(endpoint, { params: { ...params, op: 'snapshot_compare', through_snapshot_id: reply?.snapshotId || shown.history.last_snapshot_id, offset: shown.next_offset } })
      setResult(current => current === shown && data.comparison ? { ...data, comparison: { ...data.comparison, changes: [...shown.comparison!.changes, ...data.comparison.changes] } } : current)
    } catch { setError('Could not load more files. Refresh and try again.') }
    finally { setLoadingMore(false) }
  }
  // In a reply card only open pull requests are listed; merged and closed ones are history.
  const shownPullRequests = inCard ? pullRequests.filter(group => group.pr?.state !== 'merged' && group.pr?.state !== 'closed') : pullRequests
  const [hideTests, setHideTests] = useHideTests()
  const allChanges: Change[] = result?.comparison?.changes ?? []
  const testFileCount = allChanges.filter(change => isTestPath(change.path)).length
  const changes = hideTests ? allChanges.filter(change => !isTestPath(change.path)) : allChanges
  const hiddenTests = allChanges.length - changes.length
  const selected = changes.find(change => (change.key || change.path) === selectedKey) ?? changes[0]
  // One layout whatever the count: the list, then the chosen file's changes (owner, 20 Nov).
  const diffs = selected ? (selected.edits?.length ? selected.edits : [selected]) : []
  // A file changed in several turns keeps one saved diff per turn (the server never joins them): show one at a
  // time, the latest first, with arrows to step back (owner, 20 Nov: the stacked copies each said Loading).
  const [editIndex, setEditIndex] = useState<number | null>(null)
  useEffect(() => setEditIndex(null), [selected?.key, selected?.path])
  const shownIndex = Math.min(editIndex ?? diffs.length - 1, diffs.length - 1)
  const shownDiff = diffs[shownIndex]
  const when = (at?: string) => at ? new Date(at).toLocaleString(undefined, { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' }) : ''
  const selectFile = (change: Change) => { setSelectedKey(change.key || change.path); setHighlightedLine(null) }
  const jumpToComment = (comment: DiffReviewComment) => {
    const match = changes.find(change => shownFilePath(change.path) === comment.filePath)
    if (match) setSelectedKey(match.key || match.path)
    setHighlightedLine({ side: comment.side, line: comment.startLine })
    window.setTimeout(() => setHighlightedLine(null), 1800)
  }
  // Saved-copy caveats in one line; the skipped paths are in its tooltip.
  const skipped = result?.comparison?.skipped_count ?? 0
  const notices = [
    skipped > 0 ? `${skipped} file${skipped === 1 ? '' : 's'} not saved, so their changes and Revert are not available.` : '',
    !skipped && (result?.comparison?.uncaptured_changes ?? 0) > 0 ? `${result?.comparison?.uncaptured_changes} files could not be compared.` : '',
    result?.comparison?.note || '',
    result?.comparison && !reviewId && !result.history.reviews?.length && !result.history.available ? `Saved changes${startedFrom(result.history.start_message)}` : '',
  ].filter(Boolean).join(' ')
  const skippedPaths = (result?.comparison?.snapshot.skipped ?? []).map(shownFilePath).join('\n')
  const railToggle = changes.length > 0 ? (
    <button
      type="button"
      aria-label="Toggle file list"
      aria-pressed={railOpen}
      title={railOpen ? 'Hide file list' : 'Show file list'}
      onClick={() => setRailOpen(open => !open)}
      className={`${iconButton} shrink-0 ${railOpen ? 'bg-muted/70 text-foreground' : ''}`}
    >
      <PanelLeft className="h-3.5 w-3.5" aria-hidden="true" />
    </button>
  ) : null

  return <section className="flex h-full min-h-0 flex-col bg-background" aria-label={reply ? "Changes in this reply" : "Changes in this chat"}>
    {/* Standalone reply/outside-Git view keeps its header; inside the Changes tab (bar) the tab already names Changes (#4894). */}
    {!bar && <WorkspaceViewHeader title="Changes" context={<TooltipProvider delayDuration={150}><Tooltip>
      <TooltipTrigger asChild><button type="button" aria-label="About saved changes" className={iconButton}><Info className="h-3.5 w-3.5" aria-hidden="true" /></button></TooltipTrigger>
      <TooltipContent side="bottom" align="start" className="max-w-64 text-xs">Saved project differences. Edits made outside AgentWorks at the same time can also appear.</TooltipContent>
    </Tooltip></TooltipProvider>} subtitle={reply ? (reply.historyScope ? 'Project changes' : 'During this turn') : outsideGit ? 'Files outside Git' : 'Changes in this chat'} actions={<>
      {headerExtra}
      <HideTestsSwitch hide={hideTests} count={testFileCount} onChange={setHideTests} />
      <button type="button" aria-label="Refresh changes" title="Refresh" onClick={refresh} className={iconButton}><RefreshCw className="h-3.5 w-3.5" aria-hidden="true" /></button>
    </>} />}
    {bar || toolbar}
    {/* Inside a reply card (Whole chat) the caveats take one line; hover for the full text. */}
    {notices && <p role="status" title={inCard ? [notices, skippedPaths].filter(Boolean).join('\n\n') : skippedPaths || undefined} className={`flex shrink-0 items-start gap-1.5 border-b border-border px-3 py-1.5 text-xs text-muted-foreground ${inCard ? 'min-w-0' : ''}`}>{skipped > 0 && <AlertTriangle aria-hidden="true" className="mt-0.5 h-3.5 w-3.5 shrink-0 text-amber-500" />}<span className={inCard ? 'min-w-0 truncate' : ''}>{notices}</span></p>}
    {reply && <ReplyFileChanges reference={reply} panel showFiles={false} />}
    {!reply && result?.comparison && <div className="shrink-0 border-b border-border px-2.5 py-1.5 text-xs">
      <div className="flex items-center gap-2">
        <p className="min-w-0 flex-1 text-muted-foreground">{result.total_changes ?? changes.length} changed files{result.summary && <> <span className="text-diff-add">+{result.summary.added}</span> <span className="text-diff-del">−{result.summary.removed}</span></>}</p>
        {!inCard && <ReplyFileActions key={`${sessionId}:${through}:${baseline}`} actions={actions} sessionId={sessionId} />}
        {bar && <HideTestsSwitch hide={hideTests} count={testFileCount} onChange={setHideTests} />}
        {bar && <button type="button" aria-label="Refresh changes" title="Refresh" onClick={refresh} className={iconButton}><RefreshCw className="h-3.5 w-3.5" aria-hidden="true" /></button>}
      </div>
    </div>}
    {shownPullRequests.length > 0 && <div className="space-y-2 border-b border-border px-3 py-2 text-xs" aria-label="Pull requests in this chat">
      {shownPullRequests.map(group => <div key={`${group.root}:${group.branch}`} className="flex flex-wrap items-center gap-x-3 gap-y-1">
        <span className="text-muted-foreground">{group.name}{group.branch ? ` · ${group.branch}` : ''}</span>
        {!!group.pr?.number && <a href={group.pr.url} target="_blank" rel="noreferrer" className="underline" onClick={pullRequestClick(sessionId, group.github_repo, group.pr.number)}>PR #{group.pr.number} · {group.pr.state}{group.pr.checks ? ` · checks ${group.pr.checks}` : ''}{group.pr.review ? ` · ${group.pr.review}` : ''}</a>}
        {group.pr?.state === 'connect_github' && (canEdit ? <button type="button" className="underline" onClick={() => openProjectIntegrations('github', sessionId)}>Connect GitHub</button> : <span className="text-muted-foreground">Ask the owner to connect GitHub.</span>)}
        {group.pr?.state === 'unavailable' && <><span className="text-muted-foreground">PR status unavailable.</span>{canEdit && <button type="button" className="underline" onClick={() => openProjectIntegrations('github', sessionId)}>Change GitHub account</button>}<button type="button" className="underline" onClick={refresh}>Try again</button></>}
        {canEdit && !!group.pr?.number && <PRWatcherControls group={group} sessionId={sessionId} />}
      </div>)}
    </div>}
    {error && <p role="alert" className="p-3 text-sm text-destructive">{error}</p>}
    {!result && !error && <p className="p-3 text-sm text-muted-foreground">Loading saved comparison…</p>}
    {result && !result.comparison && <p className="p-3 text-sm text-muted-foreground">{result.history.note}</p>}
    {result?.comparison && changes.length === 0 && (
      hiddenTests > 0 ? (
        <div className="flex flex-1 flex-col items-center justify-center gap-2 p-6 text-center text-xs text-muted-foreground">
          <p className="font-medium text-foreground">{hiddenTests} test file{hiddenTests === 1 ? ' is' : 's are'} hidden</p>
          <p>Every changed file in this diff is a code test file.</p>
          <button
            type="button"
            onClick={() => setHideTests(false)}
            className="mt-1 rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground hover:opacity-90"
          >
            Show test files
          </button>
        </div>
      ) : (
        <p className="p-4 text-xs text-muted-foreground">{reply ? 'No files changed in this reply.' : 'No saved changes in this chat.'}</p>
      )
    )}
    {changes.length > 0 && (
      <div className="flex min-h-0 flex-1 flex-col overflow-hidden md:flex-row">
        {railOpen && (
          <aside aria-label="Changed files" className="max-h-44 shrink-0 overflow-auto border-b border-border bg-muted/20 p-1.5 md:max-h-none md:w-56 md:border-b-0 md:border-r">
            <div className="grid gap-0.5">
              {changes.map((change, index) => {
                const key = change.key || change.path
                const active = (selected?.key || selected?.path) === key
                const group = change.checkout
                const previous = changes[index - 1]?.checkout
                const heading = index === 0 || group?.id !== previous?.id || group?.branch !== previous?.branch
                const fullPath = shownFilePath(change.path)
                const root = group ? shownFilePath(group.root).replace(/\/$/, '') : ''
                const path = root && fullPath.startsWith(`${root}/`) ? fullPath.slice(root.length + 1) : fullPath
                const slash = path.lastIndexOf('/')
                const fileName = slash >= 0 ? path.slice(slash + 1) : path
                const fileDir = slash >= 0 ? path.slice(0, slash + 1) : ''
                const pendingCount = commentCountByFile.get(fullPath) ?? 0
                return <div key={key}>
                  {heading && (group || changes.some(item => item.checkout)) && <div className="flex min-w-0 items-center gap-1 px-2 pb-0.5 pt-1.5 text-[10px] font-semibold uppercase tracking-wider text-muted-foreground" title={group ? `${group.root}${group.branch ? ` · ${group.branch}` : ''}` : 'Files outside Git'}>
                    <span className="truncate">{group?.name || 'Other files'}</span>
                    {group?.branch && <span className="truncate font-normal">· {group.branch}</span>}
                  </div>}
                  <button type="button" {...(change.status !== 'D' ? chatFileDragProps(`${workspacePath}/${change.path}`) : {})} aria-pressed={active} title={`${fullPath}${change.at ? ` · ${new Date(change.at).toLocaleString()}` : ''}`} className={`flex w-full items-center gap-1.5 rounded-md px-2 py-1 text-left text-xs transition-colors hover:bg-muted/60 ${active ? 'bg-muted font-medium text-foreground' : 'text-foreground/90'}`} onClick={() => selectFile(change)}>
                    <span className="min-w-0 flex-1">
                      <span className="block truncate">{fileName}</span>
                      {fileDir && <span className="block truncate text-[10px] font-normal text-muted-foreground">{fileDir}</span>}
                    </span>
                    {change.status === 'A' ? <span className="shrink-0 text-[10px] text-muted-foreground">Added</span> : change.status === 'D' ? <span className="shrink-0 text-[10px] text-muted-foreground">Deleted</span> : null}
                    <FileCommentCountBadge count={pendingCount} />
                    <span className="inline-flex shrink-0 gap-1 font-mono text-[10px]">
                      <span className="text-diff-add">{!change.binary && `+${change.added ?? 0}`}</span>
                      <span className="text-diff-del">{change.binary ? 'Binary' : `−${change.removed ?? 0}`}</span>
                    </span>
                  </button>
                </div>
              })}
              {hiddenTests > 0 && <p className="px-2 pt-1.5 text-[11px] text-muted-foreground">{hiddenTests} test file{hiddenTests === 1 ? '' : 's'} hidden.</p>}
              {!!result?.next_offset && <button type="button" disabled={loadingMore} className="p-2 text-xs underline" onClick={() => void loadMore()}>{loadingMore ? 'Loading…' : 'Show more files'}</button>}
            </div>
          </aside>
        )}
        {selected && through && shownDiff && <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden">
          {diffs.length > 1 && <div className="flex shrink-0 items-center gap-2 border-b border-border px-2.5 py-1 text-xs text-muted-foreground">
            <span className="min-w-0 flex-1 truncate">Changed in {diffs.length} turns · showing {shownIndex + 1} of {diffs.length}{shownDiff.at ? ` (${when(shownDiff.at)})` : ''}</span>
            <button type="button" aria-label="Earlier change" disabled={shownIndex === 0} onClick={() => setEditIndex(shownIndex - 1)} className="rounded p-1 hover:bg-muted disabled:opacity-40"><ChevronLeft className="h-3.5 w-3.5" /></button>
            <button type="button" aria-label="Later change" disabled={shownIndex === diffs.length - 1} onClick={() => setEditIndex(shownIndex + 1)} className="rounded p-1 hover:bg-muted disabled:opacity-40"><ChevronRight className="h-3.5 w-3.5" /></button>
          </div>}
          <div className="min-h-0 flex-1 overflow-hidden">
            <ReplyFileViewer key={`${workspacePath}:${sessionId}:${baseline}:${through}:${shownDiff.key || shownDiff.path}`} embedded
              headerStart={railToggle}
              scopeLabel={reply ? 'changes in this reply' : 'changes in this chat'}
              highlightedLine={highlightedLine}
              selection={{ reference: { workspacePath, sessionId, snapshotId: reply?.snapshotId || '' }, change: shownDiff, query: { ...groupParams, session_id: sessionId, through_snapshot_id: through, baseline_snapshot_id: baseline || 'start', ...(shownDiff.key ? { change_key: shownDiff.key } : {}) } }}
              tabId={tabId} onBack={onBrowse} />
          </div>
        </div>}
      </div>
    )}
    <DiffReviewBatchTray tabId={tabId} sessionId={sessionId} onJumpToComment={jumpToComment} />
  </section>
}
