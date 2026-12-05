import { useEffect, useRef, useState, type ReactNode } from 'react'
import { Check, ChevronRight, ExternalLink, FileDiff, FileText, Folder, FolderOpen, Github, GitBranch, History, MoreHorizontal, Sparkles, SquareTerminal, TriangleAlert } from 'lucide-react'
import api from '../../services/api'
import type { CrewFileLimit, CrewPanelSection, CrewPanelRow } from '../../products/work/useCrewPanel'
import { usePersistentTab } from '../../hooks/usePersistentTab'
import { formatRelativeSeconds } from '../../utils/relativeTime'
import { WorkspaceContextRow } from './WorkspaceContextCard'
import { gitActionError, workspaceGitApi, type VersionHistoryStatus } from '../../services/workspaceGit'
import { TID } from '../../testids'
import { checkoutMaker, useChatCheckouts } from '../../utils/chatChangedPaths'
import { canRevealInFinder, revealInFinder, revealLabel } from '../../utils/revealInFinder'

const states = ['open', 'closed'] as const
const DAY = 24 * 60 * 60

/** "now", "5m ago", "3h ago", "4d ago", "5w ago", "7mo ago" from Unix seconds. */
export function gitAgo(at: number, now = Date.now() / 1000) {
  return formatRelativeSeconds(at, { nowSeconds: now, style: 'long' })
}

/** The remote check is worth mentioning once it is more than a day old. */
export function gitStaleDays(fetchedAt?: number, now = Date.now() / 1000) {
  if (!fetchedAt) return 0
  const days = Math.floor((now - fetchedAt) / DAY)
  return days >= 1 ? days : 0
}

/** "12 changed files", "1 changed file"; "" for none. */
export function changedLabel(n: number | undefined, words: 'changed' | 'changed files'): string {
  if (!n) return ''
  return words === 'changed' ? `${n} changed` : `${n} changed ${n === 1 ? 'file' : 'files'}`
}

/** Repositories most worth a look first: those with edits not committed yet,
 * then the most recent commit. A repository's checkouts (its `group`) stay
 * together in the server's order, main checkout first. */
export function sortGitRows(rows: CrewPanelRow[]): CrewPanelRow[] {
  const groups: CrewPanelRow[][] = []
  const byKey = new Map<string, CrewPanelRow[]>()
  for (const row of rows) {
    const key = row.group ? `group:${row.group}` : `row:${row.id}`
    let list = byKey.get(key)
    if (!list) { list = []; byKey.set(key, list); groups.push(list) }
    list.push(row)
  }
  const changed = (g: CrewPanelRow[]) => g.some(r => r.changed || r.changed_files) ? 1 : 0
  const latest = (g: CrewPanelRow[]) => Math.max(0, ...g.map(r => r.commit_at || 0))
  return groups.map((g, i) => ({ g, i })).sort((a, b) => changed(b.g) - changed(a.g) || latest(b.g) - latest(a.g) || a.i - b.i).flatMap(x => x.g)
}

/** "5 repositories · 3 worktrees" as "5 repos · 3 wt" for the narrow Git line. */
export function shortGitDetail(detail: string): string {
  return detail
    .replace(/\b(\d+) repositor(?:y|ies)\b/, (_, n: string) => `${n} ${n === '1' ? 'repo' : 'repos'}`)
    .replace(/\b(\d+) worktrees?\b/, '$1 wt')
    .replace(/\bnot every repository checked\b/, 'partly checked')
}

/** One status per checkout, the most useful first (approved mockup, 3 Dec): files
 * not committed, then commits not pushed, then commits on the remote not pulled,
 * else up to date. What the single status leaves out ("local only", "detached",
 * a second count, an old remote check) is listed in `extras` for the row's menu. */
export type CheckoutStatus = { kind: 'changed' | 'push' | 'behind' | 'ok'; n: number; extras: string[] }
export function checkoutStatus(repo: CrewPanelRow, now = Date.now() / 1000): CheckoutStatus {
  const sync = repo.count || ''
  const ahead = Number(/^(\d+) not pushed$/.exec(sync)?.[1] || 0)
  const behind = Number(/^(\d+) behind$/.exec(sync)?.[1] || 0)
  const changed = repo.changed_files || 0
  const days = gitStaleDays(repo.fetched_at, now)
  const extras = [
    changed && ahead ? `${ahead} to push` : '',
    sync === 'local only' || sync === 'detached' ? sync : '',
    days ? `checked ${days}d ago` : '',
  ].filter(Boolean)
  if (changed) return { kind: 'changed', n: changed, extras }
  if (ahead) return { kind: 'push', n: ahead, extras }
  if (behind) return { kind: 'behind', n: behind, extras }
  return { kind: 'ok', n: 0, extras }
}

const pillClass = 'shrink-0 whitespace-nowrap rounded px-1 py-0.5 text-[11px] font-medium tabular-nums text-amber-600 underline-offset-2 hover:bg-background/40 hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-50 dark:text-amber-400'
const menuItemClass = 'flex w-full items-center px-3 py-1.5 text-left text-xs hover:bg-muted disabled:opacity-50'

/** One checkout: name and its one status, then branch and last commit time.
 * The commit message, extras and less used actions are in its ⋯ menu. */
