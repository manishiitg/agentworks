// @vitest-environment happy-dom
import React, {act} from 'react'
import {createRoot} from 'react-dom/client'
import {afterEach,expect,it,vi} from 'vitest'
import {TeamSetups,type TeamSetupList} from './TeamSetups'
import {teamRequest} from './teamApi'
const overlay = vi.hoisted(()=>vi.fn())
vi.mock('./terminalConversationSelection',()=>({useShownTerminalConversation:overlay}))
vi.mock('./teamApi',()=>({teamRequest:vi.fn()}))
vi.mock('../../utils/agentPurposeDraft',()=>({fillLastAgentDraft:vi.fn(()=>true),ownWritableTabs:()=>[{tabId:'open'}]}))
vi.mock('../../stores/useChatStore',()=>({useChatStore:Object.assign((select:(s:unknown)=>unknown)=>select({activeTabId:'open',chatTabs:{open:{metadata:{agentProfileConversationId:'current'}}}}),{getState:()=>({addToast:vi.fn()})})}))
Object.assign(globalThis,{IS_REACT_ACT_ENVIRONMENT:true})
const host=document.createElement('div');document.body.append(host);const root=createRoot(host)
const list:TeamSetupList={to_do:1,setups:[{id:'setup',pending:true,title:'Example setup',revision:3,instruction_revision:9,instructions_available:true,done:1,total:2,for_you:true,assigned_to:[],people:[{person_id:'other',name:'Colleague',done:2,total:2},{person_id:'self',name:'You',done:1,total:2},{person_id:'empty',name:'Not checked',done:0,total:2}]}]}
const detail={...list.setups[0],instruction:{path:'team/setup.md',revision:9},instructions:'Use the shared instructions.',shared_by:'Colleague',items:[{id:'one',label:'Installed'},{id:'two',label:'Checked'}],my_items:{one:true},key_status:[{name:'EXAMPLE_KEY',state:'unavailable'}]}
const flush=async()=>{await Promise.resolve();await Promise.resolve()}
async function click(label:string){const button=[...host.querySelectorAll('button')].find(row=>row.textContent?.includes(label));expect(button).toBeTruthy();await act(async()=>{button!.click();await flush()})}
afterEach(async()=>{await act(async()=>root.render(null));vi.resetAllMocks()})
it('uses batch counts, never lets a person tick progress, and applies only a server-listed connected own target with retry dedupe',async()=>{
 const request=vi.mocked(teamRequest)
 request.mockImplementation(async(_target,suffix,_method,body)=>{
  if(suffix?.includes('?'))return detail
  if((body as {action?:string})?.action==='setup_targets')return {agents:[{id:'other',name:'Another',online:true},{id:'own',name:'Own agent',online:true,current:(body as {current_conversation?:string}).current_conversation==='current'},{id:'off',name:'Offline agent',online:false}]}
  throw new Error('Delivery uncertain; try again')
 })
 await act(async()=>root.render(<TeamSetups target={{project:'crew'}} projectId="crew" list={list} refreshKey={1}/>))
 expect(host.querySelector('[data-id="setup"] button')?.getAttribute('aria-expanded')).toBe('false')
 expect(request.mock.calls.some(call=>call[1]?.includes('?'))).toBe(false)
 await click('Example setup')
 expect(request.mock.calls.filter(call=>call[1]?.includes('?'))).toHaveLength(1)
 await click('Team progress')
 expect(host.textContent).toContain('1 of 2');expect(host.textContent).toContain('Colleague');expect(host.querySelector('[aria-label="Who is set up"]')?.textContent).toContain('Done')
 const setupPeople=()=>host.querySelector('[aria-label="Who is set up"]')!
 expect(setupPeople().textContent).not.toContain('EXAMPLE_KEY')
 expect(host.querySelector('input[type="checkbox"]')).toBeNull()
 expect(setupPeople().textContent).toContain('1 of 3')
 expect(setupPeople().textContent).not.toContain('Use the shared instructions.')
 expect(host.textContent).toContain('Unknown');expect(host.textContent).not.toContain('Missing')
 expect(host.querySelector('[name=team-setup-agent]')).toBeNull()
 await click('Continue with my agent');await click('Continue with my agent')
 const calls=request.mock.calls.filter(call=>(call[3] as {action?:string})?.action==='setup_apply')
 expect(calls).toHaveLength(2)
 expect(calls[0][3]).toEqual(calls[1][3])
 expect(calls[0][3]).toMatchObject({target_agent_id:'own',setup_revision:3,instruction_revision:9})
 expect(request.mock.calls.some(call=>(call[3] as {action?:string})?.action==='setup_checklist')).toBe(false)
 const batch={to_do:2,setups:[...list.setups,{...list.setups[0],id:'second',title:'Second'}]}
 await act(async()=>root.render(<TeamSetups target={{project:'crew'}} projectId="crew" list={batch} refreshKey={1}/>))
 await click('Run all remaining')
 expect(request.mock.calls.at(-1)?.[3]).toEqual({action:'setup_apply',remaining:true,target_agent_id:'own',submission_id:expect.any(String)})
 await click('Example setup')
 await act(async()=>root.render(<TeamSetups target={{project:'crew'}} projectId="crew" list={{...list,setups:[{...list.setups[0],people:list.setups[0].people.map(person=>({...person,done:0}))}]}} refreshKey={2}/>))
 expect(setupPeople().textContent).toContain('0 of 3')
})
it('ignores a late detail after leaving the setup',async()=>{
 let resolve:(value:unknown)=>void=()=>{}
 vi.mocked(teamRequest).mockImplementation(async(_target,suffix)=>suffix?.includes('?')?await new Promise(r=>{resolve=r}):{agents:[]})
 await act(async()=>root.render(<TeamSetups target={{project:'crew'}} projectId="crew" list={list} refreshKey={1}/>))
 await click('Example setup')
 await click('Example setup')
 await act(async()=>{resolve(detail);await flush()})
 expect(host.textContent).not.toContain('Use the shared instructions.')
})

