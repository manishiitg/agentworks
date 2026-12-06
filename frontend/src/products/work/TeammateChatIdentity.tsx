import { ArrowLeft, Sparkles } from 'lucide-react'
import { ForkTeammateAgent } from './ForkTeammateAgent'
import { ChatPresencePills } from './ChatPresencePills'
import { AskToPairButton } from './PairButton'
import { WorkContextChip } from './WorkContextChip'
import { OverlapChip } from './OverlapChip'
import { useAuthStore } from '../../stores/useAuthStore'
import { useChatStore } from '../../stores/useChatStore'
import { ownerShortName } from '../../components/chat/chatTabName'
import { openAgentTab } from '../../utils/openAgentTab'
import { openAppProduct } from '../../utils/appNavigation'
import { teamAgentFor, useTeamTab, type WorkContext } from './teamApi'
import { Avatar, type AvatarFields } from '../../components/ui/Avatar'

export const CATCH_ME_UP_EVENT = 'agentworks:catch-me-up'

/** Display only the observed tab and its server row, never the last own tab. */
export function useTeammateChatIdentity(tabId?:string|null) {
 const tab=useChatStore(state=>tabId?state.chatTabs[tabId]:undefined)
 const viewer=useAuthStore(state=>state.user?.id)
 const watching=tab?.metadata?.agentProfileTabCanWrite===false&&tab.metadata.agentProfileTabOwnerID!==viewer
 const team=useTeamTab(watching?tab?.metadata?.agentProfileProjectId:undefined)
 const agent=watching?teamAgentFor(team.view?.agents,tab?.metadata?.agentProfileConversationKey):undefined
 const reach=team.view?.reachable?.find(row=>row.agent_id===agent?.id)
 if(!watching)return null
 const person=ownerShortName(agent?.owner_name||tab?.metadata?.agentProfileTabOwnerName||'another person')
 return {runtime:{cli:reach?.cli||agent?.cli,engine:reach?.engine||agent?.engine,model_id:reach?.model_id||agent?.model_id,reasoning_effort:reach?.reasoning_effort||agent?.reasoning_effort},avatar:{avatar_url:agent?.avatar_url,avatar_icon:agent?.avatar_icon,avatar_color:agent?.avatar_color} as AvatarFields,connection:team.target?.connection,fork:agent?.can_fork&&agent.id&&team.target?{target:team.target,agent:agent.id}:undefined,name:agent?.name||tab?.name||'Agent',projectName:team.view?.team?.name||team.view?.shared_in||undefined,purpose:agent?.purpose,person,place:agent?.place==='mac'?`${person}'s Mac`:agent?.place==='server'?'the server':'another computer',online:reach?.online??agent?.online,working:agent?.activity==='running',hidden:!agent?.can_pair_write&&(agent?.chat_share==='agent'||!!agent?.chat_private_line),
  inTeam:Boolean(agent?.in_team),
  terminal:agent?.kind==='terminal',
  canPairWrite:Boolean(agent?.can_pair_write),
  pair:agent?.pair,
  pairRequest:agent?.pair_request,
  sessionId:tab?.sessionId ?? undefined,
  ask:{target:team.target,address:reach?.address,enabled:!!reach&&!!team.target&&(Boolean(team.view?.team?.on)||Boolean(agent?.in_team))&&!team.error},
  // The chat backup (#3577): the agent's ID for its server copy, and whether that copy may be read (Live chat, synced).
  agentId:agent?.id,readable:!!reach?.chat_readable||Boolean(agent?.can_pair_write),project:tab?.metadata?.agentProfileProjectId,
  workContext:reach?.work_context||agent?.work_context,
  overlaps:reach?.overlaps||agent?.overlaps,
  teamState:team,
  // Your own agents in this Team, for Quick answer: one of them answers from what this agent already said.
  own:(team.view?.agents||[]).filter(row=>row.mine&&!!row.address).map(row=>({name:row.name,address:row.address!,runtime:{cli:row.cli,engine:row.engine,model_id:row.model_id,reasoning_effort:row.reasoning_effort}}))}
}

/** One header line for a teammate's agent (owner, 20 Nov): back, the agent, whose computer and its state, work context, presence, Catch me up, Fork.
 * No banner or Back row; the Ask / Chat together box sits at the bottom of the conversation. */
