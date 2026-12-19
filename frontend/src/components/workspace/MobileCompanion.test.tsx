// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { ActiveSessionInfo, PollingEvent } from '../../services/api-types'
import type { ChatTab } from '../../stores/useChatStore'
import { useMobileChatVisibilityStore } from '../../stores/useMobileChatVisibilityStore'

const mocks = vi.hoisted(() => ({
  chatTabs: {} as Record<string, ChatTab>,
  tabEvents: {} as Record<string, PollingEvent[]>,
  activeSessionsCache: [] as ActiveSessionInfo[],
  crewAgentsState: { projectId: null as string | null, agents: [] as Array<{ tabId: string; name: string; ownerId?: string; sidebarHidden?: boolean; lastMessageAt?: string; sessionId?: string }> },
  getActiveSessions: vi.fn().mockResolvedValue([]),
  addToast: vi.fn(),
  getSessionEvents: vi.fn(),
  openAgentTab: vi.fn(() => true),
  openGlobalTab: vi.fn(() => true),
  openGlobalActivitySession: vi.fn().mockResolvedValue(undefined),
  sendWorkspacePaneMessageToChat: vi.fn().mockResolvedValue(undefined),
  teamState: { target: { project: "proj-1" }, view: undefined as undefined | { team?: { on?: boolean }; panel_kind?: string; agents?: Array<{ key: string; mine?: boolean; in_team?: boolean; chat_share?: string }> } },
  teamAgentRow: undefined as undefined | { key: string; mine?: boolean; in_team?: boolean; chat_share?: string },
  computerPlace: 'online' as 'online' | 'mac' | 'mac_off' | null,
  teammateIdentity: null as null | { name: string; person: string; online?: boolean; working?: boolean; canPairWrite?: boolean; pairViewOnly?: boolean; projectBuilderRead?: boolean },
}))

vi.mock('../../services/api', () => ({
  agentApi: {
    getSessionEvents: mocks.getSessionEvents,
    submitCodingAgentQuestion: vi.fn().mockResolvedValue({}),
    cancelCurrentTurn: vi.fn().mockResolvedValue({}),
  },
}))
vi.mock('../../services/notifications', () => ({
  browserTimezone: () => 'UTC',
  loadNotifySettings: vi.fn().mockResolvedValue({ devices: [], needs_me: true }),
  notifyDeviceId: () => 'dev-1',
  notifyDevicesChangedEvent: 'notify-devices-changed',
  notifyErrorToast: () => ['Error', 'error'] as const,
  notifyNeedsHomeScreen: () => false,
  NOTIFY_HOME_SCREEN_HINT: '',
  saveNotifyNeedsMe: vi.fn(),
  saveNotifyPrefs: vi.fn(),
  turnNotificationsOff: vi.fn(),
  turnNotificationsOn: vi.fn(),
  webPushSupported: () => false,
}))
vi.mock('../../stores/useChatStore', () => {
  const useChatStore = (selector: (s: unknown) => unknown) =>
    selector({
      chatTabs: mocks.chatTabs,
      tabEvents: mocks.tabEvents,
      activeSessionsCache: mocks.activeSessionsCache,
      getActiveSessions: mocks.getActiveSessions,
      addToast: mocks.addToast,
    })
  useChatStore.getState = () => ({
    chatTabs: mocks.chatTabs,
    tabEvents: mocks.tabEvents,
    activeSessionsCache: mocks.activeSessionsCache,
    getActiveSessions: mocks.getActiveSessions,
    addToast: mocks.addToast,
  })
  return { useChatStore }
})
vi.mock('../chat/AgentCard', () => ({
  PhoneAgentSlack: () => null,
  useCrewAgentsStore: () => mocks.crewAgentsState,
}))
// AgentPlaceMark reads machine colours. This fixture has no connected machines or live feed.
vi.mock('../../stores/useConnectedWorkStore', () => ({
  hasDesktopConnections: () => false,
  useConnectedWorkStore: (select: (state: { connections: never[] }) => unknown) => select({ connections: [] }),
}))

