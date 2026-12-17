import { lazy, Suspense, useCallback, useEffect, useRef, useState } from 'react'
import { ArrowLeft, BarChart3, PlugZap, ScrollText, UserRound, UsersRound, X } from 'lucide-react'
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

const VAULT_VIEWS: ReadonlyArray<readonly [CompanyVaultView, string]> = [
  ['keys', 'Keys'],
  ['mcps', 'MCPs'],
  ['access', 'Access'],
  ['audit', 'Audit'],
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
 * Regular members see only Organization keys (no sub-tab bar).
 * Administrators and Vault readers manage Keys, MCPs, Access, Audit and the Vault MCP endpoint
 * directly inside Organization without opening a separate Vault screen.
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

  return (
    <VaultReadOnlyContext.Provider value={readOnly}>
      <div className="flex min-h-0 flex-1 flex-col" data-testid="organization-vault-tab">
        <div className="mx-auto flex w-full max-w-6xl shrink-0 flex-wrap items-center justify-between gap-2 px-4 pt-3 sm:px-7">
          <span role="radiogroup" aria-label="Vault sections" className="inline-flex rounded-md bg-muted p-0.5 text-xs">
            {VAULT_VIEWS.map(([id, label]) => (
              <button
                key={id}
                type="button"
                role="radio"
                aria-checked={activeView === id && !showEndpoint}
                onClick={() => setVaultView(id)}
                className={`rounded px-2.5 py-1 font-medium transition-colors ${activeView === id && !showEndpoint ? 'bg-background text-foreground shadow-sm' : 'text-muted-foreground hover:text-foreground'}`}
              >
                {label}
              </button>
            ))}
          </span>
          <button
            type="button"
            aria-expanded={showEndpoint}
            onClick={() => setVaultEndpoint(!vaultEndpoint)}
            className={`inline-flex items-center gap-1.5 rounded-md border px-2.5 py-1 text-xs font-medium transition-colors ${showEndpoint ? 'border-primary bg-primary text-primary-foreground' : 'border-border bg-background text-foreground hover:bg-muted'}`}
          >
            <PlugZap aria-hidden="true" className="h-3.5 w-3.5" />
            MCP endpoint
          </button>
        </div>

        <div className="min-h-0 flex-1 overflow-y-auto px-4 py-5 sm:px-7">
          {showEndpoint && (
            <div className="mx-auto mb-5 max-w-6xl rounded-lg border border-border bg-card p-4" data-testid="org-vault-endpoint-drawer">
              <div className="mb-3 flex items-center justify-between gap-2">
                <div>
                  <h2 className="text-sm font-semibold">Vault MCP endpoint</h2>
                  <p className="text-xs text-muted-foreground">Connect Claude Code, Codex, or another MCP client directly to your organization’s Vault.</p>
                </div>
                <button
                  type="button"
                  aria-label="Close MCP endpoint"
                  onClick={() => setVaultEndpoint(false)}
                  className="inline-flex h-7 w-7 items-center justify-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground"
                >
                  <X aria-hidden="true" className="h-4 w-4" />
                </button>
              </div>
              {base ? (
                <GatewayFeedbackBoundary>
                  <Suspense fallback={<Loading />}>
                    <GatewayConnectPanel base={base} />
                  </Suspense>
                </GatewayFeedbackBoundary>
              ) : (
                <MissingEndpoint />
              )}
            </div>
          )}

          {activeView === 'keys' && <CompanyKeysPanel />}

          {activeView === 'mcps' && (
            <div className="mx-auto max-w-6xl">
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
          )}

          {activeView === 'access' && (
            <div className="mx-auto max-w-6xl space-y-4">
              {!base ? (
                <MissingEndpoint />
              ) : (
                <>
                  <div className="flex items-center justify-between gap-2">
                    <span role="radiogroup" aria-label="Access views" className="inline-flex rounded-md bg-muted p-0.5 text-xs">
                      <button
                        type="button"
                        role="radio"
                        aria-checked={accessTab === 'groups'}
                        onClick={() => setAccessTab('groups')}
                        className={`inline-flex items-center gap-1.5 rounded px-2.5 py-1 font-medium ${accessTab === 'groups' ? 'bg-background text-foreground shadow-sm' : 'text-muted-foreground hover:text-foreground'}`}
                      >
                        <UsersRound aria-hidden="true" className="h-3.5 w-3.5" />
                        Groups
                      </button>
                      <button
                        type="button"
                        role="radio"
                        aria-checked={accessTab === 'users'}
                        onClick={() => setAccessTab('users')}
                        className={`inline-flex items-center gap-1.5 rounded px-2.5 py-1 font-medium ${accessTab === 'users' ? 'bg-background text-foreground shadow-sm' : 'text-muted-foreground hover:text-foreground'}`}
                      >
                        <UserRound aria-hidden="true" className="h-3.5 w-3.5" />
                        Users
                      </button>
                    </span>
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
          )}

          {activeView === 'audit' && (
            <div className="mx-auto max-w-6xl space-y-4">
              {!base ? (
                <MissingEndpoint />
              ) : (
                <>
                  <div className="flex items-center justify-between gap-2">
                    <span role="radiogroup" aria-label="Audit views" className="inline-flex rounded-md bg-muted p-0.5 text-xs">
                      <button
                        type="button"
                        role="radio"
                        aria-checked={auditTab === 'logs'}
                        onClick={() => setAuditTab('logs')}
                        className={`inline-flex items-center gap-1.5 rounded px-2.5 py-1 font-medium ${auditTab === 'logs' ? 'bg-background text-foreground shadow-sm' : 'text-muted-foreground hover:text-foreground'}`}
                      >
                        <ScrollText aria-hidden="true" className="h-3.5 w-3.5" />
                        Logs
                      </button>
                      <button
                        type="button"
                        role="radio"
                        aria-checked={auditTab === 'analysis'}
                        onClick={() => setAuditTab('analysis')}
                        className={`inline-flex items-center gap-1.5 rounded px-2.5 py-1 font-medium ${auditTab === 'analysis' ? 'bg-background text-foreground shadow-sm' : 'text-muted-foreground hover:text-foreground'}`}
                      >
                        <BarChart3 aria-hidden="true" className="h-3.5 w-3.5" />
                        Analysis
                      </button>
                    </span>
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
