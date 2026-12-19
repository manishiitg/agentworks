// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useChatStore } from '../../stores/useChatStore'
import { TeamBox } from './TeamBox'
import { buildShareAccessState, buildShareCandidates, buildShareChangesForRecipients, buildShareStatusItems, sharePill } from './shareAccessModel'
import type { CrewSharePage, TeamTabAgent, TeamTabState, TeamTabView } from './teamApi'

const mocks = vi.hoisted(() => ({
  crewSharePage: vi.fn(),
  saveTeamAgentAccess: vi.fn(),
  saveTeamAgentRule: vi.fn(),
  teamRequest: vi.fn(),
  teamChanged: vi.fn(),
  agentCard: vi.fn(),
  orgTargets: vi.fn(),
}))

vi.mock('./teamApi', async () => {
  const actual = await vi.importActual<typeof import('./teamApi')>('./teamApi')
  return {
    ...actual,
    crewSharePage: mocks.crewSharePage,
    saveTeamAgentAccess: mocks.saveTeamAgentAccess,
    saveTeamAgentRule: mocks.saveTeamAgentRule,
    teamRequest: mocks.teamRequest,
    teamChanged: mocks.teamChanged,
    agentCard: mocks.agentCard,
  }
})

if (typeof globalThis.ResizeObserver === 'undefined') {
  globalThis.ResizeObserver = class {
    observe() {}
    unobserve() {}
    disconnect() {}
  }
}

vi.mock('../../api/orgAgents', () => ({
  orgAgentsApi: {
    targets: mocks.orgTargets,
  },
}))

vi.mock('./useChatPresence', () => ({
  useChatPresence: () => [],
}))

vi.mock('./ClaudeAILinkMenuItem', () => ({
  useClaudeAIMirroredViewers: () => [],
}))

vi.mock('../../api/crewFunctions', () => ({
  crewFunctionsApi: {
    list: vi.fn().mockResolvedValue({ functions: [] }),
  },
}))

vi.mock('../../components/chat/HeaderIconHint', () => ({
  HeaderIconHint: ({ children }: { children: React.ReactNode }) => <>{children}</>,
}))

function makeAgent(overrides: Partial<TeamTabAgent> = {}): TeamTabAgent {
  return {
    id: 'agent-1',
    key: 'proj:chat:lead',
    name: 'Launch planner',
    mine: true,
    online: true,
    can_change: true,
    can_edit_rule: true,
    can_set_purpose: true,
    has_rule: true,
    in_team: false,
    shared: false,
    audience: 'only_me',
    chat_share: 'private',
    detail: '',
    ...overrides,
  } as TeamTabAgent
}

function makeTeamState(
  viewOverrides: Partial<TeamTabView> = {},
  agentOverrides: Partial<TeamTabAgent> = {},
): TeamTabState {
  const agent = makeAgent(agentOverrides)
  return {
    target: { project: 'proj-online' },
    error: '',
    view: {
      panel_kind: 'online_team',
      unified_share: true,
      share_places_enabled: true,
      team: {
        name: 'AI Work Team',
        on: true,
        owner_id: 'owner-1',
        folder: { id: 'folder-1', path: '', name: 'AI Work' },
      },
      people: [
        { user_id: 'owner-1', name: 'Owner', you: true, note: 'owner' },
        { user_id: 'rakesh', name: 'Rakesh', you: false, note: 'Team' },
        { user_id: 'ayush', name: 'Ayush', you: false, note: 'Team' },
        { user_id: 'coowner-1', name: 'Maya', you: false, note: 'Co-owner' },
      ],
      agents: [agent],
      ...viewOverrides,
    } as unknown as TeamTabView,
  }
}

function makeSharePage(agentKey: string, askOverrides: Record<string, unknown> = {}): CrewSharePage {
  return {
    agents: [
      {
        key: agentKey,
        team: 'proj-online',
        team_key: agentKey,
        ask: {
          can_change: true,
          can_edit: true,
          can_org_share: true,
          chat_level: 'private',
          chat_options: [],
          chat_private: true,
          chat_share: 'private',
          limits: '',
          line: '',
          needs_setup: false,
          on: false,
          pair: 'only_me',
          pair_access_enabled: true,
          pair_timer_enabled: false,
          people: [],
          places: [
            {
              id: 'slack',
              title: 'Slack',
              enabled: false,
              suggestion: 'Reply in Slack',
              why: 'Share status updates in #ops.',
              example: 'Ask in #ops',
              reply: 'All checks passed.',
              action: 'Watch #ops for mentions.',
            },
          ],
          purpose: 'Tracks launch milestones',
          rules_label: '',
          share_options: [],
          shared: false,
          summary: '',
          title: 'Launch planner',
          ...askOverrides,
        },
      },
    ],
  } as unknown as CrewSharePage
}

