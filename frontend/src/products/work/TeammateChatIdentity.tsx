import { ArrowLeft } from 'lucide-react'
import { useShallow } from 'zustand/react/shallow'
import { ForkTeammateAgent } from './ForkTeammateAgent'
import { WorkContextChip } from './WorkContextChip'
import { OverlapChip } from './OverlapChip'
import { useAuthStore } from '../../stores/useAuthStore'
import { useChatStore } from '../../stores/useChatStore'
import { ownerShortName, teamAgentPerson } from '../../components/chat/chatTabName'
import { openAgentTab } from '../../utils/openAgentTab'
import { openAppProduct } from '../../utils/appNavigation'
import { teamAgentFor, useTeamTab, type TeamTabAgent, type WorkContext } from './teamApi'
import { isOnlineProjectBuilderRead } from './teamRoster'
import { Avatar, type AvatarFields } from '../../components/ui/Avatar'
import { ModeChip, ModeIntro, teammateChatMode, type TeammateChatMode } from './TeammateChatMode'


/** Display only the observed tab and its server row, never the last own tab. */
export function useTeammateChatIdentity(tabId?:string|null) {
 const tab=useChatStore(state=>tabId?state.chatTabs[tabId]:undefined)
 const viewer=useAuthStore(state=>state.user?.id)
 const watching=tab?.metadata?.agentProfileTabCanWrite===false&&tab.metadata.agentProfileTabOwnerID!==viewer
 const team=useTeamTab(watching?tab?.metadata?.agentProfileProjectId:undefined)
 const agent=watching?teamAgentFor(team.view?.agents,tab?.metadata?.agentProfileConversationKey):undefined
 const reach=team.view?.reachable?.find(row=>row.agent_id===agent?.id)
 if(!watching)return null
 const projectBuilderRead=isOnlineProjectBuilderRead({
  view:team.view,
  projectId:tab?.metadata?.agentProfileProjectId,
  key:tab?.metadata?.agentProfileConversationKey,
  ownerId:tab?.metadata?.agentProfileTabOwnerID,
  place:agent?.place,
  chatLocation:tab?.metadata?.agentProfileChatLocation,
  onlineProject:tab?.metadata?.agentProfileOnlineProject,
  rowCoOwnerRead:tab?.metadata?.agentProfileCoOwnerRead===true,
 })
 const ownerPerson=team.view?.people?.find(row=>row.user_id===tab?.metadata?.agentProfileTabOwnerID)
 const person=teamAgentPerson(agent?.owner_name,agent?.online_project)||ownerShortName(ownerPerson?.name||tab?.metadata?.agentProfileTabOwnerName||'another person')
 const pairViewOnly=Boolean(agent?.chat_invited&&!agent?.can_pair_write)
 const canMessage=Boolean(agent?.can_message)
 return {runtime:{cli:reach?.cli||agent?.cli,engine:reach?.engine||agent?.engine,model_id:reach?.model_id||agent?.model_id,reasoning_effort:reach?.reasoning_effort||agent?.reasoning_effort},avatar:{avatar_url:agent?.avatar_url||ownerPerson?.avatar_url,avatar_icon:agent?.avatar_icon||ownerPerson?.avatar_icon,avatar_color:agent?.avatar_color||ownerPerson?.avatar_color} as AvatarFields,connection:team.target?.connection,fork:agent?.can_fork&&agent.id&&team.target?{target:team.target,agent:agent.id}:undefined,name:agent?.name||tab?.name||'Agent',projectName:team.view?.team?.name||undefined,purpose:agent?.purpose,questions:agent?.examples,questionsOnly:Boolean(agent?.questions_only),person,place:agent?.place==='mac'?`${person}'s Mac`:(agent?.place==='server'||projectBuilderRead)?'the server':'another computer',online:reach?.online??agent?.online??(projectBuilderRead?true:undefined),working:agent?.activity==='running',hidden:!agent?.can_pair_write&&!agent?.chat_invited&&!projectBuilderRead&&!!agent?.chat_private_line,
  inTeam:Boolean(agent?.in_team), invited:Boolean(agent?.chat_invited),
  terminal:agent?.kind==='terminal',
  canPairWrite:Boolean(agent?.can_pair_write),
  pairViewOnly,
  canMessage,
  projectBuilderRead,
  pair:agent?.pair,
  sessionId:tab?.sessionId ?? undefined,
  ask:{target:team.target,address:reach?.address||(agent?.chat_invited?agent.address:undefined),enabled:Boolean(reach||(agent?.chat_invited&&agent?.can_message))&&!!team.target&&(Boolean(team.view?.team?.on)||Boolean(agent?.in_team)||Boolean(agent?.chat_invited&&agent?.can_message))&&!team.error},
  // The chat backup (#3577): the agent's ID for its server copy, and whether that copy may be read (Live chat, synced).
  agentId:agent?.id,readable:!!agent?.chat_invited||!!reach?.chat_readable||Boolean(agent?.can_pair_write)||projectBuilderRead,project:tab?.metadata?.agentProfileProjectId,
  workContext:reach?.work_context||agent?.work_context,
  overlaps:reach?.overlaps||agent?.overlaps,
  teamState:team,
  // Your own In-team agents in this Team, ranked with ready + used + idle + most-recently-active first
  // so Ask never picks a never-used default Mac "Agent" tab (#5989, #6018).
  own:rankOwnAskAgents(team.view?.agents,viewer)}
}

