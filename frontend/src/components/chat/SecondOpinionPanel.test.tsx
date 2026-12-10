// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const mockSources = {
  options: [
    { id: 'claude-code', label: 'Claude', provider: 'claude-code', model_id: 'claude-opus-4-6' },
    { id: 'codex-cli', label: 'Codex', provider: 'codex-cli', model_id: 'gpt-5.3' },
  ],
  accounts: [
    { id: 'global:claude-code', provider: 'claude-code', scope: 'global', usable: true, configured: true },
    { id: 'global:codex-cli', provider: 'codex-cli', scope: 'global', usable: true, configured: true },
  ],
  providerManifest: [
    { id: 'claude-code', display_name: 'Claude', integration_kind: 'coding_agent', runtime_available: true, usable: true, models: [{ provider: 'claude-code', model_id: 'claude-opus-4-6', model_name: 'Opus 4.6' }] },
    { id: 'codex-cli', display_name: 'Codex', integration_kind: 'coding_agent', runtime_available: true, usable: true, models: [{ provider: 'codex-cli', model_id: 'gpt-5.3', model_name: 'GPT-5.3' }, { provider: 'codex-cli', model_id: 'gpt-5.3-max', model_name: 'GPT-5.3 Max' }] },
  ],
  refresh: vi.fn(),
}

const mockPost = vi.fn()
const mockGet = vi.fn()

vi.mock('../../services/api', () => ({
  default: { post: (...args: unknown[]) => mockPost(...args), get: (...args: unknown[]) => mockGet(...args) },
  getApiBaseUrl: () => 'http://localhost:8000',
  getAuthToken: () => '',
  agentApi: {
    getRecentSessionEvents: vi.fn(),
    stopSession: vi.fn().mockResolvedValue(undefined),
    previewAgentRemoval: vi.fn().mockResolvedValue({ confirmation: 'ok' }),
    closeAgentProfileSideChat: vi.fn().mockResolvedValue(undefined),
  },
}))

vi.mock('../ui/MarkdownRenderer', () => ({
  MarkdownRenderer: ({ content }: { content: string }) => <div>{content}</div>,
}))

vi.mock('../../stores/useChatStore', () => {
  const state = {
    chatTabs: {
      'tab-1': {
        tabId: 'tab-1',
        sessionId: 'sess-1',
        metadata: {
          agentProfileId: 'work',
          agentProfileConversationKey: 'proj:chat:main',
          agentProfileEngine: 'claude-code',
          agentProfileChatProvider: 'claude-code',
          agentProfileModelID: 'claude-opus-4-6',
          agentProfileTabCanWrite: true,
        },
      },
    },
    addToast: vi.fn(),
  }
  const useChatStore = (selector: (s: typeof state) => unknown) => selector(state)
  useChatStore.getState = () => state
  return { useChatStore }
})

vi.mock('../../products/work/useWorkModelChoices', () => ({
  ACCOUNT_LISTED_PROVIDERS: new Set(['cursor-cli', 'agy-cli']),
  isAccountListedProvider: (provider: string | undefined) => Boolean(provider && new Set(['cursor-cli', 'agy-cli']).has(provider)),
  useWorkModelSources: () => mockSources,
}))

vi.mock('../../utils/workspaceSettingsNavigation', () => ({
  openWorkspaceSettings: vi.fn(),
}))

vi.mock('../../utils/forkChatTab', () => ({
  forkChatTab: vi.fn().mockResolvedValue(true),
}))

import { SecondOpinionPanel } from './SecondOpinionPanel'
import { useSecondOpinionStore } from '../../utils/secondOpinionReview'

