import { useCallback } from 'react'
import { sendToOpenChat } from '../../utils/agentPurposeDraft'
import { useChatStore } from '../../stores/useChatStore'
import { CatchUpSheet } from './CatchUpSheet'
import { teamCanReadChat } from './catchUpDraft'
import { TeamHubSearchBar } from './TeamHubSearchBar'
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
  const askInProjectChat = useCallback((prompt: string) => {
    if (!sendToOpenChat(projectId, prompt)) {
      useChatStore.getState().addToast('Open one of your own agent chats in this project, then try again.', 'info')
    }
  }, [projectId])

  const teamName = view.team.name || view.shared_in || 'This Team'

  return (
    <section aria-label="Catch up" className="team-hub-today space-y-4">
      <CatchUpSheet onTeamSent={onTeamSent} inline key={projectId}
          projectId={projectId}
          questionField={(value, change) => <TeamHubSearchBar target={target} onAskInChat={askInProjectChat} searchInput={value} setSearchInput={change} />}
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
