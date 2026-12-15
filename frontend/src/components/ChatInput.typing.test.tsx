// @vitest-environment happy-dom
import React, { Profiler, act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ChatInput } from './ChatInput'
import { canSkipSingleLineResize } from './chat/ChatComposer'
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

describe('canSkipSingleLineResize', () => {
  it('skips scrollHeight probes for short single-line ASCII at 1-line floor when width is known', () => {
    const textarea = document.createElement('textarea')
    textarea.style.height = '36px'
    expect(canSkipSingleLineResize(textarea, 'hello world', false, 600)).toBe(true)
    expect(canSkipSingleLineResize(textarea, '', false, 600)).toBe(true)

    textarea.style.height = '32px'
    expect(canSkipSingleLineResize(textarea, 'hello world', true, 600)).toBe(true)
  })

  it('falls back to full measurement on unknown width, newlines, non-ASCII, long lines, or multi-line height', () => {
    const textarea = document.createElement('textarea')
    textarea.style.height = '36px'

    // Width unknown (e.g. before first layout or non-layout test env)
    expect(canSkipSingleLineResize(textarea, 'hello', false, 0)).toBe(false)
    // Explicit newline
    expect(canSkipSingleLineResize(textarea, 'hello\nworld', false, 600)).toBe(false)
    // Non-ASCII characters (CJK / emoji)
    expect(canSkipSingleLineResize(textarea, 'hello 🚀', false, 600)).toBe(false)
    // Longer than conservative 13px/char capacity ((600 - 24) / 13 = 44)
    expect(canSkipSingleLineResize(textarea, 'a'.repeat(50), false, 600)).toBe(false)
    // Already expanded above 1-line floor (needs shrink probe)
    textarea.style.height = '72px'
    expect(canSkipSingleLineResize(textarea, 'hi', false, 600)).toBe(false)
  })
})

describe('ChatInput keystroke perf (#8291)', () => {
  let host: HTMLDivElement
  let root: Root
  let client: QueryClient
  const send = vi.fn(async (_query: string, _options?: ChatSubmissionOptions) => true)
  const stop = vi.fn()
  let profilerPhases: string[] = []
  let originalResizeObserver: typeof ResizeObserver | undefined

  beforeEach(() => {
    profilerPhases = []
    originalResizeObserver = globalThis.ResizeObserver
    globalThis.ResizeObserver = class MockResizeObserver {
      private cb: ResizeObserverCallback
      constructor(cb: ResizeObserverCallback) {
        this.cb = cb
      }
      observe(target: Element) {
        this.cb(
          [{ target, contentRect: { width: 640, height: 36 } as DOMRectReadOnly } as ResizeObserverEntry],
          this as unknown as ResizeObserver,
        )
      }
      unobserve() {}
      disconnect() {}
    } as unknown as typeof ResizeObserver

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
    if (originalResizeObserver !== undefined) {
      globalThis.ResizeObserver = originalResizeObserver
    }
    vi.restoreAllMocks()
    send.mockClear()
    stop.mockClear()
  })

  it('skips scrollHeight reflows and nested-updates on plain single-line typing and logs [CHAT_INPUT_PERF]', async () => {
    const tab = makeTab('tab-typing', 'session-typing', '')
    useChatStore.setState({
      activeTabId: tab.tabId,
      chatTabs: { [tab.tabId]: tab },
      activeSessionsCache: [],
      tabEvents: {},
    })
    const infoSpy = vi.spyOn(console, 'info').mockImplementation(() => {})

    await act(async () => {
      root.render(
        <QueryClientProvider client={client}>
          <Profiler id="chat_input" onRender={(_id, phase) => { profilerPhases.push(phase) }}>
            <ChatInput tabId={tab.tabId} onSubmit={send} onStopStreaming={stop} hideRuntimeStatus />
          </Profiler>
        </QueryClientProvider>,
      )
    })

    const textarea = host.querySelector<HTMLTextAreaElement>('[data-chat-composer]')!
    expect(textarea).toBeTruthy()
    textarea.style.height = '36px'

    let scrollHeightReads = 0
    Object.defineProperty(textarea, 'scrollHeight', {
      configurable: true,
      get: () => {
        scrollHeightReads += 1
        return 36
      },
    })
    Object.defineProperty(textarea, 'clientHeight', {
      configurable: true,
      get: () => 36,
    })

    profilerPhases = []
    const phrase = 'hello world 123'
    for (let i = 1; i <= phrase.length; i++) {
      const next = phrase.slice(0, i)
      await act(async () => {
        textarea.focus()
        Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!.call(textarea, next)
        textarea.setSelectionRange(next.length, next.length)
        textarea.dispatchEvent(new Event('input', { bubbles: true }))
        textarea.dispatchEvent(new Event('select', { bubbles: true }))
      })
    }

    expect(scrollHeightReads).toBe(0)
    expect(profilerPhases.filter(p => p === 'nested-update')).toHaveLength(0)

    await act(async () => {
      textarea.dispatchEvent(new FocusEvent('blur', { bubbles: true }))
    })

    const perfLogs = infoSpy.mock.calls
      .map(args => String(args[0] ?? ''))
      .filter(line => line.includes('[CHAT_INPUT_PERF] event=typing_resize_summary'))
    expect(perfLogs).toEqual([
      `[CHAT_INPUT_PERF] event=typing_resize_summary skipped=${phrase.length} measured=0`,
    ])
  })
})
