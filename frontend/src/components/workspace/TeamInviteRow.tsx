import { Avatar } from '../ui/Avatar'
import { createContext, useContext, useEffect, useRef, useState, type ReactNode } from 'react'
import { desktopRequest } from '../../services/desktopConnections'
import { answerTeamInvite, useTeamInvites, type TeamInvite, type TeamJoinPreview } from '../../products/work/teamApi'
import { openSidebarProject } from './SidebarServerGroup'
import { productRoutePath } from '../../utils/productRoutes'
import { hasDesktopConnections } from '../../stores/useConnectedWorkStore'
import { getRawActiveWorkspaceId, useWorkspaceConnectionStore } from '../../stores/useWorkspaceConnectionStore'
import { useAuthStore } from '../../stores/useAuthStore'
import { connectedWorkHistoryScope, useProjectMenuHistoryStore } from '../../stores/useProjectMenuHistoryStore'
import { connectedProjectKey } from '../../utils/connectedWorkPresentation'

const inviteKey = (invite: TeamInvite) => `${invite.connection || ''}:${invite.project_id}`
/** Where the Team lives on this Mac (owner, 7 Dec): required, New folder or a chosen folder. */
type JoinChoice = {new:true}|{folder:string}
/** place: the Joined line asks where the project goes in the menu, only when the person uses pins or sections. */
type Joined = {key:string;line:string;project:string;connection:string;invite:TeamInvite;place?:'sections'|'pins'}
type InvitesState = {waiting:TeamInvite[];busy:boolean;error:string;joined?:Joined;join:(invite:TeamInvite,choice?:JoinChoice)=>Promise<void>;newFolder:(invite:TeamInvite)=>Promise<{folder:string;moveNotice?:string}>;preview:(invite:TeamInvite,folder:string)=>Promise<TeamJoinPreview>;joinAll:()=>Promise<void>;decline:(invite:TeamInvite)=>Promise<void>;dismissJoined:()=>void}
const TeamInvitesContext = createContext<InvitesState|undefined>(undefined)
const log=(action:'join'|'decline'|'join_all'|'new_folder'|'chosen_folder'|'place_pin'|'place_section'|'place_leave',project?:string)=>console.info('[TEAM_JOIN]',{event:'invite_line',action,...(project?{project}:{})})
const macInvite=(invite:TeamInvite)=>hasDesktopConnections()&&invite.can_add_to_mac===true

