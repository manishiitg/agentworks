// @vitest-environment happy-dom
import { afterEach, expect, it, vi } from 'vitest'
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
Object.assign(globalThis,{IS_REACT_ACT_ENVIRONMENT:true})
const host=document.createElement('div');document.body.append(host)
const root=createRoot(host)
const render=async()=>act(async()=>root.render(<TeamAgentAsk tabId="watch"/>))
const textbox=()=>host.querySelector('textarea')!
const type=async(value:string)=>act(async()=>{Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype,'value')!.set!.call(textbox(),value);textbox().dispatchEvent(new Event('input',{bubbles:true}))})
import { openTeammateAgent } from './openTeammateAgent'
import { TeammateChatIdentity, TeammateFullChatBanner } from './TeammateChatIdentity'
import { SharedChatComposer, TeamAgentAsk, TeammateAsk } from './TeamAgentAsk'
import { closeTerminalConversation, useTerminalConversationSelection } from './terminalConversationSelection'
import { useChatShareLines } from './ChatEmptyState'
import { useCrewWorksElsewhere } from './CrewWorksElsewhere'
const f=vi.hoisted(()=>({tabs:{} as Record<string,any>,events:{} as Record<string,any[]>,runtimes:{} as Record<string,any>,open:vi.fn(),navigate:vi.fn(),ask:vi.fn(),post:vi.fn(),pairSend:vi.fn().mockResolvedValue({}),toast:vi.fn(),refresh:vi.fn().mockResolvedValue(undefined),team:{} as any,identity:1}))
vi.mock('../../stores/useChatStore',()=>({useChatStore:Object.assign((select:any)=>select({chatTabs:f.tabs,tabEvents:f.events,activeSessionsCache:[],sessionRuntimeStates:f.runtimes}),{getState:()=>({chatTabs:f.tabs,tabEvents:f.events,activeSessionsCache:[],sessionRuntimeStates:f.runtimes,addToast:f.toast,getTabEvents:(sid:string)=>f.events[sid]||[],addTabEvents:(sid:string,rows:any[])=>{f.events[sid]=[...(f.events[sid]||[]),...rows]},patchTabEvents:(sid:string,fn:(rows:any[])=>any[])=>{f.events[sid]=fn(f.events[sid]||[])}}),setState:(patch:any)=>{if(patch.sessionRuntimeStates)f.runtimes=patch.sessionRuntimeStates}})}))
vi.mock('../../components/chat/AgentCard',()=>({useCrewAgentsStore:{getState:()=>({projectId:'crew',closed:[]})}}))
vi.mock('../../stores/useAuthStore',()=>({useAuthStore:(select:any)=>select({user:{id:'viewer',username:'priya'}})}))
vi.mock('../../utils/agentPurposeDraft',()=>({fillLastAgentDraft:()=>true,fillAskFromMyAgentDraft:(...args:unknown[])=>{f.ask(...args);return true}}))
vi.mock('../../utils/appNavigation',()=>({openAppProduct:(...args:unknown[])=>f.navigate(...args)}))
vi.mock('../../utils/openAgentTab',()=>({openAgentTab:(id:string)=>f.open(id)}))
vi.mock('../../utils/chatIdentity',()=>({captureChatIdentity:()=>f.identity,isChatIdentityCurrent:(value:number)=>value===f.identity,getAccountScopedStorageKey:(k:string)=>k,onChatIdentityInvalidate:()=>()=>{}}))
vi.mock('../../stores/useConnectedWorkStore',()=>({hasDesktopConnections:()=>true,useConnectedWorkStore:{getState:()=>({refresh:f.refresh})}}))
vi.mock('../../services/api',()=>({default:{post:(...args:unknown[])=>f.post(...args)},getAuthToken:()=>'',getApiBaseUrl:()=>'',getDesktopApiBaseUrl:()=>'',onAuthTokenChange:()=>()=>{}}))
vi.mock('./teamApi',()=>({useTeamTab:()=>f.team,teamAgentFor:(rows:any[])=>rows?.find(row=>row.id==='peer'),crewChatPresence:vi.fn().mockResolvedValue({people:[]}),crewPairAction:vi.fn().mockResolvedValue({ok:true}),crewPairManage:vi.fn().mockResolvedValue({ok:true}),crewPairQueue:vi.fn().mockResolvedValue({messages:[]}),crewPairSend:(...args:unknown[])=>f.pairSend(...args),crewPairCancelQueued:vi.fn().mockResolvedValue({cancelled:true}),teamFailure:(e:unknown)=>({code:(e as {code?:string})?.code||'',message:e instanceof Error?e.message:'failed'})}))
afterEach(async()=>{await act(async()=>root.render(null));closeTerminalConversation();vi.clearAllMocks();f.tabs={};f.events={};f.runtimes={};f.team={};f.identity=1;f.pairSend.mockReset().mockResolvedValue({});vi.unstubAllGlobals()})
it('opens the exact observed teammate tab rather than Main or a different Crew with the same key',()=>{
 f.tabs={wrong:{tabId:'wrong',metadata:{agentProfileProjectId:'other',agentProfileConversationKey:'native',agentProfileTabCanWrite:false}},main:{tabId:'main',metadata:{agentProfileProjectId:'crew',agentProfileConversationKey:'native',agentProfileTabCanWrite:true}},peer:{tabId:'peer-tab',metadata:{agentProfileProjectId:'crew',agentProfileConversationKey:'crew:team:native',agentProfileTabCanWrite:false,agentProfileTabOwnerID:'colleague'}}}
 openTeammateAgent('crew','native','colleague');expect(f.open).toHaveBeenCalledWith('peer-tab')
})
// An older side-chat answer marked a person's own schedule chat can_write=false; it still gets no teammate gate.
it('does not apply a teammate-private gate or ask box to own schedule history',async()=>{
 f.tabs.watch={metadata:{agentProfileProjectId:'crew',agentProfileTabCanWrite:false,agentProfileTabOwnerID:'viewer',agentProfileConversationKey:'crew:schedule:job'}}
 f.team={view:{team:{on:false},agents:[]}}
 function Gate(){const line=useChatShareLines('watch');return <><span>{line.private||'own-history-visible'}</span><TeamAgentAsk tabId="watch"/></>}
 await act(async()=>root.render(<Gate/>));expect(host.textContent).toContain('own-history-visible');expect(host.querySelector('textarea')).toBeNull()
})

