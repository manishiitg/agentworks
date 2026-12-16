import { useEffect, useRef, useState, type ReactNode } from 'react'
import { MessageCircle } from 'lucide-react'
import { createPortal } from 'react-dom'
import type { WorkContext } from './teamApi'
import { WorkContextChip } from './WorkContextChip'

export type AgentCardFields = {
  name: string
  /** Its one line (purpose), written once. */
  purpose?: string
  features?: string
  responsibilities?: string
  /** What it may do when a teammate asks (when_others_ask), written once by its person. */
  limits?: string
  /** "Ask it to" examples, from its identity. */
  examples?: string[]
  /** What it works on, from its own work (the server's work context). */
  workContext?: WorkContext | null
  /** Whose agent it is, on a teammate's agent. */
  owner?: string
  /** What its Slack watches cover, as the server words it ("Watching #releases · Draft & ask", #8433). */
  watching?: string[]
}

/**
 * The shared agent card (owner, 12 Dec, shared-agent-card mockup): the same card in the Sharing menu ("what teammates
 * see") and when pointing at an agent in the Team panel. Two parts are written once (line, limits); Working on and
 * Ask it to come from its work. Every value is the server's.
 */
export function AgentCardPreview({ card, className = '', teammate = false, profileActions }: { profileActions?: ReactNode; card: AgentCardFields; className?: string; /** A teammate's card leaves out parts its person hasn't written. */ teammate?: boolean }) {
  const examples = (card.examples || []).map(item => item.trim()).filter(Boolean)
  const working = card.workContext?.team_issue && card.workContext.issue_ref ? card.workContext : undefined
  return <div data-testid="agent-card" className={`min-w-0 space-y-1.5 text-xs ${className}`}>
    <div className="min-w-0">
      <div className="flex flex-wrap items-center gap-1">
        <span className="min-w-0 truncate text-sm font-semibold text-foreground">{card.name}</span>
        {profileActions}
      </div>
      {card.owner && <div className="truncate text-[11px] text-muted-foreground">{card.owner}'s agent</div>}
      <div className={`break-words ${card.purpose ? 'text-foreground' : 'italic text-muted-foreground'}`}>{card.purpose || 'No line yet'}</div>
    </div>
    {card.features && <div className="flex flex-wrap gap-1" aria-label="Features owned">{card.features.split(',').map(f => f.trim()).filter(Boolean).map((f,i) => <span key={i} className="max-w-full break-words rounded-md bg-primary/10 px-2 py-1 text-[11px] text-primary">{f}</span>)}</div>}
    {card.responsibilities && <p className="break-words">{card.responsibilities}</p>}
    {working && <div className="flex min-w-0 items-center gap-1.5"><span className="shrink-0 text-[11px] text-muted-foreground">Working on</span><WorkContextChip workContext={working} interactive /></div>}
    {(card.watching || []).map(line => <div key={line} data-testid="agent-card-watching" className="truncate text-[11px] text-muted-foreground">{line}</div>)}
    {examples.length > 0 && (profileActions ? <div className="pt-2">
      <p className="mb-1.5 font-medium">What teammates can ask</p>
      <ul className="space-y-1" aria-label="Example questions">
        {examples.map((question, i) => <li key={i} className="flex items-start gap-2 rounded-md bg-muted/60 px-2.5 py-2">
          <MessageCircle aria-hidden className="mt-0.5 size-3.5 shrink-0 text-primary" />
          <span className="min-w-0 break-words">{question}</span>
        </li>)}
      </ul>
    </div> : <div className="break-words"><span className="text-[11px] text-muted-foreground">Ask it to: </span>{examples.join(' · ')}</div>)}
    {(card.limits || !teammate) && <div className="break-words"><span className="text-[11px] text-muted-foreground">For teammates: </span>{card.limits || <span className="italic text-muted-foreground">no limits set yet</span>}</div>}
  </div>
}

/**
 * Pointing at an agent in the Team panel opens its card beside the row (owner, 12 Dec: "Point at an agent in the Team
 * panel: the card opens beside it"). The panel sits on the right, so the card opens to its left, in a portal so the
 * panel's scroll box does not clip it.
 */
export function AgentCardOnHover({ card, children }: { card: AgentCardFields; children: ReactNode }) {
  const anchor = useRef<HTMLDivElement>(null)
  const timer = useRef<number | undefined>(undefined)
  const [at, setAt] = useState<{ top: number; right: number } | null>(null)
  useEffect(() => () => window.clearTimeout(timer.current), [])
  const show = () => {
    window.clearTimeout(timer.current)
    timer.current = window.setTimeout(() => {
      const rect = anchor.current?.getBoundingClientRect()
      if (!rect) return
      setAt({ top: Math.max(8, Math.min(rect.top, window.innerHeight - 220)), right: Math.max(8, window.innerWidth - rect.left + 8) })
    }, 120)
  }
  const hide = () => { window.clearTimeout(timer.current); setAt(null) }
  return <div ref={anchor} onMouseEnter={show} onMouseLeave={hide} onFocus={show} onBlur={hide}>
    {children}
    {at && createPortal(<div role="tooltip" style={{ top: at.top, right: at.right }} className="pointer-events-none fixed z-50 w-72 rounded-xl border border-border bg-popover px-3 py-2.5 text-popover-foreground shadow-lg">
      <AgentCardPreview card={card} teammate />
    </div>, document.body)}
  </div>
}
