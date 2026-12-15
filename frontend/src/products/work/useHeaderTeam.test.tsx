// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { ChatTab } from '../../stores/useChatStore'
import type { CrewSharePage, TeamTabAgent, TeamTabState, TeamTabView } from './teamApi'
import { TeamBox } from './TeamBox'
import { useHeaderTeam } from './useHeaderTeam'

const mocks = vi.hoisted(() => ({
  hasDesktopConnections: vi.fn(() => false),
  remoteProjectConnection: vi.fn((_project?: string) => undefined as string | undefined),
  useChatTeam: vi.fn((_project?: string, _chat?: string, _connection?: string) => ({
    state: { error: '' } as TeamTabState,
    agent: undefined as TeamTabAgent | undefined,
  })),
  crewSharePage: vi.fn(),
  teamRequest: vi.fn(),
  teamChanged: vi.fn(),
  agentCard: vi.fn(async (..._args: unknown[]) => ({ purpose: '', questions: [], when_others_ask: '', ok: true })),
  requestTeamCard: vi.fn((..._args: unknown[]) => true),
  listFunctions: vi.fn(async () => ({ can_manage: false, functions: [], calls: [] })),
}))

vi.mock('../../stores/useConnectedWorkStore', async importOriginal => {
  const actual = await importOriginal<typeof import('../../stores/useConnectedWorkStore')>()
  return {
    ...actual,
    hasDesktopConnections: () => mocks.hasDesktopConnections(),
  }
})
vi.mock('../../utils/remoteSessions', async importOriginal => {
  const actual = await importOriginal<typeof import('../../utils/remoteSessions')>()
  return {
    ...actual,
    remoteProjectConnection: (project?: string) => mocks.remoteProjectConnection(project),
  }
})
vi.mock('./useChatPresence', () => ({
  useChatPresence: () => [],
}))
vi.mock('../../utils/agentPurposeDraft', async importOriginal => {
  const actual = await importOriginal<typeof import('../../utils/agentPurposeDraft')>()
  return {
    ...actual,
    requestTeamCard: (...args: unknown[]) => mocks.requestTeamCard(...args),
  }
})
vi.mock('../../api/crewFunctions', async importOriginal => {
  const actual = await importOriginal<typeof import('../../api/crewFunctions')>()
  return {
    ...actual,
    crewFunctionsApi: { ...actual.crewFunctionsApi, list: () => mocks.listFunctions() },
  }
})
vi.mock('./teamApi', async importOriginal => {
  const actual = await importOriginal<typeof import('./teamApi')>()
  return {
    ...actual,
    useChatTeam: (project?: string, chat?: string, connection?: string) => mocks.useChatTeam(project, chat, connection),
    crewSharePage: (...args: unknown[]) => mocks.crewSharePage(...args),
    teamRequest: (...args: unknown[]) => mocks.teamRequest(...args),
    teamChanged: (...args: unknown[]) => mocks.teamChanged(...args),
    agentCard: (...args: unknown[]) => mocks.agentCard(...args),
  }
})

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })
if (typeof globalThis.ResizeObserver === 'undefined') {
  globalThis.ResizeObserver = class {
    observe() {}
    unobserve() {}
    disconnect() {}
  }
}

function makeAgent(overrides: Partial<TeamTabAgent> = {}): TeamTabAgent {
  return {
    id: 'team-agent-lead',
    key: 'team-agent-lead',
    watch_key: 'online-proj:chat:root-lead',
    name: 'Project lead',
    tab: 'main',
    mine: true,
    in_team: false,
    owner_id: 'owner-1',
    owner_name: 'Owner',
    place: 'server',
    online: true,
    audience: 'only_me',
    shared: true,
    can_change: true,
    can_edit_rule: true,
    can_set_purpose: true,
    chat_share: '',
    detail: '',
    purpose: 'Coordinates project work',
    examples: [],
    when_others_ask: '',
    when_others_line: '',
    has_rule: false,
    uses: [],
    ...overrides,
  }
}

function makeTab(overrides: Partial<ChatTab> = {}): ChatTab {
  return {
    tabId: 'tab-lead',
    name: 'Project lead',
    sessionId: 'sess-lead',
    isStreaming: false,
    metadata: {
      agentProfileId: 'work',
      agentProfileProjectId: 'online-proj',
      agentProfileConversationKey: 'online-proj:chat:root-lead',
      agentProfileIsDefaultAgent: true,
      agentProfileTabCanWrite: true,
    },
    ...overrides,
  } as ChatTab
}

