import { useEffect, useState, type ReactNode } from 'react'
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

/** Whether automation is working, in words: the tone, a one-word state and what is wrong or waiting. */
export function autopilotState(row: CrewPanelRow, sources: ConditionTrigger[]): { tone: Tone; main: string; sub: string } {
  const needs = row.needs_you_count || 0
  const stuck = (row.tasks || []).filter(t => !t.done && t.chase === 'stuck')
  const broken = sources.filter(failing)
  const mode = row.tasks_mode || 'auto'
  if (mode === 'off') return { tone: 'idle', main: 'Off', sub: 'A plain list: no agent hands work out or chases it' }
  if (row.paused) return { tone: 'idle', main: 'Paused', sub: `${row.lead || 'The lead'} hands nothing out until you resume` }
  if (broken.length || stuck.length) return {
    tone: 'bad', main: 'Needs a fix',
    sub: [broken.length ? `${broken.length === 1 ? `Watcher "${broken[0].name}" is` : `${broken.length} Watchers are`} failing` : '', stuck.length ? `${stuck.length === 1 ? `"${stuck[0].title}" is` : `${stuck.length} tasks are`} stuck` : ''].filter(Boolean).join(' · '),
  }
  if (needs) return { tone: 'warn', main: 'Running', sub: `${needs} need${needs === 1 ? 's' : ''} you` }
  return { tone: 'ok', main: 'Running', sub: '' }
}

function autopilotCounts(row: CrewPanelRow): string {
  const working = workingNow(row).length
  return [`${row.done_day || 0} done in 24h`, working ? `${working} being worked on` : '', `${row.open_count || 0} open`].filter(Boolean).join(' · ')
}

const toneText: Record<Tone, string> = { ok: 'text-emerald-700 dark:text-emerald-300', warn: 'text-amber-700 dark:text-amber-300', bad: 'text-red-700 dark:text-red-300', idle: 'text-muted-foreground' }

/** Side pane: the status card under the controls. */
export function AutopilotStatus({ row, sources, onResume }: { row: CrewPanelRow; sources: ConditionTrigger[]; onResume?: () => void }) {
  const { tone, main, sub } = autopilotState(row, sources)
  return <div role="status" className={`flex items-center gap-2.5 rounded-lg border px-2.5 py-2 ${toneBox[tone]}`}>
    <span aria-hidden="true" className={`h-2 w-2 shrink-0 rounded-full ${toneDot[tone]}`}/>
    <span className="min-w-0 flex-1">
      <span className="block text-[12px] font-semibold text-foreground">Autopilot · {main}</span>
      <span className="block truncate text-[10.5px] text-muted-foreground">{`${sub ? `${sub} · ` : ''}${autopilotCounts(row)}`}</span>
    </span>
    {row.paused && (row.tasks_mode || 'auto') !== 'off' && onResume && <button type="button" onClick={onResume} className={`shrink-0 rounded-md border border-transparent bg-primary px-2 py-0.5 text-[11px] font-medium text-primary-foreground hover:bg-primary/90 ${ring}`}>Resume</button>}
  </div>
}

/** Full screen: the state as a pill next to the page title, so it stays in sight while scrolling (owner, 9 Dec). */
export function AutopilotStatusPill({ row, sources }: { row: CrewPanelRow; sources: ConditionTrigger[] }) {
  const { tone, main, sub } = autopilotState(row, sources)
  return <span role="status" title={sub || undefined} className={`inline-flex shrink-0 items-center gap-1.5 rounded-full border px-2 py-px text-[11px] font-medium ${toneBox[tone]} ${toneText[tone]}`}>
    <span aria-hidden="true" className={`h-1.5 w-1.5 rounded-full ${toneDot[tone]}`}/>{main}
  </span>
}

/** Full screen: one line under the header saying what is wrong or waiting, the counts, and room for the old-tasks toggle. */
export function AutopilotStrip({ row, sources, children }: { row: CrewPanelRow; sources: ConditionTrigger[]; children?: ReactNode }) {
  const { tone, sub } = autopilotState(row, sources)
  return <div className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1 border-b border-border px-1 pb-2 text-[11px]">
    {sub ? <span className={`min-w-0 truncate font-medium ${toneText[tone]}`}>{sub}</span> : null}
    <span className="min-w-0 truncate text-muted-foreground">{autopilotCounts(row)}</span>
    {children ? <span className="ml-auto shrink-0">{children}</span> : null}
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

/** Kanban: one column per step; the last column shows the latest finished tasks.
 *  Needs-you cards only carry a marker: the question itself is in Needs you above (owner, 9 Dec). */
export function TaskBoard({ row, onOpenTask }: { row: CrewPanelRow; onOpenTask: (id: string) => void }) {
  const steps = row.steps || []
  const tasks = row.tasks || []
  const last = steps[steps.length - 1]
  return <div className="flex gap-2 overflow-x-auto pb-1">
    {steps.map(step => {
      const finished = step === last
      const items = tasks.filter(t => finished ? t.done && !t.dismissed : !t.done && (t.step || steps[0]) === step).sort((a, b) => (b.needs_you ? 1 : 0) - (a.needs_you ? 1 : 0) || b.at - a.at)
      // The done column counts every closed task, as the Tasks heading does; the board lists the latest ones.
      const count = finished ? row.done_count || items.length : items.length
      const shown = items.slice(0, finished ? 8 : 30)
      return <section key={step} aria-label={step} className={`flex flex-col rounded-lg border border-border p-1.5 ${finished ? 'w-52 shrink-0 bg-transparent' : 'min-w-56 flex-1 bg-muted/30'}`}>
        <p className="flex items-center gap-1.5 px-1 pb-1 text-[11px] font-semibold text-foreground">{step}<span className="font-normal text-muted-foreground">{count}</span></p>
        {!items.length ? <p className="px-1 py-2 text-center text-[10.5px] text-muted-foreground">Nothing here</p> : null}
        <div className="space-y-1">{shown.map(task => <button key={task.id} type="button" onClick={() => task.id && onOpenTask(task.id)}
          className={`block w-full rounded-md border bg-background text-left hover:border-foreground/30 ${finished ? 'border-transparent px-1.5 py-1' : 'px-2 py-1.5'} ${task.needs_you ? 'border-l-2 border-l-amber-500 border-y-border border-r-border' : finished ? '' : 'border-border'} ${ring}`}>
          <span className={`line-clamp-2 ${finished ? 'text-[11px] text-muted-foreground' : 'text-[11.5px] text-foreground'}`}>{task.title}</span>
          {!finished && <span className="mt-0.5 flex items-center gap-1 text-[10px] text-muted-foreground">
            {task.needs_you ? <span className="shrink-0 rounded bg-amber-500/15 px-1 font-medium text-amber-700 dark:text-amber-300">needs you</span>
              : <><CodingCliIcon provider={task.assignee_cli} className="inline-flex h-3 w-3 shrink-0 items-center"/><span className="truncate">{task.yours ? 'you' : task.assignee || 'not handed out'}</span></>}
            {task.chase === 'stuck' ? <span className="shrink-0 font-medium text-red-600 dark:text-red-400">stuck</span> : null}
            <span className="ml-auto shrink-0" title="Last update">{formatRelativeSeconds(task.at)}</span>
          </span>}
        </button>)}</div>
        {count > shown.length ? <p className="px-1 pt-1 text-[10px] text-muted-foreground">{count - shown.length} older not shown</p> : null}
      </section>
    })}
  </div>
}
