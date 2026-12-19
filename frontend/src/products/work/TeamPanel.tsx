import { TeamPanelRow } from './TeamPanelRow'
import { TeamRoutes } from './TeamRoutes'
import { pairedPeer, inPeople, teamRowAction } from './teamRoster'
import type { PinnedAskAgent, SharedPinScope } from './sharedAgentPins'
import { OnlineProjectRow } from './OnlineProjectRow'
import { agentPurposeTooltip } from '../../utils/agentPurposeTooltip'
import type { CrewPeoplePerson, CrewPeopleTeam, TeamOnlineProject, TeamOverlap, TeamTabPerson, TeamTarget, WorkContext } from './teamApi'
import { AgentCardOnHover } from './AgentCardPreview'
import { CodingCliIcon } from '../../components/chat/CodingCliIcon'
import { Avatar, type AvatarFields } from '../../components/ui/Avatar'
import type { TeamSharedAgent } from '../../generated/team'
import { useEffect, useMemo, useState, type ReactNode } from 'react'
import { ChevronRight, Globe, Sparkles, Users } from 'lucide-react'
import { MODE_WORD, teammateChatMode } from './TeammateChatMode'
import { formatChatClock } from '../../utils/relativeTime'
import { TID } from '../../testids'

const teamAgentSharing = (row: TeamPanelAgent) => row.can_pair_write ? 'chat-together' : 'full-chat'
const needsPurpose = (row: TeamPanelAgent) => row.mine && !!row.shared && !row.purpose?.trim()

// #8316: one introduction per agent. The server grants can_message for both Team and individual access.
function MeetSharedAgents({ agents, scope, storageKey, onAsk, faceOf, connection }: { agents: TeamPanelAgent[]; scope: string; storageKey:string; onAsk:(row:TeamPanelAgent)=>void; faceOf:(id?:string)=>AvatarFields|undefined; connection?:string }) {
 const eligible = [...new Map(agents.filter(row => row.id && !row.mine && !row.worker && row.can_message).map(row => [row.id,row])).values()]
 const [seen,setSeen] = useState<Set<string>>(() => {
  try { return new Set(JSON.parse(localStorage.getItem(storageKey) || '[]')) } catch { return new Set<string>() }
 })
 // Convert the old name list once, only for unique matches that could have appeared on the old card.
 const oldKey = 'team-meet-shared:' + scope
 const [previous,setPrevious] = useState(() => {
  try { return localStorage.getItem(oldKey) } catch { return null }
 })
 const names = previous ? new Set(previous.split('\n')) : null
 const migrated = names ? eligible.filter(row => row.shared && names.has(row.name) &&
  eligible.filter(other => other.shared && other.name === row.name).length === 1) : []
 const remember = (rows: TeamPanelAgent[]) => {
  const next = new Set(seen)
  try {
   for (const id of JSON.parse(localStorage.getItem(storageKey) || '[]')) next.add(id)
  } catch { /* Storage may be unavailable. */ }
  for (const row of rows) next.add(row.id)
  setSeen(next)
  setPrevious(null)
  try {
   localStorage.setItem(storageKey,JSON.stringify([...next]))
   if (previous) localStorage.removeItem(oldKey)
  } catch { /* Keep dismissal in memory if storage is unavailable. */ }
 }
 useEffect(() => {
  if (previous && eligible.some(row => row.shared)) remember(migrated)
 })
 const rows = eligible.filter(row => !seen.has(row.id) && !migrated.includes(row))
 const visible = rows.map(row => row.id).sort().join(',')
 useEffect(() => {
  if (visible) console.info('[CREW_TEAM] event=shared_intro_shown', {agents:visible})
 },[visible])
 if (!rows.length) return null
 const done = () => {
  remember(rows)
  console.info('[CREW_TEAM] event=shared_intro_dismissed', {agents:rows.map(row => row.id)})
 }
 return <div role="note" className="rounded-lg border border-primary/40 bg-primary/5 px-2.5 py-2">
  <p className="font-semibold text-foreground">Shared with you</p>

  {/* Pointing at a row opens its agent card at once, as in the People list (owner, 15 Dec 13:33). */}
  <ul className="mt-1 space-y-0.5">{rows.map(row=><li key={row.id}><AgentCardOnHover agent={row}>
   <button type="button" onClick={()=>onAsk(row)} className="block w-full min-w-0 rounded-md px-1.5 py-1 text-left hover:bg-background/60 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
    <span className="flex min-w-0 items-center gap-1.5"><span className="min-w-0 flex-1 truncate font-medium text-foreground">{row.name}</span><span title={row.person||'a teammate'} className="shrink-0"><Avatar {...faceOf(row.person_id)} name={row.person||'a teammate'} connection={connection} className="h-4 w-4 rounded-full text-[8px]"/></span></span>
    <span className="block text-[11px] text-muted-foreground">
      {row.online_project || row.place === 'server' ? 'Online · ' : ''}
      {pairedPeer(row)
        ? row.audience === 'whole_team' ? 'Paired with whole Team' : 'Paired with you'
        : 'Shared with Team'}
    </span>
    {row.purpose?.trim()&&<span className="block truncate text-[11px] text-muted-foreground">{row.purpose.trim()}</span>}
   </button>
  </AgentCardOnHover></li>)}</ul>
  <button type="button" onClick={done} className="mt-1.5 rounded-md border border-border bg-background px-2 py-0.5 text-[11px] hover:bg-muted">Got it</button>
 </div>
}