vi.mock('../../stores/useProductNavigationToolbarStore', () => ({
  useProductNavigationToolbarStore: {
    getState: () => ({ leadingTarget: null }),
    setState: vi.fn(),
  },
}))
vi.mock('../../hooks/useLiveRefetch', () => ({ useLiveRefetch: vi.fn() }))
vi.mock('../../utils/openAgentTab', () => ({ openAgentTab: mocks.openAgentTab }))
vi.mock('../../utils/globalProductNavigation', () => ({
  isWorkProductSession: () => true,
  openGlobalActivitySession: mocks.openGlobalActivitySession,
  openGlobalTab: mocks.openGlobalTab,
}))
vi.mock('../../utils/workspacePaneChat', () => ({
  sendWorkspacePaneMessageToChat: mocks.sendWorkspacePaneMessageToChat,
}))
vi.mock('../../products/work/ActivitySection', () => ({ NeedCard: () => null }))
vi.mock('../../products/work/YourComputerPanel', () => ({
  refreshCrewPlace: vi.fn(),
  useYourComputerSummary: () => mocks.computerPlace,
}))
vi.mock('../../products/work/TeammateChatIdentity', () => ({
  useTeammateChatIdentity: () => mocks.teammateIdentity,
}))
vi.mock('../../products/work/teamApi', () => ({
  teamRequest: vi.fn(),
  useTeamTab: () => mocks.teamState,
  useChatTeam: () => ({ state: {} }),
  teamAgentForTab: () => mocks.teamAgentRow,
}))
vi.mock('../../products/work/TeamBox', () => ({
  TeamBox: ({ agent, projectId, tabId }: { agent?: { key: string }; projectId: string; tabId: string }) =>
    <button data-testid="team-box" data-project={projectId} data-agent-key={agent?.key} data-tab={tabId} />,
}))
vi.mock('./TeamMonitor', () => ({ useTeamCrews: () => ({ sources: [] }) }))
vi.mock('../ui/MarkdownRenderer', () => ({
  MarkdownRenderer: ({ content }: { content: string }) => <div data-testid="markdown-body">{content}</div>,
}))
vi.mock('../../utils/chatIdentity', () => ({ getAccountScopedStorageKey: (base: string) => base }))

import { MobileCompanion, MobileWorkspaceHeader } from './MobileCompanion'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

afterEach(() => {
  mocks.chatTabs = {}
  mocks.tabEvents = {}
  mocks.activeSessionsCache = []
  mocks.crewAgentsState = { projectId: null, agents: [] }
  mocks.teamState = { target: { project: 'proj-1' }, view: undefined }
  mocks.teamAgentRow = undefined
  mocks.computerPlace = 'online'
  mocks.teammateIdentity = null
  vi.clearAllMocks()
  window.localStorage.clear()
  window.history.replaceState({}, '', '/')
})

