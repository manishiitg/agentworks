import { lazy, Suspense, useCallback, useEffect, useRef, useState } from 'react'
import { ArrowLeft, BarChart3, KeyRound, PlugZap, ScrollText, Server, ShieldCheck, UserRound, UsersRound, type LucideIcon } from 'lucide-react'
import { gatewayBaseUrl } from '../productSurfaceConfig'
import { useAuthStore } from '../../stores/useAuthStore'
import { useChatStore } from '../../stores/useChatStore'
import { SettingsCardLayout } from '../../components/ui/SettingsCard'
import { openLastProjectIntegrationChat } from '../../utils/projectIntegrationNavigation'
import { openWorkspacePaneChatWithDraft } from '../../utils/workspacePaneChat'
import { useCompanyPageStore, type CompanyVaultView } from '../work/company/companyPageStore'
import { CompanyKeysPanel } from './CompanyKeysPanel'
import { GatewayFeedbackBoundary } from './gatewayConsoleShared'
import { GATEWAY_AUTH_REQUIRED_EVENT } from './gatewayAdminApi'
import { VaultReadOnlyContext } from './vaultReadOnly'

const GatewayServersPanel = lazy(() => import('./GatewayServersPanel').then(m => ({ default: m.GatewayServersPanel })))
const GatewayGroupsPanel = lazy(() => import('./GatewayGroupsPanel').then(m => ({ default: m.GatewayGroupsPanel })))
const GatewayUsersPanel = lazy(() => import('./GatewayUsersPanel').then(m => ({ default: m.GatewayUsersPanel })))
const GatewayAuditPanel = lazy(() => import('./GatewayAuditPanel').then(m => ({ default: m.GatewayAuditPanel })))
const GatewayConnectPanel = lazy(() => import('./GatewayConnectPanel').then(m => ({ default: m.GatewayConnectPanel })))

