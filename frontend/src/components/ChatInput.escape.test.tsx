// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { ChatInput } from './ChatInput'
import { useChatStore, type ChatTab } from '../stores/useChatStore'
import { useLLMStore } from '../stores/useLLMStore'
import { useWorkspaceStore } from '../stores/useWorkspaceStore'
import { useModeStore } from '../stores/useModeStore'
import { agentApi, authApi } from '../services/api'
import { configureChatDeliveryTelemetryTransport } from '../utils/chatDeliveryTelemetry'

vi.mock('../commands/user-commands', () => ({ loadAndRegisterUserCommands: vi.fn().mockResolvedValue(undefined) }))

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })
configureChatDeliveryTelemetryTransport(async () => {})

const baseTab: ChatTab = {
  tabId: 'chat', name: 'Chat', sessionId: 'chat-session', viewMode: 'formatted',
  isStreaming: false, isCompleted: false, hasRunningBgAgents: false, isSyntheticTurn: false,
  canSteer: true, hideToolCalls: false, createdAt: 0, lastViewedEventCount: 0, lastViewedEventCounts: { micro: 0 },
  metadata: { mode: 'multi-agent', agentProfileId: 'work' },
  config: {
    inputText: '', useCodeExecutionMode: false, selectedServers: [], selectedSkills: [],
    fileContext: [], workflowContext: [], queuedMessages: [], browserMode: 'none',
    llmConfig: { provider: 'agy-cli', model_id: 'gemini-4-neon-high' },
  },
}

let host: HTMLDivElement
let root: Root
let client: QueryClient
let input: HTMLTextAreaElement
const send = vi.fn(async () => true)
const stop = vi.fn(async () => {})
const earlyCancelTakeBack = vi.fn()
let sendControlKeySpy: ReturnType<typeof vi.spyOn>

async function renderComposer() {
  await act(async () => root.render(
    <QueryClientProvider client={client}>
      <ChatInput
        tabId={baseTab.tabId}
        onSubmit={send}
        onStopStreaming={stop}
        onEarlyCancelTakeBack={earlyCancelTakeBack}
        hideRuntimeStatus
      />
    </QueryClientProvider>,
  ))
  input = host.querySelector<HTMLTextAreaElement>('[data-chat-composer]')!
}

beforeEach(async () => {
  useModeStore.setState({ selectedModeCategory: 'multi-agent' })
  useLLMStore.setState({ providerManifestLoaded: true, llmConfigLocked: false })
  useChatStore.setState({ activeTabId: baseTab.tabId, chatTabs: { [baseTab.tabId]: baseTab }, activeSessionsCache: [], tabEvents: {} })
  useWorkspaceStore.setState({ activeFolder: 'Crew/project' })
  vi.spyOn(useWorkspaceStore.getState(), 'fetchFiles').mockResolvedValue(undefined)
  vi.spyOn(agentApi, 'getChatQueueState').mockResolvedValue({ messages: [] })
  vi.spyOn(agentApi, 'listTerminals').mockResolvedValue({ terminals: [] } as never)
  vi.spyOn(authApi, 'getMyTokenUsage').mockRejectedValue(new Error('No shared account in this chat'))
  sendControlKeySpy = vi.spyOn(agentApi, 'sendControlKey').mockResolvedValue({ success: true })
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  host = document.createElement('div')
  document.body.append(host)
  root = createRoot(host)
} )

afterEach(async () => {
  await act(async () => root.unmount())
  client.clear()
  host.remove()
  vi.restoreAllMocks()
  send.mockClear()
  stop.mockClear()
  earlyCancelTakeBack.mockClear()
})

function pressEscape() {
  return act(async () => {
    input.focus()
    input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }))
  })
}

it('stops a foreground turn on Escape even when tab.isStreaming is false and restores early-cancelled prompt', async () => {
  useChatStore.setState({
    activeSessionsCache: [{
      session_id: 'chat-session',
      status: 'running',
      display_status: 'busy',
      runtime_state: {
        phase: 'running',
        waiting_for_user: false,
        background_live: false,
        foreground_turn: { busy: true, has_cancel: true, can_steer: true, synthetic: false },
      },
    } as never],
    tabEvents: {
      'chat-session': [{
        id: 'evt-user-1',
        sequence: 42,
        type: 'user_message',
        timestamp: new Date().toISOString(),
        data: { content: 'Switch to bond fund' },
      } as never],
    },
  })
  await renderComposer()

  await pressEscape()

  expect(stop).toHaveBeenCalledTimes(1)
  expect(sendControlKeySpy).not.toHaveBeenCalled()
  expect(input.value).toBe('Switch to bond fund')
  expect(earlyCancelTakeBack).toHaveBeenCalledWith(
    { text: 'Switch to bond fund', eventId: 'evt-user-1', sequence: 42 },
    expect.any(Promise),
  )
})

it('does not send control Escape or stop when the chat is idle', async () => {
  await renderComposer()

  await pressEscape()

  expect(stop).not.toHaveBeenCalled()
  expect(sendControlKeySpy).not.toHaveBeenCalled()
})
