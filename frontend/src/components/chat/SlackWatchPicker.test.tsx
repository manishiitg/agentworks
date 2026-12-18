// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, expect, it, vi } from 'vitest'
import type { ConditionTrigger } from '../../api/conditionTriggers'
import type { PollingEvent } from '../../services/api-types'
import { appWatchBadge, buildEditWatcherPrompt, buildFixWatcherPrompt, extractFirstSlackArchiveUrl, isManageableSessionWatch, isManageableSlackWait, parseSlackArchiveUrl, sessionWatchShortLabel, slackReadTargetsByReply } from '../../utils/slackWaits'
import { ReplySlackReadOffers } from './ReplySlackWaits'
import { ActiveSlackWatchList, SlackWatchComposerChip, WATCH_GOOGLE_APPS_CHAT_PROMPT, WATCH_LINEAR_CHAT_PROMPT, WATCH_NOTION_CHAT_PROMPT } from './SlackWatchPicker'

const api = vi.hoisted(() => ({
  list: vi.fn().mockResolvedValue({ triggers: [] }),
  watchSlack: vi.fn().mockResolvedValue({ id: 'cond-new' }),
  watchPR: vi.fn().mockResolvedValue({ id: 'cond-pr-new' }),
  manage: vi.fn().mockResolvedValue({}),
  waitReplies: vi.fn().mockResolvedValue({}),
}))

vi.mock('../../api/conditionTriggers', () => ({
  conditionTriggersApi: api,
  CONDITION_TRIGGERS_CHANGED_EVENT: 'agentworks:condition-triggers-changed',
}))
vi.mock('../../stores/useChatStore', () => ({
  useChatStore: (select: (s: unknown) => unknown) => select({
    chatTabs: { chat: { sessionId: 'chat-1', metadata: { agentProfileId: 'work', agentProfileProjectId: 'project-1' } } },
  }),
}))
vi.mock('../../stores/useProductSurfaceStore', () => ({
  useProductSurfaceStore: { getState: () => ({ setPendingWorkView: vi.fn() }) },
}))
vi.mock('../../hooks/useWorkspaceViewTarget', () => ({
  setWorkspaceViewTarget: vi.fn(),
}))

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

let host: HTMLDivElement | null = null
afterEach(() => {
  host?.remove()
  host = null
  vi.clearAllMocks()
})

it('parses Slack channel, thread, and DM archive URLs accurately', () => {
  expect(parseSlackArchiveUrl('https://example.slack.com/archives/C0CHAN0001/p1796284443679519')).toEqual({
    url: 'https://example.slack.com/archives/C0CHAN0001/p1796284443679519',
    channelId: 'C0CHAN0001',
    messageTs: '1796284443.679519',
    threadTs: '1796284443.679519',
    isDirect: false,
  })
  expect(parseSlackArchiveUrl('https://example.slack.com/archives/C0CHAN0001/p1796284800000100?thread_ts=1796284443.679519&cid=C0CHAN0001')).toEqual({
    url: 'https://example.slack.com/archives/C0CHAN0001/p1796284800000100?thread_ts=1796284443.679519&cid=C0CHAN0001',
    channelId: 'C0CHAN0001',
    messageTs: '1796284800.000100',
    threadTs: '1796284443.679519',
    isDirect: false,
  })
  expect(parseSlackArchiveUrl('https://example.slack.com/archives/D0DIRECT01/p1796284443679519')).toEqual({
    url: 'https://example.slack.com/archives/D0DIRECT01/p1796284443679519',
    channelId: 'D0DIRECT01',
    messageTs: '1796284443.679519',
    threadTs: undefined,
    isDirect: true,
  })
  expect(parseSlackArchiveUrl('https://evil.example.com/archives/C0CHAN0001/p1796284443679519')).toBeNull()
  expect(extractFirstSlackArchiveUrl('check this https://example.slack.com/archives/D0DIRECT01 please')?.channelId).toBe('D0DIRECT01')
})

