import { useState, type ReactNode } from 'react'
import * as Menu from '@radix-ui/react-dropdown-menu'
import { ChevronRight, Copy, FolderOpen, GitBranch, MoreHorizontal } from 'lucide-react'
import type { ReplyNewCheckout } from '../../utils/replyFileChanges'
import type { ChatCheckout } from '../../utils/chatChangedPaths'
import { canRevealInFinder, revealInFinder, revealLabel } from '../../utils/revealInFinder'
import type { AskAgent } from '../workspace/GitExtras'
import { CheckoutPanel } from './ChatCheckoutsList'

const menuRow = 'flex cursor-pointer items-center gap-2.5 rounded-md px-2.5 py-1.5 text-xs outline-none data-[highlighted]:bg-muted [&_svg]:h-3.5 [&_svg]:w-3.5'

/** "New worktree" / "New repository" / "2 new worktrees" for the card's title. */
export function newCheckoutsTitle(checkouts: ReplyNewCheckout[]) {
  const worktrees = checkouts.filter(item => item.worktree).length
  if (checkouts.length === 1) return worktrees ? 'New worktree' : 'New repository'
  if (worktrees === checkouts.length) return `${checkouts.length} new worktrees`
  if (worktrees === 0) return `${checkouts.length} new repositories`
  return `${checkouts.length} new checkouts`
}

const asCheckout = (made: ReplyNewCheckout): ChatCheckout => ({
  root: made.root, name: made.name, repository: made.repository, branch: made.branch || '', worktree: made.worktree,
  not_committed: 0, unpushed: 0, sync: '', files: [], files_count: 0, changed: [], made: true,
})

/** "in review-loop-check maker-label-test from main": where the checkout is. */
function Where({ made }: { made: ReplyNewCheckout }) {
  return <>
    {made.worktree && made.repository && <span className="shrink-0 text-muted-foreground">in {made.repository}</span>}
    <span className="min-w-0 truncate rounded bg-muted px-1 font-mono text-[11px]">{made.name}</span>
    {made.worktree && made.base && <span className="shrink-0 whitespace-nowrap text-muted-foreground">from {made.base}</span>}
  </>
}

/** The card of a reply that changed no file but made a worktree or clone
 * (#5428): it names the new checkout, opens it right here (Not committed |
 * Branch, the same panel as This chat) and shows it in Finder. Nothing to
 * revert, so no Revert. Shared viewers see the names only. */
export function NewCheckoutsCard({ checkouts, workspacePath, sessionId, tabId, interactive, chatLink, chatList, onAsk }: {
  checkouts: ReplyNewCheckout[]; workspacePath: string; sessionId: string; tabId: string; interactive: boolean
  chatLink?: ReactNode; chatList?: ReactNode; onAsk?: AskAgent
}) {
  const [expanded, setExpanded] = useState<string | null>(null)
  const [note, setNote] = useState('')
  const reveal = async (made: ReplyNewCheckout) => {
    setNote('')
    try { await revealInFinder(workspacePath, made.root) } catch (cause) { setNote(cause instanceof Error ? cause.message : 'This folder could not be opened.') }
  }
  const copy = async (made: ReplyNewCheckout) => {
    setNote('')
    try { await navigator.clipboard.writeText(made.root); setNote(`Copied ${made.root}.`) } catch { setNote('Could not copy the path.') }
  }
  const menu = (made: ReplyNewCheckout) => interactive ? <Menu.Root modal={false}>
    <Menu.Trigger type="button" aria-label={`More for ${made.name}`} className="inline-flex h-5 w-5 shrink-0 items-center justify-center rounded text-muted-foreground hover:bg-muted hover:text-foreground data-[state=open]:bg-muted"><MoreHorizontal className="h-3.5 w-3.5" /></Menu.Trigger>
    <Menu.Portal><Menu.Content align="end" sideOffset={4} collisionPadding={12} className="z-[100] w-52 rounded-lg border border-border bg-popover p-1 text-popover-foreground shadow-lg">
      {canRevealInFinder() && <Menu.Item className={menuRow} onSelect={() => void reveal(made)}><FolderOpen />{revealLabel()}</Menu.Item>}
      <Menu.Item className={menuRow} onSelect={() => void copy(made)}><Copy />Copy path</Menu.Item>
    </Menu.Content></Menu.Portal>
  </Menu.Root> : null
  const opener = (made: ReplyNewCheckout, children: ReactNode) => {
    const isOpen = expanded === made.root
    return interactive
      ? <button type="button" aria-expanded={isOpen} title={`${made.root} · open it here`} onClick={() => setExpanded(isOpen ? null : made.root)} className="flex min-w-0 flex-1 items-center gap-1.5 text-left">
        <ChevronRight className={`h-3 w-3 shrink-0 text-muted-foreground transition-transform ${isOpen ? 'rotate-90' : ''}`} aria-hidden="true" />{children}
      </button>
      : <span className="flex min-w-0 flex-1 items-center gap-1.5" title={made.root}>{children}</span>
  }
  const panel = (made: ReplyNewCheckout) => interactive && expanded === made.root
    ? <CheckoutPanel checkout={asCheckout(made)} workspacePath={workspacePath} sessionId={sessionId} tabId={tabId} onAsk={onAsk} made /> : null
  const single = checkouts.length === 1 ? checkouts[0] : null
  return <section data-testid="reply-new-checkouts" className="reply-file-toolbar my-2 rounded-md border border-border px-2.5 py-1 text-xs" aria-label="Checkouts made during this turn">
    {single ? <>
      <div className="flex min-w-0 items-center gap-2">
        {opener(single, <>
          <GitBranch className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
          <span className="shrink-0 font-medium">{newCheckoutsTitle(checkouts)}</span>
          <Where made={single} />
          <span className="shrink-0 whitespace-nowrap text-muted-foreground">· no changes yet</span>
        </>)}
        {chatLink}
        {menu(single)}
      </div>
      {panel(single)}
    </> : <>
      <div className="flex min-w-0 items-center gap-2">
        <span className="flex min-w-0 flex-1 items-center gap-1.5 font-medium"><GitBranch className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />{newCheckoutsTitle(checkouts)}<span className="font-normal text-muted-foreground">· no changes yet</span></span>
        {chatLink}
      </div>
      <div className="mt-1 border-t border-border pt-1">
        {checkouts.map(made => <div key={made.root}>
          <div className="flex min-w-0 items-center gap-2 rounded px-1 py-0.5 hover:bg-muted">
            {opener(made, <Where made={made} />)}
            {made.branch && made.branch !== made.name && <span className="min-w-0 shrink truncate font-mono text-[11px] text-muted-foreground">{made.branch}</span>}
            {menu(made)}
          </div>
          {panel(made)}
        </div>)}
      </div>
    </>}
    {chatList}
    {note && <p role="status" className="px-1 pt-0.5 text-muted-foreground">{note}</p>}
  </section>
}