describe('shareAccessModel (#9008)', () => {
  it('deduplicates teammates against org targets and keeps org-only targets ask-only', () => {
    const teammates = [
      { user_id: 'rakesh', name: 'Rakesh', you: false, note: 'Team' },
    ] as unknown as TeamTabView['people']
    const state = buildShareAccessState({
      source: { shared: false, pair: 'only_me' },
      teamName: 'AI Work Team',
      teammates,
      meId: 'owner-1',
    })
    const candidates = buildShareCandidates({
      teamOn: true,
      teamName: 'AI Work Team',
      teammates,
      canOrgShare: true,
      orgTeams: [{ team_id: 'qa-team', name: 'QA Team' }],
      orgPeople: [
        { user_id: 'rakesh', name: 'Rakesh', username: 'rakesh' },
        { user_id: 'sam', name: 'Sam', username: 'sam' },
      ],
      existingKeys: state.directKeys,
      meId: 'owner-1',
    })

    // Rakesh appears once as a full-chat-capable teammate, never duplicated as org_person.
    expect(candidates.filter(c => c.id === 'rakesh')).toHaveLength(1)
    expect(candidates.find(c => c.id === 'rakesh')?.target).toBe('person')
    expect(candidates.find(c => c.id === 'rakesh')?.supportsFullChat).toBe(true)

    // External org targets stay strictly ask-only.
    const sam = candidates.find(c => c.id === 'sam')!
    const qaTeam = candidates.find(c => c.id === 'qa-team')!
    expect(sam.target).toBe('org_person')
    expect(sam.supportsFullChat).toBe(false)
    expect(qaTeam.target).toBe('org_team')
    expect(qaTeam.supportsFullChat).toBe(false)

    // Never widen external org targets to view/collaborate.
    const changes = buildShareChangesForRecipients([sam, qaTeam], 'collaborate')
    expect(changes).toEqual([
      { target: 'org_person', id: 'sam', level: 'ask' },
      { target: 'org_team', id: 'qa-team', level: 'ask' },
    ])
  })

  it('lets a person outside the Team pair when Online Agents is on, saved on the agent itself (#9057)', () => {
    const candidates = buildShareCandidates({
      teamOn: true,
      teamName: 'AI Work Team',
      teammates: [] as unknown as TeamTabView['people'],
      canOrgShare: true,
      orgTeams: [{ team_id: 'qa-team', name: 'QA Team' }],
      orgPeople: [{ user_id: 'sam', name: 'Sam', username: 'sam' }],
      existingKeys: new Set<string>(),
      meId: 'owner-1',
      outsidersCanPair: true,
    })
    const sam = candidates.find(c => c.id === 'sam')!
    const qaTeam = candidates.find(c => c.id === 'qa-team')!
    expect(sam.supportsFullChat).toBe(true)
    expect(qaTeam.supportsFullChat).toBe(false)
    expect(buildShareChangesForRecipients([sam, qaTeam], 'collaborate')).toEqual([
      { target: 'person', id: 'sam', level: 'collaborate' },
      { target: 'org_team', id: 'qa-team', level: 'ask' },
    ])
    expect(buildShareChangesForRecipients([sam], 'ask')).toEqual([{ target: 'org_person', id: 'sam', level: 'ask' }])
  })

  it('builds closed-state status summary including named ask_people', () => {
    expect(
      buildShareStatusItems({
        source: { shared: false, ask_people: [{ user_id: 'rakesh', name: 'Rakesh' }] },
        fullLabel: '',
        time: '',
        inheritedCount: 0,
      }),
    ).toEqual(['Rakesh can ask'])

    expect(
      buildShareStatusItems({
        source: {
          shared: false,
          ask_people: [
            { user_id: 'rakesh', name: 'Rakesh' },
            { user_id: 'ayush', name: 'Ayush' },
          ],
        },
        fullLabel: 'Rakesh in chat',
        time: '12m left',
        inheritedCount: 1,
        placeNames: ['Slack'],
      }),
    ).toEqual(['2 can ask', 'Rakesh in chat · 12m left', 'Inherited project access', 'Slack'])
  })
})

