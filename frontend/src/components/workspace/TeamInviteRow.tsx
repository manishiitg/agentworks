import { Avatar } from '../ui/Avatar'
import { createContext, useContext, useEffect, useRef, useState, type ReactNode } from 'react'
import { desktopRequest } from '../../services/desktopConnections'
import { reportClientEvent } from '../../services/clientEvents'
import { answerTeamInvite, useTeamInvites, type TeamInvite } from '../../products/work/teamApi'
import { openSidebarProject } from './SidebarServerGroup'
import { productRoutePath } from '../../utils/productRoutes'
import { hasDesktopConnections } from '../../stores/useConnectedWorkStore'
import { getRawActiveWorkspaceId, useWorkspaceConnectionStore } from '../../stores/useWorkspaceConnectionStore'
import { useAuthStore } from '../../stores/useAuthStore'
import { connectedWorkHistoryScope, useProjectMenuHistoryStore } from '../../stores/useProjectMenuHistoryStore'
import { connectedProjectKey } from '../../utils/connectedWorkPresentation'
import { JoinWelcome, type JoinWelcomeInfo } from './JoinWelcome'

/** The server's words for one-tap Join (crew_team_invite_notice.go, owner 12 Dec, #7510). */
type InviteCopy = NonNullable<TeamInvite['notice']> & {detail?:string;not_now?:string;existing?:string;pick_title?:string;pick_hint?:string;search?:string;same_code?:string;new_instead?:string;back?:string;no_projects?:string;pick_failed?:string;join_failed?:string;projects_loading?:string}
/** One of the person's projects for "join into a project you already have": the server decides which can take the Team. */
export type TeamJoinProject = {project_id:string;name:string;folder?:string;can_join:boolean;reason?:string;same_code?:boolean}
/** Join makes the new folder the server proposes; the picker joins into one of the person's projects. */
type JoinChoice = {new:true}|{local_project:string}
type Joined = JoinWelcomeInfo&{key:string}
type InvitesState = {waiting:TeamInvite[];busy:boolean;error:string;joined?:Joined;join:(invite:TeamInvite,choice?:JoinChoice,existing?:string)=>Promise<void>;projects:(invite:TeamInvite)=>Promise<{folder:string;projects:TeamJoinProject[]}>;joinAll:()=>Promise<void>;notNow:(invite:TeamInvite)=>void;dismissJoined:()=>void}
const TeamInvitesContext = createContext<InvitesState|undefined>(undefined)
const inviteKey = (invite: TeamInvite) => `${invite.connection || ''}:${invite.project_id}`
const copyOf = (invite?: TeamInvite) => invite?.notice as InviteCopy|undefined
const macInvite=(invite:TeamInvite)=>hasDesktopConnections()&&invite.can_add_to_mac===true
// Only the steps the server can't see go to its log; it logs the folder, the list, the choice and the join itself.
const shownBars=new Set<string>()
const report=(event:'bar_shown'|'not_now'|'join_tapped',invite:TeamInvite,detail='')=>reportClientEvent('team_join',{project:invite.project_id,detail:detail?`${event},${detail}`:event})

