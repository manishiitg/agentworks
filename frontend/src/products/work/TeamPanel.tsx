import { OnlineProjectRow } from './OnlineProjectRow'
import { agentPurposeTooltip } from '../../utils/agentPurposeTooltip'
import type { CrewPeoplePerson, CrewPeopleTeam, TeamOnlineProject, TeamOverlap, TeamPairRequest, TeamTabPerson, TeamTarget, WorkContext } from './teamApi'
import { TeamSidebarRowActions } from './TeamSidebarRowActions'
import type { TeamFeedItem } from '../../generated/team'
import { WorkContextChip } from './WorkContextChip'
import { AgentCardOnHover } from './AgentCardPreview'
import { OverlapChip } from './OverlapChip'
import { AgentPlaceMark } from '../../components/chat/AgentIcon'
import { CodingCliIcon } from '../../components/chat/CodingCliIcon'
import { Avatar, type AvatarFields } from '../../components/ui/Avatar'
import { useEffect, useState, type ReactNode } from 'react'
import { ArrowLeft, ChevronRight, Globe, Pencil, Sparkles, Users, X } from 'lucide-react'
import { MODE_WORD, teammateChatMode } from './TeammateChatMode'
import { formatChatClock, formatRelativeIso } from '../../utils/relativeTime'
import { TID } from '../../testids'

const teamAgentSharing = (row: TeamPanelAgent) => row.can_pair_write ? 'chat-together' : 'full-chat'
const needsPurpose = (row: TeamPanelAgent) => row.mine && row.in_team !== false && !row.purpose?.trim()

/** Top card (approved mockup, #8179): the teammates' agents you can message, until you dismiss it. Got it is remembered
 *  on this device; a new Shared agent brings the card back. */
function MeetSharedAgents({ agents, scope }: { agents: TeamPanelAgent[]; scope?: string }) {
 const names=agents.filter(row=>!row.mine&&row.can_message&&!row.worker).map(row=>row.name)
 const key='team-meet-shared:'+(scope||'')
 const seen=names.join('\n')
 const [dismissed,setDismissed]=useState(()=>{try{return localStorage.getItem(key)||''}catch{return ''}})
 if(!names.length||dismissed===seen)return null
 const done=()=>{setDismissed(seen);try{localStorage.setItem(key,seen)}catch{/* per-device convenience only */}}
 return <div role="note" className="rounded-lg border border-primary/40 bg-primary/5 px-2.5 py-2">
  <p className="font-semibold text-foreground">Meet the team's shared agents</p>
  <p className="mt-0.5 text-muted-foreground">{names.join(', ')}: message any of them.</p>
  <button type="button" onClick={done} className="mt-1.5 rounded-md border border-border bg-background px-2 py-0.5 text-[11px] hover:bg-muted">Got it</button>
 </div>
}

/** The row's sharing as the server reports it (approved mockup, #8179): Shared in the accent colour, Team plain, and
 *  Private (dashed) on your own hidden agents. */
function ShareTag({ row }: { row: TeamPanelAgent }) {
 const base='shrink-0 rounded-full border px-1.5 text-[10px] leading-4'
 if(row.mine&&row.in_team===false)return <span className={base+' border-dashed border-border text-muted-foreground'} title="Only you see it">Private</span>
 if(row.shared)return <span className={base+' border-primary text-primary'} title="People and their agents can message it">Shared</span>
 if(row.in_team)return <span className={base+' border-border text-muted-foreground'} title="The Team can read it">Team</span>
 return null
}

