import { useEffect, useState, type DragEvent, type MouseEvent, type ReactNode } from 'react'
import { ChevronsLeft, ChevronsRight, ExternalLink, Target, X } from 'lucide-react'
import type { CrewPanelRow, ProjectTask } from './useCrewPanel'
import { CodingCliIcon } from '../../components/chat/CodingCliIcon'
import { formatRelativeSeconds } from '../../utils/relativeTime'
import { dismissProjectTask, projectTaskAnswer, projectTaskMessage, projectTaskTick, ProjectTasksItem } from './ProjectTasksRow'
import { TID } from '../../testids'
import { HeldDraft, HeldDraftCardButtons, isHeldDraft } from './HeldDraft'

// Autopilot board (approved mockup, 9 Dec, Linear-style): the page opens on the
// board. One filter row (all, needs you, stuck, look old, goals, counts), then
// a Needs-you column first and one column per step, so no task shows twice;
// Done is a narrow column that folds away. Clicking a card opens the task in a
// panel on the right (↑/↓ to move, Esc to close). Every button still drafts a
// chat message; the lead makes the change.

type Draft = (message: string) => void
export type BoardFilter = 'all' | 'needs' | 'stuck' | 'old'

const ring = 'focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'
const btn = `rounded-md border border-border px-2 py-0.5 text-[11.5px] text-foreground hover:bg-muted ${ring}`
const primary = `rounded-md border border-transparent bg-primary px-2 py-0.5 text-[11.5px] font-medium text-primary-foreground hover:bg-primary/90 ${ring}`

const matches = (t: ProjectTask, f: BoardFilter) => f === 'all' || (f === 'needs' && !!t.needs_you) || (f === 'stuck' && t.chase === 'stuck') || (f === 'old' && !!t.quiet_days)

export interface BoardColumn { id: string; label: string; kind: 'needs' | 'step' | 'done'; index: number; tasks: ProjectTask[]; count: number }

/** The board's columns in order: Needs you, each open step, Done. Needs-you tasks sit only in their own column. */
export function boardColumns(row: CrewPanelRow, filter: BoardFilter): BoardColumn[] {
  const steps = row.steps || []
  const last = steps[steps.length - 1]
  const all = row.tasks || []
  const open = all.filter(t => !t.done && matches(t, filter))
  const newest = (a: ProjectTask, b: ProjectTask) => b.at - a.at
  const needs = open.filter(t => t.needs_you).sort(newest)
  const cols: BoardColumn[] = needs.length ? [{ id: 'needs', label: 'Needs you', kind: 'needs', index: -1, tasks: needs, count: needs.length }] : []
  steps.forEach((step, index) => {
    if (step === last && steps.length > 1) return
    const tasks = open.filter(t => !t.needs_you && (t.step || steps[0]) === step).sort(newest)
    cols.push({ id: step, label: step, kind: 'step', index, tasks, count: tasks.length })
  })
  if (filter === 'all') {
    const done = all.filter(t => t.done && !t.dismissed).sort(newest)
    // Done counts every closed task, the same number as the header; the column lists the latest.
    cols.push({ id: 'done', label: last || 'Done', kind: 'done', index: steps.length - 1, tasks: done, count: row.done_count || done.length })
  }
  return cols
}

/** Linear-style status mark: dashed for the first step, part-filled for the steps between, filled when done. */
function StatusMark({ kind, index, steps }: { kind: BoardColumn['kind']; index: number; steps: number }) {
  if (kind === 'needs') return <span aria-hidden="true" className="h-3 w-3 shrink-0 rounded-full border-[1.5px] border-amber-500 bg-amber-500"/>
  if (kind === 'done') return <span aria-hidden="true" className="h-3 w-3 shrink-0 rounded-full border-[1.5px] border-violet-500 bg-violet-500"/>
  if (index <= 0) return <span aria-hidden="true" className="h-3 w-3 shrink-0 rounded-full border-[1.5px] border-dashed border-muted-foreground"/>
  const part = Math.round(index / Math.max(1, steps - 1) * 100)
  return <span aria-hidden="true" className="h-3 w-3 shrink-0 rounded-full border-[1.5px] border-sky-500 text-sky-500" style={{ background: `conic-gradient(currentColor 0 ${part}%, transparent ${part}%)` }}/>
}