export function TeamInviteProvider({ children }: { children: ReactNode }) {
 const person=useAuthStore(state=>state.user?.id),workspace=useWorkspaceConnectionStore(state=>state.activeWorkspaceId)
 return <ScopedTeamInvites key={JSON.stringify([person,workspace])}>{children}</ScopedTeamInvites>
}
function ScopedTeamInvites({children}:{children:ReactNode}) {
 const invites=useTeamInvites()
 // answered: joined or declined here; later: Not now hides the bar until the app starts again.
 const [answered,setAnswered]=useState<Record<string,true>>({}),[later,setLater]=useState<Record<string,true>>({})
 const [busy,setBusy]=useState(false),[error,setError]=useState(''),[joined,setJoined]=useState<Joined>()
 const active=useRef(true),working=useRef(false)
 useEffect(()=>{active.current=true;return()=>{active.current=false}},[])
 useEffect(()=>{const keys=new Set(invites.map(inviteKey));setAnswered(current=>Object.keys(current).some(key=>!keys.has(key))?Object.fromEntries(Object.entries(current).filter(([key])=>keys.has(key))):current)},[invites])
 const markAnswered=(invite:TeamInvite)=>setAnswered(current=>({...current,[inviteKey(invite)]:true}))
 const connectionOf=(invite:TeamInvite)=>{const workspace=getRawActiveWorkspaceId();return invite.connection||(workspace!=='local'?workspace:undefined)}
 const joinRoute=(invite:TeamInvite)=>{
  const connection=connectionOf(invite)
  if(!connection)throw new Error(invite.notice?.connection_required)
  return `/${encodeURIComponent(connection)}/crew-teams/${encodeURIComponent(invite.project_id)}/join`
 }
 // The server lists the person's projects (same code first, a project with its own Team greyed) and New folder's path.
 const projects=async(invite:TeamInvite)=>{const data=await desktopRequest<{folder?:string;projects?:TeamJoinProject[]}>(`${joinRoute(invite)}?name=${encodeURIComponent(invite.name)}&projects=1`,'GET');return {folder:data.folder||'',projects:data.projects||[]}}
 const open=(project:string,connection:string)=>{if(window.electronAPI?.openDesktopConnection&&connection!==getRawActiveWorkspaceId())void window.electronAPI.openDesktopConnection(connection,productRoutePath({surface:'work',id:project}));else openSidebarProject('crew',project)}
 // One tap (owner, 12 Dec): Join makes the folder, pins the project in the menu and opens it. No questions first.
 const accept=async(invite:TeamInvite,choice?:JoinChoice,existing?:string)=>{
  const workspace=getRawActiveWorkspaceId(),connection=connectionOf(invite)
  let project=invite.project_id,folder:string|undefined,targetConnection=connection||workspace
  if(macInvite(invite)){
   const result=await desktopRequest<{project_id:string;folder?:string}>(joinRoute(invite),'POST',choice||{new:true})
   project=result.project_id;folder=result.folder;targetConnection='local'
  }else await answerTeamInvite(invite,true)
  if(!active.current)return
  const key=connectedProjectKey(targetConnection,'crew',project)
  const scope=targetConnection==='local'?connectedWorkHistoryScope():''
  if(scope)useProjectMenuHistoryStore.getState().setPinned(scope,key,true)
  // The welcome reads the joined project's Team; this window's own server needs no connection.
  const welcomeConnection=targetConnection==='local'||targetConnection===workspace?undefined:targetConnection
  markAnswered(invite);setJoined({key,project,connection:welcomeConnection,inviter:invite.owner_name,team:invite.name,folder,existing:choice&&'local_project' in choice?existing:undefined})
  window.dispatchEvent(new CustomEvent('agentworks:team-updated'))
  open(project,targetConnection)
 }
 const run=async(items:TeamInvite[],choice?:JoinChoice,existing?:string)=>{
  if(working.current)return
  working.current=true;setBusy(true);setError('')
  try{for(const invite of items){if(!active.current)break;report('join_tapped',invite,`mode=${choice&&'local_project' in choice?'existing_project':macInvite(invite)?'new_folder':'online'}`);await accept(invite,choice,existing)}}
  catch(cause){if(active.current)setError(cause instanceof Error?cause.message:copyOf(items[0])?.join_failed||'')}
  finally{working.current=false;if(active.current)setBusy(false)}
 }
 const notNow=(invite:TeamInvite)=>{report('not_now',invite);setLater(current=>({...current,[inviteKey(invite)]:true}))}
 const waiting=invites.filter(invite=>!answered[inviteKey(invite)]&&!later[inviteKey(invite)])
 return <TeamInvitesContext.Provider value={{waiting,busy,error,joined,join:(invite,choice,existing)=>run([invite],choice,existing),projects,joinAll:()=>run(waiting.filter(invite=>!macInvite(invite))),notNow,dismissJoined:()=>setJoined(undefined)}}>{children}</TeamInvitesContext.Provider>
}

