import { describe, expect, it } from 'vitest'
import type { ActiveSessionInfo, PollingEvent } from '../services/api-types'
import type { ChatTab } from '../stores/useChatStore'
import {
  collectRecentAgents,
  collectRecentlyFinished,
  collectUnifiedNeeds,
  extractLastStepStats,
  extractLatestAssistantSummary,
  extractTurnContext,
  formatRelativeTimeShort,
  formatStepUsage,
  isMacRelayedSessionId,
  matchesMobileScope,
  mobileCompanionTabFromSearch,
  promoteUnreadNeeds,
} from './mobileCompanion'
import { parseProductRoute, productReturnPath } from './productRoutes'

describe('mobileCompanion utilities', () => {
  it('parses valid mobile_tab query parameters, maps legacy tabs, and ignores invalid values', () => {
    expect(mobileCompanionTabFromSearch('?mobile_tab=needs')).toBe('needs')
    expect(mobileCompanionTabFromSearch('?mobile_tab=chat')).toBe('chat')
    expect(mobileCompanionTabFromSearch('?mobile_tab=active')).toBe('needs')
    expect(mobileCompanionTabFromSearch('?mobile_tab=chats')).toBe('needs')
    expect(mobileCompanionTabFromSearch('?agent=main&mobile_tab=changes')).toBe('chat')
    expect(mobileCompanionTabFromSearch('?mobile_tab=unknown')).toBeNull()
    expect(mobileCompanionTabFromSearch('')).toBeNull()
    expect(parseProductRoute('/projects/demo?mobile_tab=active')?.mobileTab).toBe('needs')
    expect(productReturnPath('/projects/demo?mobile_tab=active')).toBe('/projects/demo?mobile_tab=needs')
    expect(productReturnPath('/projects/demo?mobile_tab=changes')).toBe('/projects/demo?mobile_tab=chat')
  })

  it('detects paired Mac relayed sessions', () => {
    expect(isMacRelayedSessionId('paired-mac-proj-1')).toBe(true)
    expect(isMacRelayedSessionId('session-local-1')).toBe(false)
    expect(isMacRelayedSessionId(null)).toBe(false)
  })

  it('formats step usage and flags heavy steps', () => {
    const light = formatStepUsage(6, 0.14)
    expect(light).toMatchObject({
      label: 'Last step: 6 turns · $0.14',
      shortLabel: '6 turns · $0.14',
      heavy: false,
    })

    const singular = formatStepUsage(1, 0.005, true)
    expect(singular).toMatchObject({
      label: 'Last step: 1 turn · ~$0.005',
      shortLabel: '1 turn · ~$0.005',
      heavy: false,
    })

    const heavyByCost = formatStepUsage(8, 1.25)
    expect(heavyByCost?.heavy).toBe(true)

    const heavyByTurns = formatStepUsage(22, 0.3)
    expect(heavyByTurns?.heavy).toBe(true)

    expect(formatStepUsage(0, 0)).toBeNull()
  })

  it('extracts step stats from transcript events and falls back to session metadata', () => {
    const events: PollingEvent[] = [
      { id: 'u1', type: 'user_message', timestamp: '2026-11-30T00:00:00Z', data: { data: { content: 'Run tests' } } },
      {
        id: 't1',
        type: 'token_usage',
        timestamp: '2026-11-30T00:01:00Z',
        data: { data: { llm_call_count: 5, total_cost_usd: 0.22, token_usage_estimated: true } },
      },
    ]
    const fromEvents = extractLastStepStats(events, { turn_count: 1, cost_usd: 0.01 })
    expect(fromEvents).toMatchObject({
      label: 'Last step: 5 turns · ~$0.22',
      turns: 5,
      costUsd: 0.22,
      estimated: true,
    })

    const fallback = extractLastStepStats([], { turn_count: 12, cost_usd: 0.48 })
    expect(fallback).toMatchObject({
      label: 'Last step: 12 turns · $0.48',
      turns: 12,
      costUsd: 0.48,
    })
  })

  it('merges approvals, waiting sessions, next choices, and Team needs in priority order without duplicates', () => {
    const tabApproval: ChatTab = {
      tabId: 'tab-approval',
      name: 'Backend agent',
      sessionId: 'paired-mac-alpha',
      isStreaming: true,
      createdAt: 1,
      lastAccessedAt: 1,
    } as ChatTab

    const tabChoice: ChatTab = {
      tabId: 'tab-choice',
      name: 'UI agent',
      sessionId: 'session-ui',
      isStreaming: false,
      createdAt: 1,
      lastAccessedAt: 1,
    } as ChatTab

    const approvalEvents: PollingEvent[] = [
      { id: 'u1', type: 'user_message', timestamp: '2026-11-30T00:00:00Z', data: { data: { content: 'Deploy' } } },
      {
        id: 'q1',
        type: 'coding_agent_question',
        timestamp: '2026-11-30T00:00:10Z',
        data: {
          data: {
            kind: 'requested',
            provider: 'claude',
            prompt_id: 'p-1',
            metadata: { native_request_kind: 'command_approval' },
            questions: [
              {
                id: 'cmd',
                header: 'Run command',
                question: 'git push origin main',
                options: [
                  { label: 'Allow', description: 'Run once' },
                  { label: 'Deny', description: 'Reject' },
                ],
              },
            ],
          },
        },
      },
    ]

    const choiceEvents: PollingEvent[] = [
      { id: 'u2', type: 'user_message', timestamp: '2026-11-30T00:00:00Z', data: { data: { content: 'Check PR' } } },
      {
        id: 'c1',
        type: 'unified_completion',
        timestamp: '2026-11-30T00:01:00Z',
        data: {
          data: {
            content:
              'Done.\n```next\n{"summary":"Build passed.","question":"Merge now?","options":["Merge PR","Hold"]}\n```',
          },
        },
      },
    ]

    const sessions: ActiveSessionInfo[] = [
      // Same session as tabApproval -> should be deduplicated (not duplicated as 'waiting')
      {
        session_id: 'paired-mac-alpha',
        status: 'running',
        needs_user_input: true,
        waiting_message: 'Waiting for command approval',
        turn_count: 7,
        cost_usd: 0.31,
      } as ActiveSessionInfo,
      // Separate background session waiting on user without an open tab
      {
        session_id: 'session-bg',
        title: 'Migration agent',
        status: 'running',
        needs_user_input: true,
        waiting_message: 'Confirm schema change',
        turn_count: 25,
        cost_usd: 1.4,
      } as ActiveSessionInfo,
      // Backend-authoritative next_card for tabChoice (#7443)
      {
        session_id: 'session-ui',
        status: 'completed',
        runtime_state: {
          next_card: {
            event_id: 'c1',
            summary: 'Build passed.',
            question: 'Merge now?',
            options: [{ text: 'Merge PR' }, { text: 'Hold' }],
          },
          next_card_waiting: true,
        },
      } as ActiveSessionInfo,
    ]

    const items = collectUnifiedNeeds({
      chatTabs: { 'tab-approval': tabApproval, 'tab-choice': tabChoice },
      tabEvents: { 'paired-mac-alpha': approvalEvents, 'session-ui': choiceEvents },
      activeSessions: sessions,
      teamNeeds: [
        {
          teamName: 'Core Team',
          teamTarget: { project: 'proj-1' },
          need: {
            id: 'need-1',
            for_me: true,
            mine: false,
            person: 'Alex',
            agent: 'Deploy bot',
            for: 'You',
            at: '2026-11-30T00:02:00Z',
            line: 'Approve staging rollout?',
            buttons: ['Approve', 'Not now'],
            state: 'waiting',
          },
        },
        {
          teamName: 'Core Team',
          teamTarget: { project: 'proj-1' },
          need: {
            id: 'need-other',
            for_me: false,
            mine: false,
            person: 'Alex',
            agent: 'Other bot',
            for: 'Sam',
            at: '2026-11-30T00:02:00Z',
            line: 'Waiting on someone else',
            buttons: ['Approve'],
            state: 'waiting',
          },
        },
      ],
      defaultProjectName: 'AgentWorks',
    })

    expect(items.map(i => i.kind)).toEqual(['approval', 'waiting', 'choice', 'team'])
    expect(items[0].stepStat?.label).toBe('Last step: 7 turns · $0.31')
    expect(items[1].stepStat?.heavy).toBe(true)
    expect(items.some(i => i.id === 'team:need-other')).toBe(false)
  })

  it('excludes archived and read-only teammate tabs from unified needs', () => {
    const archivedTab: ChatTab = {
      tabId: 'tab-archived',
      name: 'Archived chat',
      sessionId: 'session-archived',
      isStreaming: false,
      metadata: { agentProfileTabPinned: false },
      createdAt: 1,
      lastAccessedAt: 1,
    } as ChatTab

    const teammateTab: ChatTab = {
      tabId: 'tab-teammate',
      name: 'Teammate chat',
      sessionId: 'session-teammate',
      isStreaming: false,
      metadata: { agentProfileTabCanWrite: false },
      createdAt: 1,
      lastAccessedAt: 1,
    } as ChatTab

    const choiceEvents: PollingEvent[] = [
      { id: 'u1', type: 'user_message', timestamp: '2026-11-30T00:00:00Z', data: { data: { content: 'Check' } } },
      {
        id: 'c1',
        type: 'unified_completion',
        timestamp: '2026-11-30T00:01:00Z',
        data: {
          data: {
            content: 'Done.\n```next\n{"summary":"Done.","question":"Continue?","options":["Yes","No"]}\n```',
          },
        },
      },
    ]

    const items = collectUnifiedNeeds({
      chatTabs: { 'tab-archived': archivedTab, 'tab-teammate': teammateTab },
      tabEvents: { 'session-archived': choiceEvents, 'session-teammate': choiceEvents },
      activeSessions: [
        {
          session_id: 'session-archived',
          status: 'completed',
          runtime_state: { next_card: { event_id: 'c1', summary: 'Done.', question: 'Continue?', options: [{ text: 'Yes' }, { text: 'No' }] }, next_card_waiting: true },
        } as ActiveSessionInfo,
        {
          session_id: 'session-teammate',
          status: 'completed',
          runtime_state: { next_card: { event_id: 'c1', summary: 'Done.', question: 'Continue?', options: [{ text: 'Yes' }, { text: 'No' }] }, next_card_waiting: true },
        } as ActiveSessionInfo,
      ],
      teamNeeds: [],
    })
    expect(items).toEqual([])
  })

  it('filters by project scope and formats short relative timestamps', () => {
    expect(matchesMobileScope('proj-b', 'all', 'proj-a')).toBe(true)
    expect(matchesMobileScope('proj-a', 'current', 'proj-a')).toBe(true)
    expect(matchesMobileScope('proj-b', 'current', 'proj-a')).toBe(false)

    const now = Date.parse('2026-11-30T12:00:00Z')
    expect(formatRelativeTimeShort(now - 20_000, now)).toBe('just now')
    expect(formatRelativeTimeShort(now - 5 * 60_000, now)).toBe('5m ago')
    expect(formatRelativeTimeShort(now - 3 * 3600_000, now)).toBe('3h ago')
    expect(formatRelativeTimeShort(now - 48 * 3600_000, now)).toBe('2d ago')
  })

  it('extracts a clean one-line summary stripping next blocks and falling back to session last_line', () => {
    const events: PollingEvent[] = [
      { id: 'u1', type: 'user_message', timestamp: '2026-11-30T11:00:00Z', data: { data: { content: 'Go' } } },
      {
        id: 'c1',
        type: 'unified_completion',
        timestamp: '2026-11-30T11:01:00Z',
        data: {
          data: {
            content: '## Merged PR #4963 cleanly.\n\n```next\n{"summary":"Done","question":"Deploy?","options":["Yes"]}\n```',
          },
        },
      },
    ]
    expect(extractLatestAssistantSummary(events, null, 'completed')).toBe('Merged PR #4963 cleanly.')
    expect(extractLatestAssistantSummary([], { last_line: 'Build exited with status 1.' }, 'failed')).toBe(
      'Build exited with status 1.',
    )
    expect(extractLatestAssistantSummary([], null, 'failed')).toContain('error')
    // Lone closing code fences / dividers from session.last_line must not render as blank code blocks (#5770, #6387)
    expect(extractLatestAssistantSummary([], { last_line: '```' }, 'completed')).toBe('')
    expect(extractLatestAssistantSummary([], { last_line: '---' }, 'completed')).toBe('')
    expect(extractTurnContext([], { last_line: '```' })).toEqual({})
    expect(extractTurnContext([], { last_line: '```json' })).toEqual({})

    // Assistant replies carried in llm_generation_end or assistant_message (e.g. durable view=messages preview)
    const msgEvents: PollingEvent[] = [
      { id: 'u2', type: 'user_message', timestamp: '2026-11-30T11:02:00Z', data: { data: { content: 'Check status' } } },
      {
        id: 'a2',
        type: 'assistant_message',
        timestamp: '2026-11-30T11:03:00Z',
        data: { data: { content: [{ type: 'text', text: 'All 4 services are healthy.' }] } },
      },
      { id: 'e2', type: 'conversation_end', timestamp: '2026-11-30T11:03:01Z', data: {} },
    ]
    expect(extractLatestAssistantSummary(msgEvents, null, 'completed')).toBe('All 4 services are healthy.')
    expect(extractTurnContext(msgEvents, null)).toEqual({
      userMessage: 'Check status',
      assistantMessage: 'All 4 services are healthy.',
    })
  })

  it('collects recently finished turns across projects with scope filtering, unread state, and exclusions', () => {
    const now = Date.parse('2026-11-30T12:00:00Z')
    const twoMinsAgo = new Date(now - 2 * 60_000).toISOString()
    const tenMinsAgo = new Date(now - 10 * 60_000).toISOString()
    const thirtyHoursAgo = new Date(now - 30 * 3600_000).toISOString()

    const archivedTab: ChatTab = {
      tabId: 'tab-arch',
      name: 'Old agent',
      sessionId: 'sess-archived',
      isStreaming: false,
      metadata: { agentProfileProjectId: 'proj-a', agentProfileTabPinned: false },
      createdAt: 1,
      lastAccessedAt: 1,
    } as ChatTab

    const openTab: ChatTab = {
      tabId: 'tab-open',
      name: 'Mobile Companion',
      sessionId: 'paired-mac-proj-a.conv-1',
      isStreaming: false,
      metadata: { agentProfileProjectId: 'proj-a', agentProfileChatLocation: 'mac' },
      createdAt: 1,
      lastAccessedAt: 1,
    } as ChatTab

    const sessions: ActiveSessionInfo[] = [
      // Current project Mac completed turn (unread)
      {
        session_id: 'paired-mac-proj-a.conv-1',
        crew_project_id: 'proj-a',
        preset_name: 'Project Alpha',
        title: 'Mobile Companion',
        status: 'completed',
        display_status: 'idle',
        last_activity: twoMinsAgo,
        last_line: 'Published mockup for review.',
        turn_count: 4,
        cost_usd: 0.16,
        runtime_state: { phase: 'completed', completed_at: twoMinsAgo } as ActiveSessionInfo['runtime_state'],
      } as ActiveSessionInfo,
      // Second project failed turn (already read)
      {
        session_id: 'paired-mac-proj-b.conv-2',
        crew_project_id: 'proj-b',
        preset_name: 'Project Beta',
        title: 'Deploy Watcher',
        status: 'failed',
        display_status: 'idle',
        last_activity: tenMinsAgo,
        last_line: 'Verify failed on lint step.',
        runtime_state: { phase: 'failed', completed_at: tenMinsAgo } as ActiveSessionInfo['runtime_state'],
      } as ActiveSessionInfo,
      // Currently running -> must NOT appear in Recently finished
      {
        session_id: 'sess-running',
        crew_project_id: 'proj-b',
        preset_name: 'Project Beta',
        title: 'Busy Agent',
        status: 'running',
        display_status: 'busy',
        last_activity: twoMinsAgo,
        runtime_state: { phase: 'running' } as ActiveSessionInfo['runtime_state'],
      } as ActiveSessionInfo,
      // Archived tab -> excluded
      {
        session_id: 'sess-archived',
        crew_project_id: 'proj-a',
        status: 'completed',
        display_status: 'idle',
        last_activity: twoMinsAgo,
        runtime_state: { phase: 'completed', completed_at: twoMinsAgo } as ActiveSessionInfo['runtime_state'],
      } as ActiveSessionInfo,
      // Older than 24h -> excluded
      {
        session_id: 'sess-stale',
        crew_project_id: 'proj-a',
        status: 'completed',
        display_status: 'idle',
        last_activity: thirtyHoursAgo,
        runtime_state: { phase: 'completed', completed_at: thirtyHoursAgo } as ActiveSessionInfo['runtime_state'],
      } as ActiveSessionInfo,
      // Excluded because it already has a Needs-you card
      {
        session_id: 'sess-in-needs',
        crew_project_id: 'proj-a',
        status: 'completed',
        display_status: 'idle',
        last_activity: twoMinsAgo,
        runtime_state: { phase: 'completed', completed_at: twoMinsAgo } as ActiveSessionInfo['runtime_state'],
      } as ActiveSessionInfo,
    ]

    const allScope = collectRecentlyFinished({
      chatTabs: { 'tab-arch': archivedTab, 'tab-open': openTab },
      tabEvents: {},
      activeSessions: sessions,
      excludeSessionIds: new Set(['sess-in-needs']),
      seenFinishedAt: { 'paired-mac-proj-b.conv-2': Date.parse(tenMinsAgo) },
      scope: 'all',
      currentProjectId: 'proj-a',
      defaultProjectName: 'Project Alpha',
      now,
    })

    expect(allScope.map(i => i.sessionId)).toEqual(['paired-mac-proj-a.conv-1', 'paired-mac-proj-b.conv-2'])
    expect(allScope[0]).toMatchObject({
      agentName: 'Mobile Companion',
      projectId: 'proj-a',
      projectName: 'Project Alpha',
      outcome: 'completed',
      unread: true,
      summary: 'Published mockup for review.',
    })
    expect(allScope[1]).toMatchObject({
      agentName: 'Deploy Watcher',
      projectId: 'proj-b',
      projectName: 'Project Beta',
      outcome: 'failed',
      unread: false,
      summary: 'Verify failed on lint step.',
    })

    const currentOnly = collectRecentlyFinished({
      chatTabs: { 'tab-arch': archivedTab, 'tab-open': openTab },
      tabEvents: {},
      activeSessions: sessions,
      excludeSessionIds: new Set(['sess-in-needs']),
      seenFinishedAt: {},
      scope: 'current',
      currentProjectId: 'proj-a',
      defaultProjectName: 'Project Alpha',
      now,
    })

    expect(currentOnly.map(i => i.sessionId)).toEqual(['paired-mac-proj-a.conv-1'])
  })

  it('deduplicates Recently finished to keep only the latest chat per agent within each project (#5575)', () => {
    const now = Date.parse('2026-12-04T09:00:00Z')
    const oneMinAgo = new Date(now - 60_000).toISOString()
    const tenMinsAgo = new Date(now - 10 * 60_000).toISOString()
    const twoHoursAgo = new Date(now - 2 * 60 * 60_000).toISOString()

    const sessions: ActiveSessionInfo[] = [
      // Same chat agent ("Dev Agent") in proj-a with 3 finished sessions -> keep only newest
      {
        session_id: 'paired-mac-proj-a.conv-oldest',
        crew_project_id: 'proj-a',
        preset_name: 'Project Alpha',
        title: 'Dev Agent',
        status: 'completed',
        display_status: 'idle',
        last_activity: twoHoursAgo,
        last_line: 'Oldest reply',
        runtime_state: { phase: 'completed', completed_at: twoHoursAgo } as ActiveSessionInfo['runtime_state'],
      } as ActiveSessionInfo,
      {
        session_id: 'paired-mac-proj-a.conv-latest',
        crew_project_id: 'proj-a',
        preset_name: 'Project Alpha',
        title: 'Dev Agent',
        status: 'completed',
        display_status: 'idle',
        last_activity: oneMinAgo,
        last_line: 'Latest reply',
        runtime_state: { phase: 'completed', completed_at: oneMinAgo } as ActiveSessionInfo['runtime_state'],
      } as ActiveSessionInfo,
      {
        session_id: 'paired-mac-proj-a.conv-mid',
        crew_project_id: 'proj-a',
        preset_name: 'Project Alpha',
        title: 'dev agent',
        status: 'completed',
        display_status: 'idle',
        last_activity: tenMinsAgo,
        last_line: 'Middle reply',
        runtime_state: { phase: 'completed', completed_at: tenMinsAgo } as ActiveSessionInfo['runtime_state'],
      } as ActiveSessionInfo,
      // Same agent name in a DIFFERENT project -> must NOT be collapsed with proj-a
      {
        session_id: 'paired-mac-proj-b.conv-1',
        crew_project_id: 'proj-b',
        preset_name: 'Project Beta',
        title: 'Dev Agent',
        status: 'completed',
        display_status: 'idle',
        last_activity: tenMinsAgo,
        last_line: 'Beta reply',
        runtime_state: { phase: 'completed', completed_at: tenMinsAgo } as ActiveSessionInfo['runtime_state'],
      } as ActiveSessionInfo,
      // Agent whose newer session is currently running -> older finished session must be hidden
      {
        session_id: 'paired-mac-proj-a.busy-old',
        crew_project_id: 'proj-a',
        preset_name: 'Project Alpha',
        title: 'Release Bot',
        status: 'completed',
        display_status: 'idle',
        last_activity: tenMinsAgo,
        last_line: 'Earlier release',
        runtime_state: { phase: 'completed', completed_at: tenMinsAgo } as ActiveSessionInfo['runtime_state'],
      } as ActiveSessionInfo,
      {
        session_id: 'paired-mac-proj-a.busy-now',
        crew_project_id: 'proj-a',
        preset_name: 'Project Alpha',
        title: 'Release Bot',
        status: 'running',
        display_status: 'busy',
        last_activity: oneMinAgo,
        runtime_state: { phase: 'running' } as ActiveSessionInfo['runtime_state'],
      } as ActiveSessionInfo,
      // Generic unnamed sessions with distinct IDs -> stay separate
      {
        session_id: 'sess-anon-1',
        crew_project_id: 'proj-a',
        preset_name: 'Project Alpha',
        title: 'Agent',
        status: 'completed',
        display_status: 'idle',
        last_activity: twoHoursAgo,
        runtime_state: { phase: 'completed', completed_at: twoHoursAgo } as ActiveSessionInfo['runtime_state'],
      } as ActiveSessionInfo,
      {
        session_id: 'sess-anon-2',
        crew_project_id: 'proj-a',
        preset_name: 'Project Alpha',
        title: 'Agent',
        status: 'completed',
        display_status: 'idle',
        last_activity: tenMinsAgo,
        runtime_state: { phase: 'completed', completed_at: tenMinsAgo } as ActiveSessionInfo['runtime_state'],
      } as ActiveSessionInfo,
    ]

    const result = collectRecentlyFinished({
      chatTabs: {},
      tabEvents: {},
      activeSessions: sessions,
      scope: 'all',
      currentProjectId: 'proj-a',
      defaultProjectName: 'Project Alpha',
      now,
    })

    expect(result.map(i => i.sessionId)).toEqual([
      'paired-mac-proj-a.conv-latest',
      'paired-mac-proj-b.conv-1',
      'sess-anon-2',
      'sess-anon-1',
    ])
    expect(result[0].summary).toBe('Latest reply')
  })

  it('extracts user message and formatted AI response (stripping next blocks and transport wrappers) for Needs-you cards', () => {
    const events: PollingEvent[] = [
      {
        id: 'u-old',
        type: 'user_message',
        timestamp: '2026-12-03T10:00:00Z',
        data: { data: { content: 'Earlier question' } },
      },
      {
        id: 'a-old',
        type: 'unified_completion',
        timestamp: '2026-12-03T10:01:00Z',
        data: { data: { content: 'Earlier answer' } },
      },
      {
        id: 'u-curr',
        type: 'user_message',
        timestamp: '2026-12-03T11:00:00Z',
        data: {
          data: {
            content:
              '[AGENTWORKS SESSION]\nNote\n[/AGENTWORKS SESSION]\n\n[USER MESSAGE]\nCompare webhook retry options.\n\n⚙️ Turn context: Current local time: Thu',
          },
        },
      },
      {
        id: 'a-curr',
        type: 'unified_completion',
        timestamp: '2026-12-03T11:02:00Z',
        data: {
          data: {
            content:
              'Inspected logs.\n\n- **Exponential**: 15s -> 45s -> 2m\n- **Fixed**: 30s\n\n```next\n{"summary":"Two options.","question":"Which strategy?","options":["Exponential","Fixed"]}\n```',
          },
        },
      },
    ]

    const ctx = extractTurnContext(events, null, 'a-curr')
    expect(ctx).toEqual({
      userMessage: 'Compare webhook retry options.',
      assistantMessage: 'Inspected logs.\n\n- **Exponential**: 15s -> 45s -> 2m\n- **Fixed**: 30s',
    })

    // Remote waiting fallback when tabEvents are not mounted yet
    const fallback = extractTurnContext([], {
      query: 'Backfill missing timezones.\n\n⚙️ Chat settings: concise',
      last_line: 'Found 142 workspaces to update.',
    })
    expect(fallback).toEqual({
      userMessage: 'Backfill missing timezones.',
      assistantMessage: 'Found 142 workspaces to update.',
    })

    // Verify collectUnifiedNeeds attaches turnContext to choice, approval, and waiting items
    const tabChoice: ChatTab = {
      tabId: 'tab-choice',
      name: 'Billing Agent',
      sessionId: 'sess-choice',
      isStreaming: false,
      createdAt: 1,
      lastAccessedAt: 1,
    } as ChatTab
    const needs = collectUnifiedNeeds({
      chatTabs: { 'tab-choice': tabChoice },
      tabEvents: { 'sess-choice': events },
      activeSessions: [
        {
          session_id: 'sess-choice',
          status: 'completed',
          runtime_state: {
            next_card: {
              event_id: 'a-curr',
              summary: 'Compared retry options.',
              question: 'Which backoff?',
              options: [{ text: 'Exponential' }, { text: 'Fixed' }],
            },
            next_card_waiting: true,
          },
        } as ActiveSessionInfo,
        {
          session_id: 'sess-remote',
          title: 'Sync Agent',
          status: 'waiting',
          needs_user_input: true,
          query: 'Run nightly sync',
          waiting_message: 'Confirm before updating records.',
        } as ActiveSessionInfo,
      ],
      teamNeeds: [],
    })
    const waitingItem = needs.find(i => i.kind === 'waiting')
    const choiceItem = needs.find(i => i.kind === 'choice')
    expect(waitingItem && waitingItem.kind === 'waiting' ? waitingItem.turnContext.userMessage : '').toBe('Run nightly sync')
    expect(choiceItem && choiceItem.kind === 'choice' ? choiceItem.turnContext : undefined).toEqual({
      userMessage: 'Compare webhook retry options.',
      assistantMessage: 'Inspected logs.\n\n- **Exponential**: 15s -> 45s -> 2m\n- **Fixed**: 30s',
    })
  })

  it('promotes unread finished turns into Needs you below blocking/choice/team items with turnContext and zero duplication (#5755)', () => {
    const now = Date.parse('2026-12-05T12:00:00Z')
    const oneMinAgo = new Date(now - 60_000).toISOString()
    const fiveMinsAgo = new Date(now - 5 * 60_000).toISOString()
    const tenMinsAgo = new Date(now - 10 * 60_000).toISOString()

    const tabChoice: ChatTab = {
      tabId: 'tab-choice',
      name: 'Design Agent',
      sessionId: 'sess-choice',
      isStreaming: false,
      metadata: { agentProfileProjectId: 'proj-a' },
      createdAt: 1,
      lastAccessedAt: 1,
    } as ChatTab

    const tabUnreadNew: ChatTab = {
      tabId: 'tab-unread-new',
      name: 'Backend Agent',
      sessionId: 'sess-unread-new',
      isStreaming: false,
      metadata: { agentProfileProjectId: 'proj-a' },
      createdAt: 1,
      lastAccessedAt: 1,
    } as ChatTab

    const choiceEvents: PollingEvent[] = [
      { id: 'u-c', type: 'user_message', timestamp: tenMinsAgo, data: { data: { content: 'Pick layout' } } },
      {
        id: 'a-c',
        type: 'unified_completion',
        timestamp: fiveMinsAgo,
        data: {
          data: {
            content: 'Ready.\n```next\n{"summary":"Two layouts.","question":"Which?","options":["A","B"]}\n```',
          },
        },
      },
    ]

    const unreadEvents: PollingEvent[] = [
      { id: 'u-1', type: 'user_message', timestamp: fiveMinsAgo, data: { data: { content: 'Why did the webhook retry?' } } },
      {
        id: 'a-1',
        type: 'unified_completion',
        timestamp: oneMinAgo,
        data: { data: { content: 'Downstream timed out with 504; the third retry succeeded with no data loss.' } },
      },
    ]

    const sessions: ActiveSessionInfo[] = [
      {
        session_id: 'sess-choice',
        crew_project_id: 'proj-a',
        preset_name: 'Project Alpha',
        title: 'Design Agent',
        status: 'completed',
        display_status: 'idle',
        last_activity: fiveMinsAgo,
        last_line: 'Ready.',
        runtime_state: {
          phase: 'completed',
          completed_at: fiveMinsAgo,
          next_card: { event_id: 'a-c', summary: 'Two layouts.', question: 'Which?', options: [{ text: 'A' }, { text: 'B' }] },
          next_card_waiting: true,
        } as ActiveSessionInfo['runtime_state'],
      } as ActiveSessionInfo,
      {
        session_id: 'sess-unread-new',
        crew_project_id: 'proj-a',
        preset_name: 'Project Alpha',
        title: 'Backend Agent',
        status: 'completed',
        display_status: 'idle',
        last_activity: oneMinAgo,
        query: 'Why did the webhook retry?',
        last_line: 'Downstream timed out with 504; the third retry succeeded with no data loss.',
        runtime_state: { phase: 'completed', completed_at: oneMinAgo } as ActiveSessionInfo['runtime_state'],
      } as ActiveSessionInfo,
      {
        session_id: 'sess-unread-failed',
        crew_project_id: 'proj-b',
        preset_name: 'Project Beta',
        title: 'Release Agent',
        status: 'failed',
        display_status: 'idle',
        last_activity: fiveMinsAgo,
        query: 'Verify release branch',
        last_line: 'go vet failed on missing import.',
        runtime_state: { phase: 'failed', completed_at: fiveMinsAgo } as ActiveSessionInfo['runtime_state'],
      } as ActiveSessionInfo,
      {
        session_id: 'sess-already-read',
        crew_project_id: 'proj-a',
        preset_name: 'Project Alpha',
        title: 'Docs Agent',
        status: 'completed',
        display_status: 'idle',
        last_activity: tenMinsAgo,
        last_line: 'Updated changelog.',
        runtime_state: { phase: 'completed', completed_at: tenMinsAgo } as ActiveSessionInfo['runtime_state'],
      } as ActiveSessionInfo,
    ]

    const baseNeeds = collectUnifiedNeeds({
      chatTabs: { 'tab-choice': tabChoice, 'tab-unread-new': tabUnreadNew },
      tabEvents: { 'sess-choice': choiceEvents, 'sess-unread-new': unreadEvents },
      activeSessions: [sessions[0]],
      teamNeeds: [],
      currentProjectId: 'proj-a',
      defaultProjectName: 'Project Alpha',
    })

    const finished = collectRecentlyFinished({
      chatTabs: { 'tab-choice': tabChoice, 'tab-unread-new': tabUnreadNew },
      tabEvents: { 'sess-choice': choiceEvents, 'sess-unread-new': unreadEvents },
      activeSessions: sessions,
      excludeSessionIds: new Set(baseNeeds.filter(i => i.kind !== 'team').map(i => i.sessionId)),
      seenFinishedAt: { 'sess-already-read': Date.parse(tenMinsAgo) },
      scope: 'all',
      currentProjectId: 'proj-a',
      defaultProjectName: 'Project Alpha',
      now,
    })

    const merged = promoteUnreadNeeds(baseNeeds, finished)
    // Order: choice first, then unread failed turns only; normal completed replies stay in Recent agents (3h) (#6428).
    expect(merged.map(i => `${i.kind}:${i.kind !== 'team' ? i.sessionId : i.id}`)).toEqual([
      'choice:sess-choice',
      'unread:sess-unread-failed',
    ])

    const failedUnread = merged[1]
    expect(failedUnread.kind).toBe('unread')
    if (failedUnread.kind === 'unread') {
      expect(failedUnread.outcome).toBe('failed')
      expect(failedUnread.turnContext).toEqual({
        userMessage: 'Verify release branch',
        assistantMessage: 'go vet failed on missing import.',
      })
    }

    // Recent agents below Needs you gets all non-promoted finished turns (completed + already-read), zero duplication.
    const recentOnly = finished.filter(item => !(item.unread && item.outcome === 'failed'))
    expect(recentOnly.map(i => i.sessionId)).toEqual(['sess-unread-new', 'sess-already-read'])

    // Once the failed turn is marked read, it leaves Needs you and settles into Recent agents.
    const finishedAfterRead = collectRecentlyFinished({
      chatTabs: { 'tab-choice': tabChoice, 'tab-unread-new': tabUnreadNew },
      tabEvents: { 'sess-choice': choiceEvents, 'sess-unread-new': unreadEvents },
      activeSessions: sessions,
      excludeSessionIds: new Set(baseNeeds.filter(i => i.kind !== 'team').map(i => i.sessionId)),
      seenFinishedAt: {
        'sess-already-read': Date.parse(tenMinsAgo),
        'sess-unread-failed': Date.parse(fiveMinsAgo),
      },
      scope: 'all',
      currentProjectId: 'proj-a',
      defaultProjectName: 'Project Alpha',
      now,
    })
    const mergedAfterRead = promoteUnreadNeeds(baseNeeds, finishedAfterRead)
    expect(mergedAfterRead.map(i => `${i.kind}:${i.kind !== 'team' ? i.sessionId : i.id}`)).toEqual([
      'choice:sess-choice',
    ])
    expect(finishedAfterRead.filter(i => !(i.unread && i.outcome === 'failed')).map(i => i.sessionId)).toEqual([
      'sess-unread-new',
      'sess-unread-failed',
      'sess-already-read',
    ])
  })

  it('collects recent agents within the last 3 hours from project history and read finished turns, excluding duplicates and older chats (#6397)', () => {
    const now = Date.parse('2026-12-08T12:00:00Z')
    const twentyMinsAgo = new Date(now - 20 * 60_000).toISOString()
    const twoHoursAgo = new Date(now - 2 * 3600_000).toISOString()
    const fiveHoursAgo = new Date(now - 5 * 3600_000).toISOString()

    const chatTabs: Record<string, ChatTab> = {
      'tab-recent-msg': {
        tabId: 'tab-recent-msg',
        name: 'UI Agent',
        sessionId: 'sess-ui',
        isStreaming: false,
        metadata: { agentProfileId: 'work', agentProfileProjectId: 'proj-a' },
        createdAt: 1,
        lastAccessedAt: 1,
      } as ChatTab,
      'tab-stale': {
        tabId: 'tab-stale',
        name: 'Stale Agent',
        sessionId: 'sess-stale',
        isStreaming: false,
        metadata: { agentProfileId: 'work', agentProfileProjectId: 'proj-a' },
        createdAt: 1,
        lastAccessedAt: now, // hydration access time must NOT qualify a 5h-old chat
      } as ChatTab,
      'tab-running': {
        tabId: 'tab-running',
        name: 'Running Agent',
        sessionId: 'sess-running',
        isStreaming: true,
        metadata: { agentProfileId: 'work', agentProfileProjectId: 'proj-a' },
        createdAt: 1,
        lastAccessedAt: 1,
      } as ChatTab,
    }

    const recent = collectRecentAgents({
      projectId: 'proj-a',
      projectName: 'Project Alpha',
      activeTabId: 'tab-recent-msg',
      activeSessionId: 'sess-ui',
      chatTabs,
      tabEvents: {
        'sess-ui': [
          { id: 'u1', type: 'user_message', timestamp: twoHoursAgo, data: { data: { content: 'Polish layout' } } },
          { id: 'a1', type: 'unified_completion', timestamp: twoHoursAgo, data: { data: { final_result: 'Updated spacing.' } } },
        ],
      },
      projectAgents: [
        { tabId: 'tab-recent-msg', name: 'UI Agent', lastMessageAt: twoHoursAgo, sessionId: 'sess-ui' },
        { tabId: 'tab-stale', name: 'Stale Agent', lastMessageAt: fiveHoursAgo, sessionId: 'sess-stale' },
        { tabId: 'tab-running', name: 'Running Agent', lastMessageAt: twentyMinsAgo, sessionId: 'sess-running' },
        { tabId: 'tab-archived', name: 'Archived Agent', sidebarHidden: true, lastMessageAt: twentyMinsAgo },
        { tabId: 'tab-peer', name: 'Teammate Agent', ownerId: 'peer-1', lastMessageAt: twentyMinsAgo },
      ],
      recentlyFinished: [
        {
          id: 'recent:sess-read',
          sessionId: 'sess-read',
          tabId: 'tab-read',
          projectId: 'proj-a',
          projectName: 'Project Alpha',
          agentName: 'Backend Agent',
          outcome: 'completed',
          finishedAtMs: Date.parse(twentyMinsAgo),
          summary: 'Migration ready.',
          stepStat: null,
          turnContext: {},
          unread: false,
        },
      ],
      excludeSessionIds: new Set(['sess-running']),
      excludeTabIds: new Set(['tab-running']),
      now,
    })

    expect(recent.map(r => r.agentName)).toEqual(['Backend Agent', 'UI Agent'])
    expect(recent[0].summary).toBe('Migration ready.')
    expect(recent[1].summary).toBe('Updated spacing.')
    expect(recent[1].isCurrent).toBe(true)
  })

  it('keeps a pending Next-step choice visible while a silent agent-message turn streams (#7512)', () => {
    const tabSilent: ChatTab = {
      tabId: 'tab-silent',
      name: 'Chat Agent',
      sessionId: 'sess-silent',
      isStreaming: true,
      metadata: { agentProfileProjectId: 'proj-a' },
      createdAt: 1,
      lastAccessedAt: 1,
    } as ChatTab
    const tabPerson: ChatTab = {
      tabId: 'tab-person',
      name: 'Busy Agent',
      sessionId: 'sess-person',
      isStreaming: true,
      metadata: { agentProfileProjectId: 'proj-a' },
      createdAt: 1,
      lastAccessedAt: 1,
    } as ChatTab
    const card = { event_id: 'reply-1', summary: 'PR ready.', question: 'What next?', options: [{ text: 'Merge' }, { text: 'Wait' }] }
    const needs = collectUnifiedNeeds({
      chatTabs: { 'tab-silent': tabSilent, 'tab-person': tabPerson },
      tabEvents: {},
      activeSessions: [
        {
          session_id: 'sess-silent',
          crew_project_id: 'proj-a',
          preset_name: 'Project Alpha',
          title: 'Chat Agent',
          status: 'running',
          runtime_state: { phase: 'running', silent_completion: true, next_card: card, next_card_waiting: true },
        } as ActiveSessionInfo,
        {
          session_id: 'sess-person',
          crew_project_id: 'proj-a',
          preset_name: 'Project Alpha',
          title: 'Busy Agent',
          status: 'running',
          runtime_state: { phase: 'running', silent_completion: false, next_card: card, next_card_waiting: true },
        } as ActiveSessionInfo,
      ],
      teamNeeds: [],
      currentProjectId: 'proj-a',
      defaultProjectName: 'Project Alpha',
    })
    expect(needs.map(n => (n.kind === 'choice' ? n.sessionId : n.kind))).toEqual(['sess-silent'])
    expect(needs[0].kind).toBe('choice')
  })
})
