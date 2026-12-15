// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { activateTab } from './activateTab'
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
})