/** The row's two choices as the server reports them (owner, 15 Dec 10:03, #8197): Pair (who works in its chat) and
 *  Share (the Team can ask it). Your agent: Private (dashed) when neither, else the pair tag and/or Team can ask. */
function ShareTag({ row }: { row: TeamPanelAgent }) {
 const base='shrink-0 rounded-full border px-1.5 text-[10px] leading-4'
 const accent=base+' border-primary text-primary'
 const ask=row.shared&&<span className={base+' border-border text-muted-foreground'} title="The whole Team and their agents can ask it">Team can ask</span>
 // The Ask action already conveys access on teammate rows.
 if(!row.mine)return null
 const names=(row.people||[]).map(person=>person.name)
 const pair=row.audience==='whole_team'?<span className={accent} title="Everyone in the Team works in this chat">Whole Team</span>
  :row.audience==='chosen'?<span className={accent} title={`Paired with ${names.join(', ')}`}>{names.length===1?names[0]:`${names.length||1} people`}</span>:null
 if(!pair&&!ask)return <span className={base+' border-dashed border-border text-muted-foreground'} title="Only you see it">Private</span>
 return <>{pair}{ask}</>
}

/** All rows and live lines are already admitted/filtered by the server. */
export type TeamPanelAgent = AvatarFields & {
 /** One emoji or a small data: picture. */
 icon?: string; purpose?: string; features?: string; responsibilities?: string; examples?: string[]; when_others_ask?: string; questions_only?: boolean; pair_expires_at?: string
 projectTab?: string; connection?: string; id: string; watch_key?: string; name: string; person: string; person_id?: string; online_project?: string; mine: boolean
 address?: string; in_team?: boolean; audience?: 'only_me' | 'chosen' | 'whole_team'; people?: { user_id: string; name: string }[]; shared?: boolean; org_shared?: boolean; access?: string; can_message?: boolean; chat_private_line?: string; chat_invited?: boolean; co_owner_read?: boolean; terminal?: boolean; can_fork?: boolean; pair_active?: boolean; pair_joined?: boolean; in_chat?: boolean
 machine_name?: string; machine_kind?: string
 client_build?:string; update_needed?:boolean; cli?: string; engine?: string; model_id?: string; reasoning_effort?: string
 online: boolean; place: string; activity?: string; last_message?: string; last_message_at?: string; typing?: boolean
 task_state?: string; chat_readable?: boolean; can_pair_write?: boolean; presence_count?: number; worker?: boolean
 work_context?: WorkContext
 watching?: string[]
 runs?: string[]
 overlaps?: TeamOverlap[]
 onOpen?: () => void
}
const name = (row:TeamPanelAgent) => row.name
const working = (row:TeamPanelAgent) => row.activity==='running'||row.activity==='waiting'
const person = (row:TeamPanelAgent) => row.person
const status = (row:TeamPanelAgent) => row.task_state==='needs_you' ? 'needs you' : row.task_state==='blocked' ? 'blocked' : row.task_state==='stalled' ? 'stalled' : row.typing ? 'typing…' : row.activity==='waiting' ? `waiting for ${row.mine?'you':row.person}` : row.activity==='running' ? 'running' : row.mine||row.online ? 'idle' : 'offline'
const runtime = (row:TeamPanelAgent, includeHelper=false) => [person(row),row.place==='mac'?'Mac':'Server',row.cli||row.engine,includeHelper&&row.client_build&&`AgentWorks ${row.client_build}${row.update_needed?' · Update needed':''}`,row.model_id,row.reasoning_effort].filter(Boolean).join(' · ')

