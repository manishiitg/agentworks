import { OnlineProjectRow } from './OnlineProjectRow'
import { agentPurposeTooltip } from '../../utils/agentPurposeTooltip'
import type { CrewPeoplePerson, TeamOnlineProject, TeamOverlap, TeamPairRequest, TeamTabPerson, TeamTarget, WorkContext } from './teamApi'
import { TeamSidebarRowActions } from './TeamSidebarRowActions'
import type { TeamFeedItem } from '../../generated/team'
import { WorkContextChip } from './WorkContextChip'
import { AgentCardOnHover } from './AgentCardPreview'
import { OverlapChip } from './OverlapChip'
import { AgentPlaceMark } from '../../components/chat/AgentIcon'
import { Avatar, type AvatarFields } from '../../components/ui/Avatar'
import { useEffect, useState, type ReactNode } from 'react'
import { ArrowLeft, ChevronRight, Globe, Pencil, Sparkles, Users, X } from 'lucide-react'
import { MODE_WORD, teammateChatMode } from './TeammateChatMode'
import { formatRelativeIso } from '../../utils/relativeTime'
import { TID } from '../../testids'

const teamAgentSharing = (row: TeamPanelAgent) => row.can_pair_write ? 'chat-together' : 'full-chat'
const needsPurpose = (row: TeamPanelAgent) => row.mine && row.in_team !== false && !row.purpose?.trim()

/** All rows and live lines are already admitted/filtered by the server. */
export type TeamPanelAgent = AvatarFields & {
 purpose?: string; features?: string; responsibilities?: string; examples?: string[]; when_others_ask?: string
 projectTab?: string; connection?: string; id: string; name: string; person: string; person_id?: string; online_project?: string; mine: boolean
 address?: string; in_team?: boolean; terminal?: boolean; can_fork?: boolean; pair_request?: TeamPairRequest; pair_joined?: boolean; in_chat?: boolean
 client_build?:string; update_needed?:boolean; cli?: string; engine?: string; model_id?: string; reasoning_effort?: string
 online: boolean; place: string; activity?: string; last_message?: string; last_message_at?: string; typing?: boolean
 task_state?: string; chat_readable?: boolean; offline_line?: string; can_pair_write?: boolean; presence_count?: number; worker?: boolean
 work_context?: WorkContext
 overlaps?: TeamOverlap[]
}
export type TeamPanelShared = { key: string; name: string }
export type TeamPanelEvent = TeamFeedItem
export type TeamPanelView = 'live' | 'agents' | 'shared'
const titles: Record<TeamPanelView,string> = {live:'Team', agents:'All agents', shared:'Shared by you'}
const name = (row:TeamPanelAgent) => row.name
const working = (row:TeamPanelAgent) => row.activity==='running'||row.activity==='waiting'
const person = (row:TeamPanelAgent) => row.person
const status = (row:TeamPanelAgent) => row.task_state==='needs_you' ? 'needs you' : row.task_state==='blocked' ? 'blocked' : row.task_state==='stalled' ? 'stalled' : row.typing ? 'typing…' : row.activity==='waiting' ? `waiting for ${row.mine?'you':row.person}` : row.activity==='running' ? 'running' : row.mine||row.online ? 'idle' : 'offline'
const runtime = (row:TeamPanelAgent, includeHelper=false) => [person(row),row.place==='mac'?'Mac':'Server',row.cli||row.engine,includeHelper&&row.client_build&&`AgentWorks ${row.client_build}${row.update_needed?' · Update needed':''}`,row.model_id,row.reasoning_effort].filter(Boolean).join(' · ')

/** Shared Mac/web live panel; detail views replace the right panel, not inline disclosures. */
/** The one People list (#7981) the roster shows: everyone in the project with their role, each person's ••• menu, and
 * the list's end (the Teams in it, Add a person, Add a Team you're in). TeamTab reads it; the roster only lays it out. */
export type PeopleListSlot = { people: CrewPeoplePerson[]; menu: (person: CrewPeoplePerson) => ReactNode; footer: ReactNode }

const roleBadge: Record<string, string> = { owner: 'Owner', co_owner: 'Co-owner', member: 'Member' }

