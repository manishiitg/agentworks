import { Building2, Clock, Search, ShieldQuestion } from 'lucide-react'
import { useAuthStore } from '../../stores/useAuthStore'
import { useProductSurfaceStore } from '../../stores/useProductSurfaceStore'
import { useMobileChatVisibilityStore } from '../../stores/useMobileChatVisibilityStore'
import { quickNavigationItems, openQuickNavigation } from '../../utils/quickNavigation'
import { openAppPage, openAppProduct } from '../../utils/appNavigation'
import { NewProjectMenu } from './NewProjectMenu'
import { useCompanyPageStore } from '../../products/work/company/companyPageStore'
import { isLocalDeployment } from '../../products/productSurfaceConfig'
import { useConnectedWorkPolling } from '../../stores/useConnectedWorkStore'
import { useElsewhereChats } from '../../hooks/useElsewhereChats'
import { useMobileViewport } from '../../hooks/useMobileViewport'
import { TID } from '../../testids'

const rowClass = 'flex h-[26px] w-full min-w-0 items-center gap-2 rounded-lg px-2.5 text-left text-[12.5px] text-foreground/80 hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'
const mobileRowClass = 'flex min-h-11 w-full min-w-0 items-center gap-3 rounded-xl px-3 text-left text-[15px] font-medium text-foreground/90 hover:bg-muted hover:text-foreground active:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'

export function SidebarActions() {
  const user = useAuthStore(state => state.user)
  const product = useProductSurfaceStore(state => state.productSurface)
  const selectedWorkProjectId = useProductSurfaceStore(state => state.selectedWorkProjectId)
  const isMobile = useMobileViewport()
  const mobileTab = useMobileChatVisibilityStore(state => (state.mounted ? state.tab : null))
  const items = quickNavigationItems(user, product)
  const schedules = items.find(item => item.action === 'schedules')
  const companyPage = useCompanyPageStore(state => state.open && !state.chat)
  const setCompanyOpen = useCompanyPageStore(state => state.setOpen)
  const showCompany = useCompanyPageStore(state => state.show)
  // A Mac keeps its signed-in servers current, so the Company page's Bots tab shows their bots.
  useConnectedWorkPolling(isLocalDeployment())
  useElsewhereChats()
  if (isMobile) {
    return <nav aria-label="Workspace navigation" className="shrink-0 space-y-1 pb-2">
      <button
        data-testid="mobile-sidebar-needs-you"
        data-theme-row="navigation"
        type="button"
        aria-current={mobileTab === 'needs' ? 'page' : undefined}
        className={`${mobileRowClass} ${mobileTab === 'needs' ? 'bg-muted font-semibold text-foreground' : ''}`}
        onClick={() => {
          setCompanyOpen(false)
          if (selectedWorkProjectId) {
            openAppProduct({ surface: 'work', id: selectedWorkProjectId, mobileTab: 'needs' })
          } else {
            openAppPage('/')
          }
          window.dispatchEvent(new CustomEvent('agentworks:open-mobile-tab', { detail: { tab: 'needs' } }))
          window.dispatchEvent(new Event('close-app-sidebar'))
        }}
      >
        <ShieldQuestion aria-hidden="true" className="h-[18px] w-[18px] shrink-0 text-primary" />
        <span className="flex-1">Needs you</span>
      </button>
      <button
        data-testid={TID.SIDEBAR_SEARCH}
        data-theme-row="navigation"
        type="button"
        className={mobileRowClass}
        onClick={() => {
          window.dispatchEvent(new Event('close-app-sidebar'))
          window.dispatchEvent(new CustomEvent('open-quick-switcher'))
        }}
      >
        <Search aria-hidden="true" className="h-[18px] w-[18px] shrink-0 text-muted-foreground" />
        <span className="flex-1">Search</span>
      </button>
    </nav>
  }
  return <nav aria-label="Workspace navigation" className="shrink-0 space-y-0.5 pb-1.5">
    <NewProjectMenu label="New" />
    <button data-testid={TID.SIDEBAR_SEARCH} data-theme-row="navigation" type="button" className={rowClass} onClick={() => window.dispatchEvent(new CustomEvent('open-quick-switcher'))}><Search aria-hidden="true" className="h-3.5 w-3.5" /><span className="flex-1">Search</span><kbd className="text-[10px] text-muted-foreground">{navigator.platform.includes('Mac') ? '⌘K' : 'Ctrl K'}</kbd></button>
    {/* Organization (renamed from Company, owner 13 Dec 2026, #7613): what the whole organization shares (Bots, Brain, Vault, Teams, Apps, Costs, Connections). */}
    <button data-theme-row="navigation" type="button" className={rowClass} aria-current={companyPage ? 'page' : undefined} onClick={() => { showCompany(); window.dispatchEvent(new Event('close-app-sidebar')) }}><Building2 aria-hidden="true" className="h-3.5 w-3.5" /><span className="flex-1">Organization</span></button>
    {schedules && <button data-testid={TID.SIDEBAR_SCHEDULES} data-theme-row="navigation" type="button" className={rowClass} onClick={() => { setCompanyOpen(false); openQuickNavigation(schedules); window.dispatchEvent(new Event('close-app-sidebar')) }}><Clock aria-hidden="true" className="h-3.5 w-3.5" />Schedules</button>}
  </nav>
}
