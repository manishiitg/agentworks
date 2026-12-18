import { useEffect, useState, type ReactNode } from 'react'
import { Clock3, X } from 'lucide-react'
import { personPairAccess, readPairAccess, type PairAccessInput } from './pairAccess'
import { buildShareDestinations, type CrewSharePlace } from './sharePlaces'
import { teamChanged } from './teamApi'

type Person = { user_id: string; name: string }
export type Duration = 'none' | '30m' | '60m'
export type TimerAction = Duration | 'extend_30m' | 'end'

// The clock is presentation only. Re-read server access at the deadline; never
// write "Off" on a timer (someone may have extended the session elsewhere).
export function useShareTime(expires?: string) {
  const end = Date.parse(expires || '')
  const [now, tick] = useState(Date.now)
  useEffect(() => {
    if (!Number.isFinite(end)) return
    let timer: ReturnType<typeof setTimeout>
    function update() {
      const at = Date.now()
      tick(at)
      if (end <= at) { teamChanged(); return }
      timer = setTimeout(update, Math.min(15000, end - at))
    }
    update()
    return () => clearTimeout(timer)
  }, [end])
  return !Number.isFinite(end) ? '' : end <= now ? 'Checking expiry…' : Math.ceil((end - now) / 60000) + 'm left'
}

export function ShareTimer({ busy, time, duration, change }: {
  busy: boolean; time: string; duration: Duration; change: (action: TimerAction) => void
}) {
  const options = [['none', 'No timer'], ['30m', '30 min'], ['60m', '1 hour']] as const
  const button = 'rounded-md border border-border px-2 py-1 hover:bg-muted aria-pressed:border-primary aria-pressed:text-primary disabled:opacity-50'
  return <fieldset disabled={busy} className="my-3 flex min-w-0 flex-wrap items-center gap-1.5 text-xs">
    <legend className="mb-1.5 font-medium">Full chat duration</legend>
    {time ? <>
      <Clock3 size={13} aria-hidden /><span>{time}</span>
      <button type="button" className={button} onClick={() => change('extend_30m')}>+30m</button>
      <button type="button" className={button} onClick={() => change('none')}>No timer</button>
      <button type="button" className="text-destructive hover:underline" onClick={() => change('end')}>End session</button>
    </> : options.map(([id, label]) => <button key={id} type="button" aria-pressed={duration === id} className={button} onClick={() => change(id)}>{label}</button>)}
  </fieldset>
}

export function placeSummary(places: CrewSharePlace[] = []) {
  return buildShareDestinations(places).flatMap(d => {
    if (d.kind === 'google') return d.services.some(s => s.enabled) ? [d.title] : []
    return d.kind === 'place' && d.id !== 'mcp' && d.place.enabled ? [d.title] : []
  })
}

export function FullChatSummary({ audience, chosen, members, access, time }: {
  audience: string; chosen: Person[]; members: Person[]; access?: PairAccessInput; time: string
}) {
  if (audience === 'only_me') return null
  const whole = audience === 'whole_team'
  const base = readPairAccess(access).default
  const level = (id: string) => personPairAccess(access, id)
  const names = (whole ? members.filter(m => level(m.user_id) !== base) : chosen)
  return <div>Full chat{time && ' · ' + time}
    {whole && <span> · Whole Team: {base === 'type' ? 'Read & reply' : 'View only'}</span>}
    {(['type', 'view'] as const).map(key => {
      const list = names.filter(m => level(m.user_id) === key)
      return list.length > 0 && <div key={key}>{whole && 'Exception · '}{key === 'type' ? 'Read & reply' : 'View only'}: {list.map(m => m.name).join(', ')}</div>
    })}
  </div>
}

export function UnifiedShare({ ask, fullChat, summary, places, preference, close }: {
  ask: ReactNode; fullChat: ReactNode; summary: ReactNode; places: ReactNode; preference?: string; close: () => void
}) {
  const [tab, select] = useState<'People' | 'Places'>(() => {
    try { if (places && preference && localStorage.getItem(preference) === 'Places') return 'Places' } catch { /* optional */ }
    return 'People'
  })
  return <div className="flex min-h-0 flex-col text-xs [container-type:inline-size] [overflow-wrap:anywhere]">
    <div className="mb-3 flex shrink-0 items-center gap-4 border-b border-border">
      <div role="group" aria-label="Share options" className="flex gap-4">
        {(['People', 'Places'] as const).map(name => <button key={name} type="button" aria-pressed={tab === name}
          className="border-b-2 border-transparent px-1 pb-2 text-sm font-medium text-muted-foreground aria-pressed:border-primary aria-pressed:text-foreground"
          onClick={() => {
            select(name)
            try { if (preference) localStorage.setItem(preference, name) } catch { /* optional */ }
          }}>{name}</button>)}
      </div>
      <button type="button" className="mb-2 ml-auto rounded p-1 hover:bg-muted" aria-label="Close Share" onClick={close}><X size={16} /></button>
    </div>
    <div hidden={tab !== 'People'} className="min-h-0 overflow-y-auto overscroll-contain">
      <div className="grid gap-4 [@container(min-width:640px)]:grid-cols-2">
        <div className="min-w-0">{ask}</div>
        <div className="min-w-0 border-t border-border pt-3 [@container(min-width:640px)]:border-l [@container(min-width:640px)]:border-t-0 [@container(min-width:640px)]:pl-4 [@container(min-width:640px)]:pt-0">{fullChat}</div>
      </div>
    </div>
    <section hidden={tab !== 'People'} aria-label="Effective access & why" className="mt-3 max-h-[25dvh] shrink-0 overflow-y-auto rounded-lg bg-muted/60 px-3 py-2">
      <h3 className="mb-1 font-semibold">Effective access &amp; why</h3>
      {summary}
    </section>
    <div hidden={tab !== 'Places'} className="min-h-0 overflow-y-auto overscroll-contain">
      <p className="mb-3 text-muted-foreground">Connecting a place lets this agent watch or reply there. It never grants people access to your chat.</p>
      {places || <p>No connected places available.</p>}
    </div>
  </div>
}
