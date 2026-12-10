// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import type { ConditionTrigger } from '../../api/conditionTriggers'
import type { CrewPanel } from '../../generated/crew-panel'
import type { PollingEvent } from '../../services/api-types'
import {
  emailSendTargetsByReply,
  slackReadTargetsByReply,
  summarizeProjectWatcherNudgeState,
} from '../../utils/slackWaits'
import { ChatWatcherNudgeBar } from './ChatWatcherNudgeBar'
import { ReplyEmailWatchOffers, ReplySlackReadOffers } from './ReplySlackWaits'

const mockState = vi.hoisted(() => ({
  triggers: [] as ConditionTrigger[],
  panel: undefined as CrewPanel | undefined,
  apiList: vi.fn(),
  watchSlack: vi.fn().mockResolvedValue({ id: 'cond-new' }),
  openCrewAccess: vi.fn(),
  sendWorkspacePaneMessageToChat: vi.fn().mockResolvedValue({}),
}))

vi.mock('../../api/conditionTriggers', () => ({
  conditionTriggersApi: {
    list: (...args: unknown[]) => mockState.apiList(...args),
    watchSlack: (...args: unknown[]) => mockState.watchSlack(...args),
    manage: vi.fn().mockResolvedValue({}),
    waitReplies: vi.fn().mockResolvedValue({}),
  },
  CONDITION_TRIGGERS_CHANGED_EVENT: 'agentworks:condition-triggers-changed',
}))

vi.mock('../../products/work/useCrewPanel', () => ({
  useCrewPanel: () => ({ data: mockState.panel, error: undefined, refresh: vi.fn() }),
}))

vi.mock('../../products/work/MacSharedAgents', () => ({
  openCrewAccess: (...args: unknown[]) => mockState.openCrewAccess(...args),
}))

vi.mock('../../stores/useChatStore', () => ({
  useChatStore: (select: (s: unknown) => unknown) =>
    select({
      chatTabs: {
        tab1: {
          tabId: 'tab1',
          sessionId: 'chat-1',
          metadata: { agentProfileId: 'work', agentProfileProjectId: 'proj-1' },
        },
      },
    }),
}))

vi.mock('../../stores/useAuthStore', async importOriginal => {
  const actual = await importOriginal<typeof import('../../stores/useAuthStore')>()
  return {
    ...actual,
    useAuthStore: (select: (s: unknown) => unknown) => select({ user: { id: 'user-1' } }),
  }
})

vi.mock('../../stores/useWorkspaceConnectionStore', async importOriginal => {
  const actual = await importOriginal<typeof import('../../stores/useWorkspaceConnectionStore')>()
  return {
    ...actual,
    useWorkspaceConnectionStore: (select: (s: unknown) => unknown) => select({ activeWorkspaceId: 'local' }),
  }
})

vi.mock('../../utils/workspacePaneChat', () => ({
  sendWorkspacePaneMessageToChat: (...args: unknown[]) => mockState.sendWorkspacePaneMessageToChat(...args),
  CHAT_FOCUS_COMPOSER_EVENT: 'chat-focus-composer',
}))

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

function makePanel(opts: {
  slack?: boolean
  github?: boolean
  gmail?: boolean
  autopilotMode?: 'auto' | 'ask' | 'off' | null
}): CrewPanel {
  const connectionRows = [
    ...(opts.slack ? [{ id: 'slack-acct', label: 'acme-team', destination: 'mcp:slack-account', connected: true }] : []),
    ...(opts.gmail ? [{ id: 'google', label: 'Google', destination: 'mcp:gmail', connected: true }] : []),
  ]
  const activityRows = opts.autopilotMode
    ? [{ id: 'tasks', label: 'Tasks', group: 'project-tasks', tasks_mode: opts.autopilotMode }]
    : []
  return {
    busy: false,
    details: {},
    mac_elsewhere: false,
    project: 'proj-1',
    workspace: 'Crew/proj-1',
    sections: [
      { id: 'connections', title: 'Connections', rows: connectionRows },
      { id: 'github', title: 'GitHub', rows: opts.github ? [{ id: 'gh', label: 'GitHub', connected: true }] : [] },
      { id: 'activity', title: 'Activity', rows: activityRows },
    ],
  }
}

let host: HTMLDivElement | null = null

beforeEach(() => {
  window.localStorage.clear()
  mockState.triggers = []
  mockState.panel = undefined
  mockState.apiList.mockImplementation(() => Promise.resolve({ triggers: mockState.triggers }))
})