function Who({ task }: { task: ProjectTask }) {
  if (task.yours) return <span className="truncate">you</span>
  if (!task.assignee) return <span className="truncate">{task.proposed ? `suggest ${task.proposed}` : 'not handed out'}</span>
  return <><CodingCliIcon provider={task.assignee_cli} className="inline-flex h-3.5 w-3.5 shrink-0 items-center"/><span className="truncate">{task.assignee}</span></>
}

const dragType = 'application/x-agentworks-task'
const drag = (task: ProjectTask) => (event: DragEvent) => { if (task.id) { event.dataTransfer.setData(dragType, task.id); event.dataTransfer.effectAllowed = 'move' } }

function Card({ task, selected, onOpen, onAgent, projectId }: { task: ProjectTask; selected: boolean; onOpen: () => void; onAgent?: Draft; projectId: string }) {
  const checks = task.checklist || []
  const ticked = checks.filter(c => c.done).length
  const stop = (fn: () => void) => (event: MouseEvent) => { event.stopPropagation(); fn() }
  return <div role="button" tabIndex={0} draggable onDragStart={drag(task)} data-testid={TID.PROJECT_TASK} data-id={task.id} aria-current={selected || undefined}
    onClick={onOpen} onKeyDown={event => { if (event.key === 'Enter' || event.key === ' ') { event.preventDefault(); onOpen() } }}
    className={`group block w-full cursor-grab rounded-lg active:cursor-grabbing border bg-background px-2.5 py-2 text-left transition-colors hover:border-foreground/30 ${selected ? 'border-primary ring-1 ring-primary' : 'border-border'} ${ring}`}>
    <p className="line-clamp-2 text-[12.5px] leading-snug text-foreground">{task.title}</p>
    {task.needs_you ? <p className="mt-1 line-clamp-2 text-[11.5px] leading-snug text-amber-700 dark:text-amber-400">{task.needs_you}</p> : null}
    <div className="mt-1.5 flex min-w-0 items-center gap-1.5 text-[10.5px] text-muted-foreground">
      <span className="flex min-w-0 items-center gap-1"><Who task={task}/></span>
      {task.needs_you && task.step ? <span className="shrink-0 rounded border border-border px-1">{task.step}</span> : null}
      {task.chase === 'stuck' ? <span className="shrink-0 rounded border border-red-500/40 px-1 text-red-600 dark:text-red-400">Stuck</span> : null}
      {task.due ? <span className={`shrink-0 rounded border px-1 ${task.overdue ? 'border-amber-500/50 text-amber-700 dark:text-amber-400' : 'border-border'}`}>{task.overdue ? 'Overdue' : `Due ${task.due.slice(5)}`}</span> : null}
      {checks.length ? <span className="shrink-0" title="Checklist done">☑ {ticked}/{checks.length}</span> : null}
      {task.goal ? <Target aria-label="Goal" className="h-3 w-3 shrink-0 text-primary"/> : null}
      {task.quiet_days ? <span className="shrink-0 rounded border border-border px-1" title="No update for a week or more">{task.quiet_days}d quiet</span> : null}
      <span className="ml-auto shrink-0" title="Last update">{formatRelativeSeconds(task.at)}</span>
    </div>
    {isHeldDraft(task) && task.draft ? <p className="mt-1.5 line-clamp-3 whitespace-pre-line rounded-r-md border-l-2 border-border bg-muted/60 px-2 py-1 text-[11.5px] text-foreground">{task.draft}</p> : null}
    {isHeldDraft(task) ? <div className="mt-2 flex flex-wrap items-center gap-1"><HeldDraftCardButtons projectId={projectId} task={task} styles={{ btn, primary }} onOpen={onOpen}/></div>
    : task.needs_you && onAgent ? <div className="mt-2 flex flex-wrap items-center gap-1">
      {task.yours && <button type="button" onClick={stop(() => onAgent(projectTaskMessage('done', task)))} className={primary}>Done</button>}
      {task.proposed && !task.held && <button type="button" onClick={stop(() => onAgent(projectTaskMessage('approve', task)))} className={primary}>Approve</button>}
      {task.choices?.slice(0, 2).map((choice, i) => <button key={choice} type="button" onClick={stop(() => onAgent(projectTaskAnswer(task, choice)))} className={i === 0 && !task.yours && !task.proposed ? primary : btn}>{choice}</button>)}
      <button type="button" onClick={stop(() => onAgent(projectTaskMessage('reply', task)))} className={btn}>Reply…</button>
      <button type="button" onClick={stop(() => { void dismissProjectTask(projectId, task) })} title="Close it as not needed"
        className={`ml-auto rounded px-1 text-[11px] text-muted-foreground opacity-0 hover:text-foreground focus-visible:opacity-100 group-focus-within:opacity-100 group-hover:opacity-100 ${ring}`}>Dismiss</button>
    </div> : null}
  </div>
}

