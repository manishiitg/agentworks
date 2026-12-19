import { SSHMachineBadge } from '../SSHMachineBadge'
import { LoadingIndicator } from '../ui/LoadingIndicator'
import { Clock, Cloud, Laptop, Users } from 'lucide-react'
import { desktopLabels } from '../../utils/desktopPlatform'
import { useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import type { AgentMenuState } from './agentMenuState'
import type { TeamTabPresence, TeamTabSetup } from '../../products/work/teamApi'

/** The switch-agent key on this computer: ⌘ on a Mac, Ctrl elsewhere. */
export const AGENT_KEY = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform) ? '⌘' : 'Ctrl+'

/** Sharing and automation are independent. Use only the server's enabled setup rows. */
export function enabledAgentAutomations(setup?: TeamTabSetup) {
  return setup?.starts_on_own ? setup.automations.filter(item => item.on) : []
}
/** The one sharing mark per agent: shared with the team or only you. */
export function AgentSetupMark({ setup, className = 'inline-flex' }: { setup?: TeamTabSetup; className?: string }) {
  if (!setup) return null
  const active = enabledAgentAutomations(setup)
  const showReach = !!setup.reach
  if (!showReach && !active.length) return null
  const reach = setup.reach === 'team' ? 'Shared with team' : 'Only you'
  const label = [...(showReach ? [reach] : []), ...active.map(item => `${item.kind}: ${item.name} · ${item.line}`)].join('\n')
  return <span role="img" aria-label={label} title={label} className={`${className} shrink-0 items-center gap-1.5`}>
    {showReach && <span className="relative inline-flex"><Users aria-hidden="true" className="h-3 w-3 text-primary" />
</span>}
    {active.length > 0 && <Clock aria-hidden="true" className="h-3 w-3 text-[hsl(var(--warning))]" />}
  </span>
}

/** Where an agent runs, from the server's row (owner, 15 Nov): a cloud for an agent on the server, with its online
 * space (Team or Only you, #7878); nothing on a Mac, except an online project's agent on your own computer ('laptop', #6952).
 * The left menu and the chat header use this one mark. */
export function AgentPlaceMark({ place, label, accentColor, space }: { place?: 'mac' | 'server' | 'ssh' | 'laptop'; label?: string; accentColor?: string; space?: string }) {
  const sshColor = useConnectedWorkStore(state => {
    if (place !== 'ssh' || accentColor) return undefined
    const target = label?.trim()
    if (!target) return undefined
    return state.connections.find(item => item.kind === 'ssh' && (item.name === target || item.id === target))?.accent_color
  })
  if (place === 'server') {
    // The online project's space, from the server (#7878): ☁ Team or ☁ Only you; no word when it is not known.
    const word = space === 'team' ? 'Team' : space === 'mine' ? 'Only you' : ''
    const line = space === 'team' ? 'Online in the Team project: everyone in it can use this' : space === 'mine' ? 'Online in your own space: only you see this' : 'Runs on the server, always available'
    return <span title={line} aria-label={line} role="img" className="inline-flex shrink-0 items-center gap-0.5 text-[10px] text-muted-foreground"><Cloud aria-hidden="true" className="h-3 w-3 text-sky-500" />{word && <span aria-hidden="true">{word}</span>}</span>
  }
  if (place === 'laptop') {
    const line = `Runs on ${desktopLabels().thisComputer}`
    return <span title={line} aria-label={line} role="img" className="shrink-0"><Laptop aria-hidden="true" className="h-3 w-3 text-muted-foreground" /></span>
  }
  if (place === 'ssh') {
    const machine = label?.trim() || 'SSH machine'
    const dotColor = accentColor || sshColor
    return <SSHMachineBadge name={label?.trim()} title={`Runs on ${machine}`} color={dotColor} size="chat" />
  }
  return null
}

/** The dot by a teammate's name (owner, 6 Nov): green with their Mac on, blue with it off while their shared agents
 * answer from the server, grey when they wait for it; nothing when the server gives no presence (their agents work on
 * the server). The server picks the tone (crew_team_tab.go). */
