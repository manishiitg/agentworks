import { useState, type ReactNode } from 'react'
import { Eye, Info, Lock, MessageCircleQuestion, Users } from 'lucide-react'
import { cn } from '../../lib/utils'

/** The three ways to use a teammate's chat (owner, 7 Dec, mockup "Teammate chat: Pairing, Ask, Private"). Every surface
 * names the same mode in the same colour: the teammate chat view (header chip, strip above the box, the Send button's
 * tooltip), the Team panel row, the Live board, Team › Always-on agents and the terminal view.
 * - Pairing: you work in the chat; what you send goes to the agent and it acts on it.
 * - Ask: you read it and ask questions; answers come from what it already said, so the agent isn't interrupted.
 * - Private: you see its card only; your own agent asks it for you. */
export type TeammateChatMode = 'pairing' | 'ask' | 'private' | 'view'

/** Mode from the server's row: can_pair_write wins; a chat the server keeps private (its private line) is Private. */
export function teammateChatMode(row: { canPairWrite?: boolean; privateLine?: boolean; viewOnly?: boolean }): TeammateChatMode {
 if (row.canPairWrite) return 'pairing'
 if (row.privateLine) return 'private'
 if (row.viewOnly) return 'view'
 return 'ask'
}

export const MODE_WORD: Record<TeammateChatMode, string> = { pairing: 'Pairing', ask: 'Ask', private: 'Private', view: 'View only' }
export const UNIFIED_MODE_WORD: Record<TeammateChatMode, string> = { pairing: 'Read & reply', ask: 'Ask', private: 'Private', view: 'View only' }

export const MODE_LINE: Record<TeammateChatMode, string> = {
 pairing: 'You work in the chat together. What you send goes to the agent.',
 ask: "You can read it and ask questions. The agent isn't interrupted.",
 private: 'You see its card only. Your agent can ask it for you.',
 view: 'You can read this chat. Typing needs Pairing from its owner.',
}

export const UNIFIED_MODE_LINE: Record<TeammateChatMode, string> = {
 pairing: 'You work in the chat together. What you send goes to the agent.',
 ask: 'Chat history stays private. Your Q&A stays in your own Ask thread.',
 private: 'Chat history stays private. Ask without seeing past messages.',
 view: 'You can read this chat. Replying needs Read & reply access from its owner.',
}

const TONE: Record<TeammateChatMode, { chip: string; dot: string; strip: string; box: string }> = {
 pairing: {
  chip: 'border-emerald-500/35 bg-emerald-500/10 text-emerald-700 dark:text-emerald-400',
  dot: 'bg-emerald-500',
  strip: 'border-emerald-500/35 bg-emerald-500/10',
  box: '[&>[data-chat-composer-card]]:ring-1 [&>[data-chat-composer-card]]:ring-emerald-500/60',
 },
 ask: {
  chip: 'border-sky-500/35 bg-sky-500/10 text-sky-700 dark:text-sky-400',
  dot: 'bg-sky-500',
  strip: 'border-sky-500/35 bg-sky-500/10',
  box: '[&>[data-chat-composer-card]]:ring-1 [&>[data-chat-composer-card]]:ring-sky-500/40',
 },
 private: {
  chip: 'border-border bg-muted/70 text-muted-foreground',
  dot: 'bg-muted-foreground/60',
  strip: 'border-border bg-muted/40',
  box: '',
 },
 view: {
  chip: 'border-border bg-muted/70 text-muted-foreground',
  dot: 'bg-muted-foreground/60',
  strip: 'border-border bg-muted/40',
  box: '',
 },
}

export const modeBoxClass = (mode: TeammateChatMode) => TONE[mode].box

function ModeIcon({ mode, className }: { mode: TeammateChatMode; className?: string }) {
 if (mode === 'pairing') return <Users aria-hidden="true" className={className} />
 if (mode === 'private') return <Lock aria-hidden="true" className={className} />
 if (mode === 'view') return <Eye aria-hidden="true" className={className} />
 return <MessageCircleQuestion aria-hidden="true" className={className} />
}

