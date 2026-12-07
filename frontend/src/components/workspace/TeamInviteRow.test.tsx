// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, expect, it, vi } from 'vitest'
import { TeamInviteLine, TeamInviteProvider } from './TeamInviteRow'
import { answerTeamInvite, type TeamInvite } from '../../products/work/teamApi'
import { desktopRequest } from '../../services/desktopConnections'
import { openSidebarProject } from './SidebarServerGroup'
import { useProjectMenuHistoryStore, connectedWorkHistoryScope } from '../../stores/useProjectMenuHistoryStore'
vi.mock('../../services/desktopConnections',()=>({desktopRequest:vi.fn()}))
let listed:TeamInvite[]=[],mac=true,person='first'
vi.mock('../../products/work/teamApi',()=>({answerTeamInvite:vi.fn(),useTeamInvites:()=>listed}))
vi.mock('./SidebarServerGroup',()=>({openSidebarProject:vi.fn()}))
const ws=vi.hoisted(()=>({id:'local'}))
vi.mock('../../stores/useConnectedWorkStore',()=>({hasDesktopConnections:()=>mac}))
vi.mock('../../stores/useAuthStore',()=>({useAuthStore:(select:any)=>select({user:{id:person}})}))
vi.mock('../../stores/useWorkspaceConnectionStore',()=>({getRawActiveWorkspaceId:()=>ws.id,getWorkspaceScopedStorageKey:(key:string)=>key,useWorkspaceConnectionStore:(select:any)=>select({activeWorkspaceId:ws.id})}))
Object.assign(globalThis,{IS_REACT_ACT_ENVIRONMENT:true})
const host=document.createElement('div');document.body.append(host);const root=createRoot(host)
const invite=(id:string):TeamInvite=>({project_id:id,name:`Team ${id}`,owner_name:'Teammate',connection:'saved',can_add_to_mac:true,notice:{line:`Teammate invited you to Team ${id} · 3 people · 4 agents`,multiple:'{count} Team invites · {names}',joined:`Joined Team ${id} · its own project · available online`,join:'Join',decline:'Decline',join_all:'Join all',review:'Review',open:'Open',connection_required:'Connect the server first.'}})
const page=()=><TeamInviteProvider><main data-app-shell><TeamInviteLine/><input aria-label="Chat draft"/></main></TeamInviteProvider>
const click=async(label:string,scope:ParentNode=host)=>{const button=[...scope.querySelectorAll<HTMLButtonElement>('button')].find(b=>b.textContent===label||b.textContent?.startsWith(label));expect(button).toBeTruthy();await act(async()=>button!.click())}
const place={where:'Where should Team one live on this Mac?',new_folder:'New folder',choose_folder:'Choose a folder…',choose_hint:'a project you already have, or any folder',choose_another:'Choose another folder',place_question:'Where should it go in your menu?',pin_question:'Pin it with your other projects?',pin:'Pin',add_to_section:'Add to section',new_section:'New section…',leave:'Leave'}
const macInvite=(id:string)=>{const one=invite(id);one.notice={...one.notice!,...place};return one}
afterEach(()=>{act(()=>root.render(null));listed=[];mac=true;person='first';ws.id='local';vi.clearAllMocks();vi.useRealTimers();localStorage.clear();useProjectMenuHistoryStore.setState({pinned:{},sections:{}})})

