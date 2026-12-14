import { CatchUpSheet } from './CatchUpSheet'
import { teamCanReadChat } from './catchUpDraft'
import { TeamRequests } from './TeamRequests'
import { formatRelativeIso } from '../../utils/relativeTime'
import './TeamHubToday.css'
import {
  type TeamTabState,
  type TeamTabView,
  type TeamTarget,
} from './teamApi'

/** Team Catch up (owner, 14 Dec 17:28: "we need to simplify"): one view. The Catch me up button on top, then what
 * needs you (only if anything does), then what teammates' agents did lately, all from the Team read. */
export function TeamHubToday({
  target,
  projectId,
  teamState,
  view,
  initialPeople,
  onTeamSent,
}: {
  target: TeamTarget
  projectId: string
  teamState: TeamTabState
  view: TeamTabView
  onTeamSent?: () => void
  initialPeople?: string[]
}) {
  const teamName = view.team.name || 'This Team'
  const me = view.people.find(person => person.you)?.user_id
  const recent = (view.reachable || [])
    .filter(row => row.person_id !== me && row.last_message_at && (row.last_message || row.title))
    .sort((a, b) => (b.last_message_at || '').localeCompare(a.last_message_at || ''))
    .slice(0, 8)
  return (
    <section aria-label="Catch up" className="team-hub-today space-y-4">
      <CatchUpSheet onTeamSent={onTeamSent} inline key={target.project + ':' + (initialPeople?.join(',') || '')}
          projectId={projectId}
          currentTeam={{ id: target.project, name: teamName }}
          here={teamName}
          initialPeople={initialPeople}
          initialKind={initialPeople?.length ? "others" : "me"}
          teams={[{ name: teamName, people: view.people.filter(p => p.note !== 'invited') }]}
          isShared={tab => teamCanReadChat(teamState, tab)}
          sharedWith={view.team.name}
        />
      <TeamRequests view={view} target={target} title="Needs you" />
      <div className="space-y-1">
        <h4 className="text-xs font-medium text-muted-foreground">Recent Team activity</h4>
        {recent.length ? <ol className="divide-y divide-border">
          {recent.map(row => <li key={row.address || row.agent_id} className="py-1.5 text-xs">
            <p className="flex min-w-0 items-baseline gap-1"><span className="min-w-0 truncate font-medium">{row.person ? row.person + ' · ' : ''}{row.name}</span>
              <span className="ml-auto shrink-0 text-[11px] text-muted-foreground">{formatRelativeIso(row.last_message_at || '')}</span></p>
            <p className="line-clamp-2 text-muted-foreground [overflow-wrap:anywhere]">{row.title || row.last_message}</p>
          </li>)}
        </ol> : <p className="text-xs text-muted-foreground">Nothing from teammates yet.</p>}
      </div>
    </section>
  )
}
