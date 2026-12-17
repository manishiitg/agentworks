import { lazy, Suspense, useEffect, useState, type ReactNode } from 'react'
import { Activity, Bot, LayoutGrid, Building2, DollarSign, KeyRound, PlugZap, Puzzle, Users, X } from 'lucide-react'
import api from '../../../services/api'
import { useAuthStore } from '../../../stores/useAuthStore'
import { useCanReviewCode } from '../../../hooks/useCanReviewCode'
import { gatewayAdminUrl, isLocalDeployment, navigationProductSurfaceIDs } from '../../productSurfaceConfig'
import { useConnectedBrainServers } from './ConnectedBrains'
import { BrainMark } from '../../knowledgebase/BrainMark'
import { VaultMark } from '../../mcp-gateway/VaultMark'
import { OrganizationMcpEndpointTab, OrganizationVaultTab } from '../../mcp-gateway/OrganizationVaultTab'
import { useCompanyPageStore, type CompanyTab } from './companyPageStore'
import { CompanyAppsPanel } from './CompanyAppsPanel'
import { CompanySkillsPanel } from './CompanySkillsPanel'
import { CompanyTeamsSection } from './CompanyTeamsSection'
import { OrganizationBotsPanel } from './OrganizationBotsPanel'

const KnowledgebaseSurface = lazy(() => import('../../knowledgebase/KnowledgebaseSurface').then(module => ({ default: module.KnowledgebaseSurface })))
const DashboardsPage = lazy(() => import('../../../components/DashboardsPage').then(module => ({ default: module.DashboardsPage })))
const CostsOverview = lazy(() => import('../../../components/providers/CostsOverview'))
const TeamsOverviewPage = lazy(() => import('../../../components/workspace/TeamsOverviewPage'))

/**
 * Organization (owner, 6 Dec 2026; Vault folded in #8752; Brain embedded in #8766): the left menu's one entry for
 * what the whole organization shares, in tabs. Brain always belongs to a connected network (never local); on Mac it
 * embeds the connected network's Brain right inside Organization › Brain without jumping to an external browser.
 * Organization › Vault hosts Organization keys for everyone and embeds Vault management (MCPs, MCP endpoint) for
 * admins and Vault readers. Costs is for admins (and project reviewers). Connections is for admins.
 */
