import type { PollingEvent } from '../services/api-types'
import { compareEventsChronologically } from './eventOrdering'

const VISIBLE_NATIVE_ACTIVITY_KINDS = new Set([
  'helper',
  'background_command',
  'retry',
  'error',
  'notice',
])

const IMPORTANT_EVENT_TYPES = new Set([
  // Error events - always keep for debugging
  'agent_error',
  'conversation_error',
  'orchestrator_agent_error',
  'workflow_error',
  // Completion/end events - always keep
  'unified_completion',
  'conversation_end',
  'context_cancelled',
  'orchestrator_end',
  'agent_end',
  // Start events - keep for context
  'conversation_start',
  // Human feedback events - critical for workflow
  'request_human_feedback',
  'blocking_human_feedback',
  'plan_approval',
  // User input - keep for conversation context
  'user_message',
  // Legacy tool events - keep for understanding what happened
  'tool_call',
  'tool_result',
  // LLM output - keep final generation results
  'llm_generation_end',
  // Workflow execution events
  'pre_validation_completed',
  'routing_evaluated',
  'batch_execution_canceled',
  'todo_task_route_selected',
  'todo_task_step_completed',
  'learn_code_script_execution',
  // Delegation structural events - must survive for sub-agent cards
  'delegation_start',
  'delegation_end',
  // Orchestrator agent boundaries - must survive for step collapse/expand
  'orchestrator_agent_start',
  'orchestrator_agent_end',
  // Background owners - required by tree event continuity
  'background_agent_started',
  'background_agent_completed',
  'background_agent_terminated',
  'coding_agent_background_task',
  'coding_agent_question',
  'context_compaction',
  'chat_model_changed',
  'chat_forked',
  'chat_fork_created',
])

function eventPayload(event: PollingEvent): Record<string, unknown> | undefined {
  const outer = event.data && typeof event.data === 'object' ? (event.data as unknown as Record<string, unknown>) : undefined
  if (!outer) return undefined
  const inner = outer.data && typeof outer.data === 'object' ? (outer.data as Record<string, unknown>) : undefined
  return inner ?? outer
}

function nativeActivityRecord(event: PollingEvent): Record<string, unknown> | undefined {
  if (event.type !== 'coding_agent_native_activity') return undefined
  const payload = eventPayload(event)
  const record = payload?.record
  return record && typeof record === 'object' ? (record as Record<string, unknown>) : undefined
}

/**
 * Only helper/background/status native activity rows render in the chat or helper
 * list. Diagnostic records (kind: tool, turn, reply without a work_id) are never
 * displayed; treating them as "important" let long Antigravity turns fill the
 * entire retention cap and evict every live tool_call_start/tool_call_end row.
 */
export function isVisibleNativeActivity(event: PollingEvent): boolean {
  const record = nativeActivityRecord(event)
  if (!record) return false
  if (typeof record.work_id === 'string' && record.work_id.trim().length > 0) return true
  return typeof record.kind === 'string' && VISIBLE_NATIVE_ACTIVITY_KINDS.has(record.kind)
}

export function isDiagnosticNativeActivity(event: PollingEvent): boolean {
  return event.type === 'coding_agent_native_activity' && !isVisibleNativeActivity(event)
}

export function shouldRetainEvent(event: PollingEvent): boolean {
  if (!event.type) return false
  if (event.type === 'coding_agent_native_activity') return isVisibleNativeActivity(event)
  return IMPORTANT_EVENT_TYPES.has(event.type)
}

function isMidTurnSteerUserMessage(ordered: readonly PollingEvent[], index: number): boolean {
  const event = ordered[index]
  if (event.type !== 'user_message') return false
  const payload = eventPayload(event)
  const metadata = payload?.metadata && typeof payload.metadata === 'object'
    ? (payload.metadata as Record<string, unknown>)
    : undefined
  if (metadata?.source === 'coding_agent_live_input') return true
  const previousType = index > 0 ? ordered[index - 1]?.type : undefined
  return typeof previousType === 'string' && previousType.startsWith('tool_call_')
}

/**
 * Mirrors the server's compactLatestTurnStart boundary: the newest user_message
 * that opens a turn (not a mid-turn steer). Everything from this index onward
 * belongs to the latest turn and must not be starved by older history.
 */
function latestTurnStartIndex(ordered: readonly PollingEvent[]): number {
  for (let index = ordered.length - 1; index >= 0; index -= 1) {
    if (ordered[index].type !== 'user_message') continue
    if (isMidTurnSteerUserMessage(ordered, index)) continue
    return index
  }
  return 0
}

export interface EventRetentionResult {
  events: PollingEvent[]
  latestTurnKept: number
  droppedDiagnosticNative: number
}

/**
 * Trims a session's in-memory event window to maxEvents without starving the
 * active/latest turn's tool calls or thinking behind older history or invisible
 * diagnostic coding_agent_native_activity rows.
 */
export function retainEventsWithinCap(events: PollingEvent[], maxEvents: number): EventRetentionResult {
  if (events.length <= maxEvents || maxEvents <= 0) {
    return { events, latestTurnKept: 0, droppedDiagnosticNative: 0 }
  }

  const ordered = [...events].sort(compareEventsChronologically)
  const turnStart = latestTurnStartIndex(ordered)
  const older = ordered.slice(0, turnStart)
  const latestTurn = ordered.slice(turnStart)

  const latestVisible = latestTurn.filter(event => !isDiagnosticNativeActivity(event))
  const latestDiagnostic = latestTurn.filter(isDiagnosticNativeActivity)

  const olderImportant = older.filter(shouldRetainEvent)
  const olderVisibleRegular = older.filter(event => !shouldRetainEvent(event) && !isDiagnosticNativeActivity(event))
  const olderDiagnostic = older.filter(isDiagnosticNativeActivity)

  // Tier 1: visible events of the latest turn (keep its opening user_message plus newest steps).
  let keptLatest: PollingEvent[]
  if (latestVisible.length <= maxEvents) {
    keptLatest = latestVisible
  } else if (maxEvents > 1 && latestVisible[0]?.type === 'user_message') {
    keptLatest = [latestVisible[0], ...latestVisible.slice(-(maxEvents - 1))]
  } else {
    keptLatest = latestVisible.slice(-maxEvents)
  }

  const kept: PollingEvent[] = [...keptLatest]

  // Tier 2: newest important events from older turns (includes the preceding turn's completion).
  let budget = Math.max(0, maxEvents - kept.length)
  if (budget > 0 && olderImportant.length > 0) {
    kept.push(...olderImportant.slice(-budget))
  }

  // Tier 3: newest visible regular events from older turns.
  budget = Math.max(0, maxEvents - kept.length)
  if (budget > 0 && olderVisibleRegular.length > 0) {
    kept.push(...olderVisibleRegular.slice(-budget))
  }

  // Tier 4: diagnostic native activity only when visible events leave room.
  const allDiagnostic = [...olderDiagnostic, ...latestDiagnostic]
  budget = Math.max(0, maxEvents - kept.length)
  const keptDiagnosticCount = budget > 0 ? Math.min(budget, allDiagnostic.length) : 0
  if (keptDiagnosticCount > 0) {
    kept.push(...allDiagnostic.slice(-keptDiagnosticCount))
  }

  kept.sort(compareEventsChronologically)
  return {
    events: kept,
    latestTurnKept: keptLatest.length,
    droppedDiagnosticNative: allDiagnostic.length - keptDiagnosticCount,
  }
}