// Owner T17 screenshot: the header kept the last own agent while viewing a peer.
// Owner, 6 Dec (#6065): Pair is for people, messages are for agents. Not paired, the bottom box asks about the chat
// through your own In-team agent and never messages the teammate's agent.
it('identifies the observed person and Mac in one line and asks about the chat through my own agent, never theirs',async()=>{
 f.tabs.watch={name:'Peer agent',metadata:{agentProfileId:'work',agentProfileProjectId:'crew',agentProfileTabCanWrite:false,agentProfileTabOwnerID:'colleague',agentProfileTabOwnerName:'Colleague',agentProfileConversationKey:'peer-native'}}
 f.tabs.own={tabId:'own',name:'My previous agent',lastAccessedAt:20,metadata:{agentProfileId:'work',agentProfileProjectId:'crew',agentProfileTabCanWrite:true,agentProfileTabOwnerID:'viewer'}}
 f.team={target:{project:'crew'},view:{team:{on:true},agents:[{id:'peer',name:'Peer agent',owner_name:'Colleague',place:'mac',activity:'running',in_team:true}],reachable:[{agent_id:'peer',online:true,address:'agent:colleague/review',chat_readable:true}]}}
 const both=()=>act(async()=>root.render(<><TeammateChatIdentity tabId="watch"/><TeamAgentAsk tabId="watch"/></>))
 await both()
 const header=host.querySelector('[data-agent-header]')!
 expect(header.textContent).toContain('Peer agent');expect(header.textContent).toContain('Colleague');expect(header.textContent).toContain('Working');expect(header.textContent).not.toContain('My previous agent')
 // #2971: return to the exact previous own chat, not the peer or Main.
 f.tabs.main={tabId:'main',name:'Main',lastAccessedAt:10,metadata:{agentProfileId:'work',agentProfileProjectId:'crew',agentProfileIsDefaultAgent:true,agentProfileTabOwnerID:'viewer'}}
 await act(async()=>host.querySelector<HTMLButtonElement>('[aria-label="Back to My previous agent"]')!.click())
 expect(f.open).toHaveBeenLastCalledWith('own')
 delete f.tabs.own;delete f.tabs.main.lastAccessedAt
 await act(async()=>root.render(<TeammateChatIdentity tabId="watch"/>))
 await act(async()=>host.querySelector<HTMLButtonElement>('[aria-label="Back to Main"]')!.click())
 expect(f.open).toHaveBeenLastCalledWith('main')
 // No own agent open here: Back opens the project and the server picks its default agent (#4046: Main is not special).
 delete f.tabs.main
 await act(async()=>root.render(<TeammateChatIdentity tabId="watch"/>))
 await act(async()=>host.querySelector<HTMLButtonElement>('[aria-label="Back"]')!.click())
 expect(f.navigate).toHaveBeenCalledWith({surface:'work',id:'crew'})
 // None of my agents in this Team: no box at all, so nothing can reach the teammate's agent.
 await act(async()=>root.render(null));await both()
 expect(host.querySelector('textarea')).toBeNull()
 // With one of my agents in the Team, the box asks it about the chat.
 f.team.view.agents.push({id:'helper',name:'Helper',mine:true,in_team:true,address:'agent:viewer/helper'})
 f.post.mockReset();f.post.mockResolvedValue({data:{inbox_id:'inbox-2',message_id:'m2',delivery:'delivered'}})
 await act(async()=>root.render(null));await both()
 await type('What did it work on last?')
 await act(async()=>host.querySelector('form')!.dispatchEvent(new Event('submit',{bubbles:true,cancelable:true})))
 expect(f.post).toHaveBeenCalledWith('/api/external/v1/call',expect.objectContaining({arguments:expect.objectContaining({action:'ask',target:'agent:viewer/helper',message:expect.stringContaining('What did it work on last?')})}),expect.anything())
 expect(JSON.stringify(f.post.mock.calls)).not.toContain('"target":"agent:colleague/review"')
 // The answer shows in a panel above the box and stays through a Team view reload.
 const panel=()=>host.querySelector('[data-testid="quick-answer-panel"]')
 expect(panel()!.textContent).toContain('What did it work on last?')
 const reach=f.team.view.reachable;f.team.view.reachable=[];await both();expect(panel()).not.toBeNull();f.team.view.reachable=reach
 // It also stays open when the Team view draws this box again from scratch, until dismissed.
 await act(async()=>root.render(null));await both();expect(panel()).not.toBeNull()
})

