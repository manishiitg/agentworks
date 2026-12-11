import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Check, Cloud, Copy, Laptop, QrCode, Smartphone } from 'lucide-react'
import {
  directRemoteApi,
  type DirectRemoteMethod,
  type DirectRemoteStatusResponse,
} from '../../services/api'
import { isLocalDeployment } from '../../products/productSurfaceConfig'
import { openWorkspaceSettings } from '../../utils/workspaceSettingsNavigation'
import {
  DirectLinkRouteRow,
  DirectLocalStatusAlerts,
  DirectMethodPicker,
} from '../../products/work/DirectRemoteLocalSection'
import { RemoteServerRouteRow } from '../../products/work/DirectRemoteServerSection'
import { DirectRemotePwaTip, hasDirectRemotePwaDevice } from '../../products/work/DirectRemotePwaTip'
import { RemoteControlPhoneQr } from '../../products/work/RemoteControlPhoneQr'
import { DIRECT_REMOTE_CHANGED_EVENT, notifyDirectRemoteChanged } from '../../products/work/useCrewPanel'
import { useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import { Switch } from '../ui/Switch'
import { Button } from '../ui/Button'
import { desktopLabels } from '../../utils/desktopPlatform'

function hostOf(rawUrl?: string): string {
  if (!rawUrl) return ''
  try { return new URL(rawUrl).host } catch { return '' }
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

/**
 * Compact inline QR icon button placed on the same footer row as the account
 * trigger in the local Mac app (#6929, #6938, #6945). Clicking opens a Remote
 * Control popover matching the project Remote Control card (title, link row,
 * method switcher, Website & phone Open/Copy/QR controls, and Settings link).
 * Auto-hides on server deployments, phone screens, or remote tunnel sessions.
 */
export function MacRemoteControlSidebarButton() {
  const local = isLocalDeployment()
  const labels = desktopLabels()
  const allConnections = useConnectedWorkStore(state => state.connections)
  const serverConnections = useMemo(
    () => allConnections.filter(item => item.id !== 'local' && item.kind !== 'ssh' && Boolean(item.server)),
    [allConnections],
  )
  const hasServers = serverConnections.length > 0

  const [remote, setRemote] = useState<DirectRemoteStatusResponse | null>(null)
  const [open, setOpen] = useState(false)
  const [mode, setMode] = useState<'server' | 'local'>(() => (hasServers ? 'server' : 'local'))
  const [userPickedMode, setUserPickedMode] = useState(false)
  const [selectedServerId, setSelectedServerId] = useState('')
  const [selectedMethod, setSelectedMethod] = useState<DirectRemoteMethod>('instant')
  const [domainUrl, setDomainUrl] = useState('')
  const [domainToken, setDomainToken] = useState('')
  const [showOptions, setShowOptions] = useState(false)
  const [showQr, setShowQr] = useState(true)
  const [copiedLink, setCopiedLink] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const rootRef = useRef<HTMLDivElement>(null)
  const ignoreOwnBroadcastRef = useRef(false)

  useEffect(() => {
    if (!hasServers) {
      setMode('local')
      return
    }
    if (!userPickedMode) {
      setMode('server')
    }
    if (!selectedServerId || !serverConnections.some(c => c.id === selectedServerId)) {
      setSelectedServerId(serverConnections[0]?.id || '')
    }
  }, [hasServers, selectedServerId, serverConnections, userPickedMode])

  const broadcastChange = useCallback(() => {
    ignoreOwnBroadcastRef.current = true
    notifyDirectRemoteChanged()
    ignoreOwnBroadcastRef.current = false
  }, [])

  const refreshStatus = useCallback(async () => {
    if (!local) return
    if (typeof window !== 'undefined' && window.matchMedia?.('(max-width: 767px)').matches) return
    try {
      const data = await directRemoteApi.getStatus()
      if (data && typeof data.status === 'string') {
        setRemote(data)
        setSelectedMethod(prev => (data.status === 'on' || prev === 'instant' ? data.method : prev))
        if (data.domain_url) setDomainUrl(prev => prev || data.domain_url || '')
      }
    } catch {
      setRemote(null)
    }
  }, [local])

  useEffect(() => {
    void refreshStatus()
    const onChanged = () => {
      if (ignoreOwnBroadcastRef.current) return
      void refreshStatus()
    }
    window.addEventListener(DIRECT_REMOTE_CHANGED_EVENT, onChanged)
    return () => window.removeEventListener(DIRECT_REMOTE_CHANGED_EVENT, onChanged)
  }, [refreshStatus])

  useEffect(() => {
    if (!open) return
    const onPointer = (event: MouseEvent) => {
      if (!rootRef.current?.contains(event.target as Node)) setOpen(false)
    }
    const onKey = (event: KeyboardEvent) => {
      if (event.key === 'Escape') setOpen(false)
    }
    document.addEventListener('mousedown', onPointer)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('mousedown', onPointer)
      document.removeEventListener('keydown', onKey)
    }
  }, [open])

  if (!local || (!remote && !hasServers)) return null

  const activeServer = hasServers
    ? (serverConnections.find(c => c.id === selectedServerId) || serverConnections[0])
    : undefined
  const isServerMode = hasServers && mode === 'server' && Boolean(activeServer)
  const activeServerUrl = activeServer?.server ? activeServer.server.replace(/\/+$/, '') : ''
  const activeServerHost = hostOf(activeServerUrl) || activeServer?.name || ''

  const directStatus = remote?.status || 'off'
  const isDirectOn = directStatus === 'on'
  const isDirectStarting = directStatus === 'starting' || directStatus === 'installing'
  const isStarting = isDirectStarting || busy
  const isRefused = directStatus === 'refused'
  // Default scope is all projects ("all") unless the user explicitly narrowed to "selected" (#6938).
  const isAll = remote?.scope !== 'selected'
  const allowedCount = remote?.allowed_projects?.length ?? 0
  const devicesCount = remote?.devices?.length ?? 0
  const activeMethod: DirectRemoteMethod = isDirectOn && remote ? remote.method : selectedMethod
  const reachLink = isServerMode ? activeServerUrl : (isDirectOn && remote?.url ? remote.url : '')
  const reachHost = isServerMode ? activeServerHost : (remote?.host || hostOf(remote?.url))
  const isOnline = isServerMode ? true : isDirectOn
  const anyOnline = hasServers || isDirectOn

  const appScopeLabel = labels.platform === 'darwin' ? 'Full Mac app' : 'Full desktop app'
  const statusLabel = isServerMode
    ? `Remote Control · Online via ${activeServerHost}`
    : isRefused
      ? 'Remote Control · Disabled by policy'
      : isDirectOn
        ? (isAll ? `Remote Control · On (${appScopeLabel})` : `Remote Control · On (${allowedCount} ${allowedCount === 1 ? 'project' : 'projects'})`)
        : isStarting
          ? 'Remote Control · Connecting…'
          : 'Remote Control · Off (click for phone QR)'

  const popoverTitle = isServerMode
    ? 'Remote Control · Online'
    : isRefused
      ? 'Remote Control disabled'
      : isDirectOn
        ? 'Remote Control · Online'
        : directStatus === 'installing'
          ? 'Remote Control · Installing…'
          : isStarting
            ? 'Remote Control · Connecting…'
            : 'Remote Control'

  const startDirect = async (
    methodOverride?: DirectRemoteMethod,
    opts?: { domainUrl?: string; domainToken?: string },
  ) => {
    const method = methodOverride || selectedMethod
    if (method === 'domain' && !remote?.has_domain_token && !(opts?.domainToken ?? domainToken).trim()) {
      setShowOptions(true)
      return
    }
    setBusy(true)
    setError('')
    setShowOptions(false)
    try {
      const res = await directRemoteApi.start({
        method,
        domain_url: method === 'domain' ? (opts?.domainUrl ?? domainUrl).trim() : undefined,
        domain_token: method === 'domain' && (opts?.domainToken ?? domainToken).trim() ? (opts?.domainToken ?? domainToken).trim() : undefined,
        auto_install: true,
        scope: remote?.scope === 'selected' ? 'selected' : 'all',
      })
      setRemote(res)
      setSelectedMethod(res.method || method)
      if (res.status === 'on') {
        setShowQr(true)
        setDomainToken('')
      }
      broadcastChange()
    } catch (cause) {
      setError(extractErrorMessage(cause, "Couldn't start Remote Control. Try again."))
      await refreshStatus()
    } finally {
      setBusy(false)
    }
  }

  const stopDirect = async () => {
    setBusy(true)
    setError('')
    try {
      const res = await directRemoteApi.stop()
      setRemote(res)
      broadcastChange()
    } catch (cause) {
      setError(extractErrorMessage(cause, "Couldn't stop Remote Control. Try again."))
    } finally {
      setBusy(false)
    }
  }

  const copyReachLink = () => {
    if (!reachLink) return
    void navigator.clipboard?.writeText(reachLink).then(() => {
      setCopiedLink(true)
      window.setTimeout(() => setCopiedLink(false), 1800)
    }).catch(() => {})
  }

  return (
    <div ref={rootRef} className="shrink-0">
      <button
        type="button"
        data-testid="sidebar-remote-control-button"
        aria-label={statusLabel}
        title={statusLabel}
        aria-expanded={open}
        onClick={() => {
          setOpen(v => !v)
          if (!open) void refreshStatus()
        }}
        className={`relative inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-lg transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring ${
          open
            ? 'bg-muted text-foreground'
            : 'text-muted-foreground hover:bg-muted hover:text-foreground'
        }`}
      >
        <QrCode className="h-4 w-4" aria-hidden="true" />
        {(anyOnline || isStarting) && (
          <span
            aria-hidden="true"
            data-remote-status={anyOnline ? 'on' : 'starting'}
            className={`absolute right-1.5 top-1.5 h-2 w-2 rounded-full ring-2 ring-background ${
              anyOnline ? 'bg-emerald-500' : 'bg-amber-500 animate-pulse'
            }`}
          />
        )}
      </button>

      {open && (
        <div
          role="dialog"
          aria-label="Remote Control"
          data-testid="sidebar-remote-control-popover"
          className="absolute bottom-full left-0 z-50 mb-2 max-h-[calc(100dvh-5rem)] w-[360px] max-w-[calc(100vw-2rem)] space-y-2.5 overflow-y-auto rounded-xl border border-border bg-surface-popover p-3.5 text-foreground shadow-2xl"
        >
          <div className="flex items-center gap-2">
            <span
              aria-hidden="true"
              className={`h-2 w-2 shrink-0 rounded-full ${
                isOnline ? 'bg-emerald-500 ring-2 ring-emerald-500/20' : isStarting ? 'bg-amber-500 animate-pulse' : 'bg-muted-foreground/60'
              }`}
            />
            <span className="min-w-0 flex-1 truncate text-sm font-semibold">{popoverTitle}</span>
            {!isServerMode && (
              <Switch
                aria-label="Remote Control"
                checked={isDirectOn || isDirectStarting}
                disabled={isStarting || isRefused}
                onCheckedChange={checked => {
                  if (checked) void startDirect(selectedMethod)
                  else void stopDirect()
                }}
              />
            )}
          </div>

          <p className="text-xs text-muted-foreground">
            {isServerMode
              ? `Permanent link via ${activeServerHost} — scan once to sign in to your phone Home Screen app.`
              : isRefused
                ? (remote?.refusal_reason || 'Direct links are disabled by workspace policy.')
                : isDirectOn
                  ? (isAll
                      ? `${appScopeLabel} — all local projects are reachable on your phone.`
                      : `${allowedCount} selected ${allowedCount === 1 ? 'project is' : 'projects are'} reachable on your phone.`)
                  : `No server needed. Opens a QR-only link while ${labels.thisComputer} is awake.`}
          </p>

          {hasServers && (
            <div role="group" aria-label="Connection mode" className="grid grid-cols-2 gap-1 rounded-lg border border-border bg-muted/40 p-0.5 text-xs">
              <button
                type="button"
                aria-pressed={isServerMode}
                disabled={isStarting}
                onClick={() => { setMode('server'); setUserPickedMode(true); setShowOptions(false); setError('') }}
                className={`flex items-center justify-center gap-1.5 rounded-md px-2.5 py-1.5 font-medium transition-colors ${
                  isServerMode ? 'bg-background text-foreground shadow-sm ring-1 ring-border' : 'text-muted-foreground hover:text-foreground'
                }`}
              >
                <Cloud aria-hidden="true" className="h-3.5 w-3.5" />
                <span>Via server</span>
              </button>
              <button
                type="button"
                aria-pressed={!isServerMode}
                disabled={isStarting}
                onClick={() => { setMode('local'); setUserPickedMode(true); setShowOptions(false); setError('') }}
                className={`flex items-center justify-center gap-1.5 rounded-md px-2.5 py-1.5 font-medium transition-colors ${
                  !isServerMode ? 'bg-background text-foreground shadow-sm ring-1 ring-border' : 'text-muted-foreground hover:text-foreground'
                }`}
              >
                <Laptop aria-hidden="true" className="h-3.5 w-3.5" />
                <span>Just {labels.thisComputer}</span>
              </button>
            </div>
          )}

          {isServerMode && activeServer ? (
            <>
              <RemoteServerRouteRow
                activeServerLabel={activeServerHost}
                canSwitchServer={serverConnections.length > 1}
                showOptions={showOptions}
                onToggleOptions={() => setShowOptions(v => !v)}
              />
              {showOptions && serverConnections.length > 1 && (
                <div role="radiogroup" aria-label="Choose server" className="space-y-1.5">
                  {serverConnections.map(item => {
                    const host = hostOf(item.server) || item.name || item.id
                    const selected = activeServer.id === item.id
                    return (
                      <button
                        key={item.id}
                        type="button"
                        role="radio"
                        aria-checked={selected}
                        onClick={() => {
                          setSelectedServerId(item.id)
                          setShowOptions(false)
                        }}
                        className={`flex w-full items-center gap-2.5 rounded-lg border px-2.5 py-2 text-left text-xs transition-colors ${
                          selected ? 'border-primary bg-primary/5 font-semibold text-foreground' : 'border-border bg-card text-foreground hover:bg-muted/50'
                        }`}
                      >
                        <span className={`grid h-3.5 w-3.5 shrink-0 place-items-center rounded-full border ${selected ? 'border-primary' : 'border-input'}`}>
                          {selected && <span className="h-1.5 w-1.5 rounded-full bg-primary" />}
                        </span>
                        <span className="truncate">{host}</span>
                      </button>
                    )
                  })}
                </div>
              )}
            </>
          ) : (
            <>
              {!isStarting && directStatus !== 'needs_helper' && !isRefused && (
                <DirectLinkRouteRow
                  isDirectOn={isDirectOn}
                  reachHost={reachHost}
                  activeMethod={activeMethod}
                  domainHost={hostOf(domainUrl)}
                  showOptions={showOptions}
                  onToggleOptions={() => setShowOptions(v => !v)}
                />
              )}

              {showOptions && !isRefused && (
                <DirectMethodPicker
                  selectedMethod={selectedMethod}
                  onSelectMethod={setSelectedMethod}
                  domainUrl={domainUrl}
                  onDomainUrlChange={setDomainUrl}
                  domainToken={domainToken}
                  onDomainTokenChange={setDomainToken}
                  hasDomainToken={Boolean(remote?.has_domain_token)}
                  isDirectOn={isDirectOn}
                  isStarting={isStarting}
                  onClose={() => setShowOptions(false)}
                  onStartDirect={(method, opts) => { void startDirect(method, opts) }}
                />
              )}

              <DirectLocalStatusAlerts
                directStatus={directStatus}
                remote={remote}
                selectedMethod={selectedMethod}
                isStarting={isStarting}
                busy={busy}
                hasServers={hasServers}
                onStartDirect={method => { void startDirect(method) }}
                onStopDirect={() => { void stopDirect() }}
                onSelectTailscale={() => { setSelectedMethod('tailscale'); void startDirect('tailscale') }}
                onSwitchToServerMode={() => {
                  setMode('server')
                  setUserPickedMode(true)
                }}
              />

              <DirectRemotePwaTip
                isOn={isDirectOn}
                method={activeMethod}
                devices={remote?.devices ?? []}
                tailscaleAvailable={Boolean(remote?.tailscale_available)}
                busy={busy}
                onUseTailscale={() => { setSelectedMethod('tailscale'); void startDirect('tailscale') }}
                onChangeLink={() => setShowOptions(true)}
              />

              {!isRefused && !isDirectOn && !isStarting && !showOptions && directStatus !== 'needs_helper' && directStatus !== 'error' && (
                <Button
                  type="button"
                  size="sm"
                  className="h-8 w-full rounded-lg text-xs"
                  onClick={() => { void startDirect(selectedMethod) }}
                >
                  <Smartphone className="mr-1.5 h-3.5 w-3.5" aria-hidden="true" />
                  Turn on Remote Control
                </Button>
              )}
            </>
          )}

          {isOnline && reachLink && (
            <div className="space-y-2 border-t border-border pt-2.5">
              <div className="flex flex-wrap items-center gap-x-2 gap-y-1.5 text-xs">
                <div className="min-w-0 flex-1">
                  <p className="font-semibold text-foreground">Website and phone</p>
                  <p className="truncate font-mono text-[11px] text-muted-foreground" title={reachLink}>
                    {reachHost || reachLink}
                  </p>
                </div>
                <div className="flex items-center gap-1">
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    className="h-7 rounded-full px-2.5 text-xs"
                    onClick={() => window.open(reachLink, '_blank', 'noopener,noreferrer')}
                  >
                    Open
                  </Button>
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    aria-label="Copy link"
                    className="h-7 rounded-full px-2 text-xs"
                    onClick={copyReachLink}
                  >
                    {copiedLink ? <Check className="h-3.5 w-3.5 text-emerald-500" aria-hidden="true" /> : <Copy className="h-3.5 w-3.5" aria-hidden="true" />}
                  </Button>
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    className="h-7 rounded-full px-2.5 text-xs"
                    onClick={() => setShowQr(v => !v)}
                  >
                    {showQr ? 'Hide QR' : 'QR'}
                  </Button>
                </div>
              </div>

              {showQr && (
                isServerMode && activeServer ? (
                  <RemoteControlPhoneQr
                    key={`server:${activeServer.id}`}
                    reachLink={reachLink}
                    targetProjectId=""
                    desktopConnectionId={activeServer.id}
                    returnToOverride="/"
                  />
                ) : (
                  <RemoteControlPhoneQr
                    key={`direct:${reachLink}`}
                    reachLink={reachLink}
                    targetProjectId=""
                    returnToOverride="/"
                    directRemote
                    onRedeemed={() => { void refreshStatus() }}
                  />
                )
              )}
            </div>
          )}

          {error && <p role="alert" className="text-[11.5px] text-destructive">{error}</p>}

          <div className="flex items-center justify-between gap-2 border-t border-border pt-2 text-[11.5px]">
            <span className="text-muted-foreground">
              {isServerMode ? (
                isDirectOn ? 'Permanent server · Direct tunnel also on' : 'Permanent server link'
              ) : (
                <>
                  {devicesCount} signed-in {devicesCount === 1 ? 'device' : 'devices'}
                  {hasDirectRemotePwaDevice(remote?.devices) && (
                    <>
                      {' · '}
                      <span className="font-medium text-emerald-600 dark:text-emerald-400">Home Screen app</span>
                    </>
                  )}
                </>
              )}
            </span>
            <button
              type="button"
              onClick={() => {
                setOpen(false)
                openWorkspaceSettings('connections', 'remote')
              }}
              className="font-medium text-primary hover:underline"
            >
              {isServerMode ? 'Settings →' : 'Change scope or devices →'}
            </button>
          </div>
        </div>
      )}
    </div>
  )
}
