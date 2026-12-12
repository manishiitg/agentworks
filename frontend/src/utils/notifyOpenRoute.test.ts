// @vitest-environment happy-dom
import { beforeEach, describe, expect, it, vi } from 'vitest'

const mocks = vi.hoisted(() => ({
  chatTabs: {} as Record<string, { tabId: string; sessionId?: string; metadata?: Record<string, unknown> }>,
  tabEvents: {} as Record<string, unknown[]>,
  getActiveSessions: vi.fn().mockResolvedValue([]),
  openAgentTab: vi.fn(() => true),
  openAppProduct: vi.fn(),
  openAppPage: vi.fn(),
  queueWorkSession: vi.fn(),
  restoreSession: vi.fn().mockResolvedValue('tab-1'),
  reportClientEvent: vi.fn(),
  setCompanyOpen: vi.fn(),
  selectedWorkProjectId: 'proj-1' as string | null,
}))

vi.mock('../stores/useChatStore', () => ({
  useChatStore: {
    getState: () => ({
      chatTabs: mocks.chatTabs,
      getTabEvents: (sid: string) => mocks.tabEvents[sid] ?? [],
      getActiveSessions: mocks.getActiveSessions,
    }),
  },
}))

vi.mock('../stores/useProductSurfaceStore', () => ({
  useProductSurfaceStore: {
    getState: () => ({
      selectedWorkProjectId: mocks.selectedWorkProjectId,
    }),
  },
}))

vi.mock('../products/work/company/companyPageStore', () => ({
  useCompanyPageStore: {
    getState: () => ({
      setOpen: mocks.setCompanyOpen,
    }),
  },
}))

vi.mock('../products/work/queuedWorkSession', () => ({
  queueWorkSession: mocks.queueWorkSession,
}))

vi.mock('../services/clientEvents', () => ({
  reportClientEvent: mocks.reportClientEvent,
}))

vi.mock('./openAgentTab', () => ({
  openAgentTab: mocks.openAgentTab,
}))

vi.mock('./appNavigation', () => ({
  openAppProduct: mocks.openAppProduct,
  openAppPage: mocks.openAppPage,
}))

vi.mock('./sessionRestore', () => ({
  restoreSession: mocks.restoreSession,
}))

import {
  openNotificationRoute,
  prefetchNotificationTarget,
  resetNotifyPrefetchCooldownForTest,
} from './notifyOpenRoute'

