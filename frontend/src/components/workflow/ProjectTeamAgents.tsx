import { useState } from 'react'
import api from '../../services/api'

/** One of the project's agents a Team can use (crew_team_projects_view.go): the viewer's own and others' shared with them. */
export type ProjectTeamAgent = { id: string; name: string; maker: string; mine: boolean; sharing: 'only_me' | 'whole_team' }

const errorText = (cause: unknown, fallback: string) => {
  const data = (cause as { response?: { data?: { error?: { message?: string } | string } } })?.response?.data
  return (typeof data?.error === 'string' ? data.error : data?.error?.message) || fallback
}

const words = { only_me: 'Private', whole_team: 'Whole Team' } as const

/**
 * The project's agents under a Team in its Users (owner, 26 Nov): who made each and who in the Team may ask it. The
 * person who made an agent changes its sharing here (Private or the whole Team; owner, 12 Dec: no picked people), through the Team's agent rule route; the server decides. They can
 * also share all of theirs at once and choose how their new ones start (online-agents route, owner 26 Nov).
 */
export function ProjectTeamAgents({ teamId, projectId, connection, newAgents, agents, busy, run, changed }: {
  teamId: string; projectId?: string
  /** The server the project lives on when it is opened in place from a Mac (else this window's own). */
  connection?: string; newAgents?: 'only_me' | 'whole_team'; agents: ProjectTeamAgent[]; busy: boolean
  run: (work: () => Promise<void>, fallback?: string) => Promise<void>; changed: () => void
}) {
  const [failure, setFailure] = useState('')
  // A refusal shows here, beside the list, not at the bottom of a long page.
  const post = (route: string, body: Record<string, unknown>) => run(async () => {
    setFailure('')
    try { await api.post(`/api/crew-teams/${encodeURIComponent(teamId)}/${route}`, body, { connection }); changed() }
    catch (cause) { setFailure(errorText(cause, 'It was not saved. Try again.')) }
  })
  const save = (agent: ProjectTeamAgent, body: Record<string, unknown>) => post('agent-rule', { agent_key: agent.id, ...body })
  const mine = agents.filter(agent => agent.mine)
  const pick = (agent: ProjectTeamAgent, next: ProjectTeamAgent['sharing']) => void save(agent, { in_team: next === 'whole_team' })
  const yours = projectId && <div className="flex flex-wrap items-center gap-x-3 gap-y-1 pl-9 text-xs">
    {mine.length > 1 && <span className="inline-flex items-center gap-1.5">All yours:
      <button type="button" disabled={busy} onClick={() => void post('online-agents', { project_id: projectId, all_now: 'whole_team' })} className="rounded-md border border-border px-2 py-0.5 hover:bg-muted">Whole Team</button>
      <button type="button" disabled={busy} onClick={() => void post('online-agents', { project_id: projectId, all_now: 'only_me' })} className="rounded-md border border-border px-2 py-0.5 hover:bg-muted">Only me</button>
    </span>}
    <label className="inline-flex items-center gap-1.5">Your new agents start as
      <select aria-label="How your new agents start" value={newAgents || 'whole_team'} disabled={busy} onChange={event => void post('online-agents', { project_id: projectId, new_agents: event.target.value })} className="h-7 rounded-md border border-border bg-background px-1.5 text-xs">
        <option value="only_me">Private</option><option value="whole_team">Whole Team</option>
      </select>
    </label>
  </div>
  const problem = failure && <p role="alert" className="pl-9 text-xs text-destructive">{failure}</p>
  if (!agents.length) return <>{yours}{problem}<p className="pl-9 text-xs text-muted-foreground">No agents shared with this Team yet.</p></>
  return <>{yours}{problem}<ul aria-label="Agents this Team can use" className="space-y-1.5 pl-9">
    {agents.map(agent => <li key={agent.id} className="space-y-1">
      <div className="flex min-w-0 items-center gap-2 text-xs">
        <span className="min-w-0 flex-1 truncate"><span className="font-medium">{agent.name}</span> <span className="text-muted-foreground">· {agent.mine ? 'yours' : agent.maker}</span></span>
        {agent.mine
          ? <select aria-label={`Who can ask ${agent.name}`} value={agent.sharing} disabled={busy} onChange={event => pick(agent, event.target.value as ProjectTeamAgent['sharing'])} className="h-7 rounded-md border border-border bg-background px-1.5 text-xs">
            {Object.entries(words).map(([value, text]) => <option key={value} value={value}>{text}</option>)}
          </select>
          : <span className="shrink-0 text-muted-foreground">{words[agent.sharing]}</span>}
      </div>
    </li>)}
    <li className="text-[11px] text-muted-foreground">Private agents show only to the person who made them.</li>
  </ul></>
}
