import type { ReactNode } from 'react'
import { Target } from 'lucide-react'
import type { CrewPanelRow, ProjectGoal } from './useCrewPanel'

// Goals in Project tasks (approved mockup, 29 Nov): what the lead works
// toward, with the number now against the target, the needed pace and on
// track or behind. The server works all of it out; the panel only draws it.
// Each control drafts a message in the project chat, like the rest of the list.

type Draft = (message: string) => void
const ring = 'focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'
export const num = (v: number) => v.toLocaleString(undefined, { maximumFractionDigits: 2 })
const statusWords: Record<string, string> = { on_track: 'On track', behind: 'Behind', reached: 'Reached', dropped: 'Dropped' }
const statusTone: Record<string, string> = { on_track: 'bg-emerald-500/15 text-emerald-700 dark:text-emerald-300', behind: 'bg-amber-500/15 text-amber-700 dark:text-amber-300', reached: 'bg-sky-500/15 text-sky-700 dark:text-sky-300', dropped: 'bg-muted text-muted-foreground' }
const lineTone = (g: ProjectGoal) => g.status === 'behind' ? 'stroke-amber-500' : 'stroke-emerald-500'

export const goalNewMessage = 'New goal for this project: '
export function goalMessage(kind: 'change' | 'reached' | 'dropped', g: ProjectGoal): string {
  if (kind === 'reached') return `Mark the goal "${g.name}" as reached (task_settings goal {id: ${g.id}, state: reached}) and close or regroup its open tasks.`
  if (kind === 'dropped') return `Drop the goal "${g.name}" (task_settings goal {id: ${g.id}, state: dropped}) and ask me what to do with its open tasks.`
  return `Change the goal "${g.name}" (now ${num(g.target)}${g.due ? ` by ${g.due}` : ''}): `
}

function progress(g: ProjectGoal, v: number) {
  const span = g.target - g.start
  return span ? Math.max(0, Math.min(100, (v - g.start) / span * 100)) : 0
}

function Spark({ g, w = 84, h = 24 }: { g: ProjectGoal; w?: number; h?: number }) {
  const pts = g.points || []
  if (pts.length < 2) return null
  const lo = Math.min(g.start, g.target, ...pts.map(p => p.value)), hi = Math.max(g.start, g.target, ...pts.map(p => p.value))
  const y = (v: number) => hi === lo ? h / 2 : h - (v - lo) / (hi - lo) * h
  const line = pts.map((p, i) => `${(i / (pts.length - 1) * w).toFixed(1)},${y(p.value).toFixed(1)}`).join(' ')
  return <svg aria-hidden="true" width={w} height={h} className="shrink-0 overflow-visible"><polyline points={line} fill="none" strokeWidth={2} className={lineTone(g)}/></svg>
}

export function GoalStatus({ g }: { g: ProjectGoal }) {
  return g.status ? <span className={`shrink-0 rounded-full px-1.5 text-[10px] ${statusTone[g.status]}`}>{statusWords[g.status]}</span> : null
}

// One goal card: name, status, the number against the target, a trend, a bar
// with a mark where it should be today, and what the lead is trying now.
export function GoalCard({ g, onOpen }: { g: ProjectGoal; onOpen: () => void }) {
  const done = g.status === 'reached' || g.status === 'dropped'
  return <button type="button" onClick={onOpen} className={`block w-full rounded-lg border border-border bg-background/60 px-2 py-1.5 text-left hover:border-foreground/30 ${ring}`}>
    <span className="flex items-center gap-1.5 text-[11.5px]">
      <Target aria-hidden="true" className="h-3 w-3 shrink-0 text-muted-foreground"/>
      <span className="min-w-0 flex-1 truncate font-semibold text-foreground">{g.name}</span>
      <GoalStatus g={g}/>
      {g.due && !done ? <span className="shrink-0 text-[10px] text-muted-foreground">by {g.due}</span> : null}
    </span>
    <span className="mt-0.5 flex items-end gap-1.5">
      <span className="text-[14px] font-semibold tabular-nums text-foreground">{num(g.now)}</span>
      <span className="pb-px text-[10.5px] tabular-nums text-muted-foreground">/ {num(g.target)}{g.unit ? ` ${g.unit}` : ''}</span>
      <span className="flex-1"/>
      <Spark g={g}/>
    </span>
    <span className="relative mt-1 block h-1 rounded-full bg-muted">
      <span className={`block h-full rounded-full ${g.status === 'behind' ? 'bg-amber-500' : 'bg-emerald-500'}`} style={{ width: `${progress(g, g.now)}%` }}/>
      {g.expected !== undefined && !done ? <span title="Where it should be today" className="absolute -top-0.5 h-2 w-0.5 bg-foreground/50" style={{ left: `${progress(g, g.expected)}%` }}/> : null}
    </span>
    {g.trying ? <span className="mt-1 block truncate text-[10.5px] text-muted-foreground"><span className="font-medium text-foreground">Now:</span> {g.trying}</span> : null}
  </button>
}

