// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { ChatInput } from './ChatInput'
import { clearCrewReferenceCache } from './CrewReferencePicker'
import { useChatStore, type ChatTab } from '../stores/useChatStore'
import { useCapabilitiesStore } from '../stores/useCapabilitiesStore'
import { useChatDisplayStore } from '../stores/useChatDisplayStore'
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
  clearCrewReferenceCache()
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
  const launchOptions = [...(list()?.querySelectorAll<HTMLElement>('[role="option"]') ?? [])]
  expect(launchOptions).toHaveLength(2)
  expect(input.getAttribute('aria-activedescendant')).toBe(launchOptions[0]?.id)
  await press('Escape')
  expect(list()).toBeNull()
  await press('Enter')
  expect(send).toHaveBeenLastCalledWith('Check #launch', expect.any(Object))
  expect(useChatStore.getState().getTabConfig(tab.tabId)?.workflowContext).toEqual([])

  await edit('Check #old-goal')
  expect(list()).toBeNull()
  expect(input.value).toBe('Check #old-goal')
})

it('highlights the top match immediately for Enter/Tab, supports arrow and Ctrl+N/P wrapping, Escape, and click', async () => {
  await edit('See #lau')
  await press('Escape')
  expect(list()).toBeNull()
  expect(input.value).toBe('See #lau')
  expect(stop).not.toHaveBeenCalled()
  await edit('See #launch')
  expect(list()).toBeNull()

  // Top visible match is highlighted so pressing Enter inserts it directly.
  await edit('See #launch. please')
  await edit('See #launcher please', 'See #lau'.length)
  const option = list()?.querySelector<HTMLElement>('[role="option"]')
  expect(option).toBeDefined()
  expect(option?.getAttribute('aria-selected')).toBe('true')
  expect(input.getAttribute('aria-activedescendant')).toBe(option?.id)
  await press('Enter')
  expect(input.value).toBe('See #project:Launch plan please')
  expect(document.activeElement).toBe(input)
  expect(send).not.toHaveBeenCalled()
  expect(useChatStore.getState().getTabConfig(tab.tabId)?.workflowContext).toEqual([
    { presetId: 'crew:launch', label: 'Launch plan', workspacePath: 'Crew/launch' },
  ])

  // Multiple matches start on row 0; ArrowDown/Up and Ctrl+N/P move and wrap cleanly.
  vi.mocked(productProjects.loadProductProjects).mockResolvedValueOnce([crew, secondCrew])
  await edit('Pick #lau')
  const multiOptions = [...(list()?.querySelectorAll<HTMLElement>('[role="option"]') ?? [])]
  expect(multiOptions).toHaveLength(2)
  expect(input.getAttribute('aria-activedescendant')).toBe(multiOptions[0]?.id)
  await press('ArrowDown')
  expect(input.getAttribute('aria-activedescendant')).toBe(multiOptions[1]?.id)
  await press('ArrowDown')
  expect(input.getAttribute('aria-activedescendant')).toBe(multiOptions[0]?.id)
  await press('n', { ctrlKey: true })
  expect(input.getAttribute('aria-activedescendant')).toBe(multiOptions[1]?.id)
  await press('p', { ctrlKey: true })
  expect(input.getAttribute('aria-activedescendant')).toBe(multiOptions[0]?.id)
  await press('Enter')
  expect(input.value).toBe('Pick #project:Launch plan ')
  expect(send).not.toHaveBeenCalled()

  await edit('And #lau')
  const clickable = list()?.querySelector<HTMLElement>('[role="option"]')
  expect(clickable).toBeDefined()
  await act(async () => {
    clickable!.dispatchEvent(new MouseEvent('mousedown', { bubbles: true, cancelable: true }))
    clickable!.click()
  })
  expect(input.value).toBe('And #project:Launch plan ')
  expect(send).not.toHaveBeenCalled()
  await edit('And #')
  await edit('And ') // Backspace in the textarea removes # normally.
  expect(list()).toBeNull()
  expect(input.value).toBe('And ')
  // Plain keystrokes debounce Zustand draft sync (#8300); blur flushes immediately.
  await act(async () => { input.blur() })
  expect(useChatStore.getState().getTabConfig(tab.tabId)?.inputText).toBe('And ')
})

