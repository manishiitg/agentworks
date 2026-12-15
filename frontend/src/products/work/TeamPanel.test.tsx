// @vitest-environment happy-dom
import React, {act} from 'react'
import {createRoot} from 'react-dom/client'
import {afterEach,expect,it,vi} from 'vitest'
import {TeamPanel,type TeamPanelAgent} from './TeamPanel'
import {WorkspaceContextCard} from '../../components/workspace/WorkspaceContextCard'
import {TID} from '../../testids'
Object.assign(globalThis,{IS_REACT_ACT_ENVIRONMENT:true})
const host=document.createElement('div');document.body.append(host);const root=createRoot(host)
const ask=vi.fn()
const agents:TeamPanelAgent[]=[
 {id:'own',name:'My private work',person:'You',mine:true,online:true,place:'mac',activity:'running'},
 {id:'peer',can_message:true,name:'Review',purpose:'Review shared changes',examples:['Check a patch','Explain a failure'],person:'Colleague',person_id:'person-1',mine:false,online:true,place:'mac',activity:'running',typing:true,last_message:'Checking the layout',cli:'Claude',client_build:'helper-build',update_needed:true,model_id:'server-model'},
 {id:'wait',can_message:true,name:'Measurements',person:'Colleague',person_id:'person-1',mine:false,online:true,place:'mac',activity:'waiting',engine:'codex',last_message:'Shared doing line'},
 {id:'idle',can_message:true,name:'Idle agent',person:'Idle person',mine:false,online:true,place:'mac'},
 {id:'offline',can_message:true,name:'Offline agent',person:'Away person',mine:false,online:false,place:'mac'},
]
const click=async(text:string)=>{const button=[...host.querySelectorAll('button')].find(row=>row.textContent?.trim()===text||row.getAttribute('aria-label')?.includes(text)||row.textContent?.trim().startsWith(text));expect(button).toBeTruthy();await act(async()=>button!.click())}
afterEach(async()=>{await act(async()=>root.render(null));vi.clearAllMocks()})

// #7380: a helper agent works for another agent, so it is never listed under its person.
it('lists teammates as rows and keeps helpers out of the agents under a person',async()=>{
 const select=vi.fn()
 const people=[
  {user_id:'me',name:'My own face',you:true,active:true,can_remove:false},
  {user_id:'person-1',name:'Colleague',you:false,active:true,can_remove:false,doing:'Part refunds',presence:{online:true,line:'Mac is on',tone:'on' as const}},
  {user_id:'person-2',name:'Alex',you:false,active:true,can_remove:false,presence:{online:false,line:'Mac is off',tone:'away' as const}},
  {user_id:'person-3',name:'Pending',note:'invited' as const,you:false,active:false,can_remove:false},
 ]
 const rows=[...agents,{...agents[1],id:'helper',name:'Small helper',worker:true}]
 const draw=(selected?:string)=>act(async()=>root.render(<TeamPanel scope="person" agents={rows} people={people} selectedPerson={selected} onPersonSelect={select} onAsk={ask}/>))
 await draw()
 const list=host.querySelector('[aria-label="Team people"]')!
 expect([...list.querySelectorAll(`[data-testid="${TID.TEAM_MEMBER}"]`)].map(row=>row.getAttribute('data-id'))).toEqual(['person-1','person-2'])
 expect(list.querySelectorAll('[aria-label="Mac online"]')).toHaveLength(1)
 expect(host.textContent).not.toContain('Small helper')
 await act(async()=>(list.querySelector('[data-id="person-1"]') as HTMLButtonElement).click());expect(select).toHaveBeenCalledWith('person-1')
 await draw('person-1')
 expect(host.textContent).toContain('Review');expect(host.textContent).not.toContain('Small helper')
 const hover=host.querySelector('[aria-label="Open Colleague\'s Review"]')?.getAttribute('title')
 expect(hover).toContain('Explain a failure');expect(hover).toContain('Update needed')
 await click('Review');expect(ask).toHaveBeenCalledWith(agents[1])
})

