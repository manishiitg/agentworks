// @vitest-environment happy-dom
import React,{act,useEffect} from 'react'
import {createPortal} from 'react-dom'
import {createRoot} from 'react-dom/client'
import {expect,it,vi} from 'vitest'
import {TeamMonitor,useTeamCrews} from './TeamMonitor'
const f=vi.hoisted(()=>({list:vi.fn(),liveRefetch:vi.fn(),request:vi.fn(),pairManage:vi.fn(),pairRequest:vi.fn(),draft:vi.fn(()=>true),openTeam:vi.fn(),openProject:vi.fn(),openInPlace:vi.fn(),openTeammate:vi.fn(),queueTeammate:vi.fn(),page:vi.fn(),companyShow:vi.fn(),companySetOpen:vi.fn(),ownSummary:{working:0,needsInput:0,stuck:0,totalCount:0},surface:{productSurface:'work',selectedWorkProjectId:'' as string|null}}))
vi.mock('../../stores/useAppStore',()=>({useAppStore:{getState:()=>({setAdminPage:f.page})}}))
vi.mock('../../products/work/company/companyPageStore',()=>({useCompanyPageStore:{getState:()=>({show:f.companyShow,setOpen:f.companySetOpen})}}))
vi.mock('../../stores/useProductSurfaceStore',()=>({useProductSurfaceStore:{getState:()=>f.surface}}))
vi.mock('../../services/api',()=>({default:{get:f.list},getApiBaseUrl:()=>'',getAuthToken:()=>'',getDesktopApiBaseUrl:()=>'',getLocalApiBaseUrl:()=>'',agentApi:{listWorkspaceNavigation:vi.fn()}}))
vi.mock('../../stores/useAuthStore',()=>({useAuthStore:(select:(s:unknown)=>unknown)=>select({user:{id:'viewer',allowed_products:['work']}})}))
vi.mock('../../stores/useConnectedWorkStore',()=>({hasDesktopConnections:()=>false,useConnectedWorkPolling:()=>{},connectedLocations:()=>[],useConnectedWorkStore:()=>({connections:[]})}))
vi.mock('../../hooks/useLiveRefetch',()=>({useLiveRefetch:(cb:()=>void,opts:unknown)=>{f.liveRefetch(cb,opts)}}))
vi.mock('../../utils/chatIdentity',()=>({captureChatIdentity:()=>1,isChatIdentityCurrent:()=>true,getAccountScopedStorageKey:(k:string)=>k}))
vi.mock('../../stores/useChatStore',()=>({useChatStore:{getState:()=>({addToast:vi.fn(),chatTabs:{},activeTabId:''}),subscribe:()=>()=>{}}}))
vi.mock('../../stores/useWorkspaceConnectionStore',()=>({getRawActiveWorkspaceId:()=> 'local',getWorkspaceScopedStorageKey:(key:string)=>key,useWorkspaceConnectionStore:(select:(s:unknown)=>unknown)=>select({activeWorkspaceId:'local'})}))
vi.mock('../../utils/desktopConnection',()=>({getRawActiveWorkspaceId:()=> 'local'}))
vi.mock('../../utils/agentPurposeDraft',()=>({fillLastAgentDraft:f.draft}))
vi.mock('../GlobalActivityMonitor',()=>({GlobalActivityMonitor:({slot,onSummary}:{slot:HTMLElement|null;onSummary:(s:{working:number;needsInput:number})=>void})=>{useEffect(()=>{onSummary(f.ownSummary)},[onSummary]);return slot?createPortal(<div data-testid="own-activity">Own active list</div>,slot):null}}))
vi.mock('../NeedsYouTray',()=>({NeedsYouTray:()=>null}))
vi.mock('./SidebarServerGroup',()=>({openSidebarProject:f.openProject}))
// bbf072fb13: another server's project opens in place; this test opens local projects only.
vi.mock('../../utils/openProjectInPlace',()=>({openProjectInPlace:f.openInPlace}))
vi.mock('../../products/work/openTeammateAgent',()=>({findTeammateAgentTab:()=>undefined,openTeammateAgent:f.openTeammate,queueTeammateAgent:f.queueTeammate}))
vi.mock('../../products/work/MacSharedAgents',()=>({openCrewAccess:f.openTeam}))
vi.mock('../../products/work/teamApi',()=>({teamRequest:f.request,crewPairManage:f.pairManage,crewPairRequest:f.pairRequest,teamError:(e:unknown)=>String(e),teamFailure:(e:unknown)=>({code:'',message:String(e)})}))
Object.assign(globalThis,{IS_REACT_ACT_ENVIRONMENT:true})
it('groups server-admitted working agents by Team, pins personal needs, and expands one person without repeating identity',async()=>{
 const person={user_id:'peer',name:'Colleague',online:true,line:'Last seen just now'}
 const busy={id:'a',owner_id:'peer',tab:'a',chat_key:'crew:chat:a',name:'Builder (fork)',purpose:'Review shared changes',examples:['Check a patch','Explain a failure'],person:'Colleague',activity:'running',cli:'codex',last_message:'Peer live text'}
 f.list.mockResolvedValue({data:{overview:true,connections:[{connection:'local',teams:[{project_id:'crew',name:'Example',work:{working:1,label:'1 working'},overview:{period:'day',label:'last 24 hours',now:[{agent:'Builder (fork)',person:'Colleague',user_id:'peer',title:'Review pass'}],counts:{chats:2,decisions:0,tokens:0},done:'2 chats',people:[]},people:[{...person,user_id:'remote-viewer',name:'My own face',you:true},person],agents:[busy],idle:[{...busy,id:'own',owner_id:'remote-viewer',person:'My own face',you:true,activity:'idle'},{...busy,id:'b',name:'Main',activity:''}],needs:[{id:'need',line:'Review request',for:'You',for_me:true,buttons:['Approve'],agent:'Helper',person:'Colleague',at:'2026-11-16T10:00:00Z'}],recent:{id:'event',kind:'decision',title:'Peer',verb:'decided',line:'External event',at:'2026-11-16T10:00:00Z'}}]}]}})
 const host=document.createElement('div'),root=createRoot(host);document.body.append(host)
 const button=(text:string)=>[...document.querySelectorAll<HTMLButtonElement>('button')].find(b=>b.textContent?.includes(text))!
 try{
  await act(async()=>{root.render(<TeamMonitor/>);await Promise.resolve()})
  const teamBtn=host.querySelector<HTMLButtonElement>('[aria-label="Open Team monitor"]')!
  expect(teamBtn.getAttribute('title')).toContain('1 working');expect(teamBtn.getAttribute('title')).toContain('1 needs you')
  expect(teamBtn.textContent).toContain('1')
  await act(async()=>host.querySelector('button')!.click())
  const panel=()=>document.querySelector('[aria-label="Team monitor"]')!
  expect(panel().querySelector('[aria-label="Needs you"]')?.textContent).toContain('Review request')
  expect(panel().querySelector('[aria-label="Working now"]')).toBeNull()
  // #3900: the menu says which chat an agent is on (its title), never its raw last message.
  expect(panel().querySelector('[aria-label="Your Teams"]')?.textContent).toContain('Builder (fork) — Review pass')
  expect(panel().querySelector('[aria-label="Your Teams"]')?.textContent).not.toContain('Peer live text')
  expect(panel().querySelector('[aria-label="Show My own face\'s agents"]')).toBeNull()
  expect(panel().querySelector('[role="menuitem"]')).toBeNull()
  expect(panel().textContent).not.toContain('localhost')
  await act(async()=>[...panel().querySelectorAll<HTMLButtonElement>('[aria-label="Your Teams"] button')].find(row=>row.textContent==='Example')!.click())
  expect(f.openProject).toHaveBeenCalledWith('crew','crew')
  expect(f.openTeam).toHaveBeenLastCalledWith('crew','','team','agents')
  await act(async()=>host.querySelector('button')!.click())
  await act(async()=>button('Open overview').click())
  // Open overview routes directly into Organization › Teams, on its Overview (owner, 6 Dec; #8127).
  expect(f.companyShow).toHaveBeenLastCalledWith('teams', 'overview')
  await act(async()=>host.querySelector('button')!.click())
  await act(async()=>panel().querySelector<HTMLButtonElement>('[aria-label="Show Colleague\'s agents"]')!.click())
  expect(panel().querySelectorAll('[role="menuitem"]')).toHaveLength(2)
  const hover=panel().querySelector('[role="menuitem"]')?.getAttribute('title')
  expect(hover).toContain('Review shared changes');expect(hover).toContain('Check a patch');expect(hover).toContain('Explain a failure')
  expect(panel().querySelectorAll('[role="menuitem"] .font-medium')[0].textContent).toBe('Builder (fork)')
  expect(panel().querySelectorAll('[aria-label="Show Colleague\'s agents"]')).toHaveLength(1) // person header only
  await act(async()=>button('Ask my agent to ask').click());expect(f.draft).toHaveBeenCalledOnce()
  await act(async()=>host.querySelector<HTMLButtonElement>('[aria-label="Open Team monitor"]')!.click())
  await act(async()=>panel().querySelector<HTMLButtonElement>('[aria-label="Back to all Teams"]')!.click())
  await act(async()=>button('Hide from top bar').click())
  expect(host.querySelector('[aria-label="Open Team monitor"]')).toBeNull()
  localStorage.clear()
 }finally{await act(async()=>root.unmount());host.remove()}
})