export function TeamInviteProvider({ children }: { children: ReactNode }) {
 const person=useAuthStore(state=>state.user?.id),workspace=useWorkspaceConnectionStore(state=>state.activeWorkspaceId)
 return <ScopedTeamInvites key={JSON.stringify([person,workspace])}>{children}</ScopedTeamInvites>
}
function ScopedTeamInvites({children}:{children:ReactNode}) {
 const invites=useTeamInvites()
 const [answered,setAnswered]=useState<Record<string,true>>({})
 const [busy,setBusy]=useState(false),[error,setError]=useState(''),[joined,setJoined]=useState<Joined>()
 const active=useRef(true),working=useRef(false)
 useEffect(()=>{active.current=true;return()=>{active.current=false}},[])
 useEffect(()=>{const keys=new Set(invites.map(inviteKey));setAnswered(current=>Object.keys(current).some(key=>!keys.has(key))?Object.fromEntries(Object.entries(current).filter(([key])=>keys.has(key))):current)},[invites])
 // A placement question stays until answered; a plain receipt fades.
 useEffect(()=>{if(!joined||joined.place)return;const timer=setTimeout(()=>setJoined(undefined),8000);return()=>clearTimeout(timer)},[joined])
 const markAnswered=(invite:TeamInvite)=>setAnswered(current=>({...current,[inviteKey(invite)]:true}))
 const joinRoute=(invite:TeamInvite)=>{
  const workspace=getRawActiveWorkspaceId(),connection=invite.connection||(workspace!=='local'?workspace:undefined)
  if(!connection)throw new Error(invite.notice?.connection_required)
  return `/${encodeURIComponent(connection)}/crew-teams/${encodeURIComponent(invite.project_id)}/join`
 }
 // The server names New folder's path and previews a chosen folder: link the project there, or make the Team's.
 const newFolder=async(invite:TeamInvite)=>{const data=await desktopRequest<{folder?:string;move_notice?:string}>(`${joinRoute(invite)}?name=${encodeURIComponent(invite.name)}`,'GET');return {folder:data.folder||'',moveNotice:data.move_notice}}
 const preview=async(invite:TeamInvite,folder:string)=>desktopRequest<TeamJoinPreview>(`${joinRoute(invite)}?name=${encodeURIComponent(invite.name)}&folder=${encodeURIComponent(folder)}`,'GET')
 const placement=(key:string):Joined['place']=>{
  const scope=connectedWorkHistoryScope(),menu=useProjectMenuHistoryStore.getState()
  if(!scope||(menu.pinned[scope]||[]).includes(key)||(menu.sections[scope]||[]).some(sec=>sec.items.includes(key)))return undefined
  return (menu.sections[scope]||[]).length?'sections':(menu.pinned[scope]||[]).length?'pins':undefined
 }
 const accept=async(invite:TeamInvite,choice?:JoinChoice)=>{
  const workspace=getRawActiveWorkspaceId(),connection=invite.connection||(workspace!=='local'?workspace:undefined)
  let project=invite.project_id,line=invite.notice?.joined||'',targetConnection=connection||workspace
  if(macInvite(invite)){
   if(!connection)throw new Error(invite.notice?.connection_required)
   if(!choice)throw new Error(invite.notice?.where)
   const result=await desktopRequest<{project_id:string;notice:string}>(joinRoute(invite),'POST',choice)
   project=result.project_id;line=result.notice;targetConnection='local'
  }else await answerTeamInvite(invite,true)
  if(!active.current)return
  const key=connectedProjectKey(targetConnection,'crew',project)
  markAnswered(invite);setJoined({key,line,project,connection:targetConnection,invite,place:targetConnection==='local'?placement(key):undefined})
  window.dispatchEvent(new CustomEvent('agentworks:team-updated'))
 }
 const run=async(items:TeamInvite[],all=false,choice?:JoinChoice)=>{
  if(working.current)return
  working.current=true;setBusy(true);setError('')
  log(all?'join_all':!choice?'join':'new' in choice?'new_folder':'chosen_folder',all?undefined:items[0]?.project_id)
  try{for(const invite of items){if(!active.current)break;await accept(invite,choice)}}
  catch(cause){if(active.current)setError(cause instanceof Error?cause.message:'Could not join. Try again.')}
  finally{working.current=false;if(active.current)setBusy(false)}
 }
 // Decline is the person's answer on the server: it takes them off the Team's roster, so the invite is gone everywhere.
 const decline=async(invite:TeamInvite)=>{
  if(working.current)return
  working.current=true;setBusy(true);setError('')
  log('decline',invite.project_id)
  try{await answerTeamInvite(invite,false);if(active.current)markAnswered(invite)}
  catch(cause){if(active.current)setError(cause instanceof Error?cause.message:'Could not decline. Try again.')}
  finally{working.current=false;if(active.current)setBusy(false)}
 }
 const waiting=invites.filter(invite=>!answered[inviteKey(invite)])
 return <TeamInvitesContext.Provider value={{waiting,busy,error,joined,join:(invite,choice)=>run([invite],false,choice),newFolder,preview,joinAll:()=>run(waiting.filter(invite=>!macInvite(invite)),true),decline,dismissJoined:()=>setJoined(undefined)}}>{children}</TeamInvitesContext.Provider>
}

/** One presentation on Mac and web; no overlay, focus capture or chat obstruction. */
export function TeamInviteLine(){
 const state=useContext(TeamInvitesContext),[review,setReview]=useState(false)
 if(!state)return null
 const {waiting,busy,joined}=state
 const copy=waiting[0]?.notice
 // Join all only where no place is needed (the website); on the Mac each Team needs its own place.
 const joinAll=waiting.length>1&&!waiting.some(macInvite)
 return <div className="relative z-40 shrink-0 text-xs" aria-label="Team invitation notices">
  {joined&&<JoinedLine joined={joined}/>}
  {waiting.length===1?<TeamInviteRow invite={waiting[0]}/>:waiting.length>1?<>
   <div className="flex min-w-0 items-center gap-2 border-b border-border px-3 py-1.5"><span className="min-w-0 flex-1 truncate" title={waiting.map(i=>i.name).join(', ')}>{copy?.multiple.replace('{count}',String(waiting.length)).replace('{names}',waiting.map(i=>i.name).join(', '))}</span>{joinAll&&<button type="button" disabled={busy} onClick={()=>void state.joinAll()} className="shrink-0 rounded bg-primary px-2 py-0.5 text-primary-foreground disabled:opacity-50">{copy?.join_all}</button>}<button type="button" aria-expanded={review} onClick={()=>setReview(value=>!value)} className="shrink-0 text-muted-foreground">{copy?.review}</button></div>
   {review&&waiting.map(invite=><TeamInviteRow key={inviteKey(invite)} invite={invite}/>)}
  </>:null}
  {state.error&&<p role="alert" className="px-3 text-destructive">{state.error}</p>}
 </div>
}

