// @vitest-environment happy-dom
import React, {act} from 'react'
import {createRoot} from 'react-dom/client'
import {afterEach,expect,it,vi} from 'vitest'
import {TeamPanel,type TeamPanelAgent,type TeamPanelView} from './TeamPanel'
import {WorkspaceContextCard} from '../../components/workspace/WorkspaceContextCard'
Object.assign(globalThis,{IS_REACT_ACT_ENVIRONMENT:true})
const host=document.createElement('div');document.body.append(host);const root=createRoot(host)
const ask=vi.fn(),navigate=vi.fn()
const agents:TeamPanelAgent[]=[
 {id:'own',name:'My private work',person:'You',mine:true,online:true,place:'mac',activity:'running'},
 {id:'peer',shared:true,name:'Review',purpose:'Review shared changes',examples:['Check a patch','Explain a failure'],person:'Colleague',person_id:'person-1',mine:false,online:true,place:'mac',activity:'running',typing:true,last_message:'Checking the layout',cli:'Claude',client_build:'helper-build',update_needed:true,model_id:'server-model'},
 {id:'wait',shared:true,name:'Measurements',person:'Colleague',person_id:'person-1',mine:false,online:true,place:'mac',activity:'waiting',engine:'codex',last_message:'Shared doing line'},
 {id:'idle',shared:true,name:'Idle agent',person:'Idle person',mine:false,online:true,place:'mac'},
 {id:'offline',shared:true,name:'Offline agent',person:'Away person',mine:false,online:false,place:'mac'},
]
const shared=[{key:'own',name:'My shared helper'}]
async function render(view:TeamPanelView='live',rows=agents,scope='server:person:crew') {
 await act(async()=>root.render(<WorkspaceContextCard><TeamPanel scope={scope} agents={rows} view={view} onNavigate={navigate} onAsk={ask} shared={shared}/></WorkspaceContextCard>))
}
const click=async(text:string)=>{const button=[...host.querySelectorAll('button')].find(row=>row.textContent?.trim()===text||row.getAttribute('aria-label')?.includes(text)||row.textContent?.trim().startsWith(text));expect(button).toBeTruthy();await act(async()=>button!.click())}
afterEach(async()=>{await act(async()=>root.render(null));vi.clearAllMocks()})

