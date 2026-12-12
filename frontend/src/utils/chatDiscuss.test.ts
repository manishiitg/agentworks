// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'

const mockTabs: Record<string, { metadata?: Record<string, unknown> }> = {}
vi.mock('../services/api', () => ({ default: { get: vi.fn(), post: vi.fn(), delete: vi.fn() } }))
vi.mock('../stores/useChatStore', () => ({
  useChatStore: {
    getState: () => ({ chatTabs: mockTabs, addToast: () => {} }),
  },
}))
vi.mock('./forkChatTab', () => ({ forkChatTab: async () => true }))

import {
  buildDiscussModelChoices,
  discussSolveRoleFor,
  discussView,
  estimateDiscussCost,
  formatDiscussionForChat,
  loadRememberedDiscussGroup,
  openDiscussSetup,
  saveRememberedDiscussGroup,
  useDiscussStore,
  type ChatDiscussion,
} from './chatDiscuss'
import type { ReviewModelOption } from './secondOpinionReview'

describe('chatDiscuss', () => {
  afterEach(() => {
    window.localStorage.clear()
    useDiscussStore.setState({ byTab: {} })
    for (const k of Object.keys(mockTabs)) delete mockTabs[k]
  })

  it('exposes a second model from the same provider only when opted into single-provider compare', () => {
    const oneProvider: ReviewModelOption[] = [{
      id: 'claude-code:fresh',
      engine: 'claude-code',
      provider: 'claude-code',
      modelId: 'claude-opus-4-6',
      label: 'Claude Code · Opus (fresh chat)',
      providerLabel: 'Claude Code',
      models: [
        { id: 'claude-opus-4-6', name: 'Opus' },
        { id: 'claude-sonnet-4-6', name: 'Sonnet' },
      ],
      subtitle: '',
      isDifferentProvider: false,
      recommended: false,
    }]

    const initial = buildDiscussModelChoices(oneProvider, false)
    expect(initial.providerCount).toBe(1)
    expect(initial.choices).toHaveLength(1)

    const compare = buildDiscussModelChoices(oneProvider, true)
    expect(compare.choices).toHaveLength(2)
    expect(compare.choices[1].modelId).toBe('claude-sonnet-4-6')
  })

  it('persists and clears remembered model groups in localStorage', () => {
    saveRememberedDiscussGroup(true, ['claude-code', 'codex-cli', 'agy-cli'])
    expect(loadRememberedDiscussGroup()).toEqual({ remember: true, engines: ['claude-code', 'codex-cli', 'agy-cli'] })

    saveRememberedDiscussGroup(false, [])
    expect(loadRememberedDiscussGroup()).toEqual({ remember: false, engines: [] })
  })

  it('computes distinct solve roles and scales cost estimate by mode and rounds', () => {
    expect(discussSolveRoleFor(1, 2)).toContain('recovery')
    expect(discussSolveRoleFor(2, 3)).toContain('Verify recovery')
    const single = estimateDiscussCost('second_opinion', 3, 3)
    const debate = estimateDiscussCost('debate', 3, 3)
    expect(debate.max).toBeGreaterThan(single.max)
  })

  it('opens refused view on shared read-only chats and setup view on own chats', () => {
    mockTabs['shared-tab'] = { metadata: { agentProfileId: 'work', agentProfileConversationKey: 'proj:chat:a', agentProfileTabCanWrite: false } }
    openDiscussSetup('shared-tab')
    expect(discussView(useDiscussStore.getState().byTab['shared-tab'])?.kind).toBe('refused')

    mockTabs['own-tab'] = { metadata: { agentProfileId: 'work', agentProfileConversationKey: 'proj:chat:b', agentProfileTabCanWrite: true } }
    openDiscussSetup('own-tab', 'Fix webhook retries')
    const view = discussView(useDiscussStore.getState().byTab['own-tab'])
    expect(view?.kind).toBe('setup')
    if (view?.kind === 'setup') expect(view.initialQuestion).toBe('Fix webhook retries')
  })

  it('preserves minority view and agreed points when formatting discussion for chat', () => {
    const d: ChatDiscussion = {
      id: 'disc-1',
      source_conversation_key: 'proj:chat:b',
      source_session_id: 's1',
      project_id: 'proj',
      owner_id: 'owner',
      mode: 'debate',
      question: 'Prevent duplicate charges on failover',
      max_rounds: 3,
      current_round: 2,
      phase_label: 'Complete',
      status: 'done',
      panelists: [
        { id: 'p1', alias: 'Proposal A', engine: 'claude-code', provider: 'claude-code', model_id: 'opus', label: 'Claude Opus', status: 'done' },
        { id: 'p2', alias: 'Proposal B', engine: 'codex-cli', provider: 'codex-cli', model_id: 'gpt', label: 'Codex GPT', status: 'done' },
      ],
      synthesis: {
        headline: 'Use dual unique constraints',
        recommendation: 'Enforce unique keys in Postgres with ON CONFLICT DO NOTHING.',
        agreed: ['Skip Redis distributed locks'],
        minority_view: 'Codex recommends adding a receipt outbox in the same transaction.',
        next_action: 'Implement unique constraints',
      },
      created_at: new Date().toISOString(),
      updated_at: new Date().toISOString(),
    }
    const text = formatDiscussionForChat(d)
    expect(text).toContain('Use dual unique constraints')
    expect(text).toContain('Skip Redis distributed locks')
    expect(text).toContain('Minority view to keep in mind: Codex recommends adding a receipt outbox')
  })
})
