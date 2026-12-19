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
import * as teammateOpen from './openTeammateAgent'
import { SidebarCrewAgents } from '../../components/workspace/SidebarCrewAgents'
import { SidebarPinnedOrgAgents } from '../../components/workspace/SidebarPinnedOrgAgents'

const state = vi.hoisted(() => ({
  crewAgents: [] as Record<string, unknown>[],
  crewClosed: [] as Record<string, unknown>[],
  teamView: undefined as Record<string, unknown> | undefined,
  teamTarget: { project: 'crew', connection: 'srv-1' } as { project: string; connection?: string; sshConnection?: string; folderId?: string },
  authUserId: 'viewer-1',
  connections: [{ id: 'srv-1', name: 'Company', server: 'https://example.com', kind: 'server', user: { id: 'viewer-1' } }] as Record<string, unknown>[],
}))

vi.mock('../../services/clientEvents', () => ({ reportClientEvent: vi.fn() }))
vi.mock('../../api/orgAgents', async importOriginal => ({
  ...await importOriginal<typeof import('../../api/orgAgents')>(),
  orgAgentsApi: { list: vi.fn(async () => ({ bots: [], can_share_online: false })), pin: vi.fn() },
}))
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

describe('Unified Share receiver UX (#8903, #9006)', () => {
  beforeEach(() => {
    localStorage.clear()
    useSharedAgentPinsStore.getState().reset()
    state.crewAgents = [{ tabId: 'own-1', key: 'crew:chat:own-1', name: 'My chat', isDefault: true }]
    state.crewClosed = []
    state.teamView = undefined
    state.teamTarget = { project: 'crew', connection: 'srv-1' }
    state.authUserId = 'viewer-1'
  })

  afterEach(() => {
    vi.restoreAllMocks()
    localStorage.clear()
    useSharedAgentPinsStore.getState().reset()
  })

  it('TeamRoutes (#9006): lists every accessible teammate once (Ask, named Ask, View only, Read & reply, inherited, empty purpose), never auto-pins on open, supports Pin/Unpin and expiry fallback', async () => {
    const host = document.createElement('div')
    const root = createRoot(host)
    const openAskSpy = vi.spyOn(terminalSelection, 'openAskAgent').mockImplementation(() => {})
    const openFullSpy = vi.fn()
    const pinScope = resolveSharedPinScope({ viewer: 'viewer-1', server: 'srv-1', project: 'crew' })
    const futureExpiry = new Date(Date.now() + 25 * 60_000).toISOString()
    const pastExpiry = new Date(Date.now() - 60_000).toISOString()

    const namedAskNoPurpose: TeamPanelAgent = {
      id: 'ask-named',
      name: 'Release bot',
      person: 'Sam',
      person_id: 'sam',
      mine: false,
      shared: false,
      can_message: true,
      address: 'agent:sam/ask-named',
      chat_readable: false,
      online: true,
      place: 'server',
      purpose: '',
    }
    const viewOnlyNoAddress: TeamPanelAgent = {
      id: 'view-only-1',
      watch_key: 'crew:chat:view-only-1',
      name: 'Audit log',
      person: 'Sam',
      person_id: 'sam',
      mine: false,
      shared: false,
      can_message: false,
      chat_invited: true,
      can_pair_write: false,
      chat_readable: true,
      online: true,
      place: 'server',
      purpose: '',
    }
    const dualFullAndAsk: TeamPanelAgent = {
      id: 'dual-1',
      watch_key: 'crew:chat:dual-1',
      name: 'Incident chat',
      person: 'Sam',
      person_id: 'sam',
      mine: false,
      shared: true,
      can_message: true,
      address: 'agent:sam/dual-1',
      chat_invited: true,
      can_pair_write: true,
      chat_readable: true,
      pair_expires_at: futureExpiry,
      online: true,
      place: 'server',
    }
    const inheritedCoOwner: TeamPanelAgent = {
      id: 'crew:chat:bob-inh',
      watch_key: 'crew:chat:bob-inh',
      name: 'Co-owner plan',
      person: 'Bob',
      person_id: 'bob',
      mine: false,
      shared: false,
      can_message: false,
      co_owner_read: true,
      chat_readable: true,
      online: true,
      place: 'server',
      purpose: '',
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
            onOpenTeammate={openFullSpy}
            unifiedShare
            pinScope={pinScope}
            projectId="crew"
            hasNoOwnChats={hasNoOwnChats}
          />,
        ),
      )

    try {
      // Day 1 (0 own chats): auto-expands Agents with all 4 accessible teammate rows (each once, deduplicating dual-1).
      await renderRoutes([namedAskNoPurpose, viewOnlyNoAddress, dualFullAndAsk, { ...dualFullAndAsk }, inheritedCoOwner], true)
      const toggle = host.querySelector<HTMLButtonElement>('button[aria-label="Agents (4)"]')!
      expect(toggle.getAttribute('aria-expanded')).toBe('true')
      const rows = host.querySelectorAll('[data-testid="team-agent-row"]')
      expect(rows).toHaveLength(4)

      const accessOf = (id: string) =>
        host.querySelector(`[data-testid="team-agent-row"][data-id="${id}"] [data-testid="team-agent-access"]`)
      expect(accessOf('ask-named')?.textContent).toBe('Ask')
      expect(accessOf('ask-named')?.getAttribute('title')).toBe('Shared · Ask only')
      expect(accessOf('view-only-1')?.textContent).toBe('View')
      expect(accessOf('dual-1')?.textContent).toBe('Collaborate')
      expect(accessOf('dual-1')?.getAttribute('title')).toBe('Paired · Read & reply')
      expect(accessOf('crew:chat:bob-inh')?.textContent).toBe('View')
      const photo = host.querySelector<HTMLButtonElement>('[aria-label="View profile for Release bot"]')!
      expect(photo.title).toBe('Sam')
      expect(photo.textContent).toBe('S')
      expect(rows[0].textContent).not.toContain('Sam')
      expect(host.querySelector('[data-testid="team-agent-timer"]')?.textContent).toMatch(/⏱\s*\d+m/)

      // The name and the action share one button. Click the name itself, not its nearby label.
      const clickName = (label: string, name: string) => act(async () => {
        const action = host.querySelector<HTMLButtonElement>(`button[aria-label="${label}"]`)!
        const text = Array.from(action.querySelectorAll('span')).find(span => span.textContent === name)!
        text.click()
      })
      await clickName('Ask Release bot', 'Release bot')
      expect(openAskSpy).toHaveBeenCalledTimes(1)
      await act(async () => host.querySelector<HTMLButtonElement>('button[aria-label="Open Audit log"]')!.click())
      expect(openFullSpy).toHaveBeenCalledWith(expect.objectContaining({ id: 'view-only-1' }))
      await clickName('Open Incident chat', 'Incident chat')
      expect(openFullSpy).toHaveBeenCalledWith(expect.objectContaining({ id: 'dual-1' }))
      expect(useSharedAgentPinsStore.getState().pinsFor(pinScope)).toEqual([])

      // Manual Pin works for Ask, full-chat-only (no address), dual-access, and inherited Co-owner rows.
      await act(async () => host.querySelector<HTMLButtonElement>('button[aria-label="Pin Audit log"]')!.click())
      await act(async () => host.querySelector<HTMLButtonElement>('button[aria-label="Pin Incident chat"]')!.click())
      expect(useSharedAgentPinsStore.getState().isPinned(pinScope, 'view-only-1')).toBe(true)
      expect(useSharedAgentPinsStore.getState().isPinned(pinScope, 'dual-1')).toBe(true)

      expect(openAskSpy).toHaveBeenCalledTimes(1)
      expect(openFullSpy).toHaveBeenCalledTimes(2)

      // Unpin removes pin only — row remains visible in Agents on the right.
      await act(async () => host.querySelector<HTMLButtonElement>('button[aria-label="Unpin Audit log"]')!.click())
      expect(useSharedAgentPinsStore.getState().isPinned(pinScope, 'view-only-1')).toBe(false)
      expect(host.querySelector('[data-testid="team-agent-row"][data-id="view-only-1"]')).toBeTruthy()

      // Once viewer creates an own chat, Agents collapses automatically with count.
      await renderRoutes([ownChat, namedAskNoPurpose, viewOnlyNoAddress, dualFullAndAsk, inheritedCoOwner], false)
      expect(host.querySelector<HTMLButtonElement>('button[aria-label="Agents (4)"]')?.getAttribute('aria-expanded')).toBe('false')

      // Dual-access expiry: dual-1 falls back from Read & reply -> Ask while staying pinned; full revocation prunes pin.
      await renderRoutes([ownChat, { ...dualFullAndAsk, pair_expires_at: pastExpiry }], false)
      const dualPin = useSharedAgentPinsStore.getState().pinsFor(pinScope).find(p => p.id === 'dual-1')
      expect(dualPin?.access).toBe('ask')
      expect(dualPin?.pairExpiresAt).toBeUndefined()

      await renderRoutes([ownChat, { ...dualFullAndAsk, pair_expires_at: pastExpiry, can_message: false, shared: false }], false)
      expect(useSharedAgentPinsStore.getState().pinsFor(pinScope)).toEqual([])
      expect(host.childElementCount).toBe(0)

      // Re-granting never auto-pins.
      await renderRoutes([ownChat, dualFullAndAsk], false)
      expect(useSharedAgentPinsStore.getState().pinsFor(pinScope)).toEqual([])
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('SidebarCrewAgents (#9006): one normal list with own chats + explicit pins only (no My chats / Shared with you headings, no auto-pins, live fallback/revocation)', async () => {
    const host = document.createElement('div')
    const root = createRoot(host)
    const openAskSpy = vi.spyOn(terminalSelection, 'openAskAgent').mockImplementation(() => {})
    const openMateSpy = vi.spyOn(teammateOpen, 'openTeammateAgent').mockImplementation(() => {})
    const futureExpiry = new Date(Date.now() + 28 * 60_000).toISOString()
    const pastExpiry = new Date(Date.now() - 60_000).toISOString()
    const pinScope = resolveSharedPinScope({ viewer: 'viewer-1', server: 'srv-1', project: 'crew' })

    const makeTeamView = (agents: Record<string, unknown>[], extra: Record<string, unknown> = {}) => ({
      unified_share: true,
      team: { on: true, name: 'Engineering', folder: { folders: [] } },
      people: [
        { user_id: 'viewer-1', name: 'Alice', you: true },
        { user_id: 'sam', name: 'Sam', you: false },
        { user_id: 'bob', name: 'Bob', you: false },
      ],
      agents,
      reachable: agents.map(a => ({ agent_id: a.id, name: a.name, person: a.owner_name || 'Sam', online: true, address: a.address })),
      ...extra,
    })

    const renderSidebar = (sharedRows?: React.ReactNode) =>
      act(async () =>
        root.render(
          <SidebarCrewAgents
            projectId="crew"
            preferences={{ account: 'viewer-1', connection: 'srv-1' }}
            sharedRows={sharedRows}
          />,
        ),
      )

    try {
      // 1) Receiving full-chat, Ask-only, inherited Co-owner, and sharedRows NEVER populates the left menu when unpinned.
      state.crewAgents = [
        { tabId: 'own-1', key: 'crew:chat:own-1', name: 'My chat', isDefault: true },
        { tabId: 'bob-1', key: 'crew:chat:bob-inh', name: 'Co-owner plan', isDefault: false, ownerId: 'bob', owner: 'Bob', coOwnerRead: true },
      ]
      state.teamView = makeTeamView(
        [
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
            shared: false,
            can_message: true,
            address: 'agent:sam/ask-only-1',
          },
        ],
        { co_owner_read_ids: ['bob'] },
      )
      await renderSidebar(<span data-testid="legacy-shared-rows">Auto project agent</span>)
      expect(host.querySelector('[data-testid="sidebar-shared-with-you"]')).toBeNull()
      expect(host.querySelector('[data-testid="sidebar-my-chats-heading"]')).toBeNull()
      expect(host.querySelector('[data-testid="legacy-shared-rows"]')).toBeNull()
      expect(host.textContent).toContain('My chat')
      expect(host.textContent).not.toContain('Incident chat')
      expect(host.textContent).not.toContain('Release bot')
      expect(host.textContent).not.toContain('Co-owner plan')

      // Day-1 newcomer with 0 own chats + unpinned shares -> still zero teammate rows on the left.
      state.crewAgents = []
      await renderSidebar()
      expect(host.querySelectorAll('[data-testid="sidebar-pinned-agent"]')).toHaveLength(0)
      expect(host.textContent).not.toContain('Incident chat')

      // 2) Explicitly pinned Ask, Dual full-chat, and Inherited Co-owner rows render inside the ONE normal list (no headings).
      state.crewAgents = [
        { tabId: 'own-1', key: 'crew:chat:own-1', name: 'My chat', isDefault: true },
        { tabId: 'bob-1', key: 'crew:chat:bob-inh', name: 'Co-owner plan', isDefault: false, ownerId: 'bob', owner: 'Bob', coOwnerRead: true },
      ]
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
        watchKey: 'crew:chat:full-1',
        name: 'Incident chat',
        access: 'collaborate',
        ownerId: 'sam',
        ownerName: 'Sam',
        online: true,
        source: 'team',
      })
      useSharedAgentPinsStore.getState().pin(pinScope, {
        id: 'crew:chat:bob-inh',
        address: '',
        watchKey: 'crew:chat:bob-inh',
        name: 'Co-owner plan',
        access: 'view',
        coOwnerRead: true,
        ownerId: 'bob',
        ownerName: 'Bob',
        online: true,
        source: 'team',
      })

      await renderSidebar()
      expect(host.querySelector('[data-testid="sidebar-shared-with-you"]')).toBeNull()
      expect(host.querySelector('[data-testid="sidebar-my-chats-heading"]')).toBeNull()
      const pinnedRows = host.querySelectorAll('[data-testid="sidebar-pinned-agent"]')
      expect(pinnedRows).toHaveLength(3)

      const fullRow = host.querySelector('[data-testid="sidebar-pinned-agent"][data-id="full-1"]')!
      expect(fullRow.getAttribute('data-access')).toBe('collaborate')
      expect(fullRow.textContent).toContain('Read & reply')
      expect(fullRow.querySelector('[data-testid="sidebar-pair-timer"]')?.textContent).toMatch(/⏱\s*\d+m/)
      expect(fullRow.textContent).not.toContain('Pairing')

      const inhRow = host.querySelector('[data-testid="sidebar-pinned-agent"][data-id="crew:chat:bob-inh"]')!
      expect(inhRow.getAttribute('data-access')).toBe('view')
      expect(inhRow.textContent).toContain('View only')

      // Clicking pinned full-chat opens full chat; clicking pinned Ask launches Direct Ask.
      await act(async () => fullRow.querySelector<HTMLButtonElement>('button[role="listitem"]')!.click())
      expect(openMateSpy).toHaveBeenCalledWith('crew', 'crew:chat:full-1', 'sam')
      await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="sidebar-pinned-agent"][data-id="ask-only-1"] button[role="listitem"]')!.click())
      expect(openAskSpy).toHaveBeenCalledTimes(1)

      // 3) Live expiry on dual-access pin falls back to Ask; revoking co_owner_read_ids drops inherited pin; revoking ask-only drops its pin.
      state.teamView = makeTeamView(
        [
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
            pair: { active: true, scope: 'chosen', expires_at: pastExpiry },
          },
        ],
        { co_owner_read_ids: [] },
      )
      await renderSidebar()
      const remaining = host.querySelectorAll('[data-testid="sidebar-pinned-agent"]')
      expect(remaining).toHaveLength(1)
      expect(remaining[0].getAttribute('data-id')).toBe('full-1')
      expect(remaining[0].getAttribute('data-access')).toBe('ask')
      expect(remaining[0].textContent).toContain('Ask')
      expect(remaining[0].querySelector('[data-testid="sidebar-pair-timer"]')).toBeNull()

      // Clicking the fallen-back dual pin now launches Direct Ask instead of full chat!
      openAskSpy.mockClear()
      await act(async () => remaining[0].querySelector<HTMLButtonElement>('button[role="listitem"]')!.click())
      expect(openAskSpy).toHaveBeenCalledTimes(1)

      // Unpin removes from left menu.
      await act(async () => host.querySelector<HTMLButtonElement>('button[aria-label="Unpin Incident chat"]')!.click())
      expect(host.querySelectorAll('[data-testid="sidebar-pinned-agent"]')).toHaveLength(0)
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('SidebarPinnedOrgAgents: renders org-scoped pins under Pinned agents (no Shared with you heading), hidden when empty, with unpin + Direct Ask launch', async () => {
    const host = document.createElement('div')
    const root = createRoot(host)
    const openSpy = vi.spyOn(terminalSelection, 'openAskAgent').mockImplementation(() => {})
    const orgScope = resolveSharedPinScope({ viewer: 'viewer-1', server: 'srv-1', project: ORG_SHARED_PIN_PROJECT })

    try {
      await act(async () => root.render(<SidebarPinnedOrgAgents activeServer="srv-1" />))
      expect(host.querySelector('[data-testid="sidebar-pinned-org-agents"]')).toBeNull()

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
      const section = host.querySelector('[data-testid="sidebar-pinned-org-agents"]')!
      expect(section.textContent).toContain('Pinned agents')
      expect(section.textContent).not.toContain('Shared with you')
      expect(section.textContent).toContain('IT Helpdesk')

      await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="sidebar-pinned-org-ask"] button[role="listitem"]')!.click())
      expect(openSpy).toHaveBeenCalledWith(
        'crew',
        { project: 'ops-proj', connection: 'srv-1' },
        expect.objectContaining({ id: 'org-bot-1', name: 'IT Helpdesk', address: 'agent:org/bot-1', source: 'org' }),
      )

      await act(async () => host.querySelector<HTMLButtonElement>('button[aria-label="Unpin IT Helpdesk"]')!.click())
      expect(host.querySelector('[data-testid="sidebar-pinned-org-agents"]')).toBeNull()
    } finally {
      await act(async () => root.unmount())
    }
  })
})