/** A bar across the top of every page, under the app header (owner, 12 Dec): seen with the left menu closed and on a
 * phone. No overlay, focus capture or chat obstruction. */
export function TeamInviteLine(){
 const state=useContext(TeamInvitesContext),[review,setReview]=useState(false)
 if(!state)return null
 const {waiting,busy,joined}=state
 const copy=copyOf(waiting[0])
 // Join all only where no folder is made (the website).
 const joinAll=waiting.length>1&&!waiting.some(macInvite)
 return <div className="relative z-40 shrink-0 text-sm" aria-label="Team invitation notices">
  {joined&&<JoinWelcome key={joined.key} info={joined} onClose={state.dismissJoined}/>}
  {waiting.length===1?<TeamInviteRow invite={waiting[0]}/>:waiting.length>1?<>
   <div className="flex min-w-0 items-center gap-2 border-b border-border px-4 py-1.5 text-xs"><span className="min-w-0 flex-1 truncate" title={waiting.map(i=>i.name).join(', ')}>{copy?.multiple.replace('{count}',String(waiting.length)).replace('{names}',waiting.map(i=>i.name).join(', '))}</span>{joinAll&&<button type="button" disabled={busy} onClick={()=>void state.joinAll()} className="shrink-0 rounded bg-primary px-2 py-0.5 text-primary-foreground disabled:opacity-50">{copy?.join_all}</button>}<button type="button" aria-expanded={review} onClick={()=>setReview(value=>!value)} className="shrink-0 text-muted-foreground">{copy?.review}</button></div>
   {review&&waiting.map(invite=><TeamInviteRow key={inviteKey(invite)} invite={invite}/>)}
  </>:null}
  {state.error&&<p role="alert" className="border-b border-border px-4 py-1 text-xs text-destructive">{state.error}</p>}
 </div>
}

export function TeamInviteRow({invite}:{invite:TeamInvite}){
 const state=useContext(TeamInvitesContext)
 const copy=copyOf(invite)
 const [picking,setPicking]=useState(false)
 const key=inviteKey(invite)
 useEffect(()=>{if(shownBars.has(key))return;shownBars.add(key);report('bar_shown',invite)},[key]) // eslint-disable-line react-hooks/exhaustive-deps -- once per invite
 if(!state)return null
 const mac=macInvite(invite)
 return <div role="group" aria-label={`Team invite: ${invite.name}`} className="flex flex-wrap items-center gap-x-4 gap-y-2 border-b border-border bg-muted/30 px-4 py-2.5">
  <div className="flex min-w-0 items-center gap-2">
   <Avatar {...invite} name={invite.owner_name} connection={invite.connection} className="h-7 w-7 shrink-0 text-[11px]"/>
   <div className="min-w-0"><p className="truncate font-semibold" title={copy?.line}>{picking?copy?.pick_title:copy?.line}</p><p className="truncate text-xs text-muted-foreground">{picking?copy?.pick_hint:copy?.detail}</p></div>
  </div>
  {picking?<button type="button" onClick={()=>setPicking(false)} className="ml-auto text-xs text-muted-foreground">{copy?.back}</button>:<>
   <div className="flex flex-wrap items-center gap-2">
    <button type="button" disabled={state.busy} onClick={()=>void state.join(invite)} className="rounded-md bg-primary px-4 py-1 font-medium text-primary-foreground disabled:opacity-50">{copy?.join}</button>
    <button type="button" disabled={state.busy} onClick={()=>state.notNow(invite)} className="px-1 text-xs text-muted-foreground">{copy?.not_now}</button>
   </div>
   {mac&&<button type="button" disabled={state.busy} onClick={()=>setPicking(true)} className="text-xs text-primary disabled:opacity-50">{copy?.existing}</button>}
  </>}
  {picking&&<ProjectPicker invite={invite}/>}
  {!picking&&invite.onboarding&&<InvitePlan plan={invite.onboarding} mac={mac}/>}
 </div>
}

