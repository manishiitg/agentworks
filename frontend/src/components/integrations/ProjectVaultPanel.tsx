import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react'
import { Building2, Check, ChevronDown, Copy, Eye, EyeOff, KeyRound, Laptop, MoreHorizontal, Pencil, Plug, Plus } from 'lucide-react'
import {
  copyPersonalSecretToProjectVault,
  loadProjectVault,
  removeProjectVaultConnection,
  removeProjectVaultSecret,
  selectProjectVaultItem,
  setUseAllVaultApps,
  signInProjectVaultConnection,
  type ProjectVaultInventory,
  type ProjectVaultItem,
  type VaultItemKind,
  type VaultItemLocation,
} from '../../api/projectVault'
import { secretsApi } from '../../api/secrets'
import { useChatStore } from '../../stores/useChatStore'
import { useAuthStore } from '../../stores/useAuthStore'
import { useWorkspaceConnectionStore } from '../../stores/useWorkspaceConnectionStore'
import { useLiveRefetch } from '../../hooks/useLiveRefetch'
import { PROJECT_SECRETS_REFRESH_EVENT } from '../../utils/secretMutationRefresh'
import { Button } from '../ui/Button'
import { Checkbox } from '../ui/checkbox'
import { Input } from '../ui/Input'
import { SecretField } from '../ui/SecretField'
import { VaultPlaceMenu } from './VaultPlaceMenu'
import { useVaultSetupDraft } from './useVaultSetupDraft'
import { AddToTeamControl, useAddToTeam } from '../../products/work/TeamWay'

type VaultTab = 'all' | 'apps' | 'keys'

type Props = {
  flat?: boolean
  renderItemActions?: (item: ProjectVaultItem) => ReactNode
  workspacePath: string
  tabId?: string
  disabled?: boolean
  itemKinds?: VaultItemKind[]
  initialTab?: VaultTab
  title?: string
  onAsk?: (message: string) => Promise<void>
  onSelectionSaved?: (inventory: ProjectVaultInventory) => void
  onInventoryLoaded?: (inventory: ProjectVaultInventory) => void
}

const errorMessage = (cause: unknown, fallback: string) => {
  const response = (cause as { response?: { data?: { error?: string } | string } })?.response?.data
  if (typeof response === 'string' && response.trim()) return response.trim()
  if (typeof response === 'object' && response?.error) return response.error
  return cause instanceof Error && cause.message ? cause.message : fallback
}

const safeSignInUrl = (url?: string) => {
  try {
    const parsed = new URL(url || '')
    return parsed.protocol === 'https:' || parsed.protocol === 'http:' ? parsed.href : undefined
  } catch {
    return undefined
  }
}

function LocationBadge({ location }: { location?: VaultItemLocation }) {
  const label = location === 'mac' ? 'On this Mac' : location === 'server' ? 'On the server' : null
  if (!label) return null
  const isServer = location === 'server'
  return (
    <span
      data-testid={`location-badge-${location}`}
      className={
        isServer
          ? 'inline-flex shrink-0 items-center rounded-full border border-sky-500/35 bg-sky-500/10 px-2 py-0.5 text-[11px] font-medium text-sky-700 dark:text-sky-300'
          : 'inline-flex shrink-0 items-center rounded-full border border-border bg-muted px-2 py-0.5 text-[11px] font-medium text-foreground'
      }
    >
      {label}
    </span>
  )
}

export function vaultItemDraft(item: ProjectVaultItem, vaultName: string): string {
  const name = item.name || item.provider || 'this app'
  if (item.kind === 'computer') return `Help me ${item.status === 'offline' ? 'reconnect' : 'use'} my computer “${name}” for this project. Check its connection and help me choose the folders and commands it can use.`
  if (item.kind === 'shared_secret') return `Help me manage the secret “${name}” in “${vaultName}”. Ask what I want to change, store any value securely and never repeat it.`
  return `${item.status === 'needs_attention' ? 'Reconnect' : 'Help me manage'} ${item.provider || 'the app'} “${name}” in “${vaultName}”. Use the existing saved account and verify its status. Keep project selections unless I ask to change them.`
}