/** Header chip: the mode's word in its colour. */
export function ModeChip({ mode, className, unifiedShare = false }: { mode: TeammateChatMode; className?: string; unifiedShare?: boolean }) {
 const words = unifiedShare ? UNIFIED_MODE_WORD : MODE_WORD
 const lines = unifiedShare ? UNIFIED_MODE_LINE : MODE_LINE
 return <span data-mode={mode} title={lines[mode]} className={cn('inline-flex shrink-0 items-center gap-1 rounded-full border px-1.5 py-0.5 text-[10px] font-semibold leading-none', TONE[mode].chip, className)}>
  {mode === 'pairing' ? <span aria-hidden="true" className={cn('h-1.5 w-1.5 rounded-full', TONE[mode].dot)} /> : <ModeIcon mode={mode} className="h-2.5 w-2.5" />}
  {words[mode]}
 </span>
}

/** Row mark on lists (Team panel, Live board, Team › Always-on agents): a dot in the mode's colour, its word on hover. */
/** The coloured strip above a teammate chat's box: bold mode sentence, plain explanation, actions on the right. */
export function ModeStrip({ mode, title, children, actions }: { mode: TeammateChatMode; title: string; children?: ReactNode; actions?: ReactNode }) {
 // One line (owner, 7 Dec): the sentence is cut to fit; hovering shows all of it.
 const detail = Array.isArray(children) ? children.filter(part => typeof part === 'string' || typeof part === 'number').join('') : typeof children === 'string' ? children : ''
 return <div data-testid="teammate-mode-strip" data-mode={mode} className={cn('mb-1.5 flex flex-wrap items-center gap-2 rounded-lg border px-2.5 py-1 text-[11.5px] text-foreground sm:flex-nowrap', TONE[mode].strip)}>
  <ModeIcon mode={mode} className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
  <span className="min-w-0 flex-1 truncate" title={detail ? `${title} ${detail}` : title}><strong className="font-semibold">{title}</strong>{children && <span className="text-muted-foreground"> {children}</span>}</span>
  {actions && <span className="flex shrink-0 items-center gap-0.5">{actions}</span>}
 </div>
}

const INTRO_KEY = 'agentworks.teammateChatModes.seen'

/** First visit to a teammate's chat explains the three modes once; afterwards the ⓘ next to the chip opens it again. */
export function ModeIntro({ unifiedShare = false }: { unifiedShare?: boolean }) {
 const [seen, setSeen] = useState(() => { try { return localStorage.getItem(INTRO_KEY) === '1' } catch { return true } })
 const [open, setOpen] = useState(false)
 const close = () => { setOpen(false); if (!seen) { setSeen(true); try { localStorage.setItem(INTRO_KEY, '1') } catch { /* private mode */ } } }
 const shown = open || !seen
 const lines = unifiedShare ? UNIFIED_MODE_LINE : MODE_LINE
 const modes: TeammateChatMode[] = unifiedShare ? ['pairing', 'view', 'ask'] : ['pairing', 'ask', 'private']
 return <span className="relative shrink-0">
  <button type="button" aria-label="How a teammate's chat works" title="How a teammate's chat works" onClick={() => shown ? close() : setOpen(true)} className="rounded p-0.5 text-muted-foreground hover:bg-muted hover:text-foreground"><Info className="h-3 w-3" aria-hidden="true" /></button>
  {shown && <div role="dialog" aria-label="How a teammate's chat works" className="absolute left-0 top-6 z-30 w-80 rounded-xl border border-border bg-popover p-3 text-xs text-popover-foreground shadow-lg">
   <p className="mb-2 font-semibold">How a teammate's chat works</p>
   {modes.map(mode => <div key={mode} className="mb-1.5 flex items-start gap-2">
    <ModeChip mode={mode} unifiedShare={unifiedShare} className="mt-0.5 min-w-[74px] justify-center" />
    <span className="min-w-0 text-muted-foreground">{lines[mode]}</span>
   </div>)}
   <div className="mt-2 text-right"><button type="button" onClick={close} className="rounded-md border border-border bg-background px-2.5 py-1 text-xs font-medium hover:bg-muted">Got it</button></div>
  </div>}
 </span>
}