function CheckoutRow({ repo, label, maker, workspacePath, onOpen, onAskAgent, onRefresh }: {
  repo: CrewPanelRow
  label: string
  maker: string
  workspacePath?: string
  onOpen: (repoRoot?: string, changed?: boolean) => void
  onAskAgent?: (message: string) => Promise<void>
  onRefresh?: () => void
}) {
  const [menu, setMenu] = useState(false)
  const [busy, setBusy] = useState(false)
  const [note, setNote] = useState<{ text: string; failed?: boolean } | null>(null)
  const ref = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (!menu) return
    const close = (event: MouseEvent) => { if (!ref.current?.contains(event.target as Node)) setMenu(false) }
    const escape = (event: KeyboardEvent) => { if (event.key === 'Escape') setMenu(false) }
    document.addEventListener('mousedown', close)
    document.addEventListener('keydown', escape)
    return () => { document.removeEventListener('mousedown', close); document.removeEventListener('keydown', escape) }
  }, [menu])
  const root = repo.path || ''
  const where = repo.path || label
  const status = checkoutStatus(repo)
  const commit = formatHistoryTitle(repo.commit)
  const run = async (fn: () => Promise<unknown>, done: string, failed: string) => {
    if (busy) return
    setMenu(false); setBusy(true); setNote(null)
    try {
      await fn()
      setNote(done ? { text: done } : null)
      onRefresh?.()
    } catch (cause) {
      setNote({ text: cause instanceof Error && !('response' in cause) ? cause.message || failed : gitActionError(cause) || failed, failed: true })
    } finally { setBusy(false) }
  }
  const push = () => { if (workspacePath) void run(() => workspaceGitApi.act(workspacePath, root, { op: 'push' }), `Pushed ${label}.`, `Could not push ${label}.`) }
  const ask = (message: string, done: string) => { if (onAskAgent) void run(() => onAskAgent(message), done, 'Could not open the chat. Try again.') }
  const remote = repo.count !== 'local only'
  const canPush = /^\d+ not pushed$/.test(repo.count || '') && Boolean(workspacePath)
  const tip = [commit ? `Last commit: “${commit}”` : '', ...status.extras].filter(Boolean).join('\n')
  return <div ref={ref} className="relative">
    <div className={`group/repo flex min-w-0 items-start gap-1 rounded-lg pr-0.5 hover:bg-muted ${repo.group ? 'pl-5' : 'pl-1.5'}`}>
      <button type="button" onClick={() => onOpen(root, Boolean(repo.changed) || !repo.path)} title={tip || undefined}
        aria-label={repo.changed ? `Review the edits not committed yet in ${where}` : `Open the folder ${where}`}
        className="flex min-w-0 flex-1 items-start gap-2 py-2 text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
        <GitBranch className="mt-0.5 h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
        <span className="min-w-0 flex-1 space-y-0.5">
          <span className="block truncate text-xs font-medium">{label}</span>
          {/* Another chat's worktree says whose it is (#5378). */}
          <span className="block truncate text-[11px] text-muted-foreground">{[repo.detail, repo.commit_at ? gitAgo(repo.commit_at) : '', maker].filter(Boolean).join(' · ')}</span>
        </span>
      </button>
      <span className="mt-1.5 flex shrink-0 items-center">
        {status.kind === 'changed' && <button type="button" data-testid="git-row-status" onClick={() => onOpen(root, true)} title={`${changedLabel(status.n, 'changed files')} not committed. Click to review them.`} className={pillClass}>{status.n} changed</button>}
        {status.kind === 'push' && <button type="button" data-testid="git-row-status" disabled={busy || !workspacePath} onClick={push} title={`${status.n} ${status.n === 1 ? 'commit' : 'commits'} not on the remote yet. Click to push.`} className={pillClass}>{busy ? 'Pushing…' : `${status.n} to push`}</button>}
        {status.kind === 'behind' && <span data-testid="git-row-status" title={`The remote has ${status.n} newer ${status.n === 1 ? 'commit' : 'commits'}`} className="px-1 py-0.5 text-[11px] tabular-nums text-muted-foreground">{status.n} behind</span>}
        {status.kind === 'ok' && <span data-testid="git-row-status" title="Up to date" className="px-1 py-0.5"><Check className="h-3 w-3 text-emerald-600 dark:text-emerald-400" aria-label="Up to date" /></span>}
        <button type="button" data-testid="git-row-more" aria-label={`More for ${label}`} aria-haspopup="menu" aria-expanded={menu} onClick={() => setMenu(v => !v)}
          className={`flex h-5 w-5 items-center justify-center rounded text-muted-foreground hover:bg-background/60 hover:text-foreground focus-visible:opacity-100 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring ${menu ? 'opacity-100' : 'opacity-40 group-hover/repo:opacity-100'}`}>
          <MoreHorizontal className="h-3.5 w-3.5" aria-hidden="true" />
        </button>
      </span>
    </div>
    {menu && <div role="menu" aria-label={label} data-testid="git-row-menu" className="absolute right-0 top-full z-50 -mt-1 max-w-[calc(100%-0.5rem)] w-60 rounded-md border border-border bg-card py-1 shadow-md">
      {(commit || status.extras.length > 0) && <div className="border-b border-border px-3 pb-1.5 pt-1 text-[11px] text-muted-foreground">
        {commit && <span className="block truncate italic" title={commit}>“{commit}”</span>}
        {status.extras.length > 0 && <span className="block">{status.extras.join(' · ')}</span>}
      </div>}
      {repo.changed ? <button type="button" role="menuitem" className={menuItemClass} onClick={() => { setMenu(false); onOpen(root, true) }}>Review changes</button> : null}
      <button type="button" role="menuitem" className={menuItemClass} onClick={() => { setMenu(false); onOpen(root, false) }}>Open files</button>
      {canPush && <button type="button" role="menuitem" disabled={busy} className={menuItemClass} onClick={push}>Push</button>}
      {onAskAgent && (remote
        ? <button type="button" role="menuitem" className={menuItemClass} onClick={() => ask(`Fetch ${where} from its remote (git fetch only, no pull or merge) and tell me what is new.`, 'Asked the agent in the chat to check the remote.')}>Check GitHub now</button>
        : <button type="button" role="menuitem" className={menuItemClass} onClick={() => ask(`Publish ${where} to GitHub. Ask me which account and repository name to use before creating anything, then add the remote and push.`, 'Asked the agent in the chat.')}>Publish to GitHub…</button>)}
      {workspacePath && canRevealInFinder() && <button type="button" role="menuitem" className={menuItemClass} onClick={() => void run(() => revealInFinder(workspacePath, root), '', 'This folder could not be opened.')}>{revealLabel()}</button>}
      {repo.path && <button type="button" role="menuitem" className={menuItemClass} onClick={() => { setMenu(false); void navigator.clipboard?.writeText(repo.path || '').then(() => setNote({ text: 'Path copied.' }), () => setNote({ text: 'Could not copy the path.', failed: true })) }}>Copy path</button>}
    </div>}
    {note && <p role={note.failed ? 'alert' : 'status'} className={`pb-1 text-[11px] ${repo.group ? 'pl-5' : 'pl-1.5'} ${note.failed ? 'text-destructive' : 'text-emerald-600 dark:text-emerald-400'}`}>{note.text}</p>}
  </div>
}

