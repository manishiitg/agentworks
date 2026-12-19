// @vitest-environment happy-dom
import React, { act, useState } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import { TeamTab } from './TeamTab'
import { TeamPanel } from './TeamPanel'
import { openCrewAccess } from './MacSharedAgents'
import api from '../../services/api'
import { crewPeople, changeCrewPerson } from './teamApi'
import { openAgentTab } from '../../utils/openAgentTab'
import { useChatStore } from '../../stores/useChatStore'

const setupState=vi.hoisted(()=>({data:{setups:[] as any[],to_do:0},version:1,error:''}))
const oneStepLeft={to_do:1,setups:[{id:'step',pending:true,title:'Example step',revision:1,instruction_revision:1,instructions_available:true,done:0,total:1,for_you:true,assigned_to:[],people:[]}]}
const teamViewOverride=vi.hoisted(()=>({agents:[] as any[],reachable:[] as any[],online_projects:[] as any[]}))
vi.mock('./useTeamSetupsList',()=>({useTeamSetupsList:()=>setupState}))
vi.mock('./teamApi', () => ({
  useTeamTab: (project: string) => ({ target: { project }, view: {
    team_panel: project === 'panel' ? { online: 2, onboarding: 1, set_up_onboarding: true, menu: [{ key: 'context', label: 'Team context', note: '4 sources' }, { key: 'settings', label: 'Team settings' }] } : undefined,
    panel_kind: project === 'server-team' ? 'online_team' : project === 'off' ? undefined : 'mac_team',
    team: { on: project !== 'off' && project !== 'server-team', name: 'Acme Team', folder: { folders: [] } }, people: project === 'activity' ? [{ user_id: 'self', name: 'Me', you: true }] : [], agents: teamViewOverride.agents, reachable: teamViewOverride.reachable, online_projects: teamViewOverride.online_projects, intro: '',
  } }),
  crewPeople: vi.fn(() => new Promise(() => {})),
  changeCrewPerson: vi.fn(),
  teamRequest: vi.fn(() => new Promise(() => {})),
  teamOnlineSchedules: vi.fn(() => new Promise(() => {})),
  runTeamOnlineSchedule: vi.fn(),
  isSteadyTeamRefusal: () => false,
  teamSearch: vi.fn(() => Promise.resolve({ project_id: 'one', mode: 'browse' })),
  saveTeamDigestSchedule: vi.fn(),
  teamFailure: (error: Error) => ({ message: error.message }),
  teamKit: vi.fn(() => new Promise(() => {})),
  changeTeamWay: vi.fn(),
}))
vi.mock('./CrewWorksElsewhere', () => ({ CrewWhereRow: () => null }))
vi.mock('../../utils/openAgentTab', () => ({ openAgentTab: vi.fn() }))
vi.mock('../../services/liveFeed', () => ({ liveFeed: { subscribe: () => () => {}, getStatus:()=> 'live', onStatus:()=>()=>{} } }))
vi.mock('./OnlineAgentsSection', () => ({ OnlineAgentsSection: () => null }))
Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

// #7594: a project shortcut must not steal the sidebar's people list; Onboarding opens as a sheet with ‹ Back (#8102).
it.each(['inline', 'server-team'])('keeps the %s roster as the page and opens sheets with Back', async project => {
  const host = document.createElement('div')
  const root = createRoot(host)
  const button = (name: string) => [...host.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent?.trim() === name)
  try {
    await act(async () => root.render(<TeamTab projectId={project} inline={{ roster: () => <span>Roster</span>, select: vi.fn() }} />))
    await act(async () => openCrewAccess(project, '', 'team', 'sync'))
    expect(host.querySelector('[role="tablist"]')).toBeNull()
    expect(host.textContent).toContain('Roster')
    // One Catch up view (owner, 14 Dec; #8394): no since/kind controls or Send-to picker; no chat is created by the inline panel.
    expect(host.querySelector('[role="radiogroup"]')).toBeNull()
    expect(host.querySelector('select[aria-label="Send to"]')).toBeNull()
    expect(host.textContent).toContain('Catch up')
    // #9031: Team Brain moved into the unified project Brain panel — no duplicate Team Brain row here.
    expect(button('Team Brain')).toBeUndefined()
    expect(host.textContent).not.toContain('Team Brain')
    await act(async () => openCrewAccess(project, '', 'team', 'onboarding'))
    expect(host.textContent).not.toContain('Roster')
    await act(async () => button('‹ Back')!.click())
    expect(host.textContent).toContain('Roster')
  } finally { await act(async () => root.unmount()) }
})