// #2938: all admitted Teams come from the monitor inventory, not own-project
// navigation. #3900: Teams the server marks quiet fold into one line that still names them.
it('lists active Teams under their server and folds the quiet ones into one line',async()=>{
 const teams=Array.from({length:6},(_,i)=>({work:{working:0,last_worked_at:`2026-11-17T0${i}:00:00Z`,last_worked_label:`${6-i}h ago`},overview:i<3?{period:'day',label:'last 24 hours',now:[],counts:{chats:1,decisions:0,tokens:0},done:'1 chat',people:[]}:{period:'day',label:'last 24 hours',now:[],counts:{chats:0,decisions:0,tokens:0},quiet:true,people:[]},project_id:`team-${i}`,name:`Team ${i}`,people:[],agents:[],idle:[],needs:[]}))
 f.list.mockResolvedValue({data:{overview:true,notice:'2 servers unreachable',connections:[{connection:'saved-a',network:'Example North',network_id:'https://north.example.com',teams:teams.slice(0,3),company:[{user_id:'teammate',person:'Teammate',last:'2026-11-17T05:00:00Z',done:'2 chats',projects:[{name:'Invoice tool',done:'2 chats',last:'2026-11-17T05:00:00Z'}],agents:[{name:'Claude Code (Mac app)',done:'340K tokens · 20m',last:'2026-11-17T05:00:00Z'}],apps:['Windows app','Website'],online:true,open_app:'Windows app'},{user_id:'quiet-one',person:'Quiet One',quiet:true}]},{connection:'saved-b',network:'Example South',network_id:'https://south.example.com',teams:teams.slice(3)},{connection:'offline-a',teams:[],error:'Teams could not be loaded. Try again.'},{connection:'offline-b',teams:[],error:'Teams could not be loaded. Try again.'}]}})
 const host=document.createElement('div'),root=createRoot(host);document.body.append(host)
 try{
  await act(async()=>{root.render(<TeamMonitor/>);await Promise.resolve()})
  expect(f.list).toHaveBeenLastCalledWith('/api/crew-team-monitor?company=0')
  await act(async()=>host.querySelector('button')!.click())
  const section=()=>document.querySelector('[aria-label="Your Teams"]')!
  const titles=()=>[...section().querySelectorAll<HTMLButtonElement>('button.font-semibold')].map(b=>b.textContent)
  expect(titles()).toEqual(['Team 2','Team 1','Team 0']) // only active Teams get a row
  expect(section().textContent).not.toContain('working')
  expect(document.querySelector('[aria-label="Team monitor"] [role="alert"]')).toBeNull()
  expect(document.querySelector('[aria-label="Team monitor"] [role="status"]')?.textContent).toBe('2 servers unreachable')
  // The server name heads its section once, active servers first.
  expect([...section().querySelectorAll('h4')].map(h=>h.textContent)).toEqual(['Example North','Example South'])
  expect(section().textContent).toContain('4h ago')
  expect(section().querySelector('summary')?.textContent).toContain('3 quiet Teams')
  expect([...section().querySelectorAll('details button')].map(b=>b.textContent)).toEqual(['Team 5 · 1h','Team 4 · 2h','Team 3 · 3h'])
  // The Company tab (everyone sees it), apart from their Teams: everyone on the server, activity only, as the server sent it.
  await act(async()=>[...section().querySelectorAll<HTMLButtonElement>('[role="radio"]')].find(b=>b.textContent==='Organization')!.click())
  expect(f.list).toHaveBeenLastCalledWith('/api/crew-team-monitor')
  expect(section().textContent).toContain('Today: 2 chats')
  // Where they use AgentWorks, as the server names it (owner, 7 Dec).
  expect(section().querySelector('[role="img"][aria-label="Windows app · open now"]')).not.toBeNull()
  expect(section().querySelector('[role="img"][aria-label="Website"]')).not.toBeNull()
  expect(section().querySelector('[role="img"][aria-label="Claude Code (Mac app)"]')).not.toBeNull()
  // Opening a person lists each project they worked in and each AI program they used.
  await act(async()=>[...section().querySelectorAll<HTMLButtonElement>('button[aria-expanded]')].find(b=>b.textContent?.startsWith('Teammate'))!.click())
  expect(section().textContent).toContain('Invoice toolToday: 2 chats')
  expect(section().textContent).toContain('Claude Code (Mac app)Today: 340K tokens · 20m')
  // Accounts with no work this week still get a row.
  expect(section().textContent).toContain('Quiet One')
 }finally{await act(async()=>root.unmount());host.remove()}
})