// #3661: asking your own agent from the Team panel goes straight to it; while it runs, Send is Stop, and Stop names
// only your own ask. #6067: a teammate's agent is asked by your own In-team agent, never messaged by you directly.
it('asks my own agent directly, a teammate agent only through my own agent, and stops only my own ask',async()=>{
 f.post.mockResolvedValue({data:{inbox_id:'inbox-0',message_id:'m0',delivery:'delivered'}})
 await act(async()=>root.render(<TeammateAsk target={{project:'crew'} as any} address="agent:colleague/review" name="Peer agent" person="Colleague" where="the server" online enabled scope="relay" own={[{name:'Helper',address:'agent:viewer/helper',runtime:{}}]}/>))
 await type('Is the release ready?')
 await act(async()=>host.querySelector('form')!.dispatchEvent(new Event('submit',{bubbles:true,cancelable:true})))
 expect(f.post).toHaveBeenCalledWith('/api/external/v1/call',expect.objectContaining({arguments:expect.objectContaining({action:'ask',target:'agent:viewer/helper',message:expect.stringContaining('agent:colleague/review')})}),expect.anything())
 expect(JSON.stringify(f.post.mock.calls)).not.toContain('"target":"agent:colleague/review"')
 await act(async()=>root.render(null))
 f.post.mockReset().mockResolvedValue({data:{inbox_id:'inbox-1',message_id:'m1',delivery:'delivered'}})
 await act(async()=>root.render(<TeammateAsk target={{project:'crew'} as any} address="agent:colleague/review" name="Peer agent" where="the server" online enabled scope="panel" self/>))
 await type('Is the release ready?')
 await act(async()=>host.querySelector('form')!.dispatchEvent(new Event('submit',{bubbles:true,cancelable:true})))
 expect(f.post).toHaveBeenCalledWith('/api/external/v1/call',expect.objectContaining({name:'messages',arguments:expect.objectContaining({action:'ask',target:'agent:colleague/review',message:'Is the release ready?'})}),expect.anything())
 f.post.mockResolvedValue({data:{stopped:true,line:'You stopped your ask.'}})
 await act(async()=>host.querySelector<HTMLButtonElement>('[aria-label="Stop your ask"]')!.click())
 expect(f.post).toHaveBeenLastCalledWith('/api/external/v1/call',expect.objectContaining({arguments:{action:'stop',inbox_id:'inbox-1',message_id:'m1'}}),expect.anything())
 expect(host.querySelector('[aria-label="Stop your ask"]')).toBeNull()
})

// #2758 & #4947: a teammate's observed transcript or a live Mac-relayed chat must not be replaced by the
// viewer's own Mac/web working-copy gate or its move button.
it('does not apply my working-copy move gate to a teammate I am watching or my live Mac-relayed chat',async()=>{
 f.tabs.watch={metadata:{agentProfileTabCanWrite:false,agentProfileTabOwnerID:'colleague'}}
 f.tabs.own={metadata:{agentProfileTabCanWrite:true,agentProfileTabOwnerID:'viewer'}}
 f.tabs.macOwn={metadata:{agentProfileTabCanWrite:true,agentProfileTabOwnerID:'viewer',agentProfileChatLocation:'mac'}}
 f.team={view:{team:{where:'mac'}},target:{project:'crew'}}
 function Gate(){const peer=useCrewWorksElsewhere('crew','watch');const own=useCrewWorksElsewhere('crew','own');const macOwn=useCrewWorksElsewhere('crew','macOwn');return <span>{peer.elsewhere||'peer-history'} / {own.elsewhere||'own-history'} / {macOwn.elsewhere||'mac-live'}</span>}
 await act(async()=>root.render(<Gate/>))
 expect(host.textContent).toBe('peer-history / mac / mac-live')
 f.team.view.team.where='web';f.team.target.connection='saved'
 await act(async()=>root.render(<Gate/>))
 expect(host.textContent).toBe('peer-history / web / mac-live')
})

// Owner, 28 Nov (replacing #2975's "Hidden still offers Fork"): Fork shows only when the server says the viewer may
// fork it now. A chat hidden after the list was read is still refused by the server without touching the watched tab.
it('offers Fork only when the server allows it and shows a later Hidden refusal without touching the watched chat',async()=>{
 f.tabs.watch={name:'Peer agent',metadata:{agentProfileProjectId:'crew',agentProfileTabCanWrite:false,agentProfileTabOwnerID:'peer',agentProfileConversationKey:'peer-chat'}}
 f.team={target:{project:'remote-crew',connection:'saved',localProject:'crew'},view:{agents:[{id:'peer',name:'Peer agent',owner_name:'Colleague',place:'mac',in_team:true}]}}
 const request=vi.fn().mockResolvedValue({ok:false,json:async()=>({error:{message:"This chat is hidden. You can't fork it."}})})
 vi.stubGlobal('fetch',request)
 await act(async()=>root.render(<TeammateChatIdentity tabId="watch"/>))
 expect(host.querySelector('[aria-label="Fork Peer agent to my Mac"]')).toBeNull()
 f.team.view.agents[0]={...f.team.view.agents[0],can_fork:true}
 await act(async()=>root.render(<TeammateChatIdentity tabId="watch" key="allowed"/>))
 await act(async()=>host.querySelector<HTMLButtonElement>('[aria-label="Fork Peer agent to my Mac"]')!.click())
 expect(request).not.toHaveBeenCalled()
 // The first-visit "How a teammate's chat works" explainer is also a dialog in the header, so target the Fork one.
 const forkDialog=()=>document.querySelector('[role="dialog"][aria-label="Fork Peer agent"]')
 const submit=()=>[...forkDialog()!.querySelectorAll<HTMLButtonElement>('button')].find(button=>button.textContent==='Fork to my Mac')!
 await act(async()=>submit().click())
 expect(document.querySelector('[role="alert"]')?.textContent).toContain('chat is hidden')
 expect(request).toHaveBeenCalledWith('/api/crew-teams/crew/agent-fork-local?self=1&async=1',expect.objectContaining({method:'POST',body:JSON.stringify({agent_id:'peer',name:'Peer agent'})}))
 expect(f.tabs.watch.metadata.agentProfileConversationKey).toBe('peer-chat');expect(f.open).not.toHaveBeenCalled()
 request.mockResolvedValue({ok:true,json:async()=>({id:'job-1',stage:'done',percent:100,result:{accepted:true,snapshot_at:'2026-11-17T05:00:00Z',project_id:'crew',conversation_key:'crew:chat:copy'}})})
 await act(async()=>submit().click())
 expect(forkDialog()?.textContent).toContain('Copied from the version saved')
 expect(f.refresh).toHaveBeenCalledWith(true)
 await act(async()=>[...forkDialog()!.querySelectorAll<HTMLButtonElement>('button')].find(button=>button.textContent==='Done')!.click())
})