export function TeamPanel({inline=false,scope,overlaps=[],connection,target,agents,onAsk,people=[],selectedPerson,onPersonSelect,onNavigate,view='live',shared=[],onShared,files,panelKind,teamName,onlineProjects=[],onOpenProject,onCatchUp,list}: {
 inline?:boolean
 connection?:string
 target?:TeamTarget
 overlaps?:TeamOverlap[]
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
 teamName?:string
 panelKind?:string
 list?:PeopleListSlot
}) {
 const [query,setQuery]=useState('')
 const [onlyWorking,setOnlyWorking]=useState(false)
 useEffect(()=>{setQuery('')},[scope,view,inline ? undefined : selectedPerson])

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
 const agent=(row:TeamPanelAgent)=><button key={row.id} type="button" data-testid={TID.TEAM_AGENT} aria-description={status(row)} data-id={row.id} data-sharing={teamAgentSharing(row)} aria-label={`Open ${row.person}'s ${row.name}`} onClick={()=>onAsk(row)} className={button} title={agentPurposeTooltip(row,[runtime(row,true),!row.mine&&MODE_WORD[teammateChatMode({canPairWrite:row.can_pair_write})]].filter(Boolean).join(' · '))}>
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
 const compactAgent=(row:TeamPanelAgent)=>{
  const state=row.activity==='waiting'?'waiting':working(row)?'running':'idle'
  const rowButton=<button key={row.id} type="button" data-testid={TID.TEAM_AGENT} aria-description={status(row)} data-id={row.id} data-sharing={teamAgentSharing(row)} aria-label={`Open ${row.person}'s ${row.name}`} onClick={()=>onAsk(row)} title={target&&!row.mine?undefined:agentPurposeTooltip(row,[runtime(row,true),status(row),!row.mine&&MODE_WORD[teammateChatMode({canPairWrite:row.can_pair_write})],row.update_needed&&'Update needed',row.last_message].filter(Boolean).join(' · '))} className={`group flex w-full min-w-0 flex-col gap-0.5 rounded-md px-1.5 py-1 text-left hover:bg-background/40 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring ${state==='idle'?'opacity-65':''}`}>
   <span className="flex w-full min-w-0 items-center gap-1.5">
    <span aria-hidden className={`h-1.5 w-1.5 shrink-0 rounded-full ${state==='waiting'?'bg-amber-500':state==='running'?'bg-emerald-500':'bg-transparent'}`}/>
    <span className="min-w-0 flex-1 truncate text-xs font-medium text-foreground">{name(row)}</span>
    {row.mine&&row.online_project&&row.in_team===false&&<span className="shrink-0 text-[10px] text-muted-foreground" title="Not shared with the Team">Only you</span>}

   </span>
   {needsPurpose(row)&&<span className="block truncate pl-3 text-[10px] text-muted-foreground">A purpose helps teammates find this agent</span>}
  </button>
  // Pointing at a teammate's agent opens its card beside the row (owner, 12 Dec).
  const card={name:name(row),owner:row.mine?undefined:row.person,purpose:row.purpose,features:row.features,responsibilities:row.responsibilities,limits:row.when_others_ask,examples:row.examples,workContext:row.work_context}
  if(!target||row.mine)return rowButton
  return <AgentCardOnHover key={row.id} card={card}><div className="group/row relative pr-7">{rowButton}
   <details>
    <summary aria-label={`More options for ${row.name}`} className="absolute right-0 top-0 cursor-pointer list-none rounded px-1.5 py-1 text-muted-foreground hover:bg-muted [&::-webkit-details-marker]:hidden">•••</summary>
    <TeamSidebarRowActions target={target} row={row} onAsk={()=>onAsk(row)} icons={false}/>
   </details>
  </div></AgentCardOnHover>
 }
 const selected=selectedUser||selectedProject
 // One row per person, not per agent (owner, 11 Dec): photo, name and what they're on; their agents are one click in.
 const teammates=people.filter(item=>item.note!=='invited'&&(panelKind==='online_team'||(!item.you&&item.note!=='you')))
 const countLabel=(count:number)=> <span className="shrink-0 text-[11px] text-muted-foreground">{count} {count===1?'agent':'agents'}</span>
 const arrow=<ChevronRight aria-hidden className="h-3 w-3 shrink-0 text-muted-foreground"/>
 const matches=personal.filter(row=>[row.name,row.purpose,row.features].join(' ').toLowerCase().includes(query.trim().toLowerCase()))
 const related=rows.flatMap(row=>{
  const match=!row.worker&&overlaps.find(o=>!o.peer_mine&&o.peer_id===row.id)
  if(!match)return []
  const file=match.files?.[0]
  if(!file&&!match.peer_branch)return []
  const reason=file?['Same file',file.split('/').pop()]:['Same branch',match.peer_branch]
  return [<button type="button" key={row.id} onClick={()=>onAsk(row)} title={file||match.peer_branch} className="block w-full rounded-md px-1.5 py-1 text-left hover:bg-muted">
   <span className="block truncate text-xs font-medium">{row.name} · {row.person}</span>
   <span className="block truncate text-muted-foreground">{reason.filter(Boolean).join(' · ')}</span>
  </button>]
 })
 const avatarConnection=connection||personal[0]?.connection||agents[0]?.connection
 const ordered=[...busy,...rows.filter(row=>!working(row)&&row.online),...rows.filter(row=>!working(row)&&!row.online)]
 const results=ordered.filter(row=>[name(row),runtime(row),status(row),row.work_context?.repo,row.work_context?.branch,row.work_context?.issue_ref,row.work_context?.pr_number?`PR #${row.work_context.pr_number}`:''].join(' ').toLowerCase().includes(query.trim().toLowerCase()))
 const onlineRow=panelKind==='mac_team'&&target&&!target.sshConnection&&onOpenProject&&
  <OnlineProjectRow key={JSON.stringify(target)} target={target} teamName={teamName||'Team'} current={onlineProjects.find(p=>p.space!=='mine')} onOpen={onOpenProject}/>
 if(inline && view==='live'){
  const needle=query.trim().toLowerCase()
  // One list (#7981): with the People list, every person in it is a row (role badge, how they are here, their menu);
  // a person with a roster entry also gets their agents and presence.
  const listed=list?.people.length?list.people:undefined
  const groups=[
   ...(listed
    ?listed.map(person=>({id:person.user_id,label:person.you?person.name+' (you)':person.name,item:people.find(item=>item.user_id===person.user_id&&item.note!=='invited'),person:person as CrewPeoplePerson|undefined,project:undefined}))
    :teammates.map(item=>({id:item.user_id,label:item.you?item.name+' (you)':item.name,item:item as TeamTabPerson|undefined,person:undefined as CrewPeoplePerson|undefined,project:undefined}))),
   ...onlineProjects.map(project=>({id:project.id,label:'Always-on agents · '+project.name,item:undefined,person:undefined,project})),
  ].map(group=>{
   const members=agents.filter(row=>!row.worker && (panelKind!=='online_team'||row.in_team) && (group.project ? row.online_project===group.project.project_id : row.person_id===group.id))
   const visible=members.filter(row=>(!onlyWorking||working(row)) &&
    [group.label,name(row),row.purpose,row.features].join(' ').toLowerCase().includes(needle))
   return {...group,members,visible}
  })
  const activeCount=groups.reduce((n,g)=>n+g.members.filter(working).length,0)
  const shown=groups.filter(g=>g.visible.length||(!onlyWorking&&g.label.toLowerCase().includes(needle)))
  return <section data-testid={TID.TEAM_PANEL} data-view="live" aria-label="Team people" className="min-w-0 space-y-2 text-xs">
   <input type="search" aria-label="Search people or agents" placeholder="Search people or agents" value={query}
    onChange={e=>setQuery(e.target.value)} className="w-full rounded-lg border border-border bg-background px-2.5 py-2"/>
   <div className="flex items-center justify-between text-[11px] text-muted-foreground">
    <span>{listed?`${listed.length} ${listed.length===1?'person':'people'}`:`${teammates.length} ${panelKind==='online_team'?(teammates.length===1?'person':'people'):(teammates.length===1?'teammate':'teammates')}`}</span>
    <button type="button" aria-pressed={onlyWorking} onClick={()=>setOnlyWorking(!onlyWorking)}
     className="rounded-md px-2 py-1 hover:bg-muted aria-pressed:bg-primary/10 aria-pressed:text-primary">Working now · {activeCount}</button>
   </div>
   {!needle&&!onlyWorking&&!!related.length&&<div><h3>Related to your work</h3>{related}</div>}
   {!shown.length&&<p className="text-muted-foreground">{needle?'No matches. Try another name.':onlyWorking?'No agents working now.':'No teammates yet. Invite someone from More → Team settings.'}</p>}
   {shown.map(({id,label,item,person,project,visible})=>{
    const open=selectedPerson===id
    const face=item||person
    const line=item?.doing||item?.presence?.line||person?.note||project?.line
    const badge=person?.role?roleBadge[person.role]:undefined
    return <div key={id} className="border-b border-border/60 pb-1">
     <div className="flex min-w-0 items-center gap-0.5">
     <button type="button" data-testid={TID.TEAM_MEMBER} data-id={id} aria-expanded={open}
      onClick={()=>onPersonSelect?.(open?undefined:id)} className={personRow}>
      {face?<span className="relative shrink-0">
       <Avatar {...face} name={face.name} connection={avatarConnection} className="h-6 w-6 rounded-full text-[10px]"/>
       {item?.presence?.online&&<span aria-label="Mac online" role="img" className="absolute bottom-0 right-0 h-2 w-2 rounded-full border border-background bg-emerald-500"/>}
      </span>:globeBadge}
      <span className="min-w-0 flex-1"><span className="flex min-w-0 items-center gap-1.5"><span className="truncate font-medium">{label}</span>
       {badge&&<span className={`shrink-0 rounded-full border px-1.5 py-px text-[10px] ${person?.role==='co_owner'?'border-primary/40 text-primary':'border-border text-muted-foreground'}`}>{badge}</span>}</span>
       {line&&<span className="block truncate text-[11px] text-muted-foreground" title={line}>{line}</span>}
      </span>
      {countLabel(visible.length)}<ChevronRight aria-hidden className={open?'h-3 w-3 rotate-90':'h-3 w-3'}/>
     </button>
     {person&&list?.menu(person)}
     </div>
     {open&&<div className="ml-5 space-y-1">
      {visible.map(compactAgent)}
      {!visible.length&&<p className="text-muted-foreground">No agents here yet.</p>}
      {item&&onCatchUp&&<button type="button" className="text-primary hover:underline" onClick={()=>onCatchUp([id])}>Catch up on {label}</button>}
      {project&&onOpenProject&&<button type="button" className="text-primary hover:underline" onClick={()=>onOpenProject(id)}>Open project ↗</button>}
     </div>}
    </div>
   })}
   {list?.footer}
   {files}
   {onlineRow}
  </section>
 }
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
    {personal.length>0&&<input type="search" aria-label="Find an agent" placeholder="Find an agent…" value={query} onChange={e=>setQuery(e.target.value)} className="w-full rounded-md border border-border bg-background px-2 py-1.5 text-xs"/>}
    {matches.map(compactAgent)}
    {!!personal.length&&!matches.length&&<p className="px-1.5 py-2 text-muted-foreground">No matching agents.</p>}
    {!personal.length&&<p className="px-1.5 py-2 text-xs text-muted-foreground">{selectedProject?'No always-on agents here yet.':`${selectedUser!.name} hasn't added an agent to this Team yet.`}</p>}
   </section>:<>
    {!!related.length&&<section className="border-b border-border/60 pb-2">
     <h3 className="px-1.5 py-1 font-medium text-muted-foreground">Related to your work</h3>
     {related}
    </section>}
    {teammates.length>0&&<div role="group" aria-label="Team people" className="space-y-1.5">
     {teammates.map(item=>{
      const count=agents.filter(row=>row.person_id===item.user_id&&!row.worker).length
      return <div key={item.user_id}>
       <button type="button" data-testid={TID.TEAM_MEMBER} data-id={item.user_id} aria-label={`Show ${item.name}'s agents`} title={[item.name,item.doing,item.presence?.line].filter(Boolean).join(' · ')} onClick={()=>onPersonSelect?.(item.user_id)} className={personRow}>
        <span className="relative inline-flex shrink-0"><Avatar {...item} name={item.name} connection={avatarConnection} className="h-6 w-6 shrink-0 aspect-square leading-none text-[10px]"/>{item.presence?.online&&<span role="img" aria-label="Mac online" className="absolute -bottom-px -right-px h-2 w-2 rounded-full border border-background bg-emerald-500"/>}</span>
        <span className="min-w-0 flex-1 truncate text-xs font-medium text-foreground">{item.name}</span>
        {countLabel(count)}{arrow}
       </button>
      </div>})}
    </div>}
    {onlineProjects.map(mate=>{
     // The Team's agents that run on the server are not a person (owner, 11 Dec): a plain heading, no photo.
     const count=agents.filter(row=>row.online_project===mate.project_id&&!row.worker).length
     return <div key={mate.id} role="group" aria-label={`Always-on agents in ${mate.name}`} className="border-t border-border/60 pt-2">
      <button type="button" aria-label={`Show always-on agents in ${mate.name}`} title={`${mate.name} · ${mate.line}`} onClick={()=>onPersonSelect?.(mate.id)} className={`${personRow} text-xs`}>
       <span className="min-w-0 flex-1 truncate">Always-on agents{onlineProjects.length>1?` · ${mate.name}`:''}</span>
       <span>{count}</span>{arrow}
      </button>
     </div>})}
   </>}
   {!selected&&files&&<div className={teammates.length+onlineProjects.length>0?'border-t border-border/60 pt-2':undefined}>{files}</div>}
   {!selected&&onlineRow}
  </>}
  {view==='agents'&&<><input type="search" name="team-agents-search" aria-label="Search Team agents" placeholder="Search agents or people…" value={query} onChange={e=>setQuery(e.target.value)} className="w-full rounded border border-border bg-background px-2 py-1.5 text-xs"/><div aria-label="All Team agents" className="space-y-0.5">{results.map(row=>agent(row))}{!results.length&&<p className="text-xs text-muted-foreground">No matching agents.</p>}</div></>}
  {view==='shared'&&<div aria-label="Your shared agents">{shared.map(row=><button key={row.key} type="button" onClick={()=>onShared?.(row)} className={button}><Users aria-hidden="true" className="h-4 w-4 shrink-0 text-muted-foreground"/><span className="min-w-0 flex-1"><span className="block truncate text-xs">{row.name}</span><span className="block text-[10px] text-muted-foreground">Whole team</span></span><Pencil aria-hidden="true" className="h-3 w-3 text-muted-foreground"/></button>)}</div>}
 </section>
}