it('opens Working now and Search agents on the people list, and Files as a sheet (#7552, #8102)', async () => {
  const host = document.createElement('div')
  document.body.append(host)
  const root = createRoot(host)
  try {
    await act(async () => root.render(<TeamTab projectId="one" />))
    // People is one list (#7981): the roster, not separate board or agent boxes.
    for (const section of ['live', 'agents'] as const) {
      await act(async () => openCrewAccess('one', '', 'team', section))
      expect(host.querySelector('section[aria-label="Team people"]')).not.toBeNull()
      expect(host.querySelector('section[aria-label="Live team board"]')).toBeNull()
    }
    await act(async () => openCrewAccess('one', '', 'team', 'online'))
    expect(host.querySelector('section[aria-label="Always-on agents"]')).not.toBeNull()
    await act(async () => openCrewAccess('one', '', 'team', 'sync'))
    expect(host.querySelector('section[aria-label="Team people"]')).toBeNull()
    expect(host.textContent).toContain('‹ Back')
    // An online project shows the same People card as a Mac project (#7981), not a separate co-owners list.
    await act(async () => root.render(<TeamTab projectId="off" people={<p>Old people page</p>} agents={<p>My agents</p>} />))
    expect(host.textContent).toContain('My agents')
    expect(host.textContent).not.toContain('Old people page')
    expect(host.querySelector('section[aria-label="People"]')).not.toBeNull()
    await act(async () => root.render(<TeamTab projectId="off" />))
    expect(host.querySelector('section[aria-label="People"]')).not.toBeNull()
  } finally { await act(async () => root.unmount()); host.remove() }
})

// A Team server older than the app sends no team_panel: the same panel with its header and ⚙ menu, never only a
// people list (14 Dec, a Mac on a newer build than its Team's server).
it('shows the panel menu, and no client-side count, when the server sends no team_panel', async () => {
  const host = document.createElement('div'); document.body.append(host); const root = createRoot(host)
  try {
    await act(async () => root.render(<TeamTab projectId="old-server" />))
    expect(host.querySelector('[role="tablist"]')).toBeNull()
    // No client-side count (owner, 19:38): only the server's team_panel.online is shown.
    expect(host.textContent).not.toMatch(/\d+ online/)
    expect(host.querySelector('[aria-label="Team menu"]')).not.toBeNull()
  } finally { await act(async () => root.unmount()); host.remove() }
})

// #8102 (owner approved mockup, 14 Dec): no tabs; the header counts who is
// online; opening the compact onboarding row never dismisses a setup.
it('shows the Team panel without tabs when the server sends team_panel', async () => {
  const host = document.createElement('div'); document.body.append(host); const root = createRoot(host)
  const { teamRequest } = await import('./teamApi')
  setupState.data = oneStepLeft
  try {
    await act(async () => root.render(<TeamTab projectId="panel" />))
    expect(host.querySelector('[role="tablist"]')).toBeNull()
    expect(host.textContent).toContain('2 online')
    const row = [...host.querySelectorAll('button')].find(b => b.textContent?.trim().startsWith('Recommended'))!
    expect(row).toBeTruthy()
    expect(host.querySelector('button[aria-label="Not now"]')).toBeNull()
    await act(async () => row.click())
    expect(host.textContent).toContain('‹ Back')
    expect(teamRequest).not.toHaveBeenCalledWith({ project: 'panel' }, '/checklists', 'POST', { action: 'setup_hint_dismiss' })
  } finally { setupState.data = { setups: [], to_do: 0 }; await act(async () => root.unmount()); host.remove() }
})

// Onboarding opens as a sheet from the ⚙ menu or the slim line, with the viewer's steps (#8102).
it('opens Onboarding as a sheet with the viewer\'s steps',async()=>{
 setupState.data={to_do:1,setups:[{id:'setup',pending:true,title:'Example setup',revision:1,instruction_revision:1,instructions_available:true,done:1,total:2,for_you:true,assigned_to:[],people:[{person_id:'peer',name:'Colleague',done:2,total:2}]}]}
 const host=document.createElement('div');document.body.append(host);const root=createRoot(host)
 try {
  await act(async()=>{openCrewAccess('setups-project','','team','onboarding');root.render(<TeamTab projectId="setups-project"/>)})
  expect(host.textContent).toContain('Example setup');expect(host.textContent).toContain('1 of 2')
  expect(host.textContent).toContain('‹ Back')
 } finally {setupState.data={setups:[],to_do:0};await act(async()=>root.unmount());host.remove()}
})