// #4940: server-project co-owner chats (team.on=false, agent.in_team=true) show the live chat and "the server" header,
// never "not available to you now" or "another computer".
it('shows a server-project co-owner chat when team.on is false and backend admits the agent',async()=>{
 f.tabs.watch={name:'Co-owner agent',metadata:{agentProfileProjectId:'crew',agentProfileTabCanWrite:false,agentProfileTabOwnerID:'colleague',agentProfileConversationKey:'crew:chat:helper'}}
 f.team={target:{project:'crew'},view:{team:{on:false},agents:[{id:'peer',name:'Co-owner agent',owner_name:'Colleague',place:'server',in_team:true,chat_share:'live'},{id:'own',mine:true,in_team:true,name:'My agent',address:'agent:viewer/own'}],reachable:[{agent_id:'peer',address:'agent:colleague/peer',online:true,chat_readable:true,chat_share:'live'}]}}
 function Probe(){const lines=useChatShareLines('watch');return <><span data-testid="private">{lines.private||'visible'}</span><TeammateChatIdentity tabId="watch"/><TeamAgentAsk tabId="watch"/></>}
 await act(async()=>root.render(<Probe/>))
 expect(host.querySelector('[data-testid="private"]')?.textContent).toBe('visible')
 expect(host.textContent).toContain('the server')
 expect(host.textContent).not.toContain('another computer')
 expect(textbox().disabled).toBe(false)
})

// Owner, 7 Dec: an Only-me chat its owner is pairing with you (not in the Team) shows its chat, not a blank view.
it('shows the chat of an Only-me agent its owner is pairing with you',async()=>{
 f.tabs.watch={name:'Paired agent',metadata:{agentProfileProjectId:'crew',agentProfileTabCanWrite:false,agentProfileTabOwnerID:'colleague',agentProfileConversationKey:'crew:chat:paired'}}
 f.team={target:{project:'crew'},view:{team:{on:true},agents:[{id:'peer',name:'Paired agent',owner_name:'Colleague',place:'mac',in_team:false,can_pair_write:true,chat_private_line:'Colleague keeps this chat private.'}],reachable:[]}}
 function Probe(){const lines=useChatShareLines('watch');return <span data-testid="private">{lines.private||'visible'}</span>}
 await act(async()=>root.render(<Probe/>))
 expect(host.querySelector('[data-testid="private"]')?.textContent).toBe('visible')
 // #7216: a personal view invite survives a downgrade from participation.
 const peer=f.team.view.agents[0]
 f.team.view.agents=[{...peer,can_pair_write:false,chat_invited:true,chat_private_line:''}]
 await act(async()=>root.render(<Probe/>))
 expect(host.querySelector('[data-testid="private"]')?.textContent).toBe('visible')
 f.team.view.agents=[]
 await act(async()=>root.render(<Probe/>))
 expect(host.querySelector('[data-testid="private"]')?.textContent).not.toBe('visible')
})

// #4976 & #5108: Pairing (online) hides Quick answer / Use my agent, shows the live box,
// announces when the owner stops pairing on a shared chat, and locks cleanly on a private chat.
it('hides Quick answer and Use my agent while Pairing is live and announces when the owner stops it',async()=>{
 f.tabs.watch={name:'Peer agent',metadata:{agentProfileId:'work',agentProfileProjectId:'crew',agentProfileTabCanWrite:false,agentProfileTabOwnerID:'colleague',agentProfileTabOwnerName:'Colleague',agentProfileConversationKey:'peer-native'}}
 f.team={target:{project:'crew'},view:{team:{on:true},agents:[{id:'peer',name:'Peer agent',owner_name:'Colleague',place:'mac',activity:'idle',in_team:true,can_pair_write:true,chat_share:''},{id:'helper',name:'Helper',mine:true,in_team:true,address:'agent:viewer/helper'}],reachable:[{agent_id:'peer',online:true,chat_readable:true,address:'agent:colleague/review'}]}}
 await render()
 expect(host.querySelector('[role="radiogroup"]')).toBeNull()
 // Owner, 9 Dec: no "You're pairing" strip; the live box is the Pairing mode (the header intro explains it once).
 expect(host.querySelector('[data-testid="teammate-mode-strip"]')).toBeNull()
 expect(host.querySelector('[data-testid="team-ask-input"]')).toBeTruthy()
 expect(host.textContent).not.toContain('Quick answer')
 expect(host.textContent).not.toContain('Use my agent')
 // Owner stops Pairing on shared chat: teammate sees aligned revert notice.
 f.team={...f.team,view:{...f.team.view,agents:[{...f.team.view.agents[0],can_pair_write:false,chat_share:''},f.team.view.agents[1]],reachable:[{...f.team.view.reachable[0]}]}}
 await render()
 expect(host.querySelector('[role="status"]')?.textContent).toContain('Colleague stopped pairing — teammates can still ask and read this chat.')
 // Owner, 7 Dec (Pairing / Ask / Private): a readable chat you aren't pairing in is Ask mode.
 expect(host.querySelector('[data-testid="teammate-mode-strip"][data-mode="ask"]')).toBeTruthy()
 // Owner starts Pairing back on: notice clears and live composer returns.
 f.team={...f.team,view:{...f.team.view,agents:[{...f.team.view.agents[0],can_pair_write:true,chat_share:''},f.team.view.agents[1]],reachable:[{...f.team.view.reachable[0]}]}}
 await render()
 expect(host.querySelector('[role="status"]')).toBeNull()
 expect(host.querySelector('[data-testid="team-ask-input"]')).toBeTruthy()
 // Owner stops Pairing on a private (not in_team) chat: teammate sees locked private card instead of Ask box.
 f.team={...f.team,view:{...f.team.view,agents:[{...f.team.view.agents[0],in_team:false,can_pair_write:false,chat_share:''},f.team.view.agents[1]],reachable:[]}}
 await render()
 expect(host.querySelector('[role="status"]')?.textContent).toContain('This chat is private again')
 expect(host.textContent).toContain('Back to my chat')
 expect(host.querySelector('[data-testid="teammate-mode-strip"][data-mode="private"]')).toBeTruthy()
})

