import { productUrlViewChanged } from './productUrlNavigation'
import { requestServiceChat } from './serviceChatNavigation'
import { isProductSurface } from '../products/productSurfaceConfig'
import type { ActiveSessionInfo } from '../services/api-types'
import { useChatStore, type ChatTab } from '../stores/useChatStore'
import { useProductSurfaceStore } from '../stores/useProductSurfaceStore'
import { activateTab } from './activateTab'
import { openAgentTab } from './openAgentTab'
import { openAppProduct } from './appNavigation'
import { currentProductRoute } from './productRoutes'
import { isScheduledSession } from './workflowSessionKinds'
import { workflowSurfaceForPreset } from './workflowNavigation'
import { isScheduledWorkflowSession, openCanonicalActivitySession } from './workflowSessionRestore'
import { queueWorkSession } from '../products/work/queuedWorkSession'

const normalizedPath = (value?: string | null): string => (value || '')
  .trim()
  .replace(/\\/g, '/')
  .replace(/^\/+|\/+$/g, '')

export function isWorkProductSession(session: Pick<ActiveSessionInfo, 'session_id' | 'workspace_path' | 'crew_project_id'>): boolean {
  if (session.crew_project_id) return true
  if (session.session_id.startsWith('work:project:')) return true
  const workspace = normalizedPath(session.workspace_path)
  return /^Crew\/[^/]+(?:\/|$)/i.test(workspace)
}

export function workProjectIdForTab(tab?: Pick<ChatTab, 'metadata'> | null): string | null {
  const explicit = tab?.metadata?.agentProfileProjectId?.trim()
  if (explicit) return explicit
  const key = tab?.metadata?.agentProfileConversationKey?.trim()
  if (!key) return null
  return key.split(':')[0]?.trim() || null
}

export function workProjectIdForSession(
  session: Pick<ActiveSessionInfo, 'session_id' | 'preset_query_id' | 'crew_project_id'>,
  tab?: Pick<ChatTab, 'metadata'> | null,
): string | null {
  if (session.crew_project_id) return session.crew_project_id
  const fromTab = workProjectIdForTab(tab)
  if (fromTab) return fromTab
  const preset = session.preset_query_id?.trim()
  if (preset) return preset
  for (const prefix of ['work:project:']) {
    if (session.session_id.startsWith(prefix)) return session.session_id.slice(prefix.length).split(':')[0]?.trim() || null
  }
  return null
}

export function openGlobalTab(tabId: string): boolean {
  const tab = useChatStore.getState().chatTabs[tabId]
  if (!tab) return false
  const surfaces = useProductSurfaceStore.getState()
  if (tab.metadata?.agentProfileId === 'work') {
    const projectId = workProjectIdForTab(tab)
    if (projectId && tab.metadata?.agentProfileConversationKey) {
      return openAgentTab(tabId)
    }
    surfaces.setSelectedWorkProjectId(projectId)
    surfaces.setProductSurface('work')
  } else if (tab.metadata?.agentProfileId === 'caplayer') {
    surfaces.setProductSurface('mcp-gateway')
    requestServiceChat('mcp-gateway', tabId)
  } else if (tab.metadata?.agentProfileId && isProductSurface(tab.metadata.agentProfileId)) {
    surfaces.setProductSurface(tab.metadata.agentProfileId)
    if (tab.metadata.agentProfileId === 'knowledgebase') requestServiceChat('knowledgebase', tabId)
  } else {
    surfaces.setProductSurface(workflowSurfaceForPreset(tab.metadata?.presetQueryId))
  }
  const activated = activateTab(tabId)
  if (activated && window.location.pathname === '/projects') productUrlViewChanged()
  return activated
}

