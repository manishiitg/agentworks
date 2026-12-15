import { lazy, Suspense, useEffect, useState, type ReactNode } from 'react'
import { LayoutGrid, Bot, Building2, DollarSign, ExternalLink, KeyRound, Puzzle, Settings2, Users, X } from 'lucide-react'
import api from '../../../services/api'
import { useAuthStore } from '../../../stores/useAuthStore'
import { useCanReviewCode } from '../../../hooks/useCanReviewCode'
import { connectedLocations, useConnectedWorkStore } from '../../../stores/useConnectedWorkStore'
import { gatewayAdminUrl, isLocalDeployment, navigationProductSurfaceIDs } from '../../productSurfaceConfig'
import { openProductWorkspace } from '../../../utils/productWorkspaceNavigation'
import { ConnectedBrains } from './ConnectedBrains'
import { BrainMark } from '../../knowledgebase/BrainMark'
import { VaultMark } from '../../mcp-gateway/VaultMark'
import { CompanyKeysPanel } from '../../mcp-gateway/CompanyKeysPanel'
import { BotsDirectory, useBots } from '../bots/BotsPage'
import { useCompanyPageStore, type CompanyTab } from './companyPageStore'
import { CompanyAppsPanel } from './CompanyAppsPanel'
import { CompanySkillsPanel } from './CompanySkillsPanel'
import { CompanyTeamsSection } from './CompanyTeamsSection'

const DashboardsPage = lazy(() => import('../../../components/DashboardsPage').then(module => ({ default: module.DashboardsPage })))
const CostsOverview = lazy(() => import('../../../components/providers/CostsOverview'))
const TeamsOverviewPage = lazy(() => import('../../../components/workspace/TeamsOverviewPage'))

/**
 * Company (owner, 6 Dec 2026): the left menu's one entry for what the whole company shares, in tabs, replacing the
 * Bots row. Bots, Vault's Company keys, Apps and Costs show here; Brain is a full screen with its own chat, so its
 * tab opens it. Vault's tab is the Company keys everyone can read (the server decides who changes them); Manage Vault
 * opens the full Vault screen for the people it admits (admins and Vault readers). Costs is for admins (and project
 * reviewers), the same people the server already shows it to. Connections is for admins: the company's apps every project
 * offers with one-click Connect (#6340), then the Google and Slack sign-in apps everyone connects their own account
 * through (#6306); the server's admin check decides, the tab only hides it.
 */
