// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, expect, it, vi } from 'vitest'
import type { ConditionTrigger } from '../../api/conditionTriggers'
import { slackWaitsByReply, slackWaitStatus, slackWaitWhere } from '../../utils/slackWaits'
import { ReplySlackWaits } from './ReplySlackWaits'

const api = vi.hoisted(() => ({ manage: vi.fn().mockResolvedValue({}), waitReplies: vi.fn().mockResolvedValue({}), watchSlack: vi.fn().mockResolvedValue({}), list: vi.fn() }))
vi.mock('../../api/conditionTriggers', () => ({ conditionTriggersApi: api, CONDITION_TRIGGERS_CHANGED_EVENT: 'agentworks:condition-triggers-changed' }))
vi.mock('../../stores/useChatStore', () => ({ useChatStore: (select: (s: unknown) => unknown) => select({ chatTabs: { chat: { sessionId: 'chat-1', metadata: { agentProfileId: 'work', agentProfileProjectId: 'project-1' } } } }) }))
Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

const sentTs = '1796284443.679519'
const wait = (extra: Partial<ConditionTrigger> = {}): ConditionTrigger => ({
  id: 'cond-1', name: 'Slack replies: #launch-plan', enabled: true, cron_expression: '* * * * *', timezone: '', script: '', sha256: '', revision: 'rev-1',
  target: { kind: 'agent', chat_id: 'abc' },
  reply_wait: { source: 'slack', session_id: 'chat-1', connection_id: 'slack', target_id: 'C0CHAN0001', thread_id: sentTs, sent_id: sentTs, link: 'https://example.slack.com/archives/C0CHAN0001/p1796284443679519', label: '#launch-plan', expires_at: Math.floor(Date.now() / 1000) + 3 * 24 * 3600 },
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

it('shows where the message went, optional message preview, that the chat is waiting, and stops the wait', async () => {
  const onChange = vi.fn()
  const view = await render([wait({ reply_wait: { ...wait().reply_wait!, preview: 'Please check preview-4' } })], onChange)
  expect(view.textContent).toContain('Message in #launch-plan')
  expect(view.querySelector('[data-testid="slack-wait-preview"]')?.textContent).toContain('Please check preview-4')
  expect(view.querySelector('a')?.getAttribute('href')).toContain('example.slack.com/archives/C0CHAN0001')
  expect(view.querySelector('[data-testid="slack-wait-status"]')?.textContent).toBe('Waiting for replies · up to 3 days')
  const stop = [...view.querySelectorAll('button')].find(button => button.textContent === 'Stop')!
  await act(async () => stop.click())
  expect(api.manage).toHaveBeenCalledWith('project-1', 'update', 'cond-1', { enabled: false }, 'rev-1', 'work')
  expect(onChange).toHaveBeenCalled()
})

it('counts replies, shows done and stopped states, and waits again', async () => {
  let view = await render([wait({ reply_wait_replies: 2 })])
  expect(view.textContent).toContain('Waiting for replies · 2 so far')
  host?.remove()
  view = await render([wait({ enabled: false, reply_wait_replies: 3 })])
  expect(view.textContent).toContain('Done · 3 replies')
  host?.remove()
  view = await render([wait({ enabled: false, completed_at: '2026-12-06T10:00:00Z' })])
  expect(view.textContent).toContain('Stopped · no replies in time')
  const again = [...view.querySelectorAll('button')].find(button => button.textContent?.includes('Wait again'))!
  await act(async () => again.click())
  expect(api.waitReplies).toHaveBeenCalledWith('project-1', 'chat-1', expect.objectContaining({ source: 'slack', target_id: 'C0CHAN0001', sent_id: sentTs }))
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
  const rows = slackWaitsByReply(replies, [old, wait(), wait({ id: 'other-chat', reply_wait: { ...wait().reply_wait!, session_id: 'chat-2' } })], 'chat-1')
  expect([...rows.keys()]).toEqual(['after'])
  expect(rows.get('after')!.map(item => item.id)).toEqual(['cond-1'])
  expect(slackWaitStatus(old)).toBe('expired')
})

it('names a direct message plainly, not "Message in a direct message" (#5650)', () => {
  expect(slackWaitWhere('a direct message')).toBe('Direct message')
  expect(slackWaitWhere('a group message')).toBe('Group message')
  expect(slackWaitWhere('#launch-plan')).toBe('Message in #launch-plan')
})

it('shows compact reply-mode chip instead of per-turn checkbox and opens Slack watch rules (#6961)', async () => {
  const opened: string[] = []
  const onOpen = (e: Event) => opened.push((e as CustomEvent<{ sessionId?: string }>).detail?.sessionId || '')
  window.addEventListener('agentworks:open-slack-watches', onOpen)
  try {
    const view = await render([wait()])
    expect(view.querySelector('[data-testid="slack-wait-auto-reply"]')).toBeNull()
    expect(view.querySelector('input[type="checkbox"]')).toBeNull()
    const chip = view.querySelector('[data-testid="slack-wait-reply-mode"]') as HTMLButtonElement
    expect(chip).not.toBeNull()
    expect(chip.textContent).toBe('Draft & ask')
    await act(async () => chip.click())
    expect(opened).toEqual(['chat-1'])
  } finally {
    window.removeEventListener('agentworks:open-slack-watches', onOpen)
  }
})

it('renders GitHub issue reply_wait with reconnect hint and Wait again (#5723, #5798)', async () => {
  const issueWait = (extra: Partial<ConditionTrigger> = {}): ConditionTrigger => ({
    id: 'cond-gh', name: 'GitHub issue: acme/app #42', enabled: true, cron_expression: '* * * * *', timezone: '', script: '', sha256: '', revision: 'rev-gh1',
    target: { kind: 'agent', chat_id: 'abc' },
    reply_wait: { source: 'github_issue', session_id: 'chat-1', target_id: 'acme/app#42', sent_id: '100', link: 'https://github.com/acme/app/issues/42', label: 'acme/app #42', expires_at: Math.floor(Date.now() / 1000) + 3 * 3600 },
    ...extra,
  })
  let view = await render([issueWait()])
  expect(view.textContent).toContain('acme/app #42')
  const ghModeChip = view.querySelector('[data-testid="slack-wait-reply-mode"]') as HTMLButtonElement
  expect(ghModeChip).not.toBeNull()
  expect(ghModeChip.textContent).toBe('Draft & ask')
  host?.remove()
  view = await render([issueWait({ last_status: 'error', last_error: 'token expired' })])
  expect(view.textContent).toContain("Paused · can't read GitHub")
  expect(view.textContent).toContain('Reconnect GitHub')
  host?.remove()
  view = await render([issueWait({ enabled: false, completed_at: '2026-12-06T10:00:00Z' })])
  const again = [...view.querySelectorAll('button')].find(button => button.textContent?.includes('Wait again'))!
  await act(async () => again.click())
  expect(api.waitReplies).toHaveBeenCalledWith('project-1', 'chat-1', expect.objectContaining({ source: 'github_issue', target_id: 'acme/app#42' }))
})

it('opens duration picker from the status pill and extends Slack and GitHub issue waits up to 14 days (#5772, #5798)', async () => {
  const onChange = vi.fn()
  const nowSec = Math.floor(Date.now() / 1000)
  let view = await render([wait({ reply_wait: { ...wait().reply_wait!, auto_reply: true } })], onChange)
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
    { reply_wait: expect.objectContaining({ source: 'slack', target_id: 'C0CHAN0001', auto_reply: true }) },
    'rev-1',
    'work',
  )
  const slackExpires = api.manage.mock.calls[0][3].reply_wait.expires_at as number
  expect(slackExpires).toBeGreaterThanOrEqual(nowSec + 2 * 24 * 3600 - 5)
  expect(slackExpires).toBeLessThanOrEqual(nowSec + 2 * 24 * 3600 + 5)
  expect(onChange).toHaveBeenCalledTimes(1)

  // Escape closes the picker without calling manage
  await act(async () => pill.click())
  expect(view.querySelector('[data-testid="slack-wait-duration-menu"]')).not.toBeNull()
  await act(async () => { document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' })) })
  expect(view.querySelector('[data-testid="slack-wait-duration-menu"]')).toBeNull()
  expect(api.manage).toHaveBeenCalledTimes(1)

  // Also extends GitHub issue reply_wait up to 14 days
  host?.remove()
  api.manage.mockClear()
  const issueWait: ConditionTrigger = {
    id: 'cond-gh', name: 'GitHub issue: acme/app #42', enabled: true, cron_expression: '* * * * *', timezone: '', script: '', sha256: '', revision: 'rev-gh1',
    target: { kind: 'agent', chat_id: 'abc' },
    reply_wait: { source: 'github_issue', session_id: 'chat-1', target_id: 'acme/app#42', sent_id: '100', label: 'acme/app #42', expires_at: nowSec + 3 * 3600 },
  }
  view = await render([issueWait], onChange)
  await act(async () => (view.querySelector('[data-testid="slack-wait-status"]') as HTMLButtonElement).click())
  await act(async () => (view.querySelector('[data-testid="slack-wait-extend-14d"]') as HTMLButtonElement).click())
  expect(api.manage).toHaveBeenCalledWith(
    'project-1',
    'update',
    'cond-gh',
    { reply_wait: expect.objectContaining({ source: 'github_issue', target_id: 'acme/app#42' }) },
    'rev-gh1',
    'work',
  )
  const issueExpires = api.manage.mock.calls[0][3].reply_wait.expires_at as number
  expect(issueExpires).toBeGreaterThanOrEqual(nowSec + 14 * 24 * 3600 - 120)
  expect(issueExpires).toBeLessThanOrEqual(nowSec + 14 * 24 * 3600)
})

it('supports switching a Slack wait to Keep watching (ongoing) and renders ongoing status (#5963)', async () => {
  const onChange = vi.fn()
  let view = await render([wait()], onChange)
  await act(async () => (view.querySelector('[data-testid="slack-wait-status"]') as HTMLButtonElement).click())
  const ongoingBtn = view.querySelector('[data-testid="slack-wait-extend-ongoing"]') as HTMLButtonElement
  expect(ongoingBtn).not.toBeNull()
  expect(ongoingBtn.textContent).toContain('Keep watching')
  await act(async () => ongoingBtn.click())
  expect(api.manage).toHaveBeenCalledWith(
    'project-1',
    'update',
    'cond-1',
    { reply_wait: expect.objectContaining({ source: 'slack', target_id: 'C0CHAN0001', ongoing: true, expires_at: 0 }) },
    'rev-1',
    'work',
  )
  host?.remove()
  view = await render([wait({ reply_wait: { ...wait().reply_wait!, ongoing: true, expires_at: 0 } })])
  expect(view.querySelector('[data-testid="slack-wait-status"]')?.textContent).toBe('Watching · ongoing')
})
