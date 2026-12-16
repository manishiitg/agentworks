import { useEffect, useRef, useState } from 'react'
import { WorkspaceCompactGroup } from '../../components/workspace/WorkspaceCompactGroup'
import { ChevronRight, ExternalLink, ListChecks, Maximize2, MoreHorizontal, Pin } from 'lucide-react'
import type { CrewPanelRow, ProjectTask, ProjectTaskGroup, ProjectTaskMove, ProjectTaskRef } from './useCrewPanel'
import { CodingCliIcon } from '../../components/chat/CodingCliIcon'
import { formatRelativeSeconds } from '../../utils/relativeTime'
import { GoalCards, GoalPage } from './ProjectGoals'
import { AutopilotResults, AutopilotSources, AutopilotStatus, AutopilotStrip, AutopilotWorking, useAutopilotSources } from './AutopilotView'
import { TID } from '../../testids'
import { PagePinMenuItem } from './sidebarPageRegistry'
import { HeldDraft, isHeldDraft } from './HeldDraft'
import api from '../../services/api'
import { useChatStore } from '../../stores/useChatStore'

// Autopilot, the Tasks list (approved mockups 24 Nov and 8 Dec; tidy list and task page #3788): one
// shared, curated list per project. The list shows Needs you first, then the
// rest, each task in two lines; the lead, Pause, the mode and setup sit in one
// footer with ⋯. Clicking a task opens its page in the side panel: what you need
// to do (with the agent's answer buttons), the checklist, who is working on it,
// what is linked, what is happening and history. The server decides all of it;
// every control drafts a message in the project chat and the agent makes the
// change with the task actions.

type Draft = (message: string) => void

type TaskMessage = 'approve' | 'reassign' | 'hold' | 'unhold' | 'move' | 'reply' | 'keep' | 'done'
export function projectTaskMessage(kind: TaskMessage, task: ProjectTask): string {
  const what = `Task ${task.id} "${task.title}"`
  if (kind === 'approve') return `Approve handing ${what} to ${task.proposed}: set them as assignee, send them the ask and link it to the task.`
  if (kind === 'reassign') return `Reassign ${what}${task.assignee ? ` (now with ${task.assignee})` : ''}. Suggest the best-fitting agent by purpose and ask me which one, then hand it over, link the new ask and tell the old agent.`
  if (kind === 'hold') return `Don't chase ${what} (task_update held=true): it stays on the list, and the lead stops handing it out, nudging or reassigning it.`
  if (kind === 'unhold') return `Let the lead chase ${what} again (task_update held=false).`
  // Tasks for you (owner, 6 Dec): the owner did it themselves.
  if (kind === 'done') return `I've done ${what}. Move it to done.`
  if (kind === 'keep') return `${what} is still needed. Check where it stands and update it (a note or the next step) so it no longer looks old.`
  if (kind === 'move') return `Move ${what} (now at ${task.step}) to the step I name, with a short note: `
  return `About ${what}${task.needs_you ? ` ("${task.needs_you}")` : ''}: `
}

// Dismiss is one click (owner, 6 Dec): it closes the task itself, no message to an agent.
export async function dismissProjectTask(projectId: string, task: ProjectTask): Promise<void> {
  try {
    await api.post('/api/condition-triggers', { project_id: projectId, profile_id: 'work', action: 'task_update', task_id: task.id, dismissed: true, by: 'You' })
  } catch {
    useChatStore.getState().addToast(`Couldn't dismiss "${task.title}". Try again.`, 'error')
  }
}

// Drag and drop on the board (owner, 9 Dec): moving a card sets its step directly, like Dismiss.
export async function moveProjectTask(projectId: string, task: ProjectTask, step: string): Promise<boolean> {
  try {
    await api.post('/api/condition-triggers', { project_id: projectId, profile_id: 'work', action: 'task_update', task_id: task.id, step, by: 'You' })
    return true
  } catch {
    useChatStore.getState().addToast(`Couldn't move "${task.title}" to ${step}. Try again.`, 'error')
    return false
  }
}

export function projectTaskAnswer(task: ProjectTask, answer: string): string {
  return `My answer on Task ${task.id} "${task.title}" ("${task.needs_you}"): ${answer}. Pass it to whoever asked, then clear waiting.`
}

export function projectTaskTick(task: ProjectTask, index: number, done: boolean): string {
  const item = task.checklist?.[index]
  return `On Task ${task.id} "${task.title}", ${done ? 'tick' : 'untick'} checklist item ${index + 1} "${item?.text || ''}" (task_update ${done ? 'checklist_done' : 'checklist_open'}=${index + 1}).`
}

export function projectLeadMessage(kind: 'pause' | 'resume' | 'auto' | 'ask' | 'off', lead = 'the lead'): string {
  if (kind === 'off') return `Switch Tasks to off: task_settings mode=off. Keep it a plain list: ${lead} still adds and tidies tasks, but doesn't hand work out, nudge or reassign.`
  if (kind === 'pause') return `Pause the Tasks lead (${lead}): task_settings paused=true. New events wait until I resume it.`
  if (kind === 'resume') return `Resume the Tasks lead (${lead}): task_settings paused=false.`
  if (kind === 'ask') return `Switch Tasks to ask me first: task_settings mode=ask. ${lead} should propose an agent for each new task and wait for my approval, and ask me before reassigning stuck work.`
  return `Switch Tasks to auto: task_settings mode=auto. ${lead} hands new tasks out by itself and chases them until they're done.`
}

export const projectActivityChangeMessage = 'I want to change Autopilot for this project. Show me what it watches now, the lead agent, and the steps and rules of the Tasks list, then ask what to add, change or remove.'

