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
import api, { agentApi, authApi, workflowManifestApi } from '../services/api'
import { agentContextRefs, workflowContextPaths, workflowContextRefs } from '../utils/referenceTags'
import * as productProjects from '../platform/chat/productProjects'
import { configureChatDeliveryTelemetryTransport } from '../utils/chatDeliveryTelemetry'

vi.mock('../commands/user-commands', () => ({ loadAndRegisterUserCommands: vi.fn().mockResolvedValue(undefined) }))

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })
configureChatDeliveryTelemetryTransport(async () => {})

const tab: ChatTab = {
  tabId: 'chat', name: 'Chat', sessionId: 'chat-session', viewMode: 'formatted',
  isStreaming: false, isCompleted: false, hasRunningBgAgents: false, isSyntheticTurn: false,
  canSteer: false, hideToolCalls: false, createdAt: 0, lastViewedEventCount: 0, lastViewedEventCounts: { micro: 0 },
  metadata: { mode: 'workflow', phaseId: 'workflow-builder', workshopMode: 'workshop' },
  config: {
    inputText: '', useCodeExecutionMode: false, selectedServers: [], selectedSkills: [],
    fileContext: [], workflowContext: [], queuedMessages: [], browserMode: 'none',
    llmConfig: { provider: 'claude-code', model_id: 'claude-code' },
  },
}
let host: HTMLDivElement
let root: Root
let client: QueryClient
let input: HTMLTextAreaElement
const send = vi.fn(async () => true)
const stop = vi.fn()
const list = () => host.querySelector('[role="listbox"][aria-label="References"]')
const crew = productProjects.parseProductProjectManifest(
  JSON.stringify({ schema_version: 1, product: 'work', id: 'launch', title: 'Launch plan' }), 'Crew/launch', 'work',
)!
const secondCrew = productProjects.parseProductProjectManifest(
  JSON.stringify({ schema_version: 1, product: 'work', id: 'launch-reviews', title: 'Launch reviews' }), 'Crew/launch-reviews', 'work',
)!
const oldGoal = { workspace_path: 'Workflow/old-goal', manifest: { id: 'old-goal', label: 'Old Goal' } }
const workflowList = { success: true, total: 1, workflows: [oldGoal] } as Awaited<ReturnType<typeof workflowManifestApi.listWorkflowManifests>>

beforeEach(async () => {
  useModeStore.setState({ selectedModeCategory: 'workflow' })
  useLLMStore.setState({ providerManifestLoaded: true, llmConfigLocked: false })
  useChatStore.setState({ activeTabId: tab.tabId, chatTabs: { [tab.tabId]: tab }, activeSessionsCache: [], tabEvents: {} })
  useWorkspaceStore.setState({ activeFolder: 'Workflow/project' })
  vi.spyOn(useWorkspaceStore.getState(), 'fetchFiles').mockResolvedValue(undefined)
  vi.spyOn(agentApi, 'getChatQueueState').mockResolvedValue({ messages: [] })
  vi.spyOn(agentApi, 'listTerminals').mockResolvedValue({ terminals: [] } as never)
  vi.spyOn(authApi, 'getMyTokenUsage').mockRejectedValue(new Error('No shared account in this chat'))
  vi.spyOn(productProjects, 'loadProductProjects').mockResolvedValue([crew])
  vi.spyOn(workflowManifestApi, 'listWorkflowManifests').mockResolvedValue(workflowList)
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  host = document.createElement('div')
  document.body.append(host)
  root = createRoot(host)
  await act(async () => root.render(<QueryClientProvider client={client}>
    <ChatInput tabId={tab.tabId} onSubmit={send} onStopStreaming={stop} hideRuntimeStatus />
  </QueryClientProvider>))
  input = host.querySelector<HTMLTextAreaElement>('[data-chat-composer]')!
})

afterEach(async () => {
  await act(async () => root.unmount())
  client.clear()
  host.remove()
  vi.restoreAllMocks()
  send.mockClear()
  stop.mockClear()
})

function edit(text: string, caret = text.length) {
  return act(async () => {
    input.focus()
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!.call(input, text)
    input.setSelectionRange(caret, caret)
    input.dispatchEvent(new Event('input', { bubbles: true }))
  })
}

function press(key: string, options: KeyboardEventInit = {}) {
  return act(async () => input.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true, ...options })))
}

