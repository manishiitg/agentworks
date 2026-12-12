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
  formatDiscussModelName,
  formatDiscussionForChat,
  loadRememberedDiscussGroup,
  openDiscussSetup,
  saveRememberedDiscussGroup,
  useDiscussStore,
  type ChatDiscussion,
} from './chatDiscuss'
import type { AgentProfileProviderOption } from './agentProfileCapabilities'
import type { ProviderConnection, ProviderManifestEntry } from '../services/llm-config-api'

const sampleManifest: ProviderManifestEntry[] = [
  {
    id: 'claude-code',
    display_name: 'Claude Code',
    integration_kind: 'coding_agent',
    runtime_available: true,
    usable: true,
    models: [
      { model_id: 'claude-sonnet-5-5', model_name: 'Sonnet 5.5' },
      { model_id: 'claude-opus-4-8', model_name: 'Opus 4.8' },
    ],
  },
  {
    id: 'codex-cli',
    display_name: 'Codex',
    integration_kind: 'coding_agent',
    runtime_available: true,
    usable: true,
    models: [{ model_id: 'gpt-6.3', model_name: 'GPT-6.3' }],
  },
  {
    id: 'agy-cli',
    display_name: 'Antigravity',
    integration_kind: 'coding_agent',
    runtime_available: true,
    usable: true,
    models: [
      { model_id: 'gemini-4-hydrogen-high', model_name: 'Gemini 4 Hydrogen (High)' },
      { model_id: 'gemini-4-neon-high', model_name: 'Gemini 4 Neon (High)' },
    ],
  },
] as unknown as ProviderManifestEntry[]

const sampleOptions: AgentProfileProviderOption[] = [
  { id: 'claude-code', provider: 'claude-code', label: 'Claude Code', model_id: 'claude-sonnet-5-5' },
  { id: 'codex-cli', provider: 'codex-cli', label: 'Codex', model_id: 'gpt-6.3' },
  { id: 'agy-cli', provider: 'agy-cli', label: 'Antigravity', model_id: 'gemini-4-hydrogen-high' },
] as unknown as AgentProfileProviderOption[]

const sampleAccounts: ProviderConnection[] = [
  { id: 'own:claude', provider: 'claude-code', scope: 'user', usable: true, configured: true, relation: 'own' },
  { id: 'own:codex', provider: 'codex-cli', scope: 'user', usable: true, configured: true, relation: 'own' },
  { id: 'own:agy', provider: 'agy-cli', scope: 'user', usable: true, configured: true, relation: 'own' },
] as unknown as ProviderConnection[]

