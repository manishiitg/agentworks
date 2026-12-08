import { useEffect, useState } from 'react'
import { ExternalLink } from 'lucide-react'
import type { CrewPanelRow, ProjectTask } from './useCrewPanel'
import { CodingCliIcon } from '../../components/chat/CodingCliIcon'
import { formatRelativeSeconds } from '../../utils/relativeTime'
import { conditionTriggersApi } from '../../api/conditionTriggers'
import type { ConditionTrigger } from '../../generated/condition-triggers'

// Autopilot (approved mockup, 8 Dec): the Tasks list is mostly agents running
// work on their own, so the view opens on whether automation is working and
// what it got done. The status line, results, who is working now and the
// Watchers that bring work in; the task list itself folds away below (list or
// board). Everything comes from the project panel read and the Watcher list;
// buttons still draft chat messages.

const ring = 'focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'
const label = 'flex items-center gap-1.5 px-1 pb-1 text-[10px] font-semibold uppercase tracking-wide text-muted-foreground'

/** The project's Watchers, read once when the view opens (the Watcher list is cached for a short time). */
export function useAutopilotSources(projectId: string): ConditionTrigger[] {
  const [sources, setSources] = useState<ConditionTrigger[]>([])
  useEffect(() => {
    let live = true
    if (!projectId) return
    // Reply waits and pull-request Watchers follow one thread or PR; they don't bring new work in.
    conditionTriggersApi.list(projectId).then(out => { if (live) setSources((out.triggers || []).filter(t => !t.completed_at && !t.reply_wait && !t.github_pr)) }).catch(() => { if (live) setSources([]) })
    return () => { live = false }
  }, [projectId])
  return sources
}

const failing = (t: ConditionTrigger) => t.enabled && t.last_status === 'error'

/** Middle steps (not the first or the last) are where agents are working. */
export function workingNow(row: CrewPanelRow): ProjectTask[] {
  const steps = row.steps || []
  const first = steps[0], last = steps[steps.length - 1]
  return (row.tasks || []).filter(t => !t.done && !t.needs_you && t.assignee && !t.yours && t.step !== first && t.step !== last)
}

type Tone = 'ok' | 'warn' | 'bad' | 'idle'
const toneBox: Record<Tone, string> = {
  ok: 'border-emerald-500/35 bg-emerald-500/5',
  warn: 'border-amber-500/45 bg-amber-500/5',
  bad: 'border-red-500/45 bg-red-500/5',
  idle: 'border-border bg-muted/50',
}
const toneDot: Record<Tone, string> = { ok: 'bg-emerald-500 animate-pulse', warn: 'bg-amber-500', bad: 'bg-red-500', idle: 'bg-muted-foreground' }

export function AutopilotStatus({ row, sources, wide = false, onResume }: { row: CrewPanelRow; sources: ConditionTrigger[]; wide?: boolean; onResume?: () => void }) {
  const open = row.open_count || 0
  const needs = row.needs_you_count || 0
  const stuck = (row.tasks || []).filter(t => !t.done && t.chase === 'stuck')
  const broken = sources.filter(failing)
  const working = workingNow(row).length
  const doneDay = row.done_day || 0
  const mode = row.tasks_mode || 'auto'
  let tone: Tone = 'ok', main = 'Running', sub = ''
  if (mode === 'off') { tone = 'idle'; main = 'Off'; sub = 'A plain list: no agent hands work out or chases it' }
  else if (row.paused) { tone = 'idle'; main = 'Paused'; sub = `${row.lead || 'The lead'} hands nothing out until you resume` }
  else if (broken.length || stuck.length) {
    tone = 'bad'; main = 'Needs a fix'
    sub = [broken.length ? `${broken.length === 1 ? `Watcher "${broken[0].name}" is` : `${broken.length} Watchers are`} failing` : '', stuck.length ? `${stuck.length} task${stuck.length === 1 ? '' : 's'} stuck` : ''].filter(Boolean).join(' · ')
  } else if (needs) { tone = 'warn'; sub = `${needs} need${needs === 1 ? 's' : ''} you` }
  const counts = [`${doneDay} done in 24h`, working ? `${working} being worked on` : '', `${open} open`].filter(Boolean).join(' · ')
  // Full screen keeps the numbers inside the status card, not a row of boxes (owner, 9 Dec).
  const stats: [number, string, string][] = [[doneDay, 'done in 24h', ''], [working, 'being worked on', ''], [needs, 'need you', needs ? 'text-amber-600 dark:text-amber-400' : ''], [open, 'open', '']]
  return <div role="status" className={`flex items-center gap-2.5 rounded-lg border px-2.5 py-2 ${toneBox[tone]}`}>
    <span aria-hidden="true" className={`h-2 w-2 shrink-0 rounded-full ${toneDot[tone]}`}/>
    <span className="min-w-0 flex-1">
      <span className="block text-[12px] font-semibold text-foreground">Autopilot · {main}</span>
      <span className="block truncate text-[10.5px] text-muted-foreground">{wide ? sub : `${sub ? `${sub} · ` : ''}${counts}`}</span>
    </span>
    {wide && <span className="hidden shrink-0 items-center gap-5 pr-1 sm:flex">{stats.map(([n, l, c]) => <span key={l} className="text-right">
      <span className={`block text-base font-semibold leading-tight ${c || 'text-foreground'}`}>{n}</span><span className="block text-[10px] text-muted-foreground">{l}</span>
    </span>)}</span>}
    {row.paused && mode !== 'off' && onResume && <button type="button" onClick={onResume} className={`shrink-0 rounded-md border border-transparent bg-primary px-2 py-0.5 text-[11px] font-medium text-primary-foreground hover:bg-primary/90 ${ring}`}>Resume</button>}
  </div>
}