const VAULT_VIEWS: ReadonlyArray<{ id: CompanyVaultView; label: string; icon: LucideIcon }> = [
  { id: 'keys', label: 'Keys', icon: KeyRound },
  { id: 'mcps', label: 'MCPs', icon: Server },
  { id: 'access', label: 'Access', icon: ShieldCheck },
  { id: 'audit', label: 'Audit', icon: ScrollText },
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
 * Unified Organization › Vault tab (#8752).
 * Regular members see only Organization keys (no sub-navigation).
 * Administrators and Vault readers get a slim left navigation rail (collapsing to a flush
 * horizontal strip on narrow viewports) so Vault sub-sections never stack as boxy tabs under
 * the main Organization tab bar.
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
  const vaultEndpoint = useCompanyPageStore(state => state.vaultEndpoint)
  const setVaultEndpoint = useCompanyPageStore(state => state.setVaultEndpoint)
  const browseCatalog = useCompanyPageStore(state => state.vaultBrowseCatalog)
  const setBrowseCatalog = useCompanyPageStore(state => state.setVaultBrowseCatalog)
  const accessTab = useCompanyPageStore(state => state.vaultAccessTab)
  const setAccessTab = useCompanyPageStore(state => state.setVaultAccessTab)
  const closeCompany = useCompanyPageStore(state => state.setOpen)

  const [auditTab, setAuditTab] = useState<'logs' | 'analysis'>('logs')

  const activeView: CompanyVaultView = canManageVault ? vaultView : 'keys'
  const showEndpoint = canManageVault && vaultEndpoint
  const role = isAdmin ? 'admin' : canManageVault ? 'reader' : 'member'

  const lastLoggedRef = useRef('')
  useEffect(() => {
    const key = `${role}:${activeView}:${showEndpoint ? 1 : 0}:${browseCatalog ? 1 : 0}:${accessTab}:${auditTab}`
    if (lastLoggedRef.current === key) return
    lastLoggedRef.current = key
    console.info(
      `[VAULT] event=org_vault_view_changed role=${role} view=${activeView} endpoint=${showEndpoint} catalog=${browseCatalog} has_base=${Boolean(base)}`,
    )
  }, [role, activeView, showEndpoint, browseCatalog, accessTab, auditTab, base])

  useEffect(() => {
    if (!canManageVault) return
    const onAuthRequired = () => { void checkAuth() }
    window.addEventListener(GATEWAY_AUTH_REQUIRED_EVENT, onAuthRequired)
    return () => window.removeEventListener(GATEWAY_AUTH_REQUIRED_EVENT, onAuthRequired)
  }, [canManageVault, checkAuth])

  const addCustomServer = useCallback(async () => {
    try {
      const tabId = await openLastProjectIntegrationChat()
      closeCompany(false)
      await openWorkspacePaneChatWithDraft({
        tabId,
        message: 'Help me connect a custom MCP app in Vault. Ask for its name and URL, then guide setup in this chat.',
      })
    } catch (error) {
      useChatStore.getState().addToast(error instanceof Error ? error.message : 'Open a project chat to set up Vault.', 'error')
    }
  }, [closeCompany])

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

  const inlineTabClass = (active: boolean) =>
    `-mb-px inline-flex items-center gap-1.5 border-b-2 pb-2 text-xs font-medium transition-colors ${
      active
        ? 'border-primary text-foreground'
        : 'border-transparent text-muted-foreground hover:text-foreground'
    }`

  return (
    <VaultReadOnlyContext.Provider value={readOnly}>
      <div className="flex min-h-0 flex-1 flex-col md:flex-row" data-testid="organization-vault-tab">
        <nav
          aria-label="Vault sections"
          className="flex shrink-0 items-center gap-1 overflow-x-auto border-b border-border/60 px-3 py-2 md:w-44 md:flex-col md:items-stretch md:gap-0.5 md:overflow-x-visible md:border-b-0 md:border-r md:px-2.5 md:py-3"
        >
          {VAULT_VIEWS.map(({ id, label, icon: Icon }) => {
            const active = activeView === id && !showEndpoint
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
          <div aria-hidden="true" className="mx-1 h-4 w-px shrink-0 bg-border/60 md:mx-1.5 md:my-2 md:h-px md:w-auto" />
          <button
            type="button"
            aria-current={showEndpoint ? 'page' : undefined}
            onClick={() => setVaultEndpoint(!vaultEndpoint)}
            className={railItemClass(showEndpoint)}
          >
            <PlugZap aria-hidden="true" className="h-3.5 w-3.5 shrink-0 opacity-80" />
            <span>MCP endpoint</span>
          </button>
        </nav>

        <div className="min-h-0 min-w-0 flex-1 overflow-y-auto px-4 py-5 sm:px-7">
          {showEndpoint ? (
            <div className="mx-auto max-w-5xl" data-testid="org-vault-endpoint-drawer">
              <div className="mb-4">
                <h2 className="text-sm font-semibold">Vault MCP endpoint</h2>
                <p className="mt-0.5 text-xs text-muted-foreground">
                  Connect Claude Code, Codex, or another MCP client directly to your organization’s Vault.
                </p>
              </div>
              {base ? (
                <SettingsCardLayout unboxed>
                  <GatewayFeedbackBoundary>
                    <Suspense fallback={<Loading />}>
                      <GatewayConnectPanel base={base} />
                    </Suspense>
                  </GatewayFeedbackBoundary>
                </SettingsCardLayout>
              ) : (
                <MissingEndpoint />
              )}
            </div>
          ) : activeView === 'keys' ? (
            <CompanyKeysPanel />
          ) : activeView === 'mcps' ? (
            <div className="mx-auto max-w-5xl">
              {!base ? (
                <MissingEndpoint />
              ) : (
                <SettingsCardLayout unboxed>
                  <GatewayFeedbackBoundary>
                    {readOnly && (
                      <p role="status" className="mb-3 rounded-md border border-border/60 bg-muted/40 px-3 py-2 text-xs text-muted-foreground">
                        You can view Vault connections, keys, and audit logs here. Ask an administrator to connect or change MCP servers.
                      </p>
                    )}
                    {browseCatalog && (
                      <div className="mb-3 flex items-center gap-2">
                        <button
                          type="button"
                          onClick={() => setBrowseCatalog(false)}
                          className="inline-flex items-center gap-1.5 rounded-md border border-border bg-background px-2.5 py-1 text-xs font-medium hover:bg-muted"
                        >
                          <ArrowLeft aria-hidden="true" className="h-3.5 w-3.5" />
                          Back to connected
                        </button>
                      </div>
                    )}
                    <Suspense fallback={<Loading />}>
                      <GatewayServersPanel
                        base={base}
                        view={browseCatalog ? 'available' : 'connected'}
                        onConnected={() => setBrowseCatalog(false)}
                        onBrowse={() => setBrowseCatalog(true)}
                        onAddCustom={addCustomServer}
                      />
                    </Suspense>
                  </GatewayFeedbackBoundary>
                </SettingsCardLayout>
              )}
            </div>
          ) : activeView === 'access' ? (
            <div className="mx-auto max-w-5xl space-y-4">
              {!base ? (
                <MissingEndpoint />
              ) : (
                <>
                  <div role="radiogroup" aria-label="Access views" className="flex items-center gap-5 border-b border-border/60">
                    <button
                      type="button"
                      role="radio"
                      aria-checked={accessTab === 'groups'}
                      onClick={() => setAccessTab('groups')}
                      className={inlineTabClass(accessTab === 'groups')}
                    >
                      <UsersRound aria-hidden="true" className="h-3.5 w-3.5" />
                      Groups
                    </button>
                    <button
                      type="button"
                      role="radio"
                      aria-checked={accessTab === 'users'}
                      onClick={() => setAccessTab('users')}
                      className={inlineTabClass(accessTab === 'users')}
                    >
                      <UserRound aria-hidden="true" className="h-3.5 w-3.5" />
                      Users
                    </button>
                  </div>
                  <SettingsCardLayout unboxed>
                    <GatewayFeedbackBoundary>
                      <Suspense fallback={<Loading />}>
                        {accessTab === 'groups' ? (
                          <GatewayGroupsPanel base={base} />
                        ) : readOnly ? (
                          <p className="rounded-md border border-border/60 p-3 text-xs text-muted-foreground" role="status">
                            Accounts are managed by administrators. To see what one person can reach, ask in your project chat.
                          </p>
                        ) : (
                          <GatewayUsersPanel base={base} />
                        )}
                      </Suspense>
                    </GatewayFeedbackBoundary>
                  </SettingsCardLayout>
                </>
              )}
            </div>
          ) : (
            <div className="mx-auto max-w-5xl space-y-4">
              {!base ? (
                <MissingEndpoint />
              ) : (
                <>
                  <div role="radiogroup" aria-label="Audit views" className="flex items-center gap-5 border-b border-border/60">
                    <button
                      type="button"
                      role="radio"
                      aria-checked={auditTab === 'logs'}
                      onClick={() => setAuditTab('logs')}
                      className={inlineTabClass(auditTab === 'logs')}
                    >
                      <ScrollText aria-hidden="true" className="h-3.5 w-3.5" />
                      Logs
                    </button>
                    <button
                      type="button"
                      role="radio"
                      aria-checked={auditTab === 'analysis'}
                      onClick={() => setAuditTab('analysis')}
                      className={inlineTabClass(auditTab === 'analysis')}
                    >
                      <BarChart3 aria-hidden="true" className="h-3.5 w-3.5" />
                      Analysis
                    </button>
                  </div>
                  <SettingsCardLayout unboxed>
                    <GatewayFeedbackBoundary>
                      <Suspense fallback={<Loading />}>
                        <GatewayAuditPanel base={base} tab={auditTab} />
                      </Suspense>
                    </GatewayFeedbackBoundary>
                  </SettingsCardLayout>
                </>
              )}
            </div>
          )}
        </div>
      </div>
    </VaultReadOnlyContext.Provider>
  )
}