describe('SecondOpinionPanel', () => {
  let host: HTMLDivElement
  let root: Root

  beforeEach(() => {
    ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
    host = document.createElement('div')
    document.body.appendChild(host)
    root = createRoot(host)
    mockPost.mockReset()
    mockGet.mockReset()
    mockGet.mockImplementation(async (url: string, config?: { params?: { op?: string } }) => config?.params?.op === 'pull_request' ? { data: { post_as: 'octo' } } : { data: { items: [] } })
    useSecondOpinionStore.setState({ byTab: {} })
    mockSources.accounts = [
      { id: 'global:claude-code', provider: 'claude-code', scope: 'global', usable: true, configured: true },
      { id: 'global:codex-cli', provider: 'codex-cli', scope: 'global', usable: true, configured: true },
    ]
  })

  afterEach(() => {
    act(() => { root.unmount() })
    host.remove()
  })

  it('shows connected different models first and starts a review on the model picked in that row', async () => {
    mockPost.mockResolvedValue({ data: { conversation_key: 'proj:chat:review-1', session_id: 'sess-rev-1', name: 'Review', prompt: '[Second-model review]' } })
    useSecondOpinionStore.setState({
      byTab: { 'tab-1': { items: [], open: null, picker: { target: 'reply', nonce: 1 } } },
    })

    await act(async () => {
      root.render(<SecondOpinionPanel tabId="tab-1" workspacePath="Crew/demo" onAddToChat={async () => true} />)
    })

    expect(host.textContent).toContain("Second opinion on this chat's work")
    const items = host.querySelectorAll('[role="listitem"]')
    expect(items).toHaveLength(2)
    expect(items[0].textContent).toContain('Codex · GPT-5.3')
    expect(items[0].textContent).toContain('Recommended')
    expect(items[1].textContent).toContain('(fresh chat)')

    // Reported: the picker offered one fixed model per provider. Each row now lets the person pick another.
    const select = items[0].querySelector('select') as HTMLSelectElement
    expect(items[1].querySelector('select')).toBeNull()
    await act(async () => {
      select.value = 'gpt-5.3-max'
      select.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(items[0].textContent).toContain('Codex · GPT-5.3 Max')

    await act(async () => {
      ;(items[0].querySelector('button') as HTMLButtonElement).click()
    })

    expect(mockPost).toHaveBeenCalledWith('/api/agent-profiles/work/conversation/fork', expect.objectContaining({
      conversation_key: 'proj:chat:main',
      review: expect.objectContaining({ engine: 'codex-cli', model_id: 'gpt-5.3-max', target: 'reply' }),
    }))
    expect(host.querySelector('[data-testid="second-opinion-panel"]')?.getAttribute('data-status')).toBe('reviewing')
  })

  it('shows the single-provider refusal state when no second provider is connected', async () => {
    mockSources.accounts = [
      { id: 'global:claude-code', provider: 'claude-code', scope: 'global', usable: true, configured: true },
    ]
    useSecondOpinionStore.setState({
      byTab: { 'tab-1': { items: [], open: null, picker: { target: 'reply', nonce: 2 } } },
    })

    await act(async () => {
      root.render(<SecondOpinionPanel tabId="tab-1" workspacePath="Crew/demo" onAddToChat={async () => true} />)
    })

    expect(host.querySelector('[data-testid="second-opinion-single-provider"]')?.textContent).toContain('Only one AI provider is connected')
    expect(host.textContent).toContain('AI accounts / Sign in')
    expect(host.textContent).toContain('Run clean-slate check')
  })

  it('lets the user toggle findings and sends selected items to chat', async () => {
    const sent: string[] = []
    useSecondOpinionStore.setState({
      byTab: {
        'tab-1': {
          open: 'rev-1',
          picker: null,
          items: [{
            id: 'rev-1',
            target: 'reply',
            focus: '',
            modelLabel: 'Codex · GPT-5.3',
            engine: 'codex-cli',
            provider: 'codex-cli',
            modelId: 'gpt-5.3',
            status: 'done',
            summary: 'Found two items.',
            structured: true,
            rawAnswer: '',
            at: 1,
            findings: [
              { id: 'f1', severity: 'must_fix', title: 'Duplicate billing', where: 'Section: Billing', detail: 'Double charge', suggestedFix: 'Filter renewed accounts.', checked: true },
              { id: 'f2', severity: 'suggestion', title: 'Add example', detail: 'Clarifies math', suggestedFix: 'Add $20 -> $10 example.', checked: false },
            ],
          }],
        },
      },
    })

    await act(async () => {
      root.render(<SecondOpinionPanel tabId="tab-1" workspacePath="Crew/demo" onAddToChat={async text => { sent.push(text); return false }} />)
    })

    const sendBtn = Array.from(host.querySelectorAll('button')).find(b => b.textContent?.includes('Send 1 finding to chat')) as HTMLButtonElement
    expect(sendBtn).toBeTruthy()

    const selectAll = Array.from(host.querySelectorAll('button')).find(b => b.textContent === 'Select all') as HTMLButtonElement
    await act(async () => { selectAll.click() })

    const send2 = Array.from(host.querySelectorAll('button')).find(b => b.textContent?.includes('Send 2 findings to chat')) as HTMLButtonElement
    expect(send2).toBeTruthy()
    await act(async () => { send2.click() })

    expect(sent).toHaveLength(1)
    expect(sent[0]).toContain('1. [Must fix] Duplicate billing (Section: Billing) — Filter renewed accounts.')
    expect(sent[0]).toContain('2. [Suggestion] Add example — Add $20 -> $10 example.')
    // #5573: the chat refused the send (a plan card's typed-answer limit), so the findings stay on screen.
    expect(Array.from(host.querySelectorAll('button')).some(b => b.textContent?.includes('Send 2 findings to chat'))).toBe(true)
    expect(host.querySelector('[data-testid="second-opinion-review-md"]')).toBeNull()
  })

  it('shows a REVIEW.md badge when project review guidelines were applied', async () => {
    useSecondOpinionStore.setState({
      byTab: {
        'tab-1': {
          open: 'rev-md',
          picker: null,
          items: [{
            id: 'rev-md',
            target: 'reply',
            focus: '',
            modelLabel: 'Codex · GPT-5.3',
            engine: 'codex-cli',
            provider: 'codex-cli',
            modelId: 'gpt-5.3',
            status: 'done',
            summary: 'All good.',
            structured: true,
            rawAnswer: '',
            at: 2,
            findings: [],
            reviewGuidelinesApplied: true,
            reviewGuidelinesSource: 'files_root',
          }],
        },
      },
    })

    await act(async () => {
      root.render(<SecondOpinionPanel tabId="tab-1" workspacePath="Crew/demo" onAddToChat={async () => true} />)
    })

    expect(host.querySelector('[data-testid="second-opinion-review-md"]')?.textContent).toBe('REVIEW.md')
  })
  it('posts a PR review to GitHub after the person confirms it, never as an approval', async () => {
    useSecondOpinionStore.setState({
      byTab: {
        'tab-1': {
          open: 'rev-pr',
          picker: null,
          items: [{
            id: 'rev-pr',
            target: 'pr',
            pr: { repository: 'acme/app', number: 42 },
            focus: '',
            modelLabel: 'Codex · GPT-5.3',
            engine: 'codex-cli',
            provider: 'codex-cli',
            modelId: 'gpt-5.3',
            status: 'done',
            summary: 'One bug.',
            structured: true,
            rawAnswer: '',
            at: 3,
            findings: [
              { id: 'f1', severity: 'must_fix', title: 'Nil check missing', where: 'src/a.go:12', detail: 'Panics on empty input.', checked: true },
              { id: 'f2', severity: 'risk', title: 'No test for retries', where: 'Tests', detail: 'Retry path untested.', checked: true },
            ],
          }],
        },
      },
    })
    mockPost.mockResolvedValue({ data: { url: 'https://github.com/acme/app/pull/42#pullrequestreview-1', event: 'REQUEST_CHANGES', line_comments: 1, in_summary: 1, posted_as: 'octo' } })

    await act(async () => {
      root.render(<SecondOpinionPanel tabId="tab-1" workspacePath="Crew/demo" onAddToChat={async () => true} />)
    })
    expect(host.textContent).toContain('PR #42')
    const open = host.querySelector('[data-testid="post-review-open"]') as HTMLButtonElement
    expect(open).toBeTruthy()
    await act(async () => { open.click() })

    const sheet = host.querySelector('[data-testid="post-review-github"]') as HTMLElement
    expect(sheet.textContent).toContain('Post 2 findings as a review on PR #42?')
    expect(sheet.textContent).toContain('Posts as octo')
    expect(sheet.textContent).not.toMatch(/\bApprove\b/)
    const requestChanges = Array.from(sheet.querySelectorAll('label')).find(l => l.textContent === 'Request changes')?.querySelector('input') as HTMLInputElement
    await act(async () => { requestChanges.click() })
    const post = Array.from(sheet.querySelectorAll('button')).find(b => b.textContent === 'Post review') as HTMLButtonElement
    await act(async () => { post.click() })

    expect(mockPost).toHaveBeenCalledTimes(1)
    const [url, payload, config] = mockPost.mock.calls[0] as [string, { event: string; repository: string; number: number; body: string; comments: { path: string; line: number; body: string }[] }, { params: Record<string, string> }]
    expect(url).toBe('/api/workspace-snapshots')
    expect(config.params).toMatchObject({ workspace_path: 'Crew/demo', session_id: 'sess-1', op: 'post_pr_review' })
    expect(payload).toMatchObject({ repository: 'acme/app', number: 42, event: 'REQUEST_CHANGES' })
    expect(payload.body).toContain('Second-model review by Codex · GPT-5.3')
    expect(payload.comments[0]).toMatchObject({ path: 'src/a.go', line: 12 })
    expect(payload.comments[1]).toMatchObject({ path: '', line: 0 })
    expect(host.querySelector('[data-testid="post-review-done"]')?.textContent).toContain('Requested changes on PR #42')
    expect(host.querySelector('[data-testid="post-review-open"]')).toBeNull()
  })
})
