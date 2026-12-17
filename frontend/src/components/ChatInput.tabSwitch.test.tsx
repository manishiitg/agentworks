// @vitest-environment happy-dom
import React, { Profiler, act } from 'react'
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
import type { ChatSubmissionOptions } from '../utils/chatSubmissionTarget'

vi.mock('../commands/user-commands', () => ({ loadAndRegisterUserCommands: vi.fn().mockResolvedValue(undefined) }))
vi.mock('./chat/ChatWatcherNudgeBar', () => ({ ChatWatcherNudgeBar: () => null }))

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })
configureChatDeliveryTelemetryTransport(async () => {})

function makeTab(tabId: string, sessionId: string, inputText = ''): ChatTab {
  return {
    tabId,
    name: tabId,
    sessionId,
    viewMode: 'formatted',
    isStreaming: false,
    isCompleted: false,
    hasRunningBgAgents: false,
    isSyntheticTurn: false,
    canSteer: false,
    hideToolCalls: false,
    createdAt: 0,
    lastViewedEventCount: 0,
    lastViewedEventCounts: { micro: 0 },
    metadata: { mode: 'workflow', phaseId: 'workflow-builder', workshopMode: 'workshop' },
    config: {
      inputText,
      useCodeExecutionMode: false,
      selectedServers: [],
      selectedSkills: [],
      fileContext: [],
      workflowContext: [],
      queuedMessages: [],
      browserMode: 'none',
      llmConfig: { provider: 'claude-code', model_id: 'claude-code' },
    },
  }
}

let host: HTMLDivElement
let root: Root
let client: QueryClient
const send = vi.fn(async (_query: string, _options?: ChatSubmissionOptions) => true)
const stop = vi.fn()
let profilerPhases: string[] = []

function renderComposer(tabId: string) {
  return act(async () => {
    root.render(
      <QueryClientProvider client={client}>
        <Profiler id="chat_input" onRender={(_id, phase) => { profilerPhases.push(phase) }}>
          <ChatInput tabId={tabId} onSubmit={send} onStopStreaming={stop} hideRuntimeStatus />
        </Profiler>
      </QueryClientProvider>
    )
  })
}

function getTextarea(): HTMLTextAreaElement {
  return host.querySelector<HTMLTextAreaElement>('[data-chat-composer]')!
}

function typeIntoTextarea(textarea: HTMLTextAreaElement, text: string) {
  return act(async () => {
    textarea.focus()
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!.call(textarea, text)
    textarea.setSelectionRange(text.length, text.length)
    textarea.dispatchEvent(new Event('input', { bubbles: true }))
  })
}

function pressEnter(textarea: HTMLTextAreaElement) {
  return act(async () => {
    textarea.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }))
  })
}

beforeEach(() => {
  profilerPhases = []
  useModeStore.setState({ selectedModeCategory: 'workflow' })
  useLLMStore.setState({ providerManifestLoaded: true, llmConfigLocked: false })
  useWorkspaceStore.setState({ activeFolder: 'Workflow/project' })
  vi.spyOn(useWorkspaceStore.getState(), 'fetchFiles').mockResolvedValue(undefined)
  vi.spyOn(agentApi, 'getChatQueueState').mockResolvedValue({ messages: [] })
  vi.spyOn(agentApi, 'listTerminals').mockResolvedValue({ terminals: [] } as never)
  vi.spyOn(authApi, 'getMyTokenUsage').mockRejectedValue(new Error('No shared account in this chat'))
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  host = document.createElement('div')
  document.body.append(host)
  root = createRoot(host)
})

afterEach(async () => {
  await act(async () => root.unmount())
  client.clear()
  host.remove()
  vi.restoreAllMocks()
  send.mockClear()
  stop.mockClear()
})