it('shows a separate compact active work pill next to Team when own sessions are running, waiting, or stuck (#4861, #4895)',async()=>{
 f.ownSummary={working:4,needsInput:1,stuck:1,totalCount:5}
 f.list.mockResolvedValue({data:{overview:true,connections:[]}})
 const host=document.createElement('div'),root=createRoot(host);document.body.append(host)
 try{
  await act(async()=>{root.render(<TeamMonitor/>);await Promise.resolve()})
  const pill=host.querySelector<HTMLButtonElement>('[aria-label="Open active work monitor"]')!
  expect(pill).toBeTruthy()
  expect(pill.textContent).toContain('4')
  expect(pill.textContent).toContain('1!')
  expect(pill.getAttribute('title')).toContain('4 running')
  expect(pill.getAttribute('title')).toContain('1 needs you')
  expect(pill.getAttribute('title')).toContain('1 stuck')
  expect(host.querySelector('[aria-label="Open Team monitor"]')).toBeNull()
  await act(async()=>pill.click())
  const dialog=document.querySelector('[aria-label="Your active work"]')!
  expect(dialog).toBeTruthy()
  expect(dialog.className).toContain('w-[34rem]')
  expect(dialog.textContent).toContain('Own active list')
 }finally{f.ownSummary={working:0,needsInput:0,stuck:0,totalCount:0};await act(async()=>root.unmount());host.remove()}
})

