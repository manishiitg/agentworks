import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react'
import { CalendarClock, Loader2 } from 'lucide-react'
import { Switch } from '../../components/ui/Switch'
import { useChatStore } from '../../stores/useChatStore'
import { isLocalDeployment } from '../productSurfaceConfig'
import {
  changeTeamOnlineSchedule,
  isSteadyTeamRefusal,
  runTeamOnlineSchedule,
  saveTeamDigestInstructions,
  saveTeamDigestSchedule,
  teamFailure,
  teamOnlineSchedules,
  teamRequest,
  type TeamDigestCadence,
  type TeamDigestScheduleWhere,
  type TeamDigestView,
  type TeamOnlineSchedule,
  type TeamOnlineSchedulesView,
  type TeamTabView,
  type TeamTarget,
} from './teamApi'
import { SCHEDULE_DAYS, cronOf, myTimeZone, ranAt, sameTimeZone, simpleWhen, whenLine } from './scheduleWhen'
import { SUMMARY_CADENCES, onTeamSummaryScheduleOpen, teamSummaryWhen } from './teamSummarySchedule'

const SUMMARY = 'team-summary'
const button = 'whitespace-nowrap rounded-md border border-border bg-background px-2.5 py-1 text-xs font-medium text-foreground hover:bg-muted disabled:opacity-50'
const primaryButton = 'inline-flex items-center gap-1 whitespace-nowrap rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50'
const field = 'rounded-md border border-input bg-background px-2 py-1 text-xs text-foreground'
const toast = (message: string) => useChatStore.getState().addToast(message, 'info')

/**
 * Team › Always-on agents › Schedules (owner, 10 Dec, approved `online-schedules` mockup): every schedule that runs
 * online, managed in one place. Team summary is always the first row; the switch pauses a row, Run now runs it once,
 * Edit changes when it runs and what it does. The server says who may run and change each one.
 */
