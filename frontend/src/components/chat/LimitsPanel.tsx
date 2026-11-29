import React, { useCallback, useEffect, useMemo, useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { RefreshCw, X } from 'lucide-react'
import { agentApi } from '../../services/api'
import { llmConfigService, type AccountLimitsView } from '../../services/llm-config-api'
import { useChatStore } from '../../stores/useChatStore'
import { closeLimitsPanel, useLimitsPanelOpen } from '../../utils/chatLimitsPanel'
import { openWorkspaceSettings } from '../../utils/workspaceSettingsNavigation'
import { changeChatContext } from '../../products/work/ChatContextItems'
import { workChatModelsQueryKey } from '../../products/work/useWorkChatModels'
import { ownDefaultConnectionId, useWorkModelSources } from '../../products/work/useWorkModelChoices'
import { accountConfigured, accountUsable } from '../providers/ProviderAccounts'
import type { AgentProfileProviderOption } from '../../utils/agentProfileCapabilities'

const usd = (n: number) => `$${n.toFixed(2)}`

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
  if (account.status) return account.status
  return 'Ready'
}

function badgeToneClass(status: string): string {
  if (status === 'Ready') return 'bg-emerald-500/15 text-emerald-700 dark:text-emerald-300'
  if (status === 'Near limit') return 'bg-amber-500/15 text-amber-700 dark:text-amber-300'
  if (status === 'Limit reached' || status === 'Sign-in needed') return 'bg-destructive/15 text-destructive'
  return 'bg-muted text-muted-foreground'
}

function barToneClass(percent: number): string {
  if (percent >= 100) return 'bg-destructive'
  if (percent >= 80) return 'bg-amber-500'
  return 'bg-emerald-500'
}

