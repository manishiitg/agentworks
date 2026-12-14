import { lazy, Suspense, useCallback, useEffect, useMemo, useState } from 'react'
import { AlertTriangle, Check, Laptop, Loader2, LogIn, RefreshCw, Terminal, Trash2, X } from 'lucide-react'
import ModalPortal from '../ui/ModalPortal'
import ConfirmationDialog from '../ui/ConfirmationDialog'
import GuidedProviderTerminal from './GuidedProviderTerminal'
import AllowedModelsEditor from './AllowedModelsEditor'
import { AccountModelsLine } from './AccountModels'
import { AvailabilityFields, SharingFields } from './SharingEditor'
import { accountHealthOf, formatResetWhen } from './AccountHealth'
import { accountRelation } from './ProviderAccounts'
import { byokServiceOf } from '../../utils/byok'
import { allowedModelsSummary, allowedModelsText } from '../../utils/allowedModels'
import { parseTokenAmount } from '../../utils/tokenLimits'
import { formatTokens } from '../../utils/formatTokens'
import { codingProviderName } from '../../utils/codingProviderName'
import { ADMIN_MANAGED_ACCOUNT_LABEL } from '../../utils/providerAccountLabels'
import { desktopLabels, desktopPlatform } from '../../utils/desktopPlatform'
import { desktopRequest, type DesktopConnection } from '../../services/desktopConnections'
import { serverAccounts } from '../../services/serverAccounts'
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
export const MAX_EFFORT_OPTIONS: { value: string; label: string }[] = [
  { value: '', label: 'Uncapped' },
  { value: 'low', label: 'Low' },
  { value: 'medium', label: 'Medium' },
  { value: 'high', label: 'High' },
  { value: 'xhigh', label: 'Max' },
]

export function maxEffortLabel(value?: string): string {
  const norm = (value || '').trim().toLowerCase()
  if (!norm) return ''
  if (norm === 'minimal') return 'Minimal'
  if (norm === 'max') return 'Max'
  return MAX_EFFORT_OPTIONS.find(option => option.value === norm)?.label ?? norm
}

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
  onChanged: (opts?: { refreshRemote?: boolean }) => void
  onStartCliUpdate?: (providerId: string) => void
}

const pct = (value: number) => Math.min(100, Math.max(0, Math.round(value)))
const usd = (value: number) => `$${value.toFixed(value < 100 ? 2 : 0)}`

