import { useCallback, useEffect, useState } from 'react'
import { ChevronRight, Server } from 'lucide-react'
import { getSSHMachineHealth, type SSHMachineHealth } from '../../services/desktopConnections'
import { SSHMachineHealthMetrics } from './SSHMachineHealthSection'
import { MachineAIAccountsModal } from './MachineAITools'

const REFRESH_MS = 15_000
const button = 'rounded-md border border-border px-2 py-1 text-xs hover:bg-muted disabled:opacity-50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'

/** "CPU 12% · Mem 40% · Disk 63%", the closed row's short line. */
export function machineStateLine(health: SSHMachineHealth): string {
  const memory = health.mem_total_bytes > 0 ? Math.min(100, Math.round((health.mem_used_bytes / health.mem_total_bytes) * 100)) : 0
  return `CPU ${health.cpu_percent}% · Mem ${memory}% · Disk ${health.disk_used_percent}%`
}

/** The machine this chat runs on, after Context (owner, 9 Dec): its load in one line; open it for the meters and AI accounts. Logs and Restart are in Settings (owner, 10 Dec). */
export function MachineStateSection({ connectionId, machineName, enabled }: { connectionId: string; machineName: string; enabled: boolean }) {
  const [health, setHealth] = useState<SSHMachineHealth>()
  const [error, setError] = useState('')
  const [open, setOpen] = useState(false)
  const [accountsOpen, setAccountsOpen] = useState(false)

  const load = useCallback(async () => {
    try { setHealth(await getSSHMachineHealth(connectionId)); setError('') }
    catch (cause) { setError(cause instanceof Error ? cause.message : 'Could not read machine health.') }
  }, [connectionId])
  useEffect(() => {
    if (!enabled) return
    void load()
    const timer = window.setInterval(() => { if (!document.hidden) void load() }, REFRESH_MS)
    return () => window.clearInterval(timer)
  }, [enabled, load])

  const line = error ? 'Can’t reach it' : health ? machineStateLine(health) : 'Checking…'
  return <details open={open} onToggle={event => setOpen((event.target as HTMLDetailsElement).open)} data-testid="machine-state-section" className="group/machine mt-2 border-t border-border pt-2 first:mt-0 first:border-t-0 first:pt-0">
    <summary className="flex cursor-pointer list-none items-center gap-1.5 py-1 text-[11px] font-medium text-muted-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring [&::-webkit-details-marker]:hidden">
      <ChevronRight aria-hidden="true" className="h-3 w-3 shrink-0 transition-transform group-open/machine:rotate-90" />
      <Server aria-hidden="true" className="h-3 w-3 shrink-0" />
      <span className="max-w-[40%] truncate">{machineName}</span>
      <span title={line} className={`ml-auto min-w-0 truncate font-normal tabular-nums group-open/machine:hidden ${error ? 'text-warning' : ''}`}>{line}</span>
    </summary>
    {open && <div className="pb-1 pl-1.5 pr-1 text-xs">
      {error && <p role="status" className="pt-1 text-[11px] text-warning">{error}</p>}
      {health && !error && <SSHMachineHealthMetrics health={health} narrow />}
      <button type="button" className={`mt-2 ${button}`} onClick={() => setAccountsOpen(true)}>AI accounts</button>
      {accountsOpen && (
        <MachineAIAccountsModal
          server={{ id: connectionId, name: machineName, server: '', kind: 'ssh' }}
          onClose={() => setAccountsOpen(false)}
          onChanged={() => window.dispatchEvent(new Event('provider-connections-changed'))}
        />
      )}
    </div>}
  </details>
}
