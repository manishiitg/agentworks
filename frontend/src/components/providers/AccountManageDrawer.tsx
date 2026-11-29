import { lazy, Suspense, useEffect, useState } from 'react'
import { Check, Laptop, Loader2, LogIn, RefreshCw, Terminal, Trash2, X } from 'lucide-react'
import ModalPortal from '../ui/ModalPortal'
import ConfirmationDialog from '../ui/ConfirmationDialog'
import GuidedProviderTerminal from './GuidedProviderTerminal'
import AllowedModelsEditor from './AllowedModelsEditor'
import { AccountModelsLine } from './AccountModels'
import { AvailabilityFields, SharingFields } from './SharingEditor'
import { ServerSignIn } from './ServerAccounts'
import { accountHealthOf, formatResetWhen } from './AccountHealth'
import { accountRelation } from './ProviderAccounts'
import { byokServiceOf } from '../../utils/byok'
import { allowedModelsSummary, allowedModelsText } from '../../utils/allowedModels'
import { parseTokenAmount } from '../../utils/tokenLimits'
import { formatTokens } from '../../utils/formatTokens'
import { codingProviderName } from '../../utils/codingProviderName'
import { desktopRequest, type DesktopConnection } from '../../services/desktopConnections'
import {
  llmConfigService,
  providerApiErrorText,
  type AccountLimitsView,
  type MacAppLending,
  type ProviderAccountSharing,
  type ProviderAccountStatus,
  type ProviderAvailableTo,
  type ProviderConnection,
  type ProviderManifestEntry,
  type ProviderSetupSession,
  type ServerLoginState,
} from '../../services/llm-config-api'

const ByokModelBrowser = lazy(() => import('./ByokModelBrowser'))

export const ACCOUNT_ACCENT_COLORS = ['#2f5d46', '#7c5cd6', '#2563eb', '#c2410c', '#b45309', '#0f766e']
const SIGN_OUT_PROVIDERS = new Set(['claude-code', 'codex-cli', 'cursor-cli', 'muse-cli'])
const BROWSER_LOGIN_PROVIDERS = new Set(['claude-code', 'codex-cli', 'cursor-cli', 'muse-cli', 'agy-cli'])

export type DrawerTab = 'overview' | 'models' | 'people' | 'limits'

interface AccountManageDrawerProps {
  record: ProviderConnection
  provider?: ProviderManifestEntry
  limitsView?: AccountLimitsView
  initialTab?: DrawerTab
  autoStartSignIn?: boolean
  onThisMac: boolean
  isAdmin: boolean
  connectedServers: DesktopConnection[]
  onClose: () => void
  onChanged: () => void
  onStartCliUpdate?: (providerId: string) => void
}

const pct = (value: number) => Math.min(100, Math.max(0, Math.round(value)))
const usd = (value: number) => `$${value.toFixed(value < 100 ? 2 : 0)}`

export function accountDisplayName(record: ProviderConnection, provider?: ProviderManifestEntry, onThisMac = false): string {
  const rel = accountRelation(record)
  if (rel === 'server') {
    const base = provider ? codingProviderName(provider) : record.provider
    return onThisMac ? `${base} (This Mac)` : base
  }
  return record.display_name || (provider ? codingProviderName(provider) : record.provider)
}

export function accountWhoLabel(record: ProviderConnection, onThisMac = false): string {
  const rel = accountRelation(record)
  if (onThisMac && !record.via_connection) return 'Only you'
  if (rel === 'server') {
    const avail = record.availability?.available_to
    if (!avail || avail === 'all') return 'Everyone'
    if (avail === 'admins') return 'Admins only'
    const count = avail.users?.length ?? 0
    return `${count} ${count === 1 ? 'person' : 'people'}`
  }
  if (rel === 'own') {
    if (record.sharing?.mode === 'shared') {
      const n = (record.sharing.users?.length ?? 0) + (record.sharing.crews?.length ?? 0) + (record.sharing.workflows?.length ?? 0)
      return n > 0 ? `Shared (${n})` : 'Shared'
    }
    return 'Only you'
  }
  if (rel === 'shared_with_you') return record.owner_name ? `Shared by ${record.owner_name}` : 'Shared with you'
  if (rel === 'shared_with_crew') return 'Shared with project'
  if (rel === 'shared_with_workflow') return 'Shared with workflow'
  return record.owner_name ? `Owner: ${record.owner_name}` : 'Other'
}

export function accountAuthLabel(record: ProviderConnection): string {
  const keyService = byokServiceOf(record)
  if (keyService) return `${keyService.label} key`
  if (record.via_connection) return record.own_on_server ? 'Your server login' : 'Company server'
  if (record.auth_method === 'server_login') return 'Server login'
  if (record.auth_method === 'cli_login') return 'Browser login'
  if (record.auth_method === 'oauth_token') return 'Token'
  if (record.auth_method === 'api_key') return 'API key'
  if (record.source?.toLowerCase().includes('key')) return 'API key'
  return 'Subscription'
}

