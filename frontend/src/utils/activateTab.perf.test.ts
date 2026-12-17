// @vitest-environment happy-dom
import React, { Profiler, act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { activateTab } from './activateTab'
import { openAgentTab } from './openAgentTab'
import { FrontendPerfCollector } from './frontendPerfCore'
import { createBufferedPersistStorage } from './bufferedPersistStorage'
import { GlobalHumanFeedbackPrompt } from '../components/GlobalHumanFeedbackPrompt'
import { useAppStore } from '../stores/useAppStore'
import { useLLMStore } from '../stores/useLLMStore'
import { useChatStore, type ChatTab } from '../stores/useChatStore'
import { useModeStore } from '../stores/useModeStore'
import { useWorkflowStore } from '../stores/useWorkflowStore'
import { closeTerminalConversation, useTerminalConversationSelection } from '../products/work/terminalConversationSelection'
import { useProjectDashboardPage } from '../products/work/projectDashboardOpen'

function makeTab(tabId: string, sessionId: string): ChatTab {
  return {
    tabId,
    name: tabId,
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
  }
}

describe('tab-switch overlay store guards (#8300)', () => {
  beforeEach(() => {
    useLLMStore.setState({ showLLMModal: false })
    useAppStore.setState({ showSchedulesOverview: false, adminPage: null, schedulesSearchQuery: '', schedulesSearchScope: '' })
    useModeStore.setState({ selectedModeCategory: 'multi-agent' })
    useWorkflowStore.setState({ showChatArea: true })
    useTerminalConversationSelection.setState({ selection: undefined })
    useProjectDashboardPage.setState({ page: null })
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('skips redundant Zustand notifications when overlays are already closed and logs [TAB_SWITCH_PERF]', () => {
    const tabA = makeTab('tab-a', 'sess-a')
    const tabB = makeTab('tab-b', 'sess-b')
    useChatStore.setState({
      activeTabId: tabA.tabId,
      chatTabs: { [tabA.tabId]: tabA, [tabB.tabId]: tabB },
      tabEvents: {},
    })

    const llmListener = vi.fn()
    const appListener = vi.fn()
    const termListener = vi.fn()
    const dashListener = vi.fn()
    const wfListener = vi.fn()
    const unsubs = [
      useLLMStore.subscribe(llmListener),
      useAppStore.subscribe(appListener),
      useTerminalConversationSelection.subscribe(termListener),
      useProjectDashboardPage.subscribe(dashListener),
      useWorkflowStore.subscribe(wfListener),
    ]
    const infoSpy = vi.spyOn(console, 'info').mockImplementation(() => {})

    try {
      closeTerminalConversation()
      useProjectDashboardPage.getState().close()
      useWorkflowStore.getState().setShowChatArea(true)
      expect(activateTab(tabB.tabId)).toBe(true)

      expect(llmListener).not.toHaveBeenCalled()
      expect(appListener).not.toHaveBeenCalled()
      expect(termListener).not.toHaveBeenCalled()
      expect(dashListener).not.toHaveBeenCalled()
      expect(wfListener).not.toHaveBeenCalled()
      expect(useChatStore.getState().activeTabId).toBe(tabB.tabId)

      const perfLogs = infoSpy.mock.calls
        .map(args => String(args[0] ?? ''))
        .filter(line => line.startsWith('[TAB_SWITCH_PERF]'))
      expect(perfLogs).toContain('[TAB_SWITCH_PERF] event=activate_tab skipped_overlay_writes=3 overlay_writes=0')
    } finally {
      unsubs.forEach(unsub => unsub())
    }
  })

  it('still closes open overlays and reports exact overlay_writes count', () => {
    const tabA = makeTab('tab-a', 'sess-a')
    const tabB = makeTab('tab-b', 'sess-b')
    useChatStore.setState({
      activeTabId: tabA.tabId,
      chatTabs: { [tabA.tabId]: tabA, [tabB.tabId]: tabB },
      tabEvents: {},
    })
    useLLMStore.setState({ showLLMModal: true })
    useAppStore.setState({ adminPage: 'users' })
    const infoSpy = vi.spyOn(console, 'info').mockImplementation(() => {})

    expect(activateTab(tabB.tabId)).toBe(true)
    expect(useLLMStore.getState().showLLMModal).toBe(false)
    expect(useAppStore.getState().adminPage).toBeNull()

    const perfLogs = infoSpy.mock.calls
      .map(args => String(args[0] ?? ''))
      .filter(line => line.startsWith('[TAB_SWITCH_PERF]'))
    expect(perfLogs).toContain('[TAB_SWITCH_PERF] event=activate_tab skipped_overlay_writes=1 overlay_writes=2')
  })

  it('defers JSON.stringify in createBufferedPersistStorage until debounced flush (#8300)', () => {
    vi.useFakeTimers()
    const backing = new Map<string, string>()
    const storage: Storage = {
      get length() { return backing.size },
      clear: () => backing.clear(),
      getItem: key => backing.get(key) ?? null,
      key: index => Array.from(backing.keys())[index] ?? null,
      removeItem: key => { backing.delete(key) },
      setItem: (key, value) => { backing.set(key, value) },
    }
    const stringifySpy = vi.spyOn(JSON, 'stringify')
    const buffered = createBufferedPersistStorage<{ activeTabId: string }>(storage, { delayMs: 250 })

    try {
      buffered.setItem('chat-storage', { state: { activeTabId: 'tab-a' }, version: 1 })
      buffered.setItem('chat-storage', { state: { activeTabId: 'tab-b' }, version: 1 })
      // Neither synchronous setItem call should serialize on the click path.
      expect(stringifySpy).not.toHaveBeenCalled()
      expect(backing.size).toBe(0)

      vi.advanceTimersByTime(250)
      expect(stringifySpy).toHaveBeenCalledTimes(1)
      expect(backing.get('chat-storage')).toContain('tab-b')
    } finally {
      buffered.dispose()
      vi.useRealTimers()
    }
  })

  it('logs [TAB_SWITCH_PERF] event=click_profile and skips GlobalHumanFeedbackPrompt re-renders on switchTab (#8300)', async () => {
    Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })
    const tabA = makeTab('tab-a', 'sess-a')
    const tabB = makeTab('tab-b', 'sess-b')
    useChatStore.setState({
      activeTabId: tabA.tabId,
      chatTabs: { [tabA.tabId]: tabA, [tabB.tabId]: tabB },
      tabEvents: {},
    })
    const infoSpy = vi.spyOn(console, 'info').mockImplementation(() => {})
    const renders: string[] = []
    const host = document.createElement('div')
    const root = createRoot(host)

    try {
      await act(async () => {
        root.render(
          React.createElement(
            Profiler,
            { id: 'feedback_prompt', onRender: (_id: string, phase: string) => { renders.push(phase) } },
            React.createElement(GlobalHumanFeedbackPrompt),
          ),
        )
      })
      renders.length = 0

      await act(async () => {
        expect(openAgentTab(tabB.tabId)).toBe(true)
      })
      // GlobalHumanFeedbackPrompt must not re-render on switchTab when no feedback request is pending.
      expect(renders).toEqual([])
      const profileLogs = infoSpy.mock.calls
        .map(args => String(args[0] ?? ''))
        .filter(line => line.includes('[TAB_SWITCH_PERF] event=click_profile'))
      expect(profileLogs).toHaveLength(1)
      expect(profileLogs[0]).toMatch(/overlay_ms=\d+\.\d push_state_ms=\d+\.\d activate_ms=\d+\.\d notify_ms=\d+\.\d handler_ms=\d+\.\d target_events=0/)
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('records post_flush_ms in tab_switch_profile collector records (#8300)', () => {
    const flushed: Array<Record<string, unknown>> = []
    const collector = new FrontendPerfCollector({
      flush: entries => flushed.push(...entries),
      getRoute: () => '/projects/demo',
      nowIso: () => '2026-12-17T04:00:00.000Z',
    })
    collector.recordTabSwitchProfile({
      overlayMs: 0.1,
      pushStateMs: 0.4,
      activateMs: 2.3,
      notifyMs: 0.1,
      handlerMs: 3.1,
      postFlushMs: 42.6,
      clickToRafMs: 58.2,
      targetEvents: 0,
    })
    collector.flush(false)
    expect(flushed).toHaveLength(1)
    expect(flushed[0]).toMatchObject({
      kind: 'tab_switch_profile',
      handler_ms: 3.1,
      post_flush_ms: 42.6,
      click_to_raf_ms: 58.2,
      target_events: 0,
    })
  })
})
