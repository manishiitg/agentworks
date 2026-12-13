import { useMemo, useState } from 'react'
import { Check, ChevronDown, ChevronUp, Circle, CircleDot, X } from 'lucide-react'
import { useChatStore } from '../../stores/useChatStore'
import { latestTodo } from '../../utils/todoBar'

/**
 * The agent's to-do list pinned above the message box (Track steps, owner 2 Dec): progress, the step it is on, and
 * every step on click. Green when all are done (it leaves with the person's next message), amber with Continue when
 * the turn ended with steps left (it stays through the person's replies; ✕ hides it). The list comes from the coding
 * app's own to-do tool, never from reply text.
 */
export function TodoBar({ sessionId, busy, onContinue }: { sessionId: string; busy: boolean; onContinue?: () => void }) {
  const events = useChatStore(state => state.tabEvents?.[sessionId])
  return <TranscriptTodoBar events={events} busy={busy} onContinue={onContinue} />
}

export function TranscriptTodoBar({ events, busy, onContinue }: { events: Parameters<typeof latestTodo>[0]; busy: boolean; onContinue?: () => void }) {
  const todo = useMemo(() => latestTodo(events), [events])
  const [open, setOpen] = useState(false)
  const [hidden, setHidden] = useState('')
  if (!todo) return null
  const { plan, done, total, current, stopped } = todo
  const allDone = done === total
  const key = `${plan.plan_id}:${done}:${total}`
  if (hidden === key) return null
  const unfinished = !busy && !allDone
  const label = allDone ? 'All done' : unfinished ? (stopped ? 'Stopped' : 'Not finished') : 'To-do'
  const tone = allDone ? 'border-success/30 bg-success/10' : unfinished ? 'border-warning/30 bg-warning/10' : 'border-border bg-card'
  const accent = allDone ? 'bg-success' : unfinished ? 'bg-warning' : 'bg-primary'
  return <section aria-label="Agent to-do list" data-testid="todo-bar" className={`mb-2 overflow-hidden rounded-lg border text-xs ${tone}`}>
    <div className="flex items-center gap-2.5 px-3 py-1.5">
      <button type="button" aria-expanded={open} onClick={() => setOpen(value => !value)} className="flex min-w-0 flex-1 items-center gap-2.5 text-left">
        <span className={`shrink-0 font-semibold ${allDone ? 'text-success' : unfinished ? 'text-warning' : 'text-foreground'}`}>{label}</span>
        <span className="h-1.5 w-14 shrink-0 overflow-hidden rounded-full bg-muted" aria-hidden="true"><span className={`block h-full ${accent}`} style={{ width: `${(done / total) * 100}%` }} /></span>
        <span className="shrink-0 text-muted-foreground">{done} of {total}</span>
        <span className="min-w-0 flex-1 truncate">
          {!allDone && current && <><span className="text-muted-foreground">{unfinished ? 'Next: ' : 'Now: '}</span>{current.text}</>}
        </span>
        {open ? <ChevronDown aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-muted-foreground" /> : <ChevronUp aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />}
      </button>
      {unfinished && onContinue && <button type="button" data-testid="todo-bar-continue" onClick={onContinue} className="shrink-0 rounded-md bg-foreground px-2.5 py-0.5 text-background hover:opacity-90">Continue</button>}
      {(allDone || unfinished) && <button type="button" aria-label="Hide to-do list" onClick={() => setHidden(key)} className="shrink-0 text-muted-foreground hover:text-foreground"><X className="h-3.5 w-3.5" /></button>}
    </div>
    {open && <ul className="max-h-52 space-y-1 overflow-y-auto border-t border-border px-3 py-2">{plan.items.map(item => {
      const Icon = item.status === 'completed' ? Check : item.status === 'running' ? CircleDot : Circle
      return <li key={item.id} className="flex items-start gap-2">
        <Icon aria-hidden="true" className={`mt-0.5 h-3.5 w-3.5 shrink-0 ${item.status === 'running' ? 'text-primary' : 'text-muted-foreground'}`} />
        <span className="sr-only">{item.status === 'completed' ? 'Done' : item.status === 'running' ? 'In progress' : 'Not started'}: </span>
        <span className={item.status === 'completed' ? 'text-muted-foreground line-through' : item.status === 'running' ? 'font-medium text-foreground' : 'text-foreground'}>{item.text}</span>
      </li>
    })}</ul>}
  </section>
}
