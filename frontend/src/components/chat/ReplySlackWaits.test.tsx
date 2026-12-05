// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, expect, it, vi } from 'vitest'
import type { ConditionTrigger } from '../../api/conditionTriggers'
import { slackWaitsByReply, slackWaitStatus, slackWaitWhere } from '../../utils/slackWaits'
import { ReplySlackWaits } from './ReplySlackWaits'

const api = vi.hoisted(() => ({ manage: vi.fn().mockResolvedValue({}), waitSlackReplies: vi.fn().mockResolvedValue({}), waitReplies: vi.fn().mockResolvedValue({}), list: vi.fn() }))
vi.mock('../../api/conditionTriggers', () => ({ conditionTriggersApi: api }))
vi.mock('../../stores/useChatStore', () => ({ useChatStore: (select: (s: unknown) => unknown) => select({ chatTabs: { chat: { sessionId: 'chat-1', metadata: { agentProfileId: 'work', agentProfileProjectId: 'project-1' } } } }) }))
Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

const sentTs = '1796284443.679519'
const wait = (extra: Partial<ConditionTrigger> = {}): ConditionTrigger => ({
  id: 'cond-1', name: 'Slack replies: #launch-plan', enabled: true, cron_expression: '* * * * *', timezone: '', script: '', sha256: '', revision: 'rev-1',
  target: { kind: 'agent', chat_id: 'abc' },
  slack_thread: { session_id: 'chat-1', server: 'slack', channel_id: 'C0CHAN0001', thread_ts: sentTs, sent_ts: sentTs, link: 'https://example.slack.com/archives/C0CHAN0001/p1796284443679519', label: '#launch-plan', expires_at: Math.floor(Date.now() / 1000) + 3 * 24 * 3600 },
  ...extra,
})

let host: HTMLDivElement | null = null
afterEach(() => { host?.remove(); host = null; vi.clearAllMocks() })
async function render(waits: ConditionTrigger[], onChange = vi.fn()) {
  host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  await act(async () => root.render(<ReplySlackWaits waits={waits} sessionId="chat-1" onChange={onChange} />))
  return host
}

it('shows where the message went, that the chat is waiting, and stops the wait', async () => {
  const onChange = vi.fn()
  const view = await render([wait()], onChange)
  expect(view.textContent).toContain('Message in #launch-plan')
  expect(view.querySelector('a')?.getAttribute('href')).toContain('example.slack.com/archives/C0CHAN0001')
  expect(view.querySelector('[data-testid="slack-wait-status"]')?.textContent).toBe('Waiting for replies · up to 3 days')
  const stop = [...view.querySelectorAll('button')].find(button => button.textContent === 'Stop')!
  await act(async () => stop.click())
  expect(api.manage).toHaveBeenCalledWith('project-1', 'update', 'cond-1', { enabled: false }, 'rev-1', 'work')
  expect(onChange).toHaveBeenCalled()
})

it('counts replies, shows done and stopped states, and waits again', async () => {
  let view = await render([wait({ slack_replies: 2 })])
  expect(view.textContent).toContain('Waiting for replies · 2 so far')
  host?.remove()
  view = await render([wait({ enabled: false, slack_replies: 3 })])
  expect(view.textContent).toContain('Done · 3 replies')
  host?.remove()
  view = await render([wait({ enabled: false, completed_at: '2026-12-06T10:00:00Z' })])
  expect(view.textContent).toContain('Stopped · no replies in time')
  const again = [...view.querySelectorAll('button')].find(button => button.textContent?.includes('Wait again'))!
  await act(async () => again.click())
  expect(api.waitSlackReplies).toHaveBeenCalledWith('project-1', 'chat-1', expect.objectContaining({ channel_id: 'C0CHAN0001', sent_ts: sentTs }))
  host?.remove()
  view = await render([wait({ last_status: 'error', last_error: 'Slack could not be read' })])
  expect(view.textContent).toContain("Paused · can't read Slack")
})

it('places each wait under the first reply after the send and keeps the newest wait per message', () => {
  const sentMs = Number(sentTs) * 1000
  const replies = [
    { id: 'before', timestamp: new Date(sentMs - 60_000).toISOString(), session_id: 'chat-1' },
    { id: 'after', timestamp: new Date(sentMs + 5_000).toISOString(), session_id: 'chat-1' },
    { id: 'later', timestamp: new Date(sentMs + 600_000).toISOString(), session_id: 'chat-1' },
  ]
  const old = wait({ id: 'cond-old', enabled: false, completed_at: '2026-12-06T10:00:00Z' })
  const rows = slackWaitsByReply(replies, [old, wait(), wait({ id: 'other-chat', slack_thread: { ...wait().slack_thread!, session_id: 'chat-2' } })], 'chat-1')
  expect([...rows.keys()]).toEqual(['after'])
  expect(rows.get('after')!.map(item => item.id)).toEqual(['cond-1'])
  expect(slackWaitStatus(old)).toBe('expired')
})

it('names a direct message plainly, not "Message in a direct message" (#5650)', () => {
  expect(slackWaitWhere('a direct message')).toBe('Direct message')
  expect(slackWaitWhere('a group message')).toBe('Group message')
  expect(slackWaitWhere('#launch-plan')).toBe('Message in #launch-plan')
})

it('turns on Reply on Slack by itself for one wait (#5660)', async () => {
  const view = await render([wait()])
  const box = view.querySelector('[data-testid="slack-wait-auto-reply"]') as HTMLInputElement
  expect(box.checked).toBe(false)
  await act(async () => box.click())
  expect(api.manage).toHaveBeenCalledWith('project-1', 'update', 'cond-1', { slack_thread: expect.objectContaining({ channel_id: 'C0CHAN0001', auto_reply: true }) }, 'rev-1', 'work')
})