export function TeamOnlineSchedules({ target, projectId, view, onOpenProject, onOpenSummary, onNote }: {
  target: TeamTarget
  projectId: string
  view: TeamTabView
  onOpenProject: (onlineProjectId: string) => void
  onOpenSummary: () => void
  onNote: (note: string) => void
}) {
  const [data, setData] = useState<TeamOnlineSchedulesView | null>(null)
  const [summary, setSummary] = useState<TeamDigestView | null>(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState('')
  const [open, setOpen] = useState('')
  const summaryRef = useRef<HTMLDivElement>(null)
  const seqRef = useRef(0)
  const inFlightRef = useRef(false)
  const stoppedRef = useRef(false)

  const load = useCallback(async (force = false) => {
    if (stoppedRef.current && !force) return
    stoppedRef.current = false
    const seq = ++seqRef.current
    inFlightRef.current = true
    const [schedules, digest] = await Promise.allSettled([
      teamOnlineSchedules(target),
      teamRequest<TeamDigestView>(target, '/digest'),
    ])
    if (seqRef.current !== seq) return
    inFlightRef.current = false
    if (schedules.status === 'fulfilled') setData(schedules.value)
    if (digest.status === 'fulfilled') setSummary(digest.value)
    if (schedules.status === 'rejected') stoppedRef.current = isSteadyTeamRefusal(schedules.reason)
    setError(schedules.status === 'rejected' ? teamFailure(schedules.reason).message || 'Could not load the schedules.' : '')
    setLoading(false)
  }, [target.project, target.connection]) // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    setData(null)
    setSummary(null)
    setLoading(true)
    setError('')
    stoppedRef.current = false
    void load()
    const refresh = () => { void load(true) }
    window.addEventListener('agentworks:team-updated', refresh)
    return () => {
      seqRef.current++
      window.removeEventListener('agentworks:team-updated', refresh)
    }
  }, [load])

  useEffect(() => onTeamSummaryScheduleOpen(projectId, () => setOpen(SUMMARY)), [projectId])
  useEffect(() => {
    if (open === SUMMARY && summary) summaryRef.current?.scrollIntoView?.({ block: 'nearest' })
  }, [open, summary])

  const schedules = (data?.schedules || []).filter(item => !item.team_summary && item.job_id !== summary?.config.schedule_job_id)
  const running = schedules.some(item => item.running) || summary?.config.last_run_status === 'running'
  useEffect(() => {
    if (!running) return
    const timer = window.setInterval(() => { if (!document.hidden && !inFlightRef.current) void load() }, 4000)
    return () => window.clearInterval(timer)
  }, [running, load])

  /** One change at a time; a refusal shows the server's words above the list. */
  const act = async (key: string, work: () => Promise<unknown>) => {
    onNote('')
    setBusy(key)
    try {
      await work()
      await load(true)
      return true
    } catch (e) {
      onNote(teamFailure(e).message || 'That did not work. Try again.')
      return false
    } finally {
      setBusy('')
    }
  }

  const projects = new Set(schedules.map(item => item.online_project_id))
  const onlyProject = view.online_projects?.length === 1 && projects.size <= 1 ? view.online_projects[0].name : ''

  return (
    <section aria-label="Always-on schedules" className="rounded-xl border border-border bg-card p-4">
      <h3 className="mb-2 flex items-center gap-2 text-sm font-semibold text-foreground">
        <CalendarClock className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
        <span>Schedules</span>
        {onlyProject && <span className="truncate text-xs font-normal text-muted-foreground">{onlyProject}</span>}
      </h3>
      {data?.scheduler_paused && (
        <p role="status" className="mb-2 rounded-lg border border-amber-500/35 bg-amber-500/10 px-3 py-2 text-xs text-foreground">
          {data.paused_reason || 'An admin has paused all schedules on the server. Ask them to resume, or ask an agent directly.'}
        </p>
      )}
      {loading ? (
        <div className="space-y-2" aria-busy="true">
          <div className="h-11 animate-pulse rounded-lg bg-muted/60" />
          <div className="h-11 animate-pulse rounded-lg bg-muted/60" />
        </div>
      ) : <>
        <div className="divide-y divide-border">
          {summary && (
            <div ref={summaryRef}>
              <SummaryRow
                summary={summary} paused={!!data?.scheduler_paused} busy={busy === SUMMARY} open={open === SUMMARY}
                canUseMac={isLocalDeployment() && !!target.connection}
                onOpenSummary={onOpenSummary}
                onToggleOpen={() => setOpen(open === SUMMARY ? '' : SUMMARY)}
                onRun={action => void act(SUMMARY, async () => {
                  const next = await teamRequest<TeamDigestView>(target, '/digest/run', 'POST', { action })
                  if (next.config.last_run_status === 'nothing_new') toast('Nothing new since the last Team summary.')
                })}
                onSave={async ({ instructions, ...settings }) => {
                  const saved = await act(SUMMARY, async () => {
                    if (instructions !== undefined) await saveTeamDigestInstructions(target, instructions, summary.instructions.hash)
                    await saveTeamDigestSchedule(target, projectId, { ...settings, team_name: view.team.name || summary.team_name })
                  })
                  if (saved) setOpen('')
                }}
              />
            </div>
          )}
          {schedules.map(item => {
            const key = `${item.online_project_id}:${item.id}`
            return <ScheduleRow key={key} item={item} paused={!!data?.scheduler_paused} busy={busy === key} open={open === key}
              project={onlyProject ? '' : item.online_project}
              onOpen={() => onOpenProject(item.online_project_id)}
              onToggleOpen={() => setOpen(open === key ? '' : key)}
              onRun={() => void act(key, async () => {
                const reply = await runTeamOnlineSchedule(target, item.online_project_id, item.id)
                toast(reply.message || `Started "${item.name}" in ${item.online_project}.`)
              })}
              onSave={async change => {
                if (await act(key, () => changeTeamOnlineSchedule(target, item.online_project_id, item.id, change))) setOpen('')
              }} />
          })}
        </div>
        {error ? (
          <p role="alert" className="mt-2 rounded-lg border border-destructive/35 bg-destructive/10 px-3 py-2 text-xs text-foreground">
            {error} <button type="button" onClick={() => { setLoading(true); void load(true) }} className="text-primary hover:underline">Try again</button>
          </p>
        ) : !schedules.length && !!view.online_projects?.length && (
          <p className="pt-2 text-xs text-muted-foreground">Ask an online agent to do something every day and it shows here.</p>
        )}
      </>}
    </section>
  )
}