describe('notifyOpenRoute (#7462)', () => {
  beforeEach(() => {
    resetNotifyPrefetchCooldownForTest()
    mocks.chatTabs = {
      'tab-a': {
        tabId: 'tab-a',
        sessionId: 'sess-a',
        metadata: {
          agentProfileId: 'work',
          agentProfileProjectId: 'proj-1',
          agentProfileConversationKey: 'proj-1:chat:agent-a',
        },
      },
    }
    mocks.tabEvents = { 'sess-a': [{ id: 'ev-1' }, { id: 'ev-2' }] }
    mocks.selectedWorkProjectId = 'proj-1'
    mocks.getActiveSessions.mockClear()
    mocks.openAgentTab.mockClear()
    mocks.openAppProduct.mockClear()
    mocks.openAppPage.mockClear()
    mocks.queueWorkSession.mockClear()
    mocks.restoreSession.mockClear()
    mocks.reportClientEvent.mockClear()
    mocks.setCompanyOpen.mockClear()
    window.history.replaceState({}, '', '/projects/proj-1?mobile_tab=needs')
  })

  it('switches directly in-place on same-project notification tap without reloading', () => {
    const handled = openNotificationRoute({
      route: '/projects/proj-1?agent=agent-a&mobile_tab=chat',
      session: 'sess-a',
      tappedAt: Date.now() - 25,
    })

    expect(handled).toBe(true)
    expect(mocks.openAgentTab).toHaveBeenCalledWith('tab-a')
    expect(mocks.openAppProduct).not.toHaveBeenCalled()
    expect(mocks.restoreSession).toHaveBeenCalledWith('sess-a', { source: 'notify_open' })
    expect(mocks.getActiveSessions).toHaveBeenCalledWith(true)
    expect(mocks.reportClientEvent).toHaveBeenCalledWith(
      'notify_open',
      expect.objectContaining({
        project: 'proj-1',
        conversation: 'sess-a',
        detail: expect.stringMatching(/^mode=spa_chat_hit,ms=\d+,tab=1,ev=2$/),
      }),
    )
  })

  it('queues session and navigates via SPA on cross-project notification tap', () => {
    const tabsOpened: string[] = []
    const onTab = (e: Event) => {
      const tab = (e as CustomEvent<{ tab?: string }>).detail?.tab
      if (tab) tabsOpened.push(tab)
    }
    window.addEventListener('agentworks:open-mobile-tab', onTab)
    try {
      const handled = openNotificationRoute({
        route: '/projects/proj-2?agent=builder&mobile_tab=chat',
        session: 'sess-b',
        tappedAt: Date.now() - 10,
      })

      expect(handled).toBe(true)
      expect(mocks.queueWorkSession).toHaveBeenCalledWith({ projectId: 'proj-2', sessionId: 'sess-b' })
      expect(mocks.openAppProduct).toHaveBeenCalledWith({
        surface: 'work',
        id: 'proj-2',
        agent: 'builder',
        mobileTab: 'chat',
      })
      expect(tabsOpened).toEqual(['chat'])
      expect(mocks.reportClientEvent).toHaveBeenCalledWith(
        'notify_open',
        expect.objectContaining({
          project: 'proj-2',
          conversation: 'sess-b',
          detail: expect.stringMatching(/^mode=spa_route,ms=\d+,tab=0,ev=0$/),
        }),
      )
    } finally {
      window.removeEventListener('agentworks:open-mobile-tab', onTab)
    }
  })

  it('opens Needs you in-place for /?mobile_tab=needs without reloading', () => {
    const tabsOpened: string[] = []
    const onTab = (e: Event) => {
      const tab = (e as CustomEvent<{ tab?: string }>).detail?.tab
      if (tab) tabsOpened.push(tab)
    }
    window.addEventListener('agentworks:open-mobile-tab', onTab)
    try {
      const handled = openNotificationRoute({
        route: '/?mobile_tab=needs',
        tappedAt: Date.now(),
      })
      expect(handled).toBe(true)
      expect(tabsOpened).toEqual(['needs'])
      expect(mocks.setCompanyOpen).toHaveBeenCalledWith(false)
      expect(mocks.reportClientEvent).toHaveBeenCalledWith(
        'notify_open',
        expect.objectContaining({
          detail: expect.stringMatching(/^mode=spa_needs,ms=\d+$/),
        }),
      )
    } finally {
      window.removeEventListener('agentworks:open-mobile-tab', onTab)
    }
  })

  it('rejects external or malformed notification routes', () => {
    expect(openNotificationRoute({ route: 'https://evil.example/projects/proj-1' })).toBe(false)
    expect(openNotificationRoute({ route: '//evil.example/projects/proj-1' })).toBe(false)
    expect(mocks.openAgentTab).not.toHaveBeenCalled()
    expect(mocks.openAppProduct).not.toHaveBeenCalled()
  })

  it('prefetches active sessions and warm tab delta on push arrival with cooldown', () => {
    prefetchNotificationTarget({ session: 'sess-a' })
    expect(mocks.getActiveSessions).toHaveBeenCalledTimes(1)
    expect(mocks.restoreSession).toHaveBeenCalledWith('sess-a', { source: 'notify_prefetch' })

    // Second burst within cooldown is ignored.
    prefetchNotificationTarget({ session: 'sess-a' })
    expect(mocks.getActiveSessions).toHaveBeenCalledTimes(1)
    expect(mocks.restoreSession).toHaveBeenCalledTimes(1)
  })
})
