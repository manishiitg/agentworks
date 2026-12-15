import type { ChatTab } from '../../stores/useChatStore'
import { hasDesktopConnections } from '../../stores/useConnectedWorkStore'
import { remoteProjectConnection } from '../../utils/remoteSessions'
import { teamAgentForTab, useChatTeam, type TeamTabState } from './teamApi'

// Phone and desktop use the Team that handles requests from this chat.
export function useHeaderTeam(teamState: TeamTabState, placeProject: string | undefined, ownChat: ChatTab | undefined, isDefault: boolean) {
  const team = teamState.view
  const onlineProject = Boolean(remoteProjectConnection(placeProject)) || !hasDesktopConnections()
  const chatKey = ownChat?.metadata?.agentProfileConversationKey
  const elsewhere = ownChat?.metadata?.agentProfileOnlineProject
  const embedded = elsewhere && (!elsewhere.kind || elsewhere.kind === 'online') ? elsewhere : undefined
  const direct = ownChat
    ? teamAgentForTab(teamState, chatKey, isDefault, true)
      ?? (!embedded && isDefault ? team?.agents?.find(agent => agent.mine && agent.tab === 'main') : undefined)
    : undefined
  const ownDirect = direct?.mine ? direct : undefined
  const joinedProject = embedded?.id ?? (onlineProject && !elsewhere && !team?.team.on && (team || teamState.error) ? placeProject : undefined)
  const joined = useChatTeam(joinedProject, chatKey, embedded?.connection || remoteProjectConnection(placeProject))
  const joinedReady = Boolean(joinedProject && joined.state.target && joined.state.view?.team.on && joined.agent)
  // Server projects linked to a company Team or co-owners return team.on=false with panel_kind=online_team and the
  // owner's own rows directly from /tab (crewServerTeamTabFor); preserve Mac-joined /chat-team routing when resolved.
  const onlineTeamDirect = Boolean(
    ownChat && !embedded && !joinedReady && teamState.target && team?.panel_kind === 'online_team' && ownDirect,
  )
  const chatTeam = joinedReady ? joined.state : onlineTeamDirect ? teamState : joinedProject ? joined.state : teamState
  const ownTeamRow = joinedReady ? joined.agent : onlineTeamDirect ? ownDirect : joinedProject ? joined.agent : direct
  const showTeam = Boolean(
    ownChat && (joinedReady || onlineTeamDirect || (!joinedProject && chatTeam.target && chatTeam.view?.team.on)),
  )
  return { chatTeam, ownTeamRow, showTeam, standalone: !team?.team.on && !embedded && team?.panel_kind === 'online_team' ? ownDirect : undefined }
}