export default function AccountManageDrawer({
  record,
  provider,
  limitsView,
  initialTab = 'overview',
  autoStartSignIn = false,
  onThisMac,
  isAdmin,
  connectedServers,
  onClose,
  onChanged,
  onStartCliUpdate,
}: AccountManageDrawerProps) {
  const rel = accountRelation(record)
  const isServer = rel === 'server'
  const isOwn = rel === 'own'
  const canManage = record.can_manage === true || isOwn
  const isViaServer = Boolean(record.via_connection)
  const keyService = byokServiceOf(record)
  const providerLabel = provider ? codingProviderName(provider) : record.provider
  const title = accountDisplayName(record, provider, onThisMac)

  const [tab, setTab] = useState<DrawerTab>(initialTab)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [notice, setNotice] = useState<string | null>(null)

  // Overview drafts: name (user accounts), accent color, paused state
  const [nameDraft, setNameDraft] = useState(record.display_name || '')
  const [colorDraft, setColorDraft] = useState(record.accent_color || '')
  const [pausedDraft, setPausedDraft] = useState(Boolean(record.paused))
  const [credentialDraft, setCredentialDraft] = useState('')
  const [replacingKey, setReplacingKey] = useState(false)

  // People drafts
  const [availabilityDraft, setAvailabilityDraft] = useState<ProviderAvailableTo>(record.availability?.available_to ?? 'all')
  const [sharingDraft, setSharingDraft] = useState<ProviderAccountSharing>(record.sharing ?? { mode: 'private' })
  const [peopleDirty, setPeopleDirty] = useState(false)

  // Limits drafts (company server account)
  const [dailyDraft, setDailyDraft] = useState(record.token_limits?.daily ? String(record.token_limits.daily) : '')
  const [weeklyDraft, setWeeklyDraft] = useState(record.token_limits?.weekly ? String(record.token_limits.weekly) : '')
  const [limitsDirty, setLimitsDirty] = useState(false)
  const [byokPicks, setByokPicks] = useState<string[]>(record.allowed_models ?? [])

  // Login / status / terminal session
  const [status, setStatus] = useState<ProviderAccountStatus | 'loading' | null>(null)
  const [session, setSession] = useState<ProviderSetupSession | null>(null)
  const [confirmSharedLogin, setConfirmSharedLogin] = useState(false)
  const [confirmRemove, setConfirmRemove] = useState(false)
  const [serverLogin, setServerLogin] = useState<ServerLoginState | null>(null)
  const [serverSignInOpen, setServerSignInOpen] = useState(false)
  const [macApp, setMacApp] = useState<MacAppLending | null>(null)
  const [callbackUrl, setCallbackUrl] = useState('')

  useEffect(() => {
    setNameDraft(record.display_name || '')
    setColorDraft(record.accent_color || '')
    setPausedDraft(Boolean(record.paused))
    setAvailabilityDraft(record.availability?.available_to ?? 'all')
    setSharingDraft(record.sharing ?? { mode: 'private' })
    setDailyDraft(record.token_limits?.daily ? String(record.token_limits.daily) : '')
    setWeeklyDraft(record.token_limits?.weekly ? String(record.token_limits.weekly) : '')
    setByokPicks(record.allowed_models ?? [])
    setPeopleDirty(false)
    setLimitsDirty(false)
  }, [record.id, record.display_name, record.accent_color, record.paused, record.availability, record.sharing, record.token_limits, record.allowed_models])

  // Escape key closes drawer
  useEffect(() => {
    const onKey = (event: KeyboardEvent) => { if (event.key === 'Escape') onClose() }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [onClose])

  // Cheap status check on open
  useEffect(() => {
    if (isViaServer) return
    let cancelled = false
    void llmConfigService.getProviderAccountStatus(record.id, false).then(next => {
      if (!cancelled) setStatus(next)
    }).catch(() => undefined)
    return () => { cancelled = true }
  }, [record.id, isViaServer])

  // Poll server_login when waiting
  useEffect(() => {
    if (!serverLogin?.signing_in || serverLogin.signed_in_as) return
    const timer = setInterval(() => {
      void llmConfigService.getServerLogin(record.id).then(next => {
        setServerLogin(next)
        if (next.signed_in_as) { onChanged(); void runCheck(true) }
      }).catch(() => undefined)
    }, 3000)
    return () => clearInterval(timer)
  }, [record.id, serverLogin?.signing_in, serverLogin?.signed_in_as])

  // Mac app lending state for server company accounts
  useEffect(() => {
    if (onThisMac || !isServer || !canManage) return
    let cancelled = false
    let timer: ReturnType<typeof setTimeout>
    const load = () => void llmConfigService.getMacAppLending(record.provider).then(state => {
      if (cancelled) return
      setMacApp(state)
      if (state.signing_in && !state.signed_in_as) timer = setTimeout(load, 3000)
    }).catch(() => undefined)
    load()
    return () => { cancelled = true; clearTimeout(timer) }
  }, [onThisMac, isServer, canManage, record.provider, macApp?.signing_in?.url])

  // Auto-start sign-in if opened from Needs attention "Sign in" button
  useEffect(() => {
    if (!autoStartSignIn || !canManage || isViaServer) return
    if (record.auth_method === 'server_login') {
      void startServerLogin()
    } else if (isServer) {
      setConfirmSharedLogin(true)
    } else if (record.auth_method === 'cli_login') {
      void startSetup('authenticate')
    }
  }, [autoStartSignIn, record.id])

  const overviewDirty = canManage && !isViaServer && (
    (!isServer && nameDraft.trim() !== (record.display_name || '')) ||
    colorDraft !== (record.accent_color || '') ||
    pausedDraft !== Boolean(record.paused) ||
    (replacingKey && credentialDraft.trim().length > 0)
  )

  const runCheck = async (verify: boolean) => {
    setStatus('loading')
    setError(null)
    try {
      const next = await llmConfigService.getProviderAccountStatus(record.id, verify)
      setStatus(next)
      setNotice(next.state === 'signed_in' ? 'Account verified and ready.' : next.detail || 'Checked account status.')
    } catch (err) {
      setStatus(null)
      setError(providerApiErrorText(err, 'Could not check account status.'))
    }
  }

  const startSetup = async (action: 'authenticate' | 'inspect') => {
    setBusy(true); setError(null)
    try {
      let started: ProviderSetupSession
      try {
        started = await llmConfigService.startProviderSetup(record.provider, action, 100, 24, undefined, false, record.id)
      } catch (err) {
        if ((err as { response?: { status?: number } })?.response?.status !== 409 || !window.confirm(`A ${providerLabel} terminal is already open for this account. End it and start a new one?`)) throw err
        started = await llmConfigService.startProviderSetup(record.provider, action, 100, 24, undefined, true, record.id)
      }
      setSession(started)
    } catch (err) {
      setError(providerApiErrorText(err, action === 'inspect' ? 'Could not open terminal.' : 'Could not start sign-in.'))
    } finally { setBusy(false) }
  }

  const startServerLogin = async () => {
    setBusy(true); setError(null)
    try {
      setServerLogin(await llmConfigService.startServerLogin(record.id))
    } catch (err) {
      setError(providerApiErrorText(err, 'Could not start sign-in.'))
    } finally { setBusy(false) }
  }

  const signOut = async () => {
    const prompt = isServer
      ? `Sign out the company ${providerLabel} account? Chats using it will fail until an admin signs in again.`
      : `Sign out ${title}? Chats using it will stop working until you sign in again. The account stays.`
    if (!window.confirm(prompt)) return
    setBusy(true); setError(null)
    try {
      await llmConfigService.signOutProviderAccount(record.id)
      setNotice('Signed out. The account stays saved.')
      onChanged()
      await runCheck(false)
    } catch (err) {
      setError(providerApiErrorText(err, 'Could not sign out.'))
    } finally { setBusy(false) }
  }

  const saveOverview = async () => {
    setBusy(true); setError(null); setNotice(null)
    try {
      if (isServer) {
        await llmConfigService.updateServerAccount(record.provider, {
          accent_color: colorDraft,
          paused: pausedDraft,
        })
      } else {
        const trimmedName = nameDraft.trim()
        if (!trimmedName) { setError('Account name is required.'); setBusy(false); return }
        await llmConfigService.updateProviderConnection(record.id, {
          display_name: trimmedName,
          accent_color: colorDraft,
          paused: pausedDraft,
          ...(replacingKey && credentialDraft.trim() ? { credential: credentialDraft.trim() } : {}),
        })
      }
      setCredentialDraft(''); setReplacingKey(false)
      setNotice('Saved changes.')
      onChanged()
    } catch (err) {
      setError(providerApiErrorText(err, 'Could not save changes.'))
    } finally { setBusy(false) }
  }

  const saveModels = async (models: string[] | null) => {
    setBusy(true); setError(null); setNotice(null)
    try {
      await llmConfigService.setAccountAllowedModels(record.id, models ?? [])
      setNotice('Saved allowed models.')
      onChanged()
    } catch (err) {
      setError(providerApiErrorText(err, 'Could not save allowed models.'))
    } finally { setBusy(false) }
  }

  const savePeople = async () => {
    setBusy(true); setError(null); setNotice(null)
    try {
      if (isServer) {
        await llmConfigService.setServerAccountAvailability(record.provider, availabilityDraft)
      } else {
        await llmConfigService.updateProviderConnection(record.id, { sharing: sharingDraft })
      }
      setPeopleDirty(false)
      setNotice('Saved who can use this account.')
      onChanged()
    } catch (err) {
      setError(providerApiErrorText(err, 'Could not save access settings.'))
    } finally { setBusy(false) }
  }

  const saveLimits = async () => {
    const daily = parseTokenAmount(dailyDraft)
    const weekly = parseTokenAmount(weeklyDraft)
    if (daily === null || weekly === null) {
      setError('Enter token counts like 500k or 2M, or leave empty for no limit.')
      return
    }
    setBusy(true); setError(null); setNotice(null)
    try {
      await llmConfigService.setServerAccountTokenLimits(record.provider, { daily, weekly })
      setLimitsDirty(false)
      setNotice('Saved per-person token limits.')
      onChanged()
    } catch (err) {
      setError(providerApiErrorText(err, 'Could not save token limits.'))
    } finally { setBusy(false) }
  }

  const removeAccount = async () => {
    setBusy(true); setError(null)
    try {
      await llmConfigService.deleteProviderConnection(record.id)
      onChanged()
      onClose()
    } catch (err) {
      setError(providerApiErrorText(err, 'Could not remove account.'))
      setBusy(false)
    }
  }

  const moveOrCopyToServer = async (server: DesktopConnection, move: boolean) => {
    setBusy(true); setError(null); setNotice(null)
    try {
      const path = move ? `/${encodeURIComponent(server.id)}/accounts/move` : `/${encodeURIComponent(server.id)}/accounts/copy`
      const result = await desktopRequest<{ status?: string; account_id?: string }>(path, 'POST', { account_id: record.id })
      if (result.status === 'sign_in' && result.account_id) {
        setNotice(`Added on ${server.name}. Sign in once on that server to finish.`)
      } else {
        setNotice(move ? `Moved login to ${server.name}. Your Mac and online agents now share it.` : `Added account to ${server.name}.`)
      }
      onChanged()
    } catch (err) {
      setError(err instanceof Error ? err.message : `Could not update ${server.name}.`)
    } finally { setBusy(false) }
  }

  const changeMacApp = async (action: 'sign_in' | 'sign_out' | 'finish') => {
    setBusy(true); setError(null)
    try {
      setMacApp(await llmConfigService.setMacAppLending(record.provider, action, action === 'finish' ? callbackUrl.trim() : undefined))
      if (action === 'finish') setCallbackUrl('')
    } catch (err) {
      setError(providerApiErrorText(err, 'Could not update Mac app sharing.'))
    } finally { setBusy(false) }
  }

  const canSignOut = canManage && !isViaServer && (
    record.auth_method === 'server_login' ||
    ((record.auth_method === 'cli_login' || isServer) && SIGN_OUT_PROVIDERS.has(record.provider))
  )
  const canSignIn = canManage && !isViaServer && (
    record.auth_method === 'server_login' ||
    record.auth_method === 'cli_login' ||
    (isServer && BROWSER_LOGIN_PROVIDERS.has(record.provider))
  )
  const showPeopleTab = canManage && !isViaServer && !onThisMac && (
    (isServer && record.availability_editable) ||
    (!isServer && record.auth_method !== 'server_login')
  )
  const tabs: { id: DrawerTab; label: string }[] = [
    { id: 'overview', label: 'Overview' },
    { id: 'models', label: 'Models' },
    ...(showPeopleTab ? [{ id: 'people' as const, label: 'People' }] : []),
    { id: 'limits', label: 'Limits' },
  ]
  const activeHealth = limitsView ? accountHealthOf(limitsView) : null
  const cliOutdated = onThisMac && !isViaServer && provider?.update_status === 'unsupported' && provider?.install_available
  const remoteServers = connectedServers.filter(server => server.id !== 'local')
  const viaServer = isViaServer ? connectedServers.find(server => server.id === record.via_connection) : undefined

  return (
    <ModalPortal>
      <div className="fixed inset-0 z-[1000] flex justify-end">
        <div className="fixed inset-0 bg-background/70 backdrop-blur-[1px]" aria-hidden="true" onClick={onClose} />
        <aside
          role="dialog"
          aria-modal="true"
          aria-label={`Manage ${title}`}
          className="relative z-10 flex h-full w-full max-w-[490px] flex-col border-l border-border bg-card text-foreground shadow-2xl"
        >
          {/* Header */}
          <div className="border-b border-border px-5 pt-5 pb-3">
            <div className="flex items-start justify-between gap-3">
              <div className="flex min-w-0 items-center gap-2.5">
                {colorDraft && <span className="h-3 w-3 shrink-0 rounded-full" style={{ backgroundColor: colorDraft }} />}
                <h3 className="truncate text-base font-semibold">
                  {isServer ? title : (nameDraft.trim() || title)}
                  {isServer && !onThisMac && <span className="ml-1.5 text-xs font-normal text-muted-foreground">(company)</span>}
                </h3>
              </div>
              <button
                type="button"
                aria-label="Close account panel"
                onClick={onClose}
                className="rounded-md p-1 text-muted-foreground hover:bg-muted hover:text-foreground"
              >
                <X className="h-4 w-4" />
              </button>
            </div>
            <div className="mt-3 flex flex-wrap gap-1" role="tablist">
              {tabs.map(item => (
                <button
                  key={item.id}
                  type="button"
                  role="tab"
                  aria-selected={tab === item.id}
                  onClick={() => { setTab(item.id); setError(null); setNotice(null) }}
                  className={`rounded-md px-3 py-1.5 text-xs font-medium transition-colors ${tab === item.id ? 'bg-muted text-foreground' : 'text-muted-foreground hover:text-foreground'}`}
                >
                  {item.label}
                </button>
              ))}
            </div>
          </div>

          {/* Body */}
          <div className="flex-1 space-y-4 overflow-y-auto px-5 py-4 text-sm">
            {error && <div role="alert" className="rounded-lg border border-destructive/30 bg-destructive/10 px-3 py-2 text-xs text-destructive">{error}</div>}
            {notice && <div role="status" className="rounded-lg border border-emerald-500/30 bg-emerald-500/10 px-3 py-2 text-xs text-emerald-700 dark:text-emerald-300">{notice}</div>}

            {tab === 'overview' && (
              <>
                <dl className="grid grid-cols-[120px_1fr] gap-x-3 gap-y-2 text-xs">
                  <dt className="text-muted-foreground">Status</dt>
                  <dd className="font-medium">
                    {pausedDraft ? (
                      <span className="inline-flex items-center gap-1.5 rounded-full bg-muted px-2 py-0.5 text-muted-foreground">Paused</span>
                    ) : limitsView?.sign_in?.needed || status !== 'loading' && status?.state === 'signed_out' || status !== 'loading' && status?.state === 'key_rejected' ? (
                      <span className="inline-flex items-center gap-1.5 rounded-full bg-destructive/10 px-2 py-0.5 text-destructive">Sign-in needed</span>
                    ) : activeHealth?.tone === 'bad' ? (
                      <span className="inline-flex items-center gap-1.5 rounded-full bg-amber-500/15 px-2 py-0.5 text-amber-700 dark:text-amber-300">Limit reached</span>
                    ) : (
                      <span className="inline-flex items-center gap-1.5 rounded-full bg-emerald-500/15 px-2 py-0.5 text-emerald-700 dark:text-emerald-300">Ready</span>
                    )}
                  </dd>
                  <dt className="text-muted-foreground">Signed in as</dt>
                  <dd className="min-w-0 break-words">
                    {(status && status !== 'loading' && status.identity) || record.identity || accountAuthLabel(record)}
                    <span className="ml-1.5 text-muted-foreground">({accountAuthLabel(record)})</span>
                  </dd>
                  <dt className="text-muted-foreground">Who can use it</dt>
                  <dd>{accountWhoLabel(record, onThisMac)}</dd>
                  {record.base_url && <>
                    <dt className="text-muted-foreground">Endpoint</dt>
                    <dd className="break-all font-mono text-[11px]">{record.base_url}</dd>
                  </>}
                  {onThisMac && !isViaServer && provider?.installed_version && <>
                    <dt className="text-muted-foreground">Local CLI</dt>
                    <dd className="flex flex-wrap items-center gap-2">
                      <span>v{provider.installed_version}</span>
                      {cliOutdated ? (
                        <>
                          <span className="rounded-full bg-amber-500/15 px-2 py-0.5 text-[11px] font-medium text-amber-700 dark:text-amber-300">
                            Needs {provider.min_supported_version}+
                          </span>
                          {onStartCliUpdate && (
                            <button type="button" onClick={() => onStartCliUpdate(record.provider)} className="rounded-md border border-border bg-background px-2 py-0.5 text-xs font-medium hover:bg-muted">
                              Update now
                            </button>
                          )}
                        </>
                      ) : (
                        <span className="text-muted-foreground">· Up to date</span>
                      )}
                    </dd>
                  </>}
                </dl>

                {canManage && !isViaServer && (
                  <div className="space-y-3 rounded-xl border border-border bg-muted/25 p-3.5">
                    <div className="flex items-center justify-between gap-2">
                      <span className="text-xs font-semibold">{isServer ? 'Badge color & status' : 'Account label, color & status'}</span>
                      <button
                        type="button"
                        role="switch"
                        aria-checked={!pausedDraft}
                        aria-label={pausedDraft ? 'Resume account' : 'Pause account'}
                        onClick={() => setPausedDraft(value => !value)}
                        className="inline-flex items-center gap-2 text-xs text-muted-foreground"
                      >
                        <span>{pausedDraft ? 'Paused' : 'Enabled'}</span>
                        <span className={`relative inline-flex h-5 w-9 shrink-0 rounded-full transition-colors ${pausedDraft ? 'bg-muted-foreground/40' : 'bg-primary'}`}>
                          <span className={`mt-0.5 h-4 w-4 rounded-full bg-background transition-transform ${pausedDraft ? 'translate-x-0.5' : 'translate-x-4'}`} />
                        </span>
                      </button>
                    </div>
                    <p className="text-xs text-muted-foreground">
                      Give accounts distinct colors to tell them apart in the chat picker. Pausing stops new chats without signing out.
                    </p>
                    {!isServer && (
                      <input
                        type="text"
                        value={nameDraft}
                        onChange={event => setNameDraft(event.target.value)}
                        placeholder="Account name"
                        aria-label="Account name"
                        className="w-full rounded-lg border border-border bg-background px-3 py-1.5 text-xs text-foreground focus:outline-none focus:ring-1 focus:ring-primary"
                      />
                    )}
                    <div className="flex flex-wrap items-center gap-2">
                      {ACCOUNT_ACCENT_COLORS.map(hex => (
                        <button
                          key={hex}
                          type="button"
                          aria-label={`Color ${hex}`}
                          aria-pressed={colorDraft === hex}
                          onClick={() => setColorDraft(current => current === hex ? '' : hex)}
                          className={`flex h-6 w-6 items-center justify-center rounded-full border-2 transition-transform ${colorDraft === hex ? 'scale-110 border-foreground' : 'border-transparent'}`}
                          style={{ backgroundColor: hex }}
                        >
                          {colorDraft === hex && <Check className="h-3 w-3 text-primary-foreground" />}
                        </button>
                      ))}
                      {colorDraft && (
                        <button type="button" onClick={() => setColorDraft('')} className="text-xs text-muted-foreground hover:text-foreground">
                          Clear
                        </button>
                      )}
                    </div>
                    <div className="inline-flex items-center gap-2 rounded-lg border border-border bg-card px-2.5 py-1 text-xs">
                      {colorDraft && <span className="h-2 w-2 rounded-full" style={{ backgroundColor: colorDraft }} />}
                      <span className="text-muted-foreground">In chat picker:</span>
                      <span className="font-medium">{isServer ? title : (nameDraft.trim() || title)}</span>
                    </div>
                  </div>
                )}

                {canManage && !isViaServer && (
                  <div className="space-y-2.5 rounded-xl border border-border bg-muted/25 p-3.5">
                    <p className="text-xs font-semibold">Login &amp; verification</p>
                    <p className="text-xs text-muted-foreground">
                      Check it works right now, sign in with another login, or sign out (the account stays saved).
                    </p>
                    <div className="flex flex-wrap gap-2">
                      <button
                        type="button"
                        disabled={busy || status === 'loading'}
                        onClick={() => void runCheck(true)}
                        className="inline-flex items-center gap-1.5 rounded-lg border border-border bg-card px-2.5 py-1.5 text-xs font-medium hover:bg-muted disabled:opacity-50"
                      >
                        {status === 'loading' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RefreshCw className="h-3.5 w-3.5" />}
                        Check now
                      </button>
                      {canSignIn && (
                        <button
                          type="button"
                          disabled={busy}
                          onClick={() => {
                            if (record.auth_method === 'server_login') void startServerLogin()
                            else if (isServer) setConfirmSharedLogin(true)
                            else void startSetup('authenticate')
                          }}
                          className="inline-flex items-center gap-1.5 rounded-lg border border-border bg-card px-2.5 py-1.5 text-xs font-medium hover:bg-muted disabled:opacity-50"
                        >
                          <LogIn className="h-3.5 w-3.5" />
                          {limitsView?.sign_in?.needed ? 'Sign in' : 'Sign in again'}
                        </button>
                      )}
                      {canSignOut && (
                        <button
                          type="button"
                          disabled={busy}
                          onClick={() => void signOut()}
                          className="rounded-lg border border-border bg-card px-2.5 py-1.5 text-xs font-medium hover:bg-muted disabled:opacity-50"
                        >
                          Sign out
                        </button>
                      )}
                      {record.auth_method !== 'server_login' && !keyService && (
                        <button
                          type="button"
                          disabled={busy}
                          onClick={() => void startSetup('inspect')}
                          className="inline-flex items-center gap-1.5 rounded-lg border border-border bg-card px-2.5 py-1.5 text-xs font-medium hover:bg-muted disabled:opacity-50"
                        >
                          <Terminal className="h-3.5 w-3.5" />
                          Terminal
                        </button>
                      )}
                      {isOwn && record.auth_method !== 'server_login' && record.auth_method !== 'cli_login' && (
                        <button
                          type="button"
                          disabled={busy}
                          onClick={() => setReplacingKey(value => !value)}
                          className="rounded-lg border border-border bg-card px-2.5 py-1.5 text-xs font-medium hover:bg-muted disabled:opacity-50"
                        >
                          {replacingKey ? 'Cancel key change' : 'Replace key'}
                        </button>
                      )}
                    </div>

                    {replacingKey && (
                      <div className="pt-1">
                        <input
                          type="password"
                          value={credentialDraft}
                          onChange={event => setCredentialDraft(event.target.value)}
                          placeholder="Paste new API key or token"
                          aria-label="New API key or token"
                          className="w-full rounded-lg border border-border bg-background px-3 py-1.5 text-xs"
                        />
                      </div>
                    )}

                    {serverLogin?.signing_in && !serverLogin.signed_in_as && (
                      <div className="rounded-lg border border-primary/30 bg-primary/5 p-3 text-xs">
                        Open <a className="font-medium underline" href={serverLogin.signing_in.url} target="_blank" rel="noreferrer">{serverLogin.signing_in.url}</a>
                        {serverLogin.signing_in.code && <> and enter <strong className="font-mono">{serverLogin.signing_in.code}</strong></>}, then approve with your {providerLabel} account. This updates automatically.
                      </div>
                    )}

                    {session && (
                      <div className="pt-1">
                        <GuidedProviderTerminal
                          session={session}
                          onFinished={value => { setSession(value); onChanged() }}
                          onClose={() => setSession(null)}
                        />
                      </div>
                    )}
                  </div>
                )}

                {isViaServer && viaServer && (
                  <div className="space-y-2 rounded-xl border border-border bg-muted/25 p-3.5 text-xs">
                    <p className="font-semibold">Connected from {viaServer.name}</p>
                    <p className="text-muted-foreground">
                      {record.own_on_server
                        ? 'Your own login kept on that server. Both this Mac and your online agents use it.'
                        : 'A company account lent to this Mac from that server.'}
                    </p>
                    {record.own_on_server && (
                      <button type="button" onClick={() => setServerSignInOpen(true)} className="rounded-lg border border-border bg-card px-2.5 py-1.5 font-medium hover:bg-muted">
                        Sign in on {viaServer.name}
                      </button>
                    )}
                    {serverSignInOpen && (
                      <ServerSignIn server={viaServer} provider={record.provider} accountId={record.id} onDone={() => { setServerSignInOpen(false); onChanged() }} />
                    )}
                  </div>
                )}

                {onThisMac && !isViaServer && canManage && remoteServers.length > 0 && (
                  <div className="space-y-2 rounded-xl border border-border bg-muted/25 p-3.5 text-xs">
                    <p className="flex items-center gap-1.5 font-semibold"><Laptop className="h-3.5 w-3.5" />Use it online too</p>
                    <p className="text-muted-foreground">
                      {record.provider === 'codex-cli' && (record.auth_method === 'cli_login' || isServer)
                        ? 'Move this login to a connected server so your Mac and online agents share one login.'
                        : 'Add this account to one of your connected servers so online agents can use it too.'}
                    </p>
                    <div className="flex flex-wrap gap-2">
                      {remoteServers.map(server => {
                        const canMove = record.provider === 'codex-cli' && (record.auth_method === 'cli_login' || isServer)
                        return (
                          <button
                            key={server.id}
                            type="button"
                            disabled={busy}
                            onClick={() => void moveOrCopyToServer(server, canMove)}
                            className="rounded-lg border border-border bg-card px-2.5 py-1.5 font-medium hover:bg-muted disabled:opacity-50"
                          >
                            {canMove ? `Move to ${server.name}` : `Add on ${server.name}`}
                          </button>
                        )
                      })}
                    </div>
                  </div>
                )}

                {!onThisMac && isServer && canManage && macApp?.available && (
                  <div className="space-y-2 rounded-xl border border-border bg-muted/25 p-3.5 text-xs">
                    <p className="font-semibold">Mac app sharing</p>
                    <p className="text-muted-foreground">
                      {macApp.signed_in_as
                        ? `People on the Mac app can use this company account (signed in as ${macApp.signed_in_as}).`
                        : 'Let people use this company account from the AgentWorks Mac app.'}
                    </p>
                    <div className="flex flex-wrap gap-2">
                      {!macApp.signed_in_as && (
                        <button type="button" disabled={busy} onClick={() => void changeMacApp('sign_in')} className="rounded-lg border border-border bg-card px-2.5 py-1.5 font-medium hover:bg-muted">
                          Enable for Mac app
                        </button>
                      )}
                      {macApp.signed_in_as && (
                        <button type="button" disabled={busy} onClick={() => void changeMacApp('sign_out')} className="rounded-lg border border-border bg-card px-2.5 py-1.5 font-medium hover:bg-muted">
                          Turn off Mac app sharing
                        </button>
                      )}
                    </div>
                    {macApp.signing_in && !macApp.signed_in_as && (
                      <div className="space-y-2 rounded-lg border border-primary/30 bg-primary/5 p-2.5">
                        <p>Open <a className="font-medium underline" href={macApp.signing_in.url} target="_blank" rel="noreferrer">{macApp.signing_in.url}</a>{macApp.signing_in.code ? <> and enter <strong className="font-mono">{macApp.signing_in.code}</strong></> : null}.</p>
                        {macApp.signing_in.needs_callback && (
                          <div className="flex gap-2">
                            <input type="text" value={callbackUrl} onChange={event => setCallbackUrl(event.target.value)} placeholder="Paste callback URL" className="min-w-0 flex-1 rounded border border-border bg-background px-2 py-1 text-xs" />
                            <button type="button" disabled={busy || !callbackUrl.trim()} onClick={() => void changeMacApp('finish')} className="rounded bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground disabled:opacity-50">Finish</button>
                          </div>
                        )}
                      </div>
                    )}
                  </div>
                )}

                {!canManage && isServer && (
                  <div className="rounded-xl border border-border bg-muted/25 p-3.5 text-xs">
                    <p className="font-semibold">Managed by your company</p>
                    <p className="mt-1 text-muted-foreground">
                      Only an admin can change company accounts. To use your own login or models, click <strong>Add account</strong> on the AI accounts page to connect a personal account.
                    </p>
                  </div>
                )}

                {canManage && !isServer && !isViaServer && (
                  <div className="space-y-2 rounded-xl border border-destructive/25 bg-destructive/5 p-3.5 text-xs">
                    <p className="font-semibold text-destructive">Remove account</p>
                    <p className="text-muted-foreground">Removes this account and its saved login from AgentWorks. Chats using it fall back to the project default.</p>
                    {!confirmRemove ? (
                      <button type="button" disabled={busy} onClick={() => setConfirmRemove(true)} className="inline-flex items-center gap-1.5 rounded-lg border border-destructive/40 px-2.5 py-1.5 font-medium text-destructive hover:bg-destructive/10">
                        <Trash2 className="h-3.5 w-3.5" /> Remove account
                      </button>
                    ) : (
                      <div className="flex items-center gap-2">
                        <button type="button" disabled={busy} onClick={() => void removeAccount()} className="rounded-lg bg-destructive px-3 py-1.5 font-medium text-destructive-foreground">Confirm remove</button>
                        <button type="button" disabled={busy} onClick={() => setConfirmRemove(false)} className="rounded-lg border border-border bg-card px-3 py-1.5">Cancel</button>
                      </div>
                    )}
                  </div>
                )}
              </>
            )}

            {tab === 'models' && (
              <div className="space-y-4">
                {keyService ? (
                  <>
                    <p className="text-xs text-muted-foreground">
                      Allowed models: {record.allowed_models?.length ? allowedModelsText(record.allowed_models.map(id => id.slice(id.indexOf('/') + 1))) : allowedModelsSummary(record.allowed_models)}
                    </p>
                    {canManage && (
                      <div className="space-y-3">
                        <Suspense fallback={<p className="text-xs text-muted-foreground">Loading model catalog…</p>}>
                          <ByokModelBrowser
                            request={{ connection_id: record.id }}
                            service={record.underlying_provider}
                            value={byokPicks}
                            onChange={setByokPicks}
                            manualIds={record.underlying_provider === 'openai-compatible'}
                          />
                        </Suspense>
                        <div className="flex gap-2">
                          <button
                            type="button"
                            disabled={busy || byokPicks.length === 0}
                            onClick={() => void saveModels(byokPicks)}
                            className="rounded-lg bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
                          >
                            {busy ? 'Saving…' : 'Save models'}
                          </button>
                          <button
                            type="button"
                            disabled={busy}
                            onClick={() => { setByokPicks(record.allowed_models ?? []); setTab('overview') }}
                            className="rounded-lg border border-border bg-card px-3 py-1.5 text-xs font-medium hover:bg-muted"
                          >
                            Cancel
                          </button>
                        </div>
                      </div>
                    )}
                  </>
                ) : canManage && !isViaServer ? (
                  <>
                    <p className="text-xs text-muted-foreground">
                      Choose which models people may run on this account. You can also add a custom model ID below without waiting for an app update.
                    </p>
                    <AllowedModelsEditor
                      provider={record.provider}
                      value={isServer ? (record.default_allowed_models ?? undefined) : record.allowed_models}
                      disabled={busy}
                      onSave={models => void saveModels(models)}
                      onCancel={() => setTab('overview')}
                    />
                    {isServer && (
                      <p className="text-xs text-muted-foreground">Need a different list for one person? Set their override in Users &amp; access.</p>
                    )}
                  </>
                ) : (
                  <div className="space-y-2 rounded-xl border border-border bg-muted/25 p-3.5">
                    <p className="text-xs font-semibold">Available models</p>
                    <AccountModelsLine provider={record.provider} accountId={record.id} allowed={record.allowed_models} />
                  </div>
                )}
              </div>
            )}

            {tab === 'people' && showPeopleTab && (
              <div className="space-y-4">
                {isServer ? (
                  <AvailabilityFields
                    value={availabilityDraft}
                    onChange={next => { setAvailabilityDraft(next); setPeopleDirty(true) }}
                    disabled={busy}
                  />
                ) : (
                  <SharingFields
                    value={sharingDraft}
                    onChange={next => { setSharingDraft(next); setPeopleDirty(true) }}
                    disabled={busy}
                    peopleOnly={!isAdmin}
                  />
                )}
              </div>
            )}

            {tab === 'limits' && (
              <div className="space-y-4">
                <div className="space-y-2.5 rounded-xl border border-border bg-muted/25 p-3.5 text-xs">
                  <div className="flex items-center justify-between gap-2">
                    <span className="font-semibold">Plan quota &amp; spend</span>
                    {limitsView?.billing && (
                      <span className="rounded-full border border-border bg-card px-2 py-0.5 text-[11px] text-muted-foreground">
                        {limitsView.billing === 'api_key' ? 'API key · billed per use' : 'Subscription'}
                      </span>
                    )}
                  </div>
                  {limitsView?.billing === 'api_key' && limitsView.spend ? (
                    <p className="text-muted-foreground">
                      {limitsView.spend.own_share ? 'You spent' : 'Spent'}:{' '}
                      <span className="font-medium text-foreground">{usd(limitsView.spend.today_usd)} today · {usd(limitsView.spend.week_usd)} this week</span>
                    </p>
                  ) : (limitsView?.snapshot?.windows?.length ?? 0) > 0 ? (
                    <div className="space-y-2.5">
                      {limitsView!.snapshot!.windows.map((win, index) => (
                        <div key={`${win.label}:${index}`}>
                          <div className="mb-1 flex justify-between text-xs">
                            <span className="font-medium">{win.label}</span>
                            <span className="text-muted-foreground">{pct(win.used_percent)}% used{win.resets_at ? ` · resets ${formatResetWhen(win.resets_at)}` : ''}</span>
                          </div>
                          <div className="h-2 overflow-hidden rounded-full bg-muted">
                            <div
                              className={`h-full rounded-full ${win.used_percent >= 100 ? 'bg-destructive' : win.used_percent >= 80 ? 'bg-warning' : 'bg-primary'}`}
                              style={{ width: `${pct(win.used_percent)}%` }}
                            />
                          </div>
                        </div>
                      ))}
                    </div>
                  ) : (
                    <p className="text-muted-foreground">No live plan quota reported by this program. Token totals are still tracked on the Costs page.</p>
                  )}
                </div>

                {canManage && isServer && !onThisMac && (
                  <div className="space-y-3 rounded-xl border border-border bg-muted/25 p-3.5 text-xs">
                    <div>
                      <p className="font-semibold">Per-person token limits</p>
                      <p className="mt-0.5 text-muted-foreground">
                        Input + output tokens each person may use on this company account (UTC day / Monday-start week). Empty means no limit.
                      </p>
                    </div>
                    <div className="grid grid-cols-2 gap-3">
                      <label className="space-y-1">
                        <span className="block text-muted-foreground">Per day</span>
                        <input
                          type="text"
                          value={dailyDraft}
                          onChange={event => { setDailyDraft(event.target.value); setLimitsDirty(true) }}
                          placeholder="No limit (e.g. 2M)"
                          className="w-full rounded-lg border border-border bg-background px-2.5 py-1.5 text-xs"
                        />
                      </label>
                      <label className="space-y-1">
                        <span className="block text-muted-foreground">Per week</span>
                        <input
                          type="text"
                          value={weeklyDraft}
                          onChange={event => { setWeeklyDraft(event.target.value); setLimitsDirty(true) }}
                          placeholder="No limit (e.g. 10M)"
                          className="w-full rounded-lg border border-border bg-background px-2.5 py-1.5 text-xs"
                        />
                      </label>
                    </div>
                    {record.token_limits && (record.token_limits.daily || record.token_limits.weekly) && (
                      <p className="text-muted-foreground">
                        Current: {[record.token_limits.daily ? `${formatTokens(record.token_limits.daily)}/day` : '', record.token_limits.weekly ? `${formatTokens(record.token_limits.weekly)}/week` : ''].filter(Boolean).join(' · ')}
                      </p>
                    )}
                    <p className="text-muted-foreground">Per-person overrides live in Users &amp; access → their name.</p>
                  </div>
                )}
              </div>
            )}
          </div>

          {/* Sticky save footer when dirty */}
          {((tab === 'overview' && overviewDirty) || (tab === 'people' && peopleDirty) || (tab === 'limits' && limitsDirty)) && (
            <div className="flex items-center justify-between gap-2 border-t border-border bg-muted/30 px-5 py-3">
              <span className="text-xs text-muted-foreground">Unsaved changes</span>
              <div className="flex gap-2">
                <button
                  type="button"
                  disabled={busy}
                  onClick={() => {
                    if (tab === 'overview') {
                      setNameDraft(record.display_name || '')
                      setColorDraft(record.accent_color || '')
                      setPausedDraft(Boolean(record.paused))
                      setCredentialDraft(''); setReplacingKey(false)
                    } else if (tab === 'people') {
                      setAvailabilityDraft(record.availability?.available_to ?? 'all')
                      setSharingDraft(record.sharing ?? { mode: 'private' })
                      setPeopleDirty(false)
                    } else if (tab === 'limits') {
                      setDailyDraft(record.token_limits?.daily ? String(record.token_limits.daily) : '')
                      setWeeklyDraft(record.token_limits?.weekly ? String(record.token_limits.weekly) : '')
                      setLimitsDirty(false)
                    }
                  }}
                  className="rounded-lg border border-border bg-card px-3 py-1.5 text-xs font-medium hover:bg-muted"
                >
                  Cancel
                </button>
                <button
                  type="button"
                  disabled={busy}
                  onClick={() => {
                    if (tab === 'overview') void saveOverview()
                    else if (tab === 'people') void savePeople()
                    else if (tab === 'limits') void saveLimits()
                  }}
                  className="rounded-lg bg-primary px-3.5 py-1.5 text-xs font-semibold text-primary-foreground hover:opacity-90 disabled:opacity-50"
                >
                  {busy ? 'Saving…' : 'Save'}
                </button>
              </div>
            </div>
          )}
        </aside>
      </div>

      {confirmSharedLogin && (
        <ConfirmationDialog
          isOpen
          onClose={() => setConfirmSharedLogin(false)}
          onConfirm={() => { setConfirmSharedLogin(false); void startSetup('authenticate') }}
          title={`Sign in the company ${providerLabel} account?`}
          message={`This replaces the shared ${providerLabel} login on this server. Everyone allowed to use the company account will run on the login you sign in with.`}
          confirmText="Sign in"
        />
      )}
    </ModalPortal>
  )
}
