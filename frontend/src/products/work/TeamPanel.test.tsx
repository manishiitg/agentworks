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

// #8316: changing the roster used to redisplay every dismissed agent.
it('introduces only new accessible IDs across direct and Team sharing',async()=>{
 const first={...agents[1],id:'a',name:'First',shared:true}
 const second={...first,id:'b',name:'Second'}
 const direct={...first,id:'c',shared:false}
 const render=async(rows:TeamPanelAgent[])=>{
  await act(async()=>root.render(<TeamPanel scope="intro" agents={rows} onAsk={ask}/>))
  return host.querySelector('[role="note"]')
 }
 localStorage.setItem('team-meet-shared:intro','First\nSecond')
 try {
  expect(await render([second,first])).toBeNull()
  expect(await render([first])).toBeNull()
  const card=await render([second,direct,direct,{...first,id:'denied',can_message:false}])
  expect(card?.querySelectorAll('li')).toHaveLength(1)
  expect(card?.textContent).toContain('First')
  await click('Got it')
  await act(async()=>root.render(null))
  expect(await render([{...direct,shared:true,name:'Renamed'},first,second])).toBeNull()
 } finally {
  localStorage.removeItem('team-meet-shared:intro')
  localStorage.removeItem('team-intro:intro')
 }
})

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
 await click('People (2)')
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

