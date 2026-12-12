// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useMobileChatVisibilityStore } from '../stores/useMobileChatVisibilityStore'
import { invalidateChatIdentity } from '../utils/chatIdentity'

const mocks = vi.hoisted(() => ({
  activeTabId: 'tab-1' as string | null,
  chatTabs: {
    'tab-1': { tabId: 'tab-1', sessionId: 'sess-bg' },
  } as Record<string, { tabId: string; sessionId?: string }>,
  openNotificationRoute: vi.fn(() => true),
  prefetchNotificationTarget: vi.fn(),
}))

vi.mock('../stores', () => ({
  useChatStore: (selector: (s: unknown) => unknown) =>
    selector({
      activeTabId: mocks.activeTabId,
      chatTabs: mocks.chatTabs,
    }),
}))

vi.mock('../services/liveFeed', () => ({
  liveFeed: {
    subscribe: vi.fn(() => vi.fn()),
  },
}))

vi.mock('../services/api', () => ({
  getApiBaseUrl: () => 'https://example.com',
  getDesktopApiBaseUrl: () => 'https://example.com',
  getAuthToken: () => 'tok-test',
}))

vi.mock('../utils/notifyOpenRoute', () => ({
  openNotificationRoute: mocks.openNotificationRoute,
  prefetchNotificationTarget: mocks.prefetchNotificationTarget,
}))

import { useNotifyFocus } from './useNotifyFocus'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

function FocusHarness() {
  useNotifyFocus()
  return null
}