it('shows only Crews without a product badge and still sends literal # text', async () => {
  vi.mocked(productProjects.loadProductProjects).mockReturnValueOnce(new Promise(() => {}))
  await edit('Check #3304')
  expect(list()).not.toBeNull()
  expect(document.activeElement).toBe(input)
  await press('Enter')
  expect(send).toHaveBeenLastCalledWith('Check #3304', expect.any(Object))
  expect(list()).toBeNull()

  await edit('#')
  const rows = [...list()!.querySelectorAll('[role="option"]')]
  expect(rows.map(row => row.getAttribute('aria-label'))).toEqual(['Launch plan'])
  expect(rows[0].querySelectorAll('[aria-hidden="true"]')).toHaveLength(1) // Crew avatar
  expect(rows[0].querySelector('svg[role="img"]')).toBeNull() // no extra product badge
  expect(workflowManifestApi.listWorkflowManifests).not.toHaveBeenCalled()
  await edit('# ')
  expect(list()).toBeNull()
  await edit('# Heading')
  expect(list()).toBeNull()
  await press('Enter')
  expect(send).toHaveBeenLastCalledWith('# Heading', expect.any(Object))

  vi.mocked(productProjects.loadProductProjects).mockResolvedValueOnce([crew, secondCrew])
  await edit('Check #launch')
  expect(list()?.querySelectorAll('[role="option"]')).toHaveLength(2)
  expect(input.hasAttribute('aria-activedescendant')).toBe(false)
  await press('Enter')
  expect(send).toHaveBeenLastCalledWith('Check #launch', expect.any(Object))
  expect(useChatStore.getState().getTabConfig(tab.tabId)?.workflowContext).toEqual([])

  await edit('Check #old-goal')
  expect(list()).toBeNull()
  expect(input.value).toBe('Check #old-goal')
})

it('auto-selects a sole visible match for Enter while still supporting Escape, arrows, and click', async () => {
  await edit('See #lau')
  await press('Escape')
  expect(list()).toBeNull()
  expect(input.value).toBe('See #lau')
  expect(stop).not.toHaveBeenCalled()
  await edit('See #launch')
  expect(list()).toBeNull()

  // Sole visible match is pre-selected so pressing Enter inserts it directly.
  await edit('See #launch please')
  await edit('See #launcher please', 'See #lau'.length)
  const option = list()?.querySelector<HTMLElement>('[role="option"]')
  expect(option).toBeDefined()
  expect(option?.getAttribute('aria-selected')).toBe('true')
  expect(input.getAttribute('aria-activedescendant')).toBe(option?.id)
  await press('Enter')
  expect(input.value).toBe('See #crew:Launch plan please')
  expect(document.activeElement).toBe(input)
  expect(send).not.toHaveBeenCalled()
  expect(useChatStore.getState().getTabConfig(tab.tabId)?.workflowContext).toEqual([
    { presetId: 'crew:launch', label: 'Launch plan', workspacePath: 'Crew/launch' },
  ])

  // Multiple matches require arrow selection (or narrowing to one match) before Enter selects.
  vi.mocked(productProjects.loadProductProjects).mockResolvedValueOnce([crew, secondCrew])
  await edit('Pick #lau')
  const multiOptions = [...(list()?.querySelectorAll<HTMLElement>('[role="option"]') ?? [])]
  expect(multiOptions).toHaveLength(2)
  expect(input.hasAttribute('aria-activedescendant')).toBe(false)
  await press('ArrowDown')
  expect(input.getAttribute('aria-activedescendant')).toBe(multiOptions[0]?.id)
  await press('Enter')
  expect(input.value).toBe('Pick #crew:Launch plan ')
  expect(send).not.toHaveBeenCalled()

  await edit('And #lau')
  const clickable = list()?.querySelector<HTMLElement>('[role="option"]')
  expect(clickable).toBeDefined()
  await act(async () => {
    clickable!.dispatchEvent(new MouseEvent('mousedown', { bubbles: true, cancelable: true }))
    clickable!.click()
  })
  expect(input.value).toBe('And #crew:Launch plan ')
  expect(send).not.toHaveBeenCalled()
  await edit('And #')
  await edit('And ') // Backspace in the textarea removes # normally.
  expect(list()).toBeNull()
  expect(useChatStore.getState().getTabConfig(tab.tabId)?.inputText).toBe('And ')
})

