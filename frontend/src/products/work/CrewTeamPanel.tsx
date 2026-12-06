import { useState } from 'react'
import { openTerminalConversation } from './terminalConversationSelection'
import { TeamFilesRow } from './TeamFilesRow'
import { TeamPanel, type TeamPanelAgent, type TeamPanelView, type TeamPanelShared } from './TeamPanel'
import type { TeamTabState } from './teamApi'
import { openTeammateAgent } from './openTeammateAgent'
import { TeammateAsk } from './TeamAgentAsk'
import { TeammateAgentIdentity, rankOwnAskAgents } from './TeammateChatIdentity'
import { WorkContextChip } from './WorkContextChip'
import { OverlapChip } from './OverlapChip'
import { TeamCatchUpModal } from './TeamCatchUp'
import { TeamDigestSummary } from './TeamDigestSummary'
import { openChatTeamAgent, teamAgentChatTab } from './AgentSharingRow'
import { openAgentTab } from '../../utils/openAgentTab'
import { openCrewAccess } from './MacSharedAgents'
import { openProjectInPlace } from '../../utils/openProjectInPlace'
import { useChatStore } from '../../stores/useChatStore'
import { useAuthStore } from '../../stores/useAuthStore'
import { useWorkspaceConnectionStore } from '../../stores/useWorkspaceConnectionStore'

