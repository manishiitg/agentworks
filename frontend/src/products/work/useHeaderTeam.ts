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
  const direct = ownChat ? teamAgentForTab(teamState, chatKey, isDefault, true) : undefined
  const joinedProject = embedded?.id ?? (onlineProject && !elsewhere && !team?.team.on && (team || teamState.error) ? placeProject : undefined)
  const joined = useChatTeam(joinedProject, chatKey, embedded?.connection || remoteProjectConnection(placeProject))
  const chatTeam = joinedProject ? joined.state : teamState
  const ownTeamRow = joinedProject ? joined.agent : direct
  const showTeam = Boolean(ownChat && chatTeam.target && chatTeam.view?.team.on && (!joinedProject || ownTeamRow))
  return { chatTeam, ownTeamRow, showTeam, standalone: !team?.team.on && !embedded ? direct : undefined }
}
