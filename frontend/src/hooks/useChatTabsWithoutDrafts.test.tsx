// @vitest-environment happy-dom
import React, { act, useCallback } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it } from 'vitest'
import { useChatStore, type ChatTab } from '../stores/useChatStore'
import {
  sameFilteredChatTabsIgnoringConfig,
  useFilteredChatTabsWithoutDrafts,
} from './useChatTabsWithoutDrafts'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

function makeTab(tabId: string, projectId: string, overrides: Partial<ChatTab> = {}): ChatTab {
  return {
    tabId,
    name: `Tab ${tabId}`,
    sessionId: `sess-${tabId}`,
    createdAt: 1_000,
    lastAccessedAt: 1_000,
    isStreaming: false,
    isCompleted: false,
    hasRunningBgAgents: false,
    hasUnreadCompletion: false,
    isSyntheticTurn: false,
    canSteer: false,
    hideToolCalls: false,
    viewMode: 'formatted',
    lastViewedEventCount: 0,
    lastViewedEventCounts: { micro: 0 },
    config: {
      inputText: '',
      useCodeExecutionMode: false,
      selectedServers: ['NO_SERVERS'],
      selectedSkills: [],
      llmConfig: { provider: 'claude-code', model_id: 'claude-sonnet' },
      fileContext: [],
      workflowContext: [],
      queuedMessages: [],
    },
    metadata: {
      mode: 'multi-agent',
      agentProfileId: 'work',
      agentProfileProjectId: projectId,
      agentProfileConversationKey: `${projectId}:chat:${tabId}`,
    },
    ...overrides,
  }
}

describe('useFilteredChatTabsWithoutDrafts & switchTab (#7609)', () => {
  const initialState = useChatStore.getState()

  afterEach(() => {
    useChatStore.setState({
      chatTabs: initialState.chatTabs,
      activeTabId: initialState.activeTabId,
      tabEvents: initialState.tabEvents,
    })
  })

  it('ignores other projects, draft config churn, and lastAccessedAt while waking on project changes', async () => {
    const projATab = makeTab('a1', 'proj-a')
    const projBTab = makeTab('b1', 'proj-b')
    useChatStore.setState({
      chatTabs: { a1: projATab, b1: projBTab },
      activeTabId: 'a1',
    })

    let renderCount = 0
    function Probe({ projectId }: { projectId: string }) {
      renderCount += 1
      const includeTab = useCallback(
        (tab: ChatTab) => tab.metadata?.agentProfileProjectId === projectId,
        [projectId],
      )
      const tabs = useFilteredChatTabsWithoutDrafts(includeTab, { ignoreLastAccessedAt: true })
      return <span data-testid="probe">{Object.keys(tabs).length}:{String(tabs.a1?.isStreaming)}</span>
    }

    const host = document.createElement('div')
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(<Probe projectId="proj-a" />)
      })
      expect(renderCount).toBe(1)

      // 1. Draft mutation on proj-a -> 0 extra renders.
      await act(async () => {
        useChatStore.setState(state => ({
          chatTabs: {
            ...state.chatTabs,
            a1: { ...state.chatTabs.a1, config: { ...state.chatTabs.a1.config, inputText: 'hello' } },
          },
        }))
      })
      expect(renderCount).toBe(1)

      // 2. lastAccessedAt mutation on proj-a -> 0 extra renders when ignoreLastAccessedAt is true.
      await act(async () => {
        useChatStore.setState(state => ({
          chatTabs: {
            ...state.chatTabs,
            a1: { ...state.chatTabs.a1, lastAccessedAt: 9_999 },
          },
        }))
      })
      expect(renderCount).toBe(1)

      // 3. Streaming / rename / new tab on OTHER project proj-b -> 0 extra renders for proj-a!
      await act(async () => {
        useChatStore.setState(state => ({
          chatTabs: {
            ...state.chatTabs,
            b1: { ...state.chatTabs.b1, isStreaming: true, name: 'Busy B' },
            b2: makeTab('b2', 'proj-b'),
          },
        }))
      })
      expect(renderCount).toBe(1)

      // 4. Streaming flip on proj-a -> wakes immediately.
      await act(async () => {
        useChatStore.setState(state => ({
          chatTabs: {
            ...state.chatTabs,
            a1: { ...state.chatTabs.a1, isStreaming: true },
          },
        }))
      })
      expect(renderCount).toBe(2)
      expect(host.textContent).toContain(':true')

      // 5. Adding a tab to proj-a -> wakes immediately.
      await act(async () => {
        useChatStore.setState(state => ({
          chatTabs: {
            ...state.chatTabs,
            a2: makeTab('a2', 'proj-a'),
          },
        }))
      })
      expect(renderCount).toBe(3)
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('sameFilteredChatTabsIgnoringConfig detects removed matched tabs', () => {
    const a = { a1: makeTab('a1', 'proj-a'), a2: makeTab('a2', 'proj-a') }
    const b = { a1: makeTab('a1', 'proj-a') }
    const pred = (tab: ChatTab) => tab.metadata?.agentProfileProjectId === 'proj-a'
    expect(sameFilteredChatTabsIgnoringConfig(a, b, pred, true)).toBe(false)
    expect(sameFilteredChatTabsIgnoringConfig(b, a, pred, true)).toBe(false)
  })

  it('switchTab reuses lastViewedEventCounts when event count is unchanged and purges orphaned tabEvents', () => {
    const countsA = { micro: 1 }
    const countsB = { micro: 0 }
    const tabA = makeTab('a1', 'proj-a', {
      lastViewedEventCount: 1,
      lastViewedEventCounts: countsA,
    })
    const tabB = makeTab('b1', 'proj-a', {
      lastViewedEventCount: 0,
      lastViewedEventCounts: countsB,
      hasUnreadCompletion: true,
    })
    useChatStore.setState({
      chatTabs: { a1: tabA, b1: tabB },
      activeTabId: 'a1',
      tabEvents: {
        'sess-a1': [{ id: 'e1', type: 'user_message', sequence: 1, session_id: 'sess-a1' } as never],
        'sess-orphan': [{ id: 'e2', type: 'user_message', sequence: 1, session_id: 'sess-orphan' } as never],
      },
    })

    useChatStore.getState().switchTab('b1')

    const next = useChatStore.getState()
    expect(next.activeTabId).toBe('b1')
    expect(next.chatTabs.a1.lastViewedEventCounts).toBe(countsA)
    expect(next.chatTabs.b1.lastViewedEventCounts).toBe(countsB)
    expect(next.chatTabs.b1.hasUnreadCompletion).toBe(false)
    expect(next.tabEvents['sess-a1']).toHaveLength(1)
    expect(next.tabEvents['sess-orphan']).toBeUndefined()
  })
})