/** The filter chips and goals; they sit in the page header next to the title (owner, 9 Dec). */
export function AutopilotFilters({ row, filter, onFilter, onOpen }: { row: CrewPanelRow; filter: BoardFilter; onFilter: (f: BoardFilter) => void; onOpen: (id: string) => void }) {
  const open = (row.tasks || []).filter(t => !t.done)
  const chips: [BoardFilter, string, number][] = [
    ['all', 'All', row.open_count || open.length],
    ['needs', 'Needs you', open.filter(t => t.needs_you).length],
    ['stuck', 'Stuck', open.filter(t => t.chase === 'stuck').length],
    ['old', 'Look old', open.filter(t => t.quiet_days).length],
  ]
  return <div className="flex min-w-0 flex-1 items-center gap-1 overflow-hidden text-[11.5px]">
    {chips.filter(([id, , n]) => id === 'all' || n).map(([id, label, n]) => <button key={id} type="button" aria-pressed={filter === id} onClick={() => onFilter(filter === id && id !== 'all' ? 'all' : id)}
      className={`inline-flex shrink-0 items-center gap-1.5 rounded-md border px-2 py-0.5 ${filter === id ? 'border-foreground/30 bg-muted text-foreground' : 'border-border text-muted-foreground hover:bg-muted'} ${id === 'needs' ? 'text-amber-700 dark:text-amber-400' : ''} ${ring}`}>
      {label}<span className="text-muted-foreground">{n}</span>
    </button>)}
    {(row.goals || []).filter(g => g.status !== 'reached' && g.status !== 'dropped').slice(0, 3).map(g => {
      const span = g.target - g.start
      const pct = span ? Math.max(0, Math.min(100, (g.now - g.start) / span * 100)) : 0
      return <button key={g.id} type="button" onClick={() => onOpen(`goal:${g.id}`)} title={`${g.now} of ${g.target}${g.unit ? ` ${g.unit}` : ''}`}
        className={`ml-1 hidden min-w-0 items-center gap-1.5 rounded-md px-1.5 py-0.5 xl:inline-flex text-muted-foreground hover:bg-muted hover:text-foreground ${ring}`}>
        <Target aria-hidden="true" className="h-3 w-3 shrink-0 text-primary"/><span className="max-w-40 truncate">{g.name}</span>
        <span className="h-1 w-10 shrink-0 overflow-hidden rounded-full bg-muted"><span className={`block h-full ${g.status === 'behind' ? 'bg-amber-500' : 'bg-emerald-500'}`} style={{ width: `${pct}%` }}/></span>
      </button>
    })}
  </div>
}

