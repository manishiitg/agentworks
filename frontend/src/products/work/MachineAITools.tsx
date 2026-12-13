// "AI accounts on <machine>" (#6345, #6363): shows ONLY the SSH machine's coding CLIs and accounts
// (machine default login + additional browser logins or API keys kept on that machine — never laptop
// accounts). Everything runs against the machine's own routes through the SSH tunnel (serverAccounts.ts).
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Check, CheckCircle2, CircleAlert, KeyRound, Loader2, LogIn, LogOut, Plus, RefreshCw, Terminal, Trash2, UserRound, Users, X } from 'lucide-react'
import GuidedProviderTerminal from '../../components/providers/GuidedProviderTerminal'
import { ACCOUNT_ACCENT_COLORS, maxEffortLabel } from '../../components/providers/AccountManageDrawer'
import { formatResetWhen, nestedServerLimitsPlace, refreshAccountHealth, useAccountLimits } from '../../components/providers/AccountHealth'
import { SharedAccountUsageLine } from '../../components/providers/SharedTokenUsageNotice'
import { accountRelation, accountStatusText } from '../../components/providers/ProviderAccounts'
import { allowedModelsText } from '../../utils/allowedModels'
import { Segmented } from '../../components/providers/ChoiceChips'
import { AiPlaceToolAction, fetchAiPlaces, type AiPlaceTool } from '../../components/providers/UseMineButton'
import { ServerSignIn } from '../../components/providers/ServerAccounts'
import ModalPortal from '../../components/ui/ModalPortal'
import llmConfigService, {
  providerApiErrorText,
  type AccountLimitsView,
  type ProviderAccountStatus,
  type ProviderConnection,
  type ProviderSetupSession,
} from '../../services/llm-config-api'
import { serverAccounts } from '../../services/serverAccounts'
import { updateDesktopConnection, type DesktopConnection } from '../../services/desktopConnections'
import { useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import { desktopLabels } from '../../utils/desktopPlatform'

/** The tools offered first when a machine has none: Claude Code first, Codex next; any other installable CLI follows. */
const PRIMARY_INSTALL_CHOICES = [{ id: 'claude-code', label: 'Claude Code' }, { id: 'codex-cli', label: 'Codex' }] as const
/** Every coding CLI whose own sign-in flow runs inside the app's terminal window (provider_setup.go). */
const CLI_SIGN_IN = new Set(['claude-code', 'codex-cli', 'cursor-cli', 'pi-cli', 'muse-cli', 'agy-cli'])
/** CLIs that support isolated per-account browser sign-in in their own private HOME on the SSH machine. */
const BROWSER_SIGN_IN = new Set(['claude-code', 'codex-cli', 'cursor-cli', 'muse-cli', 'agy-cli'])
/** CLIs whose logout command the backend supports via /sign-out. */
const SIGN_OUT_PROVIDERS = new Set(['claude-code', 'codex-cli', 'cursor-cli', 'muse-cli'])
const PROVIDER_ICONS: Record<string, string> = {
  'claude-code': 'claude.ico',
  'codex-cli': 'codex.png',
  'cursor-cli': 'cursor.svg',
  'pi-cli': 'pi.svg',
  'muse-cli': 'muse.ico',
  'agy-cli': 'antigravity.svg',
}

export type MachineTool = {
  id: string
  label: string
  installed: boolean
  signedIn: boolean
  canSignIn: boolean
  installAvailable: boolean
  version?: string
}

function formatUsageWindowLabel(raw: string): string {
  const trimmed = raw.trim()
  const lower = trimmed.toLowerCase()
  if (lower === 'five_hour' || lower === '5-hour limit' || lower === '5h') return '5-hour'
  if (lower === 'seven_day' || lower === 'weekly limit' || lower === '7d') return '7-day'
  if (lower.startsWith('seven_day_')) return `7-day · ${trimmed.slice('seven_day_'.length).replace(/_/g, ' ')}`
  return trimmed
}

const usagePct = (value: number) => Math.min(100, Math.max(0, Math.round(value)))
const formatUsd = (value: number) => `$${value.toFixed(value < 100 ? 2 : 0)}`

function keyHelpFor(provider: string): { label: string; hint: string } {
  switch (provider) {
    case 'claude-code':
      return { label: 'Claude token', hint: 'Run "claude setup-token" and paste what it prints. Uses your Claude plan.' }
    case 'cursor-cli':
      return { label: 'Cursor API key', hint: 'cursor.com → Settings → API keys. Billed to that Cursor account.' }
    case 'codex-cli':
      return { label: 'OpenAI API key', hint: 'platform.openai.com → API keys. Billed per use.' }
    case 'agy-cli':
      return { label: 'Gemini API key', hint: 'aistudio.google.com → Get API key.' }
    default:
      return { label: 'API key', hint: '' }
  }
}

/** Every coding CLI the machine's server knows, in its own order, with what is installed and signed in there. */
export async function loadMachineTools(serverId: string): Promise<MachineTool[]> {
  const manifest = await llmConfigService.getProviderManifest(serverId)
  const order = manifest.provider_order || []
  return (manifest.providers || [])
    .filter(entry => entry.integration_kind === 'coding_agent' && entry.kind === 'local_cli')
    .sort((a, b) => (order.indexOf(a.id) + 1 || 999) - (order.indexOf(b.id) + 1 || 999))
    .map(entry => ({
      id: entry.id,
      label: entry.display_name || entry.id,
      installed: entry.runtime_available === true,
      signedIn: entry.runtime_available === true && entry.auth_configured === true,
      canSignIn: CLI_SIGN_IN.has(entry.id),
      installAvailable: entry.install_available === true,
      version: entry.installed_version || undefined,
    }))
}

/** True when the machine has at least one coding tool installed and ready (default login or added account). */
export const machineReady = (tools: MachineTool[], accounts: ProviderConnection[] = []) => tools.some(tool => (
  tool.signedIn || (
    tool.installed && accounts.some(record =>
      record.provider === tool.id && accountRelation(record) === 'own' && record.configured !== false && !record.paused,
    )
  )
))

type SigningInTarget = { provider: string; accountId: string }
type ConfirmAction = { kind: 'remove' | 'sign_out'; record: ProviderConnection; label: string }

const inputClass = 'mt-1 block w-full rounded-lg border border-border bg-background px-3 py-2 text-sm text-foreground outline-none focus:border-primary'
const subtleButtonClass = 'inline-flex items-center gap-1 rounded-md border border-border px-2 py-1 text-xs font-medium text-foreground hover:bg-muted disabled:pointer-events-none disabled:opacity-50'

export function MachineAITools({
  server,
  onReadyChange,
  onChanged,
  initialAddProvider,
  compact = false,
}: {
  server: DesktopConnection
  onReadyChange?: (ready: boolean) => void
  onChanged?: () => void
  /** When set, opens the inline "+ Add account" form pre-selected to this provider once tools load. */
  initialAddProvider?: string
  /** First-time setup inside ConnectSSHModal: keeps the view compact while still allowing sign-in and install. */
  compact?: boolean
}) {
  const [tools, setTools] = useState<MachineTool[] | null>(null)
  const [accounts, setAccounts] = useState<ProviderConnection[]>([])
  // Add a machine: what the server says about each tool here, for "Use my <tool> here" (#6842).
  const [placeTools, setPlaceTools] = useState<AiPlaceTool[]>([])
  // The tool just installed with that button: bringing the person's account follows by itself.
  const [bringing, setBringing] = useState('')
  const [statuses, setStatuses] = useState<Record<string, ProviderAccountStatus>>({})
  const [loadError, setLoadError] = useState('')
  const [actionError, setActionError] = useState('')
  const [actionBusy, setActionBusy] = useState(false)
  const [installing, setInstalling] = useState<{ provider: string; session: ProviderSetupSession } | null>(null)
  const [installError, setInstallError] = useState<{ provider: string; text: string } | null>(null)
  const [signingIn, setSigningIn] = useState<SigningInTarget | null>(null)
  const [confirming, setConfirming] = useState<ConfirmAction | null>(null)
  const [refreshing, setRefreshing] = useState(false)
  const liveMachineColor = useConnectedWorkStore(state => state.connections.find(c => c.id === server.id)?.accent_color)
  const [machineColor, setMachineColor] = useState(server.accent_color || '')
  const [savingMachineColor, setSavingMachineColor] = useState(false)
  const [editingColorAccountId, setEditingColorAccountId] = useState<string | null>(null)
  const [savingAccountColorId, setSavingAccountColorId] = useState<string | null>(null)
  useEffect(() => {
    setMachineColor(liveMachineColor ?? server.accent_color ?? '')
  }, [liveMachineColor, server.accent_color])
  const companyViaIds = useMemo(
    () => Array.from(new Set(accounts.map(record => record.via_connection).filter((id): id is string => Boolean(id)))),
    [accounts],
  )
  const limitPlaces = useMemo(
    () => compact ? [] : [server.id, ...companyViaIds.map(via => nestedServerLimitsPlace(server.id, via))],
    [compact, server.id, companyViaIds],
  )
  const limitsMap = useAccountLimits(limitPlaces)

  // Inline "+ Add account on <machine>" state.
  const [adding, setAdding] = useState(false)
  const [addProvider, setAddProvider] = useState('')
  const [addHow, setAddHow] = useState<'browser' | 'key'>('browser')
  const [addName, setAddName] = useState('')
  const [addCredential, setAddCredential] = useState('')
  const [addBusy, setAddBusy] = useState(false)
  const [addError, setAddError] = useState('')
  const initialAddApplied = useRef(false)

  const onReadyChangeRef = useRef(onReadyChange)
  onReadyChangeRef.current = onReadyChange
  const onChangedRef = useRef(onChanged)
  onChangedRef.current = onChanged

  const api = useMemo(() => serverAccounts(server.id), [server.id])
  const machine = desktopLabels()
  const label = (provider: string) => tools?.find(tool => tool.id === provider)?.label
    || PRIMARY_INSTALL_CHOICES.find(tool => tool.id === provider)?.label
    || provider

  const reload = useCallback(async (notifyChanged = false, forceRefresh = false) => {
    try {
      const asked = compact ? fetchAiPlaces(server.id).catch(() => []) : undefined
      const nextTools = await loadMachineTools(server.id)
      const places = asked ? await asked : []
      const nextPlaceTools = places.find(place => place.id === server.id && place.reachable)?.tools ?? []
      setPlaceTools(nextPlaceTools)
      setTools(nextTools)
      setLoadError('')
      const shouldLoadAccounts = !compact || nextTools.some(tool => tool.installed && (tool.id !== 'pi-cli' || tool.signedIn))
      if (!shouldLoadAccounts) {
        setAccounts([])
        onReadyChangeRef.current?.(machineReady(nextTools, []))
        if (notifyChanged) onChangedRef.current?.()
        return { tools: nextTools, accounts: [] as ProviderConnection[], placeTools: nextPlaceTools }
      }
      const nextAccounts = await api.listAll(forceRefresh).catch(() => [] as ProviderConnection[])
      setAccounts(nextAccounts)
      onReadyChangeRef.current?.(machineReady(nextTools, nextAccounts))
      if (notifyChanged) onChangedRef.current?.()
      return { tools: nextTools, accounts: nextAccounts, placeTools: nextPlaceTools }
    } catch {
      setLoadError(`Couldn't check the AI tools on ${server.name}.`)
      return null
    }
  }, [api, compact, server.id, server.name])

  const finishSignIn = useCallback((providerId: string, accountId: string) => {
    const targetId = accountId || `global:${providerId}`
    setSigningIn(null)
    setStatuses(current => {
      if (!(targetId in current)) return current
      const next = { ...current }
      delete next[targetId]
      return next
    })
    void reload(true, true).then(result => {
      const account = result?.accounts.find(record => record.id === targetId)
      const tool = result?.tools.find(item => item.id === providerId)
      console.info('[MACHINE_AI_ACCOUNTS]', {
        event: 'post_signin_status',
        connection: server.id,
        provider: providerId,
        account: targetId,
        configured: account?.configured ?? null,
        signed_in: tool?.signedIn ?? null,
      })
    })
  }, [reload, server.id])

  useEffect(() => { void reload(false) }, [reload])

  // Cheap status check for configured accounts on this machine so signed-in rows show their identity (email/plan).
  useEffect(() => {
    if (!tools || compact) return
    let cancelled = false
    const installedIds = new Set(tools.filter(tool => tool.installed).map(tool => tool.id))
    const toCheck = accounts.filter(record =>
      installedIds.has(record.provider)
      && record.configured !== false
      && !record.via_connection
      && (accountRelation(record) === 'own' || tools.some(tool => tool.id === record.provider && tool.signedIn)),
    )
    for (const record of toCheck) {
      void api.getStatus(record.id, false).then(status => {
        if (!cancelled) setStatuses(current => ({ ...current, [record.id]: status }))
      }).catch(() => undefined)
    }
    return () => { cancelled = true }
  }, [api, tools, accounts, compact])

  // On Linux machines with npx, Pi reports runtime_available=true via npx fallback even when pi was never installed.
  // Don't show unconfigured Pi as "Installed, not signed in"; show Pi only if already configured or has saved accounts.
  const shown = useMemo(() => {
    if (!tools) return []
    return tools.filter(tool => tool.installed && (
      tool.id !== 'pi-cli'
      || tool.signedIn
      || accounts.some(record => record.provider === 'pi-cli' && accountRelation(record) === 'own')
    ))
  }, [tools, accounts])

  // CLIs on this machine where adding another account (browser login or API key/token) is supported.
  const addableTools = useMemo(() => shown.filter(tool => {
    const serverRecord = accounts.find(record => record.provider === tool.id && accountRelation(record) === 'server')
    return serverRecord?.personal_accounts_allowed !== false && tool.id !== 'pi-cli'
  }), [shown, accounts])

  const openAddForm = useCallback((preferredProvider?: string) => {
    const target = (preferredProvider && addableTools.find(tool => tool.id === preferredProvider)?.id)
      || addableTools[0]?.id
      || ''
    if (!target) return
    setAddProvider(target)
    setAddHow(BROWSER_SIGN_IN.has(target) ? 'browser' : 'key')
    setAddName('')
    setAddCredential('')
    setAddError('')
    setActionError('')
    setSigningIn(null)
    setConfirming(null)
    setAdding(true)
  }, [addableTools])

  // If opened via "+ Add account on <machine>" from the chat menu, jump straight to the add form once tools load.
  useEffect(() => {
    if (!initialAddProvider || initialAddApplied.current || !tools || addableTools.length === 0) return
    initialAddApplied.current = true
    openAddForm(initialAddProvider)
  }, [initialAddProvider, tools, addableTools, openAddForm])

  const install = async (provider: string) => {
    setInstallError(null); setSigningIn(null); setAdding(false); setActionError('')
    try {
      let session: ProviderSetupSession
      try { session = await api.startInstall(provider) } catch (error) {
        if ((error as { response?: { status?: number } })?.response?.status !== 409) throw error
        session = await api.startInstall(provider, true)
      }
      setInstalling({ provider, session })
    } catch (error) {
      setInstallError({ provider, text: providerApiErrorText(error, `Couldn't start installing ${label(provider)} on ${server.name}.`) })
    }
  }

  const installFinished = async (provider: string) => {
    setInstalling(null)
    const result = await reload(true)
    const tool = result?.tools.find(item => item.id === provider)
    if (!tool?.installed) {
      setInstallError({ provider, text: `${label(provider)} didn't install on ${server.name}. The window above shows why; often the machine can't reach the internet. Install it on the machine yourself, then press Check again.` })
      return
    }
    if (tool.signedIn) return
    if (result?.placeTools.some(item => item.provider === provider && item.state === 'missing' && item.method)) setBringing(provider)
    else setSigningIn({ provider, accountId: '' })
  }

  const saveNewAccount = async () => {
    if (!addProvider || addBusy) return
    if (addHow === 'key' && !addCredential.trim()) {
      setAddError(`Paste a ${keyHelpFor(addProvider).label.toLowerCase()} first.`)
      return
    }
    setAddBusy(true)
    setAddError('')
    try {
      const displayName = addName.trim() || `${label(addProvider)} (${addHow === 'browser' ? 'account' : 'key'})`
      const record = await api.add({
        provider: addProvider,
        display_name: displayName,
        ...(addHow === 'browser' ? { auth_method: 'cli_login' } : { credential: addCredential.trim() }),
      })
      setAdding(false)
      setAddName('')
      setAddCredential('')
      await reload(true, addHow === 'key')
      if (addHow === 'browser') {
        setSigningIn({ provider: addProvider, accountId: record.id })
      }
    } catch (error) {
      setAddError(providerApiErrorText(error, `Couldn't add the account on ${server.name}.`))
    } finally {
      setAddBusy(false)
    }
  }

  const runConfirmedAction = async (action: ConfirmAction) => {
    setActionBusy(true)
    setActionError('')
    try {
      if (action.kind === 'remove') {
        await api.remove(action.record.id)
      } else {
        await api.signOut(action.record.id)
      }
      setConfirming(null)
      setStatuses(current => { const next = { ...current }; delete next[action.record.id]; return next })
      await reload(true)
    } catch (error) {
      setActionError(providerApiErrorText(error, action.kind === 'remove' ? `Couldn't remove ${action.label}.` : `Couldn't sign out ${action.label}.`))
    } finally {
      setActionBusy(false)
    }
  }

  if (loadError) {
    return (
      <div className="mt-2 text-xs text-destructive" role="alert">
        {loadError} <button type="button" className="underline" onClick={() => void reload(false)}>Check again</button>
      </div>
    )
  }
  if (!tools) {
    return (
      <p className="mt-2 flex items-center gap-1.5 text-xs text-muted-foreground">
        <Loader2 className="h-3 w-3 animate-spin" />Checking the AI accounts on {server.name}…
      </p>
    )
  }

  const installable = tools.filter(tool => !tool.installed && tool.installAvailable && tool.id !== 'pi-cli')
  const extraInstallable = installable.filter(tool => tool.id !== 'claude-code' && tool.id !== 'codex-cli')
  const other = installError?.provider === 'claude-code' ? 'codex-cli' : 'claude-code'
  const keyHelp = keyHelpFor(addProvider)
  const addHowOptions = [
    ...(BROWSER_SIGN_IN.has(addProvider) ? [{ value: 'browser' as const, label: 'Sign in with browser' }] : []),
    { value: 'key' as const, label: addProvider === 'claude-code' ? 'Paste a token' : 'Paste a key' },
  ]
  const totalAccounts = shown.reduce((sum, tool) => {
    const ownCount = accounts.filter(record => record.provider === tool.id && accountRelation(record) === 'own' && !record.via_connection).length
    return sum + (tool.signedIn ? 1 : 0) + ownCount
  }, 0)
  const companyAccountsCount = shown.reduce((sum, tool) => (
    sum + accounts.filter(record => record.provider === tool.id && Boolean(record.via_connection)).length
  ), 0)

  const renderStatus = (recordId: string, configured: boolean, isKey: boolean) => {
    const status = statuses[recordId]
    if (status) {
      const text = accountStatusText(status, isKey)
      const ok = status.state === 'signed_in'
      const warn = status.state === 'signed_out' || status.state === 'key_rejected'
      return (
        <span className={`inline-flex items-center gap-1.5 text-xs ${ok ? 'text-emerald-600 dark:text-emerald-400' : warn ? 'text-amber-700 dark:text-amber-400' : 'text-muted-foreground'}`}>
          <span className={`h-1.5 w-1.5 rounded-full ${ok ? 'bg-emerald-500' : warn ? 'bg-amber-500' : 'bg-muted-foreground'}`} />
          {text}
        </span>
      )
    }
    if (configured) {
      return (
        <span className="inline-flex items-center gap-1.5 text-xs text-emerald-600 dark:text-emerald-400">
          <span className="h-1.5 w-1.5 rounded-full bg-emerald-500" />
          {isKey ? 'Key saved' : 'Signed in'}
        </span>
      )
    }
    return (
      <span className="inline-flex items-center gap-1.5 text-xs text-amber-700 dark:text-amber-400">
        <span className="h-1.5 w-1.5 rounded-full bg-amber-500" />
        Not signed in
      </span>
    )
  }

  const renderUsage = (providerId: string, accountId: string, place = server.id, testIdAccountId = accountId, ownOnServer = false) => {
    if (compact) return null
    const placeAccounts = limitsMap.get(place)?.accounts
    const view: AccountLimitsView | undefined = placeAccounts?.find(
      item => item.provider === providerId && item.account_id === accountId,
    ) ?? (ownOnServer ? placeAccounts?.find(item => item.provider === providerId && !item.shared_server) : undefined)
    if (!view) return null
    const windows = view.snapshot?.windows ?? []
    const showSpend = view.billing === 'api_key' && view.spend && (view.spend.today_usd > 0 || view.spend.week_usd > 0)
    if (!view.sign_in?.needed && windows.length === 0 && !showSpend) return null
    return (
      <div data-testid={`machine-account-usage-${testIdAccountId}`} className="mt-2 space-y-1.5 pl-9 text-xs">
        {view.sign_in?.needed && (
          <p className="text-destructive">
            Sign-in expired{view.sign_in.since ? ` (${formatResetWhen(view.sign_in.since)})` : ''} · sign in again to resume chats.
          </p>
        )}
        {!view.sign_in?.needed && windows.length > 0 && (
          <div className="grid grid-cols-[max-content_minmax(5rem,10rem)_max-content] items-center gap-x-2.5 gap-y-1 text-muted-foreground">
            {windows.map((win, index) => {
              const used = usagePct(win.used_percent)
              const barColor = used >= 90 ? 'bg-destructive' : used >= 70 ? 'bg-amber-500' : 'bg-emerald-500'
              return (
                <div key={`${win.label}:${index}`} className="contents">
                  <span className="truncate">{formatUsageWindowLabel(win.label)}</span>
                  <span className="h-1.5 overflow-hidden rounded-full bg-muted" aria-hidden="true">
                    <span className={`block h-full rounded-full ${barColor}`} style={{ width: `${used}%` }} />
                  </span>
                  <span className="tabular-nums">
                    {used}% used{win.resets_at ? ` · resets ${formatResetWhen(win.resets_at)}` : ''}
                  </span>
                </div>
              )
            })}
          </div>
        )}
        {showSpend && view.spend && (
          <p className="text-muted-foreground">
            Spend: <span className="font-medium text-foreground">{formatUsd(view.spend.today_usd)} today · {formatUsd(view.spend.week_usd)} this week</span>
          </p>
        )}
      </div>
    )
  }

  const saveMachineColor = async (hex: string) => {
    const previous = machineColor
    setMachineColor(hex)
    setSavingMachineColor(true)
    setActionError('')
    try {
      await updateDesktopConnection(server.id, { accent_color: hex })
      await useConnectedWorkStore.getState().refresh()
      onChangedRef.current?.()
    } catch (cause) {
      setMachineColor(previous)
      setActionError(cause instanceof Error ? cause.message : 'Could not save machine colour.')
    } finally {
      setSavingMachineColor(false)
    }
  }

  const saveAccountColor = async (accountId: string, hex: string) => {
    setSavingAccountColorId(accountId)
    setActionError('')
    try {
      await api.updateAccount(accountId, { accent_color: hex })
      setAccounts(current => current.map(item => item.id === accountId ? { ...item, accent_color: hex || undefined, accent_color_default: false } : item))
      setEditingColorAccountId(null)
      window.dispatchEvent(new Event('provider-connections-changed'))
      onChangedRef.current?.()
      void reload(true)
    } catch (cause) {
      setActionError(providerApiErrorText(cause, 'Could not save account colour.'))
    } finally {
      setSavingAccountColorId(null)
    }
  }

  const renderAccountColorSwatches = (accountId: string, pickedHex: string, autoHex = '') => (
    <div className="mt-2 flex flex-wrap items-center gap-1.5 pl-9" data-testid={`machine-account-color-picker-${accountId}`}>
      <span className="text-[11px] text-muted-foreground">Colour:</span>
      {ACCOUNT_ACCENT_COLORS.map(hex => {
        const selected = pickedHex.toLowerCase() === hex.toLowerCase()
        const isAuto = !pickedHex && autoHex.toLowerCase() === hex.toLowerCase()
        return (
          <button
            key={hex}
            type="button"
            disabled={savingAccountColorId === accountId}
            aria-label={`Set colour ${hex}`}
            aria-pressed={selected}
            onClick={() => void saveAccountColor(accountId, selected ? '' : hex)}
            className={`flex h-5 w-5 items-center justify-center rounded-full border transition-transform hover:scale-110 disabled:opacity-50 ${selected ? 'border-foreground ring-2 ring-foreground/25' : isAuto ? 'border-foreground/50 ring-2 ring-foreground/15' : 'border-transparent'}`}
            style={{ backgroundColor: hex }}
          >
            {selected && <Check className="h-3 w-3 text-primary-foreground" aria-hidden="true" />}
          </button>
        )
      })}
      {pickedHex && (
        <button
          type="button"
          disabled={savingAccountColorId === accountId}
          onClick={() => void saveAccountColor(accountId, '')}
          className="rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"
        >
          Clear
        </button>
      )}
      {!pickedHex && autoHex && <span className="text-[11px] text-muted-foreground">Auto</span>}
    </div>
  )

  return (
    <div className="mt-3 space-y-3" data-testid="machine-ai-tools">
      {!compact && (
        <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-border bg-muted/25 px-3 py-2" data-testid="machine-color-bar">
          <div className="flex items-center gap-2 text-xs">
            <span className="font-medium text-foreground">Machine colour</span>
            <span className="text-muted-foreground">Shown in the left menu, chat chip, and account lists</span>
          </div>
          <div className="flex items-center gap-1.5">
            {ACCOUNT_ACCENT_COLORS.map(hex => {
              const selected = machineColor.toLowerCase() === hex.toLowerCase()
              return (
                <button
                  key={hex}
                  type="button"
                  disabled={savingMachineColor}
                  aria-label={`Set ${server.name} colour ${hex}`}
                  aria-pressed={selected}
                  onClick={() => void saveMachineColor(selected ? '' : hex)}
                  className={`flex h-5 w-5 items-center justify-center rounded-full border transition-transform hover:scale-110 disabled:opacity-50 ${selected ? 'border-foreground ring-2 ring-foreground/25' : 'border-transparent'}`}
                  style={{ backgroundColor: hex }}
                >
                  {selected && <Check className="h-3 w-3 text-primary-foreground" aria-hidden="true" />}
                </button>
              )
            })}
            {machineColor && (
              <button
                type="button"
                disabled={savingMachineColor}
                onClick={() => void saveMachineColor('')}
                className="rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"
              >
                None
              </button>
            )}
          </div>
        </div>
      )}
      {!compact && shown.length > 0 && (
        <div className="flex flex-wrap items-center justify-between gap-2">
          <p className="text-xs text-muted-foreground">
            {shown.length} {shown.length === 1 ? 'CLI' : 'CLIs'} installed · {totalAccounts} {totalAccounts === 1 ? 'account' : 'accounts'} on {server.name}
            {companyAccountsCount > 0 ? ` · ${companyAccountsCount} from organization server` : ''}
          </p>
          <div className="flex items-center gap-1.5">
            <button
              type="button"
              aria-label={`Refresh accounts and usage on ${server.name}`}
              disabled={refreshing}
              onClick={() => {
                setRefreshing(true)
                setStatuses({})
                refreshAccountHealth()
                void reload(false, true).finally(() => setRefreshing(false))
              }}
              className="inline-flex items-center justify-center rounded-lg border border-border p-1.5 text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"
            >
              <RefreshCw className={`h-3.5 w-3.5 ${refreshing ? 'animate-spin' : ''}`} aria-hidden="true" />
            </button>
            {addableTools.length > 0 && !adding && (
              <button
                type="button"
                data-testid="machine-add-account-btn"
                onClick={() => openAddForm()}
                className="inline-flex items-center gap-1.5 rounded-lg bg-primary px-2.5 py-1.5 text-xs font-medium text-primary-foreground hover:bg-primary/90"
              >
                <Plus className="h-3.5 w-3.5" aria-hidden="true" />Add account
              </button>
            )}
          </div>
        </div>
      )}

      {actionError && (
        <p role="alert" className="rounded-lg border border-destructive/30 bg-destructive/10 px-3 py-2 text-xs text-destructive">
          {actionError}
        </p>
      )}

      {adding && addableTools.length > 0 && (
        <form
          data-testid="machine-add-account-form"
          className="space-y-3 rounded-xl border border-border bg-muted/30 p-3.5"
          onSubmit={event => { event.preventDefault(); void saveNewAccount() }}
        >
          <div className="flex items-start justify-between gap-2">
            <div>
              <h3 className="text-sm font-semibold text-foreground">Add account on {server.name}</h3>
              <p className="mt-0.5 text-xs text-muted-foreground">Saved on {server.name} only. Never stored on {machine.thisComputer}.</p>
            </div>
            <button type="button" aria-label="Close add account" disabled={addBusy} onClick={() => setAdding(false)} className="rounded p-1 text-muted-foreground hover:bg-muted">
              <X className="h-4 w-4" />
            </button>
          </div>

          {addableTools.length > 1 && (
            <label className="block text-xs font-medium text-foreground">
              AI tool on {server.name}
              <select
                data-testid="machine-add-account-provider"
                value={addProvider}
                disabled={addBusy}
                onChange={event => {
                  const next = event.target.value
                  setAddProvider(next)
                  setAddHow(BROWSER_SIGN_IN.has(next) ? 'browser' : 'key')
                  setAddError('')
                }}
                className={inputClass}
              >
                {addableTools.map(tool => <option key={tool.id} value={tool.id}>{tool.label}</option>)}
              </select>
            </label>
          )}

          {addHowOptions.length > 1 && (
            <div className="space-y-1.5">
              <p className="text-xs font-medium text-foreground">How</p>
              <Segmented
                label="How to add account"
                value={addHow}
                options={addHowOptions}
                onChange={value => { setAddHow(value); setAddError('') }}
                disabled={addBusy}
              />
            </div>
          )}

          <label className="block text-xs font-medium text-foreground">
            Account name
            <input
              data-testid="machine-add-account-name"
              maxLength={120}
              disabled={addBusy}
              placeholder={`e.g. Work ${label(addProvider)}`}
              value={addName}
              onChange={event => setAddName(event.target.value)}
              className={inputClass}
            />
          </label>

          {addHow === 'key' ? (
            <label className="block text-xs font-medium text-foreground">
              {keyHelp.label}
              <input
                data-testid="machine-add-account-credential"
                required
                type="password"
                autoComplete="new-password"
                disabled={addBusy}
                placeholder="Paste it here"
                value={addCredential}
                onChange={event => setAddCredential(event.target.value)}
                className={inputClass}
              />
              {keyHelp.hint && <span className="mt-1 block font-normal text-muted-foreground">{keyHelp.hint}</span>}
            </label>
          ) : (
            <p className="text-xs text-muted-foreground">
              After saving, a sign-in window opens right here using a separate login folder on {server.name}, leaving {server.name}'s default login untouched.
            </p>
          )}

          {addError && <p role="alert" className="rounded-lg bg-destructive/10 px-3 py-2 text-xs text-destructive">{addError}</p>}

          <div className="flex items-center gap-2">
            <button
              type="submit"
              data-testid="machine-add-account-submit"
              disabled={addBusy}
              className="inline-flex items-center gap-1.5 rounded-lg bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground hover:bg-primary/90 disabled:opacity-50"
            >
              {addBusy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              {addBusy ? 'Saving…' : addHow === 'browser' ? 'Save & sign in' : 'Save account'}
            </button>
            <button
              type="button"
              disabled={addBusy}
              onClick={() => setAdding(false)}
              className="rounded-lg border border-border px-3 py-1.5 text-xs font-medium text-foreground hover:bg-muted"
            >
              Cancel
            </button>
          </div>
        </form>
      )}

      {shown.length > 0 && (
        <div className="space-y-2.5">
          {shown.map(tool => {
            const defaultRecord = accounts.find(record => record.provider === tool.id && accountRelation(record) === 'server')
            const ownAccounts = accounts.filter(record => record.provider === tool.id && accountRelation(record) === 'own' && !record.via_connection)
            const companyAccounts = accounts.filter(record => record.provider === tool.id && Boolean(record.via_connection))
            const defaultId = defaultRecord?.id || `global:${tool.id}`
            const placeTool = placeTools.find(item => item.provider === tool.id)
            const canAddForTool = !compact && defaultRecord?.personal_accounts_allowed !== false && tool.id !== 'pi-cli'
            const isSigningDefault = signingIn?.provider === tool.id && signingIn.accountId === ''
            const confirmingDefault = confirming?.record.id === defaultId

            return (
              <section key={tool.id} data-testid={`machine-tool-${tool.id}`} className="overflow-hidden rounded-xl border border-border bg-card">
                <div className="flex items-center gap-2.5 border-b border-border bg-muted/30 px-3 py-2">
                  <div className="flex h-6 w-6 shrink-0 items-center justify-center rounded-md bg-background ring-1 ring-border">
                    {PROVIDER_ICONS[tool.id]
                      ? <img src={`/provider-icons/${PROVIDER_ICONS[tool.id]}`} alt="" className="h-4 w-4 rounded object-contain" />
                      : <Terminal className="h-3.5 w-3.5 text-muted-foreground" aria-hidden="true" />}
                  </div>
                  <div className="min-w-0 flex-1">
                    <span className="text-sm font-semibold text-foreground">{tool.label}</span>
                    {tool.version && <span className="ml-2 text-[11px] text-muted-foreground">v{tool.version}</span>}
                  </div>
                  {canAddForTool && (
                    <button
                      type="button"
                      onClick={() => openAddForm(tool.id)}
                      className="inline-flex items-center gap-1 rounded-md px-2 py-1 text-xs font-medium text-muted-foreground hover:bg-muted hover:text-foreground"
                    >
                      <Plus className="h-3 w-3" aria-hidden="true" />Add
                    </button>
                  )}
                </div>

                <ul className="divide-y divide-border">
                  {/* Machine default CLI login (e.g. ~/.codex, ~/.claude, ~/.gemini on the SSH host). */}
                  <li className="px-3 py-2.5">
                    <div className="flex flex-wrap items-center gap-2">
                      <div className="relative flex h-7 w-7 shrink-0 items-center justify-center rounded-md bg-muted text-muted-foreground">
                        <Terminal className="h-3.5 w-3.5" aria-hidden="true" />
                        {(defaultRecord?.accent_color || machineColor) && (
                          <span
                            className="absolute -right-0.5 -top-0.5 h-2.5 w-2.5 rounded-full ring-2 ring-card"
                            style={{ backgroundColor: defaultRecord?.accent_color || machineColor }}
                            aria-hidden="true"
                          />
                        )}
                      </div>
                      <div className="min-w-0 flex-1">
                        <div className="flex flex-wrap items-center gap-1.5">
                          <span className="text-sm font-medium text-foreground">{server.name} default</span>
                          <span className="rounded bg-muted px-1.5 py-0.5 text-[10px] font-medium text-muted-foreground">Machine login</span>
                        </div>
                        <div className="mt-0.5">{renderStatus(defaultId, tool.signedIn, false)}</div>
                        {placeTool?.state === 'missing' && placeTool.note && <p className="mt-0.5 text-xs text-muted-foreground">{placeTool.note}</p>}
                        {placeTool?.state === 'not_allowed' && <p className="mt-0.5 text-xs text-muted-foreground">{placeTool.reason}</p>}
                      </div>
                      <div className="flex flex-wrap items-center gap-1.5">
                        {!compact && !confirmingDefault && (
                          <button
                            type="button"
                            data-testid={`machine-account-color-btn-${defaultId}`}
                            onClick={() => setEditingColorAccountId(current => current === defaultId ? null : defaultId)}
                            className={subtleButtonClass}
                            title="Set colour for this account"
                          >
                            <span
                              className="h-2.5 w-2.5 rounded-full border border-border"
                              style={{ backgroundColor: defaultRecord?.accent_color || machineColor || 'transparent' }}
                              aria-hidden="true"
                            />
                            Colour
                          </button>
                        )}
                        <AiPlaceToolAction place={server.id} tool={placeTool} autoStart={bringing === tool.id} onDone={() => { setBringing(''); void reload(true, true) }} />
                        {!tool.signedIn && tool.canSignIn && !isSigningDefault && !placeTool?.method && placeTool?.state !== 'not_allowed' && !(compact && ownAccounts.length > 0) && (
                          <button type="button" onClick={() => { setConfirming(null); setSigningIn({ provider: tool.id, accountId: '' }) }} className={subtleButtonClass}>
                            <LogIn className="h-3 w-3" aria-hidden="true" />Sign in
                          </button>
                        )}
                        {!compact && tool.signedIn && tool.canSignIn && !isSigningDefault && !confirmingDefault && (
                          <button type="button" onClick={() => { setConfirming(null); setSigningIn({ provider: tool.id, accountId: '' }) }} className={subtleButtonClass}>
                            Sign in again
                          </button>
                        )}
                        {!compact && tool.signedIn && SIGN_OUT_PROVIDERS.has(tool.id) && defaultRecord && !confirmingDefault && (
                          <button
                            type="button"
                            disabled={actionBusy}
                            onClick={() => setConfirming({ kind: 'sign_out', record: defaultRecord, label: `${server.name} default (${tool.label})` })}
                            className="inline-flex items-center gap-1 rounded-md px-2 py-1 text-xs text-muted-foreground hover:bg-muted hover:text-destructive disabled:opacity-50"
                          >
                            <LogOut className="h-3 w-3" aria-hidden="true" />Sign out
                          </button>
                        )}
                        {confirmingDefault && confirming && (
                          <div className="flex items-center gap-1.5">
                            <button type="button" disabled={actionBusy} onClick={() => void runConfirmedAction(confirming)} className="rounded-md bg-destructive px-2 py-1 text-xs font-medium text-destructive-foreground hover:opacity-90 disabled:opacity-50">
                              {actionBusy ? 'Signing out…' : 'Confirm sign out'}
                            </button>
                            <button type="button" disabled={actionBusy} onClick={() => setConfirming(null)} className={subtleButtonClass}>Cancel</button>
                          </div>
                        )}
                      </div>
                    </div>
                    {editingColorAccountId === defaultId && renderAccountColorSwatches(
                      defaultId,
                      defaultRecord?.accent_color_default ? '' : (defaultRecord?.accent_color || ''),
                      defaultRecord?.accent_color_default ? (defaultRecord?.accent_color || '') : '',
                    )}
                    {tool.signedIn && renderUsage(tool.id, defaultId)}
                    {isSigningDefault && (
                      <ServerSignIn server={server} provider={tool.id} accountId="" onDone={() => finishSignIn(tool.id, '')} />
                    )}
                  </li>

                  {/* Additional accounts saved on this SSH machine (isolated browser logins or API keys/tokens). */}
                  {ownAccounts.map(record => {
                    const isKey = record.auth_method !== 'cli_login'
                    const isSigningThis = signingIn?.provider === tool.id && signingIn.accountId === record.id
                    const isConfirmingThis = confirming?.record.id === record.id
                    const authBadge = record.auth_method === 'cli_login' ? 'Browser login' : record.auth_method === 'oauth_token' ? 'Token' : 'API key'

                    return (
                      <li key={record.id} data-testid={`machine-account-${record.id}`} className="px-3 py-2.5">
                        <div className="flex flex-wrap items-center gap-2">
                          <div className="relative flex h-7 w-7 shrink-0 items-center justify-center rounded-md bg-muted text-muted-foreground">
                            {isKey ? <KeyRound className="h-3.5 w-3.5" aria-hidden="true" /> : <UserRound className="h-3.5 w-3.5" aria-hidden="true" />}
                            {(record.accent_color || machineColor) && (
                              <span
                                className="absolute -right-0.5 -top-0.5 h-2.5 w-2.5 rounded-full ring-2 ring-card"
                                style={{ backgroundColor: record.accent_color || machineColor }}
                                aria-hidden="true"
                              />
                            )}
                          </div>
                          <div className="min-w-0 flex-1">
                            <div className="flex flex-wrap items-center gap-1.5">
                              <span className="truncate text-sm font-medium text-foreground">{record.display_name}</span>
                              <span className="rounded bg-muted px-1.5 py-0.5 text-[10px] font-medium text-muted-foreground">{authBadge}</span>
                              {record.duplicate_of && (
                                <span
                                  className="rounded-full bg-amber-500/15 px-2 py-0.5 text-[10px] font-medium text-amber-700 dark:text-amber-300"
                                  title={`Same email as ${record.duplicate_of}`}
                                >
                                  Duplicate email
                                </span>
                              )}
                            </div>
                            <div className="mt-0.5">{renderStatus(record.id, record.configured !== false, isKey)}</div>
                          </div>
                          <div className="flex flex-wrap items-center gap-1.5">
                            {!compact && !isConfirmingThis && (
                              <button
                                type="button"
                                data-testid={`machine-account-color-btn-${record.id}`}
                                onClick={() => setEditingColorAccountId(current => current === record.id ? null : record.id)}
                                className={subtleButtonClass}
                                title="Set colour for this account"
                              >
                                <span
                                  className="h-2.5 w-2.5 rounded-full border border-border"
                                  style={{ backgroundColor: record.accent_color || machineColor || 'transparent' }}
                                  aria-hidden="true"
                                />
                                Colour
                              </button>
                            )}
                            {!isConfirmingThis && record.auth_method === 'cli_login' && !isSigningThis && (
                              <button type="button" onClick={() => { setConfirming(null); setSigningIn({ provider: tool.id, accountId: record.id }) }} className={subtleButtonClass}>
                                <LogIn className="h-3 w-3" aria-hidden="true" />{record.configured === false ? 'Sign in' : 'Sign in again'}
                              </button>
                            )}
                            {!isConfirmingThis && !compact && record.auth_method === 'cli_login' && record.configured !== false && SIGN_OUT_PROVIDERS.has(tool.id) && (
                              <button
                                type="button"
                                disabled={actionBusy}
                                onClick={() => setConfirming({ kind: 'sign_out', record, label: record.display_name })}
                                className="inline-flex items-center gap-1 rounded-md px-2 py-1 text-xs text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"
                              >
                                <LogOut className="h-3 w-3" aria-hidden="true" />Sign out
                              </button>
                            )}
                            {!isConfirmingThis && !compact && (
                              <button
                                type="button"
                                data-testid={`machine-account-remove-${record.id}`}
                                disabled={actionBusy}
                                onClick={() => setConfirming({ kind: 'remove', record, label: record.display_name })}
                                className="inline-flex items-center gap-1 rounded-md px-2 py-1 text-xs text-muted-foreground hover:bg-muted hover:text-destructive disabled:opacity-50"
                              >
                                <Trash2 className="h-3 w-3" aria-hidden="true" />Remove
                              </button>
                            )}
                            {isConfirmingThis && confirming && (
                              <div className="flex items-center gap-1.5">
                                <button
                                  type="button"
                                  data-testid={`machine-account-confirm-${record.id}`}
                                  disabled={actionBusy}
                                  onClick={() => void runConfirmedAction(confirming)}
                                  className="rounded-md bg-destructive px-2 py-1 text-xs font-medium text-destructive-foreground hover:opacity-90 disabled:opacity-50"
                                >
                                  {actionBusy ? 'Working…' : confirming.kind === 'remove' ? 'Confirm remove' : 'Confirm sign out'}
                                </button>
                                <button type="button" disabled={actionBusy} onClick={() => setConfirming(null)} className={subtleButtonClass}>Cancel</button>
                              </div>
                            )}
                          </div>
                        </div>
                        {editingColorAccountId === record.id && renderAccountColorSwatches(
                          record.id,
                          record.accent_color_default ? '' : (record.accent_color || ''),
                          record.accent_color_default ? (record.accent_color || '') : '',
                        )}
                        {record.configured !== false && renderUsage(tool.id, record.id)}
                        {isSigningThis && (
                          <ServerSignIn server={server} provider={tool.id} accountId={record.id} onDone={() => finishSignIn(tool.id, record.id)} />
                        )}
                      </li>
                    )
                  })}

                  {/* Company or server-login accounts synced from the machine's linked company server (read-only). */}
                  {companyAccounts.map(record => {
                    const viaPlace = record.via_connection ? nestedServerLimitsPlace(server.id, record.via_connection) : server.id
                    const serverAccountId = record.own_on_server ? record.id : `global:${tool.id}`
                    return (
                      <li key={record.id} data-testid={`machine-company-account-${record.id}`} className="px-3 py-2.5">
                        <div className="flex flex-wrap items-center gap-2">
                          <div className="relative flex h-7 w-7 shrink-0 items-center justify-center rounded-md bg-muted text-muted-foreground">
                            {record.own_on_server
                              ? <UserRound className="h-3.5 w-3.5" aria-hidden="true" />
                              : <Users className="h-3.5 w-3.5" aria-hidden="true" />}
                            {record.accent_color && (
                              <span
                                className="absolute -right-0.5 -top-0.5 h-2.5 w-2.5 rounded-full ring-2 ring-card"
                                style={{ backgroundColor: record.accent_color }}
                                aria-hidden="true"
                              />
                            )}
                          </div>
                          <div className="min-w-0 flex-1">
                            <div className="flex flex-wrap items-center gap-1.5">
                              <span className="truncate text-sm font-medium text-foreground">{record.display_name}</span>
                              <span className="rounded bg-muted px-1.5 py-0.5 text-[10px] font-medium text-muted-foreground">
                                {record.own_on_server ? 'Server login' : 'Organization'}
                              </span>
                            </div>
                            <p className="mt-0.5 text-xs text-muted-foreground">
                              {record.own_on_server
                                ? `Your server login, used on ${server.name}. Manage it on the organization server.`
                                : `Shared from the linked organization server · organization limits apply and usage counts there.`}
                            </p>
                            {((record.allowed_models && record.allowed_models.length > 0) || record.max_effort) && (
                              <p className="mt-0.5 text-[11px] text-muted-foreground">
                                {[
                                  record.allowed_models && record.allowed_models.length > 0 ? `Models: ${allowedModelsText(record.allowed_models)}` : '',
                                  record.max_effort ? `Max effort: ${maxEffortLabel(record.max_effort)}` : '',
                                ].filter(Boolean).join(' · ')}
                              </p>
                            )}
                          </div>
                          {!compact && (
                            <button
                              type="button"
                              data-testid={`machine-account-color-btn-${record.id}`}
                              onClick={() => setEditingColorAccountId(current => current === record.id ? null : record.id)}
                              className={subtleButtonClass}
                              title="Set colour for this account"
                            >
                              <span
                                className="h-2.5 w-2.5 rounded-full border border-border"
                                style={{ backgroundColor: record.accent_color || 'transparent' }}
                                aria-hidden="true"
                              />
                              Colour
                            </button>
                          )}
                        </div>
                        {editingColorAccountId === record.id && renderAccountColorSwatches(
                          record.id,
                          record.accent_color_default ? '' : (record.accent_color || ''),
                          record.accent_color_default ? (record.accent_color || '') : '',
                        )}
                        {renderUsage(tool.id, serverAccountId, viaPlace, record.id, Boolean(record.own_on_server))}
                        {!compact && !record.own_on_server && record.via_connection && (
                          <div className="pl-9">
                            <SharedAccountUsageLine provider={tool.id} serverConnection={record.via_connection} hostConnection={server.id} />
                          </div>
                        )}
                      </li>
                    )
                  })}
                </ul>
              </section>
            )
          })}
        </div>
      )}

      {shown.length === 0 && !installing && !installError && (
        <div className="rounded-lg border border-border bg-muted/40 px-3 py-2.5">
          <div className="text-sm font-medium">{compact ? `Your AI isn’t on ${server.name} yet` : 'Install Claude Code'}</div>
          <p className="mt-0.5 text-xs text-muted-foreground">{compact ? `Installs it for your account on ${server.name} only, with no admin rights, then brings your account.` : `For your account on this machine only. No admin rights needed. Then sign in from ${machine.thisComputer}.`}</p>
          <div className="mt-2 flex flex-wrap gap-1.5">
            <button type="button" onClick={() => void install('claude-code')} className="rounded-lg bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground">{compact ? 'Use my Claude Code here' : 'Install Claude Code'}</button>
            <button type="button" onClick={() => void install('codex-cli')} className="rounded-lg border border-border px-2.5 py-1 text-xs hover:bg-muted">Codex instead</button>
            {extraInstallable.map(tool => (
              <button key={tool.id} type="button" onClick={() => void install(tool.id)} className="rounded-lg border border-border px-2.5 py-1 text-xs hover:bg-muted">{tool.label}</button>
            ))}
          </div>
        </div>
      )}

      {shown.length > 0 && installable.length > 0 && !installing && !installError && (
        <div className="flex flex-wrap items-center gap-1.5 pt-0.5">
          <span className="text-xs text-muted-foreground">Install another CLI on {server.name}:</span>
          {installable.map(tool => (
            <button key={tool.id} type="button" onClick={() => void install(tool.id)} className="rounded-lg border border-border px-2 py-0.5 text-xs hover:bg-muted">{tool.label}</button>
          ))}
        </div>
      )}

      {installing && (
        <div>
          <p className="mb-1 flex items-center gap-1.5 text-xs text-muted-foreground"><Loader2 className="h-3 w-3 animate-spin" />Installing {label(installing.provider)} on {server.name}…</p>
          <GuidedProviderTerminal session={installing.session} remote={{ streamUrl: api.signInStreamUrl, cancel: api.cancelSignIn }}
            onFinished={() => void installFinished(installing.provider)} onClose={() => void installFinished(installing.provider)} />
        </div>
      )}

      {installError && !installing && (
        <div className="flex gap-2 rounded-lg border border-destructive/30 bg-destructive/5 px-3 py-2.5" role="alert">
          <CircleAlert className="mt-0.5 h-4 w-4 shrink-0 text-destructive" />
          <div className="min-w-0 flex-1">
            <div className="text-sm font-medium">Couldn't install {label(installError.provider)}</div>
            <p className="mt-0.5 text-xs text-muted-foreground">{installError.text}</p>
            <div className="mt-2 flex flex-wrap items-center gap-1.5">
              <button type="button" onClick={() => void install(installError.provider)} className="rounded-lg border border-border px-2.5 py-1 text-xs hover:bg-muted">Try again</button>
              <button type="button" onClick={() => { setInstallError(null); void reload(false) }} className="rounded-lg border border-border px-2.5 py-1 text-xs hover:bg-muted">Check again</button>
              <button type="button" onClick={() => void install(other)} className="text-xs text-primary underline-offset-2 hover:underline">{label(other)} instead</button>
            </div>
          </div>
        </div>
      )}

      {machineReady(tools, accounts) && (
        <p className="flex items-center gap-1.5 text-xs text-muted-foreground">
          <CheckCircle2 className="h-3.5 w-3.5 text-emerald-600 dark:text-emerald-400" />
          {companyAccountsCount > 0
            ? `Chats on ${server.name} use these machine accounts and its linked organization accounts.`
            : `Chats on ${server.name} use these accounts only.`}
        </p>
      )}
    </div>
  )
}

/** Modal dialog showing ONLY the SSH machine's AI tools and accounts (never laptop accounts). */
export function MachineAIAccountsModal({
  server,
  initialAddProvider,
  onClose,
  onChanged,
}: {
  server: DesktopConnection
  initialAddProvider?: string
  onClose: () => void
  onChanged?: () => void
}) {
  const liveColor = useConnectedWorkStore(state => state.connections.find(c => c.id === server.id)?.accent_color) ?? server.accent_color
  return (
    <ModalPortal>
      <div
        className="fixed inset-0 z-[70] flex items-center justify-center bg-background/70 p-4 backdrop-blur-sm"
        onMouseDown={event => { if (event.target === event.currentTarget) onClose() }}
        onKeyDown={event => { if (event.key === 'Escape') { event.stopPropagation(); onClose() } }}
      >
        <div
          role="dialog"
          aria-modal="true"
          aria-label={`AI accounts on ${server.name}`}
          data-testid="machine-ai-accounts-modal"
          className="max-h-[85vh] w-full max-w-3xl overflow-y-auto rounded-xl border border-border bg-background p-5 shadow-xl"
        >
          <div className="flex items-start gap-2.5">
            <div className="relative mt-0.5 flex h-8 w-8 shrink-0 items-center justify-center rounded-lg border border-border bg-muted/60">
              <Terminal className="h-4 w-4 text-foreground" aria-hidden="true" />
              {liveColor && (
                <span className="absolute -right-0.5 -top-0.5 h-2.5 w-2.5 rounded-full ring-2 ring-background" style={{ backgroundColor: liveColor }} aria-hidden="true" />
              )}
            </div>
            <div className="min-w-0 flex-1">
              <h2 className="text-base font-semibold text-foreground">AI accounts on {server.name}</h2>
              <p className="text-xs text-muted-foreground">Accounts on {server.name} and its linked organization server. Projects on this SSH machine never use your laptop's accounts.</p>
            </div>
            <button type="button" aria-label="Close" onClick={onClose} className="rounded-md p-1 text-muted-foreground hover:bg-muted hover:text-foreground">
              <X className="h-4 w-4" />
            </button>
          </div>
          <MachineAITools server={server} initialAddProvider={initialAddProvider} onChanged={onChanged} />
        </div>
      </div>
    </ModalPortal>
  )
}