it('shows the top-bar Pairing Join pill, multi-session popover, and one-time Join toast (#4952, #5108)',async()=>{
 const peer={user_id:'peer',name:'Alex',online:true,line:'Online'}
 const pair1={id:'pair-1',owner_id:'peer',tab:'pair-1',chat_key:'crew:chat:pair-1',watch_key:'crew:chat:pair-1',name:'Checkout refactor',person:'Alex',activity:'idle',can_pair_write:true,online:true,pair:{active:true,scope:'chosen'},presence_count:1}
 const pair2={id:'pair-2',owner_id:'peer',tab:'pair-2',chat_key:'crew:chat:pair-2',watch_key:'crew:chat:pair-2',name:'QA bug triage',person:'Alex',activity:'running',can_pair_write:true,online:true,pair:{active:true,scope:'chosen'}}
 // A Team agent any teammate can message without a Pair (#7998) is not a Pairing invite: it must not count in the pill.
 const teamAgent={id:'team-1',owner_id:'peer',tab:'team-1',chat_key:'crew:chat:team-1',watch_key:'crew:chat:team-1',name:'Release helper',person:'Alex',activity:'idle',can_pair_write:true,online:true}
 f.list.mockResolvedValueOnce({data:{overview:true,connections:[{connection:'local',teams:[{project_id:'crew',name:'Checkout Team',people:[peer],agents:[],idle:[pair1,teamAgent],needs:[]}]}]}})
 const host=document.createElement('div'),root=createRoot(host);document.body.append(host)
 try{
  await act(async()=>{root.render(<TeamMonitor/>);await Promise.resolve()})
  // 1 live session: direct Join pill, no toast for sessions already open on initial load.
  const soloPill=host.querySelector<HTMLButtonElement>('[aria-label="Join Alex\'s Checkout refactor"]')!
  expect(soloPill).toBeTruthy()
  expect(soloPill.textContent).toContain('Join · Checkout refactor')
  expect(document.querySelector('[aria-label="Pairing invitation"]')).toBeNull()

  // A second live session starts while the user is in the app: pill switches to multi-session popover and one-time toast appears.
  f.list.mockResolvedValueOnce({data:{overview:true,connections:[{connection:'local',teams:[{project_id:'crew',name:'Checkout Team',people:[peer],agents:[pair2],idle:[pair1],needs:[]}]}]}})
  await act(async()=>{window.dispatchEvent(new Event('agentworks:team-updated'));await Promise.resolve()})
  const multiPill=host.querySelector<HTMLButtonElement>('[aria-label="Open live Pairing sessions"]')!
  expect(multiPill).toBeTruthy()
  expect(multiPill.textContent).toContain('2 Pairing · Join')
  const toast=document.querySelector('[aria-label="Pairing invitation"]')!
  expect(toast).toBeTruthy()
  expect(toast.textContent).toContain('Alex started pairing')
  expect(toast.textContent).toContain('QA bug triage')
  await act(async()=>multiPill.click())
  const pop=document.querySelector('[aria-label="Live Pairing sessions"]')!
  expect(pop).toBeTruthy()
  expect(pop.textContent).toContain('Checkout refactor')
  expect(pop.textContent).toContain('1 here')
  // Clicking Join now accepts pair-2 (hiding it from the top bar); only pair-1 remains as a direct Join pill (#5974).
  await act(async()=>{[...toast.querySelectorAll<HTMLButtonElement>('button')].find(b=>b.textContent==='Join now')!.click()})
  expect(f.queueTeammate).toHaveBeenLastCalledWith({projectId:'crew',key:'crew:chat:pair-2',owner:'peer'})
  expect(f.openProject).toHaveBeenCalledWith('crew','crew')
  expect(document.querySelector('[aria-label="Pairing invitation"]')).toBeNull()

  // When already viewing that project (#4968), clicking Join on the remaining unaccepted session switches tabs directly and hides the top-bar pill once accepted (#5974).
  f.openProject.mockClear();f.openTeammate.mockClear()
  f.surface.selectedWorkProjectId='crew'
  const remainingPill=host.querySelector<HTMLButtonElement>('[aria-label="Join Alex\'s Checkout refactor"]')!
  expect(remainingPill).toBeTruthy()
  await act(async()=>remainingPill.click())
  expect(f.openProject).not.toHaveBeenCalled()
  expect(f.openTeammate).toHaveBeenCalledWith('crew','crew:chat:pair-1','peer')
  expect(host.querySelector('[aria-label="Join Alex\'s Checkout refactor"]')).toBeNull()
  // The teammate chat view records the join when it opens; the top bar never writes it (review, 7 Dec).
  expect(f.pairManage).not.toHaveBeenCalled()

  // Transient offline flicker + reconnect must NOT re-show the "started pairing" toast for already-accepted sessions (#6031).
  f.list.mockResolvedValueOnce({data:{overview:true,connections:[{connection:'local',teams:[{project_id:'crew',name:'Checkout Team',people:[peer],agents:[],idle:[],needs:[]}]}]}})
  await act(async()=>{window.dispatchEvent(new Event('agentworks:team-updated'));await Promise.resolve()})
  f.list.mockResolvedValueOnce({data:{overview:true,connections:[{connection:'local',teams:[{project_id:'crew',name:'Checkout Team',people:[peer],agents:[pair2],idle:[pair1],needs:[]}]}]}})
  await act(async()=>{window.dispatchEvent(new Event('agentworks:team-updated'));await Promise.resolve()})
  expect(document.querySelector('[aria-label="Pairing invitation"]')).toBeNull()
  expect(host.querySelector('[aria-label="Join Alex\'s Checkout refactor"]')).toBeNull()
 }finally{f.surface.selectedWorkProjectId='';await act(async()=>root.unmount());host.remove()}
})

