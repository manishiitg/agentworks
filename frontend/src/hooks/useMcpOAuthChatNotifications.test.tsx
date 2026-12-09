// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

const mocks = vi.hoisted(() => {
  const getSessionEvents = vi.fn()
  const sendWorkspacePaneMessageToChat = vi.fn()
  const addTabEvents = vi.fn()
  const setTabConfig = vi.fn()
  const getTabEvents = vi.fn<() => Array<{ id?: string; type?: string; sequence?: number; data?: unknown }>>(() => [])
  const getTabLastEventIndex = vi.fn<() => number>(() => -1)
  const liveListeners = new Set<() => void>()
  const subscribe = vi.fn((_kinds: readonly string[], _workflow: string | null, cb: () => void) => {
    liveListeners.add(cb)
    return () => { liveListeners.delete(cb) }
  })
  const tabs: Record<string, {
    sessionId: string
    metadata?: { isExecutionRun?: boolean; isViewOnly?: boolean; agentProfileTabCanWrite?: boolean }
    config: { mcpOAuthNotificationIDs?: string[] }
  }> = {}

  return {
    getSessionEvents,
    sendWorkspacePaneMessageToChat,
    addTabEvents,
    setTabConfig,
    getTabEvents,
    getTabLastEventIndex,
    liveListeners,
    subscribe,
    tabs,
  }
})

vi.mock('../services/api', () => ({
  agentApi: {
    getSessionEvents: mocks.getSessionEvents,
  },
}))

vi.mock('../services/liveFeed', () => ({
  liveFeed: {
    subscribe: mocks.subscribe,
  },
}))

vi.mock('../utils/workspacePaneChat', () => ({
  sendWorkspacePaneMessageToChat: mocks.sendWorkspacePaneMessageToChat,
}))

vi.mock('../stores/useChatStore', () => {
  const getState = () => ({
    chatTabs: mocks.tabs,
    getTab: (tabId: string) => mocks.tabs[tabId],
    getTabConfig: (tabId: string) => mocks.tabs[tabId]?.config,
    getTabEvents: () => mocks.getTabEvents(),
    getTabLastEventIndex: () => mocks.getTabLastEventIndex(),
    addTabEvents: mocks.addTabEvents,
    setTabConfig: mocks.setTabConfig,
  })
  const useChatStore = (selector: (s: ReturnType<typeof getState>) => unknown) => selector(getState())
  useChatStore.getState = getState
  return { useChatStore }
})

import { useMcpOAuthChatNotifications } from './useMcpOAuthChatNotifications'
import { announceMcpOAuthStart, finishMcpOAuthNotifications } from '../utils/mcpOAuthNotification'

function Probe({ tabId }: { tabId: string | null }) {
  useMcpOAuthChatNotifications(tabId)
  return null
}