it('shows project, Team, and linked agents before projects without filter tabs, matches names without purpose noise, and selects via Tab/Enter', async () => {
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
  vi.spyOn(api, 'get').mockImplementation(async (url: string, config?: { params?: { crew?: string } }) => {
    if (url === '/api/agent-directory' && config?.params?.crew === 'ops') {
      return {
        data: {
          this_crew: 'ops',
          this_project_ids: ['ops', 'ops-team-server-id'],
          agents: [
            { kind: 'connected_agent', name: 'Incident Lead', target: 'agent:owner/ops-incident', chat_id: 'ops-incident', crew_id: 'ops', crew_name: 'Ops Desk', purpose: 'Handles live incidents', online: true },
            { kind: 'team_agent', name: 'On-Call Mate', target: 'network:srv:agent:mate/ops-oncall', owner: 'Sam', team_project_id: 'ops-team-server-id', team_name: 'Ops Desk', online: false },
            { kind: 'connected_agent', name: 'Old Ops', target: 'agent:owner/ops-old', chat_id: 'ops-old', crew_id: 'ops', crew_name: 'Ops Desk', hidden: true },
          ],
        },
      } as never
    }
    if (url === '/api/agent-directory') {
      return {
        data: {
          this_crew: 'proj-alpha',
          agents: [
            { kind: 'connected_agent', name: 'Self Chat', target: 'agent:owner/self', crew_id: 'proj-alpha', chat_id: 'proj-alpha:chat:self', online: true },
            { kind: 'connected_agent', name: 'agy fixes', target: 'agent:owner/chat-1111aaaa', crew_id: 'proj-alpha', chat_id: 'proj-alpha:chat:agy', purpose: 'Fixes agy chats', online: true, yours: true },
            { kind: 'connected_agent', name: 'claude fixes', target: 'agent:owner/chat-2222bbbb', crew_id: 'proj-alpha', chat_id: 'proj-alpha:chat:claude', purpose: 'Fixes Claude chats. Does not own agy or Cursor chats.', online: false, yours: true },
            { kind: 'connected_agent', name: 'ui/ux', target: 'agent:owner/chat-3333cccc', crew_id: 'proj-alpha', chat_id: 'proj-alpha:chat:uiux', purpose: 'Owns chat layout', online: false, yours: true },
            { kind: 'connected_agent', name: 'Design Lead', target: 'agent:owner/design-lead', crew_id: 'proj-alpha', chat_id: 'proj-alpha:chat:design', purpose: 'Owns UI mockups', online: true },
            { kind: 'connected_agent', name: 'Old Helper', target: 'agent:owner/old-helper', crew_id: 'proj-alpha', chat_id: 'proj-alpha:chat:old', hidden: true },
            { kind: 'team_agent', name: 'Issue Lead', target: 'agent:team:acme/issue-lead', owner: 'Maya', team_name: 'Acme', purpose: 'Tracks issues', online: true },
            { kind: 'team_agent', name: 'Team Module Manager', target: 'agent:team:acme/team-module', owner: 'Maya', team_name: 'Acme', online: true },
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

  // Compact empty `#` view: This project -> Team -> Connected CLIs -> Projects (other projects' agents stay inside `Projects -> agents ›` until searched).
  await edit('#')
  const labels = () => [...(list()?.querySelectorAll('[role="option"]') ?? [])].map(el => el.getAttribute('aria-label'))
  expect(host.querySelector('[role="tab"]')).toBeNull()
  expect(labels()).toEqual(['agy fixes', 'Design Lead', 'claude fixes', 'ui/ux', 'Issue Lead', 'Team Module Manager', 'Billing Hub', 'Ops Desk'])

  // Calm 1-line rows show the teammate owner once on the row and preview the active item in the footer.
  const teamModuleRow = list()?.querySelector<HTMLElement>('[role="option"][aria-label="Team Module Manager"]')
  expect(teamModuleRow?.textContent?.match(/Maya/g)).toHaveLength(1)
  expect(host.querySelector('[data-reference-preview]')?.textContent).toBe('Fixes agy chats')

  // Tight name matching: #agy matches only "agy fixes", NOT "claude fixes" whose purpose mentions "agy".
  await edit('can you ask #agy')
  expect(labels()).toEqual(['agy fixes'])

  // Spaces inside # queries keep filtering multi-word names (#team modu -> Team Module Manager).
  await edit('#team ')
  expect(labels()).toEqual(['Team Module Manager'])
  expect(host.querySelector('[data-reference-preview]')?.textContent).toBe('Acme team')
  await edit('#team modu')
  expect(labels()).toEqual(['Team Module Manager'])
  await press('Enter')
  expect(input.value).toBe('#agent:Team Module Manager ')
  // Already-inserted #agent: tag does not re-open the picker while continuing to type.
  await edit('#agent:Team Module Manager please check')
  expect(list()).toBeNull()

  // Compact alphanumeric matching: #uiux matches "ui/ux" without needing a slash.
  await edit('check #uiux')
  expect(labels()).toEqual(['ui/ux'])

  // Teammate owner and team name match Team agents (#5544).
  await edit('ask #maya')
  expect(labels()).toEqual(['Issue Lead', 'Team Module Manager'])
  await edit('ask #acme')
  expect(labels()).toEqual(['Issue Lead', 'Team Module Manager'])

  // Archived (hidden) agents are excluded completely, even when searched.
  await edit('#old')
  expect(list()).toBeNull()

  // Tab selects the highlighted top match across multiple matches (#bill -> Billing Analyst & Billing Hub).
  await edit('Check with #bill')
  expect(labels()).toEqual(['Billing Analyst', 'Billing Hub'])
  await press('Tab')
  expect(input.value).toBe('Check with #agent:Billing Analyst ')
  expect(document.activeElement).toBe(input)
  expect(send).not.toHaveBeenCalled()

  const stored = useChatStore.getState().getTabConfig(crewTab.tabId)?.workflowContext ?? []
  expect(stored).toEqual([
    {
      presetId: 'agent:agent:owner/billing-analyst',
      label: 'Billing Analyst',
      workspacePath: 'Crew/billing',
      target: 'agent:owner/billing-analyst',
      projectId: 'billing',
      projectName: 'Billing Hub',
      agentId: 'agent:owner/billing-analyst',
    },
  ])
  expect(workflowContextPaths(stored)).toEqual([])
  expect(workflowContextRefs(stored)).toEqual([])
  expect(agentContextRefs(stored)).toEqual([
    { target: 'agent:owner/billing-analyst', label: 'Billing Analyst', project_id: 'billing' },
  ])

  // Enter also selects the highlighted match directly, including multi-word second # tags.
  await edit('Check with #agent:Billing Analyst and #agy fix')
  expect(labels()).toEqual(['agy fixes'])
  await press('Enter')
  expect(input.value).toBe('Check with #agent:Billing Analyst and #agent:agy fixes ')
  expect(send).not.toHaveBeenCalled()

  // ArrowRight on a project row drills into its agents (including paired Team agents via this_project_ids, excluding hidden), and Enter tags only that agent with project_id (no project file/DB path).
  await edit('Ask #ops')
  expect(labels()).toEqual(['Ops Desk'])
  await press('ArrowRight')
  expect(labels()).toEqual(['Incident Lead', 'On-Call Mate'])
  // ArrowLeft returns to the root list.
  await press('ArrowLeft')
  expect(labels()).toEqual(['Ops Desk'])
  // Drill back in and pick Incident Lead.
  await press('ArrowRight')
  expect(labels()).toEqual(['Incident Lead', 'On-Call Mate'])
  await press('Enter')
  expect(input.value).toBe('Ask #agent:Incident Lead ')
  const drilledStored = useChatStore.getState().getTabConfig(crewTab.tabId)?.workflowContext ?? []
  expect(workflowContextPaths(drilledStored)).toEqual([])
  expect(agentContextRefs(drilledStored)).toEqual([
    { target: 'agent:owner/ops-incident', label: 'Incident Lead', project_id: 'ops' },
  ])
})

it('renders local agents immediately from scope=local while /api/agent-directory/remote is still pending, then merges remote rows', async () => {
  const crewTab: ChatTab = {
    ...tab,
    tabId: 'crew-split',
    metadata: {
      ...tab.metadata,
      agentProfileId: 'work',
      agentProfileProjectId: 'proj-alpha',
      agentProfileWorkspace: 'Crew/proj-alpha',
      agentProfileConversationKey: 'proj-alpha:chat:self',
    },
  }
  useChatStore.setState({ activeTabId: crewTab.tabId, chatTabs: { [crewTab.tabId]: crewTab }, activeSessionsCache: [], tabEvents: {} })
  vi.mocked(productProjects.loadProductProjects).mockResolvedValue([])

  let resolveRemote!: (value: unknown) => void
  const remotePromise = new Promise(resolve => {
    resolveRemote = resolve
  })
  const calls: Array<{ url: string; params?: Record<string, unknown> }> = []
  vi.spyOn(api, 'get').mockImplementation((url: string, config?: { params?: Record<string, unknown> }) => {
    calls.push({ url, params: config?.params })
    if (url === '/api/agent-directory') {
      return Promise.resolve({
        data: {
          this_crew: 'proj-alpha',
          has_remote: true,
          agents: [
            { kind: 'connected_agent', name: 'Local Helper', target: 'agent:owner/local-helper', crew_id: 'proj-alpha', chat_id: 'proj-alpha:chat:local', online: true, yours: true },
          ],
        },
      }) as never
    }
    if (url === '/api/agent-directory/remote') {
      return remotePromise as never
    }
    return Promise.resolve({ data: {} }) as never
  })

  await act(async () => root.render(<QueryClientProvider client={client}>
    <ChatInput tabId={crewTab.tabId} onSubmit={send} onStopStreaming={stop} hideRuntimeStatus />
  </QueryClientProvider>))
  input = host.querySelector<HTMLTextAreaElement>('[data-chat-composer]')!

  // Local agent is rendered immediately even though /api/agent-directory/remote has not resolved yet.
  await edit('#')
  const labels = () => [...(list()?.querySelectorAll('[role="option"]') ?? [])].map(el => el.getAttribute('aria-label'))
  expect(labels()).toEqual(['Local Helper'])
  expect(calls.some(c => c.url === '/api/agent-directory' && c.params?.scope === 'local')).toBe(true)
  expect(calls.some(c => c.url === '/api/agent-directory/remote')).toBe(true)

  // Resolving the remote request merges the remote row without wiping local rows.
  await act(async () => {
    resolveRemote({
      data: {
        agents: [
          { kind: 'team_agent', name: 'Remote Ops', target: 'network:srv:agent:teammate/ops', owner: 'Sam', online: true },
        ],
      },
    })
    await Promise.resolve()
    await Promise.resolve()
  })
  expect(labels()).toEqual(['Local Helper', 'Remote Ops'])
})

it('hides Connected CLIs on empty #, collapses unnamed duplicate CLI sessions to latest, and disambiguates across hosts (#6937)', async () => {
  const crewTab: ChatTab = {
    ...tab,
    tabId: 'crew-dedupe',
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
  vi.mocked(productProjects.loadProductProjects).mockResolvedValue([billingCrew])

  vi.spyOn(api, 'get').mockImplementation(async (url: string) => {
    if (url === '/api/agent-directory') {
      return {
        data: {
          this_crew: 'proj-alpha',
          has_remote: true,
          agents: [
            { kind: 'connected_agent', agent_id: 'agent-web-local', name: 'claude-webapp-a1b2c3d4', target: 'agent:claude-webapp-a1b2c3d4', provider: 'claude', online: true, yours: true, last_seen_at: '2026-12-10T10:00:00Z' },
            { kind: 'connected_agent', agent_id: 'agent-ws-1', name: 'claude-workspace-11223344', target: 'agent:claude-workspace-11223344', provider: 'claude', online: true, yours: true, last_seen_at: '2026-12-10T10:00:00Z' },
            { kind: 'connected_agent', agent_id: 'agent-bill-1', name: 'Billing Analyst', target: 'agent:owner/billing-analyst', crew_id: 'billing', crew_name: 'Billing Hub', online: true },
          ],
        },
      } as never
    }
    if (url === '/api/agent-directory/remote') {
      return {
        data: {
          agents: [
            // Mirror of the same local agent_id across a remote connection -> must collapse by agent_id.
            { kind: 'connected_agent', agent_id: 'agent-web-local', name: 'claude-webapp-a1b2c3d4', target: 'network:srv1:agent:claude-webapp-a1b2c3d4', provider: 'claude', network: 'https://build.example.com', online: true, yours: true, last_seen_at: '2026-12-10T10:00:00Z' },
            // Two separate unnamed auto-attached sessions in the same folder on the same remote host -> collapse to latest (c9d0).
            { kind: 'connected_agent', agent_id: 'agent-web-old', name: 'claude-webapp-14780000', target: 'network:srv1:agent:claude-webapp-14780000', provider: 'claude', network: 'https://build.example.com', online: true, yours: true, last_seen_at: '2026-12-10T09:00:00Z' },
            { kind: 'connected_agent', agent_id: 'agent-web-new', name: 'claude-webapp-c9d0e1f2', target: 'network:srv1:agent:claude-webapp-c9d0e1f2', provider: 'claude', network: 'https://build.example.com', online: true, yours: true, last_seen_at: '2026-12-10T11:00:00Z' },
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

  // Empty `#` hides Connected CLIs and other projects' agents, showing only Projects here.
  await edit('#')
  const options = () => [...(list()?.querySelectorAll<HTMLElement>('[role="option"]') ?? [])]
  expect(options().map(el => el.getAttribute('aria-label'))).toEqual(['Billing Hub'])

  // Searching `#claude` reveals Connected CLIs with same-host unnamed duplicates collapsed to the latest (c9d0),
  // while keeping distinct local (a1b2) vs remote (c9d0) sessions disambiguated.
  await edit('#claude')
  expect(options().map(el => el.getAttribute('aria-label'))).toEqual([
    'claude-webapp',
    'claude-webapp',
    'claude-workspace',
  ])
  const tags = options().map(el => el.querySelector('[data-reference-disambiguator]')?.textContent ?? null)
  expect(tags).toEqual(['a1b2', 'c9d0', null])
  expect(options()[1].textContent).toContain('Claude Code · build.example.com')

  // Typing a query still finds Billing Analyst across projects.
  await edit('#analyst')
  expect(options().map(el => el.getAttribute('aria-label'))).toEqual(['Billing Analyst'])
})

it('shows a non-layout-shifting drop overlay across the full composer card without flickering on child dragleave (#7225)', async () => {
  const card = host.querySelector<HTMLElement>('[data-chat-composer-card]')!
  expect(card).not.toBeNull()
  expect(card.className).toContain('relative')

  const makeDragEvent = (type: string, relatedTarget: Node | null = null) => {
    const event = new Event(type, { bubbles: true, cancelable: true })
    Object.defineProperty(event, 'dataTransfer', { value: { types: ['Files'], files: [], dropEffect: 'none' } })
    if (relatedTarget !== undefined) Object.defineProperty(event, 'relatedTarget', { value: relatedTarget })
    return event
  }

  // Enter the composer card with a file drag -> overlay mounts with pointer-events-none + absolute (0px layout shift).
  await act(async () => { card.dispatchEvent(makeDragEvent('dragenter')) })
  const overlay = host.querySelector<HTMLElement>('[data-testid="chat-input-drop-overlay"]')
  expect(overlay).not.toBeNull()
  expect(overlay!.className).toContain('pointer-events-none')
  expect(overlay!.className).toContain('absolute')

  // Moving across child elements inside the card (e.g. textarea -> controls) must NOT flicker/dismiss the overlay.
  await act(async () => { input.dispatchEvent(makeDragEvent('dragleave', card)) })
  expect(host.querySelector('[data-testid="chat-input-drop-overlay"]')).not.toBeNull()

  // Leaving the card entirely clears the overlay.
  await act(async () => { card.dispatchEvent(makeDragEvent('dragleave', document.body)) })
  expect(host.querySelector('[data-testid="chat-input-drop-overlay"]')).toBeNull()

  // Re-entering and cancelling the drag via window dragend also clears the overlay.
  await act(async () => { card.dispatchEvent(makeDragEvent('dragover')) })
  expect(host.querySelector('[data-testid="chat-input-drop-overlay"]')).not.toBeNull()
  await act(async () => { window.dispatchEvent(new Event('dragend')) })
  expect(host.querySelector('[data-testid="chat-input-drop-overlay"]')).toBeNull()
})

it('keeps the microphone beside Steer for a draft during a turn and respects the hidden mic setting', async () => {
  const { capabilities } = useCapabilitiesStore.getState()
  const { showMicrophone } = useChatDisplayStore.getState()
  const mic = () => host.querySelector('[data-testid="chat-input-mic-button"]')
  try {
    await act(async () => {
      useChatDisplayStore.setState({ showMicrophone: true })
      useCapabilitiesStore.setState({ capabilities: { voice: { available: true, installed: true, ready: true } } as never })
    })
    expect(mic()).not.toBeNull()
    await edit('Also check')
    expect(mic()).toBeNull()
    await act(async () => {
      useChatStore.setState(state => ({
        chatTabs: { ...state.chatTabs, [tab.tabId]: { ...state.chatTabs[tab.tabId], isStreaming: true } },
      }))
    })
    expect(mic()).not.toBeNull()
    expect(host.querySelector('[data-testid="composer-send"]')).not.toBeNull()
    expect(input.value).toBe('Also check')
    await act(async () => { useChatDisplayStore.setState({ showMicrophone: false }) })
    expect(mic()).toBeNull()
  } finally {
    await act(async () => {
      useCapabilitiesStore.setState({ capabilities })
      useChatDisplayStore.setState({ showMicrophone })
    })
  }
})