// #2812: exercise Add a person -> server preview -> the body-portal confirmation.
it('bounds the invite confirmation independently of utility sizing and preserves Cancel and Invite',async()=>{
 const host=document.createElement('div');document.body.append(host);const root=createRoot(host)
 const directory=vi.spyOn(api,'get').mockResolvedValue({data:{users:[{id:'colleague',username:'Colleague'}]}})
 vi.mocked(crewPeople).mockResolvedValue({kind:'server',team_on:true,intro:'',can_add:true,owner:{user_id:'owner',name:'Owner',owner:true,role:'owner'},people:[]})
 const preview={title:'Invite Colleague to this Team?',happens:['Shared files','Shared agents'],stays:['They join when they accept.'],button:'Invite'}
 vi.mocked(changeCrewPerson).mockResolvedValue({confirm_needed:true,preview})
 const click=async(label:string)=>{await act(async()=>{const button=[...document.querySelectorAll<HTMLButtonElement>('button')].find(button=>button.textContent?.trim().endsWith(label));expect(button,`reachable ${label}`).toBeTruthy();button!.click();await Promise.resolve();await Promise.resolve()})}
 try {
  await act(async()=>{openCrewAccess('dialog-project','','team','people');root.render(<TeamTab projectId="dialog-project"/>);await Promise.resolve()})
  await click('+ Add a person');await click('Colleague')
  const dialog=document.querySelector<HTMLElement>('[role="dialog"]')!
  expect(dialog).toBeTruthy();expect(host.contains(dialog)).toBe(false)
  expect(dialog.style.width).toBe('28rem')
  expect(dialog.style.maxWidth).toBe('calc(100vw - 2rem)')
  expect(dialog.style.maxHeight).toBe('calc(100vh - 2rem)')
  expect(dialog.parentElement?.classList.contains('justify-center')).toBe(true)
  expect(dialog.textContent).toContain('Shared files');expect(dialog.textContent).toContain('They join when they accept.')
  expect(changeCrewPerson).toHaveBeenCalledTimes(1)
  await click('Cancel');expect(document.querySelector('[role="dialog"]')).toBeNull()
  await click('+ Add a person');await click('Colleague')
  vi.mocked(changeCrewPerson).mockResolvedValue({changed:true})
  await click('Invite')
  expect(changeCrewPerson).toHaveBeenLastCalledWith({project:'dialog-project'}, {person:'colleague',level:'works',confirm:true})
  expect(document.querySelector('[role="dialog"]')).toBeNull()
 } finally {await act(async()=>root.unmount());host.remove();directory.mockRestore();vi.mocked(crewPeople).mockImplementation(()=>new Promise(()=>{}));vi.mocked(changeCrewPerson).mockReset()}
})