/** One row's frame: the pause switch, the name and its lines, and the buttons. */
function Row({ name, on, canEdit, busy, open, lines, actions, onSwitch, onToggleOpen, children }: {
  name: string
  on: boolean
  canEdit: boolean
  busy: boolean
  open: boolean
  lines: ReactNode[]
  actions: ReactNode
  onSwitch: (on: boolean) => void
  onToggleOpen: () => void
  children: ReactNode
}) {
  return (
    <div className="py-3">
      <div className="flex flex-wrap items-start gap-x-3 gap-y-2">
        {canEdit
          ? <Switch checked={on} disabled={busy} onCheckedChange={onSwitch} aria-label={`${name}: ${on ? 'on' : 'paused'}`} title={on ? 'Pause' : 'Turn on'} className="h-5 w-9 [&>span]:h-3.5 [&>span]:w-3.5" />
          : <span className="w-9 shrink-0" aria-hidden="true" />}
        <div className="min-w-[12rem] flex-1 space-y-0.5">
          <p className={`break-words text-xs font-semibold ${on ? 'text-foreground' : 'text-muted-foreground'}`}>{name}</p>
          {lines.filter(Boolean).map((line, i) => <p key={i} className="text-[11.5px] text-muted-foreground">{line}</p>)}
        </div>
        <div className="ml-auto flex shrink-0 items-center gap-1.5">
          {busy && <Loader2 className="h-3.5 w-3.5 animate-spin text-muted-foreground" aria-label="Saving" />}
          {actions}
          {canEdit && <button type="button" aria-expanded={open} onClick={onToggleOpen} className={button}>Edit</button>}
        </div>
      </div>
      {open && canEdit && children}
    </div>
  )
}

const link = (label: string, onClick: () => void) => <button type="button" onClick={onClick} className="text-primary hover:underline">{label}</button>
const pausedLine = (when: string) => `Paused · was ${when.charAt(0).toLowerCase()}${when.slice(1)}`

/** When one schedule runs, in the words its row uses. */
function scheduleWhenLine(item: TeamOnlineSchedule): string {
  const simple = item.cron_expression ? simpleWhen(item.cron_expression) : null
  return simple ? whenLine(simple.days, simple.time, item.timezone) : item.cadence
}

type ScheduleChange = { enabled?: boolean; cron_expression?: string; timezone?: string; message?: string }

function ScheduleRow({ item, paused, busy, open, project, onOpen, onToggleOpen, onRun, onSave }: {
  item: TeamOnlineSchedule
  paused: boolean
  busy: boolean
  open: boolean
  project: string
  onOpen: () => void
  onToggleOpen: () => void
  onRun: () => void
  onSave: (change: ScheduleChange) => void
}) {
  const when = scheduleWhenLine(item)
  const ran = ranAt(item.last_run_at)
  return (
    <Row name={item.name} on={item.enabled} canEdit={item.can_edit} busy={busy} open={open}
      onSwitch={enabled => onSave({ enabled })} onToggleOpen={onToggleOpen}
      lines={[
        <>{item.enabled ? when : pausedLine(when)}{project && ` · ${project}`}</>,
        item.running ? <span className="text-emerald-600 dark:text-emerald-400">Running now…</span>
          : item.last_status === 'failed' ? <><span className="text-destructive">Failed</span> {ran} · {link('See what happened', onOpen)}</>
            : ran && <>Ran {ran} · {link('Open', onOpen)}</>,
        !item.can_edit && (item.enabled && !paused && !item.can_run && item.refusal_reason || 'Its owner can change it.'),
      ]}
      actions={item.running
        ? <button type="button" onClick={onOpen} className={button}>Open</button>
        : item.enabled && !paused && item.can_run && <button type="button" disabled={busy} onClick={onRun} className={button}>Run now</button>}>
      <ScheduleForm item={item} busy={busy} onCancel={onToggleOpen} onSave={onSave} />
    </Row>
  )
}