it('extracts unread Slack read tool targets per reply and omits already-watched targets', () => {
  const events: PollingEvent[] = [
    { id: 'u1', session_id: 'chat-1', type: 'user_message', timestamp: '2026-12-06T10:00:00Z' } as PollingEvent,
    {
      id: 't1', session_id: 'chat-1', type: 'tool_call_start', timestamp: '2026-12-06T10:00:01Z',
      data: { data: { tool_name: 'slack_c-1__slack_read_thread', tool_params: { arguments: JSON.stringify({ channel_id: 'C0CHAN0001', message_ts: '1796284443.679519' }) } } },
    } as unknown as PollingEvent,
    {
      id: 't2', session_id: 'chat-1', type: 'tool_call_start', timestamp: '2026-12-06T10:00:02Z',
      data: { data: { tool_name: 'call_tool', tool_params: { arguments: JSON.stringify({ tool_name: 'slack_read_channel', arguments: { channel_id: 'D0DIRECT01' } }) } } },
    } as unknown as PollingEvent,
    { id: 'r1', session_id: 'chat-1', type: 'agent_message', timestamp: '2026-12-06T10:00:05Z' } as PollingEvent,
  ]
  const existing: ConditionTrigger[] = [{
    id: 'cond-1', name: 'DM', enabled: true, cron_expression: '* * * * *', timezone: '', script: '', sha256: '', revision: 'rev',
    target: { kind: 'agent', chat_id: 'abc' },
    reply_wait: { source: 'slack', session_id: 'chat-1', target_id: 'D0DIRECT01', ongoing: true },
  }]
  const offers = slackReadTargetsByReply(events, new Set(['r1']), existing, 'chat-1')
  expect(offers.get('r1')).toEqual([{
    key: 'C0CHAN0001:1796284443.679519',
    channelId: 'C0CHAN0001',
    threadTs: '1796284443.679519',
    label: 'Slack thread',
  }])
})

it('ActiveSlackWatchList pauses, resumes, deletes on Stop, and hands off adding a new watch (#7010)', async () => {
  const onChanged = vi.fn()
  const onAskWatchSlack = vi.fn()
  const onClose = vi.fn()
  const active: ConditionTrigger[] = [{
    id: 'cond-1', name: 'Watch Slack: #incidents', enabled: true, cron_expression: '* * * * *', timezone: '', script: '', sha256: '', revision: 'rev-1',
    target: { kind: 'agent', chat_id: 'abc' },
    reply_wait: { source: 'slack', session_id: 'chat-1', target_id: 'C0CHAN0001', label: '#incidents', ongoing: true },
  }]
  host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  await act(async () => {
    root.render(
      <ActiveSlackWatchList
        projectId="project-1"
        activeWaits={active}
        onChanged={onChanged}
        onAskWatchSlack={onAskWatchSlack}
        onClose={onClose}
      />,
    )
  })
  expect(host.textContent).toContain('#incidents')
  expect(host.textContent).toContain('Keep watching')

  // Pause toggles enabled=false
  const pauseBtn = host.querySelector('[data-testid="slack-watch-pause"]') as HTMLButtonElement
  await act(async () => pauseBtn.click())
  expect(api.manage).toHaveBeenCalledWith('project-1', 'update', 'cond-1', { enabled: false }, 'rev-1', 'work')
  expect(onChanged).toHaveBeenCalledTimes(1)

  // Re-render paused state: card remains visible with Paused label and Resume button
  api.manage.mockClear()
  const paused: ConditionTrigger[] = [{ ...active[0], enabled: false, revision: 'rev-2' }]
  await act(async () => {
    root.render(
      <ActiveSlackWatchList
        projectId="project-1"
        activeWaits={paused}
        onChanged={onChanged}
        onAskWatchSlack={onAskWatchSlack}
        onClose={onClose}
      />,
    )
  })
  expect(host.textContent).toContain('Paused · Keep watching')
  const resumeBtn = host.querySelector('[data-testid="slack-watch-resume"]') as HTMLButtonElement
  await act(async () => resumeBtn.click())
  expect(api.manage).toHaveBeenCalledWith('project-1', 'update', 'cond-1', { enabled: true }, 'rev-2', 'work')

  // Remove deletes permanently
  api.manage.mockClear()
  const stopBtn = host.querySelector('[data-testid="slack-watch-stop"]') as HTMLButtonElement
  expect(stopBtn.getAttribute('aria-label')).toBe('Remove')
  await act(async () => stopBtn.click())
  expect(api.manage).toHaveBeenCalledWith('project-1', 'delete', 'cond-1', undefined, 'rev-2', 'work')

  const addBtn = host.querySelector('[data-testid="active-slack-watch-add"]') as HTMLButtonElement
  await act(async () => addBtn.click())
  expect(onClose).toHaveBeenCalledTimes(1)
  expect(onAskWatchSlack).toHaveBeenCalledTimes(1)
})