export default function CompanyPage() {
  const tab = useCompanyPageStore(state => state.tab)
  const show = useCompanyPageStore(state => state.show)
  const teamsView = useCompanyPageStore(state => state.teamsView)
  const setTeamsView = useCompanyPageStore(state => state.setTeamsView)
  const close = useCompanyPageStore(state => state.setOpen)
  const serverBrain = useAuthStore(state => state.user?.brain_available)
  const allowed = useAuthStore(state => state.user?.allowed_products)
  const canSeeCosts = useCanReviewCode()
  const canManageVault = useAuthStore(state => state.user?.is_admin === true || state.user?.is_vault_reader === true)
  const isAdmin = useAuthStore(state => state.user?.is_admin === true)
  // Bots live on the servers (#4545): a Mac shows them only while it is signed in to one.
  const local = isLocalDeployment()
  const hasBots = useConnectedWorkStore(state => !local || connectedLocations(state).some(connection => connection.id !== 'local' && state.inventory[connection.id]?.status === 'connected'))
  const products = navigationProductSurfaceIDs(allowed, serverBrain)
  const hasBrain = products.includes('knowledgebase')
  const hasVault = products.includes('mcp-gateway') && gatewayAdminUrl() !== null
  const bots = useBots()
  const tabs: { id: CompanyTab; label: string; icon: ReactNode; count?: number }[] = [
    ...(hasBots ? [{ id: 'bots' as const, label: 'Bots', icon: <Bot aria-hidden="true" className="h-3.5 w-3.5" />, count: bots.bots?.length }] : []),
    ...(!local ? [{ id: 'skills' as const, label: 'Skills', icon: <Puzzle aria-hidden="true" className="h-3.5 w-3.5" /> }] : []),
    ...(hasVault ? [{ id: 'vault' as const, label: 'Vault', icon: <VaultMark className="h-3.5 w-3.5" /> }] : []),
    { id: 'teams', label: 'Teams', icon: <Users aria-hidden="true" className="h-3.5 w-3.5" /> },
    { id: 'dashboards', label: 'Apps', icon: <LayoutGrid aria-hidden="true" className="h-3.5 w-3.5" /> },
    ...(canSeeCosts ? [{ id: 'costs' as const, label: 'Costs', icon: <DollarSign aria-hidden="true" className="h-3.5 w-3.5" /> }] : []),
    ...(isAdmin ? [{ id: 'signin' as const, label: 'Connections', icon: <KeyRound aria-hidden="true" className="h-3.5 w-3.5" /> }] : []),
  ]
  const current = tabs.some(item => item.id === tab) ? tab : tabs[0].id
  useEffect(() => { if (current !== tab) show(current) }, [current, tab, show])
  // The server says whether this person may see the Teams overview (admins only where company Teams are on, #8127);
  // without it the Teams tab is only the Teams list, with no Teams/Overview switch.
  const [overview, setOverview] = useState(false)
  useEffect(() => {
    if (current !== 'teams') return
    let active = true
    api.get<{ overview?: boolean }>('/api/company-teams', { skipSessionContext: true }).then(r => { if (active) setOverview(r.data?.overview === true) }).catch(() => undefined)
    return () => { active = false }
  }, [current])
  const shownTeamsView = overview ? teamsView : 'teams'
  const tabClass = (on: boolean) => `inline-flex h-9 items-center gap-1.5 border-b-2 px-3 text-xs font-medium ${on ? 'border-primary text-foreground' : 'border-transparent text-muted-foreground hover:text-foreground'}`
  const openScreen = (surface: 'knowledgebase' | 'mcp-gateway') => { close(false); openProductWorkspace(surface) }
  const tabButton = (item: (typeof tabs)[number]) => <TabButton key={item.id} item={item} on={current === item.id} className={tabClass(current === item.id)} onClick={() => show(item.id)} />
  return <div className="flex h-full min-h-0 flex-col bg-background">
    <header className="flex h-12 shrink-0 items-center gap-2 px-4">
      <Building2 aria-hidden="true" className="h-4 w-4" />
      <h1 className="text-sm font-semibold">Organization</h1>
      <span className="truncate text-xs text-muted-foreground">What everyone in the organization shares</span>
      <button type="button" aria-label="Close Organization" onClick={() => close(false)} className="ml-auto grid h-7 w-7 shrink-0 place-items-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground"><X aria-hidden="true" className="h-4 w-4" /></button>
    </header>
    <nav aria-label="Organization" className="flex shrink-0 items-end gap-1 overflow-x-auto border-b border-border px-3">
      {tabs.filter(item => item.id === 'bots').map(tabButton)}
      {local && <ConnectedBrains className={tabClass(false)} />}
      {hasBrain && <button type="button" className={tabClass(false)} title="Opens the Brain" onClick={() => openScreen('knowledgebase')}><BrainMark className="h-3.5 w-3.5" />Brain<ExternalLink aria-hidden="true" className="h-3 w-3 opacity-60" /></button>}
      {tabs.filter(item => item.id !== 'bots').map(tabButton)}
    </nav>
    <div className="flex min-h-0 flex-1 flex-col">
      {current === 'bots' && <BotsDirectory {...bots} />}
      {current === 'skills' && <CompanySkillsPanel />}
      {current === 'vault' && <div className="min-h-0 flex-1 overflow-y-auto px-4 py-5 sm:px-7">
        <div className="mb-4 flex flex-wrap items-center gap-2">
          <h2 className="text-base font-semibold">Organization keys</h2>
          {canManageVault && <button type="button" onClick={() => openScreen('mcp-gateway')} className="ml-auto inline-flex items-center gap-1.5 rounded-md border border-border px-2.5 py-1 text-xs hover:bg-muted"><Settings2 aria-hidden="true" className="h-3.5 w-3.5" />Manage Vault</button>}
        </div>
        <CompanyKeysPanel />
      </div>}
      {current === 'teams' && <div className="flex min-h-0 flex-1 flex-col">
        {overview && <div className="mx-auto w-full max-w-6xl shrink-0 px-4 pt-3 sm:px-6">
          <span role="radiogroup" aria-label="Teams view" className="inline-flex rounded-md bg-muted p-0.5 text-xs">
            {([['teams', 'Teams'], ['overview', 'Overview']] as const).map(([id, label]) => <button key={id} type="button" role="radio" aria-checked={teamsView === id} onClick={() => setTeamsView(id)} className={`rounded px-2.5 py-1 ${teamsView === id ? 'bg-background text-foreground shadow-sm' : 'text-muted-foreground'}`}>{label}</button>)}
          </span>
        </div>}
        {shownTeamsView === 'teams'
          ? <div className="min-h-0 flex-1 overflow-y-auto"><CompanyTeamsSection /></div>
          : <Suspense fallback={<Loading />}><div className="min-h-0 flex-1"><TeamsOverviewPage embedded /></div></Suspense>}
      </div>}
      {current === 'dashboards' && <Suspense fallback={<Loading />}><div className="min-h-0 flex-1"><DashboardsPage embedded /></div></Suspense>}
      {current === 'signin' && <div className="min-h-0 flex-1 overflow-y-auto px-4 py-5 sm:px-7"><CompanyAppsPanel /></div>}
      {current === 'costs' && <Suspense fallback={<Loading />}><div className="min-h-0 flex-1 overflow-y-auto px-4 py-5 sm:px-7"><CostsOverview /></div></Suspense>}
    </div>
  </div>
}

function TabButton({ item, on, className, onClick }: { item: { label: string; icon: ReactNode; count?: number }; on: boolean; className: string; onClick: () => void }) {
  return <button type="button" aria-current={on ? 'page' : undefined} className={className} onClick={onClick}>
    {item.icon}{item.label}{item.count ? <span className="rounded-full bg-muted px-1.5 text-[10px] tabular-nums text-muted-foreground">{item.count}</span> : null}
  </button>
}

function Loading() {
  return <p role="status" className="p-4 text-sm text-muted-foreground">Loading…</p>
}