export function AutopilotBoard({ row, projectId, columns, selected, onOpen, onAgent, onMove, doneFolded, onFoldDone }: { row: CrewPanelRow; projectId: string; columns: BoardColumn[]; selected?: string; onOpen: (id: string) => void; onAgent?: Draft; onMove?: (task: ProjectTask, step: string) => void; doneFolded: boolean; onFoldDone: (folded: boolean) => void }) {
  const steps = (row.steps || []).length
  const [over, setOver] = useState('')
  // Cards drop on a step or Done; Needs you is set by the agent asking, so it takes no drops.
  const target = (col: BoardColumn) => onMove && col.kind !== 'needs' ? {
    onDragOver: (event: DragEvent) => { if (event.dataTransfer.types.includes(dragType)) { event.preventDefault(); event.dataTransfer.dropEffect = 'move'; if (over !== col.id) setOver(col.id) } },
    onDragLeave: (event: DragEvent) => { if (!event.currentTarget.contains(event.relatedTarget as Node | null)) setOver('') },
    onDrop: (event: DragEvent) => {
      event.preventDefault(); setOver('')
      const task = row.tasks?.find(t => t.id === event.dataTransfer.getData(dragType))
      if (task && !col.tasks.includes(task)) onMove(task, col.label)
    },
  } : {}
  const dropRing = (col: BoardColumn) => over === col.id ? 'bg-primary/5 ring-2 ring-primary/40' : ''
  if (!(row.tasks || []).length) return <p className="px-4 py-6 text-center text-[12px] text-muted-foreground">{`Nothing here yet. New work shows up once ${row.lead || 'the lead'} sorts it.`}</p>
  return <div className="flex min-w-0 items-start gap-2.5 overflow-x-auto p-3">
    {columns.map(col => {
      if (col.kind === 'done' && doneFolded) return <button key={col.id} type="button" onClick={() => onFoldDone(false)} title="Show done" {...target(col)}
        className={`flex w-10 shrink-0 flex-col items-center gap-2 rounded-lg py-2 text-[12px] text-muted-foreground hover:bg-muted ${dropRing(col)} ${ring}`}>
        <StatusMark kind="done" index={0} steps={steps}/><span className="[writing-mode:vertical-rl]">{col.label} {col.count}</span><ChevronsLeft aria-hidden="true" className="h-3.5 w-3.5"/>
      </button>
      const shown = col.tasks.slice(0, col.kind === 'done' ? 10 : 40)
      return <section key={col.id} aria-label={col.label} {...target(col)} className={`flex flex-col self-stretch rounded-lg transition-colors ${dropRing(col)} ${col.kind === 'done' ? 'w-56 shrink-0' : 'min-w-64 max-w-96 flex-1'}`}>
        <div className="flex items-center gap-2 px-1.5 pb-2 text-[12.5px] font-medium text-foreground">
          <StatusMark kind={col.kind} index={col.index} steps={steps}/>{col.label}<span className="font-normal text-muted-foreground">{col.count}</span>
          {col.kind === 'done' && <button type="button" onClick={() => onFoldDone(true)} aria-label="Fold done" title="Fold"
            className={`ml-auto rounded p-0.5 text-muted-foreground hover:bg-muted hover:text-foreground ${ring}`}><ChevronsRight aria-hidden="true" className="h-3.5 w-3.5"/></button>}
        </div>
        <div className={`flex flex-col gap-1.5 rounded-lg ${col.kind === 'needs' ? 'bg-amber-500/5 p-1.5 ring-1 ring-amber-500/25' : 'p-0.5'}`}>
          {!shown.length ? <p className="px-2 py-1 text-[11.5px] text-muted-foreground">Nothing here</p> : null}
          {col.kind === 'done' ? shown.map(task => <button key={task.id} type="button" draggable onDragStart={drag(task)} onClick={() => task.id && onOpen(task.id)} aria-current={selected === task.id || undefined}
            className={`flex w-full items-start gap-1.5 rounded-md px-2 py-1.5 text-left text-[11.5px] hover:bg-muted hover:text-foreground ${selected === task.id ? 'bg-muted text-foreground' : 'text-muted-foreground'} ${ring}`}>
            <span aria-hidden="true" className="text-violet-500">✓</span><span className="line-clamp-2 min-w-0 flex-1">{task.title}</span><span className="shrink-0 text-[10.5px]">{formatRelativeSeconds(task.at)}</span>
          </button>)
            : shown.map(task => <Card key={task.id} task={task} projectId={projectId} selected={selected === task.id} onAgent={onAgent} onOpen={() => task.id && onOpen(task.id)}/>)}
          {col.count > shown.length ? <p className="px-2 pt-0.5 text-[11px] text-muted-foreground">{col.count - shown.length} older</p> : null}
        </div>
      </section>
    })}
  </div>
}

