import { PRWatcherControls } from './PRWatcherControls'
import { ReviewPRButton } from './ReviewPRButton'
import { MacFileRow, isMacChatSession } from './MacFileView'
import { lazy, Suspense, useEffect, useState, type ReactNode } from 'react'
import * as Menu from '@radix-ui/react-dropdown-menu'
import { ArrowDownToLine, ChevronRight, GitBranch, Github, MoreHorizontal, Plus, Undo2, Wrench, Zap } from 'lucide-react'
import api from '../../services/api'
import { useReviewRevision, type ReviewResult } from '../workspace/chatFileReviewData'
import { othersOf, shownFilePath, type ReplyCardAction, type ReplyFileChangesRef, type ReplyFileGroup, type ReplyPullRequest } from '../../utils/replyFileChanges'
import { useAuthStore } from '../../stores/useAuthStore'
import { useWorkspaceConnectionStore } from '../../stores/useWorkspaceConnectionStore'
import { openChatFiles, openReplyChanges, pullRequestClick } from '../workspace/chatFileNavigation'
import { useChatStore } from '../../stores/useChatStore'
import { sendWorkspacePaneMessageToChat, openWorkspacePaneChatWithDraft } from '../../utils/workspacePaneChat'
import { CommandIcon } from '../../commands/CommandIcon'
import { assertChatIdentityCurrent, captureChatIdentity } from '../../utils/chatIdentity'
import { openProjectIntegrations } from '../../utils/projectIntegrationNavigation'
import { FileDiffIcon, GitCommitIcon, GitPullRequestIcon } from '../icons/octicons'
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from '../ui/tooltip'
import { githubConnectionChanged } from '../../utils/githubConnectionEvents'
import { useMobileViewport } from '../../hooks/useMobileViewport'
import { TID } from '../../testids'
import { isSnapshotSessionUnsupported, markSnapshotSessionUnsupported, runSnapshotSessionRequest, subscribeUnsupportedSnapshotSession, useChatCheckouts } from '../../utils/chatChangedPaths'
import { ChatCheckoutsList, chatCheckoutsLabel } from './ChatCheckoutsList'
import { NewCheckoutsCard } from './NewCheckoutsCard'

const ReplyFileViewer = lazy(() => import('../workspace/ReplyFileViewer').then(module => ({ default: module.ReplyFileViewer })))

type PullRequest = ReplyPullRequest
type FileGroup = ReplyFileGroup
// Git status (PR, checks, next step) is only looked up for a checkout on GitHub.
const onGitHub = (group: FileGroup) => group.kind === 'repo' && !!group.github_repo && !!group.branch

const ownName = (path: string, root: string) => root && path.startsWith(`${root}/`) ? path.slice(root.length + 1) : shownFilePath(path)
function prLine(pr: PullRequest) {
  const checks = pr.checks && pr.checks !== 'none' ? ` · checks ${pr.checks}` : ''
  const review = pr.review === 'approved' ? ' · approved' : pr.review === 'changes_requested' ? ' · changes requested' : pr.review === 'commented' ? ' · review comments' : pr.review === 'unavailable' ? ' · review unavailable' : pr.state === 'open' ? ' · no review yet' : ''
  return `PR #${pr.number}${pr.state === 'open' ? '' : ` ${pr.state}`}${checks}${review}`
}

