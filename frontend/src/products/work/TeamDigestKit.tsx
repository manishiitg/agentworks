import { useCallback, useEffect, useState } from 'react'
import { CalendarClock, Loader2, Play, Square } from 'lucide-react'
import { Switch } from '../../components/ui/Switch'
import { schedulerApi } from '../../api/scheduler'
import {
  teamFailure,
  teamRequest,
  type TeamDigestView,
  type TeamMemoryCadence,
  type TeamTarget,
} from './teamApi'

function cadenceLabel(cadence: TeamMemoryCadence, time: string): string {
  const day = cadence === 'weekdays' ? 'Weekdays' : cadence === 'weekly' ? 'Every week' : 'Every day'
  return `${day} at ${time || '08:00'}`
}

function cronFor(cadence: TeamMemoryCadence, time: string): string {
  const [hStr, mStr] = (time || '08:00').split(':')
  const h = Number.isFinite(Number(hStr)) ? Number(hStr) : 8
  const m = Number.isFinite(Number(mStr)) ? Number(mStr) : 0
  const dow = cadence === 'weekdays' ? '1-5' : cadence === 'weekly' ? '0' : '*'
  return `${m} ${h} * * ${dow}`
}

/**
 * Team › Kit › Daily digest (#5143, Tab 2 of team-digest mockup).
 * Replaces the old Distill schedule: one scheduled job per Team (default every day at 08:00)
 * that reads new Whole-chat and Summaries-only turns and writes team/digests/<date>.md,
 * team/DECISIONS.md, and team/MEMORY.md.
 */
