import type { PollingEvent } from '../types'

export type NativeGoal = {
  objective: string
  status: 'active' | 'paused' | 'complete' | 'blocked' | 'usage_limited' | 'budget_limited'
  tokens_used?: number
  token_budget?: number
  time_used_seconds?: number
  checks?: number
  last_check?: string
  percent_complete?: number
  current_work?: string
  next_work?: string
}
export type NativeGoalUpdate = { provider: string; native_session_id: string; goal: NativeGoal | null; reason?: string }

export function nativeGoalUpdate(event: PollingEvent): NativeGoalUpdate | undefined {
  if (event.type !== 'native_goal_updated') return undefined
  if ((event.parent_execution_id && event.parent_execution_id !== `session:${event.session_id}`) || (event.execution_kind && event.execution_kind !== 'main_agent')) return undefined
  const outer = event.data as Record<string, unknown> | undefined
  let data = outer
  // Live typed events and journal-restored GenericEventData have different envelopes.
  for (let depth = 0; depth < 3 && data && !('update' in data); depth++) {
    if (!data.data || typeof data.data !== 'object') return undefined
    data = data.data as Record<string, unknown>
  }
  const update = data?.update as NativeGoalUpdate | undefined
  if (!update || typeof update.provider !== 'string' || typeof update.native_session_id !== 'string') return undefined
  if (update.goal === null) return update
  const goal = update.goal
  if (!goal || typeof goal.objective !== 'string' || !goal.objective.trim() || !['active', 'paused', 'complete', 'blocked', 'usage_limited', 'budget_limited'].includes(goal.status)) return undefined
  return update
}

// One mutable goal row per chat, not one card per native progress update.
// Invalid frames must never erase a valid goal; an explicit native clear does.
export function collapseNativeGoals(events: PollingEvent[]): PollingEvent[] {
  const out: PollingEvent[] = []
  const positions = new Map<string, number>()
  for (const event of events) {
    if (event.type !== 'native_goal_updated') { out.push(event); continue }
    if (!nativeGoalUpdate(event)) continue
    const key = event.session_id || ''
    const index = positions.get(key)
    if (index === undefined) { positions.set(key, out.length); out.push({ ...event, id: `native-goal:${key}` }) }
    else out[index] = { ...event, id: out[index].id }
  }
  return out.filter(event => event.type !== 'native_goal_updated' || nativeGoalUpdate(event)?.goal !== null)
}

/** The chat's current goal, from the newest valid update; an explicit native clear leaves none. */
export function currentNativeGoal(events: PollingEvent[] | undefined): NativeGoalUpdate | undefined {
  let current: NativeGoalUpdate | undefined
  for (const event of events ?? []) {
    if (event.type !== 'native_goal_updated') continue
    const update = nativeGoalUpdate(event)
    if (update) current = update
  }
  return current?.goal ? current : undefined
}

export type NativeGoalMetrics = {
  update: NativeGoalUpdate
  elapsedSeconds?: number
  liveTicking: boolean
  tokensUsed?: number
}

function asRecord(value: unknown): Record<string, unknown> | undefined {
  return value && typeof value === 'object' && !Array.isArray(value) ? (value as Record<string, unknown>) : undefined
}

function finiteNonNeg(value: unknown): number | undefined {
  return typeof value === 'number' && Number.isFinite(value) && value >= 0 ? value : undefined
}

function parseEventTimeMs(timestamp: unknown): number | undefined {
  if (typeof timestamp !== 'string' || !timestamp.trim()) return undefined
  const ms = Date.parse(timestamp)
  return Number.isFinite(ms) ? ms : undefined
}

function unwrapEventPayload(event: PollingEvent): Record<string, unknown> | undefined {
  const outer = asRecord(event.data)
  if (!outer) return undefined
  return asRecord(outer.data) ?? outer
}

function sumTokens(...values: unknown[]): number | undefined {
  let total = 0
  let any = false
  for (const value of values) {
    const n = finiteNonNeg(value)
    if (n !== undefined) {
      total += n
      any = true
    }
  }
  return any && total > 0 ? Math.round(total) : undefined
}

