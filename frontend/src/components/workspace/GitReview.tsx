import { useEffect, useMemo, useRef, useState } from 'react'
import { PanelLeft, RefreshCw, Wrench } from 'lucide-react'
import { ChangesCommit } from './ChangesCommit'
import { chatFileDragProps } from '../../utils/chatFileDrag'
import { HideTestsSwitch } from './HideTestsSwitch'
import { isTestPath, useHideTests } from '../../utils/hideTests'
import { ReplyFileViewer } from './ReplyFileViewer'
import { ConflictSection, type AskAgent, type RunAction } from './GitExtras'
import { WorktreeScripts } from './WorktreeScripts'
import { gitActionError, requestOpenDevPreview, workspaceGitApi, type GitBranchCompare, type GitChangedFile, type GitRepo } from '../../services/workspaceGit'
import { shownFilePath } from '../../utils/replyFileChanges'
import type { DiffLineAnchor } from '../ui/DiffRenderer'
import { selectDiffReviewBatch, useDiffReviewBatchStore } from '../../stores/useDiffReviewBatchStore'
import { diffReviewBatchKey, type DiffReviewComment } from '../../utils/diffReviewBatch'
import { DiffReviewBatchTray, FileCommentCountBadge } from './DiffReviewBatch'
import { chatChangedPaths, chatPathsInRepo, checkoutMaker, isChatPath, useChatCheckouts } from '../../utils/chatChangedPaths'

export type Scope = 'uncommitted' | 'branch'
type Row = { repo: string; path: string; label: string; added?: number; removed?: number; binary?: boolean }
/** Who a row's change is from, as far as this chat can tell (#5364). */
type Source = 'chat' | 'other' | 'committed'
const sourceTag: Record<Source, { label: string; title: string; className: string }> = {
  chat: { label: 'this chat', title: 'This chat changed this file', className: 'bg-primary/10 text-primary' },
  other: { label: 'other', title: 'Not changed by this chat: another chat, a teammate or an edit by hand. Commit and Revert here leave it alone unless you choose All files.', className: 'border border-border text-muted-foreground' },
  committed: { label: 'committed', title: 'Already committed on this branch, not by this chat', className: 'bg-muted text-muted-foreground' },
}

const iconButton = 'inline-flex h-6 w-6 items-center justify-center rounded text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'
const select = 'max-w-44 rounded border border-border bg-background px-1.5 py-0.5 text-xs text-foreground'
const uncommittedLabel: Record<GitChangedFile['status'], string> = { untracked: 'New', added: 'Added', deleted: 'Deleted', renamed: 'Renamed', conflict: 'Conflict', modified: '' }
const plural = (n: number, word: string) => `${n} ${word}${n === 1 ? '' : 's'}`
// Git decides what is shown (owner, 2 Dec: git-first Changes); this chat's files are tagged in both.
const scopeLabel: Record<Scope, string> = { uncommitted: 'Not committed', branch: 'Branch' }
const scopeTitle: Record<Scope, string> = { uncommitted: 'Files not committed yet, as the Git panel counts them', branch: 'What this branch adds on top of its base, as its pull request shows it' }

function splitFilePath(path: string): { name: string; dir: string } {
  const clean = path.replace(/\/+$/, '')
  const idx = clean.lastIndexOf('/')
  if (idx < 0) return { name: path, dir: '' }
  return { name: clean.slice(idx + 1) + (path.endsWith('/') ? '/' : ''), dir: clean.slice(0, idx + 1) }
}

/** Git review of a Crew folder (PLAT-746-200, #4894). Uncommitted: working files vs the
 * latest commit. Branch / PR: what the branch adds on top of its base, as a pull
 * request shows it. Uses one compact toolbar and a collapsible side-by-side file rail
 * next to a full-height diff when wide. */
