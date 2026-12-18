// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { TeamRoutes } from './TeamRoutes'
import type { TeamPanelAgent } from './TeamPanel'
import {
  ORG_SHARED_PIN_PROJECT,
  resolveSharedPinScope,
  useSharedAgentPinsStore,
} from './sharedAgentPins'
import * as terminalSelection from './terminalConversationSelection'
import { SidebarCrewAgents } from '../../components/workspace/SidebarCrewAgents'
import { SidebarPinnedOrgAgents } from '../../components/workspace/SidebarPinnedOrgAgents'

const state = vi.hoisted(() => ({
  crewAgents: [] as Record<string, unknown>[],
  crewClosed: [] as Record<string, unknown>[],
  teamView: undefined as Record<string, unknown> | undefined,
  teamTarget: { project: 'crew', connection: 'srv-1' } as { project: string; connection?: string },
  authUserId: 'viewer-1',
  connections: [{ id: 'srv-1', name: 'Company', server: 'https://example.com', kind: 'server', user: { id: 'viewer-1' } }] as Record<string, unknown>[],
}))

vi.mock('../../services/clientEvents', () => ({ reportClientEvent: vi.fn() }))
vi.mock('./TeamAgentAsk', () => ({ AgentAskThread: () => <div data-testid="legacy-inline-thread" /> }))
vi.mock('../../components/chat/AgentCard', async importOriginal => ({
  ...await importOriginal<typeof import('../../components/chat/AgentCard')>(),
  useCrewAgentsStore: () => ({ projectId: 'crew', agents: state.crewAgents, closed: state.crewClosed }),
  AgentHoverCard: ({ children }: { children: React.ReactNode }) => <span>{children}</span>,
}))
vi.mock('../../stores/useChatStore', () => ({
  useChatStore: (select: (s: unknown) => unknown) => select({
    activeTabId: 'own-1',
    chatTabs: {},
    tabEvents: {},
    activeSessionsCache: [],
    markTabUnread: vi.fn(),
  }),
}))
vi.mock('../../stores/useLLMStore', () => ({
  useLLMStore: (select: (s: unknown) => unknown) => select({ providerManifest: [] }),
}))
vi.mock('../../stores/useAuthStore', () => ({
  useAuthStore: (select: (s: unknown) => unknown) => select({ user: { id: state.authUserId } }),
}))
vi.mock('../../stores/useConnectedWorkStore', () => ({
  useConnectedWorkStore: (select: (s: unknown) => unknown) => select({ connections: state.connections }),
}))
vi.mock('../../stores/useProductSurfaceStore', () => ({
  useProductSurfaceStore: (select: (s: unknown) => unknown) => select({ selectedWorkProjectId: 'crew' }),
}))
vi.mock('./teamApi', () => ({
  useTeamTab: () => ({ view: state.teamView, target: state.teamTarget, error: '' }),
  teamAgentFor: (agents: Record<string, unknown>[] | undefined, key?: string) =>
    (agents || []).find(a => a.key === key || a.watch_key === key || a.id === key),
  teamAgentForTab: () => undefined,
  agentSetupForTab: () => undefined,
}))
vi.mock('../../components/workspace/SidebarWatchMarks', async importOriginal => ({
  ...await importOriginal<typeof import('../../components/workspace/SidebarWatchMarks')>(),
  useProjectActiveWatches: () => ({ bySession: new Map(), byChatKey: new Map(), byChatId: new Map() }),
  useProjectPendingDrafts: () => new Map(),
}))
vi.mock('./OwnTerminalAgents', () => ({ OwnTerminalAgents: () => null }))
vi.mock('../../components/chat/agentMenuState', () => ({ useAgentMenuState: () => null }))
vi.mock('../../components/workspace/agentGroups', async importOriginal => ({
  ...await importOriginal<typeof import('../../components/workspace/agentGroups')>(),
  useAgentGroups: () => ({}),
  useAgentGroupsStore: { getState: () => ({ edit: vi.fn(), moveGroupUnder: vi.fn() }) },
}))

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