// #2849 / owner 7 Dec: no modal or inert shell; on the Mac the invite asks where the Team lives, and New folder shows
// its full path before the click.
it('joins into a new folder whose path is shown first, then opens only on request',async()=>{
 listed=[macInvite('one')]
 vi.mocked(desktopRequest).mockImplementation(async(_path,method)=>(method==='GET'?{folder:'/example/AgentWorks/Team one'}:{project_id:'local-copy',notice:'Joined Team one · its own project · files syncing to /example/AgentWorks/Team one'}) as never)
 await act(async()=>root.render(page()))
 expect(host.textContent).toContain('Where should Team one live on this Mac?')
 expect([...host.querySelectorAll('button')].some(b=>b.textContent==='Join')).toBe(false)
 expect(document.querySelector('[role="dialog"]')).toBeNull()
 expect(host.querySelector('main')!.inert).not.toBe(true)
 expect(host.querySelector<HTMLInputElement>('[aria-label="Chat draft"]')!.disabled).toBe(false)
 expect(host.textContent).toContain('/example/AgentWorks/Team one')
 await click('New folder')
 expect(desktopRequest).toHaveBeenCalledWith('/saved/crew-teams/one/join','POST',{new:true})
 expect(vi.mocked(desktopRequest).mock.calls.filter(([,method])=>method==='GET')).toHaveLength(1)
 expect(answerTeamInvite).not.toHaveBeenCalled()
 expect(host.querySelector('[role="status"]')?.textContent).toContain('files syncing to /example/AgentWorks/Team one')
 expect(openSidebarProject).not.toHaveBeenCalled()
 await click('Open')
 expect(openSidebarProject).toHaveBeenCalledWith('crew','local-copy')
})
// #5525: no local-only Not now button; Decline answers on the server and answered state resets across identity scopes.
it('declines an invite on the server without a Not now button and resets across identity scopes',async()=>{
 mac=false;listed=[invite('one')]
 await act(async()=>root.render(page()))
 expect([...host.querySelectorAll('button')].some(b=>b.textContent==='Not now')).toBe(false)
 await click('Decline')
 expect(answerTeamInvite).toHaveBeenCalledExactlyOnceWith(listed[0],false)
 expect(host.textContent).not.toContain('Team one')
 person='second';await act(async()=>root.render(page()))
 expect(host.textContent).toContain('invited you')
 await click('Decline');ws.id='other';await act(async()=>root.render(page()))
 expect(host.textContent).toContain('invited you')
})
it('reviews several invites in place and joins each once on web without declining',async()=>{
 mac=false;listed=[invite('a'),invite('b')]
 await act(async()=>root.render(page()))
 expect(host.textContent).toContain('2 Team invites · Team a, Team b')
 expect(host.querySelector('[aria-label^="Team invite:"]')).toBeNull()
 await click('Review')
 expect(host.querySelectorAll('[aria-label^="Team invite:"]')).toHaveLength(2)
 await click('Join all')
 expect(answerTeamInvite).toHaveBeenCalledTimes(2)
 expect(answerTeamInvite).toHaveBeenNthCalledWith(1,listed[0],true)
 expect(answerTeamInvite).toHaveBeenNthCalledWith(2,listed[1],true)
 expect(host.querySelector('[role="status"]')?.textContent).toContain('available online')
 expect(desktopRequest).not.toHaveBeenCalled()
})
it('keeps a failed invite retryable and fades the successful receipt without hiding other invites',async()=>{
 vi.useFakeTimers();mac=false;listed=[invite('a')]
 vi.mocked(answerTeamInvite).mockRejectedValueOnce(new Error('Unavailable')).mockResolvedValue(undefined)
 await act(async()=>root.render(page()))
 await click('Join');expect(host.querySelector('[role="alert"]')?.textContent).toContain('Unavailable')
 await click('Join');expect(host.querySelector('[role="alert"]')).toBeNull()
 expect(host.querySelector('[role="status"]')).not.toBeNull()
 await act(async()=>vi.advanceTimersByTime(8000))
 expect(host.querySelector('[role="status"]')).toBeNull()
 listed=[invite('a'),invite('new')];await act(async()=>root.render(page()))
 expect(host.querySelector('[aria-label="Team invite: Team new"]')).not.toBeNull()
})

// #5277 / owner 7 Dec: Choose a folder… on one of the person's projects links it (the server previews), and a person who
// uses sections is asked where the joined project goes in the menu.
it('links a chosen project folder and puts the joined project in a section',async()=>{
 localStorage.setItem('auth-storage',JSON.stringify({state:{user:{id:'first'}}}))
 const scope=connectedWorkHistoryScope()
 useProjectMenuHistoryStore.setState({sections:{[scope]:[{id:'clients',name:'Clients',items:[]}]},pinned:{}})
 Object.assign(window,{electronAPI:{pickWorkflowFolder:vi.fn(async()=>'/example/shop')}})
 listed=[macInvite('one')]
 vi.mocked(desktopRequest).mockImplementation(async(path,method)=>(method==='GET'?(String(path).includes('folder=')?{kind:'link',folder:'/example/shop',project_id:'shop',name:'Shop app',confirm:'Shop app joins the Team Team one.',use:'Join with this project'}:{folder:'/example/AgentWorks/Team one'}):{project_id:'shop',notice:'Shop app is now in the Team one.'}) as never)
 await act(async()=>root.render(page()))
 await click('Choose a folder…')
 expect(desktopRequest).toHaveBeenCalledWith('/saved/crew-teams/one/join?name=Team%20one&folder=%2Fexample%2Fshop','GET')
 expect(host.textContent).toContain('Shop app joins the Team Team one.')
 await click('Join with this project')
 expect(desktopRequest).toHaveBeenCalledWith('/saved/crew-teams/one/join','POST',{folder:'/example/shop'})
 expect(host.querySelector('[role="status"]')?.textContent).toContain('Where should it go in your menu?')
 await click('Add to section ▾')
 await click('Clients')
 expect(useProjectMenuHistoryStore.getState().sections[scope][0].items).toEqual([JSON.stringify(['local','crew','shop'])])
 expect(host.querySelector('[role="status"]')).toBeNull()
})
