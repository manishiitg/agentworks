// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

const host = document.createElement('div')
document.body.append(host)
const root = createRoot(host)

const mocks = vi.hoisted(() => ({
  post: vi.fn(),
  askViaOwn: vi.fn().mockReturnValue(true),
  navigate: vi.fn(),
  toast: vi.fn(),
  team: { view: undefined, target: { project: 'crew' }, error: '' } as any,
}))

vi.mock('../../stores/useChatStore', () => ({
  useChatStore: Object.assign(
    (select: any) => select({ chatTabs: {}, tabEvents: {}, activeSessionsCache: [], sessionRuntimeStates: {} }),
    { getState: () => ({ chatTabs: {}, addToast: mocks.toast }) },
  ),
}))
vi.mock('../../stores/useAuthStore', () => ({
  useAuthStore: (select: any) => select({ user: { id: 'viewer', username: 'priya' } }),
}))
vi.mock('../../stores/useConnectedWorkStore', () => ({
  useConnectedWorkStore: (select: any) => select({ connections: [{ id: 'srv-1', user: { id: 'srv-viewer' } }] }),
}))
vi.mock('../../stores/useCapabilitiesStore', () => ({
  useCapabilitiesStore: (select: any) => select({ capabilities: { voice: { available: false } } }),
}))
vi.mock('../../stores/useChatDisplayStore', () => ({
  useChatDisplayStore: Object.assign(
    (select: any) => select({ showMicrophone: false, voiceAutoSendPhone: false }),
    { getState: () => ({ showMicrophone: false, voiceAutoSendPhone: false }) },
  ),
}))
vi.mock('../../utils/agentPurposeDraft', () => ({
  fillAskFromMyAgentDraft: (...args: unknown[]) => mocks.askViaOwn(...args),
}))
vi.mock('../../utils/appNavigation', () => ({
  openAppProduct: (...args: unknown[]) => mocks.navigate(...args),
}))
vi.mock('../../utils/chatIdentity', () => ({
  captureChatIdentity: () => 1,
  isChatIdentityCurrent: (v: number) => v === 1,
  onChatIdentityInvalidate: () => () => {},
}))
vi.mock('../../utils/desktopConnection', () => ({
  getRawActiveWorkspaceId: () => 'local',
}))
vi.mock('../../services/api', () => ({
  default: { post: (...args: unknown[]) => mocks.post(...args) },
  getAuthToken: () => '',
  getApiBaseUrl: () => '',
  getDesktopApiBaseUrl: () => '',
  onAuthTokenChange: () => () => {},
}))
vi.mock('./teamApi', () => ({
  useTeamTab: () => mocks.team,
  teamFailure: (e: unknown) => ({ code: (e as { code?: string })?.code || '', message: e instanceof Error ? e.message : 'failed' }),
}))

import { DirectAskChat, DirectAskHeader } from './DirectAskChat'
import {
  closeTerminalConversation,
  openAskAgent,
  shownTerminalConversation,
  useTerminalConversationSelection,
  type DirectAskAgent,
} from './terminalConversationSelection'
import {
  canAskSeparatelyFromAgent,
  formatRemainingCountdown,
  pairExpiresAtOf,
} from './unifiedShareReceiver'
import { ORG_SHARED_PIN_PROJECT, resolveSharedPinScope, useSharedAgentPinsStore } from './sharedAgentPins'

const textbox = () => host.querySelector('textarea')
const type = async (value: string) =>
  act(async () => {
    const el = textbox()!
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!.call(el, value)
    el.dispatchEvent(new Event('input', { bubbles: true }))
  })

const baseAgent: DirectAskAgent = {
  id: 'agent-1',
  name: 'Deploy Helper',
  address: 'agent:sam/deploy-helper',
  ownerId: 'sam',
  ownerName: 'Sam',
  purpose: 'Answers deploy status and rollback questions',
  examples: ['What shipped today?', 'Check status for ___'],
  questionsOnly: false,
  online: true,
  working: false,
  projectId: 'crew',
  source: 'team',
}

afterEach(async () => {
  await act(async () => root.render(null))
  closeTerminalConversation()
  useSharedAgentPinsStore.getState().reset()
  window.localStorage.clear()
  vi.clearAllMocks()
  mocks.team = { view: undefined, target: { project: 'crew' }, error: '' }
  mocks.askViaOwn.mockReturnValue(true)
})