// #5070: Chat together clears the box and paints an optimistic team_pair bubble immediately on send
// (deduped by client_message_id), and rolls back + restores the draft if the send fails.
it('paints an optimistic Chat together bubble immediately on send and rolls back on failure',async()=>{
 let rejectSend!: (reason?: unknown) => void
 f.pairSend.mockImplementationOnce(() => new Promise((_resolve, reject) => { rejectSend = reject }))
 f.tabs.watch={name:'Peer agent',sessionId:'sess-pair',metadata:{agentProfileId:'work',agentProfileProjectId:'crew',agentProfileTabCanWrite:false,agentProfileTabOwnerID:'colleague',agentProfileTabOwnerName:'Colleague',agentProfileConversationKey:'peer-native'}}
 f.team={target:{project:'crew'},view:{team:{on:true},agents:[{id:'peer',name:'Peer agent',owner_name:'Colleague',place:'mac',activity:'idle',in_team:true,can_pair_write:true,chat_share:'write'}],reachable:[{agent_id:'peer',online:true,chat_readable:true,address:'agent:colleague/review',can_pair_write:true}]}}
 await render()
 await type('Ship it')
 await act(async()=>{host.querySelector('form')!.dispatchEvent(new Event('submit',{bubbles:true,cancelable:true}))})
 // Immediately cleared and staged in the tab transcript before crewPairSend settles.
 expect(textbox().value).toBe('')
 expect(textbox().disabled).toBe(false)
 expect(f.events['sess-pair']).toHaveLength(1)
 const staged=f.events['sess-pair'][0]
 const meta=staged.data.data.metadata
 expect(meta.source).toBe('team_pair')
 expect(meta.sender_label).toBe('priya')
 expect(meta.provisional).toBe(true)
 expect(f.pairSend).toHaveBeenCalledWith({project:'crew'},'peer','Ship it',meta.client_message_id,undefined,'steer')
 // On failure, provisional bubble is removed and draft is restored.
 await act(async()=>{rejectSend(new Error('Mac offline'))})
 expect(f.events['sess-pair']).toHaveLength(0)
 expect(textbox().value).toBe('Ship it')
 expect(host.querySelector('[role="alert"]')?.textContent).toContain('Mac offline')
})


// #7811: a project seat is not a Pair invitation, even with a matching tab ID.
it('sends through the project binding without joining or writing to a personal Pair', async () => {
 const {crewPairQueue} = await import('./teamApi')
 const sendProject = vi.fn().mockResolvedValue(undefined)
 await act(async () => root.render(<SharedChatComposer tabId="watch" agentId="peer" target={{project:'crew'}}
  name="Shared" person="Project owners" place="online" working sendProject={sendProject} onPairEnded={vi.fn()} />))
 await type('What changed?')
 await act(async () => {host.querySelector('form')!.dispatchEvent(new Event('submit',{bubbles:true,cancelable:true}))})
 expect(sendProject).toHaveBeenCalledWith('What changed?', [], expect.any(String), 'steer')
 await type('Next question')
 await act(async () => {textbox().dispatchEvent(new KeyboardEvent('keydown',{key:'Enter',metaKey:true,bubbles:true,cancelable:true}))})
 expect(sendProject).toHaveBeenLastCalledWith('Next question', [], expect.any(String), 'queue')
 expect(host.textContent).not.toContain('Next question')
 expect(crewPairQueue).not.toHaveBeenCalled()
 expect(f.pairSend).not.toHaveBeenCalled()
})

it('shows clickable Next steps card in live paired chats without Dismiss or Turn off, and sends via crewPairSend', async () => {
 const { resetDismissedNextStepsForTest } = await import('../../components/chat/NextStepsCard')
 resetDismissedNextStepsForTest()
 f.tabs.watch = { tabId: 'watch', sessionId: 'sess-pair-next' }
 f.runtimes['sess-pair-next'] = {
  next_card: {
   event_id: 'ev-pair-next',
   summary: 'Synced summary.',
   question: 'Pick next step?',
   options: [{ text: 'Proceed now' }, { text: 'Hold off' }],
  },
  next_card_waiting: true,
  observed_at: '2026-12-14T06:00:00Z',
 }
 await act(async () => root.render(<SharedChatComposer tabId="watch" sessionId="sess-pair-next" agentId="peer" target={{ project: 'crew' }}
  name="Team Module Manager" person="Manish" place="Mac" working={false} onPairEnded={vi.fn()} />))
 const card = host.querySelector('[data-testid="next-steps-card"]')
 expect(card?.textContent).toContain('Pick next step?')
 expect(card?.querySelector('button[aria-label="Dismiss"]')).toBeNull()
 expect(card?.querySelector('[data-testid="next-steps-turn-off"]')).toBeNull()
 const firstOption = card!.querySelector<HTMLButtonElement>('[data-testid="next-steps-option"]')!
 await act(async () => { firstOption.click() })
 expect(f.pairSend).toHaveBeenCalledWith({ project: 'crew' }, 'peer', 'Proceed now', expect.any(String), undefined, 'steer')
 expect(host.querySelector('[data-testid="next-steps-card"]')).toBeNull()
 resetDismissedNextStepsForTest()
})

