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
 {id:'peer',name:'Review',purpose:'Review shared changes',examples:['Check a patch','Explain a failure'],person:'Colleague',person_id:'person-1',mine:false,online:true,place:'mac',activity:'running',typing:true,last_message:'Checking the layout',cli:'Claude',client_build:'helper-build',update_needed:true,model_id:'server-model'},
 {id:'wait',name:'Measurements',person:'Colleague',person_id:'person-1',mine:false,online:true,place:'mac',activity:'waiting',engine:'codex',last_message:'Shared doing line'},
 {id:'idle',name:'Idle agent',person:'Idle person',mine:false,online:true,place:'mac'},
 {id:'offline',name:'Offline agent',person:'Away person',mine:false,online:false,place:'mac'},
]
const shared=[{key:'own',name:'My shared helper'}]
async function render(view:TeamPanelView='live',rows=agents,scope='server:person:crew') {
 await act(async()=>root.render(<WorkspaceContextCard><TeamPanel scope={scope} agents={rows} view={view} onNavigate={navigate} onAsk={ask} shared={shared}/></WorkspaceContextCard>))
}
const click=async(text:string)=>{const button=[...host.querySelectorAll('button')].find(row=>row.textContent?.trim()===text||row.getAttribute('aria-label')?.includes(text)||row.textContent?.trim().startsWith(text));expect(button).toBeTruthy();await act(async()=>button!.click())}
afterEach(async()=>{await act(async()=>root.render(null));vi.clearAllMocks()})

it('shows admitted working people only, does not pin idle agents, and replaces live lines without inventing targets',async()=>{
 await render()
 const panel=host.querySelector('[aria-label="Team live panel"]')!
 expect(panel.querySelector('[aria-label="Working now"]')?.querySelectorAll('button')).toHaveLength(2)
 expect(panel.querySelector('[role="group"][aria-label="Colleague"]')).toBeNull()
 const group=panel.querySelector('[aria-label="Working now"]')!
 expect(group.querySelectorAll('button')).toHaveLength(2)
 expect(group.querySelector('[data-theme-agent-state]')).toBeNull()
 expect(group.querySelector('[role="img"][aria-label="Claude Code"] img')?.getAttribute('src')).toBe('/provider-icons/claude.ico')
 expect(group.querySelector('[role="img"][aria-label="Codex"] img')?.getAttribute('src')).toBe('/provider-icons/codex.png')
 expect(group.querySelector('[role="img"][aria-label="running"]')).toBeTruthy()
 expect(group.querySelector('[role="img"][aria-label="waiting"]')).toBeTruthy()
 // A waiting row keeps its "waiting for <person>" line (owner, 1 Dec); program and running stay icons.
 expect(group.textContent).not.toMatch(/Claude|codex|running/)
 for(const row of group.querySelectorAll('button')) {
  expect(row.classList.contains('w-full')).toBe(true)
  expect(row.classList.contains('pl-6')).toBe(false)
  expect(row.querySelector('.animate-spin')).toBeNull()
 }
 expect(group.textContent).not.toContain('typing…')
 expect(panel.querySelector('[aria-label="Open Colleague\'s Review"]')?.getAttribute('title')).toContain('Update needed')
 expect(panel.textContent).not.toContain('helper-build')
 expect(panel.querySelector('[aria-label="Open Colleague\'s Review"]')?.getAttribute('title')).toContain('AgentWorks helper-build')
 const hover=panel.querySelector('[aria-label="Open Colleague\'s Review"]')?.getAttribute('title')
 expect(hover).toContain('Review shared changes');expect(hover).toContain('Check a patch');expect(hover).toContain('Explain a failure')
 // The last message sits in the row's tooltip, not on the row (owner, 1 Dec).
 expect(host.querySelector('[aria-label="Open Colleague\'s Measurements"]')?.getAttribute('title')).toContain('Shared doing line')
 expect(panel.textContent).not.toContain('Idle person')
 expect(panel.textContent).not.toContain('Away person')
 expect(panel.textContent).not.toContain('My private work')
 await click('Review');expect(ask).toHaveBeenCalledWith(agents[1])
 await render('live',agents.map(row=>row.id==='peer'?{...row,typing:false,last_message:'Layout ready'}:row))
 const updated=host.querySelector('[aria-label="Open Colleague\'s Review"]')?.getAttribute('title')
 expect(updated).not.toContain('Checking the layout')
 expect(updated).toContain('Layout ready')
 // Both short server CLI labels and engine IDs use the existing logo assets.
 for(const [cli,icon] of [['cursor-cli','cursor.svg'],['Muse','muse.ico'],['agy','antigravity.svg']]) {
  await render('live',[{...agents[1],cli}])
  expect(host.querySelector('[aria-label="Working now"] button img')?.getAttribute('src')).toBe(`/provider-icons/${icon}`)
 }
 await render('live',[{...agents[1],cli:'Other program'}])
 expect(host.querySelector('[role="img"][aria-label="Other program"] svg')).toBeTruthy()
 expect(host.textContent).not.toContain('Other program')
 await act(async()=>root.render(<TeamPanel scope="person" agents={agents} people={[{user_id:'person-1',name:'Colleague',you:false,active:true,can_remove:false}]} selectedPerson="person-1" onNavigate={navigate} onAsk={ask}/>))
 expect(host.querySelector('[aria-label="Colleague\'s agents"] button[title]')?.getAttribute('title')).toContain('Explain a failure')
})

