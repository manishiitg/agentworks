// @vitest-environment happy-dom
import React, {act} from 'react'
import {createRoot} from 'react-dom/client'
import {afterEach,expect,it,vi} from 'vitest'
import {TeamKit} from './TeamKit'
import {teamKit, teamRequest, type TeamTabView} from './teamApi'
import {sendToOpenChat} from '../../utils/agentPurposeDraft'
vi.mock('./teamApi',()=>({teamKit:vi.fn(),teamRequest:vi.fn(()=>new Promise(()=>{})),changeTeamWay:vi.fn(),teamFailure:(e:Error)=>({message:e.message})}))
vi.mock('./TeamSetups',()=>({TeamSetups:()=>null}))
vi.mock('../../utils/agentPurposeDraft',()=>({sendToOpenChat:vi.fn(()=>true)}))
Object.assign(globalThis,{IS_REACT_ACT_ENVIRONMENT:true})
const host=document.createElement('div');document.body.append(host);const root=createRoot(host)
afterEach(async()=>{await act(async()=>root.render(null));localStorage.clear();vi.clearAllMocks()})

// #3141 The kit shows the server's own states and sends only the person's own requests: Apply what's missing uses the
// server's words, and a missing sign-in asks the person's own Main to connect it.
it('shows who has each item and sends Apply and Connect to the person own agent',async()=>{
 vi.mocked(teamKit).mockResolvedValue({people:[{person_id:'me',name:'Me',you:true},{person_id:'peer',name:'Colleague'}],have:1,total:2,missing:1,apply_ask:'Set me up with the Team kit.',items:[
  {section:'instructions',kind:'instructions',id:'TEAM_INSTRUCTIONS.md',name:'Team instructions',everyone:true,mine:'auto',by:'Owner',by_verb:'Changed by'},
  {section:'knowledge',kind:'knowledge',id:'team/DECISIONS.md',name:'Decisions',everyone:true,mine:'auto'},
  {section:'knowledge',kind:'knowledge',id:'team/KNOWLEDGE.md',name:'Knowledge base',everyone:true,mine:'auto'},
  {section:'tools',kind:'key',id:'key:EXAMPLE_KEY',name:'EXAMPLE_KEY',everyone:true,mine:'auto'},
  {section:'tools',kind:'sign_in',id:'sign_in:example',name:'Example app',mine:'missing',people:[{person_id:'me',state:'missing'},{person_id:'peer',state:'have'}]},
 ]})
 await act(async()=>{root.render(<TeamKit target={{project:'crew'}} projectId="crew" refreshKey={0}/>);await Promise.resolve();await Promise.resolve()})
 expect(host.textContent).toContain('You: 1 of 2 set up')
 expect(host.textContent).toContain('Changed by Owner')
 expect(host.textContent).toContain('Team knowledge')
 expect(host.textContent).toContain('Knowledge base')
 expect(host.textContent).not.toContain('Team memory')
 expect(host.textContent).not.toContain('Daily digest')
 expect(host.textContent).toContain('1 of 2')
 const button=(text:string)=>[...host.querySelectorAll('button')].find(b=>b.textContent?.includes(text))!
 await act(async()=>button("Apply what's missing").click())
 expect(sendToOpenChat).toHaveBeenCalledWith('crew','Set me up with the Team kit.')
 await act(async()=>button('Example app').click())
 await act(async()=>button('Connect Example app').click())
 expect(sendToOpenChat).toHaveBeenLastCalledWith('crew',expect.stringContaining('Example app'))
})

// #5897: "How this team builds & ships" card reflects existing Team primitives, routes configured rows to Kit filters/Agents,
// sends setup prompts for missing rows, and persists Hide/Show collapse state per Team.
it('shows How this team builds & ships readiness, actions, and persisted collapse toggle',async()=>{
 vi.mocked(teamKit).mockResolvedValue({people:[{person_id:'me',name:'Me',you:true}],have:2,total:2,missing:0,items:[
  {section:'instructions',kind:'instructions',id:'TEAM_INSTRUCTIONS.md',name:'Team instructions',everyone:true,mine:'auto'},
  {section:'tools',kind:'key',id:'key:EXAMPLE_KEY',name:'EXAMPLE_KEY',everyone:true,mine:'auto'},
 ]})
 vi.mocked(teamRequest).mockImplementation(((_target,suffix)=>suffix==='/files'?Promise.resolve({files:[]}):Promise.resolve('')) as typeof teamRequest)
 const onSelectTab=vi.fn()
 await act(async()=>{root.render(<TeamKit target={{project:'crew'}} projectId="crew" folder="team" refreshKey={0} onSelectTab={onSelectTab}/>);await Promise.resolve();await Promise.resolve()})
 const card=()=>host.querySelector('section[aria-label="How this team builds & ships"]')!
 expect(card().textContent).toContain('2 of 4 ready')
 const cardButton=(text:string)=>[...card().querySelectorAll('button')].find(b=>b.textContent?.trim()===text)!
 await act(async()=>cardButton('View rules').click())
 const instructionsChip=[...host.querySelectorAll('button')].find(b=>b.textContent==='Instructions')!
 expect(instructionsChip.getAttribute('aria-pressed')).toBe('true')
 await act(async()=>cardButton('Set up online agent').click())
 expect(sendToOpenChat).toHaveBeenCalledWith('crew',expect.stringContaining('online agent'))
 await act(async()=>cardButton('Add shortcut').click())
 expect(sendToOpenChat).toHaveBeenLastCalledWith('crew',expect.stringContaining('saved Team commands'))
 await act(async()=>cardButton('Hide').click())
 expect(card().textContent).toContain('Show')
 expect(card().querySelectorAll('li').length).toBe(0)
 // Persisted collapse survives remount for the same Team.
 await act(async()=>root.render(null))
 await act(async()=>{root.render(<TeamKit target={{project:'crew'}} projectId="crew" folder="team" refreshKey={1} onSelectTab={onSelectTab}/>);await Promise.resolve();await Promise.resolve()})
 expect(card().textContent).toContain('Show')
 expect(card().querySelectorAll('li').length).toBe(0)
 // Expand with all 4 ready (online agent + shared command + shared skill).
 vi.mocked(teamRequest).mockImplementation(((_target,suffix)=>suffix==='/files'?Promise.resolve({files:[{path:'team/commands/deploy.json'},{path:'team/shared-skills/review.json'}]}):Promise.resolve('')) as typeof teamRequest)
 const tabView={reachable:[{agent_id:'a1',name:'Release Agent',address:'addr',kind:'team_agent',online:true,place:'server',team_name:'Example',team_project_id:'crew'}]} as unknown as TeamTabView
 await act(async()=>{root.render(<TeamKit target={{project:'crew'}} projectId="crew" folder="team" refreshKey={2} tabView={tabView} onSelectTab={onSelectTab}/>);await Promise.resolve();await Promise.resolve()})
 await act(async()=>cardButton('Show').click())
 expect(card().textContent).toContain('4 of 4 ready')
 expect(card().textContent).toContain('Release Agent · Online')
 await act(async()=>cardButton('Open Agents').click())
 expect(onSelectTab).toHaveBeenCalledWith('agents')
 const commandsRow=card().querySelector('li[data-how-we-ship-row="commands"]')!
 await act(async()=>(commandsRow.querySelector('button') as HTMLButtonElement).click())
 const commandsChip=[...host.querySelectorAll('button')].find(b=>b.textContent==='Commands')!
 expect(commandsChip.getAttribute('aria-pressed')).toBe('true')
})
