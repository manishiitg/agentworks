// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import type { ConditionTrigger } from '../../api/conditionTriggers'
import type { PollingEvent } from '../../services/api-types'
import { useChatStore } from '../../stores/useChatStore'
import { linkWatchOffersByReply, parseWatchableLinkUrl } from '../../utils/slackWaits'
import { ReplyLinkWatchOffers } from './ReplyLinkWatchOffers'

const mockState = vi.hoisted(() => ({
  watchSlack: vi.fn().mockResolvedValue({ id: 'cond-slack' }),
  watchPR: vi.fn().mockResolvedValue({ id: 'cond-pr' }),
  sendWorkspacePaneMessageToChat: vi.fn().mockResolvedValue({}),
}))

vi.mock('../../api/conditionTriggers', () => ({
  conditionTriggersApi: {
    watchSlack: (...args: unknown[]) => mockState.watchSlack(...args),
    watchPR: (...args: unknown[]) => mockState.watchPR(...args),
  },
}))

vi.mock('../../utils/workspacePaneChat', () => ({
  sendWorkspacePaneMessageToChat: (...args: unknown[]) => mockState.sendWorkspacePaneMessageToChat(...args),
}))

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

let host: HTMLDivElement | null = null
let root: Root | null = null

beforeEach(() => {
  window.localStorage.clear()
})

afterEach(async () => {
  await act(async () => root?.unmount())
  root = null
  host?.remove()
  host = null
  useChatStore.setState({ chatTabs: {} })
  vi.clearAllMocks()
})

it('parses Slack, GitHub Issue, Google Docs/Sheets, Linear, and Notion links and ignores GitHub PRs and unrelated URLs (#7088)', () => {
  expect(parseWatchableLinkUrl('https://acme.slack.com/archives/C0REL00001/p1796284443679519')).toMatchObject({
    kind: 'slack',
    native: true,
    slackChannelId: 'C0REL00001',
    slackThreadTs: '1796284443.679519',
  })
  // GitHub PRs already have native PRWatcherControls Watch & fix on PR cards
  expect(parseWatchableLinkUrl('https://github.com/acme/web-app/pull/418')).toBeNull()
  expect(parseWatchableLinkUrl('https://github.com/acme/web-app/issues/912')).toMatchObject({
    kind: 'github_issue',
    native: false,
    title: 'acme/web-app#912',
  })
  expect(parseWatchableLinkUrl('https://docs.google.com/document/d/1AbCdEfGhIjKlMnOpQr/edit')).toMatchObject({
    kind: 'google_doc',
    badge: 'Google Doc',
    native: false,
  })
  expect(parseWatchableLinkUrl('https://docs.google.com/spreadsheets/d/1ZyXwVuTsRqPoNmLkJi/edit')).toMatchObject({
    kind: 'google_doc',
    badge: 'Google Sheet',
  })
  expect(parseWatchableLinkUrl('https://linear.app/acme/issue/ENG-412/fix-retry-header')).toMatchObject({
    kind: 'linear',
    title: 'Linear ENG-412',
  })
  expect(parseWatchableLinkUrl('https://www.notion.so/acme/Q4-Launch-Spec-1a2b3c4d5e6f7a8b9c0d1e2f3a4b5c6d')).toMatchObject({
    kind: 'notion',
    title: '"Q4 Launch Spec"',
  })
  expect(parseWatchableLinkUrl('https://example.com/blog/post')).toBeNull()
})

