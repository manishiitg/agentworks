// @vitest-environment happy-dom
import React, { act, useState } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, expect, it, vi } from 'vitest'
import { BookOpen } from 'lucide-react'
import { WorkContextPanel } from './WorkContextPanel'
import { WorkSkillsPanel } from './WorkSkillsPanel'
import { PinnedCrewOrderMenu } from '../../components/workspace/PinnedCrewOrderMenu'
import { sidebarAgentSource } from '../../components/workspace/sidebarAgentSource'
import { ProjectAgentTabs } from '../../components/chat/ProjectAgentTabs'
import { useCrewAgentsStore, useOpenAgentStore } from '../../components/chat/AgentCard'
import DiscoverSkillsDialog from '../../components/skills/DiscoverSkillsDialog'
import { crewProjectMenuItems } from './crewProjectMenu'
import { requestSidebarProjectAction, useSidebarProjectAction } from './sidebarProjectActions'
import { openAppProduct } from '../../utils/appNavigation'
import { AGENT_START_OPTION_EVENT } from './agentStartOption'
import type { ProductPanel } from '../productPanels'
import type { WorkWorkspaceView } from './WorkWorkspacePane'

const f=vi.hoisted(()=>({ discover:vi.fn(), importDiscovered:vi.fn(), opened:vi.fn(), closed:vi.fn(), importChat:vi.fn(), target:vi.fn(), user:{id:'owner',allowed_products:['work']}, server:'local', needsCount:0, agentSetup:undefined as import('./teamApi').TeamTabSetup | undefined, sidebar:null as object|null, team:{view:undefined} as any, state:{activeTabId:null,chatTabs:{},addToast:vi.fn()} }))
vi.mock('../../api/skills',()=>({skillsApi:{defaultPlugins:async()=>({plugins:[],can_manage:false}),discover:f.discover,importDiscovered:f.importDiscovered}}))
vi.mock('../../stores/useAuthStore',()=>({useAuthStore:Object.assign((select:(state:unknown)=>unknown)=>select({user:f.user}),{getState:()=>({user:f.user})})}))
vi.mock('../../stores/useWorkspaceConnectionStore',async importOriginal=>({...await importOriginal<typeof import('../../stores/useWorkspaceConnectionStore')>(),useWorkspaceConnectionStore:Object.assign((select:(state:unknown)=>unknown)=>select({activeWorkspaceId:f.server}),{getState:()=>({activeWorkspaceId:f.server})})}))
vi.mock('../../stores/useChatStore',async importOriginal=>({...await importOriginal<typeof import('../../stores/useChatStore')>(),useChatStore:Object.assign((select:(state:unknown)=>unknown)=>select(f.state),{getState:()=>f.state})}))
vi.mock('../../stores/useCapabilitiesStore',()=>({useCapabilitiesStore:Object.assign((select:(state:unknown)=>unknown)=>select({capabilities:{local_mode:true}}),{getState:()=>({capabilities:{local_mode:true}})})}))
vi.mock('../../stores/useProductNavigationToolbarStore',()=>({useProductNavigationToolbarStore:(select:(state:unknown)=>unknown)=>select({sidebarSettingsTarget:f.sidebar})}))
vi.mock('../../hooks/useWorkspaceViewTarget',()=>({setWorkspaceViewTarget:f.target}))
vi.mock('./useCrewPanel',()=>({useCrewPanel:()=>({data:{sections:[{id:'connections',rows:[]}],details:{}},refresh:()=>{}})}))
vi.mock('./ActivitySection',()=>({CrewActivitySection:({onNeedsCount}:any)=>{React.useEffect(()=>{onNeedsCount?.(f.needsCount)},[onNeedsCount,f.needsCount]);return null}}))
vi.mock('./CrewTeamPanel',()=>({CrewTeamPanel:({collapsed}:any)=>collapsed?null:<section aria-label="Team pane"/>}))
vi.mock('./YourComputerPanel',()=>({cloudStateIcon:()=>BookOpen,useYourComputerSummary:()=>undefined,useCrewLivesOnMac:()=>false,useCrewAsking:()=>[],openCrewAccess:()=>{},openCrewAskThread:()=>{}}))
vi.mock('./teamApi',async importOriginal=>({...await importOriginal<typeof import('./teamApi')>(),useTeamTab:()=>f.team,useChatTeam:()=>({state:f.team}),teamRequest:async()=>({agents:{},manage:false}),agentSetupForTab:()=>f.agentSetup}))
vi.mock('../../components/chat/TerminalResume',()=>({continueInTerminal:()=>{}}))
vi.mock('../../components/chat/AgentWorksChatTabItem',()=>({AgentWorksChatTabItem:()=>null}))
vi.mock('../../components/workspace/SidebarCrewAgents',()=>({SidebarCrewAgents:()=>null}))
vi.mock('../../hooks/useMobileViewport',()=>({useMobileViewport:()=>false}))
vi.mock('../../components/workspace/ChatChangesRow',()=>({ChatChangesRow:()=>null}))
vi.mock('../../components/skills/SkillsManagerPanel',()=>({default:({headerAction,renderInventory}:React.ComponentProps<typeof import('../../components/skills/SkillsManagerPanel').default>)=><section aria-label="Installed skills">{headerAction}{renderInventory?.([],vi.fn())}</section>}))
vi.mock('../../components/skills/SkillImportDialog',()=>({default:()=>null}))
vi.mock('./projectProduct',()=>({useProjectProduct:()=>({profileId:'work',profileVersion:1,noun:'Crew'})}))
const panels:ProductPanel<WorkWorkspaceView>[]=[{id:'memory',label:'Memory',icon:BookOpen} as ProductPanel<WorkWorkspaceView>]
const host=document.createElement('div');document.body.append(host);const root=createRoot(host)
Object.assign(globalThis,{IS_REACT_ACT_ENVIRONMENT:true})
afterEach(()=>{act(()=>root.render(null));f.team={view:undefined};f.server='local';f.needsCount=0;f.agentSetup=undefined;f.sidebar=null;Object.assign(f.state,{activeTabId:null,chatTabs:{}});vi.clearAllMocks()})
const click=async(text:string)=>{const button=[...document.querySelectorAll('button')].find(item=>item.textContent?.trim()===text);expect(button,`reachable ${text}`).toBeTruthy();await act(async()=>button!.click())}
function CrewActions() {
 const crew=useCrewAgentsStore()
 const dispatch=(kind:'chat'|'skills')=>()=>window.dispatchEvent(new CustomEvent('crew-agent-import',{detail:{projectId:'example',kind}}))
 return <PinnedCrewOrderMenu name="Example" onNewAgent={crew.canAdd?()=>window.dispatchEvent(new CustomEvent('crew-new-agent',{detail:{projectId:'example'}})):undefined}
  onImportLocalChat={crew.canImportChat?dispatch('chat'):undefined} onDiscoverSkills={crew.canDiscoverSkills?dispatch('skills'):undefined}/>
}
const openCrewActions=async()=>await act(async()=>document.querySelector<HTMLButtonElement>('button[aria-label="Actions for Example"]')!.click())
function Harness({entry,canDiscover=true}:{entry:'header'|'integrations';canDiscover?:boolean}) {
 const [discover,setDiscover]=useState(false);const [view,setView]=useState('')
 return <>{entry==='header'?<><ProjectAgentTabs tabs={[]} listed={[]} canonicalTabId="" projectName="Example" projectId="example" allowSideChats={canDiscover} opening={false} surface="work" onOrder={async()=>{}} onRename={async()=>{}} onOpen={f.opened} onCloseTab={f.closed} onSelectTab={()=>{}} onImportLocalChat={canDiscover?f.importChat:undefined} onDiscoverSkills={canDiscover?()=>setDiscover(true):undefined}/><CrewActions/></>:view==='memory'?<WorkSkillsPanel workspacePath="Crew/example" projectId="example" tabId="" onSelectedSkillsChange={async()=>{}}/>:<WorkContextPanel workspacePath="Crew/example" projectId="example" panels={canDiscover?panels:[]} enabledPanels={new Set(canDiscover?['skills']:[])} onOpen={next=>setView(next)}/>}{discover&&<DiscoverSkillsDialog workspacePath="Crew/example" close={()=>setDiscover(false)}/>}</>
}

