import type { PollingEvent } from '../services/api-types'
import type { PendingQueuedMessage } from '../../shared/session/types'

// A submitted message's identity is its submission id (the Idempotency-Key the
// chat journal already requires). The browser's provisional bubble and the
// server's durable user_message share the id `user:<submission id>`, so
// reconciliation follows that client id, never message text or the transport event id.
export const CLIENT_MESSAGE_EVENT_ID_PREFIX = 'user:'

export function clientMessageEventId(clientMessageId: string): string {
  return CLIENT_MESSAGE_EVENT_ID_PREFIX + clientMessageId
}

export function userMessageMetadata(event: PollingEvent): Record<string, unknown> {
  const outer = event.data as unknown as Record<string, unknown> | undefined
  const inner = (outer?.data ?? {}) as Record<string, unknown>
  const metadata = inner.metadata
  return metadata && typeof metadata === 'object' ? metadata as Record<string, unknown> : {}
}

export function readClientMessageId(event: PollingEvent): string {
  if (event.type !== 'user_message') return ''
  const id = userMessageMetadata(event).client_message_id
  return typeof id === 'string' ? id.trim() : ''
}

function readMessageId(event: PollingEvent): string {
  if (event.type !== 'user_message') return ''
  const id = userMessageMetadata(event).message_id
  return typeof id === 'string' ? id.trim() : ''
}

function eventTimestampMs(event: PollingEvent): number {
  const raw = event.timestamp
  if (!raw) return 0
  const parsed = Date.parse(raw)
  return Number.isFinite(parsed) ? parsed : 0
}

// One server-claimed combined input replaces its original provisional rows.
// This is identity reconciliation only, never browser queue/dispatch policy.
function echoedClientMessageIds(event: PollingEvent): string[] {
  const id = readClientMessageId(event)
  const metadata = userMessageMetadata(event)
  const combined = metadata.source === 'queued_batch' && Array.isArray(metadata.combined_client_message_ids)
    ? metadata.combined_client_message_ids.filter((value): value is string => typeof value === 'string' && Boolean(value.trim())) : []
  return id ? [id, ...combined] : combined
}

export function isProvisionalUserMessage(event: PollingEvent): boolean {
  return event.type === 'user_message' && userMessageMetadata(event).provisional === true
}

export function isDurableClientUserMessage(event: PollingEvent): boolean {
  return Boolean(readClientMessageId(event)) && !isProvisionalUserMessage(event)
}

// The durable row is authoritative for content and position. Keep only the
// browser-side receipt facts it cannot know (queue position, a verdict that
// already landed), so ticks survive the replacement.
const RECEIPT_KEYS = ['confirmation', 'confirmed_at', 'proof_source', 'latency_ms', 'queue_position', 'pending_provider'] as const

export function carryProvisionalReceipt(durable: PollingEvent, provisional: PollingEvent): PollingEvent {
  const provisionalMetadata = userMessageMetadata(provisional)
  const durableMetadata = userMessageMetadata(durable)
  const carried: Record<string, unknown> = {}
  for (const key of RECEIPT_KEYS) {
    if (provisionalMetadata[key] !== undefined && durableMetadata[key] === undefined) carried[key] = provisionalMetadata[key]
  }
  if (Object.keys(carried).length === 0) return durable
  const outer = durable.data as unknown as Record<string, unknown>
  const inner = (outer.data ?? {}) as Record<string, unknown>
  return { ...durable, data: { ...outer, data: { ...inner, metadata: { ...durableMetadata, ...carried } } } as PollingEvent['data'] }
}

// reconcileDurableUserEchoes drops every provisional bubble whose durable
// echo with the same client_message_id is in `incoming`, and returns the incoming rows with the bubbles'
// receipts carried over. The durable row then lands where the server placed
// it (after an answer the CLI was still writing), which is what moves a
// message sent mid-reply below that reply.
export function reconcileDurableUserEchoes(
  current: ReadonlyArray<PollingEvent>,
  incoming: ReadonlyArray<PollingEvent>,
): { current: PollingEvent[]; incoming: PollingEvent[]; replacedIds: string[] } {
  const echoes = new Set(incoming.filter(isDurableClientUserMessage).flatMap(echoedClientMessageIds).filter(Boolean))
  if (echoes.size === 0) return { current: [...current], incoming: [...incoming], replacedIds: [] }
  const provisionals = new Map<string, PollingEvent>()
  const kept: PollingEvent[] = []
  for (const event of current) {
    if (event.id && echoes.has(readClientMessageId(event)) && isProvisionalUserMessage(event)) provisionals.set(readClientMessageId(event), event)
    else kept.push(event)
  }
  if (provisionals.size === 0) return { current: [...current], incoming: [...incoming], replacedIds: [] }
  const merged = incoming.map(event => {
    const provisional = provisionals.get(readClientMessageId(event))
    return provisional && isDurableClientUserMessage(event) ? carryProvisionalReceipt(event, provisional) : event
  })
  return { current: kept, incoming: merged, replacedIds: [...provisionals.values()].map(event => event.id!) }
}