const kindLetter: Record<string, string> = { slack: 'S', mail: 'M', tasks: 'T', github: 'G', notion: 'N', drive: 'D', other: '•' }
const kindTone: Record<string, string> = { slack: 'bg-purple-500/15 text-purple-700 dark:text-purple-300', mail: 'bg-blue-500/15 text-blue-700 dark:text-blue-300', tasks: 'bg-emerald-500/15 text-emerald-700 dark:text-emerald-300', github: 'bg-foreground/10 text-foreground', notion: 'bg-foreground/10 text-foreground', drive: 'bg-amber-500/15 text-amber-700 dark:text-amber-300', other: 'bg-muted text-muted-foreground' }
const kindName: Record<string, string> = { slack: 'Slack', mail: 'Mail', tasks: 'Task tracker', github: 'GitHub', notion: 'Notion', drive: 'Drive', other: 'Other' }

function Kind({ kind }: { kind: string }) {
  return <span title={kindName[kind] || kind} aria-label={kindName[kind] || kind}
    className={`mt-px flex h-3.5 w-3.5 shrink-0 items-center justify-center rounded-[3px] text-[8px] font-bold ${kindTone[kind] || kindTone.other}`}>{kindLetter[kind] || kindLetter.other}</span>
}

const taskWords: Record<string, string> = { open: 'asked', asked: 'asked', in_progress: 'working', blocked: 'blocked', needs_you: 'waiting on you', stalled: 'stalled', done: 'done' }
const taskTone: Record<string, string> = { in_progress: 'bg-sky-500/15 text-sky-700 dark:text-sky-300', blocked: 'bg-amber-500/15 text-amber-700 dark:text-amber-300', needs_you: 'bg-amber-500/15 text-amber-700 dark:text-amber-300', stalled: 'bg-amber-500/15 text-amber-700 dark:text-amber-300', done: 'bg-emerald-500/15 text-emerald-700 dark:text-emerald-300' }
const ring = 'focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'
const button = `rounded-md border border-border px-2 py-0.5 text-[11px] hover:bg-background/40 ${ring}`

function who(task: ProjectTask): string {
  if (task.yours) return 'you'
  if (task.held) return 'not chased'
  if (task.proposed) return `suggest ${task.proposed}`
  if (!task.assignee) return 'not handed out yet'
  const last = task.tasks?.[task.tasks.length - 1]
  return `${task.assignee}${last && taskWords[last.state] ? ` · ${taskWords[last.state]}` : ''}`
}

// Due dates read as a short day: "today", "Fri", "Dec 4". Overdue comes from the server.
function dueLabel(due: string): string {
  const [y, m, d] = due.split('-').map(Number)
  const date = new Date(y, m - 1, d)
  const today = new Date(); today.setHours(0, 0, 0, 0)
  const days = Math.round((date.getTime() - today.getTime()) / 86400000)
  if (days === 0) return 'today'
  if (days === 1) return 'tomorrow'
  if (days > 1 && days < 7) return date.toLocaleDateString(undefined, { weekday: 'short' })
  return date.toLocaleDateString(undefined, { month: 'short', day: 'numeric' })
}

const primary = `${button} border-transparent bg-primary font-medium text-primary-foreground hover:bg-primary/90`

function updatesToday(task: ProjectTask): number {
  const day = Date.now() / 1000 - 24 * 3600
  return task.activity?.filter(a => a.at >= day).length || 0
}

// A Needs-you task (owner, 9 Dec): what you must answer leads, the task title sits
// under it, and one row of answers; Dismiss shows on hover or keyboard focus.
// At full width the answers sit on the right so each task stays two lines.
function NeedsLine({ projectId, task, onOpen, onAgent, onDismiss, wide }: { projectId: string; task: ProjectTask; onOpen: () => void; onAgent?: Draft; onDismiss?: (task: ProjectTask) => void; wide?: boolean }) {
  const fresh = updatesToday(task)
  const checks = task.checklist || []
  const ticked = checks.filter(c => c.done).length
  const held = isHeldDraft(task)
  const actions = onAgent && !held ? <div className={`flex shrink-0 flex-wrap items-center gap-1 ${wide ? 'pt-1' : 'px-1.5 pb-1'}`}>
    {task.yours && <button type="button" onClick={() => onAgent(projectTaskMessage('done', task))} className={primary}>Done</button>}
    {task.proposed && !task.held && <button type="button" onClick={() => onAgent(projectTaskMessage('approve', task))} className={primary}>Approve</button>}
    {task.choices?.map((choice, i) => <button key={choice} type="button" onClick={() => onAgent(projectTaskAnswer(task, choice))} className={i === 0 && !task.proposed && !task.yours ? primary : button}>{choice}</button>)}
    <button type="button" onClick={() => onAgent(projectTaskMessage('reply', task))} className={button}>Reply…</button>
    {onDismiss && <button type="button" onClick={() => onDismiss(task)} title="Close it as not needed"
      className={`rounded px-1 text-[10.5px] text-muted-foreground opacity-0 hover:text-foreground focus-visible:opacity-100 group-focus-within:opacity-100 group-hover:opacity-100 ${ring}`}>Dismiss</button>}
  </div> : null
  return <div data-testid={TID.PROJECT_TASK} data-id={task.id} className={`group rounded-md hover:bg-background/40 ${wide ? 'flex items-start gap-3 px-1' : ''}`}>
    <div className="min-w-0 flex-1">
      <button type="button" onClick={onOpen} className={`block w-full rounded-md px-1.5 py-1 text-left ${ring}`}>
        <span className="flex items-start gap-1.5">
          {task.pinned && <Pin aria-label="Pinned" className="mt-0.5 h-3 w-3 shrink-0 text-muted-foreground"/>}
          <span className="line-clamp-2 min-w-0 flex-1 text-[11.5px] font-medium leading-snug text-foreground">{task.needs_you}</span>
          <span className="shrink-0 pt-px text-[10px] text-muted-foreground" title="Last update">{formatRelativeSeconds(task.at)}</span>
        </span>
        <span className="mt-0.5 flex min-w-0 items-center gap-1.5 text-[10.5px] text-muted-foreground">
          <span className="min-w-0 truncate">{task.title}</span>
          {checks.length ? <span className="shrink-0" title="Checklist done">☑ {ticked}/{checks.length}</span> : null}
          {fresh ? <span className="shrink-0 text-sky-600 dark:text-sky-400" title="Updates in the last 24 hours">{fresh} update{fresh === 1 ? '' : 's'} today</span> : null}
        </span>
      </button>
      {held ? <div className="mx-1.5 mb-1"><HeldDraft projectId={projectId} task={task} styles={{ btn: button, primary, text: 'line-clamp-4 whitespace-pre-line rounded-r-md border-l-2 border-border bg-muted/50 px-2 py-1 text-[11px] text-foreground' }} buttonsClass="mt-1 flex flex-wrap items-center gap-1"/></div>
        : task.draft ? <p className="mx-1.5 mb-1 line-clamp-4 whitespace-pre-line rounded-r-md border-l-2 border-border bg-muted/50 px-2 py-1 text-[11px] text-foreground">{task.draft}</p> : null}
    </div>
    {actions}
  </div>
}

