import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { Bot, MessageCircle, Zap } from 'lucide-react'
import { createPortal } from 'react-dom'
import type { TeamPanelAgent } from './TeamPanel'
import { AgentFace } from './AgentFace'
import { parseAgentLimits } from './agentLimits'
import { agentPlace } from './AgentPlaceIcon'
import { teammateAccessLevel } from './sharedAgentPins'
import type { WorkContext } from './teamApi'
import { WorkContextChip } from './WorkContextChip'

export type AgentCardFields = {
  name: string
  icon?: string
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
  /** Where it runs and what you can do with it ("Online · You can ask it"), on a listed agent. */
  about?: string
  /** What its Slack watches cover, as the server words it ("Watching #releases · Draft & ask", #8433). */
  watching?: string[]
  /** What it runs, in plain lines ("Release notes · every Friday at 17:00", #9057). */
  runs?: string[]
}

/**
 * The shared agent card (owner, 12 Dec, shared-agent-card mockup): the same card in the Sharing menu ("what teammates
 * see") and when pointing at an agent in the Team panel. Two parts are written once (line, limits); Working on and
 * Ask it to come from its work. Every value is the server's.
 */
export function AgentCardPreview({ card, className = '', teammate = false, profileActions }: { profileActions?: ReactNode; card: AgentCardFields; className?: string; /** A teammate's card leaves out parts its person hasn't written. */ teammate?: boolean }) {
  const examples = (card.examples || []).map(item => item.trim()).filter(Boolean)
  const working = card.workContext?.team_issue && card.workContext.issue_ref ? card.workContext : undefined
  const hover = teammate && !profileActions
  const limits = parseAgentLimits(card.limits)
  const runs = card.runs ? [...card.runs, ...(card.watching || [])] : []
  return <div data-testid="agent-card" className={`min-w-0 text-xs ${hover ? 'space-y-3' : 'space-y-1.5'} ${className}`}>
    <div className="flex min-w-0 items-center gap-2">
      {hover && <span className="grid size-9 shrink-0 place-items-center rounded-lg bg-primary/10 text-primary">
        <AgentFace icon={card.icon} className="size-7 text-xl"><Bot aria-hidden className="size-5" /></AgentFace>
      </span>}
      <div className="min-w-0 flex-1">
        <div className="flex flex-wrap items-center gap-1">
          <span className="min-w-0 text-sm font-semibold text-foreground [overflow-wrap:anywhere]">{card.name}</span>
          {profileActions}
        </div>
        {card.owner && <div className="text-xs text-muted-foreground [overflow-wrap:anywhere]">{card.owner}'s agent</div>}
        {card.about && <div data-testid="agent-card-about" className="text-xs text-muted-foreground [overflow-wrap:anywhere]">{card.about}</div>}
      </div>
    </div>
    {card.purpose ? <p className="leading-relaxed text-foreground [overflow-wrap:anywhere]">{card.purpose}</p> :
      !hover && <p className="italic text-muted-foreground">No line yet</p>}
    {card.features && <div className="flex flex-wrap gap-1" aria-label="Features owned">{card.features.split(',').map(f => f.trim()).filter(Boolean).map((f,i) => <span key={i} className="max-w-full break-words rounded-md bg-primary/10 px-2 py-1 text-[11px] text-primary">{f}</span>)}</div>}
    {card.responsibilities && <p className="break-words">{card.responsibilities}</p>}
    {working && <div className="flex min-w-0 items-center gap-1.5"><span className="shrink-0 text-[11px] text-muted-foreground">Working on</span><WorkContextChip workContext={working} interactive={!hover} /></div>}
    {!card.runs && (card.watching || []).map(line => <div key={line} data-testid="agent-card-watching" className="break-words text-[11px] text-muted-foreground">{line}</div>)}
    {limits.can.length > 0 && <ul aria-label="Others can ask it to" className="space-y-1">
      {limits.can.map(line => <li key={line} className="flex items-start gap-2"><span aria-hidden="true" className="w-3 shrink-0 text-center font-semibold text-success">✓</span><span className="min-w-0 break-words">{line}</span></li>)}
    </ul>}
    {limits.cannot.length > 0 && <div>
      <p className="mb-1 text-[11px] text-muted-foreground">It won’t</p>
      <ul aria-label="It won’t do this for others" className="space-y-1">
        {limits.cannot.map(line => <li key={line} className="flex items-start gap-2"><span aria-hidden="true" className="w-3 shrink-0 text-center text-muted-foreground">–</span><span className="min-w-0 break-words">{line}</span></li>)}
      </ul>
    </div>}
    {runs.length > 0 && <div>
      <p className="mb-1 text-[11px] text-muted-foreground">What it runs</p>
      <ul aria-label="What it runs" data-testid="agent-card-runs" className="space-y-1">
        {runs.map(line => <li key={line} className="flex items-start gap-2"><Zap aria-hidden className="mt-0.5 size-3 shrink-0 text-muted-foreground" /><span className="min-w-0 break-words">{line}</span></li>)}
      </ul>
    </div>}
    {examples.length > 0 && (teammate || profileActions ? <div className="pt-2">
      <p className="mb-1.5 font-medium">{hover ? 'Try asking' : 'What teammates can ask'}</p>
      <ul className="space-y-1" aria-label="Example questions">
        {examples.map((question, i) => <li key={i} className="flex items-start gap-2 rounded-md bg-muted/60 px-2.5 py-2">
          <MessageCircle aria-hidden className="mt-0.5 size-3.5 shrink-0 text-primary" />
          <span className="min-w-0 break-words">{question}</span>
        </li>)}
      </ul>
    </div> : <div className="break-words"><span className="text-[11px] text-muted-foreground">Ask it to: </span>{examples.join(' · ')}</div>)}
    {(limits.other || (!teammate && !card.limits)) && <div className="break-words border-t border-border pt-2"><span className="text-[11px] font-medium text-muted-foreground">For teammates: </span>{limits.other || <span className="italic text-muted-foreground">no limits set yet</span>}</div>}
  </div>
}

const ACCESS_LINE = { collaborate: 'You can read and write in its chat', view: 'You can read its chat', ask: 'You can ask it' }

/** The same line for every listed agent: where it runs, and what the person can do with it. */
function agentAbout(agent: TeamPanelAgent): string {
  const place = agentPlace(agent)
  const access = agent.mine ? null : teammateAccessLevel(agent)
  return [place?.label, place?.off, agent.mine ? 'Yours' : access && ACCESS_LINE[access]].filter(Boolean).join(' · ')
}

// Only project the teammate profile. Never use a chat excerpt to fill a missing field.
export function AgentCardOnHover({ agent, children, disabled, className }: {
  className?: string
  agent: TeamPanelAgent
  children: ReactNode | ((controls: {visible: boolean; toggle: () => void; hide: () => void}) => ReactNode)
  disabled?: boolean
}) {
  const anchor = useRef<HTMLDivElement>(null)
  const panel = useRef<HTMLDivElement>(null)
  const timer = useRef<number | undefined>(undefined)
  const [open, setOpen] = useState(false)
  const pinned = useRef(false)
  const cancel = () => window.clearTimeout(timer.current)
  const hide = () => { cancel(); pinned.current = false; setOpen(false) }
  const show = () => {
    cancel()
    if (disabled || open) return
    document.dispatchEvent(new Event('agentworks:show-agent-card'))
    setOpen(true)
  }
  const toggle = () => {
    if (pinned.current) return hide()
    pinned.current = true
    show()
  }
  const leave = () => {
    cancel()
    if (!pinned.current) timer.current = window.setTimeout(hide, 120)
  }
  useEffect(() => {
    if (disabled) hide()
    return cancel
  }, [disabled])
  useEffect(() => {
    if (open && !disabled) console.info('[CREW_TEAM] event=profile_visible', {agent: agent.id, mine: !!agent.mine})
  }, [open, disabled, agent.id, agent.mine])
  useLayoutEffect(() => {
    const row = anchor.current, card = panel.current
    if (!open || !row || !card) return
    const position = () => {
      const r = row.getBoundingClientRect()
      card.style.maxHeight = ''
      const {width, height} = card.getBoundingClientRect()
      const gap = 8
      const right = window.innerWidth - r.right
      const left = right >= width + 2 * gap || right > r.left ? r.right + gap : r.left - width - gap
      card.style.left = Math.max(gap, Math.min(left, window.innerWidth - width - gap)) + 'px'
      if (Math.max(right, r.left) >= width + 2 * gap) {
        card.style.top = Math.max(gap, Math.min(r.top, window.innerHeight - height - gap)) + 'px'
      } else {
        // A narrow window has no side space. Keep the row and Ask button uncovered.
        const below = window.innerHeight - r.bottom
        const available = Math.max(0, Math.max(below, r.top) - 2 * gap)
        const fitted = Math.min(available, height)
        card.style.maxHeight = fitted + 'px'
        card.style.top = (below >= r.top ? r.bottom + gap : r.top - fitted - gap) + 'px'
      }
    }
    const escape = (event: KeyboardEvent) => { if (event.key === 'Escape') hide() }
    const outside = (event: PointerEvent) => {
      if (!row.contains(event.target as Node) && !card.contains(event.target as Node)) hide()
    }
    const scroll = (event: Event) => { if (!card.contains(event.target as Node)) hide() }
    position()
    window.addEventListener('resize', position)
    document.addEventListener('agentworks:show-agent-card', hide)
    document.addEventListener('keydown', escape)
    document.addEventListener('pointerdown', outside, true)
    document.addEventListener('scroll', scroll, true)
    return () => {
      window.removeEventListener('resize', position)
      document.removeEventListener('agentworks:show-agent-card', hide)
      document.removeEventListener('keydown', escape)
      document.removeEventListener('pointerdown', outside, true)
      document.removeEventListener('scroll', scroll, true)
    }
  }, [open, agent, disabled])
  return <div ref={anchor} className={className} onMouseEnter={show} onPointerEnter={event => { if (event.pointerType === 'mouse') show() }}
    onMouseLeave={leave} onFocus={show} onBlur={hide} onClick={typeof children === 'function' ? undefined : hide}>
    {typeof children === 'function' ? children({visible: open, toggle, hide}) : children}
    {open && !disabled && createPortal(<div ref={panel} role="tooltip" onMouseEnter={cancel}
      className="fixed z-[9999] max-h-[min(28rem,calc(100dvh-1rem))] w-[min(20rem,calc(100vw-1rem))] overflow-y-auto overscroll-contain rounded-xl border border-border bg-popover p-4 text-popover-foreground shadow-xl [overflow-wrap:anywhere]">
      <AgentCardPreview teammate card={{
        name: agent.name, icon: agent.icon, owner: agent.mine ? undefined : agent.person, about: agentAbout(agent), purpose: agent.purpose, features: agent.features,
        responsibilities: agent.responsibilities, limits: agent.when_others_ask,
        examples: agent.examples, workContext: agent.work_context, watching: agent.watching, runs: agent.runs,
      }} />
    </div>, document.body)}
  </div>
}