export const STALE_CONFIRMED_PROVISIONAL_RESTORE_MS = 15_000

export type KeepUnechoedProvisionalsOptions = {
  /** True when the server restored this session in a non-running state. */
  sessionIdle?: boolean
  /** Client message IDs still queued on the server. */
  pendingClientIds?: ReadonlySet<string>
  /** Clock override for unit tests; defaults to Date.now(). */
  nowMs?: number
}

// On restore, a provisional bubble survives only while its durable row is
// absent from the transcript (the send is queued or still being delivered).
// A confirmed provisional whose turn has already produced durable history must
// never float to the bottom after later replies (#4300), and one that sits
// unqueued on an idle session past the settle window is dropped (#5326).
export function keepUnechoedProvisionals(
  durable: PollingEvent[],
  current: ReadonlyArray<PollingEvent>,
  olderLoaded: ReadonlyArray<PollingEvent> = [],
  options?: KeepUnechoedProvisionalsOptions,
): PollingEvent[] {
  const allDurable = olderLoaded.length > 0 ? [...olderLoaded, ...durable] : durable
  const durableIds = new Set(allDurable.filter(isDurableClientUserMessage).flatMap(echoedClientMessageIds).filter(Boolean))
  const durableMessageIds = new Set(
    allDurable
      .filter(event => event.type === 'user_message' && !isProvisionalUserMessage(event))
      .map(readMessageId)
      .filter(Boolean),
  )
  let latestDurableActivityMs = 0
  for (const event of durable) {
    if (
      event.type === 'unified_completion'
      || event.type === 'agent_end'
      || event.type === 'llm_generation_end'
      || (event.type === 'user_message' && !isProvisionalUserMessage(event))
    ) {
      const ts = eventTimestampMs(event)
      if (ts > latestDurableActivityMs) latestDurableActivityMs = ts
    }
  }
  const nowMs = options?.nowMs ?? Date.now()
  const pending = current.filter(event => {
    if (!isProvisionalUserMessage(event) || !event.id) return false
    const clientId = readClientMessageId(event)
    if (clientId && durableIds.has(clientId)) return false
    const messageId = readMessageId(event)
    if (messageId && durableMessageIds.has(messageId)) return false
    const metadata = userMessageMetadata(event)
    if (metadata.confirmation === 'confirmed') {
      const provisionalTs = eventTimestampMs(event)
      if (latestDurableActivityMs > 0 && (provisionalTs === 0 || latestDurableActivityMs >= provisionalTs)) return false
      if (options?.sessionIdle && (!clientId || !options.pendingClientIds?.has(clientId))) {
        if (provisionalTs === 0 || nowMs - provisionalTs >= STALE_CONFIRMED_PROVISIONAL_RESTORE_MS) return false
      }
    }
    return true
  })
  return pending.length === 0 ? durable : [...durable, ...pending]
}

// Messages still waiting in the server's turn queue have no durable row yet.
// Restore shows them as queued provisional bubbles (same id as the durable row
// that will replace them) so a reload or another tab does not lose them.
export function pendingQueuedProvisionals(
  pending: PendingQueuedMessage[] | undefined,
  present: PollingEvent[],
  sessionId: string,
): PollingEvent[] {
  if (!pending?.length) return []
  const presentIds = new Set(present.flatMap(echoedClientMessageIds).filter(Boolean))
  return pending
    .filter(message => message.client_message_id && !presentIds.has(message.client_message_id))
    .map(message => {
      const timestamp = message.queued_at || new Date().toISOString()
      return {
        id: clientMessageEventId(message.client_message_id),
        type: 'user_message',
        timestamp,
        session_id: sessionId,
        data: {
          type: 'user_message',
          timestamp,
          data: {
            content: message.content,
            timestamp,
            metadata: {
              ...message.display_metadata,
              client_message_id: message.client_message_id,
              ...(message.message_id ? { queue_message_id: message.message_id } : {}),
              provisional: true,
              delivery_status: message.started ? 'delivering' : 'queued_for_turn',
              ...(message.queue_position && !message.started ? { queue_position: message.queue_position } : {}),
            },
          },
        },
      } as unknown as PollingEvent
    })
}