// One task in two lines, full width: the title, then who has it (with their
// CLI logo) or what you need to do, the checklist, due date and counts.
function TaskLine({ projectId, task, onOpen, onAgent, onDismiss, answers = false, wide = false }: { projectId: string; task: ProjectTask; onOpen: () => void; onAgent?: Draft; onDismiss?: (task: ProjectTask) => void; answers?: boolean; wide?: boolean }) {
  if (answers && task.needs_you) return <NeedsLine projectId={projectId} task={task} onOpen={onOpen} onAgent={onAgent} onDismiss={onDismiss} wide={wide}/>
  const fresh = updatesToday(task)
  const checks = task.checklist || []
  const ticked = checks.filter(c => c.done).length
  return <div data-testid={TID.PROJECT_TASK} data-id={task.id} className="rounded-md hover:bg-background/40">
    <button type="button" onClick={onOpen} className={`block w-full rounded-md px-1.5 py-1 text-left ${ring}`}>
      <span className="flex items-start gap-1.5 text-[11.5px]">
        {task.pinned && <Pin aria-label="Pinned" className="mt-0.5 h-3 w-3 shrink-0 text-muted-foreground"/>}
        <span className="line-clamp-2 min-w-0 flex-1 leading-snug text-foreground">{task.title}</span>
        <span className="shrink-0 pt-px text-[10px] text-muted-foreground" title="Last update">{formatRelativeSeconds(task.at)}</span>
      </span>
      <span className="mt-0.5 flex flex-wrap items-center gap-x-1.5 gap-y-0.5 text-[10.5px]">
        {task.done && task.dismissed ? <span className="text-muted-foreground">✕ Dismissed</span>
          : task.done ? <span className="text-emerald-600 dark:text-emerald-400">✓ {task.step}</span>
          : task.needs_you ? <span className="min-w-0 font-medium text-amber-600 dark:text-amber-400">{task.needs_you}</span>
          : <span className="inline-flex min-w-0 items-center gap-1 text-muted-foreground">{task.step} ·{task.assignee && !task.held && !task.proposed ? <CodingCliIcon provider={task.assignee_cli} className="inline-flex h-3 w-3 shrink-0 items-center"/> : null}<span className={task.assignee && !task.held ? 'text-sky-600 dark:text-sky-400' : ''}>{who(task)}</span></span>}
        {!task.done && !task.needs_you && task.chase ? <span className={task.chase === 'stuck' ? 'font-medium text-red-600 dark:text-red-400' : 'text-amber-600 dark:text-amber-400'}>{task.chase === 'stuck' ? 'Stuck' : '⏰ Nudged'}{task.chase_at ? ` ${formatRelativeSeconds(task.chase_at)}` : ''}</span>
          : !task.done && !task.needs_you && task.from ? <span className="text-muted-foreground">↻ from {task.from}</span> : null}
        {task.due && !task.done ? <span className={`rounded px-1 text-[10px] ${task.overdue ? 'bg-amber-500/15 font-medium text-amber-700 dark:text-amber-300' : 'bg-muted text-muted-foreground'}`} title={`Due ${task.due}`}>{task.overdue ? 'overdue · ' : 'due '}{dueLabel(task.due)}</span> : null}
        {task.quiet_days ? <span className="rounded bg-muted px-1 text-[10px] text-muted-foreground" title="Nobody has updated it for a week or more">No update for {task.quiet_days} days</span> : null}
        {checks.length ? <span className="text-[10px] text-muted-foreground" title="Checklist done">☑ {ticked}/{checks.length}</span> : null}
        {task.links?.length ? <span className="text-muted-foreground">{task.links.length} link{task.links.length === 1 ? '' : 's'}</span> : null}
        {fresh ? <span className="text-sky-600 dark:text-sky-400" title="Updates in the last 24 hours">{fresh} update{fresh === 1 ? '' : 's'} today</span> : null}
      </span>
    </button>
  </div>
}

function LeadMenu({ row, onAgent, projectId }: { row: CrewPanelRow; onAgent: Draft; projectId?: string }) {
  const [open, setOpen] = useState(false)
  const ref = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (!open) return
    const down = (event: MouseEvent) => { if (ref.current && !ref.current.contains(event.target as Node)) setOpen(false) }
    const key = (event: KeyboardEvent) => { if (event.key === 'Escape') setOpen(false) }
    document.addEventListener('mousedown', down)
    document.addEventListener('keydown', key)
    return () => { document.removeEventListener('mousedown', down); document.removeEventListener('keydown', key) }
  }, [open])
  // How the list is run and Pause sit in the switch and strip above (owner, 27 Nov).
  const items = [
    ...(row.lead && row.tasks_mode !== 'off' ? [row.paused
      ? { label: 'Resume the lead', detail: 'Hand out and chase work again', message: projectLeadMessage('resume', row.lead) }
      : { label: 'Pause the lead', detail: 'New events wait until you resume', message: projectLeadMessage('pause', row.lead) }] : []),
    { label: 'Change setup', detail: 'What it watches, the lead, steps and rules', message: projectActivityChangeMessage },
  ]
  return <div ref={ref} className="relative shrink-0">
    <button type="button" aria-label="Tasks options" aria-haspopup="menu" aria-expanded={open} onClick={() => setOpen(value => !value)}
      className={`flex h-4 w-5 items-center justify-center rounded text-muted-foreground hover:bg-background/40 hover:text-foreground ${ring}`}><MoreHorizontal aria-hidden="true" className="h-3.5 w-3.5"/></button>
    {open && <div role="menu" className="absolute right-0 top-5 z-30 w-56 rounded-md border border-border bg-popover p-1 text-popover-foreground shadow-lg">
      {items.map(item => <button key={item.label} type="button" role="menuitem" onClick={() => { setOpen(false); onAgent(item.message) }}
        className="block w-full rounded px-2 py-1 text-left text-[11px] hover:bg-muted focus-visible:bg-muted focus-visible:outline-none">
        {item.label}<span className="block text-[10px] text-muted-foreground">{item.detail}</span>
      </button>)}
      {projectId && <PagePinMenuItem projectId={projectId} page="autopilot" onDone={() => setOpen(false)} className="flex w-full items-center gap-2 rounded px-2 py-1 text-left text-[11px] hover:bg-muted focus-visible:bg-muted focus-visible:outline-none"/>}
    </div>}
  </div>
}

