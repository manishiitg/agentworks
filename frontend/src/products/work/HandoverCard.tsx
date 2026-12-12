import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react'
import { useLiveRefetch } from '../../hooks/useLiveRefetch'
import type { TeamHandover } from '../../generated/team'
import { formatRelativeIso } from '../../utils/relativeTime'
import { HandoverNoteBox } from './ActivitySection'
import { HandoverSheet } from './HandoverSheet'
import { OPEN_HANDOVER_EVENT, handoverPeople } from './handoverDraft'
import { teamError, teamRequest, useTeamTab } from './teamApi'

// A handover in the chat it was sent from (#7449 phase 2, owner approved 12 Dec): one card that follows it. The server
// decides its status, the timeline lines and which buttons the viewer has; the card shows them and sends the press.

const tone: Record<TeamHandover['status'], string> = {
  waiting: 'bg-muted-foreground/60',
  working: 'bg-primary',
  blocked: 'bg-amber-500',
  not_now: 'bg-red-500',
  done: 'bg-emerald-500',
  closed: 'bg-emerald-500',
}
const label = (h: TeamHandover) => ({ waiting: 'Waiting', working: 'Working', blocked: 'Blocked', not_now: 'Not now', done: 'Done – check it', closed: 'Closed' })[h.status]
// The presses that carry a note; the server refuses Reply and Still broken without one.
const NOTE: Record<string, { chips: string[]; send: string }> = {
  Reply: { chips: [], send: 'Send' },
  'Still broken': { chips: ['Still broken on phones', 'Fixed, but something else broke'], send: 'Send back' },
}
const HAND_ON = 'Hand to someone else'

