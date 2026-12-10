// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { closeWorkspaceChatTab } from './closeWorkspaceChatTab'
import { useChatStore, type ChatTab } from '../stores/useChatStore'
import { agentApi } from '../services/api'
import * as removalDialog from '../components/chat/AgentRemovalDialog'

function makeEmptySideTab(overrides: Partial<ChatTab> = {}): ChatTab {
  return {
    tabId: 'tab-empty',
    name: 'New chat',
    sessionId: 'sess-empty',
    isStreaming: false,
    isCompleted: false,
    hasRunningBgAgents: false,
    isSyntheticTurn: false,
    canSteer: false,
    hideToolCalls: false,
    viewMode: 'formatted',
    config: {} as ChatTab['config'],
    createdAt: 1,
    lastViewedEventCount: 0,
    lastViewedEventCounts: { micro: 0 },
    metadata: {
      mode: 'multi-agent',
      agentProfileId: 'work',
      agentProfileProjectId: 'proj-1',
      agentProfileConversationKey: 'proj-1:chat:empty',
      agentProfileTabCanWrite: true,
    },
    ...overrides,
  }
}

afterEach(() => {
  vi.restoreAllMocks()
  useChatStore.setState({ chatTabs: {}, tabEvents: {}, activeTabId: null })
})

describe('closeWorkspaceChatTab silentIfEmpty', () => {
  it('closes a 0-message placeholder chat without opening the Remove confirmation dialog when there are no linked dependencies', async () => {
    const tab = makeEmptySideTab()
    const closeTab = vi.fn(async () => {})
    useChatStore.setState({
      chatTabs: { [tab.tabId]: tab },
      tabEvents: {},
      activeTabId: 'other-tab',
      closeTab,
    })
    const preview = vi.spyOn(agentApi, 'previewAgentRemoval').mockResolvedValue({
      confirmation: 'tok-123',
      dependencies: [],
      destinations: [],
      effects: [],
    })
    const closeSide = vi.spyOn(agentApi, 'closeAgentProfileSideChat').mockResolvedValue(undefined)
    const prompt = vi.spyOn(removalDialog, 'requestAgentRemoval')

    await closeWorkspaceChatTab(tab.tabId, 'canonical', { silentIfEmpty: true })

    expect(preview).toHaveBeenCalledWith('work', 'proj-1:chat:empty', tab.sessionId)
    expect(prompt).not.toHaveBeenCalled()
    expect(closeSide).toHaveBeenCalledWith('work', 'proj-1:chat:empty', 'tok-123', {}, tab.sessionId)
    expect(closeTab).toHaveBeenCalledWith(tab.tabId, false)
  })

  it('still prompts for confirmation when silentIfEmpty is set but the chat already has messages', async () => {
    const tab = makeEmptySideTab()
    useChatStore.setState({
      chatTabs: { [tab.tabId]: tab },
      tabEvents: { [tab.sessionId!]: [{ id: 'ev-1', type: 'user_message' }] as never },
      activeTabId: 'other-tab',
    })
    const preview = vi.spyOn(agentApi, 'previewAgentRemoval')
    const closeSide = vi.spyOn(agentApi, 'closeAgentProfileSideChat').mockResolvedValue(undefined)
    const prompt = vi.spyOn(removalDialog, 'requestAgentRemoval').mockResolvedValue(null)

    await closeWorkspaceChatTab(tab.tabId, 'canonical', { silentIfEmpty: true })

    expect(preview).not.toHaveBeenCalled()
    expect(prompt).toHaveBeenCalledWith(tab)
    expect(closeSide).not.toHaveBeenCalled()
  })

  it('falls back to the confirmation dialog when preview reports linked dependencies', async () => {
    const tab = makeEmptySideTab()
    useChatStore.setState({
      chatTabs: { [tab.tabId]: tab },
      tabEvents: {},
      activeTabId: 'other-tab',
    })
    vi.spyOn(agentApi, 'previewAgentRemoval').mockResolvedValue({
      confirmation: 'tok-dep',
      dependencies: [{ id: 'sched-1', kind: 'schedule', name: 'Daily check', can_reassign: true }],
      destinations: [],
      effects: [],
    })
    const closeSide = vi.spyOn(agentApi, 'closeAgentProfileSideChat').mockResolvedValue(undefined)
    const prompt = vi.spyOn(removalDialog, 'requestAgentRemoval').mockResolvedValue(null)

    await closeWorkspaceChatTab(tab.tabId, 'canonical', { silentIfEmpty: true })

    expect(prompt).toHaveBeenCalledWith(tab)
    expect(closeSide).not.toHaveBeenCalled()
  })

  it('always prompts for confirmation on ordinary manual removal', async () => {
    const tab = makeEmptySideTab()
    useChatStore.setState({
      chatTabs: { [tab.tabId]: tab },
      tabEvents: {},
      activeTabId: 'other-tab',
    })
    const prompt = vi.spyOn(removalDialog, 'requestAgentRemoval').mockResolvedValue(null)
    const closeSide = vi.spyOn(agentApi, 'closeAgentProfileSideChat').mockResolvedValue(undefined)

    await closeWorkspaceChatTab(tab.tabId, 'canonical')

    expect(prompt).toHaveBeenCalledWith(tab)
    expect(closeSide).not.toHaveBeenCalled()
  })
})