it('shows images saved in Team files next to the instructions and refuses a path that leaves the Team folder',async()=>{
 const request=vi.mocked(teamRequest)
 Object.assign(URL,{createObjectURL:vi.fn(()=>'blob:image'),revokeObjectURL:vi.fn()})
 request.mockImplementation(async(_target,suffix)=>{
  if(suffix?.startsWith('/file?'))return new Blob(['x'])
  if(suffix?.includes('?'))return {...detail,instructions:'![Shot](img/a.png)\n\n![Outside](../../secret.png)\n\n[Guide](docs/b.pdf)'}
  return {agents:[]}
 })
 await act(async()=>root.render(<TeamSetups target={{project:'crew'}} projectId="crew" list={list} refreshKey={1}/>))
 await click('Example setup')
 await act(async()=>{await flush();await flush()})
 const files=request.mock.calls.map(call=>call[1]).filter(suffix=>suffix?.startsWith('/file?'))
 expect(files).toEqual(['/file?path=team%2Fimg%2Fa.png']) // "../../secret.png" goes above the folder and is never requested
 expect(host.querySelector('img')?.getAttribute('src')).toBe('blob:image')
 expect([...host.querySelectorAll('button')].some(button=>button.textContent==='Guide')).toBe(true)
})

it('shows each person\'s key, sign-in, MCP and skill status as names and states only, a Team-held key as Available',async()=>{
 const need=(name:string,kind:string|undefined,state:string,extra:object={})=>({name,kind,state,...extra})
 vi.mocked(teamRequest).mockImplementation(async(_target,suffix)=>suffix?.includes('?')?{...detail,key_status:[need('SHARED_KEY',undefined,'added',{source:'team'}),need('deepwiki','mcp','installed')],people:[{person_id:'self',name:'Me',done:1,total:2,needs:[need('SHARED_KEY',undefined,'added',{source:'team'}),need('deepwiki','mcp','installed')]},{person_id:'other',name:'Colleague',done:0,total:2,needs:[need('SHARED_KEY',undefined,'added',{source:'team'}),need('deepwiki','mcp','unreported')]}]}:{agents:[]})
 await act(async()=>root.render(<TeamSetups target={{project:'crew'}} projectId="crew" list={list} refreshKey={1}/>))
 await click('Example setup')
 await act(async()=>{await flush();await flush()})
 const table=host.querySelector('[aria-label="Who has what"]')!
 expect(table.textContent).toContain('Available');expect(table.textContent).toContain('Installed');expect(table.textContent).toContain('Not reported yet')
 expect(table.querySelectorAll('tbody tr')).toHaveLength(2)
})

