import { ForkTeammateAgent } from '../../products/work/ForkTeammateAgent'
import { findTeammateAgentTab, openTeammateAgent, queueTeammateAgent } from '../../products/work/openTeammateAgent'
import { openAgentTab } from '../../utils/openAgentTab'
import { openProjectInPlace } from '../../utils/openProjectInPlace'
import { workspaceSettingsPage } from '../../utils/workspaceSettingsRoutes'
import { TeamMonitorAgentRow } from './TeamMonitorAgentRow'
import { fillLastAgentDraft } from '../../utils/agentPurposeDraft'
import { useChatStore } from '../../stores/useChatStore'
import { useProductSurfaceStore } from '../../stores/useProductSurfaceStore'
import { Avatar, type AvatarFields } from '../ui/Avatar'
import { CodingCliIcon, CodingCliIcons } from '../chat/CodingCliIcon'
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { Users } from 'lucide-react'
import api from '../../services/api'
import { useAuthStore } from '../../stores/useAuthStore'
import { useAppStore } from '../../stores/useAppStore'
import { useCompanyPageStore } from '../../products/work/company/companyPageStore'
import { useTeamMonitorInHeader } from './teamMonitorPref'
import { useLiveRefetch } from '../../hooks/useLiveRefetch'
import { captureChatIdentity, isChatIdentityCurrent } from '../../utils/chatIdentity'
import { hasDesktopConnections, useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import { getRawActiveWorkspaceId } from '../../utils/desktopConnection'
import { openSidebarProject } from './SidebarServerGroup'
import { openCrewAccess } from '../../products/work/MacSharedAgents'
import type { TeamLiveView, TeamMonitorWork } from './TeamLiveAgents'
import type { TeamAdminPerson, TeamMonitorResponse } from '../../generated/team'
import { nowLine, type TeamOverview, type TeamOverviewPerson } from '../../products/work/TeamOverview'
import { timeAgo } from '../scheduler/scheduleRuns/helpers'
import { NeedCard } from '../../products/work/ActivitySection'
import type { TeamNeed, TeamNeedAnswer } from '../../products/work/TeamActivity'
import type { TaskFileContent } from '../../products/work/TaskAttachments'
import { crewPairManage, crewPairRequest, teamError, teamRequest, type TeamPairRequest, type TeamTarget } from '../../products/work/teamApi'
import { GlobalActivityMonitor, type OwnActivitySummary } from '../GlobalActivityMonitor'
import { NeedsYouTray, type TrayTeamNeedEntry } from '../NeedsYouTray'
import { TID } from '../../testids'

type Crew = { id: string; name: string; team_live?: TeamLiveView }
type Row = AvatarFields & { you?:boolean; id?:string; owner_id?:string; tab?:string; chat_key?:string; watch_key?:string; can_pair_write?:boolean; online?:boolean; place?:string; presence_count?:number; projectId:string; localProjectId?:string; connectionId:string; target?:TeamTarget; purpose?: string; examples?: string[]; cli?:string; engine?:string; typing?: boolean; last_message?: string; last_message_at?: string; private?: boolean; can_fork?: boolean; key: string; personKey: string; person: string; network: string; agent: string; crew: string; activity: string; doing?: string; waiting?: string; open: () => void }
type Face = AvatarFields & { connection?: string; key: string; name: string; network: string; online: boolean; line: string; working: number; waiting: number; idle: number }


type Member=AvatarFields&{name:string;connection?:string;faceKey?:string}
type MonitorTeam={members:Map<string,Member>;overview?:TeamOverview;work?:TeamMonitorWork;key:string;name:string;network:string;networkId:string;faces:Face[];rows:Row[];needs:TeamNeed[];pairRequests:TeamPairRequest[];target:TeamTarget;open:()=>void}
const workingRow=(row:Row)=>row.activity==='running'||row.activity==='waiting'
const newestTime=(team:MonitorTeam)=>Date.parse(team.work?.last_worked_at||'')||0

/** Every Crew in the person's menu, on this network and each connected one, with its Team as the server words it. */
// Admin only: someone working on that server outside your Teams, as the server words it (activity, never chat text).
export type AdminPerson = TeamAdminPerson
export type MonitorSource={connectionId:string;network:string;networkId:string;crews:Crew[];company:AdminPerson[];error?:string}
// period=week is the Teams overview page's "This week"; the menu always reads today.
export function useTeamCrews(period:'day'|'week'='day'):{sources:MonitorSource[];notice:string;people:TeamOverviewPerson[];summary:string;loading:boolean} {
 const user=useAuthStore(state=>state.user?.id||'')
 const active=getRawActiveWorkspaceId()
 const allowed=(useAuthStore(state=>state.user?.allowed_products)||['work']).includes('work')
 const [loaded,setLoaded]=useState<{identity:number;period:string;sources:MonitorSource[];notice:string;people:TeamOverviewPerson[];summary:string}>()
 const [refresh,setRefresh]=useState(0)
 useLiveRefetch(()=>setRefresh(v=>v+1),{kinds:['sessions','crew_panel'],fallbackMs:60000,safetyMs:60000,minIntervalMs:5000,enabled:allowed&&!!user})
 useEffect(()=>{const reload=()=>setRefresh(v=>v+1);window.addEventListener('agentworks:team-updated',reload);return()=>window.removeEventListener('agentworks:team-updated',reload)},[])
 useEffect(()=>{
  if(!allowed||!user)return
  let disposed=false
  const identity=captureChatIdentity()
  void api.get<TeamMonitorResponse>(`/api/crew-team-monitor${period==='week'?'?period=week':''}`).then(({data})=>{
   if(disposed||!isChatIdentityCurrent(identity))return
   setLoaded({identity,period,notice:data.notice||'',people:data.people||[],summary:data.summary||'',sources:data.connections.map(source=>({connectionId:source.connection==='local'?active:source.connection,network:source.network||'',networkId:source.network_id||window.location.origin,crews:source.teams.map(live=>({id:live.project_id,name:live.name||'Team',team_live:live})),company:source.company||[],error:source.error}))})
  }).catch(()=>{if(!disposed&&isChatIdentityCurrent(identity))setLoaded({identity,period,sources:[],people:[],summary:'',notice:'Teams temporarily unavailable. Try again.'})})
  return()=>{disposed=true}
 },[active,user,allowed,refresh,period])
 return loaded&&isChatIdentityCurrent(loaded.identity)&&loaded.period===period?{...loaded,loading:false}:{sources:[],notice:'',people:[],summary:'',loading:true}
}

export function openCrewTeam(connectionId: string, crewId: string) {
  useCompanyPageStore.getState().setOpen(false)
  // A Crew on another server opens in place too (#3383, #4331), with its Team panel.
  if (connectionId === getRawActiveWorkspaceId()) openSidebarProject('crew', crewId)
  else openProjectInPlace(connectionId, { surface: 'work', id: crewId })
  openCrewAccess(crewId, '', 'team', 'agents')
}

// Open overview: opens the Company page's Teams tab (owner, 6 Dec: one shared Teams overview in Company).
export const openTeamsOverview=()=>{
  useAppStore.getState().setAdminPage(null)
  useCompanyPageStore.getState().show('teams')
}

/** The header's Team (owner, 12 Nov, mockup "Monitor with Team" v4): the faces of teammates across every Crew, a
 * ring on those whose agents work or wait, and a panel of who is working where. The server decides every state and
 * word; this only gathers each Crew's reply. The left menu keeps only the person's own agents (PLAT-746-926). */
export function TeamMonitor() {
 const viewerId=useAuthStore(state=>state.user?.id||'')
 const {sources,notice,people,summary,loading}=useTeamCrews()
 const [showInHeader,setShowInHeader]=useTeamMonitorInHeader()
 const [view,setView]=useState<'team'|'person'|'company'>('team'),[openPerson,setOpenPerson]=useState('')
 const [open,setOpen]=useState(false),[only,setOnly]=useState(''),[revision,setRevision]=useState(0)
 const [pairOpen,setPairOpen]=useState(false),[ownPairOpen,setOwnPairOpen]=useState(false),[pairToast,setPairToast]=useState<Row|null>(null)
 const [pairReqToast,setPairReqToast]=useState<{key:string;team:MonitorTeam;req:TeamPairRequest}|null>(null)
 const [answeringPairReqKeys,setAnsweringPairReqKeys]=useState<Set<string>>(()=>new Set()),[answeredPairReqKeys,setAnsweredPairReqKeys]=useState<Set<string>>(()=>new Set())
 const [endingPairKeys,setEndingPairKeys]=useState<Set<string>>(()=>new Set()),[endedPairKeys,setEndedPairKeys]=useState<Set<string>>(()=>new Set()),[acceptedPairKeys,setAcceptedPairKeys]=useState<Set<string>>(()=>new Set())
 const readActiveTabSig=(state:{activeTabId?:string|null;chatTabs?:Record<string,{metadata?:{agentProfileTabCanWrite?:boolean;agentProfileTabOwnerID?:string;agentProfileProjectId?:string;agentProfileConversationKey?:string}}>}|undefined)=>{
  const id=state?.activeTabId||''
  const m=id?state?.chatTabs?.[id]?.metadata:undefined
  return `${id}|${m?.agentProfileTabCanWrite??''}|${m?.agentProfileTabOwnerID||''}|${m?.agentProfileProjectId||''}|${m?.agentProfileConversationKey||''}`
 }
 const [activeTabState,setActiveTabState]=useState(()=>{const s=useChatStore.getState?.();return {id:s?.activeTabId||'',sig:readActiveTabSig(s)}})
 const activeTabId=activeTabState.id
 const [mine,setMine]=useState<OwnActivitySummary>({working:0,needsInput:0,stuck:0,totalCount:0})
 const [ownOpen,setOwnOpen]=useState(false),[ownSlot,setOwnSlot]=useState<HTMLDivElement|null>(null)
 const [needsOpen,setNeedsOpen]=useState(false)
 const rootRef=useRef<HTMLDivElement>(null),panelRef=useRef<HTMLDivElement>(null)
 const ownBtnRef=useRef<HTMLButtonElement>(null),ownPanelRef=useRef<HTMLDivElement>(null)
 const pairBtnRef=useRef<HTMLButtonElement>(null),pairPanelRef=useRef<HTMLDivElement>(null)
 const ownPairBtnRef=useRef<HTMLButtonElement>(null),ownPairPanelRef=useRef<HTMLDivElement>(null)
 const seenPairKeysRef=useRef<Set<string>|null>(null)
 const seenPairReqKeysRef=useRef<Set<string>|null>(null)
 const [position,setPosition]=useState({left:0,top:0}),[ownPosition,setOwnPosition]=useState({left:0,top:0}),[pairPosition,setPairPosition]=useState({left:0,top:0}),[ownPairPosition,setOwnPairPosition]=useState({left:0,top:0})
 const closeOwn=useCallback(()=>setOwnOpen(false),[])
 useEffect(()=>useChatStore.subscribe?.(state=>{const nextSig=readActiveTabSig(state);setActiveTabState(current=>current.sig===nextSig?current:{id:state.activeTabId||'',sig:nextSig})}),[])
 const teams=useMemo(()=>{
  const found=new Map<string,MonitorTeam>()
  for(const source of sources)for(const crew of source.crews){
   const live=crew.team_live;if(!live)continue
   const networkId=(live.network_id||source.networkId).replace(/\/$/,'')
   const key=`${networkId}:${live.project_id||crew.id}`
   if(found.has(key))continue
   const network=source.network
   const faces=new Map<string,Face>()
   const personKey=(id:string,device?:string)=>`${networkId}:${id}:${device||''}`
   for(const p of live.people||[]){if(p.you)continue;const k=personKey(p.user_id,p.device);faces.set(k,{...p,connection:source.connectionId,key:k,name:p.name,network,online:p.online,line:p.line,working:0,waiting:0,idle:0})}
   const rows:Row[]=[]
   for(const agent of [...(live.agents||[]),...(live.idle||[])]){
    const pk=personKey(agent.owner_id,agent.device)
    const face=faces.get(pk)||{...agent,connection:source.connectionId,key:pk,name:agent.person,network,online:false,line:'',working:0,waiting:0,idle:0}
    if(agent.activity==='running')face.working++;else if(agent.activity==='waiting')face.waiting++;else face.idle++
    if(!agent.you)faces.set(pk,face)
    rows.push({...agent,projectId:live.project_id||crew.id,localProjectId:live.local_project_id,connectionId:source.connectionId,target:{project:live.project_id||crew.id,connection:source.connectionId==='local'?undefined:source.connectionId},key:`${key}:${agent.id}`,personKey:pk,person:agent.person,network,agent:agent.name,crew:live.name||crew.name,activity:agent.activity||'idle',open:()=>openCrewTeam(source.connectionId,crew.id)})
   }
   const members=new Map<string,Member>()
   for(const p of live.people||[])if(!members.has(p.user_id))members.set(p.user_id,{...p,connection:source.connectionId,faceKey:p.you?undefined:personKey(p.user_id,p.device)})
   found.set(key,{members,overview:live.overview,work:live.work,key,name:live.name||crew.name,network,networkId,faces:[...faces.values()],rows,needs:live.needs||[],pairRequests:(live.pair_requests||[]).filter(req=>req.status==='pending'),target:{project:live.project_id||crew.id,connection:live.connection||source.connectionId},open:()=>openCrewTeam(source.connectionId,crew.id)})
  }
  return [...found.values()].sort((a,b)=>Number((b.work?.working||0)>0)-Number((a.work?.working||0)>0)||newestTime(b)-newestTime(a)||a.name.localeCompare(b.name))
 },[sources,revision])
 const rows=teams.flatMap(team=>team.rows),workingRows=rows.filter(workingRow)
 const rawPairRows=rows.filter(row=>!row.you&&row.can_pair_write&&row.online)
 const rawOwnPairRows=rows.filter(row=>row.you&&row.can_pair_write&&row.online)
 const rawPairSig=rawPairRows.map(row=>row.key).join('|')
 const rawOwnPairSig=rawOwnPairRows.map(row=>row.key).join('|')
 useEffect(()=>{
  setEndedPairKeys(current=>{
   if(!current.size)return current
   const live=new Set(rawOwnPairRows.map(row=>row.key))
   const next=new Set([...current].filter(key=>live.has(key)))
   return next.size===current.size?current:next
  })
 },[rawOwnPairSig]) // eslint-disable-line react-hooks/exhaustive-deps
 const findOwnPairTab=(row:Row)=>{
  const tabs=Object.values(useChatStore.getState?.()?.chatTabs||{})
  const watchKey=row.watch_key||row.chat_key
  const preferredProject=row.localProjectId||row.projectId
  return tabs.find(item=>item.metadata?.agentProfileTabCanWrite!==false
   &&(!preferredProject||item.metadata?.agentProfileProjectId===preferredProject||item.metadata?.agentProfileProjectId===row.projectId)
   &&((watchKey&&item.metadata?.agentProfileConversationKey===watchKey)
    ||(row.tab==='main'&&item.metadata?.agentProfileIsDefaultAgent===true)
    ||(Boolean(row.tab)&&item.metadata?.agentProfileConversationKey?.endsWith(`:chat:${row.tab}`))))
 }
 const isOwnPairActive=(row:Row)=>{
  const currentId=activeTabId||useChatStore.getState?.()?.activeTabId||''
  if(!currentId)return false
  const tab=findOwnPairTab(row)
  return Boolean(tab&&tab.tabId===currentId)
 }
 const isViewingProject=(projectId:string)=>{
  const surface=useProductSurfaceStore.getState?.()
  const app=useAppStore.getState?.() as {adminPage?:unknown;showSchedulesOverview?:boolean}|undefined
  return surface?.productSurface==='work'&&surface.selectedWorkProjectId===projectId&&!app?.adminPage&&!app?.showSchedulesOverview&&window.location.pathname!=='/projects'&&window.location.pathname!=='/dashboards'&&!workspaceSettingsPage()
 }
 const isPairActive=(row:Row)=>{
  const state=useChatStore.getState?.()
  const active=(activeTabId||state?.activeTabId)?state?.chatTabs?.[activeTabId||state?.activeTabId||'']:undefined
  const watchKey=row.watch_key||row.chat_key
  if(!active||!watchKey)return false
  return active.metadata?.agentProfileTabCanWrite===false&&(!row.owner_id||active.metadata.agentProfileTabOwnerID===row.owner_id)
   &&(((active.metadata.agentProfileProjectId===row.projectId||active.metadata.agentProfileProjectId===row.localProjectId)&&active.metadata.agentProfileConversationKey===watchKey)
    ||active.metadata.agentProfileConversationKey?.endsWith(`:team:${watchKey}`))
 }
 // Owner decision (6 Dec, #5974): once pairing is accepted, hide the top-bar Pairing heading pill for both users
 // (left menu + right sidebar still carry active Pair rows).
 useEffect(()=>{
  setAcceptedPairKeys(current=>{
   const live=new Set(rawPairRows.map(row=>row.key))
   const next=new Set([...current].filter(key=>live.has(key)))
   for(const row of rawPairRows)if(isPairActive(row))next.add(row.key)
   return next.size===current.size&&[...next].every(key=>current.has(key))?current:next
  })
 },[rawPairSig,activeTabState.sig]) // eslint-disable-line react-hooks/exhaustive-deps
 const pairRows=rawPairRows.filter(row=>!isPairActive(row)&&!acceptedPairKeys.has(row.key))
 const ownPairRows=rawOwnPairRows.filter(row=>!endedPairKeys.has(row.key)&&!(row.presence_count&&row.presence_count>0)&&!isOwnPairActive(row))
 const pairKeySig=pairRows.map(row=>row.key).join('|')
 // Join a teammate's Chat together session (#4952, #4968): switch directly when already in the project to avoid
 // triggering a full route reload and restoreWorkspaceChat snap-back; queue cleanly when navigating across projects.
 const joinPair=(row:Row)=>{
  setPairOpen(false);setOwnPairOpen(false);setOpen(false);setOwnOpen(false)
  setPairToast(current=>current?.key===row.key?null:current)
  setAcceptedPairKeys(current=>current.has(row.key)?current:new Set(current).add(row.key))
  const watchKey=row.watch_key||row.chat_key
  const existingTab=watchKey?findTeammateAgentTab(row.localProjectId||row.projectId,watchKey,row.owner_id):undefined
  const targetProjectId=existingTab?.metadata?.agentProfileProjectId||row.localProjectId||row.projectId
  const isLocal=Boolean(row.localProjectId||existingTab?.metadata?.agentProfileConversationKey?.includes(':team:'))||row.connectionId===getRawActiveWorkspaceId()
  if(watchKey&&isViewingProject(targetProjectId)){
   openTeammateAgent(targetProjectId,watchKey,row.owner_id)
   return
  }
  if(watchKey)queueTeammateAgent({projectId:targetProjectId,key:watchKey,owner:row.owner_id})
  if(isLocal)openSidebarProject('crew',targetProjectId)
  else openProjectInPlace(row.connectionId,{surface:'work',id:targetProjectId})
 }
 const openOwnPair=(row:Row)=>{
  setOwnPairOpen(false);setPairOpen(false);setOpen(false);setOwnOpen(false)
  const existing=findOwnPairTab(row)
  const targetProjectId=existing?.metadata?.agentProfileProjectId||row.localProjectId||row.projectId
  if(existing&&isViewingProject(targetProjectId)){openAgentTab(existing.tabId);return}
  const agent=row.tab==='main'?'main':row.tab||undefined
  const isLocal=Boolean(row.localProjectId)||row.connectionId===getRawActiveWorkspaceId()||(Boolean(existing)&&existing!.metadata?.agentProfileProjectId!==row.projectId)
  openProjectInPlace(isLocal?getRawActiveWorkspaceId():row.connectionId,{surface:'work',id:targetProjectId,...(agent?{agent}:{})})
 }
 const endOwnPair=async(row:Row)=>{
  if(!row.target||!row.id||endingPairKeys.has(row.key))return
  setEndingPairKeys(current=>new Set(current).add(row.key))
  try{
   await crewPairManage(row.target,{agent_id:row.id,action:'stop'})
   setEndedPairKeys(current=>new Set(current).add(row.key))
   if(ownPairRows.length<=1)setOwnPairOpen(false)
   window.setTimeout(()=>window.dispatchEvent(new Event('agentworks:team-updated')),1500)
  }catch(cause){
   useChatStore.getState?.()?.addToast?.(teamError(cause),'error')
  }finally{
   setEndingPairKeys(current=>{const next=new Set(current);next.delete(row.key);return next})
  }
 }
 const answerPairReq=async(entry:{key:string;team:MonitorTeam;req:TeamPairRequest},action:'approve'|'approve_everyone'|'decline')=>{
  if(answeringPairReqKeys.has(entry.key))return
  setAnsweringPairReqKeys(current=>new Set(current).add(entry.key))
  try{
   await crewPairRequest(entry.team.target,{request_id:entry.req.id,agent_id:entry.req.agent_id,requester_id:entry.req.requester_id,action})
   setAnsweredPairReqKeys(current=>new Set(current).add(entry.key))
   setPairReqToast(current=>current?.key===entry.key?null:current)
   window.setTimeout(()=>window.dispatchEvent(new Event('agentworks:team-updated')),1500)
  }catch(cause){
   useChatStore.getState?.()?.addToast?.(teamError(cause),'error')
  }finally{
   setAnsweringPairReqKeys(current=>{const next=new Set(current);next.delete(entry.key);return next})
  }
 }
 // People, not agents (owner, 27 Nov): someone running four agents is one person working.
 const workingPeople=new Set(workingRows.map(row=>row.personKey.slice(0,row.personKey.lastIndexOf(':')))).size
 const faces=[...new Map(teams.flatMap(team=>team.faces).map(face=>[face.key,face])).values()]
 const selected=faces.find(face=>face.key===only)
 const needs=useMemo(()=>teams.flatMap(team=>team.needs.map(need=>({team,need}))),[teams])
 const pairReqs=teams.flatMap(team=>team.pairRequests.map(req=>({key:`${team.key}:${req.id}`,team,req}))).filter(entry=>!answeredPairReqKeys.has(entry.key))
 const pairReqSig=pairReqs.map(entry=>entry.key).join('|')
 const multi=new Set(teams.map(team=>team.networkId)).size>1
 const needsInput=needs.length+pairReqs.length
 const hasOwn=mine.working>0||mine.needsInput>0
 const ownStuck=mine.stuck||0
 const ownTeamNeeds=useMemo<TrayTeamNeedEntry[]>(()=>needs.filter(({need})=>need.for_me).map(({team,need})=>({
  key:`${team.key}:${need.id}`,
  teamName:team.name,
  need,
  onAnswer:(needId,button,helper,comment)=>answer(team)(needId,button,helper,comment),
  openFile:(needId,file)=>teamRequest<TaskFileContent>(team.target,`/activity?task=${encodeURIComponent(needId)}&file=${encodeURIComponent(file.id)}`),
 })),[needs]) // eslint-disable-line react-hooks/exhaustive-deps
 const toggleNeeds=useCallback(()=>{setOpen(false);setOwnOpen(false);setPairOpen(false);setOwnPairOpen(false);setNeedsOpen(v=>!v)},[])
 const closeNeeds=useCallback(()=>setNeedsOpen(false),[])
 // Process Monitor stays strictly live-only; NeedsYouTray owns all items waiting on the user (#5073).
 const own=<GlobalActivityMonitor slot={ownOpen?ownSlot:null} onSummary={setMine} onClose={closeOwn}/>
 const needsTray=<NeedsYouTray teamNeeds={ownTeamNeeds} open={needsOpen} onToggle={toggleNeeds} onClose={closeNeeds}/>
 useEffect(()=>{if(!hasOwn)setOwnOpen(false)},[hasOwn])
 useEffect(()=>{if(pairRows.length<2)setPairOpen(false)},[pairRows.length])
 useEffect(()=>{if(!ownPairRows.length)setOwnPairOpen(false)},[ownPairRows.length])
 useEffect(()=>{seenPairKeysRef.current=null;seenPairReqKeysRef.current=null;setPairToast(null);setPairReqToast(null);setEndedPairKeys(new Set());setAcceptedPairKeys(new Set());setAnsweredPairReqKeys(new Set())},[viewerId])
 useEffect(()=>{
  if(loading)return
  if(seenPairKeysRef.current===null){seenPairKeysRef.current=new Set(pairRows.map(row=>row.key));return}
  const fresh=pairRows.find(row=>!seenPairKeysRef.current!.has(row.key)&&!isPairActive(row))
  for(const row of pairRows)seenPairKeysRef.current.add(row.key)
  setPairToast(current=>fresh||(current&&pairRows.some(row=>row.key===current.key)&&!isPairActive(current)?current:null))
 },[loading,pairKeySig]) // eslint-disable-line react-hooks/exhaustive-deps
 useEffect(()=>{
  if(loading)return
  if(seenPairReqKeysRef.current===null){seenPairReqKeysRef.current=new Set(pairReqs.map(entry=>entry.key));return}
  const fresh=pairReqs.find(entry=>!seenPairReqKeysRef.current!.has(entry.key))
  for(const entry of pairReqs)seenPairReqKeysRef.current.add(entry.key)
  setPairReqToast(current=>fresh||(current&&pairReqs.some(entry=>entry.key===current.key)?current:null))
 },[loading,pairReqSig]) // eslint-disable-line react-hooks/exhaustive-deps
 useEffect(()=>{
  if(!open&&!ownOpen&&!pairOpen&&!ownPairOpen)return
  const outside=(event:PointerEvent)=>{const target=event.target as Node;if(open&&!rootRef.current?.contains(target)&&!panelRef.current?.contains(target))setOpen(false);if(ownOpen&&!ownBtnRef.current?.contains(target)&&!ownPanelRef.current?.contains(target))setOwnOpen(false);if(pairOpen&&!pairBtnRef.current?.contains(target)&&!pairPanelRef.current?.contains(target))setPairOpen(false);if(ownPairOpen&&!ownPairBtnRef.current?.contains(target)&&!ownPairPanelRef.current?.contains(target))setOwnPairOpen(false)}
  const escape=(event:KeyboardEvent)=>{if(event.key==='Escape'){setOpen(false);setOwnOpen(false);setPairOpen(false);setOwnPairOpen(false)}}
  document.addEventListener('pointerdown',outside);document.addEventListener('keydown',escape)
  return()=>{document.removeEventListener('pointerdown',outside);document.removeEventListener('keydown',escape)}
 },[open,ownOpen,pairOpen,ownPairOpen])
 useLayoutEffect(()=>{
  if(!pairOpen)return
  const place=()=>{const trigger=pairBtnRef.current?.getBoundingClientRect(),panel=pairPanelRef.current?.getBoundingClientRect();if(trigger&&panel)setPairPosition({left:Math.max(12,Math.min(trigger.right-panel.width,window.innerWidth-panel.width-12)),top:trigger.bottom+8})}
  place();window.addEventListener('resize',place);return()=>window.removeEventListener('resize',place)
 },[pairOpen,pairRows.length])
 useLayoutEffect(()=>{
  if(!ownPairOpen)return
  const place=()=>{const trigger=ownPairBtnRef.current?.getBoundingClientRect(),panel=ownPairPanelRef.current?.getBoundingClientRect();if(trigger&&panel)setOwnPairPosition({left:Math.max(12,Math.min(trigger.right-panel.width,window.innerWidth-panel.width-12)),top:trigger.bottom+8})}
  place();window.addEventListener('resize',place);return()=>window.removeEventListener('resize',place)
 },[ownPairOpen,ownPairRows.length])
 useLayoutEffect(()=>{
  if(!open)return
  const place=()=>{const trigger=rootRef.current?.getBoundingClientRect(),panel=panelRef.current?.getBoundingClientRect();if(trigger&&panel)setPosition({left:Math.max(12,Math.min(trigger.right-panel.width,window.innerWidth-panel.width-12)),top:trigger.bottom+8})}
  place();window.addEventListener('resize',place);return()=>window.removeEventListener('resize',place)
 },[open,only,view,needs.length,rows.length])
 useLayoutEffect(()=>{
  if(!ownOpen)return
  const place=()=>{const trigger=ownBtnRef.current?.getBoundingClientRect(),panel=ownPanelRef.current?.getBoundingClientRect();if(trigger&&panel)setOwnPosition({left:Math.max(12,Math.min(trigger.right-panel.width,window.innerWidth-panel.width-12)),top:trigger.bottom+8})}
  place();window.addEventListener('resize',place);return()=>window.removeEventListener('resize',place)
 },[ownOpen,mine.working,mine.needsInput,ownStuck])
 const avatar=(face:Face)=><button key={face.key} type="button" title={`${face.name} · ${face.line}`} aria-label={`Show ${face.name}'s agents`} onClick={()=>setOnly(face.key)} className="relative inline-flex h-5 w-5 shrink-0 rounded-full"><Avatar {...face} name={face.name} connection={face.connection} className="h-5 w-5 shrink-0 rounded-full text-[9px]"/>{face.online&&<span aria-label="Mac online" className="absolute -bottom-px -right-px h-1.5 w-1.5 rounded-full border border-background bg-emerald-500"/>}</button>
 const rowView=(row:Row)=>{const face=faces.find(face=>face.key===row.personKey);return <div key={row.key} className="flex min-w-0 items-center"><TeamMonitorAgentRow name={row.agent} purpose={row.purpose} examples={row.examples} cli={row.cli||row.engine} activity={row.activity} line={row.last_message||row.doing||row.waiting} team={row.crew} server={multi?row.network:undefined} onOpen={()=>{setOpen(false);row.open()}}/>{row.can_fork&&row.id&&row.target&&<ForkTeammateAgent target={row.target} agent={row.id} name={row.agent} compact/>}{!selected&&face&&avatar(face)}</div>}
 const askPerson=()=>{if(!selected)return;if(fillLastAgentDraft('',`Ask ${selected.name}’s agents in their Teams: `))setOpen(false);else useChatStore.getState().addToast('Open one of your own agents first.','info')}
 const answer=(team:MonitorTeam)=>async(need:string,button:string,helper?:string,comment?:string)=>{
  const identity=captureChatIdentity()
  const out=await teamRequest<TeamNeedAnswer>(team.target,'/work','POST',{op:'work_answer',need,button,...(helper?{helper}:{}),...(comment?{comment}:{})})
  if(isChatIdentityCurrent(identity)){setRevision(v=>v+1);window.dispatchEvent(new Event('agentworks:team-updated'));if(hasDesktopConnections())void useConnectedWorkStore.getState().refresh(true)}
  return out
 }
 const section='px-2 pb-1 pt-2 text-[10px] font-medium uppercase tracking-wide text-muted-foreground'
 // One line of activity, led by the person's face (mockup "Team menu v2", owner 25 Nov).
 const who=(team:MonitorTeam|undefined,user:string|undefined,name:string,working:boolean)=>{const m=user?team?.members.get(user):undefined;const face=m?.faceKey?faces.find(f=>f.key===m.faceKey):undefined
  const pic=<Avatar {...(m||{})} name={m?.name||name} connection={m?.connection} className="h-[18px] w-[18px] shrink-0 rounded-full text-[9px]"/>
  return <span className="relative inline-flex shrink-0">{face?<button type="button" aria-label={`Show ${name}'s agents`} onClick={()=>setOnly(face.key)} className="inline-flex rounded-full">{pic}</button>:pic}{working&&<span aria-label="Working" className="absolute -bottom-px -right-px h-1.5 w-1.5 rounded-full border border-popover bg-emerald-500"/>}</span>}
 const act=(key:string|number,face:ReactNode,person:string,what:string,when:string)=><p key={key} title={`${person} · ${what}`} className="mt-1 flex min-w-0 items-center gap-1.5 text-[11px]">{face}<span className="shrink-0 font-medium">{person}</span><span className="min-w-0 flex-1 truncate text-muted-foreground">{what}</span><span className="shrink-0 text-[10px] text-muted-foreground">{when}</span></p>
 const short=(at?:string)=>at?timeAgo(at).replace(/ ago$/,''):''
 const capital=(text:string)=>text.charAt(0).toUpperCase()+text.slice(1)
 const status=(working:string|undefined,quietLabel:string|undefined)=>working?<span className="shrink-0 rounded-full bg-emerald-500/10 px-2 py-px text-[10px] font-medium text-emerald-700 dark:text-emerald-400">{working}</span>:quietLabel?<span className="shrink-0 text-[10px] text-muted-foreground">{quietLabel}</span>:null
 const teamView=(team:MonitorTeam)=>{const o=team.overview
  return <div key={team.key} className="min-w-0 rounded-md px-2 py-1.5 hover:bg-muted/50">
   <div className="flex min-w-0 items-baseline gap-2"><button type="button" onClick={()=>{setOpen(false);team.open()}} className="min-w-0 flex-1 truncate text-left text-[13px] font-semibold">{team.name}</button>{status(team.work?.label,team.work?.last_worked_label)}</div>
   {o?.done&&<p title={o.done} className="truncate text-[10px] text-muted-foreground">{capital(o.label)}: {o.done}</p>}
   {o?.now.map((n,i)=>act(i,who(team,n.user_id,n.person,true),n.person,`${n.agent}${n.title?` — ${n.title}`:''}`,'now'))}
   {!!o?.now_more&&<button type="button" onClick={()=>{setOpen(false);openTeamsOverview()}} className="ml-6 mt-0.5 text-[10px] text-emerald-700 dark:text-emerald-400">+{o.now_more} more working</button>}
   {o&&!o.now.length&&o.last&&act('last',who(team,o.last.user_id,o.last.person,false),o.last.person,o.last.line,short(o.last.at))}
  </div>}
 const quietLine=(names:{key:string;name:string;when?:string;open?:()=>void}[],label:string)=>names.length>0&&<details className="group px-2 py-1"><summary className="cursor-pointer list-none text-[11px] text-muted-foreground hover:text-foreground">{label} <span className="inline-block transition-transform group-open:rotate-90">›</span></summary><div className="mt-1 flex flex-wrap gap-1">{names.map(n=><button key={n.key} type="button" disabled={!n.open} onClick={()=>{setOpen(false);n.open?.()}} className="rounded-full border border-border bg-background px-2 py-px text-[11px] hover:border-muted-foreground">{n.name}{n.when?` · ${n.when}`:''}</button>)}</div></details>
 // Server name once per section, never on each row; one server needs no heading.
 const isQuiet=(team:MonitorTeam)=>!!team.overview?.quiet&&!team.work?.working
 const groups=[...new Set([...teams.filter(team=>!isQuiet(team)),...teams.filter(isQuiet)].map(team=>team.networkId))].map(id=>({id,teams:teams.filter(team=>team.networkId===id)}))
 const byTeam=groups.map(group=>{const quiet=group.teams.filter(isQuiet)
  return <div key={group.id} className="min-w-0">{multi&&<h4 className={`${section} border-t border-border`}>{group.teams[0].network||'This server'}</h4>}
   {group.teams.filter(team=>!quiet.includes(team)).map(teamView)}
   {quietLine(quiet.map(team=>({key:team.key,name:team.name,when:team.work?.last_worked_label?.replace(/ ago$/,''),open:team.open})),`${quiet.length} quiet ${quiet.length===1?'Team':'Teams'}`)}
  </div>})
 // Clicking a person lists each Team they worked in (owner, 1 Dec); a Team line opens that Team.
 const toggle=(key:string)=>setOpenPerson(v=>v===key?'':key)
 const workLine=(key:string,name:ReactNode,line:string,at?:string,open?:()=>void,working?:boolean)=><div key={key} className="ml-6 flex min-w-0 items-baseline gap-2 border-t border-border/50 py-0.5 text-[11px] first:border-t-0">
  {open?<button type="button" onClick={()=>{setOpen(false);open()}} className="shrink-0 font-medium text-foreground hover:underline">{name}</button>:<span className="shrink-0 font-medium">{name}</span>}
  <span className="min-w-0 flex-1 truncate text-muted-foreground">{line}</span>{working?<span className="shrink-0 text-emerald-700 dark:text-emerald-400">working</span>:at&&<time className="shrink-0 text-[10px] text-muted-foreground">{timeAgo(at)}</time>}</div>
 const personView=(p:TeamOverviewPerson)=>{const team=teams.find(team=>team.network===(p.network||'')&&team.members.has(p.user_id))
  const key=`${p.network||''}:${p.user_id}`,expanded=openPerson===key,work=p.work||[]
  return <div key={key} className={`min-w-0 rounded-md px-2 py-1.5 hover:bg-muted/50 ${expanded?'bg-muted/40':''}`}>
   <div className="flex min-w-0 items-center gap-2">{who(team,p.user_id,p.person,p.working>0)}<button type="button" aria-expanded={expanded} disabled={!work.length} onClick={()=>toggle(key)} className="min-w-0 flex-1 truncate text-left text-[13px] font-semibold">{p.person}{work.length>0&&<span className={`ml-1 inline-block text-[10px] font-normal text-muted-foreground transition-transform ${expanded?'rotate-90':''}`}>›</span>}</button>{status(p.working?'working':undefined,p.last?timeAgo(p.last.at):undefined)}</div>
   {!expanded&&(p.done||p.teams.length>0)&&<p className="ml-6 truncate text-[10px] text-muted-foreground">{[p.done&&`Today: ${p.done}`,p.teams.join(', ')].filter(Boolean).join(' · ')}</p>}
   {!expanded&&p.now.slice(0,1).map((n,i)=><p key={i} title={nowLine(n,false)} className="ml-6 truncate text-[11px] text-muted-foreground">{`${n.agent}${n.title?` — ${n.title}`:''}${n.team?` · ${n.team}`:''}`}</p>)}
   {expanded&&<div className="mt-1">{work.map((w,i)=>{const t=w.project_id?teams.find(t=>t.network===(p.network||'')&&t.target.project===w.project_id):undefined
    return workLine(`${i}`,w.team,[w.now,w.done,!w.now&&w.last?.line].filter(Boolean).join(' · '),w.last?.at,t?.open,w.working)})}</div>}
  </div>}
// Company: everyone on the server and their work, kept apart from the viewer's Teams (owner, 1 Dec), for everyone (owner, 2 Dec).
 // A live reload can keep a list fetched before company existed; skip it instead of crashing the app.
 const companySources=sources.filter(source=>source.company?.length)
 const views:['team'|'person'|'company',string][]=[['team','By Team'],['person','By person'],...(companySources.length?[['company','Company'] as ['company',string]]:[])]
 const companyView=companySources.map(source=><div key={`company:${source.connectionId}`} className="min-w-0">
   {companySources.length>1&&source.network&&<h4 className={`${section} border-t border-border`}>{source.network}</h4>}
   {source.company.map(p=>{const key=`company:${source.connectionId}:${p.user_id}`,expanded=openPerson===key,projects=p.projects||[],agents=p.agents||[],more=projects.length+agents.length>0
    const lines=(title:string,rows:typeof projects)=>rows.length>0&&<div className="mt-1"><p className="ml-6 text-[9.5px] font-medium uppercase tracking-wide text-muted-foreground">{title}</p>{rows.map((x,i)=>workLine(`${title}:${i}`,title==='Agents'?<span className="inline-flex items-center gap-1"><CodingCliIcon provider={x.name.replace(/\s*\(Mac app\)$/,'')} label={x.name}/>{x.name}</span>:x.name,x.done?`Today: ${x.done}`:'',x.last))}</div>
    return <div key={p.user_id} className={`min-w-0 rounded-md px-2 py-1.5 hover:bg-muted/50 ${expanded?'bg-muted/40':''}`}>
    <div className="flex min-w-0 items-center gap-2"><span className="relative inline-flex shrink-0"><Avatar {...p} name={p.person} connection={source.connectionId} className="h-[18px] w-[18px] shrink-0 rounded-full text-[9px]"/>{p.active&&<span aria-label="Working" className="absolute -bottom-px -right-px h-1.5 w-1.5 rounded-full border border-popover bg-emerald-500"/>}</span><button type="button" aria-expanded={expanded} disabled={!more} onClick={()=>toggle(key)} className="min-w-0 flex-1 truncate text-left text-[13px] font-semibold">{p.person}{more&&<span className={`ml-1 inline-block text-[10px] font-normal text-muted-foreground transition-transform ${expanded?'rotate-90':''}`}>›</span>}</button>{status(p.active?'active now':undefined,p.last?timeAgo(p.last):p.online?'Mac app open':'no work this week')}</div>
    {(p.done||agents.length>0||(p.online&&p.last))&&<p className="ml-6 flex min-w-0 items-center gap-1.5 text-[10px] text-muted-foreground">{p.done&&<span className="truncate">Today: {p.done}</span>}{agents.length>0&&<CodingCliIcons names={agents.map(x=>x.name)}/>}{p.online&&p.last&&<span className="shrink-0">· Mac app open</span>}</p>}
    {expanded&&<>{lines('Projects',projects)}{lines('Agents',agents)}</>}
   </div>})}
  </div>)
 const busyPeople=people.filter(p=>p.working>0),earlier=people.filter(p=>!p.working&&(p.done||p.last)),quietPeople=people.filter(p=>!p.working&&!p.done&&!p.last)
 const listed=rows.filter(row=>row.personKey===only).sort((a,b)=>Number(workingRow(b))-Number(workingRow(a)))
 const [lead,...rest]=summary.split(' · ')
 const ownAttention=mine.needsInput>0||ownStuck>0
 const ownTitle=[mine.working>0?`${mine.working} running`:'',mine.needsInput>0?`${mine.needsInput} needs you`:'',ownStuck>0?`${ownStuck} stuck`:''].filter(Boolean).join(' · ')
 const ownPill=hasOwn&&<>
  <button ref={ownBtnRef} type="button" data-testid={TID.WORK_MONITOR} data-state={ownOpen?'open':'closed'} onClick={()=>{setOpen(false);setNeedsOpen(false);setPairOpen(false);setOwnPairOpen(false);setOwnOpen(v=>!v)}} aria-expanded={ownOpen} aria-label="Open active work monitor" title={ownTitle} className={`flex h-7 items-center gap-1 rounded-full border px-2 text-[11px] font-medium tabular-nums transition-colors ${ownAttention?'border-[hsl(var(--warning)/0.45)] bg-[hsl(var(--warning)/0.12)] text-foreground hover:bg-[hsl(var(--warning)/0.18)]':'border-border text-muted-foreground hover:bg-muted hover:text-foreground'}`}>
   <span aria-hidden="true" className={`h-1.5 w-1.5 shrink-0 rounded-full ${ownStuck>0?'bg-destructive':mine.needsInput>0?'bg-[hsl(var(--warning))]':'bg-info motion-safe:animate-pulse'}`}/>
   {mine.working>0&&<span>{mine.working}</span>}
   {mine.working>0&&mine.needsInput>0&&<span aria-hidden="true" className="opacity-50">·</span>}
   {mine.needsInput>0&&<span className="text-[hsl(var(--warning))]">{mine.needsInput}</span>}
   {(mine.working>0||mine.needsInput>0)&&ownStuck>0&&<span aria-hidden="true" className="opacity-50">·</span>}
   {ownStuck>0&&<span className="text-destructive">{ownStuck}!</span>}
  </button>
  {ownOpen&&createPortal(<div ref={ownPanelRef} role="dialog" data-workspace-collapse-ignore="true" aria-label="Your active work" style={ownPosition} className="fixed z-50 flex max-h-[75vh] w-[34rem] max-w-[calc(100vw-1.5rem)] flex-col overflow-hidden rounded-xl border border-border bg-popover p-1.5 shadow-xl"><div ref={setOwnSlot}/></div>,document.body)}
 </>
 // Owner's live Chat together pill (#4968): mirrors the teammate Join pill so the owner sees what is open for
 // teammates and can switch it back to Full chat in one click.
 const soloOwnPair=ownPairRows.length===1?ownPairRows[0]:undefined
 const ownPairPill=ownPairRows.length>0&&<>
  <button ref={ownPairBtnRef} type="button" onClick={()=>{setOpen(false);setOwnOpen(false);setPairOpen(false);setOwnPairOpen(v=>!v)}} aria-expanded={ownPairOpen} aria-label={soloOwnPair?`Your live Pairing: ${soloOwnPair.agent}`:'Your live Pairing sessions'} title="Your chat is live in Pair — click to open or stop pairing" className="hidden h-8 max-w-64 items-center gap-1.5 rounded-full border border-emerald-500/40 bg-emerald-500/10 px-2.5 text-xs font-medium text-foreground transition-colors hover:bg-emerald-500/15 md:flex">
   <span aria-hidden="true" className="h-2 w-2 shrink-0 rounded-full bg-emerald-500 motion-safe:animate-pulse"/>
   <span className="truncate">{soloOwnPair?`Pairing · ${soloOwnPair.agent}${soloOwnPair.presence_count?` · ${soloOwnPair.presence_count} here`:''}`:`${ownPairRows.length} Pairing live`}</span>
   <span aria-hidden="true" className="text-[10px] text-muted-foreground">▾</span>
  </button>
  {ownPairOpen&&createPortal(<div ref={ownPairPanelRef} role="dialog" data-workspace-collapse-ignore="true" aria-label="Your live Pairing sessions" style={ownPairPosition} className="fixed z-50 flex max-h-[75vh] w-80 max-w-[calc(100vw-1.5rem)] flex-col gap-2 overflow-y-auto rounded-xl border border-border bg-popover p-2.5 shadow-xl">
   <div className="flex items-start justify-between gap-2 px-0.5">
    <div>
     <p className="text-xs font-semibold text-foreground">Pairing · Live</p>
     <p className="text-[11px] text-muted-foreground">Auto-stops after 2 h idle. Stopping reverts to Share.</p>
    </div>
    <button type="button" aria-label="Close your Pairing sessions" onClick={()=>setOwnPairOpen(false)} className="text-muted-foreground hover:text-foreground">×</button>
   </div>
   {ownPairRows.map(row=>{
    const ending=endingPairKeys.has(row.key)
    return <div key={row.key} className="flex flex-col gap-2 rounded-lg border border-border bg-card p-2.5">
     <div className="flex min-w-0 items-center gap-1.5">
      <span aria-hidden="true" className="h-2 w-2 shrink-0 rounded-full bg-emerald-500"/>
      <span className="min-w-0 flex-1 truncate text-xs font-semibold text-foreground">{row.agent}</span>
      <span className="shrink-0 text-[10px] font-medium text-emerald-700 dark:text-emerald-400">{row.presence_count?`${row.presence_count} here`:'Live'}</span>
     </div>
     <p className="truncate text-[11px] text-muted-foreground">{row.crew}{row.activity==='running'?' · working':''}</p>
     <div className="flex items-center gap-1.5">
      <button type="button" onClick={()=>openOwnPair(row)} className="rounded-md border border-border bg-muted px-2.5 py-1 text-[11px] font-medium text-foreground hover:bg-muted/80">Open</button>
      <button type="button" disabled={ending} onClick={()=>{void endOwnPair(row)}} className="rounded-md border border-destructive/40 bg-destructive/10 px-2.5 py-1 text-[11px] font-medium text-destructive hover:bg-destructive/15 disabled:opacity-50">{ending?'Stopping…':'Stop pairing'}</button>
     </div>
    </div>
   })}
  </div>,document.body)}
 </>
 // Top-bar Join pill (#4952, #5108): shown only when 1+ live Pair session is open for you.
 const soloPair=pairRows.length===1?pairRows[0]:undefined
 const soloPairInChat=soloPair?isPairActive(soloPair):false
 const pairPill=pairRows.length>0&&<>
  {soloPair
   ?<button type="button" data-testid={TID.CHAT_JOIN} onClick={()=>joinPair(soloPair)} aria-label={soloPairInChat?`In ${soloPair.person}'s ${soloPair.agent}`:`Join ${soloPair.person}'s ${soloPair.agent}`} title={soloPairInChat?`You are pairing in ${soloPair.person}'s chat`:`Join ${soloPair.person}'s Pair session`} className={`hidden h-8 max-w-56 items-center gap-1.5 rounded-full border px-2.5 text-xs font-medium transition-colors md:flex ${soloPairInChat?'border-primary/40 bg-primary/10 text-primary':'border-emerald-500/40 bg-emerald-500/10 text-foreground hover:bg-emerald-500/15'}`}>
    <span aria-hidden="true" className="h-2 w-2 shrink-0 rounded-full bg-emerald-500 motion-safe:animate-pulse"/>
    <Avatar {...soloPair} name={soloPair.person} connection={soloPair.target?.connection} className="h-4 w-4 shrink-0 rounded-full text-[8px]"/>
    <span className="truncate">{soloPairInChat?`In ${soloPair.agent}`:`Join · ${soloPair.agent}`}</span>
   </button>
   :<button ref={pairBtnRef} type="button" onClick={()=>{setOpen(false);setOwnOpen(false);setOwnPairOpen(false);setPairOpen(v=>!v)}} aria-expanded={pairOpen} aria-label="Open live Pairing sessions" className="hidden h-8 items-center gap-1.5 rounded-full border border-emerald-500/40 bg-emerald-500/10 px-2.5 text-xs font-medium text-foreground transition-colors hover:bg-emerald-500/15 md:flex">
    <span aria-hidden="true" className="h-2 w-2 shrink-0 rounded-full bg-emerald-500 motion-safe:animate-pulse"/>
    <span>{pairRows.length} Pairing · Join ▾</span>
   </button>}
  {pairOpen&&pairRows.length>1&&createPortal(<div ref={pairPanelRef} role="dialog" data-workspace-collapse-ignore="true" aria-label="Live Pairing sessions" style={pairPosition} className="fixed z-50 flex max-h-[75vh] w-80 max-w-[calc(100vw-1.5rem)] flex-col gap-1.5 overflow-y-auto rounded-xl border border-border bg-popover p-2 shadow-xl">
   <div className="flex items-center justify-between px-1 text-xs font-semibold">
    <span>Pairing · Live now</span>
    <button type="button" aria-label="Close Pairing list" onClick={()=>setPairOpen(false)} className="text-muted-foreground hover:text-foreground">×</button>
   </div>
   {pairRows.map(row=>{
    const inIt=isPairActive(row)
    return <button key={row.key} type="button" onClick={()=>joinPair(row)} className="flex w-full min-w-0 flex-col gap-1 rounded-lg border border-border bg-card px-2.5 py-2 text-left transition-colors hover:border-emerald-500/40">
     <span className="flex w-full min-w-0 items-center gap-2">
      <Avatar {...row} name={row.person} connection={row.target?.connection} className="h-4 w-4 shrink-0 rounded-full text-[8px]"/>
      <span className="min-w-0 flex-1 truncate text-xs font-semibold text-foreground">{row.agent}</span>
      <span className={`shrink-0 rounded px-1.5 py-0.5 text-[10px] font-semibold leading-none ${inIt?'border border-primary/35 bg-primary/10 text-primary':'border border-emerald-500/40 bg-emerald-500/15 text-emerald-700 dark:text-emerald-300'}`}>{inIt?'Joined':'Join'}</span>
     </span>
     <span className="flex w-full min-w-0 items-center gap-1.5 text-[11px] text-muted-foreground">
      <span className="min-w-0 flex-1 truncate">{row.person} · {row.crew}{row.activity==='running'?' · working':''}</span>
      {!!row.presence_count&&<span className="shrink-0 text-[10px] font-medium text-emerald-700 dark:text-emerald-400">{row.presence_count} here</span>}
     </span>
    </button>
   })}
  </div>,document.body)}
 </>
 const pairInviteToast=pairToast&&createPortal(<div role="status" aria-label="Pairing invitation" className="fixed bottom-4 right-4 z-50 flex w-80 max-w-[calc(100vw-2rem)] items-start gap-2.5 rounded-xl border border-emerald-500/40 bg-popover p-3 shadow-xl">
  <span className="relative mt-0.5 inline-flex shrink-0">
   <Avatar {...pairToast} name={pairToast.person} connection={pairToast.target?.connection} className="h-6 w-6 shrink-0 rounded-full text-[10px]"/>
   <span aria-hidden="true" className="absolute -bottom-px -right-px h-2 w-2 rounded-full border border-popover bg-emerald-500"/>
  </span>
  <div className="min-w-0 flex-1">
   <p className="truncate text-xs font-semibold text-foreground">{pairToast.person} started pairing</p>
   <p className="mt-0.5 truncate text-[11px] text-muted-foreground">{pairToast.agent} · {pairToast.crew}</p>
   <div className="mt-2 flex items-center gap-1.5">
    <button type="button" data-testid={TID.CHAT_JOIN} onClick={()=>joinPair(pairToast)} className="rounded-md border border-emerald-500/40 bg-emerald-500/15 px-2.5 py-1 text-[11px] font-semibold text-emerald-700 hover:bg-emerald-500/20 dark:text-emerald-300">Join now</button>
    <button type="button" onClick={()=>setPairToast(null)} className="rounded-md border border-border bg-muted px-2.5 py-1 text-[11px] font-medium text-foreground hover:bg-muted/80">Not now</button>
   </div>
  </div>
 </div>,document.body)
 const pairRequestToast=!pairToast&&pairReqToast&&createPortal(<div role="status" aria-label="Pair request" className="fixed bottom-4 right-4 z-50 flex w-80 max-w-[calc(100vw-2rem)] items-start gap-2.5 rounded-xl border border-amber-500/40 bg-popover p-3 shadow-xl">
  <div className="min-w-0 flex-1">
   <p className="truncate text-xs font-semibold text-foreground">{pairReqToast.req.requester_name||'A teammate'} asked to pair</p>
   <p className="mt-0.5 truncate text-[11px] text-muted-foreground">{pairReqToast.req.agent_name||'Your chat'} · {pairReqToast.team.name}</p>
   {pairReqToast.req.note&&<p className="mt-1 truncate text-[11px] text-foreground/90">“{pairReqToast.req.note}”</p>}
   <div className="mt-2 flex flex-wrap items-center gap-1.5">
    <button type="button" disabled={answeringPairReqKeys.has(pairReqToast.key)} onClick={()=>void answerPairReq(pairReqToast,'approve')} className="rounded-md border border-emerald-500/40 bg-emerald-500/15 px-2.5 py-1 text-[11px] font-semibold text-emerald-700 hover:bg-emerald-500/20 disabled:opacity-50 dark:text-emerald-300">Pair with {pairReqToast.req.requester_name||'them'}</button>
    <button type="button" disabled={answeringPairReqKeys.has(pairReqToast.key)} onClick={()=>void answerPairReq(pairReqToast,'approve_everyone')} className="rounded-md border border-border bg-muted px-2 py-1 text-[11px] font-medium text-foreground hover:bg-muted/80 disabled:opacity-50">Everyone</button>
    <button type="button" disabled={answeringPairReqKeys.has(pairReqToast.key)} onClick={()=>void answerPairReq(pairReqToast,'decline')} className="rounded-md px-2 py-1 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50">Not now</button>
   </div>
  </div>
 </div>,document.body)
 if(!notice&&!teams.length&&!companySources.length)return <div ref={rootRef} className="flex items-center gap-1.5">{own}{ownPill}{needsTray}</div>
 return <div ref={rootRef} className="relative flex items-center gap-1.5" data-theme-team-working={workingRows.length>0?'true':'false'} data-theme-team-waiting={needsInput>0?'true':'false'}>
  {own}{ownPill}{needsTray}{ownPairPill}{pairPill}{pairInviteToast}{pairRequestToast}
  {/* Not on phones (owner, 27 Nov): the Team panel stays in each project. Users can also hide this pill and use Company › Teams (owner, 6 Dec). */}
  {showInHeader&&<button type="button" data-testid={TID.TEAM_MONITOR} data-state={open?'open':'closed'} onClick={()=>{setOwnOpen(false);setNeedsOpen(false);setPairOpen(false);setOwnPairOpen(false);setOpen(v=>!v)}} aria-expanded={open} aria-label="Open Team monitor" title={`Team · ${workingPeople} working${needsInput>0?` · ${needsInput} needs you`:''}`} className="hidden h-7 items-center gap-1 rounded-full border border-border px-2 text-[11px] font-medium tabular-nums text-muted-foreground hover:bg-muted hover:text-foreground md:flex"><Users className="h-3 w-3 shrink-0" aria-hidden="true"/><span>{workingPeople}</span>{needsInput>0&&<span className="text-warning">· {needsInput}</span>}</button>}
  {showInHeader&&open&&createPortal(<div ref={panelRef} role="dialog" data-workspace-collapse-ignore="true" aria-label="Team monitor" style={position} className="fixed z-50 flex max-h-[75vh] w-[25rem] max-w-[calc(100vw-1.5rem)] flex-col overflow-y-auto rounded-xl border border-border bg-popover p-2 shadow-xl">
   {selected?<><div className="flex items-center gap-2 border-b border-border px-1 pb-1">{avatar(selected)}<b className="text-xs">{selected.name}</b><span className="text-[10px] text-muted-foreground">{listed.length} agents</span><button type="button" aria-label="Back to all Teams" className="ml-auto text-xs" onClick={()=>setOnly('')}>×</button></div>{listed.map(rowView)}{!listed.length&&<p className="p-2 text-xs text-muted-foreground">{selected.name} hasn't added an agent to this Team yet.</p>}{listed.length>0&&<button type="button" onClick={askPerson} className="px-2 py-1 text-left text-xs text-primary">✦ Ask my agent to ask {selected.name}’s agents…</button>}</>:<>
    {(needs.length>0||pairReqs.length>0)&&<section aria-label="Needs you"><h3 className={section}>Needs you</h3><ol className="divide-y divide-amber-500/20 rounded-lg border border-amber-500/40 bg-amber-50/60 dark:bg-amber-500/5">
     {pairReqs.map(entry=>{
      const busy=answeringPairReqKeys.has(entry.key)
      return <li key={entry.key} className="p-2.5 text-xs">
       <p className="font-semibold text-foreground">{entry.req.requester_name||'A teammate'} asked to pair on {entry.req.agent_name||'your chat'}</p>
       <p className="mt-0.5 text-[11px] text-muted-foreground">{entry.team.name}{entry.req.note?` · “${entry.req.note}”`:''}</p>
       <div className="mt-2 flex flex-wrap items-center gap-1.5">
        <button type="button" disabled={busy} onClick={()=>void answerPairReq(entry,'approve')} className="rounded-md border border-emerald-500/40 bg-emerald-500/15 px-2 py-1 text-[11px] font-semibold text-emerald-700 hover:bg-emerald-500/20 disabled:opacity-50 dark:text-emerald-300">Pair with {entry.req.requester_name||'them'}</button>
        <button type="button" disabled={busy} onClick={()=>void answerPairReq(entry,'approve_everyone')} className="rounded-md border border-border bg-background px-2 py-1 text-[11px] font-medium text-foreground hover:bg-muted disabled:opacity-50">Everyone</button>
        <button type="button" disabled={busy} onClick={()=>void answerPairReq(entry,'decline')} className="rounded-md px-2 py-1 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50">Not now</button>
       </div>
      </li>
     })}
     {needs.map(({team,need})=><NeedCard key={`${team.key}:${need.id}`} need={need} onAnswer={answer(team)} openFile={(need,file)=>teamRequest<TaskFileContent>(team.target,`/activity?task=${encodeURIComponent(need)}&file=${encodeURIComponent(file.id)}`)}/>)}
    </ol></section>}
    <section aria-label="Your Teams">
     <div className="flex items-center px-2 pt-1"><h3 className="flex-1 text-[13px] font-semibold">{view==='company'?'Company':'Your Teams'}</h3><span role="radiogroup" aria-label="Group" className="inline-flex rounded-md bg-muted p-0.5 text-[11px]">{views.map(([value,label])=><button key={label} type="button" role="radio" aria-checked={view===value} onClick={()=>setView(value)} className={`rounded px-2 py-0.5 ${view===value?'bg-background text-foreground shadow-sm':'text-muted-foreground'}`}>{label}</button>)}</span></div>
     {view!=='company'&&summary&&<p className="px-2 pb-1 text-[11px] text-muted-foreground">{lead.includes('working')?<b className="font-semibold text-emerald-700 dark:text-emerald-400">{lead}</b>:lead}{rest.map(part=>` · ${part}`).join('')}</p>}
     {view==='company'?<><p className="px-2 pb-1 text-[11px] text-muted-foreground">Everyone on the server, in Teams or not</p>{companyView}</>:view==='person'?<>
      {busyPeople.length>0&&<><h4 className={`${section} border-t border-border`}>Working now</h4>{busyPeople.map(personView)}</>}
      {earlier.length>0&&<><h4 className={`${section} border-t border-border`}>Earlier</h4>{earlier.map(personView)}</>}
      {quietLine(quietPeople.map(p=>({key:`${p.network||''}:${p.user_id}`,name:p.person})),`${quietPeople.length} ${quietPeople.length===1?'person':'people'} quiet today`)}
     </>:byTeam}
    </section>
   </>}
   {!selected&&(teams[0]||notice)&&<div className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-1 border-t border-border px-2 pt-2 text-[11px]">{teams[0]&&<button type="button" onClick={()=>{setOpen(false);openTeamsOverview()}} className="flex-1 text-left font-medium text-emerald-700 dark:text-emerald-400">Open overview →</button>}<button type="button" onClick={()=>{setOpen(false);setShowInHeader(false);useChatStore.getState?.()?.addToast?.('Team monitor hidden from top bar. Re-enable anytime in Company › Teams.','info')}} className="shrink-0 text-muted-foreground hover:text-foreground">Hide from top bar</button>{notice&&<span role="status" className="w-full text-[10px] text-warning">{notice}</span>}</div>}
  </div>,document.body)}
 </div>
}