// PLAT-746-1008: exercise the real entry components, not just an already-open
// dialog. Skills navigation/import must neither create an agent nor copy files.
it.each(['header','integrations'] as const)('opens the existing project discovery picker from %s',async entry=>{
 f.discover.mockResolvedValue({skills:[],message:'Available source skills'})
 await act(async()=>root.render(<Harness entry={entry}/>))
 if(entry==='header') {
  await openCrewActions()
  await click('Discover & import skills…')
 } else {
  const connBtn = document.querySelector<HTMLButtonElement>('[data-testid="context-connections"]')
  expect(connBtn, 'reachable Connections strip button').toBeTruthy()
  await act(async()=>connBtn!.click());await click('Plugins')
  expect(f.target).toHaveBeenCalledWith('memory','skills')
  await click('More install options')
  await click('Discover & import…')
 }
 expect(document.querySelector('[role="dialog"]')).toBeTruthy()
 expect(f.discover).toHaveBeenCalledWith('Crew/example','claude-code')
 expect(f.importDiscovered).not.toHaveBeenCalled();expect(f.opened).not.toHaveBeenCalled()
})
it('opens local chat import from Crew actions only for this project', async()=>{
 await act(async()=>root.render(<Harness entry="header"/>))
 await act(async()=>window.dispatchEvent(new CustomEvent('crew-agent-import',{detail:{projectId:'other',kind:'chat'}})))
 expect(f.importChat).not.toHaveBeenCalled()
 await openCrewActions()
 await click('Import local chat…')
 expect(f.importChat).toHaveBeenCalledOnce()
 expect(f.opened).not.toHaveBeenCalled()
})

