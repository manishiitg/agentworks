import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Check, Cloud, Copy, Laptop, Smartphone } from 'lucide-react'
import {
  directRemoteApi,
  type DirectRemoteMethod,
  type DirectRemoteStatusResponse,
} from '../../services/api'
import { startSSHServerSignIn } from '../../services/desktopConnections'
import { Button } from '../ui/Button'
import { Switch } from '../ui/Switch'
import { desktopLabels } from '../../utils/desktopPlatform'
import {
  DirectLinkRouteRow,
  DirectLocalStatusAlerts,
  DirectMethodPicker,
  DirectSignedInDevices,
} from '../../products/work/DirectRemoteLocalSection'
import { RemoteServerRouteRow } from '../../products/work/DirectRemoteServerSection'
import { RemoteControlPhoneQr } from '../../products/work/RemoteControlPhoneQr'
import { DirectRemotePwaTip } from '../../products/work/DirectRemotePwaTip'
import { DIRECT_REMOTE_CHANGED_EVENT, notifyDirectRemoteChanged } from '../../products/work/useCrewPanel'
import { useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import {
  formatRemoteScopeSummary,
  RemoteControlScopeBar,
  useResolvedRemotePlaces,
} from './RemoteControlScopeBar'

function hostOf(rawUrl?: string): string {
  if (!rawUrl) return ''
  try { return new URL(rawUrl).host } catch { return '' }
}

function extractErrorMessage(cause: unknown, fallback: string): string {
  const data = (cause as { response?: { data?: { error?: string; server_relay_error?: string } | string } } | null | undefined)?.response?.data
  if (typeof data === 'object' && data) {
    if (typeof data.server_relay_error === 'string' && data.server_relay_error.trim()) return data.server_relay_error.trim()
    if (typeof data.error === 'string' && data.error.trim()) return data.error.trim()
  }
  if (typeof data === 'string' && data.trim() && !data.trim().startsWith('<')) {
    return data.trim()
  }
  if (cause instanceof Error && cause.message) return cause.message
  return fallback
}

export default function MacRemoteControlSettings() {
  const labels = desktopLabels()
  const computerLabel = labels.platform === 'darwin' ? 'This Mac' : 'This computer'
  const allConnections = useConnectedWorkStore(state => state.connections)
  const serverConnections = useMemo(
    () => allConnections.filter(item => item.id !== 'local' && item.kind !== 'ssh' && Boolean(item.server)),
    [allConnections],
  )
  const hasServers = serverConnections.length > 0

  const [remote, setRemote] = useState<DirectRemoteStatusResponse | null>(null)
  const [loadDenied, setLoadDenied] = useState(false)
  const [mode, setMode] = useState<'server' | 'local'>(() => (hasServers ? 'server' : 'local'))
  const [userPickedMode, setUserPickedMode] = useState(false)
  const [selectedServerId, setSelectedServerId] = useState('')
  const [copiedServerLink, setCopiedServerLink] = useState(false)
  const [selectedMethod, setSelectedMethod] = useState<DirectRemoteMethod>('instant')
  const [domainUrl, setDomainUrl] = useState('')
  const [domainToken, setDomainToken] = useState('')
  const [showOptions, setShowOptions] = useState(false)
  const [busy, setBusy] = useState(false)
  const [signingInMachineId, setSigningInMachineId] = useState('')
  const [localError, setLocalError] = useState('')
  const ignoreOwnBroadcastRef = useRef(false)

  const resolvedPlaces = useResolvedRemotePlaces(remote?.places)

  useEffect(() => {
    if (!hasServers) {
      setMode('local')
      return
    }
    if (!userPickedMode) {
      setMode('server')
    }
    if (!selectedServerId || !serverConnections.some(c => c.id === selectedServerId)) {
      const preferred = remote?.server_connection_id && serverConnections.some(c => c.id === remote.server_connection_id)
        ? remote.server_connection_id
        : serverConnections[0]?.id || ''
      setSelectedServerId(preferred)
    }
  }, [hasServers, remote?.server_connection_id, selectedServerId, serverConnections, userPickedMode])

  const broadcastChange = useCallback(() => {
    ignoreOwnBroadcastRef.current = true
    notifyDirectRemoteChanged()
    ignoreOwnBroadcastRef.current = false
  }, [])

  const refreshStatus = useCallback(async (forceRefresh = false) => {
    try {
      const data = await directRemoteApi.getStatus(undefined, forceRefresh ? { refresh: true } : undefined)
      setRemote(data)
      setLoadDenied(false)
      setSelectedMethod(prev => (data.status === 'on' || prev === 'instant' ? data.method : prev))
      if (data.domain_url) setDomainUrl(prev => prev || data.domain_url || '')
    } catch {
      setLoadDenied(true)
    }
  }, [])

  useEffect(() => {
    void refreshStatus(true)
    const onChanged = () => {
      if (ignoreOwnBroadcastRef.current) return
      void refreshStatus()
    }
    window.addEventListener(DIRECT_REMOTE_CHANGED_EVENT, onChanged)
    return () => window.removeEventListener(DIRECT_REMOTE_CHANGED_EVENT, onChanged)
  }, [refreshStatus])

  const directStatus = remote?.status || 'off'
  const shouldPoll = directStatus === 'starting' || directStatus === 'installing' || directStatus === 'on'
  useEffect(() => {
    if (!shouldPoll) return
    const timer = window.setInterval(() => {
      if (!document.hidden) void refreshStatus()
    }, 5000)
    return () => window.clearInterval(timer)
  }, [shouldPoll, refreshStatus])

  if (loadDenied) {
    return (
      <div className="max-w-xl rounded-xl border border-border bg-card p-4 text-sm text-muted-foreground">
        Manage app-wide Remote Control directly on your {labels.thisComputer}.
      </div>
    )
  }

  const isDirectOn = directStatus === 'on'
  const isDirectStarting = directStatus === 'starting' || directStatus === 'installing'
  const isDirectRefused = directStatus === 'refused'
  const isServerRelayOn = Boolean(remote?.server_relay_enabled)
  const isServerSyncing = Boolean(remote?.server_relay_syncing)
  const devices = remote?.devices ?? []
  const macName = remote?.mac_name || labels.thisComputer
  const activeMethod: DirectRemoteMethod = isDirectOn && remote ? remote.method : selectedMethod
  const reachHost = remote?.host || hostOf(remote?.url)
  const summaryLine = formatRemoteScopeSummary(resolvedPlaces, computerLabel)

  const activeServer = hasServers
    ? (serverConnections.find(c => c.id === selectedServerId) || serverConnections[0])
    : undefined
  const isServerMode = hasServers && mode === 'server' && Boolean(activeServer)
  const activeServerUrl = activeServer?.server ? activeServer.server.replace(/\/+$/, '') : ''
  const activeServerHost = hostOf(activeServerUrl) || activeServer?.name || ''
  const isStarting = (isServerMode ? isServerSyncing : isDirectStarting) || busy

  const toggleServerRelay = async (enabled: boolean, connectionIdOverride?: string) => {
    const connId = connectionIdOverride || activeServer?.id
    if (enabled && !connId) return
    setBusy(true)
    setLocalError('')
    setShowOptions(false)
    try {
      const res = await directRemoteApi.setServerRelay({ enabled, connection_id: connId })
      setRemote(res)
      if (res.server_relay_error) setLocalError(res.server_relay_error)
      broadcastChange()
    } catch (cause) {
      setLocalError(extractErrorMessage(cause, "Couldn't update Remote Control. Try again."))
      await refreshStatus()
    } finally {
      setBusy(false)
    }
  }

  const startDirect = async (
    methodOverride?: DirectRemoteMethod,
    opts?: { domainUrl?: string; domainToken?: string },
  ) => {
    const method = methodOverride || selectedMethod
    setBusy(true)
    setLocalError('')
    setShowOptions(false)
    try {
      const res = await directRemoteApi.start({
        method,
        domain_url: method === 'domain' ? (opts?.domainUrl ?? domainUrl).trim() : undefined,
        domain_token: method === 'domain' && (opts?.domainToken ?? domainToken).trim() ? (opts?.domainToken ?? domainToken).trim() : undefined,
        auto_install: true,
        scope: 'all',
      })
      setRemote(res)
      setSelectedMethod(res.method || method)
      if (res.status === 'on') setDomainToken('')
      broadcastChange()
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
      broadcastChange()
    } catch (cause) {
      setLocalError(extractErrorMessage(cause, "Couldn't stop Remote Control. Try again."))
    } finally {
      setBusy(false)
    }
  }

  const revokeDevice = async (sessionId?: string) => {
    setBusy(true)
    setLocalError('')
    try {
      const res = sessionId
        ? await directRemoteApi.revokeDevice(sessionId)
        : await directRemoteApi.revokeAllDevices()
      setRemote(res)
      broadcastChange()
    } catch (cause) {
      setLocalError(extractErrorMessage(cause, "Couldn't sign out that device. Try again."))
    } finally {
      setBusy(false)
    }
  }

  const signInSSHMachine = async (machineId: string) => {
    if (!activeServerUrl) return
    setSigningInMachineId(machineId)
    setLocalError('')
    try {
      const res = await startSSHServerSignIn(machineId, activeServerUrl)
      if (res?.url) window.open(res.url, '_blank', 'noopener,noreferrer')
    } catch (cause) {
      setLocalError(extractErrorMessage(cause, "Couldn't open server sign-in for that machine."))
    } finally {
      setSigningInMachineId('')
    }
  }

  const copyServerLink = () => {
    if (!activeServerUrl) return
    void navigator.clipboard?.writeText(activeServerUrl).then(() => {
      setCopiedServerLink(true)
      window.setTimeout(() => setCopiedServerLink(false), 1800)
    }).catch(() => {})
  }

  let statusTitle = `Remote Control · Off`
  let dotClass = 'bg-muted-foreground/60'
  if (isServerMode) {
    if (isServerSyncing || busy) {
      statusTitle = 'Syncing projects…'
      dotClass = 'bg-warning ring-2 ring-warning/20 animate-pulse'
    } else if (isServerRelayOn) {
      statusTitle = `Online · ${activeServerHost}`
      dotClass = 'bg-success ring-2 ring-success/20'
    } else {
      statusTitle = 'Remote Control · Off'
      dotClass = 'bg-muted-foreground/60'
    }
  } else if (isDirectOn) {
    statusTitle = `Online · ${macName}`
    dotClass = 'bg-success ring-2 ring-success/20'
  } else if (directStatus === 'installing') {
    statusTitle = 'Installing helper…'
    dotClass = 'bg-warning ring-2 ring-warning/20 animate-pulse'
  } else if (isStarting) {
    statusTitle = 'Connecting…'
    dotClass = 'bg-warning ring-2 ring-warning/20 animate-pulse'
  } else if (isDirectRefused) {
    statusTitle = 'Direct link disabled'
    dotClass = 'bg-warning ring-2 ring-warning/20'
  } else if (directStatus === 'needs_helper') {
    statusTitle = 'Helper needed'
  } else if (directStatus === 'error') {
    statusTitle = `Offline · ${macName}`
  }

  return (
    <div className="max-w-2xl space-y-5" data-testid="mac-remote-control-settings">
      <section className="space-y-4 rounded-xl border border-border bg-card p-5 text-sm">
        <div className="flex items-center gap-2.5">
          <span aria-hidden="true" className={`h-2.5 w-2.5 shrink-0 rounded-full ${dotClass}`} />
          <span className="min-w-0 flex-1 truncate text-base font-semibold text-foreground">{statusTitle}</span>
          <Switch
            aria-label="Full Mac app Remote Control"
            checked={isServerMode ? isServerRelayOn : (isDirectOn || isDirectStarting)}
            disabled={isStarting || (!isServerMode && isDirectRefused)}
            onCheckedChange={checked => {
              if (isServerMode) void toggleServerRelay(checked)
              else if (checked) void startDirect(selectedMethod)
              else void stopDirect()
            }}
          />
        </div>

        <p className="text-xs text-muted-foreground">
          {isServerMode
            ? (isServerRelayOn
                ? `Every project in your left menu syncs via ${activeServerHost}. Private projects stay visible only to you unless shared with a Team.`
                : `Turn on once to reach ${summaryLine} from your phone via ${activeServerHost} while ${labels.thisComputer} is awake.`)
            : `Open AgentWorks from your phone with one QR scan — covers ${summaryLine} while ${labels.thisComputer} is awake.`}
        </p>

        {hasServers && (
          <div role="group" aria-label="Connection mode" className="grid grid-cols-2 gap-1 rounded-lg border border-border bg-muted/40 p-0.5 text-xs">
            <button
              type="button"
              aria-pressed={isServerMode}
              disabled={isStarting}
              onClick={() => { setMode('server'); setUserPickedMode(true); setShowOptions(false); setLocalError('') }}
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
              onClick={() => { setMode('local'); setUserPickedMode(true); setShowOptions(false); setLocalError('') }}
              className={`flex items-center justify-center gap-1.5 rounded-md px-2.5 py-1.5 font-medium transition-colors ${
                !isServerMode ? 'bg-background text-foreground shadow-sm ring-1 ring-border' : 'text-muted-foreground hover:text-foreground'
              }`}
            >
              <Laptop aria-hidden="true" className="h-3.5 w-3.5" />
              <span>Just {labels.thisComputer}</span>
            </button>
          </div>
        )}

        {(isServerMode || !isDirectRefused) && (
          <RemoteControlScopeBar
            places={resolvedPlaces}
            mode={isServerMode ? 'server' : 'local'}
            expanded
            onSignInMachine={isServerMode ? (id => { void signInSSHMachine(id) }) : undefined}
            signingInMachineId={signingInMachineId}
          />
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
                        if (isServerRelayOn && item.id !== activeServer.id) {
                          void toggleServerRelay(true, item.id)
                        }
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

            {!isServerRelayOn && !isStarting && (
              <Button
                type="button"
                className="h-9 w-full rounded-lg text-xs font-medium"
                onClick={() => { void toggleServerRelay(true) }}
              >
                <Smartphone className="mr-1.5 h-3.5 w-3.5" aria-hidden="true" />
                Turn on Remote Control
              </Button>
            )}

            {isServerRelayOn && activeServerUrl && (
              <div className="space-y-3 border-t border-border pt-4">
                <div className="flex flex-wrap items-center gap-2 text-xs">
                  <div className="min-w-0 flex-1">
                    <p className="font-semibold text-foreground">Website and phone</p>
                    <p className="truncate font-mono text-[11px] text-muted-foreground" title={activeServerUrl}>
                      {activeServerHost}
                    </p>
                  </div>
                  <div className="flex items-center gap-1.5">
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      className="h-7 rounded-full px-3 text-xs"
                      onClick={() => window.open(activeServerUrl, '_blank', 'noopener,noreferrer')}
                    >
                      Open
                    </Button>
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      aria-label="Copy link"
                      className="h-7 rounded-full px-2.5 text-xs"
                      onClick={copyServerLink}
                    >
                      {copiedServerLink ? <Check className="h-3.5 w-3.5 text-success" aria-hidden="true" /> : <Copy className="h-3.5 w-3.5" aria-hidden="true" />}
                    </Button>
                  </div>
                </div>
                <RemoteControlPhoneQr
                  key={`server:${activeServer.id}`}
                  reachLink={activeServerUrl}
                  targetProjectId=""
                  desktopConnectionId={activeServer.id}
                  returnToOverride="/"
                />
              </div>
            )}
          </>
        ) : (
          <>
            {!isStarting && directStatus !== 'needs_helper' && !isDirectRefused && (
              <DirectLinkRouteRow
                isDirectOn={isDirectOn}
                reachHost={reachHost}
                activeMethod={activeMethod}
                domainHost={hostOf(domainUrl)}
                showOptions={showOptions}
                onToggleOptions={() => setShowOptions(v => !v)}
              />
            )}

            {showOptions && !isDirectRefused && (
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
              onSwitchToServerMode={() => { setMode('server'); setUserPickedMode(true) }}
            />

            <DirectRemotePwaTip
              isOn={isDirectOn}
              method={activeMethod}
              devices={devices}
              tailscaleAvailable={Boolean(remote?.tailscale_available)}
              busy={busy}
              onUseTailscale={() => { setSelectedMethod('tailscale'); void startDirect('tailscale') }}
              onChangeLink={() => setShowOptions(true)}
            />

            {!isDirectOn && !isStarting && !showOptions && !isDirectRefused && directStatus !== 'needs_helper' && directStatus !== 'error' && (
              <Button type="button" className="h-9 w-full rounded-lg text-xs font-medium" onClick={() => { void startDirect(selectedMethod) }}>
                <Smartphone className="mr-1.5 h-3.5 w-3.5" aria-hidden="true" />
                Turn on Remote Control
              </Button>
            )}

            {isDirectOn && remote?.url && (
              <div className="border-t border-border pt-4">
                <RemoteControlPhoneQr
                  key={`direct:${remote.url}`}
                  reachLink={remote.url}
                  targetProjectId=""
                  returnToOverride="/"
                  directRemote
                  onRedeemed={() => { void refreshStatus() }}
                />
              </div>
            )}
          </>
        )}

        {(localError || (isServerMode && remote?.server_relay_error)) && (
          <p role="alert" className="text-xs text-destructive">
            {localError || remote?.server_relay_error}
          </p>
        )}
      </section>

      {!isServerMode && devices.length > 0 && (
        <section className="rounded-xl border border-border bg-card p-5 text-sm">
          <DirectSignedInDevices
            devices={devices}
            busy={busy}
            onRevokeDevice={sessionId => { void revokeDevice(sessionId) }}
          />
        </section>
      )}
    </div>
  )
}
