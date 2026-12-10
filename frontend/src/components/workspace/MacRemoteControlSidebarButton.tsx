import { useCallback, useEffect, useRef, useState } from 'react'
import { QrCode, Smartphone } from 'lucide-react'
import { directRemoteApi, type DirectRemoteStatusResponse } from '../../services/api'
import { isLocalDeployment } from '../../products/productSurfaceConfig'
import { openWorkspaceSettings } from '../../utils/workspaceSettingsNavigation'
import { RemoteControlPhoneQr } from '../../products/work/RemoteControlPhoneQr'
import { DIRECT_REMOTE_CHANGED_EVENT, notifyDirectRemoteChanged } from '../../products/work/useCrewPanel'
import { Switch } from '../ui/Switch'
import { Button } from '../ui/Button'
import { desktopLabels } from '../../utils/desktopPlatform'

/**
 * Compact inline QR icon button placed on the same footer row as the account
 * trigger in the local Mac app (#6929, #6938). Auto-hides on server deployments,
 * phone screens, or remote tunnel sessions where /api/direct-remote/status is forbidden.
 */
export function MacRemoteControlSidebarButton() {
  const local = isLocalDeployment()
  const labels = desktopLabels()
  const [remote, setRemote] = useState<DirectRemoteStatusResponse | null>(null)
  const [open, setOpen] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const rootRef = useRef<HTMLDivElement>(null)
  const ignoreOwnBroadcastRef = useRef(false)

  const refreshStatus = useCallback(async () => {
    if (!local) return
    if (typeof window !== 'undefined' && window.matchMedia?.('(max-width: 767px)').matches) return
    try {
      const data = await directRemoteApi.getStatus()
      if (data && typeof data.status === 'string') {
        setRemote(data)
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

  if (!local || !remote) return null

  const isOn = remote.status === 'on'
  const isStarting = remote.status === 'starting' || remote.status === 'installing' || busy
  const isRefused = remote.status === 'refused'
  // Default scope is all projects ("all") unless the user explicitly narrowed to "selected" (#6938).
  const isAll = remote.scope !== 'selected'
  const allowedCount = remote.allowed_projects?.length ?? 0
  const devicesCount = remote.devices?.length ?? 0

  const appScopeLabel = labels.platform === 'darwin' ? 'Full Mac app' : 'Full desktop app'
  const statusLabel = isRefused
    ? 'Remote Control · Disabled by policy'
    : isOn
      ? (isAll ? `Remote Control · On (${appScopeLabel})` : `Remote Control · On (${allowedCount} ${allowedCount === 1 ? 'project' : 'projects'})`)
      : isStarting
        ? 'Remote Control · Connecting…'
        : 'Remote Control · Off (click for phone QR)'

  const toggleRemote = async (nextOn: boolean) => {
    setBusy(true)
    setError('')
    try {
      const res = nextOn
        ? await directRemoteApi.start({
            method: remote.method || 'instant',
            auto_install: true,
            scope: remote.scope === 'selected' ? 'selected' : 'all',
          })
        : await directRemoteApi.stop()
      setRemote(res)
      ignoreOwnBroadcastRef.current = true
      notifyDirectRemoteChanged()
      ignoreOwnBroadcastRef.current = false
    } catch {
      setError(nextOn ? "Couldn't start Remote Control." : "Couldn't stop Remote Control.")
      await refreshStatus()
    } finally {
      setBusy(false)
    }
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
        {(isOn || isStarting) && (
          <span
            aria-hidden="true"
            data-remote-status={isOn ? 'on' : 'starting'}
            className={`absolute right-1.5 top-1.5 h-2 w-2 rounded-full ring-2 ring-background ${
              isOn ? 'bg-emerald-500' : 'bg-amber-500 animate-pulse'
            }`}
          />
        )}
      </button>

      {open && (
        <div
          role="dialog"
          aria-label="Remote Control quick QR"
          data-testid="sidebar-remote-control-popover"
          className="absolute bottom-full left-0 z-50 mb-2 w-80 max-w-[calc(100vw-2rem)] space-y-3 rounded-xl border border-border bg-surface-popover p-3.5 text-foreground shadow-2xl"
        >
          <div className="flex items-center gap-2">
            <span
              aria-hidden="true"
              className={`h-2 w-2 shrink-0 rounded-full ${
                isOn ? 'bg-emerald-500 ring-2 ring-emerald-500/20' : isStarting ? 'bg-amber-500 animate-pulse' : 'bg-muted-foreground/60'
              }`}
            />
            <span className="min-w-0 flex-1 truncate text-xs font-semibold">
              {isOn
                ? (isAll ? `${appScopeLabel} · Online` : 'Remote Control · Online')
                : isRefused
                  ? 'Remote Control disabled'
                  : 'Remote Control is off'}
            </span>
            <Switch
              aria-label="Toggle Remote Control"
              checked={isOn || remote.status === 'starting' || remote.status === 'installing'}
              disabled={isStarting || isRefused}
              onCheckedChange={checked => { void toggleRemote(checked) }}
            />
          </div>

          <p className="text-[11.5px] text-muted-foreground">
            {isRefused
              ? (remote.refusal_reason || 'Direct links are disabled by workspace policy.')
              : isOn
                ? (isAll
                    ? `All local projects and Needs-you home are reachable on your phone.`
                    : `${allowedCount} selected ${allowedCount === 1 ? 'project is' : 'projects are'} reachable on your phone.`)
                : `Turn on to pair your phone to ${labels.thisComputer} with one QR scan.`}
          </p>

          {!isRefused && !isOn && (
            <Button
              type="button"
              size="sm"
              className="h-8 w-full rounded-lg text-xs"
              disabled={isStarting}
              onClick={() => { void toggleRemote(true) }}
            >
              <Smartphone className="mr-1.5 h-3.5 w-3.5" aria-hidden="true" />
              {isStarting ? 'Connecting…' : `Turn on ${appScopeLabel} Remote Control`}
            </Button>
          )}

          {isOn && remote.url && (
            <RemoteControlPhoneQr
              reachLink={remote.url}
              targetProjectId=""
              returnToOverride="/"
              directRemote
              onRedeemed={() => { void refreshStatus() }}
            />
          )}

          {error && <p role="alert" className="text-[11.5px] text-destructive">{error}</p>}

          <div className="flex items-center justify-between gap-2 border-t border-border pt-2 text-[11.5px]">
            <span className="text-muted-foreground">
              {devicesCount} signed-in {devicesCount === 1 ? 'device' : 'devices'}
            </span>
            <button
              type="button"
              onClick={() => {
                setOpen(false)
                openWorkspaceSettings('connections', 'remote')
              }}
              className="font-medium text-primary hover:underline"
            >
              Change scope or devices →
            </button>
          </div>
        </div>
      )}
    </div>
  )
}