// #7380: person counts match the list one click in, excluding helpers.
it('keeps agents behind the person row and excludes helpers from the count',async()=>{
 const select=vi.fn()
 const people=[
  {user_id:'me',name:'My own face',you:true,active:true,can_remove:false},
  {user_id:'person-1',name:'Colleague',you:false,active:true,can_remove:false,doing:'Part refunds',presence:{online:true,line:'Mac is on',tone:'on' as const}},
  {user_id:'person-2',name:'Alex',you:false,active:true,can_remove:false,presence:{online:false,line:'Mac is off',tone:'away' as const}},
  {user_id:'person-3',name:'Pending',note:'invited' as const,you:false,active:false,can_remove:false},
 ]
 const rows=[...agents,{...agents[1],id:'helper',name:'Small helper',worker:true}]
 const draw=(selected?:string)=>act(async()=>root.render(<TeamPanel scope="person" agents={rows} people={people} selectedPerson={selected} onPersonSelect={select} onNavigate={navigate} onAsk={ask}/>))
 await draw()
 const list=host.querySelector('[aria-label="Team people"]')!
 expect([...list.querySelectorAll('button')].map(row=>row.getAttribute('aria-label'))).toEqual(["Show Colleague's agents","Show Alex's agents"])
 expect(list.textContent).toContain('2 agents')
 expect(list.textContent).not.toContain('Review shared changes')
 expect(list.querySelectorAll('[aria-label="Mac online"]')).toHaveLength(1)
 expect(list.textContent).toContain('0 agents');expect(host.textContent).not.toContain('Small helper')
 await act(async()=>list.querySelector('button')!.click());expect(select).toHaveBeenCalledWith('person-1')
 await draw('person-1')
 const view=host.querySelector('[aria-label="Colleague\'s agents"]')!
 expect(view.textContent).toContain('Review');expect(view.textContent).not.toContain('Small helper')
 const hover=view.querySelector('[aria-label="Open Colleague\'s Review"]')?.getAttribute('title')
 expect(hover).toContain('Explain a failure');expect(hover).toContain('Update needed')
 expect(view.querySelector('[aria-label="Open Colleague\'s Measurements"]')?.getAttribute('title')).toContain('Shared doing line')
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
 const draw=(companyTeams:boolean)=>act(async()=>root.render(<TeamPanel inline scope="person" agents={[]} onNavigate={navigate} onAsk={ask}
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

it('opens searchable agent details through right-panel navigation, with status and the same admitted ask row',async()=>{
 await render('agents')
 expect(host.querySelector('[aria-label="Team people"]')).toBeNull()
 expect(host.textContent).toContain('Idle agent')
 expect(host.textContent).toContain('Offline agent')
 const input=host.querySelector('input')!
 await act(async()=>{Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,'value')!.set!.call(input,'colleague');input.dispatchEvent(new Event('input',{bubbles:true}))})
 expect(host.textContent).not.toContain('Idle agent')
 expect(host.textContent).toContain('server-model')
 expect(host.querySelector('[aria-label="Open Colleague\'s Review"]')?.getAttribute('title')).toContain('Review shared changes')
 await click('Measurements');expect(ask).toHaveBeenCalledWith(agents[2])
 await click('Team');expect(navigate).toHaveBeenLastCalledWith('live')
 await render('agents',agents,'server:other-person:crew');expect(input.value).toBe('')
})

it('opens Shared by you as a separate right-panel view, never an inline disclosure',async()=>{
 await render('shared');expect(host.textContent).toContain('My shared helper');expect(host.textContent).toContain('Whole team')
})

it('gives empty live sections no space and keeps a 35-row detail list in the panel scroll body',async()=>{
 await act(async()=>root.render(<TeamPanel scope="empty" agents={[]} onAsk={ask} onNavigate={navigate}/>))
 expect(host.querySelector('[aria-label="Team people"]')).toBeNull()
 expect(host.textContent).not.toContain('No teammates working now')
 expect(host.textContent).not.toContain('Shared by you')
 const rows:TeamPanelAgent[]=Array.from({length:35},(_,i)=>({...agents[1],id:`agent-${i}`,name:`Helper ${i}`}))
 await render('agents',rows)
 const list=host.querySelector('[aria-label="All Team agents"]')!
 expect(list.querySelectorAll('button')).toHaveLength(35)
 expect(host.querySelector('.workspace-menu-scroll')?.contains(list)).toBe(true)
 await act(async()=>(list.querySelectorAll('button')[34] as HTMLButtonElement).click())
 expect(ask).toHaveBeenCalledWith(rows[34])
})

// #3194: the offline line is the server's (Away first, then how long and the asker's choice); asking keeps the identity.
it('shows the server offline line without changing the ask identity',async()=>{
 const peer={...agents[4],offline_line:'Offline for 25 minutes'}
 await render('agents',[peer])
 expect(host.textContent).toContain('Offline for 25 minutes')
 await click('Offline agent');expect(ask).toHaveBeenLastCalledWith(peer)
})

// #2801: selecting a current person is a local view, never a new audience or direct Send.
it('shows a selected person in place, working first and idle dimmed, and clears across scope or removal',async()=>{
 const selected={user_id:'person-1',name:'Colleague',you:false,active:true,can_remove:false}
 // #8179: only their Shared agents are listed; a Team agent (an auto-joined chat here) is not.
 const rows=[{...agents[3],person:'Colleague',person_id:'person-1'}, {...agents[1],name:'worktracker'}, {...agents[1],id:'auto',name:'claude-auto-joined',shared:false}]
 const select=vi.fn()
 await act(async()=>root.render(<TeamPanel scope="one" people={[selected]} selectedPerson="person-1" onPersonSelect={select} agents={rows} onAsk={ask} onNavigate={navigate}/>))
 const list=host.querySelector('[aria-label="Colleague\'s agents"]')!
 const buttons=list.querySelectorAll('button[aria-label^="Open"]')
 expect(buttons[0].textContent).toContain('worktracker')
 expect(buttons[0].querySelector('.font-medium')?.classList.contains('flex-1')).toBe(true)
 expect(buttons[1].classList.contains('opacity-65')).toBe(true)
 expect(list.querySelector('input[type=search]')).toBeTruthy()
 expect(list.querySelectorAll('button')).toHaveLength(3) // Back and two compact rows; an agent row opens its chat or ask.
 expect(list.textContent).not.toContain('claude-auto-joined')
 expect(list.textContent).not.toContain('To talk to')
 await act(async()=>root.render(<TeamPanel scope="one" people={[selected]} selectedPerson="person-1" onPersonSelect={select} agents={[]} onAsk={ask} onNavigate={navigate}/>))
 expect(host.textContent).toContain("Colleague hasn't shared an agent yet.")
 expect(host.querySelector('button[aria-label^="Open"]')).toBeNull()
 await click('Back to people');expect(select).toHaveBeenCalledWith(undefined)
 await act(async()=>root.render(<TeamPanel scope="new-account" people={[]} selectedPerson="person-1" agents={[]} onAsk={ask} onNavigate={navigate}/>))
 expect(host.textContent).not.toContain('Colleague')
 expect(host.querySelector('[aria-label="Team people"]')).toBeNull()
})

// #4806, #4809 & #4929: an online project is a row like a teammate, with its agents one click in.
it('lists an online project and opens an online project view like a teammate',async()=>{
 const openProject=vi.fn(),select=vi.fn()
 const online=[{id:'project:proj-online',project_id:'proj-online',name:'design-ops online',line:'Online 24/7 on the server'}]
 const rows:TeamPanelAgent[]=[
  {...agents[1],id:'agent-only',name:'perf-monitor',purpose:'Monitors build and server speed',last_message:''},
  {...agents[1],id:'agent-2',name:'release-bot',purpose:'Tracks releases',last_message:'Checking release build'},
  {id:'online-idle',name:'docs-helper',person:'Project: design-ops online',person_id:'project:proj-online/maker',online_project:'proj-online',mine:false,online:true,place:'server',purpose:'Maintains docs',cli:'Claude Code'},
  {id:'online-run',name:'sync-worker',person:'Project: design-ops online',person_id:'project:proj-online/maker',online_project:'proj-online',mine:false,online:true,place:'server',purpose:'Keeps sync running',activity:'running',last_message:'Running check',cli:'Claude Code'},
  {id:'online-own-shared',name:'my-online-bot',person:'Project: design-ops online',person_id:'project:proj-online/me',online_project:'proj-online',mine:true,in_team:true,online:true,place:'server',purpose:'Shared online helper',cli:'Claude Code'},
  {id:'online-own-private',name:'my-private-bot',person:'Project: design-ops online',person_id:'project:proj-online/me',online_project:'proj-online',mine:true,in_team:false,online:true,place:'server',purpose:'Private draft',cli:'Claude Code'},
 ]
 await act(async()=>root.render(<TeamPanel scope="calm" agents={rows} onlineProjects={online} onOpenProject={openProject} onPersonSelect={select} onAsk={ask} onNavigate={navigate}/>))
 // Only the project row is visible before selection.
 expect(host.querySelector('[aria-label="Team people"]')).toBeNull()
 expect(host.querySelector('[aria-label="Always-on agents in design-ops online"] button[aria-label^="Open"]')).toBeNull()
 await click('Show always-on agents in design-ops online');expect(select).toHaveBeenCalledWith('project:proj-online')

 // Selecting the online project from the header globe shows Working first, then Idle, plus Open ↗ and back.
 await act(async()=>root.render(
  <TeamPanel
   scope="calm"
   agents={rows}
   onlineProjects={online}
   selectedPerson="project:proj-online"
   onOpenProject={openProject}
   onPersonSelect={select}
   onAsk={ask}
   onNavigate={navigate}
  />
 ))
 const list=host.querySelector('[aria-label="Always-on agents in design-ops online"]')!
 const projectBtns=list.querySelectorAll('button[aria-label^="Open"]')
 // Includes all of your own online-project agents (#6057); Private ones are tagged, since they left the left menu (owner, 9 Dec; #8179).
 expect(projectBtns).toHaveLength(4)
 expect(projectBtns[0].textContent).toContain('sync-worker')
 expect(projectBtns[1].textContent).toContain('docs-helper')
 expect(projectBtns[2].textContent).toContain('my-online-bot')
 expect(projectBtns[2].textContent).not.toContain('Private')
 expect(projectBtns[3].textContent).toContain('my-private-bot')
 expect(projectBtns[3].textContent).toContain('Private')
 expect(projectBtns[1].classList.contains('opacity-65')).toBe(true)
 expect(list.querySelector('input[type=search]')).toBeTruthy()
 await click('Open ↗');expect(openProject).toHaveBeenCalledWith('project:proj-online')
 await click('Back to people');expect(select).toHaveBeenCalledWith(undefined)
})

// #5930, #8179: Summarize on every readable agent, Message only when the server says it can be messaged (Shared), Join
// only on a live Pair; no Fork on teammates' rows (Hand off is on your own agents).
it('renders Summarize, Message and Join on teammate rows from the server flags (#8179)',async()=>{
 const sharedRow:TeamPanelAgent={...agents[1],id:'shared-1',name:'Tunnel POC',person:'Colleague',address:'agent:peer/shared-1',in_team:true,can_message:true,can_fork:true}
 // A Team agent (not Shared) is read: Summarize only.
 const privateRow:TeamPanelAgent={...agents[1],id:'priv-1',name:'Perf audit',person:'Colleague',address:'agent:peer/priv-1',in_team:true,purpose:'',can_fork:false}
 const pairedRow:TeamPanelAgent={...agents[1],id:'paired-1',name:'Live debug',person:'Colleague',address:'agent:peer/paired-1',in_team:true,can_pair_write:true,in_chat:true,can_fork:true}
 await act(async()=>root.render(
  <WorkspaceContextCard>
   <TeamPanel scope="sidebar-actions" target={{project:'team-proj',connection:'srv-1'}} people={[{user_id:'u2',name:'Colleague',active:true,can_remove:false,you:false}]} selectedPerson="u2" agents={[sharedRow,privateRow,pairedRow].map(row=>({...row,person_id:'u2'}))} view="live" onNavigate={navigate} onAsk={ask}/>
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
   <TeamPanel scope="sidebar-actions-person" target={{project:'team-proj',connection:'srv-1'}} people={[{user_id:'u2',name:'Colleague',active:true,can_remove:false,you:false}]} selectedPerson="u2" agents={[{...pairedRow,person_id:'u2'}]} view="live" onNavigate={navigate} onAsk={ask}/>
  </WorkspaceContextCard>,
 ))
 const personActions=host.querySelector('[aria-label="Actions for Live debug"]')!
 expect(personActions.querySelector('[aria-label="In chat with Live debug"]')).toBeTruthy()
 expect(personActions.querySelector('button[aria-label="Join Live debug"]')).toBeNull()
})

it('sorts waiting/working then recent agents, shows coding icons, and renders one-line icon actions only showing Join when live',async()=>{
 const person={user_id:'u2',name:'Colleague',you:false,active:true,can_remove:false}
 const rows:TeamPanelAgent[]=[
  {id:'old-idle',shared:true,name:'Old idle',person:'Colleague',person_id:'u2',mine:false,online:true,place:'mac',cli:'codex',last_message_at:'2026-12-14T10:00:00Z',address:'agent:peer/old',in_team:true,can_pair_write:true,can_fork:true},
  {id:'run-1',shared:true,name:'Running one',person:'Colleague',person_id:'u2',mine:false,online:true,place:'mac',activity:'running',cli:'Claude Code',last_message_at:'2026-12-14T11:00:00Z',address:'agent:peer/run',in_team:true,can_message:true,can_pair_write:true,pair_active:true,can_fork:true},
  {id:'wait-1',shared:true,name:'Waiting one',person:'Colleague',person_id:'u2',mine:false,online:true,place:'mac',activity:'waiting',engine:'codex',last_message_at:'2026-12-14T09:00:00Z',address:'agent:peer/wait',in_team:true,can_pair_write:true},
  {id:'recent-idle',shared:true,name:'Recent idle',person:'Colleague',person_id:'u2',mine:false,online:true,place:'mac',cli:'claude',last_message_at:'2026-12-14T12:00:00Z',address:'agent:peer/recent',in_team:true,can_pair_write:true,can_fork:true},
 ]
 await act(async()=>root.render(
  <WorkspaceContextCard>
   <TeamPanel scope="sort-icons" target={{project:'team-proj',connection:'srv-1'}} people={[person]} selectedPerson="u2" agents={rows} view="live" onNavigate={navigate} onAsk={ask}/>
  </WorkspaceContextCard>,
 ))
 const list=host.querySelector('[aria-label="Colleague\'s agents"]')!
 const openButtons=[...list.querySelectorAll('button[aria-label^="Open "]')]
 expect(openButtons.map(b=>b.getAttribute('aria-label'))).toEqual([
  "Open Colleague's Waiting one",
  "Open Colleague's Running one",
  "Open Colleague's Recent idle",
  "Open Colleague's Old idle",
 ])
 expect(openButtons[0].querySelector('[role="img"][aria-label="Codex"]')).toBeTruthy()
 expect(openButtons[1].querySelector('[role="img"][aria-label="Claude Code"]')).toBeTruthy()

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
 const draw=(rows:TeamPanelAgent[])=>act(async()=>root.render(<TeamPanel scope="related" agents={rows} overlaps={[overlap,overlap]} onAsk={ask} onNavigate={navigate}/>))
 await draw(agents)
 const links=host.querySelectorAll('button')
 expect(links).toHaveLength(1)
 expect(links[0].textContent).toContain('main.ts')
 await act(async()=>links[0].click())
 expect(ask).toHaveBeenCalledWith(agents[1])
 await draw(agents.filter(a=>a.id!=='peer'))
 expect(host.querySelector('button')).toBeNull()
})