it('waits for the exact project and local import check before opening its picker', async()=>{
 const route=(id:string)=>()=>openAppProduct({surface:'work',id})
 const render=(id:string,ready:boolean,checking:boolean,allowed:boolean)=>root.render(<ProjectAgentTabs
  key={id} tabs={[]} listed={[]} canonicalTabId="" projectName="Example" projectId={id} allowSideChats={allowed}
  checkingLocalImport={checking} projectActionReady={ready} opening={false} surface="work" onOrder={async()=>{}}
  onRename={async()=>{}} onOpen={f.opened} onCloseTab={()=>{}} onSelectTab={()=>{}} onImportLocalChat={allowed&&!checking?f.importChat:undefined}/>)
 try{
  await act(async()=>render('other',true,false,true))
  await act(async()=>requestSidebarProjectAction('example','chat',route('example')))
  expect(window.location.pathname).toBe('/projects/example')
  expect(f.importChat).not.toHaveBeenCalled()
  await act(async()=>render('example',false,true,true))
  await act(async()=>render('example',true,true,true))
  expect(f.importChat).not.toHaveBeenCalled()
  await act(async()=>render('example',true,false,true))
  expect(f.importChat).toHaveBeenCalledOnce()
  expect(useSidebarProjectAction.getState().request).toBeNull()

  await act(async()=>render('example',true,true,true))
  await act(async()=>requestSidebarProjectAction('example','chat',route('example')))
  await act(async()=>route('other')())
  await act(async()=>{route('example')();render('example',true,false,true)})
  expect(f.importChat).toHaveBeenCalledOnce()

  await act(async()=>render('example',true,false,false))
  await act(async()=>requestSidebarProjectAction('example','chat',route('example')))
  expect(f.importChat).toHaveBeenCalledOnce()
  expect(f.state.addToast).toHaveBeenCalledWith('That action isn’t available in this project.','error')
 }finally{await act(async()=>route('other')());window.history.replaceState({},'','/')}
})

