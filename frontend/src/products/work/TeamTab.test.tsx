// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import { TeamTab } from './TeamTab'
import { openCrewAccess } from './MacSharedAgents'
import api from '../../services/api'
import { crewPeople, changeCrewPerson } from './teamApi'
import { openAgentTab } from '../../utils/openAgentTab'
import { useChatStore } from '../../stores/useChatStore'

const setupState=vi.hoisted(()=>({data:{setups:[] as any[],to_do:0},version:1,error:''}))
const teamViewOverride=vi.hoisted(()=>({agents:[] as any[],reachable:[] as any[],online_projects:[] as any[]}))
vi.mock('./useTeamSetupsList',()=>({useTeamSetupsList:()=>setupState}))
// The server decides the panel's tabs (#7830); this mirrors crewTeamPanelTabsFor for the cases below.
const panelTabs = (project: string, todo: number) => {
  const tab = (key: string, label: string, count?: number) => ({ key, label, ...(count ? { count } : {}) })
  if (project === 'off' || project === 'old-server') return undefined
  if (project === 'server-team') return { open: 'today', tabs: [tab('today', 'Catch up'), tab('people', 'People')], more: [tab('agents', 'Search people and agents')] }
  const onboarding = tab('onboarding', 'Onboarding', todo)
  return { open: todo ? 'onboarding' : 'today', tabs: [...(todo ? [onboarding] : []), tab('today', 'Catch up'), tab('people', 'People')],
    more: [...(todo ? [] : [onboarding]), tab('context', 'Context'), tab('online', 'Always-on agents'), tab('sync', 'Files'), tab('instructions', 'Instructions'), tab('settings', 'Team settings')] }
}
vi.mock('./teamApi', () => ({
  useTeamTab: (project: string) => ({ target: { project }, view: {
    panel_tabs: panelTabs(project, setupState.data.to_do),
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
Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

// The Team Hub tabs are Today, Live, People, Agents, Sync, Release process and Kit; there is no Activity or Decisions tab (#4730, #5666, #6033, #6041, #6077, #6084).
it('ignores own and unreadable chat activity and keeps the sparkle on tab open (#7637)', async () => {
  const host = document.createElement('div')
  const root = createRoot(host)
  const render = () => act(async () => root.render(<TeamTab projectId="activity" />))
  const cue = () => host.querySelector('[role="tab"] [aria-label="New shared work from teammates"]')
  const row = { person_id: 'peer', chat_readable: true, last_message_at: '2026-01-01T10:00:00Z' }
  try {
    teamViewOverride.reachable = [{ ...row, person_id: 'self' }, { ...row, chat_readable: false }]
    await render()
    expect(cue()).toBeNull()
    teamViewOverride.reachable = [row]
    await render()
    expect(cue()).not.toBeNull()
  } finally {
    teamViewOverride.reachable = []
    await act(async () => root.unmount())
  }
})

// #7594: a project shortcut must not steal the default sidebar's tab.
it.each(['inline', 'server-team'])('keeps the %s roster independent of full-page shortcuts and switches in place', async project => {
  const host = document.createElement('div')
  const root = createRoot(host)
  const tab = (name: string) => [...host.querySelectorAll<HTMLButtonElement>('[role="tab"]')].find(b => b.textContent?.startsWith(name))!
  try {
    await act(async () => root.render(<TeamTab projectId={project} inline={{ roster: () => <span>Roster</span>, select: vi.fn() }} />))
    await act(async () => openCrewAccess(project, '', 'team', 'sync'))
    expect(tab('Catch up').getAttribute('aria-selected')).toBe('true')
    await act(async () => tab('People').click())
    expect(tab('People').getAttribute('aria-selected')).toBe('true')
    expect(host.textContent).toContain('Roster')
    await act(async () => tab('Catch up').click())
    expect(host.querySelector('[role="dialog"]')).toBeNull()
    // One Catch up view (owner, 14 Dec): no since, kind or Customize controls.
    expect(host.querySelector('[role="radiogroup"]')).toBeNull()
    expect(host.querySelector('select[aria-label="Since"]')).toBeNull()
    expect(host.querySelector('select[aria-label="Send to"]')).not.toBeNull()
    expect(tab('More')).toBeUndefined()
    expect(host.textContent).not.toContain('Roster')
    if (project === 'server-team') {
      expect(host.textContent).not.toContain('Team settings')
      expect(tab('Onboarding')).toBeUndefined()
    }
    await act(async () => tab('People').click())
    expect(host.textContent).toContain('Roster')
  } finally { await act(async () => root.unmount()) }
})

it('keeps activity and agent links inside People, and project tools as rows at the bottom (#7552)', async () => {
  const host = document.createElement('div')
  document.body.append(host)
  const root = createRoot(host)
  const tab = (name: string) => [...host.querySelectorAll<HTMLButtonElement>('[role="tab"]')].find(button => button.textContent?.startsWith(name))!
  try {
    await act(async () => root.render(<TeamTab projectId="one" />))
    expect(tab('Catch up').getAttribute('aria-selected')).toBe('true')
    await act(async () => tab('Catch up').click())
    expect(host.querySelector('section[aria-label="Catch up"]')).not.toBeNull()
    await act(async () => [...host.querySelectorAll<HTMLButtonElement>('nav[aria-label="More for this Team"] button')].find(b => b.textContent === 'Always-on agents')!.click())
    expect(host.querySelector('section[aria-label="Always-on agents"]')).not.toBeNull()
    expect(host.querySelector('section[aria-label="Always-on schedules"]')).not.toBeNull()
    // People is one list (#7981): the roster, not separate board or agent boxes.
    for (const section of ['live', 'agents'] as const) {
      await act(async () => openCrewAccess('one', '', 'team', section))
      expect(tab('People').getAttribute('aria-selected')).toBe('true')
      expect(host.querySelector('section[aria-label="Team people"]')).not.toBeNull()
      expect(host.querySelector('section[aria-label="Live team board"]')).toBeNull()
    }
    await act(async () => openCrewAccess('one', '', 'team', 'sync'))
    expect(host.querySelector('[role="tab"][aria-selected="true"]')).toBeNull()
    expect(host.querySelector('nav[aria-label="More for this Team"] [aria-current="page"]')?.textContent).toBe('Files')
    // An online project shows the same People card as a Mac project (#7981), not a separate co-owners list.
    await act(async () => root.render(<TeamTab projectId="off" people={<p>Old people page</p>} agents={<p>My agents</p>} />))
    expect(host.textContent).toContain('My agents')
    expect(host.textContent).not.toContain('Old people page')
    expect(host.querySelector('section[aria-label="People"]')).not.toBeNull()
    await act(async () => root.render(<TeamTab projectId="off" />))
    expect(host.querySelector('[role="tablist"]')).toBeNull()
    expect(host.querySelector('section[aria-label="People"]')).not.toBeNull()
  } finally { await act(async () => root.unmount()); host.remove() }
})

// A server older than the app sends no panel_tabs: the panel still shows Catch up and People and the bottom rows, never
// People only (14 Dec, a Mac on a newer build than its Team's server).
it('falls back to Catch up, People and rows when the server sends no tabs', async () => {
  const host = document.createElement('div'); document.body.append(host); const root = createRoot(host)
  try {
    await act(async () => root.render(<TeamTab projectId="old-server" />))
    expect([...host.querySelectorAll('[role="tab"]')].map(tab => tab.textContent)).toEqual(['Catch up', 'People'])
    expect(host.querySelector('nav[aria-label="More for this Team"]')?.textContent).toContain('Team settings')
  } finally { await act(async () => root.unmount()); host.remove() }
})

// #8102 (owner approved mockup, 14 Dec): with the server's team_panel there are no tabs; the header counts who is
// online, the slim lines come from the server, and Not now hides the owner's set-up line through the server.
it('shows the Team panel without tabs when the server sends team_panel', async () => {
  const host = document.createElement('div'); document.body.append(host); const root = createRoot(host)
  const { teamRequest } = await import('./teamApi')
  try {
    await act(async () => root.render(<TeamTab projectId="panel" />))
    expect(host.querySelector('[role="tablist"]')).toBeNull()
    expect(host.textContent).toContain('2 online')
    expect(host.textContent).toContain('1 step left')
    const notNow = [...host.querySelectorAll<HTMLButtonElement>('button')].find(button => button.textContent === 'Not now')!
    await act(async () => notNow.click())
    expect(teamRequest).toHaveBeenCalledWith({ project: 'panel' }, '/checklists', 'POST', { action: 'setup_hint_dismiss' })
  } finally { await act(async () => root.unmount()); host.remove() }
})

// The compact link must select the one existing Team strip, not an in-card page.
// Owner, 14 Dec (#7830): Onboarding (was Setup) is a tab only while the viewer has unfinished steps, else a bottom row.
it('opens Onboarding while steps are left and keeps it as a row once done',async()=>{
 setupState.data={to_do:1,setups:[{id:'setup',pending:true,title:'Example setup',revision:1,instruction_revision:1,instructions_available:true,done:1,total:2,for_you:true,assigned_to:[],people:[{person_id:'peer',name:'Colleague',done:2,total:2}]}]}
 const host=document.createElement('div');document.body.append(host);const root=createRoot(host)
 try {
  await act(async()=>root.render(<TeamTab projectId="setups-project"/>))
  expect(host.querySelector('[role="tab"][aria-selected="true"]')?.textContent).toBe('Onboarding (1)')
  await act(async()=>{openCrewAccess('setups-project','','team','onboarding');root.render(<TeamTab projectId="setups-project"/>)})
  const tabs=()=>[...host.querySelectorAll<HTMLButtonElement>('[role="tab"]')]
  expect(tabs().map(tab=>tab.textContent?.replace(/\s+/g,' ').trim())).toEqual(['Onboarding (1)','Catch up','People'])
  const setup=()=>tabs().find(tab=>tab.textContent?.startsWith('Onboarding'))
  expect(setup()!.getAttribute('aria-selected')).toBe('true')
  expect(host.textContent).toContain('Example setup');expect(host.textContent).toContain('1 of 2')
  await act(async()=>setup()!.dispatchEvent(new KeyboardEvent('keydown',{key:'ArrowRight',bubbles:true})))
  expect(document.activeElement).toBe(tabs()[1])
  setupState.data={setups:[],to_do:0}
  await act(async()=>{openCrewAccess('setups-project','','team','onboarding');root.render(<TeamTab projectId="setups-project"/>)})
  expect(setup()).toBeUndefined()
  expect(host.querySelector('nav[aria-label="More for this Team"] [aria-current="page"]')?.textContent).toBe('Onboarding')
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