function makeOnlineTeamState(overrides: Partial<TeamTabView> = {}, agents: TeamTabAgent[] = [makeAgent()]): TeamTabState {
  return {
    target: { project: 'online-proj' },
    error: '',
    view: {
      panel_kind: 'online_team',
      team: { on: false, name: 'Engineering', folder: { id: '' } },
      people: [
        { user_id: 'owner-1', name: 'Owner', you: true, note: 'owner' },
        { user_id: 'peer-1', name: 'Peer', you: false, note: 'Team' },
      ],
      agents,
      reachable: [],
      ...overrides,
    } as unknown as TeamTabView,
  }
}

function makeSharePage(key: string, overrides: Partial<NonNullable<CrewSharePage['agents'][number]['ask']>> = {}): CrewSharePage {
  return {
    options: [],
    agents: [{
      key,
      name: 'Project lead',
      line: 'Runs on the server',
      ask: {
        on: true,
        can_change: true,
        can_edit: true,
        title: 'Work together in this chat',
        line: '',
        pair: 'only_me',
        shared: true,
        share_options: [
          { value: 'only_me', label: 'Off', line: 'No one else works in it.' },
          { value: 'chosen', label: 'Chosen people', line: 'Chosen teammates read and type.' },
          { value: 'whole_team', label: 'Whole Team', line: 'Everyone in the Team reads and types.' },
        ],
        purpose: 'Coordinates project work',
        limits: '',
        needs_setup: false,
        chat_level: 'whole',
        chat_options: [],
        chat_private: false,
        chat_share: '',
        rules_label: 'Permissions…',
        summary: '',
        ...overrides,
      },
    }],
  } as unknown as CrewSharePage
}