function ScheduleForm({ item, busy, onCancel, onSave }: { item: TeamOnlineSchedule; busy: boolean; onCancel: () => void; onSave: (change: ScheduleChange) => void }) {
  const simple = item.cron_expression ? simpleWhen(item.cron_expression) : null
  const [days, setDays] = useState(simple?.days || '*')
  const [time, setTime] = useState(simple?.time || '09:00')
  const [zone, setZone] = useState(item.timezone || myTimeZone())
  const [message, setMessage] = useState(item.message || '')
  const save = () => {
    const change: ScheduleChange = {}
    if (simple && (days !== simple.days || time !== simple.time || zone !== (item.timezone || myTimeZone()))) {
      change.cron_expression = cronOf(days, time)
      change.timezone = zone
    }
    if (item.message !== undefined && message.trim() !== item.message.trim()) change.message = message.trim()
    if (Object.keys(change).length) onSave(change)
    else onCancel()
  }
  return (
    <EditForm busy={busy} canSave={(item.message === undefined || !!message.trim()) && !!time} onCancel={onCancel} onSave={save}>
      <Labelled label="When">
        {simple
          ? <WhenFields days={days} dayOptions={SCHEDULE_DAYS} time={time} zone={zone} savedZone={item.timezone} onDays={setDays} onTime={setTime} onZone={setZone} />
          : <p className="text-xs text-foreground">{item.cadence}. Ask an agent in {item.online_project} to change when it runs.</p>}
      </Labelled>
      <Labelled label="What it does">
        {item.message !== undefined
          ? <textarea aria-label="What it does" rows={4} value={message} onChange={event => setMessage(event.target.value)} className={`${field} w-full resize-y`} />
          : <p className="text-xs text-foreground">{item.description || `Ask an agent in ${item.online_project} to change what it does.`}</p>}
      </Labelled>
    </EditForm>
  )
}

type SummaryChange = { enabled?: boolean; cadence?: TeamDigestCadence; time?: string; timezone?: string; where?: TeamDigestScheduleWhere; instructions?: string }

function SummaryRow({ summary, paused, busy, open, canUseMac, onOpenSummary, onToggleOpen, onRun, onSave }: {
  summary: TeamDigestView
  paused: boolean
  busy: boolean
  open: boolean
  canUseMac: boolean
  onOpenSummary: () => void
  onToggleOpen: () => void
  onRun: (action: 'run' | 'cancel') => void
  onSave: (change: SummaryChange) => void
}) {
  const { config, placement } = summary
  const onMac = config.schedule_mode === 'mac'
  const hasOnline = !!(placement.has_online_project || placement.online_project_id)
  const where: TeamDigestScheduleWhere = onMac || (!hasOnline && canUseMac) ? 'mac' : 'online'
  // The first turn-on takes the viewer's own timezone; afterwards the saved one stays.
  const first = !config.updated_at
  const when = teamSummaryWhen(first ? { ...config, timezone: myTimeZone() } : config)
  const running = config.last_run_status === 'running'
  const failed = config.last_run_status === 'failed' || config.last_run_status === 'refused'
  const hasSummary = summary.available_dates.length > 0
  const ran = ranAt(config.last_run_at)
  const place = onMac && config.enabled ? ` · on ${config.runner_person ? `${config.runner_person}’s` : 'your'} Mac, only while it’s on` : ''
  return (
    <Row name="Team summary" on={config.enabled} canEdit busy={busy} open={open} onToggleOpen={onToggleOpen}
      onSwitch={enabled => onSave({ enabled, where, ...(first ? { timezone: myTimeZone() } : {}) })}
      lines={[
        config.enabled ? `${when}${place}` : first ? 'Off · writes what your Team did, once a day' : pausedLine(when),
        running ? <span className="text-emerald-600 dark:text-emerald-400">Running now…</span>
          : failed ? <><span className="text-destructive">Failed</span> {ran}{config.last_run_error && ` · ${config.last_run_error}`}</>
            : (ran || hasSummary) && <>{ran && `Ran ${ran}`}{ran && hasSummary && ' · '}{hasSummary && link('Open summary', onOpenSummary)}</>,
      ]}
      actions={running
        ? <button type="button" disabled={busy} onClick={() => onRun('cancel')} className={button}>Stop</button>
        : config.enabled && !paused && <button type="button" disabled={busy} onClick={() => onRun('run')} className={button}>Run now</button>}>
      <SummaryForm summary={summary} where={where} hasOnline={hasOnline} canUseMac={canUseMac || onMac} busy={busy} onCancel={onToggleOpen} onSave={onSave} />
    </Row>
  )
}