// #8127: where the server has company Teams on, everyone is a row and a Team-added person carries that Team's tag, and
// the server's running mark draws a green dot; with the flag off the Team stays one row with its people inside (#8102).
it('tags people with their Teams where company Teams are on, and keeps Team rows with the flag off',async()=>{
 const people=[
  {user_id:'person-1',name:'Colleague',role:'member' as const,via_team:'team-1',via_teams:['Engineering']},
  {user_id:'person-2',name:'Alex',role:'member' as const},
 ]
 const teams=[{team_id:'team-1',name:'Engineering',owner:'',people:1,company:true}]
 const draw=(companyTeams:boolean)=>act(async()=>root.render(<TeamPanel scope="person" agents={[]} onAsk={ask}
  people={[{user_id:'person-1',name:'Colleague',active:true,can_remove:false,you:false,running:true}]}
  list={{people,teams,menu:()=>null,teamMenu:()=>null,footer:null,companyTeams}}/>))
 await draw(true)
 const row=(id:string)=>host.querySelector(`[aria-label="Team people"] [data-id="${id}"]`)
 expect(row('person-1')?.querySelector('[aria-label="Running now"]')).not.toBeNull()
 expect(row('person-2')?.querySelector('[aria-label="Running now"]')).toBeNull()
 expect(row('person-1')?.textContent).toContain('Engineering')
 expect(row('person-2')?.textContent).not.toContain('Engineering')
 expect(host.textContent).not.toContain('Engineering Team')
 await draw(false)
 expect(row('person-1')).toBeNull()
 expect(host.textContent).toContain('Engineering Team')
})

// #5930, #8179: Summarize on every readable agent, Message only when the server says it can be messaged (Shared), Join
// only on a live Pair; no Fork on teammates' rows (Hand off is on your own agents).
it('renders Summarize, Message and Join on teammate rows from the server flags (#8179)',async()=>{
 const sharedRow:TeamPanelAgent={...agents[1],id:'shared-1',name:'Tunnel POC',person:'Colleague',address:'agent:peer/shared-1',in_team:true,can_message:true,can_fork:true}
 // A Team agent (not Shared) is read: Summarize only.
 const privateRow:TeamPanelAgent={...agents[1],id:'priv-1',name:'Perf audit',person:'Colleague',address:'agent:peer/priv-1',in_team:true,purpose:'',can_message:false,can_fork:false}
 const pairedRow:TeamPanelAgent={...agents[1],id:'paired-1',name:'Live debug',person:'Colleague',address:'agent:peer/paired-1',in_team:true,can_pair_write:true,in_chat:true,can_fork:true}
 await act(async()=>root.render(
  <WorkspaceContextCard>
   <TeamPanel scope="sidebar-actions" target={{project:'team-proj',connection:'srv-1'}} people={[{user_id:'u2',name:'Colleague',active:true,can_remove:false,you:false}]} selectedPerson="u2" agents={[sharedRow,privateRow,pairedRow].map(row=>({...row,person_id:'u2'}))} onAsk={ask}/>
  </WorkspaceContextCard>,
 ))
 await act(async()=>host.querySelector<HTMLElement>('summary[aria-label="More options for Tunnel POC"]')!.click())
 const sharedActions=host.querySelector('[aria-label="Actions for Tunnel POC"]')!
 expect(sharedActions.querySelector('button[aria-label="Message Tunnel POC"]')).toBeTruthy()
 expect(sharedActions.querySelector('button[aria-label="Summarize Tunnel POC"]')).toBeTruthy()
 expect(sharedActions.querySelector('button[aria-label="Fork Tunnel POC to my Mac"]')).toBeNull()

 // Owner, 12 Dec: pointing at a teammate's agent opens its card (line, Ask it to) beside the row.
 vi.useFakeTimers()
 try {
  await act(async()=>{sharedActions.dispatchEvent(new MouseEvent('mouseover',{bubbles:true}));vi.advanceTimersByTime(400)})
  const card=document.querySelector('[role="tooltip"] [data-testid="agent-card"]')
  expect(card?.textContent).toContain('Review shared changes')
  expect(card?.textContent).toContain('Check a patch')
 } finally { vi.useRealTimers() }
 const privateActions=host.querySelector('[aria-label="Actions for Perf audit"]')!
 expect(privateActions.querySelector('button[aria-label="Message Perf audit"]')).toBeNull()
 expect(privateActions.querySelector('button[aria-label="Summarize Perf audit"]')).toBeTruthy()

 // #5974: when viewing a teammate's filtered agent list, an active Pair row shows In chat instead of Join.
 await act(async()=>root.render(
  <WorkspaceContextCard>
   <TeamPanel scope="sidebar-actions-person" target={{project:'team-proj',connection:'srv-1'}} people={[{user_id:'u2',name:'Colleague',active:true,can_remove:false,you:false}]} selectedPerson="u2" agents={[{...pairedRow,person_id:'u2'}]} onAsk={ask}/>
  </WorkspaceContextCard>,
 ))
 const personActions=host.querySelector('[aria-label="Actions for Live debug"]')!
 expect(personActions.querySelector('[aria-label="In chat with Live debug"]')).toBeTruthy()
 expect(personActions.querySelector('button[aria-label="Join Live debug"]')).toBeNull()
})