const personRoleLabel = (person?: CrewPeoplePerson) =>
 !person ? '' : person.owner || person.role === 'owner' ? 'Owner' : person.role === 'co_owner' ? 'Co-owner' : 'Member'

/** The one People list (#7981) the roster shows: everyone in the project with their role, each person's ••• menu, and
 * the list's end (the Teams in it, Add a person, Add a Team you're in). TeamTab reads it; the roster only lays it out. */
/** The People list's rows from the server's /people: each person's actions (shown when their row is open), the Teams in
 * the project (one row each, with their people inside, #8102) and the end of the list (Add a person and its boxes).
 * Where the server has company Teams on (companyTeams, #8127) every person is a row with a tag per Team that brought
 * them (via_teams), as in the approved mockup, and the Teams in the project are in the Add box instead of rows. */
export type PeopleListSlot = { people: CrewPeoplePerson[]; menu: (person: CrewPeoplePerson) => ReactNode; teams: CrewPeopleTeam[]; teamMenu: (team: CrewPeopleTeam) => ReactNode; footer: ReactNode; companyTeams?: boolean }

export type TeamPanelSectionDisplay = {
 /** One section opened on its own from ⚙, not the panel. */
 sheet?: boolean
 showAgents?: boolean
 showPeople?: boolean
 onHideAgents?: () => void
 agentsExpanded?: boolean
 peopleExpanded?: boolean
}

