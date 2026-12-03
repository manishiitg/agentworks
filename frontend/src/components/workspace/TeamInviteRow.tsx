import { Avatar } from '../ui/Avatar'
import { createContext, useContext, useEffect, useRef, useState, type ReactNode } from 'react'
import { desktopRequest } from '../../services/desktopConnections'
import { answerTeamInvite, useTeamInvites, type TeamInvite, type TeamJoinProject } from '../../products/work/teamApi'
import { openSidebarProject } from './SidebarServerGroup'
import { productRoutePath } from '../../utils/productRoutes'
import { hasDesktopConnections } from '../../stores/useConnectedWorkStore'
import { getRawActiveWorkspaceId, useWorkspaceConnectionStore } from '../../stores/useWorkspaceConnectionStore'
import { useAuthStore } from '../../stores/useAuthStore'
import { useTeamInviteNotice } from './teamInviteNotice'

const inviteKey = (invite: TeamInvite) => `${invite.connection || ''}:${invite.project_id}`
type Joined = {key:string;line:string;project:string;connection:string;invite:TeamInvite}
type InvitesState = {invites:TeamInvite[];waiting:TeamInvite[];busy:boolean;error:string;joined?:Joined;join:(invite:TeamInvite,localProject?:string)=>Promise<void>;projects:(invite:TeamInvite)=>Promise<TeamJoinProject[]>;joinAll:()=>Promise<void>;notNow:(invite:TeamInvite)=>void;decline:(invite:TeamInvite)=>Promise<void>}
const TeamInvitesContext = createContext<InvitesState|undefined>(undefined)
const log=(action:'join'|'not_now'|'decline'|'join_all'|'use_project',project?:string)=>console.info('[TEAM_JOIN]',{event:'invite_line',action,...(project?{project}:{})})

export function TeamInviteProvider({ children }: { children: ReactNode }) {
 const person=useAuthStore(state=>state.user?.id),workspace=useWorkspaceConnectionStore(state=>state.activeWorkspaceId)
 return <ScopedTeamInvites key={JSON.stringify([person,workspace])}>{children}</ScopedTeamInvites>
}
function ScopedTeamInvites({children}:{children:ReactNode}) {
 const invites=useTeamInvites()
 const [hidden,setHidden]=useState<Record<string,true>>({}),[declined,setDeclined]=useState<Record<string,true>>({})
 const [busy,setBusy]=useState(false),[error,setError]=useState(''),[joined,setJoined]=useState<Joined>()
 const active=useRef(true),working=useRef(false)
 useEffect(()=>{active.current=true;return()=>{active.current=false}},[])
 useEffect(()=>{useTeamInviteNotice.setState({count:invites.length});return()=>useTeamInviteNotice.setState({count:0})},[invites.length])
 useEffect(()=>{const keys=new Set(invites.map(inviteKey));setHidden(current=>Object.keys(current).some(key=>!keys.has(key))?Object.fromEntries(Object.entries(current).filter(([key])=>keys.has(key))):current)},[invites])
 useEffect(()=>{if(!joined)return;const timer=setTimeout(()=>setJoined(undefined),8000);return()=>clearTimeout(timer)},[joined])
 const hide=(invite:TeamInvite)=>setHidden(current=>({...current,[inviteKey(invite)]:true}))
 const joinRoute=(invite:TeamInvite)=>{
  const workspace=getRawActiveWorkspaceId(),connection=invite.connection||(workspace!=='local'?workspace:undefined)
  if(!connection)throw new Error(invite.notice?.connection_required)
  return `/${encodeURIComponent(connection)}/crew-teams/${encodeURIComponent(invite.project_id)}/join`
 }
 // Use my project (#5277): the server lists this Mac's projects and says which can take the Team.
 const projects=async(invite:TeamInvite)=>(await desktopRequest<{projects?:TeamJoinProject[]}>(`${joinRoute(invite)}?name=${encodeURIComponent(invite.name)}`,'GET')).projects||[]
 const accept=async(invite:TeamInvite,localProject?:string)=>{
  const workspace=getRawActiveWorkspaceId(),connection=invite.connection||(workspace!=='local'?workspace:undefined)
  let project=invite.project_id,line=invite.notice?.joined||'',targetConnection=connection||workspace
  if(hasDesktopConnections()&&invite.can_add_to_mac===true){
   if(!connection)throw new Error(invite.notice?.connection_required)
   const result=await desktopRequest<{project_id:string;notice:string}>(joinRoute(invite),'POST',localProject?{local_project:localProject}:{})
   project=result.project_id;line=result.notice;targetConnection='local'
  }else await answerTeamInvite(invite,true)
  if(!active.current)return
  hide(invite);setJoined({key:inviteKey(invite),line,project,connection:targetConnection,invite})
  window.dispatchEvent(new CustomEvent('agentworks:team-updated'))
 }
 const run=async(items:TeamInvite[],all=false,localProject?:string)=>{
  if(working.current)return
  working.current=true;setBusy(true);setError('')
  log(all?'join_all':localProject?'use_project':'join',all?undefined:items[0]?.project_id)
  try{for(const invite of items){if(!active.current)break;await accept(invite,localProject)}}
  catch(cause){if(active.current)setError(cause instanceof Error?cause.message:'Could not join. Try again.')}
  finally{working.current=false;if(active.current)setBusy(false)}
 }
 // Decline is the person's answer on the server: it takes them off the Team's roster, so the invite is gone everywhere.
 const decline=async(invite:TeamInvite)=>{
  if(working.current)return
  working.current=true;setBusy(true);setError('')
  log('decline',invite.project_id)
  try{await answerTeamInvite(invite,false);if(active.current)setDeclined(current=>({...current,[inviteKey(invite)]:true}))}
  catch(cause){if(active.current)setError(cause instanceof Error?cause.message:'Could not decline. Try again.')}
  finally{working.current=false;if(active.current)setBusy(false)}
 }
 const shown=invites.filter(invite=>!declined[inviteKey(invite)])
 const waiting=shown.filter(invite=>!hidden[inviteKey(invite)])
 return <TeamInvitesContext.Provider value={{invites:shown,waiting,busy,error,joined,join:(invite,localProject)=>run([invite],false,localProject),projects,joinAll:()=>run(waiting,true),notNow:invite=>{log('not_now',invite.project_id);hide(invite)},decline}}>{children}</TeamInvitesContext.Provider>
}

