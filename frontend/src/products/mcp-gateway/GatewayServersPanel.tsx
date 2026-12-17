import { useVaultSetupDraft } from '../../components/integrations/useVaultSetupDraft'
import { useEffect, useMemo, useRef, useState } from 'react'
import { CheckCircle2, KeyRound, Lock, Plus, RefreshCw, Search, Trash2, UserCheck, X } from 'lucide-react'
import { Button } from '../../components/ui/Button'
import { Input } from '../../components/ui/Input'
import ConfirmationDialog from '../../components/ui/ConfirmationDialog'
import ConnectionIcon from '../../components/connectors/ConnectionIcon'
import { brandSlugFor } from '../../components/connectors/brandSlug'
import { McpConnectionsPanel, type McpConnectionRow, type McpCatalogRow } from '../../components/integrations/McpConnectionsPanel'
import { McpNamedConnectionForm } from '../../components/integrations/McpConnectionForms'
import { descriptionFor, groupFor } from '../../components/connectors/catalog'
import { companyAppsApi, type AdminCatalogApp, type AdminCompanyApp, type AdminCompanyApps } from '../../api/companyApps'
import { useCompanyPageStore } from '../work/company/companyPageStore'
import { useMCPStore } from '../../stores/useMCPStore'
import {
  approveTool,
  getCompanyMCPAccess,
  listCatalog,
  listConnectors,
  listTools,
  syncConnector,
  updateCompanyMCPAccess,
  type CompanyMCPAccessItem,
  type CompanyMCPAccessView,
  type GatewayConnector,
  type GatewayTool,
} from './gatewayAdminApi'
import { gatewayErrorMessage, mergeServerRows, plural, useAttempt, useGatewayLoader, type ServerRow } from './gatewayConsoleUtils'
import { GatewayToolReviewActions } from './GatewayToolReviewActions'
import { OrgAppOAuthSetupForm, OrgMcpAccessEditor } from './OrgMcpEditors'
import { useVaultReadOnly } from './vaultReadOnly'

function displayName(row: ServerRow): string {
  return row.agentworks?.name ?? row.catalogMatch?.Name ?? row.gateway[0]?.Label ?? row.name
}

function gatewayStatusDot(status: string): string {
  if (status === 'active') return 'bg-emerald-500'
  if (status === 'quarantined') return 'bg-red-500'
  if (status === 'authentication_required') return 'bg-amber-500'
  return 'bg-muted-foreground'
}

type AuthModeFilter = 'all' | 'each' | 'shared'

interface OrgMcpEntry {
  id: string
  name: string
  provider: string
  mode: 'each' | 'shared'
  statusLabel: string
  statusDot: string
  audienceScoped: boolean
  audienceLabel?: string
  readOnlyGrant?: boolean
  linkedKey?: string
  connector?: GatewayConnector
  accessItem?: CompanyMCPAccessItem
  switchCandidate?: AdminCatalogApp
  companyApp?: AdminCompanyApp
}

