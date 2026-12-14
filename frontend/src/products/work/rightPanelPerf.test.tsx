// @vitest-environment happy-dom
import React, { Profiler, act, memo, useContext } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { CrewTeamPanel } from './CrewTeamPanel'
import { TeamHubLiveBoard } from './TeamHubLiveBoard'
import {
  getChatContextRevisionPerfStatsForTest,
  resetChatContextRevisionPerfStatsForTest,
  selectChatContextRevision,
} from './useChatContextView'
import type { TeamTabState, TeamTabView, TeamTarget } from './teamApi'
import { ProductWorkspaceShell } from '../../components/workspace/ProductWorkspaceShell'
import { WorkspacePanelVisibilityContext } from '../../components/workspace/WorkspacePanelToggle'
import { useChatStore, type ChatTab } from '../../stores/useChatStore'
import { useAuthStore } from '../../stores/useAuthStore'
import { useWorkspaceConnectionStore } from '../../stores/useWorkspaceConnectionStore'
import type { PollingEvent } from '../../services/api-types'

vi.mock('./TeamFilesRow', () => ({ TeamFilesRow: () => null }))
vi.mock('./TeamLinkedProjectsSection', () => ({ TeamLinkedProjectsSection: () => null }))
vi.mock('./TeamPanel', () => ({
  TeamPanel: ({ agents }: { agents: { id: string; in_chat?: boolean }[] }) => (
    <div data-testid="mock-team-panel" data-in-chat={String(agents.some(a => a.in_chat))} />
  ),
}))

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

function makeTab(tabId: string, overrides: Partial<ChatTab> = {}): ChatTab {
  return {
    tabId,
    name: 'Main',
    sessionId: 'sess-1',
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
    metadata: {
      mode: 'multi-agent',
      agentProfileId: 'work',
      agentProfileProjectId: 'proj-1',
      agentProfileConversationKey: 'proj-1:main',
      agentProfileTabCanWrite: true,
    },
    config: {
      inputText: '',
      useCodeExecutionMode: false,
      selectedServers: [],
      selectedSkills: [],
      fileContext: [],
      workflowContext: [],
      queuedMessages: [],
      browserMode: 'none',
      llmConfig: { provider: 'claude-code', model_id: 'claude-code' },
    },
    ...overrides,
  }
}

function makeTeamState(): { target: TeamTarget; view: TeamTabView; state: TeamTabState } {
  const target: TeamTarget = { project: 'proj-1' }
  const view = {
    panel_kind: 'mac_team', team: { on: true, name: 'Engineering', folder: { id: 'f1', folders: [] }, folder_access: false },
    people: [],
    agents: [
      {
        id: 'agent-teammate',
        key: 'mate-key',
        watch_key: 'mate-watch',
        name: 'Teammate Agent',
        owner_id: 'owner-2',
        owner_name: 'Alex',
        mine: false,
        in_team: true,
        online: true,
        can_pair_write: true,
      },
    ],
    reachable: [
      {
        agent_id: 'agent-teammate',
        name: 'Teammate Agent',
        person: 'Alex',
        online: true,
        activity: 'running',
        place: 'mac',
      },
    ],
  } as unknown as TeamTabView
  return { target, view, state: { target, view, error: '' } }
}