// #8127, #8492: one + Add a person or Team control holds linked Teams (with Remove), company Teams, and eligible Teams
// you're in — never a duplicate Add a Team you're in select outside it.
it('offers one Add a person or Team box holding linked Teams, company Teams, and eligible Teams you are in',async()=>{
 const host=document.createElement('div');document.body.append(host);const root=createRoot(host)
 const directory=vi.spyOn(api,'get').mockResolvedValue({data:{users:[]}})
 vi.mocked(crewPeople).mockResolvedValue({kind:'server',team_on:true,intro:'',can_add:true,company_teams:true,owner:{user_id:'owner',name:'Owner',owner:true,role:'owner'},people:[],teams:[{team_id:'team-1',name:'Engineering',owner:'',people:2,company:true,can_remove:true}],team_choices:[{team_id:'team-project',name:'Core',owner:'Alex',people:2,company:false},{team_id:'team-company',name:'Design',owner:'',people:3,company:true}]})
 vi.mocked(changeCrewPerson).mockResolvedValue({changed:true})
 const button=(label:string)=>[...document.querySelectorAll<HTMLButtonElement>('button')].find(button=>button.textContent?.trim()===label)
 try {
  await act(async()=>{openCrewAccess('company-project','','team','people');root.render(<TeamTab projectId="company-project"/>);await Promise.resolve()})
  expect(button('+ Add a person')).toBeUndefined()
  expect(host.querySelector('select[aria-label="Add a Team you\'re in"]')).toBeNull()
  await act(async()=>{button('+ Add a person or Team')!.click();await Promise.resolve()})
  expect(host.textContent).toContain('Engineering · in this project')
  expect(host.textContent).toContain('Design · 3 people')
  expect(host.textContent).toContain("Core · Alex's Team · 2 people")
  const projectTeamBtn=[...host.querySelectorAll<HTMLButtonElement>('button')].find(b=>b.textContent?.includes("Core · Alex's Team"))!
  expect(projectTeamBtn).toBeTruthy()
  await act(async()=>{projectTeamBtn.click();await Promise.resolve();await Promise.resolve()})
  expect(changeCrewPerson).toHaveBeenLastCalledWith({project:'company-project'},{person:'',level:'team_add',team:'team-project'})
  await act(async()=>{button('+ Add a person or Team')!.click();await Promise.resolve()})
  await act(async()=>{button('Remove')!.click();await Promise.resolve();await Promise.resolve()})
  expect(changeCrewPerson).toHaveBeenLastCalledWith({project:'company-project'},{person:'',level:'team_remove',team:'team-1'})
 } finally {await act(async()=>root.unmount());host.remove();directory.mockRestore();vi.mocked(crewPeople).mockImplementation(()=>new Promise(()=>{}));vi.mocked(changeCrewPerson).mockReset()}
})

// #6057: Team › Today Online agents includes the creator's own shared online-project agents (excluded from view.reachable).
it('shows all own online-project agents in Always-on agents, Only-me ones marked (#6057; owner, 9 Dec)', async () => {
  teamViewOverride.online_projects = [{ id: 'project:srv-1', project_id: 'srv-1', name: 'Ops online', line: 'Online 24/7 on the server' }]
  teamViewOverride.agents = [
    { id: 'own-shared', key: 'own-shared', watch_key: 'srv-1:chat:helper', name: 'Server Helper', mine: true, in_team: true, online: true, online_project: 'srv-1', owner_id: 'project:srv-1/me', owner_name: 'Ops online', place: 'server', purpose: 'Watches deploys', address: 'agent:me/own-shared', detail: '', can_change: true, can_edit_rule: true, can_set_purpose: true, has_rule: false },
    { id: 'own-private', key: 'own-private', name: 'Private Draft', mine: true, in_team: false, online: true, online_project: 'srv-1', owner_id: 'project:srv-1/me', owner_name: 'Ops online', place: 'server', purpose: 'Only me', address: 'agent:me/own-private', detail: '', can_change: true, can_edit_rule: true, can_set_purpose: true, has_rule: false },
  ]
  const host = document.createElement('div')
  document.body.append(host)
  const root = createRoot(host)
  try {
    await act(async () => { openCrewAccess('online-own', '', 'team', 'online'); root.render(<TeamTab projectId="online-own" />) })
    const section = host.querySelector('section[aria-label="Always-on agents"]')!
    expect(section.textContent).toContain('2 online')
    expect(section.textContent).toContain('Server Helper')
    expect(section.textContent).toContain('Private Draft')
    expect(section.textContent).toContain('Only you')
    // Your own online agent opens its real chat tab here (owner, 9 Dec), not the teammate Ask view.
    useChatStore.setState(state => ({ chatTabs: { ...state.chatTabs, 'tab-own-online': { tabId: 'tab-own-online', name: 'Server Helper', metadata: { agentProfileOnlineProject: { id: 'srv-1', name: 'Ops online', connection: 'c1' }, agentProfileConversationKey: 'srv-1:chat:helper', agentProfileTabCanWrite: true } } as any } }))
    let card: Element | null = [...section.querySelectorAll('span')].find(el => el.textContent === 'Server Helper') || null
    while (card && !card.querySelector('button')) card = card.parentElement
    const askButton = [...card!.querySelectorAll('button')].find(button => button.textContent === 'Ask')!
    await act(async () => askButton.click())
    expect(vi.mocked(openAgentTab)).toHaveBeenCalledWith('tab-own-online')
    // When an online project is linked with 0 shared agents, offer Open <project> instead of saying none are linked.
    teamViewOverride.agents = []
    await act(async () => root.render(<TeamTab projectId="online-own" />))
    expect(section.textContent).toContain('0 online')
    expect(section.textContent).toContain('Open Ops online')
  } finally {
    teamViewOverride.agents = []
    teamViewOverride.reachable = []
    teamViewOverride.online_projects = []
    await act(async () => root.unmount())
    host.remove()
  }
})

