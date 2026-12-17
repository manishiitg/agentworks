import { useVaultSetupDraft } from '../../components/integrations/useVaultSetupDraft'
import { useEffect, useMemo, useRef, useState } from 'react'
import { KeyRound, Plus, RefreshCw, Trash2, Users } from 'lucide-react'
import { Button } from '../../components/ui/Button'
import { Checkbox } from '../../components/ui/checkbox'
import ConfirmationDialog from '../../components/ui/ConfirmationDialog'
import { McpConnectionsPanel, type McpConnectionRow, type McpCatalogRow } from '../../components/integrations/McpConnectionsPanel'
import { McpNamedConnectionForm } from '../../components/integrations/McpConnectionForms'
import { descriptionFor, groupFor } from '../../components/connectors/catalog'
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
import { useVaultReadOnly } from './vaultReadOnly'

function displayName(row: ServerRow): string {
  return row.agentworks?.name ?? row.catalogMatch?.Name ?? row.gateway[0]?.Label ?? row.name
}

function gatewayStatusDot(status: string): string {
  if (status === 'active') return 'bg-green-500'
  if (status === 'quarantined') return 'bg-red-500'
  return 'bg-gray-400'
}

export function GatewayServersPanel({ base, standalone = false, view = 'connected', onConnected, onBrowse, onAddCustom, revision, chatSessionId }: {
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
  const [attempt, bump] = useAttempt()
  const { data, loading, error } = useGatewayLoader(async () => {
    const [connectors, catalog, tools, mcpAccess] = await Promise.all([
      listConnectors(base),
      listCatalog(base),
      listTools(base),
      standalone ? Promise.resolve<CompanyMCPAccessView | null>(null) : getCompanyMCPAccess().catch(() => null),
    ])
    return {
      connectors: connectors.connectors,
      providers: catalog.providers,
      tools: tools.tools,
      access: new Map((tools.access ?? []).map(row => [row.public_name, row])),
      mcpAccess,
    }
  }, attempt)
  const toolList = useMCPStore((state) => state.toolList)
  const refreshTools = useMCPStore((state) => state.refreshTools)
  const agentWorksLoading = useMCPStore((state) => state.isLoadingTools)
  const agentWorksError = useMCPStore((state) => state.toolsError)

  useEffect(() => {
    if (!standalone) void refreshTools()
  }, [refreshTools, standalone])

  const [namingKey, setNamingKey] = useState<string | null>(null)
  const [addingKey, setAddingKey] = useState<string | null>(null)
  const [syncing, setSyncing] = useState<string | null>(null)
  const [approving, setApproving] = useState<string | null>(null)
  const [deleting, setDeleting] = useState<GatewayConnector | null>(null)
  const [deleteBusy, setDeleteBusy] = useState(false)
  const [actionError, setActionError] = useState<string | null>(null)
  const [chatRequestBusy, setChatRequestBusy] = useState(false)
  const [editingAccessId, setEditingAccessId] = useState<string | null>(null)
  const [accessMode, setAccessMode] = useState<'organization' | 'scoped'>('organization')
  const [accessTeams, setAccessTeams] = useState<string[]>([])
  const [accessUsers, setAccessUsers] = useState<string[]>([])
  const [accessReadOnly, setAccessReadOnly] = useState(false)
  const [savingAccess, setSavingAccess] = useState(false)

  const toggleTarget = (list: string[], id: string) =>
    list.includes(id) ? list.filter(x => x !== id) : [...list, id]

  function openAccessEditor(connectorId: string, item?: CompanyMCPAccessItem) {
    setActionError(null)
    if (editingAccessId === connectorId) {
      setEditingAccessId(null)
      return
    }
    setEditingAccessId(connectorId)
    setAccessMode(item?.access === 'scoped' ? 'scoped' : 'organization')
    setAccessTeams((item?.allowed_teams ?? []).map(t => t.id))
    setAccessUsers((item?.allowed_users ?? []).map(u => u.id))
    setAccessReadOnly(item?.read_only === true)
  }

  async function saveAccess(connectorId: string) {
    setSavingAccess(true)
    setActionError(null)
    try {
      await updateCompanyMCPAccess(connectorId, {
        access: accessMode,
        allowed_teams: accessMode === 'scoped' ? accessTeams : [],
        allowed_users: accessMode === 'scoped' ? accessUsers : [],
        read_only: accessReadOnly,
      })
      setEditingAccessId(null)
      bump()
    } catch (err: unknown) {
      setActionError(gatewayErrorMessage(err))
    } finally {
      setSavingAccess(false)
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

  const rows = useMemo(() => {
    if (!data) return []
    return mergeServerRows([], data.connectors, data.providers)
  }, [data, toolList, standalone])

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

  const mcpAccessView = data?.mcpAccess ?? null
  const availableTeams = mcpAccessView?.available_teams ?? []
  const availableUsers = mcpAccessView?.available_users ?? []

  const servers: McpConnectionRow[] = rows.flatMap(row => {
    const central = row.gateway.map(c => {
      const tools = toolsByConnector.get(c.ID) ?? []
      const name = c.Label || displayName(row)
      const needsReview = tools.filter(tool => tool.Status === 'quarantined').length
      const approved = tools.filter(tool => tool.Status === 'active').length
      const accessItem = mcpAccessView?.items?.[c.ID]
      const isEditingAccess = editingAccessId === c.ID
      const canEditAccess = !readOnly && !standalone && mcpAccessView?.admin === true
      return {
        id: c.ID, name, provider: row.catalogMatch?.Name ?? c.Provider, source: c.OAuthCredentialID ? c.OAuthServer : undefined, status: c.Status === 'active' ? 'Connected' : c.Status === 'disabled' ? 'Disabled' : c.Status === 'quarantined' ? 'Connection needs review' : c.Status === 'authentication_required' ? 'Sign-in required' : c.Status,
        statusDot: gatewayStatusDot(c.Status), toolCount: c.Status === 'authentication_required' ? undefined : tools.length,
        controls: (
          <div className="flex flex-wrap items-center gap-1.5">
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
            {canEditAccess && (
              <Button
                size="sm"
                variant={isEditingAccess ? 'default' : 'outline'}
                onClick={() => openAccessEditor(c.ID, accessItem)}
              >
                Access
              </Button>
            )}
            {!readOnly && c.Status === 'authentication_required' && (
              <Button size="sm" variant="outline" onClick={() => void setup.open(`Finish Vault sign-in for connection ${c.ID}. Guide OAuth app setup in chat if needed and return the real provider link.`)}>
                Finish setup in chat
              </Button>
            )}
          </div>
        ),
        settings: isEditingAccess ? (
          <div className="mt-3 space-y-3 rounded-lg border border-border bg-muted/25 p-3" data-testid={`mcp-access-editor-${c.ID}`}>
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="inline-flex rounded-md bg-muted p-0.5 text-xs">
                <button
                  type="button"
                  onClick={() => setAccessMode('organization')}
                  className={`rounded px-2.5 py-1 font-medium ${accessMode === 'organization' ? 'bg-background text-foreground shadow-sm' : 'text-muted-foreground hover:text-foreground'}`}
                >
                  Everyone
                </button>
                <button
                  type="button"
                  onClick={() => setAccessMode('scoped')}
                  className={`rounded px-2.5 py-1 font-medium ${accessMode === 'scoped' ? 'bg-background text-foreground shadow-sm' : 'text-muted-foreground hover:text-foreground'}`}
                >
                  Specific teams &amp; people
                </button>
              </div>
              <label className="inline-flex cursor-pointer items-center gap-2 text-xs text-foreground">
                <Checkbox
                  checked={accessReadOnly}
                  onCheckedChange={checked => setAccessReadOnly(checked === true)}
                />
                <span>Read tools only</span>
              </label>
            </div>

            {accessMode === 'scoped' && (
              <div className="space-y-2.5">
                <div>
                  <p className="mb-1.5 text-[11px] font-medium text-muted-foreground">Organization teams</p>
                  {availableTeams.length === 0 ? (
                    <p className="text-xs text-muted-foreground">No Organization teams yet. Create one in Organization › Teams.</p>
                  ) : (
                    <div className="flex flex-wrap gap-1.5">
                      {availableTeams.map(team => {
                        const selected = accessTeams.includes(team.id)
                        return (
                          <button
                            key={team.id}
                            type="button"
                            aria-pressed={selected}
                            onClick={() => setAccessTeams(cur => toggleTarget(cur, team.id))}
                            className={`rounded-full border px-2.5 py-1 text-xs font-medium transition-colors ${
                              selected
                                ? 'border-primary bg-primary/10 text-primary'
                                : 'border-border bg-background text-muted-foreground hover:text-foreground'
                            }`}
                          >
                            {team.name}
                          </button>
                        )
                      })}
                    </div>
                  )}
                </div>

                <div>
                  <p className="mb-1.5 text-[11px] font-medium text-muted-foreground">People</p>
                  {availableUsers.length === 0 ? (
                    <p className="text-xs text-muted-foreground">No active users found.</p>
                  ) : (
                    <div className="flex flex-wrap gap-1.5">
                      {availableUsers.map(person => {
                        const selected = accessUsers.includes(person.id)
                        const label = person.name || person.email || person.id
                        return (
                          <button
                            key={person.id}
                            type="button"
                            aria-pressed={selected}
                            onClick={() => setAccessUsers(cur => toggleTarget(cur, person.id))}
                            className={`rounded-full border px-2.5 py-1 text-xs font-medium transition-colors ${
                              selected
                                ? 'border-primary bg-primary/10 text-primary'
                                : 'border-border bg-background text-muted-foreground hover:text-foreground'
                            }`}
                          >
                            {label}
                          </button>
                        )
                      })}
                    </div>
                  )}
                </div>
              </div>
            )}

            {accessItem?.legacy_groups && accessItem.legacy_groups.length > 0 && (
              <p className="text-[11px] text-muted-foreground">
                Currently granted via legacy access ({accessItem.legacy_groups.join(', ')}). Saving replaces that with your selection above.
              </p>
            )}

            <div className="flex items-center gap-2 pt-1">
              <Button size="sm" disabled={savingAccess} onClick={() => void saveAccess(c.ID)}>
                {savingAccess ? 'Saving…' : 'Save access'}
              </Button>
              <Button size="sm" variant="ghost" disabled={savingAccess} onClick={() => setEditingAccessId(null)}>
                Cancel
              </Button>
            </div>
          </div>
        ) : undefined,
        toolsLabel: (open: boolean) => `${open ? 'Hide' : 'Show'} ${plural(tools.length, 'tool')} on ${name}`,
        tools: c.Status === 'authentication_required' && tools.length === 0 ? undefined : tools.map(tool => ({ id: tool.PublicName, name: tool.UpstreamName, description: tool.Description, schema: tool.InputSchema,
          status: tool.Status === 'quarantined' ? 'Needs review' : tool.Status === 'active' ? 'Approved' : tool.Status === 'disabled' ? 'Disabled' : tool.Status,
          details: <GatewayToolReviewActions tool={tool} base={base} onApprove={onApprove} approving={approving === tool.PublicName}
            access={data?.access.get(tool.PublicName)?.access} label={data?.access.get(tool.PublicName)?.label} onAccessChanged={bump} />,
        })),
        toolsNotice: <>{needsReview > 0 && <p className="text-muted-foreground">{needsReview} need review. Tools changed since connection. Review before approving.</p>}{approved > 0 && <p className="text-muted-foreground">{approved} approved</p>}</>,
        actions: readOnly ? [] : [
          { label: 'Refresh tool list', ariaLabel: `Sync ${name}`, icon: <RefreshCw />, disabled: syncing === c.ID, run: () => onSync(c.ID) },
          { label: 'Manage in chat', icon: <KeyRound />, run: () => setup.open(`Manage Vault connection ${c.ID}. Help me update its credentials or sign in again through the current Vault tools. Never repeat credential values.`) },
          { label: 'Disconnect server', icon: <Trash2 />, destructive: true, run: () => setDeleting(c) },
        ],

      }
    })
    return central
  })
  const catalog: McpCatalogRow[] = rows.filter(row => row.catalogMatch).map(row => ({
    id: row.key, name: row.catalogMatch!.Name, description: descriptionFor(row.catalogMatch!.Name), category: groupFor(row.catalogMatch!.Name), testId: `gateway-add-${row.key}`,
    connect: namingKey === row.key ? undefined : { label: 'Add connection', disabled: addingKey === row.key, run: () => setNamingKey(row.key) },
    details: namingKey === row.key ? <McpNamedConnectionForm provider={row.catalogMatch!.Name} busy={addingKey === row.key} cancel={() => setNamingKey(null)} submit={name => onAddToGateway(row, name)} /> : undefined,
  }))
  return <McpConnectionsPanel servers={servers} catalog={readOnly ? [] : catalog} view={view} loading={loading} refresh={bump} searchTestId="gateway-servers-search"
    density="directory" description={view === 'connected' ? 'Apps and tools your agents can use.' : 'Choose an app or MCP your agents can use.'}
    headerActions={view === 'connected' && !readOnly && onBrowse ? <Button size="sm" onClick={onBrowse}><Plus />Connect MCP</Button> : undefined}
    notices={[
      ...(error ? [{ message: data ? `Could not refresh: ${error}. Saved data may be outdated.` : error, retry: bump }] : []),
      ...((actionError||setup.error) ? [{ message: actionError || setup.error, retry: bump }] : []),
      ...(!standalone && agentWorksError ? [{ message: `This place's connections could not be refreshed: ${agentWorksError}`, retry: () => void refreshTools() }] : []),
    ]}
    addCustom={readOnly ? undefined : { label: 'Add custom server', disabled: !onAddCustom || chatRequestBusy, run: requestCustomServer }}>
    <ConfirmationDialog isOpen={deleting !== null} onClose={() => setDeleting(null)} onConfirm={() => void onDelete()} title="Disconnect server"
      message={`Disconnect "${deleting?.Label || deleting?.Provider}" from Vault? Its tools will become unavailable, and its access settings will be removed.`}
      confirmText="Disconnect" loadingText="Disconnecting…" isLoading={deleteBusy} />
  </McpConnectionsPanel>
}
