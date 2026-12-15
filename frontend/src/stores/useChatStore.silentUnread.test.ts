import { describe, expect, it } from 'vitest'
import { reconcileSessionTabStreamingState, seenOnOpen, useChatStore, type ChatTab } from './useChatStore'
import type { ActiveSessionInfo, RuntimeSnapshot } from '../services/api-types'
import { registerRemoteSession } from '../utils/remoteSessions'

function makeTab(overrides: Partial<ChatTab> = {}): ChatTab {
  return {
    tabId: 'tab-y',
    name: 'Agent Y',
    sessionId: 'sess-y',
    isStreaming: false,
    isCompleted: false,
    hasUnreadCompletion: false,
    hasRunningBgAgents: false,
    isSyntheticTurn: false,
    canSteer: false,
    hideToolCalls: true,
    viewMode: 'formatted',
    createdAt: Date.parse('2026-12-09T10:00:00Z'),
    lastAccessedAt: Date.parse('2026-12-09T10:00:00Z'),
    lastViewedEventCount: 0,
    lastViewedEventCounts: { micro: 0 },
    config: {} as never,
    metadata: { mode: 'multi-agent' },
    ...overrides,
  }
}

function makeRuntime(overrides: Partial<RuntimeSnapshot> = {}): RuntimeSnapshot {
  return {
    session_id: 'sess-y',
    generation: 1,
    revision: 1,
    phase: 'completed',
    foreground_turn: { busy: false, has_cancel: false, can_steer: false, synthetic: false },
    background_live: false,
    terminal_busy: false,
    waiting_for_user: false,
    started_at: '2026-12-09T10:05:00Z',
    last_progress_at: '2026-12-09T10:06:00Z',
    completed_at: '2026-12-09T10:06:00Z',
    observed_at: '2026-12-09T10:06:00Z',
    ...overrides,
  }
}

function makeSession(runtime: Partial<RuntimeSnapshot>): ActiveSessionInfo {
  return {
    session_id: 'sess-y',
    agent_mode: 'multi-agent',
    status: runtime.phase === 'running' ? 'running' : 'completed',
    last_activity: runtime.completed_at || '2026-12-09T10:06:00Z',
    created_at: '2026-12-09T10:00:00Z',
    is_synthetic_turn: false,
    runtime_state: makeRuntime(runtime),
  } as ActiveSessionInfo
}

describe('silent agent-to-agent unread suppression (#6732)', () => {
  it('suppresses the green unread dot when a pure agent-to-agent turn completes', () => {
    const tab = makeTab({ lastAccessedAt: Date.parse('2026-12-09T10:00:00Z') })
    const state = {
      ...useChatStore.getState(),
      activeTabId: 'tab-x',
      chatTabs: { 'tab-y': tab },
      tabSessionStatus: {},
    }

    const patch = reconcileSessionTabStreamingState(
      state,
      [makeSession({ phase: 'completed', silent_completion: true, completed_at: '2026-12-09T10:06:00Z' })],
      Date.parse('2026-12-09T10:06:05Z'),
    )
    expect(patch.chatTabs?.['tab-y']?.hasUnreadCompletion ?? false).toBe(false)
  })

  it('preserves an older unread user reply when a later silent agent-to-agent turn runs and completes', () => {
    const lastAccessedAt = Date.parse('2026-12-09T10:00:00Z')
    const priorNotifiable = '2026-12-09T10:02:00Z'

    // 1. Running silent turn must not wipe existing hasUnreadCompletion.
    const tabWithUnread = makeTab({ lastAccessedAt, hasUnreadCompletion: true })
    const runningPatch = reconcileSessionTabStreamingState(
      { ...useChatStore.getState(), activeTabId: 'tab-x', chatTabs: { 'tab-y': tabWithUnread }, tabSessionStatus: {} },
      [makeSession({
        phase: 'running',
        foreground_turn: { busy: true, has_cancel: true, can_steer: false, synthetic: false },
        silent_completion: true,
        last_notifiable_completed_at: priorNotifiable,
        completed_at: undefined,
      })],
      Date.parse('2026-12-09T10:05:00Z'),
    )
    expect(runningPatch.chatTabs?.['tab-y']?.isStreaming).toBe(true)
    expect(runningPatch.chatTabs?.['tab-y']?.hasUnreadCompletion).toBe(true)

    // 2. Even after a reload (hasUnreadCompletion=false), last_notifiable_completed_at restores the older green dot.
    const reloadedTab = makeTab({ lastAccessedAt, hasUnreadCompletion: false })
    const completedPatch = reconcileSessionTabStreamingState(
      { ...useChatStore.getState(), activeTabId: 'tab-x', chatTabs: { 'tab-y': reloadedTab }, tabSessionStatus: {} },
      [makeSession({
        phase: 'completed',
        silent_completion: true,
        completed_at: '2026-12-09T10:06:00Z',
        last_notifiable_completed_at: priorNotifiable,
      })],
      Date.parse('2026-12-09T10:06:05Z'),
    )
    expect(completedPatch.chatTabs?.['tab-y']?.hasUnreadCompletion).toBe(true)
  })

  it('keeps live SSE tab setters quiet on silent turns while preserving prior unread', () => {
    useChatStore.setState({
      activeTabId: 'tab-x',
      chatTabs: { 'tab-y': makeTab({ hasUnreadCompletion: false }) },
    })

    // Pure agent-to-agent live turn: starts and finishes without lighting up green dot.
    useChatStore.getState().setTabStreaming('tab-y', true, { silent: true })
    expect(useChatStore.getState().chatTabs['tab-y'].hasUnreadCompletion).toBe(false)
    useChatStore.getState().setTabCompleted('tab-y', true, { silent: true })
    useChatStore.getState().setTabStreaming('tab-y', false, { silent: true })
    expect(useChatStore.getState().chatTabs['tab-y'].hasUnreadCompletion).toBe(false)

    // Prior unread reply: silent turn starts and finishes without clearing it.
    useChatStore.getState().markTabUnread('tab-y')
    expect(useChatStore.getState().chatTabs['tab-y'].hasUnreadCompletion).toBe(true)
    useChatStore.getState().setTabCompleted('tab-y', false, { silent: true })
    useChatStore.getState().setTabStreaming('tab-y', true, { silent: true })
    expect(useChatStore.getState().chatTabs['tab-y'].hasUnreadCompletion).toBe(true)
    useChatStore.getState().setTabCompleted('tab-y', true, { silent: true })
    expect(useChatStore.getState().chatTabs['tab-y'].hasUnreadCompletion).toBe(true)

    // Non-silent turn clears on start and sets unread on finish.
    useChatStore.getState().setTabCompleted('tab-y', false)
    useChatStore.getState().setTabStreaming('tab-y', true)
    expect(useChatStore.getState().chatTabs['tab-y'].hasUnreadCompletion).toBe(false)
    useChatStore.getState().setTabCompleted('tab-y', true)
    expect(useChatStore.getState().chatTabs['tab-y'].hasUnreadCompletion).toBe(true)
  })
})