// #8609: existing permitted role changes are clear from the expanded People row and immediately reflect the
// server's updated role without adding new permissions for non-owners.
it('shows permitted role change from expanded People row and reflects updated role immediately (#8609)', async () => {
  const host = document.createElement('div')
  document.body.append(host)
  const root = createRoot(host)
  const initialView = {
    kind: 'server' as const,
    team_on: true,
    intro: '',
    can_add: true,
    company_teams: true,
    owner: { user_id: 'owner-1', name: 'Jordan', owner: true, you: true, role: 'owner' as const },
    people: [
      {
        user_id: 'direct-1',
        name: 'Alex',
        role: 'member' as const,
        actions: [
          { level: 'co_owner' as const, label: 'Make co-owner' },
          { level: 'none' as const, label: 'Remove', danger: true },
        ],
      },
      {
        user_id: 'inherited-1',
        name: 'Taylor',
        role: 'member' as const,
        via_team: 'team-1',
        via_teams: ['Engineering'],
        actions: [{ level: 'co_owner' as const, label: 'Make co-owner' }],
      },
    ],
    teams: [{ team_id: 'team-1', name: 'Engineering', owner: '', people: 1, company: true, can_remove: true }],
  }
  const updatedView = {
    ...initialView,
    people: [
      {
        user_id: 'direct-1',
        name: 'Alex',
        role: 'co_owner' as const,
        actions: [
          { level: 'member' as const, label: 'Make member' },
          { level: 'none' as const, label: 'Remove', danger: true },
        ],
      },
      initialView.people[1],
    ],
  }
  vi.mocked(crewPeople).mockResolvedValue(initialView)
  vi.mocked(changeCrewPerson)
    .mockResolvedValueOnce({
      confirm_needed: true,
      preview: {
        title: 'Make Alex a co-owner?',
        happens: ['They can change the setup and see other owners’ project chats.'],
        stays: ['Their own chats and agents.'],
        button: 'Make co-owner',
      },
    })
    .mockResolvedValueOnce({ changed: true, view: updatedView })

  function Host({ project }: { project: string }) {
    const [selected, setSelected] = useState<string>()
    return (
      <TeamTab
        projectId={project}
        inline={{
          roster: (_catchUp, list, sectionDisplay) => (
            <TeamPanel
              scope={project}
              agents={[]}
              selectedPerson={selected}
              onPersonSelect={setSelected}
              onAsk={vi.fn()}
              list={list}
              sectionDisplay={sectionDisplay}
            />
          ),
          select: setSelected,
        }}
      />
    )
  }

  const clickButton = async (match: (b: HTMLButtonElement) => boolean, name: string) => {
    await act(async () => {
      const btn = [...document.querySelectorAll<HTMLButtonElement>('button')].find(match)
      expect(btn, `button ${name}`).toBeTruthy()
      btn!.click()
      await Promise.resolve()
      await Promise.resolve()
    })
  }

  try {
    await act(async () => {
      root.render(<Host project="server-team" />)
      await Promise.resolve()
      await Promise.resolve()
    })
    // The panel lists no people (owner, 19 Dec); ⚙ › People does.
    const { openTeamPanelSheet } = await import('./TeamPanelShell')
    expect(host.querySelector('button[aria-label="People (2)"]')).toBeNull()
    await act(async () => openTeamPanelSheet('server-team', 'people'))
    const heading = host.querySelector<HTMLButtonElement>('button[aria-label="People (2)"]')!
    expect(heading.textContent).toContain('Owner · You')
    expect(host.querySelector('[data-id="direct-1"]')?.textContent).toContain('Member')
    expect(host.querySelector('[data-id="inherited-1"]')?.textContent).toContain('Member · Engineering')

    // Expand direct member row -> shows current role and existing Make co-owner action.
    await clickButton(b => b.getAttribute('data-id') === 'direct-1', 'Alex row')
    expect(host.textContent).toContain('Role: Member')
    await clickButton(b => b.textContent?.trim() === 'Make co-owner', 'Make co-owner')
    expect(changeCrewPerson).toHaveBeenNthCalledWith(1, { project: 'server-team' }, { person: 'direct-1', level: 'co_owner' })
    const dialog = document.querySelector<HTMLElement>('[role="dialog"]')!
    expect(dialog?.textContent).toContain('Make Alex a co-owner?')
    await clickButton(b => dialog.contains(b) && b.textContent?.trim() === 'Make co-owner', 'confirm Make co-owner')
    expect(changeCrewPerson).toHaveBeenNthCalledWith(2, { project: 'server-team' }, { person: 'direct-1', level: 'co_owner', confirm: true })
    expect(document.querySelector('[role="dialog"]')).toBeNull()

    // Updated role reflects immediately from reply.view without waiting for a second GET.
    expect(host.querySelector('[data-id="direct-1"]')?.textContent).toContain('Co-owner')
    expect(host.textContent).toContain('Role: Co-owner')
    expect([...host.querySelectorAll('button')].some(b => b.textContent?.trim() === 'Make member')).toBe(true)
    expect([...host.querySelectorAll('button')].some(b => b.textContent?.trim() === 'Make co-owner')).toBe(false)

    // Non-owner viewer (no server-permitted role actions) never gets Make co-owner / Make member.
    vi.mocked(crewPeople).mockResolvedValueOnce({
      kind: 'server' as const,
      team_on: true,
      intro: '',
      can_add: true,
      company_teams: true,
      owner: { user_id: 'owner-1', name: 'Jordan', owner: true, you: false, role: 'owner' as const },
      people: [
        { user_id: 'member-self', name: 'Taylor', you: true, role: 'member' as const, via_team: 'team-1', via_teams: ['Engineering'] },
        { user_id: 'direct-1', name: 'Alex', role: 'member' as const, actions: [{ level: 'none' as const, label: 'Remove', danger: true }] },
      ],
    })
    await act(async () => {
      root.render(<Host key="member" project="server-team-member" />)
      await Promise.resolve()
      await Promise.resolve()
    })
    await act(async () => openTeamPanelSheet('server-team-member', 'people'))
    expect(host.querySelector<HTMLButtonElement>('button[aria-label="People (2)"]')?.textContent).toContain('Member · You')
    await clickButton(b => b.getAttribute('data-id') === 'direct-1', 'Alex row as member')
    expect(host.textContent).not.toContain('Make co-owner')
    expect(host.textContent).not.toContain('Make member')
    expect(host.querySelector('[data-id="owner-1"]')?.textContent).toContain('Owner')
  } finally {
    await act(async () => root.unmount())
    host.remove()
    vi.mocked(crewPeople).mockImplementation(() => new Promise(() => {}))
    vi.mocked(changeCrewPerson).mockReset()
  }
})