export function GatewayServersPanel({ base, standalone = false, view = 'connected', onConnected, onBrowse, onAddCustom, revision }: {
  base: string
  standalone?: boolean
  view?: 'connected' | 'available'
  onConnected?: () => void
  onBrowse?: () => void
  onAddCustom?: () => Promise<void>
  revision?: string
  chatSessionId?: string
}) {
  const readOnly = useVaultReadOnly()
  const setup = useVaultSetupDraft()
  const teamFilter = useCompanyPageStore(state => state.teamFilter)
  const [attempt, bump] = useAttempt()
  const { data, loading, error } = useGatewayLoader(async () => {
    const [connectors, catalog, tools, mcpAccess, companyApps] = await Promise.all([
      listConnectors(base),
      listCatalog(base),
      standalone ? listTools(base) : Promise.resolve({ tools: [] as GatewayTool[], access: [] }),
      standalone ? Promise.resolve<CompanyMCPAccessView | null>(null) : getCompanyMCPAccess().catch(() => null),
      standalone ? Promise.resolve<AdminCompanyApps | null>(null) : companyAppsApi.adminList().catch(() => null),
    ])
    return {
      connectors: connectors.connectors,
      providers: catalog.providers,
      tools: tools.tools,
      access: new Map((tools.access ?? []).map(row => [row.public_name, row])),
      mcpAccess,
      companyApps,
    }
  }, attempt)
  const toolList = useMCPStore((state) => state.toolList)
  const refreshTools = useMCPStore((state) => state.refreshTools)
  const agentWorksError = useMCPStore((state) => state.toolsError)

  useEffect(() => {
    if (!standalone) void refreshTools()
  }, [refreshTools, standalone])

  const [query, setQuery] = useState('')
  const [modeFilter, setModeFilter] = useState<AuthModeFilter>('all')
  const [namingKey, setNamingKey] = useState<string | null>(null)
  const [catalogAddMode, setCatalogAddMode] = useState<'each' | 'shared'>('each')
  const [catalogLinkedKey, setCatalogLinkedKey] = useState('')
  const [addingKey, setAddingKey] = useState<string | null>(null)
  const [syncing, setSyncing] = useState<string | null>(null)
  const [approving, setApproving] = useState<string | null>(null)
  const [deleting, setDeleting] = useState<GatewayConnector | null>(null)
  const [removingApp, setRemovingApp] = useState<string | null>(null)
  const [deleteBusy, setDeleteBusy] = useState(false)
  const [actionError, setActionError] = useState<string | null>(null)
  const [actionNotice, setActionNotice] = useState<string | null>(null)
  const [chatRequestBusy, setChatRequestBusy] = useState(false)

  // Shared editor state for both gateway shared connectors ("mcp:<id>") and per-person org apps ("app:<name>")
  const [editingAccessKey, setEditingAccessKey] = useState<string | null>(null)
  const [accessMode, setAccessMode] = useState<'organization' | 'scoped'>('organization')
  const [accessTeams, setAccessTeams] = useState<string[]>([])
  const [accessUsers, setAccessUsers] = useState<string[]>([])
  const [accessReadOnly, setAccessReadOnly] = useState(false)
  const [accessLinkedKey, setAccessLinkedKey] = useState('')
  const [savingAccess, setSavingAccess] = useState(false)
  const [oauthSetupApp, setOauthSetupApp] = useState<string | null>(null)

  function openConnectorAccessEditor(connectorId: string, item?: CompanyMCPAccessItem) {
    setActionError(null)
    setOauthSetupApp(null)
    const key = `mcp:${connectorId}`
    if (editingAccessKey === key) {
      setEditingAccessKey(null)
      return
    }
    setEditingAccessKey(key)
    setAccessMode(item?.access === 'scoped' ? 'scoped' : 'organization')
    setAccessTeams((item?.allowed_teams ?? []).map(t => t.id))
    setAccessUsers((item?.allowed_users ?? []).map(u => u.id))
    setAccessReadOnly(item?.read_only === true)
    setAccessLinkedKey(item?.linked_key ?? '')
  }

  function openAppAccessEditor(app: AdminCompanyApp) {
    setActionError(null)
    setOauthSetupApp(null)
    const key = `app:${app.name}`
    if (editingAccessKey === key) {
      setEditingAccessKey(null)
      return
    }
    setEditingAccessKey(key)
    setAccessMode(app.access === 'scoped' ? 'scoped' : 'organization')
    setAccessTeams((app.allowed_teams ?? []).map(t => t.id))
    setAccessUsers((app.allowed_users ?? []).map(u => u.id))
    setAccessReadOnly(false)
    setAccessLinkedKey(app.linked_key ?? '')
  }

  async function saveConnectorAccess(connectorId: string) {
    setSavingAccess(true)
    setActionError(null)
    try {
      await updateCompanyMCPAccess(connectorId, {
        access: accessMode,
        allowed_teams: accessMode === 'scoped' ? accessTeams : [],
        allowed_users: accessMode === 'scoped' ? accessUsers : [],
        read_only: accessReadOnly,
        linked_key: accessLinkedKey,
      })
      setEditingAccessKey(null)
      setActionNotice('Access settings saved.')
      bump()
    } catch (err: unknown) {
      setActionError(gatewayErrorMessage(err))
    } finally {
      setSavingAccess(false)
    }
  }

  async function saveAppAccess(appName: string) {
    setSavingAccess(true)
    setActionError(null)
    try {
      await companyAppsApi.add(appName, {
        signs_in: 'each',
        access: accessMode,
        allowed_teams: accessMode === 'scoped' ? accessTeams : [],
        allowed_users: accessMode === 'scoped' ? accessUsers : [],
        linked_key: accessLinkedKey,
      })
      setEditingAccessKey(null)
      setActionNotice(`${appName} access settings saved.`)
      bump()
    } catch (err: unknown) {
      setActionError(gatewayErrorMessage(err))
    } finally {
      setSavingAccess(false)
    }
  }

  async function enablePerPersonApp(appName: string, needsCompanyApp: boolean, linkedKey: string) {
    setAddingKey(appName.toLowerCase())
    setActionError(null)
    setActionNotice(null)
    try {
      await companyAppsApi.add(appName, {
        signs_in: 'each',
        access: 'organization',
        linked_key: linkedKey,
      })
      setNamingKey(null)
      setCatalogLinkedKey('')
      setActionNotice(
        needsCompanyApp
          ? `${appName} enabled (Each signs in). Set up its OAuth app below so people can connect.`
          : `${appName} enabled (Each signs in). People can now connect their own account in projects.`,
      )
      if (needsCompanyApp) setOauthSetupApp(appName)
      bump()
      onConnected?.()
    } catch (err: unknown) {
      setActionError(gatewayErrorMessage(err))
    } finally {
      setAddingKey(null)
    }
  }

  const lastRevision = useRef(revision)
  useEffect(() => {
    if (revision && revision !== lastRevision.current) {
      lastRevision.current = revision
      bump()
    }
  }, [revision, bump])

  async function requestCustomServer() {
    if (!onAddCustom) return
    setChatRequestBusy(true)
    setActionError(null)
    try { await onAddCustom() }
    catch (err) { setActionError(gatewayErrorMessage(err)) }
    finally { setChatRequestBusy(false) }
  }

  // Organization › Vault › MCPs only shows shared organization connectors (VaultID === "");
  // personal / project-vault connectors belong to individual users and stay hidden here (#8818).
  const orgConnectors = useMemo(() => {
    const all = data?.connectors ?? []
    return standalone ? all : all.filter(c => !c.VaultID)
  }, [data, standalone])

  const rows = useMemo(() => {
    if (!data) return []
    return mergeServerRows([], orgConnectors, data.providers)
  }, [data, orgConnectors, toolList, standalone])

  const toolsByConnector = useMemo(() => {
    const byId = new Map<string, GatewayTool[]>()
    for (const t of data?.tools ?? []) {
      const list = byId.get(t.ConnectorID) ?? []
      list.push(t)
      byId.set(t.ConnectorID, list)
    }
    for (const list of byId.values()) list.sort((a, b) => a.PublicName.localeCompare(b.PublicName))
    return byId
  }, [data])

  async function onAddToGateway(row: ServerRow, label: string) {
    if (!row.catalogMatch) return
    setAddingKey(row.key)
    setActionError(null)
    try {
      await setup.open(`Connect ${row.catalogMatch.Name} in Vault with account label ${label}. Use manage_vault_access connect_server, guide required credentials in chat, return a real sign-in link and verify discovery. Preserve existing accounts and grants.`)
      setNamingKey(null)
      bump()
      if (row.catalogMatch.OAuth && !standalone) void refreshTools()
      onConnected?.()
    } catch (err: unknown) {
      setActionError(gatewayErrorMessage(err))
    } finally {
      setAddingKey(null)
    }
  }

  async function onSync(id: string) {
    setSyncing(id)
    setActionError(null)
    try {
      await syncConnector(base, id)
      bump()
    } catch (err: unknown) {
      setActionError(gatewayErrorMessage(err))
    } finally {
      setSyncing(null)
    }
  }

  async function onApprove(tool: GatewayTool) {
    setApproving(tool.PublicName)
    setActionError(null)
    try {
      await approveTool(base, tool)
      bump()
    } catch (err: unknown) {
      setActionError(gatewayErrorMessage(err))
    } finally {
      setApproving(null)
    }
  }

  async function onDelete() {
    if (!deleting) return
    setDeleteBusy(true)
    try {
      await setup.open(`Disconnect Vault connection ${deleting.ID} because I want to remove it. Use the existing Vault tools and preserve unrelated accounts and permissions.`)
      setDeleting(null)
      bump()
    } catch (err: unknown) {
      setActionError(gatewayErrorMessage(err))
      setDeleting(null)
    } finally {
      setDeleteBusy(false)
    }
  }

  async function onRemoveCompanyApp() {
    if (!removingApp) return
    setDeleteBusy(true)
    setActionError(null)
    try {
      await companyAppsApi.remove(removingApp)
      setActionNotice(`${removingApp} removed from organization MCPs. Accounts people already connected keep working.`)
      if (oauthSetupApp === removingApp) setOauthSetupApp(null)
      if (editingAccessKey === `app:${removingApp}`) setEditingAccessKey(null)
      setRemovingApp(null)
      bump()
    } catch (err: unknown) {
      setActionError(gatewayErrorMessage(err))
      setRemovingApp(null)
    } finally {
      setDeleteBusy(false)
    }
  }

  const mcpAccessView = data?.mcpAccess ?? null
  const companyAppsView = data?.companyApps ?? null
  const availableTeams = mcpAccessView?.available_teams?.length ? mcpAccessView.available_teams : (companyAppsView?.available_teams ?? [])
  const availableUsers = mcpAccessView?.available_users?.length ? mcpAccessView.available_users : (companyAppsView?.available_users ?? [])
  const availableKeys = useMemo(() => {
    const keys = new Set<string>([
      ...(mcpAccessView?.available_keys ?? []),
      ...(companyAppsView?.available_keys ?? []),
    ])
    return Array.from(keys).sort((a, b) => a.localeCompare(b))
  }, [mcpAccessView, companyAppsView])

  const companyAppCatalogByLower = useMemo(() => {
    const map = new Map<string, AdminCatalogApp>()
    for (const item of companyAppsView?.catalog ?? []) {
      map.set(item.name.toLowerCase(), item)
    }
    return map
  }, [companyAppsView])

  const orgEntries: OrgMcpEntry[] = useMemo(() => {
    if (standalone) return []
    const list: OrgMcpEntry[] = []

    for (const row of rows) {
      for (const c of row.gateway) {
        const accessItem = mcpAccessView?.items?.[c.ID]
        if (teamFilter) {
          const matchesTeam = !accessItem || accessItem.access === 'organization' || (accessItem.allowed_teams ?? []).some(t => t.id === teamFilter.id)
          if (!matchesTeam) continue
        }
        const name = c.Label || displayName(row)
        const providerName = row.catalogMatch?.Name ?? c.Provider
        list.push({
          id: c.ID,
          name,
          provider: providerName,
          mode: 'shared',
          statusLabel:
            c.Status === 'active'
              ? 'Connected'
              : c.Status === 'disabled'
                ? 'Disabled'
                : c.Status === 'quarantined'
                  ? 'Needs review'
                  : c.Status === 'authentication_required'
                    ? 'Sign-in required'
                    : c.Status,
          statusDot: gatewayStatusDot(c.Status),
          audienceScoped: accessItem?.access === 'scoped',
          audienceLabel: accessItem?.audience_label,
          readOnlyGrant: accessItem?.read_only === true,
          linkedKey: accessItem?.linked_key,
          connector: c,
          accessItem,
          switchCandidate: companyAppCatalogByLower.get(providerName.toLowerCase()),
        })
      }
    }

    if (companyAppsView) {
      for (const app of companyAppsView.apps) {
        if (app.signs_in === 'company' && app.vault_kind === 'mcp') continue
        if (teamFilter) {
          const matchesTeam = app.access !== 'scoped' || (app.allowed_teams ?? []).some(t => t.id === teamFilter.id)
          if (!matchesTeam) continue
        }
        const isSharedKey = app.signs_in === 'company'
        const needsOAuth = !isSharedKey && app.needs_company_app && !app.ready
        list.push({
          id: `company-app:${app.name}`,
          name: app.name,
          provider: app.name,
          mode: isSharedKey ? 'shared' : 'each',
          statusLabel: isSharedKey
            ? 'Shared key'
            : !app.in_catalog
              ? 'Unavailable'
              : needsOAuth
                ? 'Needs OAuth app'
                : 'Ready',
          statusDot: isSharedKey
            ? 'bg-emerald-500'
            : !app.in_catalog
              ? 'bg-muted-foreground'
              : needsOAuth
                ? 'bg-amber-500'
                : 'bg-emerald-500',
          audienceScoped: app.access === 'scoped',
          audienceLabel: app.audience_label || 'Everyone',
          linkedKey: app.linked_key,
          companyApp: app,
        })
      }
    }

    return list.sort((a, b) => a.name.localeCompare(b.name))
  }, [standalone, rows, mcpAccessView, companyAppsView, teamFilter, companyAppCatalogByLower])

  const catalog: McpCatalogRow[] = useMemo(() => {
    const gatewayItems = rows.filter(row => row.catalogMatch)
    const seenLower = new Set<string>()
    const result: McpCatalogRow[] = []

    const renderOrgCatalogForm = (name: string, key: string, gatewayRow?: ServerRow, perPersonEntry?: AdminCatalogApp) => {
      const canEach = Boolean(perPersonEntry)
      const canShared = Boolean(gatewayRow?.catalogMatch)
      const effectiveMode = catalogAddMode === 'each' && canEach ? 'each' : canShared ? 'shared' : 'each'
      return (
        <div className="space-y-3 rounded-lg border border-border bg-muted/25 p-3" data-testid={`org-catalog-add-${key}`}>
          {canEach && canShared && (
            <div className="inline-flex rounded-md bg-muted p-0.5 text-xs">
              <button
                type="button"
                onClick={() => setCatalogAddMode('each')}
                className={`rounded px-2.5 py-1 font-medium ${effectiveMode === 'each' ? 'bg-background text-foreground shadow-sm' : 'text-muted-foreground hover:text-foreground'}`}
              >
                Each person signs in
              </button>
              <button
                type="button"
                onClick={() => setCatalogAddMode('shared')}
                className={`rounded px-2.5 py-1 font-medium ${effectiveMode === 'shared' ? 'bg-background text-foreground shadow-sm' : 'text-muted-foreground hover:text-foreground'}`}
              >
                Shared organization account
              </button>
            </div>
          )}

          {effectiveMode === 'each' && perPersonEntry ? (
            <div className="space-y-2.5">
              <p className="text-xs text-muted-foreground">
                Each person connects their own {name} account with 1 click in their projects.
                {perPersonEntry.needs_company_app ? ' Requires a one-time OAuth app setup.' : ''}
              </p>
              {availableKeys.length > 0 && (
                <div>
                  <label className="mb-1 block text-[11px] font-medium text-muted-foreground" htmlFor={`catalog-key-${key}`}>
                    Linked Vault key (optional)
                  </label>
                  <select
                    id={`catalog-key-${key}`}
                    aria-label={`Linked Vault key for ${name}`}
                    value={catalogLinkedKey}
                    onChange={e => setCatalogLinkedKey(e.target.value)}
                    className="h-8 w-full max-w-xs rounded-md border border-input bg-background px-2 text-xs"
                  >
                    <option value="">None — no key linked</option>
                    {availableKeys.map(k => (
                      <option key={k} value={k}>
                        {k}
                      </option>
                    ))}
                  </select>
                </div>
              )}
              <div className="flex flex-wrap items-center gap-2">
                <Button
                  size="sm"
                  disabled={addingKey === name.toLowerCase()}
                  onClick={() => void enablePerPersonApp(perPersonEntry.name, perPersonEntry.needs_company_app, catalogLinkedKey)}
                >
                  {addingKey === name.toLowerCase() ? 'Enabling…' : `Enable ${name}`}
                </Button>
                <Button size="sm" variant="ghost" onClick={() => setNamingKey(null)}>
                  Cancel
                </Button>
              </div>
            </div>
          ) : gatewayRow?.catalogMatch ? (
            <div className="space-y-2">
              <p className="text-xs text-muted-foreground">
                Connect one shared organization account in Vault. You can scope it to Everyone or specific teams &amp; people afterward.
              </p>
              <McpNamedConnectionForm
                provider={gatewayRow.catalogMatch.Name}
                busy={addingKey === gatewayRow.key}
                cancel={() => setNamingKey(null)}
                submit={label => onAddToGateway(gatewayRow, label)}
              />
            </div>
          ) : null}
        </div>
      )
    }

    for (const row of gatewayItems) {
      const name = row.catalogMatch!.Name
      const lower = name.toLowerCase()
      seenLower.add(lower)
      const perPersonEntry = !standalone ? companyAppCatalogByLower.get(lower) : undefined
      result.push({
        id: row.key,
        name,
        description: descriptionFor(name),
        category: groupFor(name),
        testId: `gateway-add-${row.key}`,
        connect:
          namingKey === row.key
            ? undefined
            : {
                label: standalone ? 'Add connection' : 'Add MCP',
                disabled: addingKey === row.key || addingKey === lower,
                run: () => {
                  setCatalogAddMode(perPersonEntry ? 'each' : 'shared')
                  setCatalogLinkedKey('')
                  setNamingKey(row.key)
                },
              },
        details:
          namingKey === row.key
            ? standalone
              ? (
                  <McpNamedConnectionForm
                    provider={name}
                    busy={addingKey === row.key}
                    cancel={() => setNamingKey(null)}
                    submit={label => onAddToGateway(row, label)}
                  />
                )
              : renderOrgCatalogForm(name, row.key, row, perPersonEntry)
            : undefined,
      })
    }

    if (!standalone && companyAppsView) {
      for (const app of companyAppsView.catalog) {
        const lower = app.name.toLowerCase()
        if (seenLower.has(lower)) continue
        seenLower.add(lower)
        const key = `company-catalog:${lower}`
        result.push({
          id: key,
          name: app.name,
          description: descriptionFor(app.name) || (app.needs_company_app ? 'Each person signs in · requires OAuth app' : 'Each person signs in'),
          category: groupFor(app.name),
          testId: `gateway-add-${lower}`,
          connect:
            namingKey === key
              ? undefined
              : {
                  label: 'Add MCP',
                  disabled: addingKey === lower,
                  run: () => {
                    setCatalogAddMode('each')
                    setCatalogLinkedKey('')
                    setNamingKey(key)
                  },
                },
          details: namingKey === key ? renderOrgCatalogForm(app.name, key, undefined, app) : undefined,
        })
      }
    }

    return result
  }, [rows, standalone, companyAppsView, companyAppCatalogByLower, namingKey, addingKey, catalogAddMode, catalogLinkedKey, availableKeys])

  const confirmDialogs = (
    <>
      <ConfirmationDialog
        isOpen={deleting !== null}
        onClose={() => setDeleting(null)}
        onConfirm={() => void onDelete()}
        title="Remove MCP"
        message={`Disconnect "${deleting?.Label || deleting?.Provider}" from Organization Vault? Its access settings will be removed.`}
        confirmText="Remove"
        loadingText="Removing…"
        isLoading={deleteBusy}
      />
      <ConfirmationDialog
        isOpen={removingApp !== null}
        onClose={() => setRemovingApp(null)}
        onConfirm={() => void onRemoveCompanyApp()}
        title={`Remove ${removingApp ?? ''} from organization MCPs?`}
        message="It stops showing in projects’ Connections lists. Accounts people already connected keep working."
        confirmText="Remove"
        loadingText="Removing…"
        isLoading={deleteBusy}
      />
    </>
  )

  // Organization › Vault › MCPs (connected view): simplified card list matching Organization › Vault › Keys.
  // No tool browser, no Refresh tool list, no per-row Manage in chat menu, no Sort dropdown, no stacked bars.
  if (!standalone && view === 'connected') {
    const eachCount = orgEntries.filter(e => e.mode === 'each').length
    const sharedCount = orgEntries.filter(e => e.mode === 'shared').length
    const showModePills = eachCount > 0 && sharedCount > 0
    const q = query.trim().toLowerCase()
    const visible = orgEntries.filter(entry => {
      if (showModePills && modeFilter !== 'all' && entry.mode !== modeFilter) return false
      if (!q) return true
      return `${entry.name} ${entry.provider} ${entry.audienceLabel || ''} ${entry.linkedKey || ''}`.toLowerCase().includes(q)
    })

    return (
      <section className="space-y-4" aria-label="Organization MCPs" data-testid="organization-mcps-panel">
        {actionNotice && (
          <div
            role="status"
            className="flex items-center justify-between gap-2 rounded-md border border-emerald-500/30 bg-emerald-500/10 px-3 py-2 text-xs text-emerald-700 dark:text-emerald-300"
          >
            <span className="flex items-center gap-2">
              <CheckCircle2 aria-hidden="true" className="h-3.5 w-3.5 shrink-0" />
              {actionNotice}
            </span>
            <button
              type="button"
              aria-label="Dismiss status"
              className="p-0.5 opacity-70 hover:opacity-100"
              onClick={() => setActionNotice(null)}
            >
              <X className="h-3.5 w-3.5" />
            </button>
          </div>
        )}

        <div className="flex flex-wrap items-center gap-2">
          <h2 className="flex-1 text-base font-semibold">Organization MCPs</h2>
          {!readOnly && onBrowse && (
            <Button size="sm" onClick={onBrowse}>
              <Plus aria-hidden="true" className="mr-1.5 h-3.5 w-3.5" />
              Add MCP
            </Button>
          )}
        </div>

        <p className="text-sm text-muted-foreground">
          MCPs available across your organization. Choose per-person or shared sign-in, scope access, or link a Vault key.
        </p>

        {(error || actionError || setup.error || agentWorksError) && (
          <div role="alert" className="flex flex-wrap items-center gap-2 rounded-md border border-destructive/40 bg-destructive/10 px-3 py-2 text-xs text-destructive">
            <span>{actionError || setup.error || error || agentWorksError}</span>
            <Button variant="ghost" size="xs" onClick={bump}>
              Retry
            </Button>
          </div>
        )}

        {loading && !data ? (
          <p role="status" className="text-xs text-muted-foreground">
            Loading organization MCPs…
          </p>
        ) : orgEntries.length === 0 ? (
          <div className="rounded-lg border border-dashed border-border p-8 text-center">
            <p className="text-sm font-medium">No organization MCPs yet</p>
            <p className="mt-1 text-xs text-muted-foreground">
              Add an MCP like Notion, Dropbox, Linear, Sentry, or a custom server for your organization.
            </p>
            {!readOnly && onBrowse && (
              <Button size="sm" className="mt-3" onClick={onBrowse}>
                <Plus aria-hidden="true" className="mr-1.5 h-3.5 w-3.5" />
                Add MCP
              </Button>
            )}
          </div>
        ) : (
          <>
            <div className="flex flex-wrap items-center gap-2">
              <span className="relative min-w-44 flex-1 sm:max-w-xs">
                <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" aria-hidden />
                <Input
                  aria-label="Search MCPs"
                  placeholder="Search MCPs…"
                  value={query}
                  onChange={event => setQuery(event.target.value)}
                  className="pl-8"
                  data-testid="gateway-servers-search"
                />
              </span>
              {showModePills && (
                <div className="flex flex-wrap items-center gap-1" role="group" aria-label="Filter by sign-in mode">
                  {(
                    [
                      { id: 'all', label: `All · ${orgEntries.length}` },
                      { id: 'each', label: `Each signs in · ${eachCount}` },
                      { id: 'shared', label: `Shared · ${sharedCount}` },
                    ] as const
                  ).map(pill => (
                    <button
                      key={pill.id}
                      type="button"
                      aria-pressed={modeFilter === pill.id}
                      onClick={() => setModeFilter(pill.id)}
                      className={`rounded-full border px-2.5 py-1 text-xs font-medium transition-colors ${
                        modeFilter === pill.id
                          ? 'border-primary bg-primary/10 text-primary'
                          : 'border-border bg-background text-muted-foreground hover:text-foreground'
                      }`}
                    >
                      {pill.label}
                    </button>
                  ))}
                </div>
              )}
              <Button size="icon" variant="ghost" className="ml-auto h-7 w-7" aria-label="Refresh MCPs" disabled={loading} onClick={bump}>
                <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
              </Button>
            </div>

            <div className="divide-y divide-border rounded-lg border border-border bg-card">
              {visible.length === 0 ? (
                <p className="p-6 text-center text-xs text-muted-foreground">No organization MCPs match “{query}”.</p>
              ) : (
                visible.map(entry => {
                  const isConnector = Boolean(entry.connector)
                  const isApp = Boolean(entry.companyApp)
                  const isSharedKey = entry.companyApp?.signs_in === 'company'
                  const canEditAccess =
                    !readOnly &&
                    ((isConnector && mcpAccessView?.admin === true) || (isApp && !isSharedKey))
                  const isEditingAccess = isConnector
                    ? editingAccessKey === `mcp:${entry.connector!.ID}`
                    : isApp
                      ? editingAccessKey === `app:${entry.companyApp!.name}`
                      : false
                  const needsOAuth =
                    !readOnly && isApp && !isSharedKey && entry.companyApp!.needs_company_app && !!entry.companyApp!.app_key && !entry.companyApp!.ready
                  const canEditOAuth =
                    !readOnly && isApp && !isSharedKey && entry.companyApp!.needs_company_app && !!entry.companyApp!.app_key
                  const isEditingOAuth = isApp && oauthSetupApp === entry.companyApp!.name
                  const needsSignIn = !readOnly && isConnector && entry.connector!.Status === 'authentication_required'
                  const showProviderSub = entry.provider && entry.provider.toLowerCase() !== entry.name.toLowerCase()

                  return (
                    <div key={entry.id} data-testid={`org-mcp-${entry.id}`} aria-label={`${entry.name} server`}>
                      <div className="flex flex-wrap items-center gap-3 px-3.5 py-3">
                        <ConnectionIcon icon={brandSlugFor(entry.provider || entry.name)} name={entry.name} size="xs" />

                        <div className="min-w-[160px] flex-1">
                          <div className="flex flex-wrap items-center gap-2">
                            <span className="break-words text-sm font-semibold text-foreground">{entry.name}</span>
                            <span
                              className={`inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-[11px] font-medium ${
                                entry.mode === 'each'
                                  ? 'bg-amber-500/10 text-amber-700 dark:text-amber-300'
                                  : 'bg-sky-500/10 text-sky-700 dark:text-sky-300'
                              }`}
                            >
                              {entry.mode === 'each' && <UserCheck aria-hidden="true" className="h-3 w-3 opacity-80" />}
                              {entry.mode === 'each' ? 'Each signs in' : 'Shared'}
                            </span>
                            {entry.audienceLabel && (
                              entry.audienceScoped ? (
                                <span className="inline-flex items-center gap-1 rounded-full border border-primary/40 bg-primary/10 px-2 py-0.5 text-[11px] font-medium text-primary">
                                  <Lock aria-hidden="true" className="h-2.5 w-2.5" />
                                  {entry.audienceLabel}
                                  {entry.readOnlyGrant ? ' · Read-only' : ''}
                                </span>
                              ) : (
                                <span className="rounded-full border border-border bg-muted px-2 py-0.5 text-[11px] text-muted-foreground">
                                  {entry.audienceLabel}
                                  {entry.readOnlyGrant ? ' · Read-only' : ''}
                                </span>
                              )
                            )}
                            {entry.linkedKey && (
                              <span className="inline-flex items-center gap-1 rounded-full bg-violet-500/10 px-2 py-0.5 text-[11px] font-medium text-violet-700 dark:text-violet-300">
                                <KeyRound aria-hidden="true" className="h-3 w-3 opacity-80" />
                                Key: {entry.linkedKey}
                              </span>
                            )}
                          </div>
                          <div className="mt-0.5 flex flex-wrap items-center gap-1.5 text-xs text-muted-foreground">
                            <span className="inline-flex items-center gap-1.5">
                              <span className={`h-1.5 w-1.5 shrink-0 rounded-full ${entry.statusDot}`} aria-hidden />
                              {entry.statusLabel}
                            </span>
                            {showProviderSub && (
                              <>
                                <span aria-hidden>·</span>
                                <span>{entry.provider}</span>
                              </>
                            )}
                          </div>
                        </div>

                        <div className="flex flex-wrap items-center gap-1.5">
                          {needsSignIn && (
                            <Button
                              size="xs"
                              onClick={() =>
                                void setup.open(
                                  `Finish Vault sign-in for connection ${entry.connector!.ID}. Guide OAuth app setup in chat if needed and return the real provider link.`,
                                )
                              }
                            >
                              Finish setup
                            </Button>
                          )}
                          {canEditOAuth && (
                            <Button
                              size="xs"
                              variant={needsOAuth || isEditingOAuth ? 'default' : 'outline'}
                              onClick={() => {
                                setEditingAccessKey(null)
                                setOauthSetupApp(cur => (cur === entry.companyApp!.name ? null : entry.companyApp!.name))
                              }}
                            >
                              {needsOAuth ? 'Set up OAuth' : 'OAuth app'}
                            </Button>
                          )}
                          {canEditAccess && (
                            <Button
                              size="xs"
                              variant={isEditingAccess ? 'default' : 'outline'}
                              onClick={() =>
                                isConnector
                                  ? openConnectorAccessEditor(entry.connector!.ID, entry.accessItem)
                                  : openAppAccessEditor(entry.companyApp!)
                              }
                            >
                              Access
                            </Button>
                          )}
                          {!readOnly && (
                            <Button
                              size="xs"
                              variant="ghost"
                              aria-label={`Remove ${entry.name}`}
                              className="text-muted-foreground hover:text-destructive"
                              onClick={() => (isConnector ? setDeleting(entry.connector!) : setRemovingApp(entry.companyApp!.name))}
                            >
                              <Trash2 className="h-3.5 w-3.5" />
                            </Button>
                          )}
                        </div>
                      </div>

                      {isEditingOAuth && entry.companyApp?.app_key && (
                        <div className="border-t border-border px-3.5 pb-3.5">
                          <OrgAppOAuthSetupForm
                            name={entry.companyApp.name}
                            appKey={entry.companyApp.app_key}
                            configured={entry.companyApp.ready}
                            redirectURI={companyAppsView?.redirect_uri || ''}
                            onSaved={async () => {
                              setOauthSetupApp(null)
                              setActionNotice(`${entry.companyApp!.name} OAuth app saved.`)
                              bump()
                            }}
                            onCancel={() => setOauthSetupApp(null)}
                          />
                        </div>
                      )}

                      {isEditingAccess && (
                        <div className="border-t border-border px-3.5 pb-3.5">
                          <OrgMcpAccessEditor
                            testId={isConnector ? `mcp-access-editor-${entry.connector!.ID}` : `company-app-access-editor-${entry.companyApp!.name}`}
                            name={entry.name}
                            accessMode={accessMode}
                            onAccessModeChange={setAccessMode}
                            accessTeams={accessTeams}
                            onAccessTeamsChange={setAccessTeams}
                            accessUsers={accessUsers}
                            onAccessUsersChange={setAccessUsers}
                            linkedKey={accessLinkedKey}
                            onLinkedKeyChange={setAccessLinkedKey}
                            availableTeams={availableTeams}
                            availableUsers={availableUsers}
                            availableKeys={availableKeys}
                            showReadOnly={isConnector}
                            readOnly={accessReadOnly}
                            onReadOnlyChange={setAccessReadOnly}
                            legacyGroups={entry.accessItem?.legacy_groups}
                            saving={savingAccess}
                            onSave={() => (isConnector ? saveConnectorAccess(entry.connector!.ID) : saveAppAccess(entry.companyApp!.name))}
                            onCancel={() => setEditingAccessKey(null)}
                            switchToEachLabel={isConnector && entry.switchCandidate ? 'Also enable Each signs in' : undefined}
                            onSwitchToEach={
                              isConnector && entry.switchCandidate
                                ? async () => {
                                    setSavingAccess(true)
                                    setActionError(null)
                                    try {
                                      await companyAppsApi.add(entry.switchCandidate!.name, {
                                        signs_in: 'each',
                                        access: accessMode,
                                        allowed_teams: accessMode === 'scoped' ? accessTeams : [],
                                        allowed_users: accessMode === 'scoped' ? accessUsers : [],
                                        linked_key: accessLinkedKey,
                                      })
                                      setEditingAccessKey(null)
                                      setActionNotice(`${entry.switchCandidate!.name} enabled for each person to sign in.`)
                                      bump()
                                    } catch (err: unknown) {
                                      setActionError(gatewayErrorMessage(err))
                                    } finally {
                                      setSavingAccess(false)
                                    }
                                  }
                                : undefined
                            }
                          />
                        </div>
                      )}
                    </div>
                  )
                })
              )}
            </div>
          </>
        )}

        {confirmDialogs}
      </section>
    )
  }

  // Standalone Vault console (full tool browser) OR Organization catalog picker (view === 'available')
  const standaloneServers: McpConnectionRow[] = standalone
    ? rows.flatMap(row =>
        row.gateway.map(c => {
          const tools = toolsByConnector.get(c.ID) ?? []
          const name = c.Label || displayName(row)
          const needsReview = tools.filter(tool => tool.Status === 'quarantined').length
          const approved = tools.filter(tool => tool.Status === 'active').length
          return {
            id: c.ID,
            name,
            provider: row.catalogMatch?.Name ?? c.Provider,
            source: c.OAuthCredentialID ? c.OAuthServer : undefined,
            status:
              c.Status === 'active'
                ? 'Connected'
                : c.Status === 'disabled'
                  ? 'Disabled'
                  : c.Status === 'quarantined'
                    ? 'Connection needs review'
                    : c.Status === 'authentication_required'
                      ? 'Sign-in required'
                      : c.Status,
            statusDot: gatewayStatusDot(c.Status),
            toolCount: c.Status === 'authentication_required' ? undefined : tools.length,
            controls:
              !readOnly && c.Status === 'authentication_required' ? (
                <Button
                  size="sm"
                  variant="outline"
                  onClick={() =>
                    void setup.open(
                      `Finish Vault sign-in for connection ${c.ID}. Guide OAuth app setup in chat if needed and return the real provider link.`,
                    )
                  }
                >
                  Finish setup in chat
                </Button>
              ) : undefined,
            toolsLabel: (open: boolean) => `${open ? 'Hide' : 'Show'} ${plural(tools.length, 'tool')} on ${name}`,
            tools:
              c.Status === 'authentication_required' && tools.length === 0
                ? undefined
                : tools.map(tool => ({
                    id: tool.PublicName,
                    name: tool.UpstreamName,
                    description: tool.Description,
                    schema: tool.InputSchema,
                    status:
                      tool.Status === 'quarantined'
                        ? 'Needs review'
                        : tool.Status === 'active'
                          ? 'Approved'
                          : tool.Status === 'disabled'
                            ? 'Disabled'
                            : tool.Status,
                    details: (
                      <GatewayToolReviewActions
                        tool={tool}
                        base={base}
                        onApprove={onApprove}
                        approving={approving === tool.PublicName}
                        access={data?.access.get(tool.PublicName)?.access}
                        label={data?.access.get(tool.PublicName)?.label}
                        onAccessChanged={bump}
                      />
                    ),
                  })),
            toolsNotice: (
              <>
                {needsReview > 0 && (
                  <p className="text-muted-foreground">
                    {needsReview} need review. Tools changed since connection. Review before approving.
                  </p>
                )}
                {approved > 0 && <p className="text-muted-foreground">{approved} approved</p>}
              </>
            ),
            actions: readOnly
              ? []
              : [
                  {
                    label: 'Refresh tool list',
                    ariaLabel: `Sync ${name}`,
                    icon: <RefreshCw />,
                    disabled: syncing === c.ID,
                    run: () => onSync(c.ID),
                  },
                  {
                    label: 'Manage in chat',
                    icon: <KeyRound />,
                    run: () =>
                      setup.open(
                        `Manage Vault connection ${c.ID}. Help me update its credentials or sign in again through the current Vault tools. Never repeat credential values.`,
                      ),
                  },
                  { label: 'Disconnect server', icon: <Trash2 />, destructive: true, run: () => setDeleting(c) },
                ],
          }
        }),
      )
    : []

  return (
    <McpConnectionsPanel
      servers={standaloneServers}
      catalog={readOnly ? [] : catalog}
      view={view}
      loading={loading}
      refresh={bump}
      searchTestId="gateway-servers-search"
      density="directory"
      description={view === 'connected' ? 'Apps and tools your agents can use.' : 'Choose an MCP to add for your organization.'}
      headerActions={view === 'connected' && !readOnly && onBrowse ? <Button size="sm" onClick={onBrowse}><Plus />Connect MCP</Button> : undefined}
      notices={[
        ...(error ? [{ message: data ? `Could not refresh: ${error}. Saved data may be outdated.` : error, retry: bump }] : []),
        ...(actionError || setup.error ? [{ message: actionError || setup.error, retry: bump }] : []),
      ]}
      addCustom={readOnly ? undefined : { label: 'Add custom server', disabled: !onAddCustom || chatRequestBusy, run: requestCustomServer }}
    >
      {confirmDialogs}
    </McpConnectionsPanel>
  )
}
