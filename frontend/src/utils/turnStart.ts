import type { PollingEvent } from '../services/api-types'

// Events that end a turn. After one of these the next user message starts a new turn.
const TURN_END_EVENTS = new Set(['unified_completion', 'conversation_end', 'conversation_error', 'context_cancelled'])

// The server's own start time of the turn now running: the timestamp the server put on the first user message after
// the last turn ended. Display only; nothing is decided from it.
//
// It is returned only when the loaded events PROVE it: a turn-end event is present before that user message. A window
// that starts mid-conversation (older events not loaded, a restored chat, a reload) or a message queued during the
// previous turn gives no such proof, and then this returns undefined so the screen shows no time rather than a wrong
// one. The server should expose the turn start directly (PLAT-746-35); until then this stays conservative.
export function currentTurnStartedAt(events: readonly Pick<PollingEvent, 'type' | 'timestamp'>[] | undefined): number | undefined {
  if (!events) return undefined
  let started: number | undefined
  for (let index = events.length - 1; index >= 0; index -= 1) {
    const event = events[index]
    const type = event.type ?? ''
    if (TURN_END_EVENTS.has(type)) return started
    if (type === 'user_message' && event.timestamp) {
      const at = Date.parse(event.timestamp)
      if (Number.isFinite(at)) started = at
    }
  }
  return undefined
}

// Events that are not the agent's own output: the person's message and delivery receipts.
const NOT_AGENT_OUTPUT = new Set(['user_message', 'live_input_confirmed', 'turn_phase'])

// The server's own time of the newest thing the agent produced in the turn now running (text, a tool call, thinking,
// a question), so the Working line can say how long it has been quiet. Display only. Like currentTurnStartedAt it
// answers only when the turn start is proven by the loaded events; otherwise it returns undefined and the line shows
// nothing rather than a wrong time. With no output yet it returns the turn start itself.
export function lastAgentOutputAt(events: readonly Pick<PollingEvent, 'type' | 'timestamp'>[] | undefined): number | undefined {
  if (!events) return undefined
  const started = currentTurnStartedAt(events)
  if (started === undefined) return undefined
  let newest = started
  for (let index = events.length - 1; index >= 0; index -= 1) {
    const event = events[index]
    const type = event.type ?? ''
    if (TURN_END_EVENTS.has(type)) continue
    if (type === 'user_message') {
      const at = event.timestamp ? Date.parse(event.timestamp) : NaN
      if (Number.isFinite(at) && at <= started) break
      continue
    }
    if (NOT_AGENT_OUTPUT.has(type) || !event.timestamp) continue
    const at = Date.parse(event.timestamp)
    if (Number.isFinite(at) && at > newest) newest = at
  }
  return newest
}

// What the server says the turn now running is doing (its "turn_phase" event): starting, retrying, waiting for the
// person's answer, or running. Display only. Undefined when the server has not said (an older server, a restored
// chat), and the Working line then keeps its old behaviour.
export interface TurnPhase {
  phase: string
  text: string
  since: number
  /** A quiet turn's open step, and for how many minutes it has been quiet (server's turn_inactivity). */
  waitingFor?: string
  quietMinutes?: number
}

export function currentTurnPhase(events: readonly Pick<PollingEvent, 'type' | 'data'>[] | undefined): TurnPhase | undefined {
  if (!events) return undefined
  for (let index = events.length - 1; index >= 0; index -= 1) {
    const event = events[index]
    const type = event.type ?? ''
    if (TURN_END_EVENTS.has(type)) return undefined
    if (type !== 'turn_phase') continue
    const outer = event.data as unknown as Record<string, unknown> | undefined
    const inner = (outer?.data ?? {}) as Record<string, unknown>
    const payload = (inner.data ?? inner) as Record<string, unknown>
    const phase = payload.phase
    const since = typeof payload.since === 'string' ? Date.parse(payload.since) : NaN
    if (typeof phase !== 'string' || !Number.isFinite(since)) return undefined
    return { phase, text: typeof payload.text === 'string' ? payload.text : '', since,
      waitingFor: typeof payload.waiting_for === 'string' && payload.waiting_for ? payload.waiting_for : undefined,
      quietMinutes: typeof payload.quiet_minutes === 'number' ? payload.quiet_minutes : undefined }
  }
  return undefined
}

// Only the inactivity watcher's server clock is authoritative. Phase changes,
// human steers and truncated/reloaded event windows must not invent a start.
export interface TurnActivity {
  turnStartedAt: number
  lastActivityAt: number
}

export function currentTurnActivity(events: readonly Pick<PollingEvent, 'type' | 'data'>[] | undefined): TurnActivity | undefined {
  if (!events) return undefined
  for (let index = events.length - 1; index >= 0; index -= 1) {
    const event = events[index]
    if (TURN_END_EVENTS.has(event.type ?? '')) return undefined
    if (event.type !== 'turn_phase') continue
    const outer = event.data as unknown as Record<string, unknown> | undefined
    const inner = (outer?.data ?? {}) as Record<string, unknown>
    const payload = (inner.data ?? inner) as Record<string, unknown>
    const turnStartedAt = typeof payload.turn_started_at === 'string' ? Date.parse(payload.turn_started_at) : NaN
    const lastActivityAt = typeof payload.last_activity_at === 'string' ? Date.parse(payload.last_activity_at) : NaN
    if (Number.isFinite(turnStartedAt) && Number.isFinite(lastActivityAt) && lastActivityAt >= turnStartedAt) {
      return { turnStartedAt, lastActivityAt }
    }
  }
  return undefined
}