afterEach(() => {
  host?.remove()
  host = null
  vi.clearAllMocks()
})

it('detects slack_read_messages with channel name, suppresses project-watched channels, and caps at 1 per turn', () => {
  const events: PollingEvent[] = [
    { id: 'u1', session_id: 'chat-1', type: 'user_message', timestamp: '2026-12-10T10:00:00Z' } as PollingEvent,
    {
      id: 't1',
      session_id: 'chat-1',
      type: 'tool_call_start',
      timestamp: '2026-12-10T10:00:01Z',
      data: {
        data: {
          tool_name: 'slack_c1__slack_read_messages',
          tool_params: { arguments: JSON.stringify({ channel_id: 'C0REL00001', channel_name: 'release-alerts' }) },
        },
      },
    } as unknown as PollingEvent,
    {
      id: 't2',
      session_id: 'chat-1',
      type: 'tool_call_start',
      timestamp: '2026-12-10T10:00:02Z',
      data: {
        data: {
          tool_name: 'slack_c1__slack_read_messages',
          tool_params: { arguments: JSON.stringify({ channel_id: 'C0WATCHED1', channel_name: 'already-watched' }) },
        },
      },
    } as unknown as PollingEvent,
    { id: 'r1', session_id: 'chat-1', type: 'agent_message', timestamp: '2026-12-10T10:00:05Z' } as PollingEvent,
  ]
  const activeProjectWatch: ConditionTrigger = {
    id: 'cond-other-chat',
    name: 'Watch Slack: #already-watched',
    enabled: true,
    cron_expression: '* * * * *',
    timezone: '',
    script: '',
    sha256: '',
    revision: 'rev-1',
    target: { kind: 'agent', chat_id: 'other' },
    reply_wait: { source: 'slack', session_id: 'chat-other', target_id: 'C0WATCHED1', ongoing: true },
  }
  const offers = slackReadTargetsByReply(events, new Set(['r1']), [activeProjectWatch], 'chat-1')
  expect(offers.get('r1')).toEqual([
    {
      key: 'C0REL00001:',
      channelId: 'C0REL00001',
      threadTs: undefined,
      label: '#release-alerts',
    },
  ])
})

it('ReplySlackReadOffers hides while streaming, supports Rules popover + persistent dismiss/Undo', async () => {
  const onStarted = vi.fn()
  const offer = { key: 'C0REL00001:', channelId: 'C0REL00001', label: '#release-alerts' }
  host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)

  // Suppressed while streaming
  await act(async () => {
    root.render(<ReplySlackReadOffers sessionId="chat-1" offers={[offer]} streaming onStarted={onStarted} />)
  })
  expect(host.querySelector('[data-testid="slack-read-offer-row"]')).toBeNull()

  // Visible when idle
  await act(async () => {
    root.render(<ReplySlackReadOffers sessionId="chat-1" offers={[offer]} streaming={false} onStarted={onStarted} />)
  })
  expect(host.textContent).toContain('#release-alerts')
  expect(host.textContent).toContain('Draft & ask')

  // Open Rules popover, select Auto (safe), click Start watching
  await act(async () => {
    ;(host!.querySelector('[data-testid="slack-read-offer-rules"]') as HTMLButtonElement).click()
  })
  expect(host.querySelector('[data-testid="slack-read-offer-rules-popover"]')).not.toBeNull()
  await act(async () => {
    ;(host!.querySelector('[data-testid="slack-read-offer-mode-safe"]') as HTMLButtonElement).click()
  })
  await act(async () => {
    ;(host!.querySelector('[data-testid="slack-read-offer-ongoing"]') as HTMLButtonElement).click()
  })
  expect(mockState.watchSlack).toHaveBeenCalledWith(
    'proj-1',
    expect.objectContaining({
      sessionId: 'chat-1',
      ongoing: true,
      replyMode: 'safe',
      autoReply: true,
      skipBots: true,
      skipSelf: true,
      target: { channel_id: 'C0REL00001', label: '#release-alerts' },
    }),
  )
  expect(onStarted).toHaveBeenCalledTimes(1)

  // Dismiss + Undo persistence
  const host2 = document.createElement('div')
  document.body.appendChild(host2)
  const root2 = createRoot(host2)
  await act(async () => {
    root2.render(<ReplySlackReadOffers sessionId="chat-1" offers={[offer]} />)
  })
  await act(async () => {
    ;(host2.querySelector('[data-testid="slack-read-offer-dismiss"]') as HTMLButtonElement).click()
  })
  expect(host2.querySelector('[data-testid="slack-read-offer-row"]')).toBeNull()
  expect(host2.querySelector('[data-testid="slack-read-offer-dismissed"]')).not.toBeNull()
  await act(async () => {
    ;(host2.querySelector('[data-testid="slack-read-offer-undo"]') as HTMLButtonElement).click()
  })
  expect(host2.querySelector('[data-testid="slack-read-offer-row"]')).not.toBeNull()
  host2.remove()
})

