import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  MAX_RETAINED_EVENT_TEXT_CHARS,
  MAX_RETAINED_INACTIVE_EVENTS,
  MAX_RETAINED_INACTIVE_SESSIONS,
  MAX_RETAINED_INACTIVE_TEXT_CHARS,
  useChatStore,
  type ChatTab,
} from './useChatStore'
import type { PollingEvent } from '../services/api-types'

function makeTab(id: string, sessionId: string, overrides: Partial<ChatTab> = {}): ChatTab {
  return {
    tabId: id,
    name: id,
    sessionId,
    viewMode: 'formatted',
    isStreaming: false,
    isCompleted: false,
    hasRunningBgAgents: false,
    isSyntheticTurn: false,
    canSteer: false,
    hideToolCalls: false,
    createdAt: 0,
    lastViewedEventCount: 0,
    lastViewedEventCounts: { micro: 0 },
    metadata: { mode: 'multi-agent' },
    config: {
      inputText: '',
      useCodeExecutionMode: false,
      selectedServers: [],
      selectedSkills: [],
      fileContext: [],
      workflowContext: [],
      queuedMessages: [],
      browserMode: 'none',
      llmConfig: { provider: 'claude-code', model_id: 'claude-code' },
    },
    ...overrides,
  }
}

function makeEvent(sessionId: string, id: string, provisional = false): PollingEvent {
  return {
    id,
    type: 'user_message',
    sequence: 1,
    session_id: sessionId,
    timestamp: '2026-12-15T00:00:00.000Z',
    data: {
      type: 'user_message',
      data: {
        content: 'hello',
        ...(provisional ? { metadata: { provisional: true } } : {}),
      },
    },
  } as PollingEvent
}