// #5918 Skipping an undone setup step sends setup_skip and renders Skipped + Undo without marking it done.
it('lets a member skip an undone setup step and undo it without marking it done',async()=>{
 const request=vi.mocked(teamRequest).mockImplementation(async(_target,suffix,_method,body)=>{
  if(suffix?.includes('?'))return detail
  if((body as {action?:string})?.action==='setup_targets')return {agents:[]}
  return {setup_id:'setup',skipped:true}
 })
 const refreshed=vi.fn()
 window.addEventListener('agentworks:team-updated',refreshed)
 try {
  await act(async()=>root.render(<TeamSetups target={{project:'crew'}} projectId="crew" list={list} refreshKey={1}/>))
 await click('Example setup')
  await click('Skip')
  expect(request).toHaveBeenCalledWith({project:'crew'},'/checklists','POST',{action:'setup_skip',setup_id:'setup',skip:true})
  expect(refreshed).toHaveBeenCalled()
  const skippedList:TeamSetupList={to_do:0,setups:[{...list.setups[0],pending:false,skipped:true,people:[{person_id:'other',name:'Colleague',done:2,total:2},{person_id:'self',name:'You',done:1,total:2,skipped:true}]}]}
  await act(async()=>root.render(<TeamSetups target={{project:'crew'}} projectId="crew" list={skippedList} refreshKey={2}/>))
  expect(host.textContent).toContain('Skipped')
  expect(host.querySelector('[data-id="setup"]')?.getAttribute('data-done')).toBe('false')
  await click('Team progress')
  expect(host.querySelector('[aria-label="Who is set up"]')?.textContent).toContain('1 of 2')
  await click('Example setup')
  await click('Undo')
  expect(request).toHaveBeenCalledWith({project:'crew'},'/checklists','POST',{action:'setup_skip',setup_id:'setup',skip:false})
 } finally {
  window.removeEventListener('agentworks:team-updated',refreshed)
 }
})

it('requires an explicit choice even for a single unrelated connected agent',async()=>{
 overlay.mockReturnValue({agent:{id:'shared'},target:{project:'linked'}})
 vi.mocked(teamRequest).mockImplementation(async(_t,_s,_m,body)=>({agents:[{id:'another',name:'Another',online:true,current:Boolean((body as {current_conversation?:string}).current_conversation)}]}))
 const batch={to_do:2,setups:[...list.setups,{...list.setups[0],id:'second',title:'Second'}]}
 await act(async()=>root.render(<TeamSetups target={{project:'crew'}} projectId="crew" list={batch} refreshKey={1}/>))
 const picker=host.querySelector<HTMLSelectElement>('[name=team-setup-agent]')!
 expect(picker.value).toBe('')
 const run=[...host.querySelectorAll('button')].find(b=>b.textContent==='Run all remaining')!
 expect(run.disabled).toBe(true)
 await act(async()=>{picker.value='another';picker.dispatchEvent(new Event('change',{bubbles:true}))})
 expect(run.disabled).toBe(false)
})