// #8652: creating a selection and narrowing a live Team both require the server review.
it.each([false, true])('reviews only chosen project members before saving (linked=%s)', async linked => {
  const host = document.createElement('div')
  document.body.append(host)
  const root = createRoot(host)
  const directory = vi.spyOn(api, 'get').mockResolvedValue({data: {users: []}})
  const project = 'choose-project'
  const team = { team_id: 'team-1', name: 'Design', owner: '', people: 3, company: true, can_remove: true }
  const view: Awaited<ReturnType<typeof crewPeople>> = {kind: 'server', team_on: true, intro: '', can_add: true, company_teams: true, team_selection: true,
    owner: {user_id: 'owner', name: 'Owner', owner: true, role: 'owner'}, people: [],
    teams: linked ? [team] : [], team_choices: linked ? [] : [team]}
  vi.mocked(crewPeople).mockResolvedValue(view)
  const change = vi.mocked(changeCrewPerson).mockReset()
  change.mockResolvedValueOnce({ selection: { name: 'Design', mode: linked ? 'everyone' : 'none', count: linked ? 4 : 2,
    available: true, members: [
      {user_id: 'one', name: 'Designer', selected: linked},
      {user_id: 'two', name: 'Reviewer', selected: linked},
      {user_id: 'three', name: 'Writer', other: 'Added directly', selected: linked},
    ] } })
    .mockResolvedValueOnce({ confirm_needed: true, review_key: 'review-1', preview: { title: 'Check access', button: 'Save changes',
      happens: [linked ? 'Lose access: Reviewer' : 'Gain access: Designer'], stays: ['Keep access: Writer'] } })
    .mockResolvedValueOnce({ changed: true, view: {...view, teams: [{...team, selected: true, people: 1}], team_choices: []} })
  const button = (label: string) => [...document.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent?.trim() === label)!
  const click = async (element: HTMLElement) => { await act(async () => { element.click(); await Promise.resolve() }) }
  const check = (label: string) => document.querySelector<HTMLInputElement>('input[aria-label="' + label + '"]')!
  try {
    await act(async () => { openCrewAccess(project, '', 'team', 'people'); root.render(<TeamTab projectId={project}/>); await Promise.resolve() })
    if (!linked) await click(button('+ Add a person or Team'))
    await click(linked ? button('Edit access') : [...host.querySelectorAll('button')].find(b => b.textContent?.includes('Design · 3 people'))!)
    const base = {level: 'team_select', person: '', team: 'team-1'}
    expect(change).toHaveBeenLastCalledWith({project}, base)
    expect(check('Writer')).toBeNull()
    expect(check('Designer').checked).toBe(linked)
    await click(button('Everyone'))
    expect(check('Reviewer').disabled).toBe(true)
    await click(button('Choose people'))
    await click(check(linked ? 'Reviewer' : 'Designer'))
    await click(button('Review changes'))
    const request = {...base, team_mode: 'chosen', selected_people: ['one']}
    expect(change).toHaveBeenLastCalledWith({project}, request)
    expect(document.body.textContent).toContain(linked ? 'Lose access: Reviewer' : 'Gain access: Designer')
    expect(document.body.textContent).toContain('Keep access: Writer')
    expect(change).toHaveBeenCalledTimes(2)
    await click(button('Save changes'))
    expect(change).toHaveBeenLastCalledWith({project}, {...request, confirm: true, review_key: 'review-1'})
    expect(document.querySelector('[aria-label="Team access"]')).toBeNull()
    expect(host.textContent).toContain('1 selected · Added directly')
    expect(button('Edit access')).toBeTruthy()
  } finally {
    await act(async () => root.unmount())
    host.remove(); directory.mockRestore(); change.mockReset()
    vi.mocked(crewPeople).mockImplementation(() => new Promise(() => {}))
  }
})