it('the header pill shows only who can ask and how many can collaborate', () => {
  expect(sharePill({ shared: true }, 'chosen', 2)).toEqual({ ask: 'Team', collaborate: '2' })
  expect(sharePill({ shared: false, ask_people: [{ user_id: 'rakesh', name: 'Rakesh' }] }, 'only_me', 0)).toEqual({ ask: '1', collaborate: '' })
})

describe('TeamBox Unified Share popover (#9007, #9008)', () => {
  let host: HTMLDivElement
  let root: Root

  beforeEach(() => {
    ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
    localStorage.clear()
    mocks.crewSharePage.mockReset()
    mocks.saveTeamAgentAccess.mockReset()
    mocks.saveTeamAgentRule.mockReset()
    mocks.teamRequest.mockReset()
    mocks.teamChanged.mockReset()
    mocks.agentCard.mockReset().mockResolvedValue({ ok: false })
    mocks.orgTargets.mockReset().mockResolvedValue({
      teams: [{ team_id: 'qa-team', name: 'QA Team' }],
      people: [
        { user_id: 'rakesh', name: 'Rakesh', username: 'rakesh' },
        { user_id: 'sam', name: 'Sam', username: 'sam' },
      ],
    })
    host = document.createElement('div')
    document.body.appendChild(host)
    root = createRoot(host)
  })

  afterEach(async () => {
    await act(async () => { root.unmount() })
    host.remove()
  })

  const openSharePopover = async (state: TeamTabState, agent = state.view!.agents[0]) => {
    await act(async () => {
      root.render(
        <div data-chat-header>
          <TeamBox state={state} agent={agent} projectId="proj-online" tabId="tab-1" sessionId="sess-1" />
        </div>,
      )
    })
    const chip = host.querySelector<HTMLButtonElement>('[data-chip="share"]')!
    await act(async () => { chip.click() })
    await act(async () => {
      await Promise.resolve()
      await Promise.resolve()
      await Promise.resolve()
    })
  }

  it('renders single recipient-first popover without duration/extension pickers or Advanced form (#9007, #9008)', async () => {
    const state = makeTeamState({ co_owner_read_ids: ['coowner-1'] })
    mocks.crewSharePage.mockResolvedValue(makeSharePage('proj:chat:lead', { pair: 'only_me' }))

    await openSharePopover(state)

    const dialog = document.querySelector('[role="dialog"]')!
    expect(dialog).toBeTruthy()
    // #9007: no duration picker or extension controls on new shares.
    expect(dialog.textContent).not.toContain('Full chat duration')
    expect(dialog.textContent).not.toContain('30 min')
    expect(dialog.textContent).not.toContain('1 hour')
    expect(dialog.textContent).not.toContain('+30m')
    expect(dialog.textContent).not.toContain('No timer')
    // #9008: no two-column split, no Advanced form, no Via chat wizard.
    expect(dialog.textContent).not.toContain('Advanced')
    expect(dialog.textContent).not.toContain('Via chat')
    expect(dialog.textContent).toContain('Who can use Launch planner')

    // Honest inherited project access row shown even when private.
    const inheritedRow = dialog.querySelector('[data-testid="share-inherited-row-coowner-1"]')!
    expect(inheritedRow.textContent).toContain('Maya')
    expect(inheritedRow.textContent).toContain('Co-owner · Inherited project access')
    expect(inheritedRow.textContent).toContain('Can view')

    // Who can use it comes first, its places included; adding people comes second.
    const text = dialog.textContent!
    expect(text.indexOf('Who can use')).toBeLessThan(text.indexOf('Let people ask it'))

    // Each person gets their own level in one click: Rakesh asks, Ayush collaborates.
    expect(dialog.querySelector('[data-testid="share-permission-help"]')?.textContent).toContain('can’t see this chat')
    mocks.saveTeamAgentAccess.mockResolvedValueOnce({
      share: false, pair: 'only_me', people: undefined, ask_people: [{ user_id: 'rakesh', name: 'Rakesh' }],
    })
    await act(async () => { dialog.querySelector<HTMLButtonElement>('button[aria-label="Let Rakesh ask"]')!.click() })
    expect(mocks.saveTeamAgentAccess).toHaveBeenLastCalledWith(
      { project: 'proj-online', connection: undefined }, 'proj:chat:lead', [{ target: 'person', id: 'rakesh', level: 'ask' }],
    )
    mocks.saveTeamAgentAccess.mockResolvedValueOnce({
      share: false,
      pair: 'chosen',
      people: { active: true, scope: 'chosen', people: [{ user_id: 'ayush', name: 'Ayush' }] },
      pair_access: { default: 'type', people: { ayush: 'type' } },
      ask_people: [{ user_id: 'rakesh', name: 'Rakesh' }],
    })
    await act(async () => { dialog.querySelector<HTMLButtonElement>('button[aria-label="Let Ayush collaborate"]')!.click() })
    expect(mocks.saveTeamAgentAccess).toHaveBeenLastCalledWith(
      { project: 'proj-online', connection: undefined }, 'proj:chat:lead', [{ target: 'person', id: 'ayush', level: 'collaborate' }],
    )
    expect(mocks.saveTeamAgentRule).not.toHaveBeenCalled()

    // Inline rows appear in Who can use it with confirmation notice.
    expect(dialog.querySelector('[data-testid="share-access-row-person:rakesh"]')?.textContent).toContain('Can ask')
    expect(dialog.querySelector('[data-testid="share-access-row-person:ayush"]')?.textContent).toContain('Can collaborate')
    expect(dialog.querySelector('[role="status"]')?.textContent).toContain('Ayush · Can collaborate')
  })

  it('edits existing rows inline, discloses history exposure, and marks Remove direct access when Team still applies (#9008)', async () => {
    const state = makeTeamState()
    mocks.crewSharePage.mockResolvedValue(
      makeSharePage('proj:chat:lead', {
        shared: true,
        pair: 'chosen',
        people: [{ user_id: 'rakesh', name: 'Rakesh' }],
        pair_access: { default: 'type', people: { rakesh: 'view' } },
      }),
    )

    await openSharePopover(state)
    const dialog = document.querySelector('[role="dialog"]')!

    const rakeshBtn = dialog.querySelector<HTMLButtonElement>('button[aria-label="Change access for Rakesh"]')!
    expect(rakeshBtn.textContent).toContain('Can view')
    expect(mocks.saveTeamAgentAccess).not.toHaveBeenCalled()
    await act(async () => { rakeshBtn.click() })

    const menu = document.querySelector('[data-share-menu="true"]')!
    expect(menu.textContent).not.toContain('Can view')
    expect(menu.textContent).toContain('They can read past and future messages and reply.')
    expect(menu.textContent).toContain('Remove direct access')
    expect(menu.textContent).toContain('Team access still applies.')

    // An agent-set read-only grant stays intact until explicitly changed.
    mocks.saveTeamAgentAccess.mockResolvedValueOnce({
      share: true,
      pair: 'chosen',
      people: { active: true, scope: 'chosen', people: [{ user_id: 'rakesh', name: 'Rakesh' }] },
      pair_access: { default: 'type', people: { rakesh: 'type' } },
    })
    const collabItem = [...menu.querySelectorAll<HTMLButtonElement>('[role="menuitemradio"]')].find(b => b.textContent?.includes('Can collaborate'))!
    await act(async () => { collabItem.click() })

    expect(mocks.saveTeamAgentAccess).toHaveBeenLastCalledWith(
      { project: 'proj-online', connection: undefined },
      'proj:chat:lead',
      [{ target: 'person', id: 'rakesh', level: 'collaborate' }],
    )
    expect(dialog.querySelector('[data-testid="share-access-row-person:rakesh"]')?.textContent).toContain('Can collaborate')

    // Remove direct access for Rakesh -> Team access still applies.
    await act(async () => {
      dialog.querySelector<HTMLButtonElement>('button[aria-label="Change access for Rakesh"]')!.click()
    })
    const menu2 = document.querySelector('[data-share-menu="true"]')!
    mocks.saveTeamAgentAccess.mockResolvedValueOnce({
      share: true,
      pair: 'only_me',
      people: undefined,
    })
    const removeItem = [...menu2.querySelectorAll<HTMLButtonElement>('[role="menuitemradio"]')].find(b =>
      b.textContent?.includes('Remove direct access'),
    )!
    await act(async () => { removeItem.click() })

    expect(mocks.saveTeamAgentAccess).toHaveBeenLastCalledWith(
      { project: 'proj-online', connection: undefined },
      'proj:chat:lead',
      [{ target: 'person', id: 'rakesh', level: 'none' }],
    )
    expect(dialog.querySelector('[data-testid="share-access-row-person:rakesh"]')).toBeNull()
    expect(dialog.querySelector('[data-testid="share-access-row-team"]')).toBeTruthy()
    expect(dialog.querySelector('[role="status"]')?.textContent).toContain('Team access still applies.')
  })

  it('preserves legacy active timer countdown and End session without +30m or No timer controls (#9007)', async () => {
    const expiresAt = new Date(Date.now() + 20 * 60 * 1000).toISOString()
    const state = makeTeamState({}, { audience: 'chosen', people: [{ user_id: 'rakesh', name: 'Rakesh' }], pair_expires_at: expiresAt })
    mocks.crewSharePage.mockResolvedValue(
      makeSharePage('proj:chat:lead', {
        shared: true,
        pair: 'chosen',
        people: [{ user_id: 'rakesh', name: 'Rakesh' }],
        pair_access: { default: 'type', people: { rakesh: 'type' } },
        pair_expires_at: expiresAt,
      }),
    )

    await openSharePopover(state)
    const dialog = document.querySelector('[role="dialog"]')!
    const legacyBanner = dialog.querySelector('[data-testid="legacy-share-timer"]')!
    expect(legacyBanner).toBeTruthy()
    expect(legacyBanner.textContent).toContain('m left')
    expect(legacyBanner.textContent).toContain('End session')
    expect(legacyBanner.textContent).not.toContain('+30m')
    expect(legacyBanner.textContent).not.toContain('No timer')

    // Editing another recipient preserves existing timer without sending pair_timer.
    mocks.saveTeamAgentAccess.mockResolvedValueOnce({
      share: true,
      pair: 'chosen',
      people: { active: true, scope: 'chosen', people: [{ user_id: 'rakesh', name: 'Rakesh' }, { user_id: 'ayush', name: 'Ayush' }] },
      pair_access: { default: 'type', people: { rakesh: 'type', ayush: 'type' } },
      pair_expires_at: expiresAt,
    })
    // The Team can already ask, so only Collaborate is left to add for one person.
    expect(dialog.querySelector('button[aria-label="Let Ayush ask"]')).toBeNull()
    await act(async () => { dialog.querySelector<HTMLButtonElement>('button[aria-label="Let Ayush collaborate"]')!.click() })
    expect(mocks.saveTeamAgentAccess).toHaveBeenCalledWith(
      { project: 'proj-online', connection: undefined },
      'proj:chat:lead',
      [{ target: 'person', id: 'ayush', level: 'collaborate' }],
    )
    expect(mocks.saveTeamAgentRule).not.toHaveBeenCalled()
    expect(dialog.querySelector('[data-testid="legacy-share-timer"]')).toBeTruthy()

    // Clicking End session sends pair_timer='end' via saveTeamAgentRule and keeps Ask intact.
    mocks.saveTeamAgentRule.mockResolvedValueOnce({
      share: true,
      pair: 'only_me',
      people: undefined,
      ask_people: [{ user_id: 'ayush', name: 'Ayush' }],
    })
    const endBtn = [...legacyBanner.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent === 'End session')!
    await act(async () => { endBtn.click() })

    expect(mocks.saveTeamAgentRule).toHaveBeenLastCalledWith(
      { project: 'proj-online', connection: undefined },
      { agent_key: 'proj:chat:lead', pair_timer: 'end' },
    )
    expect(dialog.querySelector('[data-testid="legacy-share-timer"]')).toBeNull()
    expect(dialog.querySelector('[data-testid="share-access-row-team"]')).toBeTruthy()
  })

  it('keeps external Org targets locked to Can ask, preserves selection on save error, and keeps Places tab accessible (#9008)', async () => {
    const state = makeTeamState()
    mocks.crewSharePage.mockResolvedValue(makeSharePage('proj:chat:lead', { pair: 'only_me' }))

    await openSharePopover(state)
    const dialog = document.querySelector('[role="dialog"]')!

    // Search for external Org person "Sam".
    const input = dialog.querySelector<HTMLInputElement>('input[aria-label="Search people or teams"]')!
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, 'Sam')
      input.dispatchEvent(new Event('input', { bubbles: true }))
    })
    // External recipients can only ask.
    expect(dialog.querySelector('button[aria-label="Let Sam collaborate"]')).toBeNull()

    // A save error shows an alert and keeps Sam in the list.
    mocks.saveTeamAgentAccess.mockRejectedValueOnce(new Error('Couldn’t save'))
    await act(async () => { dialog.querySelector<HTMLButtonElement>('button[aria-label="Let Sam ask"]')!.click() })
    expect(dialog.querySelector('[role="alert"]')?.textContent).toContain('Couldn’t save')
    expect(dialog.querySelector('button[aria-label="Let Sam ask"]')).toBeTruthy()

    // The apps tab stays intact and does not grant people access.
    const placesTab = [...dialog.querySelectorAll<HTMLButtonElement>('[aria-label="Share options"] button')].find(b =>
      b.textContent === 'Slack & apps',
    )!
    await act(async () => { placesTab.click() })
    expect(dialog.textContent).toContain('Nobody there can see this chat.')
  })

  const openPermissions = async () => {
    const tab = [...document.querySelectorAll<HTMLButtonElement>('[aria-label="Share options"] button')].find(b => b.textContent === 'Permissions')!
    await act(async () => { tab.click() })
    return document.querySelector<HTMLElement>('section[aria-label="Permissions for Launch planner"]')!
  }
  const type = async (box: HTMLTextAreaElement, text: string) => {
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!.call(box, text)
      box.dispatchEvent(new Event('input', { bubbles: true }))
    })
  }
  const buttonIn = (root: Element, name: string) => [...root.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent === name)!

  it('sets the general rule and one person’s line in Permissions (#9057)', async () => {
    const state = makeTeamState()
    mocks.crewSharePage.mockResolvedValue(makeSharePage('proj:chat:lead', { limits: 'Read only' }))
    mocks.teamRequest.mockResolvedValue({ when_asks: [{ user_id: 'rakesh', name: 'Rakesh', line: 'Can deploy' }] })
    await openSharePopover(state)
    const panel = await openPermissions()

    const general = panel.querySelector('textarea')!
    expect(general.value).toBe('Read only')
    await type(general, 'Read and draft only')
    await act(async () => { buttonIn(panel, 'Save').click() })
    expect(mocks.teamRequest).toHaveBeenLastCalledWith(expect.anything(), '/agent-rule', 'POST', { agent_key: 'proj:chat:lead', when_others_ask: 'Read and draft only' })

    const add = panel.querySelector<HTMLSelectElement>('select[aria-label="Add a person"]')!
    await act(async () => { add.value = 'rakesh'; add.dispatchEvent(new Event('change', { bubbles: true })) })
    expect(panel.textContent).toContain('When Rakesh asks')
    await type(panel.querySelectorAll('textarea')[1], 'Can deploy')
    await act(async () => { buttonIn(panel, 'Save').click() })
    expect(mocks.teamRequest).toHaveBeenLastCalledWith(expect.anything(), '/agent-rule', 'POST', { agent_key: 'proj:chat:lead', when_asks: { rakesh: 'Can deploy' } })
    expect(panel.querySelectorAll('textarea')[1].value).toBe('Can deploy')
    expect(panel.querySelector('[aria-label="Only these questions"]')).toBeTruthy()
  })

  it('keeps the typed rule when saving fails, and shows functions for an online agent only (#9057)', async () => {
    mocks.crewSharePage.mockResolvedValue(makeSharePage('proj:chat:lead', { can_org_share: false }))
    mocks.teamRequest.mockRejectedValue(new Error('Couldn’t save'))
    await openSharePopover(makeTeamState())
    const panel = await openPermissions()
    expect(panel.textContent).not.toContain('Functions people can run')
    await type(panel.querySelector('textarea')!, 'Read only')
    await act(async () => { buttonIn(panel, 'Save').click() })
    expect(panel.querySelector('textarea')!.value).toBe('Read only')
    expect(document.querySelector('[role="alert"]')?.textContent).toContain('Couldn’t save')
  })

  it('lists connected places with who can use the agent, and opens them (#9057)', async () => {
    const page = makeSharePage('proj:chat:lead')
    page.agents[0].ask!.places![0].enabled = true
    mocks.crewSharePage.mockResolvedValue(page)
    await openSharePopover(makeTeamState())
    const row = document.querySelector('[data-testid="share-places-row"]')!
    expect(row.textContent).toContain('Slack')
    await act(async () => { buttonIn(row, 'Open Slack & apps').click() })
    const places = [...document.querySelectorAll('[aria-label="Share options"] button')].find(b => b.textContent === 'Slack & apps')!
    expect(places.getAttribute('aria-pressed')).toBe('true')
  })

  it('puts working together first for an agent on a Mac, and asking first for an online one (#9057)', async () => {
    mocks.crewSharePage.mockResolvedValue(makeSharePage('proj:chat:lead'))
    await openSharePopover(makeTeamState({}, { place: 'mac' }))
    const dialog = document.querySelector('[role="dialog"]')!
    const order = () => [...dialog.querySelectorAll('button[aria-label^="Let Rakesh"]')].map(b => b.textContent)
    expect(order()).toEqual(['Collaborate', 'Ask'])
    expect(dialog.querySelector('[data-testid="share-mac-note"]')).not.toBeNull()
    expect(dialog.querySelector('[data-testid="share-rule-row"]')).toBeNull()
  })

  it('sends plain words to the agent’s own chat from any tab (#9057)', async () => {
    const before = useChatStore.getState().chatTabs
    useChatStore.setState({ chatTabs: { 'tab-1': { tabId: 'tab-1', sessionId: 'sess-1', config: {}, metadata: {} } as never } })
    try {
      mocks.crewSharePage.mockResolvedValue(makeSharePage('proj:chat:lead'))
      await openSharePopover(makeTeamState())
      const form = document.querySelector<HTMLFormElement>('[role="dialog"] form')!
      const input = form.querySelector('input')!
      await act(async () => {
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, 'Let Rakesh ask, read only')
        input.dispatchEvent(new Event('input', { bubbles: true }))
      })
      await act(async () => { form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true })) })
      const queued = useChatStore.getState().getTabConfig('tab-1')?.queuedMessages || []
      expect(queued[0]).toContain('Let Rakesh ask, read only')
      expect(document.querySelector('[role="dialog"]')).toBeNull()
    } finally {
      useChatStore.setState({ chatTabs: before })
    }
  })

  it('shows functions in Permissions for an online agent (#9057)', async () => {
    mocks.crewSharePage.mockResolvedValue(makeSharePage('proj:chat:lead'))
    await openSharePopover(makeTeamState())
    expect((await openPermissions()).textContent).toContain('Functions people can run')
  })

  it('shows read-only access list when viewer cannot edit (#9008)', async () => {
    const state = makeTeamState({}, { can_change: false })
    mocks.crewSharePage.mockResolvedValue(
      makeSharePage('proj:chat:lead', {
        can_change: false,
        shared: true,
        pair: 'chosen',
        people: [{ user_id: 'rakesh', name: 'Rakesh' }],
      }),
    )

    await openSharePopover(state)
    const dialog = document.querySelector('[role="dialog"]')!
    expect(dialog.textContent).toContain('Only the owner can change access.')
    expect(dialog.querySelector('input[aria-label="Search people or teams"]')).toBeNull()
    expect(dialog.querySelector('button[aria-label="Change access for Rakesh"]')).toBeNull()
    expect(dialog.querySelector('[data-testid="share-access-row-person:rakesh"]')?.textContent).toContain('Can collaborate')
  })

  it('preserves read-only limits without offering new ones under Team collaboration (#9026)', async () => {
    const state = makeTeamState()
    mocks.crewSharePage.mockResolvedValue(
      makeSharePage('proj:chat:lead', {
        pair: 'whole_team',
        pair_access: { default: 'type', people: { rakesh: 'view' } },
      }),
    )

    await openSharePopover(state)
    const dialog = document.querySelector('[role="dialog"]')!

    // Under Whole Team Can collaborate, Rakesh (view exception) cannot be lowered to Can ask
    // and cannot remove the view-only cap directly (would silently broaden to Can collaborate).
    await act(async () => {
      dialog.querySelector<HTMLButtonElement>('button[aria-label="Change access for Rakesh"]')!.click()
    })
    const rowMenu = document.querySelector('[data-share-menu="true"]')!
    const askOpt = [...rowMenu.querySelectorAll<HTMLButtonElement>('[role="menuitemradio"]')].find(b => b.textContent?.includes('Can ask'))!
    const removeOpt = [...rowMenu.querySelectorAll<HTMLButtonElement>('[role="menuitemradio"]')].find(b => b.textContent?.includes('Remove direct access'))!
    expect(askOpt.disabled).toBe(true)
    expect(rowMenu.textContent).not.toContain('Can view')
    expect(removeOpt.disabled).toBe(true)

    expect(dialog.querySelector('[data-testid="share-candidate-list"]')?.textContent ?? '').not.toContain('Ayush')
    expect(mocks.saveTeamAgentAccess).not.toHaveBeenCalled()
  })

  it('requires an explicit choice to grant replies when the Team can already view (#9026)', async () => {
    const state = makeTeamState()
    mocks.crewSharePage.mockResolvedValue(
      makeSharePage('proj:chat:lead', { pair: 'whole_team', pair_access: { default: 'view' } }),
    )
    await openSharePopover(state)
    const dialog = document.querySelector('[role="dialog"]')!

    // The Team already reads this chat, so Ask is not offered for one person.
    expect(dialog.querySelector('button[aria-label="Let Ayush ask"]')).toBeNull()
    expect(mocks.saveTeamAgentAccess).not.toHaveBeenCalled()

    mocks.saveTeamAgentAccess.mockResolvedValueOnce({
      pair: 'whole_team',
      pair_access: { default: 'view', people: { ayush: 'type' } },
    })
    await act(async () => { dialog.querySelector<HTMLButtonElement>('button[aria-label="Let Ayush collaborate"]')!.click() })
    expect(mocks.saveTeamAgentAccess).toHaveBeenLastCalledWith(
      { project: 'proj-online', connection: undefined },
      'proj:chat:lead',
      [{ target: 'person', id: 'ayush', level: 'collaborate' }],
    )
  })

  it('limits a collaborating Team to a few people in one click (#9057)', async () => {
    mocks.crewSharePage.mockResolvedValue(makeSharePage('proj:chat:lead', { pair: 'whole_team', pair_access: { default: 'type' } }))
    await openSharePopover(makeTeamState())
    const dialog = document.querySelector('[role="dialog"]')!
    mocks.saveTeamAgentAccess.mockResolvedValueOnce({ share: true, pair: 'only_me' })
    await act(async () => { buttonIn(dialog, 'Let only some people collaborate').click() })
    expect(mocks.saveTeamAgentAccess).toHaveBeenLastCalledWith(
      { project: 'proj-online', connection: undefined }, 'proj:chat:lead', [{ target: 'team', level: 'ask' }],
    )
    expect(dialog.querySelector('[data-testid="share-limit-team"]')).toBeNull()
    expect(dialog.querySelector('button[aria-label="Let Ayush collaborate"]')).toBeTruthy()
  })

  it('shows Checking expiry and triggers teamChanged once a legacy pair_expires_at passes (#9007)', async () => {
    const expiredAt = new Date(Date.now() - 5000).toISOString()
    const state = makeTeamState({}, { audience: 'chosen', people: [{ user_id: 'rakesh', name: 'Rakesh' }], pair_expires_at: expiredAt })
    mocks.crewSharePage.mockResolvedValue(
      makeSharePage('proj:chat:lead', {
        pair: 'chosen',
        people: [{ user_id: 'rakesh', name: 'Rakesh' }],
        pair_expires_at: expiredAt,
      }),
    )

    await openSharePopover(state)
    const dialog = document.querySelector('[role="dialog"]')!
    expect(dialog.querySelector('[data-testid="legacy-share-timer"]')?.textContent).toContain('Checking expiry…')
    expect(mocks.teamChanged).toHaveBeenCalled()
  })
})
