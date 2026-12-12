import { agentPurposeTooltip } from '../../utils/agentPurposeTooltip'
import type { TeamOnlineProject, TeamOverlap, TeamPairRequest, TeamTabPerson, TeamTarget, WorkContext } from './teamApi'
import { TeamSidebarRowActions } from './TeamSidebarRowActions'
import type { TeamFeedItem } from '../../generated/team'
import { WorkContextChip } from './WorkContextChip'
import { AgentCardOnHover } from './AgentCardPreview'
import { OverlapChip } from './OverlapChip'
import { CodingCliIcon } from '../../components/chat/CodingCliIcon'
import { AgentPlaceMark } from '../../components/chat/AgentIcon'
import { Avatar, type AvatarFields } from '../../components/ui/Avatar'
import { useEffect, useState, type ReactNode } from 'react'
import { ArrowLeft, Globe, Pencil, Sparkles, Users, X } from 'lucide-react'
import { MODE_WORD, teammateChatMode } from './TeammateChatMode'
import { formatRelativeIso } from '../../utils/relativeTime'
import { TID } from '../../testids'

const teamAgentSharing = (row: TeamPanelAgent) => row.can_pair_write ? 'chat-together' : row.chat_share === 'agent' ? 'agent-only' : row.chat_share === 'summaries' ? 'summaries' : 'full-chat'

/** All rows and live lines are already admitted/filtered by the server. */
export type TeamPanelAgent = AvatarFields & {
 purpose?: string; features?: string; responsibilities?: string; examples?: string[]; when_others_ask?: string
 connection?: string; id: string; name: string; person: string; person_id?: string; online_project?: string; mine: boolean
 address?: string; in_team?: boolean; terminal?: boolean; can_fork?: boolean; pair_request?: TeamPairRequest; pair_joined?: boolean; in_chat?: boolean
 client_build?:string; update_needed?:boolean; cli?: string; engine?: string; model_id?: string; reasoning_effort?: string
 online: boolean; place: string; activity?: string; last_message?: string; last_message_at?: string; typing?: boolean
 task_state?: string; chat_readable?: boolean; offline_line?: string; chat_share?: string; can_pair_write?: boolean; presence_count?: number; worker?: boolean
 work_context?: WorkContext
 overlaps?: TeamOverlap[]
}
export type TeamPanelShared = { key: string; name: string }
export type TeamPanelEvent = TeamFeedItem
export type TeamPanelView = 'live' | 'agents' | 'shared'
const titles: Record<TeamPanelView,string> = {live:'Team', agents:'All agents', shared:'Shared by you'}
const name = (row:TeamPanelAgent) => row.name
const working = (row:TeamPanelAgent) => row.activity==='running'||row.activity==='waiting'
/** An agent's row says when it last worked for 30 minutes after it stops (owner, 7 Dec). */
export const RECENT_WORK_MS = 30*60*1000
const recentlyWorked = (row:TeamPanelAgent, now=Date.now()) => {
 const at=row.last_message_at?Date.parse(row.last_message_at):NaN
 return !working(row)&&Number.isFinite(at)&&now-at>=0&&now-at<RECENT_WORK_MS
}
const person = (row:TeamPanelAgent) => row.person
const status = (row:TeamPanelAgent) => row.task_state==='needs_you' ? 'needs you' : row.task_state==='blocked' ? 'blocked' : row.task_state==='stalled' ? 'stalled' : row.typing ? 'typing…' : row.activity==='waiting' ? `waiting for ${row.mine?'you':row.person}` : row.activity==='running' ? 'running' : row.mine||row.online ? 'idle' : 'offline'
const runtime = (row:TeamPanelAgent, includeHelper=false) => [person(row),row.place==='mac'?'Mac':'Server',row.cli||row.engine,includeHelper&&row.client_build&&`AgentWorks ${row.client_build}${row.update_needed?' · Update needed':''}`,row.model_id,row.reasoning_effort].filter(Boolean).join(' · ')

