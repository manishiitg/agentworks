// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { create, type StoreApi, type UseBoundStore } from 'zustand'
import { afterEach, describe, expect, it, vi } from 'vitest'

type MockEvent = { id?: string; type: string; timestamp?: string; data?: Record<string, unknown> }
type MockChatState = {
  chatTabs: Record<string, { sessionId?: string }>
  tabEvents: Record<string, MockEvent[]>
}

const mockStore = vi.hoisted(() => ({
  useChatStore: null as unknown as UseBoundStore<StoreApi<MockChatState>>,
}))

vi.mock('../../stores/useChatStore', () => ({
  useChatStore: <T,>(selector: (s: MockChatState) => T) => mockStore.useChatStore(selector),
}))

import { WorkProjectConfigEventWatcher } from './WorkProjectConfigEventWatcher'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

describe('WorkProjectConfigEventWatcher (#7574)', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('does not re-render on ordinary SSE events and triggers onRefresh only on config-refresh events', async () => {
    mockStore.useChatStore = create<MockChatState>(() => ({
      chatTabs: { 'tab-1': { sessionId: 'sess-1' } },
      tabEvents: { 'sess-1': [] },
    }))

    let parentRenders = 0
    const onRefresh = vi.fn()
    const kinds = new Set(['project.config.updated'])

    function Shell() {
      parentRenders += 1
      return (
        <WorkProjectConfigEventWatcher
          tabId="tab-1"
          profileId="work"
          refreshInteractionKinds={kinds}
          onRefresh={onRefresh}
        />
      )
    }

    const host = document.createElement('div')
    const root = createRoot(host)
    try {
      await act(async () => { root.render(<Shell />) })
      expect(parentRenders).toBe(1)
      expect(onRefresh).not.toHaveBeenCalled()

      // Appending ordinary SSE events must never re-render the shell or trigger refresh.
      await act(async () => {
        mockStore.useChatStore.setState(prev => ({
          ...prev,
          tabEvents: {
            'sess-1': [
              { id: 'e1', type: 'tool_call_start' },
              { id: 'e2', type: 'assistant_message' },
            ],
          },
        }))
      })
      expect(parentRenders).toBe(1)
      expect(onRefresh).not.toHaveBeenCalled()

      // A config-refresh event triggers onRefresh once without re-rendering the parent shell.
      await act(async () => {
        mockStore.useChatStore.setState(prev => ({
          ...prev,
          tabEvents: {
            'sess-1': [
              ...prev.tabEvents['sess-1'],
              { id: 'e3', type: 'work_workflow_references_updated' },
            ],
          },
        }))
      })
      expect(parentRenders).toBe(1)
      expect(onRefresh).toHaveBeenCalledTimes(1)
    } finally {
      await act(async () => { root.unmount() })
    }
  })
})