function statusLineTotalTokens(payload: Record<string, unknown> | undefined): number | undefined {
  if (!payload) return undefined
  return sumTokens(
    finiteNonNeg(payload.total_input_tokens) ?? finiteNonNeg(payload.input_tokens),
    finiteNonNeg(payload.total_output_tokens) ?? finiteNonNeg(payload.output_tokens),
    finiteNonNeg(payload.cache_read_input_tokens),
    finiteNonNeg(payload.cache_creation_input_tokens),
  )
}

function conversationTotalTokens(payload: Record<string, unknown> | undefined): number | undefined {
  if (!payload) return undefined
  const ctx = typeof payload.context === 'string' ? payload.context : typeof payload.operation === 'string' ? payload.operation : ''
  if (ctx !== 'conversation_total') return undefined
  const gen = asRecord(payload.generation_info)
  const parts = sumTokens(
    finiteNonNeg(gen?.cumulative_prompt_tokens) ?? finiteNonNeg(payload.prompt_tokens),
    finiteNonNeg(gen?.cumulative_completion_tokens) ?? finiteNonNeg(payload.completion_tokens),
    finiteNonNeg(gen?.cumulative_cache_tokens) ?? finiteNonNeg(gen?.cache_read_input_tokens) ?? finiteNonNeg(payload.cache_tokens),
    finiteNonNeg(gen?.cumulative_reasoning_tokens) ?? finiteNonNeg(payload.reasoning_tokens),
  )
  return parts ?? finiteNonNeg(payload.total_tokens)
}

function stepEventTokens(type: string | undefined, payload: Record<string, unknown> | undefined): number | undefined {
  if (!payload) return undefined
  if (type === 'llm_generation_end') {
    const usage = asRecord(payload.usage_metrics)
    if (!usage) return undefined
    return finiteNonNeg(usage.total_tokens) ?? sumTokens(usage.prompt_tokens, usage.completion_tokens, usage.cache_tokens, usage.reasoning_tokens)
  }
  return finiteNonNeg(payload.total_tokens) ?? sumTokens(payload.prompt_tokens, payload.completion_tokens, payload.cache_tokens, payload.reasoning_tokens)
}

/**
 * Computes the active goal snapshot together with live elapsed seconds and token usage across all coding apps.
 * Providers that omit time_used_seconds / tokens_used (Claude Code, Cursor, Antigravity) derive elapsed time from
 * goal event timestamps and token deltas from status_line / token_usage / llm_generation_end events since goal start.
 */
