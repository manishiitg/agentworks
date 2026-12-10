import { describe, expect, it } from 'vitest'
import { pruneRemovedQueuedProvisionals } from './DurableChatQueue'
import { clientMessageEventId } from '../../utils/clientMessageIdentity'
import type { PollingEvent } from '../../services/api-types'

function makeUserEvent(clientId: string, metadata: Record<string, unknown>): PollingEvent {
  return {
    id: clientMessageEventId(clientId),
    type: 'user_message',
    timestamp: '2026-12-10T05:54:00Z',
    session_id: 'sess-1',
    data: {
      type: 'user_message',
      timestamp: '2026-12-10T05:54:00Z',
      data: {
        content: 'one more thing',
        metadata: { client_message_id: clientId, ...metadata },
      },
    },
  } as unknown as PollingEvent
}

describe('pruneRemovedQueuedProvisionals (#6857)', () => {
  it('removes queued and confirmed-delivering provisionals whose queue row finished, while preserving durable, unconfirmed, and failed rows', () => {
    const events: PollingEvent[] = [
      makeUserEvent('queued-item', { provisional: true, delivery_status: 'queued_for_turn', confirmation: 'queued' }),
      makeUserEvent('delivering-confirmed', { provisional: true, delivery_status: 'delivering', confirmation: 'confirmed' }),
      makeUserEvent('delivering-inflight', { provisional: true, delivery_status: 'delivering' }),
      makeUserEvent('failed-item', { provisional: true, delivery_status: 'queued_for_turn', confirmation: 'failed' }),
      makeUserEvent('durable-echo', { delivery_status: 'sent_to_cli', confirmation: 'confirmed' }),
      makeUserEvent('still-queued', { provisional: true, delivery_status: 'queued_for_turn' }),
    ]

    const removedIds = new Set([
      clientMessageEventId('queued-item'),
      clientMessageEventId('delivering-confirmed'),
      clientMessageEventId('delivering-inflight'),
      clientMessageEventId('failed-item'),
      clientMessageEventId('durable-echo'),
    ])

    const kept = pruneRemovedQueuedProvisionals(events, removedIds)
    expect(kept.map(e => e.id)).toEqual([
      clientMessageEventId('delivering-inflight'),
      clientMessageEventId('failed-item'),
      clientMessageEventId('durable-echo'),
      clientMessageEventId('still-queued'),
    ])
  })
})
