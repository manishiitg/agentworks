import { useCallback, useEffect, useRef, useState } from 'react'
import { Brain, Check, Copy, Loader2, Pencil, Square } from 'lucide-react'
import { shortAgo } from '../../components/chat/AgentIcon'
import { Switch } from '../../components/ui/Switch'
import { schedulerApi } from '../../api/scheduler'
import { sendToOpenChat } from '../../utils/agentPurposeDraft'
import { openCrewAccess } from './MacSharedAgents'
import {
  teamFailure,
  teamRequest,
  type TeamMemoryCadence,
  type TeamMemoryConfig,
  type TeamMemoryDistillBrief,
  type TeamTarget,
} from './teamApi'

const MEMORY_PATH = 'team/MEMORY.md'
const MEMORY_TEMPLATE = () => {
  const today = new Date().toISOString().slice(0, 10)
  return `# Team Memory\n\n## ${today} — Topic\n- **Summary:** \n- **Details:** \n`
}

function cadenceLabel(cadence: TeamMemoryCadence, time: string): string {
  const day = cadence === 'weekdays' ? 'Weekdays' : cadence === 'weekly' ? 'Every week' : 'Every day'
  return `${day} at ${time || '21:00'}`
}

function cronFor(cadence: TeamMemoryCadence, time: string): string {
  const [hStr, mStr] = (time || '21:00').split(':')
  const h = Number.isFinite(Number(hStr)) ? Number(hStr) : 21
  const m = Number.isFinite(Number(mStr)) ? Number(mStr) : 0
  const dow = cadence === 'weekdays' ? '1-5' : cadence === 'weekly' ? '0' : '*'
  return `${m} ${h} * * ${dow}`
}

function formatKB(bytes: number): string {
  return (bytes / 1024).toFixed(bytes < 10240 ? 1 : 0)
}

function sleep(ms: number, signal?: AbortSignal): Promise<void> {
  return new Promise((resolve, reject) => {
    const timer = window.setTimeout(resolve, ms)
    signal?.addEventListener('abort', () => {
      window.clearTimeout(timer)
      reject(new DOMException('Aborted', 'AbortError'))
    }, { once: true })
  })
}

