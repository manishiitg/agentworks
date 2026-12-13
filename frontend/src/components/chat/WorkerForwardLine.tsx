import { useEffect, useState } from 'react'
import { Send } from 'lucide-react'
import type { CodingAgentQuestionPrompt } from '../../utils/codingAgentQuestions'

/** Minutes left until the server sends the question on, rounded up; 0 once the time has passed. */
export function minutesUntil(at: string, now: number): number {
  const due = Date.parse(at)
  if (!Number.isFinite(due)) return 0
  return Math.max(0, Math.ceil((due - now) / 60000))
}

/** A worker's question that goes to its parent if the person doesn't answer (#6139). The server decides when and
 * sends it; this line shows its time and the person's two choices. */
export function WorkerForwardLine({ prompt, onAction }: {
  prompt: CodingAgentQuestionPrompt
  onAction?: (action: 'now' | 'keep') => Promise<void>
}) {
  const [now, setNow] = useState(() => Date.now())
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 30000)
    return () => window.clearInterval(timer)
  }, [])
  if (prompt.state !== 'pending' || !prompt.forwardAt || prompt.forwardKept || prompt.forwardedTo) return null
  const parent = prompt.forwardParent || 'its parent chat'
  const left = minutesUntil(prompt.forwardAt, now)
  const act = async (action: 'now' | 'keep') => {
    if (!onAction || busy) return
    setBusy(true)
    setError('')
    try {
      await onAction(action)
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not change that. Try again.')
      setBusy(false)
    }
  }
  return <div data-testid="worker-forward-line" className="mt-2 flex flex-wrap items-center gap-2 rounded-md border border-border bg-muted/40 px-2.5 py-1.5 text-xs text-muted-foreground">
    <Send className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
    <span role="status" className="min-w-0 flex-1">
      {left > 0 ? `Sends to ${parent} in ${left} min if you don't answer.` : `Sending to ${parent}…`}
    </span>
    {onAction && <>
      <button type="button" disabled={busy} onClick={() => void act('now')} className="rounded-md border border-border bg-background px-2 py-1 font-medium text-foreground hover:bg-muted disabled:opacity-50">Send to {parent} now</button>
      <button type="button" disabled={busy} onClick={() => void act('keep')} className="rounded-md px-2 py-1 hover:bg-muted hover:text-foreground disabled:opacity-50">Keep for me</button>
    </>}
    {error && <span role="alert" className="w-full text-destructive">{error}</span>}
  </div>
}

/** A worker's next card or plain-text reply that goes to its parent if the person doesn't respond (#6139):
 * shows the server's countdown (runtime_state.forward_at), or that a next card was sent (runtime_state.awaiting_from). */
export function NextCardForwardLine({ forwardAt, parent, awaitingFrom, kind = 'next_card', onAction }: {
  forwardAt?: string
  parent?: string
  awaitingFrom?: string
  kind?: 'next_card' | 'reply'
  onAction?: (action: 'now' | 'keep') => Promise<void>
}) {
  const [now, setNow] = useState(() => Date.now())
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 30000)
    return () => window.clearInterval(timer)
  }, [])
  useEffect(() => { setBusy(false) }, [forwardAt, awaitingFrom])
  if (awaitingFrom && kind === 'next_card') return <div data-testid="next-card-forward-line" role="status" className="mt-2.5 flex items-center gap-2 text-xs text-muted-foreground">
    <Send className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />Sent to {awaitingFrom}; it picks the next step.
  </div>
  if (!forwardAt) return null
  const to = parent || 'its parent chat'
  const left = minutesUntil(forwardAt, now)
  const act = async (action: 'now' | 'keep') => {
    if (!onAction || busy) return
    setBusy(true)
    setError('')
    try {
      await onAction(action)
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not change that. Try again.')
      setBusy(false)
    }
  }
  const isReply = kind === 'reply'
  return <div
    data-testid={isReply ? 'worker-reply-forward-line' : 'next-card-forward-line'}
    className={isReply
      ? 'my-2 flex flex-wrap items-center gap-2 rounded-lg border border-border bg-muted/40 px-3 py-2 text-xs text-muted-foreground'
      : 'mt-2.5 flex flex-wrap items-center gap-2 border-t border-border pt-2 text-xs text-muted-foreground'}>
    <Send className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
    <span role="status" className="min-w-0 flex-1">
      {isReply
        ? (left > 0 ? `Sends to ${to} in ${left} min if you don't reply.` : `Sending to ${to}…`)
        : (left > 0 ? `${to} picks one in ${left} min if you don't.` : `Sending to ${to}…`)}
    </span>
    {onAction && <>
      <button type="button" disabled={busy} onClick={() => void act('now')} className="rounded-md border border-border bg-background px-2 py-1 font-medium text-foreground hover:bg-muted disabled:opacity-50">
        {isReply ? `Send to ${to} now` : `Let ${to} pick now`}
      </button>
      <button type="button" disabled={busy} onClick={() => void act('keep')} className="rounded-md px-2 py-1 hover:bg-muted hover:text-foreground disabled:opacity-50">Keep for me</button>
    </>}
    {error && <span role="alert" className="w-full text-destructive">{error}</span>}
  </div>
}