// In the side panel: the usual hide/show row (owner, 26 Nov). Expanding it
// shows the list in place; a small icon opens it wide, like Team, for those
// who want more room.
export function ProjectTasksSummary({ row, projectId, storageKey, onAgent, onOpenTask, onOpenTasks }: { row: CrewPanelRow; projectId: string; storageKey: string; onAgent?: Draft; onOpenTask: (id: string) => void; onOpenTasks: () => void }) {
  const needs = (row.tasks || []).filter(t => !t.done && t.needs_you).length
  const open = row.open_count || 0
  return <WorkspaceCompactGroup flush title="Autopilot" icon={ListChecks}
    detail={<>{needs ? <span className="text-amber-600 dark:text-amber-400">{needs} need{needs === 1 ? 's' : ''} you</span> : null}
      {needs && open > needs ? ' · ' : ''}{open > needs || !needs ? `${open} open` : ''}</>}>
    {/* The open-wide icon sits inside the open list, not on the row (owner, 27 Nov). */}
    <ProjectTasksPanel row={row} projectId={projectId} storageKey={storageKey} onAgent={onAgent} onOpenTask={onOpenTask} onOpenWide={onOpenTasks}/>
  </WorkspaceCompactGroup>
}

function useFolded(storageKey: string, groups: ProjectTaskGroup[]) {
  const [folded, setFolded] = useState<Record<string, boolean>>(() => {
    try { return JSON.parse(localStorage.getItem(storageKey) || '{}') } catch { return {} }
  })
  const isFolded = (name: string) => folded[name] ?? !!groups.find(g => g.name === name)?.folded
  const toggle = (name: string) => setFolded(current => {
    const next = { ...current, [name]: !isFolded(name) }
    try { localStorage.setItem(storageKey, JSON.stringify(next)) } catch { /* this visit only */ }
    return next
  })
  return [isFolded, toggle] as const
}

export function useStored<T extends string>(key: string, initial: T): [T, (value: T) => void] {
  const [value, setValue] = useState<T>(() => { try { return (localStorage.getItem(key) as T) || initial } catch { return initial } })
  return [value, (next: T) => { setValue(next); try { localStorage.setItem(key, next) } catch { /* this visit only */ } }]
}