describe('DirectAskChat (#8903 §4.3)', () => {
  it('renders private-history banner with zero owner transcript, sends direct ask, supports Ask via my agent and Pin', async () => {
    mocks.post
      .mockResolvedValueOnce({ data: { inbox_id: 'inbox-1', message_id: 'm1', delivery: 'delivered' } })
      .mockResolvedValueOnce({ data: { messages: [{ message_id: 'm2', sender: 'Deploy Helper', message: 'v1.2 shipped cleanly.' }], next_cursor: 2 } })
    const onTogglePin = vi.fn()

    await act(async () =>
      root.render(
        <DirectAskChat
          target={{ project: 'crew' }}
          agent={baseAgent}
          isPinned={false}
          onTogglePin={onTogglePin}
        />,
      ),
    )

    // Zero owner transcript mounted; privacy banner + card visible.
    expect(host.querySelector('[data-teammate-transcript]')).toBeNull()
    expect(host.querySelector('[data-testid="direct-ask-banner"]')?.textContent).toContain("Sam's chat history is private")
    expect(host.querySelector('[data-testid="direct-ask-card"]')?.textContent).toContain('Deploy Helper')
    expect(host.querySelector('[data-testid="direct-ask-card"]')?.textContent).toContain('Answers deploy status')

    // Pin toggle works.
    const pinBtn = host.querySelector<HTMLButtonElement>('[data-testid="direct-ask-pin"]')!
    expect(pinBtn.getAttribute('aria-pressed')).toBe('false')
    await act(async () => { pinBtn.click() })
    expect(onTogglePin).toHaveBeenCalledTimes(1)

    // Ask via my agent drafts in the viewer's own chat without touching owner chat.
    const viaOwn = host.querySelector<HTMLButtonElement>('[data-testid="direct-ask-via-my-agent"]')!
    await act(async () => { viaOwn.click() })
    expect(mocks.askViaOwn).toHaveBeenCalledWith('crew', 'Sam', 'Deploy Helper', 'agent:sam/deploy-helper', '')

    // Direct Ask typing sends to the agent address and renders only viewer Q&A.
    await type('Is staging healthy?')
    await act(async () => {
      host.querySelector('form')!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
    })
    expect(mocks.post).toHaveBeenCalledWith(
      '/api/external/v1/call',
      expect.objectContaining({
        name: 'messages',
        arguments: expect.objectContaining({
          action: 'ask',
          target: 'agent:sam/deploy-helper',
          message: 'Is staging healthy?',
        }),
      }),
      expect.anything(),
    )
    expect(host.textContent).toContain('Is staging healthy?')
    expect(host.textContent).toContain('v1.2 shipped cleanly.')
  })

  it('locks free text on questions_only, runs preset chips, fill-in blanks, and callable functions', async () => {
    mocks.post
      .mockResolvedValueOnce({ data: { inbox_id: 'inbox-q', message_id: 'mq1', delivery: 'delivered' } })
      .mockResolvedValueOnce({ data: { messages: [], next_cursor: 1 } })
    const onCallFunction = vi.fn().mockResolvedValue({ output: 'Build #42 green' })

    await act(async () =>
      root.render(
        <DirectAskChat
          target={{ project: 'crew' }}
          agent={{
            ...baseAgent,
            source: 'org',
            questionsOnly: true,
            functions: [
              { name: 'status_check', description: 'Check live status' },
              { name: 'lookup_order', description: 'Lookup order', input_keys: ['order_id'] },
            ],
          }}
          onCallFunction={onCallFunction}
        />,
      ),
    )

    // Free-text composer is locked/absent when questions_only is true.
    expect(textbox()).toBeNull()
    expect(host.querySelector('[data-testid="ask-presets-only"]')).toBeTruthy()

    // Clicking a plain preset sends immediately.
    const presetBtn = [...host.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent === 'What shipped today?')!
    await act(async () => { presetBtn.click() })
    expect(mocks.post).toHaveBeenCalledWith(
      '/api/external/v1/call',
      expect.objectContaining({
        arguments: expect.objectContaining({ action: 'ask', target: 'agent:sam/deploy-helper', message: 'What shipped today?' }),
      }),
      expect.anything(),
    )

    // Clicking a zero-input callable function runs it and displays viewer-only result.
    const statusFnBtn = [...host.querySelectorAll<HTMLButtonElement>('[data-testid="direct-ask-function-btn"]')].find(
      b => b.textContent?.includes('status_check'),
    )!
    await act(async () => { statusFnBtn.click() })
    expect(onCallFunction).toHaveBeenCalledWith({ name: 'status_check', description: 'Check live status' }, {})
    expect(host.querySelector('[data-testid="direct-ask-function-result"]')?.textContent).toContain('Build #42 green')

    // Clicking a parameterized function opens its inline form and submits keyed inputs.
    const lookupFnBtn = [...host.querySelectorAll<HTMLButtonElement>('[data-testid="direct-ask-function-btn"]')].find(
      b => b.textContent?.includes('lookup_order'),
    )!
    await act(async () => { lookupFnBtn.click() })
    const fnForm = host.querySelector<HTMLFormElement>('[data-testid="direct-ask-function-form"]')!
    expect(fnForm).toBeTruthy()
    const input = fnForm.querySelector<HTMLInputElement>('input')!
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, 'ORD-9')
      input.dispatchEvent(new Event('input', { bubbles: true }))
    })
    await act(async () => { fnForm.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true })) })
    expect(onCallFunction).toHaveBeenLastCalledWith(
      { name: 'lookup_order', description: 'Lookup order', input_keys: ['order_id'] },
      { order_id: 'ORD-9' },
    )
  })

  it('handles offline agent with Send when back online (offline=wait) and Cancel, including on preset clicks', async () => {
    const offlineErr = Object.assign(new Error('offline'), {
      isAxiosError: true,
      response: { data: { error: { code: 'offline_choice', line: "Sam's Mac is offline right now." } } },
    })
    mocks.post
      .mockRejectedValueOnce(offlineErr)
      .mockResolvedValueOnce({ data: { inbox_id: 'inbox-wait', message_id: 'mw1', delivery: 'queued' } })
      .mockResolvedValueOnce({ data: { messages: [], next_cursor: 1 } })

    await act(async () =>
      root.render(
        <DirectAskChat
          target={{ project: 'crew' }}
          agent={{ ...baseAgent, online: false, questionsOnly: true }}
        />,
      ),
    )

    expect(host.querySelector('[data-testid="direct-ask-offline"]')?.textContent).toContain("Sam's Mac is offline")

    // Trigger offline_choice via a preset click (draft is empty).
    const presetBtn = [...host.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent === 'What shipped today?')!
    await act(async () => { presetBtn.click() })

    const offlineBar = host.querySelector('[data-testid="ask-offline-choice"]')!
    expect(offlineBar).toBeTruthy()
    const waitBtn = [...offlineBar.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent === 'Send when back online')!
    const cancelBtn = [...offlineBar.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent === 'Cancel')!
    expect(waitBtn.disabled).toBe(false)
    expect(cancelBtn).toBeTruthy()

    // Clicking Send when back online sends with offline: 'wait' using the pending preset text.
    await act(async () => { waitBtn.click() })
    expect(mocks.post).toHaveBeenCalledWith(
      '/api/external/v1/call',
      expect.objectContaining({
        arguments: expect.objectContaining({
          action: 'ask',
          target: 'agent:sam/deploy-helper',
          message: 'What shipped today?',
          offline: 'wait',
        }),
      }),
      expect.anything(),
    )
  })

  it('locks Direct Ask immediately when team Ask access is revoked', async () => {
    mocks.team = {
      target: { project: 'crew' },
      view: {
        unified_share: true,
        team: { on: true },
        agents: [{ id: 'agent-1', name: 'Deploy Helper', owner_name: 'Sam', shared: false, can_message: false, address: 'agent:sam/deploy-helper' }],
        reachable: [],
      },
    }
    const onBack = vi.fn()

    await act(async () =>
      root.render(<DirectAskChat target={{ project: 'crew' }} agent={baseAgent} onBack={onBack} />),
    )

    expect(host.querySelector('[data-testid="direct-ask-revoked"]')).toBeTruthy()
    expect(textbox()).toBeNull()
  })

  it('opens kind=ask selection via openAskAgent and renders DirectAskHeader', async () => {
    openAskAgent('crew', { project: 'crew' }, baseAgent)
    const sel = shownTerminalConversation(useTerminalConversationSelection.getState().selection, 'crew', 'local')
    expect(sel?.kind).toBe('ask')
    expect(sel?.askAgent?.id).toBe('agent-1')

    const close = vi.fn()
    await act(async () => root.render(<DirectAskHeader selection={sel!} close={close} />))
    expect(host.querySelector('[data-testid="direct-ask-header"]')?.textContent).toContain('Deploy Helper')
    expect(host.querySelector('[data-testid="direct-ask-header"]')?.textContent).toContain('Ask')
    await act(async () => { host.querySelector<HTMLButtonElement>('[aria-label="Back to chat"]')!.click() })
    expect(close).toHaveBeenCalledTimes(1)
  })

  it('wires Pin / Unpin directly to useSharedAgentPins for both Team and Org scopes', async () => {
    openAskAgent('crew', { project: 'crew' }, baseAgent)
    const sel = shownTerminalConversation(useTerminalConversationSelection.getState().selection, 'crew', 'local')!

    // Team pin via DirectAskHeader writes under (viewer, local, crew).
    await act(async () => root.render(<DirectAskHeader selection={sel} close={vi.fn()} />))
    const teamScope = resolveSharedPinScope({ viewer: 'viewer', server: 'local', project: 'crew' })
    const headerPinBtn = host.querySelector<HTMLButtonElement>('[data-testid="direct-ask-pin"]')!
    expect(headerPinBtn.textContent).toContain('Pin')
    expect(headerPinBtn.getAttribute('aria-pressed')).toBe('false')
    await act(async () => { headerPinBtn.click() })
    expect(useSharedAgentPinsStore.getState().isPinned(teamScope, 'agent-1')).toBe(true)
    expect(host.querySelector<HTMLButtonElement>('[data-testid="direct-ask-pin"]')!.textContent).toContain('Unpin')
    await act(async () => { host.querySelector<HTMLButtonElement>('[data-testid="direct-ask-pin"]')!.click() })
    expect(useSharedAgentPinsStore.getState().isPinned(teamScope, 'agent-1')).toBe(false)

    // Org pin via standalone DirectAskChat writes under (srv-viewer, srv-1, 'org').
    await act(async () =>
      root.render(
        <DirectAskChat
          target={{ project: 'remote-proj', connection: 'srv-1' }}
          agent={{ ...baseAgent, id: 'org-bot-1', address: 'agent:org/bot-1', source: 'org', projectId: 'remote-proj', connection: 'srv-1' }}
        />,
      ),
    )
    const orgScope = resolveSharedPinScope({ viewer: 'srv-viewer', server: 'srv-1', project: ORG_SHARED_PIN_PROJECT })
    const orgPinBtn = host.querySelector<HTMLButtonElement>('[data-testid="direct-ask-pin"]')!
    await act(async () => { orgPinBtn.click() })
    expect(useSharedAgentPinsStore.getState().isPinned(orgScope, 'org-bot-1')).toBe(true)
    expect(host.querySelector<HTMLButtonElement>('[data-testid="direct-ask-pin"]')!.getAttribute('aria-pressed')).toBe('true')
  })
})