it('ActiveSlackWatchList supports Pause all, Resume all, Stop all, and skips expired disabled watches (#7010)', async () => {
  const onChanged = vi.fn()
  const nowSec = Math.floor(Date.now() / 1000)
  const watches: ConditionTrigger[] = [
    {
      id: 'cond-a', name: 'Watch Slack: #dev', enabled: true, cron_expression: '* * * * *', timezone: '', script: '', sha256: '', revision: 'rev-a',
      target: { kind: 'agent', chat_id: 'abc' },
      reply_wait: { source: 'slack', session_id: 'chat-1', target_id: 'C0DEV001', label: '#dev', ongoing: true },
    },
    {
      id: 'cond-b', name: 'Watch Slack: #devtrackr', enabled: true, cron_expression: '* * * * *', timezone: '', script: '', sha256: '', revision: 'rev-b',
      target: { kind: 'agent', chat_id: 'abc' },
      reply_wait: { source: 'slack', session_id: 'chat-1', target_id: 'C0DEV002', label: '#devtrackr', ongoing: true },
    },
    {
      id: 'cond-expired', name: 'Watch Slack: #old', enabled: false, cron_expression: '* * * * *', timezone: '', script: '', sha256: '', revision: 'rev-old',
      target: { kind: 'agent', chat_id: 'abc' },
      reply_wait: { source: 'slack', session_id: 'chat-1', target_id: 'C0OLD001', label: '#old', ongoing: false, expires_at: nowSec - 60 },
    },
  ]
  expect(isManageableSlackWait(watches[0], nowSec * 1000)).toBe(true)
  expect(isManageableSlackWait(watches[2], nowSec * 1000)).toBe(false)

  host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  await act(async () => {
    root.render(<ActiveSlackWatchList projectId="project-1" activeWaits={watches} onChanged={onChanged} />)
  })
  expect(host.querySelectorAll('[data-testid="slack-active-watch-card"]')).toHaveLength(2)
  expect(host.textContent).not.toContain('#old')

  const pauseAllBtn = host.querySelector('[data-testid="slack-watch-pause-all"]') as HTMLButtonElement
  await act(async () => pauseAllBtn.click())
  expect(api.manage).toHaveBeenCalledWith('project-1', 'update', 'cond-a', { enabled: false }, 'rev-a', 'work')
  expect(api.manage).toHaveBeenCalledWith('project-1', 'update', 'cond-b', { enabled: false }, 'rev-b', 'work')

  api.manage.mockClear()
  const allPaused = watches.slice(0, 2).map(w => ({ ...w, enabled: false }))
  await act(async () => {
    root.render(<ActiveSlackWatchList projectId="project-1" activeWaits={allPaused} onChanged={onChanged} />)
  })
  expect(host.textContent).toContain('all paused')
  const resumeAllBtn = host.querySelector('[data-testid="slack-watch-resume-all"]') as HTMLButtonElement
  await act(async () => resumeAllBtn.click())
  expect(api.manage).toHaveBeenCalledWith('project-1', 'update', 'cond-a', { enabled: true }, 'rev-a', 'work')
  expect(api.manage).toHaveBeenCalledWith('project-1', 'update', 'cond-b', { enabled: true }, 'rev-b', 'work')

  api.manage.mockClear()
  const stopAllBtn = host.querySelector('[data-testid="slack-watch-stop-all"]') as HTMLButtonElement
  expect(stopAllBtn.textContent).toBe('Remove all')
  await act(async () => stopAllBtn.click())
  expect(api.manage).toHaveBeenCalledWith('project-1', 'delete', 'cond-a', undefined, 'rev-a', 'work')
  expect(api.manage).toHaveBeenCalledWith('project-1', 'delete', 'cond-b', undefined, 'rev-b', 'work')
})