/** One presentation on Mac and web; no overlay, focus capture or chat obstruction. */
export function TeamInviteLine(){
 const state=useContext(TeamInvitesContext),[review,setReview]=useState(false)
 if(!state)return null
 const {waiting,busy,joined}=state
 const copy=waiting[0]?.notice
 return <div className="relative z-40 shrink-0 text-xs" aria-label="Team invitation notices">
  {joined&&<div role="status" className="flex min-w-0 items-center gap-2 border-b border-border px-3 py-1.5"><span aria-hidden="true" className="text-emerald-500">✓</span><span className="min-w-0 flex-1 truncate" title={joined.line}>{joined.line}</span><button type="button" className="shrink-0 text-primary" onClick={()=>{if(window.electronAPI?.openDesktopConnection&&joined.connection!==getRawActiveWorkspaceId())void window.electronAPI.openDesktopConnection(joined.connection,productRoutePath({surface:'work',id:joined.project}));else openSidebarProject('crew',joined.project)}}>{joined.invite.notice?.open}</button></div>}
  {waiting.length===1?<TeamInviteRow invite={waiting[0]}/>:waiting.length>1?<>
   <div className="flex min-w-0 items-center gap-2 border-b border-border px-3 py-1.5"><span className="min-w-0 flex-1 truncate" title={waiting.map(i=>i.name).join(', ')}>{copy?.multiple.replace('{count}',String(waiting.length)).replace('{names}',waiting.map(i=>i.name).join(', '))}</span><button type="button" disabled={busy} onClick={()=>void state.joinAll()} className="shrink-0 rounded bg-primary px-2 py-0.5 text-primary-foreground disabled:opacity-50">{copy?.join_all}</button><button type="button" aria-expanded={review} onClick={()=>setReview(value=>!value)} className="shrink-0 text-muted-foreground">{copy?.review}</button></div>
   {review&&waiting.map(invite=><TeamInviteRow key={inviteKey(invite)} invite={invite}/>)}
  </>:null}
  {state.error&&<p role="alert" className="px-3 text-destructive">{state.error}</p>}
 </div>
}
/** An invite shows in one place: the top line until Not now, then here, so it stays discoverable (#5240). */
export function TeamInvites(){
 const state=useContext(TeamInvitesContext)
 const later=state?state.invites.filter(invite=>!state.waiting.includes(invite)):[]
 return later.length?<section aria-label="Team invites" className="relative z-30 shrink-0 px-2 pb-2"><h3 className="px-3 text-xs text-muted-foreground">Invites</h3>{later.map(invite=><TeamInviteRow key={inviteKey(invite)} invite={invite} later/>)}</section>:null
}
export function TeamInviteRow({invite,later=false}:{invite:TeamInvite;later?:boolean}){
 const state=useContext(TeamInvitesContext)
 const [list,setList]=useState<TeamJoinProject[]>(),[chosen,setChosen]=useState<TeamJoinProject>(),[listError,setListError]=useState('')
 const rowRef=useRef<HTMLDivElement>(null)
 useEffect(()=>{
  if(!list||chosen)return
  const onPointer=(e:MouseEvent)=>{if(rowRef.current&&!rowRef.current.contains(e.target as Node))setList(undefined)}
  const onKey=(e:KeyboardEvent)=>{if(e.key==='Escape')setList(undefined)}
  document.addEventListener('mousedown',onPointer);document.addEventListener('keydown',onKey)
  return()=>{document.removeEventListener('mousedown',onPointer);document.removeEventListener('keydown',onKey)}
 },[list,chosen])
 if(!state)return null
 const mac=hasDesktopConnections()&&invite.can_add_to_mac===true&&!!invite.notice?.use_project
 const openList=async()=>{
  if(list){setList(undefined);return}
  setListError('');setChosen(undefined)
  try{setList(await state.projects(invite))}catch(cause){setListError(cause instanceof Error?cause.message:'Could not list your projects.')}
 }
 return <>
 <div ref={rowRef} role="group" aria-label={`Team invite: ${invite.name}`} className="relative flex min-w-0 items-center gap-2 border-b border-border px-3 py-1.5 text-xs">
  <Avatar {...invite} name={invite.owner_name} connection={invite.connection} className="h-4 w-4 shrink-0 text-[8px]"/>
  <span className="min-w-0 flex-1 truncate" title={invite.notice?.line}>{invite.notice?.line}</span>
  <button type="button" disabled={state.busy} onClick={()=>void state.join(invite)} className="shrink-0 rounded bg-primary px-2 py-0.5 text-primary-foreground disabled:opacity-50">{invite.notice?.join}</button>
  {mac&&<button type="button" disabled={state.busy} aria-expanded={!!list} onClick={()=>void openList()} className="shrink-0 text-primary disabled:opacity-50">{invite.notice?.use_project} ▾</button>}
  {!later&&<button type="button" disabled={state.busy} onClick={()=>state.notNow(invite)} className="shrink-0 text-muted-foreground">{invite.notice?.not_now}</button>}
  <button type="button" disabled={state.busy} onClick={()=>void state.decline(invite)} className="shrink-0 text-muted-foreground hover:text-destructive">{invite.notice?.decline}</button>
  {list&&!chosen&&<div role="menu" aria-label={invite.notice?.use_project_title} className={later?'absolute left-0 right-0 top-full z-50 mt-1 max-h-60 overflow-y-auto rounded-md border border-border bg-popover p-1 shadow-lg':'absolute right-3 top-full z-50 mt-1 max-h-72 w-80 max-w-[calc(100vw-1.5rem)] overflow-y-auto rounded-md border border-border bg-popover p-1 shadow-lg'}>
   <p className="px-2 py-1 text-[11px] text-muted-foreground">{invite.notice?.use_project_title}</p>
   {list.length===0&&<p className="px-2 py-1 text-muted-foreground">{invite.notice?.no_projects}</p>}
   {list.map(p=><button key={p.project_id} type="button" role="menuitem" disabled={!p.can_join} onClick={()=>setChosen(p)} className="flex w-full flex-col items-start rounded px-2 py-1 text-left hover:bg-accent disabled:opacity-50 disabled:hover:bg-transparent"><span>{p.name}</span><span className="text-[11px] text-muted-foreground">{p.can_join?p.folder:p.reason}</span></button>)}
  </div>}
 </div>
 {listError&&<p role="alert" className="px-3 text-xs text-destructive">{listError}</p>}
 {chosen&&<div role="group" aria-label={chosen.use} className="border-b border-border bg-muted/40 px-3 py-2 text-xs">
  <p className="mb-1.5">{chosen.confirm}</p>
  <button type="button" disabled={state.busy} onClick={()=>{void state.join(invite,chosen.project_id);setChosen(undefined);setList(undefined)}} className="rounded bg-primary px-2 py-0.5 text-primary-foreground disabled:opacity-50">{chosen.use}</button>
  <button type="button" onClick={()=>{setChosen(undefined);setList(undefined)}} className="ml-2 text-muted-foreground">{invite.notice?.cancel}</button>
 </div>}
 </>
}
