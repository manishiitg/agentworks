import { Button } from '../../components/ui/Button'
import { ConnectServerForm } from '../../components/providers/ProvidersOverview'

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

interface RemoteServerRouteRowProps {
  activeServerLabel: string
  canSwitchServer: boolean
  showOptions: boolean
  onToggleOptions: () => void
}

export function RemoteServerRouteRow({
  activeServerLabel,
  canSwitchServer,
  showOptions,
  onToggleOptions,
}: RemoteServerRouteRowProps) {
  return (
    <div className="flex flex-wrap items-center gap-1.5 rounded-lg border border-border bg-muted/25 px-2.5 py-1.5 text-xs">
      <span className="text-muted-foreground">Server</span>
      <span className="min-w-0 flex-1 truncate font-medium text-foreground" title={activeServerLabel}>
        {activeServerLabel}
      </span>
      {canSwitchServer && (
        <button
          type="button"
          className="font-medium text-primary hover:underline"
          onClick={onToggleOptions}
        >
          {showOptions ? 'Hide' : 'Change'}
        </button>
      )}
    </div>
  )
}

interface RemoteServerPickerProps {
  connections: RemoteServerOption[]
  selectedServerId: string
  onSelectServer: (id: string) => void
  serverBinding: RemoteServerBinding | null
  isServerOn: boolean
  isStarting: boolean
  onClose: () => void
  onSwitchServer: (connectionId: string) => void
}

export function RemoteServerPicker({
  connections,
  selectedServerId,
  onSelectServer,
  serverBinding,
  isServerOn,
  isStarting,
  onClose,
  onSwitchServer,
}: RemoteServerPickerProps) {
  return (
    <div role="radiogroup" aria-label="Choose server" className="space-y-1.5">
      {connections.map(item => {
        const selected = (selectedServerId || connections[0]?.id) === item.id
        return (
          <button
            key={item.id}
            type="button"
            role="radio"
            aria-checked={selected}
            onClick={() => onSelectServer(item.id)}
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
        <Button type="button" size="sm" variant="outline" className="h-7 rounded-full px-3 text-xs" onClick={onClose}>
          Done
        </Button>
        {isServerOn && selectedServerId && selectedServerId !== serverBinding?.connectionId && (
          <Button
            type="button"
            size="sm"
            className="h-7 rounded-full px-3 text-xs"
            disabled={isStarting}
            onClick={() => onSwitchServer(selectedServerId)}
          >
            Switch server
          </Button>
        )}
      </div>
    </div>
  )
}

export function RemoteServerConnectBox({ onConnected, sshConnectionId, machineName }: { onConnected: () => void; sshConnectionId?: string; machineName?: string }) {
  return (
    <div className="space-y-2.5 rounded-lg border border-border bg-muted/25 p-3">
      <p className="text-xs text-muted-foreground">
        Sign in to your company or Team server to connect this way.
      </p>
      <ConnectServerForm onConnected={onConnected} sshConnectionId={sshConnectionId} machineName={machineName} />
    </div>
  )
}
