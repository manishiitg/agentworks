import type { AgentProfileSideChat } from '../services/api-types'
import { remoteProjectConnection } from './remoteSessions'
import { useChatStore } from '../stores/useChatStore'
import { activateTab } from './activateTab'
import api, { agentApi } from '../services/api'
import { buildWorkflowPresetsFromManifests, useGlobalPresetStore } from '../stores/useGlobalPresetStore'
import { useWorkflowManifestStore } from '../stores/useWorkflowManifestStore'
import { useProductSurfaceStore } from '../stores/useProductSurfaceStore'
import { useCommandDialogStore } from '../stores/useCommandDialogStore'
import { useModeStore } from '../stores/useModeStore'
import { useWorkflowStore } from '../stores/useWorkflowStore'
import { enabledProductSurfaces } from '../products/productSurfaceConfig'
import { openOrganizationBrainPanel, openOrganizationVaultPanel } from '../products/work/company/companyPageStore'
import { openProductWorkspace } from './productWorkspaceNavigation'
import { selectWorkflowPreset } from './workflowNavigation'
import type { ProductRoute } from './productRoutes'

export class ProductUnavailable extends Error {}

// Projects whose shown chat the server did not confirm: the next open takes the full check.
const unconfirmedWorkProjects = new Set<string>()

function recheckWorkProject(projectId: string, path: string) {
  console.info(`[ROUTE] event=chat_reuse_unconfirmed project=${projectId}`)
  unconfirmedWorkProjects.add(projectId)
  if (window.location.pathname + window.location.search !== path) return
  window.history.replaceState({}, '', path)
  window.dispatchEvent(new PopStateEvent('popstate'))
}

