import { useCallback, useEffect, useState } from 'react'
import { Cloud, Laptop, Lock, Server } from 'lucide-react'
import {
  agentApi,
  directRemoteApi,
  type DirectRemoteMethod,
  type DirectRemoteStatusResponse,
} from '../../services/api'
import { Button } from '../../components/ui/Button'
import { Switch } from '../../components/ui/Switch'
import { desktopLabels } from '../../utils/desktopPlatform'
import { openWorkspaceSettings } from '../../utils/workspaceSettingsNavigation'
import { AskButton, teamCard } from './TeamTab'
import {
  DirectAllowedProjectsSection,
  DirectLinkRouteRow,
  DirectLocalStatusAlerts,
  DirectMethodPicker,
  DirectSignedInDevices,
  directMethodLabel,
  type DirectRemoteProjectChoice,
} from './DirectRemoteLocalSection'
import {
  RemoteServerConnectBox,
  RemoteServerPicker,
  RemoteServerRouteRow,
  type RemoteServerBinding,
  type RemoteServerOption,
} from './DirectRemoteServerSection'
import { MachineServerPicker } from './MachineServerPicker'
import { DirectRemotePwaTip } from './DirectRemotePwaTip'
import { RemoteControlDetails, RemoteControlQrSection } from './DirectRemoteReachDetails'
import { notifyDirectRemoteChanged } from './useCrewPanel'

export type { RemoteServerBinding, RemoteServerOption }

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

