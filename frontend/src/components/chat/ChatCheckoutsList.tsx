import { lazy, Suspense, useEffect, useState } from 'react'
import * as Menu from '@radix-ui/react-dropdown-menu'
import { ChevronRight, Copy, FolderOpen, GitBranch, MoreHorizontal, Undo2 } from 'lucide-react'
import type { ChatCheckouts, ChatCheckout } from '../../utils/chatChangedPaths'
import { shownFilePath } from '../../utils/replyFileChanges'
import { canRevealInFinder, revealInFinder, revealLabel } from '../../utils/revealInFinder'
import { gitActionError, workspaceGitApi, type GitBranchCompare, type GitRepo } from '../../services/workspaceGit'
import { ChangesCommit } from '../workspace/ChangesCommit'
import type { AskAgent } from '../workspace/GitExtras'
import type { DiffLineAnchor } from '../ui/DiffRenderer'
import { checkoutBaseBadge } from '../../utils/checkoutBaseBadge'

const ReplyFileViewer = lazy(() => import('../workspace/ReplyFileViewer').then(module => ({ default: module.ReplyFileViewer })))

const plural = (n: number, word: string) => `${n} ${word}${n === 1 ? '' : 's'}`
const menuRow = 'flex cursor-pointer items-center gap-2.5 rounded-md px-2.5 py-1.5 text-xs outline-none data-[highlighted]:bg-muted [&_svg]:h-3.5 [&_svg]:w-3.5'
const statusLabel: Record<string, string> = { untracked: 'new', added: 'added', deleted: 'deleted', renamed: 'renamed', conflict: 'conflict' }

/** "This chat: 3 checkouts" for the reply card's link; "This chat" until loaded. */
export function chatCheckoutsLabel(data: ChatCheckouts | null) {
  if (!data) return 'This chat'
  const n = data.checkouts.length
  return n ? `This chat: ${plural(n, 'checkout')}` : 'This chat'
}

type View = 'uncommitted' | 'branch'
type FileRow = { path: string; status: string; added?: number; removed?: number; binary?: boolean }

/** One checkout, worked on right in the chat (owner, 2 Dec: the chat widget is
 * primary, not the side pane). Not committed lists Git's files not committed;
 * Branch lists what the branch adds on top of its base, as its pull request
 * shows it. Each file opens its diff in place (lines can be commented on);
 * Commit (this chat's files by default), push, pull request and Discard run
 * the same server operations as Changes. */
