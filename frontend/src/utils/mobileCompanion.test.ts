import { describe, expect, it } from 'vitest'
import type { ActiveSessionInfo, PollingEvent } from '../services/api-types'
import type { ChatTab } from '../stores/useChatStore'
import {
  collectUnifiedNeeds,
  extractLastStepStats,
  formatStepUsage,
  isMacRelayedSessionId,
  mobileCompanionTabFromSearch,
} from './mobileCompanion'

describe('mobileCompanion utilities', () => {
  it('parses valid mobile_tab query parameters and ignores invalid values', () => {
    expect(mobileCompanionTabFromSearch('?mobile_tab=needs')).toBe('needs')
    expect(mobileCompanionTabFromSearch('?agent=main&mobile_tab=changes')).toBe('changes')
    expect(mobileCompanionTabFromSearch('?mobile_tab=unknown')).toBeNull()
    expect(mobileCompanionTabFromSearch('')).toBeNull()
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
      activeSessions: [],
      teamNeeds: [],
    })
    expect(items).toEqual([])
  })
})