export function TeammateChatIdentity({tabId}:{tabId?:string|null}) {
 const identity=useTeammateChatIdentity(tabId)
 const tabs=useChatStore(state=>state.chatTabs)
 const viewer=useAuthStore(state=>state.user?.id)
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
 if(!identity)return null
 const catchMeUp=()=>{
  if(!identity.own.length||!identity.ask.target||!identity.ask.address){
   useChatStore.getState().addToast('Add one of your own agents to this Team to use Catch me up.','info')
   return
  }
  window.dispatchEvent(new CustomEvent(CATCH_ME_UP_EVENT,{detail:{tabId}}))
 }
 return <div className="flex min-w-0 flex-1 items-center gap-1.5">
  {project&&<button type="button" aria-label={back?`Back to ${back.name}`:'Back'} title={back?`Back to ${back.name}`:'Back'} onClick={()=>back?openAgentTab(back.tabId):openAppProduct({surface:'work',id:project})} className="shrink-0 rounded p-1 text-muted-foreground hover:bg-muted hover:text-foreground"><ArrowLeft className="h-4 w-4"/></button>}
  <TeammateAgentIdentity identity={identity}/>
  {identity.workContext&&<WorkContextChip workContext={identity.workContext} interactive/>}
  {!!identity.overlaps?.length&&<OverlapChip overlaps={identity.overlaps} interactive target={identity.ask.target} team={identity.teamState} projectId={identity.project} myBranch={identity.workContext?.branch} hasOwnAgent={identity.own.length>0}/>}
  {(identity.canPairWrite||!identity.hidden)&&identity.ask.target&&identity.agentId&&<ChatPresencePills target={identity.ask.target} agentId={identity.agentId} sessionId={identity.sessionId}/>}
  {!identity.canPairWrite&&identity.inTeam&&!identity.terminal&&identity.ask.target&&identity.agentId&&<AskToPairButton target={identity.ask.target} agentId={identity.agentId} ownerName={identity.person} request={identity.pairRequest}/>}
  {!identity.hidden&&identity.readable&&identity.ask.address&&<button type="button" onClick={catchMeUp} title={identity.own.length?`Summarize ${identity.name}'s current progress using your own agent without interrupting it`:'Add one of your own agents to this Team to use Catch me up'} className="inline-flex shrink-0 items-center gap-1 rounded-md border border-border bg-background px-2 py-1 text-xs font-medium text-foreground hover:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"><Sparkles aria-hidden="true" className="h-3 w-3 text-primary"/><span>Catch me up</span></button>}
  {identity.fork&&<ForkTeammateAgent compact target={identity.fork.target} agent={identity.fork.agent} name={identity.name}/>}
 </div>
}

export function TeammateAgentIdentity({identity}:{identity:{name:string;projectName?:string;purpose?:string;person:string;place:string;online?:boolean;working?:boolean;hidden?:boolean;canPairWrite?:boolean;avatar?:AvatarFields;connection?:string;workContext?:WorkContext}}) {
 const {name,projectName,purpose,person,place,online,working,hidden,canPairWrite,avatar,connection}=identity
 const state=working?'Working':online===true?'Online':online===false?'Offline':''
 return <div data-agent-header aria-label="Teammate agent" className="flex min-w-0 items-center gap-2 px-1 py-1 text-sm">
  <span aria-hidden="true" className="relative h-7 w-7 shrink-0"><Avatar name={person} {...avatar} connection={connection} className="h-7 w-7 text-xs font-semibold"/><span className={`absolute -bottom-0.5 -right-0.5 h-2 w-2 rounded-full border border-background ${online?'bg-emerald-500':'bg-muted-foreground/50'}`}/></span>
  {/* Its purpose under the name (#4730), so whoever opens it knows what to ask it. */}
  <span className="flex min-w-0 flex-col">
   <span className="flex min-w-0 items-center gap-2">
    <span className="min-w-0 shrink truncate font-semibold">{name}</span>
    <span className="min-w-0 truncate text-xs text-muted-foreground">{projectName&&<>{projectName} · </>}{place}{state&&<> · <span className={working?'text-emerald-600 dark:text-emerald-400':undefined}>{state}</span></>}{hidden&&<> · <span className="rounded-full bg-muted/70 px-1.5 py-0.5 text-[10px] font-medium">Private chat</span></>}{canPairWrite&&<> · <span className="rounded-full border border-emerald-500/35 bg-emerald-500/10 px-1.5 py-0.5 text-[10px] font-medium text-emerald-700 dark:text-emerald-400">{online===false?'Pairing · Offline':'Pairing'}</span></>}</span>
   </span>
   {purpose&&<span className="min-w-0 truncate text-[11px] leading-tight text-muted-foreground" title={purpose}>{purpose}</span>}
  </span>
 </div>
}
