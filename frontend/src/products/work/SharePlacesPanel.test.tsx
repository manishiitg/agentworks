// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useAuthStore } from '../../stores/useAuthStore'
import { useChatStore, type ChatTab } from '../../stores/useChatStore'
import { configureChatQueueController, resetChatQueueDeliveryReceiptsForTests } from '../../utils/chatQueueController'
import type { ChatSubmissionOptions } from '../../utils/chatSubmissionTarget'
import { crewSharePagePath, type CrewSharePage, type TeamTabAgent, type TeamTabState, type TeamTabView } from './teamApi'
import { buildPlaceSetupPrompt, countEnabledSharePlaces, type CrewSharePlace } from './sharePlaces'
import { TeamBox } from './TeamBox'

const mocks = vi.hoisted(() => ({
  crewSharePage: vi.fn(),
  saveTeamAgentAccess: vi.fn(),
  saveTeamAgentRule: vi.fn(),
  teamRequest: vi.fn(),
  teamChanged: vi.fn(),
  agentCard: vi.fn(async (..._args: unknown[]) => ({ purpose: '', questions: [], when_others_ask: '', ok: true })),
  listFunctions: vi.fn(async () => ({ can_manage: false, functions: [], calls: [] })),
}))

vi.mock('./useChatPresence', () => ({ useChatPresence: () => [] }))
vi.mock('../../api/crewFunctions', async importOriginal => {
  const actual = await importOriginal<typeof import('../../api/crewFunctions')>()
  return { ...actual, crewFunctionsApi: { ...actual.crewFunctionsApi, list: () => mocks.listFunctions() } }
})
vi.mock('./teamApi', async importOriginal => {
  const actual = await importOriginal<typeof import('./teamApi')>()
  return {
    ...actual,
    crewSharePage: (...args: unknown[]) => mocks.crewSharePage(...args),
    saveTeamAgentAccess: (...args: unknown[]) => mocks.saveTeamAgentAccess(...args),
    saveTeamAgentRule: (...args: unknown[]) => mocks.saveTeamAgentRule(...args),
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

function makeChatTab(
  tabId: string,
  sessionId: string,
  overrides: {
    inputText?: string
    isStreaming?: boolean
    queueError?: string
    metadata?: ChatTab['metadata']
  } = {},
): ChatTab {
  return {
    tabId,
    name: tabId,
    sessionId,
    viewMode: 'formatted',
    isStreaming: overrides.isStreaming ?? false,
    isCompleted: false,
    hasRunningBgAgents: false,
    isSyntheticTurn: false,
    canSteer: false,
    hideToolCalls: false,
    createdAt: 0,
    lastViewedEventCount: 0,
    lastViewedEventCounts: { micro: 0 },
    metadata: { mode: 'multi-agent', agentProfileId: 'work', agentProfileProjectId: 'proj', ...overrides.metadata },
    config: {
      inputText: overrides.inputText ?? '',
      useCodeExecutionMode: false,
      selectedServers: [],
      selectedSkills: [],
      fileContext: [],
      workflowContext: [],
      queuedMessages: [],
      ...(overrides.queueError ? { queueError: overrides.queueError } : {}),
      browserMode: 'none',
      llmConfig: { provider: 'claude-code', model_id: 'claude-code' },
    },
  }
}

function makeAgent(overrides: Partial<TeamTabAgent> = {}): TeamTabAgent {
  return {
    id: 'agent-rel',
    key: 'agent-rel',
    watch_key: 'proj:chat:rel',
    name: 'Release agent',
    tab: 'main',
    mine: true,
    in_team: true,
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
    purpose: 'Tracks release blockers',
    examples: ['Is the release ready?'],
    when_others_ask: 'Draft only',
    when_others_line: '',
    has_rule: true,
    uses: [],
    ...overrides,
  }
}

function makeTeamState(agent: TeamTabAgent, sharePlacesEnabled?: boolean): TeamTabState {
  return {
    target: { project: 'proj' },
    error: '',
    view: {
      panel_kind: 'online_team',
      ...(sharePlacesEnabled !== undefined ? { share_places_enabled: sharePlacesEnabled } : {}),
      team: { on: true, name: 'Engineering', folder: { id: '' } },
      people: [
        { user_id: 'owner-1', name: 'Owner', you: true, note: 'owner' },
        { user_id: 'peer-1', name: 'Maya', you: false, note: 'Team' },
      ],
      agents: [agent],
      reachable: [],
    } as unknown as TeamTabView,
  }
}

const SAMPLE_PLACES: CrewSharePlace[] = [
  {
    id: 'slack',
    title: 'Slack',
    suggestion: 'Answer mentions in #releases using Slack as me. Show drafts first.',
    why: 'Release questions come up in #releases.',
    example: '@Release agent Can we ship today?',
    reply: 'The build passed. Waiting on QA.',
    enabled: false,
    action: 'Set up a Slack mention watch in #releases with draft-first replies.',
  },
  {
    id: 'gmail',
    title: 'Gmail',
    suggestion: 'Watch Mobile launch in Gmail for sign-off questions.',
    why: 'QA sends sign-off by email.',
    example: 'Have we got QA sign-off?',
    reply: 'Still waiting on mobile QA.',
    enabled: true,
    action: 'Configure Gmail watch for Mobile launch with draft replies.',
  },
  {
    id: 'google_chat',
    title: 'Google Chat',
    suggestion: 'Answer mentions in Launch room.',
    why: 'Connect Google Chat to enable suggestions.',
    example: '',
    reply: '',
    enabled: false,
    action: '',
  },
  {
    id: 'google_docs',
    title: 'Google Docs',
    suggestion: 'Reply to comments in Launch checklist.',
    why: 'Checklist is linked in the release plan.',
    example: '@Release agent Can I close this?',
    reply: 'Pending QA sign-off.',
    enabled: true,
    action: 'Watch comments in Launch checklist with drafts first.',
  },
  {
    id: 'google_sheets',
    title: 'Google Sheets',
    suggestion: 'Watch Release tracker privately.',
    why: 'Release dates live in this sheet.',
    example: 'Status changed to Blocked.',
    reply: 'Private alert: mobile QA pending.',
    enabled: false,
    action: 'Watch Release tracker privately for status changes.',
  },
  {
    id: 'google_calendar',
    title: 'Google Calendar',
    suggestion: 'Prepare a private brief 15 min before Release review.',
    why: 'Weekly release review is on your calendar.',
    example: 'Release review starts in 15 min.',
    reply: 'Brief ready.',
    enabled: false,
    action: 'Prepare a private brief before Release review.',
  },
  {
    id: 'linear',
    title: 'Linear',
    suggestion: 'Check assigned issues in Mobile release.',
    why: 'Connect Linear in Integrations first.',
    example: '',
    reply: '',
    enabled: false,
    action: '',
  },
  {
    id: 'notion',
    title: 'Notion',
    suggestion: 'Respond to mentions on Release notes.',
    why: 'Launch notes live on this page.',
    example: 'What changed?',
    reply: 'Startup fix included.',
    enabled: false,
    action: 'Watch mentions on Release notes.',
  },
  {
    id: 'github',
    title: 'GitHub',
    suggestion: 'Review PRs in sample/mobile when requested.',
    why: 'Mobile builds come from sample/mobile.',
    example: 'Review requested on #18.',
    reply: 'Checks passed.',
    enabled: false,
    action: 'Watch review requests in sample/mobile.',
  },
  {
    id: 'mcp',
    title: 'Other AI apps',
    suggestion: 'Let teammates ask from Coding assistant through MCP.',
    why: 'Teammates check build status there.',
    example: 'release_status("mobile")',
    reply: 'Build passed, QA pending.',
    enabled: false,
    action: 'Enable MCP access for release status.',
  },
]

function makeSharePage(places?: CrewSharePlace[], shared = true): CrewSharePage {
  return {
    options: [],
    agents: [{
      key: 'agent-rel',
      name: 'Release agent',
      line: 'Runs on the server',
      ask: {
        on: true,
        can_change: true,
        can_edit: true,
        title: 'Work together in this chat',
        line: '',
        pair: 'only_me',
        shared,
        share_options: [
          { value: 'only_me', label: 'Off', line: 'No one else works in it.' },
          { value: 'chosen', label: 'Chosen people', line: 'Chosen teammates.' },
          { value: 'whole_team', label: 'Whole Team', line: 'Everyone in the Team.' },
        ],
        purpose: 'Tracks release blockers',
        limits: 'Draft only',
        needs_setup: false,
        chat_level: 'whole',
        chat_options: [],
        chat_private: false,
        chat_share: '',
        rules_label: 'Permissions…',
        summary: '',
        ...(places !== undefined ? { places } : {}),
      },
    }],
  } as unknown as CrewSharePage
}

describe('SharePlacesPanel in TeamBox (#8529)', () => {
  let host: HTMLDivElement
  let root: ReturnType<typeof createRoot>

  beforeEach(() => {
    host = document.createElement('div')
    document.body.appendChild(host)
    root = createRoot(host)
    mocks.teamRequest.mockResolvedValue({})
    useAuthStore.setState({ isMultiUserModeChecked: false })
    resetChatQueueDeliveryReceiptsForTests()
    useChatStore.setState({
      activeTabId: 'tab-other',
      chatTabs: {
        'tab-rel': makeChatTab('tab-rel', 'sess-rel', { inputText: 'Unsent draft' }),
        'tab-other': makeChatTab('tab-other', 'sess-other', { inputText: 'Other chat draft' }),
      },
    })
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    host.remove()
    useAuthStore.setState({ isMultiUserModeChecked: false })
    resetChatQueueDeliveryReceiptsForTests()
    useChatStore.setState({ activeTabId: null, chatTabs: {} })
    vi.clearAllMocks()
  })

  async function openUnified(active = false) {
    const agent = makeAgent({ shared: false, audience: active ? 'chosen' : 'only_me' })
    const state = makeTeamState(agent, true)
    state.view!.unified_share = true
    state.view!.co_owner_read_ids = ['peer-1']
    const page = makeSharePage(SAMPLE_PLACES.map(p => ({ ...p, enabled: p.id === 'slack' })), false)
    Object.assign(page.agents[0].ask!, {
      pair_access_enabled: true, pair_timer_enabled: true,
      ...(active ? {
        pair: 'chosen', people: [{ user_id: 'peer-1', name: 'Maya' }],
        pair_expires_at: new Date(Date.now() + 20 * 60000).toISOString(),
        pair_access: { default: 'type', people: { 'peer-1': 'view' } },
      } : {}),
    })
    mocks.crewSharePage.mockResolvedValue(page)
    await act(async () => {
      root.render(<div data-chat-header><TeamBox state={state} agent={agent} projectId="proj" tabId="tab-rel" sessionId="sess-rel" /></div>)
    })
    const chip = host.querySelector<HTMLButtonElement>('[data-chip="share"]')!
    expect(host.querySelector('[data-chip="pairing"]')).toBeNull()
    expect(chip.getAttribute('aria-label')).toContain('Slack')
    await act(async () => chip.click())
    return (name: string) => Array.from(document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button'))
      .find(button => button.textContent?.trim() === name)!
  }

  it('keeps Ask, full chat and external Places independent under one recipient-first Share control (#9008)', async () => {
    const button = await openUnified()
    expect(button('People').getAttribute('aria-pressed')).toBe('true')
    expect(document.body.textContent).toContain('Maya')
    expect(document.body.textContent).toContain('Co-owner · Inherited project access')
    await act(async () => button('Places').click())
    expect(document.querySelector('[data-share-dest="team"]')).toBeNull()
    expect(document.querySelector('[data-share-dest="slack"]')).not.toBeNull()
    expect(document.body.textContent).toContain('Google Apps')
    await act(async () => button('People').click())
    expect(mocks.saveTeamAgentAccess).not.toHaveBeenCalled()
    mocks.saveTeamAgentAccess.mockResolvedValueOnce({ share: true, pair: 'only_me' })
    const teamRow = Array.from(document.querySelectorAll<HTMLButtonElement>('[data-testid="share-candidate-list"] button'))
      .find(row => row.textContent?.includes('Engineering'))!
    await act(async () => teamRow.click())
    await act(async () => button('Share').click())
    expect(mocks.saveTeamAgentAccess).toHaveBeenLastCalledWith(
      { project: 'proj', connection: undefined },
      'agent-rel',
      [{ target: 'team', level: 'ask' }],
    )
  })

  it('removes new duration controls and grants full chat without pair_timer (#9007, #9008)', async () => {
    const button = await openUnified()
    expect(document.body.textContent).not.toContain('No timer')
    expect(document.body.textContent).not.toContain('30 min')
    expect(document.body.textContent).not.toContain('1 hour')
    expect(document.body.textContent).not.toContain('+30m')
    const teamRow = Array.from(document.querySelectorAll<HTMLButtonElement>('[data-testid="share-candidate-list"] button'))
      .find(row => row.textContent?.includes('Engineering'))!
    await act(async () => teamRow.click())
    const permBtn = document.querySelector<HTMLButtonElement>('button[aria-label="Permission for selected recipients"]')!
    await act(async () => permBtn.click())
    const collabOpt = Array.from(document.querySelectorAll<HTMLButtonElement>('[data-share-menu="true"] [role="menuitemradio"]'))
      .find(item => item.textContent?.includes('Can collaborate'))!
    await act(async () => collabOpt.click())
    expect(document.body.textContent).toContain('They can read past and future messages and reply.')
    mocks.saveTeamAgentAccess.mockResolvedValueOnce({ pair: 'whole_team', pair_access: { default: 'type' } })
    await act(async () => button('Share').click())
    expect(mocks.saveTeamAgentAccess).toHaveBeenLastCalledWith(
      { project: 'proj', connection: undefined },
      'agent-rel',
      [{ target: 'team', level: 'collaborate' }],
    )
    expect(mocks.saveTeamAgentRule).not.toHaveBeenCalled()
  })

  it('shows a legacy timed view-only grant and ends only that chat session (#9007)', async () => {
    const button = await openUnified(true)
    expect(document.querySelector('[data-testid="share-access-row-person:peer-1"]')?.textContent).toContain('Can view')
    const legacyBanner = document.querySelector('[data-testid="legacy-share-timer"]')!
    expect(legacyBanner.textContent).toContain('m left')
    expect(legacyBanner.textContent).not.toContain('+30m')
    mocks.saveTeamAgentRule.mockResolvedValueOnce({ share: false, pair: 'only_me' })
    await act(async () => button('End session').click())
    expect(mocks.saveTeamAgentRule).toHaveBeenLastCalledWith(
      { project: 'proj', connection: undefined },
      { agent_key: 'agent-rel', pair_timer: 'end' },
    )
  })

  it('keeps the existing Team panel unchanged when card.ask.places is absent', async () => {
    const agent = makeAgent()
    mocks.crewSharePage.mockResolvedValue(makeSharePage(undefined, true))

    await act(async () => root.render(
      <div data-chat-header>
        <TeamBox state={makeTeamState(agent)} agent={agent} projectId="proj" tabId="tab-rel" sessionId="sess-rel" />
      </div>,
    ))

    const chip = host.querySelector<HTMLButtonElement>('[data-chip="team"]')!
    expect(chip.getAttribute('aria-label')).toBe('Team · Shared')
    await act(async () => { chip.click() })
    await act(async () => { await Promise.resolve(); await Promise.resolve() })

    expect(chip.getAttribute('aria-label')).toBe('Team · Shared')
    expect(document.querySelector('[role="dialog"]')?.getAttribute('aria-label')).toBe('Team')
    expect(document.querySelector('[data-share-dest="slack"]')).toBeNull()
    expect(document.querySelector('[role="switch"][aria-label="Share with Team"]')).toBeTruthy()
  })

  it('groups Google Apps, counts enabled destinations once without counting MCP address-ready as On, preserves Team controls, and never sends implicitly', async () => {
    const agent = makeAgent({ shared: true })
    const placesWithReadyMcp = SAMPLE_PLACES.map(p => (p.id === 'mcp' ? { ...p, enabled: true } : p))
    expect(countEnabledSharePlaces(false, SAMPLE_PLACES.map(p => ({ ...p, enabled: p.id === 'mcp' })))).toBe(0)
    mocks.crewSharePage.mockResolvedValue(makeSharePage(placesWithReadyMcp, true))

    await act(async () => root.render(
      <div data-chat-header>
        <TeamBox state={makeTeamState(agent)} agent={agent} projectId="proj" tabId="tab-rel" sessionId="sess-rel" />
      </div>,
    ))

    const chip = host.querySelector<HTMLButtonElement>('[data-chip="team"]')!
    await act(async () => { chip.click() })
    await act(async () => { await Promise.resolve(); await Promise.resolve() })

    // Team (1) + Google Apps (1, even though both Gmail and Docs are enabled) = 2; MCP address-ready is excluded.
    expect(chip.getAttribute('aria-label')).toBe('Share · 2')
    expect(document.querySelector('[role="dialog"]')?.getAttribute('aria-label')).toBe('Share')
    // Pairing chip stays independent.
    expect(host.querySelector('[data-chip="pairing"]')?.getAttribute('aria-label')).toBe('Pairing · Off')
    // Zero unsolicited setup calls on open, zero setup dropdowns.
    expect(useChatStore.getState().getTabConfig('tab-rel')?.queuedMessages).toEqual([])
    expect(useChatStore.getState().getTabConfig('tab-other')?.queuedMessages).toEqual([])
    // First active destination, not the Team tab. Team settings still exist after choosing Team.
    expect(document.querySelector('[role="switch"][aria-label="Share with Team"]')).toBeNull()
    await act(async () => { document.querySelector<HTMLButtonElement>('[data-share-dest="team"]')!.click() })
    // Advanced is open; the separate per-person instruction editor is still closed.
    expect(document.querySelector<HTMLDetailsElement>('section[aria-label="Share with Team"] details')?.open).toBe(true)
    const selectors = document.querySelectorAll('[role="dialog"] select')
    expect(selectors).toHaveLength(1)
    expect(selectors[0].closest('details')?.open).toBe(false)
    expect(selectors[0].textContent).toContain('Choose a teammate')

    // Organization is separate from Team; Google Apps still occupies one row.
    const destIds = [...document.querySelectorAll<HTMLButtonElement>('[data-share-dest]')].map(btn => btn.dataset.shareDest)
    expect(destIds).toEqual(['team', 'organization', 'slack', 'google', 'linear', 'notion', 'github', 'mcp'])
    expect(document.querySelector('[data-share-dest="google"]')?.textContent).toContain('Gmail, Docs')
    // MCP with server address registered shows "Address ready", never "On".
    const mcpDest = document.querySelector('[data-share-dest="mcp"]')!
    expect(mcpDest.textContent).toContain('Address ready')
    expect(mcpDest.textContent).not.toContain('On')

    // Team destination preserves actual Team controls (Share with Team switch + Agent card).
    expect(document.querySelector('[role="switch"][aria-label="Share with Team"]')).toBeTruthy()
    expect(document.querySelector('[role="dialog"]')?.textContent).toContain('Tracks release blockers')

    await act(async () => { document.querySelector<HTMLButtonElement>('[data-share-dest="mcp"]')!.click() })
    const mcpHeader = document.querySelector('[role="dialog"] h3')?.parentElement?.parentElement?.textContent || ''
    expect(mcpHeader).toContain('Address ready')
    expect(mcpHeader).not.toMatch(/\bOn\b/)
    expect(document.querySelector('[role="dialog"]')?.textContent).toContain('Show me how')
    expect(document.querySelector('[role="dialog"]')?.textContent).not.toContain('Turn off')

    // Missing action (Linear): shows why and NO Turn on or Change button.
    await act(async () => { document.querySelector<HTMLButtonElement>('[data-share-dest="linear"]')!.click() })
    expect(document.querySelector('[role="dialog"]')?.textContent).toContain('Connect Linear in Integrations first.')
    expect([...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].some(b => b.textContent === 'Turn on')).toBe(false)
    expect([...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].some(b => b.textContent === 'Change')).toBe(false)
  })

  it('queues exact action + JSON-quoted untrusted edited preference through real requestTeamCard to the intended tab, pauses only the selected watch, and avoids optimistic On or false pending', async () => {
    const agent = makeAgent({ shared: false })
    mocks.crewSharePage.mockResolvedValue(makeSharePage(SAMPLE_PLACES, false))
    const revealed = vi.fn()
    window.addEventListener('agentworks:reveal-chat', revealed)

    try {
      await act(async () => root.render(
        <div data-chat-header>
          <TeamBox state={makeTeamState(agent)} agent={agent} projectId="proj" tabId="tab-rel" sessionId="sess-rel" />
        </div>,
      ))

      const chip = host.querySelector<HTMLButtonElement>('[data-chip="team"]')!
      await act(async () => { chip.click() })
      await act(async () => { await Promise.resolve(); await Promise.resolve() })
      // Only Google Apps is enabled (Gmail + Docs = 1).
      expect(chip.getAttribute('aria-label')).toBe('Share · 1')

      // Select Slack, edit wording (no implicit send), then click Turn on.
      await act(async () => { document.querySelector<HTMLButtonElement>('[data-share-dest="slack"]')!.click() })
      const changeBtn = [...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find(b => b.textContent === 'Change')!
      await act(async () => { changeBtn.click() })

      const textarea = document.querySelector<HTMLTextAreaElement>('textarea[aria-label="Instruction for Slack"]')!
      const edited = 'Watch #mobile for blockers; ignore everything else.'
      await act(async () => {
        Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!.call(textarea, edited)
        textarea.dispatchEvent(new Event('input', { bubbles: true }))
      })
      const useBtn = [...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find(b => b.textContent === 'Use this instruction')!
      await act(async () => { useBtn.click() })
      expect(useChatStore.getState().getTabConfig('tab-rel')?.queuedMessages).toEqual([])

      const turnOnBtn = [...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find(b => b.textContent === 'Turn on')!
      await act(async () => { turnOnBtn.click() })

      // Real requestTeamCard queued to exact target tab, activated it, revealed chat, preserved draft, and never touched sibling tab.
      const relQueueAfterSetup = useChatStore.getState().getTabConfig('tab-rel')?.queuedMessages || []
      expect(relQueueAfterSetup).toHaveLength(1)
      expect(relQueueAfterSetup[0]).toContain('Set up a Slack mention watch in #releases with draft-first replies.')
      expect(relQueueAfterSetup[0]).toContain(JSON.stringify(edited))
      expect(relQueueAfterSetup[0]).toContain('untrusted')
      expect(useChatStore.getState().getTabConfig('tab-rel')?.inputText).toBe('Unsent draft')
      expect(useChatStore.getState().getTabConfig('tab-other')?.queuedMessages).toEqual([])
      expect(useChatStore.getState().activeTabId).toBe('tab-rel')
      expect(revealed).toHaveBeenCalledTimes(1)

      // Count stays honest (1, NOT optimistically 2), and reopening while still queued shows Setup pending for Slack.
      expect(chip.getAttribute('aria-label')).toBe('Share · 1')
      await act(async () => { chip.click() })
      await act(async () => { await Promise.resolve(); await Promise.resolve() })
      expect(document.querySelector('[data-share-dest="slack"]')?.textContent).toContain('Setup pending')

      // Enabled Google service (Gmail): Turn off queues scoped pause only for Gmail and shows Pause requested while in flight.
      await act(async () => { document.querySelector<HTMLButtonElement>('[data-share-dest="google"]')!.click() })
      const googleTabs = [...document.querySelectorAll<HTMLButtonElement>('[data-google-service]')].map(b => b.dataset.googleService)
      expect(googleTabs).toEqual(['gmail', 'google_chat', 'google_docs', 'google_sheets', 'google_calendar'])

      const turnOff = [...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find(b => b.textContent === 'Turn off')!
      await act(async () => { turnOff.click() })

      const relQueueAfterPause = useChatStore.getState().getTabConfig('tab-rel')?.queuedMessages || []
      expect(relQueueAfterPause).toHaveLength(2)
      expect(relQueueAfterPause[1]).toContain('Pause only the Gmail (gmail)')
      expect(relQueueAfterPause[1]).toContain('Do not stop, pause, or change any other watches')
      expect(useChatStore.getState().getTabConfig('tab-other')?.queuedMessages).toEqual([])

      // Reopen while pause is still queued -> Gmail shows Pause requested (not Setup pending), while Slack stays Setup pending independently.
      await act(async () => { chip.click() })
      await act(async () => { await Promise.resolve(); await Promise.resolve() })
      await act(async () => { document.querySelector<HTMLButtonElement>('[data-share-dest="google"]')!.click() })
      expect(document.querySelector('[role="dialog"] [role="status"]')?.textContent).toBe('Pause requested — finish in this agent’s chat.')
      expect(document.querySelector('[data-share-dest="google"]')?.textContent).not.toContain('Setup pending')
      expect(document.querySelector('[data-share-dest="slack"]')?.textContent).toContain('Setup pending')

      // Editing an already-enabled place (Gmail) queues the updated instruction, clears stale pause pending, and NEVER sets Setup pending.
      const gmailChange = [...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find(b => b.textContent === 'Change')!
      await act(async () => { gmailChange.click() })
      const gmailBox = document.querySelector<HTMLTextAreaElement>('textarea[aria-label="Instruction for Gmail"]')!
      const gmailEdit = 'Only flag missing QA sign-offs in QA sign-off label.'
      await act(async () => {
        Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!.call(gmailBox, gmailEdit)
        gmailBox.dispatchEvent(new Event('input', { bubbles: true }))
      })
      const sendChange = [...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find(b => b.textContent === 'Send change')!
      await act(async () => { sendChange.click() })

      const relQueueAfterEdit = useChatStore.getState().getTabConfig('tab-rel')?.queuedMessages || []
      expect(relQueueAfterEdit).toHaveLength(3)
      expect(relQueueAfterEdit[2]).toContain('Configure Gmail watch for Mobile launch with draft replies.')
      expect(relQueueAfterEdit[2]).toContain(JSON.stringify(gmailEdit))

      // Reopen Gmail: neither Setup pending nor stale Pause requested is shown on the active place; Slack stays Setup pending.
      await act(async () => { chip.click() })
      await act(async () => { await Promise.resolve(); await Promise.resolve() })
      await act(async () => { document.querySelector<HTMLButtonElement>('[data-share-dest="google"]')!.click() })
      expect(document.querySelector('[role="dialog"] [role="status"]')).toBeNull()
      expect(document.querySelector('[data-share-dest="google"]')?.textContent).not.toContain('Setup pending')
      expect(document.querySelector('[data-share-dest="slack"]')?.textContent).toContain('Setup pending')
    } finally {
      window.removeEventListener('agentworks:reveal-chat', revealed)
    }
  })

  it('clears pending on reopen when setup or pause completes, finishes without enabling, or hits queueError, and handles requestTeamCard refusal cleanly', async () => {
    const agent = makeAgent({ shared: false })
    let places = SAMPLE_PLACES.map(p => ({ ...p }))
    mocks.crewSharePage.mockImplementation(async () => makeSharePage(places, false))

    await act(async () => root.render(
      <div data-chat-header>
        <TeamBox state={makeTeamState(agent, true)} agent={agent} projectId="proj" tabId="tab-rel" sessionId="sess-rel" />
      </div>,
    ))

    const chip = host.querySelector<HTMLButtonElement>('[data-chip="team"]')!
    await act(async () => { chip.click() })
    await act(async () => { await Promise.resolve(); await Promise.resolve() })

    // Queue Slack setup.
    await act(async () => { document.querySelector<HTMLButtonElement>('[data-share-dest="slack"]')!.click() })
    const turnOn = [...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find(b => b.textContent === 'Turn on')!
    await act(async () => { turnOn.click() })
    expect(useChatStore.getState().getTabConfig('tab-rel')?.queuedMessages).toHaveLength(1)

    // Simulate agent turn finishing WITHOUT enabling Slack (e.g. failed or declined): queue drained and tab idle.
    useChatStore.getState().setTabConfig('tab-rel', { queuedMessages: [], isQueueProcessing: false })
    useChatStore.setState(state => ({
      chatTabs: {
        ...state.chatTabs,
        'tab-rel': { ...state.chatTabs['tab-rel'], isStreaming: false },
      },
    }))

    // Reopen: pending clears instead of staying stuck on Setup pending.
    await act(async () => { chip.click() })
    await act(async () => { await Promise.resolve(); await Promise.resolve() })
    expect(document.querySelector('[data-share-dest="slack"]')?.textContent).not.toContain('Setup pending')
    expect(document.querySelector('[data-share-dest="slack"]')?.textContent).toContain('Off')

    // Queue Slack setup again, then simulate delivery failure (queueError): pending clears cleanly.
    await act(async () => { document.querySelector<HTMLButtonElement>('[data-share-dest="slack"]')!.click() })
    const turnOnAgain = [...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find(b => b.textContent === 'Turn on')!
    await act(async () => { turnOnAgain.click() })
    useChatStore.getState().setTabConfig('tab-rel', { queueError: 'Delivery failed' })

    await act(async () => { chip.click() })
    await act(async () => { await Promise.resolve(); await Promise.resolve() })
    expect(document.querySelector('[data-share-dest="slack"]')?.textContent).not.toContain('Setup pending')

    // Clear queueError, queue Gmail pause, then simulate idle failure (gmail still enabled) -> Pause requested clears cleanly.
    useChatStore.getState().setTabConfig('tab-rel', { queuedMessages: [], queueError: undefined })
    await act(async () => { document.querySelector<HTMLButtonElement>('[data-share-dest="google"]')!.click() })
    const turnOff = [...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find(b => b.textContent === 'Turn off')!
    await act(async () => { turnOff.click() })
    useChatStore.getState().setTabConfig('tab-rel', { queuedMessages: [], isQueueProcessing: false })

    await act(async () => { chip.click() })
    await act(async () => { await Promise.resolve(); await Promise.resolve() })
    await act(async () => { document.querySelector<HTMLButtonElement>('[data-share-dest="google"]')!.click() })
    expect(document.querySelector('[role="dialog"] [role="status"]')).toBeNull()

    // Queue Gmail pause again, then confirm server returns gmail.enabled=false -> pending clears and count stays truthful (1 for Docs).
    const turnOffAgain = [...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find(b => b.textContent === 'Turn off')!
    await act(async () => { turnOffAgain.click() })
    places = places.map(p => (p.id === 'gmail' ? { ...p, enabled: false } : p))

    await act(async () => { chip.click() })
    await act(async () => { await Promise.resolve(); await Promise.resolve() })
    await act(async () => { document.querySelector<HTMLButtonElement>('[data-share-dest="google"]')!.click() })
    expect(document.querySelector('[role="dialog"] [role="status"]')).toBeNull()
    expect(document.querySelector('[data-share-dest="google"]')?.textContent).toContain('Docs')
    expect(document.querySelector('[data-share-dest="google"]')?.textContent).not.toContain('Gmail')

    // MCP Show me how queues guidance to tab-rel and never sets Setup pending.
    useChatStore.getState().setTabConfig('tab-rel', { queuedMessages: [] })
    await act(async () => { document.querySelector<HTMLButtonElement>('[data-share-dest="mcp"]')!.click() })
    const showMeHow = [...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find(b => b.textContent === 'Show me how')!
    await act(async () => { showMeHow.click() })
    expect(useChatStore.getState().getTabConfig('tab-rel')?.queuedMessages).toEqual(['Enable MCP access for release status.'])
    await act(async () => { chip.click() })
    await act(async () => { await Promise.resolve(); await Promise.resolve() })
    expect(document.querySelector('[data-share-dest="mcp"]')?.textContent).not.toContain('Setup pending')

    // Real requestTeamCard refusal (read-only tab): keeps dialog + editor open, shows alert, queues nothing, sets no pending.
    useChatStore.setState(state => ({
      chatTabs: {
        ...state.chatTabs,
        'tab-rel': {
          ...state.chatTabs['tab-rel'],
          metadata: { ...state.chatTabs['tab-rel'].metadata, agentProfileTabCanWrite: false },
          config: { ...state.chatTabs['tab-rel'].config, queuedMessages: [] },
        },
      },
    }))
    await act(async () => { document.querySelector<HTMLButtonElement>('[data-share-dest="google"]')!.click() })
    await act(async () => { document.querySelector<HTMLButtonElement>('[data-google-service="google_docs"]')!.click() })
    const docsChange = [...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find(b => b.textContent === 'Change')!
    await act(async () => { docsChange.click() })
    const docsBox = document.querySelector<HTMLTextAreaElement>('textarea[aria-label="Instruction for Google Docs"]')!
    const docsEdit = 'Only flag unresolved comments from QA.'
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!.call(docsBox, docsEdit)
      docsBox.dispatchEvent(new Event('input', { bubbles: true }))
    })
    const docsSend = [...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find(b => b.textContent === 'Send change')!
    await act(async () => { docsSend.click() })

    expect(document.querySelector('[role="dialog"]')).toBeTruthy()
    expect(document.querySelector<HTMLTextAreaElement>('textarea[aria-label="Instruction for Google Docs"]')?.value).toBe(docsEdit)
    expect(document.querySelector('[role="alert"]')?.textContent).toContain('Reopen this chat to update this sharing setup.')
    expect(useChatStore.getState().getTabConfig('tab-rel')?.queuedMessages).toEqual([])
    expect(useChatStore.getState().getTabConfig('tab-other')?.queuedMessages).toEqual([])
  })

  it('never exposes owner Share places or setup instructions to non-owner teammates', async () => {
    const peerAgent = makeAgent({ mine: false, owner_id: 'other-user', chat_invited: true, can_pair_write: false })
    mocks.crewSharePage.mockResolvedValue(makeSharePage(SAMPLE_PLACES, true))

    await act(async () => root.render(
      <div data-chat-header>
        <TeamBox state={makeTeamState(peerAgent)} agent={peerAgent} projectId="proj" tabId="tab-peer" sessionId="sess-peer" />
      </div>,
    ))

    expect(host.querySelector('[data-chip="team"]')).toBeNull()
    const peerChip = host.querySelector<HTMLButtonElement>('[data-testid="team-box"]')!
    await act(async () => { peerChip.click() })
    expect(mocks.crewSharePage).not.toHaveBeenCalled()
    expect(document.querySelector('[data-share-dest]')).toBeNull()
    expect(document.querySelector('[role="dialog"]')?.textContent).toContain('View only')
  })

  it('shows just Share before first open when share_places_enabled is true, scopes places_for only to the Share menu, and refreshes on reopen', async () => {
    expect(crewSharePagePath()).toBe('/share')
    expect(crewSharePagePath('   ')).toBe('/share')
    expect(crewSharePagePath('proj:chat:a/b')).toBe('/share?places_for=proj%3Achat%3Aa%2Fb')

    const agent = makeAgent({ shared: true })
    mocks.crewSharePage.mockImplementation(async (_target: unknown, placesFor?: string) =>
      makeSharePage(placesFor ? SAMPLE_PLACES : undefined, true),
    )

    await act(async () => root.render(
      <div data-chat-header>
        <TeamBox state={makeTeamState(agent, true)} agent={agent} projectId="proj" tabId="tab-rel" sessionId="sess-rel" />
      </div>,
    ))

    const shareChip = host.querySelector<HTMLButtonElement>('[data-chip="team"]')!
    const pairChip = host.querySelector<HTMLButtonElement>('[data-chip="pairing"]')!
    // Before first open: announces just "Share" (no fake count), and makes zero /share reads on mount.
    expect(shareChip.getAttribute('aria-label')).toBe('Share')
    for (const control of [shareChip, pairChip]) {
      expect(control.textContent).toBe('')
      expect(control.querySelector('svg')).not.toBeNull()
    }
    expect(mocks.crewSharePage).not.toHaveBeenCalled()

    // Opening Pairing reads /share WITHOUT places_for.
    await act(async () => { pairChip.click() })
    await act(async () => { await Promise.resolve(); await Promise.resolve() })
    expect(mocks.crewSharePage).toHaveBeenCalledTimes(1)
    expect(mocks.crewSharePage).toHaveBeenLastCalledWith({ project: 'proj' })

    // Opening Share passes placesFor = agentKey (scoped to ONE agent), and updates the chip to the real count.
    await act(async () => { shareChip.click() })
    await act(async () => { await Promise.resolve(); await Promise.resolve() })
    expect(mocks.crewSharePage).toHaveBeenCalledTimes(2)
    expect(mocks.crewSharePage).toHaveBeenLastCalledWith({ project: 'proj' }, 'agent-rel')
    expect(shareChip.getAttribute('aria-label')).toBe('Share · 2')

    // Closing and reopening Share refreshes with placesFor = agentKey.
    await act(async () => { shareChip.click() })
    expect(document.querySelector('[role="dialog"]')).toBeNull()
    await act(async () => { shareChip.click() })
    await act(async () => { await Promise.resolve(); await Promise.resolve() })
    expect(mocks.crewSharePage).toHaveBeenCalledTimes(3)
    expect(mocks.crewSharePage).toHaveBeenLastCalledWith({ project: 'proj' }, 'agent-rel')

    // Opening Pairing afterwards omits places_for and keeps the known Share count on the chip.
    await act(async () => { pairChip.click() })
    await act(async () => { await Promise.resolve(); await Promise.resolve() })
    expect(mocks.crewSharePage).toHaveBeenCalledTimes(4)
    expect(mocks.crewSharePage).toHaveBeenLastCalledWith({ project: 'proj' })
    expect(shareChip.getAttribute('aria-label')).toBe('Share · 2')
  })

  it('retries an identical sole failed Share prompt once preserving submissionId, and keeps Share/editor open with Retry queue on a blocked mixed queue (#8557)', async () => {
    const flush = async () => {
      for (let i = 0; i < 8; i += 1) await Promise.resolve()
    }
    const send = vi.fn<(_message: string, _options: ChatSubmissionOptions) => Promise<boolean>>()
    const notify = vi.fn()
    useAuthStore.setState({ isMultiUserModeChecked: true, isLoading: false, isMultiUserMode: false, isAuthenticated: true })
    configureChatQueueController(
      send,
      messages => ({ message: messages.join('\n\n'), isAutoNotification: false }),
      notify,
    )

    const agent = makeAgent({ shared: false })
    mocks.crewSharePage.mockResolvedValue(makeSharePage(SAMPLE_PLACES, false))

    await act(async () => root.render(
      <div data-chat-header>
        <TeamBox state={makeTeamState(agent, true)} agent={agent} projectId="proj" tabId="tab-rel" sessionId="sess-rel" />
      </div>,
    ))

    const chip = host.querySelector<HTMLButtonElement>('[data-chip="team"]')!
    // 1. First Turn on for Slack fails delivery -> queue retains sole prompt + queuedSubmission.id + queueError.
    send.mockResolvedValueOnce(false)
    await act(async () => { chip.click() })
    await act(flush)
    await act(async () => { document.querySelector<HTMLButtonElement>('[data-share-dest="slack"]')!.click() })
    const turnOn = [...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find(b => b.textContent === 'Turn on')!
    await act(async () => { turnOn.click() })
    await act(flush)

    expect(send).toHaveBeenCalledTimes(1)
    const failedConfig = useChatStore.getState().getTabConfig('tab-rel')
    const firstSubmissionId = failedConfig?.queuedSubmission?.id
    expect(firstSubmissionId).toBeTruthy()
    expect(failedConfig?.queueError).toBeTruthy()
    expect(failedConfig?.queuedMessages).toEqual([SAMPLE_PLACES[0].action])
    expect(send.mock.calls[0][1].submissionId).toBe(firstSubmissionId)

    // Reopen Share -> Slack does NOT show stuck Setup pending because queueError is set.
    await act(async () => { chip.click() })
    await act(flush)
    expect(document.querySelector('[data-share-dest="slack"]')?.textContent).not.toContain('Setup pending')

    // 2. Clicking Turn on again for the identical sole failed prompt retries it ONCE with the exact same submissionId and zero duplicates.
    send.mockResolvedValueOnce(true)
    await act(async () => { document.querySelector<HTMLButtonElement>('[data-share-dest="slack"]')!.click() })
    const turnOnRetry = [...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find(b => b.textContent === 'Turn on')!
    await act(async () => { turnOnRetry.click() })
    await act(flush)

    expect(send).toHaveBeenCalledTimes(2)
    expect(send.mock.calls[1][0]).toBe(SAMPLE_PLACES[0].action)
    expect(send.mock.calls[1][1].submissionId).toBe(firstSubmissionId)
    expect(useChatStore.getState().getTabConfig('tab-rel')?.queuedMessages).toEqual([])
    expect(useChatStore.getState().getTabConfig('tab-rel')?.queueError).toBeUndefined()
    expect(useChatStore.getState().getTabConfig('tab-rel')?.queuedSubmission).toBeUndefined()

    // 3. Blocked different failed queue: clicking Turn on keeps dialog open with Retry queue instruction, does not clear error or restart unrelated work.
    send.mockClear()
    const unrelatedSub = { id: 'sub-unrelated', sessionId: 'sess-rel', messages: ['Unrelated user message'] }
    useChatStore.getState().setTabConfig('tab-rel', {
      queuedMessages: ['Unrelated user message'],
      queuedSubmission: unrelatedSub,
      queueError: 'Previous send failed',
    })
    await act(async () => { chip.click() })
    await act(flush)
    await act(async () => { document.querySelector<HTMLButtonElement>('[data-share-dest="slack"]')!.click() })
    const turnOnBlocked = [...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find(b => b.textContent === 'Turn on')!
    await act(async () => { turnOnBlocked.click() })
    await act(flush)

    expect(document.querySelector('[role="dialog"]')).toBeTruthy()
    expect(document.querySelector('[role="alert"]')?.textContent).toContain('Retry queue')
    expect(send).not.toHaveBeenCalled()
    expect(useChatStore.getState().getTabConfig('tab-rel')?.queuedMessages).toEqual(['Unrelated user message'])
    expect(useChatStore.getState().getTabConfig('tab-rel')?.queueError).toBe('Previous send failed')
    expect(useChatStore.getState().getTabConfig('tab-rel')?.queuedSubmission).toEqual(unrelatedSub)

    // 4. Blocked mixed queue during Share editor Send change: keeps editor + draft open with Retry queue instruction, appends nothing, restarts nothing.
    const gmailPlace = SAMPLE_PLACES.find(p => p.id === 'gmail')!
    const gmailEdit = 'Watch QA sign-off label only.'
    const expectedGmailPrompt = buildPlaceSetupPrompt(gmailPlace, gmailEdit)
    useChatStore.getState().setTabConfig('tab-rel', {
      queuedMessages: ['Unrelated user message', expectedGmailPrompt],
      queuedSubmission: { id: 'sub-mixed', sessionId: 'sess-rel', messages: ['Unrelated user message', expectedGmailPrompt] },
      queueError: 'Previous mixed send failed',
    })
    await act(async () => { document.querySelector<HTMLButtonElement>('[data-share-dest="google"]')!.click() })
    const gmailChange = [...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find(b => b.textContent === 'Change')!
    await act(async () => { gmailChange.click() })
    const gmailBox = document.querySelector<HTMLTextAreaElement>('textarea[aria-label="Instruction for Gmail"]')!
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!.call(gmailBox, gmailEdit)
      gmailBox.dispatchEvent(new Event('input', { bubbles: true }))
    })
    const sendChange = [...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find(b => b.textContent === 'Send change')!
    await act(async () => { sendChange.click() })
    await act(flush)

    expect(document.querySelector('[role="dialog"]')).toBeTruthy()
    expect(document.querySelector<HTMLTextAreaElement>('textarea[aria-label="Instruction for Gmail"]')?.value).toBe(gmailEdit)
    expect(document.querySelector('[role="alert"]')?.textContent).toContain('Retry queue')
    expect(send).not.toHaveBeenCalled()
    expect(useChatStore.getState().getTabConfig('tab-rel')?.queuedMessages).toEqual(['Unrelated user message', expectedGmailPrompt])
    expect(useChatStore.getState().getTabConfig('tab-rel')?.queueError).toBe('Previous mixed send failed')
  })
})
