import { teamRoster, teamRowAction } from './teamRoster'
import { hasTeamPanel } from './teamPanelKind'
import { useShallow } from 'zustand/react/shallow'
import { openOwnOnlineAgent } from './openOwnOnlineAgent'
import { openTerminalConversation } from './terminalConversationSelection'
import { TeamFilesRow } from './TeamFilesRow'
import { TeamPanel, type PeopleListSlot, type TeamPanelAgent, type TeamPanelSectionDisplay } from './TeamPanel'
import type { TeamTabState } from './teamApi'
import { openTeammateAgent } from './openTeammateAgent'
import { openChatTeamAgent, teamAgentChatTab } from './AgentSharingRow'
import { openAgentTab } from '../../utils/openAgentTab'
import { openProjectInPlace } from '../../utils/openProjectInPlace'
import { useChatStore } from '../../stores/useChatStore'
import { fillLastAgentDraft } from '../../utils/agentPurposeDraft'
import { useAuthStore } from '../../stores/useAuthStore'
import { useWorkspaceConnectionStore } from '../../stores/useWorkspaceConnectionStore'
import { isUnifiedShareEnabled, launchDirectAskAgent, pairExpiresAtFor, resolveSharedPinScope } from './sharedAgentPins'
import { teamPanelAgentToPinned } from './TeamRoutes'

