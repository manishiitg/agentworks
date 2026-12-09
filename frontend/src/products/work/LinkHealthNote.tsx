import { useState, type ReactNode } from 'react'
import { desktopMachineRequest } from '../../services/desktopConnections'
import { AlertTriangle } from 'lucide-react'
import type { TeamLinkHealth } from '../../generated/team'

/**
 * A weak Mac connection, as the server rated it (#6567, owner 9 Dec, Artifact weak-connection-mockup). The server
 * decides the state and the words; this only shows them. Amber for "slow", red for "dropping".
 */
const tone = (link: TeamLinkHealth) => link.state === 'dropping'
  ? { pill: 'border-red-500/40 bg-red-500/10 text-red-600 dark:text-red-400', box: 'border-red-500/35 bg-red-500/10', icon: 'text-red-500', text: 'text-red-600 dark:text-red-400' }
  : { pill: 'border-amber-500/45 bg-amber-500/10 text-amber-700 dark:text-amber-300', box: 'border-amber-500/35 bg-amber-500/10', icon: 'text-amber-500', text: 'text-amber-700 dark:text-amber-300' }

export function LinkHealthPill({ link }: { link?: TeamLinkHealth | null }) {
  if (!link) return null
  return <span title={link.line} className={`shrink-0 rounded-full border px-1.5 py-px text-[10px] font-semibold ${tone(link).pill}`}>{link.label}</span>
}

export function LinkHealthWord({ link }: { link?: TeamLinkHealth | null }) {
  if (!link) return null
  return <span title={link.line} className={tone(link).text}>{link.label}</span>
}

export function LinkHealthBanner({ link, actions, className = '' }: { link?: TeamLinkHealth | null; actions?: ReactNode; className?: string }) {
  if (!link) return null
  const t = tone(link)
  return <div role="status" className={`flex items-start gap-2 rounded-lg border px-3 py-2 text-xs ${t.box} ${className}`}>
    <AlertTriangle aria-hidden="true" className={`mt-0.5 h-3.5 w-3.5 shrink-0 ${t.icon}`} />
    <div className="min-w-0 flex-1">
      <div className="font-semibold text-foreground">{link.title}</div>
      <div className="text-muted-foreground">{link.line}</div>
      {actions && <div className="mt-1.5 flex flex-wrap gap-1.5">{actions}</div>}
    </div>
  </div>
}

const HIDE_KEY = 'agentworks:link-banner-hidden-until'

/** The Mac owner's own banner (#6567): their link is the weak one. Reconnect now opens a fresh socket to the server;
 * Hide for 1 hour is only this screen's choice. */
export function OwnLinkBanner({ link, connection, sshConnection, className = '' }: { link?: TeamLinkHealth | null; connection?: string; sshConnection?: string; className?: string }) {
  const [hiddenUntil, setHiddenUntil] = useState(() => Number(window.localStorage.getItem(HIDE_KEY) || 0))
  const [busy, setBusy] = useState(false)
  const [note, setNote] = useState('')
  if (!link || hiddenUntil > Date.now()) return null
  const reconnect = async () => {
    if (!connection) return
    setBusy(true)
    setNote('')
    try {
      const res = await desktopMachineRequest<{ reconnecting?: boolean }>(sshConnection, `/${encodeURIComponent(connection)}/relay/reconnect`, 'POST')
      setNote(res.reconnecting ? 'Reconnecting…' : 'Not connected right now; it keeps trying on its own.')
    } catch {
      setNote('Could not reconnect from here; it keeps trying on its own.')
    } finally {
      setBusy(false)
    }
  }
  const hide = () => {
    const until = Date.now() + 60 * 60 * 1000
    window.localStorage.setItem(HIDE_KEY, String(until))
    setHiddenUntil(until)
  }
  const button = 'rounded-md border border-border bg-background/80 px-2 py-0.5 text-[11px] font-medium text-foreground hover:bg-background disabled:opacity-60'
  return <LinkHealthBanner link={link} className={className} actions={<>
    <span className="self-center text-[11px] text-muted-foreground">Try another Wi-Fi or a phone hotspot.</span>
    {connection && <button type="button" disabled={busy} onClick={() => void reconnect()} className={button}>Reconnect now</button>}
    <button type="button" onClick={hide} className={button}>Hide for 1 hour</button>
    {note && <span className="self-center text-[11px] text-muted-foreground">{note}</span>}
  </>} />
}
