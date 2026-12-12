import { describe, expect, it, vi } from 'vitest'
const apiMocks = vi.hoisted(() => ({ post: vi.fn(), get: vi.fn() }))
const mockTabs = vi.hoisted(() => ({} as Record<string, { metadata?: Record<string, unknown> }>))
vi.mock('../services/api', () => ({ default: { post: apiMocks.post, get: apiMocks.get }, agentApi: {} }))
vi.mock('../stores/useChatStore', () => ({ useChatStore: { getState: () => ({ chatTabs: mockTabs, addToast: () => {} }) } }))
vi.mock('./forkChatTab', () => ({ forkChatTab: async () => true }))

import {
  buildPRReviewPost,
  buildReviewModelOptions,
  formatReviewFindingsForChat,
  mergeServerReviews,
  parseReviewFindings,
  parseFindingLocation,
  parseReviewSlashArgs,
  pollSecondOpinion,
  startSecondOpinion,
  useSecondOpinionStore,
  withListedModels,
} from './secondOpinionReview'
import type { AgentProfileProviderOption } from './agentProfileCapabilities'
import type { ProviderConnection, ProviderManifestEntry } from '../services/llm-config-api'

describe('secondOpinionReview', () => {
  // #5573: the Antigravity row offered only its default model; its account list (Neon, Hydrogen) now fills the menu.
  it('adds account-listed models to a row, keeping its current model first', () => {
    const row = { id: 'agy-cli', engine: 'agy-cli', provider: 'agy-cli', modelId: 'gemini-4-hydrogen-high', label: 'Antigravity', providerLabel: 'Antigravity', models: [{ id: 'gemini-4-hydrogen-high', name: 'gemini-4-hydrogen-high' }], subtitle: '', isDifferentProvider: true, recommended: false }
    const [merged] = withListedModels([row], { 'agy-cli': [{ model_id: 'gemini-4-hydrogen-high', model_name: 'Gemini 4 Hydrogen (High)' }, { model_id: 'gemini-4-neon-high', model_name: 'Gemini 4 Neon (High)' }] })
    expect(merged.models.map(model => model.id)).toEqual(['gemini-4-hydrogen-high', 'gemini-4-neon-high'])
    expect(withListedModels([row], {})[0]).toBe(row)
  })

  it('parses fenced review-findings JSON and checks issues by default', () => {
    const raw = `\`\`\`review-findings
{
  "summary": "Found one billing bug and one wording suggestion.",
  "findings": [
    {
      "severity": "must_fix",
      "title": "Annual accounts billed twice",
      "where": "Section: Billing rollout",
      "detail": "Missing filter for already renewed accounts.",
      "suggested_fix": "Skip accounts with next_invoice_at > 2026-12-31."
    },
    {
      "severity": "suggestion",
      "title": "Add pro-ration example",
      "where": "Customer notice",
      "detail": "Clarifies credit math.",
      "suggested_fix": "Include a $20 -> $10 example."
    }
  ]
}
\`\`\``
    const parsed = parseReviewFindings(raw)
    expect(parsed.structured).toBe(true)
    expect(parsed.summary).toBe('Found one billing bug and one wording suggestion.')
    expect(parsed.findings).toHaveLength(2)
    expect(parsed.findings[0]).toMatchObject({ severity: 'must_fix', checked: true, where: 'Section: Billing rollout' })
    expect(parsed.findings[1]).toMatchObject({ severity: 'suggestion', checked: false })
  })

  // A reload lost the panel's reviews (they lived only in memory) while the finished review copy still existed.
  it('rebuilds reviews the server still holds after a reload and opens the newest', () => {
    const tab = mergeServerReviews({ items: [], open: null, picker: null }, [
      { conversation_key: 'p::review-old', name: 'Review (gpt-6): plan', status: 'failed', error: 'The review ended without an answer.', asked_at: '2026-12-02T10:00:00Z' },
      { conversation_key: 'p::review-new', name: "Review (gpt-6-astra): chat's work", provider: 'codex-cli', model_id: 'gpt-6-astra', status: 'done', answer: '```review-findings\n{"summary":"One risk","findings":[{"severity":"risk","title":"Leak","detail":"Grows"}]}\n```', asked_at: '2026-12-02T11:00:00Z' },
    ])
    expect(tab.open).toBe('p::review-new')
    expect(tab.items[0]).toMatchObject({ status: 'done', modelLabel: 'gpt-6-astra', provider: 'codex-cli', modelId: 'gpt-6-astra', restored: true, target: 'reply', summary: 'One risk' })
    expect(tab.items[1]).toMatchObject({ status: 'failed', target: 'plan' })
    expect(mergeServerReviews(tab, [{ conversation_key: 'p::review-new', status: 'done', answer: 'x' }])).toBe(tab)
  })

  it('falls back cleanly when the reviewer answers in plain prose', () => {
    const parsed = parseReviewFindings('Looks solid overall, no blockers found.')
    expect(parsed).toEqual({ summary: '', findings: [], structured: false })
  })

  it('lists different providers first and keeps the current provider as a fresh-chat fallback', () => {
    const profileOptions: AgentProfileProviderOption[] = [
      { id: 'claude-code', label: 'Claude', provider: 'claude-code', model_id: 'claude-opus-4-6' },
      { id: 'codex-cli', label: 'Codex', provider: 'codex-cli', model_id: 'gpt-5.3' },
      { id: 'agy-cli', label: 'Antigravity', provider: 'agy-cli', model_id: 'gemini-2.5-pro' },
    ]
    const manifest: ProviderManifestEntry[] = [
      { id: 'claude-code', display_name: 'Claude', integration_kind: 'coding_agent', runtime_available: true, usable: true, models: [{ provider: 'claude-code', model_id: 'claude-opus-4-6', model_name: 'Opus 4.6' }, { provider: 'claude-code', model_id: 'claude-sonnet-4-6', model_name: 'Sonnet 4.6' }] } as ProviderManifestEntry,
      { id: 'codex-cli', display_name: 'Codex', integration_kind: 'coding_agent', runtime_available: true, usable: true, models: [{ provider: 'codex-cli', model_id: 'gpt-5.3', model_name: 'GPT-5.3' }] } as ProviderManifestEntry,
      { id: 'agy-cli', display_name: 'Antigravity', integration_kind: 'coding_agent', runtime_available: true, usable: true, models: [{ provider: 'agy-cli', model_id: 'gemini-2.5-pro', model_name: 'Gemini 2.5 Pro' }] } as ProviderManifestEntry,
    ]
    const accounts: ProviderConnection[] = [
      { id: 'global:claude-code', provider: 'claude-code', scope: 'global', usable: true, configured: true } as ProviderConnection,
      { id: 'global:codex-cli', provider: 'codex-cli', scope: 'global', usable: true, configured: true } as ProviderConnection,
      { id: 'global:agy-cli', provider: 'agy-cli', scope: 'global', usable: true, configured: true } as ProviderConnection,
    ]
    const result = buildReviewModelOptions(profileOptions, accounts, 'claude-code', 'claude-opus-4-6', manifest)
    expect(result.hasDifferentProvider).toBe(true)
    expect(result.options.map(o => o.engine)).toEqual(['codex-cli', 'agy-cli', 'claude-code'])
    expect(result.options[0].recommended).toBe(true)
    expect(result.options[2].isDifferentProvider).toBe(false)
    expect(result.options[2].label).toContain('(fresh chat)')

    const parsed = parseReviewSlashArgs('codex check rollback steps', result.options)
    expect(parsed.option?.engine).toBe('codex-cli')
    expect(parsed.focus).toBe('check rollback steps')

    // `/review sonnet …` names a model, not a provider: the Claude row on that model.
    const byModel = parseReviewSlashArgs('sonnet check rollback steps', result.options)
    expect(byModel.option?.engine).toBe('claude-code')
    expect(byModel.option?.modelId).toBe('claude-sonnet-4-6')
    expect(byModel.option?.label).toBe('Claude · Sonnet 4.6 (fresh chat)')
    expect(byModel.focus).toBe('check rollback steps')
  })

  it('formats checked findings into a concise numbered chat message', () => {
    const msg = formatReviewFindingsForChat({
      modelLabel: 'Codex · GPT-5.3',
      target: 'plan',
      structured: true,
      rawAnswer: '',
      findings: [
        { id: '1', severity: 'must_fix', title: 'Keep v1 webhook active', where: 'Step 2', detail: 'Breaks partners', suggestedFix: 'Deprecate before removal.', checked: true },
        { id: '2', severity: 'suggestion', title: 'Minor copy tweak', detail: 'Optional', checked: false },
      ],
    })
    expect(msg).toBe(
      'Please address this finding from Codex · GPT-5.3 for the proposed plan:\n' +
      '1. [Must fix] Keep v1 webhook active (Step 2) — Deprecate before removal.',
    )
  })
  it('reads a finding location as file and line for a PR line comment', () => {
    expect(parseFindingLocation('src/a.go:12')).toEqual({ path: 'src/a.go', line: 12 })
    expect(parseFindingLocation('`./web/app.tsx:40-44`')).toEqual({ path: 'web/app.tsx', line: 40 })
    expect(parseFindingLocation('Section: Billing')).toBeNull()
    expect(parseFindingLocation('src/a.go')).toBeNull()
    expect(parseFindingLocation(undefined)).toBeNull()
  })

  it('builds a PR review post from the chosen findings only', () => {
    const post = buildPRReviewPost({
      pr: { repository: 'acme/app', number: 7 },
      structured: true,
      rawAnswer: '',
      findings: [
        { id: 'a', severity: 'must_fix', title: 'Bug', where: 'src/a.go:3', detail: 'Breaks.', suggestedFix: 'Guard it.', checked: true },
        { id: 'b', severity: 'risk', title: 'Gap', where: 'Docs', detail: 'Missing.', checked: true },
        { id: 'c', severity: 'suggestion', title: 'Skip me', detail: 'x', checked: false },
      ],
    }, ' Summary ', 'COMMENT')
    expect(post).toMatchObject({ repository: 'acme/app', number: 7, event: 'COMMENT', body: 'Summary' })
    expect(post?.comments).toHaveLength(2)
    expect(post?.comments[0]).toMatchObject({ path: 'src/a.go', line: 3 })
    expect(post?.comments[0].body).toBe('**[Must fix] Bug**\n\nBreaks.\n\nSuggested fix: Guard it.')
    expect(post?.comments[1]).toMatchObject({ path: '', line: 0 })
    expect(post?.comments[1].body).toContain('(Docs)')
    expect(buildPRReviewPost({ structured: true, rawAnswer: '', findings: [] }, 'x', 'COMMENT')).toBeNull()
  })

  it('prefers local global login over synced company account and respects allowed_models when only synced exists (#7377)', () => {
    const profileOptions: AgentProfileProviderOption[] = [
      { id: 'codex-cli', label: 'Codex', provider: 'codex-cli', model_id: 'gpt-6.3-astra' },
    ]
    const manifest: ProviderManifestEntry[] = [
      {
        id: 'codex-cli',
        display_name: 'Codex',
        integration_kind: 'coding_agent',
        runtime_available: true,
        usable: true,
        models: [
          { provider: 'codex-cli', model_id: 'gpt-6.3-astra', model_name: 'GPT-6.3 Astra' },
          { provider: 'codex-cli', model_id: 'gpt-6.1-sol', model_name: 'GPT-6.1 Sol' },
        ],
      } as ProviderManifestEntry,
    ]

    // Both local global:codex-cli and a newer synced company account (via_connection) exist:
    // /review must prefer local global:codex-cli (connectionId=undefined) so gpt-6.3-astra stays allowed.
    const bothAccounts: ProviderConnection[] = [
      { id: 'global:codex-cli', provider: 'codex-cli', scope: 'global', usable: true, configured: true } as ProviderConnection,
      { id: 'synced-company-1', provider: 'codex-cli', scope: 'user', relation: 'own', via_connection: 'srv-1', usable: true, configured: true, updated_at: '2026-12-12T10:00:00Z', allowed_models: ['gpt-6.1-sol'] } as ProviderConnection,
    ]
    const withLocal = buildReviewModelOptions(profileOptions, bothAccounts, 'claude-code', 'claude-opus-4-6', manifest)
    expect(withLocal.options[0].connectionId).toBeUndefined()
    expect(withLocal.options[0].modelId).toBe('gpt-6.3-astra')
    expect(withLocal.options[0].label).toBe('Codex · GPT-6.3 Astra')

    // Only the restricted synced company account exists: pick it and constrain modelId + list to allowed_models.
    const syncedOnly = buildReviewModelOptions(profileOptions, [bothAccounts[1]], 'claude-code', 'claude-opus-4-6', manifest)
    expect(syncedOnly.options[0].connectionId).toBe('synced-company-1')
    expect(syncedOnly.options[0].modelId).toBe('gpt-6.1-sol')
    expect(syncedOnly.options[0].label).toBe('Codex · GPT-6.1 Sol')
    expect(syncedOnly.options[0].models.map(m => m.id)).toEqual(['gpt-6.1-sol'])
  })

  it('updates modelLabel when backend substitutes model_id and surfaces server.error verbatim (#7377)', async () => {
    apiMocks.post.mockReset()
    apiMocks.get.mockReset()
    mockTabs['tab-r'] = { metadata: { agentProfileConversationKey: 'proj:chat:src' } }
    useSecondOpinionStore.setState({ byTab: {} })

    apiMocks.post.mockResolvedValue({
      data: {
        conversation_key: 'proj:chat:review-1',
        session_id: 'sess-r1',
        name: 'Review (gpt-6.1-sol): chat',
        model_id: 'gpt-6.1-sol',
        provider: 'codex-cli',
      },
    })
    await startSecondOpinion('tab-r', {
      id: 'codex-cli',
      engine: 'codex-cli',
      provider: 'codex-cli',
      modelId: 'gpt-6.3-astra',
      label: 'Codex · GPT-6.3 Astra',
      providerLabel: 'Codex',
      models: [
        { id: 'gpt-6.3-astra', name: 'GPT-6.3 Astra' },
        { id: 'gpt-6.1-sol', name: 'GPT-6.1 Sol' },
      ],
      subtitle: '',
      isDifferentProvider: true,
      recommended: true,
    })

    const started = useSecondOpinionStore.getState().byTab['tab-r']?.items[0]
    expect(started?.modelId).toBe('gpt-6.1-sol')
    expect(started?.modelLabel).toBe('Codex · GPT-6.1 Sol')

    apiMocks.get.mockResolvedValue({
      data: {
        items: [{
          conversation_key: 'proj:chat:review-1',
          session_id: 'sess-r1',
          status: 'failed',
          model_id: 'gpt-6.1-sol',
          error: 'codex-cli model not available: unknown provider for model gpt-6.1-sol',
        }],
      },
    })
    const again = await pollSecondOpinion('tab-r', started!)
    expect(again).toBe(false)
    const finished = useSecondOpinionStore.getState().byTab['tab-r']?.items[0]
    expect(finished?.status).toBe('failed')
    expect(finished?.error).toBe('codex-cli model not available: unknown provider for model gpt-6.1-sol')
  })
})
