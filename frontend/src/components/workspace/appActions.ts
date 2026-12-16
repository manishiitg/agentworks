import { sidebarCode, sidebarEvent } from './sidebarEvent'
import { useChatStore } from '../../stores/useChatStore'
import { openAgentTab } from '../../utils/openAgentTab'
import { openProjectInPlace } from '../../utils/openProjectInPlace'
import { getRawActiveWorkspaceId } from '../../utils/desktopConnection'
import { useProjectDashboardPage, type ProjectDashboardPage } from '../../products/work/projectDashboardOpen'
import { useAppMoveRequest } from '../../products/work/appOnlineMove'

/** Online 24/7 for an app (#8041, owner 16 Dec): its agent, or the project's main agent, moves itself online with
 *  Continue online and takes the app with it. The agent's chat shows the destination picker once it is open. */
export function startAppMoveOnline(page: ProjectDashboardPage, agent?: { id: string }) {
  if (!page.appId) return
  const chatKey = agent ? `${page.projectId}:chat:${agent.id}` : page.projectId
  sidebarEvent(`app_move_online=start agent=${agent ? 'linked' : 'main'}`, page.projectId, page.connection, sidebarCode(page.appId))
  useAppMoveRequest.getState().ask({ project: page.projectId, chatKey, app: { id: page.appId, title: page.title } })
  useProjectDashboardPage.getState().close()
  if (agent) openAppAgent(page.projectId, agent.id, page.connection)
  else openProjectInPlace(page.connection || getRawActiveWorkspaceId(), { surface: 'work', id: page.projectId }, 'app_move_online')
}

export function openAppAgent(projectId: string, agentId: string, connection?: string) {
  const conversationKey = `${projectId}:chat:${agentId}`
  const tab = Object.values(useChatStore.getState().chatTabs).find(item => item.metadata?.agentProfileConversationKey === conversationKey)
  sidebarEvent(`app_agent=open via=${tab ? 'tab' : 'route'}`, projectId, connection, sidebarCode(agentId))
  if (tab) {
    openAgentTab(tab.tabId)
    return
  }
  useProjectDashboardPage.getState().close()
  openProjectInPlace(connection || getRawActiveWorkspaceId(), { surface: 'work', id: projectId, agent: agentId }, 'left_menu_app_agent')
}