describe('useMcpOAuthChatNotifications', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    mocks.getSessionEvents.mockReset().mockResolvedValue({ events: [] })
    mocks.sendWorkspacePaneMessageToChat.mockReset().mockResolvedValue(undefined)
    mocks.addTabEvents.mockReset()
    mocks.setTabConfig.mockReset()
    mocks.getTabEvents.mockReset().mockReturnValue([])
    mocks.getTabLastEventIndex.mockReset().mockReturnValue(-1)
    mocks.subscribe.mockClear()
    mocks.liveListeners.clear()
    for (const k of Object.keys(mocks.tabs)) delete mocks.tabs[k]
    mocks.tabs['tab-1'] = {
      sessionId: 'product-sess-1',
      metadata: {},
      config: {},
    }
  })

  afterEach(() => {
    finishMcpOAuthNotifications('product-sess-1', 100)
    vi.useRealTimers()
  })

  it('uses durableChat tail reads for interactive chats and does not poll every 2s on window focus without active OAuth', async () => {
    const container = document.createElement('div')
    const root = createRoot(container)

    await act(async () => {
      root.render(<Probe tabId="tab-1" />)
      await Promise.resolve()
    })

    expect(mocks.getSessionEvents).toHaveBeenCalledTimes(1)
    expect(mocks.getSessionEvents).toHaveBeenLastCalledWith('product-sess-1', undefined, {
      limit: 50,
      durableChat: true,
      workingSet: 'all',
    })
    expect(mocks.subscribe).toHaveBeenCalledWith(['vault_connections'], null, expect.any(Function))

    // Ordinary focus without blur or within cooldown does not trigger any interval polling.
    await act(async () => {
      window.dispatchEvent(new Event('focus'))
      await vi.advanceTimersByTimeAsync(10_000)
    })
    expect(mocks.getSessionEvents).toHaveBeenCalledTimes(1)

    // Returning after a blur past the 15s cooldown performs a single check (no 2s loop).
    await act(async () => {
      window.dispatchEvent(new Event('blur'))
      await vi.advanceTimersByTimeAsync(16_000)
      window.dispatchEvent(new Event('focus'))
      await vi.advanceTimersByTimeAsync(10_000)
    })
    expect(mocks.getSessionEvents).toHaveBeenCalledTimes(2)

    act(() => root.unmount())
  })

  it('delivers OAuth notification on vault_connections live-feed notice and supports explicit OAuth watch', async () => {
    const container = document.createElement('div')
    const root = createRoot(container)

    await act(async () => {
      root.render(<Probe tabId="tab-1" />)
      await Promise.resolve()
    })
    expect(mocks.getSessionEvents).toHaveBeenCalledTimes(1)

    mocks.getSessionEvents.mockResolvedValueOnce({
      events: [
        {
          id: 'evt-oauth-1',
          type: 'synthetic_turn_ready',
          session_id: 'product-sess-1',
          data: {
            data: {
              agent_id: 'vault-oauth:conn-1:msg-1',
              name: 'Slack',
              status: 'completed',
              message: 'connected',
            },
          },
        },
      ],
    })

    // Live-feed vault_connections event wakes delivery immediately without waiting on focus.
    await act(async () => {
      for (const listener of mocks.liveListeners) listener()
      await Promise.resolve()
      await Promise.resolve()
    })
    expect(mocks.sendWorkspacePaneMessageToChat).toHaveBeenCalledTimes(1)
    expect(mocks.sendWorkspacePaneMessageToChat).toHaveBeenCalledWith(expect.objectContaining({
      tabId: 'tab-1',
      notificationId: 'evt-oauth-1',
    }))

    // Explicit OAuth start enables bounded 2s polling until stopped.
    mocks.getSessionEvents.mockResolvedValue({ events: [] })
    await act(async () => {
      announceMcpOAuthStart('product-sess-1')
      await vi.advanceTimersByTimeAsync(4_500)
    })
    expect(mocks.getSessionEvents.mock.calls.length).toBeGreaterThanOrEqual(4)

    act(() => root.unmount())
  })

  it('uses since=<cursor> when a durable cursor is loaded and skips read-only paired-mac tabs', async () => {
    mocks.tabs['tab-paired-rw'] = {
      sessionId: 'paired-mac-team.conv-1',
      metadata: { agentProfileTabCanWrite: true },
      config: {},
    }
    mocks.getTabLastEventIndex.mockReturnValue(288921)
    const container = document.createElement('div')
    const root = createRoot(container)

    await act(async () => {
      root.render(<Probe tabId="tab-paired-rw" />)
      await Promise.resolve()
    })
    expect(mocks.getSessionEvents).toHaveBeenCalledTimes(1)
    expect(mocks.getSessionEvents).toHaveBeenLastCalledWith('paired-mac-team.conv-1', 288921, {
      durableChat: true,
      workingSet: 'all',
    })

    // Read-only paired-mac tab must not poll /events over the relay at all.
    mocks.getSessionEvents.mockClear()
    mocks.tabs['tab-paired-ro'] = {
      sessionId: 'paired-mac-team.conv-2',
      metadata: { isViewOnly: true, agentProfileTabCanWrite: false },
      config: {},
    }
    await act(async () => {
      root.render(<Probe tabId="tab-paired-ro" />)
      await Promise.resolve()
    })
    expect(mocks.getSessionEvents).not.toHaveBeenCalled()

    act(() => root.unmount())
  })
})