type UndoItem = { path: string; status: string; action: string; reason?: string }
type UndoPlan = { restore: UndoItem[]; skipped: UndoItem[]; note?: string }
const fileList = (items: UndoItem[]) => items.slice(0, 5).map(item => item.path.split('/').pop()).join(', ') + (items.length > 5 ? `, +${items.length - 5} more` : '')
const plural = (n: number) => `${n} file${n === 1 ? '' : 's'}`
const errorText = (cause: unknown, fallback: string) => (cause as { response?: { data?: { error?: { message?: string } } } })?.response?.data?.error?.message || (cause instanceof Error ? cause.message : fallback)
const menuRow = 'flex cursor-pointer items-center gap-2.5 rounded-md px-2.5 py-2 text-sm outline-none data-[highlighted]:bg-muted [&_svg]:h-4 [&_svg]:w-4'
// The card's own icons draw at once; a person's command icon loads by its Lucide name.
const cardIcons: Record<string, ReactNode> = { 'octicon:file-diff': <FileDiffIcon />, 'octicon:git-commit': <GitCommitIcon />, 'octicon:git-pull-request': <GitPullRequestIcon />, 'arrow-down-to-line': <ArrowDownToLine />, wrench: <Wrench />, plus: <Plus /> }
const actionIcon = (icon?: string) => (icon && cardIcons[icon]) || <CommandIcon name={icon} fallback={Zap} />
// The person's own buttons and Add button sit after a divider; phones keep them under More.
const ownButton = (action: ReplyCardAction) => action.kind === 'command' || action.id === 'add_button'
const iconButton = 'inline-flex h-6 w-6 shrink-0 items-center justify-center rounded text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50 [&_svg]:h-3.5 [&_svg]:w-3.5'
const Divider = () => <span className="mx-1 h-3.5 w-px bg-border" aria-hidden />
// Hover or keyboard focus shows the name and one plain line; touch taps go straight to the button.
function IconButton({ label, name = label, hint, onClick, disabled, strong, testId, children }: { label: string; name?: string; hint: string; onClick: () => void; disabled?: boolean; strong?: boolean; testId?: string; children: ReactNode }) {
  return <Tooltip>
    <TooltipTrigger asChild>
      <button type="button" data-testid={testId} aria-label={label} disabled={disabled} className={`${iconButton}${strong ? ' text-foreground' : ''}`} onClick={onClick}>{children}</button>
    </TooltipTrigger>
    <TooltipContent className="max-w-xs text-xs"><p className="font-semibold">{name}</p><p className="text-muted-foreground">{hint}</p></TooltipContent>
  </Tooltip>
}
function MoreMenu({ items, onSelect }: { items: ReplyCardAction[]; onSelect: (action: ReplyCardAction) => void }) {
  return <Menu.Root modal={false}>
    <Tooltip>
      <TooltipTrigger asChild>
        <Menu.Trigger type="button" aria-label="More actions" className={`${iconButton} data-[state=open]:bg-muted`}><MoreHorizontal /></Menu.Trigger>
      </TooltipTrigger>
      <TooltipContent className="text-xs">More actions</TooltipContent>
    </Tooltip>
    <Menu.Portal><Menu.Content align="end" sideOffset={6} collisionPadding={12} className="z-[100] max-h-[var(--radix-dropdown-menu-content-available-height)] w-[min(300px,calc(100vw-24px))] overflow-y-auto overscroll-contain rounded-xl border border-border bg-popover p-1.5 text-popover-foreground shadow-lg">
      {items.map(item => <Menu.Item key={item.id} data-testid={replyActionTestId(item)} title={item.description || undefined} onSelect={() => onSelect(item)} className={menuRow}>{actionIcon(item.icon)}<span className="min-w-0 flex-1 truncate">{item.label}</span></Menu.Item>)}
    </Menu.Content></Menu.Portal>
  </Menu.Root>
}

function replyActionTestId(action: ReplyCardAction): string | undefined {
  const id = action.id.toLowerCase()
  const label = action.label.toLowerCase()
  if (id === 'simplify' || label.includes('simplify')) return TID.REPLY_SIMPLIFY
  if (id === 'review' || label.includes('review')) return TID.REPLY_REVIEW
  return undefined
}

// Both Changes surfaces render the server's list and send its prompts unchanged.
export function ReplyFileActions({ actions, sessionId, onReview }: { actions: ReplyCardAction[]; sessionId: string; onReview?: () => void }) {
  const phone = useMobileViewport()
  const [error, setError] = useState('')
  const run = async (action: ReplyCardAction) => {
    setError('')
    try {
      if (action.id === 'review') { onReview?.(); return }
      const identity = captureChatIdentity()
      const tabId = Object.values(useChatStore.getState().chatTabs).find(tab => tab.sessionId === sessionId)?.tabId
      if (!tabId) throw new Error('Open the original chat to ask for this.')
      assertChatIdentityCurrent(identity)
      const message = action.prompt ?? ''
      if (action.id === 'add_button') await openWorkspacePaneChatWithDraft({ tabId, message })
      else await sendWorkspacePaneMessageToChat({ tabId, message })
    } catch (cause) { setError(cause instanceof Error ? cause.message : 'Could not send this to the chat. Try again.') }
  }
  const visible = actions.filter(action => action.id !== 'review' || onReview)
  const inMore = (action: ReplyCardAction) => action.placement === 'more' || (phone && action.placement === 'row' && ownButton(action))
  const row = visible.filter(action => action.placement === 'row' && !inMore(action))
  const more = visible.filter(inMore)
  const rowButton = (action: ReplyCardAction) => <IconButton key={action.id} testId={replyActionTestId(action)} strong={action.id === 'review'} label={action.aria_label || action.label} name={action.label} hint={action.description ?? ''} onClick={() => void run(action)}>{actionIcon(action.icon)}</IconButton>
  return <TooltipProvider delayDuration={150}><div className="shrink-0">
    <div className="flex items-center gap-0.5">
      {row.filter(action => !ownButton(action)).map(rowButton)}
      {row.some(ownButton) && <Divider />}
      {row.filter(ownButton).map(rowButton)}
      {more.length > 0 && <MoreMenu items={more} onSelect={action => void run(action)} />}
    </div>
    {error && <p role="alert" className="mt-1 max-w-xs text-xs">{error}</p>}
  </div></TooltipProvider>
}
const endpoint = '/api/workspace-snapshots'
const paramsFor = (reference: ReplyFileChangesRef) => ({ workspace_path: reference.workspacePath, snapshot_id: reference.snapshotId, ...(reference.historyScope ? { history_scope: reference.historyScope } : {}), ...(reference.checkoutId ? { checkout_id: reference.checkoutId } : {}) })
// The server decides the card for this viewer: its groups (PR status once looked up) and actions.
type ReplyCard = { groups: FileGroup[]; actions: ReplyCardAction[]; can_edit: boolean; note?: string
  snapshots_supported?: boolean; reason?: string
  // The counts as the server decides them now (settled after another chat's overlapping turn ends).
  summary?: { files: number; added: number; removed: number }; attribution?: unknown }

