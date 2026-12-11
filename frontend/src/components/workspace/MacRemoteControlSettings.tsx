import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Check, Cloud, Copy, Laptop, Smartphone } from 'lucide-react'
import {
  agentApi,
  directRemoteApi,
  type DirectRemoteMethod,
  type DirectRemoteScope,
  type DirectRemoteStatusResponse,
} from '../../services/api'
import { Button } from '../ui/Button'
import { Switch } from '../ui/Switch'
import { desktopLabels } from '../../utils/desktopPlatform'
import {
  DirectAllowedProjectsSection,
  DirectLinkRouteRow,
  DirectLocalStatusAlerts,
  DirectMethodPicker,
  DirectSignedInDevices,
  type DirectRemoteProjectChoice,
} from '../../products/work/DirectRemoteLocalSection'
import { RemoteServerRouteRow } from '../../products/work/DirectRemoteServerSection'
import { RemoteControlPhoneQr } from '../../products/work/RemoteControlPhoneQr'
import { DirectRemotePwaTip } from '../../products/work/DirectRemotePwaTip'
import { DIRECT_REMOTE_CHANGED_EVENT, notifyDirectRemoteChanged } from '../../products/work/useCrewPanel'
import { useConnectedWorkStore } from '../../stores/useConnectedWorkStore'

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