/** What a finished task produced: its newest link, else the newest event with a link. */
function output(task: ProjectTask): { title: string; url?: string } | undefined {
  const link = task.links?.[task.links.length - 1]
  if (link) return { title: link.title, url: link.url }
  const event = [...(task.activity || [])].reverse().find(a => a.url)
  return event ? { title: event.text, url: event.url } : undefined
}

const seenKey = (projectId: string) => `agentworks.autopilot-seen:${projectId}`

/** Finished work, newest first: since you last opened Autopilot when there is any, else the latest. */
export function AutopilotResults({ row, projectId, wide = false, onOpenTask, onMore }: { row: CrewPanelRow; projectId: string; wide?: boolean; onOpenTask: (id: string) => void; onMore?: () => void }) {
  const [seen] = useState<number>(() => { try { return Number(localStorage.getItem(seenKey(projectId))) || 0 } catch { return 0 } })
  useEffect(() => () => { try { localStorage.setItem(seenKey(projectId), String(Math.floor(Date.now() / 1000))) } catch { /* this visit only */ } }, [projectId])
  const done = (row.tasks || []).filter(t => t.done && !t.dismissed).sort((a, b) => b.at - a.at)
  const since = seen ? done.filter(t => t.at > seen) : []
  const list = since.length ? since : done
  const shown = list.slice(0, wide ? 8 : 4)
  return <section aria-label="Results">
    <p className={label}>{since.length ? 'While you were away' : 'Done lately'}{since.length ? <span className="rounded-full bg-muted px-1.5 font-normal normal-case tracking-normal">{since.length}</span> : null}</p>
    {!shown.length ? <p className="rounded-lg border border-dashed border-border px-2 py-2 text-center text-[11px] text-muted-foreground">Nothing finished yet. Results show here as agents finish tasks.</p>
      : <ul className="divide-y divide-border">{shown.map(task => {
        const out = output(task)
        const note = [...(task.activity || [])].reverse().find(a => a.text)?.text || task.history?.[task.history.length - 1]?.note
        return <li key={task.id} className="flex gap-2 py-1.5">
          <CodingCliIcon provider={task.assignee_cli} className="mt-0.5 inline-flex h-4 w-4 shrink-0 items-center"/>
          <span className="min-w-0 flex-1">
            <button type="button" onClick={() => task.id && onOpenTask(task.id)} className={`block w-full truncate rounded text-left text-[11.5px] font-medium text-foreground hover:underline ${ring}`}>{task.title}</button>
            <span className="flex min-w-0 items-center gap-1.5 text-[10.5px] text-muted-foreground">
              <span className="shrink-0">{task.yours ? 'you' : task.assignee || row.lead || 'an agent'}</span>
              {out?.url ? <a href={out.url} target="_blank" rel="noopener noreferrer" className="inline-flex min-w-0 items-center gap-0.5 text-primary hover:underline"><span className="truncate">{out.title}</span><ExternalLink aria-hidden="true" className="h-2.5 w-2.5 shrink-0"/></a> : null}
            </span>
            {wide && note && note !== out?.title ? <span className="block truncate text-[10.5px] text-muted-foreground">{note}</span> : null}
          </span>
          <span className="shrink-0 text-[10px] text-muted-foreground">{formatRelativeSeconds(task.at)}</span>
        </li>
      })}</ul>}
    {list.length > shown.length && onMore ? <button type="button" onClick={onMore} className="px-1 text-[10.5px] text-primary hover:underline">See all {list.length} →</button> : null}
  </section>
}