it('shows project, Team, and linked agents before projects, filters tabs, and lets Tab pick the top match', async () => {
  const crewTab: ChatTab = {
    ...tab,
    tabId: 'crew-chat',
    metadata: {
      ...tab.metadata,
      agentProfileId: 'work',
      agentProfileProjectId: 'proj-alpha',
      agentProfileWorkspace: 'Crew/proj-alpha',
      agentProfileConversationKey: 'proj-alpha:chat:self',
    },
  }
  useChatStore.setState({ activeTabId: crewTab.tabId, chatTabs: { [crewTab.tabId]: crewTab }, activeSessionsCache: [], tabEvents: {} })

  const billingCrew = productProjects.parseProductProjectManifest(
    JSON.stringify({ schema_version: 1, product: 'work', id: 'billing', title: 'Billing Hub' }), 'Crew/billing', 'work',
  )!
  const opsCrew = productProjects.parseProductProjectManifest(
    JSON.stringify({ schema_version: 1, product: 'work', id: 'ops', title: 'Ops Desk' }), 'Crew/ops', 'work',
  )!
  vi.mocked(productProjects.loadProductProjects).mockResolvedValue([billingCrew, opsCrew])
  vi.spyOn(api, 'get').mockImplementation(async (url: string) => {
    if (url === '/api/agent-directory') {
      return {
        data: {
          this_crew: 'proj-alpha',
          agents: [
            { kind: 'connected_agent', name: 'Self Chat', target: 'agent:owner/self', crew_id: 'proj-alpha', chat_id: 'proj-alpha:chat:self', online: true },
            { kind: 'connected_agent', name: 'Design Lead', target: 'agent:owner/design-lead', crew_id: 'proj-alpha', chat_id: 'proj-alpha:chat:design', purpose: 'Owns UI mockups', online: true },
            { kind: 'connected_agent', name: 'Old Helper', target: 'agent:owner/old-helper', crew_id: 'proj-alpha', chat_id: 'proj-alpha:chat:old', hidden: true },
            { kind: 'team_agent', name: 'Issue Lead', target: 'agent:team:acme/issue-lead', owner: 'Maya', team_name: 'Acme', purpose: 'Tracks issues', online: true },
            { kind: 'connected_agent', name: 'Billing Analyst', target: 'agent:owner/billing-analyst', crew_id: 'billing', crew_name: 'Billing Hub', purpose: 'Monthly ledger', online: false },
            { kind: 'crew', crew_id: 'billing', name: 'Billing Hub' },
          ],
        },
      } as never
    }
    return { data: {} } as never
  })

  await act(async () => root.render(<QueryClientProvider client={client}>
    <ChatInput tabId={crewTab.tabId} onSubmit={send} onStopStreaming={stop} hideRuntimeStatus />
  </QueryClientProvider>))
  input = host.querySelector<HTMLTextAreaElement>('[data-chat-composer]')!

  // Agents first (This project -> Team -> Linked & other) before Projects; self and hidden excluded at rest.
  await edit('#')
  const labels = () => [...(list()?.querySelectorAll('[role="option"]') ?? [])].map(el => el.getAttribute('aria-label'))
  expect(labels()).toEqual(['Design Lead', 'Issue Lead', 'Billing Analyst', 'Billing Hub', 'Ops Desk'])

  // Filter tabs narrow to Projects or Agents without losing focus.
  const projectsTab = host.querySelector<HTMLButtonElement>('[role="tab"]:nth-of-type(3)')
  expect(projectsTab?.textContent).toBe('Projects')
  await act(async () => projectsTab?.click())
  expect(labels()).toEqual(['Billing Hub', 'Ops Desk'])
  const allTab = host.querySelector<HTMLButtonElement>('[role="tab"]:nth-of-type(1)')
  await act(async () => allTab?.click())

  // Hidden agent surfaces only when searched.
  await edit('#old')
  expect(labels()).toEqual(['Old Helper'])

  // Tab selects the top visible match even when multiple items match (#bill -> Billing Analyst & Billing Hub).
  await edit('Check with #bill')
  expect(labels()).toEqual(['Billing Analyst', 'Billing Hub'])
  await press('Tab')
  expect(input.value).toBe('Check with #agent:Billing Analyst ')
  expect(document.activeElement).toBe(input)
  expect(send).not.toHaveBeenCalled()

  const stored = useChatStore.getState().getTabConfig(crewTab.tabId)?.workflowContext ?? []
  expect(stored).toEqual([
    { presetId: 'agent:agent:owner/billing-analyst', label: 'Billing Analyst', workspacePath: '', target: 'agent:owner/billing-analyst' },
  ])
  expect(workflowContextPaths(stored)).toEqual([])
  expect(workflowContextRefs(stored)).toEqual([])
  expect(agentContextRefs(stored)).toEqual([
    { target: 'agent:owner/billing-analyst', label: 'Billing Analyst' },
  ])

  // Sole match still auto-selects on Enter for agents too.
  await edit('Check with #agent:Billing Analyst and #design')
  expect(labels()).toEqual(['Design Lead'])
  await press('Enter')
  expect(input.value).toBe('Check with #agent:Billing Analyst and #agent:Design Lead ')
  expect(send).not.toHaveBeenCalled()
})