// #8491: an unregistered or unpaired co-owner chat in a shared online project (both team.on false and team.on true)
// opens view-only with owner label and no typing, and immediately locks when co_owner_read_ids drops the role.
it('renders an unregistered online project co-owner chat view-only for both team.on true and false, and locks on role revocation (#8491)', async () => {
 f.tabs.watch = {
  name: 'Release plan',
  sessionId: 'sess-bob',
  metadata: {
   agentProfileId: 'work',
   agentProfileProjectId: 'crew',
   agentProfileTabCanWrite: false,
   agentProfileCoOwnerRead: true,
   agentProfileTabOwnerID: 'bob',
   agentProfileTabOwnerName: 'Bob Smith',
   agentProfileConversationKey: 'crew:chat:bob-unreg',
  },
 }
 function Probe() {
  const lines = useChatShareLines('watch')
  return <><span data-testid="private">{lines.private || 'visible'}</span><TeammateChatIdentity tabId="watch" /><TeamAgentAsk tabId="watch" /></>
 }
 for (const teamOn of [false, true]) {
  f.team = {
   target: { project: 'crew' },
   view: {
    panel_kind: 'online_team',
    co_owner_read_ids: ['bob'],
    team: { on: teamOn },
    people: [
     { user_id: 'viewer', name: 'Alice', note: 'owner', you: true },
     { user_id: 'bob', name: 'Bob', note: teamOn ? '' : 'co-owner', you: false },
    ],
    agents: [],
    reachable: [],
   },
  }
  await act(async () => root.render(<Probe />))
  expect(host.querySelector('[data-testid="private"]')?.textContent).toBe('visible')
  const header = host.querySelector('[data-agent-header]')!
  expect(header.textContent).toContain('Release plan')
  expect(header.textContent).toContain('Bob')
  expect(header.textContent).toContain('the server')
  expect(header.querySelector('[data-mode="view"]')?.textContent).toContain('View only')
  const strip = host.querySelector('[data-testid="teammate-mode-strip"][data-mode="view"]')!
  expect(strip.textContent).toContain('Bob')
  expect(host.querySelector('textarea')).toBeNull()
  expect(host.querySelector('[data-testid="team-ask-input"]')).toBeNull()
 }

 // Revoking co-owner role removes bob from co_owner_read_ids and locks read access immediately (even with stale tab metadata).
 f.team = {
  ...f.team,
  view: {
   ...f.team.view,
   co_owner_read_ids: [],
   people: [
    { user_id: 'viewer', name: 'Alice', note: 'owner', you: true },
    { user_id: 'bob', name: 'Bob', note: 'Team', you: false },
   ],
  },
 }
 await act(async () => root.render(<Probe />))
 expect(host.querySelector('[data-testid="private"]')?.textContent).not.toBe('visible')
 expect(host.querySelector('[data-testid="teammate-mode-strip"][data-mode="private"]')).toBeTruthy()
 expect(host.querySelector('textarea')).toBeNull()
})

// #8510: invited View-only teammate (chat_invited=true, can_pair_write=false, can_message=true) sees View only header
// and strip with no composer, asks through own agent, handles live + stale Can type <-> View only transitions, and
// revokes cleanly without granting plain co-owners Ask.
it('renders invited View-only pairing without a composer, routes questions to own agent, and handles stale downgrade/revocation (#8510)', async () => {
 f.tabs.watch = {
  name: 'Release notes',
  sessionId: 'sess-view',
  metadata: {
   agentProfileId: 'work',
   agentProfileProjectId: 'crew',
   agentProfileTabCanWrite: false,
   agentProfileTabOwnerID: 'colleague',
   agentProfileTabOwnerName: 'Owner',
   agentProfileConversationKey: 'crew:chat:release',
  },
 }
 function Probe() {
  const lines = useChatShareLines('watch')
  return <><span data-testid="private">{lines.private || 'visible'}</span><TeammateChatIdentity tabId="watch" /><TeamAgentAsk tabId="watch" /></>
 }
 f.team = {
  target: { project: 'crew' },
  view: {
   team: { on: false },
   agents: [{
    id: 'peer', name: 'Release notes', owner_name: 'Owner', place: 'mac', online: true,
    in_team: false, chat_invited: true, can_pair_write: false, can_message: true,
    address: 'agent:owner/release', examples: ['What is still needed?'], questions_only: true,
   }],
   reachable: [],
  },
 }
 await act(async () => root.render(<Probe />))
 expect(host.querySelector('[data-testid="private"]')?.textContent).toBe('visible')
 expect(host.querySelector('[data-agent-header] [data-mode="view"]')?.textContent).toContain('View only')
 expect(host.querySelector('textarea')).toBeNull()
 expect(host.querySelector('[data-testid="team-ask-input"]')).toBeNull()
 expect(host.querySelector('[data-testid="teammate-mode-strip"][data-mode="view"]')).toBeTruthy()

 // Ask through my agent drafts in the viewer's own agent chat (replies stay outside owner's conversation).
 const askBtn = [...host.querySelectorAll<HTMLButtonElement>('button')].find(btn => btn.textContent === 'Ask through my agent')!
 expect(askBtn).toBeTruthy()
 await act(async () => { askBtn.click() })
 expect(f.ask).toHaveBeenLastCalledWith('crew', 'Owner', 'Release notes', 'agent:owner/release', '')

 // Listed question pill pre-fills the exact question in the viewer's own agent chat.
 const questionBtn = [...host.querySelectorAll<HTMLButtonElement>('button')].find(btn => btn.textContent === 'What is still needed?')!
 await act(async () => { questionBtn.click() })
 expect(f.ask).toHaveBeenLastCalledWith('crew', 'Owner', 'Release notes', 'agent:owner/release', 'What is still needed?')

 // Upgrade to Can type while open: live composer appears.
 f.team = {
  ...f.team,
  view: { ...f.team.view, agents: [{ ...f.team.view.agents[0], can_pair_write: true }] },
 }
 await act(async () => root.render(<Probe />))
 expect(host.querySelector('[data-testid="team-ask-input"]')).toBeTruthy()
 expect(host.querySelector('[data-agent-header] [data-mode="pairing"]')).toBeTruthy()

 // Stale client send refused after downgrade to View only: locks out composer immediately and rolls back optimistic bubble.
 const err = Object.assign(new Error('You can only view this chat.'), { code: 'chat_not_writable' })
 f.pairSend.mockRejectedValueOnce(err)
 await type('Trying to type')
 await act(async () => { host.querySelector('form')!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true })) })
 expect(host.querySelector('textarea')).toBeNull()
 expect(f.events['sess-view']).toHaveLength(0)
 expect(host.textContent).toContain('You can only view this chat.')
 expect(host.querySelector('[data-testid="teammate-mode-strip"][data-mode="view"]')).toBeTruthy()

 // Server refreshes to View only, then later upgrades back to Can type: live composer returns cleanly.
 f.team = {
  ...f.team,
  view: { ...f.team.view, agents: [{ ...f.team.view.agents[0], can_pair_write: false, chat_invited: true, can_message: true }] },
 }
 await act(async () => root.render(<Probe />))
 expect(host.querySelector('textarea')).toBeNull()
 f.team = {
  ...f.team,
  view: { ...f.team.view, agents: [{ ...f.team.view.agents[0], can_pair_write: true, chat_invited: true, can_message: true }] },
 }
 await act(async () => root.render(<Probe />))
 expect(host.querySelector('[data-testid="team-ask-input"]')).toBeTruthy()

 // Downgrade live to View only, then revoke completely: transcript hides and Access ended strip appears.
 f.team = {
  ...f.team,
  view: { ...f.team.view, agents: [{ ...f.team.view.agents[0], can_pair_write: false, chat_invited: true, can_message: true }] },
 }
 await act(async () => root.render(<Probe />))
 expect(host.querySelector('[data-testid="teammate-mode-strip"][data-mode="view"]')).toBeTruthy()
 f.team = {
  ...f.team,
  view: { ...f.team.view, agents: [] },
 }
 await act(async () => root.render(<Probe />))
 expect(host.querySelector('[data-testid="private"]')?.textContent).not.toBe('visible')
 expect(host.querySelector('[data-testid="teammate-mode-strip"][data-mode="private"]')?.textContent).toContain('Access ended')
})

