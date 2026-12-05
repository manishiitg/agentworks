import { useCallback, useEffect, useState } from 'react'
import { Check, ChevronDown, Cloud, Copy, Laptop, Loader2, Lock, ShieldCheck, Smartphone, TriangleAlert } from 'lucide-react'
import {
  directRemoteApi,
  type DirectRemoteMethod,
  type DirectRemoteStatusResponse,
} from '../../services/api'
import { Button } from '../../components/ui/Button'
import { Switch } from '../../components/ui/Switch'
import { ConnectServerForm } from '../../components/providers/ProvidersOverview'
import { desktopLabels } from '../../utils/desktopPlatform'
import { AskButton, teamCard } from './TeamTab'
import { RemoteControlPhoneQr } from './RemoteControlPhoneQr'

function methodLabel(method: DirectRemoteMethod, domainHost?: string): string {
  if (method === 'tailscale') return 'Tailscale (private)'
  if (method === 'domain') return domainHost || 'Your own domain'
  return 'Instant link (free)'
}

function hostOf(rawUrl?: string): string {
  if (!rawUrl) return ''
  try { return new URL(rawUrl).host } catch { return '' }
}

function formatRelativeSeen(iso: string): string {
  const ms = Date.parse(iso)
  if (!Number.isFinite(ms)) return 'Active recently'
  const diffSec = Math.max(0, Math.floor((Date.now() - ms) / 1000))
  if (diffSec < 45) return 'Active just now'
  if (diffSec < 3600) return `Active ${Math.floor(diffSec / 60)}m ago`
  if (diffSec < 86400) return `Active ${Math.floor(diffSec / 3600)}h ago`
  return `Active ${Math.floor(diffSec / 86400)}d ago`
}

function extractErrorMessage(cause: unknown, fallback: string): string {
  const data = (cause as { response?: { data?: { error?: string } | string } } | null | undefined)?.response?.data
  if (typeof data === 'object' && data && typeof data.error === 'string' && data.error.trim()) {
    return data.error.trim()
  }
  if (typeof data === 'string' && data.trim() && !data.trim().startsWith('<')) {
    return data.trim()
  }
  if (cause instanceof Error && cause.message) return cause.message
  return fallback
}

export interface RemoteServerOption {
  id: string
  name?: string
  host: string
}

export interface RemoteServerBinding {
  connectionId?: string
  peerServer?: string
  peerProjectId: string
  host: string
  name: string
}

export interface DirectRemoteControlCardProps {
  projectId: string
  onServerConnected: () => void
  /** Connected servers available on this computer (optional; empty means no server signed in). */
  connections?: RemoteServerOption[]
  /** Active server relay binding for this project, if turned on via a server. */
  serverBinding?: RemoteServerBinding | null
  serverOnline?: boolean
  serverLocked?: string
  serverStatusText?: string
  serverKept?: string
  serverReach?: { who: string; how: string }[]
  hasServerCopies?: boolean
  serverBusy?: boolean
  serverError?: string
  onServerTurnOn?: (connectionId: string) => void | Promise<boolean | void>
  onServerTurnOff?: () => void | Promise<boolean | void>
  onOpenTeam?: () => void
}

type ConnectionMode = 'local' | 'server'

/**
 * Simplified unified Remote Control card (approved v2 mockup, #5797 / #5756).
 * - Projects not in a Team can choose between "Just this Mac" (direct QR-only
 *   tunnel, no server) and "Via server" (defaults to Via server when a server
 *   is already signed in, or Just this Mac when no server is connected).
 * - Projects with a Team stay locked to their Team server.
 * - Replaces the 3-paragraph / always-open 4-row table with one concise line
 *   and a collapsed "Details · who can reach this" disclosure, and hides the
 *   Website & phone / QR controls while Remote Control is off.
 */