it('omits the owner Pairing top-bar pill and approves incoming pair requests (#4968, #5108, #6003)',async()=>{
 f.pairRequest.mockResolvedValueOnce({ok:true})
 const ownPairWaiting={id:'team-agent-own',you:true,owner_id:'viewer',tab:'pair-tab',chat_key:'crew:chat:pair-tab',watch_key:'crew:chat:pair-tab',name:'Multiplayer Test',person:'You',activity:'idle',can_pair_write:true,online:true,presence_count:0}
 const pairReq={id:'pair-req-1',agent_id:'team-agent-other',agent_name:'Checkout helper',owner_id:'viewer',requester_id:'priya',requester_name:'Priya',note:'debug cart',status:'pending'}
 f.list.mockResolvedValueOnce({data:{overview:true,connections:[{connection:'local',teams:[{project_id:'crew',name:'Checkout Team',people:[{user_id:'viewer',name:'You',you:true,online:true,line:'Online'}],agents:[],idle:[ownPairWaiting],needs:[],pair_requests:[pairReq]}]}]}})
 const host=document.createElement('div'),root=createRoot(host);document.body.append(host)
 try{
  await act(async()=>{root.render(<TeamMonitor/>);await Promise.resolve()})
  // Owner's own live Pairing never crowds the top bar (#6003; left menu + composer already show it).
  expect(host.querySelector('[aria-label="Your live Pairing: Multiplayer Test"]')).toBeNull()
  // Incoming pair request still surfaces on Team needs-you badge.
  expect(host.querySelector('[aria-label="Open Team monitor"]')?.getAttribute('title')).toContain('1 needs you')
  // Own sessions never trigger the teammate Join pill or Join toast.
  expect(host.querySelector('[aria-label*="Join "]')).toBeNull()
  expect(document.querySelector('[aria-label="Pairing invitation"]')).toBeNull()
  // Open Team monitor and approve Priya's pair request with 1 click.
  await act(async()=>host.querySelector<HTMLButtonElement>('[aria-label="Open Team monitor"]')!.click())
  const needs=document.querySelector('[aria-label="Needs you"]')!
  expect(needs.textContent).toContain('Priya asked to pair on Checkout helper')
  await act(async()=>{[...needs.querySelectorAll<HTMLButtonElement>('button')].find(b=>b.textContent==='Pair with Priya')!.click();await Promise.resolve()})
  expect(f.pairRequest).toHaveBeenCalledWith({project:'crew',connection:'local'},{request_id:'pair-req-1',agent_id:'team-agent-other',requester_id:'priya',action:'approve'})
 }finally{await act(async()=>root.unmount());host.remove()}
})