export function TeamDigestKit({
  target,
  projectId,
  refreshKey,
}: {
  target: TeamTarget
  projectId: string
  refreshKey: number
}) {
  const [open, setOpen] = useState(true)
  const [view, setView] = useState<TeamDigestView | null>(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [running, setRunning] = useState(false)

  const myZone = Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
  const [editing, setEditing] = useState(false)
  const [cadence, setCadence] = useState<TeamMemoryCadence>('daily')
  const [time, setTime] = useState('08:00')
  const [zone, setZone] = useState(myZone)
  const [saving, setSaving] = useState(false)

  const load = useCallback(async () => {
    setError('')
    try {
      const data = await teamRequest<TeamDigestView>(target, '/digest')
      setView(data)
      if (data?.config) {
        setCadence(data.config.cadence || 'daily')
        setTime(data.config.time || '08:00')
        setZone(data.config.timezone || myZone)
      }
    } catch (e) {
      setError(teamFailure(e).message || 'Could not load Daily digest settings.')
    } finally {
      setLoading(false)
    }
  }, [target.project, target.connection, myZone]) // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    void load()
    const onUpdate = () => void load()
    window.addEventListener('agentworks:team-updated', onUpdate)
    return () => window.removeEventListener('agentworks:team-updated', onUpdate)
  }, [load, refreshKey])

  // Poll while server digest run is active.
  const runStatus = view?.config.last_run_status
  useEffect(() => {
    if (runStatus !== 'running') return
    const timer = window.setInterval(() => {
      if (!document.hidden) void load()
    }, 2500)
    return () => window.clearInterval(timer)
  }, [load, runStatus])

  const triggerRun = async () => {
    setRunning(true)
    setError('')
    setNotice('')
    try {
      const data = await teamRequest<TeamDigestView>(target, '/digest/run', 'POST', { action: 'run' })
      setView(data)
      if (data.config.last_run_status === 'nothing_new') {
        setNotice('Nothing new since the last digest — no agent turn was used.')
      }
    } catch (e) {
      setError(teamFailure(e).message || 'Could not start Daily digest.')
    } finally {
      setRunning(false)
    }
  }

  const cancelRun = async () => {
    setRunning(true)
    setError('')
    try {
      const data = await teamRequest<TeamDigestView>(target, '/digest/run', 'POST', { action: 'cancel' })
      setView(data)
    } catch (e) {
      setError(teamFailure(e).message || 'Could not cancel Daily digest.')
    } finally {
      setRunning(false)
    }
  }

  const saveSchedule = async (nextEnabled: boolean, nextCadence = cadence, nextTime = time, nextZone = zone) => {
    setSaving(true)
    setError('')
    setNotice('')
    try {
      const scheduleName = view?.schedule_name || 'Daily team digest'
      const scheduleMessage = view?.schedule_message || 'Run the scheduled Daily team digest via team_sync action=digest digest_op=run.'
      const cronExpr = cronFor(nextCadence, nextTime)
      let jobId = view?.config.schedule_job_id || ''

      // Keep one real Crew schedule in sync for this Team.
      if (nextEnabled) {
        if (jobId) {
          try {
            await schedulerApi.updateJob(jobId, {
              name: scheduleName,
              cron_expression: cronExpr,
              timezone: nextZone,
              messages: [scheduleMessage],
              enabled: true,
            })
          } catch {
            jobId = ''
          }
        }
        if (!jobId) {
          const created = await schedulerApi.createJob({
            name: scheduleName,
            description: 'Daily team digest writing team/digests/<date>.md, team/DECISIONS.md, and team/MEMORY.md.',
            entity_type: 'product',
            product_profile_id: 'work',
            product_project_id: projectId,
            cron_expression: cronExpr,
            timezone: nextZone,
            messages: [scheduleMessage],
            enabled: true,
          })
          jobId = created.id
        }
      } else if (jobId) {
        try {
          await schedulerApi.updateJob(jobId, { enabled: false })
        } catch {
          // Schedule may belong to another teammate or online project.
        }
      }

      const saved = await teamRequest<TeamDigestView['config']>(target, '/digest/config', 'PUT', {
        enabled: nextEnabled,
        cadence: nextCadence,
        time: nextTime,
        timezone: nextZone,
        schedule_job_id: jobId,
      })
      setView(prev => (prev ? { ...prev, config: saved } : prev))
      setEditing(false)
      setNotice(nextEnabled ? `Daily digest scheduled (${cadenceLabel(nextCadence, nextTime)}).` : 'Daily digest schedule paused.')
    } catch (e) {
      setError(teamFailure(e).message || 'Could not save Daily digest schedule.')
    } finally {
      setSaving(false)
    }
  }

  const cfg = view?.config
  const placement = view?.placement
  const counts = view?.counts
  const isActiveRun = cfg?.last_run_status === 'running'
  const lastRunSummary = (() => {
    if (!cfg) return 'Not run yet'
    if (cfg.last_run_status === 'running') {
      return `Running with ${cfg.active_writer_name || 'digest agent'}…`
    }
    if (cfg.last_run_status === 'nothing_new') {
      return 'Checked · nothing new (0 turns spent)'
    }
    if (cfg.last_run_status === 'done' && cfg.last_run_at) {
      const parts = [
        cfg.last_run_date || 'Done',
        `${cfg.last_run_turns || 0} turns`,
        `${cfg.last_decisions_added || 0} decisions`,
        `${cfg.last_facts_added || 0} facts`,
      ]
      return parts.join(' · ')
    }
    if (cfg.last_run_status === 'failed' || cfg.last_run_status === 'refused') {
      return cfg.last_run_error || 'Last run did not finish'
    }
    return 'Not run yet'
  })()

  return (
    <li className="rounded-xl border border-border bg-muted/20">
      <button
        type="button"
        aria-expanded={open}
        onClick={() => setOpen(!open)}
        className="flex w-full items-center gap-3 px-3 py-2.5 text-left"
      >
        <CalendarClock className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
        <span className="min-w-0 flex-1">
          <span className="flex items-center gap-1.5">
            <span className="truncate font-medium">Daily digest</span>
            <span className="shrink-0 rounded border border-border px-1.5 text-[10px] text-muted-foreground">
              {cfg?.enabled ? cadenceLabel(cfg.cadence, cfg.time) : 'Off · Run on demand'}
            </span>
          </span>
          <span className="block truncate text-xs text-muted-foreground">
            Writes daily team summary, team/DECISIONS.md, and team/MEMORY.md
          </span>
        </span>
        <span className="shrink-0 text-[11px] text-muted-foreground">
          {counts ? `${counts.whole_chat + counts.summaries_only} agents` : loading ? 'Loading…' : ''}
        </span>
      </button>

      {open && (
        <div className="space-y-2.5 border-t border-border px-3 py-3 text-xs">
          {error && <p role="alert" className="rounded-lg border border-destructive/35 bg-destructive/10 px-2.5 py-1.5 text-destructive">{error}</p>}
          {notice && <p role="status" className="text-muted-foreground">{notice}</p>}

          {view && cfg && placement && counts && (
            <div className="divide-y divide-border rounded-lg border border-border bg-card px-3">
              <div className="flex flex-wrap items-center gap-2 py-2">
                <span className="text-muted-foreground">Runs</span>
                <span className="flex-1" />
                <span className="font-medium text-foreground">{cadenceLabel(cfg.cadence, cfg.time)}</span>
                <button
                  type="button"
                  onClick={() => setEditing(v => !v)}
                  className="rounded border border-border px-2 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground"
                >
                  {editing ? 'Close' : 'Change'}
                </button>
                <Switch
                  checked={cfg.enabled}
                  disabled={saving}
                  onCheckedChange={checked => void saveSchedule(checked)}
                  aria-label="Enable Daily team digest schedule"
                />
              </div>

              {editing && (
                <div className="flex flex-wrap items-center gap-2 py-2 text-[11.5px]">
                  <select
                    aria-label="Digest cadence"
                    value={cadence}
                    onChange={e => setCadence(e.target.value as TeamMemoryCadence)}
                    className="rounded border border-border bg-background px-2 py-1 text-foreground"
                  >
                    <option value="daily">Every day</option>
                    <option value="weekdays">Weekdays</option>
                    <option value="weekly">Weekly</option>
                  </select>
                  <input
                    aria-label="Digest time"
                    type="time"
                    value={time}
                    onChange={e => setTime(e.target.value)}
                    className="rounded border border-border bg-background px-2 py-1 text-foreground"
                  />
                  <input
                    aria-label="Digest timezone"
                    type="text"
                    value={zone}
                    onChange={e => setZone(e.target.value)}
                    className="w-36 rounded border border-border bg-background px-2 py-1 text-foreground"
                  />
                  <button
                    type="button"
                    disabled={saving}
                    onClick={() => void saveSchedule(true, cadence, time, zone)}
                    className="rounded bg-primary px-2.5 py-1 font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
                  >
                    {saving ? 'Saving…' : 'Save schedule'}
                  </button>
                </div>
              )}

              <div className="flex flex-wrap items-center gap-2 py-2">
                <span className="text-muted-foreground">Where</span>
                <span className="flex-1" />
                <span className="text-right text-foreground">{placement.where_line}</span>
              </div>

              <div className="flex flex-wrap items-center gap-2 py-2">
                <span className="text-muted-foreground">Reads</span>
                <span className="flex-1" />
                <span className="text-right text-foreground">
                  New turns since last digest from <strong>{counts.whole_chat}</strong> Whole-chat and <strong>{counts.summaries_only}</strong> Summaries-only agents
                </span>
              </div>

              <div className="flex flex-wrap items-center gap-2 py-2">
                <span className="text-muted-foreground">Writes</span>
                <span className="flex-1" />
                <span className="text-right text-foreground">
                  Team summary · <code>team/DECISIONS.md</code> · <code>team/MEMORY.md</code>
                </span>
              </div>

              <div className="flex flex-wrap items-center gap-2 py-2">
                <span className="text-muted-foreground">Paid by</span>
                <span className="flex-1" />
                <span className="text-right text-foreground">{placement.paid_by}</span>
              </div>

              <div className="flex flex-wrap items-center gap-2 py-2">
                <span className="text-muted-foreground">Last run</span>
                <span className="flex-1" />
                <span className="text-foreground">{lastRunSummary}</span>
                {isActiveRun ? (
                  <button
                    type="button"
                    disabled={running}
                    onClick={() => void cancelRun()}
                    className="inline-flex items-center gap-1 rounded-md border border-border bg-background px-2 py-1 font-medium text-foreground hover:bg-muted disabled:opacity-50"
                  >
                    <Square className="h-2.5 w-2.5 fill-current" /> Cancel
                  </button>
                ) : (
                  <button
                    type="button"
                    disabled={running}
                    onClick={() => void triggerRun()}
                    className="inline-flex items-center gap-1 rounded-md border border-border bg-background px-2.5 py-1 font-medium text-foreground hover:bg-muted disabled:opacity-50"
                  >
                    {running ? <Loader2 className="h-3 w-3 animate-spin" /> : <Play className="h-3 w-3" />}
                    Run now
                  </button>
                )}
              </div>
            </div>
          )}

          {placement?.no_online_note && (
            <p className="text-[11px] text-muted-foreground">{placement.no_online_note}</p>
          )}
        </div>
      )}
    </li>
  )
}