it('retains the caller-provided own-only action and feature-filtered Skills destination',async()=>{
 await act(async()=>root.render(<Harness entry="header" canDiscover={false}/>))
 await openCrewActions()
 expect(document.body.textContent).not.toContain('Discover & import skills')
 expect(crewProjectMenuItems({panels,enabledPanels:new Set()}).some(item=>item.id==='memory:skills')).toBe(false)
})

// #7552 retired the expandable Team panel. Team projects retain the regular project tools.
it('keeps the tools strip without a duplicate Team pane when switching Team projects',async()=>{
 f.team={view:{team:{on:true},people:[],reachable:[]}}
 const menu=[...panels,{id:'mcp',label:'Access',icon:BookOpen} as ProductPanel<WorkWorkspaceView>]
 for (const id of ['example','another-team']) {
  await act(async()=>root.render(<WorkContextPanel workspacePath={`Crew/${id}`} projectId={id} panels={menu} onOpen={f.opened}/>))
  expect(host.querySelector('[data-testid="context-tools-strip"]')).not.toBeNull()
  expect(host.querySelector('[aria-label="Team pane"]')).toBeNull()
 }
})

it('keeps a single online action beside Pairing and Share when switching local chats', async () => {
 const tabs = ['one', 'two'].map(tabId => ({
  tabId, name: tabId, isCompleted: true,
  metadata: { agentProfileId: 'work', agentProfileProjectId: 'example', agentProfileConversationKey: 'example:chat:' + tabId },
 }))
 const listed = tabs.map(tab => ({ conversation_key: tab.metadata.agentProfileConversationKey, name: tab.name, can_write: true, pinned: true }))
 f.team = {
  target: { project: 'team', localProject: 'example' },
  view: { team: { on: true }, people: [], reachable: [], share_places_enabled: true,
   agents: tabs.map(({ tabId }) => ({ tab: tabId, id: tabId, key: tabId, mine: true, can_set_purpose: true, name: tabId })),
  },
 }
 f.state.chatTabs = Object.fromEntries(tabs.map(tab => [tab.tabId, tab]))
 type Props = React.ComponentProps<typeof ProjectAgentTabs>
 for (const activeTabId of ['one', 'two', 'one', 'two', 'one']) {
  Object.assign(f.state, { activeTabId })
  await act(async () => root.render(<ProjectAgentTabs tabs={tabs as Props['tabs']} listed={listed as Props['listed']}
   canonicalTabId="main" projectName="Example" projectId="example" allowSideChats opening={false} surface="work"
   onOrder={async()=>{}} onRename={async()=>{}} onOpen={f.opened} onCloseTab={()=>{}} onSelectTab={()=>{}} />))
  const online = host.querySelectorAll<HTMLButtonElement>('[data-testid="run-online"]')
  expect(online).toHaveLength(1)
  expect(host.querySelectorAll('[data-chip="pairing"]')).toHaveLength(1)
  expect(host.querySelectorAll('[data-chip="team"]')).toHaveLength(1)
  expect(document.querySelector('dialog[open]')).toBeNull()
  await act(async () => online[0].click())
  expect(document.querySelectorAll('dialog[open]')).toHaveLength(1)
 }
})