/** After joining: Open, and where the project goes in the menu when the person uses pins or sections (owner, 7 Dec). */
function JoinedLine({joined}:{joined:Joined}){
 const state=useContext(TeamInvitesContext)!
 const scope=connectedWorkHistoryScope()
 const sections=useProjectMenuHistoryStore(s=>s.sections[scope])||[]
 const [menu,setMenu]=useState(false),[naming,setNaming]=useState<string>()
 const copy=joined.invite.notice
 const done=(action:'place_pin'|'place_section'|'place_leave')=>{log(action,joined.project);state.dismissJoined()}
 const pin=()=>{useProjectMenuHistoryStore.getState().setPinned(scope,joined.key,true);done('place_pin')}
 const toSection=(id:string)=>{useProjectMenuHistoryStore.getState().assignProjectToSection(scope,joined.key,id);done('place_section')}
 const open=()=>{if(window.electronAPI?.openDesktopConnection&&joined.connection!==getRawActiveWorkspaceId())void window.electronAPI.openDesktopConnection(joined.connection,productRoutePath({surface:'work',id:joined.project}));else openSidebarProject('crew',joined.project)}
 const text=joined.place==='sections'?`${joined.line} ${copy?.place_question||''}`:joined.place==='pins'?`${joined.line} ${copy?.pin_question||''}`:joined.line
 return <div role="status" className="relative flex min-w-0 items-center gap-2 border-b border-border px-3 py-1.5">
  <span aria-hidden="true" className="text-emerald-500">✓</span><span className="min-w-0 flex-1 truncate" title={text}>{text}</span>
  {joined.place&&<button type="button" onClick={pin} className="shrink-0 rounded bg-primary px-2 py-0.5 text-primary-foreground">{copy?.pin}</button>}
  {joined.place==='sections'&&<button type="button" aria-expanded={menu} onClick={()=>setMenu(v=>!v)} className="shrink-0 text-primary">{copy?.add_to_section} ▾</button>}
  <button type="button" className="shrink-0 text-primary" onClick={open}>{copy?.open}</button>
  {joined.place&&<button type="button" onClick={()=>done('place_leave')} className="shrink-0 text-muted-foreground">{copy?.leave}</button>}
  {menu&&<div role="menu" aria-label={copy?.add_to_section} className="absolute right-3 top-full z-50 mt-1 w-56 rounded-md border border-border bg-popover p-1 shadow-lg">
   {sections.map(sec=><button key={sec.id} type="button" role="menuitem" onClick={()=>toSection(sec.id)} className="block w-full truncate rounded px-2 py-1 text-left hover:bg-accent">{sec.name}</button>)}
   {naming===undefined?<button type="button" role="menuitem" onClick={()=>setNaming(joined.invite.name)} className="block w-full rounded px-2 py-1 text-left text-primary hover:bg-accent">{copy?.new_section}</button>
   :<form onSubmit={e=>{e.preventDefault();const id=useProjectMenuHistoryStore.getState().createSection(scope,naming);if(id)toSection(id)}}><input autoFocus aria-label={copy?.new_section} value={naming} onChange={e=>setNaming(e.target.value)} className="w-full rounded border border-border bg-background px-2 py-1"/></form>}
  </div>}
 </div>
}

