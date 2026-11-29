import { useEffect, useMemo, useState, type ReactNode } from 'react'
import { RefreshCw } from 'lucide-react'
import { ChangesCommit } from './ChangesCommit'
import { chatFileDragProps } from '../../utils/chatFileDrag'
import { HideTestsSwitch } from './HideTestsSwitch'
import { isTestPath, useHideTests } from '../../utils/hideTests'
import { WorkspaceViewHeader } from '../workflow/WorkspaceViewHeader'
import { ReplyFileViewer } from './ReplyFileViewer'
import { ConflictSection, type AskAgent, type RunAction } from './GitExtras'
import { WorktreeScripts } from './WorktreeScripts'
import { gitActionError, workspaceGitApi, type GitBranchCompare, type GitChangedFile, type GitRepo } from '../../services/workspaceGit'
import { shownFilePath } from '../../utils/replyFileChanges'
import type { DiffLineAnchor } from '../ui/DiffRenderer'
import { selectDiffReviewBatch, useDiffReviewBatchStore } from '../../stores/useDiffReviewBatchStore'
import { diffReviewBatchKey, type DiffReviewComment } from '../../utils/diffReviewBatch'
import { DiffReviewBatchTray, FileCommentCountBadge } from './DiffReviewBatch'

type Scope = 'uncommitted' | 'branch' | 'chat'
type Row = { repo: string; path: string; label: string; added?: number; removed?: number; binary?: boolean }

const iconButton = 'rounded p-1 text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'
const select = 'max-w-44 rounded border border-border bg-background px-1.5 py-0.5 text-xs text-foreground'
const uncommittedLabel: Record<GitChangedFile['status'], string> = { untracked: 'New', added: 'Added', deleted: 'Deleted', renamed: 'Renamed', conflict: 'Conflict', modified: '' }
const plural = (n: number, word: string) => `${n} ${word}${n === 1 ? '' : 's'}`
const scopeLabel: Record<Scope, string> = { chat: 'This chat', uncommitted: 'Not committed', branch: 'Branch' }
const scopeTitle: Record<Scope, string> = { chat: 'Every file this chat changed, committed or not', uncommitted: 'Files not committed yet, as the Git row counts them', branch: 'What this branch adds, as its pull request shows it' }

/** Git review of a Crew folder (PLAT-746-200). Uncommitted: working files vs the
 * latest commit. Branch / PR: what the branch adds on top of its base, as a pull
 * request shows it. The server picks the base and pins both commits; this view
 * only shows what it returns. When the Crew folder itself is not a repository,
 * "This chat" (the default) shows the chat's saved-copy changes (renderChat), the
 * same list the reply card counts, including files outside any repository. */