export function GitReview({ workspacePath, sessionId, tabId, repos, recentRepos, onRefresh, onBrowse, onAsk, initialRepoRoot, initialScope = 'uncommitted', onSwitchToSimpleHistory }: {
  workspacePath: string; sessionId: string; tabId: string; repos: GitRepo[]; recentRepos: string[]; onRefresh: () => void; onBrowse: () => void; onAsk?: AskAgent
  initialRepoRoot?: string; initialScope?: Scope; onSwitchToSimpleHistory?: () => void | Promise<void>
}) {
  // The Changes tab opens on Not committed, the same files the Git panel counts.
  const [scope, setScope] = useState<Scope>(initialScope)
  const [repoRoot, setRepoRoot] = useState<string | null>(initialRepoRoot ?? null)
  const [base, setBase] = useState('')
  const [branches, setBranches] = useState<string[]>([])
  const [compare, setCompare] = useState<GitBranchCompare | null>(null)
  const [selected, setSelected] = useState<{ repo: string; path: string } | null>(null)
  const [highlightedLine, setHighlightedLine] = useState<DiffLineAnchor | null>(null)
  const [railOpen, setRailOpen] = useState(true)
  const [error, setError] = useState('')
  const [revision, setRevision] = useState(0)
  // This chat's checkouts and files: tags in Not committed and Branch, what Commit takes first,
  // and the checkouts listed first in the picker.
  const chatCheckouts = useChatCheckouts(workspacePath, sessionId, revision)
  const chatPaths = useMemo(() => chatChangedPaths(chatCheckouts), [chatCheckouts])
  const chatRoots = new Set((chatCheckouts?.checkouts ?? []).map(item => item.root))
  const folder = workspacePath.split('/').filter(Boolean).pop() || 'Project'
  const repoName = (root: string) => root || folder
  // Server-provided grouping: a worktree names the repository it belongs to.
  const checkoutLabel = (item: GitRepo) => `${repoName(item.root)} · ${item.branch}${item.worktree && item.repository ? ` · worktree of ${item.repository}` : ''}`
  const recentRepo = recentRepos.map(root => repos.find(item => item.root === root)).find(item => item !== undefined)
  const repo = repos.find(item => item.root === repoRoot) ?? recentRepo ?? repos[0]
  const activeRepoRoot = repo?.root ?? ''

  const batch = useDiffReviewBatchStore(selectDiffReviewBatch(diffReviewBatchKey(tabId, sessionId)))
  const commentCountByFile = useMemo(() => {
    const counts = new Map<string, number>()
    for (const c of batch.comments) {
      counts.set(c.filePath, (counts.get(c.filePath) ?? 0) + 1)
    }
    return counts
  }, [batch.comments])

  useEffect(() => {
    if (scope !== 'branch' || !repo) return
    let live = true
    setCompare(null); setError('')
    void workspaceGitApi.branchCompare(workspacePath, repo.root, base)
      .then(data => { if (live) setCompare(data) })
      .catch(() => { if (live) setError('Could not compare this branch. Refresh and try again.') })
    void workspaceGitApi.branches(workspacePath, repo.root)
      .then(list => { if (live) setBranches(list.filter(item => !item.current).map(item => item.name)) })
      .catch(() => { if (live) setBranches([]) })
    return () => { live = false }
  }, [scope, workspacePath, activeRepoRoot, base, revision])

  const visibleRepos = repoRoot === null ? repos : repos.filter(item => item.root === repoRoot)
  const [hideTests, setHideTests] = useHideTests()
  const [actionsOpen, setActionsOpen] = useState(false)
  const [setupRepoRoot, setSetupRepoRoot] = useState<string>('')
  // Commit acts on one repository: the chosen one, or the only one with changes.
  const changedRepos = repos.filter(item => item.files.length > 0)
  const commitRepo = repoRoot !== null || scope === 'branch' ? repo : changedRepos.length === 1 ? changedRepos[0] : repos.length === 1 ? repos[0] : null
  // Repo setup / actions strip acts on the checkout being reviewed (worktree or main checkout).
  // At rest, main checkouts stay quiet when no .agentworks/worktree.json exists; clicking "Setup & actions"
  // opens the panel explicitly on any checkout (including multi-repo All worktrees with a repo picker, #4926).
  const visibleWorktrees = visibleRepos.filter(item => item.worktree)
  const activeScriptsRepo = scope === 'branch'
    ? repo
    : repoRoot !== null
      ? repo
      : commitRepo ?? (visibleWorktrees.length === 1 ? visibleWorktrees[0] : visibleRepos.length === 1 ? visibleRepos[0] : null)
  const effectiveScriptsRepo = activeScriptsRepo ?? (actionsOpen ? (repos.find(item => item.root === setupRepoRoot) ?? repos[0] ?? null) : null)
  const multiRepoSetupPicker = actionsOpen && !activeScriptsRepo && repos.length > 1 && effectiveScriptsRepo ? (
    <select
      aria-label="Choose repo for setup"
      value={effectiveScriptsRepo.root}
      onChange={event => setSetupRepoRoot(event.target.value)}
      className="rounded border border-border bg-background px-1.5 py-0.5 text-[11px] text-foreground"
    >
      {repos.map(item => <option key={item.root} value={item.root}>{checkoutLabel(item)}</option>)}
    </select>
  ) : undefined
  const allRows: Row[] = scope === 'uncommitted'
    ? visibleRepos.flatMap(item => item.files.map(file => ({ repo: item.root, path: file.path, label: file.path.endsWith('/') ? 'New folder' : uncommittedLabel[file.status] ?? '' })))
    : repo
      ? (compare?.files ?? []).map(file => ({ repo: repo.root, path: file.path, label: file.status === 'added' ? 'Added' : file.status === 'deleted' ? 'Deleted' : '', added: file.added, removed: file.removed, binary: file.binary }))
      : []
  const testRowCount = allRows.filter(row => isTestPath(row.path)).length
  const rows = hideTests ? allRows.filter(row => !isTestPath(row.path)) : allRows
  const hiddenTests = allRows.length - rows.length
  const current = rows.find(row => row.repo === selected?.repo && row.path === selected?.path) ?? rows[0]
  const baseSha = compare?.base_sha, headSha = compare?.head_sha

  const refresh = () => { setError(''); onRefresh(); setRevision(value => value + 1) }
  const rootLabel = (root: string) => root || 'the project folder'
  // Changes for the selected file, and how a clicked line is named in the
  // message to this chat (repo, file, side, line and which comparison).
  const sourceFor = (row: Row) => !row.path.endsWith('/') ? {
    load: () => scope === 'branch' && baseSha && headSha
      ? workspaceGitApi.branchDiff(workspacePath, row.repo, row.path, baseSha, headSha)
      : workspaceGitApi.diff(workspacePath, row.repo, row.path),
    lineContext: ({ side, line }: { side: string; line: number }) => `In ${rootLabel(row.repo)}, file ${row.path}, ${side} line ${line} (${scope === 'branch' && baseSha && headSha
      ? `branch ${compare?.branch || 'this version'} compared with ${compare?.base}, ${baseSha.slice(0, 7)}..${headSha.slice(0, 7)}`
      : 'changes not committed yet, compared with the latest commit'}):`,
  } : undefined
  const filePath = (row: Row) => row.repo ? `${row.repo}/${row.path}` : row.path
  const reviewScopeFor = (row: Row) => scope === 'branch' && compare
    ? `${repoName(row.repo)}, branch ${compare.branch || 'this version'} → ${compare.base}`
    : `${repoName(row.repo)}, not committed yet`
  const selectFile = (row: Row) => { setSelected({ repo: row.repo, path: row.path }); setHighlightedLine(null) }
  const highlightTimerRef = useRef<number | null>(null)
  useEffect(() => () => { if (highlightTimerRef.current !== null) window.clearTimeout(highlightTimerRef.current) }, [])
  const jumpToComment = (comment: DiffReviewComment) => {
    const match = rows.find(row => shownFilePath(filePath(row)) === comment.filePath || row.path === comment.filePath)
    if (match) {
      setSelected({ repo: match.repo, path: match.path })
    }
    if (highlightTimerRef.current !== null) window.clearTimeout(highlightTimerRef.current)
    setHighlightedLine({ side: comment.side, line: comment.startLine })
    highlightTimerRef.current = window.setTimeout(() => {
      highlightTimerRef.current = null
      setHighlightedLine(null)
    }, 1800)
  }
  const [busy, setBusy] = useState(false)
  const run: RunAction = async (target, action) => {
    setBusy(true); setError('')
    try { await workspaceGitApi.act(workspacePath, target.root, action); return true }
    catch (cause) { setError(gitActionError(cause)); return false }
    finally { setBusy(false); onRefresh(); setRevision(value => value + 1) }
  }
  const uncommittedCount = visibleRepos.reduce((sum, item) => sum + item.files.length, 0)
  const compactMeta = scope === 'uncommitted'
    ? uncommittedCount === 0
      ? ''
      : `${visibleRepos.some(item => item.truncated) ? 'At least ' : ''}${plural(uncommittedCount, 'file')}`
    : !compare ? '' : compare.note || [
      `${compare.branch || 'This version'} → ${compare.base}`,
      compare.pr ? `PR #${compare.pr.number}` : '',
      compare.unpushed ? `${plural(compare.unpushed, 'commit')} unpushed` : '',
    ].filter(Boolean).join(' · ')
  // This chat's checkouts first, then the rest of the project's.
  const checkoutOptions = (value: (item: GitRepo) => string) => {
    const mine = repos.filter(item => chatRoots.has(item.root)), rest = repos.filter(item => !chatRoots.has(item.root))
    const options = (items: GitRepo[]) => items.map(item => { const maker = checkoutMaker(chatCheckouts, item.root); return <option key={item.root} value={value(item)}>{checkoutLabel(item)}{maker ? ` · ${maker}` : ''}</option> })
    return mine.length ? <><optgroup label="This chat">{options(mine)}</optgroup>{rest.length > 0 && <optgroup label="Other checkouts">{options(rest)}</optgroup>}</> : options(repos)
  }
  const baseOptions = Array.from(new Set([compare?.base ?? '', ...branches].filter(Boolean)))
  const grouped = scope === 'uncommitted' && visibleRepos.length > 1
  const scopeSwitch = <div role="group" aria-label="What to review" className="flex overflow-hidden rounded border border-border bg-background text-xs">
    {(['uncommitted', 'branch'] as const).map(value => <button type="button" key={value} title={scopeTitle[value]} aria-pressed={scope === value} onClick={() => { setScope(value); setSelected(null) }}
      className={`px-2 py-0.5 ${scope === value ? 'bg-muted font-medium text-foreground' : 'text-muted-foreground hover:text-foreground'}`}>{scopeLabel[value]}</button>)}
  </div>
  const commit = <ChangesCommit workspacePath={workspacePath} repo={commitRepo} onDone={refresh} onAsk={onAsk} chatPaths={commitRepo ? chatPathsInRepo(chatPaths, commitRepo.root) : null} />
  // Tags only help when this chat changed something; otherwise every row would say "other".
  const showSources = !!chatPaths && chatPaths.size > 0
  const sourceOf = (row: Row): Source | null => {
    if (!showSources) return null
    const mine = chatPathsInRepo(chatPaths, row.repo)
    if (mine && isChatPath(mine, row.path)) return 'chat'
    if (scope === 'uncommitted') return 'other'
    const pending = repos.find(item => item.root === row.repo)?.files.some(file => file.path === row.path)
    return pending ? 'other' : 'committed'
  }
  const refreshButton = <button type="button" aria-label="Refresh changes" title="Refresh" onClick={refresh} className={iconButton}><RefreshCw className="h-3.5 w-3.5" aria-hidden="true" /></button>

  const railToggle = rows.length > 0 ? (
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

  return <section className="flex h-full min-h-0 flex-col bg-background" aria-label="Review changes">
    {/* Bar 1: single compact Changes toolbar (no duplicate Changes title bar or separate count banner) */}
    <div className="flex flex-wrap items-center gap-2 border-b border-border bg-card px-2.5 py-1.5 text-xs">
      {scopeSwitch}
      {scope === 'uncommitted' && repos.length > 1 && (
        <select aria-label="Worktree" className={select} value={repoRoot === null ? '*' : `repo:${repoRoot}`} onChange={event => { setRepoRoot(event.target.value === '*' ? null : event.target.value.slice(5)); setBase(''); setSelected(null) }}>
          <option value="*">All worktrees</option>
          {checkoutOptions(item => `repo:${item.root}`)}
        </select>
      )}
      {scope === 'branch' && repo && <>
        <select aria-label="Worktree" title={checkoutLabel(repo)} value={repo.root} className="max-w-52 rounded border border-border bg-background px-1.5 py-0.5 text-xs text-foreground" onChange={event => { setRepoRoot(event.target.value); setBase(''); setSelected(null) }}>
          {checkoutOptions(item => item.root)}
        </select>
        {baseOptions.length > 0 && (
          <select aria-label="Compare with" value={compare?.base ?? base} className={select} onChange={event => { setBase(event.target.value); setSelected(null) }}>
            {!(compare?.base ?? base) && <option value="">Choose a branch</option>}
            {baseOptions.map(name => <option key={name} value={name}>vs {name}</option>)}
          </select>
        )}
      </>}
      {compactMeta && <span className="truncate text-[11px] text-muted-foreground">{compactMeta}</span>}
      {repos.length > 0 && (
        <button
          type="button"
          data-testid="changes-setup-actions-button"
          aria-expanded={actionsOpen}
          title="View, run, or configure repo actions and worktree setup (.agentworks/worktree.json)"
          onClick={() => setActionsOpen(open => !open)}
          className={`inline-flex items-center gap-1 rounded border px-1.5 py-0.5 text-[11px] font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring ${
            actionsOpen
              ? 'border-primary/40 bg-primary/10 text-primary'
              : 'border-border bg-background text-muted-foreground hover:bg-muted hover:text-foreground'
          }`}
        >
          <Wrench className="h-3 w-3" aria-hidden="true" />
          Setup &amp; actions
        </button>
      )}
      {onSwitchToSimpleHistory && (
        <button
          type="button"
          data-testid="git-back-to-simple-vh"
          onClick={() => void onSwitchToSimpleHistory()}
          className="inline-flex items-center gap-1 rounded border border-primary/35 bg-primary/10 px-1.5 py-0.5 text-[11px] font-medium text-primary hover:bg-primary/15 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          Simple Backup &amp; history
        </button>
      )}
      <div className="ml-auto flex items-center gap-2">
        <HideTestsSwitch hide={hideTests} count={testRowCount} onChange={setHideTests} />
        {commit}
        {refreshButton}
      </div>
    </div>

    {effectiveScriptsRepo && <WorktreeScripts
      key={effectiveScriptsRepo.root}
      workspacePath={workspacePath}
      repo={effectiveScriptsRepo.root}
      tabId={tabId}
      showWhenEmpty={actionsOpen}
      repoPicker={multiRepoSetupPicker}
      onOpenPreviewTab={() => requestOpenDevPreview({ repo: effectiveScriptsRepo.root })}
      worktreeLabel={scope === 'uncommitted' && repoRoot === null && visibleRepos.length > 1 ? repoName(effectiveScriptsRepo.root) : undefined}
      className="mx-2.5 mt-2"
      onChanged={() => {
        if (repoRoot === effectiveScriptsRepo.root) setRepoRoot(null)
        setSelected(null)
        refresh()
      }}
    />}
    {/* Merge conflicts are fixed here; there is no second Git view in Files (owner, 20 Nov). */}
    {scope === 'uncommitted' && visibleRepos.map(item => <ConflictSection key={item.root} repo={item} run={run} busy={busy} onAsk={onAsk} />)}
    {error && <p role="alert" className="border-b border-border bg-destructive/10 px-3 py-2 text-xs text-destructive">{error}</p>}

    {/* Full-height split: collapsible file rail on the left, full-height diff on the right */}
    {rows.length > 0 ? (
      <div className="flex min-h-0 flex-1 flex-col overflow-hidden md:flex-row">
        {railOpen && (
          <aside aria-label="Changed files" data-testid="changes-file-rail" className="max-h-44 shrink-0 overflow-auto border-b border-border bg-muted/20 p-1.5 md:max-h-none md:w-56 md:border-b-0 md:border-r">
            {(scope === 'uncommitted' ? visibleRepos.map(item => item.root) : repo ? [repo.root] : []).map(root => {
              const items = rows.filter(row => row.repo === root)
              if (!items.length) return null
              const branch = repos.find(item => item.root === root)?.branch
              return <div key={root} className="grid gap-0.5">
                {grouped && <p className="truncate px-2 pb-0.5 pt-1.5 text-[10px] font-semibold uppercase tracking-wider text-muted-foreground">{repoName(root)}{branch ? ` · ${branch}` : ''}</p>}
                {items.map(row => {
                  const pendingCount = commentCountByFile.get(shownFilePath(filePath(row))) ?? 0
                  const { name, dir } = splitFilePath(row.path)
                  return <button
                    type="button"
                    key={`${row.repo}:${row.path}`}
                    aria-pressed={current === row}
                    title={filePath(row)}
                    onClick={() => selectFile(row)}
                    {...chatFileDragProps(`${workspacePath}/${filePath(row)}`.replace(/\/+$/, ''), row.path.endsWith('/') ? 'folder' : 'file')}
                    className={`flex items-center gap-1.5 rounded-md px-2 py-1 text-left text-xs transition-colors hover:bg-muted/60 ${current === row ? 'bg-muted font-medium text-foreground' : 'text-foreground/90'}`}
                  >
                    <span className="min-w-0 flex-1">
                      <span className="block truncate">{name}</span>
                      {dir && <span className="block truncate text-[10px] font-normal text-muted-foreground">{dir}</span>}
                    </span>
                    {row.label && <span className="shrink-0 text-[10px] text-muted-foreground">{row.label}</span>}
                    {(() => { const source = sourceOf(row); return source && <span data-testid={`row-source-${source}`} title={sourceTag[source].title} className={`shrink-0 rounded-full px-1.5 text-[10px] leading-4 ${sourceTag[source].className}`}>{sourceTag[source].label}</span> })()}
                    <FileCommentCountBadge count={pendingCount} />
                    {row.binary
                      ? <span className="shrink-0 text-[10px] text-muted-foreground">Binary</span>
                      : row.added !== undefined && <span className="inline-flex shrink-0 gap-1 font-mono text-[10px]"><span className="text-diff-add">+{row.added}</span>{Boolean(row.removed) && <span className="text-diff-del">−{row.removed}</span>}</span>}
                  </button>
                })}
              </div>
            })}
            {hiddenTests > 0 && <p className="px-2 pt-1.5 text-[11px] text-muted-foreground">{plural(hiddenTests, 'test file')} hidden.</p>}
            {compare?.truncated && <p className="px-2 pt-1 text-[11px] text-muted-foreground">Only the first files are listed.</p>}
          </aside>
        )}

        <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden">
          {current && [current].map(row => {
            const diffSource = sourceFor(row)
            return diffSource ? <ReplyFileViewer
              key={`${scope}:${row.repo}:${row.path}:${baseSha}:${headSha}:${revision}`}
              embedded
              headerStart={railToggle}
              diffSource={diffSource}
              scopeLabel={reviewScopeFor(row)}
              repoRoot={row.repo}
              highlightedLine={highlightedLine}
              tabId={tabId}
              onBack={onBrowse}
              selection={{ reference: { workspacePath, sessionId, snapshotId: '' }, change: { path: filePath(row), status: row.label, binary: row.binary } }}
            />
              : <div key={filePath(row)} className="flex items-center gap-2 p-3 text-sm text-muted-foreground" data-review-file={filePath(row)}>
                {railToggle}
                <span>{filePath(row)}: a new folder. Open the Files tab to see what is inside.</span>
              </div>
          })}
        </div>
      </div>
    ) : (
      <div className="flex flex-1 items-center justify-center p-6 text-center text-xs text-muted-foreground">
        {scope === 'branch' && !compare && !error
          ? 'Loading branch comparison…'
          : scope === 'uncommitted' && uncommittedCount === 0
            ? 'Nothing to commit: every file matches the latest commit.'
            : hiddenTests > 0
              ? <div className="space-y-2">
                  <p className="font-medium text-foreground">{plural(hiddenTests, 'test file')} {hiddenTests === 1 ? 'is' : 'are'} hidden</p>
                  <p>Every changed file in this diff is a code test file.</p>
                  <button
                    type="button"
                    onClick={() => setHideTests(false)}
                    className="rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground hover:opacity-90"
                  >
                    Show test files
                  </button>
                </div>
              : 'No file changes to show.'}
      </div>
    )}

    <DiffReviewBatchTray tabId={tabId} sessionId={sessionId} onJumpToComment={jumpToComment} />
  </section>
}
