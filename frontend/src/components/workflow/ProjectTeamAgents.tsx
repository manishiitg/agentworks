/** One of the project's agents a Team can use (crew_team_projects_view.go): the viewer's own and others' shared with them. */
export type ProjectTeamAgent = { id: string; name: string; maker: string; mine: boolean; sharing: 'only_me' | 'whole_team' }

const words = { only_me: 'Private', whole_team: 'Team' } as const

/**
 * The project's agents under a Team in its Users (owner, 26 Nov): who made each and whether the Team can use it. An
 * online project with a Team is a Team project: every agent in it is Team, with no switch (owner, 14 Dec, #7878). An
 * older agent kept Private waits to move to its maker's own online space.
 */
export function ProjectTeamAgents({ agents }: { agents: ProjectTeamAgent[] }) {
  if (!agents.length) return <p className="pl-9 text-xs text-muted-foreground">No agents in this project yet.</p>
  return <ul aria-label="Agents this Team can use" className="space-y-1.5 pl-9">
    {agents.map(agent => <li key={agent.id} className="flex min-w-0 items-center gap-2 text-xs">
      <span className="min-w-0 flex-1 truncate"><span className="font-medium">{agent.name}</span> <span className="text-muted-foreground">· {agent.mine ? 'yours' : agent.maker}</span></span>
      <span className="shrink-0 text-muted-foreground">{words[agent.sharing]}</span>
    </li>)}
    <li className="text-[11px] text-muted-foreground">Every agent in this online project is Team.</li>
  </ul>
}