/** Resolve only through the caller's existing mediated inventories. No writes. */
export async function resolveProductRoute(route: ProductRoute, signal: AbortSignal): Promise<() => void> {
  let activateResource = () => {}
  if (route.id && (route.surface === 'agentworks')) {
    const response = await agentApi.listWorkflowManifests()
    const item = response.workflows.find(item => item.manifest.id === route.id)
    if (!item) throw new ProductUnavailable()
    const { normalizeWorkspaceViewId } = await import('../components/workflow/workspaceViews')
    const view = route.view ? normalizeWorkspaceViewId(route.view) : null
    if (route.view && !view) throw new ProductUnavailable()
    if (signal.aborted) return () => {}
    activateResource = () => {
      useWorkflowManifestStore.setState({ workflows: response.workflows })
      useGlobalPresetStore.setState({ workflowPresets: buildWorkflowPresetsFromManifests(response.workflows), workflowPresetsLoaded: true })
      selectWorkflowPreset(route.id!)
      useModeStore.getState().completeInitialSetup()
      if (view) useWorkflowStore.getState().openWorkspaceView(view)
    }
  } else if (route.id && (route.surface === 'work')) {
    const { cachedWorkSession, rememberWorkAgentList, normalizeWorkWorkspaceView, SHARED_CREW_WORKSPACE_PANELS } = await import('../products/work/WorkSurface')
    // Captured here: `route` is reassigned below, which would drop the narrowing of surface and id.
    const workSurface = route.surface
    const projectId = route.id
    const project = cachedWorkSession(route.id)
    // A project link without an agent (the left menu's default agent, a project row) opens the default agent, so it
    // reuses that chat too; it used to reload every project on each switch.
    const main = !route.agent || route.agent === 'main'
    const key = main ? route.id : `${route.id}:chat:${route.agent}`
    const cached = project && (!project.shared || project.shared.canBuild) && !unconfirmedWorkProjects.has(route.id) ? Object.values(useChatStore.getState().chatTabs).find(tab =>
      tab.metadata?.agentProfileId === 'work' && tab.metadata.agentProfileProjectId === route.id &&
      (tab.metadata.agentProfileConversationKey === key || main && tab.metadata.agentProfileIsDefaultAgent) &&
      !tab.metadata.isViewOnly && !tab.metadata.isScheduledRun && !tab.metadata.isBotRun && tab.metadata.agentProfileTabCanWrite !== false && tab.sessionId) : undefined
    let reused = false
    if (cached) {
      // An own chat already open in this window shows at once; the server's admission check runs right after and,
      // if it does not confirm the chat, the route opens again through the full check (owner, 30 Nov: switching
      // projects waited 2-6 s on "Opening project…"). The server still decides: every read of the chat is checked.
      const view = route.view ? normalizeWorkWorkspaceView(route.view) : null
      if (route.view && !view) route = { ...route, view: undefined }
      const path = window.location.pathname + window.location.search
      void Promise.all([
        api.get<{ can_open_models: boolean }>('/api/agent-profiles/work/chat-models', { params: { project_id: projectId, access_only: 1 }, skipSessionContext: true }),
        api.get<AgentProfileSideChat[]>('/api/agent-profiles/work/side-chats', { params: { project_id: projectId, with_default: 1 }, skipSessionContext: true }),
      ]).then(([models, chats]) => {
        const confirmed = models.data.can_open_models && Array.isArray(chats.data) && chats.data.some(chat => chat.can_write && chat.session_id === cached.sessionId && chat.conversation_key === cached.metadata?.agentProfileConversationKey)
        if (confirmed) { rememberWorkAgentList(projectId, chats.data); return }
        recheckWorkProject(projectId, path)
      }, () => recheckWorkProject(projectId, path))
      activateResource = () => {
        useProductSurfaceStore.getState().setSelectedWorkProjectId(projectId)
        activateTab(cached.tabId)
      }
      reused = true
    }
    if (!reused) {
      const [{ loadProductProjects }, { projectProductConfig }, { loadSharedWorkSessions, loadRemoteWorkSession }] = await Promise.all([
        import('../platform/chat/productProjects'), import('../products/work/projectProduct'), import('../products/work/workSessions'),
      ])
      const product = projectProductConfig(workSurface)
      // A project on another of this Mac's connections opens in place, read from its own server (#3383).
      const remote = remoteProjectConnection(projectId) ? await loadRemoteWorkSession(product, projectId) : undefined
      const [owned, shared] = remote ? [[remote], []] : await Promise.all([
        loadProductProjects(product.projectsRoot, product.profileId, { includeOwnSharedProjects: product.listsSharedProjects }),
        loadSharedWorkSessions(product),
      ])
      const item = [...owned, ...shared].find(item => item.id === projectId)
      if (!item) {
        // The server gives a plain, non-identifying reason. Missing inventory is
        // not a browser-side decision about membership or why it was removed.
        try {
          await api.get(`/api/crew-teams/${encodeURIComponent(projectId)}`, { signal, skipSessionContext: true })
        } catch (error) {
          const detail = (error as { response?: { data?: { error?: { code?: string; message?: string } } } })?.response?.data?.error
          if (detail?.code === 'team_forbidden' && detail.message) throw new ProductUnavailable(detail.message)
          throw error
        }
        throw new ProductUnavailable()
      }
      unconfirmedWorkProjects.delete(projectId)
      // An unknown or not-allowed view name falls back to the product default
      // instead of making the whole project link "not available".
      const view = route.view ? normalizeWorkWorkspaceView(route.view) : null
      if (route.view && (!view || (item.shared && !SHARED_CREW_WORKSPACE_PANELS.has(view)))) route = { ...route, view: undefined }
      activateResource = () => {
        const state = useProductSurfaceStore.getState()
        state.setSelectedWorkProjectId(route.id!)
      }
    }
  } else if (route.folder) {
    const { knowledgebaseApi } = await import('../services/knowledgebaseApi')
    const access = await knowledgebaseApi.access(route.folder, signal)
    if (!access.effective_role) throw new ProductUnavailable()
  }
  return () => {
    if (signal.aborted) return
    // Opening the product the person just asked to create in (New project on the Projects page) keeps that request:
    // the product shows its create form instead of finding nothing open and returning to Projects.
    const { productCreateSurface, productCreateIntent, requestProductCreate } = useCommandDialogStore.getState()
    // Deep links to /vault?view=... open Organization › Vault on the matching sub-tab (#8752) unless running standalone Vault.
    const standaloneVaultOnly = enabledProductSurfaces().length === 1 && enabledProductSurfaces()[0] === 'mcp-gateway'
    if (route.surface === 'mcp-gateway' && !standaloneVaultOnly) {
      openOrganizationVaultPanel(route.view)
      return
    }
    // Deep links to /brain?view=...&folder=... open Organization › Brain in-app (#8766) unless running standalone Brain.
    const standaloneBrainOnly = enabledProductSurfaces().length === 1 && enabledProductSurfaces()[0] === 'knowledgebase'
    if (route.surface === 'knowledgebase' && !standaloneBrainOnly) {
      openOrganizationBrainPanel(route.view, route.folder)
      return
    }
    openProductWorkspace(route.surface)
    if (!route.id && productCreateSurface === route.surface) requestProductCreate(productCreateSurface, productCreateIntent ?? undefined)
    if (!route.id) {
      const state = useProductSurfaceStore.getState()
      if (route.surface === 'work') state.setSelectedWorkProjectId(null)
    }
    activateResource()
  }
}