/** Join into a project you already have: the server's list, searchable; picking one links the Team to it. */
function ProjectPicker({invite}:{invite:TeamInvite}){
 const state=useContext(TeamInvitesContext)!
 const copy=copyOf(invite)
 const [list,setList]=useState<{folder:string;projects:TeamJoinProject[]}>(),[failed,setFailed]=useState(''),[query,setQuery]=useState('')
 const load=useRef(state.projects);load.current=state.projects
 useEffect(()=>{let live=true;load.current(invite).then(res=>{if(live)setList(res)},cause=>{if(live)setFailed(cause instanceof Error&&cause.message?cause.message:copy?.pick_failed||'')});return()=>{live=false}},[invite.project_id,invite.connection]) // eslint-disable-line react-hooks/exhaustive-deps -- once per invite
 const needle=query.trim().toLowerCase()
 const shown=(list?.projects||[]).filter(p=>!needle||p.name.toLowerCase().includes(needle)||(p.folder||'').toLowerCase().includes(needle))
 const row='flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left hover:bg-muted disabled:cursor-not-allowed disabled:opacity-50 disabled:hover:bg-transparent'
 return <div className="basis-full">
  <div className="max-w-md rounded-lg border border-border bg-background p-1.5">
   <input aria-label={copy?.search} placeholder={copy?.search} value={query} onChange={e=>setQuery(e.target.value)} className="mb-1 w-full rounded-md border border-border bg-muted/30 px-2 py-1 text-xs"/>
   {failed?<p role="alert" className="px-2 py-1 text-xs text-destructive">{failed}</p>:!list?<p className="px-2 py-1 text-xs text-muted-foreground">{copy?.projects_loading}</p>:!list.projects.length&&<p className="px-2 py-1 text-xs text-muted-foreground">{copy?.no_projects}</p>}
   <div className="max-h-64 overflow-y-auto">
    {shown.map(p=><button key={p.project_id} type="button" disabled={state.busy||!p.can_join} title={p.reason||p.folder} onClick={()=>void state.join(invite,{local_project:p.project_id},p.name)} className={row}>
     <span className="min-w-0 flex-1"><span className="block truncate">{p.name}</span><span className="block truncate text-[11px] text-muted-foreground">{p.can_join?p.folder:p.reason}</span></span>
     {p.same_code&&p.can_join&&<span className="shrink-0 rounded-full bg-emerald-500/15 px-2 text-[11px] text-emerald-600 dark:text-emerald-400">{copy?.same_code}</span>}
    </button>)}
    {list&&<button type="button" disabled={state.busy} onClick={()=>void state.join(invite,{new:true})} className={row}>
     <span className="min-w-0 flex-1"><span className="block">{copy?.new_instead}</span><span className="block truncate font-mono text-[11px] text-muted-foreground">{list.folder}</span></span>
    </button>}
   </div>
  </div>
 </div>
}

/** The Team's onboarding plan before joining (#8644): the first task and who you'll meet, names and purposes only. */
function InvitePlan({plan,mac}:{plan:NonNullable<TeamInvite['onboarding']>;mac:boolean}){
 // One place, no picker (owner, 16 Dec): the Mac app makes the person's own copy on this Mac, the website works online.
 return <div className="basis-full text-xs text-muted-foreground">
  <p><span className="font-medium text-foreground">Your own copy:</span> {mac?'a folder on this Mac, separate from the owner\'s files':'online, nothing on your Mac'}</p>
  {plan.first_task&&<p className="[overflow-wrap:anywhere]"><span className="font-medium text-foreground">First task:</span> {plan.first_task}</p>}
  {plan.agents.length>0&&<p className="[overflow-wrap:anywhere]"><span className="font-medium text-foreground">You'll meet:</span> {plan.agents.map(agent=>`${agent.name} (${agent.owner_name.split('@')[0]})`).join(', ')}</p>}
 </div>
}
