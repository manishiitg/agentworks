import { useVaultSetupDraft } from '../../components/integrations/useVaultSetupDraft'
import { useEffect, useMemo, useRef, useState } from 'react'
import { KeyRound, Plus, RefreshCw, Trash2, UserCheck, Users } from 'lucide-react'
import { Button } from '../../components/ui/Button'
import ConfirmationDialog from '../../components/ui/ConfirmationDialog'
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
  if (status === 'active') return 'bg-green-500'
  if (status === 'quarantined') return 'bg-red-500'
  return 'bg-gray-400'
}

type AuthModeFilter = 'all' | 'each' | 'shared'
type TaggedRow = { row: McpConnectionRow; mode: 'each' | 'shared' }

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
      listTools(base),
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
          ? `${appName} enabled (Each person signs in). Set up its OAuth app below so people can connect.`
          : `${appName} enabled (Each person signs in). Everyone can now connect their own account in projects.`,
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
  const { orgConnectors, hiddenPersonalCount } = useMemo(() => {
    const all = data?.connectors ?? []
    if (standalone) return { orgConnectors: all, hiddenPersonalCount: 0 }
    const shared = all.filter(c => !c.VaultID)
    return { orgConnectors: shared, hiddenPersonalCount: all.length - shared.length }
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

  const taggedServers: TaggedRow[] = useMemo(() => {
    const list: TaggedRow[] = []

    // 1. Shared organization gateway connectors (VaultID === "")
    for (const row of rows) {
      for (const c of row.gateway) {
        const accessItem = mcpAccessView?.items?.[c.ID]
        if (!standalone && teamFilter) {
          const matchesTeam = !accessItem || accessItem.access === 'organization' || (accessItem.allowed_teams ?? []).some(t => t.id === teamFilter.id)
          if (!matchesTeam) continue
        }
        const tools = toolsByConnector.get(c.ID) ?? []
        const name = c.Label || displayName(row)
        const needsReview = tools.filter(tool => tool.Status === 'quarantined').length
        const approved = tools.filter(tool => tool.Status === 'active').length
        const isEditingAccess = editingAccessKey === `mcp:${c.ID}`
        const canEditAccess = !readOnly && !standalone && mcpAccessView?.admin === true
        const providerName = row.catalogMatch?.Name ?? c.Provider
        const switchCandidate = !standalone ? companyAppCatalogByLower.get(providerName.toLowerCase()) : undefined

        list.push({
          mode: 'shared',
          row: {
            id: c.ID,
            name,
            provider: providerName,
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
            controls: (
              <div className="flex flex-wrap items-center gap-1.5">
                {!standalone && (
                  <span className="inline-flex items-center gap-1 rounded-full bg-sky-500/10 px-2 py-0.5 text-[11px] font-medium text-sky-700 dark:text-sky-300">
                    Shared account
                  </span>
                )}
                {accessItem && (
                  <span
                    className={`inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-[11px] font-medium ${
                      accessItem.access === 'organization'
                        ? 'bg-emerald-500/10 text-emerald-700 dark:text-emerald-300'
                        : 'bg-muted text-foreground'
                    }`}
                  >
                    <Users aria-hidden="true" className="h-3 w-3 opacity-75" />
                    {accessItem.audience_label}
                    {accessItem.read_only ? ' · Read-only' : ''}
                  </span>
                )}
                {accessItem?.linked_key && (
                  <span className="inline-flex items-center gap-1 rounded-full bg-violet-500/10 px-2 py-0.5 text-[11px] font-medium text-violet-700 dark:text-violet-300">
                    <KeyRound aria-hidden="true" className="h-3 w-3 opacity-80" />
                    Key: {accessItem.linked_key}
                  </span>
                )}
                {canEditAccess && (
                  <Button
                    size="sm"
                    variant={isEditingAccess ? 'default' : 'outline'}
                    onClick={() => openConnectorAccessEditor(c.ID, accessItem)}
                  >
                    Access
                  </Button>
                )}
                {!readOnly && c.Status === 'authentication_required' && (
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
                )}
              </div>
            ),
            settings: isEditingAccess ? (
              <OrgMcpAccessEditor
                testId={`mcp-access-editor-${c.ID}`}
                name={name}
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
                showReadOnly
                readOnly={accessReadOnly}
                onReadOnlyChange={setAccessReadOnly}
                legacyGroups={accessItem?.legacy_groups}
                saving={savingAccess}
                onSave={() => saveConnectorAccess(c.ID)}
                onCancel={() => setEditingAccessKey(null)}
                switchToEachLabel={switchCandidate ? 'Also enable Each person signs in' : undefined}
                onSwitchToEach={
                  switchCandidate
                    ? async () => {
                        setSavingAccess(true)
                        setActionError(null)
                        try {
                          await companyAppsApi.add(switchCandidate.name, {
                            signs_in: 'each',
                            access: accessMode,
                            allowed_teams: accessMode === 'scoped' ? accessTeams : [],
                            allowed_users: accessMode === 'scoped' ? accessUsers : [],
                            linked_key: accessLinkedKey,
                          })
                          setEditingAccessKey(null)
                          setActionNotice(`${switchCandidate.name} enabled for each person to sign in with their own account.`)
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
          },
        })
      }
    }

    // 2. Per-person organization MCPs from company_apps.json (plus legacy shared_secret bindings)
    if (!standalone && companyAppsView) {
      for (const app of companyAppsView.apps) {
        if (app.signs_in === 'company' && app.vault_kind === 'mcp') {
          // Already represented by its shared gateway connector above.
          continue
        }
        if (teamFilter) {
          const matchesTeam = app.access !== 'scoped' || (app.allowed_teams ?? []).some(t => t.id === teamFilter.id)
          if (!matchesTeam) continue
        }
        const isSharedKey = app.signs_in === 'company'
        const needsOAuth = !isSharedKey && app.needs_company_app && !app.ready
        const canConfigureOAuth = !readOnly && !isSharedKey && app.needs_company_app && !!app.app_key
        const isEditingAccess = editingAccessKey === `app:${app.name}`
        const isEditingOAuth = oauthSetupApp === app.name
        const audienceLabel = app.audience_label || 'Everyone'

        list.push({
          mode: isSharedKey ? 'shared' : 'each',
          row: {
            id: `company-app:${app.name}`,
            name: app.name,
            provider: app.name,
            source: isSharedKey ? (app.vault_label || app.vault_item) : undefined,
            status: isSharedKey
              ? 'Shared Vault key'
              : !app.in_catalog
                ? 'Unavailable on this server'
                : needsOAuth
                  ? 'OAuth app setup needed'
                  : 'Ready for 1-click sign-in',
            statusDot: isSharedKey
              ? 'bg-green-500'
              : !app.in_catalog
                ? 'bg-gray-400'
                : needsOAuth
                  ? 'bg-amber-500'
                  : 'bg-green-500',
            controls: (
              <div className="flex flex-wrap items-center gap-1.5">
                <span
                  className={`inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-[11px] font-medium ${
                    isSharedKey
                      ? 'bg-sky-500/10 text-sky-700 dark:text-sky-300'
                      : 'bg-amber-500/10 text-amber-700 dark:text-amber-300'
                  }`}
                >
                  {!isSharedKey && <UserCheck aria-hidden="true" className="h-3 w-3 opacity-80" />}
                  {isSharedKey ? 'Shared account' : 'Each person signs in'}
                </span>
                <span
                  className={`inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-[11px] font-medium ${
                    app.access !== 'scoped'
                      ? 'bg-emerald-500/10 text-emerald-700 dark:text-emerald-300'
                      : 'bg-muted text-foreground'
                  }`}
                >
                  <Users aria-hidden="true" className="h-3 w-3 opacity-75" />
                  {audienceLabel}
                </span>
                {app.linked_key && (
                  <span className="inline-flex items-center gap-1 rounded-full bg-violet-500/10 px-2 py-0.5 text-[11px] font-medium text-violet-700 dark:text-violet-300">
                    <KeyRound aria-hidden="true" className="h-3 w-3 opacity-80" />
                    Key: {app.linked_key}
                  </span>
                )}
                {canConfigureOAuth && (
                  <Button
                    size="sm"
                    variant={needsOAuth ? 'default' : isEditingOAuth ? 'default' : 'outline'}
                    onClick={() => {
                      setEditingAccessKey(null)
                      setOauthSetupApp(cur => (cur === app.name ? null : app.name))
                    }}
                  >
                    {needsOAuth ? 'Set up OAuth' : 'OAuth app'}
                  </Button>
                )}
                {!readOnly && !isSharedKey && (
                  <Button
                    size="sm"
                    variant={isEditingAccess ? 'default' : 'outline'}
                    onClick={() => openAppAccessEditor(app)}
                  >
                    Access
                  </Button>
                )}
              </div>
            ),
            settings: isEditingOAuth && app.app_key ? (
              <OrgAppOAuthSetupForm
                name={app.name}
                appKey={app.app_key}
                configured={app.ready}
                redirectURI={companyAppsView.redirect_uri || ''}
                onSaved={async () => {
                  setOauthSetupApp(null)
                  setActionNotice(`${app.name} OAuth app saved. People can now connect ${app.name} in any project.`)
                  bump()
                }}
                onCancel={() => setOauthSetupApp(null)}
              />
            ) : isEditingAccess ? (
              <OrgMcpAccessEditor
                testId={`company-app-access-editor-${app.name}`}
                name={app.name}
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
                saving={savingAccess}
                onSave={() => saveAppAccess(app.name)}
                onCancel={() => setEditingAccessKey(null)}
              />
            ) : undefined,
            actions: readOnly
              ? []
              : [
                  {
                    label: 'Remove from organization',
                    icon: <Trash2 />,
                    destructive: true,
                    run: () => setRemovingApp(app.name),
                  },
                ],
          },
        })
      }
    }

    return list
  }, [
    rows,
    mcpAccessView,
    companyAppsView,
    standalone,
    teamFilter,
    toolsByConnector,
    editingAccessKey,
    oauthSetupApp,
    readOnly,
    companyAppCatalogByLower,
    accessMode,
    accessTeams,
    accessUsers,
    accessReadOnly,
    accessLinkedKey,
    availableTeams,
    availableUsers,
    availableKeys,
    savingAccess,
    approving,
    syncing,
    base,
    data,
    setup,
    bump,
  ])

  const eachCount = taggedServers.filter(item => item.mode === 'each').length
  const sharedCount = taggedServers.filter(item => item.mode === 'shared').length
  const servers: McpConnectionRow[] = useMemo(() => {
    if (standalone || modeFilter === 'all') return taggedServers.map(item => item.row)
    return taggedServers.filter(item => item.mode === modeFilter).map(item => item.row)
  }, [taggedServers, standalone, modeFilter])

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
          description: descriptionFor(app.name) || (app.needs_company_app ? 'Each person signs in · requires organization OAuth app' : 'Each person signs in · ready right away'),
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

  const orgHintNotice =
    !standalone && view === 'connected'
      ? [
          {
            tone: 'info' as const,
            message:
              hiddenPersonalCount > 0
                ? `Google, Slack, and GitHub live in Organization › Connections. ${hiddenPersonalCount} personal user ${hiddenPersonalCount === 1 ? 'connection is' : 'connections are'} hidden here.`
                : 'Google, Slack, and GitHub live in Organization › Connections. Personal user connections are hidden here.',
          },
        ]
      : []

  return (
    <div className="space-y-3">
      {!standalone && view === 'connected' && taggedServers.length > 0 && (
        <div className="flex flex-wrap items-center gap-1.5 text-xs" role="group" aria-label="Filter organization MCPs by sign-in mode">
          {(
            [
              { id: 'all', label: `All · ${taggedServers.length}` },
              { id: 'each', label: `Each person signs in · ${eachCount}` },
              { id: 'shared', label: `Shared account · ${sharedCount}` },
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

      {actionNotice && (
        <p role="status" className="rounded-md border border-emerald-500/30 bg-emerald-500/10 px-3 py-2 text-xs text-emerald-700 dark:text-emerald-300">
          {actionNotice}
        </p>
      )}

      <McpConnectionsPanel
        servers={servers}
        catalog={readOnly ? [] : catalog}
        view={view}
        loading={loading}
        refresh={bump}
        searchTestId="gateway-servers-search"
        density="directory"
        description={
          view === 'connected'
            ? standalone
              ? 'Apps and tools your agents can use.'
              : 'Organization MCPs — choose whether each person signs in or uses a shared account, and optionally link a Vault key.'
            : 'Choose an MCP to enable for your organization.'
        }
        headerActions={
          view === 'connected' && !readOnly && onBrowse ? (
            <Button size="sm" onClick={onBrowse}>
              <Plus />
              {standalone ? 'Connect MCP' : 'Add MCP'}
            </Button>
          ) : undefined
        }
        notices={[
          ...orgHintNotice,
          ...(error ? [{ message: data ? `Could not refresh: ${error}. Saved data may be outdated.` : error, retry: bump }] : []),
          ...(actionError || setup.error ? [{ message: actionError || setup.error, retry: bump }] : []),
          ...(!standalone && agentWorksError
            ? [{ message: `This place's connections could not be refreshed: ${agentWorksError}`, retry: () => void refreshTools() }]
            : []),
        ]}
        addCustom={readOnly ? undefined : { label: 'Add custom server', disabled: !onAddCustom || chatRequestBusy, run: requestCustomServer }}
      >
        <ConfirmationDialog
          isOpen={deleting !== null}
          onClose={() => setDeleting(null)}
          onConfirm={() => void onDelete()}
          title="Disconnect server"
          message={`Disconnect "${deleting?.Label || deleting?.Provider}" from Vault? Its tools will become unavailable, and its access settings will be removed.`}
          confirmText="Disconnect"
          loadingText="Disconnecting…"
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
      </McpConnectionsPanel>
    </div>
  )
}
