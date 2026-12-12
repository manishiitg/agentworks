import { useMemo } from 'react'
import { Laptop, Server } from 'lucide-react'
import type { DirectRemotePlace } from '../../services/api'
import { useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import { desktopLabels } from '../../utils/desktopPlatform'

export interface ResolvedRemotePlace {
  id: string
  name: string
  kind: 'local' | 'ssh'
  online: boolean
  projectCount: number
  relayedCount?: number
  serverSignedIn?: boolean
}

export function useResolvedRemotePlaces(backendPlaces?: DirectRemotePlace[]): ResolvedRemotePlace[] {
  const labels = desktopLabels()
  const connections = useConnectedWorkStore(state => state.connections)
  const inventory = useConnectedWorkStore(state => state.inventory)

  return useMemo(() => {
    if (backendPlaces && backendPlaces.length > 0) {
      return backendPlaces.map(place => ({
        id: place.id,
        name: place.kind === 'local' ? (place.name || labels.thisComputer) : (place.name || place.id),
        kind: place.kind === 'ssh' ? 'ssh' : 'local',
        online: place.online,
        projectCount: place.project_count,
        relayedCount: place.relayed_count,
        serverSignedIn: place.server_signed_in,
      }))
    }

    const localProjects = (inventory?.local?.projects ?? []).filter(p => p.kind === 'crew').length
    const out: ResolvedRemotePlace[] = [
      {
        id: 'local',
        name: labels.thisComputer,
        kind: 'local',
        online: true,
        projectCount: localProjects,
      },
    ]

    for (const conn of connections ?? []) {
      if (conn.kind !== 'ssh') continue
      const inv = inventory?.[conn.id]
      const count = (inv?.projects ?? []).filter(p => p.kind === 'crew').length
      const online = conn.ssh_state === 'online' || inv?.status === 'connected'
      out.push({
        id: conn.id,
        name: conn.name || conn.id,
        kind: 'ssh',
        online,
        projectCount: count,
      })
    }
    return out
  }, [backendPlaces, connections, inventory, labels.thisComputer])
}

export function formatRemoteScopeSummary(places: ResolvedRemotePlace[], computerLabel: string): string {
  const sshCount = places.filter(p => p.kind === 'ssh').length
  const totalProjects = places.reduce((sum, p) => sum + Math.max(0, p.projectCount), 0)
  const placePart = sshCount === 0
    ? computerLabel
    : `${computerLabel} and ${sshCount} ${sshCount === 1 ? 'machine' : 'machines'}`
  if (totalProjects <= 0) {
    return `${placePart} · All projects`
  }
  return `${placePart} · ${totalProjects} ${totalProjects === 1 ? 'project' : 'projects'}`
}

export interface RemoteControlScopeBarProps {
  places: ResolvedRemotePlace[]
  mode: 'server' | 'local'
  expandable?: boolean
  expanded?: boolean
  onToggleExpanded?: () => void
  onSignInMachine?: (machineId: string) => void
  signingInMachineId?: string
}

/**
 * One-line Mac-level Remote Control coverage summary + read-only places breakdown
 * (This Mac + connected SSH machines; no per-project or per-machine opt-out switches, #7423).
 */
export function RemoteControlScopeBar({
  places,
  mode,
  expandable = false,
  expanded = false,
  onToggleExpanded,
  onSignInMachine,
  signingInMachineId,
}: RemoteControlScopeBarProps) {
  const labels = desktopLabels()
  const computerLabel = labels.platform === 'darwin' ? 'This Mac' : 'This computer'
  const sshPlaces = places.filter(p => p.kind === 'ssh')
  const offlineCount = sshPlaces.filter(p => !p.online).length
  const needsSignInCount = mode === 'server'
    ? sshPlaces.filter(p => p.online && p.serverSignedIn === false).length
    : 0
  const summaryLine = formatRemoteScopeSummary(places, computerLabel)

  let subLine = 'Everything in your left menu · new projects & machines auto-included'
  if (needsSignInCount > 0) {
    subLine = `${needsSignInCount} ${needsSignInCount === 1 ? 'machine needs' : 'machines need'} server sign-in to sync`
  } else if (offlineCount > 0) {
    subLine = 'Offline machines reconnect automatically when back online'
  }

  const showPlacesList = expanded && places.length > 0

  return (
    <div className="space-y-2" data-testid="remote-control-scope">
      <div className="flex items-center gap-2 rounded-lg border border-border bg-muted/40 px-2.5 py-2 text-xs">
        <div className="min-w-0 flex-1">
          <p className="truncate font-semibold text-foreground" title={summaryLine}>
            {summaryLine}
          </p>
          <p className="text-[11px] text-muted-foreground">{subLine}</p>
        </div>
        {expandable && sshPlaces.length > 0 && onToggleExpanded && (
          <button
            type="button"
            onClick={onToggleExpanded}
            className="shrink-0 px-1 py-0.5 text-xs font-medium text-primary hover:underline"
          >
            {expanded ? 'Hide' : 'Details'}
          </button>
        )}
      </div>

      {showPlacesList && (
        <div
          className="overflow-hidden rounded-lg border border-border bg-background text-xs"
          data-testid="remote-control-places-list"
        >
          <div className="flex items-center justify-between gap-2 border-b border-border bg-muted/40 px-2.5 py-1.5 text-[11px] text-muted-foreground">
            <span className="font-semibold text-foreground">Included on your phone</span>
            <span>All automatic</span>
          </div>
          <div className="divide-y divide-border">
            {places.map(place => (
              <div key={place.id} className="flex items-center gap-2 px-2.5 py-2">
                {place.kind === 'local' ? (
                  <Laptop className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
                ) : (
                  <Server className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
                )}
                <span className="min-w-0 flex-1 truncate font-medium text-foreground" title={place.name}>
                  {place.kind === 'local' ? computerLabel : place.name}
                </span>
                {place.kind === 'ssh' && !place.online && (
                  <span className="shrink-0 rounded-full bg-warning/15 px-1.5 py-0.5 text-[10px] font-medium text-warning">
                    Offline
                  </span>
                )}
                {mode === 'server' && place.kind === 'ssh' && place.online && place.serverSignedIn === false && (
                  onSignInMachine ? (
                    <button
                      type="button"
                      disabled={signingInMachineId === place.id}
                      onClick={() => onSignInMachine(place.id)}
                      className="shrink-0 rounded-full bg-warning/15 px-2 py-0.5 text-[10px] font-medium text-warning hover:bg-warning/25 disabled:opacity-50"
                    >
                      {signingInMachineId === place.id ? 'Opening…' : 'Sign in'}
                    </button>
                  ) : (
                    <span className="shrink-0 rounded-full bg-warning/15 px-1.5 py-0.5 text-[10px] font-medium text-warning">
                      Sign in needed
                    </span>
                  )
                )}
                <span className="shrink-0 rounded-full bg-muted px-1.5 py-0.5 text-[10px] font-medium tabular-nums text-muted-foreground">
                  {place.projectCount} {place.projectCount === 1 ? 'project' : 'projects'}
                </span>
              </div>
            ))}
          </div>
        </div>
      )}
    </div>
  )
}
