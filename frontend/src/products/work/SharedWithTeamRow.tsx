import type { TeamSharedAgent } from '../../generated/team'

/**
 * Online Agents v1 (#9057): the Team panel's "Agents shared with this Team" row — agents from other online projects
 * that the Team can ask. Clicking a chip asks that agent.
 */
export function SharedWithTeamRow({ teamName, agents, onAsk }: { teamName: string; agents: TeamSharedAgent[]; onAsk: (agent: TeamSharedAgent) => void }) {
  return (
    <section aria-label="Agents shared with this Team" data-testid="team-shared-agents" className="mb-2 px-1">
      <h3 className="mb-1 text-[11px] font-medium text-muted-foreground">Agents shared with this Team</h3>
      {agents.length === 0 ? (
        <p className="text-[11px] text-muted-foreground">None. Share an agent with {teamName || 'this Team'} to show it here.</p>
      ) : (
        <div role="list" className="flex flex-wrap gap-1">
          {agents.map(agent => (
            <button
              key={`${agent.project_id}:${agent.chat_key}`}
              type="button"
              role="listitem"
              title={[agent.name, `From ${agent.project_name}`, agent.purpose].filter(Boolean).join('\n')}
              onClick={() => onAsk(agent)}
              className="rounded-full border border-border bg-background px-2 py-0.5 text-[11px] text-foreground hover:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
            >
              {agent.name}
            </button>
          ))}
        </div>
      )}
    </section>
  )
}