it('extracts gmail_send offers, suppresses when inbox watcher active, and sends 1-click watch prompt', async () => {
  const events: PollingEvent[] = [
    { id: 'u1', session_id: 'chat-1', type: 'user_message', timestamp: '2026-12-10T10:00:00Z' } as PollingEvent,
    {
      id: 't1',
      session_id: 'chat-1',
      type: 'tool_call_start',
      timestamp: '2026-12-10T10:00:01Z',
      data: {
        data: {
          tool_name: 'gmail_send',
          tool_params: { arguments: JSON.stringify({ to: 'billing@vendor.example.com', subject: 'Q4 Invoice' }) },
        },
      },
    } as unknown as PollingEvent,
    { id: 'r1', session_id: 'chat-1', type: 'agent_message', timestamp: '2026-12-10T10:00:05Z' } as PollingEvent,
  ]

  const offers = emailSendTargetsByReply(events, new Set(['r1']), [], 'chat-1')
  expect(offers.get('r1')).toHaveLength(1)
  expect(offers.get('r1')![0].recipient).toBe('billing@vendor.example.com')

  // Suppressed if an active Gmail Watcher already exists
  const activeGmail: ConditionTrigger = {
    id: 'cond-gmail',
    name: 'Gmail watch',
    enabled: true,
    check_mode: 'inbox',
    email_source: 'personal_gmail',
    cron_expression: '',
    timezone: '',
    script: 'watchers/gmail.py',
    sha256: 'abc',
    revision: 'rev-1',
    target: { kind: 'agent', chat_id: 'c1' },
  }
  expect(emailSendTargetsByReply(events, new Set(['r1']), [activeGmail], 'chat-1').size).toBe(0)

  host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  await act(async () => {
    root.render(<ReplyEmailWatchOffers sessionId="chat-1" offers={offers.get('r1')!} />)
  })
  expect(host.textContent).toContain('billing@vendor.example.com')
  await act(async () => {
    ;(host!.querySelector('[data-testid="email-watch-offer-start"]') as HTMLButtonElement).click()
  })
  expect(mockState.sendWorkspacePaneMessageToChat).toHaveBeenCalledWith(
    expect.objectContaining({
      tabId: 'tab1',
      message: expect.stringContaining('billing@vendor.example.com'),
    }),
  )
})