it('SlackWatchComposerChip detects pasted Slack link client-side and starts watching in one click', async () => {
  const onStarted = vi.fn()
  host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  await act(async () => {
    root.render(
      <SlackWatchComposerChip
        projectId="project-1"
        sessionId="chat-1"
        draft="https://example.slack.com/archives/C0CHAN0001/p1796284443679519"
        onStarted={onStarted}
      />,
    )
  })

  expect(host.querySelector('[data-testid="slack-watch-composer-chip"]')?.textContent).toContain('Slack thread')
  const ongoingBtn = host.querySelector('[data-testid="slack-composer-watch-ongoing"]') as HTMLButtonElement
  await act(async () => ongoingBtn.click())

  expect(api.watchSlack).toHaveBeenCalledWith('project-1', expect.objectContaining({
    sessionId: 'chat-1',
    ongoing: true,
    target: expect.objectContaining({ channel_id: 'C0CHAN0001', thread_ts: '1796284443.679519', link: 'https://example.slack.com/archives/C0CHAN0001/p1796284443679519' }),
  }))
  expect(onStarted).toHaveBeenCalledWith('https://example.slack.com/archives/C0CHAN0001/p1796284443679519', 'Slack thread')
})

it('ActiveSlackWatchList groups threads per channel, promotes to whole channel, and updates reply rules (#6961)', async () => {
  const onChanged = vi.fn()
  const nowSec = Math.floor(Date.now() / 1000)
  const active: ConditionTrigger[] = [
    {
      id: 'cond-t1', name: 'Slack replies: #dev-qa', enabled: true, cron_expression: '* * * * *', timezone: '', script: '', sha256: '', revision: 'rev-1',
      target: { kind: 'agent', chat_id: 'abc' },
      reply_wait: { source: 'slack', session_id: 'chat-1', connection_id: 'slack_c1', target_id: 'C0DEVQA01', thread_id: '1796284443.000001', label: '#dev-qa', preview: 'Build 101 ready', expires_at: nowSec + 3600 },
    },
    {
      id: 'cond-t2', name: 'Slack replies: #dev-qa', enabled: true, cron_expression: '* * * * *', timezone: '', script: '', sha256: '', revision: 'rev-2',
      target: { kind: 'agent', chat_id: 'abc' },
      reply_wait: { source: 'slack', session_id: 'chat-1', connection_id: 'slack_c1', target_id: 'C0DEVQA01', thread_id: '1796284443.000002', label: '#dev-qa', preview: 'Build 102 ready', expires_at: nowSec + 3600 },
    },
  ]
  host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  await act(async () => {
    root.render(
      <ActiveSlackWatchList
        projectId="project-1"
        sessionId="chat-1"
        activeWaits={active}
        onChanged={onChanged}
      />,
    )
  })
  // Collapsed into 1 channel card for #dev-qa instead of 2 cards
  expect(host.querySelectorAll('[data-testid="slack-active-watch-card"]')).toHaveLength(1)
  expect(host.textContent).toContain('#dev-qa')
  expect(host.textContent).toContain('2 threads')
  expect(host.querySelector('[data-testid="slack-watch-mode-badge"]')?.textContent).toBe('Draft & ask')

  // Open Rules drawer and switch to Auto (safe)
  const rulesBtn = host.querySelector('[data-testid="slack-watch-rules-toggle"]') as HTMLButtonElement
  await act(async () => rulesBtn.click())
  const safeBtn = host.querySelector('[data-testid="slack-watch-mode-safe"]') as HTMLButtonElement
  await act(async () => safeBtn.click())
  expect(api.manage).toHaveBeenCalledWith('project-1', 'update', 'cond-t1', { reply_wait: expect.objectContaining({ reply_mode: 'safe', auto_reply: true }) }, 'rev-1', 'work')
  expect(api.manage).toHaveBeenCalledWith('project-1', 'update', 'cond-t2', { reply_wait: expect.objectContaining({ reply_mode: 'safe', auto_reply: true }) }, 'rev-2', 'work')

  // Promote 2 threads to 1 whole-channel ongoing watch
  api.manage.mockClear()
  api.watchSlack.mockClear()
  const promoteBtn = host.querySelector('[data-testid="slack-watch-promote-channel"]') as HTMLButtonElement
  await act(async () => promoteBtn.click())
  expect(api.watchSlack).toHaveBeenCalledWith('project-1', expect.objectContaining({
    sessionId: 'chat-1',
    ongoing: true,
    target: expect.objectContaining({ channel_id: 'C0DEVQA01', label: '#dev-qa' }),
  }))
  expect(api.manage).toHaveBeenCalledWith('project-1', 'delete', 'cond-t1', undefined, 'rev-1', 'work')
  expect(api.manage).toHaveBeenCalledWith('project-1', 'delete', 'cond-t2', undefined, 'rev-2', 'work')
})

