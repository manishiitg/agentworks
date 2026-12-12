// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { ActiveSessionInfo, PollingEvent } from '../../services/api-types'
import type { ChatTab } from '../../stores/useChatStore'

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
  teamState: { view: undefined as undefined | { team?: { on?: boolean }; shared_in?: unknown; agents?: Array<{ key: string; mine?: boolean; in_team?: boolean; chat_share?: string }> } },
  teamAgentRow: undefined as undefined | { key: string; mine?: boolean; in_team?: boolean; chat_share?: string },
}))

vi.mock('../../services/api', () => ({
  agentApi: {
    getSessionEvents: mocks.getSessionEvents,
    submitCodingAgentQuestion: vi.fn().mockResolvedValue({}),
    cancelCurrentTurn: vi.fn().mockResolvedValue({}),
  },
}))
vi.mock('../../services/notifications', () => ({
  loadNotifySettings: vi.fn().mockResolvedValue({ devices: [], needs_me: true }),
  notifyDeviceId: () => 'dev-1',
  notifyDevicesChangedEvent: 'notify-devices-changed',
  notifyErrorToast: () => ['Error', 'error'] as const,
  notifyNeedsHomeScreen: () => false,
  NOTIFY_HOME_SCREEN_HINT: '',
  saveNotifyNeedsMe: vi.fn(),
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
  useYourComputerSummary: () => 'online',
}))
vi.mock('../../products/work/teamApi', () => ({
  teamRequest: vi.fn(),
  useTeamTab: () => mocks.teamState,
  teamAgentForTab: () => mocks.teamAgentRow,
}))
// The chat invitation flow has its own phone test. Keep its account services out of the header fixture.
vi.mock('../../products/work/PairButton', () => ({ ChatShareButton: () => <button data-testid="chat-invite" /> }))
vi.mock('../../products/work/ShareCrew', () => ({
  HeaderAgentSharing: ({ projectId, agentKey, defaultOpen, bare }: { projectId: string; agentKey: string; defaultOpen?: boolean; bare?: boolean }) => (
    <div data-testid="header-agent-sharing-mock" data-project={projectId} data-agent-key={agentKey} data-open={String(Boolean(defaultOpen))} data-bare={String(Boolean(bare))}>
      Sharing card for {agentKey}
    </div>
  ),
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
  mocks.teamState = { view: undefined }
  mocks.teamAgentRow = undefined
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

  it('opens agent sharing from the phone header name in a bottom sheet (#6909)', async () => {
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
    mocks.teamState = { view: { team: { on: true } } }
    mocks.teamAgentRow = { key: 'agent-a', mine: true, in_team: true, chat_share: 'summaries' }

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

      const shareBtn = host.querySelector('[data-testid="mobile-header-share-button"]') as HTMLButtonElement | null
      expect(host.querySelector('[data-testid="chat-invite"]')).not.toBeNull()
      expect(shareBtn).toBeTruthy()
      expect(shareBtn!.closest('[data-testid="mobile-header-identity"]')).not.toBeNull()

      await act(async () => {
        shareBtn!.click()
      })
      const sheet = host.querySelector('[data-testid="mobile-header-share-sheet"]')
      expect(sheet).toBeTruthy()
      const card = sheet!.querySelector('[data-testid="header-agent-sharing-mock"]')
      expect(card?.getAttribute('data-project')).toBe('proj-1')
      expect(card?.getAttribute('data-agent-key')).toBe('agent-a')
      expect(card?.getAttribute('data-open')).toBe('true')
      expect(card?.getAttribute('data-bare')).toBe('true')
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
    mocks.teamState = { view: { team: { on: true } } }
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
      expect(host.querySelector('[data-testid="mobile-header-share-button"]')).toBeNull()
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })
})
