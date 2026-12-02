// @vitest-environment happy-dom
import { afterEach, describe, expect, it } from 'vitest'
import type { PollingEvent } from '../services/api-types'
import {
  cleanReplyPreview,
  extractChatTurnRailEntries,
  loadSavedTurnPoints,
  toggleSavedTurnPoint,
  visibleTurnIndices,
  type TurnRailSourceItem,
} from './chatTurnRail'

function makeUserEvent(id: string, content: string, metadata?: Record<string, unknown>, timestamp = '2026-12-01T10:00:00.000Z', sequence = 1): PollingEvent {
  return {
    id,
    sequence,
    type: 'user_message',
    timestamp,
    data: {
      data: {
        content,
        metadata,
      },
    },
  } as unknown as PollingEvent
}

function makeAssistantEvent(id: string, content: string): PollingEvent {
  return {
    id,
    type: 'unified_completion',
    timestamp: '2026-12-01T10:00:05.000Z',
    data: {
      data: {
        content,
      },
    },
  } as unknown as PollingEvent
}

describe('cleanReplyPreview', () => {
  it('strips next-steps JSON blocks and light markdown formatting', () => {
    const raw = [
      '## Summary',
      'Updated [TerminalEventTranscript](file:///tmp/x.tsx) with **semantic tokens**.',
      '',
      '```next',
      '{"summary":"Done","question":"Next?","options":["Ship"]}',
      '```',
    ].join('\n')
    expect(cleanReplyPreview(raw)).toBe('Summary Updated TerminalEventTranscript with semantic tokens.')
  })
})

describe('extractChatTurnRailEntries', () => {
  it('extracts user turns, skips internal/inbox notices, and captures latest reply previews and turn spans', () => {
    const items: TurnRailSourceItem[] = [
      { kind: 'event', key: 'u1', event: makeUserEvent('ev-1', 'First question about routing') },
      { kind: 'tools', key: 't1' },
      { kind: 'event', key: 'a1', event: makeAssistantEvent('ev-2', 'First **answer** with details.') },
      {
        kind: 'event',
        key: 'wake',
        event: makeUserEvent('ev-wake', 'Automatic wake', { system_notice_kind: 'background_work_finished' }),
      },
      {
        kind: 'event',
        key: 'inbox',
        event: makeUserEvent('ev-inbox', 'Agent ask', {
          agent_message_inbox: 'inbox-1',
          sender_label: 'Peer agent',
          display_content: 'Please review this patch',
          source: 'agent_message',
        }),
      },
      {
        kind: 'event',
        key: 'u2',
        event: makeUserEvent('ev-3', '', { attachments: ['uploads/diagram.png'] }),
      },
      { kind: 'live', key: '__live__', text: 'Streaming reply in progress...', status: 'writing' },
    ]

    const entries = extractChatTurnRailEntries(items)
    expect(entries).toHaveLength(2)

    expect(entries[0]).toMatchObject({
      key: 'u1',
      eventId: 'ev-1',
      savedKey: 'ev-1',
      canFork: true,
      startListIndex: 0,
      endListIndex: 4,
      turnNumber: 1,
      prompt: 'First question about routing',
      replyPreview: 'First answer with details.',
    })

    expect(entries[1]).toMatchObject({
      key: 'u2',
      eventId: 'ev-3',
      savedKey: 'ev-3',
      startListIndex: 5,
      endListIndex: 6,
      turnNumber: 2,
      prompt: 'diagram.png',
      replyPreview: 'Streaming reply in progress...',
    })
  })

  it('uses client_message_id as savedKey for provisional user messages', () => {
    const items: TurnRailSourceItem[] = [
      {
        kind: 'event',
        key: 'prov-1',
        event: makeUserEvent('temp-1', 'Pending prompt', { provisional: true, client_message_id: 'cmid-42' }),
      },
    ]
    const entries = extractChatTurnRailEntries(items)
    expect(entries[0]?.savedKey).toBe('client:cmid-42')
    expect(entries[0]?.canFork).toBe(false)
  })
})

describe('visibleTurnIndices', () => {
  it('marks turns whose prompt OR reply rows overlap the visible viewport range', () => {
    const turns = extractChatTurnRailEntries([
      { kind: 'event', key: 'u1', event: makeUserEvent('ev-1', 'One') },
      { kind: 'event', key: 'a1', event: makeAssistantEvent('ev-2', 'Reply one') },
      { kind: 'event', key: 'u2', event: makeUserEvent('ev-3', 'Two') },
      { kind: 'tools', key: 't2' },
      { kind: 'event', key: 'a2', event: makeAssistantEvent('ev-4', 'Reply two') },
      { kind: 'event', key: 'u3', event: makeUserEvent('ev-5', 'Three') },
    ])

    // Only turn 2's reply row (index 4) and turn 3's prompt (index 5) are in view.
    const visible = visibleTurnIndices(turns, { startIndex: 4, endIndex: 5 })
    expect([...visible]).toEqual([1, 2])
  })
})

describe('saved turn points storage', () => {
  afterEach(() => {
    window.localStorage.clear()
  })

  it('persists and clears saved turn points per chat scope', () => {
    expect(loadSavedTurnPoints('sess-a').size).toBe(0)

    const afterAdd = toggleSavedTurnPoint('sess-a', 'ev-2', new Set())
    expect(afterAdd.has('ev-2')).toBe(true)
    expect(loadSavedTurnPoints('sess-a').has('ev-2')).toBe(true)
    expect(loadSavedTurnPoints('sess-b').size).toBe(0)

    const afterRemove = toggleSavedTurnPoint('sess-a', 'ev-2', afterAdd)
    expect(afterRemove.size).toBe(0)
    expect(loadSavedTurnPoints('sess-a').size).toBe(0)
    expect(window.localStorage.getItem('agentworks:chat-saved-points:v1:sess-a')).toBeNull()
  })
})