export function currentNativeGoalMetrics(events: PollingEvent[] | undefined, nowMs = Date.now()): NativeGoalMetrics | undefined {
  let current: NativeGoalUpdate | undefined
  let goalKey = ''
  let accumulatedSeconds = 0
  let activeSinceMs: number | undefined
  let hasAnyTimestamp = false
  let serverSeconds: number | undefined
  let serverSecondsAtMs: number | undefined

  let latestStatusBeforeGoal = 0
  let latestConvBeforeGoal = 0
  let statusBaseline = 0
  let latestStatusDuringGoal = 0
  let convBaseline = 0
  let latestConvDuringGoal = 0
  let llmEndSum = 0
  let stepUsageSum = 0

  for (const event of events ?? []) {
    if (event.type === 'native_goal_updated') {
      const update = nativeGoalUpdate(event)
      if (!update) continue
      if (update.goal === null) {
        if (latestStatusDuringGoal > latestStatusBeforeGoal) latestStatusBeforeGoal = latestStatusDuringGoal
        if (latestConvDuringGoal > latestConvBeforeGoal) latestConvBeforeGoal = latestConvDuringGoal
        current = undefined
        goalKey = ''
        accumulatedSeconds = 0
        activeSinceMs = undefined
        hasAnyTimestamp = false
        serverSeconds = undefined
        serverSecondsAtMs = undefined
        continue
      }
      const key = JSON.stringify([update.provider, update.native_session_id, update.goal.objective])
      const ts = parseEventTimeMs(event.timestamp)
      const nextServerSeconds = finiteNonNeg(update.goal.time_used_seconds)
      if (!current || key !== goalKey) {
        if (current) {
          if (latestStatusDuringGoal > latestStatusBeforeGoal) latestStatusBeforeGoal = latestStatusDuringGoal
          if (latestConvDuringGoal > latestConvBeforeGoal) latestConvBeforeGoal = latestConvDuringGoal
        }
        current = update
        goalKey = key
        accumulatedSeconds = 0
        activeSinceMs = update.goal.status === 'active' ? ts : undefined
        hasAnyTimestamp = ts !== undefined
        serverSeconds = nextServerSeconds !== undefined ? Math.floor(nextServerSeconds) : undefined
        serverSecondsAtMs = serverSeconds !== undefined ? ts : undefined
        statusBaseline = latestStatusBeforeGoal
        latestStatusDuringGoal = latestStatusBeforeGoal
        convBaseline = latestConvBeforeGoal
        latestConvDuringGoal = latestConvBeforeGoal
        llmEndSum = 0
        stepUsageSum = 0
      } else {
        const prevStatus = current.goal?.status
        const nextStatus = update.goal.status
        if (prevStatus === 'active' && nextStatus !== 'active') {
          if (activeSinceMs !== undefined && ts !== undefined && ts >= activeSinceMs) {
            accumulatedSeconds += Math.floor((ts - activeSinceMs) / 1000)
          }
          activeSinceMs = undefined
        } else if (prevStatus !== 'active' && nextStatus === 'active') {
          activeSinceMs = ts
        }
        if (ts !== undefined) hasAnyTimestamp = true
        if (nextServerSeconds !== undefined) {
          serverSeconds = Math.floor(nextServerSeconds)
          serverSecondsAtMs = ts
        }
        current = update
      }
      continue
    }

    const payload = unwrapEventPayload(event)
    if (event.type === 'status_line') {
      const total = statusLineTotalTokens(payload)
      if (total !== undefined) {
        if (!current) {
          latestStatusBeforeGoal = total
        } else {
          if (total < statusBaseline) statusBaseline = 0
          if (total > latestStatusDuringGoal) latestStatusDuringGoal = total
        }
      }
    } else if (event.type === 'token_usage') {
      const conv = conversationTotalTokens(payload)
      if (conv !== undefined) {
        if (!current) {
          latestConvBeforeGoal = conv
        } else {
          if (conv < convBaseline) convBaseline = 0
          if (conv > latestConvDuringGoal) latestConvDuringGoal = conv
        }
      } else if (current) {
        const step = stepEventTokens(event.type, payload)
        if (step !== undefined) stepUsageSum += step
      }
    } else if (current && event.type === 'llm_generation_end') {
      const step = stepEventTokens(event.type, payload)
      if (step !== undefined) llmEndSum += step
    } else if (current && event.type === 'step_token_usage') {
      const step = stepEventTokens(event.type, payload)
      if (step !== undefined) stepUsageSum += step
    }
  }

  if (!current?.goal) return undefined

  const isActive = current.goal.status === 'active'
  let elapsedSeconds: number | undefined
  let liveTicking = false
  if (serverSeconds !== undefined) {
    if (isActive && serverSecondsAtMs !== undefined) {
      elapsedSeconds = serverSeconds + Math.max(0, Math.floor((nowMs - serverSecondsAtMs) / 1000))
      liveTicking = true
    } else {
      elapsedSeconds = serverSeconds
    }
  } else if (isActive && activeSinceMs !== undefined) {
    elapsedSeconds = accumulatedSeconds + Math.max(0, Math.floor((nowMs - activeSinceMs) / 1000))
    liveTicking = true
  } else if (hasAnyTimestamp && accumulatedSeconds > 0) {
    elapsedSeconds = accumulatedSeconds
  }

  const statusDelta = Math.max(0, latestStatusDuringGoal - statusBaseline)
  const convDelta = Math.max(0, latestConvDuringGoal - convBaseline)
  const stepDelta = llmEndSum > 0 ? llmEndSum : stepUsageSum
  const derivedTokens = Math.max(statusDelta, convDelta, stepDelta)
  const serverTokens = finiteNonNeg(current.goal.tokens_used)
  const tokensUsed = serverTokens !== undefined
    ? Math.max(Math.round(serverTokens), derivedTokens)
    : (derivedTokens > 0 ? derivedTokens : undefined)

  return { update: current, elapsedSeconds, liveTicking, tokensUsed }
}
