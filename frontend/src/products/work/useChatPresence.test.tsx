// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { useChatPresence } from './useChatPresence'
import { crewChatPresence } from './teamApi'

vi.mock('./teamApi', async (importOriginal) => {
  const actual = await importOriginal<typeof import('./teamApi')>()
  return {
    ...actual,
    crewChatPresence: vi.fn(),
    crewPairManage: vi.fn(),
  }
})

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

function Probe() {
  useChatPresence({project:'proj-403'},'agent-1','sess-1')
  return null
}

beforeEach(() => { vi.useFakeTimers() })
afterEach(() => { vi.useRealTimers(); vi.clearAllMocks() })

// #6687: stop 20s /chat-presence polling immediately after HTTP 403 refusal.
it('stops polling chat-presence after a 403 refusal', async () => {
  vi.mocked(crewChatPresence).mockRejectedValue({
    response: { status: 403, data: { error: { code: 'team_forbidden', reason: 'team_forbidden' } } },
  })
  const host = document.createElement('div')
  const root = createRoot(host)
  try {
    await act(async () => {
      root.render(<Probe />)
      await Promise.resolve()
    })
    expect(crewChatPresence).toHaveBeenCalledTimes(1)
    await act(async () => {
      vi.advanceTimersByTime(120_000)
      await Promise.resolve()
    })
    expect(crewChatPresence).toHaveBeenCalledTimes(1)
  } finally {
    await act(async () => root.unmount())
  }
})
