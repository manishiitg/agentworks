import { lazy, Suspense, useState } from 'react'
import * as Menu from '@radix-ui/react-dropdown-menu'
import { ChevronRight, Copy, FolderOpen, GitBranch, MoreHorizontal } from 'lucide-react'
import type { ChatCheckouts, ChatCheckout } from '../../utils/chatChangedPaths'
import { shownFilePath } from '../../utils/replyFileChanges'
import { openCheckoutChanges } from '../workspace/chatFileNavigation'
import { canRevealInFinder, revealInFinder, revealLabel } from '../../utils/revealInFinder'
import { workspaceGitApi } from '../../services/workspaceGit'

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

/** One checkout's files not committed, opened right in the chat (owner, 2 Dec:
 * "show open in same chat area" instead of the side pane). Each file opens
 * git's diff under it; the chat's own files are tagged. */
function CheckoutFiles({ checkout, workspacePath, sessionId, tabId }: { checkout: ChatCheckout; workspacePath: string; sessionId: string; tabId: string }) {
  const [open, setOpen] = useState<string | null>(null)
  const mine = new Set(checkout.files)
  const changed = checkout.changed ?? []
  const more = checkout.not_committed - changed.length
  const fullPath = (path: string) => checkout.root ? `${checkout.root}/${path}` : path
  return <div className="mb-1 ml-4 border-l border-border pl-2" data-testid="reply-chat-checkout-files">
    {changed.length === 0 && <p className="py-0.5 text-muted-foreground">Nothing to commit: every file matches the latest commit.</p>}
    {changed.map(file => {
      const folder = file.path.endsWith('/')
      const isOpen = open === file.path
      return <div key={file.path}>
        <button type="button" aria-expanded={folder ? undefined : isOpen} disabled={folder} onClick={() => setOpen(isOpen ? null : file.path)}
          title={folder ? 'A new folder: open the Files tab to see what is inside' : shownFilePath(fullPath(file.path))}
          className="flex w-full min-w-0 items-center gap-1.5 rounded px-1 py-0.5 text-left hover:bg-muted disabled:cursor-default disabled:hover:bg-transparent">
          <ChevronRight className={`h-3 w-3 shrink-0 text-muted-foreground transition-transform ${isOpen ? 'rotate-90' : ''} ${folder ? 'invisible' : ''}`} aria-hidden="true" />
          <span className="min-w-0 truncate font-mono">{file.path}</span>
          {statusLabel[file.status] && <span className="shrink-0 text-muted-foreground">{statusLabel[file.status]}</span>}
          {mine.has(file.path) && <span className="shrink-0 rounded-full bg-primary/10 px-1.5 text-[10px] leading-4 text-primary" title="This chat changed this file">this chat</span>}
        </button>
        {isOpen && <div className="my-1 max-h-[480px] overflow-auto rounded border border-border">
          <Suspense fallback={<p className="p-2 text-muted-foreground">Loading…</p>}>
            <ReplyFileViewer embedded flow tabId={tabId} repoRoot={checkout.root}
              scopeLabel="Not committed"
              selection={{ reference: { workspacePath, sessionId, snapshotId: '' }, change: { path: fullPath(file.path), status: file.status } }}
              diffSource={{
                load: () => workspaceGitApi.diff(workspacePath, checkout.root, file.path),
                lineContext: ({ side, line }) => `In ${checkout.name}, file ${file.path}, ${side} line ${line} (changes not committed yet, compared with the latest commit):`,
              }}
              onBack={() => openCheckoutChanges(sessionId, checkout.root)} />
          </Suspense>
        </div>}
      </div>
    })}
    <div className="flex flex-wrap items-center gap-x-3 px-1 pt-0.5 text-muted-foreground">
      {more > 0 && <span>+ {plural(more, 'more file')}</span>}
      <button type="button" className="underline-offset-2 hover:text-foreground hover:underline" title="Open this checkout in Changes, with Commit and Branch" onClick={() => openCheckoutChanges(sessionId, checkout.root)}>Open in Changes</button>
    </div>
  </div>
}

/** The checkouts this chat edited in (git-first Changes, owner 2 Dec): each
 * with git's files not committed (±N, the Git panel's number) and its push
 * state. A row opens that checkout's files right here; ⋯ shows it in Finder.
 * Another chat's worktree is never listed here. */
export function ChatCheckoutsList({ data, workspacePath, sessionId, tabId }: { data: ChatCheckouts | null; workspacePath: string; sessionId: string; tabId: string }) {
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
          <button type="button" aria-expanded={isOpen} className="flex min-w-0 flex-1 items-center gap-1.5 text-left" title={`${checkout.root || 'Project folder'} · ${plural(checkout.files_count, 'file')} from this chat. Show what is not committed.`} onClick={() => setExpanded(isOpen ? null : checkout.root)}>
            <ChevronRight className={`h-3 w-3 shrink-0 text-muted-foreground transition-transform ${isOpen ? 'rotate-90' : ''}`} aria-hidden="true" />
            <GitBranch className="h-3 w-3 shrink-0 text-muted-foreground" aria-hidden="true" />
            <span className="truncate font-medium">{checkout.repository && checkout.worktree ? checkout.repository : checkout.name}</span>
            {checkout.worktree && <span className="shrink-0 text-muted-foreground">worktree</span>}
            <span className="min-w-0 truncate rounded bg-muted px-1 font-mono text-[11px] text-muted-foreground">{checkout.branch}</span>
          </button>
          <span className={`shrink-0 font-mono tabular-nums ${checkout.not_committed ? 'text-amber-600 dark:text-amber-400' : 'text-muted-foreground'}`} title={`${plural(checkout.not_committed, 'file')} not committed in this checkout`} aria-label={`${plural(checkout.not_committed, 'file')} not committed`}>±{checkout.not_committed}</span>
          <span className="shrink-0 text-muted-foreground" title="Against its remote, as Git last fetched it">{checkout.sync}</span>
          <Menu.Root modal={false}>
            <Menu.Trigger type="button" aria-label={`More for ${checkout.name}`} className="inline-flex h-5 w-5 shrink-0 items-center justify-center rounded text-muted-foreground hover:bg-background hover:text-foreground data-[state=open]:bg-background"><MoreHorizontal className="h-3.5 w-3.5" /></Menu.Trigger>
            <Menu.Portal><Menu.Content align="end" sideOffset={4} collisionPadding={12} className="z-[100] w-52 rounded-lg border border-border bg-popover p-1 text-popover-foreground shadow-lg">
              <Menu.Item className={menuRow} onSelect={() => openCheckoutChanges(sessionId, checkout.root)}><GitBranch />Open in Changes</Menu.Item>
              {canRevealInFinder() && <Menu.Item className={menuRow} onSelect={() => void reveal(checkout)}><FolderOpen />{revealLabel()}</Menu.Item>}
              <Menu.Item className={menuRow} onSelect={() => void copy(checkout)}><Copy />Copy path</Menu.Item>
            </Menu.Content></Menu.Portal>
          </Menu.Root>
        </div>
        {isOpen && <CheckoutFiles checkout={checkout} workspacePath={workspacePath} sessionId={sessionId} tabId={tabId} />}
      </div>
    })}
    {data.outside.count > 0 && <p className="px-1 pt-0.5 text-muted-foreground" title={data.outside.paths.map(shownFilePath).join('\n')}>Also {plural(data.outside.count, 'file')} outside any repository.</p>}
    {note && <p role="status" className="px-1 pt-0.5 text-muted-foreground">{note}</p>}
  </div>
}
