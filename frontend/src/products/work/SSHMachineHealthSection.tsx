import { useEffect, useState } from 'react'
import { Check, Copy, Loader2, RefreshCw } from 'lucide-react'
import { getSSHMachineLogs, type SSHMachineHealth } from '../../services/desktopConnections'

export function formatBytesGB(bytes: number): string {
  if (!bytes || bytes <= 0) return '0 GB'
  const gb = bytes / (1024 * 1024 * 1024)
  return gb >= 10 ? `${Math.round(gb)} GB` : `${gb.toFixed(1)} GB`
}

export function formatUptimeShort(seconds: number): string {
  if (!seconds || seconds < 60) return '<1m'
  const days = Math.floor(seconds / 86400)
  const hours = Math.floor((seconds % 86400) / 3600)
  const mins = Math.floor((seconds % 3600) / 60)
  if (days > 0) return `${days}d ${hours}h`
  if (hours > 0) return `${hours}h ${mins}m`
  return `${mins}m`
}

function meterColor(pct: number): { text: string; bar: string } {
  if (pct >= 90) return { text: 'text-destructive', bar: 'bg-destructive' }
  if (pct >= 80) return { text: 'text-amber-700 dark:text-amber-300', bar: 'bg-amber-500' }
  return { text: 'text-foreground', bar: 'bg-emerald-500' }
}

/** Compact live CPU / Memory / Disk / Active chats strip shown on online SSH Settings rows (#6718); narrow stacks it for the right menu, without the service line. */
export function SSHMachineHealthMetrics({ health, narrow = false }: { health: SSHMachineHealth; narrow?: boolean }) {
  const memPct = health.mem_total_bytes > 0
    ? Math.min(100, Math.round((health.mem_used_bytes / health.mem_total_bytes) * 100))
    : 0
  const cpuTone = meterColor(health.cpu_percent)
  const memTone = meterColor(memPct)
  const diskTone = meterColor(health.disk_used_percent)

  return (
    <div
      data-testid="ssh-machine-health-metrics"
      className={narrow ? 'mt-1 grid gap-2.5' : 'mt-3 grid grid-cols-2 gap-2.5 rounded-lg border border-border bg-muted/50 px-3 py-2.5 sm:grid-cols-4'}
    >
      <div className="space-y-1">
        <div className="flex items-center justify-between text-[11px] text-muted-foreground">
          <span>CPU</span>
          <strong className={`font-semibold tabular-nums ${cpuTone.text}`}>{health.cpu_percent}%</strong>
        </div>
        <div className="h-1.5 overflow-hidden rounded-full bg-muted">
          <div className={`h-full rounded-full ${cpuTone.bar}`} style={{ width: `${Math.min(100, health.cpu_percent)}%` }} />
        </div>
      </div>

      <div className="space-y-1">
        <div className="flex items-center justify-between text-[11px] text-muted-foreground">
          <span>Memory</span>
          <strong className={`font-semibold tabular-nums ${memTone.text}`}>
            {formatBytesGB(health.mem_used_bytes)}/{formatBytesGB(health.mem_total_bytes)}
          </strong>
        </div>
        <div className="h-1.5 overflow-hidden rounded-full bg-muted">
          <div className={`h-full rounded-full ${memTone.bar}`} style={{ width: `${memPct}%` }} />
        </div>
      </div>

      <div className="space-y-1">
        <div className="flex items-center justify-between text-[11px] text-muted-foreground">
          <span>Disk</span>
          <strong className={`font-semibold tabular-nums ${diskTone.text}`}>
            {health.disk_used_percent}% ({formatBytesGB(health.disk_free_bytes)} free)
          </strong>
        </div>
        <div className="h-1.5 overflow-hidden rounded-full bg-muted">
          <div className={`h-full rounded-full ${diskTone.bar}`} style={{ width: `${Math.min(100, health.disk_used_percent)}%` }} />
        </div>
      </div>

      <div className="space-y-0.5">
        <div className="flex items-center justify-between text-[11px] text-muted-foreground">
          <span>Active chats</span>
          <strong className="font-semibold tabular-nums text-foreground">{health.active_chats} running</strong>
        </div>
        {!narrow && <p className="text-[11px] text-muted-foreground">
          {health.service_mgr || 'background'}{health.uptime_seconds > 0 ? ` · up ${formatUptimeShort(health.uptime_seconds)}` : ''}
        </p>}
      </div>
    </div>
  )
}

/** Inline redacted log tail viewer for an online SSH machine (#6718). */
export function SSHMachineLogsDrawer({ connectionId, machineName }: { connectionId: string; machineName: string }) {
  const [service, setService] = useState<'agent' | 'workspace' | 'vault'>('agent')
  const [text, setText] = useState('')
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [copied, setCopied] = useState(false)

  const load = (svc: 'agent' | 'workspace' | 'vault') => {
    setLoading(true)
    setError('')
    void getSSHMachineLogs(connectionId, svc, 120)
      .then(res => setText(res.text || ''))
      .catch(cause => setError(cause instanceof Error ? cause.message : `Could not load ${svc}.log from ${machineName}.`))
      .finally(() => setLoading(false))
  }

  useEffect(() => { load(service) }, [connectionId, service])

  const copyTail = async () => {
    try {
      await navigator.clipboard?.writeText(text)
      setCopied(true)
      window.setTimeout(() => setCopied(false), 1400)
    } catch {
      setCopied(false)
    }
  }

  return (
    <div data-testid="ssh-machine-logs-drawer" className="mt-3 border-t border-border pt-3 text-xs">
      <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
        <div role="tablist" aria-label="Machine log file" className="inline-flex gap-1 rounded-lg border border-border bg-muted/60 p-0.5">
          {(['agent', 'workspace', 'vault'] as const).map(svc => (
            <button
              key={svc}
              type="button"
              role="tab"
              aria-selected={service === svc}
              onClick={() => setService(svc)}
              className={`rounded-md px-2 py-0.5 text-[11px] font-medium ${service === svc ? 'bg-background text-foreground shadow-sm' : 'text-muted-foreground hover:text-foreground'}`}
            >
              {svc}.log
            </button>
          ))}
        </div>
        <div className="flex items-center gap-1.5">
          <button
            type="button"
            disabled={!text}
            onClick={() => void copyTail()}
            className="inline-flex items-center gap-1 rounded-md border border-border bg-background px-2 py-1 text-[11px] font-medium text-foreground hover:bg-muted disabled:opacity-50"
          >
            {copied ? <Check className="h-3 w-3 text-emerald-600 dark:text-emerald-400" /> : <Copy className="h-3 w-3" />}
            {copied ? 'Copied' : 'Copy tail'}
          </button>
          <button
            type="button"
            disabled={loading}
            onClick={() => load(service)}
            className="inline-flex items-center gap-1 rounded-md border border-border bg-background px-2 py-1 text-[11px] font-medium text-foreground hover:bg-muted disabled:opacity-50"
          >
            {loading ? <Loader2 className="h-3 w-3 animate-spin" /> : <RefreshCw className="h-3 w-3" />}
            Refresh
          </button>
        </div>
      </div>

      {error ? (
        <p role="alert" className="text-destructive">{error}</p>
      ) : (
        <pre className="m-0 max-h-48 overflow-auto whitespace-pre-wrap break-words rounded-lg border border-border bg-muted/50 px-3 py-2 font-mono text-[11px] text-foreground">
          {loading && !text ? `Loading ${service}.log from ${machineName}…` : text || `No entries in ${service}.log yet.`}
        </pre>
      )}
    </div>
  )
}