// #2798: closing the sidebar must not remove the active agent's details entry.
it('keeps the active agent name clickable in both sidebar states even after another Crew projects its stores',async()=>{
 const tab:any={tabId:'own-helper',name:'Helper',metadata:{agentProfileId:'work',agentProfileProjectId:'example',agentProfileConversationKey:'example:chat:helper'}}
 const listed:any={conversation_key:'example:chat:helper',name:'Helper',purpose:'Checks the project.',can_write:true,pinned:true}
 Object.assign(f.state,{activeTabId:tab.tabId,chatTabs:{[tab.tabId]:tab}})
 for(const sidebar of [null,{},null]) {
  f.sidebar=sidebar
  await act(async()=>root.render(<ProjectAgentTabs tabs={[tab]} listed={[listed]} canonicalTabId="main" projectName="Example" projectId="example" allowSideChats opening={false} surface="work" onOrder={async()=>{}} onRename={async()=>{}} onOpen={f.opened} onCloseTab={()=>{}} onSelectTab={()=>{}}/>))
  // #2912: an inactive mounted Crew can replace these shared projections.
  await act(async()=>{
   useCrewAgentsStore.getState().set('other','Other',[],false)
   useOpenAgentStore.getState().set(null,null)
  })
  const header=host.querySelector('[data-agent-header]')!
  expect(header.textContent).toContain('Example')
  // #7274: New agent moved to the left-menu + icon; Work chat header omits it.
  expect(host.querySelector('button[aria-label="New agent"]')).toBeNull()
  expect(host.querySelector('[data-testid="work-chat-tab-strip"]')).toBeNull()
  expect(host.querySelector('[data-testid="work-more-tabs"]')).toBeNull()
  const details=header.querySelector<HTMLButtonElement>('button[aria-label="About Helper"]')
  expect(details).toBeTruthy()
  await act(async()=>details!.click())
  const dialog=document.querySelector('[role="dialog"]')!
  // The card's purpose shows only once the agent is shared with the Team (owner, 28 Nov).
  expect(dialog.textContent).not.toContain('Checks the project.')
  // #7274: Watch updates stays in the agent header dropdown.
  expect(dialog.querySelector('[data-testid="agent-header-watch-slack"]')?.textContent).toContain('Watch updates')
  await act(async()=>document.dispatchEvent(new KeyboardEvent('keydown',{key:'Escape',bubbles:true})))
  expect(document.querySelector('[role="dialog"]')).toBeNull()
 }
 // #4439, #7274: left-menu crew-new-agent opens an unnamed chat at once; the server names it from the first message.
 await act(async()=>{ window.dispatchEvent(new CustomEvent('crew-new-agent',{detail:{projectId:'example'}})) })
 expect(f.opened).toHaveBeenCalledWith('')
 expect(document.querySelector('[role="dialog"]')).toBeNull()
 // #6198: no arrow beside it; the other ways to start are on the new agent's empty chat.
 expect(host.querySelector('[aria-label="More ways to add an agent"]')).toBeNull()
 // #7274: native chat header also omits the standalone New agent button.
 for(const own of [true,false]) {
  f.opened.mockClear()
  await act(async()=>root.render(<ProjectAgentTabs nativeHeader={{node:<div data-native-header/>,own}} tabs={[tab]} listed={[listed]} canonicalTabId="main" projectName="Example" projectId="example" allowSideChats opening={false} surface="work" onOrder={async()=>{}} onRename={async()=>{}} onOpen={f.opened} onCloseTab={()=>{}} onSelectTab={()=>{}}/>))
  expect(host.querySelector('[data-native-header]')).toBeTruthy()
  expect(host.querySelector('button[aria-label="New agent"]')).toBeNull()
 }
})