// Autopilot (approved mockup, 8 Dec; was the Tasks panel #4294): the status
// line, what needs you, what got done and the goals first; the task list
// itself folds away below. At full width the results sit beside Needs you,
// goals, who is working and the sources, and the list can show as a board.
export function ProjectTasksPanel({ row, projectId, storageKey, onAgent, onOpenTask, onOpenWide, onWatchers, wide = false }: { row: CrewPanelRow; projectId: string; storageKey: string; onAgent?: Draft; onOpenTask: (id: string) => void; onOpenWide?: () => void; onWatchers?: () => void; wide?: boolean }) {
  const onDismiss = (task: ProjectTask) => { void dismissProjectTask(projectId, task) }
  const sources = useAutopilotSources(projectId)
  const [showDone, setShowDone] = useState(false)
  const [expanded, setExpanded] = useState<Record<string, boolean>>({})
  const [showAll, setShowAll] = useStored<'open' | 'closed'>(`${storageKey}:all`, 'closed')
  const groups = row.task_groups || []
  const [isFolded, toggle] = useFolded(storageKey, groups)
  const all = row.tasks || []
  // No agent or step filters (owner, 27 Nov): who does what is the lead's job.
  const open = all.filter(t => !t.done), done = all.filter(t => t.done)
  const needsYou = open.filter(t => t.needs_you), rest = open.filter(t => !t.needs_you)
  // Old tasks (owner, 2 Dec): a week without an update; settle each with one click.
  const old = rest.filter(t => t.quiet_days)
  const [showOld, setShowOld] = useState(false)
  const line = (task: ProjectTask, answers = false) => <TaskLine key={task.id} projectId={projectId} task={task} onAgent={onAgent} onDismiss={onDismiss} answers={answers} wide={wide} onOpen={() => task.id && onOpenTask(task.id)}/>
  const sections = [...groups.map(g => ({ name: g.name, note: g.note })), { name: 'Other', note: '' }]
    .map(g => ({ ...g, tasks: rest.filter(t => (t.group || 'Other') === g.name), all: all.filter(t => (t.group || 'Other') === g.name) }))
    .filter(g => g.tasks.length)
  const resume = onAgent ? () => onAgent(projectLeadMessage('resume', row.lead)) : undefined
  const needs = needsYou.length ? <section aria-label="Needs you" className="rounded-lg border border-amber-500/40 bg-amber-500/5 p-1">
      <p className="px-1.5 pb-0.5 pt-0.5 text-[10px] font-semibold uppercase tracking-wide text-amber-600 dark:text-amber-400">Needs you <span className="font-normal">{needsYou.length}</span></p>
      <div className={wide ? 'divide-y divide-amber-500/15' : ''}>{needsYou.map(task => line(task, true))}</div>
    </section>
    : row.tasks_mode !== 'off' ? <p className="rounded-lg border border-dashed border-border px-2 py-1.5 text-center text-[11px] text-muted-foreground">✓ Nothing needs you.</p> : null
  const oldToggle = old.length && onAgent ? <button type="button" aria-expanded={showOld} onClick={() => setShowOld(value => !value)} className={`flex w-full items-center gap-1.5 rounded-md px-1.5 py-0.5 text-left text-[11px] ${ring}`}>
      <span className="shrink-0 font-medium text-foreground">{old.length === 1 ? '1 task looks old' : `${old.length} tasks look old`}</span>
      <span className="min-w-0 flex-1 truncate text-[10.5px] text-muted-foreground">no update for a week · still needed?</span>
      <ChevronRight aria-hidden="true" className={`h-3 w-3 shrink-0 text-muted-foreground transition-transform ${showOld ? 'rotate-90' : ''}`}/>
    </button> : null
  const oldList = showOld && onAgent ? old.map(task => <div key={task.id} className="flex items-center gap-1.5 px-1.5 py-0.5">
      <button type="button" onClick={() => task.id && onOpenTask(task.id)} className={`min-w-0 flex-1 truncate rounded text-left text-foreground hover:underline ${ring}`}>{task.title}</button>
      <span className="shrink-0 text-[10px] text-muted-foreground">{task.quiet_days}d</span>
      <button type="button" onClick={() => onDismiss(task)} className={button}>Dismiss</button>
      <button type="button" onClick={() => onAgent(projectTaskMessage('keep', task))} className={button}>Still needed</button>
    </div>) : null
  const oldBox = oldToggle ? <section aria-label="Look old" className="rounded-lg border border-border bg-muted/30 p-1">{oldToggle}{oldList}</section> : null
  const list = <>
    <div className={wide && groups.length ? 'gap-x-4 gap-y-2 lg:grid lg:grid-cols-2' : ''}>
    {sections.map(g => {
      const folded = groups.length ? isFolded(g.name) : false
      const finished = g.all.filter(t => t.done).length
      const shown = expanded[g.name] ? g.tasks : g.tasks.slice(0, 8)
      return <section key={g.name} aria-label={g.name}>
        {groups.length ? <button type="button" aria-expanded={!folded} onClick={() => toggle(g.name)} className={`flex w-full items-center gap-1.5 rounded-md px-1 py-1 text-left text-[11px] hover:bg-background/40 ${ring}`}>
          <ChevronRight aria-hidden="true" className={`h-3 w-3 shrink-0 text-muted-foreground transition-transform ${folded ? '' : 'rotate-90'}`}/>
          <span className="shrink-0 font-semibold text-foreground">{g.name}</span>
          <span className="shrink-0 text-muted-foreground">{g.tasks.length} open</span>
          <span className="min-w-0 flex-1 truncate text-[10.5px] text-muted-foreground">{g.note}</span>
          {g.all.length ? <span title={`${finished} of ${g.all.length} done`} className="h-1 w-10 shrink-0 overflow-hidden rounded-full bg-muted"><span className="block h-full rounded-full bg-emerald-500" style={{ width: `${Math.round(finished / g.all.length * 100)}%` }}/></span> : null}
        </button> : null}
        {!folded && shown.map(task => line(task))}
        {!folded && g.tasks.length > shown.length ? <button type="button" onClick={() => setExpanded(current => ({ ...current, [g.name]: true }))} className="px-1.5 text-[10.5px] text-muted-foreground hover:text-foreground">{g.tasks.length - shown.length} more</button> : null}
      </section>
    })}
    </div>
    {!open.length && <p className="px-1 py-0.5 text-[11px] text-muted-foreground">{`Nothing open. New work shows here once ${row.lead || 'the lead'} sorts it.`}</p>}
    {row.done_count ? <div className="border-t border-dashed border-border pt-1">
      <button type="button" aria-expanded={showDone} onClick={() => setShowDone(value => !value)} className="px-1 text-[10.5px] text-muted-foreground hover:text-foreground">✓ {row.done_count} done {showDone ? '▾' : '▸'}</button>
      {showDone && done.map(task => line(task))}
    </div> : null}
  </>
  // Full screen's List view shows the tasks open (the Board is the default view, AutopilotBoard); the side pane folds them.
  const tasksOpen = wide || showAll === 'open'
  const allTasks = <section aria-label="All tasks" className={wide ? '' : 'border-t border-border pt-1.5'}>
    <div className="flex items-center gap-2">
      {wide ? <p className="min-w-0 flex-1 truncate px-1 text-[10px] font-semibold uppercase tracking-wide text-muted-foreground">Tasks <span className="font-normal normal-case tracking-normal">{row.open_count || 0} open{row.done_count ? ` · ${row.done_count} done` : ''}</span></p>
      : <button type="button" aria-expanded={showAll === 'open'} onClick={() => setShowAll(showAll === 'open' ? 'closed' : 'open')} className={`flex min-w-0 flex-1 items-center gap-1.5 rounded-md px-1 py-0.5 text-left text-[11px] font-semibold text-muted-foreground hover:text-foreground ${ring}`}>
        <ChevronRight aria-hidden="true" className={`h-3 w-3 shrink-0 transition-transform ${showAll === 'open' ? 'rotate-90' : ''}`}/>
        <span className="truncate">All tasks · {row.open_count || 0} open{row.done_count ? ` · ${row.done_count} done` : ''}</span>
      </button>}
    </div>
    {tasksOpen && <div className="space-y-1.5 pt-1">
      {list}
      {row.tasks_mode !== 'off' && row.task_moves?.length ? <LeadMoves row={row} shown={wide ? 8 : 3}/> : null}
    </div>}
  </section>
  const focus = row.focus ? <p className="rounded-md bg-muted/60 px-2 py-1 text-[11.5px] text-foreground">{row.focus}</p> : null
  // Full screen (owner, 9 Dec): the lead and mode sit in the page header; status, what needs you, the board, then
  // results beside goals, work in progress and sources.
  // Full screen (owner, 9 Dec): the state sits in the page header; one line says what is wrong or waiting
  // (old tasks fold into it), then Needs you, the board, and results beside goals, work in progress and sources.
  if (wide) return <div className="space-y-4 text-[11.5px]">
    <div>
      <AutopilotStrip row={row} sources={sources}>{old.length && onAgent ? <span className="block w-72">{oldToggle}</span> : null}</AutopilotStrip>
      {oldList ? <section aria-label="Look old" className="mt-1 rounded-lg border border-border bg-muted/30 p-1">{oldList}</section> : null}
    </div>
    {focus}
    {needsYou.length ? needs : null}
    {allTasks}
    <div className="grid gap-6 border-t border-border pt-3 lg:grid-cols-[minmax(0,1.6fr)_minmax(0,1fr)]">
      <div className="min-w-0"><AutopilotResults row={row} projectId={projectId} wide onOpenTask={onOpenTask}/></div>
      <div className="min-w-0 space-y-4"><GoalCards row={row} onAgent={onAgent} onOpen={onOpenTask} wide/><AutopilotWorking row={row} onOpenTask={onOpenTask}/><AutopilotSources sources={sources} onOpen={onWatchers}/></div>
    </div>
  </div>
  return <div data-testid={onOpenWide ? TID.PROJECT_TASKS : undefined} className="space-y-1.5 px-0.5 pb-2 text-[11.5px]">
    <AutopilotControls row={row} onAgent={onAgent} onOpenWide={onOpenWide}/>
    <AutopilotStatus row={row} sources={sources} onResume={resume}/>
    {focus}
    {needs}
    {oldBox}
    <AutopilotResults row={row} projectId={projectId} onOpenTask={onOpenTask} onMore={onOpenWide}/>
    <GoalCards row={row} onAgent={onAgent} onOpen={onOpenTask}/>
    {allTasks}
  </div>
}

