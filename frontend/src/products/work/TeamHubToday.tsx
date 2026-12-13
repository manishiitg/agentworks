import { useTeamCrews } from '../../components/workspace/TeamMonitor'
import { CatchUpSheet } from './CatchUpSheet'
import { teamCanReadChat } from './catchUpDraft'
import './TeamHubToday.css'
import {
  type TeamTabState,
  type TeamTabView,
  type TeamTarget,
} from './teamApi'

/** Team Catch up stays in the tab. The overview can still open the same form as a dialog. */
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
  const teamName = view.team.name || view.shared_in || 'This Team'

  const current = { id: target.project, name: teamName }
  return (
    <section aria-label="Catch up" className="team-hub-today space-y-4">
      <CatchUpSheet onTeamSent={onTeamSent} inline key={target.project}
          projectId={projectId}
          currentTeam={current}
          teamPicker={(selected, change) => <ActivityTeams current={current} selected={selected} change={change} />}
          here={teamName}
          initialPeople={initialPeople}
          initialKind={initialPeople?.length ? "others" : "me"}
          teams={[{ name: teamName, people: view.people.filter(p => p.note !== 'invited') }]}
          isShared={tab => teamCanReadChat(teamState, tab)}
          sharedWith={view.team.name}
        />
    </section>
  )
}

type Choice = { id: string; name: string }

// Only subscribe to the Teams overview while Team activity is visible.
function ActivityTeams({ current, selected, change }: { current: Choice; selected: Choice[]; change: (rows: Choice[]) => void }) {
  const { sources, loading, notice } = useTeamCrews()
  const choices = new Map([[current.id, current]])
  for (const source of sources) for (const crew of source.crews) {
    if (!crew.team_live || !crew.id || choices.has(crew.id)) continue
    choices.set(crew.id, { id: crew.id, name: crew.name })
  }
  const rows = [...choices.values()]
  return <div className="mt-1">
      {rows.map(row => {
        const checked = selected.some(item => item.id === row.id)
        return <label className="flex items-center gap-2 py-1.5" key={row.id}>
          <input type="checkbox" checked={checked} onChange={() => change(checked ? selected.filter(item => item.id !== row.id) : [...selected, row])} />
          <span className="break-words">{row.name}{row.id === current.id ? ' (this Team)' : ''}</span>
        </label>
      })}
      {loading ? 'Loading Teams…' : notice || null}
  </div>
}