export function PersonPresenceDot({ presence, className = 'h-1.5 w-1.5' }: { presence?: TeamTabPresence; className?: string }) {
  if (!presence) return null
  const tone = presence.online ? 'bg-emerald-500' : presence.tone === 'server' ? 'bg-sky-500' : 'bg-muted-foreground/50'
  return <span role="img" aria-label={presence.line} title={presence.line} className={`${className} shrink-0 rounded-full ${tone}`} />
}

/** The one mark an agent shows, the same as the chat tabs have always shown (owner, 4 Nov): the shared indicator while it works,
 * a pulsing amber ring when it needs you, red when it failed (until opened), green when a reply is not read yet, and a
 * green pulse while someone else is asking it. Nothing when all is quiet. */
export function AgentMark({ state, asking, dot = false }: { state: AgentMenuState; asking?: boolean; dot?: boolean }) {
  // The left menu's quieter form (PLAT-746): one small dot per state, working pulsing gently (still under reduced motion).
  if (dot && state === 'running') return <span data-theme-agent-dot="" data-theme-agent-state="running" role="img" aria-label="Working" title="Working" className="h-2 w-2 shrink-0 rounded-full bg-info motion-safe:animate-pulse" />
  if (dot && state === 'waiting') return <span data-theme-agent-dot="" data-theme-agent-state="waiting" role="img" aria-label="Needs you" title="Needs you" className="h-2 w-2 shrink-0 rounded-full bg-[hsl(var(--warning))]" />
  // Waiting on parent: a quiet ring, since the parent chat answers, not the person.
  if (state === 'awaiting') return <span data-theme-agent-dot="" data-theme-agent-state="awaiting" role="img" aria-label="Waiting on parent" title="Waiting on parent" className="h-2 w-2 shrink-0 rounded-full border border-info" />
  if (state === 'running') return <LoadingIndicator data-theme-agent-state="running" role="img" aria-label="Working" className="h-3 w-3 shrink-0 text-info" />
  if (state === 'waiting') return <span data-theme-agent-state="waiting" role="img" aria-label="Needs you" title="Needs you" className="relative grid h-3 w-3 shrink-0 place-items-center">
    <span className="absolute inline-flex h-3 w-3 animate-ping rounded-full bg-[hsl(var(--warning))] opacity-60" />
    <span className="relative h-2.5 w-2.5 rounded-full bg-[hsl(var(--warning))]" />
  </span>
  const [label, tone] = state === 'failed' ? ['Failed', 'bg-[hsl(var(--destructive))]']
    : asking ? ['Someone is asking it now', 'bg-emerald-500 motion-safe:animate-pulse']
      : state === 'done' ? ['Completed — open to mark as seen', 'bg-[hsl(var(--success))]'] : ['', '']
  return label ? <span data-theme-agent-dot="" data-theme-agent-state={state || undefined} role="img" aria-label={label} title={label} className={`h-2 w-2 shrink-0 rounded-full ${tone}`} /> : null
}

/** How long ago, short: "now", "5m", "3h", "1d", "2w", "1y". Empty when unknown. */
/** The newer of two times (a live session's activity and the saved last message), for shortAgo. */
export function latestTime(...values: (string | undefined)[]) {
  return values.reduce<string | undefined>((best, value) => (Date.parse(value || '') || 0) > (Date.parse(best || '') || 0) ? value : best, undefined)
}

export function shortAgo(value?: string, now = Date.now()) {
  const at = Date.parse(value || '')
  if (!Number.isFinite(at) || at <= 0) return ''
  const minutes = Math.max(0, Math.floor((now - at) / 60_000))
  if (minutes < 1) return 'now'
  if (minutes < 60) return `${minutes}m`
  if (minutes < 24 * 60) return `${Math.floor(minutes / 60)}h`
  // At most a number and one letter, so the agent's name keeps the room (owner, 20 Nov).
  const days = Math.floor(minutes / (24 * 60))
  if (days < 7) return `${days}d`
  if (days < 365) return `${Math.floor(days / 7)}w`
  return `${Math.floor(days / 365)}y`
}