// #8839: hide Recommended and hide panel sections into ⚙ per user without marking onboarding done or duplicating DOM rows.
it('lets each user hide Recommended and hide/restore sections into ⚙ without dismissing setup (#8839)', async () => {
  window.localStorage.clear()
  const host = document.createElement('div')
  document.body.append(host)
  const root = createRoot(host)
  const { teamRequest } = await import('./teamApi')
  vi.mocked(teamRequest).mockClear()
  const byAria = (label: string) => host.querySelector<HTMLButtonElement>(`button[aria-label="${label}"]`)
  const byText = (label: string) => [...host.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent?.trim() === label)
  setupState.data = oneStepLeft
  try {
    await act(async () => root.render(<TeamTab projectId="panel" />))
    // Compact Catch up row + direct Recommended start visible; people are in the header and ⚙ (owner, 19 Dec); duplicate Team Brain is retired (#9031).
    expect(host.textContent).toContain('Catch up')
    expect(host.textContent).toContain('Recommended· 1')
    expect(host.textContent).not.toContain('Team Brain')
    expect(byAria('Hide Team Brain')).toBeNull()
    expect(byAria('People (0)')).toBeNull()

    expect(byAria('Minimize Recommended')).toBeNull()
    expect(host.textContent).not.toContain('Finish setting up')

    // Hiding Recommended and Catch up removes them from the main panel cleanly.
    await act(async () => byAria('Hide Recommended')!.click())
    expect(teamRequest).not.toHaveBeenCalledWith({ project: 'panel' }, '/checklists', 'POST', { action: 'setup_hint_dismiss' })
    await act(async () => byAria('Hide Catch up')!.click())
    expect(byText('Catch up')).toBeUndefined()
    expect(host.textContent).toContain('All Team sections are tucked into ⚙.')
    expect(byText('Show all')).toBeTruthy()

    // Opening a hidden section via sheet shows ‹ Back + Pin to panel and never duplicates panel sections.
    const { openTeamPanelSheet } = await import('./TeamPanelShell')
    await act(async () => openTeamPanelSheet('panel', 'catch_up'))
    expect(host.textContent).toContain('Catch up')
    expect(byText('Pin to panel')).toBeTruthy()
    await act(async () => byText('Pin to panel')!.click())
    expect(host.textContent).toContain('Catch up')
    expect(byText('Pin to panel')).toBeUndefined()
    expect(host.textContent).not.toContain('All Team sections are tucked into ⚙.')
  } finally {
    setupState.data = { setups: [], to_do: 0 }
    window.localStorage.clear()
    await act(async () => root.unmount())
    host.remove()
  }
})