// #7026: a chat on a machine or online never showed working or unread in the Mac's left menu, and this Mac's own list
// switched its working mark off.
describe('a chat that runs elsewhere', () => {
  const running = { phase: 'running' as const, completed_at: undefined, foreground_turn: { busy: true, has_cancel: true, can_steer: false, synthetic: false } }
  it("follows its own place's list, not this Mac's", () => {
    registerRemoteSession('sess-y', 'machine-1')
    useChatStore.setState({ activeTabId: 'tab-x', chatTabs: { 'tab-y': makeTab() }, tabSessionStatus: {}, elsewhereSessions: {} })
    const place = (runtime: Partial<RuntimeSnapshot>) => useChatStore.getState().setElsewhereSessions({ 'machine-1': [makeSession(runtime)] }, ['machine-1'])
    const tab = () => useChatStore.getState().chatTabs['tab-y']

    place(running)
    expect(tab().isStreaming).toBe(true)
    const mac = reconcileSessionTabStreamingState(useChatStore.getState(), [], Date.now() + 60_000)
    expect(mac.chatTabs).toBeUndefined()
    useChatStore.getState().setElsewhereSessions({ 'machine-2': [], 'machine-1': [makeSession(running)] }, ['machine-2'])
    expect(tab().isStreaming).toBe(true)

    useChatStore.setState(state => ({ chatTabs: { 'tab-y': { ...state.chatTabs['tab-y'], lastStreamingStartedAt: Date.parse('2026-12-09T10:05:00Z') } } }))
    place({ phase: 'completed' })
    expect(tab().isStreaming).toBe(false)
    expect(tab().hasUnreadCompletion).toBe(true)
  })
})

describe('left-menu dot after watching a reply', () => {
  // Real bug: opening another chat by a path that only set activeTabId left the watched chat's
  // last-opened time before its reply, so the next status poll showed a green unread dot.
  it('does not mark a reply the person watched as unread once they open another chat', () => {
    const watched = makeTab({ lastAccessedAt: Date.parse('2026-12-09T10:00:00Z') })
    const tabs = seenOnOpen({ 'tab-y': watched, 'tab-x': makeTab({ tabId: 'tab-x', sessionId: 'sess-x' }) }, 'tab-y', 'tab-x', Date.parse('2026-12-09T10:07:00Z'))
    const patch = reconcileSessionTabStreamingState(
      { ...useChatStore.getState(), activeTabId: 'tab-x', chatTabs: { 'tab-y': { ...watched, ...tabs['tab-y'] } }, tabSessionStatus: {} },
      [makeSession({ phase: 'completed', completed_at: '2026-12-09T10:06:00Z' })],
      Date.parse('2026-12-09T10:07:05Z'),
    )
    expect(patch.chatTabs?.['tab-y']?.hasUnreadCompletion ?? false).toBe(false)
    expect(tabs['tab-x'].hasUnreadCompletion).toBe(false)
  })
})