it('ChatWatcherNudgeBar shows First connect nudge only on empty chat with 0 watchers ever created, detects mcp:slack-account, and suppresses on active chats or Slack URLs', async () => {
  mockState.panel = makePanel({ slack: true, github: true, autopilotMode: null })
  mockState.triggers = []
  const onSendPrompt = vi.fn()

  host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)

  // Suppressed on active (non-empty) chats so it never stacks above TodoBar
  await act(async () => {
    root.render(
      <ChatWatcherNudgeBar
        projectId="proj-1"
        workspacePath="Crew/proj-1"
        sessionId="chat-1"
        draft=""
        isEmptyChat={false}
        onSendPrompt={onSendPrompt}
      />,
    )
  })
  expect(host.querySelector('[data-testid="watcher-nudge-first-connect"]')).toBeNull()

  // Shown on empty chat with Slack (mcp:slack-account) + GitHub detected
  await act(async () => {
    root.render(
      <ChatWatcherNudgeBar
        projectId="proj-1"
        workspacePath="Crew/proj-1"
        sessionId="chat-1"
        draft=""
        isEmptyChat
        onSendPrompt={onSendPrompt}
      />,
    )
  })
  expect(host.querySelector('[data-testid="watcher-nudge-first-connect"]')?.textContent).toContain('Slack channel or GitHub repo')

  // Suppressed when user pastes a Slack link (SlackWatchComposerChip owns that slot)
  await act(async () => {
    root.render(
      <ChatWatcherNudgeBar
        projectId="proj-1"
        workspacePath="Crew/proj-1"
        sessionId="chat-1"
        draft="https://example.slack.com/archives/C0CHAN0001/p1796284443679519"
        isEmptyChat
        onSendPrompt={onSendPrompt}
      />,
    )
  })
  expect(host.querySelector('[data-testid="watcher-nudge-first-connect"]')).toBeNull()

  // Visible again when draft cleared; pick GitHub source and start watching
  await act(async () => {
    root.render(
      <ChatWatcherNudgeBar
        projectId="proj-1"
        workspacePath="Crew/proj-1"
        sessionId="chat-1"
        draft=""
        isEmptyChat
        onSendPrompt={onSendPrompt}
      />,
    )
  })
  await act(async () => {
    ;(host!.querySelector('[data-testid="watcher-nudge-choose-source"]') as HTMLButtonElement).click()
  })
  expect(host.querySelector('[data-testid="watcher-nudge-source-picker"]')).not.toBeNull()
  await act(async () => {
    ;(host!.querySelector('[data-testid="watcher-nudge-source-github"]') as HTMLButtonElement).click()
  })
  await act(async () => {
    ;(host!.querySelector('[data-testid="watcher-nudge-start-source"]') as HTMLButtonElement).click()
  })
  expect(onSendPrompt).toHaveBeenCalledWith(expect.stringContaining('GitHub Watcher'))

  // Also suppressed when a project already has disabled/completed watchers (not a first-connect project)
  mockState.triggers = [{
    id: 'w-disabled',
    name: 'Paused Slack watch',
    enabled: false,
    cron_expression: '* * * * *',
    timezone: '',
    script: '',
    sha256: '',
    revision: 'r1',
    target: { kind: 'agent', chat_id: 'c1' },
  }]
  const summary = summarizeProjectWatcherNudgeState(mockState.triggers, mockState.panel)
  expect(summary.totalWatcherCount).toBe(1)
  expect(summary.activeWatcherCount).toBe(0)
})

it('ChatWatcherNudgeBar shows optional Autopilot bridge when 2+ ongoing Watchers run with Autopilot off, and honors Keep in chat only', async () => {
  mockState.panel = makePanel({ slack: true, gmail: true, autopilotMode: null })
  mockState.triggers = [
    {
      id: 'w1',
      name: 'Watch #release-alerts',
      enabled: true,
      cron_expression: '* * * * *',
      timezone: '',
      script: '',
      sha256: '',
      revision: 'r1',
      target: { kind: 'agent', chat_id: 'c1' },
      reply_wait: { source: 'slack', session_id: 'chat-1', target_id: 'C1', ongoing: true },
    },
    {
      id: 'w2',
      name: 'Watch Gmail support',
      enabled: true,
      check_mode: 'inbox',
      email_source: 'personal_gmail',
      cron_expression: '',
      timezone: '',
      script: 'watchers/gmail.py',
      sha256: 'abc',
      revision: 'r2',
      target: { kind: 'agent', chat_id: 'c1' },
    },
  ]

  const summary = summarizeProjectWatcherNudgeState(mockState.triggers, mockState.panel)
  expect(summary.ongoingWatcherCount).toBe(2)
  expect(summary.autopilotOn).toBe(false)

  host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  await act(async () => {
    root.render(
      <ChatWatcherNudgeBar
        projectId="proj-1"
        workspacePath="Crew/proj-1"
        sessionId="chat-1"
        draft=""
      />,
    )
  })
  expect(host.querySelector('[data-testid="watcher-nudge-autopilot-bridge"]')).not.toBeNull()
  expect(host.querySelector('[data-testid="watcher-nudge-first-connect"]')).toBeNull()

  // Keep in chat only permanently silences it and offers Undo
  await act(async () => {
    ;(host!.querySelector('[data-testid="watcher-nudge-keep-chat-only"]') as HTMLButtonElement).click()
  })
  expect(host.querySelector('[data-testid="watcher-nudge-autopilot-bridge"]')).toBeNull()
  expect(host.querySelector('[data-testid="watcher-nudge-undo-bar"]')).not.toBeNull()

  // Undo brings it back
  await act(async () => {
    ;(host!.querySelector('[data-testid="watcher-nudge-undo"]') as HTMLButtonElement).click()
  })
  expect(host.querySelector('[data-testid="watcher-nudge-autopilot-bridge"]')).not.toBeNull()
})