/** The project's Git map: every checkout with its branch and one status, grouped
 * under their repository (`group`); this chat's checkouts first, other checkouts
 * folded (approved mockup, 3 Dec). File counts are git's own (files not committed
 * yet). The Git title only shows or hides this list. A row opens that checkout's
 * edits, or its files when clean; its ⋯ menu has the last commit message, what
 * the one status leaves out, and the less used actions. Open or closed is
 * remembered per project in this browser. */
const fileCount = (n: number) => n.toLocaleString('en-US')
const compactFileCount = (n: number) => (n >= 1000 ? `${(n / 1000).toFixed(n >= 10000 ? 0 : 1).replace(/\.0$/, '')}k` : String(n))
// The server's refusals say what to do instead; show them as they are.
const errorText = (cause: unknown, fallback: string) => (cause as { response?: { data?: { error?: { message?: string } } } })?.response?.data?.error?.message || fallback

/** Too many files to track every reply's changes (#3878, approved mockup): the
 * server's stored verdict, the biggest folders, and the fixes. The server
 * decides and checks again; this only shows it and sends the click. */
/** The chat message Move out sends: the person and the agent decide together
 * (owner, 25 Nov), instead of the click moving the folder at once. */
export function moveOutMessage(folder: { path: string; files: number }, limit: CrewFileLimit) {
  return `This project folder has about ${fileCount(limit.files)} files, more than the ${fileCount(limit.limit)} replies can track, so not all changes are tracked. The biggest folder is "${folder.path}" (about ${fileCount(folder.files)} files).\n\nI'm thinking of moving "${folder.path}" out of the project. Before doing anything, check what it is and whether anything uses it (scripts, Git worktrees, running work), then suggest what to do: move it next to the project (files action=file_limit, operation=move), delete it if it is scratch, or leave it. Don't move or delete anything until I say so.`
}

// Read-only question: anyone in the project may ask, nothing changes from the click.
export function whatIsThisMessage(folder: { path: string; files: number }) {
  return `What is the folder "${folder.path}" in this project (about ${fileCount(folder.files)} files)? I don't know what it is or where it came from. Look through its contents yourself: which kinds of files it holds, a few sample names, how big it is, when it last changed, and any README, package or config file inside it. Check whether a tool, script or app made it (a build, dependency install, cache, download, backup or copied project) and whether anything here still uses it (scripts, Git worktrees, running work). Tell me in plain words what it is, then whether it looks safe to ignore, move out of the project or delete. Don't change anything.`
}