it('ReplySlackReadOffers starts a 1-click watch for a Slack thread read during the turn', async () => {
  const onStarted = vi.fn()
  host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  await act(async () => {
    root.render(
      <ReplySlackReadOffers
        sessionId="chat-1"
        offers={[{ key: 'C0CHAN0001:1796284443.679519', channelId: 'C0CHAN0001', threadTs: '1796284443.679519', label: 'Slack thread' }]}
        onStarted={onStarted}
      />,
    )
  })
  const btn = host.querySelector('[data-testid="slack-read-offer-watch"]') as HTMLButtonElement
  await act(async () => btn.click())
  expect(api.watchSlack).toHaveBeenCalledWith('project-1', expect.objectContaining({
    sessionId: 'chat-1',
    ongoing: false,
    target: { channel_id: 'C0CHAN0001', thread_ts: '1796284443.679519' },
  }))
  expect(onStarted).toHaveBeenCalledTimes(1)
})

it('ActiveSlackWatchList unifies Slack, GitHub PR, and GitHub issue watches with Pause/Resume/Remove and mode/rules (#7035)', async () => {
  const onChanged = vi.fn()
  const nowSec = Math.floor(Date.now() / 1000)
  const watches: ConditionTrigger[] = [
    {
      id: 'cond-slack', name: 'Watch Slack: #dev', enabled: true, cron_expression: '* * * * *', timezone: '', script: '', sha256: '', revision: 'rev-s',
      target: { kind: 'agent', chat_id: 'abc' },
      reply_wait: { source: 'slack', session_id: 'chat-1', target_id: 'C0DEV001', label: '#dev', ongoing: true },
    },
    {
      id: 'cond-pr', name: 'Watch & fix until ready PR #42', enabled: true, cron_expression: '* * * * *', timezone: '', script: '', sha256: '', revision: 'rev-pr',
      target: { kind: 'agent', chat_id: 'abc' },
      github_pr: { repository: 'acme/app', number: 42, mode: 'ready', session_id: 'chat-1', worktree: 'wt-42' },
    },
    {
      id: 'cond-issue', name: 'GitHub issue: acme/app #17', enabled: false, cron_expression: '* * * * *', timezone: '', script: '', sha256: '', revision: 'rev-iss',
      target: { kind: 'agent', chat_id: 'abc' },
      reply_wait: { source: 'github_issue', session_id: 'chat-1', target_id: 'acme/app#17', label: 'acme/app #17', link: 'https://github.com/acme/app/issues/17', expires_at: nowSec + 3600 },
    },
  ]

  expect(isManageableSessionWatch(watches[1], nowSec * 1000)).toBe(true)
  expect(isManageableSessionWatch(watches[2], nowSec * 1000)).toBe(true)
  expect(sessionWatchShortLabel(watches[1])).toBe('PR #42')
  expect(sessionWatchShortLabel(watches[2])).toBe('Issue #17')

  host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  await act(async () => {
    root.render(<ActiveSlackWatchList projectId="project-1" sessionId="chat-1" activeWaits={watches} onChanged={onChanged} />)
  })

  expect(host.querySelectorAll('[data-testid="slack-active-watch-card"]')).toHaveLength(1)
  expect(host.querySelectorAll('[data-testid="github-pr-watch-card"]')).toHaveLength(1)
  expect(host.querySelectorAll('[data-testid="github-issue-watch-card"]')).toHaveLength(1)
  expect(host.textContent).toContain('2 active · 1 paused')
  expect(host.textContent).toContain('acme/app #42')
  expect(host.textContent).toContain('acme/app #17')

  // Switch GitHub PR mode from ready -> checks (creates new PR watch and deletes old)
  const prModeToggle = host.querySelector('[data-testid="github-pr-mode-toggle"]') as HTMLButtonElement
  await act(async () => prModeToggle.click())
  const checksBtn = host.querySelector('[data-testid="github-pr-mode-checks"]') as HTMLButtonElement
  await act(async () => checksBtn.click())
  expect(api.watchPR).toHaveBeenCalledWith('project-1', 'chat-1', { repository: 'acme/app', number: 42, worktree: 'wt-42' }, 'checks')
  expect(api.manage).toHaveBeenCalledWith('project-1', 'delete', 'cond-pr', undefined, 'rev-pr', 'work')

  // Pause GitHub PR watch
  api.manage.mockClear()
  const prPauseBtn = host.querySelector('[data-testid="github-pr-pause"]') as HTMLButtonElement
  await act(async () => prPauseBtn.click())
  expect(api.manage).toHaveBeenCalledWith('project-1', 'update', 'cond-pr', { enabled: false }, 'rev-pr', 'work')

  // Resume paused GitHub issue watch and update its reply mode
  api.manage.mockClear()
  const issueResumeBtn = host.querySelector('[data-testid="github-issue-resume"]') as HTMLButtonElement
  await act(async () => issueResumeBtn.click())
  expect(api.manage).toHaveBeenCalledWith('project-1', 'update', 'cond-issue', { enabled: true }, 'rev-iss', 'work')

  api.manage.mockClear()
  const issueRulesToggle = host.querySelector('[data-testid="github-issue-rules-toggle"]') as HTMLButtonElement
  await act(async () => issueRulesToggle.click())
  const issueSafeBtn = host.querySelector('[data-testid="github-issue-mode-safe"]') as HTMLButtonElement
  await act(async () => issueSafeBtn.click())
  expect(api.manage).toHaveBeenCalledWith('project-1', 'update', 'cond-issue', { reply_wait: expect.objectContaining({ reply_mode: 'safe', auto_reply: true }) }, 'rev-iss', 'work')

  // Unified Pause all pauses only enabled watches across Slack + GitHub
  api.manage.mockClear()
  const pauseAllBtn = host.querySelector('[data-testid="slack-watch-pause-all"]') as HTMLButtonElement
  await act(async () => pauseAllBtn.click())
  expect(api.manage).toHaveBeenCalledWith('project-1', 'update', 'cond-slack', { enabled: false }, 'rev-s', 'work')
  expect(api.manage).toHaveBeenCalledWith('project-1', 'update', 'cond-pr', { enabled: false }, 'rev-pr', 'work')
  expect(api.manage).not.toHaveBeenCalledWith('project-1', 'update', 'cond-issue', expect.anything(), expect.anything(), expect.anything())

  // Unified Remove all deletes all 3 watches
  api.manage.mockClear()
  const removeAllBtn = host.querySelector('[data-testid="slack-watch-stop-all"]') as HTMLButtonElement
  await act(async () => removeAllBtn.click())
  expect(api.manage).toHaveBeenCalledWith('project-1', 'delete', 'cond-slack', undefined, 'rev-s', 'work')
  expect(api.manage).toHaveBeenCalledWith('project-1', 'delete', 'cond-pr', undefined, 'rev-pr', 'work')
  expect(api.manage).toHaveBeenCalledWith('project-1', 'delete', 'cond-issue', undefined, 'rev-iss', 'work')
})