/** All rows and live lines are already admitted/filtered by the server. */
export type TeamPanelAgent = AvatarFields & {
 purpose?: string; features?: string; responsibilities?: string; examples?: string[]; when_others_ask?: string
 projectTab?: string; connection?: string; id: string; name: string; person: string; person_id?: string; online_project?: string; mine: boolean
 address?: string; in_team?: boolean; shared?: boolean; can_message?: boolean; terminal?: boolean; can_fork?: boolean; pair_request?: TeamPairRequest; pair_active?: boolean; pair_joined?: boolean; in_chat?: boolean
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
const activeRank = (row:TeamPanelAgent) => row.activity==='waiting'||row.task_state==='needs_you' ? 2 : working(row) ? 1 : 0
const lastActiveMs = (row:TeamPanelAgent) => { const ms = row.last_message_at ? Date.parse(row.last_message_at) : 0; return Number.isFinite(ms) ? ms : 0 }
const compareAgents = (a:TeamPanelAgent, b:TeamPanelAgent) => activeRank(b)-activeRank(a) || lastActiveMs(b)-lastActiveMs(a) || Number(b.online)-Number(a.online)
const person = (row:TeamPanelAgent) => row.person
const status = (row:TeamPanelAgent) => row.task_state==='needs_you' ? 'needs you' : row.task_state==='blocked' ? 'blocked' : row.task_state==='stalled' ? 'stalled' : row.typing ? 'typing…' : row.activity==='waiting' ? `waiting for ${row.mine?'you':row.person}` : row.activity==='running' ? 'running' : row.mine||row.online ? 'idle' : 'offline'
const runtime = (row:TeamPanelAgent, includeHelper=false) => [person(row),row.place==='mac'?'Mac':'Server',row.cli||row.engine,includeHelper&&row.client_build&&`AgentWorks ${row.client_build}${row.update_needed?' · Update needed':''}`,row.model_id,row.reasoning_effort].filter(Boolean).join(' · ')

/** Shared Mac/web live panel; detail views replace the right panel, not inline disclosures. */
/** The one People list (#7981) the roster shows: everyone in the project with their role, each person's ••• menu, and
 * the list's end (the Teams in it, Add a person, Add a Team you're in). TeamTab reads it; the roster only lays it out. */
/** The People list's rows from the server's /people: each person's actions (shown when their row is open), the Teams in
 * the project (one row each, with their people inside, #8102) and the end of the list (Add a person and its boxes).
 * Where the server has company Teams on (companyTeams, #8127) every person is a row with a tag per Team that brought
 * them (via_teams), as in the approved mockup, and the Teams in the project are in the Add box instead of rows. */
export type PeopleListSlot = { people: CrewPeoplePerson[]; menu: (person: CrewPeoplePerson) => ReactNode; teams: CrewPeopleTeam[]; teamMenu: (team: CrewPeopleTeam) => ReactNode; footer: ReactNode; companyTeams?: boolean }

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
 const [showAll,setShowAll]=useState('')
 const [openTeam,setOpenTeam]=useState('')
 useEffect(()=>{setQuery('')},[scope,view,inline ? undefined : selectedPerson])

 const rows=agents.filter(row=>!row.mine)
 const busy=rows.filter(row=>working(row))
 const selectedUser=people.find(person=>person.user_id===selectedPerson&&person.note!=='invited')
 const selectedProject=!selectedUser?onlineProjects.find(mate=>mate.id===selectedPerson):undefined
 // A helper agent works for another agent, so it isn't listed under the person.
 const personal=selectedUser
  ?[...agents.filter(row=>row.person_id===selectedUser.user_id&&!row.worker)].sort(compareAgents)
  :selectedProject
   ?[...agents.filter(row=>row.online_project===selectedProject.project_id&&!row.worker)].sort(compareAgents)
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
    <CodingCliIcon provider={row.cli||row.engine} className="inline-flex h-3.5 w-3.5 shrink-0 items-center"/>
    <span className="min-w-0 flex-1 truncate text-xs font-medium text-foreground">{name(row)}</span>
    <ShareTag row={row}/>
    <span className="shrink-0 text-[10.5px] text-muted-foreground group-hover:text-primary">{!row.mine&&row.can_message?'Message':'Open'}</span>

   </span>
   {needsPurpose(row)&&<span className="block truncate pl-3 text-[10px] text-muted-foreground">A purpose helps teammates find this agent</span>}
  </button>
  // Pointing at a teammate's agent opens its card beside the row (owner, 12 Dec).
  const card={name:name(row),owner:row.mine?undefined:row.person,purpose:row.purpose,features:row.features,responsibilities:row.responsibilities,limits:row.when_others_ask,examples:row.examples,workContext:row.work_context}
  if(!target||row.mine)return rowButton
  return <AgentCardOnHover key={row.id} card={card}><div className="group/row relative pr-7">{rowButton}
   <details>
    <summary aria-label={`More options for ${row.name}`} className="absolute right-0 top-0 cursor-pointer list-none rounded px-1.5 py-1 text-muted-foreground hover:bg-muted [&::-webkit-details-marker]:hidden">•••</summary>
    <TeamSidebarRowActions target={target} row={row} onAsk={()=>onAsk(row)} icons/>
   </details>
  </div></AgentCardOnHover>
 }
 const selected=selectedUser||selectedProject
 // One row per person, not per agent (owner, 11 Dec): photo, name and what they're on; their agents are one click in.
 const teammates=people.filter(item=>item.note!=='invited'&&(panelKind==='online_team'||(!item.you&&item.note!=='you')))
 const countLabel=(count:number)=> <span className="shrink-0 text-[11px] text-muted-foreground">{count} {count===1?'agent':'agents'}</span>
 const arrow=<ChevronRight aria-hidden className="h-3 w-3 shrink-0 text-muted-foreground"/>
 const matches=personal.filter(row=>[row.name,row.purpose,row.features].join(' ').toLowerCase().includes(query.trim().toLowerCase()))
 // A teammate's list shows the agents they chose to share first (owner, 15 Dec, #8179); their other Team agents (readable,
 // Summarize) wait behind one "Show N more" line. A search shows every match.
 const folded=Boolean(selectedUser&&!selectedUser.you&&!query.trim()&&showAll!==selectedUser.user_id)
 const visibleAgents=folded?matches.filter(row=>row.shared):matches
 const hiddenCount=matches.length-visibleAgents.length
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
  // One list (#7981), laid out as the approved Team panel (#8102): people, not agents. Each row is photo, name, what they
  // did today (or "Quiet today") and when; their agents show only after a click. Always-on agents is the last row.
  // A Team in the project is one row with its people inside (#8102), so its Members are not rows of their own; where
  // company Teams are on everyone is a row with their Team tags instead (#8127).
  const tagged=Boolean(list?.companyTeams)
  const teamIds=new Set(tagged?[]:(list?.teams||[]).map(team=>team.team_id))
  const listed=list?.people.length?list.people.filter(person=>!person.via_team||!teamIds.has(person.via_team)):undefined
  const personGroups=(listed
   ?listed.map(person=>({id:person.user_id,label:person.you?person.name+' (you)':person.name,item:people.find(item=>item.user_id===person.user_id&&item.note!=='invited'),person:person as CrewPeoplePerson|undefined,project:undefined as TeamOnlineProject|undefined}))
   :teammates.map(item=>({id:item.user_id,label:item.you?item.name+' (you)':item.name,item:item as TeamTabPerson|undefined,person:undefined as CrewPeoplePerson|undefined,project:undefined as TeamOnlineProject|undefined})))
  const projectGroups=onlineProjects.map(project=>({id:project.id,label:onlineProjects.length>1?'Always-on agents · '+project.name:'Always-on agents',item:undefined as TeamTabPerson|undefined,person:undefined as CrewPeoplePerson|undefined,project}))
  const withAgents=(group:typeof personGroups[number])=>{
   const members=agents.filter(row=>!row.worker && (panelKind!=='online_team'||row.in_team) && (group.project ? row.online_project===group.project.project_id : row.person_id===group.id))
   // What they did today and when come from the server (#8102); no line is "Quiet today".
   const at=group.item?.today_at
   return {...group,members,day:group.item?.today||'',at,when:at?formatChatClock(at):'',invited:Boolean(group.person?.invited)}
  }
  // Teammates only (owner, 22:53: "Hide myself from the list"): your own agents are in your left menu.
  const everyone=personGroups.filter(g=>!g.item?.you&&!g.person?.you).map(withAgents)
  const active=everyone.filter(g=>!g.invited&&g.at)
  // People active today first (newest first), then the rest; open invites last.
  const sorted=[...active.sort((a,b)=>String(b.at).localeCompare(String(a.at))),...everyone.filter(g=>!g.invited&&!g.at),...everyone.filter(g=>g.invited)]
  const groups=[...sorted,...projectGroups.map(withAgents)]
  const shown=groups.filter(g=>!needle||[g.label,...g.members.map(name)].join(' ').toLowerCase().includes(needle))
  const groupRow=({id,label,item,person,project,members,day,when,invited}:typeof shown[number])=>{
    const open=selectedPerson===id
    const face=item||person
    const sub=invited?'Invited, not joined yet':project?project.line:day||'Quiet today'
    const time=invited?'':when
    return <div key={id} className="border-b border-border/60 pb-1">
     <div className="flex min-w-0 items-center gap-0.5">
     <button type="button" data-testid={TID.TEAM_MEMBER} data-id={id} aria-expanded={open}
      onClick={()=>onPersonSelect?.(open?undefined:id)} title={person?.note||undefined} className={personRow}>
      {face?<span className="relative shrink-0">
       <Avatar {...face} name={face.name} connection={avatarConnection} className="h-7 w-7 rounded-full text-[10px]"/>
       {item?.presence?.online&&<span aria-label="Mac online" role="img" className="absolute bottom-0 right-0 h-2 w-2 rounded-full border border-background bg-emerald-500"/>}
      </span>:globeBadge}
      <span className="min-w-0 flex-1"><span className="flex min-w-0 items-center gap-1"><span className="truncate font-medium">{label}</span>{tagged&&person?.via_teams?.map(name=><span key={name} className="shrink-0 rounded-full bg-muted px-1.5 py-px text-[10px] text-muted-foreground">{name}</span>)}</span>
       {sub&&<span className="block truncate text-[11px] text-muted-foreground">{sub}</span>}
      </span>
      {time&&<span className="shrink-0 text-[10.5px] text-muted-foreground">{time}</span>}
      <ChevronRight aria-hidden className={open?'h-3 w-3 shrink-0 rotate-90':'h-3 w-3 shrink-0'}/>
     </button>
     </div>
     {open&&<div className="ml-5 space-y-1">
      {item&&onCatchUp&&<button type="button" className="flex items-center gap-1 rounded-md px-1.5 py-1 font-medium text-primary hover:bg-muted" onClick={()=>onCatchUp([id])}><Sparkles aria-hidden className="h-3 w-3"/>Catch me up on {item.you?'yourself':face?.name||label}</button>}
      {members.map(compactAgent)}
      {!members.length&&!invited&&<p className="px-1.5 text-muted-foreground">No agents here yet.</p>}
      {project&&onOpenProject&&<button type="button" className="text-primary hover:underline" onClick={()=>onOpenProject(id)}>Open project ↗</button>}
      {/* What the row click doesn't do (role, remove, locked files, your photo) sits here, not in a second ••• button. */}
      {person&&list?.menu(person)}
     </div>}
    </div>
   }
  const teamRow=(team:CrewPeopleTeam)=>{
    const open=openTeam===team.team_id
    const members=(list?.people||[]).filter(person=>person.via_team===team.team_id)
    return <div key={'team:'+team.team_id} className="border-b border-border/60 pb-1">
     <div className="flex min-w-0 items-center gap-0.5">
      <button type="button" aria-expanded={open} onClick={()=>setOpenTeam(open?'':team.team_id)} className={personRow}>
       <span className="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-full bg-muted text-muted-foreground"><Users aria-hidden className="h-3.5 w-3.5"/></span>
       <span className="min-w-0 flex-1"><span className="block truncate font-medium">{team.name} Team</span>
        <span className="block truncate text-[11px] text-muted-foreground">{team.people} {team.people===1?'person':'people'}{team.invited?` · ${team.invited} invited`:''}</span></span>
       <ChevronRight aria-hidden className={open?'h-3 w-3 shrink-0 rotate-90':'h-3 w-3 shrink-0'}/>
      </button>
      {list?.teamMenu(team)}
     </div>
     {open&&<div className="ml-5 space-y-0.5">
      {members.map(member=>{
       const item=people.find(row=>row.user_id===member.user_id)
       return <div key={member.user_id} className="flex min-w-0 items-center gap-2 px-1.5 py-1">
        <Avatar {...(item||member)} name={member.name} connection={avatarConnection} className="h-5 w-5 rounded-full text-[9px]"/>
        <span className="min-w-0 flex-1"><span className="block truncate">{member.name}</span>
         <span className="block truncate text-[11px] text-muted-foreground">{item?.today||'Quiet today'}</span></span>
       </div>})}
      {!members.length&&<p className="px-1.5 text-muted-foreground">No one has joined this Team yet.</p>}
     </div>}
    </div>
   }
  return <section data-testid={TID.TEAM_PANEL} data-view="live" aria-label="Team people" className="min-w-0 space-y-2 text-xs">
   <MeetSharedAgents key={scope} agents={agents} scope={scope}/>
   <div className="flex items-center justify-between text-[11px] font-medium text-muted-foreground">
    <span>People</span><span>{active.length} of {everyone.length} active today</span>
   </div>
   {everyone.length>=8&&<input type="search" aria-label="Search people" placeholder="Search people" value={query}
    onChange={e=>setQuery(e.target.value)} className="w-full rounded-lg border border-border bg-background px-2.5 py-2"/>}
   {!needle&&!!related.length&&<div><h3>Related to your work</h3>{related}</div>}
   {!shown.length&&<p className="text-muted-foreground">{needle?'No matches. Try another name.':'No one here yet. Add a person below.'}</p>}
   {shown.filter(g=>!g.project).map(groupRow)}
   {!needle&&!tagged&&(list?.teams||[]).map(teamRow)}
   {shown.filter(g=>g.project).map(groupRow)}
   {/* One Always-on agents row, the last of the list (owner, 19:43): the project's row above when it has one, else the
       way to create it here, never a second row after the files. */}
   {!projectGroups.length&&onlineRow}
   {list?.footer}
   {files}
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
    {visibleAgents.map(compactAgent)}
    {hiddenCount>0&&<button type="button" onClick={()=>setShowAll(selectedUser!.user_id)} className="w-full rounded-md px-1.5 py-1 text-left text-[11px] font-medium text-primary hover:bg-muted">{visibleAgents.length?`Show ${hiddenCount} more`:`Show ${hiddenCount} ${hiddenCount===1?'agent':'agents'}`}</button>}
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