it('stays mounted across tab switches without remounting and logs [CHAT_INPUT_PERF]', async () => {
  const tabA = makeTab('tab-a', 'session-a', '')
  const tabB = makeTab('tab-b', 'session-b', '')
  useChatStore.setState({
    activeTabId: tabA.tabId,
    chatTabs: { [tabA.tabId]: tabA, [tabB.tabId]: tabB },
    activeSessionsCache: [],
    tabEvents: {},
  })
  const infoSpy = vi.spyOn(console, 'info').mockImplementation(() => {})

  await renderComposer(tabA.tabId)
  const initialTextarea = getTextarea()
  expect(profilerPhases.filter(p => p === 'mount')).toHaveLength(1)

  useChatStore.setState({ activeTabId: tabB.tabId })
  await renderComposer(tabB.tabId)
  expect(getTextarea()).toBe(initialTextarea)

  useChatStore.setState({ activeTabId: tabA.tabId })
  await renderComposer(tabA.tabId)
  expect(getTextarea()).toBe(initialTextarea)
  expect(profilerPhases.filter(p => p === 'mount')).toHaveLength(1)

  const perfLogs = infoSpy.mock.calls
    .map(args => String(args[0] ?? ''))
    .filter(line => line.startsWith('[CHAT_INPUT_PERF]'))
  expect(perfLogs).toHaveLength(2)
  expect(perfLogs[0]).toMatch(/event=tab_switch remounted=false switches_on_instance=1 commit_ms=\d+\.\d{2} draft_changed=false/)
  expect(perfLogs[1]).toMatch(/event=tab_switch remounted=false switches_on_instance=2 commit_ms=\d+\.\d{2} draft_changed=false/)
})

it('flushes debounced drafts, isolates per-tab drafts, and rotates sourceComposerId on tab switch', async () => {
  const tabA = makeTab('tab-a', 'session-a', '')
  const tabB = makeTab('tab-b', 'session-b', 'Stored draft B')
  useChatStore.setState({
    activeTabId: tabA.tabId,
    chatTabs: { [tabA.tabId]: tabA, [tabB.tabId]: tabB },
    activeSessionsCache: [],
    tabEvents: {},
  })

  await renderComposer(tabA.tabId)
  const textarea = getTextarea()
  await typeIntoTextarea(textarea, 'Pending draft A')

  // Switch before the 300ms draft debounce fires; tab-a must flush cleanly and tab-b must show its own draft.
  useChatStore.setState({ activeTabId: tabB.tabId })
  await renderComposer(tabB.tabId)
  expect(useChatStore.getState().getTabConfig(tabA.tabId)?.inputText).toBe('Pending draft A')
  expect(getTextarea().value).toBe('Stored draft B')

  await pressEnter(getTextarea())
  expect(send).toHaveBeenCalledTimes(1)
  const firstCall = send.mock.calls[0]
  expect(firstCall[0]).toBe('Stored draft B')
  expect(firstCall[1]?.sourceTabId).toBe(tabB.tabId)
  const composerIdB = firstCall[1]?.sourceComposerId
  expect(typeof composerIdB).toBe('string')

  // Switch back to tab-a and submit its preserved draft; sourceComposerId must rotate.
  useChatStore.setState({ activeTabId: tabA.tabId })
  await renderComposer(tabA.tabId)
  expect(getTextarea().value).toBe('Pending draft A')

  await pressEnter(getTextarea())
  expect(send).toHaveBeenCalledTimes(2)
  const secondCall = send.mock.calls[1]
  expect(secondCall[0]).toBe('Pending draft A')
  expect(secondCall[1]?.sourceTabId).toBe(tabA.tabId)
  expect(secondCall[1]?.sourceComposerId).not.toBe(composerIdB)
})