describe('Unified Share receiver UX (#8903)', () => {
  beforeEach(() => {
    localStorage.clear()
    useSharedAgentPinsStore.getState().reset()
    state.crewAgents = [{ tabId: 'own-1', key: 'crew:chat:own-1', name: 'My chat', isDefault: true }]
    state.crewClosed = []
    state.teamView = undefined
    state.authUserId = 'viewer-1'
  })

  afterEach(() => {
    vi.restoreAllMocks()
    localStorage.clear()
    useSharedAgentPinsStore.getState().reset()
  })

  it('TeamRoutes: Ask-only dedup, day-one auto-expand -> collapse once active, Pin/Unpin, and Direct Ask launch', async () => {
    const host = document.createElement('div')
    const root = createRoot(host)
    const openSpy = vi.spyOn(terminalSelection, 'openAskAgent').mockImplementation(() => {})
    const pinScope = resolveSharedPinScope({ viewer: 'viewer-1', server: 'srv-1', project: 'crew' })

    const askOnly: TeamPanelAgent = {
      id: 'ask-1',
      name: 'Release bot',
      person: 'Sam',
      person_id: 'sam',
      mine: false,
      shared: true,
      can_message: true,
      address: 'agent:sam/ask-1',
      chat_readable: false,
      chat_private_line: 'Ask only',
      online: true,
      place: 'server',
      purpose: 'Release status',
    }
    const bothFullAndAsk: TeamPanelAgent = {
      ...askOnly,
      id: 'both-1',
      name: 'Paired & shared',
      address: 'agent:sam/both-1',
      chat_invited: true,
      can_pair_write: true,
      chat_readable: true,
    }
    const ownChat: TeamPanelAgent = {
      id: 'own-1',
      name: 'My chat',
      person: 'Me',
      mine: true,
      shared: false,
      online: true,
      place: 'mac',
    }

    const renderRoutes = (agents: TeamPanelAgent[], hasNoOwnChats?: boolean) =>
      act(async () =>
        root.render(
          <TeamRoutes
            agents={agents}
            scope="crew-scope"
            target={{ project: 'crew', connection: 'srv-1' }}
            openOwn={vi.fn()}
            unifiedShare
            pinScope={pinScope}
            projectId="crew"
            hasNoOwnChats={hasNoOwnChats}
          />,
        ),
      )

    try {
      // Day 1 (0 own chats): auto-expands Team Agents and excludes bothFullAndAsk from Ask-only list.
      await renderRoutes([askOnly, bothFullAndAsk], true)
      const toggle = host.querySelector<HTMLButtonElement>('button[aria-label="Team Agents (1)"]')!
      expect(toggle.getAttribute('aria-expanded')).toBe('true')
      expect(host.textContent).toContain('Release bot')
      expect(host.textContent).not.toContain('Paired & shared')

      // Pin button pins to viewer/server/project store.
      const pinBtn = host.querySelector<HTMLButtonElement>('button[aria-label="Pin Release bot"]')!
      expect(pinBtn.getAttribute('aria-pressed')).toBe('false')
      await act(async () => pinBtn.click())
      expect(useSharedAgentPinsStore.getState().isPinned(pinScope, 'ask-1')).toBe(true)
      expect(host.querySelector('button[aria-label="Unpin Release bot"]')?.getAttribute('aria-pressed')).toBe('true')

      // Clicking Ask launches Direct Ask rather than mounting the legacy inline thread.
      const askBtn = host.querySelector<HTMLButtonElement>('button[aria-label="Ask Release bot"]')!
      await act(async () => askBtn.click())
      expect(openSpy).toHaveBeenCalledTimes(1)
      expect(host.querySelector('[data-testid="legacy-inline-thread"]')).toBeNull()

      // Once the newcomer creates their first own chat, Team Agents collapses automatically with count.
      await renderRoutes([ownChat, askOnly, bothFullAndAsk], false)
      expect(host.querySelector<HTMLButtonElement>('button[aria-label="Team Agents (1)"]')?.getAttribute('aria-expanded')).toBe('false')

      // Live revocation: removing Ask access drops the pin automatically.
      await renderRoutes([ownChat, { ...askOnly, can_message: false, shared: false }], false)
      expect(useSharedAgentPinsStore.getState().pinsFor(pinScope)).toEqual([])
      expect(host.childElementCount).toBe(0)
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('SidebarCrewAgents: renders distinct Shared with you subsection with badges, timer, dedup, Day-1 newcomer support, and live removals', async () => {
    const host = document.createElement('div')
    const root = createRoot(host)
    const futureExpiry = new Date(Date.now() + 28 * 60_000).toISOString()
    const pastExpiry = new Date(Date.now() - 60_000).toISOString()
    const pinScope = resolveSharedPinScope({ viewer: 'viewer-1', server: 'srv-1', project: 'crew' })

    const makeTeamView = (agents: Record<string, unknown>[], unifiedShare = true) => ({
      unified_share: unifiedShare,
      team: { on: true, name: 'Engineering', folder: { folders: [] } },
      people: [
        { user_id: 'viewer-1', name: 'Alice', you: true },
        { user_id: 'sam', name: 'Sam', you: false },
      ],
      agents,
      reachable: agents.map(a => ({ agent_id: a.id, name: a.name, person: 'Sam', online: true })),
    })

    const renderSidebar = () =>
      act(async () => root.render(<SidebarCrewAgents projectId="crew" preferences={{ account: 'viewer-1', connection: 'srv-1' }} />))

    try {
      // 1) Hidden when empty under unified_share.
      state.teamView = makeTeamView([])
      await renderSidebar()
      expect(host.querySelector('[data-testid="sidebar-shared-with-you"]')).toBeNull()
      expect(host.querySelector('[data-testid="sidebar-my-chats-heading"]')).toBeNull()

      // 2) Pin an Ask-only agent and share a timed full-chat agent (plus verify dedup when a pinned agent also gets Full chat).
      useSharedAgentPinsStore.getState().pin(pinScope, {
        id: 'ask-only-1',
        address: 'agent:sam/ask-only-1',
        name: 'Release bot',
        ownerId: 'sam',
        ownerName: 'Sam',
        online: true,
        source: 'team',
      })
      useSharedAgentPinsStore.getState().pin(pinScope, {
        id: 'full-1',
        address: 'agent:sam/full-1',
        name: 'Incident chat',
        ownerId: 'sam',
        ownerName: 'Sam',
        online: true,
        source: 'team',
      })

      state.teamView = makeTeamView([
        {
          id: 'full-1',
          key: 'crew:chat:full-1',
          watch_key: 'crew:chat:full-1',
          name: 'Incident chat',
          owner_id: 'sam',
          owner_name: 'Sam',
          mine: false,
          online: true,
          shared: true,
          can_message: true,
          address: 'agent:sam/full-1',
          chat_invited: true,
          can_pair_write: true,
          pair: { active: true, scope: 'chosen', expires_at: futureExpiry },
        },
        {
          id: 'ask-only-1',
          key: 'crew:chat:ask-only-1',
          name: 'Release bot',
          owner_id: 'sam',
          owner_name: 'Sam',
          mine: false,
          online: true,
          shared: true,
          can_message: true,
          address: 'agent:sam/ask-only-1',
          chat_private_line: 'Ask only',
        },
      ])

      await renderSidebar()
      const sharedSection = host.querySelector('[data-testid="sidebar-shared-with-you"]')!
      expect(sharedSection).toBeTruthy()
      expect(host.querySelector('[data-testid="sidebar-my-chats-heading"]')?.textContent).toBe('My chats')
      // Full-chat row shows Read & reply + timer pill and zero "Pairing" wording.
      expect(sharedSection.textContent).toContain('Incident chat')
      expect(sharedSection.textContent).toContain('Read & reply')
      expect(sharedSection.querySelector('[data-testid="sidebar-pair-timer"]')?.textContent).toMatch(/⏱\s*\d+m/)
      expect(sharedSection.textContent).not.toContain('Pairing')
      // Dedup: full-1 appears once (as Full chat, not duplicated in pinned Ask rows); ask-only-1 appears once as pinned Ask.
      const pinnedRows = sharedSection.querySelectorAll('[data-testid="sidebar-pinned-ask"]')
      expect(pinnedRows).toHaveLength(1)
      expect(pinnedRows[0].getAttribute('data-id')).toBe('ask-only-1')

      // 3) Day-1 newcomer with 0 own chats still sees Shared with you!
      state.crewAgents = []
      await renderSidebar()
      expect(host.querySelector('[data-testid="sidebar-shared-with-you"]')?.textContent).toContain('Incident chat')
      expect(host.querySelector('[data-testid="sidebar-my-chats-heading"]')).toBeNull()

      // 4) Live expiry + revocation: full-1 expires (and Ask revoked), ask-only-1 revoked -> subsection hides when empty!
      state.crewAgents = [{ tabId: 'own-1', key: 'crew:chat:own-1', name: 'My chat', isDefault: true }]
      state.teamView = makeTeamView([
        {
          id: 'full-1',
          key: 'crew:chat:full-1',
          watch_key: 'crew:chat:full-1',
          name: 'Incident chat',
          owner_id: 'sam',
          owner_name: 'Sam',
          mine: false,
          online: true,
          shared: false,
          can_message: false,
          chat_invited: true,
          can_pair_write: true,
          pair: { active: true, scope: 'chosen', expires_at: pastExpiry },
        },
      ])
      await renderSidebar()
      expect(host.querySelector('[data-testid="sidebar-shared-with-you"]')).toBeNull()
      expect(useSharedAgentPinsStore.getState().pinsFor(pinScope)).toEqual([])
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('SidebarPinnedOrgAgents: renders org-scoped pins hidden when empty and supports unpin + Direct Ask launch', async () => {
    const host = document.createElement('div')
    const root = createRoot(host)
    const openSpy = vi.spyOn(terminalSelection, 'openAskAgent').mockImplementation(() => {})
    const orgScope = resolveSharedPinScope({ viewer: 'viewer-1', server: 'srv-1', project: ORG_SHARED_PIN_PROJECT })

    try {
      await act(async () => root.render(<SidebarPinnedOrgAgents activeServer="srv-1" />))
      expect(host.querySelector('[data-testid="sidebar-org-shared-with-you"]')).toBeNull()

      await act(async () => {
        useSharedAgentPinsStore.getState().pin(orgScope, {
          id: 'org-bot-1',
          address: 'agent:org/bot-1',
          name: 'IT Helpdesk',
          ownerName: 'Ops',
          projectId: 'ops-proj',
          projectName: 'Ops',
          connection: 'srv-1',
          online: true,
          source: 'org',
        })
      })
      expect(host.querySelector('[data-testid="sidebar-org-shared-with-you"]')?.textContent).toContain('IT Helpdesk')

      await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="sidebar-pinned-org-ask"] button[role="listitem"]')!.click())
      expect(openSpy).toHaveBeenCalledWith(
        'crew',
        { project: 'ops-proj', connection: 'srv-1' },
        expect.objectContaining({ id: 'org-bot-1', name: 'IT Helpdesk', address: 'agent:org/bot-1', source: 'org' }),
      )

      await act(async () => host.querySelector<HTMLButtonElement>('button[aria-label="Unpin IT Helpdesk"]')!.click())
      expect(host.querySelector('[data-testid="sidebar-org-shared-with-you"]')).toBeNull()
    } finally {
      await act(async () => root.unmount())
    }
  })
})