export interface DirectRemoteControlCardProps {
  projectId: string
  /** When set (a connected Linux SSH machine), run Direct Remote Control on that machine instead of this Mac. */
  directConnectionId?: string
  /** Display name of the SSH machine when directConnectionId is set. */
  machineName?: string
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
 */
export function DirectRemoteControlCard({
  projectId,
  directConnectionId,
  machineName,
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
  const isSSHMachine = Boolean(directConnectionId)
  // An SSH machine lists its own server links (read from the machine), so Via server works for it too.
  const hasServers = connections.length > 0
  const isServerOn = Boolean(serverBinding)

  const [remote, setRemote] = useState<DirectRemoteStatusResponse | null>(null)
  const [mode, setMode] = useState<ConnectionMode>(() =>
    serverLocked || isServerOn || hasServers ? 'server' : 'local',
  )
  const [userPickedMode, setUserPickedMode] = useState(false)
  const [choosingServer, setChoosingServer] = useState(false)
  const [selectedServerId, setSelectedServerId] = useState<string>(
    () => serverBinding?.connectionId || connections[0]?.id || '',
  )
  const [selectedMethod, setSelectedMethod] = useState<DirectRemoteMethod>('instant')
  const [domainUrl, setDomainUrl] = useState('')
  const [domainToken, setDomainToken] = useState('')
  const [showOptions, setShowOptions] = useState(false)
  const [manageProjectsOpen, setManageProjectsOpen] = useState(false)
  const [localProjects, setLocalProjects] = useState<DirectRemoteProjectChoice[]>([])
  // Show the phone sign-in QR immediately when Remote Control is on (#5764).
  const [showQr, setShowQr] = useState(true)
  const [busy, setBusy] = useState(false)
  const [localError, setLocalError] = useState('')

  useEffect(() => {
    if (serverBinding?.connectionId) {
      setSelectedServerId(serverBinding.connectionId)
    } else if (!selectedServerId && connections[0]?.id) {
      setSelectedServerId(connections[0].id)
    }
  }, [connections, selectedServerId, serverBinding?.connectionId])

  useEffect(() => {
    if (serverLocked) {
      setMode('server')
      return
    }
    if (userPickedMode) return
    const directActive =
      remote?.status === 'starting' ||
      remote?.status === 'installing' ||
      (remote?.status === 'on' && (remote?.scope !== 'selected' || !Array.isArray(remote?.allowed_projects) || remote.allowed_projects.includes(projectId)))
    // A project's own server binding takes priority over the machine-wide direct tunnel
    // so server-connected projects never default to another project's direct link (#6424).
    if (isServerOn) {
      setMode('server')
    } else if (directActive) {
      setMode('local')
    } else if (hasServers) {
      setMode('server')
    } else {
      setMode('local')
    }
  }, [hasServers, isServerOn, projectId, remote?.allowed_projects, remote?.status, serverLocked, userPickedMode])

  const refreshStatus = useCallback(async () => {
    try {
      const data = await directRemoteApi.getStatus(directConnectionId)
      setRemote(data)
      setSelectedMethod(prev => (data.status === 'on' || prev === 'instant' ? data.method : prev))
      if (data.domain_url) {
        setDomainUrl(prev => prev || data.domain_url || '')
      }
    } catch {
      // Keep last known state on transient poll errors.
    }
  }, [directConnectionId])

  // Fetch initial direct-remote status once on mount (or when switching target machine).
  useEffect(() => {
    let active = true
    setRemote(null)
    const load = async () => {
      try {
        const data = await directRemoteApi.getStatus(directConnectionId)
        if (!active) return
        setRemote(data)
        setSelectedMethod(data.method || 'instant')
        if (data.domain_url) setDomainUrl(data.domain_url)
      } catch {
        // Older backend without /api/direct-remote/status: stay quiet until user starts Direct.
      }
    }
    void load()
    return () => { active = false }
  }, [directConnectionId])

  // Poll status every 5s only while the direct tunnel is installing, starting, or on (#5808).
  const shouldPollStatus = remote?.status === 'starting' || remote?.status === 'installing' || remote?.status === 'on'
  useEffect(() => {
    if (!shouldPollStatus) return
    const timer = window.setInterval(() => {
      if (!document.hidden) void refreshStatus()
    }, 5000)
    return () => window.clearInterval(timer)
  }, [shouldPollStatus, refreshStatus])

  // Load projects on this machine when Direct Remote Control has per-project selection active.
  const hasAllowedProjectsField = Array.isArray(remote?.allowed_projects)
  const shouldLoadProjects = hasAllowedProjectsField && (remote?.status === 'on' || (remote?.allowed_projects?.length ?? 0) > 0 || manageProjectsOpen)
  useEffect(() => {
    if (!shouldLoadProjects) return
    let active = true
    void agentApi.listOwnSharedProjects('work', directConnectionId).then(res => {
      if (!active) return
      const rows = (res?.projects ?? [])
        .filter(p => Boolean(p?.id))
        .map(p => ({ id: p.id, title: (p.title || '').trim() || p.id }))
        .sort((a, b) => a.title.localeCompare(b.title))
      setLocalProjects(rows)
    }).catch(() => {
      // Fall back gracefully to showing allowed IDs if list fails.
    })
    return () => { active = false }
  }, [directConnectionId, shouldLoadProjects])

  const startDirect = async (methodOverride?: DirectRemoteMethod, opts?: { domainUrl?: string; domainToken?: string }) => {
    const method = methodOverride || selectedMethod
    setBusy(true)
    setLocalError('')
    setShowOptions(false)
    setRemote(prev => prev
      ? {
          ...prev,
          status: prev.helper_installed || method === 'tailscale' ? 'starting' : 'installing',
          method,
          url: undefined,
          host: undefined,
          error: '',
        }
      : {
          status: method === 'tailscale' ? 'starting' : 'installing',
          method,
          mac_name: machineName || labels.thisComputer,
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
        project_id: projectId,
      }, directConnectionId)
      setRemote(res)
      setSelectedMethod(res.method || method)
      if (res.status === 'on') {
        setShowQr(true)
        setDomainToken('')
        notifyDirectRemoteChanged()
      }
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
      const res = clearProjects
        ? await directRemoteApi.stop(directConnectionId, true)
        : await directRemoteApi.stop(directConnectionId)
      setRemote(res)
      if (clearProjects) setManageProjectsOpen(false)
      notifyDirectRemoteChanged()
    } catch (cause) {
      setLocalError(extractErrorMessage(cause, "Couldn't stop Remote Control. Try again."))
    } finally {
      setBusy(false)
    }
  }

  const updateProjectAllowance = async (targetProjectId: string, allow: boolean) => {
    setBusy(true)
    setLocalError('')
    try {
      const res = await directRemoteApi.setProjects(
        allow ? { add_project_id: targetProjectId } : { remove_project_id: targetProjectId },
        directConnectionId,
      )
      setRemote(res)
      if (allow && targetProjectId === projectId) {
        setShowQr(true)
      }
      notifyDirectRemoteChanged()
    } catch (cause) {
      setLocalError(extractErrorMessage(cause, 'Could not update allowed projects. Try again.'))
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
        const updated = Array.isArray(remote?.allowed_projects)
          ? await directRemoteApi.setProjects({ remove_project_id: projectId }, directConnectionId)
          : await directRemoteApi.stop(directConnectionId)
        setRemote(updated)
        notifyDirectRemoteChanged()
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
        ? await directRemoteApi.revokeDevice(sessionId, directConnectionId)
        : await directRemoteApi.revokeAllDevices(directConnectionId)
      setRemote(res)
    } catch (cause) {
      setLocalError(extractErrorMessage(cause, 'Could not sign out device.'))
    } finally {
      setBusy(false)
    }
  }

  const directStatus = remote?.status || 'off'
  const isDirectOn = directStatus === 'on'
  const isDirectStarting = directStatus === 'starting' || directStatus === 'installing'
  const isDirectRefused = directStatus === 'refused'
  const isFullMacScope = remote?.scope !== 'selected'
  const allowedProjects = remote?.allowed_projects ?? []
  const isProjectAllowed = isDirectOn && (isFullMacScope || !hasAllowedProjectsField || allowedProjects.includes(projectId))
  const otherAllowedCount = hasAllowedProjectsField && !isFullMacScope ? allowedProjects.filter(id => id !== projectId).length : 0
  const currentProjectTitle = localProjects.find(p => p.id === projectId)?.title || 'this project'
  const activeDirectMethod: DirectRemoteMethod = isDirectOn && remote ? remote.method : selectedMethod
  const devices = remote?.devices || []
  const macName = machineName || remote?.mac_name || labels.thisComputer
  const hostTitle = isSSHMachine ? (machineName || remote?.mac_name || 'SSH machine') : labels.ThisComputer
  const hostNoun = isSSHMachine ? macName : labels.thisComputer

  const isLocalMode = !serverLocked && !isServerOn && mode === 'local'
  const activeServer = connections.find(c => c.id === selectedServerId) || connections[0]
  const activeServerLabel = serverBinding?.host || serverBinding?.name || activeServer?.host || activeServer?.name || 'your server'

  const isCurrentModeOn = isLocalMode ? isProjectAllowed : isServerOn
  const isOtherModeOn = isLocalMode ? isServerOn : isProjectAllowed
  const isStarting = isLocalMode ? (isDirectStarting || busy) : serverBusy
  const anyOn = isProjectAllowed || isServerOn

  const reachLink = isLocalMode
    ? (isProjectAllowed && remote?.url ? `${remote.url}/projects/${encodeURIComponent(projectId)}` : '')
    : (serverBinding?.peerServer ? `${serverBinding.peerServer}/projects/${encodeURIComponent(serverBinding.peerProjectId)}` : '')
  const reachHost = isLocalMode ? (remote?.host || hostOf(remote?.url)) : (serverBinding?.host || hostOf(reachLink))

  let statusTitle = `Only on ${macName}`
  let dotClass = 'bg-muted-foreground/60'
  if (isCurrentModeOn) {
    statusTitle = isLocalMode ? `Online · ${macName}` : (serverStatusText || `Online · ${macName}`)
    dotClass = (isLocalMode || serverOnline || isServerOn) ? 'bg-emerald-500 ring-2 ring-emerald-500/20' : 'bg-muted-foreground/60'
  } else if (isOtherModeOn) {
    statusTitle = isServerOn ? `Online via ${activeServerLabel}` : `Online via ${directMethodLabel(activeDirectMethod, hostOf(remote?.url))}`
    dotClass = 'bg-emerald-500 ring-2 ring-emerald-500/20'
  } else if (isLocalMode && isDirectOn && !isProjectAllowed && otherAllowedCount > 0) {
    statusTitle = 'Off for this project'
  } else if (isLocalMode && directStatus === 'installing') {
    statusTitle = 'Installing helper…'
    dotClass = 'bg-amber-500 ring-2 ring-amber-500/20 animate-pulse'
  } else if (isStarting) {
    statusTitle = 'Connecting…'
    dotClass = 'bg-amber-500 ring-2 ring-amber-500/20 animate-pulse'
  } else if (isLocalMode && directStatus === 'needs_helper') {
    statusTitle = 'Helper needed'
  } else if (isLocalMode && directStatus === 'refused') {
    statusTitle = 'Direct link disabled'
  } else if (isLocalMode && directStatus === 'error') {
    statusTitle = `Offline · ${macName}`
  }

  let subtitle = isLocalMode
    ? (isSSHMachine
        ? `Runs directly on ${macName}. Opens a QR-only link — works from your phone even when ${labels.thisComputer} is off.`
        : `No server needed. Only projects you turn on appear on your phone while ${labels.thisComputer} is awake.`)
    : `Uses your server so this project stays reachable from your phone.`
  if (serverLocked && !isSSHMachine) {
    subtitle = `Team is on — stays connected through your Team server.`
  } else if (isStarting) {
    subtitle = isLocalMode
      ? (directStatus === 'installing'
          ? `Downloading Cloudflare’s free helper on ${hostNoun} once and verifying integrity…`
          : `Opening a private link to ${hostNoun} and waiting for it to be reachable…`)
      : `Connecting to ${activeServerLabel}…`
  } else if (isLocalMode && isDirectOn && !isProjectAllowed && otherAllowedCount > 0) {
    subtitle = `Direct link is running for ${otherAllowedCount} other ${otherAllowedCount === 1 ? 'project' : 'projects'}. Turn on to include ${currentProjectTitle} too.`
  }

  const handleTurnOnCurrent = () => {
    if (isLocalMode) {
      if (isDirectOn && hasAllowedProjectsField && !isProjectAllowed) {
        void updateProjectAllowance(projectId, true)
        return
      }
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
    if (isProjectAllowed) {
      void switchToServerFromDirect(targetId)
    } else {
      void onServerTurnOn?.(targetId)
      setShowQr(true)
    }
  }

  const handleSwitchToggle = (checked: boolean) => {
    if (!checked) {
      if (isProjectAllowed || isDirectStarting) {
        if (hasAllowedProjectsField && !isFullMacScope && !isDirectStarting) {
          void updateProjectAllowance(projectId, false)
        } else {
          void stopDirect()
        }
      } else if (isServerOn) {
        void onServerTurnOff?.()
      }
      return
    }
    handleTurnOnCurrent()
  }

  const switchDisabled = isStarting || (!anyOn && !isLocalMode && !hasServers) || (isLocalMode && isDirectRefused)
  const showPrimaryTurnOn = !anyOn && !isStarting && !showOptions && !(isLocalMode && (directStatus === 'needs_helper' || directStatus === 'error' || isDirectRefused)) && (isLocalMode || hasServers)
  const primaryTurnOnLabel = isLocalMode && isDirectOn && !isProjectAllowed && otherAllowedCount > 0
    ? `Include ${currentProjectTitle} on phone`
    : 'Turn on Remote Control'

  return (
    <section aria-label={hostTitle} className={teamCard}>
      <div className="flex items-center gap-2">
        {isSSHMachine && <Server aria-hidden="true" className="h-4 w-4 shrink-0 text-muted-foreground" />}
        <h3 className="flex-1 font-semibold">{hostTitle}</h3>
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

      {!serverLocked && !isServerOn && (!isSSHMachine || hasServers) && (
        <div role="group" aria-label="Connection mode" className="grid grid-cols-2 gap-1 rounded-lg border border-border bg-muted/40 p-0.5 text-xs">
          <button
            type="button"
            aria-pressed={isLocalMode}
            disabled={isStarting}
            onClick={() => { setMode('local'); setUserPickedMode(true); setShowOptions(false); setLocalError('') }}
            className={`flex items-center justify-center gap-1.5 rounded-md px-2.5 py-1.5 font-medium transition-colors ${
              isLocalMode ? 'bg-background text-foreground shadow-sm ring-1 ring-border' : 'text-muted-foreground hover:text-foreground'
            }`}
          >
            {isSSHMachine ? <Server aria-hidden="true" className="h-3.5 w-3.5" /> : <Laptop aria-hidden="true" className="h-3.5 w-3.5" />}
            <span>Just {isSSHMachine ? (machineName || 'this machine') : labels.thisComputer}</span>
          </button>
          <button
            type="button"
            aria-pressed={!isLocalMode}
            disabled={isStarting}
            onClick={() => { setMode('server'); setUserPickedMode(true); setShowOptions(false); setLocalError('') }}
            className={`flex items-center justify-center gap-1.5 rounded-md px-2.5 py-1.5 font-medium transition-colors ${
              !isLocalMode ? 'bg-background text-foreground shadow-sm ring-1 ring-border' : 'text-muted-foreground hover:text-foreground'
            }`}
          >
            <Cloud aria-hidden="true" className="h-3.5 w-3.5" />
            <span>Via server</span>
          </button>
        </div>
      )}

      {isLocalMode ? (
        <>
          {!isStarting && directStatus !== 'needs_helper' && !isDirectRefused && (
            <DirectLinkRouteRow
              isDirectOn={isDirectOn}
              reachHost={reachHost}
              activeMethod={activeDirectMethod}
              domainHost={hostOf(domainUrl)}
              showOptions={showOptions}
              onToggleOptions={() => setShowOptions(v => !v)}
            />
          )}
          {!isStarting && isFullMacScope && isDirectOn && !isDirectRefused && !isSSHMachine && (
            <div className="flex items-center justify-between gap-2 rounded-lg border border-border bg-muted/25 px-2.5 py-1.5 text-xs">
              <span className="min-w-0 flex-1 truncate text-muted-foreground">
                On phone: <span className="font-medium text-foreground">{labels.platform === 'darwin' ? 'Full Mac app' : 'Full desktop app'} (all projects)</span>
              </span>
              <button
                type="button"
                className="shrink-0 font-medium text-primary hover:underline"
                onClick={() => openWorkspaceSettings('connections', 'remote')}
              >
                Settings
              </button>
            </div>
          )}
          {!isStarting && !isFullMacScope && hasAllowedProjectsField && (isDirectOn || allowedProjects.length > 0) && !isDirectRefused && (
            <DirectAllowedProjectsSection
              currentProjectId={projectId}
              allowedIds={allowedProjects}
              projects={localProjects}
              manageOpen={manageProjectsOpen}
              busy={busy}
              onToggleManage={() => setManageProjectsOpen(v => !v)}
              onToggleProject={(id, nextAllowed) => { void updateProjectAllowance(id, nextAllowed) }}
              onStopAll={() => { void stopDirect(true) }}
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
            isOn={isProjectAllowed}
            method={activeDirectMethod}
            devices={devices}
            tailscaleAvailable={Boolean(remote?.tailscale_available)}
            busy={busy}
            onUseTailscale={() => { setSelectedMethod('tailscale'); void startDirect('tailscale') }}
            onChangeLink={() => setShowOptions(true)}
          />
        </>
      ) : (
        <>
          {!isStarting && hasServers && (
            <RemoteServerRouteRow
              activeServerLabel={activeServerLabel}
              canSwitchServer={!serverLocked && connections.length > 1}
              showOptions={showOptions}
              onToggleOptions={() => setShowOptions(v => !v)}
            />
          )}
          {!hasServers && !isSSHMachine && <RemoteServerConnectBox onConnected={onServerConnected} />}
          {showOptions && !serverLocked && connections.length > 1 && (
            <RemoteServerPicker
              connections={connections}
              selectedServerId={selectedServerId}
              onSelectServer={setSelectedServerId}
              serverBinding={serverBinding}
              isServerOn={isServerOn}
              isStarting={isStarting}
              onClose={() => setShowOptions(false)}
              onSwitchServer={id => { setShowOptions(false); void onServerTurnOn?.(id) }}
            />
          )}
        </>
      )}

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

      {showPrimaryTurnOn && (
        <Button type="button" className="h-9 w-full rounded-lg text-xs font-medium" onClick={handleTurnOnCurrent}>
          {primaryTurnOnLabel}
        </Button>
      )}

      {/* An SSH machine has one company server, picked from this Mac's servers; never typed here (owner, 8 Dec). */}
      {isSSHMachine && directConnectionId && !hasServers && !isServerOn && (
        choosingServer ? (
          <div className="space-y-2 rounded-lg border border-border bg-muted/25 p-3">
            <p className="text-xs font-semibold text-foreground">Choose {macName}'s company server</p>
            <MachineServerPicker sshConnectionId={directConnectionId} machineName={macName} onLinked={onServerConnected} />
          </div>
        ) : (
          <p className="text-[12.5px] text-muted-foreground">
            {macName} has no company server yet, so Via server and Team aren't available.{' '}
            <button type="button" className="text-primary hover:underline" onClick={() => setChoosingServer(true)}>Choose server</button>
          </p>
        )
      )}

      {isCurrentModeOn && reachLink && (
        <RemoteControlQrSection
          projectId={projectId}
          reachLink={reachLink}
          reachHost={reachHost}
          isLocalMode={isLocalMode}
          directConnectionId={directConnectionId}
          serverBinding={serverBinding}
          showQr={showQr}
          onToggleQr={() => setShowQr(v => !v)}
          onDirectRedeemed={() => { void refreshStatus() }}
        />
      )}

      {isLocalMode && isDirectOn && (
        <DirectSignedInDevices
          devices={devices}
          busy={busy}
          onRevokeDevice={sessionId => { void revokeDevice(sessionId) }}
        />
      )}

      <RemoteControlDetails
        isLocalMode={isLocalMode}
        isSSHMachine={isSSHMachine}
        activeDirectMethod={activeDirectMethod}
        thisComputerLabel={hostNoun}
        serverReach={serverReach}
        serverKept={serverKept}
        hasServerCopies={hasServerCopies}
        onOpenTeam={onOpenTeam}
      />

      {(localError || serverError) && (
        <p role="alert" className="text-xs text-amber-600 dark:text-amber-400">{localError || serverError}</p>
      )}
    </section>
  )
}