describe('MobileCompanion Needs-you cards (#6387)', () => {
  it('loads the real turn message instead of a placeholder, removes Open chat buttons, and opens chat on card tap', async () => {
    window.history.replaceState({}, '', '/projects/proj-1?agent=agent-a&mobile_tab=needs')
    const nowIso = new Date(Date.now() - 60_000).toISOString()

    mocks.chatTabs = {
      'tab-a': {
        tabId: 'tab-a',
        name: 'Agent A',
        sessionId: 'sess-a',
        isStreaming: false,
        metadata: {
          agentProfileId: 'work',
          agentProfileProjectId: 'proj-1',
          agentProfileConversationKey: 'proj-1:chat:agent-a',
          agentProfileWorkspace: 'Crew/proj-1',
        },
        createdAt: 1,
        lastAccessedAt: 1,
      } as ChatTab,
      'tab-b': {
        tabId: 'tab-b',
        name: 'Agent B',
        sessionId: 'sess-b',
        isStreaming: false,
        metadata: {
          agentProfileId: 'work',
          agentProfileProjectId: 'proj-1',
          agentProfileConversationKey: 'proj-1:chat:agent-b',
          agentProfileWorkspace: 'Crew/proj-1',
        },
        createdAt: 1,
        lastAccessedAt: 1,
      } as ChatTab,
    }
    mocks.activeSessionsCache = [
      {
        session_id: 'sess-b',
        status: 'failed',
        display_status: 'idle',
        crew_project_id: 'proj-1',
        title: 'Agent B',
        last_activity: nowIso,
        last_line: '```',
      } as ActiveSessionInfo,
    ]
    const longReply = `${'Build passed with 0 errors. '.repeat(16)}Final summary line.`
    mocks.getSessionEvents.mockResolvedValue({
      events: [
        { id: 'u1', type: 'user_message', timestamp: nowIso, data: { data: { content: 'Check the build' } } },
        {
          id: 'a1',
          type: 'unified_completion',
          timestamp: nowIso,
          data: { data: { final_result: longReply } },
        },
      ],
    })

    const host = document.createElement('div')
    document.body.append(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <MobileCompanion
            projectId="proj-1"
            projectName="Demo Project"
            activeTabId="tab-a"
            activeSessionId="sess-a"
            chatOnly={false}
            chat={<div data-testid="chat-body">Chat</div>}
          />,
        )
      })
      // Allow the lazy preview fetch promise to resolve and re-render.
      await act(async () => {
        await Promise.resolve()
      })

      expect(mocks.getSessionEvents).toHaveBeenCalledWith('sess-b', undefined, {
        limit: 6,
        compactView: true,
        durableChat: true,
        workspacePath: 'Crew/proj-1',
      })
      expect(host.textContent).toContain('Check the build')
      expect(host.textContent).toContain('Final summary line.')
      expect(host.textContent).not.toContain('Show full response')
      expect(host.textContent).not.toContain('Finished turn. Tap to open chat.')
      expect(host.textContent).not.toContain('Open chat')
      expect(host.querySelector('[data-testid="mobile-agent-switcher-trigger"]')).toBeNull()
      expect(host.querySelector('[data-testid="mobile-header-identity"]')).not.toBeNull()

      // No separate Mark read button; swiping left marks the card read without opening chat.
      const markReadBtn = Array.from(host.querySelectorAll('button')).find(b => b.textContent?.includes('Mark read'))
      expect(markReadBtn).toBeUndefined()
      const unreadCard = host.querySelector('[data-testid="mobile-need-unread"]') as HTMLElement | null
      expect(unreadCard).toBeTruthy()
      const touchEvent = (type: string, clientX: number, clientY: number) => {
        const ev = new Event(type, { bubbles: true, cancelable: true })
        Object.defineProperty(ev, 'touches', { value: [{ clientX, clientY }] })
        return ev
      }
      await act(async () => {
        unreadCard!.dispatchEvent(touchEvent('touchstart', 240, 100))
        unreadCard!.dispatchEvent(touchEvent('touchmove', 130, 102))
        unreadCard!.dispatchEvent(new Event('touchend', { bubbles: true, cancelable: true }))
      })
      expect(host.querySelector('[data-testid="mobile-need-unread"]')).toBeNull()
      expect(mocks.openAgentTab).not.toHaveBeenCalled()
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })

  it('answers a next-step choice from the Inbox without leaving it, so the next card is in reach', async () => {
    window.history.replaceState({}, '', '/projects/proj-1?mobile_tab=needs')
    mocks.chatTabs = {
      'tab-a': {
        tabId: 'tab-a',
        name: 'Agent A',
        sessionId: 'sess-a',
        isStreaming: false,
        metadata: { agentProfileId: 'work', agentProfileProjectId: 'proj-1', agentProfileConversationKey: 'proj-1:chat:agent-a' },
        createdAt: 1,
        lastAccessedAt: 1,
      } as ChatTab,
    }
    mocks.activeSessionsCache = [
      {
        session_id: 'sess-a',
        status: 'completed',
        display_status: 'idle',
        crew_project_id: 'proj-1',
        title: 'Agent A',
        last_activity: new Date().toISOString(),
        runtime_state: { waiting_for_user: true, next_card_waiting: true, next_card: { event_id: 'ev-1', question: 'What next?', options: [{ text: 'Ship it' }, { text: 'Wait' }] } },
      } as unknown as ActiveSessionInfo,
    ]
    // The real openAgentTab announces the opened chat; the Inbox must not follow it while answering.
    mocks.openAgentTab.mockImplementation(() => window.dispatchEvent(new Event('agentworks:open-agent-chat')))

    const host = document.createElement('div')
    document.body.append(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <MobileCompanion projectId="proj-1" projectName="Demo Project" activeTabId="tab-a" activeSessionId="sess-a" chatOnly={false} chat={<div data-testid="chat-body">Chat</div>} />,
        )
      })
      const option = Array.from(host.querySelectorAll('[data-testid="mobile-needs-tab"] button')).find(b => b.textContent?.includes('Ship it')) as HTMLButtonElement | undefined
      expect(option).toBeTruthy()
      await act(async () => {
        option!.click()
      })
      expect(mocks.sendWorkspacePaneMessageToChat).toHaveBeenCalledWith({ tabId: 'tab-a', message: 'Ship it' })
      expect(host.querySelector('[data-testid="mobile-needs-tab"]')).not.toBeNull()
      expect(host.querySelector('[data-testid="mobile-chat-back-button"]')).toBeNull()
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })

  it('tapping an unread card box opens that exact chat via openAgentTab', async () => {
    window.history.replaceState({}, '', '/projects/proj-1?agent=agent-a&mobile_tab=needs')
    const nowIso = new Date(Date.now() - 60_000).toISOString()

    mocks.chatTabs = {
      'tab-b': {
        tabId: 'tab-b',
        name: 'Agent B',
        sessionId: 'sess-b',
        isStreaming: false,
        metadata: {
          agentProfileId: 'work',
          agentProfileProjectId: 'proj-1',
          agentProfileConversationKey: 'proj-1:chat:agent-b',
        },
        createdAt: 1,
        lastAccessedAt: 1,
      } as ChatTab,
    }
    mocks.tabEvents = {
      'sess-b': [
        { id: 'u1', type: 'user_message', timestamp: nowIso, data: { data: { content: 'Ship it' } } },
        { id: 'a1', type: 'unified_completion', timestamp: nowIso, data: { data: { final_result: 'Shipped v2.' } } },
      ],
    }
    mocks.activeSessionsCache = [
      {
        session_id: 'sess-b',
        status: 'failed',
        display_status: 'idle',
        crew_project_id: 'proj-1',
        title: 'Agent B',
        last_activity: nowIso,
      } as ActiveSessionInfo,
    ]

    const host = document.createElement('div')
    document.body.append(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <MobileCompanion
            projectId="proj-1"
            projectName="Demo Project"
            activeTabId="tab-a"
            activeSessionId="sess-a"
            chatOnly={false}
            chat={<div data-testid="chat-body">Chat</div>}
          />,
        )
      })

      const card = host.querySelector('[data-testid="mobile-need-unread"]') as HTMLElement | null
      expect(card).toBeTruthy()
      await act(async () => {
        card!.click()
      })
      expect(mocks.openAgentTab).toHaveBeenCalledWith('tab-b')
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })

  it('keeps normal completed replies out of Needs you and shows them in Recent agents (3h) (#6428)', async () => {
    window.history.replaceState({}, '', '/projects/proj-1?agent=agent-a&mobile_tab=needs')
    const nowIso = new Date(Date.now() - 60_000).toISOString()

    mocks.chatTabs = {
      'tab-done': {
        tabId: 'tab-done',
        name: 'Developer features',
        sessionId: 'sess-done',
        isStreaming: false,
        metadata: {
          agentProfileId: 'work',
          agentProfileProjectId: 'proj-1',
          agentProfileConversationKey: 'proj-1:chat:dev-features',
        },
        createdAt: 1,
        lastAccessedAt: 1,
      } as ChatTab,
    }
    mocks.tabEvents = {
      'sess-done': [
        { id: 'u1', type: 'user_message', timestamp: nowIso, data: { data: { content: 'Check PR' } } },
        { id: 'a1', type: 'unified_completion', timestamp: nowIso, data: { data: { final_result: 'Merged cleanly.' } } },
      ],
    }
    mocks.activeSessionsCache = [
      {
        session_id: 'sess-done',
        status: 'completed',
        display_status: 'idle',
        crew_project_id: 'proj-1',
        title: 'Developer features',
        last_activity: nowIso,
      } as ActiveSessionInfo,
    ]

    const host = document.createElement('div')
    document.body.append(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <MobileCompanion
            projectId="proj-1"
            projectName="Demo Project"
            activeTabId="tab-a"
            activeSessionId="sess-a"
            chatOnly={false}
            chat={<div data-testid="chat-body">Chat</div>}
          />,
        )
      })

      expect(host.querySelector('[data-testid="mobile-need-unread"]')).toBeNull()
      expect(host.textContent).not.toContain('New reply')
      const recentSection = host.querySelector('[data-testid="mobile-recent-agents"]')
      expect(recentSection?.textContent).toContain('Developer features')
      expect(recentSection?.textContent).toContain('Merged cleanly.')
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })

  it('shows Recent agents (last 3h) below Needs you and opens the tapped agent (#6397)', async () => {
    window.history.replaceState({}, '', '/projects/proj-1?agent=agent-a&mobile_tab=needs')
    const oneHourAgo = new Date(Date.now() - 60 * 60_000).toISOString()
    const sixHoursAgo = new Date(Date.now() - 6 * 3600_000).toISOString()

    mocks.chatTabs = {
      'tab-recent': {
        tabId: 'tab-recent',
        name: 'Recent Builder',
        sessionId: 'sess-recent',
        isStreaming: false,
        metadata: {
          agentProfileId: 'work',
          agentProfileProjectId: 'proj-1',
          agentProfileConversationKey: 'proj-1:chat:recent',
        },
        createdAt: 1,
        lastAccessedAt: 1,
      } as ChatTab,
      'tab-old': {
        tabId: 'tab-old',
        name: 'Older Builder',
        sessionId: 'sess-old',
        isStreaming: false,
        metadata: {
          agentProfileId: 'work',
          agentProfileProjectId: 'proj-1',
          agentProfileConversationKey: 'proj-1:chat:old',
        },
        createdAt: 1,
        lastAccessedAt: 1,
      } as ChatTab,
    }
    mocks.crewAgentsState = {
      projectId: 'proj-1',
      agents: [
        { tabId: 'tab-recent', name: 'Recent Builder', lastMessageAt: oneHourAgo, sessionId: 'sess-recent' },
        { tabId: 'tab-old', name: 'Older Builder', lastMessageAt: sixHoursAgo, sessionId: 'sess-old' },
      ],
    }
    mocks.activeSessionsCache = [
      {
        session_id: 'sess-recent',
        status: 'completed',
        display_status: 'idle',
        crew_project_id: 'proj-1',
        title: 'Recent Builder',
        last_activity: oneHourAgo,
        last_line: 'Finished **`agy fixes`** on [#6403](https://example.com/issues/6403).',
      } as ActiveSessionInfo,
    ]
    mocks.tabEvents = {
      'sess-recent': [
        { id: 'u-recent', type: 'user_message', timestamp: oneHourAgo, data: { data: { content: 'Run check' } } } as PollingEvent,
        {
          id: 'a-recent',
          type: 'unified_completion',
          timestamp: oneHourAgo,
          data: { data: { final_result: 'Finished **`agy fixes`** on [#6403](https://example.com/issues/6403).' } },
        } as PollingEvent,
      ],
    }
    mocks.getSessionEvents.mockResolvedValue({ events: [] })

    const host = document.createElement('div')
    document.body.append(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <MobileCompanion
            projectId="proj-1"
            projectName="Demo Project"
            activeTabId="tab-a"
            activeSessionId="sess-a"
            chatOnly={false}
            chat={<div data-testid="chat-body">Chat</div>}
          />,
        )
      })

      const section = host.querySelector('[data-testid="mobile-recent-agents"]')
      expect(section).toBeTruthy()
      expect(section!.textContent).toContain('Recent agents · 3h (1)')
      expect(section!.textContent).toContain('Recent Builder')
      expect(section!.textContent).toContain('Finished agy fixes on #6403.')
      expect(section!.textContent).not.toContain('**')
      expect(section!.textContent).not.toContain('1 turn')
      expect(section!.textContent).not.toContain('Mac')
      expect(section!.querySelector('[aria-label="Recent"]')).toBeNull()
      expect(section!.textContent).not.toContain('Older Builder')

      const rowBtn = Array.from(section!.querySelectorAll('button')).find(b => b.textContent?.includes('Recent Builder'))
      expect(rowBtn).toBeTruthy()
      await act(async () => {
        rowBtn!.click()
      })
      expect(mocks.openAgentTab).toHaveBeenCalledWith('tab-recent')
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })

  it('renders clean MobileWorkspaceHeader with full project title and Back to chat action (#6438)', async () => {
    const onBack = vi.fn()
    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(<MobileWorkspaceHeader projectName="Demo Project" onBack={onBack} />)
      })

      const header = host.querySelector('[data-testid="mobile-workspace-header"]')
      expect(header).toBeTruthy()
      expect(header!.textContent).toContain('Demo Project')
      expect(header!.textContent).toContain('Project settings')

      const backBtn = host.querySelector('[data-testid="mobile-workspace-back-button"]') as HTMLButtonElement | null
      expect(backBtn).toBeTruthy()
      await act(async () => {
        backBtn!.click()
      })
      expect(onBack).toHaveBeenCalledTimes(1)
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })

  it('routes the phone Team menu to the active agent (#6909)', async () => {
    window.history.replaceState({}, '', '/projects/proj-1?agent=agent-a&mobile_tab=chat')
    mocks.chatTabs = {
      'tab-a': {
        tabId: 'tab-a',
        name: 'Mobile Builder',
        sessionId: 'sess-a',
        isStreaming: false,
        metadata: {
          agentProfileId: 'work',
          agentProfileProjectId: 'proj-1',
          agentProfileConversationKey: 'proj-1:chat:agent-a',
          agentProfileTabCanWrite: true,
        },
      } as ChatTab,
    }
    mocks.teamState = { target: { project: 'proj-1' }, view: { team: { on: true } } }
    mocks.teamAgentRow = { key: 'agent-a', mine: true, in_team: true }

    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <MobileCompanion
            projectId="proj-1"
            projectName="Demo Project"
            activeTabId="tab-a"
            activeSessionId="sess-a"
            chatOnly={false}
            chat={<div data-testid="chat-slot">Chat</div>}
          />,
        )
      })

      const menu = host.querySelector('[data-testid="team-box"]')
      expect(menu?.getAttribute('data-tab')).toBe('tab-a')
      expect(menu?.closest('[data-testid="mobile-header-identity"]')).toBeTruthy()
      expect(menu?.getAttribute('data-project')).toBe('proj-1')
      expect(menu?.getAttribute('data-agent-key')).toBe('agent-a')
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })

  it('hides phone agent access when viewing a read-only teammate chat (#6909)', async () => {
    window.history.replaceState({}, '', '/projects/proj-1?agent=agent-b&mobile_tab=chat')
    mocks.chatTabs = {
      'tab-b': {
        tabId: 'tab-b',
        name: 'Teammate Agent',
        sessionId: 'sess-b',
        isStreaming: false,
        metadata: {
          agentProfileId: 'work',
          agentProfileProjectId: 'proj-1',
          agentProfileConversationKey: 'proj-1:chat:agent-b',
          isViewOnly: true,
        },
      } as ChatTab,
    }
    mocks.teamState = { target: { project: 'proj-1' }, view: { team: { on: true } } }
    mocks.teamAgentRow = { key: 'agent-b', mine: true, in_team: true }

    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <MobileCompanion
            projectId="proj-1"
            projectName="Demo Project"
            activeTabId="tab-b"
            activeSessionId="sess-b"
            chatOnly={false}
            chat={<div data-testid="chat-slot">Chat</div>}
          />,
        )
      })

      expect(host.querySelector('[data-testid="chat-invite"]')).toBeNull()
      expect(host.querySelector('[data-testid="team-box"]')).toBeNull()
      expect(host.querySelector('[data-testid="mobile-header-share-button"]')).toBeNull()
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })

  it('shows one Inbox with every chat on it, opens a chat full screen, and ← returns to the Inbox', async () => {
    window.history.replaceState({}, '', '/projects/proj-1?agent=agent-a&mobile_tab=needs')
    mocks.chatTabs = {
      'tab-a': {
        tabId: 'tab-a',
        name: 'API Helper',
        sessionId: 'sess-a',
        isStreaming: false,
        metadata: {
          agentProfileId: 'work',
          agentProfileProjectId: 'proj-1',
          agentProfileConversationKey: 'proj-1:chat:agent-a',
        },
        createdAt: 1,
        lastAccessedAt: 1,
      } as ChatTab,
      'tab-b': {
        tabId: 'tab-b',
        name: 'Docs Writer',
        sessionId: 'sess-b',
        isStreaming: false,
        metadata: {
          agentProfileId: 'work',
          agentProfileProjectId: 'proj-1',
          agentProfileConversationKey: 'proj-1:chat:agent-b',
        },
        createdAt: 2,
        lastAccessedAt: 2,
      } as ChatTab,
    }

    const host = document.createElement('div')
    document.body.append(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <MobileCompanion
            projectId="proj-1"
            projectName="Billing API"
            activeTabId="tab-a"
            activeSessionId="sess-a"
            chatOnly={false}
            chat={<div data-testid="chat-slot">Chat</div>}
          />,
        )
      })

      // One home, the Inbox: no bottom tab bar, and every chat is listed on it, grouped under its project.
      expect(host.querySelector('[data-testid="mobile-companion-nav"]')).toBeNull()
      const chatsView = host.querySelector('[data-testid="mobile-needs-tab"] [data-testid="mobile-all-chats"]')
      expect(chatsView).toBeTruthy()
      expect(chatsView!.textContent).toContain('Billing API')
      expect(chatsView!.textContent).toContain('API Helper')
      expect(chatsView!.textContent).toContain('Docs Writer')

      // Tapping an agent opens it full screen
      const agentBtn = Array.from(chatsView!.querySelectorAll('button')).find(b => b.textContent?.includes('Docs Writer'))
      expect(agentBtn).toBeTruthy()
      await act(async () => {
        agentBtn!.click()
      })
      expect(host.querySelector('[data-testid="mobile-needs-tab"]')).toBeNull()
      expect(host.querySelector('[data-testid="mobile-more-button"]')).not.toBeNull()

      // Tapping ← Back returns to the Inbox
      const backBtn = host.querySelector('[data-testid="mobile-chat-back-button"]') as HTMLButtonElement | null
      expect(backBtn).toBeTruthy()
      await act(async () => {
        backBtn!.click()
      })
      expect(host.querySelector('[data-testid="mobile-all-chats"]')).not.toBeNull()
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })

  it('opens More actions sheet and renders native pill switches in Phone alerts (#7392)', async () => {
    window.history.replaceState({}, '', '/projects/proj-1?agent=agent-a&mobile_tab=chat')
    mocks.chatTabs = {
      'tab-a': {
        tabId: 'tab-a',
        name: 'API Helper',
        sessionId: 'sess-a',
        isStreaming: false,
        metadata: {
          agentProfileId: 'work',
          agentProfileProjectId: 'proj-1',
          agentProfileConversationKey: 'proj-1:chat:agent-a',
        },
        createdAt: 1,
        lastAccessedAt: 1,
      } as ChatTab,
    }

    const host = document.createElement('div')
    document.body.append(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <MobileCompanion
            projectId="proj-1"
            projectName="Billing API"
            activeTabId="tab-a"
            activeSessionId="sess-a"
            chatOnly={false}
            chat={<div data-testid="chat-slot">Chat</div>}
          />,
        )
      })

      await act(async () => {
        await Promise.resolve()
      })

      const moreBtn = host.querySelector('[data-testid="mobile-more-button"]') as HTMLButtonElement | null
      expect(moreBtn).toBeTruthy()
      await act(async () => {
        moreBtn!.click()
      })

      const alertsRow = host.querySelector('[data-testid="mobile-more-alerts-row"]') as HTMLButtonElement | null
      expect(alertsRow).toBeTruthy()
      await act(async () => {
        alertsRow!.click()
      })

      // Phone alerts sheet uses native role="switch" controls instead of raw checkboxes
      expect(host.querySelector('input[type="checkbox"]')).toBeNull()
      expect(host.querySelectorAll('[role="switch"]').length).toBeGreaterThanOrEqual(2)
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })

  it('returns to the Inbox on Back even when openAgentTab dispatches the real open-agent-chat event synchronously', async () => {
    window.history.replaceState({}, '', '/projects/proj-1?mobile_tab=needs')
    mocks.chatTabs = {
      'tab-a': {
        tabId: 'tab-a',
        name: 'API Helper',
        sessionId: 'sess-a',
        isStreaming: false,
        metadata: {
          agentProfileId: 'work',
          agentProfileProjectId: 'proj-1',
          agentProfileConversationKey: 'proj-1:chat:agent-a',
        },
        createdAt: 1,
        lastAccessedAt: 1,
      } as ChatTab,
    }
    mocks.activeSessionsCache = [
      {
        session_id: 'sess-a',
        status: 'completed',
        title: 'API Helper',
        workspace_path: 'Crew/proj-1',
        last_activity: new Date().toISOString(),
      } as ActiveSessionInfo,
    ]
    mocks.openAgentTab.mockImplementationOnce(() => {
      window.dispatchEvent(new Event('agentworks:open-agent-chat'))
      return true
    })

    const host = document.createElement('div')
    document.body.append(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <MobileCompanion
            projectId="proj-1"
            projectName="Billing API"
            activeTabId="tab-a"
            activeSessionId="sess-a"
            chatOnly={false}
            chat={<div data-testid="chat-slot">Chat</div>}
          />,
        )
      })

      // Starts on Needs you: mobile chat visibility store reports hidden chat.
      expect(useMobileChatVisibilityStore.getState()).toMatchObject({ mounted: true, tab: 'needs' })

      // Tap the chat row in the Inbox's chat list (which triggers real agentworks:open-agent-chat synchronously).
      const rowBtn = Array.from(host.querySelectorAll('[data-testid="mobile-all-chats"] button')).find(btn =>
        btn.textContent?.includes('API Helper'),
      ) as HTMLButtonElement | undefined
      expect(rowBtn).toBeTruthy()
      await act(async () => {
        rowBtn!.click()
      })

      expect(host.querySelector('[data-testid="mobile-all-chats"]')).toBeNull()
      expect(host.querySelector('[data-testid="mobile-chat-back-button"]')).toBeTruthy()
      expect(useMobileChatVisibilityStore.getState()).toMatchObject({ mounted: true, tab: 'chat' })

      // Back returns to the Inbox.
      const backBtn = host.querySelector('[data-testid="mobile-chat-back-button"]') as HTMLButtonElement
      await act(async () => {
        backBtn.click()
      })
      expect(host.querySelector('[data-testid="mobile-needs-tab"]')).toBeTruthy()
      expect(useMobileChatVisibilityStore.getState()).toMatchObject({ mounted: true, tab: 'needs' })
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
    expect(useMobileChatVisibilityStore.getState()).toMatchObject({ mounted: false, tab: null })
  })

  it('labels Back as Inbox when opened from Chat and responds to agentworks:open-mobile-tab (#7442)', async () => {
    window.history.replaceState({}, '', '/projects/proj-1?agent=agent-a&mobile_tab=chat')
    mocks.chatTabs = {
      'tab-a': {
        tabId: 'tab-a',
        name: 'API Helper',
        sessionId: 'sess-a',
        isStreaming: false,
        metadata: {
          agentProfileId: 'work',
          agentProfileProjectId: 'proj-1',
          agentProfileConversationKey: 'proj-1:chat:agent-a',
        },
        createdAt: 1,
        lastAccessedAt: 1,
      } as ChatTab,
    }
    mocks.activeSessionsCache = []

    const host = document.createElement('div')
    document.body.append(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <MobileCompanion
            projectId="proj-1"
            projectName="Billing API"
            activeTabId="tab-a"
            activeSessionId="sess-a"
            chatOnly={false}
            chat={<div data-testid="chat-slot">Chat</div>}
          />,
        )
      })

      const backBtn = host.querySelector('[data-testid="mobile-chat-back-button"]') as HTMLButtonElement | null
      expect(backBtn).toBeTruthy()
      expect(backBtn!.getAttribute('aria-label')).toBe('Back to Inbox')

      // Custom event from the mobile drawer jumps directly to Needs you.
      await act(async () => {
        window.dispatchEvent(new CustomEvent('agentworks:open-mobile-tab', { detail: { tab: 'needs' } }))
      })
      expect(host.querySelector('[data-testid="mobile-needs-tab"]')).toBeTruthy()
      expect(useMobileChatVisibilityStore.getState()).toMatchObject({ mounted: true, tab: 'needs' })
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })

  it('shows teammate status and live pulsing dot instead of viewer Mac off on paired chats (#7452)', async () => {
    window.history.replaceState({}, '', '/projects/proj-1?agent=agent-pair&mobile_tab=chat')
    mocks.computerPlace = 'mac_off'
    mocks.teammateIdentity = {
      name: 'agentbridge',
      person: 'Alex',
      online: true,
      working: true,
      canPairWrite: true,
    }
    mocks.chatTabs = {
      'tab-pair': {
        tabId: 'tab-pair',
        name: 'agentbridge',
        sessionId: 'sess-pair',
        isStreaming: false,
        metadata: {
          agentProfileId: 'work',
          agentProfileProjectId: 'proj-1',
          agentProfileConversationKey: 'proj-1:team:agent-pair',
          agentProfileTabCanWrite: false,
        },
        createdAt: 1,
        lastAccessedAt: 1,
      } as ChatTab,
    }

    const host = document.createElement('div')
    document.body.append(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <MobileCompanion
            projectId="proj-1"
            projectName="Billing API"
            activeTabId="tab-pair"
            activeSessionId="sess-pair"
            chatOnly={false}
            chat={<div data-testid="chat-slot">Chat</div>}
          />,
        )
      })

      const identity = host.querySelector('[data-testid="mobile-header-identity"]')
      expect(identity?.textContent).toContain('agentbridge')
      expect(identity?.textContent).toContain('Alex')
      expect(identity?.textContent).toContain('Working')
      expect(identity?.textContent).not.toContain('Mac off')
      expect(identity?.querySelector('.bg-emerald-500')).toBeTruthy()
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })

  it('does not show Mac off when viewing an online 24/7 chat tab inside a Mac project (#8958)', async () => {
    window.history.replaceState({}, '', '/projects/proj-1?mobile_tab=chat')
    mocks.computerPlace = 'mac_off'
    mocks.teammateIdentity = null
    mocks.chatTabs = {
      'tab-online': {
        tabId: 'tab-online',
        name: 'Remember Mango',
        sessionId: 'product-online-session-1',
        isStreaming: false,
        metadata: {
          agentProfileId: 'work',
          agentProfileProjectId: 'proj-1',
          agentProfileConversationKey: 'online-mine-1:chat:22300ce8',
          agentProfileOnlineProject: { id: 'online-mine-1', name: 'Demo · Just me', connection: '', space: 'mine' },
        },
        createdAt: 1,
        lastAccessedAt: 1,
      } as ChatTab,
    }
    const host = document.createElement('div')
    document.body.append(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <MobileCompanion
            projectId="proj-1"
            projectName="Demo"
            activeTabId="tab-online"
            activeSessionId="product-online-session-1"
            chatOnly={false}
            isOnlineChat={true}
            chat={<div data-testid="chat-slot">Chat</div>}
          />,
        )
      })
      const header = host.querySelector('header')
      expect(header?.textContent).not.toContain('Mac off')
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })

  it('shows View only in the mobile header for invited View-only pairing chats (#8510)', async () => {
    window.history.replaceState({}, '', '/projects/proj-1?agent=agent-view&mobile_tab=chat')
    mocks.teammateIdentity = {
      name: 'Release notes',
      person: 'Owner',
      online: true,
      working: false,
      canPairWrite: false,
      pairViewOnly: true,
    }
    mocks.chatTabs = {
      'tab-view': {
        tabId: 'tab-view',
        name: 'Release notes',
        sessionId: 'sess-view',
        isStreaming: false,
        metadata: {
          agentProfileId: 'work',
          agentProfileProjectId: 'proj-1',
          agentProfileConversationKey: 'proj-1:team:agent-view',
          agentProfileTabCanWrite: false,
        },
        createdAt: 1,
        lastAccessedAt: 1,
      } as ChatTab,
    }

    const host = document.createElement('div')
    document.body.append(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <MobileCompanion
            projectId="proj-1"
            projectName="Billing API"
            activeTabId="tab-view"
            activeSessionId="sess-view"
            chatOnly={false}
            chat={<div data-testid="chat-slot">Chat</div>}
          />,
        )
      })
      const identity = host.querySelector('[data-testid="mobile-header-identity"]')
      expect(identity?.textContent).toContain('Release notes')
      expect(identity?.textContent).toContain('Owner')
      expect(identity?.textContent).toContain('View only')
      expect(identity?.textContent).not.toContain('Paired')

      mocks.teammateIdentity = { ...mocks.teammateIdentity, working: true }
      await act(async () => {
        root.render(
          <MobileCompanion
            projectId="proj-1"
            projectName="Billing API"
            activeTabId="tab-view"
            activeSessionId="sess-view"
            chatOnly={false}
            chat={<div data-testid="chat-slot">Chat</div>}
          />,
        )
      })
      expect(host.querySelector('[data-testid="mobile-header-identity"]')?.textContent).toContain('Working · View only')
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })
})