const modes = [{ id: 'off', label: 'Off', title: 'A plain list: nobody hands work out or chases it' }, { id: 'ask', label: 'Ask me', title: 'The lead suggests who does what; you approve' }, { id: 'auto', label: 'Auto', title: 'The lead hands work out and chases it until done' }] as const

// Organise vs drive (owner, 27 Nov): whether an agent runs the list is one
// switch; the Autopilot status line under it says how it is going.
export function AutopilotControls({ row, onAgent, onOpenWide, header = false, projectId }: { row: CrewPanelRow; onAgent?: Draft; onOpenWide?: () => void; header?: boolean; projectId?: string }) {
  const mode = row.tasks_mode || 'auto'
  return <div className="flex items-center gap-2 px-1 text-[10.5px] text-muted-foreground">
    <span className="min-w-0 flex-1 truncate">{row.lead ? <>Lead: <b className="font-medium text-foreground">{row.lead}</b></> : 'No lead yet'}</span>
    {onAgent ? <span role="radiogroup" aria-label="How the list is run" className="inline-flex shrink-0 overflow-hidden rounded-md border border-border">
      {modes.map(m => <button key={m.id} type="button" role="radio" aria-checked={mode === m.id} title={m.title} onClick={() => mode !== m.id && onAgent(projectLeadMessage(m.id, row.lead))}
        className={`border-border px-2 py-0.5 text-[10.5px] [&:not(:first-child)]:border-l ${mode === m.id ? 'bg-foreground text-background' : 'hover:bg-background/40'} ${ring}`}>{m.label}</button>)}
    </span> : <span className="shrink-0">{modes.find(m => m.id === mode)?.label}</span>}
    {/* In the page header, a paused lead gets its Resume button here (owner, 9 Dec). */}
    {header && onAgent && row.paused && mode !== 'off' ? <button type="button" onClick={() => onAgent(projectLeadMessage('resume', row.lead))} className={primary}>Resume</button> : null}
    {onAgent && <LeadMenu row={row} onAgent={onAgent} projectId={header ? projectId : undefined}/>}
    {onOpenWide && <button type="button" onClick={onOpenWide} aria-label="Open Autopilot wide" title="Open wide"
      className={`flex h-4 w-5 shrink-0 items-center justify-center rounded text-muted-foreground hover:bg-background/40 hover:text-foreground ${ring}`}><Maximize2 aria-hidden="true" className="h-3 w-3"/></button>}
  </div>
}

const moveMark: Record<string, string> = { goal: '◎', gave: '→', moved: '↻', nudged: '⏰', stuck: '!', suggested: '?', asked: '?', closed: '✓', step: '▸' }

// "What the lead did": the server records each hand-out, nudge, move, question and close.
function LeadMoves({ row, shown }: { row: CrewPanelRow; shown: number }) {
  const [all, setAll] = useState(false)
  const moves: ProjectTaskMove[] = row.task_moves || []
  return <section aria-label="What the lead did" className="border-t border-border pt-1">
    <p className="px-1 pb-0.5 text-[10px] font-semibold uppercase tracking-wide text-muted-foreground">What the lead did</p>
    <ul className="space-y-0.5">{(all ? moves : moves.slice(0, shown)).map((m, i) => <li key={i} className="flex items-baseline gap-1.5 px-1 text-[11px]">
      <span aria-hidden="true" className={`w-3 shrink-0 text-center ${m.kind === 'stuck' ? 'text-red-600 dark:text-red-400' : m.kind === 'closed' ? 'text-emerald-600 dark:text-emerald-400' : 'text-muted-foreground'}`}>{moveMark[m.kind] || '•'}</span>
      <span className="min-w-0 flex-1 text-foreground">{m.text}{m.by && m.by !== row.lead ? <span className="text-muted-foreground"> · {m.by}</span> : null}</span>
      <span className="shrink-0 text-[10px] text-muted-foreground">{formatRelativeSeconds(m.at)}</span>
    </li>)}</ul>
    {!all && moves.length > shown ? <button type="button" onClick={() => setAll(true)} className="px-1 text-[10.5px] text-muted-foreground hover:text-foreground">{moves.length - shown} more</button> : null}
  </section>
}