function displayAccountName(account: AccountLimitsView, providerLabel?: string, onThisMac = false): string {
  const label = providerLabel || account.provider
  if (account.shared_server && (!account.name || account.name === 'Shared server account')) {
    return `${label} · ${onThisMac ? 'This Mac' : 'Company'}`
  }
  return account.name || label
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

/** Zero-token /limits panel rendered above the message box (like /btw); Escape closes it (#4859). */
export const LimitsPanel: React.FC<{ tabId: string; busy?: boolean }> = ({ tabId, busy = false }) => {
  const open = useLimitsPanelOpen(tabId)
  const tab = useChatStore(state => state.chatTabs[tabId])
  const queryClient = useQueryClient()

  const [accounts, setAccounts] = useState<AccountLimitsView[] | null>(null)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [search, setSearch] = useState('')
  const [switchingId, setSwitchingId] = useState<string | null>(null)
  const [refreshedAt, setRefreshedAt] = useState('')

  const meta = tab?.metadata
  const sessionId = tab?.sessionId || ''
  const profileId = meta?.agentProfileId || ''
  const projectId = meta?.agentProfileProjectId || ''
  const key = meta?.agentProfileConversationKey
  const conversationKey = key && (key === projectId || key.startsWith(`${projectId}:chat:`)) ? key : meta?.agentProfileIsDefaultAgent ? projectId : ''
  const workspacePath = meta?.agentProfileWorkspace || ''
  const canSwitch = Boolean(meta?.agentProfileCanOpenModels && !meta.isViewOnly && meta.agentProfileTabCanWrite !== false && projectId && conversationKey && profileId)
  const onThisMac = typeof window !== 'undefined' && window.electronAPI?.getDesktopConnection?.() === 'local'

  const sources = useWorkModelSources({
    profileId,
    profileVersion: meta?.agentProfileVersion,
    accountProduct: profileId,
    workspacePath,
    enabled: Boolean(open && profileId && projectId),
  })

  const loadLimits = useCallback(async () => {
    setLoading(true)
    setError('')
    try {
      const list = await llmConfigService.getAccountLimits()
      setAccounts(Array.isArray(list) ? list : [])
      setRefreshedAt(new Date().toLocaleTimeString(undefined, { hour: 'numeric', minute: '2-digit' }))
    } catch {
      setError('Could not load account limits. Try refreshing or open Settings → AI accounts.')
    } finally {
      setLoading(false)
    }
  }, [])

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

  const list = accounts ?? []
  const currentAccount = currentAccountId ? list.find(a => a.account_id === currentAccountId) : undefined
  const otherAccountsAll = list.filter(a => a.account_id !== currentAccount?.account_id)
  const query = search.trim().toLowerCase()
  const otherAccounts = query
    ? otherAccountsAll.filter(a => {
      const label = displayAccountName(a, optionsByProvider.get(a.provider.toLowerCase())?.label, onThisMac)
      return label.toLowerCase().includes(query) || a.provider.toLowerCase().includes(query) || a.owner.toLowerCase().includes(query)
    })
    : otherAccountsAll

  const handleSwitch = async (account: AccountLimitsView) => {
    if (!canSwitch || switchingId) return
    const option = optionsByProvider.get(account.provider.toLowerCase())
    if (!option) return
    const conn = connectionsById.get(account.account_id)
    const displayLabel = displayAccountName(account, option.label, onThisMac)
    const targetModel = pickModelForOption(option, conn?.allowed_models, currentProvider, meta?.agentProfileModelID)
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
        await agentApi.setAgentProfileChatModel(profileId, projectId, {
          conversation_key: conversationKey,
          engine: option.id,
          model_id: targetModel,
          connection_id: account.account_id,
        })
        await queryClient.invalidateQueries({ queryKey: workChatModelsQueryKey(profileId, projectId) })
        useChatStore.getState().addToast(`Switched chat to ${displayLabel}.`, 'success')
      }
    } catch (cause) {
      const detail = (cause as { response?: { data?: { error?: string | { message?: string } } } })?.response?.data?.error
      const reason = typeof detail === 'string' ? detail : detail?.message
      useChatStore.getState().addToast(reason || `Could not switch to ${displayLabel}.`, 'error')
    } finally {
      setSwitchingId(null)
    }
  }

  return (
    <div data-testid="limits-panel" role="region" aria-label="Account limits" className="mx-3 mb-2 flex max-h-[50vh] flex-col overflow-hidden rounded-xl border border-border bg-card text-foreground shadow-sm">
      <div className="flex shrink-0 items-center gap-2 border-b border-border bg-muted/40 px-3 py-2 text-xs">
        <span className="font-semibold text-foreground">Account limits</span>
        <span className="text-muted-foreground">· /limits · zero tokens</span>
        <div className="ml-auto flex items-center gap-1.5">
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

      <div className="flex-1 space-y-3 overflow-y-auto px-3 py-2.5 text-xs">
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
        ) : <>
          {currentAccount && (() => {
            const status = accountStatusLabel(currentAccount)
            const opt = optionsByProvider.get(currentAccount.provider.toLowerCase())
            const name = displayAccountName(currentAccount, opt?.label, onThisMac)
            const windows = currentAccount.snapshot?.windows ?? []
            return (
              <div>
                <div className="mb-1 flex items-center justify-between text-[10px] font-semibold uppercase tracking-wide text-muted-foreground">
                  <span>This chat</span>
                  {refreshedAt && <span className="font-normal normal-case">Checked {refreshedAt}</span>}
                </div>
                <div className="rounded-lg border border-border bg-muted/30 p-2.5">
                  <div className="flex flex-wrap items-center gap-1.5">
                    {currentAccount.accent_color && <span className="h-2 w-2 shrink-0 rounded-full" style={{ backgroundColor: currentAccount.accent_color }} aria-hidden="true" />}
                    <span className="min-w-0 truncate font-semibold text-foreground">{name}</span>
                    <span className="text-[11px] text-muted-foreground">{currentAccount.owner}</span>
                    <span className={`ml-auto rounded-full px-2 py-0.5 text-[10px] font-medium ${badgeToneClass(status)}`}>{status}</span>
                  </div>
                  {currentAccount.billing === 'api_key' && currentAccount.spend ? (
                    <p className="mt-1.5 text-[11px] tabular-nums text-muted-foreground">
                      API key · Today <strong className="text-foreground">{usd(currentAccount.spend.today_usd)}</strong> · This week <strong className="text-foreground">{usd(currentAccount.spend.week_usd)}</strong>
                    </p>
                  ) : windows.length > 0 ? (
                    <div className="mt-2 grid grid-cols-1 gap-2 sm:grid-cols-2">
                      {windows.map(w => {
                        const pct = Math.max(0, Math.min(100, Math.round(w.used_percent)))
                        const reset = formatReset(w.resets_at)
                        return (
                          <div key={w.label} className="space-y-1">
                            <div className="flex justify-between gap-2 text-[11px] tabular-nums">
                              <span>{w.label} · <strong>{pct}%</strong></span>
                              {reset && <span className="text-muted-foreground">Resets {reset}</span>}
                            </div>
                            <div className="h-1.5 overflow-hidden rounded-full bg-muted">
                              <div className={`h-full rounded-full ${barToneClass(pct)}`} style={{ width: `${pct}%` }} />
                            </div>
                          </div>
                        )
                      })}
                    </div>
                  ) : (
                    <p className="mt-1.5 text-[11px] text-muted-foreground">
                      {status === 'Sign-in needed' ? 'Needs browser sign-in in AI accounts.' : status === 'Paused' ? 'Paused in AI accounts.' : 'No quota windows reported yet.'}
                    </p>
                  )}
                </div>
              </div>
            )
          })()}

          <div>
            <div className="mb-1 flex items-center justify-between text-[10px] font-semibold uppercase tracking-wide text-muted-foreground">
              <span>{currentAccount ? `Other accounts (${otherAccountsAll.length})` : `AI accounts (${otherAccountsAll.length})`}</span>
              {!canSwitch && <span className="font-normal normal-case">View only</span>}
            </div>
            {otherAccountsAll.length > 5 && (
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
                  const name = displayAccountName(account, opt?.label, onThisMac)
                  const conn = connectionsById.get(account.account_id)
                  const usable = conn ? accountUsable(conn) && accountConfigured(conn) : !account.paused
                  const ready = usable && status !== 'Paused' && status !== 'Sign-in needed' && status !== 'Limit reached'
                  const windows = account.snapshot?.windows ?? []
                  const firstPct = windows.length > 0 ? Math.max(0, Math.min(100, Math.round(windows[0].used_percent))) : null
                  const summary = status === 'Sign-in needed'
                    ? 'Needs browser sign-in'
                    : status === 'Paused'
                      ? 'Paused in AI accounts'
                      : account.billing === 'api_key' && account.spend
                        ? `API key · ${usd(account.spend.today_usd)} today · ${usd(account.spend.week_usd)} week`
                        : windows.length > 0
                          ? windows.map(w => `${w.label} ${Math.round(w.used_percent)}%`).join(' · ') + (formatReset(windows[0].resets_at) ? ` · resets ${formatReset(windows[0].resets_at)}` : '')
                          : 'No quota reported yet'
                  return (
                    <div key={account.account_id} className="flex items-center gap-2 rounded-lg border border-border bg-background px-2.5 py-1.5">
                      <div className="min-w-0 flex-1">
                        <div className="flex items-center gap-1.5">
                          {account.accent_color && <span className="h-2 w-2 shrink-0 rounded-full" style={{ backgroundColor: account.accent_color }} aria-hidden="true" />}
                          <span className="min-w-0 truncate font-medium text-foreground" title={name}>{name}</span>
                          <span className={`shrink-0 rounded-full px-1.5 py-0.5 text-[10px] font-medium ${badgeToneClass(status)}`}>{status}</span>
                        </div>
                        <div className="mt-0.5 flex items-center gap-1.5 text-[11px] tabular-nums text-muted-foreground">
                          {firstPct !== null && status !== 'Sign-in needed' && status !== 'Paused' && (
                            <span className="inline-block h-1 w-10 shrink-0 overflow-hidden rounded-full bg-muted">
                              <span className={`block h-full rounded-full ${barToneClass(firstPct)}`} style={{ width: `${firstPct}%` }} />
                            </span>
                          )}
                          <span className="truncate">{summary}</span>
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
        </>}
      </div>

      <div className="flex shrink-0 items-center justify-between border-t border-border bg-muted/40 px-3 py-1.5 text-[11px] text-muted-foreground">
        <button type="button" onClick={() => openWorkspaceSettings('providers')} className="underline underline-offset-2 hover:text-foreground">
          Manage AI accounts →
        </button>
        <span>Esc to close</span>
      </div>
    </div>
  )
}
