import { useCallback, useEffect, useState } from 'react'
import { CalendarClock, Loader2, Pencil, Play, Square } from 'lucide-react'
import { Switch } from '../../components/ui/Switch'
import { isLocalDeployment } from '../productSurfaceConfig'
import {
  saveTeamDigestSchedule,
  teamFailure,
  teamRequest,
  type TeamDigestCadence,
  type TeamDigestConfig,
  type TeamDigestPlacement,
  type TeamDigestScheduleWhere,
  type TeamDigestView,
  type TeamTarget,
} from './teamApi'

const DIGEST_INSTRUCTIONS_PATH = 'team/DIGEST.md'
const DIGEST_INSTRUCTIONS_STARTER = `# Team Digest Instructions

<!-- Optional instructions for the Daily team digest, Catch me up, and Ask the team (kept under 4 KB).
     Fixed safety rules always apply: verified Team data only, no Private/Only-me chats, follow owner_guidance, never quote Summaries-only chats, no secrets. -->

## Focus
- Highlight customer-facing blockers, deploys, and PRs waiting on review.

## Sections and length
- Keep each bullet to one short line with a PR or issue link.

## Decisions and team knowledge
- Record only decisions that change how the team builds, ships, or operates.
- Add durable facts, how-tos, and root-cause gotchas to team/KNOWLEDGE.md.
`

function formatBytesKB(bytes: number): string {
  if (bytes <= 0) return '0 B'
  if (bytes < 1024) return `${bytes} B`
  return `${(bytes / 1024).toFixed(1)} KB`
}

export function formatDigestCadenceLabel(cadence: TeamDigestCadence, time: string): string {
  const day = cadence === 'weekdays' ? 'Weekdays' : cadence === 'weekly' ? 'Every week' : 'Every day'
  return `${day} at ${time || '08:00'}`
}

const cadenceLabel = formatDigestCadenceLabel

/** Reusable inline schedule editor shared by Team › Today and Team › Kit › Daily digest. */
export function TeamDigestScheduleEditor({
  target,
  projectId,
  teamName,
  config,
  placement,
  onSaved,
  onCancel,
}: {
  target: TeamTarget
  projectId: string
  teamName?: string
  config: TeamDigestConfig
  placement: TeamDigestPlacement
  onSaved: (saved: TeamDigestConfig, notice: string) => void
  onCancel?: () => void
}) {
  const myZone = Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
  const canScheduleMac = isLocalDeployment() && Boolean(target.connection)
  const hasOnline = Boolean(placement.has_online_project || placement.online_project_id)
  const initialWhere: TeamDigestScheduleWhere =
    config.schedule_mode === 'mac' || (!hasOnline && canScheduleMac) ? 'mac' : 'online'

  const [enabled, setEnabled] = useState(config.enabled)
  const [cadence, setCadence] = useState<TeamDigestCadence>(config.cadence || 'daily')
  const [time, setTime] = useState(config.time || '08:00')
  const [zone, setZone] = useState(config.timezone || myZone)
  const [where, setWhere] = useState<TeamDigestScheduleWhere>(initialWhere)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')

  useEffect(() => {
    setEnabled(config.enabled)
    setCadence(config.cadence || 'daily')
    setTime(config.time || '08:00')
    setZone(config.timezone || myZone)
    setWhere(config.schedule_mode === 'mac' || (!hasOnline && canScheduleMac) ? 'mac' : 'online')
  }, [config.enabled, config.cadence, config.time, config.timezone, config.schedule_mode, hasOnline, canScheduleMac, myZone])

  const submit = async (nextEnabled: boolean) => {
    setSaving(true)
    setError('')
    try {
      const saved = await saveTeamDigestSchedule(target, projectId, {
        enabled: nextEnabled,
        cadence,
        time,
        timezone: zone,
        where,
        team_name: teamName,
      })
      const whereNote = where === 'mac' ? 'on this Mac' : 'on the online project'
      onSaved(
        saved,
        nextEnabled
          ? `Daily digest scheduled (${cadenceLabel(cadence, time)}, ${whereNote}).`
          : 'Daily digest schedule paused.',
      )
    } catch (e) {
      setError(teamFailure(e).message || 'Could not save Daily digest schedule.')
    } finally {
      setSaving(false)
    }
  }

  return (
    <div className="space-y-2.5 rounded-lg border border-border bg-muted/20 p-2.5 text-[11.5px]">
      {error && (
        <p role="alert" className="rounded-md border border-destructive/35 bg-destructive/10 px-2.5 py-1.5 text-destructive">
          {error}
        </p>
      )}
      <div className="flex flex-wrap items-center gap-2">
        <select
          aria-label="Digest cadence"
          value={cadence}
          onChange={e => setCadence(e.target.value as TeamDigestCadence)}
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
        <span className="ml-auto inline-flex items-center gap-1.5 text-muted-foreground">
          <span>{enabled ? 'On' : 'Off'}</span>
          <Switch
            checked={enabled}
            disabled={saving}
            onCheckedChange={setEnabled}
            aria-label="Schedule enabled"
          />
        </span>
      </div>

      <div className="space-y-1.5" role="radiogroup" aria-label="Where the Daily digest runs">
        <span className="block text-[11px] font-medium text-muted-foreground">Where it runs</span>
        {canScheduleMac && (
          <label
            className={`flex cursor-pointer items-start gap-2 rounded-lg border px-2.5 py-2 ${
              where === 'mac' ? 'border-foreground bg-card' : 'border-border bg-background/70'
            }`}
          >
            <input
              type="radio"
              name={`digest-where-${projectId}`}
              value="mac"
              checked={where === 'mac'}
              onChange={() => setWhere('mac')}
              className="mt-0.5"
            />
            <span className="min-w-0 flex-1">
              <span className="flex flex-wrap items-center gap-1.5 font-medium text-foreground">
                <span>This Mac</span>
                {!hasOnline && (
                  <span className="rounded-full border border-emerald-500/35 bg-emerald-500/10 px-1.5 py-0.5 text-[10px] font-medium leading-none text-emerald-700 dark:text-emerald-400">
                    No online project needed
                  </span>
                )}
              </span>
              <span className="block text-[11px] text-muted-foreground">
                Creates one normal schedule in this Mac project. Runs while your Mac is on; teammates see who owns it so nobody makes duplicates.
              </span>
            </span>
          </label>
        )}
        <label
          className={`flex items-start gap-2 rounded-lg border px-2.5 py-2 ${
            hasOnline ? 'cursor-pointer' : 'cursor-not-allowed opacity-60'
          } ${where === 'online' ? 'border-foreground bg-card' : 'border-border bg-background/70'}`}
        >
          <input
            type="radio"
            name={`digest-where-${projectId}`}
            value="online"
            disabled={!hasOnline}
            checked={where === 'online'}
            onChange={() => setWhere('online')}
            className="mt-0.5"
          />
          <span className="min-w-0 flex-1">
            <span className="block font-medium text-foreground">
              Online project (24/7){placement.online_project_name ? ` · ${placement.online_project_name}` : ''}
            </span>
            <span className="block text-[11px] text-muted-foreground">
              {hasOnline
                ? 'Runs while laptops are off using the online project’s AI account.'
                : 'No online project in this Team yet. Add one later to run 24/7 while Macs are off.'}
            </span>
          </span>
        </label>
      </div>

      <div className="flex items-center justify-end gap-2">
        {onCancel && (
          <button
            type="button"
            disabled={saving}
            onClick={onCancel}
            className="rounded border border-border bg-background px-2.5 py-1 text-muted-foreground hover:bg-muted hover:text-foreground"
          >
            Cancel
          </button>
        )}
        <button
          type="button"
          disabled={saving}
          onClick={() => void submit(enabled)}
          className="inline-flex items-center gap-1 rounded bg-primary px-2.5 py-1 font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
        >
          {saving && <Loader2 className="h-3 w-3 animate-spin" />}
          {saving ? 'Saving…' : 'Save schedule'}
        </button>
      </div>
    </div>
  )
}

