// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, expect, it, vi } from 'vitest'
import { TerminalConversation, TerminalConversationHeader, TerminalTranscript } from './TerminalConversation'
import { clearOwnTerminalAgentsCache, OwnTerminalAgents } from './OwnTerminalAgents'
import { closeTerminalConversation, useTerminalConversationSelection } from './terminalConversationSelection'
import { teamRequest } from './teamApi'
const f = vi.hoisted(() => ({ identity: 1, draft: vi.fn(), navigate: vi.fn(), team: {} as any }))
vi.mock('./teamApi', () => ({ crewTerminalTarget: async () => ({ project: 'example', connection: 'saved-server' }), isSteadyTeamRefusal: () => false, teamRequest: vi.fn(), teamFailure: (error: Error) => ({ message: error.message }), teamUpdateMatchesProject: () => true, useTeamTab: () => f.team }))
vi.mock('../../utils/chatIdentity', () => ({ captureChatIdentity: () => f.identity, isChatIdentityCurrent: (identity: number) => identity === f.identity, onChatIdentityInvalidate: () => () => {} }))
vi.mock('../../utils/appNavigation', () => ({ openAppProduct: (...args: unknown[]) => f.navigate(...args) }))
vi.mock('../../utils/agentPurposeDraft', () => ({ fillAskFromMyAgentDraft: (...args: unknown[]) => { f.draft(...args); return true } }))
vi.mock('../../stores/useAuthStore', () => ({ useAuthStore: (select: any) => select({ user: { id: 'owner' } }) }))
vi.mock('../../stores/useChatStore', () => ({ useChatStore: Object.assign((select: any) => select({ chatTabs: {} }), { getState: () => ({ addToast: vi.fn() }) }) }))
vi.mock('../../services/api', () => ({ default: { get: vi.fn(), post: vi.fn() }, agentApi: { get: vi.fn(), post: vi.fn() }, dedupedGet: vi.fn(), invalidateDedupedGetPrefix: vi.fn(), getApiBaseUrl: () => '', getAuthToken: () => '', getDesktopApiBaseUrl: () => '', getLocalApiBaseUrl: () => '', onAuthTokenChange: () => () => {} }))
vi.mock('../../components/ui/MarkdownRenderer', async () => {
  const { default: Markdown } = await import('react-markdown')
  return { MarkdownRenderer: ({ content }: { content: string }) => <Markdown>{content}</Markdown> }
})
vi.mock('../../utils/openAgentTab', () => ({ openAgentTab: vi.fn() }))
vi.mock('./ForkTeammateAgent', () => ({ ForkTeammateAgent: () => null }))
vi.mock('../../hooks/useLiveRefetch', () => ({ useLiveRefetch: () => {} }))
Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })
const host = document.createElement('div'); document.body.append(host)
const root = createRoot(host)
const selection = { projectId: 'example', target: { project: 'example', connection: 'saved-server' }, agent: { id: 'terminal', name: 'Helper' }, owner: true, kind: 'terminal' as const, identity: 1, workspace: 'local' }
afterEach(async () => { await act(async () => root.render(null)); closeTerminalConversation(); clearOwnTerminalAgentsCache(); vi.useRealTimers(); vi.clearAllMocks(); f.identity = 1; f.team = {} })

// PLAT-746-1030: private text must disappear on current refusal; closing stops reads.
it('drops revoked terminal text and cancels future reads when leaving the main view', async () => {
  vi.useFakeTimers()
  Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'visible' })
  vi.mocked(teamRequest).mockResolvedValueOnce({ messages: [{ Role: 'assistant', Parts: [{ Text: 'Native private sentinel' }] }] }).mockRejectedValue(new Error('This conversation is private.'))
  await act(async () => root.render(<TerminalTranscript target={selection.target} agent={selection.agent} />))
  expect(host.textContent).toContain('Native private sentinel')
  await act(async () => vi.advanceTimersByTimeAsync(5000))
  expect(host.textContent).not.toContain('Native private sentinel')
  expect(host.querySelector('[role="alert"]')?.textContent).toBe('This conversation is private.')
  await act(async () => root.render(null))
  const calls = vi.mocked(teamRequest).mock.calls.length
  await act(async () => vi.advanceTimersByTimeAsync(10000))
  expect(vi.mocked(teamRequest).mock.calls.length).toBe(calls)
})

