import type { ReactNode } from 'react'
import { Target } from 'lucide-react'
import type { CrewPanelRow, ProjectGoal } from './useCrewPanel'

// Goals in Tasks (approved mockup, 29 Nov): what the lead works
// toward, with the number now against the target, the needed pace and on
// track or behind. The server works all of it out; the panel only draws it.
// Each control drafts a message in the project chat, like the rest of the list.

type Draft = (message: string) => void
const ring = 'focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'
export const num = (v: number) => v.toLocaleString(undefined, { maximumFractionDigits: 2 })
const statusWords: Record<string, string> = { on_track: 'On track', behind: 'Behind', reached: 'Reached', dropped: 'Dropped' }
const statusTone: Record<string, string> = { on_track: 'bg-emerald-500/15 text-emerald-700 dark:text-emerald-300', behind: 'bg-amber-500/15 text-amber-700 dark:text-amber-300', reached: 'bg-sky-500/15 text-sky-700 dark:text-sky-300', dropped: 'bg-muted text-muted-foreground' }
const lineTone = (g: ProjectGoal) => g.status === 'behind' ? 'stroke-amber-500' : 'stroke-emerald-500'

// An outcome goal (owner, 16 Dec) is reached when its done_when holds; progress is its tasks, not a number.
export const isOutcome = (g: ProjectGoal) => !!g.done_when && !(g.points?.length)
const taskCount = (g: ProjectGoal) => (g.done_tasks || 0) + (g.open_tasks || 0)
const ProposedChip = ({ g }: { g: ProjectGoal }) => g.proposed ? <span className="shrink-0 rounded-full bg-amber-500/15 px-1.5 text-[10px] text-amber-700 dark:text-amber-300" title="The lead suggested it; approve it in Needs you">Proposed</span> : null

export const goalNewMessage = 'New goal for this project: '
export function goalMessage(kind: 'change' | 'reached' | 'dropped' | 'read', g: ProjectGoal): string {
  if (kind === 'read') return `Read the number for the goal "${g.name}" now and record it (task_settings goal {id: ${g.id}, value}). Check that the daily reading schedule is running and fix it if not.`
  if (kind === 'reached') return `Mark the goal "${g.name}" as reached (task_settings goal {id: ${g.id}, state: reached}) and close or regroup its open tasks.`
  if (kind === 'dropped') return `Drop the goal "${g.name}" (task_settings goal {id: ${g.id}, state: dropped}) and ask me what to do with its open tasks.`
  return `Change the goal "${g.name}" (now ${isOutcome(g) ? g.done_when : num(g.target)}${g.due ? ` by ${g.due}` : ''}): `
}

// When the lead last read the number (owner, 29 Nov: measuring stays with the
// lead; the panel shows when it last happened and when it stopped).
function lastRead(g: ProjectGoal): string {
  if (!g.last_read_at) return 'Not read yet'
  const d = new Date(g.last_read_at * 1000), today = new Date()
  const time = d.toLocaleTimeString(undefined, { hour: 'numeric', minute: '2-digit' })
  if (d.toDateString() === today.toDateString()) return `Last read ${time} today`
  today.setDate(today.getDate() - 1)
  if (d.toDateString() === today.toDateString()) return `Last read ${time} yesterday`
  return `Last read ${d.toLocaleDateString(undefined, { day: 'numeric', month: 'short' })}`
}
const quietWords = (g: ProjectGoal) => g.last_read_at ? `No reading for ${g.quiet_days} days` : `No reading in ${g.quiet_days} days`

function progress(g: ProjectGoal, v: number) {
  if (isOutcome(g)) return taskCount(g) ? (g.done_tasks || 0) / taskCount(g) * 100 : 0
  const span = g.target - g.start
  return span ? Math.max(0, Math.min(100, (v - g.start) / span * 100)) : 0
}

export function GoalStatus({ g }: { g: ProjectGoal }) {
  return g.status ? <span className={`shrink-0 rounded-full px-1.5 text-[10px] ${statusTone[g.status]}`}>{statusWords[g.status]}</span> : null
}