export function HandoverCard({ project, connection, id, fallback }: { project: string; connection?: string; id: string; fallback: ReactNode }) {
  const team = useTeamTab(project, connection)
  const target = team.target
  const [view, setView] = useState<TeamHandover>()
  const [missing, setMissing] = useState(false)
  const [busy, setBusy] = useState('')
  const [writing, setWriting] = useState('')
  const [note, setNote] = useState('')
  const [handOn, setHandOn] = useState<{ person?: string }>()
  const [flash, setFlash] = useState(false)
  const ref = useRef<HTMLDivElement>(null)
  useEffect(() => {
    const reason = missing ? 'read_failed' : connection ? 'chat_connection' : 'workspace'
    console.info('[TEAM_HANDOVER]', { event: 'card_route', project, handover: id, connection, reason })
  }, [project, id, connection, missing])
  const load = useCallback(() => {
    if (!target) return
    teamRequest<TeamHandover>(target, `/work?op=handover&need=${encodeURIComponent(id)}`)
      .then(data => { setView(data); setMissing(false) })
      .catch(() => setMissing(true))
  }, [target, id])
  useEffect(load, [load])
  useLiveRefetch(load, { kinds: ['crew_panel'], project, scopeKey: `${connection ?? ""}:${project}:${id}`, enabled: !!target, fallbackMs: 30000, safetyMs: 120000, minIntervalMs: 2000 })
  useEffect(() => {
    const open = (event: Event) => {
      if ((event as CustomEvent<{ id?: string }>).detail?.id !== id || !ref.current) return
      event.preventDefault()
      ref.current.scrollIntoView({ behavior: 'smooth', block: 'center' })
      setFlash(true)
      window.setTimeout(() => setFlash(false), 1600)
    }
    window.addEventListener(OPEN_HANDOVER_EVENT, open)
    return () => window.removeEventListener(OPEN_HANDOVER_EVENT, open)
  }, [id])

  if (missing || !target) return <>{fallback}</>
  if (!view) return <div className="my-1 w-[min(100%,52rem)] rounded-lg border border-border/60 px-3 py-2 text-[11px] text-muted-foreground">Handover…</div>

  const press = async (button: string, comment = '') => {
    setBusy(button); setNote('')
    try {
      const out = await teamRequest<{ note?: string }>(target, '/work', 'POST', { op: 'work_answer', need: id, button, ...(comment ? { comment } : {}) })
      setNote(out.note || ''); setWriting(''); load()
    } catch (e) { setNote(teamError(e)) } finally { setBusy('') }
  }
  const click = (button: string, person?: string) => {
    if (button === HAND_ON) { setHandOn({ person }); return }
    if (NOTE[button]) { setWriting(writing === button ? '' : button); return }
    void press(button)
  }
  const buttons = (view.buttons || []).flatMap(b => b === HAND_ON && view.suggest_id
    ? [{ key: 'suggest', text: `Hand to ${view.suggest_name}`, run: () => click(HAND_ON, view.suggest_id) }, { key: HAND_ON, text: 'Someone else…', run: () => click(HAND_ON) }]
    : [{ key: b, text: NOTE[b] && b !== 'Reply' ? `${b}…` : b, run: () => click(b) }])
  const btn = 'rounded-md px-2.5 py-1 text-xs font-medium disabled:opacity-50'
  return <div ref={ref} data-testid="handover-card" data-status={view.status} className={`my-1 w-[min(100%,52rem)] rounded-lg border px-3 py-2.5 text-xs transition-colors ${flash ? 'border-primary bg-primary/5' : 'border-border/60'}`}>
    <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 text-[11px] text-muted-foreground">
      <span className="min-w-0 truncate">{view.direction === 'sent' ? `Handed to ${view.person_name}` : `${view.person_name} handed you work`}</span>
      <span className="inline-flex shrink-0 items-center gap-1 font-medium text-foreground/85"><span aria-hidden className={`h-1.5 w-1.5 rounded-full ${tone[view.status]}`} />{label(view)}</span>
      {view.ref && <a href={/^https?:\/\//.test(view.ref) ? view.ref : undefined} target="_blank" rel="noreferrer" className="ml-auto shrink-0 text-primary hover:underline">{view.ref.replace(/^https?:\/\/(www\.)?/, '').slice(0, 48)}</a>}
    </div>
    <p className="mt-1 break-words text-[13px] font-semibold leading-snug text-foreground">{view.title}</p>
    {view.status_note && view.status !== 'closed' && <p className="mt-0.5 whitespace-pre-line break-words text-muted-foreground line-clamp-3">{view.status_note}</p>}
    {!!view.steps?.length && <ol aria-label="What happened" className="mt-1.5 space-y-0.5 border-l-2 border-border pl-2 text-[11px] text-foreground/80">
      {view.steps.map((step, i) => <li key={i} className="break-words"><span className="mr-1.5 text-muted-foreground">{formatRelativeIso(step.at)}</span>{step.line}</li>)}
    </ol>}
    {!!buttons.length && <div className="mt-2 flex flex-wrap items-center gap-1.5">
      {buttons.map((b, i) => <button key={b.key} type="button" disabled={!!busy} onClick={b.run} className={`${btn} ${i === 0 ? 'bg-primary text-primary-foreground hover:bg-primary/90' : 'border border-border bg-background hover:bg-muted'}`}>{busy === b.key ? 'Sending…' : b.text}</button>)}
    </div>}
    {writing && NOTE[writing] && <HandoverNoteBox key={writing} chips={NOTE[writing].chips} send={NOTE[writing].send} busy={busy === writing}
      placeholder={writing === 'Reply' ? `Write to ${view.person_name}…` : `What is still wrong? (goes back to ${view.person_name})`} onCancel={() => setWriting('')} onSend={text => void press(writing, text)} />}
    {note && <p className="mt-1 text-[11px] text-muted-foreground">{note}</p>}
    {handOn && <HandoverSheet projectId={project} people={handoverPeople(team.view).filter(p => p.user_id !== view.person_id)} initialPerson={handOn.person} tracker={team.view?.trackers?.[0]?.name}
      initialNote={`${view.person_name} couldn't take "${view.title}"${view.status_note ? ` (${view.status_note})` : ''}. Hand the same work on.`}
      onSent={() => void press('Take it back', '')} onClose={() => setHandOn(undefined)} />}
  </div>
}
