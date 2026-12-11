// The session-event contract shared by every app that reads the agent
// server's event stream. Moved here from the
// AgentWorks api-types so a second app does not have to carry that whole
// file. The generated event schema stays where the generator writes it.
import type { PollingEventSchema } from '../../src/generated/event-types'
import type { RuntimePhase, RuntimeSnapshot } from '../../src/generated/sessions'
import type {
  ChatQueueState,
  GetEventsEnvelope,
  PendingQueuedMessage,
  QueueReason,
  SSEEventEnvelope,
  SSEStatusMessage,
  UsageLimitFallbackAccount,
  UsageLimitRecoveryState,
  UsageLimitRecoveryStatus,
} from '../../src/generated/chat-queue'

export type {
  ChatQueueState,
  PendingQueuedMessage,
  QueueReason,
  RuntimePhase,
  RuntimeSnapshot,
  SSEStatusMessage,
  UsageLimitFallbackAccount,
  UsageLimitRecoveryState,
  UsageLimitRecoveryStatus,
}

export type PollingEvent = PollingEventSchema & {
  id: string
  reply_to_agent_message_id?: string
  parent_id?: string
  hierarchy_level?: number
  span_id?: string
  trace_id?: string
  correlation_id?: string
  session_id?: string
  execution_id?: string
  parent_execution_id?: string
  execution_kind?: string
  terminal_owner_id?: string
  terminal_id?: string
  reply_remainder?: string
  reply_blocks_complete?: boolean
  generation_id?: string
  generation_start_sequence?: number
  sequence?: number
  component?: string
  event_index?: number
}

export type GetEventsResponse = Omit<GetEventsEnvelope, 'events' | 'native_goal_snapshot'> & {
  events: PollingEvent[]
  native_goal_snapshot?: PollingEvent
  can_background_command?: boolean
}

export interface TerminalEventsResponse {
  terminal_id: string
  events: PollingEvent[]
  has_older: boolean
  has_newer: boolean
  oldest_sequence?: number
  latest_sequence?: number
}

export interface TerminalSnapshot {
  terminal_id: string
  session_id: string
  owner_id?: string
  execution_id?: string
  parent_execution_id?: string
  execution_kind?: string
  label?: string
  scope?: string
  workflow_path?: string
  workflow_name?: string
  workflow_label?: string
  step_id?: string
  step_name?: string
  step_type?: string
  agent_name?: string
  display_title?: string
  display_meta?: string
  tmux_session?: string
  content_source?: 'tmux_pipe' | 'tmux_capture' | 'tmux_stream' | 'event_stream' | string
  // True for the short-lived rail row projected from the live execution tree
  // before the corresponding terminal/transcript snapshot has been retained.
  execution_tree_placeholder?: boolean
  // Rich step context — populated by the orchestrator's bridge for
  // workflow-step terminals. Used to render the transport-class chip
  // and the "step 3/7 · attempt 1 · triggered by X" meta row.
  step_index?: number
  step_total?: number
  parent_step_id?: string
  step_attempt?: number
  step_execution_mode?: string
  step_transport?: string
  step_triggered_by?: string
  content: string
  rows: TerminalSnapshotRow[]
  chunk_index: number
  active: boolean
  state?: 'running' | 'completed' | 'failed' | 'idle' | 'closing' | 'stale' | string
  process_state?: 'live' | 'closing' | 'closed' | string
  snapshot_kind?: 'live' | 'archived' | string
  close_reason?: string
  closes_at?: string
  retention_seconds?: number
  status: TerminalStatus
  created_at: string
  updated_at: string
}

export interface TerminalSnapshotRow {
  kind: string
  text?: string
  name?: string
  args?: string
  result?: string
  result_prefix?: '✓' | '✗' | string
}

export interface TerminalStatus {
  provider_label?: string
  status_text?: string
  assistant_preview?: string
  tool_summary?: string
  tool_name?: string
  tool_count?: number
  input_tokens?: number
  output_tokens?: number
  cache_creation_input_tokens?: number
  cache_read_input_tokens?: number
  total_input_tokens?: number
  total_output_tokens?: number
  cost_usd?: number
  // Raw provider statusline extras with no first-class field (context window,
  // git branch, rate limits, …). Carried through so nothing is dropped.
  status_meta?: Record<string, unknown>
  duration_ms?: number
  pre_validation_status?: 'passed' | 'failed' | string
  pre_validation_summary?: string
  pre_validation_passed_checks?: number
  pre_validation_failed_checks?: number
  pre_validation_total_checks?: number
}

export type SSEEventMessage = Omit<SSEEventEnvelope, 'events'> & {
  events: PollingEvent[]
  can_background_command?: boolean
}

// ---- persisted chat history (what /api/chat-history/sessions/{id} returns) ----

export interface ChatHistoryMessagePart {
  Text?: string
  text?: string
  Type?: string
  type?: string
  Content?: string
  content?: string
}

export interface ChatHistoryMessage {
  Role?: string
  role?: string
  Parts?: ChatHistoryMessagePart[]
  parts?: ChatHistoryMessagePart[]
  /** Stable original position supplied only by the bounded formatted-resume projection. */
  resume_order?: number
  resume_source_message_count?: number
  /** Automation run lifecycle receipt metadata persisted by the server (#5555). */
  automation_receipt_id?: string
  automation?: Record<string, unknown>
}

/** The part of a persisted conversation the restore converter needs; AgentWorks' fuller ChatHistoryConversation satisfies it. */
export interface RestorableConversation {
  session_id: string
  conversation_history: ChatHistoryMessage[]
  ui_events?: PollingEventSchema[]
  history_pagination?: { has_more: boolean; next_offset: number; start_turn: number; total_turns: number }
  history_source_message_count?: number
}