export function GitReview({ workspacePath, sessionId, tabId, repos, recentRepos, onRefresh, onBrowse, onAsk, renderChat, initialRepoRoot }: {
  workspacePath: string; sessionId: string; tabId: string; repos: GitRepo[]; recentRepos: string[]; onRefresh: () => void; onBrowse: () => void; onAsk?: AskAgent
  initialRepoRoot?: string; renderChat: (bar: ReactNode) => ReactNode
}) {
  // Opens on Not committed, the same files the Git row counts (owner, 20 Nov: This chat also lists committed files).
  const [scope, setScope] = useState<Scope>('uncommitted')
  const [repoRoot, setRepoRoot] = useState<string | null>(initialRepoRoot ?? null)
  const [base, setBase] = useState('')
  const [branches, setBranches] = useState<string[]>([])
  const [compare, setCompare] = useState<GitBranchCompare | null>(null)
  const [selected, setSelected] = useState<{ repo: string; path: string } | null>(null)
  const [highlightedLine, setHighlightedLine] = useState<DiffLineAnchor | null>(null)
  const [error, setError] = useState('')
  const [revision, setRevision] = useState(0)
  const folder = workspacePath.split('/').filter(Boolean).pop() || 'Project'
  const repoName = (root: string) => root || folder
  // Server-provided grouping: a worktree names the repository it belongs to.
  const checkoutLabel = (item: GitRepo) => `${repoName(item.root)} · ${item.branch}${item.worktree && item.repository ? ` · worktree of ${item.repository}` : ''}`
  const recentRepo = recentRepos.map(root => repos.find(item => item.root === root)).find(item => item !== undefined)
  const repo = repos.find(item => item.root === repoRoot) ?? recentRepo ?? repos[0]

  const batch = useDiffReviewBatchStore(selectDiffReviewBatch(diffReviewBatchKey(tabId, sessionId)))
  const commentCountByFile = useMemo(() => {
    const counts = new Map<string, number>()
    for (const c of batch.comments) {
      counts.set(c.filePath, (counts.get(c.filePath) ?? 0) + 1)
    }
    return counts
  }, [batch.comments])

  useEffect(() => {
    if (scope !== 'branch') return
    let live = true
    setCompare(null); setError('')
    void workspaceGitApi.branchCompare(workspacePath, repo.root, base)
      .then(data => { if (live) setCompare(data) })
      .catch(() => { if (live) setError('Could not compare this branch. Refresh and try again.') })
    void workspaceGitApi.branches(workspacePath, repo.root)
      .then(list => { if (live) setBranches(list.filter(item => !item.current).map(item => item.name)) })
      .catch(() => { if (live) setBranches([]) })
    return () => { live = false }
  }, [scope, workspacePath, repo.root, base, revision])

  const visibleRepos = repoRoot === null ? repos : repos.filter(item => item.root === repoRoot)
  const [hideTests, setHideTests] = useHideTests()
  // Commit acts on one repository: the chosen one, or the only one with changes.
  const changedRepos = repos.filter(item => item.files.length > 0)
  const commitRepo = repoRoot !== null || scope === 'branch' ? repo : changedRepos.length === 1 ? changedRepos[0] : repos.length === 1 ? repos[0] : null
  // Repo setup / actions strip acts on the checkout being reviewed (worktree or main checkout).
  // Main checkouts stay quiet when no .agentworks/worktree.json exists and never show Set up / Finish.
  const visibleWorktrees = visibleRepos.filter(item => item.worktree)
  const activeScriptsRepo = scope === 'branch'
    ? repo
    : repoRoot !== null
      ? repo
      : commitRepo ?? (visibleWorktrees.length === 1 ? visibleWorktrees[0] : visibleRepos.length === 1 ? visibleRepos[0] : null)
  const allRows: Row[] = scope === 'uncommitted'
    ? visibleRepos.flatMap(item => item.files.map(file => ({ repo: item.root, path: file.path, label: file.path.endsWith('/') ? 'New folder' : uncommittedLabel[file.status] ?? '' })))
    : (compare?.files ?? []).map(file => ({ repo: repo.root, path: file.path, label: file.status === 'added' ? 'Added' : file.status === 'deleted' ? 'Deleted' : '', added: file.added, removed: file.removed, binary: file.binary }))
  const rows = hideTests ? allRows.filter(row => !isTestPath(row.path)) : allRows
  const hiddenTests = allRows.length - rows.length
  const current = rows.find(row => row.repo === selected?.repo && row.path === selected?.path) ?? rows[0]
  const baseSha = compare?.base_sha, headSha = compare?.head_sha

  const refresh = () => { setError(''); onRefresh(); setRevision(value => value + 1) }
  const rootLabel = (root: string) => root || 'the project folder'
  // Changes for the selected file, and how a clicked line is named in the
  // message to this chat (repo, file, side, line and which comparison).
  const sourceFor = (current: Row) => !current.path.endsWith('/') ? {
    load: () => scope === 'branch' && baseSha && headSha
      ? workspaceGitApi.branchDiff(workspacePath, current.repo, current.path, baseSha, headSha)
      : workspaceGitApi.diff(workspacePath, current.repo, current.path),
    lineContext: ({ side, line }: { side: string; line: number }) => `In ${rootLabel(current.repo)}, file ${current.path}, ${side} line ${line} (${scope === 'branch' && baseSha && headSha
      ? `branch ${compare?.branch || 'this version'} compared with ${compare?.base}, ${baseSha.slice(0, 7)}..${headSha.slice(0, 7)}`
      : 'changes not committed yet, compared with the latest commit'}):`,
  } : undefined
  const filePath = (row: Row) => row.repo ? `${row.repo}/${row.path}` : row.path
  const reviewScopeFor = (row: Row) => scope === 'branch' && compare
    ? `${repoName(row.repo)}, branch ${compare.branch || 'this version'} → ${compare.base}`
    : `${repoName(row.repo)}, not committed yet`
  // One layout whatever the count: the list, then the chosen file's changes (owner, 20 Nov).
  const selectFile = (row: Row) => { setSelected({ repo: row.repo, path: row.path }); setHighlightedLine(null) }
  const jumpToComment = (comment: DiffReviewComment) => {
    const match = rows.find(row => shownFilePath(filePath(row)) === comment.filePath || row.path === comment.filePath)
    if (match) {
      setSelected({ repo: match.repo, path: match.path })
    }
    setHighlightedLine({ side: comment.side, line: comment.startLine })
    window.setTimeout(() => setHighlightedLine(null), 1800)
  }
  const [busy, setBusy] = useState(false)
  const run: RunAction = async (target, action) => {
    setBusy(true); setError('')
    try { await workspaceGitApi.act(workspacePath, target.root, action); return true }
    catch (cause) { setError(gitActionError(cause)); return false }
    finally { setBusy(false); onRefresh(); setRevision(value => value + 1) }
  }
  const uncommittedCount = visibleRepos.reduce((sum, item) => sum + item.files.length, 0)
  const note = scope === 'uncommitted'
    ? uncommittedCount === 0 ? 'Nothing to commit: every file matches the latest commit.'
      : `${visibleRepos.length === 1 ? `${visibleRepos[0].branch || 'This version'} · ` : ''}${visibleRepos.some(item => item.truncated) ? 'At least ' : ''}${plural(uncommittedCount, 'file')} not committed yet (staged, unstaged and new)`
    : !compare ? '' : compare.note || [
      `${compare.branch || 'This version'} → ${compare.base}`,
      compare.pr ? `PR #${compare.pr.number}` : '',
      compare.unpushed ? `${plural(compare.unpushed, 'commit')} not pushed yet` : '',
    ].filter(Boolean).join(' · ')
  const baseOptions = Array.from(new Set([compare?.base ?? '', ...branches].filter(Boolean)))
  const grouped = scope === 'uncommitted' && visibleRepos.length > 1
  const scopeSwitch = <div role="group" aria-label="What to review" className="flex overflow-hidden rounded border border-border text-xs">
    {(['chat', 'uncommitted', 'branch'] as const).map(value => <button type="button" key={value} title={scopeTitle[value]} aria-pressed={scope === value} onClick={() => { setScope(value); setSelected(null) }}
      className={`px-2 py-0.5 ${scope === value ? 'bg-muted text-foreground' : 'text-muted-foreground hover:text-foreground'}`}>{scopeLabel[value]}</button>)}
  </div>
  // One bar for every scope: what to review, Hide tests, and Commit (owner, 20 Nov).
  const commit = <ChangesCommit workspacePath={workspacePath} repo={commitRepo} onDone={refresh} onAsk={onAsk} />
  if (scope === 'chat') return renderChat(<div className="flex flex-wrap items-center gap-2 border-b border-border px-3 py-2">{scopeSwitch}<HideTestsSwitch hide={hideTests} onChange={setHideTests} />{commit}</div>)

  return <section className="flex h-full min-h-0 flex-col" aria-label="Review changes">
    <WorkspaceViewHeader title="Changes" actions={<button type="button" aria-label="Refresh changes" title="Refresh" onClick={refresh} className={iconButton}><RefreshCw className="h-3.5 w-3.5" aria-hidden="true" /></button>} />
    <div className="flex flex-wrap items-center gap-2 border-b border-border px-3 py-2">
      {scopeSwitch}
      <HideTestsSwitch hide={hideTests} onChange={setHideTests} />
      {commit}
      {scope === 'uncommitted' && repos.length > 1 && <label className="flex min-w-0 items-center gap-1 text-xs text-muted-foreground">Worktree
        <select aria-label="Worktree" className={select} value={repoRoot === null ? '*' : `repo:${repoRoot}`} onChange={event => { setRepoRoot(event.target.value === '*' ? null : event.target.value.slice(5)); setBase(''); setSelected(null) }}>
          <option value="*">All worktrees</option>{repos.map(item => <option key={item.root} value={`repo:${item.root}`}>{checkoutLabel(item)}</option>)}
        </select></label>}
      {scope === 'branch' && <>
        <label className="flex w-full min-w-0 items-center gap-1 text-xs text-muted-foreground sm:w-auto">Worktree
          <select aria-label="Worktree" title={checkoutLabel(repo)} value={repo.root} className="min-w-0 flex-1 rounded border border-border bg-background px-1.5 py-0.5 text-xs text-foreground sm:max-w-md" onChange={event => { setRepoRoot(event.target.value); setBase(''); setSelected(null) }}>
            {repos.map(item => <option key={item.root} value={item.root}>{checkoutLabel(item)}</option>)}
          </select>
        </label>
        {baseOptions.length > 0 && <label className="flex items-center gap-1 text-xs text-muted-foreground">Compare with
          <select aria-label="Compare with" value={compare?.base ?? base} className={select} onChange={event => { setBase(event.target.value); setSelected(null) }}>
            {!(compare?.base ?? base) && <option value="">Choose a branch</option>}
            {baseOptions.map(name => <option key={name} value={name}>{name}</option>)}
          </select>
        </label>}
      </>}
    </div>
    {note && <p className="border-b border-border px-3 py-1.5 text-xs text-muted-foreground">{note}</p>}
    {activeScriptsRepo && <WorktreeScripts
      key={activeScriptsRepo.root}
      workspacePath={workspacePath}
      repo={activeScriptsRepo.root}
      tabId={tabId}
      worktreeLabel={scope === 'uncommitted' && repoRoot === null && visibleRepos.length > 1 ? repoName(activeScriptsRepo.root) : undefined}
      className="mx-3 mt-2"
      onChanged={() => {
        if (repoRoot === activeScriptsRepo.root) setRepoRoot(null)
        setSelected(null)
        refresh()
      }}
    />}
    {/* Merge conflicts are fixed here; there is no second Git view in Files (owner, 20 Nov). */}
    {scope === 'uncommitted' && visibleRepos.map(item => <ConflictSection key={item.root} repo={item} run={run} busy={busy} onAsk={onAsk} />)}
    {error && <p role="alert" className="p-3 text-sm text-destructive">{error}</p>}
    <div className="max-h-[35%] shrink-0 overflow-auto border-b border-border p-2 sm:max-h-56">
      {scope === 'branch' && !compare && !error && <p className="p-2 text-sm">Loading…</p>}
      {(scope === 'uncommitted' ? visibleRepos.map(item => item.root) : [repo.root]).map(root => {
        const items = rows.filter(row => row.repo === root)
        if (!items.length) return null
        return <div key={root} className="grid gap-0.5">
          {grouped && <p className="px-2 pt-1 text-[11px] uppercase tracking-wide text-muted-foreground">{repoName(root)}{repos.find(item => item.root === root)?.branch ? ` · ${repos.find(item => item.root === root)?.branch}` : ''}</p>}
          {items.map(row => {
            const pendingCount = commentCountByFile.get(shownFilePath(filePath(row))) ?? 0
            return <button type="button" key={`${row.repo}:${row.path}`} aria-pressed={current === row} onClick={() => selectFile(row)} {...chatFileDragProps(`${workspacePath}/${filePath(row)}`.replace(/\/+$/, ''), row.path.endsWith('/') ? 'folder' : 'file')}
              className={`flex items-center gap-2 rounded px-2 py-1 text-left text-xs hover:bg-muted/50 ${current === row ? 'bg-muted font-medium' : ''}`}>
              <span className="min-w-0 flex-1 break-all">{row.path}</span>
              {row.label && <span className="text-muted-foreground">{row.label}</span>}
              <FileCommentCountBadge count={pendingCount} />
              {row.binary ? <span className="text-muted-foreground">Binary</span> : row.added !== undefined && <><span className="text-diff-add">+{row.added}</span><span className="text-diff-del">−{row.removed}</span></>}
            </button>
          })}
        </div>
      })}
      {hiddenTests > 0 && <p className="px-2 pt-1 text-xs text-muted-foreground">{plural(hiddenTests, 'test file')} hidden.</p>}
      {compare?.truncated && <p className="p-2 text-xs text-muted-foreground">Only the first files are listed.</p>}
    </div>
    {current && <div className="min-h-0 flex-1 border-t border-border">
      {[current].map(row => {
        const diffSource = sourceFor(row)
        return diffSource ? <ReplyFileViewer
          key={`${scope}:${row.repo}:${row.path}:${baseSha}:${headSha}:${revision}`}
          embedded
          diffSource={diffSource}
          scopeLabel={reviewScopeFor(row)}
          repoRoot={row.repo}
          highlightedLine={highlightedLine}
          tabId={tabId}
          onBack={onBrowse}
          selection={{ reference: { workspacePath, sessionId, snapshotId: '' }, change: { path: filePath(row), status: row.label, binary: row.binary } }}
        />
          : <p key={filePath(row)} data-review-file={filePath(row)} className="p-3 text-sm">{filePath(row)}: a new folder. Open the Files tab to see what is inside.</p>
      })}
    </div>}
    <DiffReviewBatchTray tabId={tabId} sessionId={sessionId} onJumpToComment={jumpToComment} />
  </section>
}