/** One metadata view: server Crews render the server-decided Project vault view; Mac projects keep selection checkboxes. */
export function ProjectVaultPanel({
  workspacePath,
  tabId,
  disabled = false,
  itemKinds,
  initialTab,
  title,
  onAsk,
  onSelectionSaved,
  onInventoryLoaded,
  flat = false,
  renderItemActions,
}: Props) {
  const actor = useAuthStore(state => state.user?.id)
  const server = useWorkspaceConnectionStore(state => state.activeWorkspaceId)
  const scope = `${server}:${actor}:${workspacePath}`
  const [result, setResult] = useState<{ scope: string; inventory: ProjectVaultInventory }>()
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [busy, setBusy] = useState(false)
  const [revealed, setRevealed] = useState<Record<string, string>>({})
  const [revealing, setRevealing] = useState<Record<string, boolean>>({})
  const [copied, setCopied] = useState('')
  const [activeTab, setActiveTab] = useState<VaultTab>(initialTab ?? (itemKinds?.every(k => k === 'shared_secret') ? 'keys' : itemKinds?.every(k => k === 'mcp') ? 'apps' : 'all'))
  const [addingKey, setAddingKey] = useState(false)
  const [newKeyName, setNewKeyName] = useState('')
  const [newKeyValue, setNewKeyValue] = useState('')
  const [editingKeyId, setEditingKeyId] = useState<string | null>(null)
  const [editingKeyValue, setEditingKeyValue] = useState('')
  const [addingApp, setAddingApp] = useState(false)
  const [newAppName, setNewAppName] = useState('')
  const [confirmRemove, setConfirmRemove] = useState<string | null>(null)
  const [personalOpenOverride, setPersonalOpenOverride] = useState<boolean | undefined>(undefined)
  const scopeRef = useRef(scope)
  scopeRef.current = scope
  const onInventoryLoadedRef = useRef(onInventoryLoaded)
  onInventoryLoadedRef.current = onInventoryLoaded
  const generation = useRef(0)
  const setup = useVaultSetupDraft(tabId)
  const projectId = useChatStore(state => (tabId ? state.chatTabs[tabId]?.metadata?.agentProfileProjectId : undefined))
  const team = useAddToTeam(projectId)
  const streaming = useChatStore(state => Boolean(tabId && state.chatTabs[tabId]?.isStreaming))
  const wasStreaming = useRef(false)
  const data = result?.scope === scope ? result.inventory : undefined
  const secretsOnly = itemKinds?.every(kind => kind === 'shared_secret')

  const compact = flat && secretsOnly
  const [query, setQuery] = useState('')
  const [actionsId, setActionsId] = useState<string>()

  // Reset sensitive/ephemeral state whenever active project, account or server changes.
  useEffect(() => {
    setQuery('')
    setActionsId(undefined)
    setRevealed({})
    setRevealing({})
    setCopied('')
    setAddingKey(false)
    setNewKeyName('')
    setNewKeyValue('')
    setEditingKeyId(null)
    setEditingKeyValue('')
    setAddingApp(false)
    setConfirmRemove(null)
    setNotice('')
    setPersonalOpenOverride(undefined)
  }, [scope])

  const refresh = useCallback(async () => {
    const version = ++generation.current
    try {
      const inventory = await loadProjectVault(workspacePath)
      if (generation.current === version) {
        setResult({ scope, inventory })
        setError('')
        onInventoryLoadedRef.current?.(inventory)
      }
    } catch {
      if (generation.current === version) {
        setError('Could not load the project vault right now. Existing chats keep working; try again in a moment.')
      }
    }
  }, [scope, workspacePath])

  useEffect(() => {
    void refresh()
    const focus = () => { void refresh() }
    window.addEventListener('focus', focus)
    window.addEventListener(PROJECT_SECRETS_REFRESH_EVENT, focus)
    return () => {
      generation.current++
      window.removeEventListener('focus', focus)
      window.removeEventListener(PROJECT_SECRETS_REFRESH_EVENT, focus)
    }
  }, [refresh])

  useEffect(() => {
    if (wasStreaming.current && !streaming) void refresh()
    wasStreaming.current = streaming
  }, [streaming, refresh])

  useLiveRefetch(() => { void refresh() }, { kinds: ['plan'], workflow: workspacePath, fallbackMs: 0, safetyMs: 0, minIntervalMs: 1000 })

  const openDraft = async (message: string) => {
    if (onAsk) {
      await onAsk(message)
      return
    }
    await setup.open(message)
  }

  const toggle = async (item: ProjectVaultItem | 'all_vault_apps') => {
    if (!data || busy || disabled || (item !== 'all_vault_apps' && !item.can_select)) return
    const identity = scope
    generation.current++
    setBusy(true)
    setError('')
    try {
      const inventory = item === 'all_vault_apps'
        ? await setUseAllVaultApps(workspacePath, !data.use_all_vault_apps)
        : await selectProjectVaultItem(workspacePath, item)
      if (identity === `${useWorkspaceConnectionStore.getState().activeWorkspaceId}:${useAuthStore.getState().user?.id}:${workspacePath}`) {
        generation.current++
        setResult({ scope, inventory })
        onSelectionSaved?.(inventory)
        if (item !== 'all_vault_apps' && item.kind === 'computer') window.dispatchEvent(new Event('crew-laptop-settings-changed'))
      }
    } catch (cause) {
      setError(errorMessage(cause, 'This selection could not be saved.'))
    } finally {
      setBusy(false)
    }
  }

  const fetchSecretValue = async (id: string) => {
    const at = scopeRef.current
    const revealedRes = await secretsApi.revealGlobalSecret(id)
    return scopeRef.current === at ? revealedRes.value : null
  }

  const toggleReveal = async (item: ProjectVaultItem) => {
    if (revealed[item.id] !== undefined) {
      setRevealed(old => { const next = { ...old }; delete next[item.id]; return next })
      return
    }
    setError('')
    setRevealing(old => ({ ...old, [item.id]: true }))
    try {
      const value = await fetchSecretValue(item.id)
      if (value !== null) setRevealed(old => ({ ...old, [item.id]: value }))
    } catch (cause) {
      setError(errorMessage(cause, 'Could not view this secret.'))
    } finally {
      setRevealing(old => { const next = { ...old }; delete next[item.id]; return next })
    }
  }

  // Copy asks the server each time so revoked secrets are never copied from memory.
  const copySecret = async (item: ProjectVaultItem) => {
    setCopied('')
    setError('')
    try {
      const value = await fetchSecretValue(item.id)
      if (value === null) return
      await navigator.clipboard.writeText(value)
      setCopied(item.id)
    } catch {
      setRevealed(old => { const next = { ...old }; delete next[item.id]; return next })
      setError('Could not copy this secret.')
    }
  }

  // --- Server Crew Project Vault Mode (#3596, approved mockup 6 Dec) ---
  // Only activate Project vault layout when viewing Apps/Secrets (not dedicated Gmail/Slack/Computer subviews).
  const isVaultKindsView = !itemKinds || itemKinds.every(k => k === 'mcp' || k === 'shared_secret')
  if (data?.project_vault_mode && isVaultKindsView) {
    const canEdit = Boolean(data.can_edit_project_vault) && !disabled
    const projectGroup = data.vaults.find(g => g.id === 'project_vault')
    const companyGroup = data.vaults.find(g => g.id === 'company')
    const personalGroup = data.vaults.find(g => g.id === 'yours')
    const showApps = activeTab === 'all' || activeTab === 'apps'
    const showKeys = activeTab === 'all' || activeTab === 'keys'

    const projectApps = showApps ? (projectGroup?.items.filter(i => i.kind === 'mcp') ?? []) : []
    const projectKeys = showKeys ? (projectGroup?.items.filter(i => i.kind === 'shared_secret') ?? []) : []
    const companyKeys = showKeys ? (companyGroup?.items.filter(i => i.kind === 'shared_secret') ?? []) : []
    const personalApps = showApps ? (personalGroup?.items.filter(i => i.kind === 'mcp') ?? []) : []
    const personalKeys = showKeys ? (personalGroup?.items.filter(i => i.kind === 'shared_secret') ?? []) : []
    const personalOpen = personalOpenOverride ?? !(personalGroup?.collapsed ?? true)

    const saveNewKey = async () => {
      const name = newKeyName.trim().toUpperCase().replace(/[^A-Z0-9_]/g, '_')
      if (!canEdit || !name || !newKeyValue) return
      setBusy(true)
      setError('')
      setNotice('')
      try {
        const { encrypted } = await secretsApi.encrypt(newKeyValue, workspacePath)
        await secretsApi.storeWorkflowSecret(workspacePath, name, encrypted)
        setAddingKey(false)
        setNewKeyName('')
        setNewKeyValue('')
        setNotice(`Saved ${name} to the Project vault.`)
        window.dispatchEvent(new Event(PROJECT_SECRETS_REFRESH_EVENT))
        await refresh()
      } catch (cause) {
        setError(errorMessage(cause, 'Could not save this key to the Project vault.'))
      } finally {
        setBusy(false)
      }
    }

    const saveEditedKey = async (item: ProjectVaultItem) => {
      if (!canEdit || !editingKeyValue.trim()) return
      const at = scopeRef.current
      setBusy(true)
      setError('')
      setNotice('')
      try {
        const { encrypted } = await secretsApi.encrypt(editingKeyValue, workspacePath)
        await secretsApi.storeWorkflowSecret(workspacePath, item.name, encrypted)
        if (scopeRef.current !== at) return
        setEditingKeyId(null)
        setEditingKeyValue('')
        setRevealed(old => { const next = { ...old }; delete next[item.id]; return next })
        if (copied === item.id) setCopied('')
        setNotice(`Updated ${item.name} in the Project vault.`)
        window.dispatchEvent(new Event(PROJECT_SECRETS_REFRESH_EVENT))
        await refresh()
      } catch (cause) {
        if (scopeRef.current === at) {
          setError(errorMessage(cause, `Could not update ${item.name} in the Project vault.`))
        }
      } finally {
        if (scopeRef.current === at) setBusy(false)
      }
    }

    const handleRemoveProjectItem = async (item: ProjectVaultItem) => {
      if (!canEdit || !data.crew_id) return
      setBusy(true)
      setError('')
      setNotice('')
      try {
        if (item.kind === 'shared_secret') {
          await removeProjectVaultSecret(data.crew_id, item.name)
          setRevealed(old => { const next = { ...old }; delete next[item.id]; return next })
          if (editingKeyId === item.id) {
            setEditingKeyId(null)
            setEditingKeyValue('')
          }
          setNotice(`Removed ${item.name} from the Project vault.`)
          window.dispatchEvent(new Event(PROJECT_SECRETS_REFRESH_EVENT))
        } else {
          await removeProjectVaultConnection(data.crew_id, item.id)
          setNotice(`Removed ${item.name} from the Project vault.`)
        }
        setConfirmRemove(null)
        await refresh()
      } catch (cause) {
        setError(errorMessage(cause, `Could not remove ${item.name}.`))
      } finally {
        setBusy(false)
      }
    }

    const handleSignInApp = async (item: ProjectVaultItem) => {
      if (!canEdit || !data.crew_id) return
      setBusy(true)
      setError('')
      setNotice('')
      try {
        const res = await signInProjectVaultConnection(data.crew_id, item.id)
        const authUrl = safeSignInUrl(res.auth_url)
        if (authUrl) {
          window.open(authUrl, '_blank', 'noopener,noreferrer')
          setNotice(`Opened sign-in for ${item.name}. Return here once finished.`)
        } else {
          await openDraft(`Reconnect ${item.provider || 'the app'} “${item.name}” (${item.id}) in this project's Project vault (crew_id: ${data.crew_id}). Return the sign-in link and verify discovery.`)
        }
        await refresh()
      } catch (cause) {
        setError(errorMessage(cause, `Could not start sign-in for ${item.name}.`))
      } finally {
        setBusy(false)
      }
    }

    const handleCopyPersonalToProject = async (item: ProjectVaultItem) => {
      if (!canEdit || !item.can_copy_to_project) return
      setBusy(true)
      setError('')
      setNotice('')
      try {
        const inventory = await copyPersonalSecretToProjectVault(workspacePath, item.id)
        setResult({ scope, inventory })
        onSelectionSaved?.(inventory)
        setNotice(`Copied ${item.name} into the Project vault (server-to-server; value never exposed).`)
        window.dispatchEvent(new Event(PROJECT_SECRETS_REFRESH_EVENT))
      } catch (cause) {
        setError(errorMessage(cause, `Could not copy ${item.name} to the Project vault.`))
      } finally {
        setBusy(false)
      }
    }

    const handleConnectApp = async () => {
      const label = newAppName.trim() || 'an app'
      setAddingApp(false)
      setNewAppName('')
      await openDraft(`Connect ${label} to this project's Project vault (crew_id: ${data.crew_id || ''}). Use manage_my_vaults with crew_id so sign-in happens safely in the browser and verify discovery.`)
    }

    return (
      <section aria-label={title || 'Project vault'} className="space-y-4 text-sm" data-testid="crew-vault-panel" data-role={data.role || ''}>
        {/* Header bar with place badge and All / Apps / Secret keys filter tabs */}
        <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border pb-2">
          <div role="tablist" aria-label="Vault view filter" className="flex items-center gap-3 text-xs">
            {([['all', 'All'], ['apps', 'Services'], ['keys', 'Secret keys']] as const).map(([key, label]) => (
              <button
                key={key}
                type="button"
                role="tab"
                aria-selected={activeTab === key}
                onClick={() => setActiveTab(key)}
                className={`border-b-2 pb-1.5 font-medium transition-colors ${activeTab === key ? 'border-primary text-foreground' : 'border-transparent text-muted-foreground hover:text-foreground'}`}
              >
                {label}
              </button>
            ))}
          </div>
          <LocationBadge location={data.project_place || 'server'} />
        </div>

        {notice && (
          <div role="status" className="flex items-center justify-between gap-2 rounded-lg border border-primary/35 bg-primary/10 px-3 py-2 text-xs text-foreground">
            <span>{notice}</span>
            <Button type="button" size="xs" variant="ghost" onClick={() => setNotice('')}>Dismiss</Button>
          </div>
        )}

        {(error || setup.error) && (
          <div role="alert" className="flex items-center justify-between gap-2 rounded-lg border border-destructive/40 bg-destructive/10 px-3 py-2 text-xs text-destructive">
            <span>{error || setup.error}</span>
            <Button type="button" size="xs" variant="ghost" onClick={() => { setError(''); void refresh() }}>Retry</Button>
          </div>
        )}

        {data.notices.map(msg => (
          <p key={msg} role="status" className="rounded-lg border border-border bg-muted/40 px-3 py-2 text-xs text-muted-foreground">{msg}</p>
        ))}

        {!canEdit && (
          <div data-testid="crew-vault-readonly-banner" className="rounded-lg border border-sky-500/35 bg-sky-500/10 px-3 py-2 text-xs text-foreground">
            You use this project&apos;s shared apps and keys in chat. Only the project&apos;s owner and co-owners can change the Project vault — ask an owner to add or remove items.
          </div>
        )}

        {/* 1. Project vault section */}
        <div className="overflow-hidden rounded-lg border border-border bg-card" data-testid="project-vault-section">
          <div className="flex flex-wrap items-start justify-between gap-2 border-b border-border bg-muted/40 px-3.5 py-2.5">
            <div className="min-w-0 flex-1">
              <div className="text-xs font-semibold text-foreground">Project vault · shared with owner &amp; co-owners</div>
              <div className="mt-0.5 text-xs text-muted-foreground">Every chat, agent, schedule, and workflow in this project uses everything here automatically.</div>
            </div>
            {canEdit && (
              <div className="flex shrink-0 items-center gap-1.5">
                {showApps && (
                  <Button type="button" size="xs" variant="outline" disabled={busy} onClick={() => { setAddingApp(v => !v); setAddingKey(false); setEditingKeyId(null); setEditingKeyValue('') }}>
                    <Plus className="h-3 w-3" />App
                  </Button>
                )}
                {showKeys && (
                  <Button type="button" size="xs" variant="default" disabled={busy} onClick={() => { setAddingKey(v => !v); setAddingApp(false); setEditingKeyId(null); setEditingKeyValue('') }}>
                    <Plus className="h-3 w-3" />Key
                  </Button>
                )}
              </div>
            )}
          </div>

          <div className="divide-y divide-border">
            {projectApps.map(item => {
              const healthy = item.status === 'connected'
              return (
                <div key={`mcp:${item.id}`} data-item-kind="mcp" data-item-id={item.id} className="flex min-h-12 flex-wrap items-center gap-2.5 px-3.5 py-2">
                  <Plug className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
                  <div className="min-w-0 flex-1">
                    <div className="truncate font-medium text-foreground" title={item.name}>{item.name || item.provider}</div>
                    <div className="mt-0.5 flex flex-wrap items-center gap-1.5 text-xs text-muted-foreground">
                      {item.provider && <span>{item.provider}</span>}
                      {item.provider && <span aria-hidden="true">·</span>}
                      <span className="inline-flex items-center gap-1.5">
                        <span className={`h-2 w-2 rounded-full ${healthy ? 'bg-emerald-500' : 'bg-red-500'}`} />
                        {healthy ? 'Connected' : 'Needs sign-in'}
                      </span>
                    </div>
                  </div>
                  <div className="flex shrink-0 items-center gap-1">
                    {canEdit && !healthy && (
                      <Button type="button" size="xs" variant="default" disabled={busy} onClick={() => void handleSignInApp(item)}>Sign in</Button>
                    )}
                    {canEdit && item.can_remove && (
                      confirmRemove === item.id ? (
                        <>
                          <Button type="button" size="xs" variant="destructive" disabled={busy} onClick={() => void handleRemoveProjectItem(item)}>Remove</Button>
                          <Button type="button" size="xs" variant="ghost" disabled={busy} onClick={() => setConfirmRemove(null)}>Cancel</Button>
                        </>
                      ) : (
                        <Button type="button" size="xs" variant="ghost" disabled={busy} onClick={() => setConfirmRemove(item.id)}>Remove</Button>
                      )
                    )}
                  </div>
                </div>
              )
            })}

            {projectKeys.map(item => {
              const shownValue = revealed[item.id]
              const isEditing = editingKeyId === item.id
              return (
                <div key={`shared_secret:${item.id}`} data-item-kind="shared_secret" data-item-id={item.id} className="flex min-h-12 flex-wrap items-center gap-2.5 px-3.5 py-2">
                  <KeyRound className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
                  <div className="min-w-0 flex-1">
                    <div className="truncate font-mono text-xs font-medium text-foreground" title={item.name}>{item.name}</div>
                    <div className="mt-0.5 text-xs text-muted-foreground">
                      Used as <span className="font-mono">$SECRET_{item.name}</span>
                    </div>
                  </div>
                  <div className="flex shrink-0 items-center gap-1">
                    {item.can_reveal ? (
                      <>
                        <Button type="button" size="xs" variant="ghost" disabled={Boolean(revealing[item.id])} aria-label={shownValue !== undefined ? `Hide ${item.name}` : `View ${item.name}`} onClick={() => void toggleReveal(item)}>
                          {shownValue !== undefined ? <EyeOff className="h-3.5 w-3.5" /> : <Eye className="h-3.5 w-3.5" />}
                          <span className="ml-1">{shownValue !== undefined ? 'Hide' : 'View'}</span>
                        </Button>
                        <Button type="button" size="xs" variant="ghost" aria-label={copied === item.id ? `Copied ${item.name}` : `Copy ${item.name}`} onClick={() => void copySecret(item)}>
                          {copied === item.id ? <Check className="h-3.5 w-3.5 text-emerald-600 dark:text-emerald-400" /> : <Copy className="h-3.5 w-3.5" />}
                          <span className="ml-1">{copied === item.id ? 'Copied' : 'Copy'}</span>
                        </Button>
                      </>
                    ) : (
                      <span className="rounded-full border border-border bg-muted/60 px-2 py-0.5 text-[11px] font-medium text-muted-foreground">Shared by project</span>
                    )}
                    {canEdit && (
                      <Button
                        type="button"
                        size="xs"
                        variant="ghost"
                        disabled={busy}
                        aria-label={`Edit ${item.name}`}
                        aria-expanded={isEditing}
                        onClick={() => {
                          if (isEditing) {
                            setEditingKeyId(null)
                            setEditingKeyValue('')
                          } else {
                            setEditingKeyId(item.id)
                            setEditingKeyValue('')
                            setConfirmRemove(null)
                            setAddingKey(false)
                            setAddingApp(false)
                            setError('')
                            setNotice('')
                          }
                        }}
                      >
                        <Pencil className="h-3.5 w-3.5" aria-hidden="true" />
                        <span className="ml-1">Edit</span>
                      </Button>
                    )}
                    {canEdit && item.can_remove && (
                      confirmRemove === item.id ? (
                        <>
                          <Button type="button" size="xs" variant="destructive" disabled={busy} onClick={() => void handleRemoveProjectItem(item)}>Delete</Button>
                          <Button type="button" size="xs" variant="ghost" disabled={busy} onClick={() => setConfirmRemove(null)}>Cancel</Button>
                        </>
                      ) : (
                        <Button
                          type="button"
                          size="xs"
                          variant="ghost"
                          disabled={busy}
                          onClick={() => {
                            setConfirmRemove(item.id)
                            if (isEditing) {
                              setEditingKeyId(null)
                              setEditingKeyValue('')
                            }
                          }}
                        >
                          Remove
                        </Button>
                      )
                    )}
                  </div>
                  {canEdit && isEditing && (
                    <form
                      aria-label={`Edit secret ${item.name}`}
                      className="basis-full space-y-2 rounded-md border border-border bg-muted/30 px-3 py-2.5"
                      onSubmit={event => { event.preventDefault(); void saveEditedKey(item) }}
                    >
                      <SecretField
                        label={`New value for ${item.name}`}
                        value={editingKeyValue}
                        onChange={setEditingKeyValue}
                        placeholder="Enter new secret value"
                        disabled={busy}
                      />
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <span className="text-xs text-muted-foreground">Replaces the saved value for everyone working in this project.</span>
                        <div className="flex items-center gap-1.5">
                          <Button type="button" size="xs" variant="ghost" disabled={busy} onClick={() => { setEditingKeyId(null); setEditingKeyValue('') }}>Cancel</Button>
                          <Button type="submit" size="xs" disabled={busy || !editingKeyValue.trim()}>Save changes</Button>
                        </div>
                      </div>
                    </form>
                  )}
                  {shownValue !== undefined && (
                    <div className="flex basis-full items-center gap-2 rounded-md border border-border bg-muted/50 px-2.5 py-1.5">
                      <code className="min-w-0 flex-1 break-all font-mono text-xs text-foreground">{shownValue}</code>
                      <Button type="button" size="xs" variant="ghost" onClick={() => setRevealed(old => { const next = { ...old }; delete next[item.id]; return next })}>Hide</Button>
                    </div>
                  )}
                </div>
              )
            })}

            {projectApps.length === 0 && projectKeys.length === 0 && (
              <div className="px-3.5 py-5 text-center text-xs text-muted-foreground">
                <p>No apps or keys in this Project vault yet.</p>
                {canEdit ? (
                  <div className="mt-2.5 flex flex-wrap justify-center gap-2">
                    {showKeys && <Button type="button" size="xs" variant="default" onClick={() => { setAddingKey(true); setAddingApp(false) }}>+ Add secret key</Button>}
                    {showApps && <Button type="button" size="xs" variant="outline" onClick={() => { setAddingApp(true); setAddingKey(false) }}>+ Connect app</Button>}
                  </div>
                ) : (
                  <p className="mt-1">Ask a project owner to add shared apps or keys here.</p>
                )}
              </div>
            )}
          </div>

          {canEdit && addingKey && (
            <form
              aria-label="Add key to Project vault"
              className="space-y-2.5 border-t border-border bg-muted/30 px-3.5 py-3"
              onSubmit={event => { event.preventDefault(); void saveNewKey() }}
            >
              <div className="text-xs font-semibold text-foreground">Add a key to this Project vault</div>
              <div className="grid gap-2 sm:grid-cols-2">
                <Input aria-label="Secret key name" className="font-mono text-xs" placeholder="KEY_NAME (e.g. STRIPE_KEY)" value={newKeyName} disabled={busy} onChange={e => setNewKeyName(e.target.value)} required />
                <SecretField label="Secret value" value={newKeyValue} onChange={setNewKeyValue} disabled={busy} />
              </div>
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="text-xs text-muted-foreground">Shared with everyone working in this project.</span>
                <div className="flex items-center gap-1.5">
                  <Button type="button" size="xs" variant="ghost" disabled={busy} onClick={() => { setAddingKey(false); setNewKeyName(''); setNewKeyValue('') }}>Cancel</Button>
                  <Button type="submit" size="xs" disabled={busy || !newKeyName.trim() || !newKeyValue}>Save to project vault</Button>
                </div>
              </div>
            </form>
          )}

          {canEdit && addingApp && (
            <div className="space-y-2 border-t border-border bg-muted/30 px-3.5 py-3">
              <div className="text-xs font-semibold text-foreground">Connect an app to this Project vault</div>
              <div className="flex flex-wrap items-center gap-2">
                <Input aria-label="App name" className="min-w-40 flex-1 text-xs" placeholder="App name (e.g. Sentry · Prod)" value={newAppName} disabled={busy} onChange={e => setNewAppName(e.target.value)} />
                <Button type="button" size="xs" disabled={busy} onClick={() => void handleConnectApp()}>Connect in chat</Button>
                <Button type="button" size="xs" variant="ghost" disabled={busy} onClick={() => { setAddingApp(false); setNewAppName('') }}>Cancel</Button>
              </div>
              <p className="text-xs text-muted-foreground">Opens chat with <span className="font-mono">manage_my_vaults</span> for this project so sign-in happens safely in the browser.</p>
            </div>
          )}
        </div>

        {/* 2. Company keys section */}
        {showKeys && companyKeys.length > 0 && (
          <div className="overflow-hidden rounded-lg border border-border bg-card" data-testid="company-keys-section">
            <div className="border-b border-border bg-muted/40 px-3.5 py-2.5">
              <div className="text-xs font-semibold text-foreground">Organization keys</div>
              <div className="mt-0.5 text-xs text-muted-foreground">Available automatically across online projects. A Project vault key with the same name takes priority.</div>
            </div>
            <div className="divide-y divide-border">
              {companyKeys.map(item => (
                <div key={`company:${item.id}`} data-item-kind="shared_secret" data-item-id={item.id} className="flex min-h-12 flex-wrap items-center gap-2.5 px-3.5 py-2">
                  <Building2 className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
                  <div className="min-w-0 flex-1">
                    <div className="truncate font-mono text-xs font-medium text-foreground">{item.name}</div>
                    <div className="mt-0.5 text-xs text-muted-foreground">Organization key · used automatically</div>
                  </div>
                  <div className="flex shrink-0 items-center gap-1.5">
                    {item.overridden_by_project ? (
                      <span className="rounded-full border border-amber-500/40 bg-amber-500/10 px-2 py-0.5 text-[11px] font-medium text-amber-700 dark:text-amber-300" title="This project's own key with the same name is used instead">
                        Overridden by project key
                      </span>
                    ) : (
                      <span className="rounded-full border border-border bg-muted/60 px-2 py-0.5 text-[11px] font-medium text-muted-foreground">Active</span>
                    )}
                  </div>
                </div>
              ))}
            </div>
          </div>
        )}

        {/* 3. Your personal vault section (starts collapsed on online projects per owner decision, 6 Dec) */}
        {(personalApps.length > 0 || personalKeys.length > 0) && (
          <details
            data-testid="personal-vault-section"
            open={personalOpen}
            onToggle={event => setPersonalOpenOverride((event.currentTarget as HTMLDetailsElement).open)}
            className="overflow-hidden rounded-lg border border-border bg-card"
          >
            <summary className="flex cursor-pointer list-none items-start justify-between gap-2 bg-muted/40 px-3.5 py-2.5">
              <div className="min-w-0 flex-1">
                <div className="text-xs font-semibold text-foreground">Your personal vault (your own turns only)</div>
                <div className="mt-0.5 text-xs text-muted-foreground">
                  Your personal apps and keys on the server join your own chats, schedules, Watchers, and own-agent messages here — never teammates, bots, webhooks, or workflows.
                </div>
              </div>
              <ChevronDown className={`mt-0.5 h-4 w-4 shrink-0 text-muted-foreground transition-transform ${personalOpen ? 'rotate-180' : ''}`} aria-hidden="true" />
            </summary>
            <div className="divide-y divide-border border-t border-border">
              {personalApps.map(item => {
                const isServer = item.location !== 'mac'
                return (
                  <div key={`personal-mcp:${item.id}`} data-item-kind="mcp" data-item-id={item.id} className="flex min-h-12 flex-wrap items-center gap-2.5 px-3.5 py-2">
                    <Plug className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
                    <div className="min-w-0 flex-1">
                      <div className="truncate font-medium text-foreground" title={item.name}>{item.name || item.provider}</div>
                      <div className="mt-0.5 flex flex-wrap items-center gap-1.5 text-xs text-muted-foreground">
                        <LocationBadge location={item.location || 'server'} />
                        <span>{item.overridden_by_project ? 'Project app used instead' : isServer ? 'Active on your own turns' : 'Mac only (move to server to use here)'}</span>
                      </div>
                    </div>
                  </div>
                )
              })}
              {personalKeys.map(item => {
                const isServer = item.location !== 'mac'
                return (
                  <div key={`personal-secret:${item.id}`} data-item-kind="shared_secret" data-item-id={item.id} className="flex min-h-12 flex-wrap items-center gap-2.5 px-3.5 py-2">
                    <KeyRound className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
                    <div className="min-w-0 flex-1">
                      <div className="truncate font-mono text-xs font-medium text-foreground" title={item.name}>{item.name}</div>
                      <div className="mt-0.5 flex flex-wrap items-center gap-1.5 text-xs text-muted-foreground">
                        <LocationBadge location={item.location || 'server'} />
                        <span>{item.overridden_by_project ? 'Project vault key used instead' : isServer ? 'Active on your own turns only' : 'Mac only'}</span>
                      </div>
                    </div>
                    <div className="flex shrink-0 items-center gap-1">
                      {canEdit && item.can_copy_to_project && (
                        <Button type="button" size="xs" variant="outline" disabled={busy} onClick={() => void handleCopyPersonalToProject(item)}>
                          Copy to project
                        </Button>
                      )}
                    </div>
                  </div>
                )
              })}
            </div>
          </details>
        )}
      </section>
    )
  }

  // --- Mac project / Legacy personal-selection mode ---
  const groups = data?.vaults
    .map(vault => ({ ...vault, items: vault.items.filter(item => !itemKinds || itemKinds.includes(item.kind)) }))
    .filter(vault => vault.items.length > 0)

  const row = (item: ProjectVaultItem, groupName: string) => {
    const secret = item.kind === 'shared_secret'
    const Icon = secret ? KeyRound : item.kind === 'computer' ? Laptop : Plug
    const healthy = item.status === 'connected' || item.status === 'online'
    const status = item.kind === 'computer' ? (healthy ? 'Online' : 'Offline') : healthy ? 'Connected' : 'Needs attention'
    const shownValue = secret ? revealed[item.id] : undefined
    const canOfferTeam = team && item.source === 'you' && !item.everywhere && !item.id.startsWith('srv_') && (item.kind === 'mcp' || secret)
    const hasActions = item.can_move || item.can_reveal || renderItemActions || canOfferTeam
    const expanded = !compact || actionsId === item.id
    const origin = item.source || groupName
    const place = item.everywhere ? 'All my computers' : item.location === 'mac' ? 'This Mac' : item.location === 'server' ? 'Server' : ''
    const name = item.name || item.provider
    return (
      <div key={`${item.kind}:${item.id}`} data-item-kind={item.kind} data-item-id={item.id}
        className={compact ? 'flex min-w-0 flex-wrap items-center gap-x-2.5 gap-y-1.5 px-1 py-2' : 'flex min-h-12 flex-wrap items-center gap-3 px-3 py-2'}>
        <Checkbox aria-label={`Use ${name} from ${groupName}`} checked={item.selected} disabled={disabled || busy || !item.can_select} onCheckedChange={() => { void toggle(item) }} />
        {!compact && <Icon className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />}
        <div className={compact ? 'min-w-0 flex-1' : 'contents'}>
          <button type="button" disabled={disabled} onClick={() => { void openDraft(vaultItemDraft(item, groupName)) }} className={`min-w-0 text-left hover:underline ${compact ? 'block w-full [overflow-wrap:anywhere]' : 'flex-1 basis-40 truncate'} ${secret ? 'font-mono text-xs' : ''}`} title={name}>{name}</button>
          {compact && <div className="mt-0.5 break-words text-xs text-muted-foreground">{[origin === 'you' ? 'You' : origin, place].filter(Boolean).join(' · ')}</div>}
        </div>
        {compact && hasActions && <button type="button" aria-label={`Actions for ${name}`} aria-expanded={expanded}
          className="grid h-8 w-8 shrink-0 place-items-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground aria-expanded:bg-muted"
          onClick={() => { setActionsId(expanded ? undefined : item.id); setRevealed({}) }}>
          <MoreHorizontal className="h-4 w-4" aria-hidden="true" />
        </button>}
        {expanded && <div className={compact ? 'flex basis-full flex-wrap items-center gap-2 pl-7' : 'ml-auto flex flex-wrap items-center gap-3'}>
          {item.can_move || item.everywhere
            ? <VaultPlaceMenu item={item} disabled={disabled} onError={setError} onMoved={async message => {
                setRevealed(old => { const next = { ...old }; delete next[item.id]; return next })
                setNotice(message)
                await refresh()
              }} />
            : <LocationBadge location={item.location} />}
          {!compact && (flat || item.source) && <span className="text-xs text-muted-foreground">{flat ? (item.source || groupName) : `(${item.source})`}</span>}
          {secret && item.can_reveal && (
            <div className="flex shrink-0 items-center gap-0.5">
              <Button type="button" size="xs" variant="ghost" disabled={Boolean(revealing[item.id])} aria-label={shownValue !== undefined ? `Hide ${item.name}` : `View ${item.name}`} title={shownValue !== undefined ? 'Hide secret value' : 'View secret value'} onClick={() => { void toggleReveal(item) }}>
                {shownValue !== undefined ? <EyeOff className="h-3.5 w-3.5" /> : <Eye className="h-3.5 w-3.5" />}
              </Button>
              <Button type="button" size="xs" variant="ghost" aria-label={copied === item.id ? `Copied ${item.name}` : `Copy ${item.name}`} title={copied === item.id ? 'Copied' : 'Copy secret value'} onClick={() => { void copySecret(item) }}>
                {copied === item.id ? <Check className="h-3.5 w-3.5 text-emerald-600 dark:text-emerald-400" /> : <Copy className="h-3.5 w-3.5" />}
              </Button>
            </div>
          )}
          {renderItemActions?.(item)}
          {team && canOfferTeam && <AddToTeamControl team={team} kind={secret ? 'secret' : 'app'} id={secret ? item.name : item.id} provider={item.provider} signIn={item.sign_in} />}
          {!secret && <span className="flex shrink-0 items-center gap-1.5 text-xs text-muted-foreground" title={status}><span aria-label={status} className={`h-2 w-2 rounded-full ${healthy ? 'bg-emerald-500' : 'bg-red-500'}`} />{status}</span>}
        </div>}
        {expanded && shownValue !== undefined && (
          <div className="flex basis-full items-center gap-2 rounded-md border border-border bg-muted/40 px-2.5 py-1.5 pl-10">
            <code className="min-w-0 flex-1 break-all font-mono text-xs text-foreground">{shownValue}</code>
            <Button type="button" size="xs" variant="ghost" onClick={() => setRevealed(old => { const next = { ...old }; delete next[item.id]; return next })}>Hide</Button>
          </div>
        )}
        {item.used_in && item.used_in.length > 0 && <span className="basis-full pl-10 text-xs text-muted-foreground">Used in: {item.used_in.join(', ')}</span>}
      </div>
    )
  }

  const seen = new Set<string>()
  const flatRows = groups?.flatMap(group => group.items.map(item => ({ item, groupName: group.name }))).filter(({ item }) => {
    const key = `${item.kind}:${item.id}`
    if (seen.has(key)) return false
    seen.add(key)
    return true
  })

  const search = query.trim().toLowerCase()
  const visibleRows = compact && search ? flatRows?.filter(({ item }) => item.name.toLowerCase().includes(search)) : flatRows

  return (
    <section aria-label={title || (secretsOnly ? 'Shared secrets' : 'Integrations')} className="space-y-4 text-sm">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="text-xs text-muted-foreground">{secretsOnly ? 'Select the secrets this project can use.' : 'Tick what this project uses. Ask in chat to connect an app or add a secret.'}</p>
        {!compact && <LocationBadge location={data?.project_place} />}
      </div>
      {(error || setup.error) && <p role="alert" className="text-xs text-destructive">{error || setup.error}</p>}
      {notice && <p role="status" className="text-xs text-muted-foreground">{notice}</p>}
      {!data && !error && <p role="status" className="text-muted-foreground">Loading integrations…</p>}
      {data && !secretsOnly && (
        <label className="flex items-center gap-3 rounded-lg border border-border px-3 py-2.5">
          <Checkbox aria-label="Use all my apps automatically" checked={data.use_all_vault_apps} disabled={disabled || busy} onCheckedChange={() => { void toggle('all_vault_apps') }} />
          <span className="min-w-0 flex-1">
            <span className="block font-medium">Use all my apps automatically</span>
            <span className="block text-xs text-muted-foreground">{data.use_all_vault_apps ? 'This project can use every Vault app you can use. Untick an app below to choose them yourself.' : 'This project uses only the apps ticked below.'}</span>
          </span>
        </label>
      )}
      {team?.line && <p role="status" className="text-xs text-muted-foreground">{team.line}</p>}
      {data?.notices.map(noticeLine => <p key={noticeLine} role="status" className="text-xs text-muted-foreground">{noticeLine}</p>)}
      {groups?.length === 0 && <p className="py-4 text-muted-foreground">{secretsOnly ? 'No secrets are available to this project yet.' : 'No accounts or secrets yet. Ask this chat to connect your first app.'}</p>}
      {flat ? (
        <>
          {compact && Boolean(flatRows?.length) && <Input type="search" aria-label="Search secrets" placeholder="Search by name" value={query}
            onChange={event => { setQuery(event.target.value); setActionsId(undefined); setRevealed({}) }} />}
          {compact && search && visibleRows?.length === 0 && <p role="status" className="text-sm text-muted-foreground">No matching secrets.</p>}
          <div className={compact ? 'divide-y divide-border/60' : 'divide-y divide-border rounded-lg border border-border'} aria-label="Secret list">{visibleRows?.map(({ item, groupName }) => row(item, groupName))}</div>
        </>
      ) : (
        groups?.map(vault => (
          <details key={`${scope}:${vault.id}`} open={!vault.collapsed} className="overflow-hidden rounded-lg border border-border">
            <summary className="cursor-pointer px-3 py-2.5"><span className="font-medium">{vault.name}</span><span className="ml-2 text-xs text-muted-foreground">{vault.sharing}</span></summary>
            <div className="divide-y divide-border border-t border-border">
              {vault.items.map(item => row(item, vault.name))}
            </div>
          </details>
        ))
      )}
    </section>
  )
}