describe('chatDiscuss', () => {
  afterEach(() => {
    window.localStorage.clear()
    useDiscussStore.setState({ byTab: {} })
    for (const k of Object.keys(mockTabs)) delete mockTabs[k]
  })

  it('picks user last-used model per provider and ranks providers by usage without cross-provider leaks', () => {
    const { choices, providerCount } = buildDiscussModelChoices({
      profileOptions: sampleOptions,
      accounts: sampleAccounts,
      providerManifest: sampleManifest,
      preferredModels: [
        { engine: 'codex-cli', provider: 'codex-cli', model_id: 'gpt-6.3', chat_count: 14, last_used_at: '2026-12-12T10:00:00Z' },
        { engine: 'claude-code', provider: 'claude-code', model_id: 'claude-opus-4-8', chat_count: 10, last_used_at: '2026-12-12T09:00:00Z' },
        { engine: 'agy-cli', provider: 'agy-cli', model_id: 'gemini-4-neon-high', chat_count: 8, last_used_at: '2026-12-12T08:00:00Z' },
      ],
    })

    expect(providerCount).toBe(3)
    expect(choices.map(c => c.provider)).toEqual(['codex-cli', 'claude-code', 'agy-cli'])
    expect(choices[0].modelId).toBe('gpt-6.3')
    expect(choices[1].modelId).toBe('claude-opus-4-8')
    expect(choices[2].modelId).toBe('gemini-4-neon-high')
    expect(choices[2].modelName).toBe('Gemini 4 Neon (High)')
  })

  it('replaces static manifest entries with live account-listed Antigravity models including Claude', () => {
    const { choices } = buildDiscussModelChoices({
      profileOptions: [sampleOptions[2]],
      accounts: [sampleAccounts[2]],
      providerManifest: sampleManifest,
      listedModels: {
        'agy-cli': [
          { model_id: 'gemini-4-neon-high', model_name: 'Gemini 4 Neon (High)', group: 'Google' },
          { model_id: 'claude-opus-5-5-high', model_name: 'Claude Opus 5.5 (High)', group: 'Anthropic' },
          { model_id: 'claude-sonnet-5-5-medium', model_name: 'Claude Sonnet 5.5 (Medium)', group: 'Anthropic' },
        ],
      },
    })
    expect(choices).toHaveLength(1)
    expect(choices[0].models).toEqual([
      { id: 'gemini-4-neon-high', name: 'Gemini 4 Neon (High)', group: 'Google' },
      { id: 'claude-opus-5-5-high', name: 'Claude Opus 5.5 (High)', group: 'Anthropic' },
      { id: 'claude-sonnet-5-5-medium', name: 'Claude Sonnet 5.5 (Medium)', group: 'Anthropic' },
    ])
  })

  it('exposes a second model from the same provider only when opted into single-provider compare', () => {
    const oneOpt = [sampleOptions[0]]
    const oneAcc = [sampleAccounts[0]]
    const initial = buildDiscussModelChoices({
      profileOptions: oneOpt,
      accounts: oneAcc,
      providerManifest: sampleManifest,
      includeSecondSameProvider: false,
    })
    expect(initial.providerCount).toBe(1)
    expect(initial.choices).toHaveLength(1)

    const compare = buildDiscussModelChoices({
      profileOptions: oneOpt,
      accounts: oneAcc,
      providerManifest: sampleManifest,
      includeSecondSameProvider: true,
    })
    expect(compare.choices).toHaveLength(2)
    expect(compare.choices[1].modelId).toBe('claude-opus-4-8')
  })

  it('formats raw slug model IDs into readable names', () => {
    expect(formatDiscussModelName('gemini-4-neon-high')).toBe('Gemini 4 Neon (High)')
    expect(formatDiscussModelName('claude-opus-4-8')).toBe('Claude Opus 4.8')
    expect(formatDiscussModelName('gemini-4-neon-high', 'Gemini 4 Neon (High)')).toBe('Gemini 4 Neon (High)')
  })

  it('persists and clears remembered model groups including per-provider model selections', () => {
    saveRememberedDiscussGroup(true, ['claude-code', 'codex-cli'], { 'claude-code': 'claude-opus-4-8' })
    expect(loadRememberedDiscussGroup()).toEqual({
      remember: true,
      engines: ['claude-code', 'codex-cli'],
      modelsByKey: { 'claude-code': 'claude-opus-4-8' },
    })

    saveRememberedDiscussGroup(false, [])
    expect(loadRememberedDiscussGroup()).toEqual({ remember: false, engines: [], modelsByKey: {} })
  })

  it('computes distinct solve roles for parallel investigation tracks', () => {
    expect(discussSolveRoleFor(1, 2)).toContain('recovery')
    expect(discussSolveRoleFor(2, 3)).toContain('Verify recovery')
  })

  it('opens refused view on shared read-only chats and setup view on own chats', () => {
    mockTabs['shared-tab'] = { metadata: { agentProfileId: 'work', agentProfileConversationKey: 'proj:chat:a', agentProfileTabCanWrite: false } }
    openDiscussSetup('shared-tab')
    expect(discussView(useDiscussStore.getState().byTab['shared-tab'])?.kind).toBe('refused')

    mockTabs['own-tab'] = { metadata: { agentProfileId: 'work', agentProfileConversationKey: 'proj:chat:b', agentProfileTabCanWrite: true } }
    openDiscussSetup('own-tab', 'Check retry safety', 'review')
    const view = discussView(useDiscussStore.getState().byTab['own-tab'])
    expect(view?.kind).toBe('setup')
    if (view?.kind === 'setup') {
      expect(view.initialQuestion).toBe('Check retry safety')
      expect(view.initialMode).toBe('review')
    }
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
