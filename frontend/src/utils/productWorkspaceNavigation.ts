import { workspaceSettingsPage } from './workspaceSettingsRoutes'
import { useCommandDialogStore } from '../stores/useCommandDialogStore'
import { useAppStore } from '../stores/useAppStore'
import { useLLMStore } from '../stores/useLLMStore'
import { useProductSurfaceStore } from '../stores/useProductSurfaceStore'
import { enabledProductSurfaces, type ProductSurface } from '../products/productSurfaceConfig'
import { openOrganizationBrainPanel, openOrganizationVaultPanel, useCompanyPageStore } from '../products/work/company/companyPageStore'
import { cancelPendingWorkflowNavigation } from './workflowNavigation'
import { productUrlViewChanged } from './productUrlNavigation'

/** Product icons and page Back buttons share the same workspace destination. */
export function openProductWorkspace(surface: ProductSurface) {
  // A product click is newer intent than any in-flight workflow lookup.
  cancelPendingWorkflowNavigation()
  useCommandDialogStore.getState().requestProductCreate(null)
  const app = useAppStore.getState()
  useLLMStore.getState().setShowLLMModal(false)
  app.setShowSchedulesOverview(false)
  app.setAdminPage(null)
  // Vault is folded into Organization › Vault in the main app (#8752); only a standalone Vault-only deployment mounts GatewaySurface.
  const standaloneVaultOnly = enabledProductSurfaces().length === 1 && enabledProductSurfaces()[0] === 'mcp-gateway'
  if (surface === 'mcp-gateway' && !standaloneVaultOnly) {
    let requested: string | null = null
    try {
      requested = sessionStorage.getItem('vault.requested-panel')
      if (requested) sessionStorage.removeItem('vault.requested-panel')
    } catch { /* Optional destination preference. */ }
    openOrganizationVaultPanel(requested)
    return
  }
  const standaloneBrainOnly = enabledProductSurfaces().length === 1 && enabledProductSurfaces()[0] === 'knowledgebase'
  if (surface === 'knowledgebase' && !standaloneBrainOnly) {
    openOrganizationBrainPanel()
    return
  }
  useCompanyPageStore.getState().setOpen(false)
  if (surface === 'agentworks') {
    app.setModeCategory('workflow')
    app.setAgentMode('workflow')
  } else if (surface === 'work' || surface === 'knowledgebase') {
    // Set both mode projections before mounting the product chat. Waiting for
    // its mount effect lets the legacy workflow handler restore Goals first.
    app.setModeCategory('multi-agent')
    app.setAgentMode('multi-agent')
  }
  useProductSurfaceStore.getState().setProductSurface(surface)
  if (workspaceSettingsPage() || window.location.pathname === '/dashboards' || window.location.pathname === '/projects') productUrlViewChanged()
}