it('opens an owned native agent in the main conversation, with server state and no composer or modal', async () => {
  vi.mocked(teamRequest).mockReset().mockImplementation(async (_target, path) => path === '/terminal-agents' ? { agents: [{ id: 'terminal', name: 'Helper', provider: 'codex-cli', provider_name: 'Codex', address: 'agent:own/native', online: true, presence: 'online' }] } as never : { messages: [{ Role: 'assistant', Parts: [{ Text: 'Native reply' }] }] } as never)
  f.team = { view: { agents: [{ id: 'terminal', activity: 'running', engine: 'codex-cli', cli: 'Codex desktop' }], reachable: [{ agent_id: 'terminal', online: true }] } }
  await act(async () => root.render(<OwnTerminalAgents projectId="example" />))
  await act(async () => host.querySelector('button')!.click())
  const chosen = useTerminalConversationSelection.getState().selection!
  expect(chosen).toMatchObject({ projectId: 'example', target: selection.target, agent: selection.agent, owner: true })
  expect(f.navigate).toHaveBeenCalledWith({ surface: 'work', id: 'example' })
  await act(async () => root.render(<><TerminalConversationHeader selection={chosen} close={closeTerminalConversation} projectName="Example project" /><TerminalConversation selection={chosen} /></>))
  expect(host.textContent).toContain('Native reply')
  expect(host.textContent).toContain('this Mac')
  expect(host.textContent).toContain('Working')
  // Owner, 20 Nov: conversation above, one Ask box below, no guidance row or modal.
  expect(host.querySelector('[data-terminal-transcript]')!.compareDocumentPosition(host.querySelector('textarea')!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  expect(host.querySelector('[role="dialog"]')).toBeNull()
  expect(vi.mocked(teamRequest).mock.calls.every(call => !call[1]?.endsWith('/ask'))).toBe(true)
  // #6242: it opens in place like an app agent, under the project name, not as a page with its own back arrow.
  expect(host.querySelector('[data-project-title]')?.textContent).toBe('Example project')
  expect(host.querySelector('[aria-label="Back to app chat"]')).toBeNull()
})

// #6067: a teammate's agent is asked through one of my own In-team agents; with none, there is no box.
it('keeps hidden teammate journals private and asks the agent through my own agent from the same box', async () => {
  vi.mocked(teamRequest).mockReset()
  f.team = { view: { team: { on: true }, agents: [{ id: 'terminal', name: 'Helper', owner_name: 'Colleague', chat_share: 'agent' }], reachable: [{ agent_id: 'terminal', address: 'agent:colleague/helper' }] } }
  await act(async () => root.render(<TerminalConversation selection={{ ...selection, owner: false }} />))
  expect(host.textContent).toContain("Colleague shares this agent, not its chat")
  expect(host.querySelector('textarea')).toBeNull()
  f.team.view.agents.push({ id: 'mine', name: 'My agent', mine: true, in_team: true, address: 'agent:owner/mine' })
  await act(async () => root.render(<TerminalConversation selection={{ ...selection, owner: false }} key="with-own" />))
  expect(vi.mocked(teamRequest)).not.toHaveBeenCalled()
  expect(host.querySelector('textarea')?.disabled).toBe(false)
  expect(host.querySelector('[role="dialog"]')).toBeNull()
})

// #6071: a Summaries-only agent shows only its lines from today's daily Team summary, never its chat.
it('shows a Summaries-only agent its Today lines from the daily summary and never reads its chat', async () => {
  vi.mocked(teamRequest).mockReset()
  vi.mocked(teamRequest).mockResolvedValue({ digest_briefing: { people: [{ name: 'Colleague', items: [{ agent: 'Helper', status: 'done', text: 'Shipped the login fix' }, { agent: 'Other', text: 'Not this agent' }] }, { name: 'Someone else', items: [{ agent: 'Helper', text: 'Another person’s agent with the same name' }] }] } } as any)
  f.team = { view: { team: { on: true }, agents: [{ id: 'terminal', name: 'Helper', owner_name: 'Colleague', chat_share: 'summaries' }], reachable: [{ agent_id: 'terminal', address: 'agent:colleague/helper' }] } }
  await act(async () => root.render(<TerminalConversation selection={{ ...selection, owner: false, kind: 'app' }} />))
  await act(async () => {})
  expect(host.querySelector('[aria-label="Today"]')?.textContent).toContain('Shipped the login fix')
  expect(host.textContent).not.toContain('Not this agent')
  expect(host.textContent).not.toContain('same name')
  expect(vi.mocked(teamRequest).mock.calls.map(call => call[1])).toEqual(['/digest'])
})

it('does not accept native text from a request finished after the account changed', async () => {
  let finish!: (value: unknown) => void
  vi.mocked(teamRequest).mockReset().mockImplementation(() => new Promise(resolve => { finish = resolve }) as never)
  await act(async () => root.render(<TerminalTranscript target={selection.target} agent={selection.agent} />))
  f.identity++
  await act(async () => finish({ messages: [{ Role: 'assistant', Parts: [{ Text: 'Old account text' }] }] }))
  expect(host.textContent).not.toContain('Old account text')
})

// Actual native readers emit human/ai, not user/assistant. Tool execution detail
// must remain a closed disclosure and must not masquerade as a person's message.
it('formats actual native roles as Markdown and shows tool steps as closed lines', async () => {
  vi.mocked(teamRequest).mockReset().mockResolvedValue({ messages: [
    { Role: 'human', Parts: [{ Text: 'Please **check** this' }] },
    { Role: 'ai', Parts: [{ Text: '## Checking\n\nA [reference](https://example.com)' }] },
    { Role: 'tool', tool_id: 'call-1', tool_name: 'Bash', tool_phase: 'call', Parts: [{ Text: '{"command":"printf checked"}' }] },
    { Role: 'tool', tool_id: 'call-1', tool_phase: 'result', Parts: [{ Text: 'checked' }] },
  ] })
  await act(async () => root.render(<TerminalTranscript target={selection.target} agent={selection.agent} />))
  expect(host.querySelector('[aria-label="Your message"] strong')?.textContent).toBe('check')
  expect(host.querySelector('[aria-label="Helper message"] h2')?.textContent).toBe('Checking')
  expect(host.querySelectorAll('[data-native-tool-step]')).toHaveLength(1)
  const step = host.querySelector<HTMLButtonElement>('[data-native-tool-step] button')!
  expect(step.getAttribute('aria-expanded')).toBe('false')
  expect(step.textContent).toContain('printf checked')
  expect(host.querySelector('pre')).toBeNull()
  await act(async () => step.click())
  expect(host.querySelector('pre')?.textContent).toContain('checked')
})

it('ends Loading on a stalled request, logs only outcome and time, and allows retry', async () => {
  vi.useFakeTimers()
  const log = vi.spyOn(console, 'info').mockImplementation(() => {})
  vi.mocked(teamRequest).mockReset().mockImplementation((_target, _path, _method, _body, _raw, signal) => new Promise((_resolve, reject) => signal!.addEventListener('abort', () => reject(new Error('private network detail')))) as never)
  await act(async () => root.render(<TerminalTranscript target={selection.target} agent={selection.agent} />))
  await act(async () => vi.advanceTimersByTimeAsync(25_000))
  expect(host.querySelector('[role="status"]')).toBeNull()
  expect(host.querySelector('[role="alert"]')?.textContent).toContain('did not answer in time')
  expect(log).toHaveBeenCalledWith('[NATIVE_CONVERSATION]', expect.objectContaining({ project: 'example', agent: 'terminal', outcome: 'failed', reason: 'timeout', ms: expect.any(Number) }))
  expect(JSON.stringify(log.mock.calls)).not.toContain('private network detail')
  vi.mocked(teamRequest).mockResolvedValue({ messages: [{ Role: 'ai', Parts: [{ Text: '**Ready**' }] }] })
  await act(async () => host.querySelector('button')!.click())
  expect(host.querySelector('strong')?.textContent).toBe('Ready')
  log.mockRestore()
})

it('keeps cached terminal agents visible across remounts without jumping and drops them on identity change', async () => {
  vi.mocked(teamRequest).mockReset().mockResolvedValueOnce({
    agents: [{ id: 'terminal', name: 'Helper', provider: 'codex-cli', provider_name: 'Codex', address: 'agent:own/native', online: true, presence: 'online', activity: 'Idle' }],
  } as never)
  await act(async () => root.render(<OwnTerminalAgents projectId="example" />))
  expect(host.textContent).toContain('Helper')

  // Remount while the refresh request is still pending (as happens when switching projects).
  await act(async () => root.render(null))
  vi.mocked(teamRequest).mockImplementation(() => new Promise(() => {}) as never)
  await act(async () => root.render(<OwnTerminalAgents projectId="example" />))
  expect(host.textContent).toContain('Helper')

  // Identity change drops cached private data immediately.
  f.identity++
  await act(async () => root.render(null))
  await act(async () => root.render(<OwnTerminalAgents projectId="example" />))
  expect(host.textContent).not.toContain('Helper')
})

it('collapses offline external terminal agents behind an Offline disclosure while keeping online ones visible', async () => {
  vi.mocked(teamRequest).mockReset().mockResolvedValue({
    agents: [
      { id: 'live', name: 'Active CLI', provider: 'claude-code', provider_name: 'Claude Code', address: 'agent:own/live', online: true, presence: 'online', activity: 'Idle' },
      { id: 'stale', name: 'computer use', provider: 'codex-cli', provider_name: 'Codex', address: 'agent:own/stale', online: false, presence: 'Offline', activity: 'Offline' },
    ],
  } as never)
  await act(async () => root.render(<OwnTerminalAgents projectId="example" />))
  expect(host.textContent).toContain('Active CLI')
  expect(host.textContent).toContain('Offline · 1')
  expect(host.textContent).not.toContain('computer use')

  const disclosure = [...host.querySelectorAll('button')].find(button => button.textContent?.includes('Offline · 1'))!
  await act(async () => disclosure.click())
  expect(host.textContent).toContain('computer use')
})