/** Your own In-team agents in a Team, ranked ready + used + idle + most recently active first, so a helper is never a
 * never-used default Mac "Agent" tab (#5989, #6018). Shared by the teammate chat view and the Team panel ask (#6067). */
export function rankOwnAskAgents(agents:TeamTabAgent[]|undefined,viewer?:string):{name:string;address:string;runtime:{cli?:string;engine?:string;model_id?:string;reasoning_effort?:string};ready:boolean;used:boolean}[] {

   const ownTabs=Object.values(useChatStore.getState?.()?.chatTabs||{}).filter(item=>item.metadata?.agentProfileTabCanWrite!==false&&(!viewer||!item.metadata?.agentProfileTabOwnerID||item.metadata.agentProfileTabOwnerID===viewer))
   const ranked=(agents||[]).filter(row=>row.mine&&row.in_team&&!!row.address&&row.kind!=='terminal').map(row=>{
    const suffix=row.key?.includes(':chat:')?row.key.slice(row.key.lastIndexOf(':chat:')):'';
    const matchedTab=ownTabs.find(item=>(row.key&&item.metadata?.agentProfileConversationKey===row.key)||(suffix&&item.metadata?.agentProfileConversationKey?.endsWith(suffix)))
    const tabAt=matchedTab?.lastAccessedAt||0
    const msgAt=row.last_message_at?Date.parse(row.last_message_at)||0:0
    const used=Boolean(msgAt>0||row.last_message||row.activity==='running'||tabAt>0)
    const ready=row.online!==false&&!row.needs_setup
    const idle=row.activity!=='running'
    return {name:row.name,address:row.address!,runtime:{cli:row.cli,engine:row.engine,model_id:row.model_id,reasoning_effort:row.reasoning_effort},ready,used,idle,recentAt:Math.max(msgAt,tabAt)}
   })
   ranked.sort((a,b)=>Number(b.ready)-Number(a.ready)||Number(b.used)-Number(a.used)||Number(b.idle)-Number(a.idle)||b.recentAt-a.recentAt)
   return ranked.map(({name,address,runtime,ready,used})=>({name,address,runtime,ready,used}))
}

export type TeammateChatIdentityData = NonNullable<ReturnType<typeof useTeammateChatIdentity>>

/** Identity header for a teammate's agent (owner, 6 Dec, #6003/#6012/#6065/#6071): back, avatar + never-squished name +
 * short status/purpose, Fork and conflict overlap chip. */
