import { lazy, Suspense, useEffect, useMemo, useRef, useState } from 'react'
import { Globe, KeyRound, Server, type LucideIcon } from 'lucide-react'
import { gatewayBaseUrl, isLocalDeployment } from '../productSurfaceConfig'
import { useAuthStore } from '../../stores/useAuthStore'
import { connectedLocations, useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import { useCompanyPageStore, type CompanyVaultView } from '../work/company/companyPageStore'
import { CompanyKeysPanel } from './CompanyKeysPanel'
import { CompanyMCPsPanel } from './CompanyMCPsPanel'
import { GatewayFeedbackBoundary } from './gatewayConsoleShared'
import { GATEWAY_AUTH_REQUIRED_EVENT } from './gatewayAdminApi'
import { VaultReadOnlyContext } from './vaultReadOnly'

const GatewayConnectPanel = lazy(() => import('./GatewayConnectPanel').then(m => ({ default: m.GatewayConnectPanel })))

const VAULT_VIEWS: ReadonlyArray<{ id: CompanyVaultView; label: string; icon: LucideIcon }> = [
  { id: 'keys', label: 'Keys', icon: KeyRound },
  { id: 'mcps', label: 'MCPs', icon: Server },
]

function Loading() {
  return <p role="status" className="py-6 text-sm text-muted-foreground">Loading…</p>
}

function MissingEndpoint() {
  return (
    <p role="status" className="rounded-md border border-border/60 p-4 text-sm text-muted-foreground">
      Vault needs an MCP Gateway endpoint for this deployment.
    </p>
  )
}

/**
 * Dedicated Organization › MCP endpoint tab (#8857): connects external MCP clients
 * (Claude, Claude Code, Codex, ChatGPT, Cursor) to the organization server's Vault MCP.
 * On Mac, always targets the connected network server — never the local Mac runtime.
 */
export function OrganizationMcpEndpointTab() {
  const local = isLocalDeployment()
  const base = gatewayBaseUrl()
  const allConnections = useConnectedWorkStore(connectedLocations)
  const inventory = useConnectedWorkStore(state => state.inventory)
  const connectedServers = useMemo(
    () => allConnections
      .filter(c => c.id !== 'local' && c.kind !== 'ssh' && !c.ssh && inventory[c.id]?.status === 'connected')
      .map(c => ({ id: c.id, label: c.name || c.server || c.id })),
    [allConnections, inventory],
  )
  const [selectedServerId, setSelectedServerId] = useState('')
  const activeServer = local
    ? (connectedServers.find(server => server.id === selectedServerId) ?? connectedServers[0])
    : undefined

  const networkSwitcher = local && connectedServers.length > 1 ? (
    <select
      aria-label="Organization server"
      value={activeServer?.id || ''}
      onChange={event => setSelectedServerId(event.target.value)}
      className="h-7 rounded-md border border-border bg-background px-2 text-xs text-foreground"
    >
      {connectedServers.map(server => (
        <option key={server.id} value={server.id}>{server.label}</option>
      ))}
    </select>
  ) : undefined

  return (
    <div className="min-h-0 flex-1 overflow-y-auto px-4 py-5 sm:px-7">
      <div className="mx-auto max-w-4xl" data-testid="org-vault-endpoint-drawer">
        {local && !activeServer ? (
          <div className="rounded-xl border border-border bg-card p-5 space-y-2">
            <div className="flex items-center gap-2 text-sm font-semibold text-foreground">
              <Globe className="h-4 w-4 text-primary" aria-hidden="true" />
              <span>Connect to your organization server</span>
            </div>
            <p className="text-xs text-muted-foreground">
              The MCP endpoint connects Claude, Claude Code, Codex, and other AI apps to your organization’s hosted server, not your local Mac. Sign in to an organization server to view your URL and setup steps.
            </p>
          </div>
        ) : local || base ? (
          <GatewayFeedbackBoundary>
            <Suspense fallback={<Loading />}>
              <GatewayConnectPanel
                base={base || undefined}
                connection={activeServer?.id}
                networkLabel={activeServer?.label}
                networkSwitcher={networkSwitcher}
              />
            </Suspense>
          </GatewayFeedbackBoundary>
        ) : (
          <MissingEndpoint />
        )}
      </div>
    </div>
  )
}

/**
 * Unified Organization › Vault tab (#8752, #8818).
 * Regular members see only Organization keys (no sub-navigation).
 * Administrators and Vault readers see a slim left navigation rail (Keys · MCPs),
 * where Keys manages encrypted secrets and MCPs manages the pure list of MCPs offered to projects
 * (with optional linked Vault keys — no gateway connections or tool browsing here).
 */
export function OrganizationVaultTab() {
  const user = useAuthStore(state => state.user)
  const checkAuth = useAuthStore(state => state.checkAuth)
  const isAdmin = user?.is_admin === true
  const canManageVault = isAdmin || user?.is_vault_reader === true
  const readOnly = !isAdmin
  const base = gatewayBaseUrl()

  const vaultView = useCompanyPageStore(state => state.vaultView)
  const setVaultView = useCompanyPageStore(state => state.setVaultView)
  const browseCatalog = useCompanyPageStore(state => state.vaultBrowseCatalog)
  const teamFilter = useCompanyPageStore(state => state.teamFilter)
  const setTeamFilter = useCompanyPageStore(state => state.setTeamFilter)

  const activeView: CompanyVaultView = canManageVault ? vaultView : 'keys'
  const role = isAdmin ? 'admin' : canManageVault ? 'reader' : 'member'

  const lastLoggedRef = useRef('')
  useEffect(() => {
    const key = `${role}:${activeView}:${browseCatalog ? 1 : 0}`
    if (lastLoggedRef.current === key) return
    lastLoggedRef.current = key
    console.info(
      `[VAULT] event=org_vault_view_changed role=${role} view=${activeView} catalog=${browseCatalog} has_base=${Boolean(base)}`,
    )
  }, [role, activeView, browseCatalog, base])

  useEffect(() => {
    if (!canManageVault) return
    const onAuthRequired = () => { void checkAuth() }
    window.addEventListener(GATEWAY_AUTH_REQUIRED_EVENT, onAuthRequired)
    return () => window.removeEventListener(GATEWAY_AUTH_REQUIRED_EVENT, onAuthRequired)
  }, [canManageVault, checkAuth])

  if (!canManageVault) {
    return (
      <div className="min-h-0 flex-1 overflow-y-auto px-4 py-5 sm:px-7">
        <CompanyKeysPanel />
      </div>
    )
  }

  const railItemClass = (active: boolean) =>
    `inline-flex shrink-0 items-center gap-2 rounded-md px-2.5 py-1.5 text-xs font-medium transition-colors md:w-full ${
      active
        ? 'bg-muted text-foreground'
        : 'text-muted-foreground hover:bg-muted/50 hover:text-foreground'
    }`

  return (
    <VaultReadOnlyContext.Provider value={readOnly}>
      <div className="flex min-h-0 flex-1 flex-col md:flex-row" data-testid="organization-vault-tab">
        <nav
          aria-label="Vault sections"
          className="flex shrink-0 items-center gap-1 overflow-x-auto border-b border-border/60 px-3 py-2 md:w-44 md:flex-col md:items-stretch md:gap-0.5 md:overflow-x-visible md:border-b-0 md:border-r md:px-2.5 md:py-3"
        >
          {VAULT_VIEWS.map(({ id, label, icon: Icon }) => {
            const active = activeView === id
            return (
              <button
                key={id}
                type="button"
                aria-current={active ? 'page' : undefined}
                onClick={() => setVaultView(id)}
                className={railItemClass(active)}
              >
                <Icon aria-hidden="true" className="h-3.5 w-3.5 shrink-0 opacity-80" />
                <span>{label}</span>
              </button>
            )
          })}
        </nav>

        <div className="min-h-0 min-w-0 flex-1 overflow-y-auto px-4 py-5 sm:px-7">
          {teamFilter && (
            <div className="mx-auto mb-3 flex max-w-5xl items-center gap-2 text-xs">
              <span className="inline-flex items-center gap-1.5 rounded-full border border-primary/30 bg-primary/10 px-2.5 py-0.5 font-medium text-primary">
                Filtered: {teamFilter.name}
                <button type="button" aria-label="Clear team filter" onClick={() => setTeamFilter(null)} className="hover:opacity-75">×</button>
              </span>
              <span className="text-muted-foreground">Showing Organization Vault items for {teamFilter.name}.</span>
            </div>
          )}
          {activeView === 'keys' ? (
            <CompanyKeysPanel />
          ) : (
            <CompanyMCPsPanel readOnly={readOnly} />
          )}
        </div>
      </div>
    </VaultReadOnlyContext.Provider>
  )
}