// Goals sit apart from tasks (owner, 29 Nov): a compact band, one line per
// goal with the number against the target and on track or behind, a thin bar
// with a mark where it should be today. Clicking one opens it wide.
export function GoalLine({ g, onOpen }: { g: ProjectGoal; onOpen: () => void }) {
  const done = g.status === 'reached' || g.status === 'dropped'
  return <button type="button" onClick={onOpen} className={`block w-full rounded-md px-1.5 py-1 text-left hover:bg-background/60 ${ring}`}>
    <span className="flex items-center gap-1.5 text-[11.5px]">
      <Target aria-hidden="true" className="h-3 w-3 shrink-0 text-primary"/>
      <span className="min-w-0 flex-1 truncate text-foreground">{g.name}</span>
      {isOutcome(g)
        ? <span className="shrink-0 tabular-nums text-[11px] text-muted-foreground">{taskCount(g) ? `${g.done_tasks || 0}/${taskCount(g)} tasks` : 'no tasks yet'}{g.due ? ` · by ${g.due}` : ''}</span>
        : <span className="shrink-0 tabular-nums text-[11px]"><span className="font-semibold text-foreground">{num(g.now)}</span><span className="text-muted-foreground"> / {num(g.target)}{g.unit ? ` ${g.unit}` : ''}</span></span>}
      <ProposedChip g={g}/>
      <GoalStatus g={g}/>
    </span>
    {g.quiet_days ? <span className="block pl-[18px] text-[10px] text-amber-700 dark:text-amber-300">{quietWords(g)}</span> : null}
    <span className="relative mt-1 block h-0.5 rounded-full bg-muted">
      <span className={`block h-full rounded-full ${g.status === 'behind' ? 'bg-amber-500' : 'bg-emerald-500'}`} style={{ width: `${progress(g, g.now)}%` }}/>
      {g.expected !== undefined && !done ? <span title="Where it should be today" className="absolute -top-0.5 h-1.5 w-0.5 bg-foreground/50" style={{ left: `${progress(g, g.expected)}%` }}/> : null}
    </span>
  </button>
}

export function GoalCards({ row, onAgent, onOpen, wide = false }: { row: CrewPanelRow; onAgent?: Draft; onOpen: (id: string) => void; wide?: boolean }) {
  const goals = row.goals || []
  if (!goals.length) return null
  return <section aria-label="Goals" className="rounded-lg border border-primary/25 bg-primary/5 p-1">
    <p className="flex items-center px-1.5 pb-0.5 pt-0.5 text-[10px] font-semibold uppercase tracking-wide text-primary">Goals <span className="ml-1 font-normal normal-case tracking-normal text-muted-foreground">what the work should move</span>
      {onAgent && <button type="button" onClick={() => onAgent(goalNewMessage)} className="ml-auto text-[10.5px] font-normal normal-case tracking-normal text-primary hover:underline">+ Add</button>}</p>
    <div className={wide ? 'gap-x-3 lg:grid lg:grid-cols-2' : ''}>{goals.map(g => <GoalLine key={g.id} g={g} onOpen={() => onOpen(`goal:${g.id}`)}/>)}</div>
  </section>
}

function Chart({ g }: { g: ProjectGoal }) {
  const pts = g.points || []
  const w = 400, h = 120, pad = 8
  const t0 = g.created_at, t1 = g.due ? new Date(`${g.due}T23:59:59`).getTime() / 1000 : (pts[pts.length - 1]?.at || t0 + 1)
  const lo = Math.min(g.start, g.target, ...pts.map(p => p.value)), hi = Math.max(g.start, g.target, ...pts.map(p => p.value))
  const x = (t: number) => t1 > t0 ? Math.max(0, Math.min(w, (t - t0) / (t1 - t0) * w)) : 0
  const y = (v: number) => hi === lo ? h / 2 : h - pad - (v - lo) / (hi - lo) * (h - 2 * pad)
  return <svg viewBox={`0 0 ${w} ${h}`} className="block w-full" role="img" aria-label={`${g.name}: ${num(g.now)} of ${num(g.target)}`}>
    <line x1={0} x2={w} y1={y(g.target)} y2={y(g.target)} className="stroke-border"/>
    {g.due ? <line x1={0} y1={y(g.start)} x2={w} y2={y(g.target)} strokeDasharray="3 4" className="stroke-muted-foreground"/> : null}
    {pts.length > 1 ? <polyline points={pts.map(p => `${x(p.at)},${y(p.value)}`).join(' ')} fill="none" strokeWidth={2.5} className={lineTone(g)}/> : null}
    {pts.length ? <circle cx={x(pts[pts.length - 1].at)} cy={y(g.now)} r={3.5} className={`${lineTone(g)} fill-background`} strokeWidth={2}/> : null}
  </svg>
}

const tryTone: Record<string, string> = { keep: 'text-emerald-600 dark:text-emerald-400', stopped: 'text-red-600 dark:text-red-400', testing: 'text-muted-foreground' }

