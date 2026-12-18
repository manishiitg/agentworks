import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { AlertTriangle, CheckCircle2, Loader2, Plus, RefreshCw, Terminal, X } from 'lucide-react'
import {
  llmConfigService,
  providerApiErrorText,
  type AccountLimitsView,
  type ProviderConnection,
  type ProviderManifestEntry,
  type ProviderSetupSession,
} from '../../services/llm-config-api'
import { codingProviderName } from '../../utils/codingProviderName'
import { useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import { useLLMStore } from '../../stores/useLLMStore'
import { accountRelation } from './ProviderAccounts'
import { ServersOverview } from './ProvidersOverview'
import AiPlacesTable from './AiPlacesTable'
import {
  dismissExtraCredits,
  ExtraCreditsCard,
  readDismissedExtraCredits,
  type ExtraCreditsKind,
} from './ExtraCreditsPanel'
import { accountHealthOf, formatResetWhen, refreshAccountHealth, useAccountLimits } from './AccountHealth'
import AccountManageDrawer, {
  accountAuthLabel,
  accountDisplayName,
  accountWhoLabel,
  maxEffortLabel,
  type DrawerTab,
} from './AccountManageDrawer'
import {
  AccountColorSwatches,
  canEditAccountColor,
  saveAccountAccentColor,
} from './AccountColorPicker'
import GuidedProviderTerminal from './GuidedProviderTerminal'
import { allowedModelsSummary } from '../../utils/allowedModels'
import ModalPortal from '../ui/ModalPortal'
import { Button } from '../ui/Button'
import { TID } from '../../testids'
import { desktopLabels } from '../../utils/desktopPlatform'

const CodingProvidersPanel = lazy(() => import('./CodingProvidersPanel'))
const icons: Record<string, string> = {
  'claude-code': 'claude.ico', 'codex-cli': 'codex.png', 'cursor-cli': 'cursor.svg',
  'pi-cli': 'pi.svg', 'muse-cli': 'muse.ico', 'agy-cli': 'antigravity.svg',
}

type GroupKey = 'company' | 'own' | 'mac'
type FilterKey = 'all' | GroupKey | 'places'

const pct = (value: number) => Math.min(100, Math.max(0, Math.round(value)))

function groupOf(record: ProviderConnection, onThisMac: boolean): GroupKey {
  const rel = accountRelation(record)
  if (onThisMac) {
    if (record.via_connection) return record.own_on_server ? 'own' : 'company'
    return 'mac'
  }
  return rel === 'server' ? 'company' : 'own'
}

export default function SettingsAiAccounts({ onCosts, serversOnly = false }: { onCosts?: () => void; serversOnly?: boolean }) {
  const [providers, setProviders] = useState<ProviderManifestEntry[]>([])
  const [accounts, setAccounts] = useState<ProviderConnection[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [choosing, setChoosing] = useState(false)
  const picker = useRef<HTMLDialogElement>(null)
  useEffect(() => { if (choosing) picker.current?.showModal() }, [choosing])
  const [setup, setSetup] = useState<string>()
  const [filter, setFilter] = useState<FilterKey>('all')
  const [drawer, setDrawer] = useState<{ id: string; tab: DrawerTab; autoSignIn?: boolean; syntheticRecord?: ProviderConnection } | null>(null)
  const [companySetupOpen, setCompanySetupOpen] = useState(false)
  const [companySetupServerId, setCompanySetupServerId] = useState('')
  const [updateSession, setUpdateSession] = useState<{ providerName: string; verb: 'Installing' | 'Updating'; session: ProviderSetupSession } | null>(null)
  const [actionError, setActionError] = useState('')
  const [extraCreditsTarget, setExtraCreditsTarget] = useState<{ recordId: string; kind: ExtraCreditsKind } | null>(null)
  const [dismissedExtra, setDismissedExtra] = useState<Record<string, boolean>>(() => readDismissedExtraCredits())
  const [colorPickerId, setColorPickerId] = useState<string | null>(null)
  const [savingColorId, setSavingColorId] = useState<string | null>(null)
  const [colorError, setColorError] = useState('')

  const connections = useConnectedWorkStore(state => state.connections)
  const onThisMac = window.electronAPI?.getDesktopConnection?.() === 'local'
  const remoteServers = useMemo(() => connections.filter(server => server.id !== 'local'), [connections])

  const refresh = useCallback(async (forceRemote = false) => {
    setLoading(true); setError('')
    try {
      const [manifest, records] = await Promise.all([
        llmConfigService.getProviderManifest(),
        llmConfigService.getProviderConnections(forceRemote ? { refresh: true } : undefined),
      ])
      const allProviders = Array.isArray(manifest.providers) ? manifest.providers : []
      useLLMStore.setState({ providerManifest: allProviders, providerManifestLoaded: true })
      const order = new Map(manifest.provider_order.map((id, index) => [id, index]))
      setProviders(
        allProviders
          .filter(provider => provider.integration_kind === 'coding_agent')
          .sort((a, b) => (order.get(a.id) ?? 999) - (order.get(b.id) ?? 999)),
      )
      setAccounts(records)
    } catch {
      setError('Could not load AI accounts. Try again.')
    } finally {
      setLoading(false)
    }
  }, [])

  useEffect(() => {
    void refresh()
    if (onThisMac) void useConnectedWorkStore.getState().refresh()
    const onConnectionsChanged = () => { void refresh() }
    window.addEventListener('provider-connections-changed', onConnectionsChanged)
    return () => window.removeEventListener('provider-connections-changed', onConnectionsChanged)
  }, [refresh, onThisMac])

  // Hide only untouched, unconfigured admin placeholders (PLAT-746). Pending personal,
  // shared, admin-review and server-lent records must remain visible.
  const saved = useMemo(
    () => accounts.filter(record => accountRelation(record) !== 'server' || record.configured !== false),
    [accounts],
  )
  const providerMap = useMemo(() => new Map(providers.map(provider => [provider.id, provider])), [providers])
  const listedProviderIds = useMemo(() => new Set(saved.map(record => record.provider)), [saved])
  const isAdmin = useMemo(() => accounts.some(record => accountRelation(record) === 'server' && record.can_manage), [accounts])
  const hasLocalClaudeKey = useMemo(() => accounts.some(record => !record.via_connection && record.provider === 'claude-code' && record.auth_method === 'api_key'), [accounts])
  const hasLocalCodexKey = useMemo(() => accounts.some(record => !record.via_connection && record.provider === 'codex-cli' && record.auth_method === 'api_key'), [accounts])
  const hasLocalPiUltra = useMemo(() => accounts.some(record => !record.via_connection && record.provider === 'pi-cli' && record.auth_method === 'cli_login'), [accounts])
  const piEnabled = useMemo(() => providers.some(provider => provider.id === 'pi-cli'), [providers])

  const machine = desktopLabels()
  // Load health/limits from this Mac/server and any connected servers whose company accounts appear here.
  const healthPlaces = useMemo(
    () => [
      { id: 'local', name: onThisMac ? machine.ThisComputer : 'Server' },
      ...connections.filter(place => place.id !== 'local' && saved.some(record => record.via_connection === place.id)),
    ],
    [connections, saved, onThisMac, machine.ThisComputer],
  )
  const limitsMap = useAccountLimits(healthPlaces.map(place => place.id))

  const limitsFor = useCallback((record: ProviderConnection): AccountLimitsView | undefined => {
    const place = record.via_connection || 'local'
    const placeEntry = limitsMap.get(place)
    if (!placeEntry?.accounts) return undefined
    const targetAccountId = record.via_connection ? `global:${record.provider}` : record.id
    return placeEntry.accounts.find(item => item.provider === record.provider && (item.account_id === targetAccountId || item.account_id === record.id))
  }, [limitsMap])

  const startCliUpdate = async (providerId: string) => {
    setActionError('')
    const provider = providerMap.get(providerId)
    const isInstall = provider?.runtime_available === false
    try {
      const session = await llmConfigService.startProviderSetup(providerId, 'install', 100, 24)
      setUpdateSession({ providerName: provider ? codingProviderName(provider) : providerId, verb: isInstall ? 'Installing' : 'Updating', session })
    } catch (err) {
      setActionError(providerApiErrorText(err, isInstall ? 'Could not start CLI install.' : 'Could not start CLI update.'))
    }
  }

  // Actionable Needs attention items (sign-in needed, plan limit reached / near limit, missing or outdated CLI on desktop)
  const attentionItems = useMemo(() => {
    const items: { key: string; tone: 'bad' | 'warn'; label: string; detail: string; action?: () => void; actionLabel?: string; note?: string }[] = []
    const seenOutdatedCli = new Set<string>()
    const seenMissingCli = new Set<string>()
    for (const record of saved) {
      if (record.paused) continue
      const provider = providerMap.get(record.provider)
      const view = limitsFor(record)
      const name = accountDisplayName(record, provider, onThisMac)
      const rel = accountRelation(record)
      const canManage = record.can_manage === true || rel === 'own'

      if (record.duplicate_of) {
        items.push({
          key: `dup:${record.id}`,
          tone: 'warn',
          label: `${name}${rel === 'server' && !onThisMac ? ' (organization)' : ''}`,
          detail: `same email as ${record.duplicate_of} — remove the extra copy if unintended`,
          action: () => setDrawer({ id: record.id, tab: 'overview' }),
          actionLabel: 'Review',
        })
      }

      if (view?.sign_in?.needed) {
        items.push({
          key: `signin:${record.id}`,
          tone: 'bad',
          label: `${name}${rel === 'server' && !onThisMac ? ' (organization)' : ''}`,
          detail: 'sign-in expired',
          ...(canManage && !record.via_connection
            ? { action: () => setDrawer({ id: record.id, tab: 'overview', autoSignIn: true }), actionLabel: 'Sign in' }
            : { note: 'Ask an admin to sign in, or add your own account' }),
        })
      } else if (view) {
        const health = accountHealthOf(view)
        if (health.tone === 'bad' || health.tone === 'warning') {
          const full = view.snapshot?.windows?.find(win => win.used_percent >= 100)
          const readyAlt = saved.find(other =>
            other.id !== record.id && other.provider === record.provider && !other.paused && other.usable !== false && !limitsFor(other)?.sign_in?.needed,
          )
          items.push({
            key: `limit:${record.id}`,
            tone: health.tone === 'bad' ? 'bad' : 'warn',
            label: `${name}${rel === 'server' && !onThisMac ? ' (organization)' : ''}`,
            detail: full ? `limit reached${full.resets_at ? ` until ${formatResetWhen(full.resets_at)}` : ''}` : 'near plan limit',
            action: () => setDrawer({ id: record.id, tab: 'limits' }),
            actionLabel: readyAlt ? `View limits (${accountDisplayName(readyAlt, provider, onThisMac)} is ready)` : 'View limits',
          })
        }
      }

      if (onThisMac && provider?.runtime_available === false && !seenMissingCli.has(provider.id)) {
        seenMissingCli.add(provider.id)
        const hasRemoteAccount = saved.some(other => !other.paused && other.provider === provider.id && other.via_connection)
        items.push({
          key: `missing-cli:${provider.id}`,
          tone: 'warn',
          label: codingProviderName(provider),
          detail: hasRemoteAccount
            ? `not installed on ${machine.thisComputer} (works in online projects; install locally for local projects)`
            : `not installed on ${machine.thisComputer}`,
          ...(provider.install_available
            ? { action: () => void startCliUpdate(provider.id), actionLabel: 'Install now' }
            : provider.install_command
              ? { action: () => setSetup(provider.id), actionLabel: 'View install steps' }
              : { note: hasRemoteAccount ? 'Use an online/server project' : `Not available on ${machine.thisComputer}` }),
        })
      }

      if (onThisMac && !record.via_connection && provider?.runtime_available !== false && provider?.update_status === 'unsupported' && provider.install_available && !seenOutdatedCli.has(provider.id)) {
        seenOutdatedCli.add(provider.id)
        items.push({
          key: `cli:${provider.id}`,
          tone: 'warn',
          label: codingProviderName(provider),
          detail: `CLI v${provider.installed_version || '?'} needs ${provider.min_supported_version}+`,
          action: () => void startCliUpdate(provider.id),
          actionLabel: 'Update now',
        })
      }
    }
    return items
  }, [saved, providerMap, limitsFor, onThisMac, machine.thisComputer])

  const healthChecked = useMemo(() => healthPlaces.some(place => Boolean(limitsMap.get(place.id)?.accounts)), [healthPlaces, limitsMap])
  const failedPlaces = useMemo(
    () => healthPlaces.filter(place => limitsMap.get(place.id)?.failed && !limitsMap.get(place.id)?.accounts).map(place => place.name),
    [healthPlaces, limitsMap],
  )

  const grouped = useMemo(() => {
    const groups: { key: GroupKey; title: string; subtitle: string; rows: ProviderConnection[] }[] = [
      {
        key: 'company',
        title: 'Organization accounts',
        subtitle: onThisMac
          ? 'Shared by your organization server · ready online (local projects need the CLI)'
          : 'Runs on the server · shared with the team',
        rows: [],
      },
      { key: 'own', title: onThisMac ? 'Your server accounts' : 'Your accounts', subtitle: 'Runs on the server · works while laptop is off', rows: [] },
      { key: 'mac', title: machine.ThisComputer, subtitle: 'Runs on your computer with local files · separate login per account', rows: [] },
    ]
    const byKey = new Map(groups.map(group => [group.key, group]))
    const providerOrder = new Map(providers.map((provider, index) => [provider.id, index]))
    const sorted = [...saved].sort((a, b) => {
      const oa = providerOrder.get(a.provider) ?? 999
      const ob = providerOrder.get(b.provider) ?? 999
      if (oa !== ob) return oa - ob
      return (a.display_name || '').localeCompare(b.display_name || '')
    })
    for (const record of sorted) {
      byKey.get(groupOf(record, onThisMac))!.rows.push(record)
    }
    return groups.filter(group => group.rows.length > 0)
  }, [saved, providers, onThisMac])

  const visibleGroups = useMemo(
    () => (filter === 'all' ? grouped : grouped.filter(group => group.key === filter)),
    [grouped, filter],
  )

  const filterTabs = useMemo(() => {
    const tabs: { key: FilterKey; label: string }[] = [{ key: 'all', label: 'All' }]
    if (grouped.some(group => group.key === 'company')) tabs.push({ key: 'company', label: 'Organization' })
    if (grouped.some(group => group.key === 'own')) tabs.push({ key: 'own', label: 'Yours' })
    if (onThisMac && grouped.some(group => group.key === 'mac')) tabs.push({ key: 'mac', label: machine.ThisComputer })
    if (onThisMac && remoteServers.length > 0) tabs.push({ key: 'places', label: 'Places' })
    return tabs
  }, [grouped, onThisMac, remoteServers.length, machine.ThisComputer])

  const handleQuickColorSave = async (record: ProviderConnection, hex: string) => {
    setSavingColorId(record.id)
    setColorError('')
    try {
      await saveAccountAccentColor(record, hex)
      setColorPickerId(null)
      await refresh()
    } catch (cause) {
      setColorError(providerApiErrorText(cause, 'Could not save account colour.'))
    } finally {
      setSavingColorId(null)
    }
  }

  const providerIcon = (providerId: string, accentColor?: string) => (
    <div className="relative flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-muted">
      {icons[providerId]
        ? <img src={'/provider-icons/' + icons[providerId]} alt="" className="h-5 w-5 rounded object-contain" />
        : <Terminal className="h-4 w-4 text-muted-foreground" aria-hidden />}
      {accentColor && (
        <span
          className="absolute -right-0.5 -bottom-0.5 h-2.5 w-2.5 rounded-full border-2 border-card"
          style={{ backgroundColor: accentColor }}
          aria-hidden="true"
        />
      )}
    </div>
  )

  const renderAccountIcon = (record: ProviderConnection) => {
    const editable = canEditAccountColor(record)
    const accentColor = record.accent_color
    return (
      <button
        type="button"
        data-testid={`ai-account-color-dot-${record.id}`}
        aria-label={editable ? 'Change account colour' : 'Account colour'}
        title={editable ? 'Change colour' : `Managed by ${record.owner_name || 'the account owner'}`}
        onClick={() => {
          setColorError('')
          setColorPickerId(current => (current === record.id ? null : record.id))
        }}
        className="group relative flex h-9 w-9 shrink-0 items-center justify-center rounded-lg border border-transparent bg-muted transition-colors hover:border-primary/50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
      >
        {icons[record.provider]
          ? <img src={'/provider-icons/' + icons[record.provider]} alt="" className="h-5 w-5 rounded object-contain" />
          : <Terminal className="h-4 w-4 text-muted-foreground" aria-hidden />}
        {accentColor ? (
          <span
            className="absolute -right-0.5 -bottom-0.5 h-2.5 w-2.5 rounded-full border-2 border-card transition-transform group-hover:scale-125"
            style={{ backgroundColor: accentColor }}
            aria-hidden="true"
          />
        ) : editable ? (
          <span
            className="absolute -right-0.5 -bottom-0.5 h-2.5 w-2.5 rounded-full border border-dashed border-muted-foreground/60 bg-card opacity-0 transition-opacity group-hover:opacity-100"
            aria-hidden="true"
          />
        ) : null}
      </button>
    )
  }

  const renderStatusCell = (record: ProviderConnection, view?: AccountLimitsView, provider?: ProviderManifestEntry) => {
    if (record.paused) {
      return <span className="inline-flex items-center gap-1.5 rounded-full bg-muted px-2.5 py-0.5 text-xs font-medium text-muted-foreground"><span className="h-1.5 w-1.5 rounded-full bg-current" />Paused</span>
    }
    if (record.configured === false) {
      return <span className="inline-flex items-center gap-1.5 rounded-full bg-amber-500/15 px-2.5 py-0.5 text-xs font-medium text-amber-700 dark:text-amber-300"><span className="h-1.5 w-1.5 rounded-full bg-current" />Set up needed</span>
    }
    if (view?.sign_in?.needed) {
      return <span className="inline-flex items-center gap-1.5 rounded-full bg-destructive/10 px-2.5 py-0.5 text-xs font-medium text-destructive"><span className="h-1.5 w-1.5 rounded-full bg-current" />Sign-in needed</span>
    }
    if (onThisMac && provider?.runtime_available === false) {
      return (
        <div className="flex flex-col items-start gap-0.5">
          <span className="inline-flex items-center gap-1.5 rounded-full bg-amber-500/15 px-2.5 py-0.5 text-xs font-medium text-amber-700 dark:text-amber-300">
            <span className="h-1.5 w-1.5 rounded-full bg-current" />
            {record.via_connection ? 'Online only' : 'CLI not installed'}
          </span>
          <span className="text-[11px] text-muted-foreground">
            {record.via_connection ? `Install CLI for ${machine.thisComputer}` : `Not on ${machine.thisComputer}`}
          </span>
        </div>
      )
    }
    const health = view ? accountHealthOf(view) : null
    const windows = view?.snapshot?.windows ?? []
    const topWindow = windows.length ? [...windows].sort((a, b) => b.used_percent - a.used_percent)[0] : undefined
    const full = windows.find(win => win.used_percent >= 100)

    return (
      <div className="flex flex-col items-start gap-1">
        {full ? (
          <span className="inline-flex items-center gap-1.5 rounded-full bg-amber-500/15 px-2.5 py-0.5 text-xs font-medium text-amber-700 dark:text-amber-300">
            <span className="h-1.5 w-1.5 rounded-full bg-current" />
            Limit reached{full.resets_at ? ` · ${formatResetWhen(full.resets_at)}` : ''}
          </span>
        ) : health?.tone === 'warning' ? (
          <span className="inline-flex items-center gap-1.5 rounded-full bg-amber-500/15 px-2.5 py-0.5 text-xs font-medium text-amber-700 dark:text-amber-300">
            <span className="h-1.5 w-1.5 rounded-full bg-current" />Near limit
          </span>
        ) : (
          <span className="inline-flex items-center gap-1.5 rounded-full bg-emerald-500/15 px-2.5 py-0.5 text-xs font-medium text-emerald-700 dark:text-emerald-300">
            <span className="h-1.5 w-1.5 rounded-full bg-current" />Ready
          </span>
        )}
        {view?.billing === 'api_key' && view.spend ? (
          <span className="text-[11px] text-muted-foreground">
            ${view.spend.today_usd.toFixed(view.spend.today_usd < 100 ? 2 : 0)} today · ${view.spend.week_usd.toFixed(view.spend.week_usd < 100 ? 2 : 0)} wk
          </span>
        ) : topWindow ? (
          <div className="flex w-36 items-center gap-1.5 text-[11px] text-muted-foreground" title={topWindow.resets_at ? `${topWindow.label} · resets ${formatResetWhen(topWindow.resets_at)}` : topWindow.label}>
            <div className="h-1.5 flex-1 overflow-hidden rounded-full bg-muted">
              <div
                className={`h-full rounded-full ${topWindow.used_percent >= 90 ? 'bg-destructive' : topWindow.used_percent >= 70 ? 'bg-warning' : 'bg-emerald-500'}`}
                style={{ width: `${pct(topWindow.used_percent)}%` }}
              />
            </div>
            <span className="shrink-0 tabular-nums">{Math.max(0, 100 - pct(topWindow.used_percent))}% left</span>
          </div>
        ) : null}
      </div>
    )
  }

  if (serversOnly) return <ServersOverview providers={providers} />

  const drawerRecord = drawer ? (drawer.syntheticRecord ?? accounts.find(item => item.id === drawer.id)) : undefined

  return (
    <div data-testid={TID.AI_ACCOUNTS_PAGE} className="space-y-4">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h2 className="text-xl font-semibold">AI accounts</h2>
          <p className="mt-0.5 text-sm text-muted-foreground">The AI accounts your agents run on. Pick which account each chat uses from the model picker.</p>
        </div>
        <div className="flex items-center gap-2">
          <Button variant="ghost" size="sm" aria-label="Refresh AI accounts" onClick={() => { void refresh(true); refreshAccountHealth() }} disabled={loading}>
            <RefreshCw className={`h-4 w-4 ${loading ? 'animate-spin' : ''}`} />
          </Button>
          <Button size="sm" onClick={() => setChoosing(true)}>
            <Plus className="h-4 w-4" />Add account
          </Button>
        </div>
      </div>

      {error && (
        <div role="alert" className="flex items-center justify-between gap-3 rounded-xl border border-destructive/30 bg-destructive/10 px-4 py-3 text-sm text-destructive">
          <span>{error}</span>
          <Button size="sm" variant="outline" onClick={() => void refresh()}>Retry</Button>
        </div>
      )}
      {actionError && <p role="alert" className="rounded-lg border border-destructive/30 bg-destructive/10 px-3 py-2 text-xs text-destructive">{actionError}</p>}

      {updateSession && (
        <div className="rounded-xl border border-border bg-card p-4">
          <div className="mb-2 flex items-center justify-between">
            <p className="text-sm font-semibold">{updateSession.verb} {updateSession.providerName}</p>
            <button type="button" onClick={() => setUpdateSession(null)} className="rounded p-1 text-muted-foreground hover:bg-muted"><X className="h-4 w-4" /></button>
          </div>
          <GuidedProviderTerminal
            session={updateSession.session}
            onFinished={next => {
              setUpdateSession(current => current ? { ...current, session: next } : null)
              void refresh()
              window.dispatchEvent(new CustomEvent('provider-connections-changed', { detail: { refresh: true } }))
            }}
            onClose={() => {
              setUpdateSession(null)
              void refresh()
              window.dispatchEvent(new CustomEvent('provider-connections-changed', { detail: { refresh: true } }))
            }}
          />
        </div>
      )}

      {/* Needs attention / All ready banner */}
      {!loading && !error && saved.length > 0 && (
        attentionItems.length > 0 ? (
          <div role="alert" className="rounded-xl border border-destructive/30 bg-destructive/10 px-4 py-3 text-sm">
            <p className="flex items-center gap-2 font-semibold text-destructive">
              <AlertTriangle className="h-4 w-4 shrink-0" />
              Needs attention ({attentionItems.length})
            </p>
            <ul className="mt-2 divide-y divide-destructive/15">
              {attentionItems.map(item => (
                <li key={item.key} className="flex flex-wrap items-center justify-between gap-2 py-1.5 first:pt-0 last:pb-0 text-xs">
                  <span className="text-foreground"><strong>{item.label}</strong>: {item.detail}</span>
                  {item.action && item.actionLabel ? (
                    <button type="button" onClick={item.action} className="rounded-md border border-border bg-card px-2.5 py-1 text-xs font-medium text-foreground hover:bg-muted">
                      {item.actionLabel}
                    </button>
                  ) : item.note ? (
                    <span className="text-muted-foreground">{item.note}</span>
                  ) : null}
                </li>
              ))}
            </ul>
          </div>
        ) : (healthChecked || failedPlaces.length > 0) ? (
          <div role="status" className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-emerald-500/25 bg-emerald-500/10 px-4 py-2.5 text-xs font-medium text-emerald-700 dark:text-emerald-300">
            <span className="flex items-center gap-2"><CheckCircle2 className="h-4 w-4" />All accounts ready</span>
            {failedPlaces.length > 0 && <span className="font-normal text-muted-foreground">Couldn't check {failedPlaces.join(', ')}</span>}
          </div>
        ) : null
      )}

      {/* Loading skeleton */}
      {loading && saved.length === 0 && (
        <div role="status" className="flex items-center gap-2 py-8 text-sm text-muted-foreground">
          <Loader2 className="h-4 w-4 animate-spin" />Loading AI accounts…
        </div>
      )}

      {/* Filter pills + compact grouped list (or Places table when Places tab is selected) */}
      {!loading && saved.length > 0 && (
        <>
          <div className="flex flex-wrap items-center justify-between gap-2">
            {filterTabs.length > 2 ? (
              <div className="flex flex-wrap gap-1.5" role="tablist" aria-label="Filter AI accounts">
                {filterTabs.map(tab => (
                  <button
                    key={tab.key}
                    type="button"
                    role="tab"
                    aria-selected={filter === tab.key}
                    onClick={() => setFilter(tab.key)}
                    className={`rounded-full border px-3 py-1 text-xs font-medium transition-colors ${filter === tab.key ? 'border-foreground bg-foreground text-background' : 'border-border bg-transparent text-foreground hover:bg-muted'}`}
                  >
                    {tab.label}
                  </button>
                ))}
              </div>
            ) : <div />}
            <span className="text-xs text-muted-foreground">Also in chat: ask “list my AI accounts”</span>
          </div>

          {filter === 'places' ? (
            <AiPlacesTable embedded />
          ) : (
          <div className="overflow-hidden rounded-xl border border-border bg-card">
            {visibleGroups.map((group, groupIndex) => (
              <section key={group.key} aria-label={group.title} className={groupIndex > 0 ? 'border-t border-border' : ''}>
                <div className="flex flex-wrap items-center justify-between gap-2 bg-muted/40 px-4 py-2">
                  <div className="flex flex-wrap items-baseline gap-2">
                    <h3 className="text-[11px] font-semibold uppercase tracking-wider text-muted-foreground">{group.title}</h3>
                    <span className="text-xs text-muted-foreground">{group.subtitle}</span>
                  </div>
                  {onThisMac && group.key === 'company' && remoteServers.length > 0 && (
                    <button
                      type="button"
                      onClick={() => {
                        setCompanySetupServerId(remoteServers[0]?.id || '')
                        setCompanySetupOpen(true)
                      }}
                      className="rounded-md border border-border bg-card px-2.5 py-1 text-xs font-medium text-foreground hover:bg-muted"
                    >
                      Set up company account
                    </button>
                  )}
                </div>
                <ul className="divide-y divide-border">
                  {group.rows.map(record => {
                    const provider = providerMap.get(record.provider)
                    const view = limitsFor(record)
                    const rel = accountRelation(record)
                    const canManage = record.can_manage === true || rel === 'own'
                    const name = accountDisplayName(record, provider, onThisMac)
                    const cliOutdated = onThisMac && !record.via_connection && provider?.update_status === 'unsupported'
                    const modelNote = record.allowed_models?.length
                      ? allowedModelsSummary(record.allowed_models)
                      : 'All models'
                    const effortNote = record.max_effort ? `Max effort: ${maxEffortLabel(record.max_effort)}` : ''
                    const subtitleParts = [
                      record.identity || accountAuthLabel(record),
                      record.identity ? accountAuthLabel(record) : '',
                      modelNote,
                      effortNote,
                      onThisMac && !record.via_connection && provider?.installed_version ? `v${provider.installed_version}` : '',
                    ].filter(Boolean)

                    const cliMissing = onThisMac && provider?.runtime_available === false
                    const accountStatus = record.paused
                      ? 'paused'
                      : record.configured === false
                        ? 'setup-needed'
                        : view?.sign_in?.needed
                          ? 'sign-in-needed'
                          : cliMissing
                            ? 'cli-missing'
                            : view?.snapshot?.windows?.some(win => win.used_percent >= 100)
                              ? 'limit-reached'
                              : 'ready'

                    const extraOffer: { kind: ExtraCreditsKind; label: string } | null =
                      onThisMac && !record.via_connection && record.configured !== false
                        ? record.provider === 'claude-code' && record.auth_method !== 'api_key' && !hasLocalClaudeKey && !dismissedExtra.claude
                          ? { kind: 'claude', label: '+ Use API credits' }
                          : record.provider === 'codex-cli' && record.auth_method !== 'api_key' && !hasLocalCodexKey && !dismissedExtra.codex
                            ? { kind: 'codex', label: '+ Use API credits' }
                            : record.provider === 'agy-cli' && piEnabled && !hasLocalPiUltra && !dismissedExtra.ultra
                              ? { kind: 'ultra', label: '+ Use Ultra in Pi' }
                              : null
                        : null

                    const isExtraOpen = Boolean(extraOffer && extraCreditsTarget?.recordId === record.id)
                    const isColorOpen = colorPickerId === record.id
                    const colorEditable = canEditAccountColor(record)
                    const pickedColor = record.accent_color_default ? '' : (record.accent_color || '')
                    const autoColor = record.accent_color_default ? (record.accent_color || '') : ''

                    return (
                      <li
                        key={record.id}
                        data-testid={TID.AI_ACCOUNT_ROW}
                        data-id={record.id}
                        data-status={accountStatus}
                        className={record.paused ? 'opacity-60' : ''}
                      >
                        <div className="grid grid-cols-[36px_minmax(0,1fr)_auto] items-center gap-3 px-4 py-3 transition-colors hover:bg-muted/30 sm:grid-cols-[36px_minmax(0,1fr)_175px_100px_auto]">
                          {renderAccountIcon(record)}
                          <div className="min-w-0">
                            <div className="flex flex-wrap items-center gap-1.5">
                              <span className="truncate text-sm font-semibold">{name}</span>
                              {record.provider === 'pi-cli' && record.auth_method === 'cli_login' && (
                                <span className="rounded-full bg-primary/10 px-2 py-0.5 text-[10px] font-semibold text-primary">
                                  Plan
                                </span>
                              )}
                              {record.duplicate_of && (
                                <span
                                  className="rounded-full bg-amber-500/15 px-2 py-0.5 text-[11px] font-medium text-amber-700 dark:text-amber-300"
                                  title={`Same email as ${record.duplicate_of}`}
                                >
                                  Duplicate email
                                </span>
                              )}
                              {cliOutdated && (
                                <span className="rounded-full bg-amber-500/15 px-2 py-0.5 text-[11px] font-medium text-amber-700 dark:text-amber-300">
                                  Update CLI
                                </span>
                              )}
                            </div>
                            <p className="truncate text-xs text-muted-foreground">{subtitleParts.join(' · ')}</p>
                          </div>
                          <div className="col-start-2 sm:col-start-auto">{renderStatusCell(record, view, provider)}</div>
                          <div className="col-start-2 text-xs text-muted-foreground sm:col-start-auto">{accountWhoLabel(record, onThisMac)}</div>
                          <div className="col-start-3 row-start-1 flex items-center justify-end gap-1.5 sm:col-start-auto sm:row-start-auto">
                            {extraOffer && (
                              <span className="inline-flex items-center gap-0.5">
                                <button
                                  type="button"
                                  aria-expanded={isExtraOpen}
                                  onClick={() => setExtraCreditsTarget(current =>
                                    current?.recordId === record.id ? null : { recordId: record.id, kind: extraOffer.kind },
                                  )}
                                  className={`whitespace-nowrap rounded-md px-2.5 py-1 text-xs font-medium transition-colors ${isExtraOpen ? 'bg-primary text-primary-foreground' : 'bg-primary/10 text-primary hover:bg-primary/20'}`}
                                >
                                  {extraOffer.label}
                                </button>
                                <button
                                  type="button"
                                  aria-label={`Dismiss ${extraOffer.label}`}
                                  title="Dismiss"
                                  onClick={() => {
                                    setDismissedExtra(dismissExtraCredits(extraOffer.kind))
                                    setExtraCreditsTarget(current => (current?.recordId === record.id ? null : current))
                                  }}
                                  className="rounded p-0.5 text-muted-foreground hover:bg-muted hover:text-foreground"
                                >
                                  <X className="h-3.5 w-3.5" />
                                </button>
                              </span>
                            )}
                            {colorEditable && (
                              <button
                                type="button"
                                data-testid={`ai-account-color-btn-${record.id}`}
                                aria-expanded={isColorOpen}
                                onClick={() => {
                                  setColorError('')
                                  setColorPickerId(current => (current === record.id ? null : record.id))
                                }}
                                className="inline-flex items-center gap-1.5 rounded-md border border-border bg-card px-2 py-1 text-xs text-foreground transition-colors hover:bg-muted"
                                title="Change colour"
                              >
                                <span
                                  className={`h-2 w-2 rounded-full ${record.accent_color ? '' : 'border border-dashed border-muted-foreground/70'}`}
                                  style={record.accent_color ? { backgroundColor: record.accent_color } : undefined}
                                  aria-hidden="true"
                                />
                                Colour
                              </button>
                            )}
                            <Button size="sm" variant="outline" onClick={() => setDrawer({ id: record.id, tab: 'overview' })}>
                              {canManage ? 'Manage' : 'View'}
                            </Button>
                          </div>
                        </div>
                        {isColorOpen && (
                          <div
                            data-testid={`ai-account-color-popover-${record.id}`}
                            className="flex flex-wrap items-center justify-between gap-2 border-t border-border/60 bg-muted/20 px-4 py-2.5 text-xs"
                          >
                            {colorEditable ? (
                              <div className="flex flex-wrap items-center gap-3">
                                <span className="font-medium text-foreground">Colour</span>
                                <AccountColorSwatches
                                  pickedHex={pickedColor}
                                  autoHex={autoColor}
                                  disabled={savingColorId === record.id}
                                  onSelect={hex => void handleQuickColorSave(record, hex)}
                                  testId={`ai-account-color-swatches-${record.id}`}
                                />
                                <span className="text-[11px] text-muted-foreground">
                                  {autoColor
                                    ? 'Assigned automatically (2+ accounts). Pick any swatch to override.'
                                    : pickedColor
                                      ? 'Custom colour saved.'
                                      : 'Single account — no dot by default.'}
                                </span>
                                {colorError && <span className="text-[11px] text-destructive">{colorError}</span>}
                              </div>
                            ) : (
                              <span className="text-muted-foreground">
                                Only {record.owner_name || 'the account owner'} can change this colour.
                              </span>
                            )}
                            <button
                              type="button"
                              aria-label="Close colour picker"
                              onClick={() => setColorPickerId(null)}
                              className="rounded p-0.5 text-muted-foreground hover:bg-muted hover:text-foreground"
                            >
                              <X className="h-3.5 w-3.5" />
                            </button>
                          </div>
                        )}
                        {isExtraOpen && extraCreditsTarget && (
                          <div className="border-t border-border/60 bg-muted/20 px-4 py-3">
                            <ExtraCreditsCard
                              kind={extraCreditsTarget.kind}
                              existingAccounts={accounts}
                              piVersion={providerMap.get('pi-cli')?.installed_version}
                              piInstallAvailable={providerMap.get('pi-cli')?.install_available}
                              onClose={() => setExtraCreditsTarget(null)}
                              onSaved={() => void refresh()}
                            />
                          </div>
                        )}
                      </li>
                    )
                  })}
                </ul>
              </section>
            ))}
          </div>
          )}
        </>
      )}

      {!loading && !error && saved.length === 0 && (
        <div className="rounded-xl border border-dashed border-border px-5 py-10 text-center">
          <p className="text-sm font-medium">No AI accounts connected yet.</p>
          <p className="mt-1 text-sm text-muted-foreground">Add an account to start using your preferred AI.</p>
          <Button className="mt-4" variant="outline" onClick={() => setChoosing(true)}>Add account</Button>
        </div>
      )}

      <div className="flex flex-wrap justify-between gap-3 text-xs text-muted-foreground">
        <span>
          {onThisMac
            ? `Programs on ${machine.thisComputer} without a login (such as Pi) appear under Add account.`
            : 'Choose the model inside each chat.'}
        </span>
        {onCosts && <button type="button" onClick={onCosts} className="hover:text-foreground">View usage &amp; costs →</button>}
      </div>

      {/* Add account provider picker */}
      {choosing && (
        <ModalPortal>
          <dialog
            ref={picker}
            aria-label="Add an AI account"
            onCancel={() => setChoosing(false)}
            className="fixed inset-0 z-[1000] m-auto max-h-[80vh] w-[calc(100%_-_2rem)] max-w-sm overflow-y-auto rounded-xl border border-border bg-popover p-5 text-foreground shadow-xl backdrop:bg-background/70"
          >
            <div className="flex items-center justify-between">
              <h3 className="text-lg font-semibold">Add an AI account</h3>
              <button autoFocus type="button" aria-label="Close provider picker" className="rounded p-1 text-muted-foreground hover:bg-muted" onClick={() => setChoosing(false)}>
                <X className="h-4 w-4" />
              </button>
            </div>
            <p className="mt-1 mb-4 text-xs text-muted-foreground">Choose a provider. Existing accounts stay connected.</p>
            {providers.map(provider => (
              <button
                type="button"
                key={provider.id}
                className="flex w-full items-center gap-3 rounded-lg p-3 text-left hover:bg-muted focus-visible:ring-2 focus-visible:ring-ring"
                onClick={() => { setChoosing(false); setSetup(provider.id) }}
              >
                {providerIcon(provider.id)}
                <span className="text-sm">
                  {codingProviderName(provider)}
                  <span className="block text-xs text-muted-foreground">
                    {provider.runtime_available === false
                      ? (provider.install_available
                          ? 'Install and connect'
                          : provider.install_command
                            ? 'Not installed · view install command'
                            : `Not available on ${machine.thisComputer}`)
                      : listedProviderIds.has(provider.id) ? 'Add another account' : 'Connect an account'}
                  </span>
                </span>
              </button>
            ))}
            {!loading && providers.length === 0 && <p className="text-sm text-muted-foreground">No providers are available here.</p>}
          </dialog>
        </ModalPortal>
      )}

      {companySetupOpen && remoteServers.length > 0 && (
        <ModalPortal>
          <div className="fixed inset-0 z-[1000] flex items-center justify-center p-4">
            <div className="fixed inset-0 bg-background/70 backdrop-blur-[1px]" aria-hidden="true" onClick={() => setCompanySetupOpen(false)} />
            <div role="dialog" aria-modal="true" aria-label="Set up organization account" className="relative z-10 w-full max-w-md rounded-xl border border-border bg-card p-5 text-foreground shadow-xl">
              <div className="flex items-center justify-between">
                <h2 className="text-base font-semibold">Set up organization account</h2>
                <button type="button" aria-label="Close" onClick={() => setCompanySetupOpen(false)} className="rounded p-1 text-muted-foreground hover:bg-muted">
                  <X className="h-4 w-4" />
                </button>
              </div>
              <p className="mt-1 mb-3 text-xs text-muted-foreground">
                Pick a server and provider to sign in, enable desktop app sharing, or configure who can use it (admins only).
              </p>
              {remoteServers.length > 1 && (
                <label className="mb-3 block space-y-1 text-xs">
                  <span className="font-medium text-muted-foreground">Server</span>
                  <select
                    value={companySetupServerId || remoteServers[0].id}
                    onChange={event => setCompanySetupServerId(event.target.value)}
                    className="w-full rounded-lg border border-border bg-background px-2.5 py-1.5 text-xs text-foreground"
                  >
                    {remoteServers.map(server => (
                      <option key={server.id} value={server.id}>{server.name}</option>
                    ))}
                  </select>
                </label>
              )}
              <div className="space-y-1">
                {providers.map(provider => {
                  const targetServer = remoteServers.find(s => s.id === (companySetupServerId || remoteServers[0].id)) ?? remoteServers[0]
                  return (
                    <button
                      key={provider.id}
                      type="button"
                      onClick={() => {
                        setCompanySetupOpen(false)
                        const synthetic: ProviderConnection = {
                          id: `global:${provider.id}`,
                          provider: provider.id,
                          display_name: `${targetServer.name} · ${codingProviderName(provider)} (organization)`,
                          scope: 'global',
                          auth_method: 'cli_login',
                          updated_at: '',
                          via_connection: targetServer.id,
                          relation: 'server',
                          can_manage: false,
                        }
                        setDrawer({ id: synthetic.id, tab: 'overview', syntheticRecord: synthetic })
                      }}
                      className="flex w-full items-center gap-3 rounded-lg p-2.5 text-left hover:bg-muted"
                    >
                      {providerIcon(provider.id)}
                      <span className="text-sm font-medium">{codingProviderName(provider)}</span>
                    </button>
                  )
                })}
              </div>
            </div>
          </div>
        </ModalPortal>
      )}

      {setup && (
        <Suspense fallback={<p role="status" className="text-sm text-muted-foreground">Opening account setup…</p>}>
          <CodingProvidersPanel key={setup} isOpen accountSetup initialProviderId={setup} onClose={() => { setSetup(undefined); void refresh(true) }} />
        </Suspense>
      )}

      {drawerRecord && drawer && (
        <AccountManageDrawer
          record={drawerRecord}
          provider={providerMap.get(drawerRecord.provider)}
          limitsView={limitsFor(drawerRecord)}
          initialTab={drawer.tab}
          autoStartSignIn={drawer.autoSignIn}
          onThisMac={onThisMac}
          isAdmin={isAdmin}
          connectedServers={connections}
          onClose={() => setDrawer(null)}
          onChanged={opts => { void refresh(Boolean(opts?.refreshRemote)); refreshAccountHealth() }}
          onStartCliUpdate={providerId => { setDrawer(null); void startCliUpdate(providerId) }}
        />
      )}
    </div>
  )
}