export function TeamInviteRow({invite}:{invite:TeamInvite}){
 const state=useContext(TeamInvitesContext)
 const mac=macInvite(invite)&&!!invite.notice?.where
 const [path,setPath]=useState(''),[moveNotice,setMoveNotice]=useState(''),[chosen,setChosen]=useState<TeamJoinPreview>(),[refusal,setRefusal]=useState('')
 // Ask the server for New folder's path once per invite, not on every render.
 const newFolder=useRef(state?.newFolder);newFolder.current=state?.newFolder
 const latest=useRef(invite);latest.current=invite
 useEffect(()=>{if(!mac||!newFolder.current)return;let live=true;newFolder.current(latest.current).then(res=>{if(live){setPath(res.folder);setMoveNotice(res.moveNotice||'')}},()=>{});return()=>{live=false}},[mac,invite.project_id,invite.connection])
 if(!state)return null
 const choose=async()=>{
  setRefusal('');setChosen(undefined)
  const folder=await window.electronAPI?.pickWorkflowFolder?.()
  if(!folder)return
  try{setChosen(await state.preview(invite,folder))}catch(cause){setRefusal(cause instanceof Error?cause.message:'This folder can\'t take the Team. Choose another folder.')}
 }
 const decline=<button type="button" disabled={state.busy} onClick={()=>void state.decline(invite)} className="shrink-0 text-muted-foreground hover:text-destructive">{invite.notice?.decline}</button>
 if(!mac)return <div role="group" aria-label={`Team invite: ${invite.name}`} className="flex min-w-0 items-center gap-2 border-b border-border px-3 py-1.5 text-xs">
  <Avatar {...invite} name={invite.owner_name} connection={invite.connection} className="h-4 w-4 shrink-0 text-[8px]"/>
  <span className="min-w-0 flex-1 truncate" title={invite.notice?.line}>{invite.notice?.line}</span>
  {/* A Team server without the place copy yet: Join keeps the earlier new-folder behaviour on the Mac. */}
  <button type="button" disabled={state.busy} onClick={()=>void state.join(invite,macInvite(invite)?{new:true}:undefined)} className="shrink-0 rounded bg-primary px-2 py-0.5 text-primary-foreground disabled:opacity-50">{invite.notice?.join}</button>
  {decline}
 </div>
 return <div role="group" aria-label={`Team invite: ${invite.name}`} className="border-b border-border bg-muted/30 px-3 py-2 text-xs">
  {chosen?<>
   {(chosen.move_notice||moveNotice)&&<p role="note" className="mb-1 text-muted-foreground">{chosen.move_notice||moveNotice}</p>}
   <p className="mb-1">{chosen.confirm}</p>
   <p className="mb-1.5 truncate font-mono text-[11px] text-muted-foreground" title={chosen.folder}>{chosen.folder}</p>
   <div className="flex flex-wrap items-center gap-2">
    <button type="button" disabled={state.busy} onClick={()=>void state.join(invite,{folder:chosen.folder})} className="rounded bg-primary px-2 py-0.5 text-primary-foreground disabled:opacity-50">{chosen.use}</button>
    <button type="button" disabled={state.busy} onClick={()=>void choose()} className="text-muted-foreground">{invite.notice?.choose_another}</button>
   </div>
  </>:<>
   <p className="mb-1.5 flex min-w-0 items-center gap-1.5"><Avatar {...invite} name={invite.owner_name} connection={invite.connection} className="h-4 w-4 shrink-0 text-[8px]"/><span className="min-w-0 truncate" title={invite.notice?.line}>{invite.notice?.line}</span></p>
   <p className="mb-1.5">{invite.notice?.where}</p>
   {moveNotice&&<p role="note" className="mb-1.5 text-muted-foreground">{moveNotice}</p>}
   <div className="flex flex-wrap items-center gap-2">
    <button type="button" disabled={state.busy||!path} onClick={()=>void state.join(invite,{new:true})} className="flex flex-col items-start rounded-md border border-primary bg-background px-2 py-1 text-left disabled:opacity-50"><span className="font-medium">{invite.notice?.new_folder}</span><span className="font-mono text-[11px] text-muted-foreground">{path}</span></button>
    <button type="button" disabled={state.busy} onClick={()=>void choose()} className="flex flex-col items-start rounded-md border border-border bg-background px-2 py-1 text-left disabled:opacity-50"><span className="font-medium">{invite.notice?.choose_folder}</span><span className="text-[11px] text-muted-foreground">{invite.notice?.choose_hint}</span></button>
    <span className="ml-auto">{decline}</span>
   </div>
  </>}
  {refusal&&<p role="alert" className="mt-1.5 text-destructive">{refusal}</p>}
 </div>
}
