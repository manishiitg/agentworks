import { Cloud, Laptop, Server } from 'lucide-react'

export type AgentPlaceFields = {
  mine?: boolean
  online?: boolean
  online_project?: string
  place?: string
  machine_kind?: string
  machine_name?: string
}

/** Where an agent runs, in the same words everywhere it is listed (owner, 19 Dec). An online agent always answers; one on
 * a Mac or another machine answers only while that machine is on. */
export function agentPlace(agent: AgentPlaceFields): { kind: 'online' | 'machine' | 'mac'; label: string; off: string } | undefined {
  if (agent.online_project || agent.place === 'server') return { kind: 'online', label: 'Online', off: '' }
  const off = agent.mine || agent.online !== false ? '' : undefined
  if (agent.machine_kind === 'linux' || agent.place === 'linux') {
    return { kind: 'machine', label: agent.online === false ? `On ${agent.machine_name || 'another machine'}` : `Online on ${agent.machine_name || 'another machine'}`, off: off ?? 'Machine is off' }
  }
  if (agent.place !== 'mac') return undefined
  return { kind: 'mac', label: agent.mine ? 'On your Mac' : 'On their Mac', off: off ?? 'Mac is off' }
}

const ICONS = { online: Cloud, machine: Server, mac: Laptop }

export function AgentPlaceIcon({ agent, className = 'size-3.5' }: { agent: AgentPlaceFields; className?: string }) {
  const place = agentPlace(agent)
  if (!place) return null
  const Icon = ICONS[place.kind]
  const label = place.off ? `${place.label} · ${place.off}` : place.label
  return <span role="img" data-testid="agent-place" data-place={place.kind} aria-label={label} title={label} className="inline-flex shrink-0 text-muted-foreground">
    <Icon aria-hidden="true" className={className} />
  </span>
}
