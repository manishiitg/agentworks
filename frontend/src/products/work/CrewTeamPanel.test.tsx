// @vitest-environment happy-dom
import { afterEach, expect, it, vi } from 'vitest'
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { CrewTeamPanel } from './CrewTeamPanel'
import { openTerminalConversation } from './terminalConversationSelection'
import { openTeammateAgent } from './openTeammateAgent'
afterEach(() => { vi.clearAllMocks(); vi.restoreAllMocks() })
Object.assign(globalThis,{IS_REACT_ACT_ENVIRONMENT:true})
const f=vi.hoisted(()=>({navigate:vi.fn(),desktop:vi.fn()}))
vi.mock('../../utils/appNavigation',()=>({openAppProduct:(...args:unknown[])=>f.navigate(...args)}))
vi.mock('../../stores/useAuthStore',()=>({useAuthStore:Object.assign((select:any)=>select({user:{id:'member'}}),{getState:()=>({user:{id:'member'}})})}))
vi.mock('../../stores/useWorkspaceConnectionStore',()=>({getWorkspaceScopedStorageKey:(key:string)=>key,useWorkspaceConnectionStore:Object.assign((select:any)=>select({activeWorkspaceId:'mac'}),{getState:()=>({activeWorkspaceId:'mac'})})}))
vi.mock('./AgentSharingRow',()=>({teamAgentChatTab:vi.fn()}))
vi.mock('../../utils/openAgentTab',()=>({openAgentTab:vi.fn()}))
vi.mock('./MacSharedAgents',()=>({openCrewAccess:vi.fn(),openCrewFilesFolder:vi.fn()}))
vi.mock('./terminalConversationSelection',()=>({openTerminalConversation:vi.fn(),closeTerminalConversation:vi.fn()}))
vi.mock('./openTeammateAgent',()=>({openTeammateAgent:vi.fn()}))
vi.mock('../../stores/useChatStore',()=>({useChatStore:Object.assign((select:any)=>select({chatTabs:{}}),{getState:()=>({chatTabs:{},addToast:vi.fn()})})}))
vi.mock('../../utils/agentPurposeDraft',()=>({fillAskFromMyAgentDraft:vi.fn(),fillLastAgentDraft:vi.fn(()=>true)}))
vi.mock('../../components/chat/chatTabName',()=>({ownerShortName:(v:string)=>v}))
vi.mock('../../services/api',()=>({default:{post:vi.fn()},getAuthToken:()=>'',getApiBaseUrl:()=>'',getDesktopApiBaseUrl:()=>'',onAuthTokenChange:()=>()=>{}}))
vi.mock('./teamApi',()=>({useTeamTab:()=>({}),teamAgentFor:vi.fn()}))
vi.mock('./TeamPanel',()=>({TeamPanel:({agents,onAsk}:any)=><>{agents.map((row:any)=><button key={row.id} onClick={()=>onAsk(row)}>{row.name}</button>)}</>}))
// Owner, 15 Dec 12:28: a teammate's agent whose chat you can't read is never opened; the click drafts an ask in your own
// agent instead. Both an app agent and a native (terminal) one.
it('drafts an ask in your own agent for a teammate agent whose chat is private',async()=>{
 const {fillLastAgentDraft}=await import('../../utils/agentPurposeDraft')
 for(const kind of ['agent','terminal']){
  const agent={id:'native',key:'native',kind,name:'Review',mine:false,owner_id:'peer',chat_private_line:'Peer keeps this chat private.'}
  const team:any={target:{project:'crew',connection:'server'},view:{panel_kind:'mac_team',team:{on:true},agents:[agent],reachable:[{agent_id:'native',name:'Review',person:'Peer',kind:'agent',address:'agent:peer/review',place:'mac',online:true}]}}
  const host=document.createElement('div'),root=createRoot(host)
  await act(async()=>root.render(<CrewTeamPanel scope="s" projectId="crew" team={team}/>))
  await act(async()=>host.querySelector('button')!.click())
  expect(fillLastAgentDraft).toHaveBeenCalledWith('crew','Ask Peer’s Review: ')
  expect(openTerminalConversation).not.toHaveBeenCalled()
  expect(openTeammateAgent).not.toHaveBeenCalled()
  await act(async()=>root.unmount())
  vi.clearAllMocks()
 }
})

// #4940 (owner, 30 Nov): online server projects with co-owners / linked Teams (team.on=false, server-classified)
// render the same Team panel UI as regular Teams instead of a separate sidebar toggle.
it('renders the Team panel for a server project with an online Team when team.on is false',async()=>{
 const peer={agent_id:'peer-1',kind:'agent',name:'Lead',person:'Owner',person_id:'owner',address:'seat:owner/lead',chat_share:'live',place:'server',online:true,activity:'running'}
 const team:any={target:{project:'crew',connection:'server'},view:{team:{on:false,name:'Project'},panel_kind:'online_team',agents:[{id:'peer-1',key:'crew:chat:lead',mine:false,owner_id:'owner',chat_share:'live'}],reachable:[peer]}}
 const host=document.createElement('div'),root=createRoot(host)
 try {
  await act(async()=>root.render(<CrewTeamPanel scope="s" projectId="crew" team={team}/>))
  expect(host.textContent).toContain('Lead')
  await act(async()=>host.querySelector('button')!.click())
  expect(openTeammateAgent).toHaveBeenCalledWith('crew','crew:chat:lead','owner')
 } finally {await act(async()=>root.unmount())}
})