it('renders Gmail reply_wait with auto-reply toggle, reconnect hint, and Wait again (#5723)', async () => {
  const gmailWait = (extra: Partial<ConditionTrigger> = {}): ConditionTrigger => ({
    id: 'cond-gmail', name: 'Gmail replies: Q4 pricing', enabled: true, cron_expression: '* * * * *', timezone: '', script: '', sha256: '', revision: 'rev-g1',
    target: { kind: 'agent', chat_id: 'abc' },
    reply_wait: { source: 'gmail', session_id: 'chat-1', target_id: 'thread-123', thread_id: 'thread-123', sent_id: 'msg-1', link: 'https://mail.google.com/mail/u/0/#all/thread-123', label: 'Q4 pricing', expires_at: Math.floor(Date.now() / 1000) + 3 * 3600 },
    ...extra,
  })
  let view = await render([gmailWait()])
  expect(view.textContent).toContain('Q4 pricing')
  expect(view.textContent).toContain('Reply on Gmail by itself')
  const box = view.querySelector('[data-testid="slack-wait-auto-reply"]') as HTMLInputElement
  await act(async () => box.click())
  expect(api.manage).toHaveBeenCalledWith('project-1', 'update', 'cond-gmail', { reply_wait: expect.objectContaining({ source: 'gmail', target_id: 'thread-123', auto_reply: true }) }, 'rev-g1', 'work')
  host?.remove()
  view = await render([gmailWait({ last_status: 'error', last_error: 'token expired' })])
  expect(view.textContent).toContain("Paused · can't read Gmail")
  expect(view.textContent).toContain('Reconnect Google')
  host?.remove()
  view = await render([gmailWait({ enabled: false, completed_at: '2026-12-06T10:00:00Z' })])
  const again = [...view.querySelectorAll('button')].find(button => button.textContent?.includes('Wait again'))!
  await act(async () => again.click())
  expect(api.waitReplies).toHaveBeenCalledWith('project-1', 'chat-1', expect.objectContaining({ source: 'gmail', target_id: 'thread-123' }))
})

it('opens duration picker from the status pill and extends Slack and Gmail waits up to 14 days (#5772)', async () => {
  const onChange = vi.fn()
  const nowSec = Math.floor(Date.now() / 1000)
  let view = await render([wait({ slack_thread: { ...wait().slack_thread!, auto_reply: true } })], onChange)
  const pill = view.querySelector('[data-testid="slack-wait-status"]') as HTMLButtonElement
  expect(pill.tagName).toBe('BUTTON')
  expect(view.querySelector('[data-testid="slack-wait-duration-menu"]')).toBeNull()

  await act(async () => pill.click())
  const menu = view.querySelector('[data-testid="slack-wait-duration-menu"]')!
  expect(menu).not.toBeNull()
  expect(menu.textContent).toContain('3 hours')
  expect(menu.textContent).toContain('2 days')
  expect(menu.textContent).toContain('14 days')

  const twoDays = view.querySelector('[data-testid="slack-wait-extend-2d"]') as HTMLButtonElement
  await act(async () => twoDays.click())
  expect(view.querySelector('[data-testid="slack-wait-duration-menu"]')).toBeNull()
  expect(api.manage).toHaveBeenCalledWith(
    'project-1',
    'update',
    'cond-1',
    { slack_thread: expect.objectContaining({ channel_id: 'C0CHAN0001', auto_reply: true }) },
    'rev-1',
    'work',
  )
  const slackExpires = api.manage.mock.calls[0][3].slack_thread.expires_at as number
  expect(slackExpires).toBeGreaterThanOrEqual(nowSec + 2 * 24 * 3600 - 5)
  expect(slackExpires).toBeLessThanOrEqual(nowSec + 2 * 24 * 3600 + 5)
  expect(onChange).toHaveBeenCalledTimes(1)

  // Escape closes the picker without calling manage
  await act(async () => pill.click())
  expect(view.querySelector('[data-testid="slack-wait-duration-menu"]')).not.toBeNull()
  await act(async () => { document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' })) })
  expect(view.querySelector('[data-testid="slack-wait-duration-menu"]')).toBeNull()
  expect(api.manage).toHaveBeenCalledTimes(1)

  // Also extends multi-app reply_wait (e.g. Gmail) up to 14 days
  host?.remove()
  api.manage.mockClear()
  const gmailWait: ConditionTrigger = {
    id: 'cond-gmail', name: 'Gmail replies: Q4 pricing', enabled: true, cron_expression: '* * * * *', timezone: '', script: '', sha256: '', revision: 'rev-g1',
    target: { kind: 'agent', chat_id: 'abc' },
    reply_wait: { source: 'gmail', session_id: 'chat-1', target_id: 'thread-123', thread_id: 'thread-123', sent_id: 'msg-1', label: 'Q4 pricing', expires_at: nowSec + 3 * 3600 },
  }
  view = await render([gmailWait], onChange)
  await act(async () => (view.querySelector('[data-testid="slack-wait-status"]') as HTMLButtonElement).click())
  await act(async () => (view.querySelector('[data-testid="slack-wait-extend-14d"]') as HTMLButtonElement).click())
  expect(api.manage).toHaveBeenCalledWith(
    'project-1',
    'update',
    'cond-gmail',
    { reply_wait: expect.objectContaining({ source: 'gmail', target_id: 'thread-123' }) },
    'rev-g1',
    'work',
  )
  const gmailExpires = api.manage.mock.calls[0][3].reply_wait.expires_at as number
  expect(gmailExpires).toBeGreaterThanOrEqual(nowSec + 14 * 24 * 3600 - 120)
  expect(gmailExpires).toBeLessThanOrEqual(nowSec + 14 * 24 * 3600)
})
