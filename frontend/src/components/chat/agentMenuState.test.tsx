// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it } from 'vitest'
import { useAgentMenuState } from './agentMenuState'
import { useChatStore } from '../../stores/useChatStore'
import type { ActiveSessionInfo, RuntimeSnapshot } from '../../services/api-types'
Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

function State({ tabId }: { tabId: string }) {
  return <span data-state={useAgentMenuState(tabId) || 'quiet'} />
}

// #5592: a worker whose question went to its parent chat shows Waiting on parent, never Needs you;
// a question that is really the person's still wins.
it('shows a worker waiting on its parent, and Needs you still outranks it', async () => {
  // An idle worker chat, as the server reports it between turns.
  const idle: RuntimeSnapshot = {
    session_id: 'worker-session', generation: 1, revision: 1, phase: 'idle',
    foreground_turn: { busy: false, has_cancel: false, can_steer: false, synthetic: false },
    background_live: false, terminal_busy: false, waiting_for_user: false,
    started_at: '2026-01-01T10:00:00Z', last_progress_at: '2026-01-01T10:01:00Z', observed_at: '2026-01-01T10:01:00Z',
  }
  const seed = (change: Partial<RuntimeSnapshot>) => useChatStore.setState(state => ({
    chatTabs: { ...state.chatTabs, worker: { ...(state.chatTabs.worker || {}), tabId: 'worker', sessionId: 'worker-session' } as never },
    activeSessionsCache: [{ session_id: 'worker-session', runtime_state: { ...idle, ...change } } as unknown as ActiveSessionInfo],
  }))
  const host = document.createElement('div')
  const root = createRoot(host)
  try {
    seed({ awaiting_from: 'Parent' })
    await act(async () => root.render(<State tabId="worker" />))
    expect(host.querySelector('span')?.getAttribute('data-state')).toBe('awaiting')
    await act(async () => { seed({ awaiting_from: 'Parent', waiting_for_user: true }) })
    expect(host.querySelector('span')?.getAttribute('data-state')).toBe('waiting')
  } finally { await act(async () => root.unmount()) }
})
