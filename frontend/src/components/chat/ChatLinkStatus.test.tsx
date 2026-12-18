// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

;(globalThis as unknown as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const mocks = vi.hoisted(() => ({
  isMobile: false,
  computerSummary: 'mac' as 'mac' | 'mac_off' | 'online' | null,
}))

vi.mock('../../hooks/useMobileViewport', () => ({
  useMobileViewport: () => mocks.isMobile,
}))

vi.mock('../../products/work/YourComputerPanel', () => ({
  useYourComputerSummary: () => mocks.computerSummary,
}))

vi.mock('../../services/clientEvents', () => ({
  reportClientEvent: vi.fn(),
}))

import { ChatLinkStatus } from './ChatLinkStatus'
import { useChatStore } from '../../stores/useChatStore'

describe('ChatLinkStatus (#8958)', () => {
  beforeEach(() => {
    mocks.isMobile = false
    mocks.computerSummary = 'mac'
    useChatStore.setState({
      sseLink: {},
      messageStates: {},
      chatTabs: {},
    })
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.clearAllMocks()
  })

  it('clears Received by your Mac on completion, Mac disconnect, or settle timeout', async () => {
    vi.useFakeTimers()
    const host = document.createElement('div')
    document.body.append(host)
    const root = createRoot(host)
    try {
      useChatStore.setState({
        messageStates: {
          'sess-own': { submission_id: 'sub-1', state: 'received', at: new Date().toISOString() },
        },
        chatTabs: {
          'tab-own': {
            tabId: 'tab-own',
            name: 'Own Agent',
            sessionId: 'sess-own',
            isStreaming: true,
            isCompleted: false,
            config: {},
            createdAt: 1,
            lastAccessedAt: 1,
          } as never,
        },
      })
      await act(async () => {
        root.render(<ChatLinkStatus sessionId="sess-own" tabId="tab-own" macProjectId="proj-1" />)
      })
      expect(host.textContent).toContain('Received by your Mac')

      // Turn settles as completed: receipt clears immediately.
      useChatStore.setState({
        chatTabs: {
          'tab-own': {
            tabId: 'tab-own',
            name: 'Own Agent',
            sessionId: 'sess-own',
            isStreaming: false,
            isCompleted: true,
            config: {},
            createdAt: 1,
            lastAccessedAt: 1,
          } as never,
        },
      })
      await act(async () => {
        root.render(<ChatLinkStatus sessionId="sess-own" tabId="tab-own" macProjectId="proj-1" />)
      })
      expect(host.textContent).not.toContain('Received by your Mac')

      // Idle without completion flag: clears once the 15s settle timer fires.
      useChatStore.setState({
        messageStates: {
          'sess-own': { submission_id: 'sub-2', state: 'received', at: new Date().toISOString() },
        },
        chatTabs: {
          'tab-own': {
            tabId: 'tab-own',
            name: 'Own Agent',
            sessionId: 'sess-own',
            isStreaming: false,
            isCompleted: false,
            config: {},
            createdAt: 1,
            lastAccessedAt: 1,
          } as never,
        },
      })
      await act(async () => {
        root.render(<ChatLinkStatus sessionId="sess-own" tabId="tab-own" macProjectId="proj-1" />)
      })
      expect(host.textContent).toContain('Received by your Mac')
      await act(async () => {
        vi.advanceTimersByTime(15_100)
      })
      expect(host.textContent).not.toContain('Received by your Mac')

      // Mac disconnects (mac_off) while idle: receipt clears immediately.
      mocks.computerSummary = 'mac_off'
      useChatStore.setState({
        messageStates: {
          'sess-own': { submission_id: 'sub-3', state: 'received', at: new Date().toISOString() },
        },
      })
      await act(async () => {
        root.render(<ChatLinkStatus sessionId="sess-own" tabId="tab-own" macProjectId="proj-1" />)
      })
      expect(host.textContent).not.toContain('Received by your Mac')
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })
})
