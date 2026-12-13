// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { ActiveSessionInfo } from '../services/api-types'
import { hasQueuedWorkSession, takeQueuedWorkSession } from '../products/work/queuedWorkSession'

const mocks = vi.hoisted(() => ({
  chatTabs: {} as Record<string, { tabId: string; sessionId?: string; metadata?: Record<string, unknown> }>,
  activeTabId: null as string | null,
  activateTab: vi.fn((_id: string) => true),
  openAppProduct: vi.fn(),
  closeTerminalConversation: vi.fn(),
  closeSidebarToolTab: vi.fn(),
  closeDashboard: vi.fn(),
  setSelectedWorkProjectId: vi.fn(),
  setProductSurface: vi.fn(),
  setPendingWorkView: vi.fn(),
  addToast: vi.fn(),
}))

vi.mock('../stores/useChatStore', () => ({
  useChatStore: {
    getState: () => ({
      chatTabs: mocks.chatTabs,
      activeTabId: mocks.activeTabId,
      addToast: mocks.addToast,
    }),
  },
}))
vi.mock('../stores/useProductSurfaceStore', () => ({
  useProductSurfaceStore: {
    getState: () => ({
      setSelectedWorkProjectId: mocks.setSelectedWorkProjectId,
      setProductSurface: mocks.setProductSurface,
      setPendingWorkView: mocks.setPendingWorkView,
    }),
  },
}))
vi.mock('../products/work/terminalConversationSelection', () => ({
  closeTerminalConversation: mocks.closeTerminalConversation,
}))
vi.mock('../products/work/sidebarToolTabs', () => ({
  closeSidebarToolTab: mocks.closeSidebarToolTab,
}))
vi.mock('../products/work/projectDashboardOpen', () => ({
  useProjectDashboardPage: { getState: () => ({ close: mocks.closeDashboard }) },
}))
vi.mock('../products/work/projectWorkflowOpen', () => ({
  useProjectWorkflowPage: { getState: () => ({ close: vi.fn() }) },
}))
vi.mock('./activateTab', () => ({ activateTab: mocks.activateTab }))
vi.mock('./appNavigation', () => ({ openAppProduct: mocks.openAppProduct }))
vi.mock('./chatDeliveryTelemetry', () => ({ markViewSwitchStart: vi.fn() }))
vi.mock('./productUrlNavigation', () => ({ productUrlViewChanged: vi.fn() }))
vi.mock('./serviceChatNavigation', () => ({ requestServiceChat: vi.fn() }))
vi.mock('./workflowNavigation', () => ({ workflowSurfaceForPreset: () => 'agentworks' }))
vi.mock('./workflowSessionRestore', () => ({
  isScheduledWorkflowSession: () => false,
  openCanonicalActivitySession: vi.fn(),
}))

import { openAgentTab } from './openAgentTab'
import { openGlobalActivitySession, openGlobalTab } from './globalProductNavigation'

afterEach(() => {
  mocks.chatTabs = {}
  mocks.activeTabId = null
  vi.clearAllMocks()
  takeQueuedWorkSession('proj-1')
  takeQueuedWorkSession('proj-2')
  window.history.replaceState({}, '', '/')
})

