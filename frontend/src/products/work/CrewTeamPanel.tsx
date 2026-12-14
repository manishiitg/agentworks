import { useState } from 'react'
import { useShallow } from 'zustand/react/shallow'
import { openOwnOnlineAgent } from './openOwnOnlineAgent'
import { openTerminalConversation } from './terminalConversationSelection'
import { TeamFilesRow } from './TeamFilesRow'
import { TeamPanel, type TeamPanelAgent, type TeamPanelView, type TeamPanelShared } from './TeamPanel'
import type { TeamTabState } from './teamApi'
import { openTeammateAgent } from './openTeammateAgent'
import { CatchUpSheet } from './CatchUpSheet'
import { teamCanReadChat } from './catchUpDraft'
import { openChatTeamAgent, teamAgentChatTab } from './AgentSharingRow'
import { openAgentTab } from '../../utils/openAgentTab'
import { openCrewAccess } from './MacSharedAgents'
import { openProjectInPlace } from '../../utils/openProjectInPlace'
import { useChatStore } from '../../stores/useChatStore'
import { useAuthStore } from '../../stores/useAuthStore'
import { useWorkspaceConnectionStore } from '../../stores/useWorkspaceConnectionStore'

export function CrewTeamPanel({ inline=false, scope, projectId, team, panelView='live', onPanelView, selectedPerson, onPersonSelect, collapsed=false, onCatchUp, setupsToDo }: {inline?:boolean;collapsed?:boolean;selectedPerson?:string;onPersonSelect?:(id?:string)=>void;onCatchUp?:(users?:string[])=>void;setupsToDo?:number;scope:string; projectId:string; team:TeamTabState; panelView?:TeamPanelView; onPanelView:(view:TeamPanelView,agent?:string)=>void}) {
 const [catchUp, setCatchUp] = useState<{ users?: string[] } | null>(null)
 const triggerCatchUp = team.view?.team.on ? onCatchUp ?? ((users?: string[]) => setCatchUp({ users })) : undefined
 const user = useAuthStore(state => state.user?.id)
 // Subscribe only to the static tab metadata fields used below so draft typing,
 // streaming toggles, and unread counters never re-render the Team panel (#7901).
 const activeTabMeta = useChatStore(useShallow(state => {
  const tab = state.activeTabId ? state.chatTabs[state.activeTabId] : undefined
  return {
   hasActiveTab: Boolean(tab),
   projectId: tab?.metadata?.agentProfileProjectId,
   isViewOnly: tab?.metadata?.isViewOnly === true,
   canWrite: tab?.metadata?.agentProfileTabCanWrite,
   ownerId: tab?.metadata?.agentProfileTabOwnerID,
   conversationKey: tab?.metadata?.agentProfileConversationKey,
   isDefaultAgent: tab?.metadata?.agentProfileIsDefaultAgent === true,
  }
 }))
 const server = useWorkspaceConnectionStore(state => state.activeWorkspaceId)
 const target = team.target
 const enabled = !!target && Boolean(team.view?.panel_kind==='online_team' || team.view?.team.on || team.view?.shared_in) && !team.error
 if(collapsed)return null
 if(team.error) return <p role="alert" className="px-1 text-[11px] text-muted-foreground">Could not load this Team. Try again.</p>
 if(!enabled || !team.view) return null
 const rows:TeamPanelAgent[]=(team.view.reachable||[]).map(row=>{
  const match=team.view!.agents.find(agent=>agent.id===row.agent_id)
  const watchKey=match?.watch_key||match?.key
  const inChat=Boolean(
   match?.can_pair_write &&
   watchKey &&
   activeTabMeta.canWrite===false &&
   (!match.owner_id || activeTabMeta.ownerId===match.owner_id) &&
   (activeTabMeta.conversationKey===watchKey || activeTabMeta.conversationKey?.endsWith(`:team:${watchKey}`))
  )
  return {...row,connection:target?.connection,id:row.agent_id,name:row.name,person:row.person||'Team',mine:false,address:row.address||match?.address,in_team:match?Boolean(match.in_team):true,terminal:Boolean(row.terminal||match?.kind==='terminal'),can_fork:Boolean(match?.can_fork),pair_request:match?.pair_request,pair_joined:Boolean(match?.pair?.joined),in_chat:inChat,online:row.online,place:row.place||'',activity:row.activity,last_message:row.last_message,last_message_at:row.last_message_at,typing:row.typing,cli:row.cli||match?.cli,engine:row.engine||match?.engine,model_id:row.model_id,reasoning_effort:row.reasoning_effort,can_pair_write:Boolean(match?.can_pair_write),presence_count:match?.presence_count,work_context:row.work_context||match?.work_context,overlaps:row.overlaps||match?.overlaps,purpose:row.purpose||match?.purpose,examples:row.examples||match?.examples,features:match?.features,responsibilities:match?.responsibilities,when_others_ask:match?.when_others_ask}
 })
 // Own rows come only from the own-agent Team projection, and remain out of the default teammate list.
 for(const agent of team.view.agents.filter(row=>row.mine)) rows.push({...agent,id:agent.id||agent.key,person_id:agent.owner_id,person:agent.owner_name,mine:true,in_team:Boolean(agent.in_team),online:Boolean(agent.online)||Boolean(agent.online_project)||agent.activity==='running'||agent.activity==='waiting',activity:agent.activity,place:agent.place})
 const clickLog = (id:string,outcome:string,reason?:string) => console.info('[TEAM_AGENT_CLICK]', {project:projectId,agent:id,outcome,...(reason ? {reason} : {})})
 for(const person of team.view.people ?? []) {
  for(const [tab,title] of Object.entries(person.project_agents ?? {})) {
   rows.push({id:'project:'+tab,projectTab:tab,name:title,person_id:person.user_id,person:person.name,mine:false,in_team:true,online:true,place:'server'})
  }
 }
 const ask=(row:TeamPanelAgent)=>{
  if(useAuthStore.getState().user?.id!==user || useWorkspaceConnectionStore.getState().activeWorkspaceId!==server) {clickLog(row.id,'refused','scope_changed');return}
  if(row.projectTab && target) {openTerminalConversation(projectId,target,{id:row.projectTab,name:row.name},false,'project');return}
  const native = team.view!.agents.find(agent => agent.id === row.id && agent.kind === 'terminal')
  if (native && native.id && target) { openTerminalConversation(projectId, target, {id:native.id,name:native.name}, native.mine); return }
  if(row.mine) {
   const own=team.view!.agents.find(agent=>agent.mine&&(agent.id||agent.key)===row.id)
   // Your own online agent opens its real chat here; its online project only when this Mac has no tab for it yet.
   if(own?.online_project) {if(!openOwnOnlineAgent(own.online_project,own.watch_key,own.name)) {openProject(own.online_project);clickLog(row.id,'online_project_opened')};return}
   const tab=own&&teamAgentChatTab(team,projectId,own.key)
   if(tab) {openAgentTab(tab.tabId);clickLog(row.id,'chat_opened');return}
  } else {
   const admitted=team.view!.reachable?.find(agent=>agent.agent_id===row.id)
   const agent=team.view!.agents.find(agent=>!agent.mine&&agent.id===admitted?.agent_id)
   // A Private chat is not a transcript destination (native or app agent): it opens in the main chat like any agent
   // (owner, 20 Nov: "ux should be same always"), with its notice and Ask.
   if(!agent?.chat_invited && admitted?.address && target && agent?.chat_private_line) {
    openTerminalConversation(projectId,target,{id:admitted.agent_id,name:admitted.name,address:admitted.address},false,'app');return
   }
   if(agent) {clickLog(row.id,'chat_opened');openTeammateAgent(projectId,agent.watch_key||agent.key,agent.owner_id);return}
  }
  clickLog(row.id,'refused','agent_unavailable')
  useChatStore.getState().addToast('Open your own agent in this project, then try again.','error')
 }
 // Shared by you: the person's own agents shared with the team, with their mode and audience from the server rows.
 const shared:TeamPanelShared[]=team.view.agents.filter(agent=>agent.mine&&agent.in_team).map(agent=>({key:agent.key,name:agent.name}))
 // An online project opens on its own server's website (the Mac lists only Mac projects).
 const openProject=(id:string)=>{const project=id.replace(/^project:/,'');if(target?.connection)openProjectInPlace(target.connection,{surface:'work',id:project},'team_panel');else window.open(`/projects/${encodeURIComponent(project)}`,'_blank','noopener')}
 const openShared=(row:TeamPanelShared)=>{openCrewAccess(projectId,'','team','agents');window.setTimeout(()=>document.getElementById(`team-agent-card-${row.key}`)?.scrollIntoView({block:'center'}),300)}
 const current=activeTabMeta.hasActiveTab ? openChatTeamAgent(team,projectId) : undefined
 return <>
  <TeamPanel inline={inline} overlaps={current?.overlaps} connection={target?.connection} target={target||undefined} onlineProjects={team.view.online_projects} onOpenProject={openProject} onCatchUp={triggerCatchUp} files={team.view.panel_kind!=='online_team' && (team.view.team.folder_access || (setupsToDo ?? 0) > 0) ? <TeamFilesRow projectId={projectId} target={target||undefined} sync={team.view.sync} enabled={!!team.view.team.folder_access} folder={team.view.team.folder.folders?.find(item=>!item.file)?.path} setupsToDo={setupsToDo}/> : undefined} panelKind={team.view.panel_kind} selectedPerson={selectedPerson} onPersonSelect={onPersonSelect} people={team.view.people} view={panelView} onNavigate={onPanelView} shared={shared} onShared={openShared} scope={scope} agents={rows} onAsk={ask}/>
  {!onCatchUp && catchUp && <CatchUpSheet projectId={projectId} here={team.view.team.name || team.view.shared_in || 'This Team'} initialKind={catchUp.users?.length ? 'others' : 'me'} initialPeople={catchUp.users} onClose={() => setCatchUp(null)}
   teams={[{ name: team.view.team.name || team.view.shared_in || 'This Team', people: (team.view.people || []).filter(p => p.note !== 'invited') }]}
   isShared={tab => teamCanReadChat(team, tab)} sharedWith={team.view.team.name} />}
 </>
}