export function CrewTeamPanel({ scope, projectId, team, selectedPerson, onPersonSelect, collapsed=false, onCatchUp, setupsToDo, list, sectionDisplay }: {list?:PeopleListSlot;collapsed?:boolean;selectedPerson?:string;onPersonSelect?:(id?:string)=>void;onCatchUp?:((users?:string[])=>void)|null;setupsToDo?:number;scope:string; projectId:string; team:TeamTabState; sectionDisplay?:TeamPanelSectionDisplay}) {
 const triggerCatchUp = onCatchUp && hasTeamPanel(team.view) ? onCatchUp : undefined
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
 const enabled = !!target && hasTeamPanel(team.view) && !team.error
 if(collapsed)return null
 if(team.error) return <p role="alert" className="px-1 text-[11px] text-muted-foreground">Could not load this Team. Try again.</p>
 if(!enabled || !team.view) return null
 const roster=teamRoster(team.view)
 const rows:TeamPanelAgent[]=Array.from(roster.reachable.values(),row=>{
  const match=roster.byId.get(row.agent_id)
  const watchKey=match?.watch_key||match?.key
  const inChat=Boolean(
   match?.can_pair_write &&
   watchKey &&
   activeTabMeta.canWrite===false &&
   (!match.owner_id || activeTabMeta.ownerId===match.owner_id) &&
   (activeTabMeta.conversationKey===watchKey || activeTabMeta.conversationKey?.endsWith(`:team:${watchKey}`))
  )
  return {...row,projectTab:row.project_tab,connection:target?.connection,id:row.agent_id,name:row.name,person:row.person||'Team',mine:false,address:row.address||match?.address,in_team:match?Boolean(match.in_team):true,can_message:Boolean(match?.can_message),chat_private_line:match?.chat_private_line,chat_invited:match?.chat_invited,audience:match?.audience,shared:Boolean(match?.shared),terminal:Boolean(row.terminal||match?.kind==='terminal'),can_fork:Boolean(match?.can_fork),pair_active:Boolean(match?.pair?.active),pair_joined:Boolean(match?.pair?.joined),pair_expires_at:pairExpiresAtFor(match),in_chat:inChat,online:row.online,place:row.place||'',activity:row.activity,last_message:row.last_message,last_message_at:row.last_message_at,typing:row.typing,cli:row.cli||match?.cli,engine:row.engine||match?.engine,model_id:row.model_id,reasoning_effort:row.reasoning_effort,can_pair_write:Boolean(match?.can_pair_write),presence_count:match?.presence_count,work_context:row.work_context||match?.work_context,overlaps:row.overlaps||match?.overlaps,purpose:row.purpose||match?.purpose,examples:row.examples||match?.examples,questions_only:Boolean(match?.questions_only),features:match?.features,responsibilities:match?.responsibilities,when_others_ask:match?.when_others_ask,watching:match?.watching}
 })
 // Pair-only chats need not be reachable as specialists.
 for (const peer of roster.paired) {
   const id = peer.id || peer.key
   if (!roster.reachable.has(id)) rows.push({...peer, id, person_id: peer.owner_id, person: peer.owner_name,
     pair_expires_at: pairExpiresAtFor(peer),
     chat_readable: true, mine: false, online: !!peer.online, place: peer.place || ''})
 }
 const unifiedShare = isUnifiedShareEnabled(team.view)
 const viewerId = team.view.people?.find(p => p.you)?.user_id || user || ''
 const pinScope = resolveSharedPinScope({ viewer: viewerId, server: target.connection || server || 'local', project: projectId })
 const hasNoOwnChats = roster.own.length === 0
 // Own rows come only from the own-agent Team projection, and remain out of the default teammate list.
 for(const agent of roster.own) rows.push({...agent,id:agent.id||agent.key,person_id:agent.owner_id,person:agent.owner_name,mine:true,in_team:Boolean(agent.in_team),online:Boolean(agent.online)||Boolean(agent.online_project)||agent.activity==='running'||agent.activity==='waiting',activity:agent.activity,place:agent.place})
 const clickLog = (id:string,outcome:string,reason?:string) => console.info('[TEAM_AGENT_CLICK]', {project:projectId,agent:id,outcome,...(reason ? {reason} : {})})
 const ask=(row:TeamPanelAgent)=>{
  if(useAuthStore.getState().user?.id!==user || useWorkspaceConnectionStore.getState().activeWorkspaceId!==server) {clickLog(row.id,'refused','scope_changed');return}
  if(row.projectTab && target) {openTerminalConversation(projectId,target,{id:row.projectTab,name:row.name},false,'project');return}
  // A teammate's agent whose chat you can't read (not paired with you) is never opened: the click drafts an ask in your
  // own agent instead (owner, 15 Dec 12:28). The server decides readability (chat_invited / chat_private_line).
  const entry=roster.byId.get(row.id)
  if(teamRowAction(row)==='Ask') {
   if(unifiedShare && row.address && target) {
    clickLog(row.id,'direct_ask_opened')
    launchDirectAskAgent(projectId, target, teamPanelAgentToPinned(row, projectId, target.connection))
    return
   }
   const prompt=`Ask ${row.person}’s ${row.name}: `
   if(fillLastAgentDraft(target?.localProject||target?.project||projectId,prompt)||fillLastAgentDraft('',prompt)) {clickLog(row.id,'ask_drafted','chat_private');return}
   clickLog(row.id,'refused','no_own_agent')
   useChatStore.getState().addToast('Open one of your own agents first.','info')
   return
  }
  const native = entry?.kind==='terminal'?entry:undefined
  if (native && native.id && target) { openTerminalConversation(projectId, target, {id:native.id,name:native.name}, native.mine); return }
  if(row.mine) {
   const own=entry?.mine?entry:undefined
   // Your own online agent opens its real chat here; its online project only when this Mac has no tab for it yet.
   if(own?.online_project) {if(!openOwnOnlineAgent(own.online_project,own.watch_key,own.name)) {openProject(own.online_project);clickLog(row.id,'online_project_opened')};return}
   const tab=own&&teamAgentChatTab(team,projectId,own.key)
   if(tab) {openAgentTab(tab.tabId);clickLog(row.id,'chat_opened');return}
  } else {
   const admitted=roster.reachable.has(row.id) || (!!entry && roster.paired.includes(entry))
   const agent=admitted&&!entry?.mine?entry:undefined
   if(agent) {clickLog(row.id,'chat_opened');openTeammateAgent(projectId,agent.watch_key||agent.key,agent.owner_id);return}
  }
  clickLog(row.id,'refused','agent_unavailable')
  useChatStore.getState().addToast('Open your own agent in this project, then try again.','error')
 }
 const openProject=(id:string)=>{const project=id.replace(/^project:/,'');if(target?.connection)openProjectInPlace(target.connection,{surface:'work',id:project},'team_panel');else window.open(`/projects/${encodeURIComponent(project)}`,'_blank','noopener')}
 const current=activeTabMeta.hasActiveTab ? openChatTeamAgent(team,projectId) : undefined
 return <TeamPanel viewerScope={JSON.stringify([server,user,target?.connection,target?.project])} overlaps={current?.overlaps} connection={target?.connection} target={target||undefined} teamName={team.view.team.name} onlineProjects={team.view.online_projects} onOpenProject={openProject} onCatchUp={triggerCatchUp} files={team.view.panel_kind!=='online_team' && (team.view.team.folder_access || (setupsToDo ?? 0) > 0) ? <TeamFilesRow projectId={projectId} target={target||undefined} sync={team.view.sync} enabled={!!team.view.team.folder_access} folder={team.view.team.folder.folders?.find(item=>!item.file)?.path} setupsToDo={setupsToDo}/> : undefined} panelKind={team.view.panel_kind} selectedPerson={selectedPerson} onPersonSelect={onPersonSelect} people={team.view.people} scope={scope} agents={rows} onAsk={ask} list={list} sectionDisplay={sectionDisplay} unifiedShare={unifiedShare} pinScope={pinScope} projectId={projectId} hasNoOwnChats={hasNoOwnChats}/>
}