export function FileLimitBox({ limit, workspacePath, onAskAgent, onOpenFolder, expanded, onToggleExpanded }: { limit: CrewFileLimit; workspacePath?: string; onAskAgent?: (message: string) => Promise<void>; onOpenFolder?: (path: string) => void; expanded?: boolean; onToggleExpanded?: () => void }) {
  const [busy, setBusy] = useState('')
  const [note, setNote] = useState<{ text: string; failed?: boolean } | null>(null)
  const [report, setReport] = useState(limit)
  const [localExpanded, setLocalExpanded] = useState(false)
  const [showAllFolders, setShowAllFolders] = useState(false)
  const isExpanded = expanded ?? localExpanded
  const toggleExpanded = onToggleExpanded ?? (() => setLocalExpanded(v => !v))
  const askAgent = async (folder: { path: string; files: number }, what = false) => {
    if (!onAskAgent) return
    setBusy(what ? `what:${folder.path}` : folder.path); setNote(null)
    try {
      await onAskAgent(what ? whatIsThisMessage(folder) : moveOutMessage(folder, report))
      setNote({ text: what ? `Asked the agent what ${folder.path} is, in the chat.` : `Asked the agent about ${folder.path} in the chat. Nothing moves until you agree there.` })
    } catch {
      setNote({ text: 'Could not open the chat. Try again.', failed: true })
    } finally { setBusy('') }
  }
  // The desktop app shows the folder in Finder or File Explorer; the server resolves it inside this project.
  const canReveal = Boolean(workspacePath) && typeof window.electronAPI?.openEditor === 'function'
  const revealLabel = /Windows/i.test(navigator.userAgent) ? 'File Explorer' : 'Finder'
  const reveal = async (folder: { path: string }) => {
    if (!canReveal) return
    setNote(null)
    try {
      const { data } = await api.post<{ launch?: { reveal?: string }; request_id?: string }>('/api/workspace-editor', { workspace_path: workspacePath, op: 'reveal', file: folder.path }, { skipSessionContext: true })
      if (!data.launch?.reveal || !data.request_id) throw new Error('This folder could not be opened.')
      const result = await window.electronAPI!.openEditor!({ reveal: data.launch.reveal, requestId: data.request_id })
      if (!result.ok) throw new Error(result.error)
    } catch (cause) {
      setNote({ text: cause instanceof Error && !('response' in cause) ? cause.message : errorText(cause, 'This folder could not be opened.'), failed: true })
    }
  }
  // Ignore writes /<folder>/ into the project's own .gitignore on the server and counts again (#3878).
  const ignore = async (folder: { path: string }) => {
    if (!workspacePath) return
    setBusy(`ignore:${folder.path}`); setNote(null)
    try {
      const { data } = await api.post<{ report: CrewFileLimit }>('/api/workspace-snapshots', {}, { params: { workspace_path: workspacePath, op: 'file_limit_ignore', folder: folder.path } })
      setReport(current => ({ ...current, ...data.report }))
      setNote({ text: `${folder.path} is in the project's .gitignore now; file tracking leaves it out. Remove the line to track it again.` })
    } catch (cause) {
      setNote({ text: errorText(cause, `Could not ignore ${folder.path}. Try again.`), failed: true })
    } finally { setBusy('') }
  }
  const checkAgain = async () => {
    if (!workspacePath) return
    setBusy('check'); setNote(null)
    try {
      const { data } = await api.post<{ report: CrewFileLimit }>('/api/workspace-snapshots', {}, { params: { workspace_path: workspacePath, op: 'file_limit_check' } })
      setReport(current => ({ ...current, ...data.report }))
      setNote({ text: data.report.over ? 'Checked: still too many files.' : 'Checked: all changes are tracked again.' })
    } catch (cause) {
      setNote({ text: errorText(cause, 'Could not check again. Try again.'), failed: true })
    } finally { setBusy('') }
  }
  const folders = report.folders ?? []
  const visibleFolders = showAllFolders ? folders : folders.slice(0, 2)
  const hiddenCount = folders.length - visibleFolders.length
  if (!report.over) return note ? <p role="status" className="ml-3 mt-1 text-[11px] text-emerald-700 dark:text-emerald-400">{note.text}</p> : null
  return <section aria-label="Changes not fully tracked" className="ml-3 mt-1 rounded-md border border-amber-500/30 bg-muted/40 text-xs">
    <button
      type="button"
      data-testid="file-limit-toggle"
      aria-expanded={isExpanded}
      onClick={toggleExpanded}
      className="flex w-full items-center justify-between gap-2 px-2 py-1.5 text-left text-[11px] hover:bg-muted/60 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
    >
      <span className="flex min-w-0 items-center gap-1.5 truncate">
        <TriangleAlert className="h-3.5 w-3.5 shrink-0 text-amber-600 dark:text-amber-400" aria-hidden="true" />
        <span className="truncate"><strong className="font-medium text-foreground">{fileCount(report.files)}</strong> files <span className="text-muted-foreground">(limit {fileCount(report.limit)})</span></span>
      </span>
      <span className="flex shrink-0 items-center gap-1 font-medium text-amber-700 dark:text-amber-400">
        {report.can_fix ? 'Fix' : 'Details'}
        <ChevronRight className={`h-3 w-3 transition-transform ${isExpanded ? 'rotate-90' : ''}`} aria-hidden="true" />
      </span>
    </button>
    {isExpanded && <div className="space-y-2 border-t border-border/70 px-2.5 py-2">
      <p className="text-[11px] leading-4 text-muted-foreground">
        Replies track up to {fileCount(report.limit)} files. Repo changes are still tracked, but edits outside them can’t be undone.
      </p>
      {folders.length > 0 && <div>
        <p className="text-[11px] font-medium text-muted-foreground">Biggest folders</p>
        <ul className="mt-1 divide-y divide-border/70">{visibleFolders.map(folder => <li key={folder.path} className="space-y-1.5 py-1.5 first:pt-1 last:pb-0.5">
          {/* Line 1: full readable folder name + compact count. */}
          <button type="button" disabled={!onOpenFolder} onClick={() => onOpenFolder?.(folder.path)} title={`Open ${folder.path} in Files`} className="group/folder flex w-full min-w-0 items-center gap-1.5 rounded text-left enabled:hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
            <Folder className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
            <span className="min-w-0 flex-1 truncate text-xs font-medium group-enabled/folder:group-hover/folder:underline">{folder.path}</span>
            <span className="shrink-0 font-mono text-[11px] tabular-nums text-muted-foreground">{fileCount(folder.files)}</span>
          </button>
          {/* Line 2: action buttons on their own row so narrow panels never crush folder names. */}
          {(canReveal || onAskAgent || (report.can_fix && workspacePath)) && (
            <div className="flex flex-wrap items-center gap-1.5 pl-5">
              {report.can_fix && workspacePath && <button type="button" disabled={Boolean(busy)} title={`Add /${folder.path}/ to the project's .gitignore so file tracking leaves it out`} onClick={() => void ignore(folder)} className="rounded-md border border-border bg-background px-2 py-0.5 text-[11px] hover:bg-muted disabled:opacity-50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">{busy === `ignore:${folder.path}` ? 'Ignoring…' : 'Ignore'}</button>}
              {report.can_fix && onAskAgent && <button type="button" disabled={Boolean(busy)} title="Ask the agent in chat to check this folder and suggest what to do" onClick={() => void askAgent(folder)} className="rounded-md border border-border bg-background px-2 py-0.5 text-[11px] hover:bg-muted disabled:opacity-50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">{busy === folder.path ? 'Asking…' : 'Move out'}</button>}
              {onAskAgent && <button type="button" data-testid="file-limit-what" disabled={Boolean(busy)} title={`Ask the agent in chat what ${folder.path} is and whether it is safe to ignore, move or delete. Nothing changes.`} onClick={() => void askAgent(folder, true)} className="inline-flex items-center gap-1 rounded-md border border-border bg-background px-2 py-0.5 text-[11px] hover:bg-muted disabled:opacity-50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"><Sparkles className="h-3 w-3" aria-hidden="true" />{busy === `what:${folder.path}` ? 'Asking…' : 'What is this?'}</button>}
              {canReveal && <button type="button" title={`Show ${folder.path} in ${revealLabel}`} aria-label={`Show ${folder.path} in ${revealLabel}`} onClick={() => void reveal(folder)} className="flex h-6 w-6 items-center justify-center rounded-md text-muted-foreground hover:bg-background hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"><FolderOpen className="h-3.5 w-3.5" aria-hidden="true" /></button>}
            </div>
          )}
        </li>)}</ul>
        {folders.length > 2 && (
          <button
            type="button"
            data-testid="file-limit-show-more"
            onClick={() => setShowAllFolders(v => !v)}
            className="mt-1 text-[11px] font-medium text-muted-foreground hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            {showAllFolders ? 'Show fewer' : `Show ${hiddenCount} more`}
          </button>
        )}
      </div>}
      {note && <p role={note.failed ? 'alert' : 'status'} className={`text-[11px] ${note.failed ? 'text-destructive' : 'text-muted-foreground'}`}>{note.text}</p>}
      {report.can_fix
        ? <div className="flex flex-wrap items-center gap-2 pt-0.5"><button type="button" disabled={Boolean(busy)} onClick={() => void checkAgain()} className="rounded-md border border-border bg-background px-2 py-0.5 text-[11px] hover:bg-muted disabled:opacity-50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">{busy === 'check' ? 'Checking…' : 'Check again'}</button><span className="text-[11px] text-muted-foreground">Ignore updates .gitignore; Move out asks in chat first.</span></div>
        : <p className="text-[11px] text-muted-foreground">Only the project owner can move or ignore folders, on their Mac. Ask them, or ask the agent "why aren't all my changes tracked?".</p>}
    </div>}
  </section>
}