it('opens searchable agent details through right-panel navigation, with status and the same admitted ask row',async()=>{
 await render('agents')
 expect(host.querySelector('[aria-label="Working now"]')).toBeNull()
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
 expect(host.querySelector('[aria-label="Working now"]')).toBeNull()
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

// The compact panel groups working agents by person without repeating avatars on each row.
it('groups working agents by person and keeps marks without a replacement chips row',async()=>{
 await render('live',[agents[0],{...agents[1],person:'Alex'},{...agents[2],person:'Blair',person_id:'person-2'}])
 const working=host.querySelector('[aria-label="Working now"]')!
 const rows=working.querySelectorAll('button')
 expect(rows).toHaveLength(2)
 expect(working.querySelector('[title="Alex"] [aria-hidden="true"]')?.textContent).toBe('A')
 expect(working.querySelector('[title="Blair"] [aria-hidden="true"]')?.textContent).toBe('B')
 expect(rows[0].querySelector('[title="Alex"]')).toBeNull()
 expect(rows[0].querySelector('[role="img"][aria-label="running"]')).toBeTruthy();expect(rows[1].querySelector('[role="img"][aria-label="waiting"]')).toBeTruthy()
 expect(working.querySelector('[data-theme-agent-state]')).toBeNull()
 expect(host.querySelector('nav[aria-label="Team details"]')).toBeNull()
 await render('live',[agents[0],agents[3]])
 expect(host.querySelector('[aria-label="Working now"]')).toBeNull()
 expect(host.textContent).not.toContain('No teammates working now')
 expect(host.textContent).not.toContain('My private work')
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
 const rows=[{...agents[3],person:'Colleague',person_id:'person-1'}, {...agents[1],name:'worktracker'}]
 const select=vi.fn()
 await act(async()=>root.render(<TeamPanel scope="one" people={[selected]} selectedPerson="person-1" onPersonSelect={select} agents={rows} onAsk={ask} onNavigate={navigate}/>))
 const list=host.querySelector('[aria-label="Colleague\'s agents"]')!
 const buttons=list.querySelectorAll('button[aria-label^="Open"]')
 expect(buttons[0].textContent).toContain('worktracker')
 expect(buttons[0].querySelector('.font-medium')?.classList.contains('flex-1')).toBe(true)
 expect(buttons[1].classList.contains('opacity-65')).toBe(true)
 expect(list.textContent).toContain('Idle')
 expect(list.querySelectorAll('button')).toHaveLength(3) // Back and two compact rows; an agent row opens its chat or ask.
 expect(buttons[0].querySelector('[role="img"][aria-label="Claude Code"]')).not.toBeNull()
 // An agent with no known coding program shows no program icon (CodingCliIcon renders nothing).
 expect(buttons[1].querySelector('[role="img"][aria-label="terminal"]')).toBeNull()
 expect(list.textContent).not.toContain('To talk to')
 await act(async()=>root.render(<TeamPanel scope="one" people={[selected]} selectedPerson="person-1" onPersonSelect={select} agents={[]} onAsk={ask} onNavigate={navigate}/>))
 expect(host.textContent).toContain("Colleague hasn't added an agent to this Team yet.")
 expect(host.querySelector('button[aria-label^="Open"]')).toBeNull()
 await click('Back to working agents');expect(select).toHaveBeenCalledWith(undefined)
 await act(async()=>root.render(<TeamPanel scope="new-account" people={[]} selectedPerson="person-1" agents={[]} onAsk={ask} onNavigate={navigate}/>))
 expect(host.textContent).not.toContain('Colleague')
 expect(host.querySelector('[aria-label="Working now"]')).toBeNull()
})

// #4806, #4809 & #4929: unified Team section — online projects follow the same Working now + selectable view as teammates.
it('renders grouped working rows (people + online projects) and opens an online project view like a teammate',async()=>{
 const openProject=vi.fn(),select=vi.fn()
 const online=[{id:'project:proj-online',project_id:'proj-online',name:'design-ops online',line:'Online 24/7 on the server'}]
 const rows:TeamPanelAgent[]=[
  {...agents[1],id:'agent-only',name:'perf-monitor',chat_share:'agent',purpose:'Monitors build and server speed',last_message:''},
  {...agents[1],id:'agent-2',name:'release-bot',chat_share:'full',purpose:'Tracks releases',last_message:'Checking release build'},
  {id:'online-idle',name:'docs-helper',person:'Project: design-ops online',person_id:'project:proj-online/maker',online_project:'proj-online',mine:false,online:true,place:'server',purpose:'Maintains docs',cli:'Claude Code'},
  {id:'online-run',name:'sync-worker',person:'Project: design-ops online',person_id:'project:proj-online/maker',online_project:'proj-online',mine:false,online:true,place:'server',activity:'running',last_message:'Running check',cli:'Claude Code'},
  {id:'online-own-shared',name:'my-online-bot',person:'Project: design-ops online',person_id:'project:proj-online/me',online_project:'proj-online',mine:true,in_team:true,online:true,place:'server',purpose:'Shared online helper',cli:'Claude Code'},
  {id:'online-own-private',name:'my-private-bot',person:'Project: design-ops online',person_id:'project:proj-online/me',online_project:'proj-online',mine:true,in_team:false,online:true,place:'server',purpose:'Private draft',cli:'Claude Code'},
 ]
 await act(async()=>root.render(
  <TeamPanel
   scope="calm"
   agents={rows}
   onlineProjects={online}
   onOpenProject={openProject}
   onPersonSelect={select}
   onAsk={ask}
   onNavigate={navigate}
  />
 ))
 const workingSection=host.querySelector('[aria-label="Working now"]')!
 expect(workingSection.querySelectorAll('[title="Colleague"]')).toHaveLength(1)
 expect(workingSection.querySelector('[title="design-ops online · Online 24/7 on the server"]')).toBeTruthy()
 // Online project idle agents stay out of the default live view, matching people.
 expect(host.querySelector('[aria-label="Online projects this Team uses"]')).toBeNull()
 expect(host.textContent).not.toContain('docs-helper')
 const workingBtns=workingSection.querySelectorAll('button[aria-label^="Open"]')
 expect(workingBtns).toHaveLength(3)
 expect(workingBtns[0].className).toContain('flex-col')
 expect(workingBtns[0].textContent).toContain('perf-monitor')
 // The purpose stays in the tooltip, not on the row (too much space).
 expect(workingBtns[0].textContent).not.toContain('Monitors build and server speed')
 // A teammate's Private chat shows the mode dot (word on hover), not a pill (owner, 7 Dec: Pairing / Ask / Private).
 expect(workingBtns[0].querySelector('[role="img"][data-mode="private"]')).toBeTruthy()
 expect(workingBtns[0].textContent).not.toContain('Private')
 expect(workingBtns[1].textContent).not.toContain('Checking release build')
 expect(workingBtns[1].textContent).not.toContain('Tracks releases')
 expect(workingBtns[2].textContent).toContain('sync-worker')
 expect(workingBtns[2].querySelector('[role="img"][aria-label="Claude Code"]')).toBeTruthy()
 await click('Open ↗')
 expect(openProject).toHaveBeenCalledWith('project:proj-online')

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
 const list=host.querySelector('[aria-label="design-ops online\'s agents"]')!
 const projectBtns=list.querySelectorAll('button[aria-label^="Open"]')
 // Includes own shared online-project agents (#6057) while keeping unshared Only-me ones hidden.
 expect(projectBtns).toHaveLength(3)
 expect(projectBtns[0].textContent).toContain('sync-worker')
 expect(projectBtns[1].textContent).toContain('docs-helper')
 expect(projectBtns[2].textContent).toContain('my-online-bot')
 expect(list.textContent).not.toContain('my-private-bot')
 expect(projectBtns[1].classList.contains('opacity-65')).toBe(true)
 expect(list.textContent).toContain('Idle')
 await click('Open ↗');expect(openProject).toHaveBeenCalledTimes(2)
 await click('Back to working agents');expect(select).toHaveBeenCalledWith(undefined)
})

it('omits the redundant right-panel Pairing card since paired chats live in the left sidebar (#6025)',async()=>{
 const pairLive:TeamPanelAgent={...agents[1],id:'pair-live',name:'Checkout refactor',person:'Alex',online:true,activity:'running',can_pair_write:true,chat_share:'',presence_count:2}
 const pairOff:TeamPanelAgent={...agents[1],id:'pair-off',name:'Legacy audit',person:'Priya',online:false,activity:'',can_pair_write:true,chat_share:''}
 await render('live',[pairOff,pairLive],'pair-live-test')
 expect(host.querySelector('[aria-label="Pairing sessions"]')).toBeNull()
 expect(host.querySelector('[aria-label="Working now"]')).toBeNull()
})

// #5930: teammate sidebar rows expose quick Ask, Pair and Fork actions based on backend admission flags.
it('renders compact Ask, Pair and Fork actions on teammate rows when target is set (#5930)',async()=>{
 const sharedRow:TeamPanelAgent={...agents[1],id:'shared-1',name:'Tunnel POC',person:'Colleague',address:'agent:peer/shared-1',in_team:true,can_fork:true}
 const privateRow:TeamPanelAgent={...agents[1],id:'priv-1',name:'Perf audit',person:'Colleague',address:'agent:peer/priv-1',in_team:true,chat_share:'agent',can_fork:false}
 const pairedRow:TeamPanelAgent={...agents[1],id:'paired-1',name:'Live debug',person:'Colleague',address:'agent:peer/paired-1',in_team:true,can_pair_write:true,in_chat:true,can_fork:true}
 await act(async()=>root.render(
  <WorkspaceContextCard>
   <TeamPanel scope="sidebar-actions" target={{project:'team-proj',connection:'srv-1'}} agents={[sharedRow,privateRow,pairedRow]} view="live" onNavigate={navigate} onAsk={ask}/>
  </WorkspaceContextCard>,
 ))
 const sharedActions=host.querySelector('[aria-label="Actions for Tunnel POC"]')!
 expect(sharedActions.querySelector('button[aria-label="Ask Tunnel POC"]')).toBeTruthy()
 expect(sharedActions.querySelector('button[aria-label="Ask Colleague to pair"]')).toBeTruthy()
 expect(sharedActions.querySelector('button[aria-label="Fork Tunnel POC to my Mac"]')).toBeTruthy()

 const privateActions=host.querySelector('[aria-label="Actions for Perf audit"]')!
 expect(privateActions.querySelector('button[aria-label="Ask Perf audit"]')).toBeTruthy()
 expect(privateActions.querySelector('button[aria-label="Ask Colleague to pair"]')).toBeTruthy()
 expect(privateActions.querySelector('button[aria-label="Fork Perf audit to my Mac"]')).toBeNull()

 // #5962 / #5987: active Pair chats never duplicate in Working now, and hide from the right-sidebar Pairing card while you are already in that chat.
 expect(host.querySelector('[aria-label="Working now"]')?.textContent).not.toContain('Live debug')
 expect(host.querySelector('[aria-label="Pairing sessions"]')).toBeNull()

 // #5974: when viewing a teammate's filtered agent list, an active Pair row shows In chat instead of Join pair.
 await act(async()=>root.render(
  <WorkspaceContextCard>
   <TeamPanel scope="sidebar-actions-person" target={{project:'team-proj',connection:'srv-1'}} people={[{user_id:'u2',name:'Colleague',active:true,can_remove:false,you:false}]} selectedPerson="u2" agents={[{...pairedRow,person_id:'u2'}]} view="live" onNavigate={navigate} onAsk={ask}/>
  </WorkspaceContextCard>,
 ))
 const personActions=host.querySelector('[aria-label="Actions for Live debug"]')!
 expect(personActions.querySelector('[aria-label="In chat with Live debug"]')).toBeTruthy()
 expect(personActions.querySelector('button[aria-label="Join pair in Live debug"]')).toBeNull()
})



// Owner, 7 Dec: an agent stays in Working now for 30 minutes after it stops, dimmed with when it last worked.
it('keeps an agent in Working now for 30 minutes after it stops',async()=>{
 const ago=(min:number)=>new Date(Date.now()-min*60_000).toISOString()
 await render('live',[
  {id:'recent',name:'Recent helper',person:'Colleague',person_id:'colleague',mine:false,online:true,place:'mac',last_message_at:ago(10)},
  {id:'stale',name:'Stale helper',person:'Colleague',person_id:'colleague',mine:false,online:true,place:'mac',last_message_at:ago(40)},
 ])
 const section=host.querySelector('[aria-label="Working now"]')!
 expect(section.textContent).toContain('Recent helper')
 expect(section.textContent).toContain('worked 10m ago')
 expect(section.querySelector('[role="img"][aria-label="idle"]')).toBeTruthy()
 expect(section.textContent).not.toContain('Stale helper')
})
