import { requestAgentRemoval } from '../components/chat/AgentRemovalDialog'
import { agentApi } from '../services/api'
import { useChatStore, type ChatTab } from '../stores/useChatStore'
import { useProductSurfaceStore } from '../stores/useProductSurfaceStore'
import { belongsToWorkProject } from '../products/work/workTabs'
import { activateTab } from './activateTab'
import { currentProductRoute, productRoutePath } from './productRoutes'
import { workConversationAgent, workConversationKey } from './workConversationKey'
import { captureChatIdentity, isChatIdentityCurrent } from './chatIdentity'

/** Preserve the permanent chat and the product's existing close rules. */
export function canCloseWorkspaceChatTab(tab: ChatTab, tabs: Record<string, ChatTab>): boolean {
  const meta = tab.metadata
  // A run view may inherit its originating main chat's ownership metadata.
  // Closing that local view never closes or controls the originating chat.
  if (meta?.isViewOnly === true) return meta.mode === 'workflow' || meta.agentProfileId === 'work'
  if (meta?.agentProfileTabCanWrite === false) return false
  if (meta?.mode === 'workflow') {
    if (meta.phaseId === 'workflow-builder') return false
    return (
      Object.values(tabs).filter(
        (item) =>
          item.metadata?.mode === 'workflow' && item.metadata?.presetQueryId === meta.presetQueryId
      ).length > 1
    )
  }
  if (meta?.agentProfileId === 'work') {
    return !!meta.agentProfileConversationKey && !meta.isScheduledRun && !meta.isBotRun
  }
  return false
}

/** Shared by the project tab strip and cross-product sidebar. */
export async function closeWorkspaceChatTab(
  tabId: string,
  canonicalTabId?: string,
  options?: { /** Skip the Remove confirmation dialog when replacing a 0-message placeholder chat with no linked dependencies. */ silentIfEmpty?: boolean },
): Promise<void> {
  const identity = captureChatIdentity()
  const state = useChatStore.getState()
  const tab = state.chatTabs[tabId]
  if (!tab || !canCloseWorkspaceChatTab(tab, state.chatTabs)) return
  const meta = tab.metadata
  const side = meta?.agentProfileId === 'work' && meta.isViewOnly !== true
  const stillCurrent = () =>
    isChatIdentityCurrent(identity) &&
    useChatStore.getState().chatTabs[tabId]?.sessionId === tab.sessionId
  // The server decides whether a physical chat can close and releases idle
  // runtime resources. Never stop a running agent as a side effect of Close.
  if (side && meta?.agentProfileConversationKey && meta.agentProfileId) {
    const isEmptyPlaceholder = () =>
      meta.isRestored !== true &&
      (tab.sessionId ? (useChatStore.getState().tabEvents[tab.sessionId]?.length ?? 0) === 0 : true)
    try {
      let decision: { confirmation: string; choices: Record<string, string> } | null = null
      if (options?.silentIfEmpty && isEmptyPlaceholder()) {
        const preview = await agentApi.previewAgentRemoval(meta.agentProfileId, meta.agentProfileConversationKey, tab.sessionId)
        if (!stillCurrent()) return
        if (preview.dependencies.length === 0 && isEmptyPlaceholder()) {
          decision = { confirmation: preview.confirmation, choices: {} }
        }
      }
      if (!decision) decision = await requestAgentRemoval(tab)
      if (!decision || !stillCurrent()) return
      await agentApi.closeAgentProfileSideChat(meta.agentProfileId, meta.agentProfileConversationKey, decision.confirmation, decision.choices, tab.sessionId)
    } catch (cause) {
      if (stillCurrent()) {
        const data = (cause as { response?: { data?: unknown } })?.response?.data
        const reason = typeof data === 'string' ? data : data && typeof data === 'object' && 'error' in data ? data.error : undefined
        useChatStore.getState().addToast(typeof reason === 'string' && reason.trim() ? reason : 'Unable to close this agent. Try again.', 'error')
      }
      return
    }
  }
  if (!stillCurrent()) return
  await finishRemovedTab(tab, identity, canonicalTabId)
}

/** Local cleanup after the server has accepted a single or archived removal. */
export async function finishRemovedTab(tab: ChatTab, identity: number, canonicalTabId?: string) {
  const state = useChatStore.getState()
  const { tabId, metadata: meta } = tab
  const projectId = meta?.agentProfileProjectId
  if (!isChatIdentityCurrent(identity) || state.chatTabs[tabId]?.metadata?.agentProfileConversationKey !== meta?.agentProfileConversationKey) return
  const fallback =
    (canonicalTabId !== tabId ? canonicalTabId : undefined) ||
    Object.values(state.chatTabs)
      .filter(
        (item) =>
          item.tabId !== tabId &&
          (projectId
            ? belongsToWorkProject(item, projectId) &&
              item.metadata?.agentProfileId === meta?.agentProfileId
            : item.metadata?.mode === 'workflow' &&
              item.metadata?.presetQueryId === meta?.presetQueryId)
      )
      .sort((a, b) => {
        const primary = (item: ChatTab) =>
          item.metadata?.phaseId === 'workflow-builder' ||
          (!!projectId && item.metadata?.agentProfileConversationKey === projectId)
        return Number(primary(b)) - Number(primary(a)) || a.createdAt - b.createdAt
      })[0]?.tabId
  const selected = useChatStore.getState().activeTabId === tabId
  const surface = useProductSurfaceStore.getState().productSurface
  await useChatStore
    .getState()
    .closeTab(tabId, meta?.mode === 'workflow' && meta.isViewOnly !== true)
  if (selected && !fallback && projectId) {
    window.history.replaceState({}, '', productRoutePath({ surface: 'work', id: projectId }))
    window.dispatchEvent(new PopStateEvent('popstate'))
  }
  if (
    selected &&
    fallback &&
    isChatIdentityCurrent(identity) &&
    useProductSurfaceStore.getState().productSurface === surface
  ) {
    const route = currentProductRoute()
    const fallbackKey = useChatStore.getState().chatTabs[fallback]?.metadata?.agentProfileConversationKey
    if (route?.surface === 'work' && route.id === projectId && fallbackKey &&
      workConversationKey(projectId!, route.agent) === meta?.agentProfileConversationKey) {
      // Close is not a new history visit to the soon-to-be-removed chat.
      window.history.replaceState({}, '', productRoutePath({ ...route, agent: workConversationAgent(fallbackKey) || 'main' }))
    }
    activateTab(fallback)
  }
}