export function TeammateChatIdentity({tabId}:{tabId?:string|null}) {
 const identity=useTeammateChatIdentity(tabId)
 const viewer=useAuthStore(state=>state.user?.id)
 // Only resolve the "Back to <own agent>" target when actually viewing a teammate
 // chat; subscribing unconditionally to state.chatTabs scanned & sorted all tabs
 // on every own-agent tab switch (#8300).
 const backInfo=useChatStore(useShallow(state=>{
  if(!identity)return {project:undefined as string|undefined,backTabId:undefined as string|undefined,backName:undefined as string|undefined}
  const tabs=state.chatTabs
  const project=tabs[tabId||'']?.metadata?.agentProfileProjectId
  // Existing visit timestamps remember the previous own chat, even when it
  // belongs to another Crew. Never return to a watched or automated history.
  const own=Object.values(tabs).filter(tab=>{
   const m=tab.metadata
   return !!viewer && m?.agentProfileId==='work' && !m.isViewOnly && m.agentProfileTabCanWrite!==false
    && m.agentProfileBuilder!==true && !m.isScheduledRun && !m.isBotRun && !m.isExecutionRun
    && (!m.agentProfileTabOwnerID || m.agentProfileTabOwnerID===viewer)
  })
  const previous=own.filter(tab=>!!tab.lastAccessedAt).sort((a,b)=>(b.lastAccessedAt||0)-(a.lastAccessedAt||0))[0]
  // The last agent you used, else your first agent here (owner, 25 Nov, #4046: the default agent is not special).
  const back=previous||own.find(tab=>tab.metadata?.agentProfileProjectId===project)
  return {project,backTabId:back?.tabId,backName:back?.name}
 }))
 if(!identity)return null
 const {project,backTabId,backName}=backInfo
 const viewOnly=Boolean(!identity.canPairWrite&&(identity.pairViewOnly||(identity.projectBuilderRead&&!identity.ask.address)))
 return <SharedChatHeader identity={identity} mode={teammateChatMode({canPairWrite:identity.canPairWrite&&identity.online!==false,privateLine:identity.hidden,viewOnly})}
  backLabel={backName?`Back to ${backName}`:'Back'} onBack={project?()=>backTabId?openAgentTab(backTabId):openAppProduct({surface:'work',id:project}):undefined}>
  {identity.fork&&<ForkTeammateAgent target={identity.fork.target} agent={identity.fork.agent} name={identity.name} label="Fork" size="xs"/>}
  {!!identity.overlaps?.length&&<OverlapChip overlaps={identity.overlaps} interactive target={identity.ask.target} team={identity.teamState} projectId={identity.project} myBranch={identity.workContext?.branch}/>}
 </SharedChatHeader>
}

export function SharedChatHeader({identity,mode,onBack,backLabel='Back to chat',children}:Parameters<typeof TeammateAgentIdentity>[0]&{onBack?:()=>void;backLabel?:string;children?:React.ReactNode}) {
 return <div className="flex min-w-0 flex-1 items-center gap-1.5">
  {onBack&&<button type="button" aria-label={backLabel} title={backLabel} onClick={onBack} className="shrink-0 rounded p-1 text-muted-foreground hover:bg-muted hover:text-foreground"><ArrowLeft className="h-4 w-4"/></button>}
  <TeammateAgentIdentity identity={identity} mode={mode}/>
  {children}
 </div>
}

export function TeammateAgentIdentity({identity,mode}:{identity:{name:string;projectName?:string;purpose?:string;person:string;place:string;online?:boolean;working?:boolean;hidden?:boolean;canPairWrite?:boolean;avatar?:AvatarFields;connection?:string;workContext?:WorkContext};mode:TeammateChatMode}) {
 const {name,purpose,person,place,online,working,avatar,connection,workContext}=identity
 const state=working?'Working':online===true?'Online':online===false?'Offline':''
 const whereLabel=place==='the server'?`${person} · the server`:person
 return <div data-agent-header aria-label="Teammate agent" className="flex min-w-0 flex-1 items-center gap-2 px-1 py-1 text-sm">
  <span aria-hidden="true" className="relative h-7 w-7 shrink-0"><Avatar name={person} {...avatar} connection={connection} className="h-7 w-7 text-xs font-semibold"/><span className={`absolute -bottom-0.5 -right-0.5 h-2 w-2 rounded-full border border-background ${online?'bg-emerald-500':'bg-muted-foreground/50'}`}/></span>
  <span className="flex min-w-0 flex-1 flex-col">
   <span className="flex min-w-0 items-center gap-1.5">
    <span className="shrink-0 font-semibold text-foreground">{name}</span>
    <span className="min-w-0 truncate text-xs text-muted-foreground" title={place}>{whereLabel}{state&&<> · <span className={working?'text-emerald-600 dark:text-emerald-400':undefined}>{state}</span></>}</span>
    <ModeChip mode={mode}/><ModeIntro/>
   </span>
   {(purpose||workContext?.team_issue)&&<span className="flex min-w-0 items-center gap-1.5">
    {workContext&&<WorkContextChip workContext={workContext} interactive/>}
    {purpose&&<span className="min-w-0 truncate text-[11px] leading-tight text-muted-foreground" title={purpose}>{purpose}</span>}
   </span>}
  </span>
 </div>
}