/** The task panel on the right: the task on the left, its properties and actions on the right. */
export function TaskPeek({ row, projectId, id, order, onOpen, onClose, onAgent }: { row: CrewPanelRow; projectId: string; id: string; order: string[]; onOpen: (id: string) => void; onClose: () => void; onAgent?: Draft }) {
  useEffect(() => {
    const key = (event: KeyboardEvent) => {
      const target = event.target as HTMLElement | null
      if (target && (target.tagName === 'INPUT' || target.tagName === 'TEXTAREA' || target.isContentEditable)) return
      if (event.key === 'Escape') { event.preventDefault(); event.stopPropagation(); onClose(); return }
      if (event.key !== 'ArrowDown' && event.key !== 'ArrowUp') return
      const next = order[order.indexOf(id) + (event.key === 'ArrowDown' ? 1 : -1)]
      if (next) { event.preventDefault(); onOpen(next) }
    }
    window.addEventListener('keydown', key, true)
    return () => window.removeEventListener('keydown', key, true)
  }, [id, order, onOpen, onClose])
  const task = row.tasks?.find(t => t.id === id)
  const goal = id.startsWith('goal:')
  return <aside aria-label="Task" className="sticky top-0 flex h-[calc(100vh-5rem)] w-[min(760px,58%)] shrink-0 flex-col border-l border-border bg-background">
    <div className="flex h-9 shrink-0 items-center gap-2 border-b border-border pl-4 pr-1.5 text-[11.5px] text-muted-foreground">
      <span className="min-w-0 flex-1 truncate">Autopilot › <span className="text-foreground">{goal ? 'Goal' : task?.step || 'Task'}</span></span>
      {!goal && <span className="hidden items-center gap-1 sm:flex"><kbd className="rounded border border-border px-1 font-mono text-[10px]">↑</kbd><kbd className="rounded border border-border px-1 font-mono text-[10px]">↓</kbd> to move · <kbd className="rounded border border-border px-1 font-mono text-[10px]">Esc</kbd></span>}
      <button type="button" onClick={onClose} aria-label="Close" title="Close (Esc)" className={`grid h-7 w-7 place-items-center rounded-md hover:bg-muted hover:text-foreground ${ring}`}><X aria-hidden="true" className="h-4 w-4"/></button>
    </div>
    {goal ? <div className="min-h-0 flex-1 overflow-y-auto px-5 py-4"><ProjectTasksItem row={row} projectId={projectId} id={id} onAgent={onAgent} onOpenTask={onOpen}/></div>
      : task ? <TaskPeekBody row={row} projectId={projectId} task={task} onAgent={onAgent}/>
      : <p className="p-5 text-[12px] text-muted-foreground">This task is no longer on the list.</p>}
  </aside>
}

function Prop({ label, children }: { label: string; children: ReactNode }) {
  return <div className="grid grid-cols-[76px_1fr] items-center gap-2 rounded-md px-1.5 py-1 text-[12px] hover:bg-muted/60">
    <span className="text-muted-foreground">{label}</span><span className="flex min-w-0 items-center gap-1.5 text-foreground">{children}</span>
  </div>
}

type TimelineItem = { at: number; who?: string; text: string; url?: string; note?: string }