// A goal's page: the number and pace, the chart against the needed pace, what
// the lead is trying, the goal's settings and its tasks (rendered by the caller).
export function GoalPage({ g, onAgent, children }: { g: ProjectGoal; onAgent?: Draft; children?: ReactNode }) {
  const head = 'mb-1 mt-3 text-[10px] font-semibold uppercase tracking-wide text-muted-foreground'
  const link = 'text-[11px] text-primary hover:underline'
  return <div className="space-y-0.5 px-1 pb-2 text-[11.5px]">
    <p className="flex items-center gap-1.5"><Target aria-hidden="true" className="h-3.5 w-3.5 text-muted-foreground"/><span className="text-[13px] font-semibold text-foreground">{g.name}</span><ProposedChip g={g}/><GoalStatus g={g}/>{g.days_left ? <span className="ml-auto text-[10.5px] text-muted-foreground">{g.days_left} days left</span> : null}</p>
    {isOutcome(g) ? <div className="mt-1 rounded-lg border border-border bg-background/60 p-2">
      <p className="text-foreground"><span className="text-muted-foreground">Done when </span>{g.done_when}{g.due ? <span className="text-muted-foreground"> · by {g.due}</span> : null}</p>
      <p className="mt-1 text-[10.5px] text-muted-foreground">{taskCount(g) ? `${g.done_tasks || 0} of ${taskCount(g)} tasks done` : 'The lead adds the tasks that get it done.'}</p>
      <span className="mt-1 block h-1 rounded-full bg-muted"><span className="block h-full rounded-full bg-emerald-500" style={{ width: `${progress(g, 0)}%` }}/></span>
    </div> : <div className="mt-1 rounded-lg border border-border bg-background/60 p-2">
      <p className="flex flex-wrap items-baseline gap-x-1.5"><span className="text-[16px] font-semibold tabular-nums text-foreground">{num(g.now)}</span><span className="text-muted-foreground">of {num(g.target)}{g.unit ? ` ${g.unit}` : ''}{g.due ? ` by ${g.due}` : ''}</span>
        {g.per_day !== undefined || g.need_per_day !== undefined ? <span className={`ml-auto text-[10.5px] ${g.status === 'behind' ? 'text-amber-600 dark:text-amber-400' : 'text-emerald-600 dark:text-emerald-400'}`}>{g.per_day !== undefined ? `${g.per_day >= 0 ? '+' : ''}${num(g.per_day)}/day` : ''}{g.need_per_day !== undefined ? `${g.per_day !== undefined ? ', ' : ''}need ${g.need_per_day >= 0 ? '+' : ''}${num(g.need_per_day)}/day` : ''}</span> : null}</p>
      <p className={`flex flex-wrap items-center gap-x-2 text-[10.5px] ${g.quiet_days ? 'rounded bg-amber-500/10 px-1.5 py-0.5 text-amber-700 dark:text-amber-300' : 'text-muted-foreground'}`}>
        <span>{g.quiet_days ? `${quietWords(g)}. ${lastRead(g)}.` : lastRead(g)}{!g.quiet_days && g.measured ? ` · ${g.measured}` : ''}</span>
        {onAgent && !g.state ? <button type="button" onClick={() => onAgent(goalMessage('read', g))} className="ml-auto text-primary hover:underline">{g.quiet_days ? 'Ask the lead to fix it' : 'Read it now'}</button> : null}
      </p>
      {(g.points?.length || 0) > 1 ? <Chart g={g}/> : <p className="pt-1 text-[10.5px] text-muted-foreground">The chart starts after a second daily reading.</p>}
    </div>}
    {g.trying || g.tries?.length ? <>
      <p className={head}>What the lead is trying</p>
      {g.trying ? <p className="text-foreground"><span className="font-medium">Now:</span> {g.trying}</p> : null}
      <ul className="divide-y divide-dashed divide-border">{(g.tries || []).map((t, i) => <li key={i} className="flex items-baseline gap-2 py-0.5">
        <span className="min-w-0 flex-1 text-foreground">{t.what}</span>
        {t.result ? <span className={`shrink-0 text-[10.5px] ${tryTone[t.state || 'testing']}`}>{t.result}</span> : null}
        {t.state ? <span className="w-12 shrink-0 text-right text-[10px] text-muted-foreground">{t.state}</span> : null}
      </li>)}</ul>
    </> : null}
    {children}
    <p className={head}>Goal</p>
    <dl className="grid grid-cols-[84px_1fr] gap-x-2 gap-y-0.5">
      {isOutcome(g) ? <><dt className="text-muted-foreground">Done when</dt><dd className="text-foreground">{g.done_when}{g.due ? ` by ${g.due}` : ''}</dd></> : <>
        <dt className="text-muted-foreground">Target</dt><dd className="text-foreground">{num(g.target)}{g.unit ? ` ${g.unit}` : ''}{g.due ? ` by ${g.due}` : ''} (from {num(g.start)})</dd>
        <dt className="text-muted-foreground">Measured</dt><dd className="text-foreground">{g.measured || 'Not set yet: ask the lead how it reads the number'}</dd>
      </>}
      {g.rules ? <><dt className="text-muted-foreground">Rules</dt><dd className="text-foreground">{g.rules}</dd></> : null}
    </dl>
    {onAgent && <div className="flex flex-wrap gap-3 pt-2">
      <button type="button" onClick={() => onAgent(goalMessage('change', g))} className={link}>Change goal</button>
      {g.status !== 'reached' && <button type="button" onClick={() => onAgent(goalMessage('reached', g))} className={link}>Mark reached</button>}
      {g.status !== 'dropped' && <button type="button" onClick={() => onAgent(goalMessage('dropped', g))} className="text-[11px] text-muted-foreground hover:underline">Drop</button>}
    </div>}
  </div>
}