it('opens only enabled automations from the current agent’s header clock',async()=>{
 const tab:any={tabId:'helper',name:'Helper',metadata:{agentProfileId:'work',agentProfileProjectId:'example',agentProfileConversationKey:'helper'}}
 const listed:any={conversation_key:'helper',name:'Helper',purpose:'Checks the project.',can_write:true}
 Object.assign(f.state,{activeTabId:tab.tabId,chatTabs:{[tab.tabId]:tab}})
 f.agentSetup={reach:'team',starts_on_own:true,automations:[
  {tab:'helper',kind:'Schedule',name:'Daily report',line:'every day',on:true},
  {tab:'helper',kind:'Watcher',name:'New issue',line:'when detected',on:true},
  {tab:'helper',kind:'Watcher',name:'Paused watcher',line:'paused',on:false},
 ]}
 await act(async()=>root.render(<ProjectAgentTabs tabs={[tab]} listed={[listed]} canonicalTabId="main" projectName="Example" projectId="example" allowSideChats opening={false} surface="work" onOrder={async()=>{}} onRename={async()=>{}} onOpen={f.opened} onCloseTab={()=>{}} onSelectTab={()=>{}}/>))
 const header=host.querySelector('[data-agent-header]')!
 const clocks=header.querySelectorAll('.lucide-clock')
 expect(clocks).toHaveLength(1)
 expect(clocks[0].classList.contains('invisible')).toBe(false)
 const clock=header.querySelector<HTMLButtonElement>('[aria-label="2 enabled automations"]')!
 expect(clock.textContent).toBe('2')
 expect(clock.title).toContain('Schedule: Daily report')
 expect(clock.title).toContain('Watcher: New issue')
 expect(clock.title).not.toContain('Paused watcher')
 expect(clock.title).not.toContain('Shared with team')
 await act(async()=>clock.click())
 const dialog=document.querySelector('[role="dialog"][aria-label="Automations for Helper"]')!
 expect(dialog.querySelector('[aria-label="Schedules"]')?.textContent).toContain('Daily report')
 expect(dialog.querySelector('[aria-label="Watchers"]')?.textContent).toContain('New issue')
 expect(dialog.textContent).not.toContain('Paused watcher')
 expect(dialog.textContent).not.toContain('Remove agent')
 await act(async()=>document.dispatchEvent(new KeyboardEvent('keydown',{key:'Escape',bubbles:true})))
 expect(document.querySelector('[role="dialog"]')).toBeNull()
 expect(clock.getAttribute('aria-expanded')).toBe('false')
})

// #2812: New/Fork share one body-portal shell; none may expand to the window. #6198: an empty chat's start options open them.
it('bounds and centers the agent creation shell across its modes without changing create or cancel',async()=>{
 await act(async()=>root.render(<Harness entry="header"/>))
 const bounded=(name:string)=>{
  const dialog=document.querySelector<HTMLDivElement>(`[role="dialog"][aria-label="${name}"]`)!
  expect(dialog).toBeTruthy()
  expect(dialog.style.width).toBe('28rem')
  expect(dialog.style.maxWidth).toBe('calc(100vw - 2rem)')
  expect(dialog.style.maxHeight).toBe('calc(100vh - 2rem)')
  expect(dialog.classList.contains('overflow-y-auto')).toBe(true)
  expect(dialog.dataset.themeSurface).toBe('dialog')
  expect(dialog.parentElement?.classList.contains('items-center')).toBe(true)
  expect(dialog.parentElement?.classList.contains('justify-center')).toBe(true)
  expect(dialog.parentElement?.parentElement).toBe(document.body)
  return dialog
 }
 expect(host.querySelector('[data-testid="work-chat-tab-strip"]')).toBeNull()
 expect(host.querySelector('[data-testid="work-more-tabs"]')).toBeNull()
 const start=(option:string)=>act(async()=>window.dispatchEvent(new CustomEvent(AGENT_START_OPTION_EVENT,{detail:{projectId:'example',tabId:'empty',option}})))
 await start('fork')
 bounded('Fork existing agent')
 await act(async()=>document.querySelector<HTMLButtonElement>('[role="dialog"] [aria-label="Close"]')!.click())
 await start('name')
 bounded('Name this agent')
 await click('Cancel')
 expect(document.querySelector('[role="dialog"]')).toBeNull()
 expect(f.opened).not.toHaveBeenCalled()
 expect(f.closed).not.toHaveBeenCalled()
 await start('name')
 const input=bounded('Name this agent').querySelector<HTMLInputElement>('[aria-label="Agent name"]')!
 await act(async()=>{
  Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,'value')!.set!.call(input,'Research')
  input.dispatchEvent(new Event('input',{bubbles:true}))
 })
 await click('Save')
 expect(f.opened).toHaveBeenCalledOnce()
 expect(f.opened).toHaveBeenCalledWith('Research')
 // The named agent replaces the empty chat it was started from.
 expect(f.closed).toHaveBeenCalledWith('empty')
 expect(document.querySelector('[role="dialog"]')).toBeNull()
})