export function CrewTeamPanel({ scope, projectId, team, panelView='live', onPanelView, selectedPerson, onPersonSelect, collapsed=false, askAgent, onCatchUp, setupsToDo }: {askAgent?:string;collapsed?:boolean;selectedPerson?:string;onPersonSelect?:(id?:string)=>void;onCatchUp?:(users?:string[])=>void;setupsToDo?:number;scope:string; projectId:string; team:TeamTabState; panelView?:TeamPanelView; onPanelView:(view:TeamPanelView,agent?:string)=>void}) {
 const [catchUp, setCatchUp] = useState<{ users?: string[] } | null>(null)
 const triggerCatchUp = onCatchUp ?? (users => setCatchUp({ users }))
 const user = useAuthStore(state => state.user?.id)
 const activeTab = useChatStore(state => state.activeTabId ? state.chatTabs[state.activeTabId] : undefined)
 const server = useWorkspaceConnectionStore(state => state.activeWorkspaceId)
 const target = team.target
 const enabled = !!target && Boolean(team.view?.team.on || team.view?.shared_in) && !team.error
 if(collapsed)return null
 if(team.error) return <p role="alert" className="px-1 text-[11px] text-muted-foreground">Could not load this Team. Try again.</p>
 if(!enabled || !team.view) return null
 const rows:TeamPanelAgent[]=(team.view.reachable||[]).map(row=>{
  const match=team.view!.agents.find(agent=>agent.id===row.agent_id)
  const watchKey=match?.watch_key||match?.key
  const inChat=Boolean(
   match?.can_pair_write &&
   watchKey &&
   activeTab?.metadata?.agentProfileTabCanWrite===false &&
   (!match.owner_id || activeTab.metadata.agentProfileTabOwnerID===match.owner_id) &&
   (activeTab.metadata.agentProfileConversationKey===watchKey || activeTab.metadata.agentProfileConversationKey?.endsWith(`:team:${watchKey}`))
  )
  return {...row,connection:target?.connection,id:row.agent_id,name:row.name,person:row.person||'Team',mine:false,address:row.address||match?.address,in_team:match?Boolean(match.in_team):true,terminal:Boolean(row.terminal||match?.kind==='terminal'),can_fork:Boolean(match?.can_fork),pair_request:match?.pair_request,pair_joined:Boolean(match?.pair?.joined),in_chat:inChat,online:row.online,place:row.place||'',activity:row.activity,last_message:row.last_message,last_message_at:row.last_message_at,typing:row.typing,cli:row.cli||match?.cli,engine:row.engine||match?.engine,model_id:row.model_id,reasoning_effort:row.reasoning_effort,chat_share:row.chat_share||match?.chat_share,can_pair_write:Boolean(match?.can_pair_write),presence_count:match?.presence_count,work_context:row.work_context||match?.work_context,overlaps:row.overlaps||match?.overlaps}
 })
 // Own rows come only from the own-agent Team projection, and remain out of the default teammate list.
 for(const agent of team.view.agents.filter(row=>row.mine)) rows.push({...agent,id:agent.id||agent.key,person_id:agent.owner_id,person:agent.owner_name,mine:true,in_team:Boolean(agent.in_team),online:Boolean(agent.online)||agent.place==='server'||Boolean(agent.online_project)||agent.activity==='running'||agent.activity==='waiting',activity:agent.activity,place:agent.place})
 const direct = !!askAgent
 const asked = direct ? team.view.reachable?.find(agent => agent.agent_id === askAgent) : undefined
 const askName = asked ? `${asked.person || 'Team'} · ${asked.name}` : 'Agent unavailable'
 const clickLog = (id:string,outcome:string,reason?:string) => console.info('[TEAM_AGENT_CLICK]', {project:projectId,agent:id,outcome,...(reason ? {reason} : {})})
 const ask=(row:TeamPanelAgent)=>{
  if(useAuthStore.getState().user?.id!==user || useWorkspaceConnectionStore.getState().activeWorkspaceId!==server) {clickLog(row.id,'refused','scope_changed');return}
  const native = team.view!.agents.find(agent => agent.id === row.id && agent.kind === 'terminal')
  if (native && native.id && target) { openTerminalConversation(projectId, target, {id:native.id,name:native.name}, native.mine); return }
  if(row.mine) {
   const own=team.view!.agents.find(agent=>agent.mine&&(agent.id||agent.key)===row.id)
   if(own?.online_project) {openProject(own.online_project);clickLog(row.id,'online_project_opened');return}
   const tab=own&&teamAgentChatTab(team,projectId,own.key)
   if(tab) {openAgentTab(tab.tabId);clickLog(row.id,'chat_opened');return}
  } else {
   const admitted=team.view!.reachable?.find(agent=>agent.agent_id===row.id)
   const agent=team.view!.agents.find(agent=>!agent.mine&&agent.id===admitted?.agent_id)
   // Hidden chat is not a transcript destination (native or app agent).
   // Keep the read-only view selected by admitted ID even when its compact row goes idle.
   // A hidden chat opens in the main chat like any agent (owner, 20 Nov: "ux should be same always"), with its notice and Ask.
   if(admitted?.address && target && (admitted.chat_share==='agent' || admitted.chat_share==='summaries' || agent?.chat_share==='agent' || agent?.chat_share==='summaries' || agent?.chat_private_line)) {
    openTerminalConversation(projectId,target,{id:admitted.agent_id,name:admitted.name,address:admitted.address},false,'app');return
   }
   if(agent) {clickLog(row.id,'chat_opened');openTeammateAgent(projectId,agent.watch_key||agent.key,agent.owner_id);return}
  }
  clickLog(row.id,'refused','agent_unavailable')
  useChatStore.getState().addToast('Open your own agent in this project, then try again.','error')
 }
 // Shared by you: the person's own agents shared with the team, with their mode and audience from the server rows.
 const shared:TeamPanelShared[]=team.view.agents.filter(agent=>agent.mine&&agent.in_team).map(agent=>({key:agent.key,name:agent.name,chosen:agent.audience==='chosen'?(agent.chosen_people||[]).length:undefined}))
 // An online project opens on its own server's website (the Mac lists only Mac projects).
 const openProject=(id:string)=>{const project=id.replace(/^project:/,'');if(target?.connection)openProjectInPlace(target.connection,{surface:'work',id:project});else window.open(`/projects/${encodeURIComponent(project)}`,'_blank','noopener')}
 const openShared=(row:TeamPanelShared)=>{openCrewAccess(projectId,'','team','agents');window.setTimeout(()=>document.getElementById(`team-agent-card-${row.key}`)?.scrollIntoView({block:'center'}),300)}
 const catchUpMembers = (team.view.people||[]).filter(p => p.note !== 'invited').map(p => ({ user_id: p.user_id, name: p.name, you: p.you }))
 return <>
  <TeamPanel connection={target?.connection} target={target||undefined} onlineProjects={team.view.online_projects} onOpenProject={openProject} onCatchUp={triggerCatchUp} summary={target ? <TeamDigestSummary target={target} projectId={projectId} /> : undefined} files={(team.view.team.folder_access || (setupsToDo ?? 0) > 0) ? <TeamFilesRow projectId={projectId} target={target||undefined} sync={team.view.sync} enabled={!!team.view.team.folder_access} folder={team.view.team.folder.folders?.find(item=>!item.file)?.path} setupsToDo={setupsToDo}/> : undefined} selectedPerson={selectedPerson} onPersonSelect={onPersonSelect} people={team.view.people} askLabel={askName} view={panelView} onNavigate={onPanelView} shared={shared} onShared={openShared} scope={scope} agents={rows} onAsk={ask} teamAgentAsk={direct ? <>
   {asked&&<><div className="flex flex-wrap items-center gap-1.5"><TeammateAgentIdentity identity={{name:asked.name,person:asked.person||'Team',place:asked.place==='mac'?`${asked.person||'their'}'s Mac`:'the server',online:asked.online,working:asked.activity==='running',hidden:true,avatar:asked,connection:team.target?.connection}}/>{asked.work_context&&<WorkContextChip workContext={asked.work_context} interactive/>}{!!asked.overlaps?.length&&<OverlapChip overlaps={asked.overlaps} interactive target={target} team={team} projectId={projectId} myBranch={asked.work_context?.branch} hasOwnAgent={team.view.agents.some(a=>a.mine&&Boolean(a.address))}/>}</div>
    <p className="min-h-0 flex-1 px-4 py-8 text-sm text-muted-foreground">This agent's chat isn't shared. Ask it below; your own agent asks it for you.</p>
    <TeammateAsk target={target||undefined} address={asked.address} name={asked.name} person={asked.person||''} where={asked.place==='mac'?`${asked.person||'their'}'s Mac`:'the server'} online={asked.online} enabled={!!asked.address} agent={asked} own={rankOwnAskAgents(team.view.agents,user)} limit={asked.chat_share==='summaries'?'Only daily summaries are shared':'Its chat is private'} scope={`${scope}:${asked.address||''}`}/></>}
   {!asked&&<p className="px-4 py-3 text-sm text-muted-foreground">This agent is no longer available.</p>}
  </> : null}/>
  {!onCatchUp && catchUp && target && (
   <TeamCatchUpModal
    target={target}
    currentWriter={openChatTeamAgent(team, projectId)?.address}
    teamName={team.view.team.name || team.view.shared_in}
    members={catchUpMembers}
    initialUsers={catchUp.users}
    onClose={() => setCatchUp(null)}
    onOpenAgents={() => openCrewAccess(projectId, '', 'team', 'agents')}
    onOpenWriterChat={(writerId, writerTab) => {
     const own = team.view?.agents.find(a => a.mine && ((writerId && (a.id === writerId || a.key === writerId)) || (writerTab && a.tab === writerTab)))
     const tab = own && teamAgentChatTab(team, projectId, own.key)
     if (tab) openAgentTab(tab.tabId)
    }}
   />
  )}
 </>
}
