import { ArrowLeft, MessageCircleQuestion, Sparkles } from 'lucide-react'
import { ForkTeammateAgent } from './ForkTeammateAgent'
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
export const ASK_ABOUT_CHAT_EVENT = 'agentworks:ask-about-chat'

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
  // Your own In-team agents in this Team, ranked with ready + used + idle + most-recently-active first
  // so Summarize never picks a never-used default Mac "Agent" tab (#5989, #6018).
  own:(()=>{
   const ownTabs=Object.values(useChatStore.getState?.()?.chatTabs||{}).filter(item=>item.metadata?.agentProfileTabCanWrite!==false&&(!viewer||!item.metadata?.agentProfileTabOwnerID||item.metadata.agentProfileTabOwnerID===viewer))
   const ranked=(team.view?.agents||[]).filter(row=>row.mine&&row.in_team&&!!row.address&&row.kind!=='terminal').map(row=>{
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
  })()}
}

export type TeammateChatIdentityData = NonNullable<ReturnType<typeof useTeammateChatIdentity>>

/** Identity header for a teammate's agent (owner, 6 Dec, #6003/#6012/#6014/#6059): back, avatar + never-squished name +
 * short status/purpose, conflict overlap chip, and Ask about this chat · Summarize · Fork at the right (none of them
 * message the agent). Pair stays at the composer, which always messages the agent (#6061). */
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
 return <div className="flex min-w-0 flex-1 items-center gap-1.5">
  {project&&<button type="button" aria-label={back?`Back to ${back.name}`:'Back'} title={back?`Back to ${back.name}`:'Back'} onClick={()=>back?openAgentTab(back.tabId):openAppProduct({surface:'work',id:project})} className="shrink-0 rounded p-1 text-muted-foreground hover:bg-muted hover:text-foreground"><ArrowLeft className="h-4 w-4"/></button>}
  <TeammateAgentIdentity identity={identity}/>
  {!!identity.overlaps?.length&&<OverlapChip overlaps={identity.overlaps} interactive target={identity.ask.target} team={identity.teamState} projectId={identity.project} myBranch={identity.workContext?.branch} hasOwnAgent={identity.own.length>0}/>}
  {tabId&&<TeammateHeaderActions tabId={tabId} identity={identity}/>}
 </div>
}

/** Ask about this chat · Summarize · Fork at the right of the teammate header (#6059, #6061): they read or copy
 * this chat through your own agent, never message it. */
function TeammateHeaderActions({tabId,identity}:{tabId:string;identity:TeammateChatIdentityData}) {
 const canSummarize=!identity.hidden&&identity.readable&&Boolean(identity.ask.address)
 if(!canSummarize&&!identity.fork)return null
 const viaOwnAgent=(event:string,what:string)=>{
  if(!identity.own.length||!identity.ask.target||!identity.ask.address){
   useChatStore.getState().addToast(`Add one of your own agents to this Team to use ${what}.`,'info')
   return
  }
  window.dispatchEvent(new CustomEvent(event,{detail:{tabId}}))
 }
 const summarize=()=>viaOwnAgent(CATCH_ME_UP_EVENT,'Summarize')
 const btn='inline-flex shrink-0 items-center gap-1 rounded-md px-1.5 py-1 text-xs font-medium text-muted-foreground transition-colors hover:bg-muted hover:text-primary focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'
 return <span className="ml-auto flex shrink-0 items-center gap-0.5">
  {canSummarize&&<button type="button" onClick={()=>viaOwnAgent(ASK_ABOUT_CHAT_EVENT,'Ask about this chat')} aria-label="Ask about this chat" title={`Ask a question about ${identity.name}'s work. Answered from what it already said; ${identity.name} isn't interrupted`} className={btn}>
   <MessageCircleQuestion aria-hidden="true" className="h-3.5 w-3.5 shrink-0"/>
   <span>Ask about this chat</span>
  </button>}
  {canSummarize&&<button type="button" onClick={summarize} aria-label={`Summarize ${identity.name}`} title={`Summarize what ${identity.name} is working on. ${identity.name} isn't interrupted`} className={btn}>
   <Sparkles aria-hidden="true" className="h-3.5 w-3.5 shrink-0"/>
   <span>Summarize</span>
  </button>}
  {identity.fork&&<ForkTeammateAgent target={identity.fork.target} agent={identity.fork.agent} name={identity.name} label="Fork" size="xs"/>}
 </span>
}

/** Pair by the chat input (#6014, #6059): the only action left at the composer; Summarize and Fork sit in the header. */
export function TeammateComposerActions({identity}:{identity:TeammateChatIdentityData}) {
 const canPair=!identity.canPairWrite&&identity.inTeam&&!identity.terminal&&Boolean(identity.ask.target)&&Boolean(identity.agentId)
 if(!canPair||!identity.ask.target||!identity.agentId)return null
 return <AskToPairButton compact target={identity.ask.target} agentId={identity.agentId} ownerName={identity.person} request={identity.pairRequest}/>
}

export function TeammateAgentIdentity({identity}:{identity:{name:string;projectName?:string;purpose?:string;person:string;place:string;online?:boolean;working?:boolean;hidden?:boolean;canPairWrite?:boolean;avatar?:AvatarFields;connection?:string;workContext?:WorkContext}}) {
 const {name,purpose,person,place,online,working,hidden,avatar,connection,workContext}=identity
 const state=working?'Working':online===true?'Online':online===false?'Offline':''
 const whereLabel=place==='the server'?'the server':person
 return <div data-agent-header aria-label="Teammate agent" className="flex min-w-0 flex-1 items-center gap-2 px-1 py-1 text-sm">
  <span aria-hidden="true" className="relative h-7 w-7 shrink-0"><Avatar name={person} {...avatar} connection={connection} className="h-7 w-7 text-xs font-semibold"/><span className={`absolute -bottom-0.5 -right-0.5 h-2 w-2 rounded-full border border-background ${online?'bg-emerald-500':'bg-muted-foreground/50'}`}/></span>
  <span className="flex min-w-0 flex-1 flex-col">
   <span className="flex min-w-0 items-center gap-1.5">
    <span className="shrink-0 font-semibold text-foreground">{name}</span>
    <span className="min-w-0 truncate text-xs text-muted-foreground" title={place}>{whereLabel}{state&&<> · <span className={working?'text-emerald-600 dark:text-emerald-400':undefined}>{state}</span></>}{hidden&&<> · <span className="rounded-full bg-muted/70 px-1.5 py-0.5 text-[10px] font-medium">Private chat</span></>}</span>
   </span>
   {(purpose||workContext)&&<span className="flex min-w-0 items-center gap-1.5">
    {workContext&&<WorkContextChip workContext={workContext} interactive/>}
    {purpose&&<span className="min-w-0 truncate text-[11px] leading-tight text-muted-foreground" title={purpose}>{purpose}</span>}
   </span>}
  </span>
 </div>
}