describe('useChatStore inactive session LRU eviction (#8288)', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    useChatStore.getState().discardChatStateForAccountChange()
  })

  it('evicts the oldest idle sessions when exceeding MAX_RETAINED_INACTIVE_SESSIONS and logs [CHAT_STORE_MEM]', () => {
    const infoSpy = vi.spyOn(console, 'info').mockImplementation(() => {})
    const totalTabs = MAX_RETAINED_INACTIVE_SESSIONS + 4
    const chatTabs: Record<string, ChatTab> = {}
    for (let i = 0; i < totalTabs; i++) {
      const tab = makeTab(`tab-${i}`, `sess-${i}`)
      chatTabs[tab.tabId] = tab
    }
    useChatStore.setState({ activeTabId: 'tab-0', chatTabs })

    const store = useChatStore.getState()
    for (let i = 0; i < totalTabs; i++) {
      store.setTabEvents(`sess-${i}`, [makeEvent(`sess-${i}`, `ev-${i}-1`), makeEvent(`sess-${i}`, `ev-${i}-2`)])
      store.markTabHistoryLoaded(`sess-${i}`)
    }
    // Switch to the newest tab so tab-0..tab-2 become the oldest idle sessions.
    store.switchTab(`tab-${totalTabs - 1}`)

    const state = useChatStore.getState()
    expect(state.activeTabId).toBe(`tab-${totalTabs - 1}`)
    // Active session + MAX_RETAINED_INACTIVE_SESSIONS recent idle sessions stay retained.
    expect(Object.keys(state.tabEvents).length).toBe(MAX_RETAINED_INACTIVE_SESSIONS + 1)
    expect(state.tabEvents[`sess-${totalTabs - 1}`]).toHaveLength(2)
    // Oldest idle sessions are evicted and marked unloaded so revisit rehydrates from the server,
    // while their chatTabs entries remain intact.
    expect(state.tabEvents['sess-0']).toBeUndefined()
    expect(state.tabHistoryLoaded['sess-0']).toBeUndefined()
    expect(state.chatTabs['tab-0']).toBeDefined()

    const memLogs = infoSpy.mock.calls
      .map(args => String(args[0] ?? ''))
      .filter(line => line.startsWith('[CHAT_STORE_MEM]'))
    expect(memLogs.length).toBeGreaterThan(0)
    expect(memLogs[0]).toMatch(
      /\[CHAT_STORE_MEM\] event=evict_inactive_sessions evicted=\d+ retained=\d+ total_events_before=\d+ total_events_after=\d+/,
    )
  })

  it('never evicts active, streaming, SSE-connected, or provisional sessions', () => {
    const chatTabs: Record<string, ChatTab> = {
      active: makeTab('active', 'sess-active'),
      streaming: makeTab('streaming', 'sess-streaming', { isStreaming: true }),
      bg: makeTab('bg', 'sess-bg', { hasRunningBgAgents: true }),
      sse: makeTab('sse', 'sess-sse'),
      provisional: makeTab('provisional', 'sess-provisional'),
      idleOld: makeTab('idleOld', 'sess-idle-old'),
      idleNew: makeTab('idleNew', 'sess-idle-new'),
    }
    useChatStore.setState({
      activeTabId: 'active',
      chatTabs,
      sseConnections: { 'sess-sse': { close: vi.fn() } as never },
    })

    const store = useChatStore.getState()
    store.setTabEvents('sess-idle-old', [makeEvent('sess-idle-old', 'e1')])
    store.setTabEvents('sess-streaming', [makeEvent('sess-streaming', 'e2')])
    store.setTabEvents('sess-bg', [makeEvent('sess-bg', 'e3')])
    store.setTabEvents('sess-sse', [makeEvent('sess-sse', 'e4')])
    store.setTabEvents('sess-provisional', [makeEvent('sess-provisional', 'e5', true)])
    store.setTabEvents('sess-idle-new', [makeEvent('sess-idle-new', 'e6')])
    store.setTabEvents('sess-active', [makeEvent('sess-active', 'e7')])

    const evicted = store.evictInactiveSessionEvents(1)
    expect(evicted).toBe(1)

    const state = useChatStore.getState()
    expect(state.tabEvents['sess-idle-old']).toBeUndefined()
    expect(state.tabEvents['sess-idle-new']).toHaveLength(1)
    expect(state.tabEvents['sess-active']).toHaveLength(1)
    expect(state.tabEvents['sess-streaming']).toHaveLength(1)
    expect(state.tabEvents['sess-bg']).toHaveLength(1)
    expect(state.tabEvents['sess-sse']).toHaveLength(1)
    expect(state.tabEvents['sess-provisional']).toHaveLength(1)
  })

  it('evicts oldest idle sessions when inactive text-char or event-count budget is exceeded even below MAX_RETAINED_INACTIVE_SESSIONS (#8690)', () => {
    const infoSpy = vi.spyOn(console, 'info').mockImplementation(() => {})
    const chatTabs: Record<string, ChatTab> = {
      active: makeTab('active', 'sess-active'),
      idleOld: makeTab('idleOld', 'sess-idle-old'),
      idleMid: makeTab('idleMid', 'sess-idle-mid'),
      idleNew: makeTab('idleNew', 'sess-idle-new'),
    }
    useChatStore.setState({ activeTabId: 'active', chatTabs })

    const bigText = 'x'.repeat(MAX_RETAINED_EVENT_TEXT_CHARS + 5_000)
    const makeLargeOutputEvent = (sid: string, id: string): PollingEvent => ({
      id,
      type: 'tool_call_end',
      sequence: 1,
      session_id: sid,
      timestamp: '2026-12-17T00:00:00.000Z',
      data: {
        type: 'tool_call_end',
        data: {
          tool_output: bigText,
          stdout: 'y'.repeat(40_000),
        },
      },
    } as PollingEvent)

    const store = useChatStore.getState()
    // Populate 3 idle sessions (well below MAX_RETAINED_INACTIVE_SESSIONS = 8) with large tool_output payloads.
    store.setTabEvents('sess-idle-old', [makeLargeOutputEvent('sess-idle-old', 'o1'), makeLargeOutputEvent('sess-idle-old', 'o2')])
    store.setTabEvents('sess-idle-mid', [makeLargeOutputEvent('sess-idle-mid', 'm1'), makeLargeOutputEvent('sess-idle-mid', 'm2')])
    store.setTabEvents('sess-idle-new', [makeLargeOutputEvent('sess-idle-new', 'n1'), makeLargeOutputEvent('sess-idle-new', 'n2')])
    store.setTabEvents('sess-active', [makeEvent('sess-active', 'a1')])

    // Large tool_output field must have been truncated in-place to MAX_RETAINED_EVENT_TEXT_CHARS + banner.
    const retainedMidPayload = (useChatStore.getState().tabEvents['sess-idle-mid']?.[0]?.data as { data?: { tool_output?: string } })?.data?.tool_output ?? ''
    expect(retainedMidPayload).toContain('[Truncated 5,000 chars from tool_output')
    expect(retainedMidPayload.length).toBeLessThan(bigText.length)

    // Trigger budget eviction with a tight char cap that fits only the newest idle session.
    const evictedByChars = store.evictInactiveSessionEvents(MAX_RETAINED_INACTIVE_SESSIONS, MAX_RETAINED_INACTIVE_EVENTS, 400_000)
    expect(evictedByChars).toBe(2)
    expect(useChatStore.getState().tabEvents['sess-idle-old']).toBeUndefined()
    expect(useChatStore.getState().tabEvents['sess-idle-mid']).toBeUndefined()
    expect(useChatStore.getState().tabEvents['sess-idle-new']).toHaveLength(2)
    expect(useChatStore.getState().tabEvents['sess-active']).toHaveLength(1)

    const memLogs = infoSpy.mock.calls
      .map(args => String(args[0] ?? ''))
      .filter(line => line.startsWith('[CHAT_STORE_MEM]'))
    expect(memLogs.some(line => line.includes('reason=chars') && line.includes('inactive_chars_before='))).toBe(true)

    // Verify event-count cap also evicts oldest idle session when below session count cap.
    store.setTabEvents('sess-idle-old', [makeEvent('sess-idle-old', 'e1'), makeEvent('sess-idle-old', 'e2'), makeEvent('sess-idle-old', 'e3')])
    const evictedByEvents = store.evictInactiveSessionEvents(MAX_RETAINED_INACTIVE_SESSIONS, 3, MAX_RETAINED_INACTIVE_TEXT_CHARS)
    expect(evictedByEvents).toBe(1)
    expect(useChatStore.getState().tabEvents['sess-idle-new']).toBeUndefined()
    expect(useChatStore.getState().tabEvents['sess-idle-old']).toHaveLength(3)
  })
})