/** Shared Mac/web live panel; detail views replace the right panel, not inline disclosures. */
export function TeamPanel({scope,connection,target,agents,onAsk,people=[],selectedPerson,onPersonSelect,onNavigate,view='live',shared=[],onShared,files,onlineProjects=[],onOpenProject,onCatchUp}: {
 connection?:string
 target?:TeamTarget
 people?:TeamTabPerson[]; selectedPerson?:string; onPersonSelect?:(id?:string)=>void
 /** Server projects with this Team in their Users (from the server); their agents are the rows whose online_project is the project. */
 onlineProjects?:TeamOnlineProject[]
 /** Opens the online project on its server's website. */
 onOpenProject?:(id:string)=>void
 /** Opens Person / Multi-person / Entire-team Catch me up (#5110). */
 onCatchUp?:(userIds?:string[])=>void
 scope:string; agents:TeamPanelAgent[]; onAsk:(row:TeamPanelAgent)=>void
 view?:TeamPanelView; onNavigate:(view:TeamPanelView)=>void; shared?:TeamPanelShared[]; onShared?:(row:TeamPanelShared)=>void
 /** The shared folder's sync row (TeamFilesRow), under the working agents in the live view. */
 files?:ReactNode
}) {
 const [query,setQuery]=useState('')
 useEffect(()=>{setQuery('')},[scope,view])

 const rows=agents.filter(row=>!row.mine)
 const busy=rows.filter(row=>working(row))
 const selectedUser=people.find(person=>person.user_id===selectedPerson&&person.note!=='invited')
 const selectedProject=!selectedUser?onlineProjects.find(mate=>mate.id===selectedPerson):undefined
 // A helper agent works for another agent, so it isn't listed under the person.
 const personal=selectedUser
  ?[...agents.filter(row=>row.person_id===selectedUser.user_id&&!row.worker)].sort((a,b)=>Number(working(b))-Number(working(a)))
  :selectedProject
   ?[...agents.filter(row=>row.online_project===selectedProject.project_id&&!row.worker)].sort((a,b)=>Number(working(b))-Number(working(a)))
   :[]
 const globeBadge=<span className="relative inline-flex h-4 w-4 shrink-0 items-center justify-center rounded-full bg-emerald-100 text-emerald-700 dark:bg-emerald-900 dark:text-emerald-300"><Globe aria-hidden="true" className="h-2.5 w-2.5"/><span className="absolute -bottom-px -right-px h-1.5 w-1.5 rounded-full border border-background bg-emerald-500"/></span>
 const button='flex w-full min-w-0 items-start gap-2 rounded-md px-1 py-1.5 text-left hover:bg-background/40 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'
 const agent=(row:TeamPanelAgent)=><button key={row.id} type="button" data-testid={TID.TEAM_AGENT} data-id={row.id} data-sharing={teamAgentSharing(row)} aria-label={`Open ${row.person}'s ${row.name}`} onClick={()=>onAsk(row)} className={button} title={agentPurposeTooltip(row,[runtime(row,true),!row.mine&&MODE_WORD[teammateChatMode({canPairWrite:row.can_pair_write,chatShare:row.chat_share})]].filter(Boolean).join(' · '))}>
  <Avatar {...row} name={person(row)} className="mt-0.5 h-6 w-6 shrink-0 text-[10px]"/><AgentPlaceMark place={row.place==='server'?'server':'mac'}/>
  <span className="min-w-0 flex-1"><span className="flex min-w-0 items-center gap-1.5"><span className="truncate text-xs font-medium">{name(row)}{row.update_needed&&<span> · Update needed</span>}</span></span>
   {(row.work_context?.team_issue || !!row.overlaps?.length) && <span className="mt-0.5 flex flex-wrap items-center gap-1">{row.work_context && <WorkContextChip workContext={row.work_context} compact />}{!!row.overlaps?.length && <OverlapChip overlaps={row.overlaps} compact />}</span>}
   {!!row.examples?.length && <span className="block text-xs text-muted-foreground">Ask me to: {row.examples.join(' · ')}</span>}
   <span className="block truncate text-[10px] text-muted-foreground">{runtime(row)}</span>
   <span className={`block truncate text-[11px] ${row.activity==='waiting'?'text-amber-600 dark:text-amber-400':working(row)?'text-emerald-600 dark:text-emerald-400':'text-muted-foreground'}`}>
    {status(row)}
    {row.last_message&&<span className="text-muted-foreground"> · {!working(row)&&formatRelativeIso(row.last_message_at)?`${formatRelativeIso(row.last_message_at)} · `:''}{row.last_message}</span>}
   </span>
   {!row.online&&!working(row)&&row.offline_line&&<span className="block text-[10px] text-muted-foreground">{row.offline_line}</span>}
  </span>
 </button>
 const personRow='flex w-full min-w-0 items-center gap-2 rounded-md px-1.5 py-1 text-left hover:bg-background/40 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'
 const compactAgent=(row:TeamPanelAgent,list=false)=>{
  // The name, then one line on what it can be asked about (owner, 11 Dec); the whole text is in the tooltip.
  const line=row.purpose?.trim()
  const state=row.activity==='waiting'?'waiting':working(row)?'running':'idle'
  // The last message and purpose are in the tooltip, not on the row (owner, 1 Dec: not relevant, too much space); the
  // row keeps a line only when the agent waits for someone.
  const waitingLine=row.activity==='waiting'?status(row):''
  const workedLine=recentlyWorked(row)?`worked ${formatRelativeIso(row.last_message_at,{style:'long'})}`:''
  const rowButton=<button key={row.id} type="button" data-testid={TID.TEAM_AGENT} data-id={row.id} data-sharing={teamAgentSharing(row)} aria-label={`Open ${row.person}'s ${row.name}`} onClick={()=>onAsk(row)} title={target&&!row.mine?undefined:agentPurposeTooltip(row,[runtime(row,true),status(row),!row.mine&&MODE_WORD[teammateChatMode({canPairWrite:row.can_pair_write,chatShare:row.chat_share})],row.update_needed&&'Update needed',row.last_message].filter(Boolean).join(' · '))} className={`group flex w-full min-w-0 flex-col gap-0.5 rounded-md px-1.5 py-1 text-left hover:bg-background/40 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring ${state==='idle'?'opacity-65':''}`}>
   <span className="flex w-full min-w-0 items-center gap-1.5">
    <span className="min-w-0 flex-1 truncate text-xs font-medium text-foreground">{name(row)}</span>
    {row.mine&&row.online_project&&row.in_team===false&&<span className="shrink-0 text-[10px] text-muted-foreground" title="Not shared with the Team">Only you</span>}
    
    <CodingCliIcon provider={row.cli||row.engine} className="inline-flex h-3.5 w-3.5 shrink-0 items-center opacity-80"/>
    <AgentPlaceMark place={row.place==='server'?'server':'mac'}/>
   </span>
   {line&&<span className="block w-full min-w-0 truncate text-[11px] text-muted-foreground">{line}</span>}
   {waitingLine&&<span className="block w-full min-w-0 truncate pl-3 text-[11px] text-amber-600 dark:text-amber-400">{waitingLine}</span>}
   {workedLine&&<span className="block w-full min-w-0 truncate pl-3 text-[11px] text-muted-foreground">{workedLine}</span>}
   {(row.work_context?.team_issue||!!row.overlaps?.length)&&<span className="flex w-full min-w-0 flex-wrap items-center gap-1 pl-3 pt-0.5">{row.work_context&&<WorkContextChip workContext={row.work_context} compact/>}{!!row.overlaps?.length&&<OverlapChip overlaps={row.overlaps} compact/>}</span>}
  </button>
  // Ask, Summarize, Pair and Fork: icons on hover in the list, full buttons on the person's own page.
  // Pointing at a teammate's agent opens its card beside the row (owner, 12 Dec).
  const card={name:name(row),owner:row.mine?undefined:row.person,purpose:row.purpose,features:row.features,responsibilities:row.responsibilities,limits:row.when_others_ask,examples:row.examples,workContext:row.work_context}
  if(!target||row.mine)return rowButton
  return <AgentCardOnHover key={row.id} card={card}><div className="group/row relative">{rowButton}<TeamSidebarRowActions target={target} row={row} onAsk={()=>onAsk(row)} icons={list}/></div></AgentCardOnHover>
 }
 const selected=selectedUser||selectedProject
 // One row per person, not per agent (owner, 11 Dec): photo, name and what they're on; their agents are one click in.
 const teammates=people.filter(item=>!item.you&&item.note!=='you'&&item.note!=='invited')
 // Under a person: working agents first, then the ones that worked last; three, and the rest one click in. Active Pair
 // chats are in the left menu, helpers under the agent they work for.
 const lastAt=(row:TeamPanelAgent)=>Date.parse(row.last_message_at||'')||0
 const listed=(list:TeamPanelAgent[])=>list.filter(row=>!row.worker&&!row.can_pair_write).sort((a,b)=>Number(working(b))-Number(working(a))||lastAt(b)-lastAt(a))
 // Agents without a line are left out of the list (owner, 11 Dec); they count in the link to the person's page.
 const agentList=(list:TeamPanelAgent[],of:string,more:()=>void)=>{
  const lined=list.filter(row=>row.purpose?.trim()).slice(0,3),rest=list.length-lined.length
  return list.length>0&&<div className="space-y-0.5 pl-6">
  {lined.map(row=>compactAgent(row,true))}
  {rest>0&&<button type="button" aria-label={`Show all of ${of}'s agents`} onClick={more} className="px-1.5 text-[11px] text-muted-foreground hover:text-primary">{lined.length?`+${rest} more`:`${rest} ${rest===1?'agent':'agents'}`}</button>}
 </div>}
 const personalWorking=personal.filter(working)
 const personalIdle=personal.filter(row=>!working(row))
 const avatarConnection=connection||personal[0]?.connection||agents[0]?.connection
 const ordered=[...busy,...rows.filter(row=>!working(row)&&row.online),...rows.filter(row=>!working(row)&&!row.online)]
 const results=ordered.filter(row=>[name(row),runtime(row),status(row),row.work_context?.repo,row.work_context?.branch,row.work_context?.issue_ref,row.work_context?.pr_number?`PR #${row.work_context.pr_number}`:''].join(' ').toLowerCase().includes(query.trim().toLowerCase()))
 return <section data-testid={TID.TEAM_PANEL} data-view={view} aria-label={view==='live'?'Team live panel':titles[view]} className={`min-w-0 ${view==='live'?'space-y-2.5 text-[11px]':'space-y-2 text-sm'}`}>
  {view!=='live'&&<header className="sticky top-0 z-10 space-y-2 bg-surface-panel pb-2"><button type="button" onClick={()=>onNavigate('live')} className="flex items-center gap-1 text-xs text-primary"><ArrowLeft aria-hidden="true" className="h-3 w-3"/>Team</button><h2 className="text-sm font-semibold">{titles[view]}</h2></header>}
  {view==='live'&&<>
   {selected?<section aria-label={selectedProject?`Always-on agents in ${selectedProject.name}`:`${selected.name}'s agents`} className="space-y-0.5">
    <div className="flex items-center gap-1.5 border-t border-border/60 px-1.5 pt-2 pb-1" title={selectedProject?`Always-on agents in ${selectedProject.name} · ${selectedProject.line}`:selected.name}>
     {selectedProject?globeBadge:<Avatar {...selectedUser!} name={selectedUser!.name} connection={avatarConnection} className="h-4 w-4 shrink-0 aspect-square leading-none text-[8px]"/>}
     <span className="min-w-0 flex-1 truncate text-xs font-medium text-foreground">{selectedProject?`Always-on agents · ${selectedProject.name}`:selected.name}</span>
     {selectedUser&&onCatchUp&&<button type="button" onClick={()=>onCatchUp([selectedUser.user_id])} title={`Catch me up on ${selectedUser.name}'s work`} aria-label={`Catch me up on ${selectedUser.name}`} className="inline-flex shrink-0 items-center gap-1 rounded px-1.5 py-0.5 text-[10.5px] font-medium text-muted-foreground hover:bg-muted hover:text-primary"><Sparkles aria-hidden="true" className="h-3 w-3"/><span>Catch up</span></button>}
     {selectedProject&&onOpenProject&&<button type="button" onClick={()=>onOpenProject(selectedProject.id)} className="shrink-0 text-[11px] font-medium text-primary hover:underline">Open ↗</button>}
     <button type="button" aria-label="Back to people" onClick={()=>onPersonSelect?.(undefined)} className="rounded p-0.5 text-muted-foreground hover:bg-background/40 hover:text-foreground"><X className="h-3.5 w-3.5"/></button>
    </div>
    {personalWorking.map(row=>compactAgent(row))}
    {personalWorking.length>0&&personalIdle.length>0&&<p className="px-1.5 pt-1.5 text-[10.5px] font-medium text-muted-foreground/80">Idle</p>}
    {personalIdle.map(row=>compactAgent(row))}
    {!personal.length&&<p className="px-1.5 py-2 text-xs text-muted-foreground">{selectedProject?'No always-on agents here yet.':`${selectedUser!.name} hasn't added an agent to this Team yet.`}</p>}
   </section>:<>
    {teammates.length>0&&<div role="group" aria-label="Team people" className="space-y-1.5">
     {teammates.map(item=>{
      const theirs=listed(rows.filter(row=>row.person_id===item.user_id&&!row.online_project))
      return <div key={item.user_id}>
       <button type="button" data-testid={TID.TEAM_MEMBER} data-id={item.user_id} aria-label={`Show ${item.name}'s agents`} title={[item.name,item.doing,item.presence?.line].filter(Boolean).join(' · ')} onClick={()=>onPersonSelect?.(item.user_id)} className={personRow}>
        <span className="relative inline-flex shrink-0"><Avatar {...item} name={item.name} connection={avatarConnection} className="h-6 w-6 shrink-0 aspect-square leading-none text-[10px]"/>{item.presence?.online&&<span role="img" aria-label="Mac online" className="absolute -bottom-px -right-px h-2 w-2 rounded-full border border-background bg-emerald-500"/>}</span>
        <span className="min-w-0 flex-1"><span className="flex min-w-0 items-baseline gap-1.5"><span className="truncate text-xs font-medium text-foreground">{item.name}</span>{item.presence?.tone==='away'&&<span className="shrink-0 text-[11px] text-amber-600 dark:text-amber-400">Offline</span>}</span>
         {item.doing&&<span className="block truncate text-[11px] text-muted-foreground">{item.doing}</span>}
         {!rows.some(row=>row.person_id===item.user_id)&&<span className="block truncate text-[11px] text-muted-foreground">No agents shared yet</span>}</span>
       </button>
       {agentList(theirs,item.name,()=>onPersonSelect?.(item.user_id))}
      </div>})}
    </div>}
    {onlineProjects.map(mate=>{
     // The Team's agents that run on the server are not a person (owner, 11 Dec): a plain heading, no photo.
     const theirs=listed(agents.filter(row=>row.online_project===mate.project_id))
     return <div key={mate.id} role="group" aria-label={`Always-on agents in ${mate.name}`} className="border-t border-border/60 pt-2">
      <button type="button" aria-label={`Show always-on agents in ${mate.name}`} title={`${mate.name} · ${mate.line}`} onClick={()=>onPersonSelect?.(mate.id)} className={`${personRow} text-[11px] text-muted-foreground`}>
       <span className="min-w-0 flex-1 truncate">Always-on agents{onlineProjects.length>1?` · ${mate.name}`:''}</span>
      </button>
      {agentList(theirs,mate.name,()=>onPersonSelect?.(mate.id))}
     </div>})}
   </>}
   {!selected&&files&&<div className={teammates.length+onlineProjects.length>0?'border-t border-border/60 pt-2':undefined}>{files}</div>}
  </>}
  {view==='agents'&&<><input type="search" name="team-agents-search" aria-label="Search Team agents" placeholder="Search agents or people…" value={query} onChange={e=>setQuery(e.target.value)} className="w-full rounded border border-border bg-background px-2 py-1.5 text-xs"/><div aria-label="All Team agents" className="space-y-0.5">{results.map(row=>agent(row))}{!results.length&&<p className="text-xs text-muted-foreground">No matching agents.</p>}</div></>}
  {view==='shared'&&<div aria-label="Your shared agents">{shared.map(row=><button key={row.key} type="button" onClick={()=>onShared?.(row)} className={button}><Users aria-hidden="true" className="h-4 w-4 shrink-0 text-muted-foreground"/><span className="min-w-0 flex-1"><span className="block truncate text-xs">{row.name}</span><span className="block text-[10px] text-muted-foreground">Whole team</span></span><Pencil aria-hidden="true" className="h-3 w-3 text-muted-foreground"/></button>)}</div>}
 </section>
}