it('keeps the listed worker tree through connection activation and partial tab restoration (#7923)', async () => {
 const names = ['main', 'one', 'two']
 const listed = names.map(name => ({ conversation_key: name, name, can_write: true, pinned: true,
   is_default_agent: name === 'main', forked_from: name === 'main' ? undefined : 'main' }))
 const source = (here: boolean) => {
   const crew = useCrewAgentsStore.getState()
   return sidebarAgentSource(true, here, crew.projectId === 'example', crew.restoringTabs, true)
 }
 useCrewAgentsStore.getState().set('other', 'Other', [], false)
 expect(source(false)).toBe('listed')
 expect(source(true)).toBe('listed')
 for (const count of [1, 2, 3]) {
   const tabs = names.slice(0, count).map(name => ({ tabId: name, name, metadata: {
     agentProfileId: 'work', agentProfileProjectId: 'example', agentProfileConversationKey: name, agentProfileTabCanWrite: true,
   } }))
   Object.assign(f.state, { activeTabId: 'main', chatTabs: Object.fromEntries(tabs.map(tab => [tab.tabId, tab])) })
   await act(async () => root.render(<ProjectAgentTabs restoringTabs={count < 3}
     tabs={tabs as React.ComponentProps<typeof ProjectAgentTabs>['tabs']}
     listed={listed as React.ComponentProps<typeof ProjectAgentTabs>['listed']}
     canonicalTabId="main" projectName="Example" projectId="example" allowSideChats opening={false}
     surface="work" onOrder={async()=>{}} onRename={async()=>{}} onOpen={f.opened} onCloseTab={()=>{}} onSelectTab={()=>{}}/>))
   expect(source(true)).toBe(count < 3 ? 'listed' : 'live')
 }
 expect(useCrewAgentsStore.getState().agents.filter(a => a.forkedFrom === 'main').map(a => a.key)).toEqual(['one','two'])
})

// #3092: hiding is a sidebar preference for owned agents, not a change to the tab or its saved order.
// #4046 (owner, 25 Nov): Main hides like any agent; a teammate's agent never does.
it('projects sidebar hiding only for owned agents and keeps the selected tab in order', async()=>{
 const names=['main','visible','hidden-first','hidden-second','teammate']
 const tabs=names.map(name=>({tabId:name,name,metadata:{agentProfileId:'work',agentProfileProjectId:'example',agentProfileConversationKey:name,agentProfileTabCanWrite:name!=='teammate',...(name==='teammate'?{agentProfileTabOwnerID:'peer',agentProfileTabOwnerName:'Teammate'}:{})}}))
 const listed=tabs.map(({tabId,name})=>({conversation_key:tabId,name,can_write:tabId!=='teammate',is_default_agent:tabId==='main',pinned:tabId==='visible'}))
 const writePreference=vi.fn(async()=>{})
 const page=()=> <ProjectAgentTabs tabs={tabs as React.ComponentProps<typeof ProjectAgentTabs>['tabs']} listed={listed as React.ComponentProps<typeof ProjectAgentTabs>['listed']} canonicalTabId="main" projectName="Example" projectId="example" allowSideChats opening={false} surface="work" onOrder={async()=>{}} onSetSidebarHidden={writePreference} onRename={async()=>{}} onOpen={f.opened} onCloseTab={()=>{}} onSelectTab={()=>{}}/>
 for(const activeTabId of ['visible','hidden-second']){
  Object.assign(f.state,{activeTabId,chatTabs:Object.fromEntries(tabs.map(tab=>[tab.tabId,tab]))})
  await act(async()=>root.render(page()))
  const rows=useCrewAgentsStore.getState().agents
  expect(rows.map(row=>row.tabId)).toEqual(names)
  expect(rows.filter(row=>row.sidebarHidden).map(row=>row.tabId)).toEqual(['main','hidden-first','hidden-second'])
  expect(rows.find(row=>row.tabId==='main')?.actions?.setSidebarHidden).toBeTypeOf('function')
  expect(rows.find(row=>row.tabId==='teammate')?.actions?.setSidebarHidden).toBeUndefined()
  expect(host.querySelector('[data-testid="work-chat-tab-strip"]')).toBeNull()
  expect(host.querySelector('[data-testid="work-more-tabs"]')).toBeNull()
 }
 await act(async()=>useCrewAgentsStore.getState().agents.find(row=>row.tabId==='hidden-second')?.actions?.setSidebarHidden?.(false))
 expect(writePreference).toHaveBeenCalledExactlyOnceWith('hidden-second',false)
 expect(f.state.activeTabId).toBe('hidden-second')
})