describe('openAgentTab and global work chat routing (#6384)', () => {
  it('updates ?agent= and drops stale ?mobile_tab= before activateTab on same-project switch', () => {
    window.history.replaceState({}, '', '/projects/proj-1?agent=agent-a&mobile_tab=needs')
    mocks.activeTabId = 'tab-a'
    mocks.chatTabs = {
      'tab-a': {
        tabId: 'tab-a',
        sessionId: 'sess-a',
        metadata: {
          agentProfileId: 'work',
          agentProfileProjectId: 'proj-1',
          agentProfileConversationKey: 'proj-1:chat:agent-a',
          agentProfileTabCanWrite: true,
        },
      },
      'tab-b': {
        tabId: 'tab-b',
        sessionId: 'sess-b',
        metadata: {
          agentProfileId: 'work',
          agentProfileProjectId: 'proj-1',
          agentProfileConversationKey: 'proj-1:chat:agent-b',
          agentProfileTabCanWrite: true,
        },
      },
    }

    let urlWhenActivated = ''
    mocks.activateTab.mockImplementation(() => {
      urlWhenActivated = window.location.pathname + window.location.search
      return true
    })
    const onOpened = vi.fn()
    window.addEventListener('agentworks:open-agent-chat', onOpened)
    try {
      expect(openAgentTab('tab-b')).toBe(true)
    } finally {
      window.removeEventListener('agentworks:open-agent-chat', onOpened)
    }

    expect(urlWhenActivated).toBe('/projects/proj-1?agent=agent-b')
    expect(mocks.activateTab).toHaveBeenCalledWith('tab-b')
    expect(onOpened).toHaveBeenCalledTimes(1)
  })

  it('routes schedule conversation keys cleanly via ?agent=schedule:<id>', () => {
    window.history.replaceState({}, '', '/projects/proj-1?agent=main&mobile_tab=needs')
    mocks.chatTabs = {
      'tab-sched': {
        tabId: 'tab-sched',
        sessionId: 'sess-sched',
        metadata: {
          agentProfileId: 'work',
          agentProfileProjectId: 'proj-1',
          agentProfileConversationKey: 'proj-1:schedule:nightly',
          agentProfileTabCanWrite: true,
        },
      },
    }

    expect(openAgentTab('tab-sched')).toBe(true)
    expect(window.location.pathname + window.location.search).toBe('/projects/proj-1?agent=schedule%3Anightly')
    expect(mocks.activateTab).toHaveBeenCalledWith('tab-sched')
  })

  it('routes openGlobalTab on work tabs through openAgentTab so WorkSurface does not snap back', () => {
    window.history.replaceState({}, '', '/projects/proj-1?agent=agent-a')
    mocks.chatTabs = {
      'tab-b': {
        tabId: 'tab-b',
        sessionId: 'sess-b',
        metadata: {
          agentProfileId: 'work',
          agentProfileProjectId: 'proj-1',
          agentProfileConversationKey: 'proj-1:chat:agent-b',
          agentProfileTabCanWrite: true,
        },
      },
    }

    expect(openGlobalTab('tab-b')).toBe(true)
    expect(window.location.pathname + window.location.search).toBe('/projects/proj-1?agent=agent-b')
    expect(mocks.activateTab).toHaveBeenCalledWith('tab-b')
  })

  it('routes cross-project work tabs through openAppProduct with the target agent', () => {
    window.history.replaceState({}, '', '/projects/proj-1?agent=agent-a')
    mocks.chatTabs = {
      'tab-other': {
        tabId: 'tab-other',
        sessionId: 'sess-other',
        metadata: {
          agentProfileId: 'work',
          agentProfileProjectId: 'proj-2',
          agentProfileConversationKey: 'proj-2:chat:agent-z',
          agentProfileTabCanWrite: true,
        },
      },
    }

    expect(openGlobalTab('tab-other')).toBe(true)
    expect(mocks.openAppProduct).toHaveBeenCalledWith({ surface: 'work', id: 'proj-2', agent: 'agent-z' })
    expect(mocks.activateTab).not.toHaveBeenCalled()
  })

  it('openGlobalActivitySession updates route when canonical tab exists (ignoring view-only copy)', async () => {
    window.history.replaceState({}, '', '/projects/proj-1?agent=agent-a')
    mocks.chatTabs = {
      'tab-view': {
        tabId: 'tab-view',
        sessionId: 'sess-b',
        metadata: {
          agentProfileId: 'work',
          agentProfileProjectId: 'proj-1',
          agentProfileConversationKey: 'proj-1:chat:agent-b',
          isViewOnly: true,
        },
      },
      'tab-b': {
        tabId: 'tab-b',
        sessionId: 'sess-b',
        metadata: {
          agentProfileId: 'work',
          agentProfileProjectId: 'proj-1',
          agentProfileConversationKey: 'proj-1:chat:agent-b',
          agentProfileTabCanWrite: true,
        },
      },
    }

    const session = { session_id: 'sess-b', crew_project_id: 'proj-1' } as ActiveSessionInfo
    await openGlobalActivitySession(session)

    expect(window.location.pathname + window.location.search).toBe('/projects/proj-1?agent=agent-b')
    expect(mocks.activateTab).toHaveBeenCalledWith('tab-b')
  })

  it('openGlobalActivitySession queues and refreshes when same-project tab is not yet mounted', async () => {
    window.history.replaceState({}, '', '/projects/proj-1?agent=agent-a')
    const refreshEvents: string[] = []
    const onRefresh = (event: Event) => {
      const pid = (event as CustomEvent<{ projectId?: string }>).detail?.projectId
      if (pid) refreshEvents.push(pid)
    }
    window.addEventListener('crew-agents-refresh', onRefresh)
    try {
      const session = { session_id: 'sess-new', crew_project_id: 'proj-1' } as ActiveSessionInfo
      await openGlobalActivitySession(session)
    } finally {
      window.removeEventListener('crew-agents-refresh', onRefresh)
    }

    expect(hasQueuedWorkSession('proj-1')).toBe(true)
    expect(takeQueuedWorkSession('proj-1')).toEqual({ projectId: 'proj-1', sessionId: 'sess-new' })
    expect(refreshEvents).toEqual(['proj-1'])
  })

  it('openGlobalActivitySession queues and routes via openAppProduct for unmounted cross-project sessions', async () => {
    window.history.replaceState({}, '', '/projects/proj-1?agent=agent-a')
    const session = { session_id: 'sess-2', crew_project_id: 'proj-2' } as ActiveSessionInfo
    await openGlobalActivitySession(session)

    expect(hasQueuedWorkSession('proj-2')).toBe(true)
    expect(takeQueuedWorkSession('proj-2')).toEqual({ projectId: 'proj-2', sessionId: 'sess-2' })
    expect(mocks.openAppProduct).toHaveBeenCalledWith({ surface: 'work', id: 'proj-2' })
  })
})
