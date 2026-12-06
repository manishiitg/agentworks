// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, expect, it, vi } from 'vitest'
import type { ConditionTrigger } from '../../api/conditionTriggers'
import type { PollingEvent } from '../../services/api-types'
import { extractFirstSlackArchiveUrl, parseSlackArchiveUrl, slackReadTargetsByReply } from '../../utils/slackWaits'
import { ReplySlackReadOffers } from './ReplySlackWaits'
import { SlackWatchComposerChip, SlackWatchPicker } from './SlackWatchPicker'

const api = vi.hoisted(() => ({
  list: vi.fn().mockResolvedValue({ triggers: [] }),
  listSlackTargets: vi.fn(),
  watchSlack: vi.fn().mockResolvedValue({ id: 'cond-new' }),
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
  // DM message link without ?thread_ts watches the whole DM.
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

it('SlackWatchPicker lists DMs/channels and starts an ongoing watch with auto_reply off by default', async () => {
  api.listSlackTargets.mockResolvedValue({
    connected: true,
    connection_id: 'vault_c-1',
    team_name: 'Example Co',
    targets: [
      { kind: 'dm', channel_id: 'D0DIRECT01', label: 'Alex Rivera', link: 'https://example.slack.com/archives/D0DIRECT01' },
      { kind: 'channel', channel_id: 'C0CHAN0001', label: '#incidents', preview: 'Prod alerts' },
    ],
  })
  const onChanged = vi.fn()
  host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  await act(async () => {
    root.render(<SlackWatchPicker projectId="project-1" sessionId="chat-1" agentName="Developer features" activeWaits={[]} onChanged={onChanged} />)
  })
  await act(async () => { await new Promise(r => setTimeout(r, 10)) })

  expect(host.textContent).toContain('Alex Rivera')
  expect(host.textContent).toContain('#incidents')

  const alexBtn = [...host.querySelectorAll('[role="option"]')].find(el => el.textContent?.includes('Alex Rivera')) as HTMLButtonElement
  await act(async () => alexBtn.click())
  const ongoingDur = host.querySelector('[data-testid="slack-picker-dur-ongoing"]') as HTMLButtonElement
  await act(async () => ongoingDur.click())
  const autoBox = host.querySelector('[data-testid="slack-picker-auto-reply"]') as HTMLInputElement
  expect(autoBox.checked).toBe(false)

  const submit = host.querySelector('[data-testid="slack-picker-submit"]') as HTMLButtonElement
  await act(async () => submit.click())

  expect(api.watchSlack).toHaveBeenCalledWith('project-1', expect.objectContaining({
    sessionId: 'chat-1',
    connectionId: 'vault_c-1',
    ongoing: true,
    autoReply: false,
    target: expect.objectContaining({ channel_id: 'D0DIRECT01', label: 'Alex Rivera' }),
  }))
  expect(onChanged).toHaveBeenCalledTimes(1)
})

it('SlackWatchComposerChip detects pasted Slack link and starts watching in one click', async () => {
  api.listSlackTargets.mockResolvedValue({
    connected: true,
    connection_id: 'vault_c-1',
    resolved: {
      kind: 'thread',
      channel_id: 'C0CHAN0001',
      thread_ts: '1796284443.679519',
      label: '#incidents',
      preview: 'Deploy looks slow',
      link: 'https://example.slack.com/archives/C0CHAN0001/p1796284443679519',
    },
    targets: [],
  })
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
  await act(async () => { await Promise.resolve() })

  expect(host.querySelector('[data-testid="slack-watch-composer-chip"]')?.textContent).toContain('#incidents')
  const ongoingBtn = host.querySelector('[data-testid="slack-composer-watch-ongoing"]') as HTMLButtonElement
  await act(async () => ongoingBtn.click())

  expect(api.watchSlack).toHaveBeenCalledWith('project-1', expect.objectContaining({
    sessionId: 'chat-1',
    ongoing: true,
    target: expect.objectContaining({ channel_id: 'C0CHAN0001', thread_ts: '1796284443.679519', label: '#incidents' }),
  }))
  expect(onStarted).toHaveBeenCalledWith('https://example.slack.com/archives/C0CHAN0001/p1796284443679519', '#incidents')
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