it('ActiveSlackWatchList renders Gmail, Linear, and Notion chat watchers and multi-app Watch more chips (#7046)', async () => {
  const onSendWatchPrompt = vi.fn()
  const onClose = vi.fn()
  const appWatches: ConditionTrigger[] = [
    {
      id: 'cond-gmail', name: 'Watch urgent Gmail', enabled: true, cron_expression: '', timezone: '', script: '', sha256: '', revision: 'rev-g',
      check_mode: 'inbox', email_source: 'personal_gmail',
      target: { kind: 'agent', chat_id: 'chat-a' },
    },
    {
      id: 'cond-linear', name: 'Linear bugs watcher', enabled: false, cron_expression: '*/5 * * * *', timezone: '', script: 'watchers/linear.py', sha256: '', revision: 'rev-l',
      target: { kind: 'agent', chat_id: 'chat-a' },
    },
    {
      id: 'cond-notion', name: 'Notion roadmap updates', enabled: true, cron_expression: '*/15 * * * *', timezone: '', script: 'watchers/notion.py', sha256: '', revision: 'rev-n',
      target: { kind: 'agent', chat_id: 'chat-a' },
    },
  ]

  expect(isManageableSessionWatch(appWatches[0])).toBe(true)
  expect(appWatchBadge(appWatches[0])).toEqual({ kind: 'gmail', label: 'Gmail' })
  expect(appWatchBadge(appWatches[1])).toEqual({ kind: 'linear', label: 'Linear' })
  expect(appWatchBadge(appWatches[2])).toEqual({ kind: 'notion', label: 'Notion' })
  expect(sessionWatchShortLabel(appWatches[0])).toBe('Gmail')

  host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  await act(async () => {
    root.render(
      <ActiveSlackWatchList
        projectId="project-1"
        sessionId="chat-1"
        activeWaits={appWatches}
        onSendWatchPrompt={onSendWatchPrompt}
        onClose={onClose}
      />,
    )
  })

  expect(host.querySelectorAll('[data-testid="app-watch-card"]')).toHaveLength(3)
  expect(host.textContent).toContain('Your Gmail · new mail')
  expect(host.textContent).toContain('Linear bugs watcher')
  expect(host.textContent).toContain('Notion roadmap updates')

  // Pause Gmail watcher, Resume Linear watcher, Remove Notion watcher
  const pauseBtns = host.querySelectorAll('[data-testid="app-watch-pause"]')
  await act(async () => (pauseBtns[0] as HTMLButtonElement).click())
  expect(api.manage).toHaveBeenCalledWith('project-1', 'update', 'cond-gmail', { enabled: false }, 'rev-g', 'work')

  api.manage.mockClear()
  const resumeBtn = host.querySelector('[data-testid="app-watch-resume"]') as HTMLButtonElement
  await act(async () => resumeBtn.click())
  expect(api.manage).toHaveBeenCalledWith('project-1', 'update', 'cond-linear', { enabled: true }, 'rev-l', 'work')

  api.manage.mockClear()
  const removeBtns = host.querySelectorAll('[data-testid="app-watch-remove"]')
  await act(async () => (removeBtns[2] as HTMLButtonElement).click())
  expect(api.manage).toHaveBeenCalledWith('project-1', 'delete', 'cond-notion', undefined, 'rev-n', 'work')

  // Multi-app Watch more chips send source-specific prompts
  await act(async () => (host!.querySelector('[data-testid="watch-add-google"]') as HTMLButtonElement).click())
  expect(onSendWatchPrompt).toHaveBeenLastCalledWith(WATCH_GOOGLE_APPS_CHAT_PROMPT)
  await act(async () => (host!.querySelector('[data-testid="watch-add-linear"]') as HTMLButtonElement).click())
  expect(onSendWatchPrompt).toHaveBeenLastCalledWith(WATCH_LINEAR_CHAT_PROMPT)
  await act(async () => (host!.querySelector('[data-testid="watch-add-notion"]') as HTMLButtonElement).click())
  expect(onSendWatchPrompt).toHaveBeenLastCalledWith(WATCH_NOTION_CHAT_PROMPT)
  expect(onClose).toHaveBeenCalledTimes(3)
})