it('uses 15s minIntervalMs while closed, switches to 5s when open, and deduplicates in-flight monitor requests without caching (#7142)',async()=>{
 f.list.mockClear();f.liveRefetch.mockClear()
 let resolveFirst!: (v:{data:{overview:true,connections:unknown[]}})=>void
 f.list.mockImplementationOnce(()=>new Promise(r=>{resolveFirst=r}))
 const Dual=()=>{
  const a=useTeamCrews('day',false,{minIntervalMs:15000})
  const b=useTeamCrews('day',false)
  return <div data-testid="dual">{a.loading||b.loading?'loading':'ready'}</div>
 }
 const host=document.createElement('div'),root=createRoot(host);document.body.append(host)
 try{
  await act(async()=>{root.render(<Dual/>);await Promise.resolve()})
  // Two simultaneous callers for the exact same URL share one in-flight request.
  expect(f.list).toHaveBeenCalledTimes(1)
  expect(f.list).toHaveBeenCalledWith('/api/crew-team-monitor?company=0')
  await act(async()=>{resolveFirst({data:{overview:true,connections:[]}});await Promise.resolve()})
  expect(host.textContent).toBe('ready')
  // Once settled, no result is cached: a subsequent team-updated event issues a fresh request (still deduped across both callers).
  f.list.mockResolvedValueOnce({data:{overview:true,connections:[]}})
  await act(async()=>{window.dispatchEvent(new Event('agentworks:team-updated'));await Promise.resolve()})
  expect(f.list).toHaveBeenCalledTimes(2)
 }finally{await act(async()=>root.unmount());host.remove()}

 // TeamMonitor uses 15s while closed and 5s when opened.
 f.list.mockClear();f.liveRefetch.mockClear()
 f.list.mockResolvedValue({data:{overview:true,connections:[{connection:'local',teams:[{project_id:'crew',name:'Example',people:[],agents:[],idle:[],needs:[]}]}]}})
 const host2=document.createElement('div'),root2=createRoot(host2);document.body.append(host2)
 try{
  await act(async()=>{root2.render(<TeamMonitor/>);await Promise.resolve()})
  const lastOpts=()=>f.liveRefetch.mock.calls[f.liveRefetch.mock.calls.length-1]?.[1] as {minIntervalMs?:number}
  expect(lastOpts().minIntervalMs).toBe(15000)
  await act(async()=>{host2.querySelector<HTMLButtonElement>('[aria-label="Open Team monitor"]')!.click();await Promise.resolve()})
  expect(lastOpts().minIntervalMs).toBe(5000)
 }finally{await act(async()=>root2.unmount());host2.remove()}
})

