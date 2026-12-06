// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import { TeamTab } from './TeamTab'
import { openCrewAccess } from './MacSharedAgents'
import api from '../../services/api'
import { crewPeople, changeCrewPerson } from './teamApi'

const setupState=vi.hoisted(()=>({data:{setups:[] as any[],to_do:0},version:1,error:''}))
const teamViewOverride=vi.hoisted(()=>({agents:[] as any[],reachable:[] as any[],online_projects:[] as any[]}))
vi.mock('./useTeamSetupsList',()=>({useTeamSetupsList:()=>setupState}))
vi.mock('./teamApi', () => ({
  useTeamTab: (project: string) => ({ target: { project }, view: {
    team: { on: project !== 'off', name: 'Acme Team', folder: { folders: [] } }, people: [], agents: teamViewOverride.agents, reachable: teamViewOverride.reachable, online_projects: teamViewOverride.online_projects, intro: '',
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
vi.mock('../../services/liveFeed', () => ({ liveFeed: { subscribe: () => () => {}, getStatus:()=> 'live', onStatus:()=>()=>{} } }))
Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

// The Team Hub tabs are Today, Live, People, Agents, Sync, Release process and Kit; there is no Activity or Decisions tab (#4730, #5666, #6033, #6041, #6077, #6084).
it('opens on Today by default, separates Live, People, Agents and Sync, and opens a requested tab', async () => {
  const host = document.createElement('div')
  document.body.append(host)
  const root = createRoot(host)
  const tab = (name: string) => [...host.querySelectorAll<HTMLButtonElement>('[role="tab"]')].find(button => button.textContent?.startsWith(name))!
  try {
    await act(async () => root.render(<TeamTab projectId="one" />))
    // The Expanded Team Hub opens on Today by default (#5666, approved team-hub-mockup).
    expect(tab('Today').getAttribute('aria-selected')).toBe('true')
    expect(host.querySelector('section[aria-label="Team Today"]')).not.toBeNull()
    expect(host.querySelector('section[aria-label="Online agents"]')).not.toBeNull()
    expect(host.querySelector('section[aria-label="Online schedules"]')).not.toBeNull()
    expect(host.querySelector('section[aria-label="Live team board"]')).toBeNull()
    expect(tab('Activity')).toBeUndefined()
    await act(async () => tab('Live').click())
    expect(host.querySelector('section[aria-label="Live team board"]')).not.toBeNull()
    await act(async () => tab('Agents').click())
    expect(host.querySelector('section[aria-label="Agents"]')).not.toBeNull()
    await act(async () => tab('People').click())
    expect(host.querySelector('section[aria-label="People"]')).not.toBeNull()
    await act(async () => openCrewAccess('one', '', 'team', 'sync'))
    expect(tab('Sync').getAttribute('aria-selected')).toBe('true')
    await act(async () => tab('Sync').dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowLeft', bubbles: true })))
    expect(document.activeElement).toBe(tab('Agents'))
    await act(async () => root.render(<TeamTab projectId="off" />))
    expect(host.querySelector('[role="tablist"]')).toBeNull()
    expect(host.querySelector('section[aria-label="People"]')).not.toBeNull()
  } finally { await act(async () => root.unmount()); host.remove() }
})

// The compact link must select the one existing Team strip, not an in-card page.
// Owner, 2026-11-17/18: the Kit tab (formerly Todos) stays with no setup steps listed (#3141).
it('deep-links into the Kit with progress and keeps the segment when the server lists none',async()=>{
 setupState.data={to_do:1,setups:[{id:'setup',title:'Example setup',revision:1,instruction_revision:1,instructions_available:true,done:1,total:2,for_you:true,assigned_to:[],people:[{person_id:'peer',name:'Colleague',done:2,total:2}]}]}
 const host=document.createElement('div');document.body.append(host);const root=createRoot(host)
 try {
  await act(async()=>{openCrewAccess('setups-project','','team','setups');root.render(<TeamTab projectId="setups-project"/>)})
  const tabs=()=>[...host.querySelectorAll<HTMLButtonElement>('[role="tab"]')]
  expect(tabs().map(tab=>tab.textContent?.replace(/\s+/g,' ').trim())).toEqual(['Today','Live','People','Agents','Sync','Release process','Kit1'])
  const setup=()=>tabs().find(tab=>tab.textContent?.startsWith('Kit'))!
  expect(setup().getAttribute('aria-selected')).toBe('true')
  expect(host.textContent).toContain('Example setup');expect(host.textContent).toContain('you: 1 of 2');expect(host.textContent).toContain('Colleague✓')
  await act(async()=>setup().dispatchEvent(new KeyboardEvent('keydown',{key:'ArrowRight',bubbles:true})))
  expect(document.activeElement).toBe(tabs()[0])
  setupState.data={setups:[],to_do:0}
  await act(async()=>root.render(<TeamTab projectId="setups-project"/>))
  expect(tabs().some(tab=>tab.textContent?.startsWith('Kit'))).toBe(true)
 } finally {setupState.data={setups:[],to_do:0};await act(async()=>root.unmount());host.remove()}
})

// #2812: exercise Add a person -> server preview -> the body-portal confirmation.
it('bounds the add-teammate confirmation independently of utility sizing and preserves Cancel and Add',async()=>{
 const host=document.createElement('div');document.body.append(host);const root=createRoot(host)
 const directory=vi.spyOn(api,'get').mockResolvedValue({data:{users:[{id:'colleague',username:'Colleague'}]}})
 vi.mocked(crewPeople).mockResolvedValue({kind:'server',team_on:true,intro:'',can_add:true,can_share:true,owner:{user_id:'owner',name:'Owner',level:'owner',level_label:'Owner',owner:true},people:[],dashboard_people:[],levels:[]})
 const preview={person:'colleague',from:'none',to:'works',summary:'Colleague will be added to Works with me.',gains:['Shared files','Shared agents'],loses:[],notes:['They join when they accept.']}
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
  await click('Add')
  expect(changeCrewPerson).toHaveBeenLastCalledWith({project:'dialog-project'}, {person:'colleague',level:'works',confirm:true,create_dashboard:false})
  expect(document.querySelector('[role="dialog"]')).toBeNull()
 } finally {await act(async()=>root.unmount());host.remove();directory.mockRestore();vi.mocked(crewPeople).mockImplementation(()=>new Promise(()=>{}));vi.mocked(changeCrewPerson).mockReset()}
})

// #6057: Team › Today Online agents includes the creator's own shared online-project agents (excluded from view.reachable).
it('shows own shared online-project agents in Today Online agents and hides unshared ones (#6057)', async () => {
  teamViewOverride.online_projects = [{ id: 'project:srv-1', project_id: 'srv-1', name: 'Ops online', line: 'Online 24/7 on the server' }]
  teamViewOverride.agents = [
    { id: 'own-shared', key: 'own-shared', name: 'Server Helper', mine: true, in_team: true, online: true, online_project: 'srv-1', owner_id: 'project:srv-1/me', owner_name: 'Ops online', place: 'server', purpose: 'Watches deploys', address: 'agent:me/own-shared', chat_share: 'summaries', detail: '', can_change: true, can_edit_rule: true, can_set_purpose: true, has_rule: false },
    { id: 'own-private', key: 'own-private', name: 'Private Draft', mine: true, in_team: false, online: true, online_project: 'srv-1', owner_id: 'project:srv-1/me', owner_name: 'Ops online', place: 'server', purpose: 'Only me', address: 'agent:me/own-private', chat_share: 'agent', detail: '', can_change: true, can_edit_rule: true, can_set_purpose: true, has_rule: false },
  ]
  const host = document.createElement('div')
  document.body.append(host)
  const root = createRoot(host)
  try {
    await act(async () => { openCrewAccess('online-own', '', 'team', 'today'); root.render(<TeamTab projectId="online-own" />) })
    const section = host.querySelector('section[aria-label="Online agents"]')!
    expect(section.textContent).toContain('1 online')
    expect(section.textContent).toContain('Server Helper')
    expect(section.textContent).not.toContain('Private Draft')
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
