// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, expect, it, vi } from 'vitest'
import type { ConditionTrigger, HeldReplyDraft } from '../../api/conditionTriggers'
import { SlackDraftCards } from './SlackDraftCards'

const api = vi.hoisted(() => ({
  listDrafts: vi.fn(),
  approveDraft: vi.fn(),
  dismissDraft: vi.fn(),
  manage: vi.fn(),
}))

vi.mock('../../api/conditionTriggers', () => ({
  conditionTriggersApi: api,
  CONDITION_TRIGGERS_CHANGED_EVENT: 'agentworks:condition-triggers-changed',
}))
vi.mock('../../services/liveFeed', () => ({
  liveFeedForProject: () => ({ subscribe: () => () => {} }),
}))
vi.mock('../../stores/useChatStore', () => ({
  useChatStore: (select: (s: unknown) => unknown) =>
    select({ chatTabs: { chat: { sessionId: 'chat-1', metadata: { agentProfileId: 'work', agentProfileProjectId: 'project-1' } } } }),
}))

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

const sampleDraft: HeldReplyDraft = {
  id: 'draft-1',
  project_id: 'project-1',
  session_id: 'chat-1',
  watch_id: 'cond-1',
  source: 'slack',
  server: 'slack_c1',
  tool: 'slack_send_message',
  target_id: 'C0DEVQA01',
  thread_id: '1796284443.679519',
  label: '#dev-qa',
  text: 'Staging build is ready to test.',
  reason: 'reply_policy_draft',
  status: 'pending',
  created_at: Math.floor(Date.now() / 1000),
}

const linkedWatch: ConditionTrigger = {
  id: 'cond-1',
  name: 'Watch Slack: #dev-qa',
  enabled: true,
  cron_expression: '* * * * *',
  timezone: '',
  script: '',
  sha256: '',
  revision: 'rev-1',
  target: { kind: 'agent', chat_id: 'abc' },
  reply_wait: { source: 'slack', session_id: 'chat-1', target_id: 'C0DEVQA01', label: '#dev-qa', ongoing: true, reply_mode: 'draft' },
}

let host: HTMLDivElement | null = null
afterEach(() => { host?.remove(); host = null; vi.clearAllMocks() })

it('renders held draft card, allows inline editing, and sends via approveDraft (#6961)', async () => {
  api.listDrafts.mockResolvedValue({ drafts: [sampleDraft] })
  api.approveDraft.mockResolvedValue({ ...sampleDraft, status: 'sent' })
  const onChanged = vi.fn()

  host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  await act(async () => {
    root.render(<SlackDraftCards sessionId="chat-1" waits={[linkedWatch]} onChanged={onChanged} />)
  })

  expect(host.textContent).toContain('Draft reply for #dev-qa')
  expect(host.textContent).toContain('Held by policy · Draft & ask')
  // A server saw one Mac re-post list_drafts ~2/min: drafts reload on change events only, not on focus or a timer.
  await act(async () => { window.dispatchEvent(new Event('focus')) })
  expect(api.listDrafts).toHaveBeenCalledTimes(1)
  await act(async () => { window.dispatchEvent(new CustomEvent('agentworks:condition-triggers-changed', { detail: { projectId: 'project-1' } })) })
  expect(api.listDrafts).toHaveBeenCalledTimes(2)

  const sendBtn = host.querySelector('[data-testid="slack-draft-send"]') as HTMLButtonElement
  await act(async () => sendBtn.click())
  expect(api.approveDraft).toHaveBeenCalledWith('project-1', 'draft-1', 'Staging build is ready to test.')
  expect(onChanged).toHaveBeenCalledTimes(1)
  expect(host.textContent).toContain('Sent to #dev-qa')
})

it('skips draft via dismissDraft and supports 1-click upgrade to Auto (safe) (#6961)', async () => {
  api.listDrafts.mockResolvedValue({ drafts: [sampleDraft] })
  api.dismissDraft.mockResolvedValue({ ...sampleDraft, status: 'dismissed' })
  api.manage.mockResolvedValue({})
  const onChanged = vi.fn()

  host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  await act(async () => {
    root.render(<SlackDraftCards sessionId="chat-1" waits={[linkedWatch]} onChanged={onChanged} />)
  })

  const upgradeBtn = host.querySelector('[data-testid="slack-draft-allow-safe"]') as HTMLButtonElement
  expect(upgradeBtn).not.toBeNull()
  await act(async () => upgradeBtn.click())
  expect(api.manage).toHaveBeenCalledWith(
    'project-1',
    'update',
    'cond-1',
    { reply_wait: expect.objectContaining({ reply_mode: 'safe', auto_reply: true }) },
    'rev-1',
    'work',
  )

  const skipBtn = host.querySelector('[data-testid="slack-draft-skip"]') as HTMLButtonElement
  await act(async () => skipBtn.click())
  expect(api.dismissDraft).toHaveBeenCalledWith('project-1', 'draft-1')
  expect(host.querySelector('[data-testid="slack-draft-card"]')).toBeNull()
})

it('prefers resolved person name over raw Slack user IDs in draft header and button (#7102)', async () => {
  const dmDraft: HeldReplyDraft = {
    ...sampleDraft,
    id: 'draft-dm-1',
    target_id: 'U0PERSON01',
    label: 'U0PERSON01',
    text: 'Will share the update shortly.',
  }
  const dmWatch: ConditionTrigger = {
    ...linkedWatch,
    reply_wait: { source: 'slack', session_id: 'chat-1', target_id: 'U0PERSON01', label: 'Alex Rivera', ongoing: true, reply_mode: 'draft' },
  }
  api.listDrafts.mockResolvedValue({ drafts: [dmDraft] })

  host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  await act(async () => {
    root.render(<SlackDraftCards sessionId="chat-1" waits={[dmWatch]} />)
  })

  expect(host.textContent).toContain('Draft reply for Alex Rivera')
  expect(host.textContent).toContain('Send to Alex Rivera')
  expect(host.textContent).not.toContain('U0PERSON01')
})