describe('useNotifyFocus mobile visibility and client kind', () => {
  const fetchMock = vi.fn()
  const closeMock = vi.fn()
  const getNotificationsMock = vi.fn()

  beforeEach(() => {
    invalidateChatIdentity()
    useMobileChatVisibilityStore.getState().clearMobileCompanion()
    fetchMock.mockReset()
    fetchMock.mockResolvedValue({ ok: true, status: 204, json: async () => ({}) })
    closeMock.mockReset()
    getNotificationsMock.mockReset()
    getNotificationsMock.mockResolvedValue([{ close: closeMock }])
    vi.stubGlobal('fetch', fetchMock)
    Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'visible' })
    vi.spyOn(document, 'hasFocus').mockReturnValue(true)
    Object.defineProperty(navigator, 'serviceWorker', {
      configurable: true,
      value: {
        getRegistration: vi.fn().mockResolvedValue({ getNotifications: getNotificationsMock }),
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
      },
    })
    Object.defineProperty(window, 'matchMedia', {
      configurable: true,
      writable: true,
      value: vi.fn((query: string) => ({ matches: query === '(max-width: 767px)' })),
    })
  })

  afterEach(() => {
    useMobileChatVisibilityStore.getState().clearMobileCompanion()
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })

  it('does not report focus or clear notifications while browsing Needs you or Chats, and reports mobile focus only when Chat is visible', async () => {
    // MobileCompanion mounted on Needs you home tab before useNotifyFocus reports.
    useMobileChatVisibilityStore.getState().setMobileCompanionTab('needs')

    const host = document.createElement('div')
    document.body.append(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(<FocusHarness />)
      })

      // Needs you tab: must report empty session and NEVER clear banners for hidden sess-bg.
      expect(getNotificationsMock).not.toHaveBeenCalled()
      expect(closeMock).not.toHaveBeenCalled()
      expect(fetchMock).toHaveBeenCalledTimes(1)
      const [firstUrl, firstInit] = fetchMock.mock.calls[0]
      expect(firstUrl).toBe('https://example.com/api/notifications/focus')
      expect(JSON.parse(firstInit.body as string).session).toBe('')
      expect((firstInit.headers as Record<string, string>)['X-AgentWorks-Client']).toBe('mobile')

      // Switch to Chats home tab: still hidden, still no notification clearing for sess-bg.
      await act(async () => {
        useMobileChatVisibilityStore.getState().setMobileCompanionTab('chats')
      })
      expect(getNotificationsMock).not.toHaveBeenCalled()
      expect(closeMock).not.toHaveBeenCalled()

      // Open Chat view: now sess-bg is actually visible -> clears its notifications and reports focus.
      await act(async () => {
        useMobileChatVisibilityStore.getState().setMobileCompanionTab('chat')
        await Promise.resolve()
        await Promise.resolve()
      })
      expect(getNotificationsMock).toHaveBeenCalledWith({ tag: 'sess-bg' })
      expect(closeMock).toHaveBeenCalledTimes(1)
      expect(fetchMock).toHaveBeenCalledTimes(2)
      const [, secondInit] = fetchMock.mock.calls[1]
      expect(JSON.parse(secondInit.body as string).session).toBe('sess-bg')
      expect((secondInit.headers as Record<string, string>)['X-AgentWorks-Client']).toBe('mobile')

      // Navigate back to Chats: clears focus on server immediately.
      await act(async () => {
        useMobileChatVisibilityStore.getState().setMobileCompanionTab('chats')
      })
      expect(fetchMock).toHaveBeenCalledTimes(3)
      const [, thirdInit] = fetchMock.mock.calls[2]
      expect(JSON.parse(thirdInit.body as string).session).toBe('')
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })

  it('tags desktop browser focus requests with X-AgentWorks-Client: desktop', async () => {
    Object.defineProperty(window, 'matchMedia', {
      configurable: true,
      writable: true,
      value: vi.fn(() => ({ matches: false })),
    })
    Object.defineProperty(navigator, 'userAgent', {
      configurable: true,
      value: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Chrome/130.0',
    })

    const host = document.createElement('div')
    document.body.append(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(<FocusHarness />)
      })
      expect(fetchMock).toHaveBeenCalledTimes(1)
      const [, init] = fetchMock.mock.calls[0]
      expect(JSON.parse(init.body as string).session).toBe('sess-bg')
      expect((init.headers as Record<string, string>)['X-AgentWorks-Client']).toBe('desktop')
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })

  it('handles SW agentworks-notify-open with port ack and triggers prefetch on push (#7462)', async () => {
    mocks.openNotificationRoute.mockClear().mockReturnValue(true)
    mocks.prefetchNotificationTarget.mockClear()

    let swListener: ((event: MessageEvent) => void) | undefined
    Object.defineProperty(navigator, 'serviceWorker', {
      configurable: true,
      value: {
        getRegistration: vi.fn().mockResolvedValue({ getNotifications: getNotificationsMock, update: vi.fn().mockResolvedValue(undefined) }),
        addEventListener: vi.fn((type: string, fn: (event: MessageEvent) => void) => {
          if (type === 'message') swListener = fn
        }),
        removeEventListener: vi.fn(),
      },
    })

    const host = document.createElement('div')
    document.body.append(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(<FocusHarness />)
      })

      expect(swListener).toBeTypeOf('function')
      const ackPort = { postMessage: vi.fn() }
      swListener!({
        data: {
          type: 'agentworks-notify-open',
          route: '/projects/proj-1?agent=agent-a&mobile_tab=chat',
          session: 'sess-a',
          tappedAt: 123456,
        },
        ports: [ackPort],
      } as unknown as MessageEvent)

      expect(mocks.openNotificationRoute).toHaveBeenCalledWith({
        route: '/projects/proj-1?agent=agent-a&mobile_tab=chat',
        session: 'sess-a',
        tappedAt: 123456,
      })
      expect(ackPort.postMessage).toHaveBeenCalledWith({ ok: true })

      swListener!({
        data: {
          type: 'agentworks-notify-prefetch',
          session: 'sess-a',
        },
      } as unknown as MessageEvent)
      expect(mocks.prefetchNotificationTarget).toHaveBeenCalledWith({ session: 'sess-a' })
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })
})