it('linkWatchOffersByReply extracts links from user/agent turns, skips already-watched links, and suppresses setup prompts', () => {
  const events: PollingEvent[] = [
    {
      id: 'u1',
      session_id: 'chat-1',
      type: 'user_message',
      timestamp: '2026-12-10T10:00:00Z',
      data: { data: { content: 'Check https://docs.google.com/document/d/1AbCdEfGhIjKlMnOpQr/edit please' } },
    } as unknown as PollingEvent,
    { id: 'r1', session_id: 'chat-1', type: 'agent_message', timestamp: '2026-12-10T10:00:05Z', data: { data: { content: 'Done!' } } } as unknown as PollingEvent,
    // Watcher setup prompt should NOT recursively offer another Watch chip
    {
      id: 'u2',
      session_id: 'chat-1',
      type: 'user_message',
      timestamp: '2026-12-10T10:01:00Z',
      data: { data: { content: 'Set up a scheduled Watcher attached to this chat for https://linear.app/acme/issue/ENG-412/fix' } },
    } as unknown as PollingEvent,
    { id: 'r2', session_id: 'chat-1', type: 'agent_message', timestamp: '2026-12-10T10:01:05Z', data: { data: { content: 'Watcher created.' } } } as unknown as PollingEvent,
    // Already watched GitHub issue should be skipped
    {
      id: 'u3',
      session_id: 'chat-1',
      type: 'user_message',
      timestamp: '2026-12-10T10:02:00Z',
      data: { data: { content: 'Check https://github.com/acme/web-app/issues/912' } },
    } as unknown as PollingEvent,
    { id: 'r3', session_id: 'chat-1', type: 'agent_message', timestamp: '2026-12-10T10:02:05Z', data: { data: { content: 'Looks good.' } } } as unknown as PollingEvent,
  ]

  const existing: ConditionTrigger[] = [
    {
      id: 'cond-issue-912',
      name: 'GitHub issue #912',
      enabled: true,
      cron_expression: '* * * * *',
      timezone: '',
      script: '',
      sha256: '',
      revision: 'rev-1',
      target: { kind: 'agent', chat_id: 'c1' },
      reply_wait: { source: 'github_issue', target_id: 'acme/web-app#912', session_id: 'chat-1' },
    },
  ]

  const map = linkWatchOffersByReply(events, new Set(['r1', 'r2', 'r3']), existing, 'chat-1')
  expect(map.get('r1')?.[0].kind).toBe('google_doc')
  expect(map.has('r2')).toBe(false)
  expect(map.has('r3')).toBe(false)
})

it('mounts Watch offers with the real chat store and starts a Watcher from the reply', async () => {
  const onStarted = vi.fn()
  const slackOffer = parseWatchableLinkUrl('https://acme.slack.com/archives/C0REL00001/p1796284443679519')!
  const docOffer = parseWatchableLinkUrl('https://docs.google.com/document/d/1AbCdEfGhIjKlMnOpQr/edit')!
  const tabId = await useChatStore.getState().createChatTab(
    'Project chat',
    { agentProfileId: 'work', agentProfileProjectId: 'proj-1' },
    'chat-1',
    { activate: false },
  )

  host = document.createElement('div')
  document.body.appendChild(host)
  const chatRoot = createRoot(host)
  root = chatRoot

  // Suppressed while streaming
  await act(async () => {
    chatRoot.render(<ReplyLinkWatchOffers sessionId="chat-1" offers={[slackOffer]} streaming onStarted={onStarted} />)
  })
  expect(host.querySelector('[data-testid="link-watch-offer-row"]')).toBeNull()

  // Native Slack "Keep watching" (secondary for a thread link)
  await act(async () => {
    chatRoot.render(<ReplyLinkWatchOffers sessionId="chat-1" offers={[slackOffer]} onStarted={onStarted} />)
  })
  await act(async () => {
    ;(host!.querySelector('[data-testid="link-watch-offer-secondary"]') as HTMLButtonElement).click()
  })
  expect(mockState.watchSlack).toHaveBeenCalledWith('proj-1', expect.objectContaining({
    sessionId: 'chat-1',
    ongoing: true,
    replyMode: 'draft',
    target: expect.objectContaining({ channel_id: 'C0REL00001', thread_ts: '1796284443.679519' }),
  }))
  expect(onStarted).toHaveBeenCalledTimes(1)

  // Google Doc sends setup prompt to chat agent
  await act(async () => {
    chatRoot.render(<ReplyLinkWatchOffers sessionId="chat-1" offers={[docOffer]} onStarted={onStarted} />)
  })
  await act(async () => {
    ;(host!.querySelector('[data-testid="link-watch-offer-primary"]') as HTMLButtonElement).click()
  })
  expect(mockState.sendWorkspacePaneMessageToChat).toHaveBeenCalledWith(
    expect.objectContaining({
      tabId,
      message: expect.stringContaining('docs.google.com/document/d/1AbCdEfGhIjKlMnOpQr'),
    }),
  )

  // Dismiss + Undo persistence
  const linearOffer = parseWatchableLinkUrl('https://linear.app/acme/issue/ENG-412/fix')!
  await act(async () => {
    chatRoot.render(<ReplyLinkWatchOffers sessionId="chat-1" offers={[linearOffer]} />)
  })
  await act(async () => {
    ;(host!.querySelector('[data-testid="link-watch-offer-dismiss"]') as HTMLButtonElement).click()
  })
  expect(host.querySelector('[data-testid="link-watch-offer-row"]')).toBeNull()
  expect(host.querySelector('[data-testid="link-watch-offer-dismissed"]')).not.toBeNull()
  await act(async () => {
    ;(host!.querySelector('[data-testid="link-watch-offer-undo"]') as HTMLButtonElement).click()
  })
  expect(host.querySelector('[data-testid="link-watch-offer-row"]')).not.toBeNull()
})
