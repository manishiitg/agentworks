import { useState } from 'react'
import { Loader2, Plus, RefreshCw, Server } from 'lucide-react'
import type { SSHPreviewPort } from '../../services/desktopConnections'

/**
 * Detected dev-server ports strip rendered in the Preview tab for SSH projects (#6716).
 * Selecting a port opens a Mac-loopback forwarder over the existing private SSH Unix tunnel.
 */
export function SSHPreviewPortsBar({
  machineName,
  online,
  ports,
  activeRemotePort,
  loading,
  forwardingPort,
  onSelectPort,
  onRefresh,
}: {
  machineName: string
  online: boolean
  ports: SSHPreviewPort[]
  activeRemotePort: number | null
  loading: boolean
  forwardingPort: number | null
  onSelectPort: (port: number) => void
  onRefresh: () => void
}) {
  const [adding, setAdding] = useState(false)
  const [customDraft, setCustomDraft] = useState('')

  const submitCustom = () => {
    const parsed = Number(customDraft.trim())
    if (Number.isInteger(parsed) && parsed >= 1 && parsed <= 65535) {
      onSelectPort(parsed)
      setAdding(false)
      setCustomDraft('')
    }
  }

  return (
    <div
      data-testid="ssh-preview-ports-bar"
      className="flex flex-wrap items-center gap-1.5 border-b border-border bg-background px-3 py-1.5 text-xs"
    >
      <span className="inline-flex items-center gap-1.5 text-[11px] font-medium text-muted-foreground">
        <Server className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
        <span>Listening on {machineName}:</span>
      </span>

      {ports.map(entry => {
        const active = entry.port === activeRemotePort
        const busy = forwardingPort === entry.port
        return (
          <button
            key={entry.port}
            type="button"
            disabled={!online || forwardingPort !== null}
            onClick={() => onSelectPort(entry.port)}
            className={`inline-flex items-center gap-1.5 rounded-full border px-2.5 py-0.5 text-[11px] font-medium transition-colors disabled:opacity-50 ${
              active
                ? 'border-primary/50 bg-primary/10 text-primary'
                : 'border-border bg-muted/60 text-foreground hover:border-primary/40 hover:bg-muted'
            }`}
          >
            {busy ? (
              <Loader2 className="h-2.5 w-2.5 animate-spin" aria-hidden="true" />
            ) : (
              <span className="h-1.5 w-1.5 rounded-full bg-emerald-500" aria-hidden="true" />
            )}
            <span>:{entry.port}</span>
            {entry.process && <span className="font-normal text-muted-foreground">{entry.process}</span>}
          </button>
        )
      })}

      {ports.length === 0 && !loading && (
        <span className="text-[11px] text-muted-foreground">
          {online ? 'No dev servers detected yet' : `${machineName} is offline`}
        </span>
      )}

      {adding ? (
        <span className="inline-flex items-center gap-1">
          <input
            type="text"
            aria-label="Remote port number"
            value={customDraft}
            onChange={e => setCustomDraft(e.target.value.replace(/[^0-9]/g, ''))}
            onKeyDown={e => {
              if (e.key === 'Enter') { e.preventDefault(); submitCustom() }
              if (e.key === 'Escape') { setAdding(false); setCustomDraft('') }
            }}
            placeholder="e.g. 5173"
            autoFocus
            className="h-6 w-20 rounded-md border border-border bg-background px-2 font-mono text-[11px] text-foreground outline-none focus-visible:ring-2 focus-visible:ring-ring"
          />
          <button
            type="button"
            onClick={submitCustom}
            disabled={!customDraft.trim() || !online}
            className="h-6 rounded-md bg-primary px-2 text-[11px] font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
          >
            Open
          </button>
          <button
            type="button"
            onClick={() => { setAdding(false); setCustomDraft('') }}
            className="h-6 rounded-md border border-border bg-background px-2 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground"
          >
            Cancel
          </button>
        </span>
      ) : (
        <button
          type="button"
          disabled={!online}
          onClick={() => setAdding(true)}
          className="inline-flex items-center gap-1 rounded-full border border-border bg-background px-2 py-0.5 text-[11px] font-medium text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"
        >
          <Plus className="h-3 w-3" aria-hidden="true" />
          Port
        </button>
      )}

      <span className="ml-auto inline-flex items-center gap-1.5">
        <span className="hidden rounded-full border border-emerald-500/30 bg-emerald-500/10 px-2 py-0.5 text-[10px] font-medium text-emerald-700 sm:inline-flex dark:text-emerald-300">
          Via SSH · no open ports
        </span>
        <button
          type="button"
          disabled={loading || !online}
          onClick={onRefresh}
          title={`Scan ports on ${machineName}`}
          aria-label={`Scan ports on ${machineName}`}
          className="inline-flex h-6 w-6 items-center justify-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"
        >
          <RefreshCw className={`h-3 w-3 ${loading ? 'animate-spin' : ''}`} aria-hidden="true" />
        </button>
      </span>
    </div>
  )
}