describe('useHeaderTeam (#8446)', () => {
  let host: HTMLDivElement
  let root: ReturnType<typeof createRoot>

  beforeEach(() => {
    host = document.createElement('div')
    document.body.appendChild(host)
    root = createRoot(host)
    mocks.hasDesktopConnections.mockReturnValue(false)
    mocks.remoteProjectConnection.mockReturnValue(undefined)
    mocks.useChatTeam.mockReturnValue({ state: { error: '' }, agent: undefined })
    mocks.crewSharePage.mockResolvedValue(makeSharePage('team-agent-lead'))
    mocks.teamRequest.mockResolvedValue({})
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    host.remove()
    vi.clearAllMocks()
  })

  // Regression (#8446): online projects linked to a company Team return team.on=false with panel_kind=online_team and
  // standalone owner rows via crewServerTeamTabFor. The web header must show Pairing + Team chips and save to the project target.
  it('shows Pairing and Team chips for standalone online_team projects and saves Pair/Share to the direct project target', async () => {
    const teamState = makeOnlineTeamState()
    const ownChat = makeTab()

    function Harness() {
      const { chatTeam, ownTeamRow, showTeam } = useHeaderTeam(teamState, 'online-proj', ownChat, true)
      return (
        <div data-chat-header>
          {showTeam && (
            <TeamBox
              state={chatTeam}
              agent={ownTeamRow}
              projectId="online-proj"
              tabId={ownChat.tabId}
              sessionId={ownChat.sessionId ?? undefined}
            />
          )}
        </div>
      )
    }

    await act(async () => root.render(<Harness />))

    const pairChip = host.querySelector<HTMLButtonElement>('[data-chip="pairing"]')
    const teamChip = host.querySelector<HTMLButtonElement>('[data-chip="team"]')
    expect(pairChip).not.toBeNull()
    expect(teamChip).not.toBeNull()
    expect(pairChip?.getAttribute('aria-label')).toBe('Pairing · Off')
    expect(teamChip?.getAttribute('aria-label')).toBe('Team · Shared')

    // Open Pairing panel and switch to Whole Team -> POST /agent-rule to the online project target.
    await act(async () => { pairChip!.click() })
    await act(async () => { await Promise.resolve(); await Promise.resolve() })
    const wholeTeamRadio = [...document.querySelectorAll<HTMLButtonElement>('[role="radio"]')].find(btn => btn.textContent?.includes('Whole Team'))
    expect(wholeTeamRadio).toBeTruthy()
    await act(async () => { wholeTeamRadio!.click() })

    expect(mocks.teamRequest).toHaveBeenCalledWith(
      { project: 'online-proj', connection: undefined },
      '/agent-rule',
      'POST',
      { agent_key: 'team-agent-lead', pair: 'whole_team' },
    )

    // Open Team panel and toggle Share with Team -> POST /agent-rule to the online project target.
    mocks.teamRequest.mockClear()
    await act(async () => { teamChip!.click() })
    await act(async () => { await Promise.resolve(); await Promise.resolve() })
    const shareSwitch = document.querySelector<HTMLButtonElement>('[role="switch"][aria-label="Share with Team"]')
    expect(shareSwitch).toBeTruthy()
    await act(async () => { shareSwitch!.click() })

    expect(mocks.teamRequest).toHaveBeenCalledWith(
      { project: 'online-proj', connection: undefined },
      '/agent-rule',
      'POST',
      { agent_key: 'team-agent-lead', share: false },
    )
  })

  it('matches the owner default row by tab=main when the canonical tab key is still the bare project id', async () => {
    const teamState = makeOnlineTeamState()
    const ownChat = makeTab({
      metadata: {
        agentProfileId: 'work',
        agentProfileProjectId: 'online-proj',
        agentProfileConversationKey: 'online-proj',
        agentProfileIsDefaultAgent: true,
        agentProfileTabCanWrite: true,
      },
    })
    let result: ReturnType<typeof useHeaderTeam> | undefined
    function Probe() {
      result = useHeaderTeam(teamState, 'online-proj', ownChat, true)
      return null
    }

    await act(async () => root.render(<Probe />))
    expect(result?.showTeam).toBe(true)
    expect(result?.chatTeam).toBe(teamState)
    expect(result?.ownTeamRow?.id).toBe('team-agent-lead')
  })

  it('preserves Mac-joined /chat-team routing when a joined Team resolves', async () => {
    const teamState = makeOnlineTeamState()
    const macRow = makeAgent({ id: 'mac-joined-row', key: 'mac-joined-row' })
    const macTeamState: TeamTabState = {
      target: { project: 'mac-team-proj', connection: 'conn-1' },
      error: '',
      view: {
        panel_kind: 'mac_team',
        team: { on: true, name: 'Mac Team', folder: { id: 'f1' } },
        people: [{ user_id: 'owner-1', name: 'Owner', you: true, note: 'owner' }],
        agents: [macRow],
        reachable: [],
      } as unknown as TeamTabView,
    }
    mocks.useChatTeam.mockReturnValue({ state: macTeamState, agent: macRow })

    let result: ReturnType<typeof useHeaderTeam> | undefined
    function Probe() {
      result = useHeaderTeam(teamState, 'online-proj', makeTab(), true)
      return null
    }

    await act(async () => root.render(<Probe />))
    expect(result?.showTeam).toBe(true)
    expect(result?.chatTeam).toBe(macTeamState)
    expect(result?.ownTeamRow).toBe(macRow)
  })

  // Access boundary: never widen header controls to private solo projects (own_space), Team-off Mac projects,
  // non-owner rows, or unresolved embedded online chats.
  it.each([
    {
      name: 'private solo online project (own_space)',
      desktop: false,
      state: makeOnlineTeamState({ panel_kind: 'own_space' }),
      tab: makeTab(),
    },
    {
      name: 'Mac project with Team off',
      desktop: true,
      state: makeOnlineTeamState({ panel_kind: undefined }),
      tab: makeTab(),
    },
    {
      name: 'non-owner row on online_team',
      desktop: false,
      state: makeOnlineTeamState({}, [makeAgent({ mine: false, owner_id: 'other-user' })]),
      tab: makeTab(),
    },
    {
      name: 'embedded online chat with unresolved /chat-team',
      desktop: true,
      state: makeOnlineTeamState(),
      tab: makeTab({
        metadata: {
          agentProfileId: 'work',
          agentProfileProjectId: 'mac-proj',
          agentProfileConversationKey: 'online-proj:chat:root-lead',
          agentProfileOnlineProject: { id: 'online-proj', name: 'Online', connection: 'conn-1', kind: 'online' },
          agentProfileTabCanWrite: true,
        },
      }),
    },
  ])('keeps header chips hidden for $name', async ({ desktop, state, tab }) => {
    mocks.hasDesktopConnections.mockReturnValue(desktop)
    let result: ReturnType<typeof useHeaderTeam> | undefined
    function Probe() {
      result = useHeaderTeam(state, 'online-proj', tab, true)
      return null
    }

    await act(async () => root.render(<Probe />))
    expect(result?.showTeam).toBe(false)
    expect(result?.standalone).toBeUndefined()
  })
})