// #8148: a copy of a chat sent to you pops up wherever you are (not only inside its project), and Open it downloads it
// to this Mac and opens the project.
it('pops up a received chat copy anywhere and opens it on this Mac',async()=>{
 f.request.mockResolvedValueOnce({id:'job-1',stage:'download'})
 f.list.mockResolvedValueOnce({data:{connections:[{connection:'local',teams:[{project_id:'srv-crew',local_project_id:'mac-crew',name:'Checkout Team',people:[{user_id:'viewer',name:'You',you:true,online:true,line:'Online'}],agents:[],idle:[],needs:[],fork_offers:[{id:'fork-1',sender_id:'priya',sender_name:'Priya',agent_name:'Cart fix'}]}]}]}})
 const host=document.createElement('div'),root=createRoot(host);document.body.append(host)
 try{
  await act(async()=>{root.render(<TeamMonitor/>);await Promise.resolve()})
  // Without the board (overview false: not an admin where company Teams are on, #8127) there is no Team button, and
  // the person's own signals still pop up.
  expect(host.querySelector('[aria-label="Open Team monitor"]')).toBeNull()
  const toast=document.querySelector('[aria-label="Chat copy"]')!
  expect(toast.textContent).toContain('Priya sent you Cart fix')
  await act(async()=>{[...toast.querySelectorAll<HTMLButtonElement>('button')].find(b=>b.textContent==='Open it')!.click();await Promise.resolve()})
  expect(f.request).toHaveBeenCalledWith({project:'mac-crew'},'/agent-fork-local?async=1','POST',{operation:'accept',fork_id:'fork-1',name:'Cart fix'})
  expect(f.openProject).toHaveBeenCalledWith('crew','mac-crew')
  expect(document.querySelector('[aria-label="Chat copy"]')).toBeNull()
 }finally{await act(async()=>root.unmount());host.remove()}
})