it('ActiveSlackWatchList offers 1-click Fix with AI on failing watchers and Update with AI on custom watchers (#7061)', async () => {
  const onSendWatchPrompt = vi.fn()
  const onClose = vi.fn()
  const failing: ConditionTrigger[] = [
    {
      id: 'cond-slack-tasks',
      name: 'Slack -> Project tasks',
      enabled: true,
      cron_expression: '*/5 * * * *',
      timezone: '',
      script: 'watchers/cond-slack-tasks.py',
      sha256: '',
      revision: 'rev-err-1',
      last_status: 'error',
      last_error: 'events must be an array of at most 20 items',
      target: { kind: 'agent', chat_id: 'chat-a' },
    },
  ]

  host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  await act(async () => {
    root.render(
      <ActiveSlackWatchList
        projectId="project-1"
        sessionId="chat-1"
        activeWaits={failing}
        onSendWatchPrompt={onSendWatchPrompt}
        onClose={onClose}
      />,
    )
  })

  expect(host.textContent).toContain('events must be an array of at most 20 items')
  const fixBtn = host.querySelector('[data-testid="watch-fix-with-agent"]') as HTMLButtonElement
  expect(fixBtn).not.toBeNull()
  await act(async () => fixBtn.click())
  expect(onSendWatchPrompt).toHaveBeenCalledWith(buildFixWatcherPrompt(failing[0]))
  expect(onSendWatchPrompt.mock.calls[0][0]).toContain('cond-slack-tasks')
  expect(onSendWatchPrompt.mock.calls[0][0]).toContain('events must be an array of at most 20 items')
  expect(onClose).toHaveBeenCalledTimes(1)

  const editBtn = host.querySelector('[data-testid="app-watch-edit"]') as HTMLButtonElement
  await act(async () => editBtn.click())
  expect(onSendWatchPrompt).toHaveBeenLastCalledWith(buildEditWatcherPrompt(failing[0]))
  expect(onClose).toHaveBeenCalledTimes(2)
})

it('ActiveSlackWatchList offers Reconnect only when the server says the error is a sign-in problem (#8890)', async () => {
  const failing = (reconnect: boolean): ConditionTrigger[] => [{
    id: 'cond-1', name: 'Watch Slack: #incidents', enabled: true, cron_expression: '* * * * *', timezone: '', script: '', sha256: '', revision: 'rev-1',
    target: { kind: 'agent', chat_id: 'abc' }, last_status: 'error', last_error: reconnect ? 'token_revoked' : 'ratelimited', last_error_reconnect: reconnect,
    reply_wait: { source: 'slack', session_id: 'chat-1', target_id: 'C0CHAN0001', label: '#incidents', ongoing: true },
  }]
  const hasReconnect = () => Array.from(host!.querySelectorAll('button')).some(b => b.textContent?.includes('Reconnect'))
  host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  await act(async () => { root.render(<ActiveSlackWatchList projectId="project-1" activeWaits={failing(false)} />) })
  expect(hasReconnect()).toBe(false)
  await act(async () => { root.render(<ActiveSlackWatchList projectId="project-1" activeWaits={failing(true)} />) })
  expect(hasReconnect()).toBe(true)
})