it('scopes in-flight file uploads to the originating tab so switching tabs does not block another tab', async () => {
  const tabA = makeTab('tab-a', 'session-a', '')
  const tabB = makeTab('tab-b', 'session-b', '')
  useChatStore.setState({
    activeTabId: tabA.tabId,
    chatTabs: { [tabA.tabId]: tabA, [tabB.tabId]: tabB },
    activeSessionsCache: [],
    tabEvents: {},
  })

  let resolveUpload!: (value: { data: { file_path: string } }) => void
  vi.spyOn(agentApi, 'uploadPlannerFile').mockImplementation(
    () => new Promise(resolve => { resolveUpload = resolve as never }) as never
  )

  await renderComposer(tabA.tabId)
  const fileInput = host.querySelector<HTMLInputElement>('input[type="file"]')!
  const file = new File(['hello'], 'notes.txt', { type: 'text/plain' })
  Object.defineProperty(fileInput, 'files', { value: [file], configurable: true })

  await act(async () => {
    fileInput.dispatchEvent(new Event('change', { bubbles: true }))
  })
  expect(fileInput.disabled).toBe(true)

  // Switch to tab-b while tab-a's upload is still in flight: tab-b must remain usable.
  useChatStore.setState({ activeTabId: tabB.tabId })
  await renderComposer(tabB.tabId)
  expect(host.querySelector<HTMLInputElement>('input[type="file"]')!.disabled).toBe(false)

  // Complete tab-a's upload while on tab-b: attachment lands on tab-a only.
  await act(async () => {
    resolveUpload({ data: { file_path: 'Workflow/project/notes.txt' } })
    await Promise.resolve()
  })
  expect(useChatStore.getState().getTabConfig(tabA.tabId)?.fileContext.map(f => f.path)).toEqual(['Workflow/project/notes.txt'])
  expect(useChatStore.getState().getTabConfig(tabB.tabId)?.fileContext).toEqual([])
})

it('stays mounted without extra mounts when hidden toggles across own and teammate tabs (#8300)', async () => {
  const ownTab = makeTab('tab-own', 'session-own', '')
  const teammateTab = makeTab('tab-teammate', 'session-teammate', '')
  useChatStore.setState({
    activeTabId: ownTab.tabId,
    chatTabs: { [ownTab.tabId]: ownTab, [teammateTab.tabId]: teammateTab },
    activeSessionsCache: [],
    tabEvents: {},
  })

  const renderWithHidden = (tabId: string, hidden: boolean) =>
    act(async () => {
      root.render(
        <QueryClientProvider client={client}>
          <Profiler id="chat_input" onRender={(_id, phase) => { profilerPhases.push(phase) }}>
            <ChatInput tabId={tabId} hidden={hidden} onSubmit={send} onStopStreaming={stop} hideRuntimeStatus />
          </Profiler>
        </QueryClientProvider>,
      )
    })

  await renderWithHidden(ownTab.tabId, false)
  expect(getTextarea()).toBeTruthy()
  expect(profilerPhases.filter(p => p === 'mount')).toHaveLength(1)

  useChatStore.setState({ activeTabId: teammateTab.tabId })
  await renderWithHidden(teammateTab.tabId, true)
  expect(host.querySelector('[data-chat-composer]')).toBeNull()
  expect(profilerPhases.filter(p => p === 'mount')).toHaveLength(1)

  useChatStore.setState({ activeTabId: ownTab.tabId })
  await renderWithHidden(ownTab.tabId, false)
  expect(getTextarea()).toBeTruthy()
  expect(profilerPhases.filter(p => p === 'mount')).toHaveLength(1)
})

it('derives the target tab draft on the first render without a nested-update commit (#8300)', async () => {
  const tabA = makeTab('tab-a', 'session-a', 'Draft A')
  const tabB = makeTab('tab-b', 'session-b', 'Draft B')
  useChatStore.setState({
    activeTabId: tabA.tabId,
    chatTabs: { [tabA.tabId]: tabA, [tabB.tabId]: tabB },
    activeSessionsCache: [],
    tabEvents: {},
  })

  await renderComposer(tabA.tabId)
  expect(getTextarea().value).toBe('Draft A')
  profilerPhases = []

  useChatStore.setState({ activeTabId: tabB.tabId })
  await renderComposer(tabB.tabId)
  expect(getTextarea().value).toBe('Draft B')
  expect(profilerPhases.filter(p => p === 'nested-update')).toEqual([])
})
