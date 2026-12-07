import { describe, expect, it, vi } from 'vitest'
import type { PollingEvent } from '../services/api-types'
import {
  findRestorableEarlyCancel,
  restorableEarlyCancelPrompt,
  takeBackEarlyCancelOnServer,
} from './earlyCancelRestore'

const ev = (
  type: string,
  data: Record<string, unknown> = {},
  options?: { id?: string; sequence?: number; timestamp?: string },
): PollingEvent => ({
  id: options?.id ?? `${type}-${Math.random().toString(36).slice(2)}`,
  type,
  sequence: options?.sequence,
  timestamp: options?.timestamp,
  data: { data },
} as PollingEvent)

describe('restorableEarlyCancelPrompt & findRestorableEarlyCancel', () => {
  it('restores the user prompt and durable identity when cancelled before any output or tool call', () => {
    const events: PollingEvent[] = [
      ev('user_message', { content: 'Fix the auth bug in server.go' }, { id: 'srv-user-1', sequence: 42 }),
      ev('agent_start', {}),
      ev('conversation_thinking', { thinking: 'Checking auth middleware...' }),
      ev('status_line', { model: 'claude' }),
    ]
    expect(restorableEarlyCancelPrompt(events)).toBe('Fix the auth bug in server.go')
    expect(findRestorableEarlyCancel(events)).toEqual({
      text: 'Fix the auth bug in server.go',
      eventId: 'srv-user-1',
      sequence: 42,
    })
  })

  it('omits durable eventId for optimistic local user_message rows', () => {
    const events: PollingEvent[] = [
      ev('user_message', { content: 'Check logs' }, { id: 'user-message-1700000', sequence: 10 }),
    ]
    expect(findRestorableEarlyCancel(events)).toEqual({ text: 'Check logs' })
  })

  it('prefers metadata.display_content when present', () => {
    const events: PollingEvent[] = [
      ev('user_message', { content: 'Expanded prompt', metadata: { display_content: 'Short user prompt' } }),
      ev('llm_generation_start', {}),
    ]
    expect(restorableEarlyCancelPrompt(events)).toBe('Short user prompt')
  })

  it('returns null once the agent starts calling a tool', () => {
    const events: PollingEvent[] = [
      ev('user_message', { content: 'Run tests' }),
      ev('tool_call_start', { tool_name: 'run_command' }),
    ]
    expect(restorableEarlyCancelPrompt(events)).toBeNull()
  })

  it('returns null once visible assistant text or partial stopped text exists', () => {
    expect(restorableEarlyCancelPrompt([
      ev('user_message', { content: 'Explain this file' }),
      ev('streaming_chunk', { content: 'Sure, here is how it works' }),
    ])).toBeNull()

    expect(restorableEarlyCancelPrompt([
      ev('user_message', { content: 'Explain this file' }),
      ev('unified_completion', { metadata: { stopped: true, partial_response: 'Sure, here is' } }),
    ])).toBeNull()
  })

  it('still allows early cancel across empty stopped unified_completion and context_cancelled', () => {
    const events: PollingEvent[] = [
      ev('user_message', { content: 'Check PR #123' }, { id: 'srv-user-2', sequence: 99 }),
      ev('streaming_start', {}),
      ev('unified_completion', { metadata: { stopped: true } }),
      ev('context_cancelled', {}),
    ]
    expect(findRestorableEarlyCancel(events)).toEqual({
      text: 'Check PR #123',
      eventId: 'srv-user-2',
      sequence: 99,
    })
  })

  it('ignores thinking-only, terminal-frame, prompt_accepted streaming chunks and background subagent events', () => {
    const events: PollingEvent[] = [
      ev('user_message', { content: 'Check PR #123' }),
      ev('streaming_chunk', { content: 'thinking...', is_thinking: true }),
      ev('streaming_chunk', { content: 'tmux screen frame', source: 'terminal' }),
      ev('streaming_chunk', { content: 'ok', source: 'prompt_accepted' }),
      ev('tool_call_end', { tool_name: 'read_file', metadata: { execution_kind: 'background_agent' } }),
    ]
    expect(restorableEarlyCancelPrompt(events)).toBe('Check PR #123')
  })

  it('falls back to a very recent submission when the user_message echo has not arrived yet', () => {
    const now = Date.parse('2026-11-30T10:00:05Z')
    const events: PollingEvent[] = [
      ev('user_message', { content: 'Earlier message' }, { timestamp: '2026-11-30T09:50:00Z' }),
      ev('unified_completion', { final_result: 'Earlier reply' }, { timestamp: '2026-11-30T09:50:10Z' }),
    ]
    expect(
      restorableEarlyCancelPrompt(events, { text: 'Just sent with typo', at: now - 500 }, now),
    ).toBe('Just sent with typo')
  })

  it('returns null for automated and teammate team_pair user_message rows', () => {
    expect(restorableEarlyCancelPrompt([
      ev('user_message', { content: '[AUTO-NOTIFICATION] Background step finished' }),
    ])).toBeNull()
    expect(restorableEarlyCancelPrompt([
      ev('user_message', { content: 'Teammate note', metadata: { source: 'team_pair' } }),
    ])).toBeNull()
  })
})