export function ReplyFileChanges({ reference, panel = false, showFiles = true }: { reference: ReplyFileChangesRef; panel?: boolean; showFiles?: boolean }) {
  const account = useAuthStore(state => state.user?.id)
  const server = useWorkspaceConnectionStore(state => state.activeWorkspaceId)
  const scope = JSON.stringify([account, server, reference.workspacePath, reference.snapshotId, reference.historyScope, reference.checkoutId])
  if (reference.unavailable) return <p className="my-2 text-xs text-muted-foreground">{reference.unavailable}</p>
  return <ScopedFileChanges key={`${scope}:${panel}`} reference={reference} panel={panel} showFiles={showFiles} />
}

/** The reply's files under its card; each opens its saved diff right in the chat,
 * where lines can be commented on (joining this chat's pending review) or asked about. */
// Files other chats changed while this reply ran: named, not counted, never reverted.
function OtherChatFiles({ others }: { others: NonNullable<ReplyFileChangesRef['others']> }) {
  return <details data-testid="reply-other-chat-files" className="mt-1 px-1 text-muted-foreground">
    <summary className="cursor-pointer select-none" title="Another chat was working at the same time and also changed these; they are not counted or reverted here">{others.count === 1 ? '1 other file' : `${others.count} other files`} changed while another chat was also working</summary>
    <ul className="mt-1 space-y-0.5 pl-4">
      {others.paths.map(path => <li key={path} className="break-all font-mono">{shownFilePath(path)}</li>)}
      {others.count > others.paths.length && <li>+ {others.count - others.paths.length} more</li>}
    </ul>
  </details>
}

function InlineFileDiffs({ reference, groups, tabId, undo, others }: { reference: ReplyFileChangesRef; groups: FileGroup[]; tabId: string; undo?: ReactNode; others?: ReplyFileChangesRef['others'] }) {
  const [open, setOpen] = useState<ReadonlySet<string>>(() => new Set())
  const toggle = (key: string) => setOpen(current => {
    const next = new Set(current)
    if (next.has(key)) next.delete(key); else next.add(key)
    return next
  })
  const more = groups.reduce((n, group) => n + group.more_count, 0)
  return <div className="mt-1 border-t border-border pt-1" data-testid="reply-inline-diffs">
    {groups.map(group => group.files.map(change => {
      const key = `${group.checkout_id || group.root}:${change.key || change.path}`
      const isOpen = open.has(key)
      return <div key={key}>
        <button type="button" aria-expanded={isOpen} onClick={() => toggle(key)} className="flex w-full min-w-0 items-center gap-1.5 rounded px-1 py-0.5 text-left hover:bg-muted">
          <ChevronRight className={`h-3 w-3 shrink-0 text-muted-foreground transition-transform ${isOpen ? 'rotate-90' : ''}`} aria-hidden="true" />
          <span className="min-w-0 truncate font-mono" title={shownFilePath(change.path)}>{ownName(change.path, group.root)}</span>
          {change.status === 'A' && <span className="shrink-0 text-muted-foreground">added</span>}
          {change.status === 'D' && <span className="shrink-0 text-muted-foreground">deleted</span>}
          {!change.binary && typeof change.added === 'number' && typeof change.removed === 'number'
            && <span className="shrink-0" aria-label={`${change.added} lines added, ${change.removed} lines removed`}><span className="text-diff-add">+{change.added}</span> <span className="text-diff-del">−{change.removed}</span></span>}
        </button>
        {isOpen && <div className="my-1 max-h-[480px] overflow-auto rounded border border-border">
          <Suspense fallback={<p className="p-2 text-muted-foreground">Loading…</p>}>
            <ReplyFileViewer embedded flow selection={{ reference, change }} tabId={tabId} onBack={() => openChatFiles(reference.sessionId, { reference, change })} />
          </Suspense>
        </div>}
      </div>
    }))}
    <div className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-1 px-1 text-muted-foreground">
      {more > 0 && <span>+ {more} more</span>}
      {undo}
    </div>
    {others && <OtherChatFiles others={others} />}
  </div>
}