function Ref({ item }: { item: ProjectTaskRef }) {
  const body = <><Kind kind={item.kind}/><span className="min-w-0 flex-1"><span className="block truncate text-foreground">{item.title}</span><span className="block text-[10px] text-muted-foreground">{kindName[item.kind] || item.kind}{item.by ? ` · added by ${item.by}` : ''}</span></span></>
  return item.url
    ? <a href={item.url} target="_blank" rel="noopener noreferrer" className="flex items-center gap-2 rounded-md border border-border px-2 py-1 hover:bg-background/40">{body}<ExternalLink aria-hidden="true" className="h-3 w-3 shrink-0 text-muted-foreground"/></a>
    : <div className="flex items-center gap-2 rounded-md border border-border px-2 py-1">{body}</div>
}

// One task's page; it takes the whole side panel so nothing is squeezed.
export function ProjectTaskPage({ row, projectId, task, onAgent }: { row: CrewPanelRow; projectId: string; task: ProjectTask; onAgent?: Draft }) {
  const dismiss = () => { void dismissProjectTask(projectId, task) }
  const steps = row.steps || []
  const at = Math.max(0, steps.indexOf(task.step || steps[0]))
  const checks = task.checklist || []
  const ticked = checks.filter(c => c.done).length
  const head = 'mb-1 mt-3 flex items-baseline gap-1.5 text-[10px] font-semibold uppercase tracking-wide text-muted-foreground'
  const source = task.sources?.[0]
  return <div className="space-y-0.5 px-1 pb-2 text-[11.5px]">
    <h3 className="text-[13px] font-semibold leading-snug text-foreground">{task.title}</h3>
    <p className="flex flex-wrap items-center gap-1 text-[10.5px] text-muted-foreground">
      {source && <><Kind kind={source.kind}/><span>From {kindName[source.kind] || source.kind}</span><span>·</span></>}
      <span>{task.done ? 'finished' : task.yours ? 'yours to do' : task.assignee ? `with ${task.assignee}` : task.proposed ? `suggested: ${task.proposed}` : 'not handed out yet'}</span><span>·</span><span>{formatRelativeSeconds(task.at, { style: 'long' })}</span>
      {task.held && <span className="rounded bg-muted px-1 text-muted-foreground">not chased</span>}
      {task.quiet_days ? <span className="rounded bg-muted px-1 text-muted-foreground">no update for {task.quiet_days} days</span> : null}
      {task.dismissed && <span className="rounded bg-muted px-1 text-muted-foreground">dismissed</span>}
      {!task.done && task.chase && <span className={`rounded px-1 ${task.chase === 'stuck' ? 'bg-red-500/15 text-red-700 dark:text-red-300' : 'bg-amber-500/15 text-amber-700 dark:text-amber-300'}`}>{task.chase === 'stuck' ? 'stuck' : 'nudged'}{task.chase_at ? ` ${formatRelativeSeconds(task.chase_at)}` : ''}</span>}
      {task.from && <span>· moved from {task.from}</span>}
      {task.goal_name && <span className="rounded bg-primary/10 px-1 text-primary">◎ {task.goal_name}</span>}
    </p>
    {task.done_when ? <p className="pt-1 text-[11px] text-foreground"><span className="text-muted-foreground">Done when </span>{task.done_when}</p> : null}
    <ol aria-label="Steps" className="flex flex-wrap gap-1 pt-1.5 text-[10.5px]">
      {steps.map((step, index) => <li key={step} aria-current={index === at ? 'step' : undefined}
        className={`rounded px-1.5 ${index === at ? (task.done ? 'bg-emerald-500/15 font-medium text-emerald-700 dark:text-emerald-300' : 'bg-amber-500/15 font-medium text-foreground') : index < at ? 'text-emerald-700 dark:text-emerald-400' : 'text-muted-foreground'}`}>{index < at ? '✓ ' : ''}{step}</li>)}
    </ol>
    {task.needs_you && <div className="mt-2 rounded-lg border border-amber-500/40 bg-amber-500/5 px-2.5 py-2">
      <p><span className="font-semibold text-amber-600 dark:text-amber-400">Needs you:</span> <span className="text-foreground">{task.needs_you}</span></p>
      {isHeldDraft(task) ? <HeldDraft projectId={projectId} task={task} styles={{ btn: button, primary, text: 'mt-1.5 whitespace-pre-line rounded-r-md border-l-2 border-border bg-background/70 px-2 py-1.5 text-foreground' }}/>
        : task.draft ? <p className="mt-1.5 whitespace-pre-line rounded-r-md border-l-2 border-border bg-background/70 px-2 py-1.5 text-foreground">{task.draft}</p> : null}
      {onAgent && !isHeldDraft(task) && <div className="mt-1.5 flex flex-wrap gap-1.5">
        {task.yours && <button type="button" onClick={() => onAgent(projectTaskMessage('done', task))} className={`${button} border-transparent bg-primary font-medium text-primary-foreground hover:bg-primary/90`}>Done</button>}
        {task.proposed && !task.held && <button type="button" onClick={() => onAgent(projectTaskMessage('approve', task))} className={`${button} border-transparent bg-primary font-medium text-primary-foreground hover:bg-primary/90`}>Approve → {task.proposed}</button>}
        {task.choices?.map((choice, i) => <button key={choice} type="button" onClick={() => onAgent(projectTaskAnswer(task, choice))} className={i === 0 && !task.yours ? `${button} border-transparent bg-primary font-medium text-primary-foreground hover:bg-primary/90` : button}>{choice}</button>)}
        <button type="button" onClick={dismiss} className={button} title="Close it as not needed">Dismiss</button>
        <button type="button" onClick={() => onAgent(projectTaskMessage('reply', task))} className={button}>Reply…</button>
      </div>}
    </div>}
    {checks.length ? <>
      <p className={head}>Checklist <span className="font-normal normal-case tracking-normal">{ticked} of {checks.length}</span></p>
      <div className="mb-1 h-1 overflow-hidden rounded-full bg-muted"><div className="h-full rounded-full bg-emerald-500" style={{ width: `${Math.round(ticked / checks.length * 100)}%` }}/></div>
      <ul aria-label="Checklist" className="space-y-0.5">
        {checks.map((c, i) => <li key={i} className="flex items-start gap-2">
          <button type="button" role="checkbox" aria-checked={!!c.done} aria-label={`${c.done ? 'Untick' : 'Tick'} ${c.text}`} disabled={!onAgent} onClick={() => onAgent?.(projectTaskTick(task, i, !c.done))}
            className={`mt-0.5 flex h-3.5 w-3.5 shrink-0 items-center justify-center rounded-[3px] border text-[9px] ${c.done ? 'border-emerald-500 bg-emerald-500 text-background' : 'border-border hover:border-foreground/50'} ${ring}`}>{c.done ? '✓' : ''}</button>
          <span className={`min-w-0 flex-1 ${c.done ? 'text-muted-foreground line-through' : 'text-foreground'}`}>{c.text}</span>
          {c.done && c.by ? <span className="shrink-0 text-[10px] text-muted-foreground">{c.by}</span> : null}
        </li>)}
      </ul>
    </> : null}
    {task.tasks?.length ? <>
      <p className={head}>Who is working on it</p>
      <ul className="space-y-1">{task.tasks.map((t, i) => <li key={i}>
        <span className="flex items-center gap-2"><CodingCliIcon provider={t.cli} className="inline-flex h-3.5 w-3.5 shrink-0 items-center"/><span className="min-w-0 flex-1 truncate text-foreground">{t.agent}</span><span className={`shrink-0 rounded-full px-1.5 text-[10px] ${taskTone[t.state] || 'bg-muted text-muted-foreground'}`}>{taskWords[t.state] || t.state}</span></span>
        {t.title ? <span className="block truncate text-[10.5px] text-muted-foreground">{t.title}</span> : null}
      </li>)}</ul>
    </> : null}
    <p className={head}>Linked {task.links?.length ? <span className="font-normal normal-case tracking-normal">{task.links.length}</span> : null}</p>
    {task.links?.length || task.sources?.length
      ? <div className="space-y-1">{[...(task.links || []), ...(task.sources || [])].map((s, i) => <Ref key={i} item={s}/>)}</div>
      : <p className="text-[10.5px] text-muted-foreground">Nothing linked yet. Agents add pull requests, tickets, docs and threads as they work.</p>}
    {task.activity?.length ? <>
      <p className={head}>What&rsquo;s happening</p>
      <ul className="space-y-1 border-l border-border pl-2.5 text-[11px]">
        {[...task.activity].reverse().map((a, i) => <li key={i}><span className="text-foreground">{a.url ? <a href={a.url} target="_blank" rel="noopener noreferrer" className="hover:underline">{a.text}</a> : a.text}</span> <span className="text-[10px] text-muted-foreground">{formatRelativeSeconds(a.at)}</span></li>)}
      </ul>
    </> : null}
    {task.history?.length ? <>
      <p className={head}>History</p>
      <ul aria-label="History" className="space-y-1 border-l border-border pl-2.5 text-[11px]">
        {task.history.map((move, index) => <li key={index}><span className="text-foreground">{move.by || 'An agent'}{move.step ? ` → ${move.step}` : ''}</span> <span className="text-[10px] text-muted-foreground">{formatRelativeSeconds(move.at)}</span>{move.note && <span className="block text-muted-foreground">{move.note}</span>}</li>)}
      </ul>
    </> : null}
    {onAgent && !task.done && <div className="flex flex-wrap gap-1.5 pt-3">
      <button type="button" onClick={() => onAgent(projectTaskMessage('reassign', task))} className={button}>Reassign</button>
      {!task.yours && <button type="button" onClick={() => onAgent(projectTaskMessage(task.held ? 'unhold' : 'hold', task))} className={button} title={task.held ? 'The lead hands out, nudges and reassigns it again' : 'Stays on the list; the lead leaves it alone'}>{task.held ? 'Let the lead chase it' : "Don't chase"}</button>}
      <button type="button" onClick={() => onAgent(projectTaskMessage('move', task))} className={button}>Move…</button>
      {!task.needs_you && <button type="button" onClick={dismiss} className={button} title="Close it as not needed">Not needed</button>}
    </div>}
  </div>
}