function SummaryForm({ summary, where: savedWhere, hasOnline, canUseMac, busy, onCancel, onSave }: {
  summary: TeamDigestView
  where: TeamDigestScheduleWhere
  hasOnline: boolean
  canUseMac: boolean
  busy: boolean
  onCancel: () => void
  onSave: (change: SummaryChange) => void
}) {
  const { config, instructions } = summary
  const first = !config.updated_at
  const saved = instructions.exists ? instructions.content || '' : ''
  const [cadence, setCadence] = useState<TeamDigestCadence>(config.cadence || 'daily')
  const [time, setTime] = useState(config.time || '08:00')
  const [zone, setZone] = useState(first ? myTimeZone() : config.timezone || myTimeZone())
  const [where, setWhere] = useState(savedWhere)
  const [says, setSays] = useState(saved)
  return (
    <EditForm busy={busy} canSave={!!time} onCancel={onCancel} onSave={() => onSave({
      // Saving it for the first time turns it on.
      enabled: first || config.enabled, cadence, time, timezone: zone, where,
      ...(says !== saved ? { instructions: says } : {}),
    })}>
      <Labelled label="When">
        <WhenFields days={cadence} dayOptions={SUMMARY_CADENCES} time={time} zone={zone} savedZone={first ? undefined : config.timezone} onDays={value => setCadence(value as TeamDigestCadence)} onTime={setTime} onZone={setZone} />
      </Labelled>
      {!instructions.truncated && <Labelled label="What it does">
        <textarea aria-label="What it does" rows={4} value={says} onChange={event => setSays(event.target.value)}
          placeholder="Says what each person on the Team got done, what is blocked and what was decided. Add anything to focus on."
          className={`${field} w-full resize-y`} />
      </Labelled>}
      {canUseMac && <Labelled label="Where it runs">
        <div role="radiogroup" aria-label="Where it runs" className="flex flex-wrap gap-x-4 gap-y-1 text-xs text-foreground">
          <label className={`inline-flex items-center gap-1.5 ${hasOnline ? '' : 'text-muted-foreground'}`}>
            <input type="radio" name="team-summary-where" checked={where === 'online'} disabled={!hasOnline} onChange={() => setWhere('online')} />
            Online, even when your Mac is off{hasOnline ? '' : ' (needs an online project)'}
          </label>
          <label className="inline-flex items-center gap-1.5">
            <input type="radio" name="team-summary-where" checked={where === 'mac'} onChange={() => setWhere('mac')} />
            Your Mac, only while it’s on
          </label>
        </div>
      </Labelled>}
    </EditForm>
  )
}

function EditForm({ busy, canSave, onCancel, onSave, children }: { busy: boolean; canSave: boolean; onCancel: () => void; onSave: () => void; children: ReactNode }) {
  return (
    <form className="mt-3 space-y-3 rounded-lg bg-muted/50 p-3" onSubmit={event => { event.preventDefault(); if (canSave && !busy) onSave() }}>
      {children}
      <div className="flex justify-end gap-2">
        <button type="button" disabled={busy} onClick={onCancel} className={button}>Cancel</button>
        <button type="submit" disabled={busy || !canSave} className={primaryButton}>{busy ? 'Saving…' : 'Save'}</button>
      </div>
    </form>
  )
}

function Labelled({ label, children }: { label: string; children: ReactNode }) {
  return <div className="space-y-1"><span className="block text-[11.5px] text-muted-foreground">{label}</span>{children}</div>
}

function WhenFields({ days, dayOptions, time, zone, savedZone, onDays, onTime, onZone }: {
  days: string
  dayOptions: { value: string; label: string }[]
  time: string
  zone: string
  savedZone?: string
  onDays: (value: string) => void
  onTime: (value: string) => void
  onZone: (value: string) => void
}) {
  const mine = myTimeZone()
  const choose = !!savedZone && !sameTimeZone(savedZone, mine)
  return (
    <div className="flex flex-wrap items-center gap-2">
      <select aria-label="Days" value={days} onChange={event => onDays(event.target.value)} className={field}>
        {dayOptions.map(day => <option key={day.value} value={day.value}>{day.label}</option>)}
      </select>
      <input aria-label="Time" type="time" required value={time} onChange={event => onTime(event.target.value)} className={field} />
      {choose
        ? <select aria-label="Timezone" value={zone} onChange={event => onZone(event.target.value)} className={field}>
            <option value={savedZone}>{savedZone}</option>
            <option value={mine}>{`Your time (${mine})`}</option>
          </select>
        : <span className="text-xs text-muted-foreground">{zone}</span>}
    </div>
  )
}