export default function CompanyPage() {
  const tab = useCompanyPageStore(state => state.tab)
  const show = useCompanyPageStore(state => state.show)
  const teamsView = useCompanyPageStore(state => state.teamsView)
  const setTeamsView = useCompanyPageStore(state => state.setTeamsView)
  const brainView = useCompanyPageStore(state => state.brainView)
  const brainFolder = useCompanyPageStore(state => state.brainFolder)
  const brainConnection = useCompanyPageStore(state => state.brainConnection)
  const setBrainConnection = useCompanyPageStore(state => state.setBrainConnection)
  const close = useCompanyPageStore(state => state.setOpen)
  const serverBrain = useAuthStore(state => state.user?.brain_available)
  const allowed = useAuthStore(state => state.user?.allowed_products)
  const canSeeCosts = useCanReviewCode()
  const isAdmin = useAuthStore(state => state.user?.is_admin === true)
  const local = isLocalDeployment()
  const products = navigationProductSurfaceIDs(allowed, serverBrain)
  const { servers: connectedBrains, loading: brainLoading, hasConnectedNetwork } = useConnectedBrainServers(local)
  // Brain is always network-backed (never local): on Mac show it only when a connected network provides Brain.
  const hasBrain = local ? connectedBrains.length > 0 : products.includes('knowledgebase')
  // Organization skills & plugins also live on the connected company server (proxied via /api/company-skills on Mac).
  const hasSkills = !local || hasConnectedNetwork
  const activeBrainConnection = local
    ? (connectedBrains.find(server => server.id === brainConnection)?.id ?? connectedBrains[0]?.id)
    : undefined
  const hasVault = products.includes('mcp-gateway') && gatewayAdminUrl() !== null
  // MCP endpoint belongs to the organization server (never local Mac) and is available to all org members.
  const hasEndpoint = local ? hasConnectedNetwork : hasVault
  const tabs: { id: CompanyTab; label: string; icon: ReactNode; count?: number }[] = [
    ...(hasVault ? [{ id: 'vault' as const, label: 'Vault', icon: <VaultMark className="h-3.5 w-3.5" /> }] : []),
    ...(hasSkills ? [{ id: 'skills' as const, label: 'Plugins', icon: <Puzzle aria-hidden="true" className="h-3.5 w-3.5" /> }] : []),
    ...(hasSkills ? [{ id: 'bots' as const, label: 'Bots', icon: <Bot aria-hidden="true" className="h-3.5 w-3.5" /> }] : []),
    { id: 'teams', label: 'Teams', icon: <Users aria-hidden="true" className="h-3.5 w-3.5" /> },
    { id: 'dashboards', label: 'Apps', icon: <LayoutGrid aria-hidden="true" className="h-3.5 w-3.5" /> },
    ...(canSeeCosts ? [{ id: 'costs' as const, label: 'Costs', icon: <DollarSign aria-hidden="true" className="h-3.5 w-3.5" /> }] : []),
    ...(isAdmin ? [{ id: 'signin' as const, label: 'Connections', icon: <KeyRound aria-hidden="true" className="h-3.5 w-3.5" /> }] : []),
    ...(hasEndpoint ? [{ id: 'endpoint' as const, label: 'MCP endpoint', icon: <PlugZap aria-hidden="true" className="h-3.5 w-3.5" /> }] : []),
    ...(hasBrain ? [{ id: 'brain' as const, label: 'Brain', icon: <BrainMark className="h-3.5 w-3.5" /> }] : []),
  ]
  const waitingForNetworkBrain = local && tab === 'brain' && brainLoading
  const current = waitingForNetworkBrain ? 'brain' : (tabs.some(item => item.id === tab) ? tab : tabs[0].id)
  useEffect(() => { if (!waitingForNetworkBrain && current !== tab) show(current) }, [waitingForNetworkBrain, current, tab, show])
  useEffect(() => {
    if (local && current === 'brain' && activeBrainConnection) {
      console.info(`[PRODUCT_SURFACE] event=brain_open connection=${activeBrainConnection} target=organization_tab`)
    }
  }, [local, current, activeBrainConnection])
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
  const tabButton = (item: (typeof tabs)[number]) => <TabButton key={item.id} item={item} on={current === item.id} className={tabClass(current === item.id)} onClick={() => show(item.id)} />
  return <div className="flex h-full min-h-0 flex-col bg-background">
    <header className="flex h-12 shrink-0 items-center gap-2 px-4">
      <Building2 aria-hidden="true" className="h-4 w-4" />
      <h1 className="text-sm font-semibold">Organization</h1>
      <span className="truncate text-xs text-muted-foreground">What everyone in the organization shares</span>
      <button type="button" aria-label="Close Organization" onClick={() => close(false)} className="ml-auto grid h-7 w-7 shrink-0 place-items-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground"><X aria-hidden="true" className="h-4 w-4" /></button>
    </header>
    <nav aria-label="Organization" className="flex shrink-0 items-end gap-1 overflow-x-auto border-b border-border px-3">
      {tabs.map(tabButton)}
    </nav>
    <div className="flex min-h-0 flex-1 flex-col">
      {current === 'brain' && (waitingForNetworkBrain ? <Loading /> : <Suspense fallback={<Loading />}><KnowledgebaseSurface
        embedded
        connection={activeBrainConnection}
        networkSwitcher={local && connectedBrains.length > 1 ? (
          <select
            aria-label="Brain network"
            value={activeBrainConnection || ''}
            onChange={event => setBrainConnection(event.target.value)}
            className="h-7 rounded-md border border-border bg-background px-2 text-xs text-foreground"
          >
            {connectedBrains.map(server => <option key={server.id} value={server.id}>{server.label}</option>)}
          </select>
        ) : undefined}
        initialView={brainView || undefined}
        initialFolder={brainFolder || undefined}
      /></Suspense>)}
      {current === 'skills' && <CompanySkillsPanel />}
      {current === 'bots' && <OrganizationBotsPanel />}
      {current === 'vault' && <OrganizationVaultTab />}
      {current === 'endpoint' && <OrganizationMcpEndpointTab />}
      {current === 'teams' && <div className="flex min-h-0 flex-1 flex-col md:flex-row">
        {overview && <nav
          aria-label="Teams view"
          className="flex shrink-0 items-center gap-1 overflow-x-auto border-b border-border/60 px-3 py-2 md:w-44 md:flex-col md:items-stretch md:gap-0.5 md:overflow-x-visible md:border-b-0 md:border-r md:px-2.5 md:py-3"
        >
          {([
            ['teams', 'Teams', Users],
            ['overview', 'Overview', Activity],
          ] as const).map(([id, label, Icon]) => {
            const active = teamsView === id
            return <button
              key={id}
              type="button"
              aria-current={active ? 'page' : undefined}
              onClick={() => setTeamsView(id)}
              className={`inline-flex shrink-0 items-center gap-2 rounded-md px-2.5 py-1.5 text-xs font-medium transition-colors md:w-full ${active ? 'bg-muted text-foreground' : 'text-muted-foreground hover:bg-muted/50 hover:text-foreground'}`}
            >
              <Icon aria-hidden="true" className="h-3.5 w-3.5 shrink-0 opacity-80" />
              <span>{label}</span>
            </button>
          })}
        </nav>}
        {shownTeamsView === 'teams'
          ? <div className="min-h-0 min-w-0 flex-1 overflow-y-auto"><CompanyTeamsSection /></div>
          : <Suspense fallback={<Loading />}><div className="min-h-0 min-w-0 flex-1"><TeamsOverviewPage embedded /></div></Suspense>}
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