function TaskPeekBody({ row, projectId, task, onAgent }: { row: CrewPanelRow; projectId: string; task: ProjectTask; onAgent?: Draft }) {
  const [text, setText] = useState('')
  useEffect(() => setText(''), [task.id])
  const checks = task.checklist || []
  const ticked = checks.filter(c => c.done).length
  const refs = [...(task.links || []), ...(task.sources || [])]
  const source = task.sources?.[0]
  const timeline: TimelineItem[] = [
    ...(task.history || []).map(m => ({ at: m.at, who: m.by || 'An agent', text: m.step ? `moved it to ${m.step}` : 'updated it', note: m.note })),
    ...(task.activity || []).map(a => ({ at: a.at, text: a.text, url: a.url })),
  ].sort((a, b) => a.at - b.at)
  const muted = <span className="text-muted-foreground">None</span>
  const send = () => { if (onAgent && text.trim()) { onAgent(`${projectTaskMessage('reply', task)}${text.trim()}`); setText('') } }
  return <div className="flex min-h-0 flex-1">
    <div className="flex min-w-0 flex-1 flex-col">
      <div className="min-h-0 flex-1 overflow-y-auto px-6 pt-5">
        <h2 className="text-[18px] font-semibold leading-snug text-foreground">{task.title}</h2>
        <p className="mt-1 text-[12px] text-muted-foreground">{source ? `From ${source.title || source.kind} · ` : ''}updated {formatRelativeSeconds(task.at, { style: 'long' })}</p>
        {task.done_when ? <p className="mt-2 text-[12.5px] text-foreground"><span className="text-muted-foreground">Done when </span>{task.done_when}</p> : null}
        {task.needs_you && <div className="mt-4 rounded-lg border border-amber-500/40 bg-amber-500/5 px-3.5 py-3">
          <p className="text-[10.5px] font-semibold uppercase tracking-wide text-amber-700 dark:text-amber-400">Needs you</p>
          <p className="mt-0.5 text-[13.5px] leading-relaxed text-foreground">{task.needs_you}</p>
          {isHeldDraft(task) ? <HeldDraft projectId={projectId} task={task} styles={{ btn, primary, text: 'mt-2.5 whitespace-pre-line rounded-r-md border-l-2 border-border bg-muted/60 px-2.5 py-1.5 text-[12.5px] text-foreground' }} buttonsClass="mt-2.5 flex flex-wrap items-center gap-1.5"/>
            : task.draft ? <p className="mt-2.5 whitespace-pre-line rounded-r-md border-l-2 border-border bg-muted/60 px-2.5 py-1.5 text-[12.5px] text-foreground">{task.draft}</p> : null}
          {onAgent && !isHeldDraft(task) && <div className="mt-2.5 flex flex-wrap items-center gap-1.5">
            {task.yours && <button type="button" onClick={() => onAgent(projectTaskMessage('done', task))} className={primary}>Done</button>}
            {task.proposed && !task.held && <button type="button" onClick={() => onAgent(projectTaskMessage('approve', task))} className={primary}>Approve → {task.proposed}</button>}
            {task.choices?.map((choice, i) => <button key={choice} type="button" onClick={() => onAgent(projectTaskAnswer(task, choice))} className={i === 0 && !task.yours && !task.proposed ? primary : btn}>{choice}</button>)}
            <button type="button" onClick={() => { void dismissProjectTask(projectId, task) }} className={`ml-auto rounded px-1 text-[11.5px] text-muted-foreground hover:text-foreground ${ring}`}>Dismiss</button>
          </div>}
        </div>}
        {checks.length ? <>
          <p className="mb-1.5 mt-5 flex items-center gap-2 text-[12px] font-medium text-muted-foreground">Checklist <span>{ticked}/{checks.length}</span>
            <span className="h-1 w-12 overflow-hidden rounded-full bg-muted"><span className="block h-full bg-emerald-500" style={{ width: `${Math.round(ticked / checks.length * 100)}%` }}/></span></p>
          <ul aria-label="Checklist" className="space-y-0.5">{checks.map((c, i) => <li key={i} className="flex items-start gap-2.5 py-0.5 text-[13px]">
            <button type="button" role="checkbox" aria-checked={!!c.done} aria-label={`${c.done ? 'Untick' : 'Tick'} ${c.text}`} disabled={!onAgent} onClick={() => onAgent?.(projectTaskTick(task, i, !c.done))}
              className={`mt-0.5 grid h-3.5 w-3.5 shrink-0 place-items-center rounded-[4px] border-[1.5px] text-[9px] ${c.done ? 'border-violet-500 bg-violet-500 text-background' : 'border-muted-foreground/60 hover:border-foreground'} ${ring}`}>{c.done ? '✓' : ''}</button>
            <span className={`min-w-0 flex-1 ${c.done ? 'text-muted-foreground line-through' : 'text-foreground'}`}>{c.text}</span>
          </li>)}</ul>
        </> : null}
        {refs.length ? <>
          <p className="mb-1.5 mt-5 text-[12px] font-medium text-muted-foreground">Links</p>
          <div className="space-y-1.5">{refs.map((r, i) => {
            const body = <><span className="min-w-0 flex-1 truncate">{r.title}</span>{r.url ? <ExternalLink aria-hidden="true" className="h-3 w-3 shrink-0 text-muted-foreground"/> : null}</>
            return r.url ? <a key={i} href={r.url} target="_blank" rel="noopener noreferrer" className="flex items-center gap-2 rounded-md border border-border px-2.5 py-1.5 text-[12.5px] text-foreground hover:bg-muted">{body}</a>
              : <div key={i} className="flex items-center gap-2 rounded-md border border-border px-2.5 py-1.5 text-[12.5px] text-foreground">{body}</div>
          })}</div>
        </> : null}
        {task.tasks?.length ? <>
          <p className="mb-1.5 mt-5 text-[12px] font-medium text-muted-foreground">Who is working on it</p>
          <ul className="space-y-1">{task.tasks.map((t, i) => <li key={i} className="flex items-center gap-2 text-[12.5px]">
            <CodingCliIcon provider={t.cli} className="inline-flex h-3.5 w-3.5 shrink-0 items-center"/><span className="min-w-0 flex-1 truncate text-foreground">{t.agent}{t.title ? <span className="text-muted-foreground"> · {t.title}</span> : null}</span><span className="shrink-0 text-[11px] text-muted-foreground">{t.state.replace('_', ' ')}</span>
          </li>)}</ul>
        </> : null}
        {timeline.length ? <>
          <p className="mb-1.5 mt-5 text-[12px] font-medium text-muted-foreground">Activity</p>
          <ul className="space-y-2 border-l border-border pb-2 pl-3.5">{timeline.map((e, i) => <li key={i} className="text-[12.5px] leading-snug">
            {e.who ? <span className="font-medium text-foreground">{e.who} </span> : null}
            <span className={e.who ? 'text-muted-foreground' : 'text-foreground'}>{e.url ? <a href={e.url} target="_blank" rel="noopener noreferrer" className="hover:underline">{e.text}</a> : e.text}</span>
            <span className="ml-1.5 text-[11px] text-muted-foreground">{formatRelativeSeconds(e.at)}</span>
            {e.note ? <span className="block text-muted-foreground">{e.note}</span> : null}
          </li>)}</ul>
        </> : null}
      </div>
      {onAgent && <div className="shrink-0 px-6 pb-4 pt-2">
        <div className="flex items-end gap-2 rounded-lg border border-border px-3 py-2 focus-within:border-foreground/30">
          <textarea value={text} onChange={event => setText(event.target.value)} rows={1} placeholder={`Write to ${task.assignee || row.lead || 'the lead'} about this task…`} aria-label="Message about this task"
            onKeyDown={event => { if (event.key === 'Enter' && (event.metaKey || event.ctrlKey)) { event.preventDefault(); send() } }}
            className="max-h-32 min-h-[1.5rem] flex-1 resize-none bg-transparent text-[13px] text-foreground outline-none placeholder:text-muted-foreground"/>
          <button type="button" onClick={send} disabled={!text.trim()} className={`${primary} disabled:opacity-40`} title="Puts it in the project chat (⌘↵)">Send</button>
        </div>
      </div>}
    </div>
    <div className="w-56 shrink-0 overflow-y-auto border-l border-border px-2.5 py-4">
      <p className="mb-1.5 px-1.5 text-[11px] font-medium text-muted-foreground">Properties</p>
      <Prop label="Status">{task.done ? (task.dismissed ? 'Dismissed' : 'Done') : task.needs_you ? <span className="text-amber-700 dark:text-amber-400">Needs you</span> : task.step || '—'}</Prop>
      <Prop label="Step">{task.step || '—'}</Prop>
      <Prop label="Assignee"><Who task={task}/></Prop>
      <Prop label="Goal">{task.goal_name ? <><Target aria-hidden="true" className="h-3 w-3 shrink-0 text-primary"/><span className="truncate">{task.goal_name}</span></> : muted}</Prop>
      <Prop label="Due">{task.due ? <span className={task.overdue ? 'text-amber-700 dark:text-amber-400' : ''}>{task.due}{task.overdue ? ' · overdue' : ''}</span> : muted}</Prop>
      <Prop label="Chase">{task.held ? 'Not chased' : task.chase === 'stuck' ? <span className="text-red-600 dark:text-red-400">Stuck</span> : task.chase ? 'Nudged' : 'Lead chases it'}</Prop>
      {task.quiet_days ? <Prop label="Quiet">{task.quiet_days} days</Prop> : null}
      <Prop label="Updated">{formatRelativeSeconds(task.at)}</Prop>
      {onAgent && !task.done && <>
        <p className="mb-1 mt-4 px-1.5 text-[11px] font-medium text-muted-foreground">Actions</p>
        {[
          ...(task.quiet_days ? [['Still needed', projectTaskMessage('keep', task)]] : []),
          ['Reassign…', projectTaskMessage('reassign', task)],
          ...(!task.yours ? [[task.held ? 'Let the lead chase it' : "Don't chase", projectTaskMessage(task.held ? 'unhold' : 'hold', task)]] : []),
          ['Move to step…', projectTaskMessage('move', task)],
        ].map(([label, message]) => <button key={label} type="button" onClick={() => onAgent(message)} className={`block w-full rounded-md px-1.5 py-1 text-left text-[12px] text-foreground hover:bg-muted ${ring}`}>{label}</button>)}
        {!task.needs_you && <button type="button" onClick={() => { void dismissProjectTask(projectId, task) }} className={`block w-full rounded-md px-1.5 py-1 text-left text-[12px] text-muted-foreground hover:bg-muted hover:text-foreground ${ring}`}>Not needed</button>}
      </>}
    </div>
  </div>
}