// #9031: retiring duplicate Team Brain ignores stale stored hidden=['brain'] prefs, keeps legacy deep links working,
// and retains the Team Brain row + ⚙ section when the viewer has no access to the unified Brain panel (e.g. projectUser).
it('hides duplicate Team Brain when Brain panel is available, keeps legacy deep links, and retains fallback when Brain is unavailable (#9031)', async () => {
  window.localStorage.clear()
  const { availableTeamPanelSections, teamPanelPrefsScope } = await import('./teamPanelPrefs')
  const { openTeamPanelSheet } = await import('./TeamPanelShell')
  const { teamRequest } = await import('./teamApi')
  const viewFixture = {
    panel_kind: 'mac_team',
    team: { on: true, name: 'Acme Team', folder: { folders: [] } },
    team_panel: { online: 1, onboarding: 1 },
    agents: [],
    reachable: [],
  } as unknown as Parameters<typeof availableTeamPanelSections>[0]
  expect(availableTeamPanelSections(viewFixture).map(item => item.key)).toEqual(['catch_up', 'onboarding'])
  expect(availableTeamPanelSections(viewFixture, undefined, { includeBrain: true }).map(item => item.key)).toEqual([
    'catch_up',
    'onboarding',
    'brain',
  ])

  const scopeKey = teamPanelPrefsScope('panel', { project: 'panel' })
  window.localStorage.setItem('team_panel_prefs_v1:' + scopeKey, JSON.stringify({ hidden: ['brain'] }))
  const host = document.createElement('div')
  document.body.append(host)
  const root = createRoot(host)
  const button = (label: string) => [...host.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent?.trim() === label)
  const byAria = (label: string) => host.querySelector<HTMLButtonElement>(`button[aria-label="${label}"]`)
  try {
    await act(async () => root.render(<TeamTab projectId="panel" />))
    // No duplicate row and no phantom "1 hidden" badge on ⚙ from stale 'brain' pref; Catch up stays visible.
    expect(host.querySelector('[aria-label="1 hidden"]')).toBeNull()
    expect(host.textContent).toContain('Catch up')
    expect(host.textContent).not.toContain('Team Brain')

    // Legacy deep links ('brain' / 'context') still open TeamContext with ‹ Back and without Pin to panel.
    vi.mocked(teamRequest).mockResolvedValueOnce({
      version: 1,
      sources: [{ id: 'l1', kind: 'Link', title: 'Runbook', url: 'https://example.com/runbook' }],
    })
    await act(async () => openTeamPanelSheet('panel', 'brain'))
    expect(host.querySelector('h3')?.textContent).toBe('Team Brain')
    expect(host.textContent).toContain('Runbook')
    expect(button('Save a decision with my agent')).toBeTruthy()
    expect(button('Pin to panel')).toBeUndefined()
    await act(async () => button('‹ Back')!.click())
    expect(host.textContent).not.toContain('Team Brain')

    // When the viewer has no access to the Brain panel (brainPanelAvailable=false, e.g. projectUser),
    // Team Brain remains reachable with its links/decision actions and ⚙ hide toggle.
    window.localStorage.clear()
    await act(async () => root.render(<TeamTab key="fallback" projectId="panel" brainPanelAvailable={false} />))
    expect(button('Team Brain')).toBeTruthy()
    expect(byAria('Hide Team Brain')).toBeTruthy()
    vi.mocked(teamRequest).mockResolvedValueOnce({
      version: 2,
      sources: [{ id: 'l2', kind: 'Link', title: 'Release calendar', url: 'https://example.com/cal' }],
    })
    await act(async () => button('Team Brain')!.click())
    expect(host.querySelector('h3')?.textContent).toBe('Team Brain')
    expect(host.textContent).toContain('Release calendar')
    expect(button('Save a decision with my agent')).toBeTruthy()
  } finally {
    window.localStorage.clear()
    await act(async () => root.unmount())
    host.remove()
  }
})
