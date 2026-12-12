// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, expect, it, vi } from 'vitest'
import { TeamInviteLine, TeamInviteProvider } from './TeamInviteRow'
import { answerTeamInvite, type TeamInvite } from '../../products/work/teamApi'
import { desktopRequest } from '../../services/desktopConnections'
import { reportClientEvent } from '../../services/clientEvents'
import { openSidebarProject } from './SidebarServerGroup'
import { useProjectMenuHistoryStore, connectedWorkHistoryScope } from '../../stores/useProjectMenuHistoryStore'
vi.mock('../../services/desktopConnections',()=>({desktopRequest:vi.fn()}))
vi.mock('../../services/clientEvents',()=>({reportClientEvent:vi.fn()}))
let listed:TeamInvite[]=[],mac=true,person='first'
vi.mock('../../products/work/teamApi',()=>({answerTeamInvite:vi.fn(),useTeamInvites:()=>listed}))
vi.mock('./SidebarServerGroup',()=>({openSidebarProject:vi.fn()}))
vi.mock('./JoinWelcome',()=>({JoinWelcome:({info}:{info:{project:string;existing?:string}})=><p data-welcome={info.project}>{info.existing}</p>}))
const ws=vi.hoisted(()=>({id:'local'}))
vi.mock('../../stores/useConnectedWorkStore',()=>({hasDesktopConnections:()=>mac}))
vi.mock('../../stores/useAuthStore',()=>({useAuthStore:(select:any)=>select({user:{id:person}})}))
vi.mock('../../stores/useWorkspaceConnectionStore',()=>({getRawActiveWorkspaceId:()=>ws.id,getWorkspaceScopedStorageKey:(key:string)=>key,useWorkspaceConnectionStore:(select:any)=>select({activeWorkspaceId:ws.id})}))
Object.assign(globalThis,{IS_REACT_ACT_ENVIRONMENT:true})
const host=document.createElement('div');document.body.append(host);const root=createRoot(host)
const copy={line:'Teammate invited you to Team one',detail:'Online project · 3 people',multiple:'{count} Team invites · {names}',joined:'Joined · available online',join:'Join',not_now:'Not now',decline:'Decline',join_all:'Join all',review:'Review',open:'Open',connection_required:'Connect the server first.',existing:'or join into a project you already have ›',new_instead:'New project instead',same_code:'Same code',search:'Search your projects',back:'Back'}
const invite=(id:string):TeamInvite=>({project_id:id,name:`Team ${id}`,owner_name:'Teammate',connection:'saved',can_add_to_mac:true,notice:{...copy}})
const page=()=><TeamInviteProvider><main data-app-shell><TeamInviteLine/><input aria-label="Chat draft"/></main></TeamInviteProvider>
const button=(label:string)=>[...host.querySelectorAll<HTMLButtonElement>('button')].find(b=>b.textContent===label||b.textContent?.startsWith(label))
const click=async(label:string)=>{const found=button(label);expect(found).toBeTruthy();await act(async()=>found!.click())}
afterEach(()=>{act(()=>root.render(null));listed=[];mac=true;person='first';ws.id='local';vi.clearAllMocks();localStorage.clear();useProjectMenuHistoryStore.setState({pinned:{},sections:{}})})

// #7510 (owner 12 Dec): one tap on the Mac makes the server's new folder, pins the project and opens it; no overlay.
it('joins in one tap on the Mac: new folder, pinned and opened',async()=>{
 localStorage.setItem('auth-storage',JSON.stringify({state:{user:{id:'first'}}}))
 listed=[invite('one')]
 vi.mocked(desktopRequest).mockResolvedValue({project_id:'local-copy',notice:'Joined Team one'} as never)
 await act(async()=>root.render(page()))
 expect(document.querySelector('[role="dialog"]')).toBeNull()
 expect(host.querySelector('main')!.inert).not.toBe(true)
 expect(reportClientEvent).toHaveBeenCalledWith('team_join',{project:'one',detail:'bar_shown'})
 await click('Join')
 expect(desktopRequest).toHaveBeenCalledExactlyOnceWith('/saved/crew-teams/one/join','POST',{new:true})
 expect(useProjectMenuHistoryStore.getState().pinned[connectedWorkHistoryScope()]).toEqual([JSON.stringify(['local','crew','local-copy'])])
 expect(openSidebarProject).toHaveBeenCalledWith('crew','local-copy')
 expect(host.querySelector('[aria-label^="Team invite:"]')).toBeNull()
 expect(host.querySelector('[data-welcome="local-copy"]')).not.toBeNull()
})
// Online projects and the website have no folder: only Join (the server's /invite accept), and Not now hides the bar.
it('joins online invites on the server and hides one on Not now',async()=>{
 mac=false;listed=[invite('a'),invite('b')]
 await act(async()=>root.render(page()))
 await click('Review')
 expect(button('or join into')).toBeUndefined()
 await click('Not now')
 expect(reportClientEvent).toHaveBeenCalledWith('team_join',{project:'a',detail:'not_now'})
 expect(host.querySelector('[aria-label="Team invite: Team a"]')).toBeNull()
 await click('Join')
 expect(answerTeamInvite).toHaveBeenCalledExactlyOnceWith(listed[1],true)
 expect(desktopRequest).not.toHaveBeenCalled()
})
// Join into a project you already have: the server's list decides which can take the Team; picking one links it.
it('joins into a project the server lists, never one that has its own Team',async()=>{
 listed=[invite('one')]
 vi.mocked(desktopRequest).mockImplementation(async(_path,method)=>(method==='GET'?{folder:'/example/AgentWorks/Team one',projects:[{project_id:'site',name:'website',folder:'/example/website',can_join:true,same_code:true},{project_id:'ops',name:'ops',can_join:false,reason:'Has its own Team'}]}:{project_id:'site',notice:'website is now in the Team'}) as never)
 await act(async()=>root.render(page()))
 await click('or join into')
 expect(desktopRequest).toHaveBeenCalledWith('/saved/crew-teams/one/join?name=Team%20one&projects=1','GET')
 expect(button('ops')!.disabled).toBe(true)
 expect(button('website')!.textContent).toContain('Same code')
 await click('website')
 expect(desktopRequest).toHaveBeenLastCalledWith('/saved/crew-teams/one/join','POST',{local_project:'site'})
 expect(openSidebarProject).toHaveBeenCalledWith('crew','site')
 expect(host.querySelector('[data-welcome="site"]')?.textContent).toBe('website')
})