export function GoalCards({ row, onAgent, onOpen }: { row: CrewPanelRow; onAgent?: Draft; onOpen: (id: string) => void }) {
  const goals = row.goals || []
  if (!goals.length) return null
  return <section aria-label="Goals" className="space-y-1">
    <p className="flex items-center px-1 text-[10px] font-semibold uppercase tracking-wide text-muted-foreground">Goals
      {onAgent && <button type="button" onClick={() => onAgent(goalNewMessage)} className="ml-auto text-[10.5px] font-normal normal-case tracking-normal text-primary hover:underline">+ Add</button>}</p>
    {goals.map(g => <GoalCard key={g.id} g={g} onOpen={() => onOpen(`goal:${g.id}`)}/>)}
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
    <p className="flex items-center gap-1.5"><Target aria-hidden="true" className="h-3.5 w-3.5 text-muted-foreground"/><span className="text-[13px] font-semibold text-foreground">{g.name}</span><GoalStatus g={g}/>{g.days_left ? <span className="ml-auto text-[10.5px] text-muted-foreground">{g.days_left} days left</span> : null}</p>
    <div className="mt-1 rounded-lg border border-border bg-background/60 p-2">
      <p className="flex flex-wrap items-baseline gap-x-1.5"><span className="text-[16px] font-semibold tabular-nums text-foreground">{num(g.now)}</span><span className="text-muted-foreground">of {num(g.target)}{g.unit ? ` ${g.unit}` : ''}{g.due ? ` by ${g.due}` : ''}</span>
        {g.per_day !== undefined || g.need_per_day !== undefined ? <span className={`ml-auto text-[10.5px] ${g.status === 'behind' ? 'text-amber-600 dark:text-amber-400' : 'text-emerald-600 dark:text-emerald-400'}`}>{g.per_day !== undefined ? `${g.per_day >= 0 ? '+' : ''}${num(g.per_day)}/day` : ''}{g.need_per_day !== undefined ? `${g.per_day !== undefined ? ', ' : ''}need ${g.need_per_day >= 0 ? '+' : ''}${num(g.need_per_day)}/day` : ''}</span> : null}</p>
      {(g.points?.length || 0) > 1 ? <Chart g={g}/> : <p className="pt-1 text-[10.5px] text-muted-foreground">The chart starts after a second daily reading.</p>}
    </div>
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
      <dt className="text-muted-foreground">Target</dt><dd className="text-foreground">{num(g.target)}{g.unit ? ` ${g.unit}` : ''}{g.due ? ` by ${g.due}` : ''} (from {num(g.start)})</dd>
      <dt className="text-muted-foreground">Measured</dt><dd className="text-foreground">{g.measured || 'Not set yet: ask the lead how it reads the number'}</dd>
      {g.rules ? <><dt className="text-muted-foreground">Rules</dt><dd className="text-foreground">{g.rules}</dd></> : null}
    </dl>
    {onAgent && <div className="flex flex-wrap gap-3 pt-2">
      <button type="button" onClick={() => onAgent(goalMessage('change', g))} className={link}>Change goal</button>
      {g.status !== 'reached' && <button type="button" onClick={() => onAgent(goalMessage('reached', g))} className={link}>Mark reached</button>}
      {g.status !== 'dropped' && <button type="button" onClick={() => onAgent(goalMessage('dropped', g))} className="text-[11px] text-muted-foreground hover:underline">Drop</button>}
    </div>}
  </div>
}