it('omits All tools and keeps Terminal in Connections only when offered', async () => {
 const menu: ProductPanel<WorkWorkspaceView>[] = [
  { id: 'files', label: 'Files', icon: BookOpen },
  { id: 'database', label: 'Database', icon: BookOpen },
  { id: 'shell', label: 'Terminal', icon: BookOpen },
  ...panels,
 ]
 const page = (available: ProductPanel<WorkWorkspaceView>[]) => <WorkContextPanel
   workspacePath="Crew/example" projectId="example" panels={available} onOpen={f.opened} />
 await act(async () => root.render(page(menu)))
 expect(host.querySelector('footer')).toBeNull()
 expect(host.querySelector('[data-testid="context-more"]')).toBeNull()
 await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="context-connections"]')!.click())
 expect(host.querySelector('h2')?.textContent).toContain('Connections')
 expect(host.textContent).toContain('Database')
 expect(host.textContent).toContain('Terminal')
 expect(host.querySelector('[data-testid="context-all-tools"]')).toBeNull()
 await click('Terminal')
 expect(f.opened).toHaveBeenCalledWith('shell')
 await act(async () => root.render(page(menu.filter(item => item.id !== 'shell'))))
 expect(host.textContent).not.toContain('Terminal')
})

// #6300: Give it a name on an empty local chat renames that chat in place instead of creating a second one and prompting to remove "New chat".
it('renames the empty New chat in place when Give it a name submits locally', async () => {
 const emptyTab = {
  tabId: 'empty',
  name: 'New chat',
  sessionId: 'sess-empty',
  metadata: { mode: 'multi-agent', agentProfileId: 'work', agentProfileProjectId: 'example', agentProfileConversationKey: 'example:chat:empty', agentProfileTabCanWrite: true },
 }
 const rename = vi.fn(async () => true)
 const discard = vi.fn()
 await act(async () => root.render(
  <ProjectAgentTabs
   tabs={[emptyTab as React.ComponentProps<typeof ProjectAgentTabs>['tabs'][number]]}
   listed={[{ conversation_key: 'example:chat:empty', name: 'New chat', can_write: true, pinned: true } as React.ComponentProps<typeof ProjectAgentTabs>['listed'][number]]}
   canonicalTabId="main"
   projectName="Example"
   projectId="example"
   allowSideChats
   opening={false}
   surface="work"
   onOrder={async () => {}}
   onRename={rename}
   onOpen={f.opened}
   onCloseTab={f.closed}
   onDiscardEmptyTab={discard}
   onSelectTab={() => {}}
  />,
 ))
 await act(async () => window.dispatchEvent(new CustomEvent(AGENT_START_OPTION_EVENT, { detail: { projectId: 'example', tabId: 'empty', option: 'name' } })))
 const input = document.querySelector<HTMLInputElement>('[role="dialog"] [aria-label="Agent name"]')!
 await act(async () => {
  Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, 'Research')
  input.dispatchEvent(new Event('input', { bubbles: true }))
 })
 await click('Save')
 expect(rename).toHaveBeenCalledOnce()
 expect(rename).toHaveBeenCalledWith(emptyTab, 'Research')
 expect(f.opened).not.toHaveBeenCalled()
 expect(f.closed).not.toHaveBeenCalled()
 expect(discard).not.toHaveBeenCalled()
 expect(document.querySelector('[role="dialog"]')).toBeNull()
})