function ScopedFileChanges({ reference, panel, showFiles }: { reference: ReplyFileChangesRef; panel: boolean; showFiles: boolean }) {
  const summary = reference.summary
  // Load saved comparisons when the reply event has no inline summary.
  const [result, setResult] = useState<ReviewResult | null>(null)
  const [loadFailed, setLoadFailed] = useState(false)
  const comparison = result?.comparison
  const [revision] = useReviewRevision()
  const [reviewError, setReviewError] = useState('')
  const [card, setCard] = useState<ReplyCard | null>(null)
  const [checked, setChecked] = useState<ReplyCard | null>(null)
  const [snapshotsUnsupported, setSnapshotsUnsupported] = useState(() =>
    isSnapshotSessionUnsupported(reference.workspacePath, reference.sessionId),
  )
  const markSnapshotsUnsupported = () => {
    markSnapshotSessionUnsupported(reference.workspacePath, reference.sessionId)
    setSnapshotsUnsupported(true)
  }
  useEffect(() => subscribeUnsupportedSnapshotSession(reference.sessionId, () => {
    setSnapshotsUnsupported(true)
  }), [reference.sessionId])
  const [sharedOpen, setSharedOpen] = useState(false)
  const [diffsOpen, setDiffsOpen] = useState(false)
  const chatTabId = useChatStore(state => Object.values(state.chatTabs).find(tab => tab.sessionId === reference.sessionId)?.tabId)
  const [githubRevision, setGitHubRevision] = useState(0)
  useEffect(() => {
    const refresh = () => { setChecked(null); setGitHubRevision(value => value + 1) }
    window.addEventListener(githubConnectionChanged, refresh)
    return () => window.removeEventListener(githubConnectionChanged, refresh)
  }, [])
  // The card counts this reply; "This chat" lists the checkouts the chat edited in, with git's counts
  // (owner, 2 Dec: git-first Changes, replacing the This reply | Whole chat switch).
  const [checkoutsOpen, setCheckoutsOpen] = useState(false)
  const [undoCheckoutId, setUndoCheckoutId] = useState('')
  const [undo, setUndo] = useState<{ plan?: UndoPlan; busy?: boolean; done?: string; error?: string } | null>(null)
  const latest = !reference.latestSnapshotId || reference.latestSnapshotId === reference.snapshotId
  const hasSummary = !!summary
  useEffect(() => {
    const controller = new AbortController()
    if (!hasSummary && !snapshotsUnsupported) {
      setLoadFailed(false)
      void runSnapshotSessionRequest(reference.workspacePath, reference.sessionId, controller.signal, () =>
        api.get<ReviewResult & { snapshots_supported?: boolean }>(endpoint, { params: { ...paramsFor(reference), session_id: reference.sessionId, op: 'snapshot_compare' }, signal: controller.signal }),
      )
        .then(outcome => {
          if (controller.signal.aborted) return
          if (outcome.skipped || !outcome.response.data) {
            markSnapshotsUnsupported()
            return
          }
          setResult(outcome.response.data)
        })
        .catch(() => {
          if (controller.signal.aborted) return
          setLoadFailed(true)
        })
    }
    return () => controller.abort()
  }, [reference.workspacePath, reference.snapshotId, reference.sessionId, hasSummary, revision, snapshotsUnsupported])
  // A card saved while another chat's turn was still running is undecided
  // (pending); the server settles it once that turn ends, so read it again
  // until it is settled. Otherwise a reply whose files were all undecided
  // stays hidden (2 Dec, #5821).
  const [settleRead, setSettleRead] = useState(0)
  const lookUpPullRequests = !snapshotsUnsupported && (!hasSummary || !!summary?.groups.some(onGitHub) || !!card?.groups?.some(onGitHub))
  const isPending = !snapshotsUnsupported && (card?.attribution as { pending?: unknown } | undefined)?.pending === true
  useEffect(() => {
    if (!isPending) return
    const startedAt = Date.now()
    const delay = settleRead < 20 ? 15_000 : 30_000
    let timer = 0
    let woken = false
    const wake = () => {
      if (woken || document.visibilityState === 'hidden') return
      woken = true
      window.clearTimeout(timer)
      setSettleRead(n => n + 1)
    }
    if (settleRead < 120 && document.visibilityState !== 'hidden') {
      timer = window.setTimeout(wake, delay)
    }
    const onWake = () => {
      if (document.visibilityState === 'hidden') return
      if (timer === 0 || Date.now() - startedAt >= 5_000) wake()
    }
    window.addEventListener('focus', onWake)
    document.addEventListener('visibilitychange', onWake)
    return () => {
      window.clearTimeout(timer)
      window.removeEventListener('focus', onWake)
      document.removeEventListener('visibilitychange', onWake)
    }
  }, [isPending, settleRead])
  useEffect(() => {
    // When lookUpPullRequests is true, the pull_requests=true read below fetches the full card + PR status in one call.
    if (!hasSummary || lookUpPullRequests || snapshotsUnsupported) return
    const controller = new AbortController()
    // This viewer's actions, without the GitHub lookup.
    void runSnapshotSessionRequest(reference.workspacePath, reference.sessionId, controller.signal, () =>
      api.get<ReplyCard>(endpoint, { params: { ...paramsFor(reference), session_id: reference.sessionId, op: 'reply_card' }, signal: controller.signal }),
    )
      .then(outcome => {
        if (controller.signal.aborted) return
        if (outcome.skipped || !outcome.response.data) {
          markSnapshotsUnsupported()
          return
        }
        setCard(outcome.response.data)
      })
      .catch(() => {})
    return () => { controller.abort() }
  }, [reference.workspacePath, reference.snapshotId, reference.sessionId, hasSummary, lookUpPullRequests, settleRead, snapshotsUnsupported])
  const undoParams = (op: string) => ({ ...paramsFor(reference), session_id: reference.sessionId, op, ...(revertCheckoutId ? { checkout_id: revertCheckoutId } : {}) })
  const undoCall = (method: 'get' | 'post', op: string) => method === 'get' ? api.get<{ undo: UndoPlan }>(endpoint, { params: undoParams(op) }) : api.post<{ undo: UndoPlan }>(endpoint, {}, { params: undoParams(op) })
  const startUndo = async () => {
    setUndo({ busy: true })
    try { setUndo({ plan: (await undoCall('get', 'snapshot_undo_preview')).data.undo }) } catch (cause) { setUndo({ error: errorText(cause, 'Could not check what to revert. Try again.') }) }
  }
  const confirmUndo = async () => {
    setUndo({ busy: true })
    try {
      const plan = (await undoCall('post', 'snapshot_undo')).data.undo
      window.dispatchEvent(new Event('chat-file-review-changed'))
      setUndo({ done: `Restored ${plural(plan.restore.length)}${plan.skipped.length ? `, left ${plural(plan.skipped.length)} alone` : ''}.` })
    } catch (cause) { setUndo({ error: errorText(cause, 'Could not revert these changes. Try again.') }) }
  }
  const ask = async (message: string) => {
    setReviewError('')
    try {
      const identity = captureChatIdentity()
      const tabId = Object.values(useChatStore.getState().chatTabs).find(tab => tab.sessionId === reference.sessionId)?.tabId
      if (!tabId) throw new Error('Open the original chat to ask for this.')
      assertChatIdentityCurrent(identity)
      await sendWorkspacePaneMessageToChat({ tabId, message })
    } catch (cause) { setReviewError(cause instanceof Error ? cause.message : 'Could not send this to the chat. Try again.') }
  }
  // PR shortcuts load independently and never hold the compact toolbar or file list.
  // A reply saved without a summary loads its groups this way at once.
  // PR shortcuts are visible on the compact toolbar; details live in the Files panel.
  const isOpen = panel
  useEffect(() => {
    if (!lookUpPullRequests || snapshotsUnsupported) return
    const controller = new AbortController()
    void runSnapshotSessionRequest(reference.workspacePath, reference.sessionId, controller.signal, () =>
      api.get<ReplyCard>(endpoint, { params: { ...paramsFor(reference), session_id: reference.sessionId, op: 'reply_card', pull_requests: true }, signal: controller.signal }),
    )
      .then(outcome => {
        if (controller.signal.aborted) return
        if (outcome.skipped || !outcome.response.data) {
          markSnapshotsUnsupported()
          return
        }
        setChecked(outcome.response.data)
        setCard(outcome.response.data)
      })
      .catch(() => {})
    return () => { controller.abort() }
  }, [lookUpPullRequests, reference.workspacePath, reference.snapshotId, reference.sessionId, githubRevision, settleRead, snapshotsUnsupported])
  // Reviews and checks often finish after the person opens the card. Refresh
  // the latest toolbar and the open panel, using the same server-owned lookup and account.
  useEffect(() => {
    if ((!panel && !latest) || !lookUpPullRequests) return
    let lastAt = Date.now()
    const refresh = () => {
      if (document.visibilityState === 'hidden') return
      lastAt = Date.now()
      setGitHubRevision(value => value + 1)
    }
    // Switching back to the window refreshes at most every 30 s; each lookup reads the project's Git state.
    const onFocus = () => { if (Date.now() - lastAt >= 30_000) refresh() }
    const timer = window.setInterval(refresh, 60_000)
    window.addEventListener('focus', onFocus)
    return () => { window.clearInterval(timer); window.removeEventListener('focus', onFocus) }
  }, [panel, latest, lookUpPullRequests])
  // The file list stays as captured; the server's lookup adds only the PR status.
  const groups = checked?.groups ?? (card?.summary ? card.groups : undefined) ?? summary?.groups ?? []
  const others = card?.attribution ? othersOf(card.attribution) : reference.others
  // The "N files" button already opens the changes, so the card shows no second Review button.
  const actions = (checked?.actions ?? card?.actions ?? summary?.actions ?? []).filter(action => action.id !== 'review')
  const checkoutOptions = [...new Map(groups.map(group => ({ id: group.checkout_id || (group.kind === 'crew_files' ? 'project-files' : ''), name: group.name })).filter(group => !!group.id).map(group => [group.id, group])).values()]
  const revertCheckoutId = reference.checkoutId || undoCheckoutId || checkoutOptions[0]?.id || ''
  const canEdit = (checked ?? card)?.can_edit === true
  // A Mac Crew's files live on the Mac: list them here and open each on tap.
  const macChat = isMacChatSession(reference.sessionId)
  const sharedViewer = macChat || (checked ?? card)?.can_edit === false
  const sum = (key: 'added' | 'removed') => result?.summary?.[key] ?? (comparison?.changes ?? []).reduce((n, change) => n + (change[key] ?? 0), 0)
  const counts = card?.summary ?? summary
  const total = counts ? counts.files : result?.total_changes ?? comparison?.changes?.length ?? 0
  const added = counts ? counts.added : sum('added'), removed = counts ? counts.removed : sum('removed')
  // Your own chat: the files open under the card. Shared viewers and Mac chats keep the name list.
  const inlineDiffs = !sharedViewer && !!chatTabId && groups.some(group => group.files.length > 0)
  const actionButtons = <ReplyFileActions actions={actions} sessionId={reference.sessionId} />
  const repoGroups = groups.filter(group => group.kind === 'repo')
  // The server names each changed folder's repository; worktrees of one repository count once.
  const repositories = [...new Set(repoGroups.map(group => group.repository || group.name))]
  const checkoutText = repoGroups.length === 1 ? repoGroups[0].name
    : repositories.length === 1 ? `${repoGroups.length} worktrees of ${repositories[0]}`
      : repositories.length === repoGroups.length ? `${repoGroups.length} repositories`
        : `${repoGroups.length} folders in ${repositories.length} repositories`
  const checkoutSummary = (responsive = false) => <button type="button" aria-label={checkoutText} title={repoGroups.map(group => `${group.name} · ${group.branch || ''}${group.worktree && group.repository ? ` · worktree of ${group.repository}` : ''}`).join('\n')}
    className={`${responsive ? 'reply-toolbar-checkout-summary ' : ''}inline-flex min-w-0 items-center gap-1 rounded px-1 text-muted-foreground hover:bg-muted hover:text-foreground`}
    onClick={() => sharedViewer ? setSharedOpen(value => !value) : openReplyChanges(reference)}><GitBranch className="h-3.5 w-3.5 shrink-0" /><span className="truncate">{checkoutText}</span></button>

  // Put this turn's files back (with the server's preview of what is skipped); in the panel and under the card's diffs.
  // Under the card's diffs (inline) Revert is a link; in the panel it is a button.
  const undoControlsFor = (inline: boolean) => canEdit ? <>
        {!reference.checkoutId && checkoutOptions.length > 1 && <select aria-label="Worktree to revert" value={revertCheckoutId} className={`${inline ? '' : 'mt-3 mr-2 '}max-w-full rounded border border-border bg-background px-2 py-1 text-xs`} onChange={event => { setUndoCheckoutId(event.target.value); setUndo(null) }}>{checkoutOptions.map(group => <option key={group.id} value={group.id}>{group.name}</option>)}</select>}
        {undo === null && <button type="button" className={inline ? 'inline-flex items-center gap-1 underline hover:text-foreground [&_svg]:h-3 [&_svg]:w-3' : 'mt-3 inline-flex items-center gap-1.5 rounded-md border border-border px-2 py-1 text-xs text-muted-foreground hover:bg-muted hover:text-foreground [&_svg]:h-3.5 [&_svg]:w-3.5'} onClick={() => void startUndo()}><Undo2 />Revert these changes</button>}
        {undo && <div className={`${inline ? 'basis-full text-foreground ' : ''}mt-2 rounded border border-border p-2 text-xs`} role="group" aria-label="Revert these changes">
          {undo.busy && <span>Working…</span>}
          {undo.error && <p role="alert">{undo.error}</p>}
          {undo.done && <p>{undo.done}</p>}
          {undo.plan && <>
            <p>{undo.plan.restore.length ? `This will put back ${plural(undo.plan.restore.length)} (${fileList(undo.plan.restore)})` : 'There is nothing to put back'}{undo.plan.skipped.length ? ` and leave ${plural(undo.plan.skipped.length)} alone because they changed later or cannot be restored (${fileList(undo.plan.skipped)}).` : '.'}</p>
            <ul className="mt-1 space-y-1">{undo.plan.skipped.map(item => <li key={item.path} className="break-all">{shownFilePath(item.path)} · {item.reason === 'changed_later' ? 'Changed since this capture' : item.reason === 'git_context_changed' ? 'Checkout or branch changed' : item.reason === 'already_restored' ? 'Already restored' : item.reason === 'not_allowed' ? 'No write access' : 'Could not restore'}</li>)}</ul>
            {undo.plan.note && <p className="mt-1">{undo.plan.note}</p>}
            <div className="mt-1 flex gap-2">
              {undo.plan.restore.length > 0 && <button type="button" className="rounded border border-primary px-2 py-1" onClick={() => void confirmUndo()}>Revert {plural(undo.plan.restore.length)}</button>}
              <button type="button" className="rounded border px-2 py-1" onClick={() => setUndo(null)}>Cancel</button>
            </div>
          </>}
          {(undo.done || undo.error) && <button type="button" className="mt-1 underline" onClick={() => setUndo(null)}>Close</button>}
        </div>}
  </> : null
  // This chat's checkouts are for your own chat open in a tab; shared viewers, Mac chats and project-history cards keep the reply.
  const canChatCheckouts = !sharedViewer && !!chatTabId && !reference.historyScope
  const chatCheckouts = useChatCheckouts(reference.workspacePath, reference.sessionId, revision, canChatCheckouts && checkoutsOpen)
  const chatLink = canChatCheckouts ? <button type="button" data-testid="reply-chat-checkouts-link" aria-expanded={checkoutsOpen}
    title="The repositories and worktrees this chat changed files in, with what is not committed in each"
    onClick={() => setCheckoutsOpen(value => !value)}
    className="inline-flex shrink-0 items-center gap-0.5 whitespace-nowrap rounded px-1 text-muted-foreground hover:bg-muted hover:text-foreground">{chatCheckoutsLabel(checkoutsOpen ? chatCheckouts : null)}<ChevronRight className={`h-3 w-3 transition-transform ${checkoutsOpen ? 'rotate-90' : ''}`} aria-hidden="true" /></button> : null
  const chatList = canChatCheckouts && checkoutsOpen ? <ChatCheckoutsList data={chatCheckouts} workspacePath={reference.workspacePath} sessionId={reference.sessionId} tabId={chatTabId || ''} onAsk={ask} /> : null
  // A reply that changed no file but made a worktree or clone says where it is (#5428).
  const newCheckouts = reference.newCheckouts ?? []
  const newRoots = new Set(newCheckouts.map(item => item.root))
  if (total === 0 && newCheckouts.length > 0 && hasSummary) return <TooltipProvider delayDuration={150}>
    <NewCheckoutsCard checkouts={newCheckouts} workspacePath={reference.workspacePath} sessionId={reference.sessionId} tabId={chatTabId || ''}
      interactive={canChatCheckouts} chatLink={chatLink} chatList={chatList} onAsk={ask} />
  </TooltipProvider>
  // No card until at least one changed file is known (also while loading); a reply that changed nothing shows nothing.
  if (total === 0) return loadFailed ? <section className="my-2 rounded-md border border-border px-2.5 py-2 text-xs text-muted-foreground" aria-label="File changes unavailable">
    Saved file changes for this reply could not be loaded. <button type="button" className="underline hover:text-foreground" onClick={() => openChatFiles(reference.sessionId)}>Review chat changes</button>
  </section> : null
  if (!panel) return <TooltipProvider delayDuration={150}><section data-testid={TID.REPLY_FILE_CHANGES} data-files={String(total)} data-added={String(added)} data-removed={String(removed)} className="reply-file-toolbar my-2 rounded-md border border-border px-2.5 py-1 text-xs" aria-label="Project changes during this turn">
    <div className="flex min-w-0 items-center gap-2">
      <button type="button" aria-label={inlineDiffs ? `Show ${plural(total)} changed during this turn` : `Open ${plural(total)} changed during this turn`} className="flex shrink-0 items-center gap-2 whitespace-nowrap text-left font-medium text-muted-foreground hover:text-foreground [&_svg]:h-3.5 [&_svg]:w-3.5" aria-expanded={sharedViewer ? sharedOpen : inlineDiffs ? diffsOpen : undefined} onClick={() => sharedViewer ? setSharedOpen(value => !value) : inlineDiffs ? setDiffsOpen(value => !value) : openReplyChanges(reference)}>
        <FileDiffIcon /><span>{plural(total)}</span>
        <span className="reply-toolbar-line-counts font-normal"><span className="text-diff-add">+{added}</span> <span className="text-diff-del">−{removed}</span></span>
      </button>
      <div className="flex min-w-0 flex-1 items-center gap-2">
      {repoGroups.length > 1 ? checkoutSummary() : <>
      <div className="reply-toolbar-checkout-inline flex min-w-0 flex-1 items-center gap-2">
      {repoGroups.map(group => <div key={`${group.checkout_id || group.root}:${group.branch || ''}`} className="flex min-w-0 flex-1 items-center gap-1">
        <span className="inline-flex min-w-0 items-center gap-1 text-muted-foreground" title={`${group.root} · ${group.branch || ''}${group.working_tree === 'clean' ? ' · Working tree clean' : group.working_tree === 'dirty' ? ' · Uncommitted changes' : ''}`}><GitBranch className="h-3 w-3 shrink-0" /><span className="truncate">{group.name}{group.branch ? ` · ${group.branch}` : ''}</span></span>
        {(newRoots.has(group.root) || newRoots.has(shownFilePath(group.root))) && <span className="shrink-0 rounded-full bg-emerald-500/10 px-1.5 text-[10px] leading-4 text-emerald-700 dark:text-emerald-400" title="This reply made this checkout">new</span>}
        {group.pr?.state === 'connect_github' && canEdit && <IconButton label="Connect GitHub" hint="Use your saved account to see PR status." onClick={() => openProjectIntegrations('github', reference.sessionId)}><Github /></IconButton>}
        {group.pr?.state === 'unavailable' && <IconButton label="Retry PR status" hint="GitHub status could not be checked." onClick={() => setGitHubRevision(value => value + 1)}><Github /></IconButton>}
        {!!group.pr?.number && group.pr.url && canEdit && <PRWatcherControls compact group={group} sessionId={reference.sessionId} />}
      </div>)}
      </div>
      {repoGroups.length > 0 && checkoutSummary(true)}
      </>}
      </div>
      {chatLink}
      {actionButtons}
    </div>
    {reviewError && <p role="alert" className="mt-1 text-xs">{reviewError}</p>}
    {chatList}
    {inlineDiffs && diffsOpen && chatTabId && <InlineFileDiffs reference={reference} groups={groups} tabId={chatTabId} undo={undoControlsFor(true)} others={others} />}
    {sharedViewer && sharedOpen && <div className="mt-2 rounded border border-border p-2" aria-label="Reply file names">
      {groups.map(group => <div key={`${group.kind}:${group.root}:${group.branch || ''}`} className="space-y-1">
        <p className="text-muted-foreground">{group.name}</p>
        {!!group.pr?.number && group.pr.url && <a className="underline" href={group.pr.url} target="_blank" rel="noreferrer">{prLine(group.pr)}</a>}
        <ul>{group.files.map(file => macChat ? <MacFileRow key={file.path} sessionId={reference.sessionId} path={file.path} label={shownFilePath(file.path)} /> : <li key={file.path} className="break-all font-mono">{shownFilePath(file.path)}</li>)}</ul>
        {group.more_count > 0 && <p className="text-muted-foreground">+ {group.more_count} more</p>}
      </div>)}
    </div>}
  </section></TooltipProvider>
  return (
    <section data-testid={TID.REPLY_FILE_CHANGES} data-files={String(total)} data-added={String(added)} data-removed={String(removed)} className="p-3 text-xs" aria-label="Project changes during this turn">
      <div className="flex items-center gap-2">
        <div className="flex min-w-0 flex-1 flex-wrap items-center gap-x-2 font-medium text-muted-foreground">
          {plural(total)}
          <span className="font-normal"><span className="text-diff-add">+{added}</span> <span className="text-diff-del">−{removed}</span></span>
        </div>
        {actionButtons}
      </div>
      {reviewError && <p role="alert" className="mt-1 text-xs">{reviewError}</p>}
      {isOpen && <div>
        {[...groups].sort((x, y) => Number(x.kind === 'crew_files') - Number(y.kind === 'crew_files')).map(group => (
          <div key={`${group.kind}:${group.root}:${group.branch || ''}`} className="mt-3 border-t border-border pt-2 first:mt-2 first:border-0 first:pt-0">
            <div className="flex flex-wrap items-center gap-2">
              {group.kind === 'crew_files' ? <span className="text-xs text-muted-foreground">Project files · not in Git</span> : <b>{group.name}</b>}
              {group.working_tree && <span className="text-xs text-muted-foreground" title="Current checkout status; saved diffs remain after commit or push.">{group.working_tree === 'clean' ? 'Working tree clean' : 'Uncommitted changes'}</span>}
              {group.new_checkout && <span className="rounded-full border border-border px-2 text-xs text-muted-foreground">new copy · {group.total_files} files</span>}
              {group.kind === 'repo' && group.branch && <span className="rounded-full border border-border px-2 text-xs text-muted-foreground">branch {group.branch}</span>}
            </div>
            {showFiles && <ul className="mt-1 space-y-1">
              {group.files.map(change => (
                <li key={change.path} className="flex flex-wrap items-center gap-2">
                  <button type="button" className="min-w-0 break-all text-left font-mono text-xs" onClick={() => openChatFiles(reference.sessionId, { reference, change })}>{ownName(change.path, group.root)}</button>
                  <span className="text-xs text-muted-foreground">{change.status === 'A' ? 'Added' : change.status === 'D' ? 'Deleted' : ''}</span>
                  {!change.binary && typeof change.added === 'number' && typeof change.removed === 'number'
                    && <span className="text-xs" aria-label={`${change.added} lines added, ${change.removed} lines removed`}><span className="text-diff-add">+{change.added}</span> <span className="text-diff-del">−{change.removed}</span></span>}
                </li>
              ))}
              {group.more_count > 0 && <li className="text-xs text-muted-foreground">+ {group.more_count} more</li>}
            </ul>}
            {group.kind === 'repo' && group.pr?.state === 'unavailable' && <p className="mt-1 text-xs text-muted-foreground">Could not check PR status for {group.github_repo || group.name}. {canEdit ? <><button type="button" className="underline hover:text-foreground" onClick={() => openProjectIntegrations('github', reference.sessionId)}>Change GitHub account</button><span aria-hidden> · </span><button type="button" className="underline hover:text-foreground" onClick={() => setGitHubRevision(value => value + 1)}>Try again</button></> : <>Ask the owner to check their GitHub connection.</>}</p>}
            {group.kind === 'repo' && group.pr?.state === 'connect_github' && canEdit && <button type="button" className="mt-1 text-xs underline" onClick={() => openProjectIntegrations('github', reference.sessionId)}>Connect GitHub to see PR status</button>}
            {group.kind === 'repo' && group.pr && group.pr.number && group.pr.url && <div className="mt-1 flex flex-wrap items-center gap-x-3 text-xs">
              <a className="underline" href={group.pr.url} target="_blank" rel="noreferrer" onClick={pullRequestClick(reference.sessionId, group.github_repo, group.pr.number)}>{prLine(group.pr)}</a>
              {canEdit && <PRWatcherControls group={group} sessionId={reference.sessionId} />}
              {canEdit && <ReviewPRButton repository={group.github_repo} number={group.pr.number} sessionId={reference.sessionId} />}
              {actions.filter(action => action.placement === 'pr_line' && action.group === group.root).map(action => <button key={action.id} type="button" className="text-muted-foreground underline hover:text-foreground" onClick={() => void ask(action.prompt ?? '')}>{action.label}</button>)}
            </div>}
          </div>
        ))}
        {undoControlsFor(false)}
      </div>}

    </section>
  )
}
