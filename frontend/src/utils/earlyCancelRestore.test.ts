import { describe, expect, it } from 'vitest'
import type { PollingEvent } from '../services/api-types'
import { restorableEarlyCancelPrompt } from './earlyCancelRestore'

const ev = (type: string, data: Record<string, unknown> = {}, timestamp?: string): PollingEvent => ({
  id: `${type}-${Math.random().toString(36).slice(2)}`,
  type,
  timestamp,
  data: { data },
} as PollingEvent)

describe('restorableEarlyCancelPrompt', () => {
  it('restores the user prompt when cancelled before any output or tool call', () => {
    const events: PollingEvent[] = [
      ev('user_message', { content: 'Fix the auth bug in server.go' }),
      ev('agent_start', {}),
      ev('conversation_thinking', { thinking: 'Checking auth middleware...' }),
      ev('status_line', { model: 'claude' }),
    ]
    expect(restorableEarlyCancelPrompt(events)).toBe('Fix the auth bug in server.go')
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

  it('returns null once visible assistant text has streamed', () => {
    const events: PollingEvent[] = [
      ev('user_message', { content: 'Explain this file' }),
      ev('streaming_chunk', { content: 'Sure, here is how it works' }),
    ]
    expect(restorableEarlyCancelPrompt(events)).toBeNull()
  })

  it('ignores thinking-only streaming chunks and background subagent events', () => {
    const events: PollingEvent[] = [
      ev('user_message', { content: 'Check PR #123' }),
      ev('streaming_chunk', { content: 'thinking...', is_thinking: true }),
      ev('tool_call_end', { tool_name: 'read_file', metadata: { execution_kind: 'background_agent' } }),
    ]
    expect(restorableEarlyCancelPrompt(events)).toBe('Check PR #123')
  })

  it('falls back to a very recent submission when the user_message echo has not arrived yet', () => {
    const now = Date.parse('2026-11-30T10:00:05Z')
    const events: PollingEvent[] = [
      ev('user_message', { content: 'Earlier message' }, '2026-11-30T09:50:00Z'),
      ev('unified_completion', { final_result: 'Earlier reply' }, '2026-11-30T09:50:10Z'),
    ]
    expect(
      restorableEarlyCancelPrompt(events, { text: 'Just sent with typo', at: now - 500 }, now),
    ).toBe('Just sent with typo')
  })

  it('returns null for automated user_message notifications', () => {
    const events: PollingEvent[] = [
      ev('user_message', { content: '[AUTO-NOTIFICATION] Background step finished' }),
    ]
    expect(restorableEarlyCancelPrompt(events)).toBeNull()
  })
})
