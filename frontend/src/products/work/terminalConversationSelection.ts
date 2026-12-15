import { create } from 'zustand'
import { captureChatIdentity, isChatIdentityCurrent } from '../../utils/chatIdentity'
import { getRawActiveWorkspaceId } from '../../utils/desktopConnection'
import { openAppProduct } from '../../utils/appNavigation'
import { useProjectDashboardPage } from './projectDashboardOpen'
import { useProjectWorkflowPage } from './projectWorkflowOpen'
import type { TeamTarget } from './teamApi'

export type TerminalConversationSelection = {
  projectId: string; target: TeamTarget; agent: { id: string; name: string; provider?: string; provider_name?: string; address?: string }; owner: boolean
  // app: a teammate's app agent whose chat is hidden; it opens here too, so every teammate agent opens in the main chat.
  kind: 'terminal' | 'app' | 'project'
  identity: number; workspace: string
}
// Navigation only, never a writable app chat or a persisted copy of native text.
export const useTerminalConversationSelection = create<{ selection?: TerminalConversationSelection }>(() => ({}))
export function closeTerminalConversation() {
  if (useTerminalConversationSelection.getState().selection !== undefined) {
    useTerminalConversationSelection.setState({ selection: undefined })
  }
}
/** The one answer to "is a native or hidden chat shown in this project's chat area?" (#6242): the chat area renders it,
 * its left-menu row looks selected, and no app agent row does while it is shown. */
export function shownTerminalConversation(selection: TerminalConversationSelection | undefined, projectId: string | undefined, connection = getRawActiveWorkspaceId()) {
  return selection && projectId && selection.projectId === projectId && isChatIdentityCurrent(selection.identity) && selection.workspace === connection ? selection : undefined
}
// Recheck after asynchronous lookups too: the personal tab can stay active behind this conversation.
export function currentConversationOverlay(projectId: string) {
  return shownTerminalConversation(useTerminalConversationSelection.getState().selection, projectId)
}
export function useShownTerminalConversation(projectId: string | undefined, connection?: string) {
  return shownTerminalConversation(useTerminalConversationSelection(state => state.selection), projectId, connection)
}
export function openTerminalConversation(projectId: string, target: TeamTarget, agent: { id: string; name: string; provider?: string; provider_name?: string; address?: string }, owner = false, kind: 'terminal' | 'app' | 'project' = 'terminal') {
  openAppProduct({ surface: 'work', id: projectId })
  // Opens in the chat area like an app agent: a full-width dashboard or pinned tool tab gives way to it, as openAgentTab does.
  useProjectDashboardPage.getState().close()
  useProjectWorkflowPage.getState().close()
  if (typeof window !== 'undefined') window.dispatchEvent(new Event('agentworks:close-sidebar-tool-tab'))
  useTerminalConversationSelection.setState({ selection: { projectId, target, agent, owner, kind, identity: captureChatIdentity(), workspace: getRawActiveWorkspaceId() } })
  window.dispatchEvent(new Event('close-app-sidebar'))
  console.info('[TEAM_AGENT_CLICK]', { project: projectId, agent: agent.id, outcome: kind === 'project' ? 'project_chat_opened' : kind === 'app' ? 'hidden_chat_opened' : 'terminal_chat_opened' })
}