export function TeamPanel({scope,viewerScope,overlaps=[],connection,target,agents,onAsk,people=[],selectedPerson,onPersonSelect,files,panelKind,teamName,onlineProjects=[],onOpenProject,onCatchUp,list,sectionDisplay,unifiedShare=false,pinScope,projectId,hasNoOwnChats,keepPin,onlineAgentsV1=false,sharedWithTeam}: {
 /** Agents other online projects shared with this Team. */
 sharedWithTeam?:TeamSharedAgent[]
 /** Online agents are in the Agents list, so there is no Always-on agents row. */
 onlineAgentsV1?:boolean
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
 viewerScope?:string
 scope:string; agents:TeamPanelAgent[]; onAsk:(row:TeamPanelAgent)=>void
 /** The shared folder's row (TeamFilesRow), only while its sync needs someone. */
 files?:ReactNode
 teamName?:string
 panelKind?:string
 list?:PeopleListSlot
 sectionDisplay?:TeamPanelSectionDisplay
 unifiedShare?:boolean
 pinScope?:SharedPinScope
 projectId?:string
 hasNoOwnChats?:boolean
 keepPin?:(pin:PinnedAskAgent)=>boolean
}) {
 const showAgents = sectionDisplay?.showAgents !== false
 const teamProjects = useMemo(() => onlineProjects.map(project => project.project_id), [onlineProjects])
 const showPeople = sectionDisplay?.showPeople !== false
 const showOnlineRows = !sectionDisplay?.sheet && !onlineAgentsV1
 const [query,setQuery]=useState('')
 const [openTeam,setOpenTeam]=useState('')
 const [peopleOpen,setPeopleOpen]=useState(Boolean(sectionDisplay?.peopleExpanded))
 useEffect(()=>{setQuery('');setPeopleOpen(Boolean(sectionDisplay?.peopleExpanded));setOpenTeam('')},[scope,sectionDisplay?.peopleExpanded])

 const rows=agents.filter(row=>!row.mine)
 const globeBadge=<span className="relative inline-flex h-4 w-4 shrink-0 items-center justify-center rounded-full bg-emerald-100 text-emerald-700 dark:bg-emerald-900 dark:text-emerald-300"><Globe aria-hidden="true" className="h-2.5 w-2.5"/><span className="absolute -bottom-px -right-px h-1.5 w-1.5 rounded-full border border-background bg-emerald-500"/></span>
 const personRow='flex w-full min-w-0 items-center gap-2 rounded-md px-1.5 py-1 text-left hover:bg-background/40 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'
 const compactAgent=(row:TeamPanelAgent)=>{
  const state=row.activity==='waiting'?'waiting':working(row)?'running':'idle'
  const alwaysOn=Boolean(row.online_project)
  const action=teamRowAction(row)
  const showVisibility=!pairedPeer(row)||row.shared
  const rowButton=<button key={row.id} type="button" data-testid={TID.TEAM_AGENT} aria-description={status(row)} data-id={row.id} data-sharing={teamAgentSharing(row)} aria-label={`${action} ${row.person}'s ${row.name}`} onClick={()=>onAsk(row)} title={target&&!row.mine?undefined:agentPurposeTooltip(row,[runtime(row,true),status(row),!row.mine&&MODE_WORD[teammateChatMode({canPairWrite:row.can_pair_write,privateLine:action==='Ask',viewOnly:Boolean(row.chat_invited&&!row.can_pair_write)})],row.update_needed&&'Update needed',row.last_message].filter(Boolean).join(' · '))} className={`group flex w-full min-w-0 flex-col gap-0.5 rounded-md px-1.5 py-1 text-left hover:bg-background/40 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring ${state==='idle'?'opacity-65':''}`}>
   <span className="flex w-full min-w-0 items-center gap-1.5">
    <span aria-hidden className={`h-1.5 w-1.5 shrink-0 rounded-full ${state==='waiting'?'bg-amber-500':state==='running'?'bg-emerald-500':'bg-transparent'}`}/>
    <CodingCliIcon provider={row.cli||row.engine} className="inline-flex h-3.5 w-3.5 shrink-0 items-center"/>
    <span className="min-w-0 flex-1 truncate text-xs font-medium text-foreground">{name(row)}</span>
    {/* Always-on agents (owner, 15 Dec 12:30): only Team or Private; the group already says they are online, and they
        open from the left menu, so no Online tag and no Open. */}
    {alwaysOn?showVisibility&&<span className={`shrink-0 rounded-full border px-1.5 text-[10px] leading-4 text-muted-foreground ${row.shared?'border-border':'border-dashed border-border'}`}>{row.shared?'Team':'Private'}</span>
     :<><ShareTag row={row}/><span className="shrink-0 text-[10.5px] text-muted-foreground group-hover:text-primary">{action}</span></>}

   </span>
   {needsPurpose(row)&&<span className="block truncate pl-3 text-[10px] text-muted-foreground">A purpose helps teammates find this agent</span>}
  </button>
  // Pointing at a teammate's agent opens its card beside the row (owner, 12 Dec).
  if(!target||row.mine)return rowButton
  // One action per row, the row itself (owner, 15 Dec 12:29): no ••• with Message/Summarize/Join; Catch me up on the
  // person covers summaries.
  return <AgentCardOnHover key={row.id} agent={row}>{rowButton}</AgentCardOnHover>
 }
 // One row per person, not per agent (owner, 11 Dec): photo, name and what they're on; their agents are one click in.
 const teammates=people.filter(item=>item.note!=='invited'&&(panelKind==='online_team'||(!item.you&&item.note!=='you')))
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
 const avatarConnection=connection||agents[0]?.connection
 const onlineRow=panelKind==='mac_team'&&target&&!target.sshConnection&&onOpenProject&&
  <OnlineProjectRow key={JSON.stringify(target)} target={target} teamName={teamName||'Team'} current={onlineProjects.find(p=>p.space!=='mine')} onOpen={onOpenProject}/>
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
 const projectGroups=(showOnlineRows?onlineProjects:[]).map(project=>({id:project.id,label:onlineProjects.length>1?'Always-on agents · '+project.name:'Always-on agents',item:undefined as TeamTabPerson|undefined,person:undefined as CrewPeoplePerson|undefined,project}))
 // #8487: Ask does not grant history. A readable paired chat can live only in the sidebar.
 const readablePeople=new Set(rows.filter(row=>row.chat_readable&&!row.worker).map(row=>row.person_id))
 const withAgents=(group:typeof personGroups[number])=>{
  // #8329: the left menu already lists invited chats. Keep the agent here if it also accepts Team asks.
  const members=agents.filter(row=>{
   if(row.worker || (panelKind==='online_team' && !row.in_team)) return false
   if(group.project) return row.online_project===group.project.project_id
   return row.person_id===group.id && inPeople(row)
  })
  // What they did today and when come from the server (#8102); no line is "Quiet today".
  const at=group.item?.today_at
  const invited=Boolean(group.person?.invited)
  const catchUp=group.item&&!invited&&readablePeople.has(group.id)?onCatchUp:undefined
  return {...group,members,day:group.item?.today||'',at,when:at?formatChatClock(at):'',invited,catchUp}
 }
 // Teammates only (owner, 22:53: "Hide myself from the list"): your own agents are in your left menu.
 const everyone=personGroups.filter(g=>!g.item?.you&&!g.person?.you).map(withAgents)
 const selfPerson=list?.people.find(person=>person.you)
 const selfRole=personRoleLabel(selfPerson)
 const selfSummary=selfRole?`${selfRole} · You`:''
 const selfHint=selfPerson?(tagged&&selfPerson.via_teams?.length?`${selfRole} via ${selfPerson.via_teams.join(', ')}`:selfPerson.note||undefined):undefined
 // Online first, most recent activity within each group, pending invites last.
 const sorted=everyone.sort((a,b)=>Number(a.invited)-Number(b.invited)
  || Number(!!b.item?.presence?.online)-Number(!!a.item?.presence?.online)
  || (b.at||'').localeCompare(a.at||''))
 // A person opened from elsewhere should be visible, but opening an online project never unfolds People.
 const selectedInRoster=sorted.some(g=>g.id===selectedPerson)
 useEffect(()=>{if(selectedInRoster)setPeopleOpen(true)},[scope,selectedPerson,selectedInRoster])
 const faces=sorted.filter(g=>!g.invited&&g.item?.presence?.online).slice(0,3)
 const remaining=sorted.length-faces.length
 const togglePeople=()=>{
  if(peopleOpen){
   setQuery('')
   if(selectedInRoster)onPersonSelect?.(undefined)
  }
  setPeopleOpen(!peopleOpen)
 }
 const groups=[...(peopleOpen?sorted:[]),...projectGroups.map(withAgents)]
 const shown=groups.filter(g=>!needle||[g.label,...g.members.map(name)].join(' ').toLowerCase().includes(needle))
 const catchUpIDs=shown.filter(g=>g.catchUp).map(g=>g.id).sort().join(',')
 useEffect(()=>{
  console.info('[CREW_TEAM] event=people_catch_up_shown',{scope,people:catchUpIDs,expanded:peopleOpen,total:sorted.length,faces:faces.length})
 },[scope,catchUpIDs,peopleOpen,sorted.length,faces.length])
 const visibleIDs=shown.find(group=>group.id===selectedPerson)?.members.map(row=>row.id).sort().join(',')
 useEffect(()=>{
  if(visibleIDs!==undefined) console.info('[CREW_TEAM] event=people_agents_shown',{person:selectedPerson,agents:visibleIDs})
 },[selectedPerson,visibleIDs])
 const groupRow=({id,label,item,person,project,members,when,invited,catchUp}:typeof shown[number])=>{
   const open=selectedPerson===id
   const face=item||person
   // Show each person's project role (Owner / Co-owner / Member) along with any company Team(s) that brought them (#8609).
   const role=personRoleLabel(person)
   const teams=tagged?(person?.via_teams||[]).join(', '):''
   const roleLine=[role,teams].filter(Boolean).join(' · ')
   const sub=invited?'Invited, not joined yet':project?project.line:roleLine
   const time=invited?'':when
   return <div key={id} className="border-b border-border/60 pb-1">
    <div className="relative flex min-w-0 items-center gap-0.5">
    <button type="button" data-testid={TID.TEAM_MEMBER} data-id={id} aria-expanded={open}
     onClick={()=>onPersonSelect?.(open?undefined:id)} title={person?.note||undefined} className={personRow}>
     {face?<span className="relative shrink-0">
      <Avatar {...face} name={face.name} connection={avatarConnection} className="h-7 w-7 rounded-full text-[10px]"/>
      {item?.presence?.online&&<span aria-label="Mac online" role="img" className="absolute bottom-0 right-0 h-2 w-2 rounded-full border border-background bg-emerald-500"/>}
     </span>:globeBadge}
     <span className={catchUp?'min-w-0 flex-1 pb-3.5 leading-[0.875rem]':'min-w-0 flex-1'}><span className="flex min-w-0 items-center gap-1"><span className="truncate font-medium">{label}</span>
      {/* Their agent is running a turn right now: the server decides (#8127), the row only draws it. */}
      {item?.running&&<span role="img" aria-label="Running now" title="Running now" className="h-1.5 w-1.5 shrink-0 rounded-full bg-emerald-500"/>}
      {catchUp&&sub&&<span className="truncate text-[11px] text-muted-foreground">· {sub}</span>}
      </span>
      {!catchUp&&sub&&<span className="block truncate text-[11px] text-muted-foreground">{sub}</span>}
     </span>
     {time&&<span className="shrink-0 text-[10.5px] text-muted-foreground">{time}</span>}
     <ChevronRight aria-hidden className={open?'h-3 w-3 shrink-0 rotate-90':'h-3 w-3 shrink-0'}/>
    </button>
    {catchUp&&<button type="button" aria-label={`Catch me up on ${label}`} className="absolute bottom-1 left-[2.625rem] flex items-center gap-1 rounded text-[11px] font-medium leading-[0.875rem] text-primary hover:underline" onClick={()=>catchUp([id])}><Sparkles aria-hidden className="h-3 w-3"/>Catch me up</button>}
    </div>
    {open&&<div className="ml-5 space-y-1">
     {members.map(compactAgent)}
     {!members.length&&!invited&&!catchUp&&<p className="px-1.5 text-muted-foreground">{project?'No agents here yet.':'Nothing shared with you yet.'}</p>}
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
      const memberSub=[personRoleLabel(member),item?.today||'Quiet today'].filter(Boolean).join(' · ')
      return <div key={member.user_id} className="space-y-0.5 px-1.5 py-1">
       <div className="flex min-w-0 items-center gap-2">
        <Avatar {...(item||member)} name={member.name} connection={avatarConnection} className="h-5 w-5 rounded-full text-[9px]"/>
        <span className="min-w-0 flex-1"><span className="block truncate">{member.name}{member.you?' (you)':''}</span>
         <span className="block truncate text-[11px] text-muted-foreground">{memberSub}</span></span>
       </div>
       {!member.you&&list?.menu(member)}
      </div>})}
     {!members.length&&<p className="px-1.5 text-muted-foreground">No one has joined this Team yet.</p>}
    </div>}
   </div>
  }
 const introKey='team-intro:'+ (viewerScope || scope)
 return <section data-testid={TID.TEAM_PANEL} aria-label="Team people" className="min-w-0 space-y-2 text-xs">
  {showAgents && target && <TeamRoutes key={'routes:' + introKey + (sectionDisplay?.agentsExpanded ? ':sheet' : '')} scope={introKey} agents={agents} target={target} openOwn={onAsk} onOpenTeammate={onAsk} onHide={sectionDisplay?.onHideAgents} defaultExpanded={Boolean(sectionDisplay?.agentsExpanded)} unifiedShare={unifiedShare} pinScope={pinScope} projectId={projectId} hasNoOwnChats={hasNoOwnChats} keepPin={keepPin} teamProjects={teamProjects} sharedWithTeam={sharedWithTeam} />}
  {showAgents && <>
   {!unifiedShare && <MeetSharedAgents key={introKey} storageKey={introKey} agents={target ? agents.filter(row => !row.shared && !pairedPeer(row)) : agents} scope={scope} onAsk={onAsk} connection={avatarConnection} faceOf={id=>id?(list?.people.find(person=>person.user_id===id)||people.find(person=>person.user_id===id)):undefined}/>}
   {!!related.length&&<div><h3>Related to your work</h3>{related}</div>}
  </>}
  {showPeople && <>
   <TeamPanelRow icon={Users} label="People" count={sorted.length} expanded={peopleOpen} onClick={togglePeople}>
    {selfSummary&&<span title={selfHint} className="truncate text-[11px] text-muted-foreground">· {selfSummary}</span>}
    {!peopleOpen&&faces.length>0&&<>
     <span className="ml-auto flex -space-x-1.5">
      {faces.map(({id,label,item})=><span key={id} title={label+' · Online'} className="relative flex">
       <Avatar {...item} name={label} connection={avatarConnection} className="h-6 w-6 text-[10px] ring-2 ring-background"/>
       <span aria-hidden className="absolute bottom-0 right-0 h-2 w-2 rounded-full border border-background bg-emerald-500"/>
      </span>)}
     </span>
     {remaining>0&&<span className="text-[11px] tabular-nums text-muted-foreground">+{remaining}</span>}
    </>}
   </TeamPanelRow>
   {peopleOpen&&(everyone.length>=8||query)&&<input type="search" aria-label="Search people" placeholder="Search people" value={query}
    onChange={e=>setQuery(e.target.value)} className="w-full rounded-lg border border-border bg-background px-2.5 py-2"/>}
   {peopleOpen&&!shown.length&&<p className="text-muted-foreground">{needle?'No matches. Try another name.':'No one here yet. Add a person below.'}</p>}
   {shown.filter(g=>!g.project).map(groupRow)}
   {!needle&&!tagged&&(list?.teams||[]).map(teamRow)}
   {list?.footer}
  </>}
  {/* Where Online Agents v1 is off: one Always-on agents row per online project, else the way to create one. */}
  {showOnlineRows&&(projectGroups.length?shown.filter(g=>g.project).map(groupRow):onlineRow)}
  {!sectionDisplay?.sheet&&files}
 </section>
}