export function DirectRemoteControlCard({
  projectId,
  onServerConnected,
  connections = [],
  serverBinding = null,
  serverOnline = false,
  serverLocked,
  serverStatusText,
  serverKept,
  serverReach,
  hasServerCopies = false,
  serverBusy = false,
  serverError = '',
  onServerTurnOn,
  onServerTurnOff,
  onOpenTeam,
}: DirectRemoteControlCardProps) {
  const labels = desktopLabels()
  const hasServers = connections.length > 0
  const isServerOn = Boolean(serverBinding)

  const [remote, setRemote] = useState<DirectRemoteStatusResponse | null>(null)
  const [mode, setMode] = useState<ConnectionMode>(() =>
    serverLocked || isServerOn || hasServers ? 'server' : 'local',
  )
  const [userPickedMode, setUserPickedMode] = useState(false)
  const [selectedServerId, setSelectedServerId] = useState<string>(
    () => serverBinding?.connectionId || connections[0]?.id || '',
  )
  const [selectedMethod, setSelectedMethod] = useState<DirectRemoteMethod>('instant')
  const [domainUrl, setDomainUrl] = useState('')
  const [domainToken, setDomainToken] = useState('')
  const [showOptions, setShowOptions] = useState(false)
  // Show the phone sign-in QR immediately when Remote Control is on (#5764).
  const [showQr, setShowQr] = useState(true)
  const [busy, setBusy] = useState(false)
  const [localError, setLocalError] = useState('')
  const [copiedBrew, setCopiedBrew] = useState(false)

  // Keep default server selection valid when connections load/change.
  useEffect(() => {
    if (serverBinding?.connectionId) {
      setSelectedServerId(serverBinding.connectionId)
    } else if (!selectedServerId && connections[0]?.id) {
      setSelectedServerId(connections[0].id)
    }
  }, [connections, selectedServerId, serverBinding?.connectionId])

  // Sync default mode when Team locks, a server connects, or Direct tunnel is active
  // (unless the user explicitly clicked a mode tab).
  useEffect(() => {
    if (serverLocked) {
      setMode('server')
      return
    }
    if (userPickedMode) return
    const directActive = remote?.status === 'on' || remote?.status === 'starting' || remote?.status === 'installing'
    if (directActive) {
      setMode('local')
    } else if (isServerOn || hasServers) {
      setMode('server')
    } else {
      setMode('local')
    }
  }, [hasServers, isServerOn, remote?.status, serverLocked, userPickedMode])

  const refreshStatus = useCallback(async () => {
    try {
      const data = await directRemoteApi.getStatus()
      setRemote(data)
      setSelectedMethod(prev => (data.status === 'on' || prev === 'instant' ? data.method : prev))
      if (data.domain_url) {
        setDomainUrl(prev => prev || data.domain_url || '')
      }
    } catch {
      // Keep last known state on transient poll errors.
    }
  }, [])

  useEffect(() => {
    let active = true
    const load = async () => {
      try {
        const data = await directRemoteApi.getStatus()
        if (!active) return
        setRemote(data)
        setSelectedMethod(data.method || 'instant')
        if (data.domain_url) setDomainUrl(data.domain_url)
      } catch {
        // Older backend without /api/direct-remote/status: leave remote null and stay quiet until user starts Direct.
      }
    }
    void load()
    const timer = window.setInterval(() => { if (!document.hidden) void refreshStatus() }, 5000)
    return () => {
      active = false
      window.clearInterval(timer)
    }
  }, [refreshStatus])

  const startDirect = async (methodOverride?: DirectRemoteMethod, opts?: { domainUrl?: string; domainToken?: string }) => {
    const method = methodOverride || selectedMethod
    setBusy(true)
    setLocalError('')
    setShowOptions(false)
    setRemote(prev => prev
      ? { ...prev, status: prev.helper_installed || method === 'tailscale' ? 'starting' : 'installing', method, error: '' }
      : {
          status: method === 'tailscale' ? 'starting' : 'installing',
          method,
          mac_name: labels.thisComputer,
          helper_installed: false,
          tailscale_available: false,
          has_domain_token: false,
          devices: [],
        })
    try {
      const res = await directRemoteApi.start({
        method,
        domain_url: method === 'domain' ? (opts?.domainUrl ?? domainUrl).trim() : undefined,
        domain_token: method === 'domain' && (opts?.domainToken ?? domainToken).trim() ? (opts?.domainToken ?? domainToken).trim() : undefined,
        auto_install: true,
      })
      setRemote(res)
      setSelectedMethod(res.method || method)
      if (res.status === 'on') {
        setShowQr(true)
        setDomainToken('')
      }
    } catch (cause) {
      setLocalError(extractErrorMessage(cause, "Couldn't start Remote Control. Try again."))
      await refreshStatus()
    } finally {
      setBusy(false)
    }
  }

  const stopDirect = async () => {
    setBusy(true)
    setLocalError('')
    try {
      const res = await directRemoteApi.stop()
      setRemote(res)
    } catch (cause) {
      setLocalError(extractErrorMessage(cause, "Couldn't stop Remote Control. Try again."))
    } finally {
      setBusy(false)
    }
  }

  const switchToDirectFromServer = async () => {
    setBusy(true)
    setLocalError('')
    try {
      await onServerTurnOff?.()
      await startDirect(selectedMethod)
    } finally {
      setBusy(false)
    }
  }

  const switchToServerFromDirect = async (viaId: string) => {
    if (!viaId) return
    setBusy(true)
    setLocalError('')
    try {
      if (remote?.status === 'on' || remote?.status === 'starting') {
        const stopped = await directRemoteApi.stop()
        setRemote(stopped)
      }
      await onServerTurnOn?.(viaId)
      setShowQr(true)
    } catch (cause) {
      setLocalError(extractErrorMessage(cause, "Couldn't switch to server Remote Control."))
    } finally {
      setBusy(false)
    }
  }

  const revokeDevice = async (sessionId?: string) => {
    setBusy(true)
    try {
      const res = sessionId
        ? await directRemoteApi.revokeDevice(sessionId)
        : await directRemoteApi.revokeAllDevices()
      setRemote(res)
    } catch (cause) {
      setLocalError(extractErrorMessage(cause, 'Could not sign out device.'))
    } finally {
      setBusy(false)
    }
  }

  const copyBrewCommand = () => {
    void navigator.clipboard?.writeText('brew install cloudflared').then(() => {
      setCopiedBrew(true)
      window.setTimeout(() => setCopiedBrew(false), 1800)
    }).catch(() => {})
  }

  const directStatus = remote?.status || 'off'
  const isDirectOn = directStatus === 'on'
  const isDirectStarting = directStatus === 'starting' || directStatus === 'installing'
  const isDirectRefused = directStatus === 'refused'
  const activeDirectMethod: DirectRemoteMethod = isDirectOn && remote ? remote.method : selectedMethod
  const devices = remote?.devices || []
  const macName = remote?.mac_name || labels.thisComputer

  const isLocalMode = !serverLocked && mode === 'local'
  const activeServer = connections.find(c => c.id === selectedServerId) || connections[0]
  const activeServerLabel = serverBinding?.host || serverBinding?.name || activeServer?.host || activeServer?.name || 'your server'

  // Determine active status for the currently selected tab.
  const isCurrentModeOn = isLocalMode ? isDirectOn : isServerOn
  const isOtherModeOn = isLocalMode ? isServerOn : isDirectOn
  const isStarting = isLocalMode ? (isDirectStarting || busy) : serverBusy
  const anyOn = isDirectOn || isServerOn

  const reachLink = isLocalMode
    ? (isDirectOn && remote?.url ? `${remote.url}/projects/${encodeURIComponent(projectId)}` : '')
    : (serverBinding?.peerServer ? `${serverBinding.peerServer}/projects/${encodeURIComponent(serverBinding.peerProjectId)}` : '')
  const reachHost = isLocalMode ? (remote?.host || hostOf(remote?.url)) : (serverBinding?.host || hostOf(reachLink))

  // Status title and indicator dot.
  let statusTitle = `Only on ${macName}`
  let dotClass = 'bg-muted-foreground/60'
  if (isCurrentModeOn) {
    statusTitle = isLocalMode ? `Online · ${macName}` : (serverStatusText || `Online · ${macName}`)
    dotClass = (isLocalMode || serverOnline || isServerOn) ? 'bg-emerald-500 ring-2 ring-emerald-500/20' : 'bg-muted-foreground/60'
  } else if (isOtherModeOn) {
    statusTitle = isServerOn ? `Online via ${activeServerLabel}` : `Online via ${methodLabel(activeDirectMethod, hostOf(remote?.url))}`
    dotClass = 'bg-emerald-500 ring-2 ring-emerald-500/20'
  } else if (isLocalMode && directStatus === 'installing') {
    statusTitle = 'Installing helper…'
    dotClass = 'bg-amber-500 ring-2 ring-amber-500/20 animate-pulse'
  } else if (isStarting) {
    statusTitle = 'Starting…'
    dotClass = 'bg-amber-500 ring-2 ring-amber-500/20 animate-pulse'
  } else if (isLocalMode && directStatus === 'needs_helper') {
    statusTitle = 'Helper needed'
  } else if (isLocalMode && directStatus === 'refused') {
    statusTitle = 'Direct link disabled'
  } else if (isLocalMode && directStatus === 'error') {
    statusTitle = `Offline · ${macName}`
  }

  // Single concise subtitle sentence (replaces 3 paragraphs at rest).
  let subtitle = isLocalMode
    ? `No server needed. Opens a QR-only link while ${labels.thisComputer} is awake.`
    : `Uses your server so this project stays reachable from your phone.`
  if (serverLocked) {
    subtitle = `Team is on — stays connected through your Team server.`
  } else if (isStarting) {
    subtitle = isLocalMode
      ? (directStatus === 'installing'
          ? 'Downloading Cloudflare’s free helper once and verifying integrity…'
          : `Opening a private link to ${labels.thisComputer} (2–3s)…`)
      : `Connecting to ${activeServerLabel}…`
  }

  const handleTurnOnCurrent = () => {
    if (isLocalMode) {
      if (selectedMethod === 'domain' && !remote?.has_domain_token && !domainToken.trim()) {
        setShowOptions(true)
        return
      }
      if (isServerOn) {
        void switchToDirectFromServer()
      } else {
        void startDirect(selectedMethod)
      }
      return
    }
    const targetId = selectedServerId || connections[0]?.id || ''
    if (!targetId) return
    if (isDirectOn) {
      void switchToServerFromDirect(targetId)
    } else {
      void onServerTurnOn?.(targetId)
      setShowQr(true)
    }
  }

  const handleSwitchToggle = (checked: boolean) => {
    if (!checked) {
      if (isDirectOn || isDirectStarting) {
        void stopDirect()
      } else if (isServerOn) {
        void onServerTurnOff?.()
      }
      return
    }
    handleTurnOnCurrent()
  }

  const switchDisabled = isStarting || (!anyOn && !isLocalMode && !hasServers) || (isLocalMode && isDirectRefused)
  const showPrimaryTurnOn = !anyOn && !isStarting && !showOptions && !(isLocalMode && (directStatus === 'needs_helper' || directStatus === 'error' || isDirectRefused)) && (isLocalMode || hasServers)

  return (
    <section aria-label={labels.ThisComputer} className={teamCard}>
      <div className="flex items-center gap-2">
        <h3 className="flex-1 font-semibold">{labels.ThisComputer}</h3>
        <AskButton projectId={projectId} card="mac" />
      </div>

      <div className="flex items-center gap-2.5">
        <span aria-hidden="true" className={`h-2 w-2 shrink-0 rounded-full ${dotClass}`} />
        <span className="min-w-0 flex-1 truncate text-[15px] font-semibold" title={statusTitle}>
          {statusTitle}
        </span>
        {serverLocked ? (
          <span className="inline-flex shrink-0 items-center gap-1.5 rounded-full border border-border px-2.5 py-0.5 text-xs text-muted-foreground">
            <Lock aria-hidden="true" className="h-3 w-3" />
            {serverLocked}
          </span>
        ) : (
          <Switch
            aria-label="Remote Control"
            checked={anyOn || isStarting}
            disabled={switchDisabled}
            onCheckedChange={handleSwitchToggle}
          />
        )}
      </div>

      <p className="text-[12.5px] text-muted-foreground">{subtitle}</p>

      {/* Non-Team projects let the person choose freely between Just this Mac (direct) and Via server. */}
      {!serverLocked && (
        <div role="group" aria-label="Connection mode" className="grid grid-cols-2 gap-1 rounded-lg border border-border bg-muted/40 p-0.5 text-xs">
          <button
            type="button"
            aria-pressed={isLocalMode}
            disabled={isStarting}
            onClick={() => { setMode('local'); setUserPickedMode(true); setShowOptions(false); setLocalError('') }}
            className={`flex items-center justify-center gap-1.5 rounded-md px-2.5 py-1.5 font-medium transition-colors ${
              isLocalMode
                ? 'bg-background text-foreground shadow-sm ring-1 ring-border'
                : 'text-muted-foreground hover:text-foreground'
            }`}
          >
            <Laptop aria-hidden="true" className="h-3.5 w-3.5" />
            <span>Just {labels.thisComputer}</span>
          </button>
          <button
            type="button"
            aria-pressed={!isLocalMode}
            disabled={isStarting}
            onClick={() => { setMode('server'); setUserPickedMode(true); setShowOptions(false); setLocalError('') }}
            className={`flex items-center justify-center gap-1.5 rounded-md px-2.5 py-1.5 font-medium transition-colors ${
              !isLocalMode
                ? 'bg-background text-foreground shadow-sm ring-1 ring-border'
                : 'text-muted-foreground hover:text-foreground'
            }`}
          >
            <Cloud aria-hidden="true" className="h-3.5 w-3.5" />
            <span>Via server</span>
          </button>
        </div>
      )}

      {/* Compact route row */}
      {isLocalMode && !isStarting && directStatus !== 'needs_helper' && !isDirectRefused && (
        <div className="flex flex-wrap items-center gap-1.5 rounded-lg border border-border bg-muted/25 px-2.5 py-1.5 text-xs">
          <span className="text-muted-foreground">Link</span>
          <span className="min-w-0 flex-1 truncate font-medium text-foreground" title={isDirectOn && reachHost ? reachHost : methodLabel(activeDirectMethod, hostOf(domainUrl))}>
            {isDirectOn && reachHost ? <span className="font-mono">{reachHost}</span> : methodLabel(activeDirectMethod, hostOf(domainUrl))}
          </span>
          {isDirectOn && (
            <span className="inline-flex items-center gap-1 rounded-full bg-emerald-500/15 px-2 py-0.5 text-[10.5px] font-medium text-emerald-700 dark:text-emerald-300">
              <ShieldCheck aria-hidden="true" className="h-3 w-3" />
              QR-only
            </span>
          )}
          <button
            type="button"
            className="font-medium text-primary hover:underline"
            onClick={() => setShowOptions(v => !v)}
          >
            {showOptions ? 'Hide' : 'Change'}
          </button>
        </div>
      )}

      {!isLocalMode && !isStarting && hasServers && (
        <div className="flex flex-wrap items-center gap-1.5 rounded-lg border border-border bg-muted/25 px-2.5 py-1.5 text-xs">
          <span className="text-muted-foreground">Server</span>
          <span className="min-w-0 flex-1 truncate font-medium text-foreground" title={activeServerLabel}>
            {activeServerLabel}
          </span>
          {!serverLocked && connections.length > 1 && (
            <button
              type="button"
              className="font-medium text-primary hover:underline"
              onClick={() => setShowOptions(v => !v)}
            >
              {showOptions ? 'Hide' : 'Change'}
            </button>
          )}
        </div>
      )}

      {/* Inline server sign-in when user picks Via server with no servers signed in */}
      {!isLocalMode && !hasServers && (
        <div className="space-y-2.5 rounded-lg border border-border bg-muted/25 p-3">
          <p className="text-xs text-muted-foreground">
            Sign in to your company or Team server to connect this way.
          </p>
          <ConnectServerForm onConnected={onServerConnected} />
        </div>
      )}

      {/* Direct method picker */}
      {isLocalMode && showOptions && !isDirectRefused && (
        <div role="radiogroup" aria-label="Direct link method" className="space-y-1.5">
          {([
            {
              id: 'instant' as const,
              title: 'Instant link',
              badge: 'Free',
              desc: 'Zero setup via Cloudflare. New link after restart.',
            },
            {
              id: 'tailscale' as const,
              title: 'Tailscale (private)',
              desc: 'Stable *.ts.net link for your own Tailscale devices.',
            },
            {
              id: 'domain' as const,
              title: 'Your own domain',
              desc: 'Permanent URL using a Cloudflare Named Tunnel token.',
            },
          ]).map(opt => {
            const selected = selectedMethod === opt.id
            return (
              <button
                key={opt.id}
                type="button"
                role="radio"
                aria-checked={selected}
                onClick={() => setSelectedMethod(opt.id)}
                className={`flex w-full items-start gap-2.5 rounded-lg border px-2.5 py-2 text-left transition-colors ${
                  selected ? 'border-primary bg-primary/5' : 'border-border bg-card hover:bg-muted/50'
                }`}
              >
                <span className={`mt-0.5 grid h-3.5 w-3.5 shrink-0 place-items-center rounded-full border ${selected ? 'border-primary' : 'border-input'}`}>
                  {selected && <span className="h-1.5 w-1.5 rounded-full bg-primary" />}
                </span>
                <span className="min-w-0 flex-1">
                  <span className="flex flex-wrap items-center gap-1.5 text-xs font-semibold text-foreground">
                    {opt.title}
                    {opt.badge && <span className="rounded-full bg-muted px-1.5 py-0.5 text-[10px] font-medium text-muted-foreground">{opt.badge}</span>}
                  </span>
                  <span className="mt-0.5 block text-[11px] text-muted-foreground">{opt.desc}</span>
                </span>
              </button>
            )
          })}

          {selectedMethod === 'domain' ? (
            <div className="space-y-2 rounded-lg border border-border bg-muted/30 p-2.5">
              <div className="space-y-1">
                <label htmlFor="direct-domain-url" className="block text-[11px] font-medium text-muted-foreground">Public URL</label>
                <input
                  id="direct-domain-url"
                  type="url"
                  value={domainUrl}
                  onChange={e => setDomainUrl(e.target.value)}
                  placeholder="https://mac.example.com"
                  className="h-8 w-full rounded-md border border-input bg-background px-2.5 text-xs text-foreground focus:border-primary focus:outline-none"
                />
              </div>
              <div className="space-y-1">
                <label htmlFor="direct-domain-token" className="block text-[11px] font-medium text-muted-foreground">Cloudflare tunnel token</label>
                <input
                  id="direct-domain-token"
                  type="password"
                  value={domainToken}
                  onChange={e => setDomainToken(e.target.value)}
                  placeholder={remote?.has_domain_token ? 'Saved (paste to replace)' : 'Stored encrypted on this computer'}
                  className="h-8 w-full rounded-md border border-input bg-background px-2.5 font-mono text-xs text-foreground focus:border-primary focus:outline-none"
                />
              </div>
              <div className="flex items-center gap-1.5">
                <Button
                  type="button"
                  size="sm"
                  className="h-7 rounded-full px-3 text-xs"
                  disabled={isStarting || !domainUrl.trim() || (!domainToken.trim() && !remote?.has_domain_token)}
                  onClick={() => { void startDirect('domain', { domainUrl, domainToken }) }}
                >
                  Save &amp; turn on
                </Button>
                <Button type="button" size="sm" variant="outline" className="h-7 rounded-full px-3 text-xs" onClick={() => setShowOptions(false)}>
                  Cancel
                </Button>
              </div>
            </div>
          ) : (
            <div className="flex justify-end gap-1.5 pt-1">
              <Button type="button" size="sm" variant="outline" className="h-7 rounded-full px-3 text-xs" onClick={() => setShowOptions(false)}>
                Done
              </Button>
              {isDirectOn && (
                <Button type="button" size="sm" className="h-7 rounded-full px-3 text-xs" disabled={isStarting} onClick={() => { void startDirect(selectedMethod) }}>
                  Apply &amp; reconnect
                </Button>
              )}
            </div>
          )}
        </div>
      )}

      {/* Server picker when multiple servers exist */}
      {!isLocalMode && showOptions && !serverLocked && connections.length > 1 && (
        <div role="radiogroup" aria-label="Choose server" className="space-y-1.5">
          {connections.map(item => {
            const selected = (selectedServerId || connections[0]?.id) === item.id
            return (
              <button
                key={item.id}
                type="button"
                role="radio"
                aria-checked={selected}
                onClick={() => setSelectedServerId(item.id)}
                className={`flex w-full items-center gap-2.5 rounded-lg border px-2.5 py-2 text-left text-xs transition-colors ${
                  selected ? 'border-primary bg-primary/5 font-semibold text-foreground' : 'border-border bg-card text-foreground hover:bg-muted/50'
                }`}
              >
                <span className={`grid h-3.5 w-3.5 shrink-0 place-items-center rounded-full border ${selected ? 'border-primary' : 'border-input'}`}>
                  {selected && <span className="h-1.5 w-1.5 rounded-full bg-primary" />}
                </span>
                <span className="truncate">{item.host || item.name || item.id}</span>
              </button>
            )
          })}
          <div className="flex justify-end gap-1.5 pt-1">
            <Button type="button" size="sm" variant="outline" className="h-7 rounded-full px-3 text-xs" onClick={() => setShowOptions(false)}>
              Done
            </Button>
            {isServerOn && selectedServerId && selectedServerId !== serverBinding?.connectionId && (
              <Button type="button" size="sm" className="h-7 rounded-full px-3 text-xs" disabled={isStarting} onClick={() => { setShowOptions(false); void onServerTurnOn?.(selectedServerId) }}>
                Switch server
              </Button>
            )}
          </div>
        </div>
      )}

      {/* Explicit switch prompt if user views the inactive mode while the other mode is currently ON */}
      {isOtherModeOn && !isStarting && (isLocalMode || hasServers) && (
        <div className="flex items-center justify-between gap-2 rounded-lg border border-border bg-muted/30 px-2.5 py-2 text-xs">
          <span className="text-muted-foreground">
            {isLocalMode
              ? `Currently connected via ${activeServerLabel}.`
              : `Currently connected directly from ${labels.thisComputer}.`}
          </span>
          <Button type="button" size="sm" className="h-7 shrink-0 rounded-full px-3 text-xs" onClick={handleTurnOnCurrent}>
            {isLocalMode ? `Switch to ${labels.thisComputer}` : 'Switch to server'}
          </Button>
        </div>
      )}

      {/* Installing / Starting progress */}
      {isStarting && isLocalMode && (
        <div className="flex items-center justify-between gap-2">
          <span className="inline-flex items-center gap-1.5 text-xs text-muted-foreground">
            <Loader2 aria-hidden="true" className="h-3.5 w-3.5 animate-spin text-primary" />
            {directStatus === 'installing' ? 'Installing cloudflared…' : 'Connecting…'}
          </span>
          <Button size="sm" variant="outline" className="h-7 rounded-full px-3 text-xs" onClick={() => { void stopDirect() }}>
            Cancel
          </Button>
        </div>
      )}

      {/* Direct helper / error / refusal alerts */}
      {isLocalMode && directStatus === 'needs_helper' && (
        <div role="status" className="space-y-2 rounded-lg border border-amber-500/35 bg-amber-500/10 p-2.5 text-xs">
          <p className="flex items-center gap-1.5 font-semibold text-foreground">
            <TriangleAlert aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-amber-600 dark:text-amber-400" />
            One-time helper needed
          </p>
          <p className="text-muted-foreground">
            {remote?.error || 'Uses Cloudflare’s free cloudflared helper to open a safe link.'}
          </p>
          <div className="flex items-center gap-2 rounded-md border border-border bg-muted/60 px-2.5 py-1.5 font-mono text-[11px]">
            <code className="flex-1 truncate">brew install cloudflared</code>
            <Button size="sm" variant="outline" className="h-6 rounded-full px-2 text-[11px]" onClick={copyBrewCommand}>
              {copiedBrew ? <Check aria-hidden="true" className="mr-1 h-3 w-3 text-emerald-500" /> : <Copy aria-hidden="true" className="mr-1 h-3 w-3" />}
              {copiedBrew ? 'Copied' : 'Copy'}
            </Button>
          </div>
          <div className="flex flex-wrap gap-1.5">
            <Button size="sm" className="h-7 rounded-full px-3 text-xs" disabled={busy} onClick={() => { void startDirect(selectedMethod) }}>
              Install automatically
            </Button>
            <Button size="sm" variant="outline" className="h-7 rounded-full px-3 text-xs" disabled={busy} onClick={() => { setSelectedMethod('tailscale'); void startDirect('tailscale') }}>
              Use Tailscale
            </Button>
          </div>
        </div>
      )}

      {isLocalMode && directStatus === 'error' && (
        <div role="alert" className="space-y-2 rounded-lg border border-destructive/35 bg-destructive/10 p-2.5 text-xs">
          <p className="flex items-center gap-1.5 font-semibold text-foreground">
            <TriangleAlert aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-destructive" />
            Couldn&apos;t start link
          </p>
          <p className="text-muted-foreground">
            {remote?.error || "Couldn't open a secure link right now. Check your internet connection, then try again."}
          </p>
          <div className="flex flex-wrap gap-1.5">
            <Button size="sm" className="h-7 rounded-full px-3 text-xs" disabled={busy} onClick={() => { void startDirect(selectedMethod) }}>
              Try again
            </Button>
            {hasServers ? (
              <Button size="sm" variant="outline" className="h-7 rounded-full px-3 text-xs" onClick={() => { setMode('server'); setUserPickedMode(true) }}>
                Use server instead
              </Button>
            ) : (
              <Button size="sm" variant="outline" className="h-7 rounded-full px-3 text-xs" disabled={busy} onClick={() => { setSelectedMethod('tailscale'); void startDirect('tailscale') }}>
                Use Tailscale
              </Button>
            )}
          </div>
        </div>
      )}

      {isLocalMode && isDirectRefused && (
        <div role="alert" className="space-y-2 rounded-lg border border-amber-500/35 bg-amber-500/10 p-2.5 text-xs">
          <p className="flex items-center gap-1.5 font-semibold text-foreground">
            <Lock aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-amber-600 dark:text-amber-400" />
            Not allowed here
          </p>
          <p className="text-muted-foreground">
            {remote?.refusal_reason || 'Direct links are disabled by your workspace policy. Use Via server instead.'}
          </p>
          <Button size="sm" className="h-7 rounded-full px-3 text-xs" onClick={() => { setMode('server'); setUserPickedMode(true) }}>
            Use Via server
          </Button>
        </div>
      )}

      {/* Single clear primary CTA when Remote Control is off */}
      {showPrimaryTurnOn && (
        <Button type="button" className="h-9 w-full rounded-lg text-xs font-medium" onClick={handleTurnOnCurrent}>
          Turn on Remote Control
        </Button>
      )}

      {/* Website and phone + QR: ONLY shown when the selected mode is ON (zero disabled clutter when off) */}
      {isCurrentModeOn && reachLink && (
        <div className="border-t border-border pt-2.5">
          <div className="flex flex-wrap items-center gap-x-2.5 gap-y-2 pb-2 text-sm">
            <div className="min-w-0 flex-1">
              <p className="font-semibold">Website and phone</p>
              <p className="truncate font-mono text-[11.5px] text-muted-foreground">{reachHost || reachLink}</p>
            </div>
            <div className="flex flex-wrap items-center gap-1.5">
              <Button
                className="h-7 rounded-full px-3"
                size="sm"
                variant="outline"
                onClick={() => window.open(reachLink, '_blank', 'noopener,noreferrer')}
              >
                Open
              </Button>
              <Button
                className="h-7 rounded-full px-3"
                size="sm"
                variant="outline"
                aria-expanded={showQr}
                aria-controls={`rc-phone-code-${projectId}`}
                onClick={() => setShowQr(v => !v)}
              >
                {showQr ? 'Hide QR' : 'QR for phone'}
              </Button>
            </div>
          </div>

          {showQr && (
            <div id={`rc-phone-code-${projectId}`}>
              <RemoteControlPhoneQr
                reachLink={reachLink}
                targetProjectId={!isLocalMode && serverBinding?.peerProjectId ? serverBinding.peerProjectId : projectId}
                desktopConnectionId={!isLocalMode ? serverBinding?.connectionId : undefined}
                directRemote={isLocalMode}
                onRedeemed={isLocalMode ? () => { void refreshStatus() } : undefined}
              />
            </div>
          )}
        </div>
      )}

      {/* Signed-in devices (Direct mode) */}
      {isLocalMode && isDirectOn && devices.length > 0 && (
        <div aria-label="Signed-in devices" className="space-y-1.5 border-t border-border pt-2.5">
          <div className="flex items-center justify-between gap-2">
            <p className="text-xs font-medium text-muted-foreground">Signed-in devices ({devices.length})</p>
            {devices.length > 1 && (
              <button
                type="button"
                disabled={busy}
                onClick={() => { void revokeDevice() }}
                className="text-xs font-medium text-destructive hover:underline disabled:opacity-50"
              >
                Sign out all
              </button>
            )}
          </div>
          <ul className="space-y-1.5">
            {devices.map(dev => (
              <li key={dev.id} className="flex items-center gap-2 rounded-lg border border-border bg-muted/30 px-2.5 py-1.5">
                <Smartphone aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
                <div className="min-w-0 flex-1">
                  <p className="truncate text-xs font-medium text-foreground" title={dev.name}>{dev.name}</p>
                  <p className="text-[11px] text-muted-foreground">{formatRelativeSeen(dev.seen_at)}</p>
                </div>
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  disabled={busy}
                  className="h-6 rounded-full border-destructive/30 px-2.5 text-[11px] text-destructive hover:bg-destructive/10"
                  onClick={() => { void revokeDevice(dev.id) }}
                >
                  Sign out
                </Button>
              </li>
            ))}
          </ul>
        </div>
      )}

      {/* Collapsed Details — replaces the always-visible 4-row wall of text */}
      <details className="group border-t border-border pt-2">
        <summary className="flex cursor-pointer list-none items-center justify-between text-xs font-medium text-muted-foreground hover:text-foreground [&::-webkit-details-marker]:hidden">
          <span>Details · who can reach this</span>
          <ChevronDown aria-hidden="true" className="h-3.5 w-3.5 transition-transform group-open:rotate-180" />
        </summary>
        <div className="mt-2 space-y-2 text-xs">
          {isLocalMode ? (
            <dl className="divide-y divide-border">
              <div className="grid grid-cols-[38%_1fr] gap-2 py-1.5">
                <dt className="font-medium text-foreground">You, from phone</dt>
                <dd className="text-muted-foreground">
                  {activeDirectMethod === 'tailscale'
                    ? `From any device on your Tailscale network while ${labels.thisComputer} is awake.`
                    : `Scan a one-time QR code while ${labels.thisComputer} is awake.`}
                </dd>
              </div>
              <div className="grid grid-cols-[38%_1fr] gap-2 py-1.5">
                <dt className="font-medium text-foreground">Everyone else</dt>
                <dd className="text-muted-foreground">Blocked. Passwordless local login is off on this link.</dd>
              </div>
              <div className="grid grid-cols-[38%_1fr] gap-2 py-1.5">
                <dt className="font-medium text-foreground">Your Team</dt>
                <dd className="text-muted-foreground">Add people under Team (uses a server).</dd>
              </div>
              <div className="grid grid-cols-[38%_1fr] gap-2 py-1.5">
                <dt className="font-medium text-foreground">Kept online</dt>
                <dd className="text-muted-foreground">Nothing — direct tunnel only.</dd>
              </div>
            </dl>
          ) : (
            <>
              {!!serverReach?.length && (
                <dl className="divide-y divide-border">
                  {serverReach.map(row => (
                    <div key={row.who} className="grid grid-cols-[38%_1fr] gap-2 py-1.5">
                      <dt className="font-medium text-foreground">{row.who}</dt>
                      <dd className="text-muted-foreground">{row.how}</dd>
                    </div>
                  ))}
                </dl>
              )}
              {serverKept && (
                <p className="text-[11.5px] text-muted-foreground">
                  {serverKept}
                  {hasServerCopies && onOpenTeam && (
                    <> <button type="button" className="text-primary hover:underline" onClick={onOpenTeam}>What&apos;s kept on the server</button></>
                  )}
                </p>
              )}
            </>
          )}
        </div>
      </details>

      {(localError || serverError) && (
        <p role="alert" className="text-xs text-amber-600 dark:text-amber-400">{localError || serverError}</p>
      )}
    </section>
  )
}
