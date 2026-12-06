import { agentPurposeTooltip } from '../../utils/agentPurposeTooltip'
import type { TeamOnlineProject, TeamOverlap, TeamPairRequest, TeamTabPerson, TeamTarget, WorkContext } from './teamApi'
import { TeamSidebarRowActions } from './TeamSidebarRowActions'
import type { TeamFeedItem } from '../../generated/team'
import { WorkContextChip } from './WorkContextChip'
import { OverlapChip } from './OverlapChip'
import { CodingCliIcon } from '../../components/chat/CodingCliIcon'
import { AgentPlaceMark } from '../../components/chat/AgentIcon'
import { Avatar, type AvatarFields } from '../../components/ui/Avatar'
import { useEffect, useState, type ReactNode } from 'react'
import { ArrowLeft, Globe, MessageSquareLock, Pencil, Sparkles, Users, X } from 'lucide-react'
import { formatRelativeIso } from '../../utils/relativeTime'
import { TID } from '../../testids'

const teamAgentSharing = (row: TeamPanelAgent) => row.can_pair_write ? 'chat-together' : row.chat_share === 'agent' ? 'agent-only' : row.chat_share === 'summaries' ? 'summaries' : 'full-chat'

/** All rows and live lines are already admitted/filtered by the server. */
export type TeamPanelAgent = AvatarFields & {
 purpose?: string; examples?: string[]
 connection?: string; id: string; name: string; person: string; person_id?: string; online_project?: string; mine: boolean
 address?: string; in_team?: boolean; terminal?: boolean; can_fork?: boolean; pair_request?: TeamPairRequest; in_chat?: boolean
 client_build?:string; update_needed?:boolean; cli?: string; engine?: string; model_id?: string; reasoning_effort?: string
 online: boolean; place: string; activity?: string; last_message?: string; last_message_at?: string; typing?: boolean
 task_state?: string; chat_readable?: boolean; offline_line?: string; chat_share?: string; can_pair_write?: boolean; presence_count?: number
 work_context?: WorkContext
 overlaps?: TeamOverlap[]
}
export type TeamPanelShared = { key: string; name: string; chosen?: number }
export type TeamPanelEvent = TeamFeedItem
export type TeamPanelView = 'live' | 'agents' | 'shared' | 'ask'
const titles: Record<TeamPanelView,string> = {live:'Team', agents:'All agents', shared:'Shared by you', ask:'Agent'}
const name = (row:TeamPanelAgent) => row.name
const working = (row:TeamPanelAgent) => row.activity==='running'||row.activity==='waiting'
const person = (row:TeamPanelAgent) => row.person
const status = (row:TeamPanelAgent) => row.task_state==='needs_you' ? 'needs you' : row.task_state==='blocked' ? 'blocked' : row.task_state==='stalled' ? 'stalled' : row.typing ? 'typing…' : row.activity==='waiting' ? `waiting for ${row.mine?'you':row.person}` : row.activity==='running' ? 'running' : row.mine||row.online ? 'idle' : 'offline'
const runtime = (row:TeamPanelAgent, includeHelper=false) => [person(row),row.place==='mac'?'Mac':'Server',row.cli||row.engine,includeHelper&&row.client_build&&`AgentWorks ${row.client_build}${row.update_needed?' · Update needed':''}`,row.model_id,row.reasoning_effort].filter(Boolean).join(' · ')