export function AutopilotWorking({ row, onOpenTask }: { row: CrewPanelRow; onOpenTask: (id: string) => void }) {
  const tasks = workingNow(row).sort((a, b) => b.at - a.at).slice(0, 8)
  if (!tasks.length) return null
  return <section aria-label="Being worked on">
    <p className={label}>Being worked on</p>
    <ul className="space-y-1">{tasks.map(task => <li key={task.id}>
      <button type="button" onClick={() => task.id && onOpenTask(task.id)} className={`flex w-full items-center gap-2 rounded-md px-1 py-0.5 text-left hover:bg-muted/50 ${ring}`}>
        <CodingCliIcon provider={task.assignee_cli} className="inline-flex h-4 w-4 shrink-0 items-center"/>
        <span className="min-w-0 flex-1"><span className="block truncate text-[11.5px] text-foreground">{task.assignee}</span><span className="block truncate text-[10.5px] text-muted-foreground">{task.title} · {task.step}</span></span>
        <span className="shrink-0 text-[10px] text-muted-foreground">{formatRelativeSeconds(task.at)}</span>
      </button>
    </li>)}</ul>
  </section>
}

export function AutopilotSources({ sources, onOpen }: { sources: ConditionTrigger[]; onOpen?: () => void }) {
  const [showPaused, setShowPaused] = useState(false)
  if (!sources.length) return null
  const on = sources.filter(t => t.enabled), paused = sources.filter(t => !t.enabled)
  const shown = showPaused ? sources : on
  return <section aria-label="Sources">
    <p className={label}>Sources{onOpen && <button type="button" onClick={onOpen} className="ml-auto font-normal normal-case tracking-normal text-primary hover:underline">Watchers</button>}</p>
    {!on.length && !showPaused ? <p className="px-1 text-[11px] text-muted-foreground">No Watcher is on.</p> : null}
    <ul className="space-y-0.5">{shown.map(t => <li key={t.id} className="flex items-baseline gap-2 px-1 text-[11.5px]">
      <span className="min-w-0 flex-1 truncate text-foreground">{t.name}</span>
      <span className={`shrink-0 text-[10.5px] ${failing(t) ? 'font-medium text-red-600 dark:text-red-400' : 'text-muted-foreground'}`}>
        {!t.enabled ? 'paused' : failing(t) ? 'failing' : t.last_run_at ? `checked ${formatRelativeSeconds(Date.parse(t.last_run_at) / 1000)}` : 'on'}
      </span>
    </li>)}</ul>
    {paused.length ? <button type="button" onClick={() => setShowPaused(v => !v)} className="px-1 text-[10.5px] text-muted-foreground hover:text-foreground">{showPaused ? 'Hide paused' : `${paused.length} paused`}</button> : null}
  </section>
}

/** Kanban: one column per step; the last column shows the latest finished tasks. */
export function TaskBoard({ row, onOpenTask }: { row: CrewPanelRow; onOpenTask: (id: string) => void }) {
  const steps = row.steps || []
  const tasks = row.tasks || []
  const last = steps[steps.length - 1]
  return <div className="flex gap-2 overflow-x-auto pb-1">
    {steps.map(step => {
      const items = tasks.filter(t => step === last ? t.done && !t.dismissed : !t.done && (t.step || steps[0]) === step).sort((a, b) => (b.needs_you ? 1 : 0) - (a.needs_you ? 1 : 0) || b.at - a.at)
      return <section key={step} aria-label={step} className="flex min-w-56 flex-1 flex-col rounded-lg border border-border bg-muted/30 p-1.5">
        <p className="flex items-center gap-1.5 px-1 pb-1 text-[11px] font-semibold text-foreground">{step}<span className="font-normal text-muted-foreground">{items.length}</span></p>
        {!items.length ? <p className="px-1 py-2 text-center text-[10.5px] text-muted-foreground">Nothing here</p> : null}
        <div className="space-y-1">{items.slice(0, 30).map(task => <button key={task.id} type="button" onClick={() => task.id && onOpenTask(task.id)}
          className={`block w-full rounded-md border bg-background px-2 py-1.5 text-left hover:border-foreground/30 ${task.needs_you ? 'border-amber-500/50' : 'border-border'} ${ring}`}>
          <span className="line-clamp-2 text-[11.5px] text-foreground">{task.title}</span>
          <span className="mt-0.5 flex items-center gap-1 text-[10px] text-muted-foreground">
            {task.needs_you ? <span className="truncate font-medium text-amber-600 dark:text-amber-400">{task.needs_you}</span>
              : <><CodingCliIcon provider={task.assignee_cli} className="inline-flex h-3 w-3 shrink-0 items-center"/><span className="truncate">{task.yours ? 'you' : task.assignee || 'not handed out'}</span></>}
            {task.chase === 'stuck' && !task.done ? <span className="shrink-0 font-medium text-red-600 dark:text-red-400">stuck</span> : null}
            <span className="ml-auto shrink-0">{formatRelativeSeconds(task.at)}</span>
          </span>
        </button>)}</div>
      </section>
    })}
  </div>
}
