import type { TeamTabAgent } from './teamApi'

/** "Share your agents with them": the invite window's list (also shown once after joining into an existing project). */
export function InviteShareList({ agents, ticked, toggle, disabled }: { agents: TeamTabAgent[]; ticked: (agent: TeamTabAgent) => boolean; toggle: (agent: TeamTabAgent) => void; disabled?: boolean }) {
  if (!agents.length) return null
  return <div className="mt-3.5" aria-label="Share your agents with them" role="group">
    <p className="text-[13px] font-semibold">Share your agents with them</p>
    <p className="mb-1.5 text-xs text-muted-foreground">Teammates can ask these agents. Your chats stay yours.</p>
    <ul className="space-y-0.5">{agents.map(agent => <li key={agent.key}>
      <label className="flex cursor-pointer items-start gap-2 rounded-md px-1.5 py-1 text-[13px] hover:bg-muted">
        <input type="checkbox" className="mt-0.5" checked={ticked(agent)} disabled={disabled} onChange={() => toggle(agent)} />
        <span className="min-w-0"><span className="block truncate">{agent.name}</span>
          <span className="block text-xs text-muted-foreground">{agent.purpose?.trim() || 'No purpose yet · readable; add a purpose to let teammates ask it'}</span></span>
      </label>
    </li>)}</ul>
  </div>
}
