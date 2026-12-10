import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { RefreshCw, X } from 'lucide-react'
import { agentApi } from '../../services/api'
import { llmConfigService, type AccountLimitsView } from '../../services/llm-config-api'
import { useShallow } from 'zustand/react/shallow'
import { useChatStore } from '../../stores/useChatStore'
import { closeLimitsPanel, useLimitsPanelOpen } from '../../utils/chatLimitsPanel'
import { captureChatIdentity, isChatIdentityCurrent } from '../../utils/chatIdentity'
import { openWorkspaceSettings } from '../../utils/workspaceSettingsNavigation'
import { TID } from '../../testids'
import { ADMIN_MANAGED_ACCOUNT_LABEL } from '../../utils/providerAccountLabels'
import { changeChatContext } from '../../products/work/ChatContextItems'
import { workChatModelsQueryKey } from '../../products/work/useWorkChatModels'
import { ownDefaultConnectionId, useWorkModelSources } from '../../products/work/useWorkModelChoices'
import { MachineAIAccountsModal } from '../../products/work/MachineAITools'
import { useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import { remoteProjectConnection } from '../../utils/remoteSessions'
import { accountConfigured, accountUsable } from '../providers/ProviderAccounts'
import type { AgentProfileProviderOption } from '../../utils/agentProfileCapabilities'

const usd = (n: number) => `$${n.toFixed(2)}`

const PROVIDER_DISPLAY_NAMES: Record<string, string> = {
  'claude-code': 'Claude Code',
  'codex-cli': 'Codex',
  'cursor-cli': 'Cursor',
  'muse-cli': 'Muse',
  'pi-cli': 'Pi',
  'agy-cli': 'Antigravity',
  'gemini-cli': 'Gemini CLI',
  anthropic: 'Anthropic',
  openai: 'OpenAI',
  openrouter: 'OpenRouter',
  vertex: 'Vertex AI',
  bedrock: 'Bedrock',
  azure: 'Azure OpenAI',
  'z-ai': 'Z.AI',
  minimax: 'MiniMax',
  'minimax-coding-plan': 'MiniMax',
}

function providerDisplayName(provider: string, optionLabel?: string, manifestLabel?: string): string {
  if (optionLabel) return optionLabel
  if (manifestLabel) return manifestLabel
  const key = provider.trim().toLowerCase()
  return PROVIDER_DISPLAY_NAMES[key] || provider
}

function formatWindowLabel(raw: string): string {
  const trimmed = raw.trim()
  const lower = trimmed.toLowerCase()
  if (lower === 'five_hour' || lower === '5-hour limit' || lower === '5-hour' || lower === '5h') return '5h'
  if (lower === 'seven_day' || lower === 'weekly limit' || lower === '7-day' || lower === '7d') return '7d'
  if (lower === 'monthly' || lower === 'monthly limit') return 'Monthly'
  if (lower.startsWith('weekly · ')) return `7d · ${trimmed.slice('Weekly · '.length)}`
  if (lower.startsWith('seven_day_')) return `7d · ${trimmed.slice('seven_day_'.length).replace(/_/g, ' ')}`
  return trimmed.replace(/_/g, ' ')
}

function formatReset(iso?: string): string {
  if (!iso) return ''
  const date = new Date(iso)
  if (Number.isNaN(date.getTime())) return ''
  const now = new Date()
  const sameDay = date.toDateString() === now.toDateString()
  return sameDay
    ? date.toLocaleTimeString(undefined, { hour: 'numeric', minute: '2-digit' })
    : date.toLocaleString(undefined, { weekday: 'short', hour: 'numeric', minute: '2-digit' })
}

function accountStatusLabel(account: AccountLimitsView): string {
  if (account.paused || account.status === 'Paused') return 'Paused'
  if (account.sign_in?.needed || account.status === 'Sign-in needed') return 'Sign-in needed'
  const windows = account.snapshot?.windows ?? []
  if (windows.some(w => w.used_percent >= 100) || account.status === 'Limit reached') return 'Limit reached'
  if (windows.some(w => w.used_percent >= 80)) return 'Near limit'
  if (account.billing === 'api_key') return 'API key'
  if (account.status) return account.status
  return 'Ready'
}

function badgeToneClass(status: string): string {
  if (status === 'Ready' || status === 'API key') return 'bg-emerald-500/15 text-emerald-700 dark:text-emerald-300'
  if (status === 'Near limit') return 'bg-amber-500/15 text-amber-700 dark:text-amber-300'
  if (status === 'Limit reached' || status === 'Sign-in needed') return 'bg-destructive/15 text-destructive'
  return 'bg-muted text-muted-foreground'
}

function barToneClass(percent: number): string {
  if (percent >= 100) return 'bg-destructive'
  if (percent >= 80) return 'bg-amber-500'
  return 'bg-emerald-500'
}

function displayAccountName(account: AccountLimitsView, providerLabel: string, onThisMac = false, machineName?: string): string {
  const name = (account.name || '').trim()
  if (account.shared_server && (!name || name === ADMIN_MANAGED_ACCOUNT_LABEL || name === 'Shared server account')) {
    return `${providerLabel} · ${machineName || (onThisMac ? 'This Mac' : 'Company')}`
  }
  return name || providerLabel
}

function tightestWindow(windows: Array<{ label: string; used_percent: number; resets_at?: string }>) {
  if (windows.length === 0) return null
  return windows.reduce((best, w) => (w.used_percent > best.used_percent ? w : best), windows[0])
}

function pickModelForOption(option: AgentProfileProviderOption, allowedModels: string[] | undefined, currentProvider: string | undefined, currentModel: string | undefined): string {
  const offered = option.models && option.models.length > 0 ? option.models : undefined
  const allowed = allowedModels && allowedModels.length > 0 ? allowedModels : undefined
  const isOk = (id?: string) => {
    if (!id) return false
    if (offered && !offered.some(m => m.toLowerCase() === id.toLowerCase())) return false
    if (allowed && !allowed.some(m => m.toLowerCase() === id.toLowerCase())) return false
    return true
  }
  if (currentProvider && option.provider && currentProvider.toLowerCase() === option.provider.toLowerCase() && isOk(currentModel)) {
    return currentModel!
  }
  if (option.model_id && isOk(option.model_id)) return option.model_id
  if (allowed) {
    const match = allowed.find(id => isOk(id))
    if (match) return match
  }
  if (offered) {
    const match = offered.find(id => isOk(id))
    if (match) return match
  }
  return option.model_id || ''
}

function statusSortRank(status: string, sameProvider: boolean): number {
  const ready = status === 'Ready' || status === 'API key' || status === 'Near limit'
  if (ready && sameProvider) return 0
  if (ready) return 1
  if (status === 'Sign-in needed' || status === 'Limit reached') return 2
  if (status === 'Not checked yet') return 3
  return 4
}

/** Zero-token /limits panel rendered above the message box (like /btw); Escape closes it (#4859). */
export const LimitsPanel: React.FC<{ tabId: string; busy?: boolean }> = ({ tabId, busy = false }) => {
  const open = useLimitsPanelOpen(tabId)
  const { sessionId, meta } = useChatStore(useShallow(state => {
    const tab = state.chatTabs[tabId]
    return {
      sessionId: tab?.sessionId || '',
      meta: tab?.metadata,
    }
  }))
  const queryClient = useQueryClient()

  const [accounts, setAccounts] = useState<AccountLimitsView[] | null>(null)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [search, setSearch] = useState('')
  const [switchingId, setSwitchingId] = useState<string | null>(null)
  const [refreshedAt, setRefreshedAt] = useState('')
  const [machineAccountsOpen, setMachineAccountsOpen] = useState(false)

  const profileId = meta?.agentProfileId || ''
  const onlineProject = meta?.agentProfileOnlineProject
  const projectId = onlineProject?.id || meta?.agentProfileProjectId || ''
  const isOnlineSSH = onlineProject?.kind === 'ssh'
  const serverConnection = onlineProject && !isOnlineSSH ? (onlineProject.connection || undefined) : undefined
  const sshConnectionId = isOnlineSSH
    ? onlineProject.connection
    : (serverConnection ? undefined : (projectId ? remoteProjectConnection(projectId) : undefined))
  const sshMachine = useConnectedWorkStore(state => sshConnectionId ? state.connections.find(entry => entry.id === sshConnectionId && entry.kind === 'ssh') : undefined)
  const sourceConnection = serverConnection || sshMachine?.id || (isOnlineSSH ? onlineProject?.connection : undefined)
  const key = meta?.agentProfileConversationKey
  const conversationKey = key && (key === projectId || key.startsWith(`${projectId}:chat:`)) ? key : meta?.agentProfileIsDefaultAgent ? projectId : ''
  const workspacePath = sourceConnection ? '' : (meta?.agentProfileWorkspace || '')
  const canSwitch = Boolean(meta?.agentProfileCanOpenModels && !meta.isViewOnly && meta.agentProfileTabCanWrite !== false && projectId && conversationKey && profileId)
  const onThisMac = !sourceConnection && typeof window !== 'undefined' && window.electronAPI?.getDesktopConnection?.() === 'local'

  const sources = useWorkModelSources({
    profileId,
    profileVersion: meta?.agentProfileVersion,
    accountProduct: profileId,
    workspacePath,
    connection: sourceConnection,
    enabled: Boolean(open && profileId && projectId),
  })

  const viaConnectionsKey = useMemo(
    () => Array.from(new Set((sources.accounts ?? []).map(conn => conn.via_connection).filter((id): id is string => Boolean(id)))).sort().join(','),
    [sources.accounts],
  )
  const sourcesAccountsRef = useRef(sources.accounts)
  sourcesAccountsRef.current = sources.accounts

  const loadSeqRef = useRef(0)
  const loadLimits = useCallback(async () => {
    const seq = ++loadSeqRef.current
    const identity = captureChatIdentity()
    setLoading(true)
    setError('')
    try {
      const primary = await (sourceConnection ? llmConfigService.getAccountLimits(sourceConnection) : llmConfigService.getAccountLimits())
      const primaryList = Array.isArray(primary) ? primary : []
      const syncedAccounts = (sourcesAccountsRef.current ?? []).filter(conn => Boolean(conn.via_connection))
      const viaIds = viaConnectionsKey ? viaConnectionsKey.split(',') : []
      const companyViews: AccountLimitsView[] = []
      if (viaIds.length > 0 && syncedAccounts.length > 0) {
        const fetched = await Promise.all(viaIds.map(async viaId => {
          try {
            const list = sourceConnection
              ? await llmConfigService.getAccountLimits(sourceConnection, viaId)
              : await llmConfigService.getAccountLimits(viaId)
            return [viaId, Array.isArray(list) ? list : []] as const
          } catch {
            return [viaId, [] as AccountLimitsView[]] as const
          }
        }))
        const byVia = new Map(fetched)
        const existingIds = new Set(primaryList.map(item => item.account_id))
        for (const conn of syncedAccounts) {
          if (!conn.via_connection || existingIds.has(conn.id)) continue
          const remoteList = byVia.get(conn.via_connection) ?? []
          const match = conn.own_on_server
            ? remoteList.find(item => item.provider === conn.provider && !item.shared_server)
            : remoteList.find(item => item.provider === conn.provider && item.account_id === `global:${conn.provider}`)
          companyViews.push({
            account_id: conn.id,
            provider: conn.provider,
            name: conn.display_name,
            owner: match?.owner || 'Company server',
            shared_server: !conn.own_on_server,
            accent_color: conn.accent_color || match?.accent_color,
            paused: Boolean(conn.paused || match?.paused),
            snapshot: match?.snapshot,
            sign_in: match?.sign_in,
            status: match?.status || 'Not checked yet',
            billing: match?.billing,
            spend: match?.spend,
          })
          existingIds.add(conn.id)
        }
      }
      if (loadSeqRef.current !== seq || !isChatIdentityCurrent(identity)) return
      setAccounts([...primaryList, ...companyViews])
      setRefreshedAt(new Date().toLocaleTimeString(undefined, { hour: 'numeric', minute: '2-digit' }))
    } catch {
      if (loadSeqRef.current !== seq || !isChatIdentityCurrent(identity)) return
      setError('Could not load account limits. Try refreshing or open Settings → AI accounts.')
    } finally {
      if (loadSeqRef.current === seq) setLoading(false)
    }
  }, [sourceConnection, viaConnectionsKey])

  useEffect(() => {
    if (!open) return
    void loadLimits()
  }, [open, loadLimits])

  useEffect(() => {
    if (!open) return
    const onKey = (event: KeyboardEvent) => {
      if (event.key !== 'Escape' || event.defaultPrevented) return
      closeLimitsPanel(tabId)
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [open, tabId])

  const optionsByProvider = useMemo(() => {
    const map = new Map<string, AgentProfileProviderOption>()
    for (const opt of sources.options) {
      const provider = (opt.provider || '').toLowerCase()
      if (provider && !map.has(provider)) map.set(provider, opt)
    }
    return map
  }, [sources.options])

  const manifestLabelsByProvider = useMemo(() => {
    const map = new Map<string, string>()
    for (const entry of sources.providerManifest ?? []) {
      const provider = (entry.id || '').toLowerCase()
      if (provider && entry.display_name) map.set(provider, entry.display_name)
    }
    return map
  }, [sources.providerManifest])

  const connectionsById = useMemo(() => {
    const map = new Map<string, NonNullable<typeof sources.accounts>[number]>()
    for (const conn of sources.accounts ?? []) map.set(conn.id, conn)
    return map
  }, [sources.accounts])

  const selectedOption = sources.options.find(opt => opt.id === meta?.agentProfileEngine)
  const currentProvider = selectedOption?.provider || meta?.agentProfileChatProvider || ''
  const currentAccountId = meta?.agentProfileConnectionID
    || meta?.agentProfileChatConnectionID
    || (currentProvider ? ownDefaultConnectionId(sources.accounts, currentProvider) : undefined)
    || (currentProvider ? `global:${currentProvider}` : '')

  if (!open) return null

  const labelFor = (account: AccountLimitsView) => {
    const providerKey = account.provider.toLowerCase()
    const provLabel = providerDisplayName(account.provider, optionsByProvider.get(providerKey)?.label, manifestLabelsByProvider.get(providerKey))
    return { provLabel, name: displayAccountName(account, provLabel, onThisMac, sshMachine?.name) }
  }

  const list = accounts ?? []
  const currentAccount = currentAccountId ? list.find(a => a.account_id === currentAccountId) : undefined
  const otherAccountsVisible = list
    .filter(a => {
      if (a.account_id === currentAccount?.account_id) return false
      const conn = connectionsById.get(a.account_id)
      // Hide unconfigured local placeholders unless they explicitly report sign-in needed.
      if (conn && !accountConfigured(conn) && !a.sign_in?.needed) return false
      return true
    })
    .sort((a, b) => {
      const sa = accountStatusLabel(a)
      const sb = accountStatusLabel(b)
      const sameA = Boolean(currentProvider && a.provider.toLowerCase() === currentProvider.toLowerCase())
      const sameB = Boolean(currentProvider && b.provider.toLowerCase() === currentProvider.toLowerCase())
      const ra = statusSortRank(sa, sameA)
      const rb = statusSortRank(sb, sameB)
      if (ra !== rb) return ra - rb
      const maxA = tightestWindow(a.snapshot?.windows ?? [])?.used_percent ?? 50
      const maxB = tightestWindow(b.snapshot?.windows ?? [])?.used_percent ?? 50
      if (maxA !== maxB) return maxA - maxB
      return labelFor(a).name.localeCompare(labelFor(b).name)
    })

  const query = search.trim().toLowerCase()
  const otherAccounts = query
    ? otherAccountsVisible.filter(a => {
      const { provLabel, name } = labelFor(a)
      return name.toLowerCase().includes(query) || provLabel.toLowerCase().includes(query) || a.provider.toLowerCase().includes(query) || a.owner.toLowerCase().includes(query)
    })
    : otherAccountsVisible

  const handleSwitch = async (account: AccountLimitsView) => {
    if (!canSwitch || switchingId) return
    const option = optionsByProvider.get(account.provider.toLowerCase())
    if (!option) return
    const conn = connectionsById.get(account.account_id)
    const { name: displayLabel } = labelFor(account)
    const targetModel = pickModelForOption(option, conn?.allowed_models, currentProvider, meta?.agentProfileModelID)
    const identity = captureChatIdentity()
    setSwitchingId(account.account_id)
    try {
      if (busy && sessionId) {
        await changeChatContext(sessionId, {
          action: 'switch_after_reply',
          switch: {
            project_id: projectId,
            engine: option.id,
            model_id: targetModel,
            connection_id: account.account_id,
            label: displayLabel,
          },
        })
      } else {
        const modelPayload = {
          conversation_key: conversationKey,
          engine: option.id,
          model_id: targetModel,
          connection_id: account.account_id,
        }
        await (sourceConnection
          ? agentApi.setAgentProfileChatModel(profileId, projectId, modelPayload, sourceConnection)
          : agentApi.setAgentProfileChatModel(profileId, projectId, modelPayload))
        if (!isChatIdentityCurrent(identity)) return
        await queryClient.invalidateQueries({ queryKey: workChatModelsQueryKey(profileId, projectId) })
        if (!isChatIdentityCurrent(identity)) return
        useChatStore.getState().addToast(`Switched chat to ${displayLabel}.`, 'success')
      }
    } catch (cause) {
      if (!isChatIdentityCurrent(identity)) return
      const detail = (cause as { response?: { data?: { error?: string | { message?: string } } } })?.response?.data?.error
      const reason = typeof detail === 'string' ? detail : detail?.message
      useChatStore.getState().addToast(reason || `Could not switch to ${displayLabel}.`, 'error')
    } finally {
      setSwitchingId(null)
    }
  }

  return (
    <div data-testid={TID.LIMITS_PANEL} role="region" aria-label="Account limits" className="mb-2 flex max-h-[min(440px,58vh)] w-full min-w-0 max-w-full flex-col overflow-hidden rounded-xl border border-border bg-card text-foreground shadow-sm">
      <div className="flex min-w-0 shrink-0 items-center gap-2 border-b border-border bg-muted/40 px-3 py-2 text-xs">
        <span className="shrink-0 font-semibold text-foreground">Account limits</span>
        <span className="min-w-0 truncate text-muted-foreground">· /limits · zero tokens</span>
        <div className="ml-auto flex shrink-0 items-center gap-1.5">
          <button
            type="button"
            disabled={loading}
            onClick={() => void loadLimits()}
            className="inline-flex items-center gap-1 rounded border border-border px-2 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"
          >
            <RefreshCw className={`h-3 w-3 ${loading ? 'animate-spin' : ''}`} aria-hidden="true" />
            Refresh
          </button>
          <button
            type="button"
            aria-label="Close limits panel"
            title="Close (Esc)"
            onClick={() => closeLimitsPanel(tabId)}
            className="rounded p-0.5 text-muted-foreground hover:bg-muted hover:text-foreground"
          >
            <X className="h-3.5 w-3.5" />
          </button>
        </div>
      </div>

      {currentAccount && !error && !(loading && accounts === null) && (() => {
        const status = accountStatusLabel(currentAccount)
        const { provLabel, name } = labelFor(currentAccount)
        const showProvTag = !name.toLowerCase().includes(provLabel.toLowerCase())
        const windows = currentAccount.snapshot?.windows ?? []
        return (
          <div data-testid={TID.LIMITS_ACCOUNT_ROW} data-account-id={currentAccount.account_id} data-paused={currentAccount.paused ? 'true' : 'false'} className="min-w-0 shrink-0 border-b border-border bg-muted/20 px-3 py-2 text-xs">
            <div className="mb-1 flex items-center justify-between gap-2 text-[10px] font-semibold uppercase tracking-wide text-muted-foreground">
              <span>This chat</span>
              {refreshedAt && <span className="font-normal normal-case">Checked {refreshedAt}</span>}
            </div>
            <div className="flex min-w-0 flex-wrap items-center gap-1.5">
              {currentAccount.accent_color && <span className="h-2 w-2 shrink-0 rounded-full" style={{ backgroundColor: currentAccount.accent_color }} aria-hidden="true" />}
              <span className="min-w-0 truncate font-semibold text-foreground" title={name}>{name}</span>
              {showProvTag && <span className="shrink-0 text-[11px] text-muted-foreground">· {provLabel}</span>}
              <span className={`ml-auto shrink-0 rounded-full px-2 py-0.5 text-[10px] font-medium ${badgeToneClass(status)}`}>{status}</span>
            </div>
            {currentAccount.billing === 'api_key' && currentAccount.spend ? (
              <p className="mt-1 text-[11px] tabular-nums text-muted-foreground">
                Today <strong className="text-foreground">{usd(currentAccount.spend.today_usd)}</strong> · This week <strong className="text-foreground">{usd(currentAccount.spend.week_usd)}</strong>
              </p>
            ) : windows.length > 0 ? (
              <div className="mt-1.5 grid grid-cols-1 gap-2 sm:grid-cols-2">
                {windows.map(w => {
                  const pct = Math.max(0, Math.min(100, Math.round(w.used_percent)))
                  const reset = formatReset(w.resets_at)
                  return (
                    <div key={w.label} className="min-w-0 space-y-1">
                      <div className="flex justify-between gap-2 text-[11px] tabular-nums">
                        <span className="truncate">{formatWindowLabel(w.label)} · <strong>{pct}%</strong></span>
                        {reset && <span className="shrink-0 text-muted-foreground">Resets {reset}</span>}
                      </div>
                      <div className="h-1.5 overflow-hidden rounded-full bg-muted">
                        <div className={`h-full rounded-full ${barToneClass(pct)}`} style={{ width: `${pct}%` }} />
                      </div>
                    </div>
                  )
                })}
              </div>
            ) : (
              <p className="mt-1 text-[11px] text-muted-foreground">
                {status === 'Sign-in needed' ? 'Needs browser sign-in in AI accounts.' : status === 'Paused' ? 'Paused in AI accounts.' : 'No quota windows reported yet.'}
              </p>
            )}
          </div>
        )
      })()}

      <div className="min-w-0 flex-1 space-y-2 overflow-y-auto px-3 py-2 text-xs">
        {loading && accounts === null ? (
          <div className="space-y-2 py-1" data-testid="limits-panel-loading">
            <div className="h-14 animate-pulse rounded-lg bg-muted" />
            <div className="h-9 animate-pulse rounded-lg bg-muted" />
            <div className="h-9 animate-pulse rounded-lg bg-muted" />
          </div>
        ) : error ? (
          <div role="alert" className="rounded-lg border border-destructive/30 bg-destructive/5 p-2.5">
            <p className="font-medium text-foreground">Could not load account limits.</p>
            <p className="mt-0.5 text-muted-foreground">{error}</p>
            <div className="mt-2 flex flex-wrap gap-2">
              <button type="button" onClick={() => void loadLimits()} className="rounded border border-border bg-card px-2 py-1 text-xs font-medium hover:bg-muted">Retry</button>
              <button type="button" onClick={() => openWorkspaceSettings('providers')} className="rounded border border-border px-2 py-1 text-xs text-muted-foreground hover:bg-muted hover:text-foreground">Open AI accounts</button>
            </div>
          </div>
        ) : list.length === 0 ? (
          <p className="py-2 text-muted-foreground">No AI accounts found yet. Add one in Settings → AI accounts.</p>
        ) : (
          <div className="min-w-0">
            <div className="mb-1 flex items-center justify-between gap-2 text-[10px] font-semibold uppercase tracking-wide text-muted-foreground">
              <span>{currentAccount ? `Other accounts (${otherAccountsVisible.length})` : `AI accounts (${otherAccountsVisible.length})`}</span>
              {!canSwitch && <span className="font-normal normal-case">View only</span>}
            </div>
            {otherAccountsVisible.length > 5 && (
              <input
                type="search"
                value={search}
                onChange={e => setSearch(e.target.value)}
                placeholder="Filter accounts…"
                className="mb-1.5 w-full rounded-md border border-border bg-background px-2 py-1 text-xs text-foreground placeholder:text-muted-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
              />
            )}
            {otherAccounts.length === 0 ? (
              <p className="py-1 text-muted-foreground">{query ? 'No matching accounts.' : 'No other accounts set up yet.'}</p>
            ) : (
              <div className="space-y-1.5">
                {otherAccounts.map(account => {
                  const status = accountStatusLabel(account)
                  const opt = optionsByProvider.get(account.provider.toLowerCase())
                  const { provLabel, name } = labelFor(account)
                  const showProvTag = !name.toLowerCase().includes(provLabel.toLowerCase())
                  const conn = connectionsById.get(account.account_id)
                  const usable = conn ? accountUsable(conn) && accountConfigured(conn) : !account.paused
                  const ready = usable && status !== 'Paused' && status !== 'Sign-in needed' && status !== 'Limit reached'
                  const windows = account.snapshot?.windows ?? []
                  const tight = tightestWindow(windows)
                  const tightPct = tight ? Math.max(0, Math.min(100, Math.round(tight.used_percent))) : null
                  const resetIso = tight?.resets_at || windows.find(w => w.resets_at)?.resets_at
                  const resetText = formatReset(resetIso)
                  const summary = status === 'Sign-in needed'
                    ? 'Needs browser sign-in'
                    : status === 'Paused'
                      ? 'Paused in AI accounts'
                      : account.billing === 'api_key' && account.spend
                        ? `${usd(account.spend.today_usd)} today · ${usd(account.spend.week_usd)} week`
                        : windows.length > 0
                          ? windows.map(w => `${formatWindowLabel(w.label)} ${Math.round(w.used_percent)}%`).join(' · ') + (resetText ? ` · resets ${resetText}` : '')
                          : 'No quota reported yet'
                  return (
                    <div key={account.account_id} data-testid={TID.LIMITS_ACCOUNT_ROW} data-account-id={account.account_id} data-paused={account.paused ? 'true' : 'false'} className="flex min-w-0 items-center gap-2 rounded-lg border border-border bg-background px-2.5 py-1.5">
                      <div className="min-w-0 flex-1">
                        <div className="flex min-w-0 items-center gap-1.5">
                          {account.accent_color && <span className="h-2 w-2 shrink-0 rounded-full" style={{ backgroundColor: account.accent_color }} aria-hidden="true" />}
                          <span className="min-w-0 truncate font-medium text-foreground" title={name}>{name}</span>
                          {showProvTag && <span className="shrink-0 text-[11px] text-muted-foreground">· {provLabel}</span>}
                          <span className={`shrink-0 rounded-full px-1.5 py-0.5 text-[10px] font-medium ${badgeToneClass(status)}`}>{status}</span>
                        </div>
                        <div className="mt-0.5 flex min-w-0 items-center gap-1.5 text-[11px] tabular-nums text-muted-foreground">
                          {tightPct !== null && status !== 'Sign-in needed' && status !== 'Paused' && (
                            <span className="inline-block h-1.5 w-10 shrink-0 overflow-hidden rounded-full bg-muted">
                              <span data-testid={`limits-bar-${account.account_id}`} className={`block h-full rounded-full ${barToneClass(tightPct)}`} style={{ width: `${tightPct}%` }} />
                            </span>
                          )}
                          <span className="min-w-0 truncate">{summary}</span>
                        </div>
                      </div>
                      {status === 'Sign-in needed' ? (
                        <button
                          type="button"
                          onClick={() => openWorkspaceSettings('providers')}
                          className="shrink-0 rounded-md border border-border px-2 py-1 text-[11px] font-medium text-foreground hover:bg-muted"
                        >
                          Sign in
                        </button>
                      ) : ready && canSwitch && opt ? (
                        <button
                          type="button"
                          disabled={Boolean(switchingId)}
                          onClick={() => void handleSwitch(account)}
                          className="shrink-0 rounded-md border border-border bg-card px-2 py-1 text-[11px] font-medium text-foreground hover:bg-muted disabled:opacity-50"
                        >
                          {switchingId === account.account_id ? 'Switching…' : busy ? 'Switch after reply' : 'Switch chat'}
                        </button>
                      ) : !canSwitch && ready ? (
                        <span className="shrink-0 rounded-full bg-muted px-2 py-0.5 text-[10px] text-muted-foreground">Owner switches</span>
                      ) : null}
                    </div>
                  )
                })}
              </div>
            )}
          </div>
        )}
      </div>

      <div className="flex min-w-0 shrink-0 items-center justify-between gap-2 border-t border-border bg-muted/40 px-3 py-1.5 text-[11px] text-muted-foreground">
        <button
          type="button"
          onClick={() => { if (sshMachine) setMachineAccountsOpen(true); else openWorkspaceSettings('providers') }}
          className="truncate underline underline-offset-2 hover:text-foreground"
        >
          {sshMachine ? `AI accounts on ${sshMachine.name} →` : 'Manage AI accounts →'}
        </button>
        <span className="shrink-0">Esc to close</span>
      </div>
      {machineAccountsOpen && sshMachine && (
        <MachineAIAccountsModal
          server={sshMachine}
          onClose={() => { setMachineAccountsOpen(false); void sources.refresh(); void loadLimits() }}
          onChanged={() => { void sources.refresh(); void loadLimits() }}
        />
      )}
    </div>
  )
}
