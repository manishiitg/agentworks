import { describe, expect, it } from 'vitest'
import type { PollingEvent } from '../services/api-types'
import { isDiagnosticNativeActivity, isVisibleNativeActivity, retainEventsWithinCap, shouldRetainEvent } from './eventRetention'

function makeEvent(
  index: number,
  type: string,
  extraData?: Record<string, unknown>,
): PollingEvent {
  const ts = new Date(Date.UTC(2026, 11, 1, 8, 0, 0) + index * 1000).toISOString()
  return {
    id: `ev-${index}`,
    type,
    timestamp: ts,
    sequence: index,
    session_id: 'session-1',
    ...(extraData ? { data: { type, data: extraData } as unknown as PollingEvent['data'] } : {}),
  }
}

describe('eventRetention', () => {
  it('distinguishes visible helper/background native activity from diagnostic native records', () => {
    const diagnosticTool = makeEvent(1, 'coding_agent_native_activity', { record: { kind: 'tool', state: 'completed' } })
    const diagnosticTurn = makeEvent(2, 'coding_agent_native_activity', { record: { kind: 'turn', state: 'started' } })
    const helper = makeEvent(3, 'coding_agent_native_activity', { record: { kind: 'helper', state: 'started', work_id: 'w1' } })
    const bgShell = makeEvent(4, 'coding_agent_native_activity', { record: { kind: 'background_command', state: 'finished', work_id: 'w2' } })
    const notice = makeEvent(5, 'coding_agent_native_activity', { record: { kind: 'notice', state: 'waiting' } })

    expect(isDiagnosticNativeActivity(diagnosticTool)).toBe(true)
    expect(isDiagnosticNativeActivity(diagnosticTurn)).toBe(true)
    expect(shouldRetainEvent(diagnosticTool)).toBe(false)
    expect(shouldRetainEvent(diagnosticTurn)).toBe(false)

    expect(isVisibleNativeActivity(helper)).toBe(true)
    expect(isVisibleNativeActivity(bgShell)).toBe(true)
    expect(isVisibleNativeActivity(notice)).toBe(true)
    expect(shouldRetainEvent(helper)).toBe(true)
    expect(shouldRetainEvent(bgShell)).toBe(true)
    expect(shouldRetainEvent(notice)).toBe(true)
  })

  it('keeps every running-turn tool step when diagnostic native activity floods a long chat', () => {
    const events: PollingEvent[] = []
    let seq = 1

    // Older turns fill the history with messages, completions, and hundreds of diagnostic native rows.
    for (let turn = 0; turn < 120; turn += 1) {
      events.push(makeEvent(seq++, 'user_message', { content: `older ${turn}` }))
      for (let i = 0; i < 6; i += 1) {
        events.push(makeEvent(seq++, 'coding_agent_native_activity', { record: { kind: 'tool', state: 'completed' } }))
      }
      events.push(makeEvent(seq++, 'agent_end', { final_response: `reply ${turn}` }))
      events.push(makeEvent(seq++, 'unified_completion', { status: 'completed' }))
    }

    // Current running Antigravity turn: 1 user_message, 114 tool pairs, 37 thinking blocks, 320 diagnostic native rows.
    const turnStartSeq = seq
    events.push(makeEvent(seq++, 'user_message', { content: 'current task', metadata: { source: 'agent_message' } }))
    for (let i = 0; i < 114; i += 1) {
      events.push(makeEvent(seq++, 'tool_call_start', { tool_call_id: `call_${i}`, tool_name: `File src/f${i}.ts` }))
      events.push(makeEvent(seq++, 'coding_agent_native_activity', { record: { kind: 'tool', state: 'completed' } }))
      events.push(makeEvent(seq++, 'coding_agent_native_activity', { record: { kind: 'tool', state: 'completed' } }))
      events.push(makeEvent(seq++, 'tool_call_end', { tool_call_id: `call_${i}`, tool_name: `File src/f${i}.ts` }))
      if (i % 3 === 0) {
        events.push(makeEvent(seq++, 'conversation_thinking', { thinking: `step ${i}` }))
      }
    }

    const result = retainEventsWithinCap(events, 1000)

    expect(result.events.length).toBe(1000)
    const keptCurrentTurn = result.events.filter(e => (e.sequence ?? 0) >= turnStartSeq)
    const keptStarts = keptCurrentTurn.filter(e => e.type === 'tool_call_start')
    const keptEnds = keptCurrentTurn.filter(e => e.type === 'tool_call_end')
    const keptThinking = keptCurrentTurn.filter(e => e.type === 'conversation_thinking')

    expect(keptStarts.length).toBe(114)
    expect(keptEnds.length).toBe(114)
    expect(keptThinking.length).toBe(38)
    expect(keptCurrentTurn[0]?.sequence).toBe(turnStartSeq)
    expect(result.droppedDiagnosticNative).toBeGreaterThan(0)
  })

  it('never lets >maxEvents older important messages starve the latest turn tools', () => {
    const events: PollingEvent[] = []
    let seq = 1

    // 1,050 older important events (user_message + agent_end pairs).
    for (let turn = 0; turn < 525; turn += 1) {
      events.push(makeEvent(seq++, 'user_message', { content: `q ${turn}` }))
      events.push(makeEvent(seq++, 'agent_end', { final_response: `a ${turn}` }))
    }

    const turnStartSeq = seq
    events.push(makeEvent(seq++, 'user_message', { content: 'active turn' }))
    for (let i = 0; i < 20; i += 1) {
      events.push(makeEvent(seq++, 'tool_call_start', { tool_call_id: `c${i}`, tool_name: 'Read' }))
      events.push(makeEvent(seq++, 'tool_call_end', { tool_call_id: `c${i}`, tool_name: 'Read' }))
    }

    const result = retainEventsWithinCap(events, 1000)

    expect(result.events.length).toBe(1000)
    expect(result.events.filter(e => (e.sequence ?? 0) >= turnStartSeq && e.type === 'tool_call_start').length).toBe(20)
    expect(result.events.filter(e => (e.sequence ?? 0) >= turnStartSeq && e.type === 'tool_call_end').length).toBe(20)
  })

  it('preserves earlier tools in a running turn across a mid-turn steering message', () => {
    const events: PollingEvent[] = []
    let seq = 1
    for (let i = 0; i < 60; i += 1) {
      events.push(makeEvent(seq++, 'user_message', { content: `old ${i}` }))
      events.push(makeEvent(seq++, 'unified_completion', { status: 'completed' }))
    }

    const turnStartSeq = seq
    events.push(makeEvent(seq++, 'user_message', { content: 'start turn' }))
    events.push(makeEvent(seq++, 'tool_call_start', { tool_call_id: 'before-steer', tool_name: 'Read' }))
    events.push(makeEvent(seq++, 'tool_call_end', { tool_call_id: 'before-steer', tool_name: 'Read' }))
    events.push(makeEvent(seq++, 'user_message', { content: 'steer note', metadata: { source: 'coding_agent_live_input' } }))
    events.push(makeEvent(seq++, 'tool_call_start', { tool_call_id: 'after-steer', tool_name: 'Edit' }))
    events.push(makeEvent(seq++, 'tool_call_end', { tool_call_id: 'after-steer', tool_name: 'Edit' }))

    const result = retainEventsWithinCap(events, 100)
    const keptToolIDs = result.events
      .filter(e => e.type === 'tool_call_start')
      .map(e => ((e.data as unknown as { data?: { tool_call_id?: string } })?.data?.tool_call_id))

    expect(result.events.some(e => e.sequence === turnStartSeq)).toBe(true)
    expect(keptToolIDs).toEqual(['before-steer', 'after-steer'])
  })

  it('keeps the opening user_message and newest steps if a single turn exceeds maxEvents', () => {
    const events: PollingEvent[] = [makeEvent(1, 'user_message', { content: 'huge turn' })]
    for (let i = 2; i <= 120; i += 1) {
      events.push(makeEvent(i, 'tool_call_start', { tool_call_id: `c${i}`, tool_name: 'Read' }))
    }

    const result = retainEventsWithinCap(events, 50)
    expect(result.events.length).toBe(50)
    expect(result.events[0].sequence).toBe(1)
    expect(result.events[result.events.length - 1].sequence).toBe(120)
  })
})