describe('takeBackEarlyCancelOnServer', () => {
  const noSleep = async () => {}

  it('retries on 409 turn_running and trims once rewind succeeds', async () => {
    const events: PollingEvent[] = [
      ev('user_message', { content: 'typo prompt' }, { id: 'srv-10', sequence: 10 }),
      ev('unified_completion', { metadata: { stopped: true } }),
    ]
    const rewind = vi.fn()
      .mockRejectedValueOnce({ response: { data: { error: { code: 'turn_running' } } } })
      .mockResolvedValueOnce({ ok: true })
    const onRewound = vi.fn()

    const outcome = await takeBackEarlyCancelOnServer({
      target: { text: 'typo prompt', eventId: 'srv-10', sequence: 10 },
      getEvents: () => events,
      rewind,
      onRewound,
      retryDelaysMs: [0, 10, 20],
      sleep: noSleep,
    })

    expect(outcome).toBe('rewound')
    expect(rewind).toHaveBeenCalledTimes(2)
    expect(rewind).toHaveBeenCalledWith('srv-10')
    expect(onRewound).toHaveBeenCalledExactlyOnceWith('srv-10')
  })

  it('waits for an optimistic message to receive its durable server eventId before rewinding', async () => {
    let events: PollingEvent[] = [
      ev('user_message', { content: 'quick cancel' }, { id: 'user-message-1' }),
    ]
    const rewind = vi.fn().mockResolvedValue({ ok: true })
    const onRewound = vi.fn()
    let step = 0

    const outcome = await takeBackEarlyCancelOnServer({
      target: { text: 'quick cancel' },
      getEvents: () => events,
      rewind,
      onRewound,
      retryDelaysMs: [0, 10, 20],
      sleep: async () => {
        step += 1
        if (step === 1) {
          events = [ev('user_message', { content: 'quick cancel' }, { id: 'srv-22', sequence: 22 })]
        }
      },
    })

    expect(outcome).toBe('rewound')
    expect(rewind).toHaveBeenCalledExactlyOnceWith('srv-22')
    expect(onRewound).toHaveBeenCalledExactlyOnceWith('srv-22')
  })

  it('aborts without rewinding if a visible reply or tool call lands before cancel completes', async () => {
    let events: PollingEvent[] = [
      ev('user_message', { content: 'cancel me' }, { id: 'srv-30', sequence: 30 }),
    ]
    const rewind = vi.fn().mockRejectedValueOnce({ response: { data: { error: { code: 'turn_running' } } } })
    const onRewound = vi.fn()

    const outcome = await takeBackEarlyCancelOnServer({
      target: { text: 'cancel me', eventId: 'srv-30', sequence: 30 },
      getEvents: () => events,
      rewind,
      onRewound,
      retryDelaysMs: [0, 10, 20],
      sleep: async () => {
        events = [...events, ev('tool_call_start', { tool_name: 'read_file' })]
      },
    })

    expect(outcome).toBe('aborted_progress')
    expect(rewind).toHaveBeenCalledTimes(1)
    expect(onRewound).not.toHaveBeenCalled()
  })

  it('aborts if a newer user message appears or rewind fails with a non-retryable error', async () => {
    const rewind = vi.fn().mockRejectedValue({ response: { data: { error: { code: 'not_in_agent' } } } })
    const onRewound = vi.fn()

    const failed = await takeBackEarlyCancelOnServer({
      target: { text: 'old prompt', eventId: 'srv-40', sequence: 40 },
      getEvents: () => [ev('user_message', { content: 'old prompt' }, { id: 'srv-40', sequence: 40 })],
      rewind,
      onRewound,
      retryDelaysMs: [0, 10, 20],
      sleep: noSleep,
    })
    expect(failed).toBe('failed')
    expect(rewind).toHaveBeenCalledTimes(1)

    const changed = await takeBackEarlyCancelOnServer({
      target: { text: 'old prompt', eventId: 'srv-40', sequence: 40 },
      getEvents: () => [
        ev('user_message', { content: 'old prompt' }, { id: 'srv-40', sequence: 40 }),
        ev('user_message', { content: 'new prompt' }, { id: 'srv-41', sequence: 41 }),
      ],
      rewind: vi.fn(),
      onRewound,
      retryDelaysMs: [0, 10],
      sleep: noSleep,
    })
    expect(changed).toBe('aborted_changed')
    expect(onRewound).not.toHaveBeenCalled()
  })
})

describe('early cancel restore drops server notes', () => {
  it('puts back the typed prompt without the Turn context line', () => {
    const events: PollingEvent[] = [
      ev('user_message', { content: 'Fix the auth bug\n\n⚙️ Turn context: Current local time: Monday, 7 December 2026 10:47 (UTC+05:30)' }, { id: 'srv-user-9', sequence: 9 }),
      ev('agent_start', {}),
    ]
    expect(findRestorableEarlyCancel(events)?.text).toBe('Fix the auth bug')
  })
})