export function accountDisplayName(record: ProviderConnection, provider?: ProviderManifestEntry, onThisMac = false): string {
  const rel = accountRelation(record)
  if (rel === 'server' && !record.via_connection) {
    const custom = (record.display_name || '').trim()
    if (!onThisMac && custom && custom !== ADMIN_MANAGED_ACCOUNT_LABEL) return custom
    const base = provider ? codingProviderName(provider) : record.provider
    return onThisMac ? `${base} (${desktopLabels().ThisComputer})` : base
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
  if (record.via_connection) return record.own_on_server ? 'Your server login' : 'Organization server'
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
  const machine = desktopLabels()
  const platform = desktopPlatform()
  const rel = accountRelation(record)
  const isServer = rel === 'server'
  const isOwn = rel === 'own'
  const isViaServer = Boolean(record.via_connection)
  const viaServer = isViaServer ? connectedServers.find(server => server.id === record.via_connection) : undefined
  const remoteApi = useMemo(() => (viaServer ? serverAccounts(viaServer.id) : null), [viaServer?.id])
  const loadRemoteTargets = useCallback(() => (remoteApi ? remoteApi.shareTargets() : Promise.resolve({ workflows: [], crews: [], users: [] })), [remoteApi])

  const [remoteRecord, setRemoteRecord] = useState<ProviderConnection | null>(null)
  const [remoteIsAdmin, setRemoteIsAdmin] = useState(false)
  const [remoteState, setRemoteState] = useState<'idle' | 'loading' | 'loaded' | 'error'>(isViaServer ? 'loading' : 'idle')
  const [remoteReloadKey, setRemoteReloadKey] = useState(0)
  const [serverToken, setServerToken] = useState('')
  const [copiedTokenCmd, setCopiedTokenCmd] = useState(false)

  useEffect(() => {
    if (!isViaServer || !remoteApi) {
      setRemoteRecord(null)
      setRemoteIsAdmin(false)
      setRemoteState('idle')
      return
    }
    let cancelled = false
    setRemoteState('loading')
    void remoteApi.list(record.provider).then(records => {
      if (cancelled) return
      const companyRecord = records.find(item => item.relation === 'server' || item.scope === 'global')
      setRemoteIsAdmin(companyRecord?.can_manage === true)
      const match = record.own_on_server
        ? records.find(item => item.relation === 'own' && item.auth_method === 'server_login')
        : companyRecord
      setRemoteRecord(match ?? null)
      setRemoteState('loaded')
    }).catch(() => {
      if (!cancelled) {
        setRemoteRecord(null)
        setRemoteIsAdmin(false)
        setRemoteState('error')
      }
    })
    return () => { cancelled = true }
  }, [isViaServer, remoteApi, record.provider, record.own_on_server, remoteReloadKey])

  const effectiveRecord = isViaServer && remoteRecord ? remoteRecord : record
  const effectiveIsServer = isViaServer ? !record.own_on_server : isServer
  const effectiveIsOwn = isViaServer ? Boolean(record.own_on_server) : isOwn
  const effectiveOnThisMac = isViaServer ? false : onThisMac
  const canManage = isViaServer
    ? remoteRecord?.can_manage === true
    : (record.can_manage === true || isOwn)
  const effectiveAccountId = isViaServer
    ? (remoteRecord?.id || (record.own_on_server ? '' : `global:${record.provider}`))
    : record.id
  const keyService = byokServiceOf(effectiveRecord)
  const providerLabel = provider ? codingProviderName(provider) : record.provider
  const title = accountDisplayName(record, provider, onThisMac)

  const [tab, setTab] = useState<DrawerTab>(initialTab)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [notice, setNotice] = useState<string | null>(null)

  // Overview drafts: name (personal & company server accounts), picked accent color (auto-assigned defaults stay
  // blank so editing another field never freezes a default as picked), paused state.
  const savedPickedColor = effectiveRecord.accent_color_default ? '' : (effectiveRecord.accent_color || '')
  const autoAccentColor = effectiveRecord.accent_color_default ? (effectiveRecord.accent_color || '') : ''
  const savedName = effectiveIsServer && (effectiveRecord.display_name || '').trim() === ADMIN_MANAGED_ACCOUNT_LABEL
    ? ''
    : (effectiveRecord.display_name || '')
  const [nameDraft, setNameDraft] = useState(savedName)
  const [colorDraft, setColorDraft] = useState(savedPickedColor)
  const [pausedDraft, setPausedDraft] = useState(Boolean(effectiveRecord.paused))
  const [credentialDraft, setCredentialDraft] = useState('')
  const [replacingKey, setReplacingKey] = useState(false)

  // Models: per-account max reasoning / thinking effort cap (company server accounts)
  const savedMaxEffort = (effectiveRecord.max_effort || '').trim().toLowerCase()
  const [maxEffortDraft, setMaxEffortDraft] = useState(savedMaxEffort)

  // People drafts
  const [availabilityDraft, setAvailabilityDraft] = useState<ProviderAvailableTo>(effectiveRecord.availability?.available_to ?? 'all')
  const [sharingDraft, setSharingDraft] = useState<ProviderAccountSharing>(effectiveRecord.sharing ?? { mode: 'private' })
  const [peopleDirty, setPeopleDirty] = useState(false)

  // Limits drafts (company server account)
  const [dailyDraft, setDailyDraft] = useState(effectiveRecord.token_limits?.daily ? String(effectiveRecord.token_limits.daily) : '')
  const [weeklyDraft, setWeeklyDraft] = useState(effectiveRecord.token_limits?.weekly ? String(effectiveRecord.token_limits.weekly) : '')
  const [limitsDirty, setLimitsDirty] = useState(false)
  const [byokPicks, setByokPicks] = useState<string[]>(effectiveRecord.allowed_models ?? [])

  // Login / status / terminal session
  const [status, setStatus] = useState<ProviderAccountStatus | 'loading' | null>(null)
  const [session, setSession] = useState<ProviderSetupSession | null>(null)
  const [confirmSharedLogin, setConfirmSharedLogin] = useState(false)
  const [confirmRemove, setConfirmRemove] = useState(false)
  const [confirmDisconnect, setConfirmDisconnect] = useState(false)
  const [confirmPromote, setConfirmPromote] = useState(false)
  const [serverLogin, setServerLogin] = useState<ServerLoginState | null>(null)
  const [macApp, setMacApp] = useState<MacAppLending | null>(null)
  const [callbackUrl, setCallbackUrl] = useState('')

  useEffect(() => {
    setNameDraft(savedName)
    setColorDraft(savedPickedColor)
    setPausedDraft(Boolean(effectiveRecord.paused))
    setMaxEffortDraft(savedMaxEffort)
    setAvailabilityDraft(effectiveRecord.availability?.available_to ?? 'all')
    setSharingDraft(effectiveRecord.sharing ?? { mode: 'private' })
    setDailyDraft(effectiveRecord.token_limits?.daily ? String(effectiveRecord.token_limits.daily) : '')
    setWeeklyDraft(effectiveRecord.token_limits?.weekly ? String(effectiveRecord.token_limits.weekly) : '')
    setByokPicks(effectiveRecord.allowed_models ?? [])
    setPeopleDirty(false)
    setLimitsDirty(false)
  }, [effectiveRecord.id, savedName, savedPickedColor, effectiveRecord.paused, savedMaxEffort, effectiveRecord.availability, effectiveRecord.sharing, effectiveRecord.token_limits, effectiveRecord.allowed_models])

  // Escape key closes drawer
  useEffect(() => {
    const onKey = (event: KeyboardEvent) => { if (event.key === 'Escape') onClose() }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [onClose])

  // Cheap status check on open
  useEffect(() => {
    if (isViaServer && (!remoteApi || !remoteRecord)) return
    let cancelled = false
    const targetId = isViaServer ? remoteRecord!.id : record.id
    const req = isViaServer && remoteApi
      ? remoteApi.getStatus(targetId, false)
      : llmConfigService.getProviderAccountStatus(targetId, false)
    void req.then(next => {
      if (!cancelled) setStatus(next)
    }).catch(() => undefined)
    return () => { cancelled = true }
  }, [record.id, isViaServer, remoteApi, remoteRecord?.id])

  // Poll server_login when waiting
  useEffect(() => {
    if (!serverLogin?.signing_in || serverLogin.signed_in_as || !effectiveAccountId) return
    let cancelled = false
    let inFlight = false
    const timer = setInterval(() => {
      if (document.hidden || inFlight) return
      inFlight = true
      const req = isViaServer && remoteApi
        ? remoteApi.getServerLogin(effectiveAccountId)
        : llmConfigService.getServerLogin(effectiveAccountId)
      void req.then(next => {
        if (cancelled) return
        setServerLogin(next)
        if (next.signed_in_as) {
          onChanged({ refreshRemote: isViaServer })
          if (isViaServer) setRemoteReloadKey(v => v + 1)
          void runCheck(true)
        }
      }).catch(() => undefined)
        .finally(() => { inFlight = false })
    }, 3000)
    return () => { cancelled = true; clearInterval(timer) }
  }, [effectiveAccountId, isViaServer, remoteApi, serverLogin?.signing_in, serverLogin?.signed_in_as])

  // Mac app lending state for server company accounts
  useEffect(() => {
    if (effectiveOnThisMac || !effectiveIsServer || !canManage) return
    if (isViaServer && !remoteApi) return
    let cancelled = false
    let timer: ReturnType<typeof setTimeout>
    const load = () => {
      if (document.hidden) {
        timer = setTimeout(load, 3000)
        return
      }
      const req = isViaServer && remoteApi
        ? remoteApi.getMacAppLending(record.provider)
        : llmConfigService.getMacAppLending(record.provider)
      void req.then(state => {
        if (cancelled) return
        setMacApp(state)
        if (state.signing_in && !state.signed_in_as) timer = setTimeout(load, 3000)
      }).catch(() => undefined)
    }
    load()
    return () => { cancelled = true; clearTimeout(timer) }
  }, [effectiveOnThisMac, effectiveIsServer, canManage, isViaServer, remoteApi, record.provider, macApp?.signing_in?.url])

  // Auto-start sign-in if opened from Needs attention "Sign in" button
  useEffect(() => {
    if (!autoStartSignIn || !canManage) return
    if (isViaServer && !remoteRecord) return
    if (effectiveRecord.auth_method === 'server_login') {
      void startServerLogin()
    } else if (effectiveIsServer) {
      setConfirmSharedLogin(true)
    } else if (effectiveRecord.auth_method === 'cli_login') {
      void startSetup('authenticate')
    }
  }, [autoStartSignIn, record.id, remoteRecord?.id])

  const overviewDirty = canManage && (
    ((!effectiveIsServer || !effectiveOnThisMac) && nameDraft.trim() !== savedName.trim()) ||
    colorDraft !== savedPickedColor ||
    pausedDraft !== Boolean(effectiveRecord.paused) ||
    (replacingKey && credentialDraft.trim().length > 0)
  )

  const runCheck = async (verify: boolean) => {
    if (!effectiveAccountId) return
    setStatus('loading')
    setError(null)
    try {
      const next = isViaServer && remoteApi
        ? await remoteApi.getStatus(effectiveAccountId, verify)
        : await llmConfigService.getProviderAccountStatus(effectiveAccountId, verify)
      setStatus(next)
      setNotice(next.state === 'signed_in' ? 'Account verified and ready.' : next.detail || 'Checked account status.')
      if (verify) {
        if (isViaServer) setRemoteReloadKey(v => v + 1)
        onChanged({ refreshRemote: isViaServer })
      }
    } catch (err) {
      setStatus(null)
      setError(providerApiErrorText(err, 'Could not check account status.'))
    }
  }

  const startSetup = async (action: 'authenticate' | 'inspect') => {
    if (!effectiveAccountId) return
    setBusy(true); setError(null)
    try {
      let started: ProviderSetupSession
      try {
        started = isViaServer && remoteApi
          ? await remoteApi.startSetup(record.provider, action, effectiveAccountId, false)
          : await llmConfigService.startProviderSetup(record.provider, action, 100, 24, undefined, false, effectiveAccountId)
      } catch (err) {
        if ((err as { response?: { status?: number } })?.response?.status !== 409 || !window.confirm(`A ${providerLabel} terminal is already open for this account. End it and start a new one?`)) throw err
        started = isViaServer && remoteApi
          ? await remoteApi.startSetup(record.provider, action, effectiveAccountId, true)
          : await llmConfigService.startProviderSetup(record.provider, action, 100, 24, undefined, true, effectiveAccountId)
      }
      setSession(started)
    } catch (err) {
      setError(providerApiErrorText(err, action === 'inspect' ? 'Could not open terminal.' : 'Could not start sign-in.'))
    } finally { setBusy(false) }
  }

  const startServerLogin = async () => {
    if (!effectiveAccountId) return
    setBusy(true); setError(null)
    try {
      setServerLogin(isViaServer && remoteApi
        ? await remoteApi.startServerLogin(effectiveAccountId)
        : await llmConfigService.startServerLogin(effectiveAccountId))
    } catch (err) {
      setError(providerApiErrorText(err, 'Could not start sign-in.'))
    } finally { setBusy(false) }
  }

  const signOut = async () => {
    if (!effectiveAccountId) return
    const prompt = effectiveIsServer
      ? `Sign out the organization ${providerLabel} account${viaServer ? ` on ${viaServer.name}` : ''}? Chats using it will fail until an admin signs in again.`
      : `Sign out ${title}? Chats using it will stop working until you sign in again. The account stays.`
    if (!window.confirm(prompt)) return
    setBusy(true); setError(null)
    try {
      if (isViaServer && remoteApi) {
        await remoteApi.signOut(effectiveAccountId)
      } else {
        await llmConfigService.signOutProviderAccount(effectiveAccountId)
      }
      setNotice('Signed out. The account stays saved.')
      onChanged({ refreshRemote: isViaServer })
      if (isViaServer) setRemoteReloadKey(v => v + 1)
      await runCheck(false)
    } catch (err) {
      setError(providerApiErrorText(err, 'Could not sign out.'))
    } finally { setBusy(false) }
  }

  const disconnectCompanyAccount = async () => {
    if (!effectiveAccountId) return
    setBusy(true); setError(null); setNotice(null)
    try {
      const opts = { include_mac_app: true, clear_saved_key: true }
      const result = isViaServer && remoteApi
        ? await remoteApi.signOut(effectiveAccountId, opts)
        : await llmConfigService.signOutProviderAccount(effectiveAccountId, opts)
      onChanged({ refreshRemote: isViaServer })
      if (result.env_managed) {
        setConfirmDisconnect(false)
        setNotice(`Signed out and turned off desktop app sharing${viaServer ? ` on ${viaServer.name}` : ''}. Note: a key is still set in the server's .env file.`)
        if (isViaServer) setRemoteReloadKey(v => v + 1)
        await runCheck(false)
        setBusy(false)
        return
      }
      onClose()
    } catch (err) {
      setError(providerApiErrorText(err, 'Could not disconnect organization account.'))
      setBusy(false)
    }
  }

  const saveOverview = async () => {
    if (!effectiveAccountId) return
    setBusy(true); setError(null); setNotice(null)
    try {
      if (effectiveIsServer) {
        const changes: { display_name?: string; accent_color?: string; paused: boolean } = { paused: pausedDraft }
        if (!effectiveOnThisMac && nameDraft.trim() !== savedName.trim()) changes.display_name = nameDraft.trim()
        if (colorDraft !== savedPickedColor) changes.accent_color = colorDraft
        if (isViaServer && remoteApi) {
          await remoteApi.updateAccount(effectiveAccountId, changes)
        } else {
          await llmConfigService.updateServerAccount(record.provider, changes)
        }
      } else {
        const trimmedName = nameDraft.trim()
        if (!trimmedName) { setError('Account name is required.'); setBusy(false); return }
        const changes: { display_name: string; accent_color?: string; paused: boolean; credential?: string } = {
          display_name: trimmedName,
          paused: pausedDraft,
          ...(replacingKey && credentialDraft.trim() ? { credential: credentialDraft.trim() } : {}),
        }
        if (colorDraft !== savedPickedColor) changes.accent_color = colorDraft
        if (isViaServer && remoteApi) {
          await remoteApi.updateAccount(effectiveAccountId, changes)
        } else {
          await llmConfigService.updateProviderConnection(effectiveAccountId, changes)
        }
      }
      setCredentialDraft(''); setReplacingKey(false)
      setNotice('Saved changes.')
      if (isViaServer) setRemoteReloadKey(v => v + 1)
      onChanged({ refreshRemote: isViaServer })
    } catch (err) {
      setError(providerApiErrorText(err, 'Could not save changes.'))
    } finally { setBusy(false) }
  }

  const saveModels = async (models: string[] | null) => {
    if (!effectiveAccountId) return
    setBusy(true); setError(null); setNotice(null)
    try {
      if (isViaServer && remoteApi) {
        await remoteApi.updateAccount(effectiveAccountId, { allowed_models: models ?? [] })
      } else {
        await llmConfigService.setAccountAllowedModels(effectiveAccountId, models ?? [])
      }
      setNotice('Saved allowed models.')
      if (isViaServer) setRemoteReloadKey(v => v + 1)
      onChanged({ refreshRemote: isViaServer })
    } catch (err) {
      setError(providerApiErrorText(err, 'Could not save allowed models.'))
    } finally { setBusy(false) }
  }

  const saveMaxEffort = async (nextEffort: string) => {
    if (!effectiveAccountId) return
    setBusy(true); setError(null); setNotice(null)
    try {
      if (isViaServer && remoteApi) {
        await remoteApi.updateAccount(effectiveAccountId, { max_effort: nextEffort })
      } else {
        await llmConfigService.updateServerAccount(record.provider, { max_effort: nextEffort })
      }
      setMaxEffortDraft(nextEffort)
      setNotice(nextEffort ? `Saved max thinking cap (${maxEffortLabel(nextEffort)}).` : 'Removed max thinking cap (uncapped).')
      if (isViaServer) setRemoteReloadKey(v => v + 1)
      onChanged({ refreshRemote: isViaServer })
    } catch (err) {
      setError(providerApiErrorText(err, 'Could not save max thinking cap.'))
    } finally { setBusy(false) }
  }

  const savePeople = async () => {
    if (!effectiveAccountId) return
    setBusy(true); setError(null); setNotice(null)
    try {
      if (effectiveIsServer) {
        if (isViaServer && remoteApi) {
          await remoteApi.updateAccount(effectiveAccountId, { available_to: availabilityDraft })
        } else {
          await llmConfigService.setServerAccountAvailability(record.provider, availabilityDraft)
        }
      } else {
        if (isViaServer && remoteApi) {
          await remoteApi.updateAccount(effectiveAccountId, { sharing: sharingDraft })
        } else {
          await llmConfigService.updateProviderConnection(effectiveAccountId, { sharing: sharingDraft })
        }
      }
      setPeopleDirty(false)
      setNotice('Saved who can use this account.')
      if (isViaServer) setRemoteReloadKey(v => v + 1)
      onChanged({ refreshRemote: isViaServer })
    } catch (err) {
      setError(providerApiErrorText(err, 'Could not save access settings.'))
    } finally { setBusy(false) }
  }

  const saveLimits = async () => {
    if (!effectiveAccountId) return
    const daily = parseTokenAmount(dailyDraft)
    const weekly = parseTokenAmount(weeklyDraft)
    if (daily === null || weekly === null) {
      setError('Enter token counts like 500k or 2M, or leave empty for no limit.')
      return
    }
    setBusy(true); setError(null); setNotice(null)
    try {
      if (isViaServer && remoteApi) {
        await remoteApi.updateAccount(effectiveAccountId, { token_limits: { daily, weekly } })
      } else {
        await llmConfigService.setServerAccountTokenLimits(record.provider, { daily, weekly })
      }
      setLimitsDirty(false)
      setNotice('Saved per-person token limits.')
      if (isViaServer) setRemoteReloadKey(v => v + 1)
      onChanged({ refreshRemote: isViaServer })
    } catch (err) {
      setError(providerApiErrorText(err, 'Could not save token limits.'))
    } finally { setBusy(false) }
  }

  const promoteToCompany = async () => {
    if (!effectiveAccountId) return
    setBusy(true); setError(null); setNotice(null)
    try {
      if (isViaServer && remoteApi) {
        await remoteApi.promoteToCompany(effectiveAccountId)
      } else {
        await llmConfigService.promoteProviderConnectionToCompany(effectiveAccountId)
      }
      onChanged({ refreshRemote: isViaServer })
      onClose()
    } catch (err) {
      setError(providerApiErrorText(err, 'Could not promote account to organization account.'))
      setBusy(false)
    }
  }

  const removeAccount = async () => {
    if (!effectiveAccountId) return
    setBusy(true); setError(null)
    try {
      if (isViaServer && remoteApi) {
        await remoteApi.remove(effectiveAccountId)
      } else {
        await llmConfigService.deleteProviderConnection(effectiveAccountId)
      }
      onChanged({ refreshRemote: isViaServer })
      onClose()
    } catch (err) {
      setError(providerApiErrorText(err, 'Could not remove account.'))
      setBusy(false)
    }
  }

  const saveTokenOnServer = async (server: DesktopConnection) => {
    const token = serverToken.trim()
    if (!token) return
    setBusy(true); setError(null); setNotice(null)
    try {
      await serverAccounts(server.id).add({
        provider: record.provider,
        display_name: `${providerLabel} (from my ${machine.shortName})`,
        credential: token,
        sharing: { mode: 'private' },
      })
      setServerToken('')
      setNotice(`Saved on ${server.name}. Open it on that server to share with people.`)
      onChanged({ refreshRemote: true })
    } catch (err) {
      setError(providerApiErrorText(err, `Could not save token on ${server.name}.`))
    } finally { setBusy(false) }
  }

  const moveOrCopyToServer = async (server: DesktopConnection, move: boolean) => {
    setBusy(true); setError(null); setNotice(null)
    try {
      if (move) {
        await llmConfigService.moveLoginToServer(record.id, server.id)
        setNotice(`Moved login to ${server.name}. Your ${machine.shortName} and online agents now share it.`)
      } else {
        const result = await desktopRequest<{ status?: string; account_id?: string }>(
          `/${encodeURIComponent(server.id)}/provider-accounts`,
          'POST',
          { account_id: record.id },
        )
        if (result.status === 'sign_in' && result.account_id) {
          setNotice(`Added on ${server.name}. Sign in once on that server to finish.`)
        } else {
          setNotice(`Added account to ${server.name}.`)
        }
      }
      onChanged({ refreshRemote: true })
    } catch (err) {
      setError(move
        ? providerApiErrorText(err, `Could not move login to ${server.name}.`)
        : (err instanceof Error ? err.message : `Could not update ${server.name}.`))
    } finally { setBusy(false) }
  }

  const changeMacApp = async (action: 'sign_in' | 'sign_out' | 'finish') => {
    setBusy(true); setError(null)
    try {
      const next = isViaServer && remoteApi
        ? await remoteApi.setMacAppLending(record.provider, action, action === 'finish' ? callbackUrl.trim() : undefined)
        : await llmConfigService.setMacAppLending(record.provider, action, action === 'finish' ? callbackUrl.trim() : undefined)
      setMacApp(next)
      if (action === 'finish') setCallbackUrl('')
      if (action === 'sign_out') {
        window.dispatchEvent(new CustomEvent('provider-connections-changed', { detail: { refresh: true } }))
        onChanged({ refreshRemote: isViaServer })
        if (isViaServer) {
          onClose()
          return
        }
      } else if (next.signed_in_as) {
        window.dispatchEvent(new CustomEvent('provider-connections-changed', { detail: { refresh: true } }))
        onChanged({ refreshRemote: isViaServer })
      }
    } catch (err) {
      setError(providerApiErrorText(err, 'Could not update desktop app sharing.'))
    } finally { setBusy(false) }
  }

  const canSignOut = canManage && (
    effectiveRecord.auth_method === 'server_login' ||
    ((effectiveRecord.auth_method === 'cli_login' || effectiveIsServer) && SIGN_OUT_PROVIDERS.has(record.provider))
  )
  const canSignIn = canManage && (
    effectiveRecord.auth_method === 'server_login' ||
    effectiveRecord.auth_method === 'cli_login' ||
    (effectiveIsServer && BROWSER_LOGIN_PROVIDERS.has(record.provider))
  )
  const showPeopleTab = canManage && !effectiveOnThisMac && (
    (effectiveIsServer && effectiveRecord.availability_editable) ||
    !effectiveIsServer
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
                  {isServer && !onThisMac && <span className="ml-1.5 text-xs font-normal text-muted-foreground">(organization)</span>}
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
                {effectiveRecord.duplicate_of && (
                  <div role="alert" className="flex items-start justify-between gap-3 rounded-xl border border-amber-500/30 bg-amber-500/10 p-3 text-xs text-amber-800 dark:text-amber-200">
                    <div className="flex items-start gap-2">
                      <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" />
                      <div>
                        <p className="font-semibold">Duplicate email detected</p>
                        <p className="mt-0.5">
                          This account is signed in with the same email as <strong>{effectiveRecord.duplicate_of}</strong>. Usually you only need one account for this login.
                        </p>
                      </div>
                    </div>
                    {canManage && !effectiveIsServer && (
                      <button
                        type="button"
                        disabled={busy}
                        onClick={() => void removeAccount()}
                        className="shrink-0 rounded-md border border-amber-500/40 bg-card px-2.5 py-1 text-xs font-medium text-foreground hover:bg-muted disabled:opacity-50"
                      >
                        Remove duplicate
                      </button>
                    )}
                  </div>
                )}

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
                    {(status && status !== 'loading' && status.identity) || effectiveRecord.identity || accountAuthLabel(record)}
                    <span className="ml-1.5 text-muted-foreground">({accountAuthLabel(record)})</span>
                  </dd>
                  <dt className="text-muted-foreground">Who can use it</dt>
                  <dd>{accountWhoLabel(effectiveRecord, effectiveOnThisMac)}</dd>
                  {effectiveRecord.base_url && <>
                    <dt className="text-muted-foreground">Endpoint</dt>
                    <dd className="break-all font-mono text-[11px]">{effectiveRecord.base_url}</dd>
                  </>}
                  {onThisMac && provider?.runtime_available === false ? <>
                    <dt className="text-muted-foreground">Local CLI</dt>
                    <dd>
                      <span className="rounded-full bg-amber-500/15 px-2 py-0.5 text-[11px] font-medium text-amber-700 dark:text-amber-300">
                        Not installed on {machine.thisComputer}
                      </span>
                    </dd>
                  </> : onThisMac && !isViaServer && provider?.installed_version ? <>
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
                  </> : null}
                </dl>

                {isViaServer && viaServer && (
                  <div className="space-y-1.5 rounded-xl border border-border bg-muted/25 p-3.5 text-xs">
                    <p className="font-semibold">
                      {canManage ? `Managing on ${viaServer.name}` : `Connected from ${viaServer.name}`}
                    </p>
                    {remoteState === 'loading' ? (
                      <p className="inline-flex items-center gap-1.5 text-muted-foreground">
                        <Loader2 className="h-3.5 w-3.5 animate-spin" /> Loading account controls from {viaServer.name}…
                      </p>
                    ) : remoteState === 'error' ? (
                      <div className="flex flex-wrap items-center justify-between gap-2 text-muted-foreground">
                        <span>Could not reach {viaServer.name} to load management controls.</span>
                        <button
                          type="button"
                          onClick={() => setRemoteReloadKey(v => v + 1)}
                          className="rounded-md border border-border bg-card px-2 py-1 text-xs font-medium text-foreground hover:bg-muted"
                        >
                          Retry
                        </button>
                      </div>
                    ) : canManage ? (
                      <p className="text-muted-foreground">
                        {record.own_on_server
                          ? `Your own login kept on ${viaServer.name}. Changes apply there and sync to ${machine.thisComputer}.`
                          : `Changes here update the organization ${providerLabel} account on ${viaServer.name} and sync to ${machine.thisComputer}.`}
                      </p>
                    ) : (
                      <p className="text-muted-foreground">
                        {record.own_on_server
                          ? `Your own login kept on that server. Both ${machine.thisComputer} and your online agents use it.`
                          : `An organization account lent to ${machine.thisComputer} from ${viaServer.name}. Only an admin on ${viaServer.name} can change it.`}
                      </p>
                    )}
                  </div>
                )}

                {onThisMac && provider?.runtime_available === false && (
                  <div className="space-y-2 rounded-xl border border-warning/30 bg-warning/10 p-3.5 text-xs">
                    <p className="font-semibold text-foreground">{providerLabel} is not installed on {machine.thisComputer}</p>
                    <p className="text-muted-foreground">
                      {isViaServer
                        ? `This account works in online/server projects. To use it in projects on ${machine.thisComputer}, install ${providerLabel} locally.`
                        : `Install ${providerLabel} on ${machine.thisComputer} before starting chats with this account.`}
                    </p>
                    {provider.install_available && onStartCliUpdate ? (
                      <button
                        type="button"
                        onClick={() => onStartCliUpdate(record.provider)}
                        className="rounded-lg bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground hover:bg-primary/90"
                      >
                        Install {providerLabel}
                      </button>
                    ) : provider.install_command ? (
                      <div className="space-y-1.5">
                        <p className="text-muted-foreground">
                          Run this command in {platform === 'win32' ? 'PowerShell' : 'your terminal'}, then refresh AI accounts:
                        </p>
                        <pre className="overflow-x-auto rounded-md border border-border bg-muted px-2.5 py-2 font-mono text-[11px] text-foreground select-all">
                          <code>{provider.install_command}</code>
                        </pre>
                      </div>
                    ) : (
                      <p className="text-muted-foreground">
                        {providerLabel} does not have a native installer for {machine.thisComputer} yet. Use it from an online/server project.
                      </p>
                    )}
                  </div>
                )}

                {canManage && (
                  <div className="space-y-3 rounded-xl border border-border bg-muted/25 p-3.5">
                    <div className="flex items-center justify-between gap-2">
                      <span className="text-xs font-semibold">{effectiveIsServer && effectiveOnThisMac ? 'Badge color & status' : 'Account label, color & status'}</span>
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
                      Give accounts distinct labels and colors to tell them apart in the chat picker. Pausing stops new chats without signing out.
                    </p>
                    {(!effectiveIsServer || !effectiveOnThisMac) && (
                      <input
                        type="text"
                        value={nameDraft}
                        onChange={event => setNameDraft(event.target.value)}
                        placeholder={effectiveIsServer ? `e.g. Organization ${providerLabel}` : 'Account name'}
                        aria-label="Account name"
                        className="w-full rounded-lg border border-border bg-background px-3 py-1.5 text-xs text-foreground focus:outline-none focus:ring-1 focus:ring-primary"
                      />
                    )}
                    <div className="flex flex-wrap items-center gap-2">
                      {ACCOUNT_ACCENT_COLORS.map(hex => {
                        const isPicked = colorDraft.toLowerCase() === hex.toLowerCase()
                        const isAuto = !colorDraft && autoAccentColor.toLowerCase() === hex.toLowerCase()
                        return (
                          <button
                            key={hex}
                            type="button"
                            aria-label={`Color ${hex}`}
                            aria-pressed={isPicked}
                            onClick={() => setColorDraft(current => current.toLowerCase() === hex.toLowerCase() ? '' : hex)}
                            className={`flex h-6 w-6 items-center justify-center rounded-full border-2 transition-transform ${isPicked ? 'scale-110 border-foreground' : isAuto ? 'border-foreground/50 ring-2 ring-foreground/20' : 'border-transparent'}`}
                            style={{ backgroundColor: hex }}
                          >
                            {isPicked && <Check className="h-3 w-3 text-primary-foreground" />}
                          </button>
                        )
                      })}
                      {colorDraft && (
                        <button type="button" onClick={() => setColorDraft('')} className="text-xs text-muted-foreground hover:text-foreground">
                          {autoAccentColor ? 'Auto' : 'Clear'}
                        </button>
                      )}
                    </div>
                    <div className="inline-flex items-center gap-2 rounded-lg border border-border bg-card px-2.5 py-1 text-xs">
                      {(colorDraft || autoAccentColor) && <span className="h-2 w-2 rounded-full" style={{ backgroundColor: colorDraft || autoAccentColor }} />}
                      <span className="text-muted-foreground">In chat picker:</span>
                      <span className="font-medium">{nameDraft.trim() || title}</span>
                      {!colorDraft && autoAccentColor && <span className="text-[11px] text-muted-foreground">(auto)</span>}
                    </div>
                  </div>
                )}

                {canManage && (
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
                            if (effectiveRecord.auth_method === 'server_login') void startServerLogin()
                            else if (effectiveIsServer) setConfirmSharedLogin(true)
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
                      {effectiveRecord.auth_method !== 'server_login' && !keyService && (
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
                      {effectiveIsOwn && effectiveRecord.auth_method !== 'server_login' && effectiveRecord.auth_method !== 'cli_login' && (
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

                    {status === 'loading' ? (
                      <p className="text-xs text-muted-foreground" data-testid="account-check-status">Checking account status…</p>
                    ) : status && (
                      <p
                        className={`text-xs ${status.state === 'signed_in' ? 'text-emerald-700 dark:text-emerald-300' : 'text-amber-700 dark:text-amber-300'}`}
                        data-testid="account-check-status"
                      >
                        {status.state === 'signed_in'
                          ? `${status.verified ? 'Verified' : 'Signed in'}${status.identity ? ` as ${status.identity}` : ''}.`
                          : status.detail || (status.state === 'key_rejected' ? 'API key was rejected.' : status.state === 'signed_out' ? 'Signed out.' : 'Status unknown.')}
                      </p>
                    )}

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
                          remote={remoteApi ? { streamUrl: remoteApi.signInStreamUrl, cancel: remoteApi.cancelSignIn } : undefined}
                          onFinished={value => {
                            setSession(value)
                            if (isViaServer) setRemoteReloadKey(v => v + 1)
                            onChanged({ refreshRemote: isViaServer })
                          }}
                          onClose={() => setSession(null)}
                        />
                      </div>
                    )}
                  </div>
                )}

                {onThisMac && !isViaServer && canManage && remoteServers.length > 0 && (() => {
                  const isMacBrowserLogin = record.auth_method === 'cli_login' || isServer
                  const isClaudeSetupToken = record.provider === 'claude-code' && isMacBrowserLogin
                  const isCursorKeyHint = record.provider === 'cursor-cli' && isMacBrowserLogin
                  const canMove = record.provider === 'codex-cli' && isMacBrowserLogin
                  return (
                    <div className="space-y-2.5 rounded-xl border border-border bg-muted/25 p-3.5 text-xs">
                      <p className="flex items-center gap-1.5 font-semibold"><Laptop className="h-3.5 w-3.5" />Use it online too</p>
                      {isClaudeSetupToken ? (
                        <>
                          <p className="text-muted-foreground">
                            Run this in {platform === 'win32' ? 'PowerShell' : 'Terminal'}, paste the token below, and pick a server — uses your Claude plan, no browser sign-in needed on the server, and {machine.yourComputer} stays signed in.
                          </p>
                          <div className="flex items-center justify-between gap-2 rounded-lg border border-border bg-background px-2.5 py-1.5 font-mono text-[11px]">
                            <code>claude setup-token</code>
                            <button
                              type="button"
                              onClick={() => {
                                void navigator.clipboard?.writeText('claude setup-token')
                                setCopiedTokenCmd(true)
                                window.setTimeout(() => setCopiedTokenCmd(false), 1800)
                              }}
                              className="rounded border border-border bg-card px-2 py-0.5 font-sans text-[11px] font-medium hover:bg-muted"
                            >
                              {copiedTokenCmd ? 'Copied' : 'Copy'}
                            </button>
                          </div>
                          <input
                            type="password"
                            autoComplete="new-password"
                            value={serverToken}
                            onChange={event => setServerToken(event.target.value)}
                            placeholder="Paste token from claude setup-token"
                            className="w-full rounded-lg border border-border bg-background px-2.5 py-1.5 text-xs focus:border-primary focus:outline-none"
                          />
                          <div className="flex flex-wrap gap-2">
                            {remoteServers.map(server => (
                              <button
                                key={server.id}
                                type="button"
                                disabled={busy || !serverToken.trim()}
                                onClick={() => void saveTokenOnServer(server)}
                                className="rounded-lg bg-primary px-2.5 py-1.5 font-medium text-primary-foreground hover:bg-primary/90 disabled:opacity-50"
                              >
                                Save on {server.name}
                              </button>
                            ))}
                          </div>
                        </>
                      ) : isCursorKeyHint ? (
                        <>
                          <p className="text-muted-foreground">
                            Recommended: create a Cursor API key in <strong>cursor.com/dashboard</strong> (Settings → API Keys) and paste it below, or add with a browser sign-in on the server.
                          </p>
                          <input
                            type="password"
                            autoComplete="new-password"
                            value={serverToken}
                            onChange={event => setServerToken(event.target.value)}
                            placeholder="Paste Cursor API key"
                            className="w-full rounded-lg border border-border bg-background px-2.5 py-1.5 text-xs focus:border-primary focus:outline-none"
                          />
                          <div className="flex flex-wrap gap-2">
                            {remoteServers.map(server => (
                              <button
                                key={server.id}
                                type="button"
                                disabled={busy || !serverToken.trim()}
                                onClick={() => void saveTokenOnServer(server)}
                                className="rounded-lg bg-primary px-2.5 py-1.5 font-medium text-primary-foreground hover:bg-primary/90 disabled:opacity-50"
                              >
                                Save key on {server.name}
                              </button>
                            ))}
                          </div>
                          <div className="flex flex-wrap items-center gap-2 pt-1 text-[11px] text-muted-foreground">
                            <span>Or browser sign-in:</span>
                            {remoteServers.map(server => (
                              <button
                                key={`browser-${server.id}`}
                                type="button"
                                disabled={busy}
                                onClick={() => void moveOrCopyToServer(server, false)}
                                className="rounded-md border border-border bg-card px-2 py-1 font-medium text-foreground hover:bg-muted disabled:opacity-50"
                              >
                                Add on {server.name}
                              </button>
                            ))}
                          </div>
                        </>
                      ) : (
                        <>
                          <p className="text-muted-foreground">
                            {canMove
                              ? `Move this login to a connected server so ${machine.yourComputer} and online agents share one login.`
                              : 'Add this account to one of your connected servers so online agents can use it too.'}
                          </p>
                          <div className="flex flex-wrap gap-2">
                            {remoteServers.map(server => (
                              <button
                                key={server.id}
                                type="button"
                                disabled={busy}
                                onClick={() => void moveOrCopyToServer(server, canMove)}
                                className="rounded-lg border border-border bg-card px-2.5 py-1.5 font-medium hover:bg-muted disabled:opacity-50"
                              >
                                {canMove ? `Move to ${server.name}` : `Add on ${server.name}`}
                              </button>
                            ))}
                          </div>
                        </>
                      )}
                    </div>
                  )
                })()}

                {!effectiveOnThisMac && effectiveIsServer && canManage && macApp?.available && (
                  <div className="space-y-2 rounded-xl border border-border bg-muted/25 p-3.5 text-xs">
                    <p className="font-semibold">Desktop app sharing</p>
                    <p className="text-muted-foreground">
                      {macApp.signed_in_as
                        ? `People on the desktop app can use this organization account (signed in as ${macApp.signed_in_as}).`
                        : 'Let people use this organization account from the AgentWorks desktop app.'}
                    </p>
                    <div className="flex flex-wrap gap-2">
                      {!macApp.signed_in_as && (
                        <button type="button" disabled={busy} onClick={() => void changeMacApp('sign_in')} className="rounded-lg border border-border bg-card px-2.5 py-1.5 font-medium hover:bg-muted">
                          Enable for desktop app
                        </button>
                      )}
                      {macApp.signed_in_as && (
                        <button type="button" disabled={busy} onClick={() => void changeMacApp('sign_out')} className="rounded-lg border border-border bg-card px-2.5 py-1.5 font-medium hover:bg-muted">
                          Turn off desktop app sharing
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

                {!canManage && !isViaServer && effectiveIsServer && (
                  <div className="rounded-xl border border-border bg-muted/25 p-3.5 text-xs">
                    <p className="font-semibold">Managed by your organization</p>
                    <p className="mt-1 text-muted-foreground">
                      Only an admin can change company accounts. To use your own login or models, click <strong>Add account</strong> on the AI accounts page to connect a personal account.
                    </p>
                  </div>
                )}

                {canManage && effectiveIsServer && !effectiveOnThisMac && (
                  <div className="space-y-2 rounded-xl border border-destructive/25 bg-destructive/5 p-3.5 text-xs">
                    <p className="font-semibold text-destructive">Disconnect organization account</p>
                    <p className="text-muted-foreground">
                      Signs out the company {providerLabel} login{viaServer ? ` on ${viaServer.name}` : ''}, clears any saved admin key, and turns off desktop app sharing. Chats using it will stop until an admin signs in again.
                    </p>
                    {!confirmDisconnect ? (
                      <button type="button" disabled={busy} onClick={() => setConfirmDisconnect(true)} className="inline-flex items-center gap-1.5 rounded-lg border border-destructive/40 px-2.5 py-1.5 font-medium text-destructive hover:bg-destructive/10">
                        <Trash2 className="h-3.5 w-3.5" /> Disconnect company account
                      </button>
                    ) : (
                      <div className="flex items-center gap-2">
                        <button type="button" disabled={busy} onClick={() => void disconnectCompanyAccount()} className="rounded-lg bg-destructive px-3 py-1.5 font-medium text-destructive-foreground disabled:opacity-50">
                          {busy ? 'Disconnecting…' : 'Confirm disconnect'}
                        </button>
                        <button type="button" disabled={busy} onClick={() => setConfirmDisconnect(false)} className="rounded-lg border border-border bg-card px-3 py-1.5">Cancel</button>
                      </div>
                    )}
                  </div>
                )}

                {canManage && !effectiveIsServer && effectiveRecord.auth_method === 'server_login' && (isViaServer ? remoteIsAdmin : isAdmin) && (
                  <div className="space-y-2 rounded-xl border border-border bg-muted/25 p-3.5 text-xs">
                    <p className="font-semibold">Share as organization account</p>
                    <p className="text-muted-foreground">
                      Move this {providerLabel} login to the company account{viaServer ? ` on ${viaServer.name}` : ''} and turn on desktop app sharing. You can then choose which teammates may use it under People and set token limits. Your personal server copy is removed.
                    </p>
                    {!confirmPromote ? (
                      <button type="button" disabled={busy} onClick={() => setConfirmPromote(true)} className="rounded-lg border border-border bg-card px-2.5 py-1.5 font-medium hover:bg-muted disabled:opacity-50">
                        Make company account{viaServer ? ` on ${viaServer.name}` : ''}
                      </button>
                    ) : (
                      <div className="flex items-center gap-2">
                        <button type="button" disabled={busy} onClick={() => void promoteToCompany()} className="rounded-lg bg-primary px-3 py-1.5 font-medium text-primary-foreground disabled:opacity-50">
                          {busy ? 'Moving…' : 'Confirm'}
                        </button>
                        <button type="button" disabled={busy} onClick={() => setConfirmPromote(false)} className="rounded-lg border border-border bg-card px-3 py-1.5">Cancel</button>
                      </div>
                    )}
                  </div>
                )}

                {canManage && !effectiveIsServer && (
                  <div className="space-y-2 rounded-xl border border-destructive/25 bg-destructive/5 p-3.5 text-xs">
                    <p className="font-semibold text-destructive">Remove account</p>
                    <p className="text-muted-foreground">
                      Removes this account and its saved login{viaServer ? ` from ${viaServer.name}` : ' from AgentWorks'}. Chats using it fall back to the project default.
                    </p>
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
                      Allowed models: {effectiveRecord.allowed_models?.length ? allowedModelsText(effectiveRecord.allowed_models.map(id => id.slice(id.indexOf('/') + 1))) : allowedModelsSummary(effectiveRecord.allowed_models)}
                    </p>
                    {canManage && (
                      <div className="space-y-3">
                        <Suspense fallback={<p className="text-xs text-muted-foreground">Loading model catalog…</p>}>
                          <ByokModelBrowser
                            request={{ connection_id: effectiveRecord.id }}
                            service={effectiveRecord.underlying_provider}
                            connection={isViaServer ? record.via_connection : undefined}
                            value={byokPicks}
                            onChange={setByokPicks}
                            manualIds={effectiveRecord.underlying_provider === 'openai-compatible'}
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
                            onClick={() => { setByokPicks(effectiveRecord.allowed_models ?? []); setTab('overview') }}
                            className="rounded-lg border border-border bg-card px-3 py-1.5 text-xs font-medium hover:bg-muted"
                          >
                            Cancel
                          </button>
                        </div>
                      </div>
                    )}
                  </>
                ) : canManage ? (
                  <>
                    <p className="text-xs text-muted-foreground">
                      Choose which models people may run on this account. You can also add a custom model ID below without waiting for an app update.
                    </p>
                    <AllowedModelsEditor
                      provider={record.provider}
                      value={effectiveIsServer ? (effectiveRecord.default_allowed_models ?? undefined) : effectiveRecord.allowed_models}
                      disabled={busy}
                      onSave={models => void saveModels(models)}
                      onCancel={() => setTab('overview')}
                    />
                    {effectiveIsServer && (
                      <p className="text-xs text-muted-foreground">Need a different list for one person? Set their override in Users &amp; access.</p>
                    )}
                  </>
                ) : (
                  <div className="space-y-2 rounded-xl border border-border bg-muted/25 p-3.5">
                    <p className="text-xs font-semibold">Available models</p>
                    <AccountModelsLine provider={record.provider} accountId={record.id} allowed={effectiveRecord.allowed_models} />
                  </div>
                )}

                {effectiveIsServer && !effectiveOnThisMac && (
                  <div className="space-y-2.5 rounded-xl border border-border bg-muted/25 p-3.5" data-testid="account-max-effort-section">
                    <div className="flex items-center justify-between gap-2">
                      <p className="text-xs font-semibold">Max thinking / effort</p>
                      <span className="rounded-full border border-border bg-card px-2 py-0.5 text-[11px] font-medium text-foreground">
                        {maxEffortLabel(canManage ? maxEffortDraft : effectiveRecord.max_effort) || 'Uncapped'}
                      </span>
                    </div>
                    <p className="text-xs text-muted-foreground">
                      Caps reasoning and thinking effort on every chat using this company account — including linked desktop and SSH machines through the proxy.
                    </p>
                    {canManage ? (
                      <div className="space-y-2">
                        <div className="flex flex-wrap gap-1.5" role="radiogroup" aria-label="Max thinking effort">
                          {MAX_EFFORT_OPTIONS.map(option => {
                            const selected = maxEffortDraft === option.value
                            return (
                              <button
                                key={option.value || 'uncapped'}
                                type="button"
                                role="radio"
                                aria-checked={selected}
                                disabled={busy}
                                onClick={() => setMaxEffortDraft(option.value)}
                                className={`rounded-lg border px-2.5 py-1 text-xs font-medium transition-colors disabled:opacity-50 ${
                                  selected
                                    ? 'border-primary bg-primary text-primary-foreground'
                                    : 'border-border bg-card text-foreground hover:bg-muted'
                                }`}
                              >
                                {option.label}
                              </button>
                            )
                          })}
                        </div>
                        {maxEffortDraft !== savedMaxEffort && (
                          <div className="flex items-center gap-2 pt-1">
                            <button
                              type="button"
                              disabled={busy}
                              onClick={() => void saveMaxEffort(maxEffortDraft)}
                              className="rounded-lg bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
                            >
                              {busy ? 'Saving…' : 'Save thinking cap'}
                            </button>
                            <button
                              type="button"
                              disabled={busy}
                              onClick={() => setMaxEffortDraft(savedMaxEffort)}
                              className="rounded-lg border border-border bg-card px-3 py-1.5 text-xs font-medium hover:bg-muted"
                            >
                              Cancel
                            </button>
                          </div>
                        )}
                      </div>
                    ) : (
                      <p className="text-xs text-muted-foreground">
                        {effectiveRecord.max_effort
                          ? `Set to ${maxEffortLabel(effectiveRecord.max_effort)} by an organization admin.`
                          : 'No thinking cap set by organization admin.'}
                      </p>
                    )}
                  </div>
                )}
              </div>
            )}

            {tab === 'people' && showPeopleTab && (
              <div className="space-y-4">
                {effectiveIsServer ? (
                  <AvailabilityFields
                    value={availabilityDraft}
                    onChange={next => { setAvailabilityDraft(next); setPeopleDirty(true) }}
                    disabled={busy}
                    loadTargets={isViaServer && remoteApi ? loadRemoteTargets : undefined}
                  />
                ) : (
                  <SharingFields
                    value={sharingDraft}
                    onChange={next => { setSharingDraft(next); setPeopleDirty(true) }}
                    disabled={busy}
                    peopleOnly={!(isViaServer ? remoteIsAdmin : isAdmin)}
                    loadTargets={isViaServer && remoteApi ? loadRemoteTargets : undefined}
                    place={viaServer?.name}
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

                {canManage && effectiveIsServer && !effectiveOnThisMac && (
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
                    {effectiveRecord.token_limits && (effectiveRecord.token_limits.daily || effectiveRecord.token_limits.weekly) && (
                      <p className="text-muted-foreground">
                        Current: {[effectiveRecord.token_limits.daily ? `${formatTokens(effectiveRecord.token_limits.daily)}/day` : '', effectiveRecord.token_limits.weekly ? `${formatTokens(effectiveRecord.token_limits.weekly)}/week` : ''].filter(Boolean).join(' · ')}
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
                      setNameDraft(savedName)
                      setColorDraft(savedPickedColor)
                      setPausedDraft(Boolean(effectiveRecord.paused))
                      setCredentialDraft(''); setReplacingKey(false)
                    } else if (tab === 'people') {
                      setAvailabilityDraft(effectiveRecord.availability?.available_to ?? 'all')
                      setSharingDraft(effectiveRecord.sharing ?? { mode: 'private' })
                      setPeopleDirty(false)
                    } else if (tab === 'limits') {
                      setDailyDraft(effectiveRecord.token_limits?.daily ? String(effectiveRecord.token_limits.daily) : '')
                      setWeeklyDraft(effectiveRecord.token_limits?.weekly ? String(effectiveRecord.token_limits.weekly) : '')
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
          title={`Sign in the organization ${providerLabel} account?`}
          message={`This replaces the shared ${providerLabel} login on this server. Everyone allowed to use the organization account will run on the login you sign in with.`}
          confirmText="Sign in"
        />
      )}
    </ModalPortal>
  )
}
