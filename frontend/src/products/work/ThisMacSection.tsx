import { useCallback, useEffect, useState } from 'react'
import { ChevronRight, Laptop } from 'lucide-react'
import { getThisMacResources, type ThisMacResources } from '../../services/desktopConnections'
import { SSHMachineHealthMetrics, formatBytesGB } from './SSHMachineHealthSection'
import { machineStateLine } from './MachineStateSection'

const REFRESH_MS = 15_000

function cpuShare(pct: number): string {
  if (pct < 1) return '<1%'
  return `${Math.round(pct)}%`
}

/** This Mac's load in a chat's right panel, Expert mode only (#8617): the same row as an SSH machine's, plus what is using it. The server hides it unless its flag is on. */
export function ThisMacSection({ enabled }: { enabled: boolean }) {
  const [data, setData] = useState<ThisMacResources>()
  const [error, setError] = useState('')
  const [open, setOpen] = useState(false)

  const load = useCallback(async () => {
    try { setData(await getThisMacResources()); setError('') }
    catch (cause) { setError(cause instanceof Error ? cause.message : 'Could not read this Mac’s load.') }
  }, [])
  useEffect(() => {
    if (!enabled) return
    void load()
    const timer = window.setInterval(() => { if (!document.hidden) void load() }, REFRESH_MS)
    return () => window.clearInterval(timer)
  }, [enabled, load])

  if (!data?.on) return null
  const health = data?.health
  const line = error ? 'Can’t read it' : health ? machineStateLine(health) : 'Checking…'
  const top = data?.top || []
  return <details open={open} onToggle={event => setOpen((event.target as HTMLDetailsElement).open)} data-testid="this-mac-section" className="group/thismac mt-2 border-t border-border pt-2 first:mt-0 first:border-t-0 first:pt-0">
    <summary aria-label="This Mac" className="flex cursor-pointer list-none items-center gap-1.5 py-1 text-[11px] font-medium text-muted-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring [&::-webkit-details-marker]:hidden">
      <ChevronRight aria-hidden="true" className="h-3 w-3 shrink-0 transition-transform group-open/thismac:rotate-90" />
      <Laptop aria-hidden="true" className="h-3 w-3 shrink-0" />
      <span className="hidden group-open/thismac:inline">This Mac</span>
      <span title={`This Mac · ${line}`} className={`min-w-0 truncate font-normal tabular-nums group-open/thismac:hidden ${error ? 'text-warning' : ''}`}>{line}</span>
    </summary>
    {open && <div className="pb-1 pl-1.5 pr-1 text-xs">
      {error && <p role="status" className="pt-1 text-[11px] text-warning">{error}</p>}
      {health && !error && <SSHMachineHealthMetrics health={health} narrow />}
      {top.length > 0 && <div className="mt-2">
        <p className="text-[11px] font-medium text-muted-foreground">Using it most</p>
        <ul className="mt-1 space-y-0.5">
          {top.map(group => <li key={`${group.kind}:${group.session_id || group.label}`} className="flex items-center gap-2 text-[11px]">
            <span title={group.processes > 1 ? `${group.label} (${group.processes} processes)` : group.label} className={`min-w-0 flex-1 truncate ${group.kind === 'chat' ? 'text-foreground' : 'text-muted-foreground'}`}>
              {group.label}{group.kind === 'chat' ? <span className="text-muted-foreground"> · chat</span> : null}
            </span>
            <span className="w-9 shrink-0 text-right tabular-nums">{cpuShare(group.cpu_percent)}</span>
            <span className="w-12 shrink-0 text-right tabular-nums text-muted-foreground">{formatBytesGB(group.mem_bytes)}</span>
          </li>)}
        </ul>
      </div>}
    </div>}
  </details>
}