/** Returns true if active GitHub login/orgs reach repo's owner, false if orgs are known and don't match, or null when unknown. */
export function isGitHubRepoReachable(githubRepo?: string, login?: string, orgs?: string[]): boolean | null {
  if (!githubRepo || !login) return null
  const owner = githubRepo.split('/')[0]?.trim().toLowerCase()
  if (!owner) return null
  if (owner === login.trim().toLowerCase()) return true
  if (!orgs || orgs.length === 0) return null
  return orgs.some(org => org.trim().toLowerCase() === owner)
}

export type ChatChangesGitHub = {
  connected: boolean
  login?: string
  orgs?: string[]
  onOpen?: () => void
}

export type ChatChangesProjectMode = {
  active: boolean
  onChange?: (mode: 'on' | 'off') => Promise<unknown>
}

function formatHistoryTitle(title?: string) {
  return title === 'Version history turned on' ? 'Backup & history turned on' : title
}

export function ChatChangesRow({ section, storageKey, onOpen, onTerminal, workspacePath, projectDisplayName, onAskAgent, github, onOpenFiles, onOpenVersionHistory, onRefresh, projectMode, gitActions, chatSessionId }: {
  section?: CrewPanelSection
  /** The chat shown next to the panel: its checkouts are listed first, under "This chat". */
  chatSessionId?: string
  storageKey: string
  onOpen: (repoRoot?: string, changed?: boolean) => void
  onTerminal?: () => void
  workspacePath?: string
  projectDisplayName?: string
  onAskAgent?: (message: string) => Promise<void>
  github?: ChatChangesGitHub
  onOpenFiles?: () => void
  onOpenVersionHistory?: (tab?: 'unsaved' | 'history' | 'backup') => void
  onRefresh?: () => void
  projectMode?: ChatChangesProjectMode
  gitActions?: ReactNode
}) {
  const [state, setState] = usePersistentTab(storageKey, 'open', states)
  const [vhOffState, setVhOffState] = usePersistentTab(`${storageKey}:vh-off`, 'closed', states)
  const [vhBusy, setVhBusy] = useState('')
  const [vhNote, setVhNote] = useState<{ text: string; failed?: boolean } | null>(null)
  const [fileLimitOpen, setFileLimitOpen] = useState(false)
  // Other chats' checkouts fold to one line (approved mockup, 3 Dec); remembered per project.
  const [othersState, setOthersState] = usePersistentTab(`${storageKey}:others`, 'closed', states)
  const vh: VersionHistoryStatus | undefined = section?.version_history
  const developerMode = projectMode?.active === true
  // Which checkouts this chat edited in (git-first Changes, owner 2 Dec). The header's count is this
  // chat's, so it is read whenever there are checkouts; it reloads only when the project's count changes.
  const chatCheckouts = useChatCheckouts(workspacePath || '', chatSessionId || '', section?.changed ?? 0, !!section?.rows.length && !!chatSessionId)

  const runVhAction = async (kind: string, fn: () => Promise<void>, successText?: string) => {
    if (vhBusy) return
    setVhBusy(kind)
    setVhNote(null)
    try {
      await fn()
      if (successText) setVhNote({ text: successText })
      onRefresh?.()
    } catch (cause) {
      setVhNote({ text: gitActionError(cause), failed: true })
    } finally {
      setVhBusy('')
    }
  }

  if (!section) return null
  const open = state === 'open'

  // Simple Backup & history block for non-git folders or folders in simple mode (#4941).
  // In Developer mode, show the full Git drawer instead (with Initialize Git when no repo exists yet, #5134).
  const showBackupHistory = Boolean(
    vh &&
    vh.state !== 'git' &&
    !(developerMode && (vh.state === 'off' || (vh.state === 'simple' && section.rows.length > 0))),
  )
  if (showBackupHistory && vh) {
    const isInactive = vh.state === 'off' || vh.state === 'blocked'
    const vhOpen = isInactive ? vhOffState === 'open' : open
    const toggleVhOpen = () => {
      if (isInactive) setVhOffState(vhOpen ? 'closed' : 'open')
      else setState(open ? 'closed' : 'open')
    }
    const unsaved = vh.unsaved_count ?? 0
    const pendingBackup = vh.backup_pending ?? 0
    const vhLabel = projectDisplayName || vh.folder_name
    const vhLatestTitle = formatHistoryTitle(vh.latest_title)
    const openHistoryPane = (tab?: 'unsaved' | 'history' | 'backup') => {
      if (onOpenVersionHistory) onOpenVersionHistory(tab)
      else onOpen(undefined, true)
    }
    const detail = vh.state === 'blocked'
      ? 'Unavailable'
      : vh.state === 'off'
        ? 'Off'
        : vh.backup_repo
          ? (vh.backup_paused ? 'Backup paused' : pendingBackup > 0 ? `${pendingBackup} to sync` : 'Backed up')
          : 'Not backed up'

    return <div data-testid="right-menu-version-history">
      <div className="flex items-center">
        <div className="min-w-0 flex-1">
          <WorkspaceContextRow
            icon={History}
            testId={TID.CONTEXT_BACKUP}
            hint="Save restore points and optional private online backup for this project folder."
            onClick={toggleVhOpen}
            detail={<span className="inline-flex max-w-full items-center justify-end gap-1.5">
              <span className="min-w-0 truncate" title={detail}>{detail}</span>
              <ChevronRight className={`h-3 w-3 shrink-0 transition-transform ${vhOpen ? 'rotate-90' : ''}`} aria-label={vhOpen ? 'Hide backup and history' : 'Show backup and history'} />
            </span>}
          >Backup &amp; history</WorkspaceContextRow>
        </div>
        {unsaved > 0 && (
          <button
            type="button"
            onClick={() => openHistoryPane('unsaved')}
            aria-label={`${unsaved} unsaved ${unsaved === 1 ? 'file' : 'files'}: review them`}
            title={`${unsaved} unsaved ${unsaved === 1 ? 'file' : 'files'}. Click to review.`}
            className="shrink-0 whitespace-nowrap rounded px-1 py-0.5 font-mono text-[11px] font-medium tabular-nums text-amber-600 underline-offset-2 hover:bg-background/40 hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring dark:text-amber-400"
          >±{unsaved}</button>
        )}
        {onOpenFiles && (
          <button
            type="button"
            onClick={onOpenFiles}
            aria-label="Open files"
            title="Open project files"
            className="flex h-8 w-7 shrink-0 items-center justify-center rounded-md text-muted-foreground hover:bg-background/40 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            <FolderOpen className="h-3.5 w-3.5" aria-hidden="true" />
          </button>
        )}
        {onTerminal && (
          <button
            type="button"
            onClick={onTerminal}
            aria-label="Open terminal"
            title="Open a terminal in this project folder (Ctrl+`)"
            className="flex h-8 w-7 shrink-0 items-center justify-center rounded-md text-muted-foreground hover:bg-background/40 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            <SquareTerminal className="h-3.5 w-3.5" aria-hidden="true" />
          </button>
        )}
      </div>

      {vhOpen && vh.state === 'off' && (
        <div data-testid="rm-vh-optin" className="ml-3 mt-1 space-y-2 rounded-lg border border-border bg-background/60 p-2 text-xs">
          <p className="text-[11px] leading-4 text-muted-foreground">
            Save restore points across chats &amp; optionally back up this folder privately.
          </p>
          <div className="flex flex-wrap items-center gap-1.5">
            {vh.can_write && workspacePath && (
              <button
                type="button"
                data-testid="rm-vh-turn-on"
                disabled={Boolean(vhBusy)}
                onClick={() => void runVhAction('init', async () => { await workspaceGitApi.versionHistoryInit(workspacePath) }, 'Backup & history turned on.')}
                className="rounded-md bg-primary px-2 py-0.5 text-[11px] font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
              >
                {vhBusy === 'init' ? 'Turning on…' : 'Turn on'}
              </button>
            )}
            <button
              type="button"
              onClick={() => openHistoryPane('unsaved')}
              className="rounded-md border border-border bg-background px-2 py-0.5 text-[11px] hover:bg-muted"
            >View changes</button>
          </div>
          {vhNote && <p role={vhNote.failed ? 'alert' : 'status'} className={`text-[11px] ${vhNote.failed ? 'text-destructive' : 'text-emerald-600 dark:text-emerald-400'}`}>{vhNote.text}</p>}
        </div>
      )}

      {vhOpen && vh.state === 'blocked' && (
        <div data-testid="rm-vh-blocked" className="ml-3 mt-1 space-y-1.5 rounded-lg border border-amber-500/35 bg-amber-500/10 p-2 text-xs">
          <p className="text-[11px] leading-4 text-muted-foreground">{vh.blocked_reason}</p>
          <button
            type="button"
            onClick={() => openHistoryPane('unsaved')}
            className="rounded-md border border-border bg-background px-2 py-0.5 text-[11px] hover:bg-muted"
          >View this chat’s changes</button>
        </div>
      )}

      {vhOpen && vh.state === 'simple' && (
        <div data-testid="rm-vh-active" className="ml-3 mt-1 space-y-1">
          <button
            type="button"
            onClick={() => openHistoryPane(unsaved > 0 ? 'unsaved' : 'history')}
            className="group/vh flex w-full min-w-0 items-start gap-2 rounded-lg px-1.5 py-1.5 text-left hover:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            <FileText className="mt-0.5 h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
            <span className="min-w-0 flex-1 space-y-0.5">
              <span className="flex min-w-0 items-baseline gap-2">
                <span className="min-w-0 flex-1 truncate text-xs font-medium">{vhLabel}</span>
                <span className={`shrink-0 whitespace-nowrap text-[11px] font-medium ${unsaved > 0 ? 'text-amber-600 dark:text-amber-400' : 'text-emerald-600 dark:text-emerald-400'}`}>
                  {unsaved > 0 ? `${unsaved} unsaved` : 'All saved'}
                </span>
              </span>
              <span className="block truncate text-[11px] text-muted-foreground">
                {[vh.auto_save ? 'Auto-save on' : 'Manual save', vh.latest_at ? gitAgo(vh.latest_at) : ''].filter(Boolean).join(' · ')}
              </span>
              {vhLatestTitle && (
                <span title={vhLatestTitle} className="block truncate text-[11px] italic text-muted-foreground/80">
                  “{vhLatestTitle}”
                </span>
              )}
            </span>
            {unsaved > 0
              ? <FileDiff className="mt-0.5 h-3.5 w-3.5 shrink-0 text-amber-600 dark:text-amber-400" aria-label="Unsaved changes" />
              : <History className="mt-0.5 h-3.5 w-3.5 shrink-0 text-muted-foreground/60" aria-label="History" />}
          </button>

          <div className="rounded-md border border-border bg-muted/40 px-2 py-1 text-[11px] text-muted-foreground">
            <div className="flex items-center justify-between gap-2">
              <span className="flex min-w-0 items-center gap-1.5 truncate">
                <span aria-hidden="true" className={`h-1.5 w-1.5 shrink-0 rounded-full ${
                  !vh.backup_repo
                    ? 'bg-muted-foreground/50'
                    : vh.backup_paused || pendingBackup > 0
                      ? 'bg-amber-500'
                      : 'bg-emerald-500'
                }`} />
                {vh.backup_repo
                  ? <span className="truncate">Backup: <strong className="font-medium text-foreground">Private</strong>{pendingBackup > 0 && !vh.backup_paused ? ` · ${pendingBackup} waiting` : ''}</span>
                  : <span className="truncate">Not backed up</span>}
              </span>
              <span className="flex shrink-0 items-center gap-1">
                {vh.can_write && workspacePath && unsaved > 0 && (
                  <button
                    type="button"
                    data-testid="rm-vh-save-now"
                    disabled={Boolean(vhBusy)}
                    onClick={() => void runVhAction(
                      'save',
                      async () => { await workspaceGitApi.versionHistorySave(workspacePath, { sync: Boolean(vh.backup_repo && !vh.backup_paused && vh.github_connected) }) },
                      'Version saved.',
                    )}
                    className="rounded bg-primary/10 px-1.5 py-0.5 text-[11px] font-medium text-primary hover:bg-primary/20 disabled:opacity-50"
                  >
                    {vhBusy === 'save' ? 'Saving…' : 'Save'}
                  </button>
                )}
                <button
                  type="button"
                  data-testid="rm-vh-backup-action"
                  disabled={Boolean(vhBusy)}
                  onClick={() => {
                    if (vh.backup_repo && !vh.backup_paused && pendingBackup > 0 && vh.can_write && workspacePath) {
                      void runVhAction('sync', async () => { await workspaceGitApi.versionHistoryBackupSync(workspacePath, unsaved > 0) }, 'Backed up online.')
                      return
                    }
                    openHistoryPane('backup')
                  }}
                  className="rounded px-1.5 py-0.5 text-[11px] font-medium text-foreground hover:bg-background/70 disabled:opacity-50"
                >
                  {vhBusy === 'sync' ? 'Syncing…' : vh.backup_repo ? (pendingBackup > 0 && !vh.backup_paused ? 'Sync' : 'Manage') : 'Back up'}
                </button>
              </span>
            </div>
            {vh.backup_repo && (
              <a
                href={`https://github.com/${vh.backup_repo}`}
                target="_blank"
                rel="noopener noreferrer"
                data-testid="rm-vh-backup-link"
                title={`Open ${vh.backup_repo} on GitHub`}
                className="mt-1 inline-flex max-w-full items-center gap-1 truncate text-[11px] text-primary hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
              >
                <span className="truncate font-mono">{vh.backup_repo}</span>
                <ExternalLink className="h-3 w-3 shrink-0" aria-hidden="true" />
              </a>
            )}
          </div>
          {vhNote && <p role={vhNote.failed ? 'alert' : 'status'} className={`px-1 text-[11px] ${vhNote.failed ? 'text-destructive' : 'text-emerald-600 dark:text-emerald-400'}`}>{vhNote.text}</p>}
        </div>
      )}
    </div>
  }

  const emptyDeveloperGit = developerMode && vh?.state === 'off' && !section.rows.length && !section.error
  if (!section.error && !section.rows.length && !emptyDeveloperGit) return null
  const repoRow = (repo: CrewPanelRow) => <CheckoutRow key={repo.id} repo={repo}
    label={!repo.path && !repo.group && projectDisplayName ? projectDisplayName : repo.label}
    maker={checkoutMaker(chatCheckouts, repo.path ?? repo.id)}
    workspacePath={workspacePath} onOpen={onOpen} onAskAgent={onAskAgent} onRefresh={onRefresh} />
  const githubStrip = github && <div className="ml-3 mt-1 flex items-center justify-between gap-2 rounded-md border border-border bg-muted/40 px-2 py-1 text-[11px] text-muted-foreground">
    <span className="flex min-w-0 items-center gap-1.5 truncate">
      <span aria-hidden="true" className={`h-1.5 w-1.5 shrink-0 rounded-full ${github.connected ? 'bg-emerald-500' : 'bg-muted-foreground/50'}`} />
      {github.connected && github.login
        ? <span title={`GitHub: @${github.login}`} className="truncate">GitHub: <strong className="font-medium text-foreground">@{github.login}</strong></span>
        : <span className="truncate">GitHub: Not connected</span>}
    </span>
    <span className="flex shrink-0 items-center gap-1">
      {(vh?.has_history_config || vh?.state === 'simple') && vh.can_write && workspacePath && (
        <button
          type="button"
          data-testid="rm-vh-simple-view"
          disabled={Boolean(vhBusy)}
          onClick={() => void runVhAction('simple', async () => {
            await workspaceGitApi.versionHistorySettings(workspacePath, { mode: 'simple' })
            if (projectMode?.onChange && projectMode.active) {
              await projectMode.onChange('off')
            }
          })}
          className="rounded px-1.5 py-0.5 text-[11px] font-medium text-primary hover:bg-background/70 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-50"
        >Simple view</button>
      )}
      {github.onOpen && <button type="button" onClick={github.onOpen} className="shrink-0 rounded px-1.5 py-0.5 text-[11px] font-medium text-foreground hover:bg-background/70 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">{github.connected ? 'Switch' : 'Connect'}</button>}
    </span>
  </div>
  const rows: ReactNode[] = []
  const heading = (key: string, text: string) => <p key={key} data-testid={`git-group-${key}`} className="px-1.5 pt-2 text-[10px] font-semibold uppercase tracking-wider text-muted-foreground">{text}</p>
  const pushRows = (list: CrewPanelRow[], prefix: string) => {
    const sorted = sortGitRows(list)
    sorted.forEach((repo, i) => {
      if (repo.group && repo.group !== sorted[i - 1]?.group) {
        rows.push(<p key={`${prefix}group:${repo.group}`} className="flex items-center gap-2 px-1.5 pt-2 text-xs font-semibold"><GitBranch className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />{repo.group}</p>)
      }
      rows.push(repoRow(repo))
    })
  }
  // This chat's checkouts first, then the rest folded to one line with its changed count.
  const chatRoots = new Set((chatCheckouts?.checkouts ?? []).map(item => item.root))
  const mine = section.rows.filter(repo => chatRoots.has(repo.path ?? repo.id))
  const sumChanged = (list: CrewPanelRow[]) => list.reduce((n, repo) => n + (repo.changed_files || 0), 0)
  if (mine.length) {
    rows.push(heading('this-chat', 'This chat'))
    pushRows(mine, 'mine:')
    const rest = section.rows.filter(repo => !chatRoots.has(repo.path ?? repo.id))
    if (rest.length) {
      const othersOpen = othersState === 'open'
      const restChanged = sumChanged(rest)
      rows.push(<p key="other" className="flex items-center gap-1.5 px-1.5 pt-2 text-[10px] font-semibold uppercase tracking-wider text-muted-foreground">
        <button type="button" data-testid="git-group-other" aria-expanded={othersOpen} onClick={() => setOthersState(othersOpen ? 'closed' : 'open')} className="inline-flex items-center gap-1 rounded uppercase tracking-wider hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
          <ChevronRight className={`h-3 w-3 shrink-0 transition-transform ${othersOpen ? 'rotate-90' : ''}`} aria-hidden="true" />Other checkouts ({rest.length})
        </button>
        {!othersOpen && restChanged > 0 && <span className="normal-case tracking-normal text-amber-600 dark:text-amber-400">· {restChanged} changed</span>}
      </p>)
      if (othersOpen) pushRows(rest, 'other:')
    }
  } else pushRows(section.rows, '')
  // The Git line shows or hides the list; its arrow only shows which. It says the server's
  // "5 repositories · 3 worktrees" (owner, 3 Dec: worktrees stay visible on the Git line).
  const checkouts = section.rows.length
  const fullDetail = emptyDeveloperGit ? 'No repo' : section.detail || (section.error ? 'Unavailable' : `${checkouts} ${checkouts === 1 ? 'checkout' : 'checkouts'}`)
  // Short so it fits next to the count (owner, 3 Dec): "5 repos · 3 wt"; the full words on hover.
  const detail = shortGitDetail(fullDetail)
  const detailTitle = fullDetail
  // The count is this chat's checkouts' files not committed (approved mockup, 3 Dec); "Nothing to
  // commit" when they are clean; none when this chat has no checkout. Without a chat it is the
  // project's count, as before.
  const mineChanged = mine.filter(repo => repo.changed_files)
  const headCount = mine.length ? sumChanged(mine) : chatSessionId ? 0 : section.changed || 0
  const headScope = mine.length ? "in this chat's checkouts" : 'in this project'
  const reviewCount = () => mineChanged.length === 1 ? onOpen(mineChanged[0].path || '', true) : onOpen(undefined, true)
  // The terminal sits on the Git line (owner, 20 Nov: "it should be in the git row only"), not as a row of its own.
  return <div>
    <div className="flex items-center">
    <div className="min-w-0 flex-1"><WorkspaceContextRow icon={Github} testId={TID.CONTEXT_BACKUP} hint="This project’s repositories and worktrees, each with its branch and whether it is pushed. Click a repository to see its files." onClick={() => setState(open ? 'closed' : 'open')}
      detail={<span className="inline-flex max-w-full items-center justify-end gap-1.5"><span className="min-w-0 truncate" title={detailTitle}>{detail}</span>
      <ChevronRight className={`h-3 w-3 shrink-0 transition-transform ${open ? 'rotate-90' : ''}`} aria-label={open ? 'Hide repositories' : 'Show repositories'} /></span>}>Git</WorkspaceContextRow></div>
    {/* The count is its own button: it opens the review of those files. */}
    {/* The warning opens the Git list and expands FileLimitBox where Check again, Ignore, and Move out live. */}
    {section.file_limit?.over && <button type="button" onClick={() => { if (!open) { setState('open'); setFileLimitOpen(true) } else { setFileLimitOpen(v => !v) } }} aria-expanded={open && fileLimitOpen} aria-label="Not fully tracked: too many files in this project folder" title={`Changes are not fully tracked: about ${fileCount(section.file_limit.files)} files (limit ${fileCount(section.file_limit.limit)}). Click to see why and what to do.`} className="flex shrink-0 items-center gap-1 whitespace-nowrap rounded px-1 py-0.5 text-[11px] font-medium text-amber-600 underline-offset-2 hover:bg-background/40 hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring dark:text-amber-400"><TriangleAlert className="h-3 w-3 shrink-0" aria-hidden="true" />{compactFileCount(section.file_limit.files)} files</button>}
    {headCount > 0 && !section.file_limit?.over && <button type="button" data-testid="git-head-count" onClick={reviewCount} aria-label={`${changedLabel(headCount, 'changed files')} ${headScope}: review them`} title={`${changedLabel(headCount, 'changed files')} not committed ${headScope}. Click to review them.`} className={`${pillClass} font-mono`}>±{headCount}</button>}
    {headCount === 0 && mine.length > 0 && !section.file_limit?.over && <span data-testid="git-head-count" title="This chat's checkouts have nothing to commit" className="shrink-0 whitespace-nowrap px-1 py-0.5 text-[11px] text-muted-foreground">Nothing to commit</span>}
    {onTerminal && <button type="button" onClick={onTerminal} aria-label="Open terminal" title="Open a terminal in this project folder (Ctrl+`)" className="flex h-8 w-7 shrink-0 items-center justify-center rounded-md text-muted-foreground hover:bg-background/40 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"><SquareTerminal className="h-3.5 w-3.5" aria-hidden="true" /></button>}
    </div>
    {open && section.file_limit?.over && <FileLimitBox key={`${section.file_limit.checked_at}:${section.file_limit.can_fix}`} limit={section.file_limit} workspacePath={workspacePath} onAskAgent={onAskAgent} onOpenFolder={path => onOpen(path, false)} expanded={fileLimitOpen} onToggleExpanded={() => setFileLimitOpen(v => !v)} />}
    {open && githubStrip}
    {open && gitActions}
    {open && emptyDeveloperGit && (
      <div data-testid="rm-git-empty" className="ml-3 mt-1 space-y-2 rounded-lg border border-border bg-background/60 p-2 text-xs">
        <p className="text-[11px] leading-4 text-muted-foreground">
          No Git repository in this folder yet.
        </p>
        <div className="flex flex-wrap items-center gap-1.5">
          {vh?.can_write && workspacePath && (
            <button
              type="button"
              data-testid="rm-git-init"
              disabled={Boolean(vhBusy)}
              onClick={() => void runVhAction('git-init', async () => {
                await workspaceGitApi.versionHistoryInit(workspacePath)
                await workspaceGitApi.versionHistorySettings(workspacePath, { mode: 'git' })
              }, 'Git repository initialized.')}
              className="rounded-md bg-primary px-2 py-0.5 text-[11px] font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
            >
              {vhBusy === 'git-init' ? 'Initializing…' : 'Initialize Git'}
            </button>
          )}
          {onOpenFiles && (
            <button
              type="button"
              onClick={onOpenFiles}
              className="rounded-md border border-border bg-background px-2 py-0.5 text-[11px] hover:bg-muted"
            >Open files</button>
          )}
        </div>
        {vhNote && <p role={vhNote.failed ? 'alert' : 'status'} className={`text-[11px] ${vhNote.failed ? 'text-destructive' : 'text-emerald-600 dark:text-emerald-400'}`}>{vhNote.text}</p>}
      </div>
    )}
    {open && rows.length > 0 && <div className="mt-1 space-y-0.5 pl-3">{rows}</div>}
  </div>
}