describe('right_panel render churn regressions (#7901)', () => {
  let host: HTMLDivElement
  let root: Root

  beforeEach(() => {
    resetChatContextRevisionPerfStatsForTest()
    useAuthStore.setState({ user: { id: 'user-1' } as never })
    useWorkspaceConnectionStore.setState({ activeWorkspaceId: 'local' })
    host = document.createElement('div')
    document.body.append(host)
    root = createRoot(host)
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    host.remove()
    vi.restoreAllMocks()
  })

  it('does not re-render CrewTeamPanel on draft edits, streaming flips, or unread counter updates', async () => {
    const tab = makeTab('tab-1')
    useChatStore.setState({ activeTabId: tab.tabId, chatTabs: { [tab.tabId]: tab } })
    const { state: teamState } = makeTeamState()
    const onPanelView = vi.fn()
    const phases: string[] = []

    await act(async () => {
      root.render(
        <Profiler id="right_panel" onRender={(_id, phase) => phases.push(phase)}>
          <CrewTeamPanel scope="local:user-1:work:proj-1" projectId="proj-1" team={teamState} onPanelView={onPanelView} />
        </Profiler>,
      )
    })

    const initialRenderCount = phases.length
    expect(initialRenderCount).toBe(1)
    expect(host.querySelector('[data-testid="mock-team-panel"]')?.getAttribute('data-in-chat')).toBe('false')

    // Draft sync, streaming toggle, canSteer flip, and unread count updates must not re-render CrewTeamPanel.
    await act(async () => {
      useChatStore.getState().setTabConfig(tab.tabId, { inputText: 'Drafting a reply...' })
      useChatStore.setState(prev => ({
        chatTabs: {
          ...prev.chatTabs,
          [tab.tabId]: {
            ...prev.chatTabs[tab.tabId],
            isStreaming: true,
            canSteer: true,
            lastViewedEventCount: 99,
          },
        },
      }))
    })

    expect(phases.length).toBe(initialRenderCount)
    expect(phases).not.toContain('nested-update')

    // Changing the pairing metadata (observing a teammate's pair-write chat) must still update in_chat.
    await act(async () => {
      useChatStore.setState(prev => ({
        chatTabs: {
          ...prev.chatTabs,
          [tab.tabId]: {
            ...prev.chatTabs[tab.tabId],
            metadata: {
              ...prev.chatTabs[tab.tabId].metadata,
              agentProfileTabCanWrite: false,
              agentProfileTabOwnerID: 'owner-2',
              agentProfileConversationKey: 'mate-watch',
            },
          },
        },
      }))
    })

    expect(phases.length).toBe(initialRenderCount + 1)
    expect(host.querySelector('[data-testid="mock-team-panel"]')?.getAttribute('data-in-chat')).toBe('true')
    expect(phases).not.toContain('nested-update')
  })

  it('does not re-render TeamHubLiveBoard on draft edits or streaming toggles', async () => {
    const tab = makeTab('tab-1')
    useChatStore.setState({ activeTabId: tab.tabId, chatTabs: { [tab.tabId]: tab } })
    const { target, view, state: teamState } = makeTeamState()
    const onSelectTab = vi.fn()
    const onRefusalNote = vi.fn()
    const phases: string[] = []

    await act(async () => {
      root.render(
        <Profiler id="right_panel" onRender={(_id, phase) => phases.push(phase)}>
          <TeamHubLiveBoard
            target={target}
            projectId="proj-1"
            teamState={teamState}
            view={view}
            onSelectTab={onSelectTab}
            onRefusalNote={onRefusalNote}
          />
        </Profiler>,
      )
    })

    const initialRenderCount = phases.length
    expect(initialRenderCount).toBe(1)

    await act(async () => {
      useChatStore.getState().setTabConfig(tab.tabId, { inputText: 'Typing in composer' })
      useChatStore.setState(prev => ({
        chatTabs: {
          ...prev.chatTabs,
          [tab.tabId]: { ...prev.chatTabs[tab.tabId], isStreaming: true, lastViewedEventCount: 12 },
        },
      }))
    })

    expect(phases.length).toBe(initialRenderCount)
    expect(phases).not.toContain('nested-update')
  })

  it('scans each tabEvents array once in selectChatContextRevision and logs [RIGHT_PANEL_PERF]', () => {
    const infoSpy = vi.spyOn(console, 'info').mockImplementation(() => {})
    const events: PollingEvent[] = Array.from({ length: 120 }, (_, i) => ({
      id: `ev-${i}`,
      type: i === 40 ? 'token_usage' : 'tool_call_start',
      sequence: i + 1,
      session_id: 'sess-1',
      timestamp: '2026-12-14T00:00:00.000Z',
    } as PollingEvent))

    expect(selectChatContextRevision(events)).toBe('ev-40')
    for (let i = 0; i < 104; i++) {
      expect(selectChatContextRevision(events)).toBe('ev-40')
    }

    expect(getChatContextRevisionPerfStatsForTest()).toEqual({ scans: 1, skippedScans: 104 })
    const perfLogs = infoSpy.mock.calls
      .map(args => String(args[0] ?? ''))
      .filter(line => line.startsWith('[RIGHT_PANEL_PERF]'))
    expect(perfLogs).toContain('[RIGHT_PANEL_PERF] event=context_revision_selector scans=1 skipped_scans=100')

    // A new immutable events array with a newer revision scans once and returns the new event id.
    const nextEvents: PollingEvent[] = [
      ...events,
      {
        id: 'ev-121',
        type: 'context_compaction',
        sequence: 121,
        session_id: 'sess-1',
        timestamp: '2026-12-14T00:01:00.000Z',
      } as PollingEvent,
    ]
    expect(selectChatContextRevision(nextEvents)).toBe('ev-121')
    expect(getChatContextRevisionPerfStatsForTest()).toEqual({ scans: 2, skippedScans: 104 })
  })

  it('keeps WorkspacePanelVisibilityContext stable in ProductWorkspaceShell across unrelated parent renders', async () => {
    let consumerRenders = 0
    const RightPanelConsumer = memo(function RightPanelConsumer() {
      const visibility = useContext(WorkspacePanelVisibilityContext)
      consumerRenders += 1
      return <div data-testid="rp-visibility" data-open={String(Boolean(visibility?.open))} />
    })

    const onOpenChat = vi.fn()
    const onOpenWorkspace = vi.fn()
    const onCloseWorkspace = vi.fn()
    const onMobilePaneChange = vi.fn()
    const workspaceNode = <RightPanelConsumer />
    const phases: string[] = []

    const renderShell = (chatTick: number) =>
      act(async () => {
        root.render(
          <ProductWorkspaceShell
            chatOpen
            panelOpen
            splitRatio={0.5}
            mobilePane="chat"
            onMobilePaneChange={onMobilePaneChange}
            onOpenChat={onOpenChat}
            onOpenWorkspace={onOpenWorkspace}
            onCloseWorkspace={onCloseWorkspace}
            tabs={<div>Tab {chatTick}</div>}
            toolbar={<div>Toolbar</div>}
            chat={<div>Chat tick {chatTick}</div>}
            workspace={
              <Profiler id="right_panel" onRender={(_id, phase) => phases.push(phase)}>
                {workspaceNode}
              </Profiler>
            }
            divider={null}
          />,
        )
      })

    await renderShell(1)
    expect(consumerRenders).toBe(1)
    expect(host.querySelector('[data-testid="rp-visibility"]')?.getAttribute('data-open')).toBe('true')

    // Re-rendering ProductWorkspaceShell for chat/tab updates must not invalidate
    // WorkspacePanelVisibilityContext or re-render memoized right-panel consumers.
    await renderShell(2)
    await renderShell(3)
    expect(consumerRenders).toBe(1)
    expect(phases).not.toContain('nested-update')
  })
})