/**
 * Team › Kit › Daily digest (#5143, #5220).
 * One scheduled job per Team (default every day at 08:00) that reads new Whole-chat and
 * Summaries-only turns and writes team/digests/<date>.md, team/DECISIONS.md, and team/KNOWLEDGE.md.
 */
export function TeamDigestKit({
  target,
  projectId,
  refreshKey,
}: {
  target: TeamTarget
  projectId?: string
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
  const [cadence, setCadence] = useState<TeamDigestCadence>('daily')
  const [time, setTime] = useState('08:00')
  const [zone, setZone] = useState(myZone)
  const [saving, setSaving] = useState(false)

  // Optional team/DIGEST.md instructions editor (#5183)
  const [editingInstructions, setEditingInstructions] = useState(false)
  const [instructionsDraft, setInstructionsDraft] = useState('')
  const [savingInstructions, setSavingInstructions] = useState(false)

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
      const canScheduleMac = isLocalDeployment() && Boolean(target.connection)
      const hasOnline = Boolean(view?.placement?.has_online_project || view?.placement?.online_project_id)
      const nextWhere: TeamDigestScheduleWhere =
        view?.config?.schedule_mode === 'mac' || (!hasOnline && canScheduleMac) ? 'mac' : 'online'
      const saved = await saveTeamDigestSchedule(target, projectId || target.project, {
        enabled: nextEnabled,
        cadence: nextCadence,
        time: nextTime,
        timezone: nextZone,
        where: nextWhere,
        team_name: view?.team_name,
      })
      setView(prev => (prev ? { ...prev, config: saved } : prev))
      setEditing(false)
      setNotice(nextEnabled ? `Daily digest scheduled (${cadenceLabel(nextCadence, nextTime)}).` : 'Daily digest schedule paused.')
      void load()
    } catch (e) {
      setError(teamFailure(e).message || 'Could not save Daily digest schedule.')
    } finally {
      setSaving(false)
    }
  }

  const saveInstructions = async () => {
    setSavingInstructions(true)
    setError('')
    setNotice('')
    try {
      const base = view?.instructions?.hash || ''
      const transfer = typeof crypto !== 'undefined' && crypto.randomUUID ? crypto.randomUUID() : String(Date.now())
      await teamRequest(
        target,
        `/file?path=${encodeURIComponent(DIGEST_INSTRUCTIONS_PATH)}&base=${encodeURIComponent(base)}&transfer=${encodeURIComponent(transfer)}`,
        'PUT',
        instructionsDraft,
        true,
      )
      setEditingInstructions(false)
      setNotice(instructionsDraft.trim() ? 'Saved team/DIGEST.md for the whole Team.' : 'Cleared team/DIGEST.md (using default digest instructions).')
      window.dispatchEvent(new Event('agentworks:team-updated'))
      await load()
    } catch (e) {
      setError(teamFailure(e).message || 'Could not save team/DIGEST.md.')
    } finally {
      setSavingInstructions(false)
    }
  }

  const cfg = view?.config
  const placement = view?.placement
  const counts = view?.counts
  const inst = view?.instructions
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
            Writes daily team summary, team/DECISIONS.md, and team/KNOWLEDGE.md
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
                <div className="py-2">
                  <TeamDigestScheduleEditor
                    target={target}
                    projectId={projectId || target.project}
                    teamName={view.team_name}
                    config={cfg}
                    placement={placement}
                    onCancel={() => setEditing(false)}
                    onSaved={(saved, msg) => {
                      setView(prev => (prev ? { ...prev, config: saved } : prev))
                      setEditing(false)
                      setNotice(msg)
                      void load()
                    }}
                  />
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
                  Team summary · <code>team/DECISIONS.md</code> · <code>team/KNOWLEDGE.md</code>
                </span>
              </div>

              <div className="flex flex-wrap items-center gap-2 py-2">
                <span className="text-muted-foreground">Paid by</span>
                <span className="flex-1" />
                <span className="text-right text-foreground">{placement.paid_by}</span>
              </div>

              <div className="flex flex-wrap items-center gap-2 py-2">
                <span className="text-muted-foreground">Instructions</span>
                <span className="flex-1" />
                <span className="text-right text-foreground">
                  {inst?.exists ? (
                    <>
                      <code>{DIGEST_INSTRUCTIONS_PATH}</code> · In use ({formatBytesKB(inst.bytes)})
                      {inst.truncated && (
                        <span className="ml-1 text-amber-700 dark:text-amber-300">· truncated at 4 KB</span>
                      )}
                    </>
                  ) : (
                    <span className="text-muted-foreground">Default</span>
                  )}
                </span>
                <button
                  type="button"
                  onClick={() => {
                    if (!editingInstructions) {
                      setInstructionsDraft(inst?.exists && inst.content ? inst.content : DIGEST_INSTRUCTIONS_STARTER)
                    }
                    setEditingInstructions(v => !v)
                  }}
                  className="inline-flex items-center gap-1 rounded border border-border px-2 py-0.5 text-[11px] font-medium text-primary hover:bg-muted"
                >
                  <Pencil className="h-2.5 w-2.5" />
                  {editingInstructions ? 'Close' : 'Edit instructions'}
                </button>
              </div>

              {editingInstructions && (
                <div className="space-y-2 py-2.5">
                  <p className="text-[11px] text-muted-foreground">
                    Edit <code>{DIGEST_INSTRUCTIONS_PATH}</code> to steer focus, sections, decisions, length, and tone for Daily digest, Catch me up, and Ask the team (capped at 4 KB). Fixed safety rules always apply.
                  </p>
                  <textarea
                    aria-label="Team digest instructions"
                    rows={8}
                    value={instructionsDraft}
                    onChange={e => setInstructionsDraft(e.target.value)}
                    className="w-full rounded-lg border border-border bg-background p-2 font-mono text-[11.5px] text-foreground focus:outline-none focus:ring-2 focus:ring-ring"
                  />
                  <div className="flex items-center justify-between gap-2 text-[11px]">
                    <span className={new Blob([instructionsDraft]).size > 4096 ? 'text-amber-700 dark:text-amber-300' : 'text-muted-foreground'}>
                      {formatBytesKB(new Blob([instructionsDraft]).size)} / 4.0 KB
                    </span>
                    <div className="flex items-center gap-2">
                      <button
                        type="button"
                        disabled={savingInstructions}
                        onClick={() => setEditingInstructions(false)}
                        className="rounded border border-border bg-background px-2.5 py-1 text-muted-foreground hover:bg-muted hover:text-foreground"
                      >
                        Cancel
                      </button>
                      <button
                        type="button"
                        disabled={savingInstructions}
                        onClick={() => void saveInstructions()}
                        className="inline-flex items-center gap-1 rounded bg-primary px-2.5 py-1 font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
                      >
                        {savingInstructions && <Loader2 className="h-3 w-3 animate-spin" />}
                        Save instructions
                      </button>
                    </div>
                  </div>
                </div>
              )}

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
