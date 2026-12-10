import { useCallback, useEffect, useRef, useState } from 'react'
import { Smartphone } from 'lucide-react'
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
import { RemoteControlPhoneQr } from '../../products/work/RemoteControlPhoneQr'
import { DirectRemotePwaTip } from '../../products/work/DirectRemotePwaTip'
import { DIRECT_REMOTE_CHANGED_EVENT, notifyDirectRemoteChanged } from '../../products/work/useCrewPanel'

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
  const [remote, setRemote] = useState<DirectRemoteStatusResponse | null>(null)
  const [loadDenied, setLoadDenied] = useState(false)
  const [projects, setProjects] = useState<DirectRemoteProjectChoice[]>([])
  const [selectedMethod, setSelectedMethod] = useState<DirectRemoteMethod>('instant')
  const [domainUrl, setDomainUrl] = useState('')
  const [domainToken, setDomainToken] = useState('')
  const [showOptions, setShowOptions] = useState(false)
  const [manageProjectsOpen, setManageProjectsOpen] = useState(true)
  const [busy, setBusy] = useState(false)
  const [localError, setLocalError] = useState('')
  const ignoreOwnBroadcastRef = useRef(false)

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

  let statusTitle = `Only on ${macName}`
  let dotClass = 'bg-muted-foreground/60'
  if (isDirectOn) {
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
          <Switch
            aria-label="Full Mac app Remote Control"
            checked={isDirectOn || isDirectStarting}
            disabled={isStarting || isDirectRefused}
            onCheckedChange={checked => {
              if (checked) void startDirect(selectedMethod)
              else void stopDirect(false)
            }}
          />
        </div>

        <p className="text-xs text-muted-foreground">
          Open AgentWorks from your phone with one QR scan — no server needed while {labels.thisComputer} is awake.
        </p>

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
          hasServers={false}
          onStartDirect={method => { void startDirect(method) }}
          onStopDirect={() => { void stopDirect(false) }}
          onSelectTailscale={() => { setSelectedMethod('tailscale'); void startDirect('tailscale') }}
          onSwitchToServerMode={() => {}}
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
              reachLink={remote.url}
              targetProjectId=""
              returnToOverride="/"
              directRemote
              onRedeemed={() => { void refreshStatus() }}
            />
          </div>
        )}

        {localError && (
          <p role="alert" className="text-xs text-destructive">{localError}</p>
        )}
      </section>

      {devices.length > 0 && (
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
