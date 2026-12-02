import { useState } from 'react'
import * as Menu from '@radix-ui/react-dropdown-menu'
import { Copy, FolderOpen, GitBranch, MoreHorizontal } from 'lucide-react'
import type { ChatCheckouts, ChatCheckout } from '../../utils/chatChangedPaths'
import { shownFilePath } from '../../utils/replyFileChanges'
import { openCheckoutChanges } from '../workspace/chatFileNavigation'
import { canRevealInFinder, revealInFinder, revealLabel } from '../../utils/revealInFinder'

const plural = (n: number, word: string) => `${n} ${word}${n === 1 ? '' : 's'}`
const menuRow = 'flex cursor-pointer items-center gap-2.5 rounded-md px-2.5 py-1.5 text-xs outline-none data-[highlighted]:bg-muted [&_svg]:h-3.5 [&_svg]:w-3.5'

/** "This chat: 3 checkouts" for the reply card's link; "This chat" until loaded. */
export function chatCheckoutsLabel(data: ChatCheckouts | null) {
  if (!data) return 'This chat'
  const n = data.checkouts.length
  return n ? `This chat: ${plural(n, 'checkout')}` : 'This chat'
}

/** The checkouts this chat edited in (git-first Changes, owner 2 Dec): each
 * with git's files not committed (±N, the Git panel's number) and its push
 * state. A row opens that checkout's changes; ⋯ shows it in Finder. Another
 * chat's worktree is never listed here. */
export function ChatCheckoutsList({ data, workspacePath, sessionId }: { data: ChatCheckouts | null; workspacePath: string; sessionId: string }) {
  const [note, setNote] = useState('')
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
    {data.checkouts.map(checkout => <div key={checkout.root} className="flex min-w-0 items-center gap-2 rounded px-1 py-0.5 hover:bg-muted" data-testid="reply-chat-checkout">
      <button type="button" className="flex min-w-0 flex-1 items-center gap-1.5 text-left" title={`${checkout.root || 'Project folder'} · ${plural(checkout.files_count, "file")} from this chat. Open its changes.`} onClick={() => openCheckoutChanges(sessionId, checkout.root)}>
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
          {canRevealInFinder() && <Menu.Item className={menuRow} onSelect={() => void reveal(checkout)}><FolderOpen />{revealLabel()}</Menu.Item>}
          <Menu.Item className={menuRow} onSelect={() => void copy(checkout)}><Copy />Copy path</Menu.Item>
        </Menu.Content></Menu.Portal>
      </Menu.Root>
    </div>)}
    {data.outside.count > 0 && <p className="px-1 pt-0.5 text-muted-foreground" title={data.outside.paths.map(shownFilePath).join('\n')}>Also {plural(data.outside.count, 'file')} outside any repository.</p>}
    {note && <p role="status" className="px-1 pt-0.5 text-muted-foreground">{note}</p>}
  </div>
}