export async function openGlobalActivitySession(
  session: ActiveSessionInfo,
  options: { title?: string; source?: string } = {},
): Promise<void> {
  try {
    await openGlobalActivitySessionInner(session, options)
    if (window.location.pathname === '/projects') productUrlViewChanged()
  } catch (error) {
    // Both global entry points (header monitor, Ctrl+K) await this without
    // their own recovery. A failed open must toast, never reject unhandled
    // after half-switching the surface.
    console.error('[GlobalActivity] failed to open session', session.session_id, error)
    useChatStore.getState().addToast(session.crew_project_id && (session.agent_mode || '').toLowerCase().includes('workflow') ? 'Run view unavailable.' : 'Could not open this activity.', 'error')
  }
}

async function openGlobalActivitySessionInner(
  session: ActiveSessionInfo,
  options: { title?: string; source?: string },
): Promise<void> {
  const scheduled = isScheduledSession({ sessionId: session.session_id, triggeredBy: session.triggered_by })
  const workflowLane = (session.agent_mode || '').toLowerCase().includes('workflow')
  if (session.crew_project_id && workflowLane) {
    const { openCrewWorkflowRun } = await import('../products/work/openCrewWorkflowRun')
    await openCrewWorkflowRun(session)
    return
  }
  // Crew trigger/schedule runs are work-product sessions on an isolated
  // conversation with no workflow preset. They open their own read-only run
  // tab — the crew's interactive chat never shows a trigger transcript, so
  // routing the pill there lands the user on their own chat instead.
  if (scheduled && !workflowLane && isWorkProductSession(session)) {
    const { openWorkAutomationRunChat } = await import('../products/work/workAutomationRunRestore')
    await openWorkAutomationRunChat(session, { title: options.title })
    return
  }
  // Trigger runs always open their read-only run tab — even when the run
  // belongs to a crew project. The Work surface shows the crew's interactive
  // chat, never a trigger transcript; routing a schedule pill there lands the
  // user on their own chat instead of the run they clicked.
  if (isScheduledWorkflowSession(session)) {
    useProductSurfaceStore.getState().setProductSurface('agentworks')
    await openCanonicalActivitySession(session, options)
    return
  }
  const chatStore = useChatStore.getState()
  const tab =
    Object.values(chatStore.chatTabs).find(candidate => candidate.sessionId === session.session_id && !candidate.metadata?.isViewOnly) ||
    Object.values(chatStore.chatTabs).find(candidate => candidate.sessionId === session.session_id)
  if (tab?.metadata?.agentProfileId === 'knowledgebase' || /(?:^|\/)Chats\/Knowledgebase(?:\/|$)/i.test(normalizedPath(session.workspace_path))) {
    useProductSurfaceStore.getState().setProductSurface('knowledgebase')
    if (tab) activateTab(tab.tabId)
    return
  }
  if (tab?.metadata?.agentProfileId === 'work' || isWorkProductSession(session)) {
    if (tab?.metadata?.agentProfileId === 'work' && workProjectIdForTab(tab) && tab.metadata?.agentProfileConversationKey) {
      openAgentTab(tab.tabId)
      return
    }
    const surfaces = useProductSurfaceStore.getState()
    const targetProjectId = workProjectIdForSession(session, tab)
    if (tab) {
      surfaces.setSelectedWorkProjectId(targetProjectId)
      surfaces.setProductSurface('work')
      activateTab(tab.tabId)
      return
    }
    if (targetProjectId && session.session_id) {
      queueWorkSession({ projectId: targetProjectId, sessionId: session.session_id })
    }
    surfaces.setPendingWorkView(session.bot_platform ? 'bots' : session.triggered_by ? 'schedules' : null)
    if (targetProjectId) {
      const current = currentProductRoute()
      if (current?.surface === 'work' && current.id === targetProjectId) {
        window.dispatchEvent(new CustomEvent('crew-agents-refresh', { detail: { projectId: targetProjectId } }))
      } else {
        openAppProduct({ surface: 'work', id: targetProjectId })
      }
    } else {
      surfaces.setSelectedWorkProjectId(targetProjectId)
      surfaces.setProductSurface('work')
    }
    return
  }
  useProductSurfaceStore.getState().setProductSurface(workflowSurfaceForPreset(tab?.metadata?.presetQueryId))
  await openCanonicalActivitySession(session, options)
}