// #8487: the roster stays visible, but only chats the server says we can read can supply a catch-up.
it('hides personal catch-up for empty, private and ask-only rows and after pairing is revoked',async()=>{
 const catchUp=vi.fn()
 const people=[{user_id:'person-1',name:'Colleague',you:false,active:true,can_remove:false}]
 const draw=(rows:TeamPanelAgent[])=>act(async()=>root.render(
  <TeamPanel scope="catch-up" people={people} agents={rows} onAsk={ask} onCatchUp={catchUp}/>
 ))
 const button=()=>host.querySelector<HTMLButtonElement>('[aria-label="Catch me up on Colleague"]')
 await draw([])
 await click('People (1)')
 expect(host.querySelector('[data-id="person-1"]')).not.toBeNull()
 expect(button()).toBeNull()
 const askOnly={...agents[1],shared:true,chat_readable:false}
 await draw([askOnly,{...agents[2],shared:false,can_message:false}])
 expect(button()).toBeNull()
 const paired={...agents[2],chat_invited:true,chat_readable:true,shared:false,online:false}
 await draw([paired])
 await act(async()=>{button()!.click()})
 expect(catchUp).toHaveBeenCalledWith(['person-1'])
 await draw([askOnly])
 expect(button()).toBeNull()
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
 await click('People (2)')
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

// Owner, 15 Dec 12:29: a teammate's agent row is one action (the row); no ••• with Message/Summarize/Join, and no
// Paired tag (the left menu shows pairs). Pointing at it still opens its card (owner, 12 Dec).
it('teammate rows have no extra actions or Paired tag, and open their card on hover',async()=>{
 const sharedRow:TeamPanelAgent={...agents[1],id:'shared-1',name:'Tunnel POC',person:'Colleague',address:'agent:peer/shared-1',in_team:true,can_message:true,shared:true,audience:'chosen',chat_invited:true}
 // #8329: both chats are paired, but only one is also shared for Team asks.
 const pairOnly={...sharedRow,person_id:'u2',id:'pair-only',name:'Paired chat',shared:false}
 await act(async()=>root.render(
  <WorkspaceContextCard>
   <TeamPanel scope="sidebar-actions" target={{project:'team-proj',connection:'srv-1'}} people={[{user_id:'u2',name:'Colleague',active:true,can_remove:false,you:false}]} selectedPerson="u2" agents={[{...sharedRow,person_id:'u2'},pairOnly]} onAsk={ask}/>
  </WorkspaceContextCard>,
 ))
 expect([...host.querySelectorAll(`[data-testid="${TID.TEAM_AGENT}"]`)].map(row=>row.getAttribute('data-id'))).toEqual(['shared-1'])
 const row=host.querySelector<HTMLElement>(`button[aria-label="Open Colleague's Tunnel POC"]`)!
 expect(host.querySelector('summary[aria-label="More options for Tunnel POC"]')).toBeNull()
 expect(row.textContent).not.toContain('Paired')
 expect(row.textContent).toContain('Open')
 expect(row.textContent).not.toContain('Ask')
 vi.useFakeTimers()
 try {
  await act(async()=>{row.dispatchEvent(new MouseEvent('mouseover',{bubbles:true}));vi.advanceTimersByTime(400)})
  const card=document.querySelector('[role="tooltip"] [data-testid="agent-card"]')
  expect(card?.textContent).toContain('Review shared changes')
 } finally { vi.useRealTimers() }
})

it('shows coding icons on teammate rows',async()=>{
 const person={user_id:'u2',name:'Colleague',you:false,active:true,can_remove:false}
 const rows:TeamPanelAgent[]=[
  {id:'old-idle',can_message:true,shared:true,name:'Old idle',person:'Colleague',person_id:'u2',mine:false,online:true,place:'mac',cli:'codex',last_message_at:'2026-12-14T10:00:00Z',address:'agent:peer/old',in_team:true,can_pair_write:true,can_fork:true},
  {id:'run-1',can_message:true,shared:true,name:'Running one',person:'Colleague',person_id:'u2',mine:false,online:true,place:'mac',activity:'running',cli:'Claude Code',last_message_at:'2026-12-14T11:00:00Z',address:'agent:peer/run',in_team:true,can_pair_write:true,pair_active:true,can_fork:true},
  {id:'wait-1',can_message:true,shared:true,name:'Waiting one',person:'Colleague',person_id:'u2',mine:false,online:true,place:'mac',activity:'waiting',engine:'codex',last_message_at:'2026-12-14T09:00:00Z',address:'agent:peer/wait',in_team:true,can_pair_write:true},
  {id:'recent-idle',can_message:true,shared:true,name:'Recent idle',person:'Colleague',person_id:'u2',mine:false,online:true,place:'mac',cli:'claude',last_message_at:'2026-12-14T12:00:00Z',address:'agent:peer/recent',in_team:true,can_pair_write:true,can_fork:true},
 ]
 await act(async()=>root.render(
  <WorkspaceContextCard>
   <TeamPanel scope="sort-icons" target={{project:'team-proj',connection:'srv-1'}} people={[person]} selectedPerson="u2" agents={rows} onAsk={ask}/>
  </WorkspaceContextCard>,
 ))
 const open=(name:string)=>host.querySelector(`button[aria-label="Open Colleague's ${name}"]`)!
 expect(open('Waiting one').querySelector('[role="img"][aria-label="Codex"]')).toBeTruthy()
 expect(open('Running one').querySelector('[role="img"][aria-label="Claude Code"]')).toBeTruthy()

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

// #8587: the summary counts actual faces, not three slots; search and selected rows survive presence updates.
it('starts collapsed, shows recent online faces, and opens a searchable roster independently of project tools',async()=>{
 const people=Array.from({length:8},(_,i)=>({user_id:String(i),name:'Member '+i,you:false,active:true,can_remove:false,
  today_at:'2026-01-01T10:0'+i+':00Z',presence:{online:i===1||i===3,line:'',tone:'on' as const}}))
 const draw=(selectedPerson?:string)=>act(async()=>root.render(<TeamPanel scope="large" agents={[]} people={people} selectedPerson={selectedPerson} onAsk={ask} files={<div>Team files</div>}/>))
 const ids=()=>[...host.querySelectorAll('[data-testid="'+TID.TEAM_MEMBER+'"]')].map(r=>r.getAttribute('data-id'))
 const toggle=()=>host.querySelector<HTMLButtonElement>('button[aria-label="People (8)"]')!
 await draw()
 expect(ids()).toEqual([])
 expect(toggle().getAttribute('aria-expanded')).toBe('false')
 expect(toggle().textContent).toContain('+6')
 expect([...toggle().querySelectorAll('[title]')].map(el=>el.getAttribute('title'))).toEqual(['Member 3 · Online','Member 1 · Online'])
 expect(host.textContent).toContain('Team files')
 await click('People (8)')
 expect(ids()).toHaveLength(8)
 expect(ids().slice(0,3)).toEqual(['3','1','7'])
 const input=host.querySelector<HTMLInputElement>('input[type=search]')!
 await act(async()=>{Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,'value')!.set!.call(input,'Member 5');input.dispatchEvent(new Event('input',{bubbles:true}))})
 expect(ids()).toEqual(['5'])
 await click('People (8)')
 expect(ids()).toEqual([])
 expect(host.querySelector('input[type=search]')).toBeNull()
 await draw('0')
 expect(ids()).toHaveLength(8)
 expect(host.querySelector('[data-id="0"]')?.getAttribute('aria-expanded')).toBe('true')
})

// #8609: each People row shows Owner / Co-owner / Member alongside any inherited Team name, and the People
// heading still identifies the owner and viewer's own role even when the self row is hidden.
it('shows Owner, Co-owner, Member with Team source, and viewer role when self row is hidden (#8609)',async()=>{
 const row=(id:string)=>host.querySelector(`[aria-label="Team people"] [data-id="${id}"]`)
 const heading=(count:number)=>host.querySelector<HTMLButtonElement>(`button[aria-label="People (${count})"]`)!

 // 1. Owner viewing their own project: self row hidden, heading shows Owner · You, rows show roles + Team source.
 const ownerView=[
  {user_id:'owner-1',name:'Jordan',owner:true,you:true,role:'owner' as const},
  {user_id:'co-1',name:'Sam',role:'co_owner' as const},
  {user_id:'direct-1',name:'Alex',role:'member' as const},
  {user_id:'inherited-1',name:'Taylor',role:'member' as const,via_team:'team-1',via_teams:['Engineering']},
 ]
 await act(async()=>root.render(<TeamPanel scope="roles-owner" agents={[]} onAsk={ask}
  list={{people:ownerView,teams:[{team_id:'team-1',name:'Engineering',owner:'',people:1,company:true}],menu:()=>null,teamMenu:()=>null,footer:null,companyTeams:true}}/>))
 expect(heading(3).textContent).toContain('Owner · You')
 await click('People (3)')
 expect(row('owner-1')).toBeNull()
 expect(row('co-1')?.textContent).toContain('Co-owner')
 expect(row('direct-1')?.textContent).toContain('Member')
 expect(row('direct-1')?.textContent).not.toContain('Engineering')
 expect(row('inherited-1')?.textContent).toContain('Member · Engineering')

 // 2. Owner viewing solo project (0 teammates): heading still shows Owner · You.
 await act(async()=>root.render(<TeamPanel scope="roles-solo" agents={[]} onAsk={ask}
  list={{people:[ownerView[0]],teams:[],menu:()=>null,teamMenu:()=>null,footer:null,companyTeams:true}}/>))
 expect(heading(0).textContent).toContain('Owner · You')

 // 3. Co-owner viewing the project: heading shows Co-owner · You and Owner row shows Owner.
 const coOwnerView=[
  {user_id:'owner-1',name:'Jordan',owner:true,you:false,role:'owner' as const},
  {user_id:'co-1',name:'Sam',you:true,role:'co_owner' as const},
  {user_id:'direct-1',name:'Alex',role:'member' as const},
 ]
 await act(async()=>root.render(<TeamPanel scope="roles-co" agents={[]} onAsk={ask}
  list={{people:coOwnerView,teams:[],menu:()=>null,teamMenu:()=>null,footer:null,companyTeams:true}}/>))
 expect(heading(2).textContent).toContain('Co-owner · You')
 await click('People (2)')
 expect(row('co-1')).toBeNull()
 expect(row('owner-1')?.textContent).toContain('Owner')
 expect(row('direct-1')?.textContent).toContain('Member')

 // 4. Inherited Member viewing the project: heading shows Member · You with team hint, Owner row shows Owner.
 const memberView=[
  {user_id:'owner-1',name:'Jordan',owner:true,you:false,role:'owner' as const},
  {user_id:'inherited-1',name:'Taylor',you:true,role:'member' as const,via_team:'team-1',via_teams:['Engineering']},
 ]
 await act(async()=>root.render(<TeamPanel scope="roles-member" agents={[]} onAsk={ask}
  list={{people:memberView,teams:[],menu:()=>null,teamMenu:()=>null,footer:null,companyTeams:true}}/>))
 expect(heading(1).textContent).toContain('Member · You')
 expect(heading(1).querySelector('[title]')?.getAttribute('title')).toContain('Engineering')
 await click('People (1)')
 expect(row('inherited-1')).toBeNull()
 expect(row('owner-1')?.textContent).toContain('Owner')
})