export function CheckoutPanel({ checkout, workspacePath, sessionId, tabId, onAsk, made = false }: { checkout: ChatCheckout; workspacePath: string; sessionId: string; tabId: string; onAsk?: AskAgent; made?: boolean }) {
  const [view, setView] = useState<View>('uncommitted')
  const [revision, setRevision] = useState(0)
  const [repo, setRepo] = useState<GitRepo | null>(null)
  // Git answered and this checkout is not in it: removed or moved since.
  const [gone, setGone] = useState(false)
  const [compare, setCompare] = useState<GitBranchCompare | null>(null)
  const [error, setError] = useState('')
  const [open, setOpen] = useState<string | null>(null)
  const [confirming, setConfirming] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  useEffect(() => {
    let live = true
    setError('')
    void workspaceGitApi.status(workspacePath)
      .then(repos => { if (!live) return; const found = repos.find(item => item.root === checkout.root) ?? null; setRepo(found); setGone(!found) })
      .catch(cause => { if (live) setError(gitActionError(cause)) })
    return () => { live = false }
  }, [workspacePath, checkout.root, revision])
  useEffect(() => {
    if (view !== 'branch') return
    let live = true
    setCompare(null)
    void workspaceGitApi.branchCompare(workspacePath, checkout.root)
      .then(result => { if (live) setCompare(result) })
      .catch(cause => { if (live) setError(gitActionError(cause)) })
    return () => { live = false }
  }, [view, workspacePath, checkout.root, revision])
  const changed = () => {
    setRevision(value => value + 1)
    window.dispatchEvent(new Event('chat-file-review-changed'))
  }
  const discard = async (path: string) => {
    setBusy(true); setError('')
    try { await workspaceGitApi.act(workspacePath, checkout.root, { op: 'discard', files: [path] }); setOpen(null); changed() } catch (cause) { setError(gitActionError(cause)) } finally { setBusy(false); setConfirming(null) }
  }
  const mine = new Set(checkout.files)
  const fullPath = (path: string) => checkout.root ? `${checkout.root}/${path}` : path
  const rows: FileRow[] = view === 'branch'
    ? compare?.files ?? []
    : repo ? repo.files.map(file => ({ path: file.path, status: file.status })) : (checkout.changed ?? [])
  const baseSha = compare?.base_sha || '', headSha = compare?.head_sha || ''
  const sourceFor = (path: string) => view === 'branch'
    ? { load: () => workspaceGitApi.branchDiff(workspacePath, checkout.root, path, baseSha, headSha),
      lineContext: ({ side, line }: DiffLineAnchor) => `In ${checkout.name}, file ${path}, ${side} line ${line} (branch ${compare?.branch || checkout.branch} compared with ${compare?.base || 'its base'}):` }
    : { load: () => workspaceGitApi.diff(workspacePath, checkout.root, path),
      lineContext: ({ side, line }: DiffLineAnchor) => `In ${checkout.name}, file ${path}, ${side} line ${line} (changes not committed yet, compared with the latest commit):` }
  const branchName = compare?.branch || checkout.branch || 'this branch'
  const empty = view === 'branch'
    ? (compare ? compare.note || (made ? `No commits on ${branchName} yet.${compare.base ? ` It starts at ${compare.base}.` : ''}` : `Nothing on ${branchName} that ${compare.base || 'its base'} does not have.`) : 'Loading the branch…')
    : made ? 'Nothing changed here yet.' : 'Nothing to commit: every file matches the latest commit.'
  if (gone && checkout.files_count === 0) return <p className="mb-1 ml-4 border-l border-border py-0.5 pl-2 text-muted-foreground" data-testid="reply-chat-checkout-gone">
    This {checkout.worktree ? 'worktree' : 'checkout'} is no longer here: it was removed or moved since.
  </p>
  return <div className="mb-1 ml-4 border-l border-border pl-2" data-testid="reply-chat-checkout-files">
    <div className="flex flex-wrap items-center gap-2 py-0.5">
      <div role="group" aria-label="Which changes" className="inline-flex rounded border border-border p-0.5">
        {(['uncommitted', 'branch'] as const).map(value => <button type="button" key={value} aria-pressed={view === value} onClick={() => { setView(value); setOpen(null) }}
          title={value === 'branch' ? 'What this branch adds on top of its base, as its pull request shows it' : 'Files not committed yet'}
          className={`rounded px-1.5 py-0.5 ${view === value ? 'bg-muted font-medium text-foreground' : 'text-muted-foreground hover:text-foreground'}`}>{value === 'branch' ? 'Branch' : 'Not committed'}</button>)}
      </div>
      {view === 'branch' && compare?.base && <span className="text-muted-foreground">vs {compare.base}</span>}
      {view === 'branch' && compare?.pr && <a href={compare.pr.url} target="_blank" rel="noreferrer" className="text-primary hover:underline">Pull request #{compare.pr.number}</a>}
      <ChangesCommit workspacePath={workspacePath} repo={repo} chatPaths={mine} onAsk={onAsk} onDone={changed} />
    </div>
    {error && <p role="alert" className="py-0.5 text-destructive">{error}</p>}
    {rows.length === 0 && <p className="py-0.5 text-muted-foreground">{empty}</p>}
    {rows.map(file => {
      const folder = file.path.endsWith('/')
      const isOpen = open === file.path
      return <div key={file.path}>
        <div className="group flex min-w-0 items-center gap-1.5 rounded px-1 py-0.5 hover:bg-muted">
          <button type="button" aria-expanded={folder ? undefined : isOpen} disabled={folder} onClick={() => setOpen(isOpen ? null : file.path)}
            title={folder ? 'A new folder: open the Files tab to see what is inside' : shownFilePath(fullPath(file.path))}
            className="flex min-w-0 flex-1 items-center gap-1.5 text-left disabled:cursor-default">
            <ChevronRight className={`h-3 w-3 shrink-0 text-muted-foreground transition-transform ${isOpen ? 'rotate-90' : ''} ${folder ? 'invisible' : ''}`} aria-hidden="true" />
            <span className="min-w-0 truncate font-mono">{file.path}</span>
            {statusLabel[file.status] && <span className="shrink-0 text-muted-foreground">{statusLabel[file.status]}</span>}
            {mine.has(file.path) && <span className="shrink-0 rounded-full bg-primary/10 px-1.5 text-[10px] leading-4 text-primary" title="This chat changed this file">this chat</span>}
            {!file.binary && typeof file.added === 'number' && <span className="shrink-0 font-mono"><span className="text-diff-add">+{file.added}</span> <span className="text-diff-del">−{file.removed ?? 0}</span></span>}
          </button>
          {view === 'uncommitted' && repo && (confirming === file.path
            ? <span className="inline-flex shrink-0 items-center gap-1">
              <span className="text-muted-foreground">{file.status === 'untracked' ? 'Delete this new file?' : 'Undo its changes?'}</span>
              <button type="button" disabled={busy} onClick={() => void discard(file.path)} className="rounded bg-destructive px-1.5 font-medium text-destructive-foreground">Discard</button>
              <button type="button" disabled={busy} onClick={() => setConfirming(null)} className="rounded border border-border px-1.5">Cancel</button>
            </span>
            : <button type="button" onClick={() => setConfirming(file.path)} title="Undo this file's changes not committed" aria-label={`Discard changes to ${file.path}`}
              className="shrink-0 rounded p-0.5 text-muted-foreground opacity-0 hover:bg-background hover:text-foreground focus-visible:opacity-100 group-hover:opacity-100"><Undo2 className="h-3 w-3" /></button>)}
        </div>
        {isOpen && !folder && <div className="my-1 max-h-[480px] overflow-auto rounded border border-border">
          <Suspense fallback={<p className="p-2 text-muted-foreground">Loading…</p>}>
            <ReplyFileViewer key={`${view}:${file.path}:${baseSha}:${headSha}:${revision}`} embedded flow tabId={tabId} repoRoot={checkout.root}
              scopeLabel={view === 'branch' ? 'Branch' : 'Not committed'}
              selection={{ reference: { workspacePath, sessionId, snapshotId: '' }, change: { path: fullPath(file.path), status: file.status, binary: file.binary } }}
              diffSource={sourceFor(file.path)}
              onBack={() => setOpen(null)} />
          </Suspense>
        </div>}
      </div>
    })}
    {view === 'uncommitted' && repo?.truncated && <p className="px-1 pt-0.5 text-muted-foreground">Only the first files are listed.</p>}
    {view === 'branch' && compare?.truncated && <p className="px-1 pt-0.5 text-muted-foreground">Only the first files are listed.</p>}
  </div>
}

/** "4 behind main" / "conflicts with main" / "rebase half done" after the push state (#5627). Click: what it means,
 * the clashing files, and asking this chat's agent to update the branch. Nothing shows when the branch is current. */
export function CheckoutBaseBadgeButton({ checkout, onAsk }: { checkout: ChatCheckout; onAsk?: AskAgent }) {
  const badge = checkoutBaseBadge(checkout)
  if (!badge) return null
  const tone = badge.tone === 'conflict'
    ? 'bg-red-500/10 text-red-600 dark:text-red-400'
    : 'bg-amber-500/15 text-amber-700 dark:text-amber-400'
  return <Menu.Root modal={false}>
    <Menu.Trigger type="button" data-testid="checkout-base-badge" title={`${badge.title} (${badge.fetched})`}
      className={`shrink-0 whitespace-nowrap rounded-full border border-transparent px-1.5 text-[11px] leading-[18px] hover:border-current ${tone}`}>{badge.label}</Menu.Trigger>
    <Menu.Portal><Menu.Content align="end" sideOffset={4} collisionPadding={12} className="z-[100] w-80 rounded-lg border border-border bg-popover p-3 text-xs text-popover-foreground shadow-lg">
      <p className="text-[13px] font-medium">{badge.title}</p>
      <p className="mt-1 text-muted-foreground">{badge.detail}</p>
      {badge.files.length > 0 && <ul className="mt-1.5 max-h-32 list-disc overflow-auto pl-4 font-mono text-[11px]">{badge.files.map(file => <li key={file} className="break-all">{file}</li>)}</ul>}
      {onAsk && <Menu.Item onSelect={() => void onAsk(badge.ask)} className="mt-2 inline-flex cursor-pointer rounded-md bg-primary px-2.5 py-1 text-xs text-primary-foreground outline-none data-[highlighted]:opacity-90">{badge.askLabel}</Menu.Item>}
      <p className={`mt-2 text-[11px] ${badge.stale ? 'text-amber-700 dark:text-amber-400' : 'text-muted-foreground'}`}>
        Against {checkout.base_state?.base || 'the base branch'} as {badge.fetched}{badge.stale ? `, so it may be further ahead` : ''}.
      </p>
    </Menu.Content></Menu.Portal>
  </Menu.Root>
}

/** The checkouts this chat edited in (git-first Changes, owner 2 Dec): each
 * with git's files not committed (±N, the Git panel's number) and its push
 * state. A row opens that checkout right here: its files, diffs, commit, push and
 * pull request; ⋯ shows it in Finder.
 * Another chat's worktree is never listed here. */
export function ChatCheckoutsList({ data, workspacePath, sessionId, tabId, onAsk }: { data: ChatCheckouts | null; workspacePath: string; sessionId: string; tabId: string; onAsk?: AskAgent }) {
  const [note, setNote] = useState('')
  const [expanded, setExpanded] = useState<string | null>(null)
  if (!data) return <p className="mt-1 border-t border-border px-1 pt-1 text-muted-foreground">Loading this chat's checkouts…</p>
  const reveal = async (checkout: ChatCheckout) => {
    setNote('')
    try { await revealInFinder(workspacePath, checkout.root) } catch (cause) { setNote(cause instanceof Error ? cause.message : 'This folder could not be opened.') }
  }
  const copy = async (checkout: ChatCheckout) => {
    setNote('')
    try { await navigator.clipboard.writeText(checkout.root || '.'); setNote(`Copied ${checkout.root || 'the project folder'}.`) } catch { setNote('Could not copy the path.') }
  }
  return <div className="mt-1 border-t border-border pt-1" data-testid="reply-chat-checkouts">
    {data.checkouts.length === 0 && <p className="px-1 py-0.5 text-muted-foreground">This chat has not changed files in a repository yet.</p>}
    {data.checkouts.map(checkout => {
      const isOpen = expanded === checkout.root
      return <div key={checkout.root}>
        <div className="flex min-w-0 items-center gap-2 rounded px-1 py-0.5 hover:bg-muted" data-testid="reply-chat-checkout">
          <button type="button" aria-expanded={isOpen} className="flex min-w-0 flex-1 items-center gap-1.5 text-left" title={`${checkout.root || 'Project folder'} · ${checkout.made && !checkout.files_count ? 'made in this chat' : `${plural(checkout.files_count, 'file')} from this chat`}. Open it here.`} onClick={() => setExpanded(isOpen ? null : checkout.root)}>
            <ChevronRight className={`h-3 w-3 shrink-0 text-muted-foreground transition-transform ${isOpen ? 'rotate-90' : ''}`} aria-hidden="true" />
            <GitBranch className="h-3 w-3 shrink-0 text-muted-foreground" aria-hidden="true" />
            <span className="truncate font-medium">{checkout.repository && checkout.worktree ? checkout.repository : checkout.name}</span>
            {checkout.worktree && <span className="shrink-0 text-muted-foreground">worktree</span>}
            <span className="min-w-0 truncate rounded bg-muted px-1 font-mono text-[11px] text-muted-foreground">{checkout.branch}</span>
            {checkout.made && checkout.files_count === 0 && <span className="shrink-0 whitespace-nowrap text-muted-foreground" data-testid="reply-chat-checkout-made">made here · no changes yet</span>}
          </button>
          <span className={`shrink-0 font-mono tabular-nums ${checkout.not_committed ? 'text-amber-600 dark:text-amber-400' : 'text-muted-foreground'}`} title={`${plural(checkout.not_committed, 'file')} not committed in this checkout`} aria-label={`${plural(checkout.not_committed, 'file')} not committed`}>±{checkout.not_committed}</span>
          <span className="shrink-0 text-muted-foreground" title="Against its remote, as Git last fetched it">{checkout.sync}</span>
          <CheckoutBaseBadgeButton checkout={checkout} onAsk={onAsk} />
          <Menu.Root modal={false}>
            <Menu.Trigger type="button" aria-label={`More for ${checkout.name}`} className="inline-flex h-5 w-5 shrink-0 items-center justify-center rounded text-muted-foreground hover:bg-background hover:text-foreground data-[state=open]:bg-background"><MoreHorizontal className="h-3.5 w-3.5" /></Menu.Trigger>
            <Menu.Portal><Menu.Content align="end" sideOffset={4} collisionPadding={12} className="z-[100] w-52 rounded-lg border border-border bg-popover p-1 text-popover-foreground shadow-lg">
              {canRevealInFinder() && <Menu.Item className={menuRow} onSelect={() => void reveal(checkout)}><FolderOpen />{revealLabel()}</Menu.Item>}
              <Menu.Item className={menuRow} onSelect={() => void copy(checkout)}><Copy />Copy path</Menu.Item>
            </Menu.Content></Menu.Portal>
          </Menu.Root>
        </div>
        {isOpen && <CheckoutPanel checkout={checkout} workspacePath={workspacePath} sessionId={sessionId} tabId={tabId} onAsk={onAsk} made={checkout.made && checkout.files_count === 0} />}
      </div>
    })}
    {data.outside.count > 0 && <p className="px-1 pt-0.5 text-muted-foreground" title={data.outside.paths.map(shownFilePath).join('\n')}>Also {plural(data.outside.count, 'file')} outside any repository.</p>}
    {note && <p role="status" className="px-1 pt-0.5 text-muted-foreground">{note}</p>}
  </div>
}