it('shows coding icons and one-line icon actions, Join only when live',async()=>{
 const person={user_id:'u2',name:'Colleague',you:false,active:true,can_remove:false}
 const rows:TeamPanelAgent[]=[
  {id:'old-idle',can_message:true,name:'Old idle',person:'Colleague',person_id:'u2',mine:false,online:true,place:'mac',cli:'codex',last_message_at:'2026-12-14T10:00:00Z',address:'agent:peer/old',in_team:true,can_pair_write:true,can_fork:true},
  {id:'run-1',can_message:true,name:'Running one',person:'Colleague',person_id:'u2',mine:false,online:true,place:'mac',activity:'running',cli:'Claude Code',last_message_at:'2026-12-14T11:00:00Z',address:'agent:peer/run',in_team:true,can_pair_write:true,pair_active:true,can_fork:true},
  {id:'wait-1',can_message:true,name:'Waiting one',person:'Colleague',person_id:'u2',mine:false,online:true,place:'mac',activity:'waiting',engine:'codex',last_message_at:'2026-12-14T09:00:00Z',address:'agent:peer/wait',in_team:true,can_pair_write:true},
  {id:'recent-idle',can_message:true,name:'Recent idle',person:'Colleague',person_id:'u2',mine:false,online:true,place:'mac',cli:'claude',last_message_at:'2026-12-14T12:00:00Z',address:'agent:peer/recent',in_team:true,can_pair_write:true,can_fork:true},
 ]
 await act(async()=>root.render(
  <WorkspaceContextCard>
   <TeamPanel scope="sort-icons" target={{project:'team-proj',connection:'srv-1'}} people={[person]} selectedPerson="u2" agents={rows} onAsk={ask}/>
  </WorkspaceContextCard>,
 ))
 const open=(name:string)=>host.querySelector(`button[aria-label="Open Colleague's ${name}"]`)!
 expect(open('Waiting one').querySelector('[role="img"][aria-label="Codex"]')).toBeTruthy()
 expect(open('Running one').querySelector('[role="img"][aria-label="Claude Code"]')).toBeTruthy()

 const runActions=host.querySelector('[aria-label="Actions for Running one"]')!
 expect(runActions.className).toContain('flex-nowrap')
 expect(runActions.className).toContain('[&_button>span]:hidden')
 expect(runActions.querySelector('button[aria-label="Message Running one"]')?.getAttribute('title')).toMatch(/^Message —/)
 expect(runActions.querySelector('button[aria-label="Summarize Running one"]')?.getAttribute('title')).toMatch(/^Summarize —/)
 expect(runActions.querySelector('button[aria-label="Join Running one"]')?.getAttribute('title')).toMatch(/^Join —/)

 const sharedActions=host.querySelector('[aria-label="Actions for Recent idle"]')!
 expect(sharedActions.querySelector('button[aria-label="Join Recent idle"]')).toBeNull()
})

it('only links reachable peers with evidence from the open agent, once per peer (#7386)',async()=>{
 const overlap={kind:'file',files:['src/main.ts'],repo:'app',peer_id:'peer',peer_name:'Review',peer_owner:'Colleague',peer_owner_id:'person-1'}
 const draw=(rows:TeamPanelAgent[])=>act(async()=>root.render(<TeamPanel scope="related" agents={rows} overlaps={[overlap,overlap]} onAsk={ask}/>))
 await draw(agents)
 // Only the "Related to your work" list (your own agents are listed above it).
 const related=()=>[...host.querySelectorAll('h3')].find(h=>h.textContent==='Related to your work')?.parentElement
 const links=related()!.querySelectorAll('button')
 expect(links).toHaveLength(1)
 expect(links[0].textContent).toContain('main.ts')
 await act(async()=>links[0].click())
 expect(ask).toHaveBeenCalledWith(agents[1])
 await draw(agents.filter(a=>a.id!=='peer'))
 expect(related()).toBeUndefined()
})
