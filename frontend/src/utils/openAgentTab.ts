import { closeTerminalConversation } from '../products/work/terminalConversationSelection'
import { closeSidebarToolTab } from '../products/work/sidebarToolTabs'
import { useProjectDashboardPage } from '../products/work/projectDashboardOpen'
import { useProjectWorkflowPage } from '../products/work/projectWorkflowOpen'
import { queueWorkSession } from '../products/work/queuedWorkSession'
import { markViewSwitchStart } from './chatDeliveryTelemetry'
import { recordTabSwitchProfile } from './frontendPerf'
import { useChatStore } from '../stores/useChatStore'
import { activateTab } from './activateTab'
import { openAppProduct } from './appNavigation'
import { currentProductRoute, productRoutePath } from './productRoutes'

const perfNow = () => (typeof performance !== 'undefined' ? performance.now() : Date.now())

const notifyAgentChatOpened = () => {
  if (typeof window !== 'undefined') window.dispatchEvent(new Event('agentworks:open-agent-chat'))
}

function finishTabSwitchProfile(
  startedAt: number,
  overlayMs: number,
  pushStateMs: number,
  activateMs: number,
  notifyMs: number,
  targetEvents: number,
) {
  const handlerMs = Math.max(0, perfNow() - startedAt)
  let postFlushMs: number | undefined
  const scheduleMicrotask = typeof queueMicrotask === 'function'
    ? queueMicrotask
    : (cb: () => void) => { void Promise.resolve().then(cb) }
  scheduleMicrotask(() => {
    postFlushMs = Math.max(0, perfNow() - startedAt)
  })
  console.info(
    `[TAB_SWITCH_PERF] event=click_profile overlay_ms=${overlayMs.toFixed(1)} push_state_ms=${pushStateMs.toFixed(1)} activate_ms=${activateMs.toFixed(1)} notify_ms=${notifyMs.toFixed(1)} handler_ms=${handlerMs.toFixed(1)} target_events=${targetEvents}`,
  )
  if (typeof window !== 'undefined' && typeof window.requestAnimationFrame === 'function') {
    window.requestAnimationFrame(() => {
      const clickToRafMs = Math.max(0, perfNow() - startedAt)
      console.info(
        `[TAB_SWITCH_PERF] event=click_paint post_flush_ms=${(postFlushMs ?? handlerMs).toFixed(1)} click_to_raf_ms=${clickToRafMs.toFixed(1)} target_events=${targetEvents}`,
      )
      recordTabSwitchProfile({
        overlayMs,
        pushStateMs,
        activateMs,
        notifyMs,
        handlerMs,
        postFlushMs,
        clickToRafMs,
        targetEvents,
      })
    })
  } else {
    recordTabSwitchProfile({
      overlayMs,
      pushStateMs,
      activateMs,
      notifyMs,
      handlerMs,
      postFlushMs: handlerMs,
      clickToRafMs: handlerMs,
      targetEvents,
    })
  }
}

/** Open the selected agent through its admitted Crew route. */
export function openAgentTab(tabId: string) {
  const startedAt = perfNow()
  closeTerminalConversation()
  closeSidebarToolTab()
  // Clicking an agent, even the one already selected, leaves a full-width dashboard or workflow for its chat.
  useProjectDashboardPage.getState().close()
  useProjectWorkflowPage.getState().close()
  const overlayMs = Math.max(0, perfNow() - startedAt)
  const state = useChatStore.getState()
  const tab = state.chatTabs[tabId]
  const switched = Boolean(tab && state.activeTabId !== tabId)
  const targetEvents = tab?.sessionId ? (state.tabEvents?.[tab.sessionId]?.length ?? 0) : 0
  if (switched) markViewSwitchStart(tab?.metadata?.agentProfileConversationKey)
  const key = tab?.metadata?.agentProfileConversationKey?.trim()
  const projectId = tab?.metadata?.agentProfileProjectId?.trim() || key?.split(':')[0]?.trim() || undefined
  const activateAndNotify = (pushStateMs: number) => {
    const tAct = perfNow()
    const activated = activateTab(tabId)
    const activateMs = Math.max(0, perfNow() - tAct)
    const tNotify = perfNow()
    if (activated) notifyAgentChatOpened()
    const notifyMs = Math.max(0, perfNow() - tNotify)
    if (switched && activated) {
      finishTabSwitchProfile(startedAt, overlayMs, pushStateMs, activateMs, notifyMs, targetEvents)
    }
    return activated
  }
  if (!tab || tab.metadata?.agentProfileId !== 'work' || !projectId || !key) {
    return activateAndNotify(0)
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
    const tPush = perfNow()
    const path = productRoutePath({ ...here, agent: undefined, mobileTab: undefined })
    if (path !== window.location.pathname + window.location.search) window.history.pushState({}, '', path)
    const pushStateMs = Math.max(0, perfNow() - tPush)
    return activateAndNotify(pushStateMs)
  }
  if (!agent || tab.metadata?.agentProfileTabCanWrite === false) {
    if (here?.surface !== 'work' || here.id !== projectId) {
      if (tab.sessionId) queueWorkSession({ projectId, sessionId: tab.sessionId })
      openAppProduct({ surface: 'work', id: projectId })
      notifyAgentChatOpened()
      return true
    }
    return activateAndNotify(0)
  }
  const current = currentProductRoute()
  if (current?.surface === 'work' && current.id === projectId) {
    const tPush = perfNow()
    const path = productRoutePath({ ...current, agent, mobileTab: undefined })
    if (path !== window.location.pathname + window.location.search) window.history.pushState({}, '', path)
    const pushStateMs = Math.max(0, perfNow() - tPush)
    return activateAndNotify(pushStateMs)
  }
  // Do not activate another project's chat while the surface still belongs
  // to the previous project. The admitted route selects both together.
  openAppProduct({ surface: 'work', id: projectId, agent })
  notifyAgentChatOpened()
  return true
}