export default function MacRemoteControlSettings() {
  const labels = desktopLabels()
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
  const [projects, setProjects] = useState<DirectRemoteProjectChoice[]>([])
  const [selectedMethod, setSelectedMethod] = useState<DirectRemoteMethod>('instant')
  const [domainUrl, setDomainUrl] = useState('')
  const [domainToken, setDomainToken] = useState('')
  const [showOptions, setShowOptions] = useState(false)
  const [manageProjectsOpen, setManageProjectsOpen] = useState(true)
  const [busy, setBusy] = useState(false)
  const [localError, setLocalError] = useState('')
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
    try {
      const data = await directRemoteApi.getStatus()
      setRemote(data)
      setLoadDenied(false)
      setSelectedMethod(prev => (data.status === 'on' || prev === 'instant' ? data.method : prev))
      if (data.domain_url) setDomainUrl(prev => prev || data.domain_url || '')
    } catch {
      setLoadDenied(true)
    }
  }, [])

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
    let active = true
    void agentApi.listOwnSharedProjects('work').then(res => {
      if (!active) return
      const rows = (res?.projects ?? [])
        .filter(p => Boolean(p?.id))
        .map(p => ({ id: p.id, title: (p.title || '').trim() || p.id }))
        .sort((a, b) => a.title.localeCompare(b.title))
      setProjects(rows)
    }).catch(() => {})
    return () => { active = false }
  }, [])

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
  // Default scope is all projects ("all") unless explicitly narrowed to "selected" (#6938).
  const scope: DirectRemoteScope = remote?.scope === 'selected' ? 'selected' : 'all'
  const allowedProjects = remote?.allowed_projects ?? []
  const devices = remote?.devices ?? []
  const macName = remote?.mac_name || labels.thisComputer
  const activeMethod: DirectRemoteMethod = isDirectOn && remote ? remote.method : selectedMethod
  const reachHost = remote?.host || hostOf(remote?.url)
  const isStarting = isDirectStarting || busy

  const startDirect = async (
    methodOverride?: DirectRemoteMethod,
    opts?: { domainUrl?: string; domainToken?: string; scope?: DirectRemoteScope },
  ) => {
    const method = methodOverride || selectedMethod
    const targetScope: DirectRemoteScope = opts?.scope ?? (remote?.scope === 'selected' ? 'selected' : 'all')
    setBusy(true)
    setLocalError('')
    setShowOptions(false)
    try {
      const res = await directRemoteApi.start({
        method,
        domain_url: method === 'domain' ? (opts?.domainUrl ?? domainUrl).trim() : undefined,
        domain_token: method === 'domain' && (opts?.domainToken ?? domainToken).trim() ? (opts?.domainToken ?? domainToken).trim() : undefined,
        auto_install: true,
        scope: targetScope,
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

  const stopDirect = async (clearProjects = false) => {
    setBusy(true)
    setLocalError('')
    try {
      const res = clearProjects ? await directRemoteApi.stop(undefined, true) : await directRemoteApi.stop()
      setRemote(res)
      broadcastChange()
    } catch (cause) {
      setLocalError(extractErrorMessage(cause, "Couldn't stop Remote Control. Try again."))
    } finally {
      setBusy(false)
    }
  }

  const setScope = async (nextScope: DirectRemoteScope) => {
    if (nextScope === scope) return
    setBusy(true)
    setLocalError('')
    try {
      const res = await directRemoteApi.setProjects({ scope: nextScope })
      setRemote(res)
      broadcastChange()
    } catch (cause) {
      setLocalError(extractErrorMessage(cause, 'Could not update Remote Control scope. Try again.'))
    } finally {
      setBusy(false)
    }
  }

  const toggleProject = async (targetProjectId: string, allow: boolean) => {
    setBusy(true)
    setLocalError('')
    try {
      const res = await directRemoteApi.setProjects(
        allow ? { add_project_id: targetProjectId } : { remove_project_id: targetProjectId },
      )
      setRemote(res)
      broadcastChange()
    } catch (cause) {
      setLocalError(extractErrorMessage(cause, 'Could not update allowed projects. Try again.'))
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
      setLocalError(extractErrorMessage(cause, 'Could not sign out device.'))
    } finally {
      setBusy(false)
    }
  }

  const activeServer = hasServers
    ? (serverConnections.find(c => c.id === selectedServerId) || serverConnections[0])
    : undefined
  const isServerMode = hasServers && mode === 'server' && Boolean(activeServer)
  const activeServerUrl = activeServer?.server ? activeServer.server.replace(/\/+$/, '') : ''
  const activeServerHost = hostOf(activeServerUrl) || activeServer?.name || ''

  const copyServerLink = () => {
    if (!activeServerUrl) return
    void navigator.clipboard?.writeText(activeServerUrl).then(() => {
      setCopiedServerLink(true)
      window.setTimeout(() => setCopiedServerLink(false), 1800)
    }).catch(() => {})
  }

  let statusTitle = `Only on ${macName}`
  let dotClass = 'bg-muted-foreground/60'
  if (isServerMode) {
    statusTitle = `Online · ${activeServerHost}`
    dotClass = 'bg-emerald-500 ring-2 ring-emerald-500/20'
  } else if (isDirectOn) {
    statusTitle = `Online · ${macName}`
    dotClass = 'bg-emerald-500 ring-2 ring-emerald-500/20'
  } else if (directStatus === 'installing') {
    statusTitle = 'Installing helper…'
    dotClass = 'bg-amber-500 ring-2 ring-amber-500/20 animate-pulse'
  } else if (isStarting) {
    statusTitle = 'Connecting…'
    dotClass = 'bg-amber-500 ring-2 ring-amber-500/20 animate-pulse'
  } else if (isDirectRefused) {
    statusTitle = 'Remote Control disabled'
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
          {!isServerMode && (
            <Switch
              aria-label="Full Mac app Remote Control"
              checked={isDirectOn || isDirectStarting}
              disabled={isStarting || isDirectRefused}
              onCheckedChange={checked => {
                if (checked) void startDirect(selectedMethod)
                else void stopDirect(false)
              }}
            />
          )}
        </div>

        <p className="text-xs text-muted-foreground">
          {isServerMode
            ? `Use your signed-in server (${activeServerHost}) as your permanent phone & Home Screen app link. Switch to Just ${labels.thisComputer} to reach local-only projects directly.`
            : `Open AgentWorks from your phone with one QR scan — no server needed while ${labels.thisComputer} is awake.`}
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

            {activeServerUrl && (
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
                      {copiedServerLink ? <Check className="h-3.5 w-3.5 text-emerald-500" aria-hidden="true" /> : <Copy className="h-3.5 w-3.5" aria-hidden="true" />}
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
            {!isDirectRefused && (
              <div role="radiogroup" aria-label="Phone access scope" className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                <button
                  type="button"
                  role="radio"
                  aria-checked={scope === 'all'}
                  disabled={busy}
                  onClick={() => { void setScope('all') }}
                  className={`flex flex-col gap-1 rounded-xl border p-3 text-left transition-colors ${
                    scope === 'all'
                      ? 'border-primary bg-primary/10 text-foreground'
                      : 'border-border bg-muted/25 text-foreground hover:bg-muted/50'
                  }`}
                >
                  <span className="flex items-center justify-between gap-2 text-xs font-semibold">
                    <span>Full {labels.platform === 'darwin' ? 'Mac' : 'desktop'} app</span>
                    <span className={`rounded-full px-2 py-0.5 text-[10px] font-medium ${
                      scope === 'all' ? 'bg-emerald-500/15 text-emerald-700 dark:text-emerald-300' : 'bg-muted text-muted-foreground'
                    }`}>
                      {projects.length > 0 ? `All ${projects.length} projects` : 'All projects'}
                    </span>
                  </span>
                  <span className="text-[11.5px] text-muted-foreground">
                    Every local project and Needs-you home opens on your phone.
                  </span>
                </button>

                <button
                  type="button"
                  role="radio"
                  aria-checked={scope === 'selected'}
                  disabled={busy}
                  onClick={() => { void setScope('selected') }}
                  className={`flex flex-col gap-1 rounded-xl border p-3 text-left transition-colors ${
                    scope === 'selected'
                      ? 'border-primary bg-primary/10 text-foreground'
                      : 'border-border bg-muted/25 text-foreground hover:bg-muted/50'
                  }`}
                >
                  <span className="flex items-center justify-between gap-2 text-xs font-semibold">
                    <span>Selected projects only</span>
                    <span className="rounded-full bg-muted px-2 py-0.5 text-[10px] font-medium text-muted-foreground">
                      {allowedProjects.length} picked
                    </span>
                  </span>
                  <span className="text-[11.5px] text-muted-foreground">
                    Other local projects stay hidden and blocked on your phone.
                  </span>
                </button>
              </div>
            )}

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

            {!isDirectRefused && scope === 'selected' && (
              <DirectAllowedProjectsSection
                currentProjectId=""
                allowedIds={allowedProjects}
                projects={projects}
                manageOpen={manageProjectsOpen}
                busy={busy}
                onToggleManage={() => setManageProjectsOpen(v => !v)}
                onToggleProject={(id, nextAllowed) => { void toggleProject(id, nextAllowed) }}
                onStopAll={() => { void stopDirect(true) }}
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
              onStopDirect={() => { void stopDirect(false) }}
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

        {localError && (
          <p role="alert" className="text-xs text-destructive">{localError}</p>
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