export function TeamMemory({
  target,
  projectId,
  refreshKey,
}: {
  target: TeamTarget
  projectId: string
  refreshKey: number
}) {
  const [open, setOpen] = useState(false)
  const [period, setPeriod] = useState<'day' | 'week'>('day')
  const [brief, setBrief] = useState<TeamMemoryDistillBrief | null>(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')

  // Distill run state
  const [distilling, setDistilling] = useState(false)
  const [distillResult, setDistillResult] = useState('')
  const [noAgentPrompt, setNoAgentPrompt] = useState('')
  const runRef = useRef<{ abort: AbortController; inbox?: string; message?: string } | null>(null)

  // Manual edit state
  const [editing, setEditing] = useState(false)
  const [draft, setDraft] = useState('')
  const [savingFile, setSavingFile] = useState(false)
  const [copied, setCopied] = useState(false)

  // Auto-distill schedule form state
  const myZone = Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
  const [schedEditing, setSchedEditing] = useState(false)
  const [cadence, setCadence] = useState<TeamMemoryCadence>('daily')
  const [time, setTime] = useState('21:00')
  const [zone, setZone] = useState(myZone)
  const [savingSched, setSavingSched] = useState(false)

  const load = useCallback(async (nextPeriod: 'day' | 'week' = period) => {
    setLoading(true)
    setError('')
    try {
      const data = await teamRequest<TeamMemoryDistillBrief>(
        target,
        `/memory/distill?period=${encodeURIComponent(nextPeriod)}`,
      )
      setBrief(data)
      if (data?.config) {
        setCadence(data.config.cadence || 'daily')
        setTime(data.config.time || '21:00')
        setZone(data.config.timezone || myZone)
      }
    } catch (e) {
      setError(teamFailure(e).message || 'Could not load Team memory.')
    } finally {
      setLoading(false)
    }
  }, [target.project, target.connection, period, myZone]) // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    void load(period)
    const onUpdate = () => void load(period)
    window.addEventListener('agentworks:team-updated', onUpdate)
    return () => {
      window.removeEventListener('agentworks:team-updated', onUpdate)
    }
  }, [load, period, refreshKey])

  useEffect(() => () => {
    runRef.current?.abort.abort()
  }, [])

  const stopDistill = async () => {
    const run = runRef.current
    if (!run) return
    run.abort.abort()
    runRef.current = null
    setDistilling(false)
    if (run.inbox) {
      try {
        const { teamAgentMail } = await import('./TeamAgentAsk')
        await teamAgentMail(target, {
          action: 'stop',
          inbox_id: run.inbox,
          ...(run.message ? { message_id: run.message } : {}),
        })
      } catch {
        // best effort stop
      }
    }
    setNotice('Distillation stopped.')
  }

  const runDistill = async () => {
    setDistilling(true)
    setDistillResult('')
    setNoAgentPrompt('')
    setError('')
    setNotice('')
    const abort = new AbortController()
    runRef.current = { abort }
    try {
      const fresh = await teamRequest<TeamMemoryDistillBrief>(
        target,
        `/memory/distill?period=${encodeURIComponent(period)}`,
      )
      setBrief(fresh)
      const sender = fresh.own_agents?.[0]
      if (!sender) {
        // Fallback: try sending to currently open project chat before showing refusal.
        if (sendToOpenChat(projectId, fresh.prompt)) {
          setNotice('Sent distill request to your open agent chat. Refresh once it finishes saving team/MEMORY.md.')
        } else {
          setNoAgentPrompt(fresh.prompt)
        }
        return
      }
      const { teamAgentMail } = await import('./TeamAgentAsk')
      const submissionId = typeof crypto !== 'undefined' && crypto.randomUUID ? crypto.randomUUID() : String(Date.now())
      const ask = await teamAgentMail(target, {
        action: 'ask',
        target: sender.address,
        message: fresh.prompt,
        submission_id: submissionId,
      })
      const inbox = ask.inbox_id
      const message = ask.message_id
      if (!inbox) {
        setNotice(`Sent distill request to ${sender.name}.`)
        return
      }
      runRef.current = { abort, inbox, message }
      let cursor = 0
      const deadline = Date.now() + 180_000
      while (Date.now() < deadline && !abort.signal.aborted) {
        await sleep(2000, abort.signal)
        const res = await teamAgentMail(target, {
          action: 'read',
          inbox_id: inbox,
          after: cursor,
          limit: 20,
        })
        cursor = res.next_cursor || cursor
        const reply = (res.messages ?? []).find(m => m.message && m.message_id !== message)
        if (reply?.message) {
          setDistillResult(reply.message)
          window.dispatchEvent(new Event('agentworks:team-updated'))
          await load(period)
          return
        }
      }
      if (!abort.signal.aborted) {
        setNotice(`${sender.name} is still working on distillation. Refresh in a moment to see updates.`)
      }
    } catch (e) {
      if ((e as Error)?.name !== 'AbortError') {
        setError(teamFailure(e).message || 'Could not run distillation.')
      }
    } finally {
      if (runRef.current?.abort === abort) runRef.current = null
      setDistilling(false)
    }
  }

  const saveFile = async () => {
    setSavingFile(true)
    setError('')
    setNotice('')
    try {
      const base = brief?.memory.hash || ''
      const transfer = typeof crypto !== 'undefined' && crypto.randomUUID ? crypto.randomUUID() : String(Date.now())
      await teamRequest(
        target,
        `/file?path=${encodeURIComponent(MEMORY_PATH)}&base=${encodeURIComponent(base)}&transfer=${encodeURIComponent(transfer)}`,
        'PUT',
        draft,
        true,
      )
      setEditing(false)
      setNotice('Saved team/MEMORY.md for the whole Team.')
      window.dispatchEvent(new Event('agentworks:team-updated'))
      await load(period)
    } catch (e) {
      setError(teamFailure(e).message || 'Could not save team/MEMORY.md.')
    } finally {
      setSavingFile(false)
    }
  }

  const saveSchedule = async (enable: boolean) => {
    setSavingSched(true)
    setError('')
    setNotice('')
    try {
      const nextCadence: TeamMemoryCadence = cadence || 'daily'
      const nextTime = time || '21:00'
      const nextZone = zone || myZone
      const nextCron = cronFor(nextCadence, nextTime)
      const scheduleName = brief?.config.schedule_name || 'Distill Team memory'
      const nextPeriod: 'day' | 'week' = nextCadence === 'weekly' ? 'week' : 'day'
      const baseMsg = brief?.config.schedule_message ||
        `Run scheduled Team memory distillation: call team_sync with action="memory_distill" and period="${nextPeriod}", merge only durable shared facts into team/MEMORY.md, prune stale entries, and stay quiet if nothing durable changed.`
      const scheduleMsg = baseMsg.replace(/period="(day|week)"/, `period="${nextPeriod}"`)

      let jobId = brief?.config.runner_you ? (brief.config.schedule_job_id || '') : ''
      if (enable) {
        // Find existing "Distill Team memory" job in this project to update instead of duplicating.
        let existingId = jobId
        try {
          const list = await schedulerApi.listJobs({ entity_type: 'product', limit: 200 })
          const prefix = `product-project:work:${projectId}:`
          const match = list.jobs.find(j =>
            (existingId && j.id === existingId) ||
            (j.id.startsWith(prefix) && j.name.trim().toLowerCase() === scheduleName.toLowerCase()),
          )
          existingId = match?.id || ''
        } catch {
          // proceed with create if list fails
        }
        if (existingId) {
          await schedulerApi.updateJob(existingId, {
            name: scheduleName,
            cron_expression: nextCron,
            timezone: nextZone,
            messages: [scheduleMsg],
            enabled: true,
          })
          jobId = existingId
        } else {
          const created = await schedulerApi.createJob({
            name: scheduleName,
            description: 'Automatically distills shared Team activity into team/MEMORY.md.',
            entity_type: 'product',
            product_profile_id: 'work',
            product_project_id: projectId,
            cron_expression: nextCron,
            timezone: nextZone,
            messages: [scheduleMsg],
            enabled: true,
          })
          jobId = created.id
        }
      } else if (jobId) {
        try {
          await schedulerApi.disableJob(jobId)
        } catch {
          // schedule may already have been deleted locally
        }
      }

      const saved = await teamRequest<TeamMemoryConfig>(target, '/memory/config', 'PUT', {
        enabled: enable,
        cadence: nextCadence,
        time: nextTime,
        timezone: nextZone,
        ...(jobId ? { schedule_job_id: jobId } : {}),
      })
      setBrief(prev => (prev ? { ...prev, config: saved } : prev))
      setSchedEditing(false)
      setNotice(enable ? `Auto-distill on: ${cadenceLabel(saved.cadence, saved.time)}.` : 'Auto-distill turned off.')
      window.dispatchEvent(new Event('agentworks:team-updated'))
    } catch (e) {
      setError(teamFailure(e).message || 'Could not update auto-distill schedule.')
    } finally {
      setSavingSched(false)
    }
  }

  const copyText = async (text: string, label: string) => {
    try {
      await navigator.clipboard.writeText(text)
      setCopied(true)
      setNotice(`Copied ${label}.`)
      window.setTimeout(() => setCopied(false), 1800)
    } catch {
      setNotice('Could not copy to clipboard.')
    }
  }

  const cfg = brief?.config
  const mem = brief?.memory
  const autoOn = Boolean(cfg?.enabled)
  const truncated = Boolean(mem?.truncated)
  const zones = [...new Set([myZone, cfg?.timezone, 'UTC'].filter((z): z is string => Boolean(z)))]

  const metaLine = loading && !brief
    ? 'Loading shared Team memory…'
    : mem?.exists
      ? [
          `Shared durable facts in ${MEMORY_PATH}`,
          `${formatKB(mem.bytes)} KB`,
          mem.author && `Updated by ${mem.author}`,
          shortAgo(mem.modified_at),
        ].filter(Boolean).join(' · ')
      : 'No shared Team memory yet · Personal MEMORY.md stays private.'

  const schedSummary = autoOn && cfg
    ? `${cadenceLabel(cfg.cadence, cfg.time)} (${cfg.timezone}) · runs in ${cfg.runner_you ? 'your project' : `${cfg.runner_name || "a teammate"}'s project`}`
    : 'Off · distill only when you click Distill now or ask an agent'

  return (
    <li className="rounded-xl border border-border bg-muted/20">
      <button
        type="button"
        aria-expanded={open}
        onClick={() => setOpen(!open)}
        className="flex w-full items-center gap-3 px-3 py-2.5 text-left"
      >
        <Brain className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
        <span className="min-w-0 flex-1">
          <span className="flex flex-wrap items-center gap-1.5">
            <span className="truncate font-medium">Team memory</span>
            {cfg && (
              <span
                className={`shrink-0 rounded-full px-2 py-0.5 text-[10px] font-medium ${
                  autoOn
                    ? 'bg-emerald-500/15 text-emerald-500'
                    : 'border border-border text-muted-foreground'
                }`}
              >
                {autoOn ? `Auto-distill: ${cadenceLabel(cfg.cadence, cfg.time)}` : 'Auto-distill: Off'}
              </span>
            )}
            {truncated && mem && (
              <span className="shrink-0 rounded-full border border-amber-500/35 bg-amber-500/10 px-2 py-0.5 text-[10px] font-medium text-amber-500">
                {formatKB(mem.bytes)} KB · over 16 KB limit
              </span>
            )}
          </span>
          <span className="block truncate text-xs text-muted-foreground">{metaLine}</span>
        </span>
        <span className="shrink-0 text-xs text-muted-foreground">Everyone</span>
        <span className="w-24 shrink-0 text-right text-[11px] text-muted-foreground">Everyone has it</span>
      </button>

      {open && (
        <div className="space-y-3 border-t border-border px-3 py-3 text-xs">
          {error && (
            <div role="alert" className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-destructive/40 bg-destructive/10 px-3 py-2 text-destructive">
              <span>{error}</span>
              <button type="button" onClick={() => void load(period)} className="rounded-lg border border-border bg-background px-2.5 py-1 text-foreground hover:bg-muted">
                Try again
              </button>
            </div>
          )}

          {truncated && mem && (
            <div role="status" className="rounded-lg border border-amber-500/35 bg-amber-500/10 px-3 py-2 text-amber-500">
              <strong>{MEMORY_PATH} is {formatKB(mem.bytes)} KB.</strong> Agents read the first 16 KB automatically. Run <strong>Distill now</strong> to prune stale entries.
            </div>
          )}

          {noAgentPrompt && (
            <div role="alert" className="space-y-2 rounded-lg border border-border bg-muted/40 px-3 py-2.5">
              <p><strong>No own agent chat available to run distillation.</strong> Open one of your own agent chats in this project, or copy the admitted distill prompt.</p>
              <div className="flex flex-wrap gap-2">
                <button type="button" onClick={() => void copyText(noAgentPrompt, 'distill prompt')} className="rounded-lg border border-border bg-background px-2.5 py-1 hover:bg-muted">
                  Copy distill prompt
                </button>
                <button type="button" onClick={() => openCrewAccess(projectId, '', 'team', 'agents')} className="rounded-lg px-2.5 py-1 text-muted-foreground hover:bg-muted hover:text-foreground">
                  Open Team › Agents
                </button>
              </div>
            </div>
          )}

          {distilling && (
            <div role="status" className="space-y-1.5 rounded-lg border border-border bg-muted/40 px-3 py-2.5">
              <div className="flex items-center justify-between gap-2">
                <span className="flex items-center gap-1.5 font-medium">
                  <Loader2 className="h-3.5 w-3.5 animate-spin text-primary" aria-hidden="true" />
                  Distilling shared Team activity ({period === 'day' ? 'today' : 'last 7 days'})…
                </span>
                <button type="button" onClick={() => void stopDistill()} className="inline-flex items-center gap-1 rounded-lg border border-border bg-background px-2 py-0.5 hover:bg-muted">
                  <Square className="h-3 w-3" aria-hidden="true" /> Stop
                </button>
              </div>
              {brief && (
                <p className="text-muted-foreground">
                  Reading {brief.sources.active_people} active {brief.sources.active_people === 1 ? 'teammate' : 'teammates'} · {brief.sources.prs} PRs · {brief.sources.decisions} decisions · {brief.sources.readable_chats} readable chats (0 Only-me chats).
                </p>
              )}
            </div>
          )}

          {distillResult && (
            <div role="status" className="space-y-1 rounded-lg border border-emerald-500/35 bg-emerald-500/10 px-3 py-2 text-emerald-500">
              <p className="font-medium">Distillation finished</p>
              <pre className="max-h-40 overflow-auto whitespace-pre-wrap font-sans text-[11.5px] text-foreground">{distillResult}</pre>
            </div>
          )}

          {notice && !distillResult && (
            <p role="status" className="text-muted-foreground">{notice}</p>
          )}

          {/* On-demand distill bar */}
          <div className="flex flex-wrap items-center gap-2 rounded-lg border border-border bg-muted/30 px-3 py-2.5">
            <div className="min-w-[160px] flex-1">
              <p className="font-medium text-foreground">Distill from shared Team activity</p>
              <p className="text-[11px] text-muted-foreground">Scans PRs, decisions &amp; readable chats. Never reads Only-me chats or private MEMORY.md.</p>
            </div>
            <div role="group" aria-label="Distill window" className="inline-flex overflow-hidden rounded-lg border border-border bg-background">
              <button
                type="button"
                aria-pressed={period === 'day'}
                disabled={distilling}
                onClick={() => setPeriod('day')}
                className={`px-2.5 py-1 text-[11px] ${period === 'day' ? 'bg-muted font-medium text-foreground' : 'text-muted-foreground hover:text-foreground'}`}
              >
                Today
              </button>
              <button
                type="button"
                aria-pressed={period === 'week'}
                disabled={distilling}
                onClick={() => setPeriod('week')}
                className={`px-2.5 py-1 text-[11px] ${period === 'week' ? 'bg-muted font-medium text-foreground' : 'text-muted-foreground hover:text-foreground'}`}
              >
                7 days
              </button>
            </div>
            <button
              type="button"
              disabled={distilling || loading}
              onClick={() => void runDistill()}
              className="rounded-lg bg-primary px-3 py-1.5 font-semibold text-primary-foreground hover:opacity-90 disabled:opacity-50"
            >
              {distilling ? 'Distilling…' : 'Distill now'}
            </button>
          </div>

          {/* Scheduled auto-distill strip */}
          <div className="space-y-2.5 rounded-lg border border-border bg-muted/30 px-3 py-2.5">
            <div className="flex items-center gap-2.5">
              <div className="min-w-0 flex-1">
                <p className="font-medium text-foreground">Scheduled auto-distill</p>
                <p className="text-[11px] text-muted-foreground">{schedSummary}</p>
              </div>
              {autoOn && cfg && !cfg.runner_you ? (
                <button
                  type="button"
                  disabled={savingSched}
                  onClick={() => setSchedEditing(true)}
                  className="shrink-0 rounded-lg border border-border bg-background px-2.5 py-1 hover:bg-muted disabled:opacity-50"
                >
                  Move to my project
                </button>
              ) : (
                <>
                  {autoOn && !schedEditing && (
                    <button
                      type="button"
                      disabled={savingSched}
                      onClick={() => setSchedEditing(true)}
                      className="rounded-lg px-2 py-1 text-muted-foreground hover:bg-muted hover:text-foreground"
                    >
                      Change
                    </button>
                  )}
                  <Switch
                    aria-label="Scheduled auto-distill"
                    checked={autoOn || schedEditing}
                    disabled={savingSched}
                    onCheckedChange={(checked) => {
                      if (checked) {
                        setSchedEditing(true)
                      } else {
                        setSchedEditing(false)
                        void saveSchedule(false)
                      }
                    }}
                  />
                </>
              )}
            </div>

            {schedEditing && (
              <div className="grid grid-cols-2 gap-2 border-t border-border pt-2.5">
                <label className="grid gap-1 text-[11px] text-muted-foreground">
                  Cadence
                  <select
                    aria-label="Auto-distill cadence"
                    value={cadence}
                    onChange={e => setCadence(e.target.value as TeamMemoryCadence)}
                    className="rounded-lg border border-input bg-background px-2 py-1 text-foreground"
                  >
                    <option value="daily">Every day (last 24h)</option>
                    <option value="weekdays">Weekdays (last 24h)</option>
                    <option value="weekly">Every week (last 7d)</option>
                  </select>
                </label>
                <label className="grid gap-1 text-[11px] text-muted-foreground">
                  Time
                  <input
                    aria-label="Auto-distill time"
                    type="time"
                    value={time}
                    onChange={e => setTime(e.target.value)}
                    className="rounded-lg border border-input bg-background px-2 py-1 text-foreground"
                  />
                </label>
                <label className="col-span-2 grid gap-1 text-[11px] text-muted-foreground">
                  Timezone
                  <select
                    aria-label="Auto-distill timezone"
                    value={zone}
                    onChange={e => setZone(e.target.value)}
                    className="rounded-lg border border-input bg-background px-2 py-1 text-foreground"
                  >
                    {zones.map(z => (
                      <option key={z} value={z}>{z === myZone ? `Your timezone (${z})` : z}</option>
                    ))}
                  </select>
                </label>
                <div className="col-span-2 flex flex-wrap items-center justify-between gap-2 pt-1">
                  <span className="text-[11px] text-muted-foreground">Creates one Crew schedule (“Distill Team memory”) in your project.</span>
                  <div className="flex gap-1.5">
                    <button
                      type="button"
                      disabled={savingSched}
                      onClick={() => setSchedEditing(false)}
                      className="rounded-lg border border-border bg-background px-2.5 py-1 hover:bg-muted disabled:opacity-50"
                    >
                      Cancel
                    </button>
                    <button
                      type="button"
                      disabled={savingSched || !time}
                      onClick={() => void saveSchedule(true)}
                      className="rounded-lg bg-primary px-2.5 py-1 font-semibold text-primary-foreground hover:opacity-90 disabled:opacity-50"
                    >
                      {savingSched ? 'Saving…' : 'Save & turn on'}
                    </button>
                  </div>
                </div>
              </div>
            )}
          </div>

          {/* Inline viewer / editor */}
          {mem?.exists || editing ? (
            <div className="overflow-hidden rounded-lg border border-border bg-background">
              <div className="flex flex-wrap items-center gap-2 border-b border-border bg-muted/30 px-2.5 py-1.5">
                <span className="flex-1 font-medium">{MEMORY_PATH}</span>
                {mem && <span className="text-[11px] text-muted-foreground">{formatKB(mem.bytes)} KB / 16 KB</span>}
                {editing ? (
                  <>
                    <button
                      type="button"
                      disabled={savingFile}
                      onClick={() => setEditing(false)}
                      className="rounded-lg px-2 py-0.5 text-muted-foreground hover:bg-muted hover:text-foreground"
                    >
                      Cancel
                    </button>
                    <button
                      type="button"
                      disabled={savingFile}
                      onClick={() => void saveFile()}
                      className="rounded-lg bg-primary px-2.5 py-0.5 font-semibold text-primary-foreground hover:opacity-90 disabled:opacity-50"
                    >
                      {savingFile ? 'Saving…' : 'Save'}
                    </button>
                  </>
                ) : (
                  <>
                    <button
                      type="button"
                      onClick={() => void copyText(mem?.content || '', MEMORY_PATH)}
                      className="inline-flex items-center gap-1 rounded-lg px-2 py-0.5 text-muted-foreground hover:bg-muted hover:text-foreground"
                    >
                      {copied ? <Check className="h-3 w-3 text-emerald-500" aria-hidden="true" /> : <Copy className="h-3 w-3" aria-hidden="true" />}
                      Copy
                    </button>
                    <button
                      type="button"
                      onClick={() => {
                        setDraft(mem?.content || MEMORY_TEMPLATE())
                        setEditing(true)
                      }}
                      className="inline-flex items-center gap-1 rounded-lg border border-border bg-background px-2 py-0.5 hover:bg-muted"
                    >
                      <Pencil className="h-3 w-3" aria-hidden="true" /> Edit
                    </button>
                  </>
                )}
              </div>
              {editing ? (
                <textarea
                  aria-label={`Edit ${MEMORY_PATH}`}
                  value={draft}
                  onChange={e => setDraft(e.target.value)}
                  className="min-h-48 w-full resize-y bg-background p-3 font-mono text-[11px] text-foreground focus:outline-none"
                />
              ) : (
                <pre className="max-h-72 overflow-auto whitespace-pre-wrap p-3 font-mono text-[11px] text-foreground">
                  {mem?.content}
                </pre>
              )}
            </div>
          ) : (
            <div className="space-y-2 rounded-lg border border-border bg-muted/30 px-3 py-2.5">
              <p className="text-muted-foreground">
                <strong className="text-foreground">No shared Team memory yet.</strong> Click <strong>Distill now</strong> to extract durable facts from recent shared Team activity, or turn on <strong>Scheduled auto-distill</strong> so it stays fresh automatically.
              </p>
              <button
                type="button"
                onClick={() => {
                  setDraft(MEMORY_TEMPLATE())
                  setEditing(true)
                }}
                className="rounded-lg border border-border bg-background px-2.5 py-1 hover:bg-muted"
              >
                Write first entry manually
              </button>
            </div>
          )}
        </div>
      )}
    </li>
  )
}