describe('unifiedShareReceiver helpers', () => {
  it('formats countdowns and detects expiry', () => {
    const base = Date.parse('2026-12-18T10:00:00Z')
    expect(formatRemainingCountdown('2026-12-18T10:28:00Z', base)).toEqual({ expired: false, label: '28m left' })
    expect(formatRemainingCountdown('2026-12-18T11:05:00Z', base)).toEqual({ expired: false, label: '1h 5m left' })
    expect(formatRemainingCountdown('2026-12-18T09:59:59Z', base)).toEqual({ expired: true, label: '' })
    expect(formatRemainingCountdown(undefined, base)).toBeNull()
  })

  it('reads pair_expires_at from top-level or nested pair state and keeps Ask independent', () => {
    expect(pairExpiresAtOf({ pair_expires_at: '2026-12-18T10:30:00Z' } as any)).toBe('2026-12-18T10:30:00Z')
    expect(pairExpiresAtOf({ pair: { active: true, scope: 'chosen', expires_at: '2026-12-18T10:45:00Z' } } as any)).toBe('2026-12-18T10:45:00Z')
    expect(canAskSeparatelyFromAgent({ shared: true, address: 'agent:sam/a' } as any, undefined)).toBe(true)
    expect(canAskSeparatelyFromAgent({ shared: false, can_message: false, address: 'agent:sam/a' } as any, undefined)).toBe(false)
    expect(canAskSeparatelyFromAgent({ shared: true } as any, undefined)).toBe(false)
  })
})
