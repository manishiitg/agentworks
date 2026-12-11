import { Building2, Clock, Search } from 'lucide-react'
import { useAuthStore } from '../../stores/useAuthStore'
import { useProductSurfaceStore } from '../../stores/useProductSurfaceStore'
import { quickNavigationItems, openQuickNavigation } from '../../utils/quickNavigation'
import { NewProjectMenu } from './NewProjectMenu'
import { useCompanyPageStore } from '../../products/work/company/companyPageStore'
import { isLocalDeployment } from '../../products/productSurfaceConfig'
import { useConnectedWorkPolling } from '../../stores/useConnectedWorkStore'
import { useElsewhereChats } from '../../hooks/useElsewhereChats'
import { TID } from '../../testids'

const rowClass = 'flex h-[26px] w-full min-w-0 items-center gap-2 rounded-lg px-2.5 text-left text-[12.5px] text-foreground/80 hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'
export function SidebarActions() {
  const user = useAuthStore(state => state.user)
  const product = useProductSurfaceStore(state => state.productSurface)
  const items = quickNavigationItems(user, product)
  const schedules = items.find(item => item.action === 'schedules')
  const companyPage = useCompanyPageStore(state => state.open && !state.chat)
  const setCompanyOpen = useCompanyPageStore(state => state.setOpen)
  const showCompany = useCompanyPageStore(state => state.show)
  // A Mac keeps its signed-in servers current, so the Company page's Bots tab shows their bots.
  useConnectedWorkPolling(isLocalDeployment())
  useElsewhereChats()
  return <nav aria-label="Workspace navigation" className="shrink-0 space-y-0.5 pb-1.5">
    <NewProjectMenu label="New project" />
    <button data-testid={TID.SIDEBAR_SEARCH} data-theme-row="navigation" type="button" className={rowClass} onClick={() => window.dispatchEvent(new CustomEvent('open-quick-switcher'))}><Search aria-hidden="true" className="h-3.5 w-3.5" /><span className="flex-1">Search</span><kbd className="text-[10px] text-muted-foreground">{navigator.platform.includes('Mac') ? '⌘K' : 'Ctrl K'}</kbd></button>
    {/* Company (owner, 6 Dec 2026): what the whole company shares (Bots, Brain, Vault, Dashboards, Costs), replacing the Bots row. */}
    <button data-theme-row="navigation" type="button" className={rowClass} aria-current={companyPage ? 'page' : undefined} onClick={() => { showCompany(); window.dispatchEvent(new Event('close-app-sidebar')) }}><Building2 aria-hidden="true" className="h-3.5 w-3.5" /><span className="flex-1">Company</span></button>
    {schedules && <button data-testid={TID.SIDEBAR_SCHEDULES} data-theme-row="navigation" type="button" className={rowClass} onClick={() => { setCompanyOpen(false); openQuickNavigation(schedules); window.dispatchEvent(new Event('close-app-sidebar')) }}><Clock aria-hidden="true" className="h-3.5 w-3.5" />Schedules</button>}
  </nav>
}