// #8510 + #8491: co-owner overlap gets Ask only while explicitly invited View only; removing the invitation keeps co-owner read without Ask.
it('grants Ask to a co-owner only while invited View only and drops Ask when the invitation is removed (#8510)', async () => {
 f.tabs.watch = {
  name: 'Shared project chat',
  sessionId: 'sess-coowner',
  metadata: {
   agentProfileId: 'work',
   agentProfileProjectId: 'crew',
   agentProfileTabCanWrite: false,
   agentProfileCoOwnerRead: true,
   agentProfileTabOwnerID: 'bob',
   agentProfileTabOwnerName: 'Bob',
   agentProfileConversationKey: 'crew:chat:bob-plan',
  },
 }
 function Probe() {
  const lines = useChatShareLines('watch')
  return <><span data-testid="private">{lines.private || 'visible'}</span><TeamAgentAsk tabId="watch" /></>
 }
 f.team = {
  target: { project: 'crew' },
  view: {
   panel_kind: 'online_team',
   co_owner_read_ids: ['bob'],
   team: { on: true },
   people: [{ user_id: 'viewer', name: 'Alice', you: true }, { user_id: 'bob', name: 'Bob', you: false }],
   agents: [{ id: 'peer', name: 'Shared project chat', owner_name: 'Bob', place: 'server', online: true, in_team: true, chat_invited: true, can_pair_write: false, can_message: true, address: 'agent:bob/plan' }],
   reachable: [],
  },
 }
 await act(async () => root.render(<Probe />))
 expect(host.querySelector('[data-testid="private"]')?.textContent).toBe('visible')
 expect(host.textContent).toContain('Ask through my agent')
 expect(host.querySelector('textarea')).toBeNull()

 // Owner sets Pairing to Off: co-owner still reads the chat, but Ask through my agent disappears.
 f.team = {
  ...f.team,
  view: {
   ...f.team.view,
   agents: [{ id: 'peer', name: 'Shared project chat', owner_name: 'Bob', place: 'server', online: true, in_team: false, chat_invited: false, can_pair_write: false, can_message: false }],
  },
 }
 await act(async () => root.render(<Probe />))
 expect(host.querySelector('[data-testid="private"]')?.textContent).toBe('visible')
 expect(host.textContent).not.toContain('Ask through my agent')
 expect(host.textContent).toContain('Back to my chat')
 expect(host.querySelector('textarea')).toBeNull()
})

