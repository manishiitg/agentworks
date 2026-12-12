// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { ChatTab } from '../../stores/useChatStore'
import type { ChatRuntimeActivity } from '../../utils/chatRuntimeActivity'

const fetchAiPlacesMock = vi.fn()
let runtimeActivityState: ChatRuntimeActivity = { state: 'ready', label: 'idle' }

vi.mock('../providers/UseMineButton', () => ({
  fetchAiPlaces: (...args: unknown[]) => fetchAiPlacesMock(...args),
  UseMineButton: ({ label }: { label: string }) => <button type="button">{label}</button>,
}))

vi.mock('../../hooks/useChatRuntimeActivity', () => ({
  useChatRuntimeActivity: () => runtimeActivityState,
}))

vi.mock('../../products/work/chatMachinePlace', () => ({
  useChatMachinePlace: () => ({ projectId: 'proj-1', sourceConnection: undefined }),
}))

vi.mock('../../utils/desktopConnection', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../utils/desktopConnection')>()),
  getRawActiveWorkspaceId: () => 'local',
}))

vi.mock('../../utils/remoteSessions', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../utils/remoteSessions')>()),
  remoteProjectConnection: () => undefined,
}))

import { UseMineCard } from './UseMineCard'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

function makeTab(overrides: Partial<ChatTab> = {}): ChatTab {
  return {
    tabId: 'tab-agy-1',
    title: 'agy chat',
    sessionId: 'sess-agy-1',
    isStreaming: false,
    isCompleted: false,
    eventMode: 'advanced',
    createdAt: 1,
    lastViewedEventCount: 0,
    metadata: {
      agentProfileId: 'work',
      agentProfileEngine: 'agy-cli',
      agentProfileConversationKey: 'conv-1',
    },
    ...overrides,
  } as ChatTab
}

describe('UseMineCard', () => {
  afterEach(() => {
    fetchAiPlacesMock.mockReset()
    runtimeActivityState = { state: 'ready', label: 'idle' }
    delete (window as unknown as { electronAPI?: unknown }).electronAPI
  })

  it('stays hidden and does not probe while runtimeActivity is running even if tab.isStreaming is false', async () => {
    ;(window as unknown as { electronAPI?: unknown }).electronAPI = { getDesktopConnection: () => ({}) }
    runtimeActivityState = { state: 'running', label: 'running' }
    fetchAiPlacesMock.mockResolvedValue([
      {
        id: 'mac',
        kind: 'mac',
        name: 'This Mac',
        reachable: true,
        tools: [{ provider: 'agy-cli', label: 'Antigravity', state: 'missing', method: 'sign_in', note: 'Sign in once.' }],
      },
    ])

    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    const host = document.createElement('div')
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <QueryClientProvider client={queryClient}>
            <UseMineCard tab={makeTab({ isStreaming: false })} empty={false} />
          </QueryClientProvider>,
        )
      })
      expect(fetchAiPlacesMock).not.toHaveBeenCalled()
      expect(host.textContent).toBe('')
    } finally {
      await act(async () => root.unmount())
      queryClient.clear()
    }
  })

  it('renders missing banner when idle and /api/ai-places reports missing', async () => {
    ;(window as unknown as { electronAPI?: unknown }).electronAPI = { getDesktopConnection: () => ({}) }
    runtimeActivityState = { state: 'ready', label: 'idle' }
    fetchAiPlacesMock.mockResolvedValue([
      {
        id: 'mac',
        kind: 'mac',
        name: 'This Mac',
        reachable: true,
        tools: [{ provider: 'agy-cli', label: 'Antigravity', state: 'missing', method: 'sign_in', note: 'Sign in once.' }],
      },
    ])

    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    const host = document.createElement('div')
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <QueryClientProvider client={queryClient}>
            <UseMineCard tab={makeTab({ isStreaming: false })} empty={false} />
          </QueryClientProvider>,
        )
      })
      await vi.waitFor(() => {
        expect(fetchAiPlacesMock).toHaveBeenCalledWith('mac')
        expect(host.textContent).toContain('Antigravity isn’t on')
        expect(host.textContent).toContain('Use my Antigravity here')
      })
    } finally {
      await act(async () => root.unmount())
      queryClient.clear()
    }
  })
})
