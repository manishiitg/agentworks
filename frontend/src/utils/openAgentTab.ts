import { closeTerminalConversation } from '../products/work/terminalConversationSelection'
import { closeSidebarToolTab } from '../products/work/sidebarToolTabs'
import { useProjectDashboardPage } from '../products/work/projectDashboardOpen'
import { useProjectWorkflowPage } from '../products/work/projectWorkflowOpen'
import { queueWorkSession } from '../products/work/queuedWorkSession'
import { markViewSwitchStart } from './chatDeliveryTelemetry'
import { useChatStore } from '../stores/useChatStore'
import { activateTab } from './activateTab'
import { openAppProduct } from './appNavigation'
import { currentProductRoute, productRoutePath } from './productRoutes'

const notifyAgentChatOpened = () => {
  if (typeof window !== 'undefined') window.dispatchEvent(new Event('agentworks:open-agent-chat'))
}

/** Open the selected agent through its admitted Crew route. */
export function openAgentTab(tabId: string) {
  closeTerminalConversation()
  closeSidebarToolTab()
  // Clicking an agent, even the one already selected, leaves a full-width dashboard or workflow for its chat.
  useProjectDashboardPage.getState().close()
  useProjectWorkflowPage.getState().close()
  const state = useChatStore.getState()
  const tab = state.chatTabs[tabId]
  if (tab && state.activeTabId !== tabId) markViewSwitchStart(tab.metadata?.agentProfileConversationKey)
  const key = tab?.metadata?.agentProfileConversationKey?.trim()
  const projectId = tab?.metadata?.agentProfileProjectId?.trim() || key?.split(':')[0]?.trim() || undefined
  if (!tab || tab.metadata?.agentProfileId !== 'work' || !projectId || !key) {
    const activated = activateTab(tabId)
    if (activated) notifyAgentChatOpened()
    return activated
  }
  // Another person's agent (owner, 10 Nov: clicking it opened nothing). Its key has the same shape as yours (their
  // Main is keyed like your Main), so an ?agent= route would make the Crew screen switch back to your own tab. Open it
  // with the project route and no agent. Your own online agent is the same: its key names its server project, so it
  // has no ?agent= here, and leaving the previous agent's route would switch straight back to that agent (#4520).
  const here = currentProductRoute()
  const agent =
    key === projectId
      ? 'main'
      : key.startsWith(`${projectId}:chat:`)
        ? key.slice(`${projectId}:chat:`.length)
        : key.startsWith(`${projectId}:schedule:`)
          ? key.slice(projectId.length + 1)
          : undefined
  if ((tab.metadata?.agentProfileTabCanWrite === false || !agent) && here?.surface === 'work' && here.id === projectId) {
    const path = productRoutePath({ ...here, agent: undefined, mobileTab: undefined })
    if (path !== window.location.pathname + window.location.search) window.history.pushState({}, '', path)
    const activated = activateTab(tabId)
    if (activated) notifyAgentChatOpened()
    return activated
  }
  if (!agent || tab.metadata?.agentProfileTabCanWrite === false) {
    if (here?.surface !== 'work' || here.id !== projectId) {
      if (tab.sessionId) queueWorkSession({ projectId, sessionId: tab.sessionId })
      openAppProduct({ surface: 'work', id: projectId })
      notifyAgentChatOpened()
      return true
    }
    const activated = activateTab(tabId)
    if (activated) notifyAgentChatOpened()
    return activated
  }
  const current = currentProductRoute()
  if (current?.surface === 'work' && current.id === projectId) {
    const path = productRoutePath({ ...current, agent, mobileTab: undefined })
    if (path !== window.location.pathname + window.location.search) window.history.pushState({}, '', path)
    const activated = activateTab(tabId)
    if (activated) notifyAgentChatOpened()
    return activated
  }
  // Do not activate another project's chat while the surface still belongs
  // to the previous project. The admitted route selects both together.
  openAppProduct({ surface: 'work', id: projectId, agent })
  notifyAgentChatOpened()
  return true
}