// #8903 §4: under view.unified_share, full-chat receiver shows honest Read & reply / View only banners
// without "Pairing" jargon, locks immediately on timer expiry or pair_expired, and offers Switch to Ask / Ask separately
// only when Ask is independently enabled.
it('renders Unified Share full-chat banners, countdown, expiry lock with Switch to Ask, View only Ask separately, and Mac offline (#8903)', async () => {
 f.tabs.watch = {
  name: 'Release Agent',
  sessionId: 'sess-unified',
  metadata: {
   agentProfileId: 'work',
   agentProfileProjectId: 'crew',
   agentProfileTabCanWrite: false,
   agentProfileTabOwnerID: 'sam',
   agentProfileTabOwnerName: 'Sam',
   agentProfileConversationKey: 'crew:chat:release',
  },
 }
 const futureExpiry = new Date(Date.now() + 28 * 60_000).toISOString()
 function Probe() {
  return <><TeammateChatIdentity tabId="watch" /><TeammateFullChatBanner tabId="watch" /><TeamAgentAsk tabId="watch" /></>
 }

 // 1. Full chat · Read & reply with active timer: shows "Read & reply", countdown, live composer, no "Pairing".
 f.team = {
  target: { project: 'crew' },
  view: {
   unified_share: true,
   team: { on: true, name: 'Ops' },
   agents: [{
    id: 'peer', name: 'Release Agent', owner_name: 'Sam', place: 'server', online: true,
    in_team: true, shared: true, chat_invited: true, can_pair_write: true, can_message: true,
    address: 'agent:sam/release', pair_expires_at: futureExpiry,
   }],
   reachable: [{ agent_id: 'peer', online: true, address: 'agent:sam/release', chat_readable: true }],
  },
 }
 await act(async () => root.render(<Probe />))
 const banner = host.querySelector('[data-testid="full-chat-banner"]')!
 expect(banner.textContent).toContain("In Sam's live chat")
 expect(banner.textContent).toContain('Read & reply')
 expect(banner.querySelector('[data-testid="full-chat-countdown"]')?.textContent).toMatch(/⏱ \d+m left/)
 expect(host.querySelector('[data-agent-header] [data-mode="pairing"]')?.textContent).toContain('Read & reply')
 expect(host.textContent).not.toContain('Pairing')
 expect(host.querySelector('[data-testid="team-ask-input"]')).toBeTruthy()

 // 2. Temporary timer expires (pair_expired refusal on send): locks composer immediately and offers Switch to Ask.
 const expiredErr = Object.assign(new Error('This shared session ended.'), { code: 'pair_expired' })
 f.pairSend.mockRejectedValueOnce(expiredErr)
 await type('Late message')
 await act(async () => { host.querySelector('form')!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true })) })
 expect(host.querySelector('[data-testid="team-ask-input"]')).toBeNull()
 expect(host.querySelector('[data-testid="shared-session-ended"]')?.textContent).toContain('This shared session ended.')
 const switchBtn = host.querySelector<HTMLButtonElement>('[data-testid="switch-to-ask-button"]')!
 expect(switchBtn).toBeTruthy()
 await act(async () => { switchBtn.click() })
 expect(useTerminalConversationSelection.getState().selection?.kind).toBe('ask')
 expect(useTerminalConversationSelection.getState().selection?.askAgent?.address).toBe('agent:sam/release')
 closeTerminalConversation()

 // 3. Client-side timer expiry while open locks immediately and omits Switch to Ask when Ask is disabled.
 const pastExpiry = new Date(Date.now() - 5_000).toISOString()
 f.team = {
  target: { project: 'crew' },
  view: {
   unified_share: true,
   team: { on: true, name: 'Ops' },
   agents: [{
    id: 'peer', name: 'Release Agent', owner_name: 'Sam', place: 'server', online: true,
    in_team: true, shared: false, chat_invited: true, can_pair_write: true, can_message: false,
    pair_expires_at: pastExpiry,
   }],
   reachable: [],
  },
 }
 await act(async () => root.render(<Probe />))
 expect(host.querySelector('[data-testid="team-ask-input"]')).toBeNull()
 expect(host.querySelector('[data-testid="full-chat-banner"]')?.getAttribute('data-mode')).toBe('expired')
 expect(host.querySelector('[data-testid="shared-session-ended"]')?.textContent).toContain('This shared session ended.')
 expect(host.querySelector('[data-testid="switch-to-ask-button"]')).toBeNull()

 // 3b. Expired View-only share stays locked on "This shared session ended." (never leaks into View only).
 f.team = {
  target: { project: 'crew' },
  view: {
   unified_share: true,
   team: { on: true, name: 'Ops' },
   agents: [{
    id: 'peer', name: 'Release Agent', owner_name: 'Sam', place: 'server', online: true,
    in_team: false, shared: false, chat_invited: true, can_pair_write: false, can_message: false,
    pair_expires_at: pastExpiry,
   }],
   reachable: [],
  },
 }
 await act(async () => root.render(<Probe />))
 expect(host.querySelector('[data-testid="shared-session-ended"]')?.textContent).toContain('This shared session ended.')
 expect(host.querySelector('[data-testid="ask-separately-button"]')).toBeNull()

 // 4. Fresh unexpired View-only share clears prior expired state: no composer, "View only" banner, quiet "Ask separately" opens Direct Ask.
 f.team = {
  target: { project: 'crew' },
  view: {
   unified_share: true,
   team: { on: true, name: 'Ops' },
   agents: [{
    id: 'peer', name: 'Release Agent', owner_name: 'Sam', place: 'server', online: true,
    in_team: false, shared: true, chat_invited: true, can_pair_write: false, can_message: true,
    address: 'agent:sam/release',
   }],
   reachable: [],
  },
 }
 await act(async () => root.render(<Probe />))
 expect(host.querySelector('textarea')).toBeNull()
 expect(host.querySelector('[data-testid="full-chat-banner"]')?.textContent).toContain("In Sam's live chat")
 expect(host.querySelector('[data-testid="full-chat-banner"]')?.textContent).toContain('View only')
 const askSep = host.querySelector<HTMLButtonElement>('[data-testid="ask-separately-button"]')!
 expect(askSep).toBeTruthy()
 await act(async () => { askSep.click() })
 expect(useTerminalConversationSelection.getState().selection?.kind).toBe('ask')
 closeTerminalConversation()

 // 5. Mac offline while Read & reply: shows honest Mac-offline note without "Pairing".
 f.team = {
  target: { project: 'crew' },
  view: {
   unified_share: true,
   team: { on: true, name: 'Ops' },
   agents: [{
    id: 'peer', name: 'Release Agent', owner_name: 'Sam', place: 'mac', online: false,
    in_team: true, shared: false, chat_invited: true, can_pair_write: true, can_message: true,
    address: 'agent:sam/release',
   }],
   reachable: [{ agent_id: 'peer', online: false, address: 'agent:sam/release', chat_readable: true }],
  },
 }
 await act(async () => root.render(<Probe />))
 expect(host.querySelector('[data-testid="full-chat-banner"]')?.textContent).toContain("Sam's Mac is offline — can't reply right now")
 expect(host.querySelector('[data-testid="full-chat-offline-notice"]')?.textContent).toContain("Sam's Mac is offline — can't reply right now.")
 expect(host.textContent).not.toContain('Pairing')
})