/** Shared Mac/web live panel; detail views replace the right panel, not inline disclosures. */
export function TeamPanel({scope,connection,target,agents,onAsk,people=[],selectedPerson,onPersonSelect,onNavigate,view='live',shared=[],onShared,teamAgentAsk,askLabel,summary,files,onlineProjects=[],onOpenProject,onCatchUp}: {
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
 teamAgentAsk?:ReactNode; askLabel?:string
 /** Today's team summary card (TeamDigestSummary), at the top of the live view (#5143). */
 summary?:ReactNode
 /** The shared folder's sync row (TeamFilesRow), under the working agents in the live view. */
 files?:ReactNode
}) {
 const [query,setQuery]=useState('')
 useEffect(()=>{setQuery('')},[scope,view])

 const rows=agents.filter(row=>!row.mine)
 const pairChats=rows.filter(row=>row.can_pair_write&&!row.in_chat).sort((a,b)=>Number(b.online)-Number(a.online)||Number(working(b))-Number(working(a))||a.name.localeCompare(b.name))
 const pairLiveCount=pairChats.filter(row=>row.online).length
 const busy=rows.filter(row=>working(row))
 const selectedUser=people.find(person=>person.user_id===selectedPerson&&person.note!=='invited')
 const selectedProject=!selectedUser?onlineProjects.find(mate=>mate.id===selectedPerson):undefined
 const personal=selectedUser
  ?[...agents.filter(row=>row.person_id===selectedUser.user_id)].sort((a,b)=>Number(working(b))-Number(working(a)))
  :selectedProject
   ?[...rows.filter(row=>row.online_project===selectedProject.project_id)].sort((a,b)=>Number(working(b))-Number(working(a)))
   :[]
 const globeBadge=<span className="relative inline-flex h-4 w-4 shrink-0 items-center justify-center rounded-full bg-emerald-100 text-emerald-700 dark:bg-emerald-900 dark:text-emerald-300"><Globe aria-hidden="true" className="h-2.5 w-2.5"/><span className="absolute -bottom-px -right-px h-1.5 w-1.5 rounded-full border border-background bg-emerald-500"/></span>
 const button='flex w-full min-w-0 items-start gap-2 rounded-md px-1 py-1.5 text-left hover:bg-background/40 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'
 const agent=(row:TeamPanelAgent)=><button key={row.id} type="button" data-testid={TID.TEAM_AGENT} data-id={row.id} data-sharing={teamAgentSharing(row)} aria-label={`Open ${row.person}'s ${row.name}`} onClick={()=>onAsk(row)} className={button} title={agentPurposeTooltip(row,runtime(row,true))}>
  <Avatar {...row} name={person(row)} className="mt-0.5 h-6 w-6 shrink-0 text-[10px]"/><AgentPlaceMark place={row.place==='server'?'server':'mac'}/>
  <span className="min-w-0 flex-1"><span className="flex min-w-0 items-center gap-1.5"><span className="truncate text-xs font-medium">{name(row)}{row.update_needed&&<span> · Update needed</span>}</span>{!row.mine&&row.can_pair_write&&<span title="Pairing: join and send messages directly in this chat" className="shrink-0 rounded-full border border-emerald-500/35 bg-emerald-500/10 px-1.5 py-0.5 text-[10px] font-medium leading-none text-emerald-700 dark:text-emerald-400">Pairing</span>}{!row.mine&&!row.can_pair_write&&row.chat_share==='summaries'&&<span title="Summaries only: ask this agent or read its lines in the team digest; its chat isn't openable" className="shrink-0 rounded-full bg-muted/70 px-1.5 py-0.5 text-[10px] font-medium leading-none text-muted-foreground">Summaries only</span>}{!row.mine&&!row.can_pair_write&&row.chat_share==='agent'&&<span title="Private chat: ask this agent or hand it work; its chat stays with its person" className="shrink-0 rounded-full bg-muted/70 px-1.5 py-0.5 text-[10px] font-medium leading-none text-muted-foreground">Private chat</span>}</span>
   {(row.work_context || !!row.overlaps?.length) && <span className="mt-0.5 flex flex-wrap items-center gap-1">{row.work_context && <WorkContextChip workContext={row.work_context} compact />}{!!row.overlaps?.length && <OverlapChip overlaps={row.overlaps} compact />}</span>}
   {!!row.examples?.length && <span className="block text-xs text-muted-foreground">Ask me to: {row.examples.join(' · ')}</span>}
   <span className="block truncate text-[10px] text-muted-foreground">{runtime(row)}</span>
   <span className={`block truncate text-[11px] ${row.activity==='waiting'?'text-amber-600 dark:text-amber-400':working(row)?'text-emerald-600 dark:text-emerald-400':'text-muted-foreground'}`}>
    {status(row)}
    {row.last_message&&<span className="text-muted-foreground"> · {!working(row)&&formatRelativeIso(row.last_message_at)?`${formatRelativeIso(row.last_message_at)} · `:''}{row.last_message}</span>}
   </span>
   {!row.online&&!working(row)&&row.offline_line&&<span className="block text-[10px] text-muted-foreground">{row.offline_line}</span>}
  </span>
 </button>
 const compactAgent=(row:TeamPanelAgent)=>{
  const state=row.activity==='waiting'?'waiting':working(row)?'running':'idle'
  // The last message and purpose are in the tooltip, not on the row (owner, 1 Dec: not relevant, too much space); the
  // row keeps a line only when the agent waits for someone.
  const waitingLine=row.activity==='waiting'?status(row):''
  const rowButton=<button key={row.id} type="button" data-testid={TID.TEAM_AGENT} data-id={row.id} data-sharing={teamAgentSharing(row)} aria-label={`Open ${row.person}'s ${row.name}`} onClick={()=>onAsk(row)} title={agentPurposeTooltip(row,[runtime(row,true),status(row),row.update_needed&&'Update needed',row.last_message].filter(Boolean).join(' · '))} className={`group flex w-full min-w-0 flex-col gap-0.5 rounded-md px-1.5 py-1 text-left hover:bg-background/40 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring ${state==='idle'?'opacity-65':''}`}>
   <span className="flex w-full min-w-0 items-center gap-1.5">
    <span role="img" aria-label={state} title={state} className={`h-1.5 w-1.5 shrink-0 rounded-full ${state==='waiting'?'bg-amber-500':state==='running'?'bg-emerald-500':'bg-muted-foreground/50'}`}/>
    <span className="min-w-0 flex-1 truncate text-xs font-medium text-foreground">{name(row)}</span>
    {!row.mine&&row.can_pair_write&&<span title="Pairing: join and send messages directly in this chat" className="shrink-0 rounded-full border border-emerald-500/35 bg-emerald-500/10 px-1.5 py-0.5 text-[9.5px] font-medium leading-none text-emerald-700 dark:text-emerald-400">Pairing</span>}
    {!row.mine&&row.chat_share==='agent'&&<span role="img" aria-label="Private chat" title="Chat not shared: you can ask it or hand it work, but only its person reads its chat" className="inline-flex shrink-0 items-center text-muted-foreground/75"><MessageSquareLock aria-hidden="true" className="h-3 w-3"/></span>}
    <CodingCliIcon provider={row.cli||row.engine||'terminal'} className="inline-flex h-3.5 w-3.5 shrink-0 items-center opacity-80"/>
    <AgentPlaceMark place={row.place==='server'?'server':'mac'}/>
   </span>
   {waitingLine&&<span className="block w-full min-w-0 truncate pl-3 text-[11px] text-amber-600 dark:text-amber-400">{waitingLine}</span>}
   {(row.work_context||!!row.overlaps?.length)&&<span className="flex w-full min-w-0 flex-wrap items-center gap-1 pl-3 pt-0.5">{row.work_context&&<WorkContextChip workContext={row.work_context} compact/>}{!!row.overlaps?.length&&<OverlapChip overlaps={row.overlaps} compact/>}</span>}
  </button>
  if(!target||row.mine)return rowButton
  return <div key={row.id} className="group/row">{rowButton}<TeamSidebarRowActions target={target} row={row} onAsk={()=>onAsk(row)}/></div>
 }
 const selected=selectedUser||selectedProject
 // Active Pair chats are already pinned in the Pairing section above; don't repeat them in Working now (#5962).
 const workingGroups=busy.filter(row=>!row.can_pair_write).reduce<{key:string;person:string;sample:TeamPanelAgent;onlineProject?:TeamOnlineProject;rows:TeamPanelAgent[]}[]>((acc,row)=>{
  const mate=row.online_project?onlineProjects.find(item=>item.project_id===row.online_project):undefined
  const key=row.online_project?(mate?.id||`online:${row.online_project}`):(row.person_id||row.person)
  let group=acc.find(item=>item.key===key)
  if(!group){group={key,person:mate?.name||person(row),sample:row,onlineProject:mate,rows:[]};acc.push(group)}
  group.rows.push(row)
  return acc
 },[])
 const personalWorking=personal.filter(working)
 const personalIdle=personal.filter(row=>!working(row))
 const avatarConnection=connection||personal[0]?.connection||agents[0]?.connection
 const ordered=[...busy,...rows.filter(row=>!working(row)&&row.online),...rows.filter(row=>!working(row)&&!row.online)]
 const results=ordered.filter(row=>[name(row),runtime(row),status(row),row.work_context?.repo,row.work_context?.branch,row.work_context?.issue_ref,row.work_context?.pr_number?`PR #${row.work_context.pr_number}`:''].join(' ').toLowerCase().includes(query.trim().toLowerCase()))
 return <section data-testid={TID.TEAM_PANEL} data-view={view} aria-label={view==='live'?'Team live panel':titles[view]} className={`min-w-0 ${view==='live'?'space-y-2.5 text-[11px]':'space-y-2 text-sm'}`}>
  {view!=='live'&&<header className="sticky top-0 z-10 space-y-2 bg-surface-panel pb-2"><button type="button" onClick={()=>onNavigate('live')} className="flex items-center gap-1 text-xs text-primary"><ArrowLeft aria-hidden="true" className="h-3 w-3"/>Team</button><h2 className="text-sm font-semibold">{view === 'ask' ? askLabel || titles.ask : titles[view]}</h2></header>}
  {view==='live'&&<>
   {selected?<section aria-label={`${selected.name}'s agents`} className="space-y-0.5">
    <div className="flex items-center gap-1.5 border-t border-border/60 px-1.5 pt-2 pb-1" title={selectedProject?`${selectedProject.name} · ${selectedProject.line}`:selected.name}>
     {selectedProject?globeBadge:<Avatar {...selectedUser!} name={selectedUser!.name} connection={avatarConnection} className="h-4 w-4 shrink-0 aspect-square leading-none text-[8px]"/>}
     <span className="min-w-0 flex-1 truncate text-xs font-medium text-foreground">{selected.name}</span>
     {selectedUser&&onCatchUp&&<button type="button" onClick={()=>onCatchUp([selectedUser.user_id])} title={`Catch me up on ${selectedUser.name}'s work`} aria-label={`Catch me up on ${selectedUser.name}`} className="inline-flex shrink-0 items-center gap-1 rounded px-1.5 py-0.5 text-[10.5px] font-medium text-muted-foreground hover:bg-muted hover:text-primary"><Sparkles aria-hidden="true" className="h-3 w-3"/><span>Catch up</span></button>}
     {selectedProject&&onOpenProject&&<button type="button" onClick={()=>onOpenProject(selectedProject.id)} className="shrink-0 text-[11px] font-medium text-primary hover:underline">Open ↗</button>}
     <button type="button" aria-label="Back to working agents" onClick={()=>onPersonSelect?.(undefined)} className="rounded p-0.5 text-muted-foreground hover:bg-background/40 hover:text-foreground"><X className="h-3.5 w-3.5"/></button>
    </div>
    {personalWorking.map(row=>compactAgent(row))}
    {personalWorking.length>0&&personalIdle.length>0&&<p className="px-1.5 pt-1.5 text-[10.5px] font-medium text-muted-foreground/80">Idle</p>}
    {personalIdle.map(row=>compactAgent(row))}
    {!personal.length&&<p className="px-1.5 py-2 text-xs text-muted-foreground">{selectedProject?'No agents shared with this Team yet.':`${selectedUser!.name} hasn't added an agent to this Team yet.`}</p>}
   </section>:<>
    {summary}
    {pairChats.length>0&&<section aria-label="Pairing sessions" className="space-y-1.5 rounded-lg border border-emerald-500/35 bg-emerald-500/10 p-2">
     <div className="flex items-center gap-1.5 px-0.5 text-[10px] font-semibold uppercase tracking-wide text-emerald-700 dark:text-emerald-400">
      <span aria-hidden="true" className={`h-1.5 w-1.5 shrink-0 rounded-full ${pairLiveCount>0?'bg-emerald-500 motion-safe:animate-pulse':'bg-muted-foreground/50'}`}/>
      <span>Pairing{pairLiveCount>0?` · ${pairLiveCount} live`:' · Offline'}</span>
     </div>
     {pairChats.map(row=><button key={row.id} type="button" data-testid={TID.TEAM_AGENT} data-id={row.id} data-sharing="chat-together" aria-label={row.in_chat?`In ${row.person}'s ${row.name}`:`${row.online?'Join':'Read saved'} ${row.person}'s ${row.name}`} onClick={()=>onAsk(row)} className="flex w-full min-w-0 flex-col gap-1 rounded-md border border-border bg-card px-2 py-1.5 text-left transition-colors hover:border-emerald-500/40 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
      <span className="flex w-full min-w-0 items-center gap-1.5">
       <span className="relative inline-flex shrink-0">
        <Avatar {...row} name={person(row)} connection={row.connection||avatarConnection} className="h-4 w-4 shrink-0 aspect-square leading-none text-[8px]"/>
        {row.online&&<span aria-hidden="true" className="absolute -bottom-px -right-px h-1.5 w-1.5 rounded-full border border-card bg-emerald-500"/>}
       </span>
       <span className="min-w-0 flex-1 truncate text-xs font-semibold text-foreground">{name(row)}</span>
       <span className={`shrink-0 rounded px-1.5 py-0.5 text-[10px] font-semibold leading-none ${row.in_chat?'border border-primary/40 bg-primary/10 text-primary':row.online?'border border-emerald-500/40 bg-emerald-500/15 text-emerald-700 dark:text-emerald-300':'border border-border bg-muted text-foreground'}`}>{row.in_chat?'In chat':row.online?'Join':'Read saved'}</span>
      </span>
      <span className="flex w-full min-w-0 items-center gap-1.5 text-[10.5px] text-muted-foreground">
       <span className="min-w-0 flex-1 truncate">{person(row)} · {row.online?(working(row)?status(row):'waiting to chat'):'offline'}</span>
       {!!row.presence_count&&row.online&&<span className="shrink-0 text-[10px] font-medium text-emerald-700 dark:text-emerald-400">{row.presence_count} here</span>}
      </span>
      {(row.work_context||!!row.overlaps?.length)&&<span className="flex w-full min-w-0 flex-wrap items-center gap-1">{row.work_context&&<WorkContextChip workContext={row.work_context} compact/>}{!!row.overlaps?.length&&<OverlapChip overlaps={row.overlaps} compact/>}</span>}
     </button>)}
    </section>}
    {workingGroups.length>0?<section aria-label="Working now" className="space-y-2">
     {workingGroups.map(group=><div key={group.key} className="space-y-0.5">
      <div className="group/person flex items-center gap-1.5 px-1.5 py-0.5 text-[11px] font-medium text-muted-foreground" title={group.onlineProject?`${group.onlineProject.name} · ${group.onlineProject.line}`:group.person}>
       {group.onlineProject?globeBadge:<Avatar {...group.sample} name={group.person} connection={group.sample.connection||avatarConnection} className="h-4 w-4 shrink-0 aspect-square leading-none text-[8px]"/>}
       <span className="min-w-0 flex-1 truncate">{group.person}</span>
       {!group.onlineProject&&group.sample.person_id&&onCatchUp&&<button type="button" aria-label={`Catch me up on ${group.person}`} title={`Catch me up on ${group.person}'s work`} onClick={()=>onCatchUp([group.sample.person_id!])} className="ml-auto inline-flex h-5 w-5 shrink-0 items-center justify-center rounded text-muted-foreground opacity-0 transition-opacity hover:bg-muted hover:text-primary focus-visible:opacity-100 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring group-hover/person:opacity-100"><Sparkles aria-hidden="true" className="h-3 w-3"/></button>}
       {group.onlineProject&&onOpenProject&&<button type="button" onClick={()=>onOpenProject(group.onlineProject!.id)} className="ml-auto shrink-0 text-[11px] font-medium text-primary hover:underline">Open ↗</button>}
      </div>
      {group.rows.map(row=>compactAgent(row))}
     </div>)}
    </section>:null}
   </>}
   {!selected&&files&&<div className={busy.length>0||pairChats.length>0?'border-t border-border/60 pt-2':undefined}>{files}</div>}
  </>}
  {view==='agents'&&<><input type="search" name="team-agents-search" aria-label="Search Team agents" placeholder="Search agents or people…" value={query} onChange={e=>setQuery(e.target.value)} className="w-full rounded border border-border bg-background px-2 py-1.5 text-xs"/><div aria-label="All Team agents" className="space-y-0.5">{results.map(row=>agent(row))}{!results.length&&<p className="text-xs text-muted-foreground">No matching agents.</p>}</div></>}
  {view==='shared'&&<div aria-label="Your shared agents">{shared.map(row=><button key={row.key} type="button" onClick={()=>onShared?.(row)} className={button}><Users aria-hidden="true" className="h-4 w-4 shrink-0 text-muted-foreground"/><span className="min-w-0 flex-1"><span className="block truncate text-xs">{row.name}</span><span className="block text-[10px] text-muted-foreground">{row.chosen===undefined?'Whole team':`${row.chosen} chosen`}</span></span><Pencil aria-hidden="true" className="h-3 w-3 text-muted-foreground"/></button>)}</div>}
  {view==='ask'&&teamAgentAsk}
 </section>
}