// What a Tasks page id opens: a task, or a goal ("goal:<id>") with its tasks.
export function projectTasksItemTitle(row: CrewPanelRow, id: string): string | undefined {
  if (id.startsWith('goal:')) return row.goals?.find(g => g.id === id.slice(5))?.name
  return row.tasks?.find(t => t.id === id)?.title
}

export function ProjectTasksItem({ row, projectId, id, onAgent, onOpenTask }: { row: CrewPanelRow; projectId: string; id: string; onAgent?: Draft; onOpenTask: (id: string) => void }) {
  if (id.startsWith('goal:')) {
    const goal = row.goals?.find(g => g.id === id.slice(5))
    if (!goal) return null
    const tasks = (row.tasks || []).filter(t => t.goal === goal.id && !t.done)
    return <GoalPage g={goal} onAgent={onAgent}>
      <p className="mb-1 mt-3 text-[10px] font-semibold uppercase tracking-wide text-muted-foreground">Tasks for this goal <span className="font-normal normal-case tracking-normal">{tasks.length}</span></p>
      {tasks.length ? tasks.map(t => <TaskLine key={t.id} projectId={projectId} task={t} onAgent={onAgent} onDismiss={task => { void dismissProjectTask(projectId, task) }} answers onOpen={() => t.id && onOpenTask(t.id)}/>)
        : <p className="text-[10.5px] text-muted-foreground">No open tasks yet; the lead plans them at its next review.</p>}
    </GoalPage>
  }
  const task = row.tasks?.find(t => t.id === id)
  return task ? <ProjectTaskPage row={row} projectId={projectId} task={task} onAgent={onAgent}/> : null
}
