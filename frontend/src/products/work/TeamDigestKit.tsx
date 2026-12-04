import { useEffect, useState } from 'react'
import { Loader2 } from 'lucide-react'
import { Switch } from '../../components/ui/Switch'
import { isLocalDeployment } from '../productSurfaceConfig'
import {
  saveTeamDigestSchedule,
  teamFailure,
  type TeamDigestCadence,
  type TeamDigestConfig,
  type TeamDigestPlacement,
  type TeamDigestScheduleWhere,
  type TeamDigestView,
  type TeamTarget,
} from './teamApi'

export function formatDigestCadenceLabel(cadence: TeamDigestCadence, time: string): string {
  const day = cadence === 'weekdays' ? 'Weekdays' : cadence === 'weekly' ? 'Every week' : 'Every day'
  return `${day} at ${time || '08:00'}`
}

/**
 * Daily team digest settings drawer rendered inside Team › Today (#5666, #5688).
 * Lets anyone in the Team toggle, schedule (This Mac or Online project), and inspect
 * what the digest reads, writes, and runs on.
 */
export function TeamDigestScheduleEditor({
  target,
  projectId,
  teamName,
  config,
  placement,
  counts,
  onSaved,
  onCancel,
}: {
  target: TeamTarget
  projectId: string
  teamName?: string
  config: TeamDigestConfig
  placement: TeamDigestPlacement
  counts?: TeamDigestView['counts']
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
          ? `Daily digest scheduled (${formatDigestCadenceLabel(cadence, time)}, ${whereNote}).`
          : 'Daily digest schedule paused.',
      )
    } catch (e) {
      setError(teamFailure(e).message || 'Could not save Daily digest schedule.')
    } finally {
      setSaving(false)
    }
  }

  return (
    <div className="space-y-2.5 rounded-lg border border-border bg-muted/20 p-3 text-[11.5px]">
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

      {/* Digest scope & output details moved from Kit (#5688) */}
      <dl className="divide-y divide-border/60 rounded-lg border border-border/70 bg-background/60 px-2.5 py-1 text-[11px]">
        {counts && (
          <div className="flex flex-wrap items-baseline justify-between gap-2 py-1.5">
            <dt className="text-muted-foreground">Reads</dt>
            <dd className="text-right text-foreground">
              New turns from <strong>{counts.whole_chat}</strong> Whole-chat and <strong>{counts.summaries_only}</strong> Summaries-only agents
              {counts.private > 0 ? <span className="text-muted-foreground"> ({counts.private} private not read)</span> : null}
            </dd>
          </div>
        )}
        <div className="flex flex-wrap items-baseline justify-between gap-2 py-1.5">
          <dt className="text-muted-foreground">Writes</dt>
          <dd className="text-right text-foreground">Team summary · team/DECISIONS.md · team/KNOWLEDGE.md</dd>
        </div>
        {placement.paid_by && (
          <div className="flex flex-wrap items-baseline justify-between gap-2 py-1.5">
            <dt className="text-muted-foreground">Paid by</dt>
            <dd className="text-right text-foreground">{placement.paid_by}</dd>
          </div>
        )}
      </dl>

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
