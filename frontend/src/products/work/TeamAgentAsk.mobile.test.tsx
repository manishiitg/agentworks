// @vitest-environment jsdom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

;(globalThis as unknown as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const mocks = vi.hoisted(() => ({
  isMobile: true,
  computerSummary: 'mac_off' as 'mac' | 'mac_off' | 'online' | null,
  teammateIdentity: {
    name: 'agentbridge',
    person: 'Alex',
    place: "Alex's Mac",
    online: true,
    working: true,
    hidden: false,
    inTeam: true,
    invited: false,
    terminal: false,
    canPairWrite: true,
    pair: { joined: true, started_at: '2026-12-12T12:00:00Z' },
    sessionId: 'sess-pair',
    agentId: 'agent-1',
    readable: true,
    project: 'proj-1',
    runtime: { cli: 'antigravity', model_id: 'gemini-4-neon-preview' },
    ask: { target: { project: 'proj-1' }, address: 'agent:Alex/agentbridge', enabled: true },
    own: [{ name: 'Helper', address: 'agent:me/helper', runtime: {}, ready: true, used: true }],
  },
}))

vi.mock('../../hooks/useMobileViewport', () => ({
  useMobileViewport: () => mocks.isMobile,
}))

vi.mock('./YourComputerPanel', () => ({
  useYourComputerSummary: () => mocks.computerSummary,
}))

vi.mock('./TeammateChatIdentity', () => ({
  SUMMARIZE_EVENT: 'agentworks:summarize-chat',
  useTeammateChatIdentity: () => mocks.teammateIdentity,
  TeammateBoxActions: () => <button type="button" data-testid="mock-summarize">Summarize</button>,
  TeammateComposerActions: () => null,
}))

vi.mock('./teamApi', () => ({
  crewPairAction: vi.fn().mockResolvedValue({}),
  crewPairCancelQueued: vi.fn().mockResolvedValue({}),
  crewPairManage: vi.fn().mockResolvedValue({}),
  crewPairQueue: vi.fn().mockResolvedValue({ messages: [] }),
  crewPairRefs: vi.fn().mockResolvedValue({ projects: [], agents: [], skills: [] }),
  crewPairSend: vi.fn().mockResolvedValue({}),
  teamFailure: () => ({ code: '', message: 'Error' }),
}))

vi.mock('../../components/chat/TodoBar', () => ({
  TodoBar: () => <div data-testid="mock-todo-bar" />,
}))

vi.mock('../../services/clientEvents', () => ({
  reportClientEvent: vi.fn(),
}))

import { TeamAgentAsk } from './TeamAgentAsk'
import { ChatLinkStatus } from '../../components/chat/ChatLinkStatus'
import { useChatStore } from '../../stores/useChatStore'
import { TID } from '../../testids'

describe('Mobile paired chat composer and Mac-off status (#7452)', () => {
  beforeEach(() => {
    mocks.isMobile = true
    mocks.computerSummary = 'mac_off'
    useChatStore.setState({
      sseLink: {},
      messageStates: {},
      chatTabs: {
        'tab-own': {
          tabId: 'tab-own',
          name: 'Own Agent',
          sessionId: 'sess-own',
          isStreaming: false,
          config: {},
          createdAt: 1,
          lastAccessedAt: 1,
        } as never,
      },
    })
  })

  afterEach(() => {
    mocks.isMobile = true
  })

  it('omits desktop ↵/⌘↵ shortcut hints on mobile and hides dead Send beside Stop while working', async () => {
    const host = document.createElement('div')
    document.body.append(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(<TeamAgentAsk tabId="tab-pair" />)
      })

      const textarea = host.querySelector(`[data-testid="${TID.TEAM_ASK_INPUT}"]`) as HTMLTextAreaElement | null
      expect(textarea).toBeTruthy()
      expect(textarea!.placeholder).toBe('Message agentbridge…')
      expect(textarea!.placeholder).not.toContain('⌘↵')
      expect(textarea!.placeholder).not.toContain('steer')

      const stopBtn = host.querySelector(`[data-testid="${TID.COMPOSER_STOP}"]`) as HTMLButtonElement | null
      const sendBtn = host.querySelector(`[data-testid="${TID.TEAM_ASK_SEND}"]`) as HTMLButtonElement | null
      expect(stopBtn).toBeTruthy()
      expect(sendBtn).toBeTruthy()
      expect(sendBtn!.className).toContain('max-md:hidden')
      expect(sendBtn!.className).toContain('max-md:rounded-full')

      // Desktop keeps the steer/queue shortcut hint.
      mocks.isMobile = false
      await act(async () => {
        root.render(<TeamAgentAsk tabId="tab-pair" />)
      })
      const desktopTextarea = host.querySelector(`[data-testid="${TID.TEAM_ASK_INPUT}"]`) as HTMLTextAreaElement | null
      expect(desktopTextarea!.placeholder).toContain('↵ steer · ⌘↵ queue')
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })

  it('hides duplicate Your Mac is off banner on mobile and while streaming, keeping it on idle desktop', async () => {
    const host = document.createElement('div')
    document.body.append(host)
    const root = createRoot(host)
    try {
      // Mobile: hidden (MobileCompanion header owns Mac status).
      mocks.isMobile = true
      await act(async () => {
        root.render(<ChatLinkStatus sessionId="sess-own" tabId="tab-own" macProjectId="proj-1" />)
      })
      expect(host.textContent).not.toContain('Your Mac is off')

      // Desktop + idle: shown.
      mocks.isMobile = false
      await act(async () => {
        root.render(<ChatLinkStatus sessionId="sess-own" tabId="tab-own" macProjectId="proj-1" />)
      })
      expect(host.textContent).toContain('Your Mac is off')

      // Desktop + streaming: hidden (live turn proves Mac is active).
      useChatStore.setState({
        chatTabs: {
          'tab-own': {
            tabId: 'tab-own',
            name: 'Own Agent',
            sessionId: 'sess-own',
            isStreaming: true,
            config: {},
            createdAt: 1,
            lastAccessedAt: 1,
          } as never,
        },
      })
      await act(async () => {
        root.render(<ChatLinkStatus sessionId="sess-own" tabId="tab-own" macProjectId="proj-1" />)
      })
      expect(host.textContent).not.toContain('Your Mac is off')
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })
})
