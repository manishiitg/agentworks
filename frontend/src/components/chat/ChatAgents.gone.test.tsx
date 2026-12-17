// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import type { PollingEvent } from '../../services/api-types'
import { useChatHelpers } from './ChatAgents'

const { helper } = vi.hoisted(() => ({ helper: vi.fn() }))
vi.mock('../../services/api', async importOriginal => {
  const actual = await importOriginal<typeof import('../../services/api')>()
  return { ...actual, agentApi: {
    ...actual.agentApi, getSessionSubagent: helper,
    getSessionHelperEvents: vi.fn(async () => ({ events: [] })), getSessionLinkedHelpers: vi.fn(async () => []),
  } }
})
;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const spawned = (session: string, ageMs: number) => [{
  id: `${session}-spawn`, type: 'tool_call_start', sequence: 1, session_id: session, timestamp: new Date(Date.now() - ageMs).toISOString(),
  data: { type: 'tool_call_start', data: { tool_call_id: `${session}-call`, tool_name: 'spawnAgent', tool_params: { arguments: '{"prompt":"look"}' } } },
} as unknown as PollingEvent]

let states: string[] = []
function Chat({ session, events }: { session: string; events: PollingEvent[] }) {
  states = useChatHelpers(session, events).map(item => item.state)
  return null
}
// Opens the chat, lets its reads settle, and leaves it again.
async function openChat(session: string, events: PollingEvent[]) {
  const root = createRoot(document.createElement('div'))
  await act(async () => { root.render(<Chat session={session} events={events} />) })
  await act(async () => { await Promise.resolve(); await Promise.resolve() })
  await act(async () => root.unmount())
}
const missing = (text: string) => Object.assign(new Error('404'), { response: { status: 404, data: text } })

// Braces matter: a function returned from beforeEach runs as its cleanup, and mockReset returns the mock.
beforeEach(() => { helper.mockReset() })
afterEach(() => { states = [] })

it('asks once for a helper whose conversation is gone, however often the chat is opened', async () => {
  helper.mockRejectedValue(missing("This helper's conversation is not available. It may have ended before the app restarted."))
  const events = spawned('gone', 600_000)
  for (let i = 0; i < 4; i++) {
    await openChat('gone', events)
    expect(states).toEqual(['unknown'])
  }
  expect(helper).toHaveBeenCalledTimes(1)
})

it('asks again for one that just started, or whose chat was not loaded yet', async () => {
  helper.mockRejectedValue(missing("This helper's conversation is not available."))
  const fresh = spawned('fresh', 5_000)
  await openChat('fresh', fresh)
  await openChat('fresh', fresh)
  expect(helper).toHaveBeenCalledTimes(2)
  helper.mockRejectedValue(missing('Session not found\n'))
  const idle = spawned('idle', 600_000)
  await openChat('idle', idle)
  await openChat('idle', idle)
  expect(helper).toHaveBeenCalledTimes(4)
})
