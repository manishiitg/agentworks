import type { AuthUser } from '../services/api'
import { useCommandDialogStore, type ProductCreateSurface } from '../stores/useCommandDialogStore'
import { hasProductCreateAccess } from './workflowPermissions'
import { gatewayAdminUrl, PRODUCT_SURFACE_LABELS, navigationProductSurfaceIDs, visibleProductSurfaceIDs, type ProductSurface } from '../products/productSurfaceConfig'
import { useAppStore } from '../stores/useAppStore'
import { useAuthStore } from '../stores/useAuthStore'
import { openWorkspaceSettings } from './workspaceSettingsNavigation'
import { useProductSurfaceStore } from '../stores/useProductSurfaceStore'
import { openOrganizationVaultPanel } from '../products/work/company/companyPageStore'
import { openProductWorkspace } from './productWorkspaceNavigation'

export type QuickNavigationScope = 'active' | 'workflows' | 'crew' | 'chats' | 'products' | 'panels' | 'create'
export type NavigationAction = 'active' | 'browse' | 'schedules' | 'providers' | 'users' | 'mcp' | 'vault-audit' | 'vault-connect' | 'create'
export type QuickNavigationItem = {
  type: 'product' | 'menu'
  id: string
  label: string
  subtitle: string
  searchText?: string
  isActive: boolean
  lastAccessedAt: number
  activeSession?: undefined
  hasLocalActivity: false
  surface?: ProductSurface
  action?: NavigationAction
  scope?: QuickNavigationScope
  /** Present for primary project creators shown in the sidebar's New project menu. */
  projectDescription?: string
}

const CREATION_LABELS: Record<ProductCreateSurface, string> = {
  work: 'Create new project',
}

// Keep this beside the shared creation commands so a product consolidation has
// one inventory to update; the sidebar does not maintain separate destinations.
const PROJECT_CREATION_DESCRIPTIONS: Partial<Record<ProductCreateSurface, string>> = {
  work: 'A specialist for repeat work.',
}

const GLOBAL_PAGE_SURFACES: ProductSurface[] = ['agentworks', 'work', 'mcp-gateway', 'bullpen']

/** The same deployment/account product list and role gates as the sidebar. */
export function quickNavigationItems(
  user: AuthUser | null,
  current: ProductSurface,
  isMultiUserMode = useAuthStore.getState().isMultiUserMode,
): QuickNavigationItem[] {
  const products = visibleProductSurfaceIDs(user?.allowed_products, user?.brain_available)
  const common = { lastAccessedAt: 0, hasLocalActivity: false as const }
  const items: QuickNavigationItem[] = navigationProductSurfaceIDs(user?.allowed_products, user?.brain_available).map(surface => ({
    ...common, type: 'product', id: `product:${surface}`, label: PRODUCT_SURFACE_LABELS[surface],
    ...((surface === 'work') ? { searchText: 'Code project workspace' } : {}),
    subtitle: surface === 'knowledgebase' ? 'Product · shared knowledge for your agents' : 'Product · open workspace', isActive: surface === current, surface,
  }))
  const menu = (action: NavigationAction, label: string, description: string) => {
    items.push({ ...common, type: 'menu', id: `menu:${action}`, label, subtitle: `Menu · ${description}`, isActive: false, action })
  }
  const browse = (scope: QuickNavigationScope, label: string) => {
    items.push({ ...common, type: 'menu', id: `browse:${scope}`, label, subtitle: 'Browse · show the full list', isActive: false, action: scope === 'active' ? 'active' : 'browse', scope })
  }
  browse('active', 'Running work')
  if (products.includes('agentworks')) browse('chats', 'All chats')
  if (products.includes('work')) browse('crew', 'All projects')
  if (products.length) browse('products', 'All products')
  if (products.includes(current)) browse('panels', 'All panels and tabs')
  const creatableOrigins = products.filter((surface): surface is ProductCreateSurface => surface in CREATION_LABELS)
    .filter(surface => hasProductCreateAccess(user, isMultiUserMode, surface))
  const creationSurfaces = creatableOrigins
  if (creationSurfaces.length) browse('create', 'Create new…')
  for (const surface of creationSurfaces) {
    items.push({ ...common, type: 'menu', id: `create:${surface}`, label: CREATION_LABELS[surface],
      subtitle: `Create · ${PRODUCT_SURFACE_LABELS[surface]} · open the creation form`, isActive: false, action: 'create', surface,
      projectDescription: PROJECT_CREATION_DESCRIPTIONS[surface] })
  }
  if (products.some(surface => surface === 'agentworks' || surface === 'work')) {
    menu('schedules', 'Schedules', 'Schedules, watchers, webhooks and workflows')
  }
  if (products.some(surface => GLOBAL_PAGE_SURFACES.includes(surface))) {
    menu('providers', 'AI models & accounts', 'AI accounts, models and costs')
    if (user?.is_admin) menu('users', 'Users and access', 'Manage users and permissions')
    if (user) menu('mcp', 'Connect Claude, ChatGPT or Grok', 'Use AgentWorks from your own AI app')
  }
  if (products.includes('mcp-gateway') && gatewayAdminUrl() && (user?.is_admin || user?.is_vault_reader)) {
    menu('vault-audit', 'Vault audit logs', 'Organization › Vault · audit and analysis')
    menu('vault-connect', 'Vault MCP endpoint', 'Organization › Vault · connection details')
  }
  return items
}

/** Open a menu on an allowed surface that actually renders its page. */
export function openQuickNavigation(item: QuickNavigationItem): boolean {
  const user = useAuthStore.getState().user
  const current = useProductSurfaceStore.getState().productSurface
  // Re-check at activation time in case permissions changed while open.
  if (!quickNavigationItems(user, current).some(candidate => candidate.id === item.id)) return false
  if (item.type === 'product' && item.surface) {
    openProductWorkspace(item.surface)
    return true
  }
  if (!item.action || item.scope) return false
  if (item.action === 'create') {
    // Resolve the admitted destination again instead of trusting a stale row.
    const destination = quickNavigationItems(user, current).find(candidate => candidate.id === item.id)?.surface
    if (!destination || !(destination in CREATION_LABELS)) return false
    // From the Projects page no project is shown: drop any remembered one so the address stays /projects and New project opens there (#5228).
    if (destination === 'work' && window.location.pathname === '/projects') useProductSurfaceStore.getState().setSelectedWorkProjectId(null)
    openProductWorkspace(destination)
    useCommandDialogStore.getState().requestProductCreate(destination as ProductCreateSurface)
    return true
  }
  if (item.action === 'vault-audit' || item.action === 'vault-connect') {
    openOrganizationVaultPanel(item.action === 'vault-audit' ? 'audit' : 'connect')
    return true
  }
  const products = visibleProductSurfaceIDs(user?.allowed_products, user?.brain_available)
  const destinations = item.action === 'schedules' ? ['agentworks', 'work'] : GLOBAL_PAGE_SURFACES
  const destination = destinations.includes(current) && products.includes(current) ? current
    : products.find(surface => destinations.includes(surface))
  if (!destination) return false
  openProductWorkspace(destination)
  const app = useAppStore.getState()
  if (item.action === 'mcp') useAppStore.getState().setConnectAiAppOpen(true)
  else if (item.action === 'providers' || item.action === 'users') openWorkspaceSettings(item.action)
  else if (item.action === 'schedules') { useAppStore.setState({ schedulesSearchQuery: '', schedulesSearchScope: '' }); app.setShowSchedulesOverview(true) }
  return true
}
