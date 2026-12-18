import { useCallback } from 'react'
import { isOnlineProjectBuilderRead, teamRoster, teamRowAction } from './teamRoster'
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
import { useCrewAgentsStore } from '../../components/chat/AgentCard'
import { SharedWithTeamRow } from './SharedWithTeamRow'
import { isUnifiedShareEnabled, launchDirectAskAgent, pairExpiresAtFor, resolveSharedPinScope, teammateAccessLevel, type PinnedAskAgent } from './sharedAgentPins'
import { teamPanelAgentToPinned } from './TeamRoutes'

export function CrewTeamPanel({ scope, projectId, team, selectedPerson, onPersonSelect, collapsed=false, onCatchUp, setupsToDo, list, sectionDisplay }: {list?:PeopleListSlot;collapsed?:boolean;selectedPerson?:string;onPersonSelect?:(id?:string)=>void;onCatchUp?:((users?:string[])=>void)|null;setupsToDo?:number;scope:string; projectId:string; team:TeamTabState; sectionDisplay?:TeamPanelSectionDisplay}) {
 const triggerCatchUp = onCatchUp && hasTeamPanel(team.view) ? onCatchUp : undefined
 const user = useAuthStore(state => state.user?.id)
 const crew = useCrewAgentsStore(useShallow(state => ({
  projectId: state.projectId,
  agents: state.agents,
  closed: state.closed,
 })))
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
 const coOwnerReadIds = team.view?.co_owner_read_ids
 const keepPin = useCallback((pin: PinnedAskAgent) => {
  if (!pin.coOwnerRead) return false
  const admitted = Boolean(pin.ownerId && coOwnerReadIds?.includes(pin.ownerId))
  return admitted && crew.projectId !== projectId
 }, [coOwnerReadIds, crew.projectId, projectId])
 if(collapsed)return null
 if(team.error) return <p role="alert" className="px-1 text-[11px] text-muted-foreground">Could not load this Team. Try again.</p>
 if(!enabled || !team.view) return null
 const roster=teamRoster(team.view)
 const unifiedShare = isUnifiedShareEnabled(team.view)
 const seenIds = new Set<string>()
 const seenWatchKeys = new Set<string>()
 const trackRow = (row: TeamPanelAgent) => {
  if (row.id) seenIds.add(row.id)
  if (row.watch_key) seenWatchKeys.add(row.watch_key)
 }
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
  const coOwnerRead = isOnlineProjectBuilderRead({
   view: team.view,
   projectId,
   key: watchKey,
   ownerId: match?.owner_id || row.person_id,
   place: row.place || match?.place,
   onlineProject: match?.online_project || row.online_project,
  })
  const built: TeamPanelAgent = {...row,projectTab:row.project_tab,connection:target?.connection,id:row.agent_id,watch_key:watchKey,name:row.name,person:row.person||'Team',mine:false,address:row.address||match?.address,in_team:match?Boolean(match.in_team):true,can_message:match ? match.can_message : undefined,chat_private_line:match?.chat_private_line,chat_invited:match?.chat_invited,co_owner_read:coOwnerRead||undefined,audience:match?.audience,shared:Boolean(match?.shared),org_shared:Boolean(match?.org_shared),access:match?.access,terminal:Boolean(row.terminal||match?.kind==='terminal'),can_fork:Boolean(match?.can_fork),pair_active:Boolean(match?.pair?.active),pair_joined:Boolean(match?.pair?.joined),pair_expires_at:pairExpiresAtFor(match),in_chat:inChat,online:row.online,place:row.place||'',machine_name:row.machine_name||match?.machine_name,machine_kind:row.machine_kind||match?.machine_kind,activity:row.activity,last_message:row.last_message,last_message_at:row.last_message_at,typing:row.typing,cli:row.cli||match?.cli,engine:row.engine||match?.engine,model_id:row.model_id,reasoning_effort:row.reasoning_effort,can_pair_write:Boolean(match?.can_pair_write),presence_count:match?.presence_count,work_context:row.work_context||match?.work_context,overlaps:row.overlaps||match?.overlaps,purpose:row.purpose||match?.purpose,examples:row.examples||match?.examples,questions_only:Boolean(match?.questions_only),features:match?.features,responsibilities:match?.responsibilities,when_others_ask:match?.when_others_ask,watching:match?.watching}
  trackRow(built)
  return built
 })
 // Pair-only chats need not be reachable as specialists.
 for (const peer of roster.paired) {
   const id = peer.id || peer.key
   const watchKey = peer.watch_key || peer.key
   if (seenIds.has(id) || (watchKey && seenWatchKeys.has(watchKey))) continue
   const coOwnerRead = isOnlineProjectBuilderRead({
    view: team.view,
    projectId,
    key: watchKey,
    ownerId: peer.owner_id,
    place: peer.place,
    onlineProject: peer.online_project,
   })
   const built: TeamPanelAgent = {...peer, id, watch_key: watchKey, person_id: peer.owner_id, person: peer.owner_name,
     pair_expires_at: pairExpiresAtFor(peer),
     co_owner_read: coOwnerRead || undefined,
     chat_readable: true, mine: false, online: !!peer.online, place: peer.place || ''}
   trackRow(built)
   rows.push(built)
 }
 // Under unifiedShare (#9006), include every accessible teammate agent from team.view.agents once
 // (e.g., named AskPeople grants or non-builder full-chat rows missing from reachable) plus
 // inherited online project Co-owner readable chats strictly gated by isOnlineProjectBuilderRead.
 if (unifiedShare) {
  for (const peer of team.view.agents || []) {
   if (peer.mine) continue
   const id = peer.id || peer.key
   const watchKey = peer.watch_key || peer.key
   if (!id || seenIds.has(id) || (watchKey && seenWatchKeys.has(watchKey))) continue
   if (roster.reachable.get(id)?.worker) continue
   const coOwnerRead = isOnlineProjectBuilderRead({
    view: team.view,
    projectId,
    key: watchKey,
    ownerId: peer.owner_id,
    place: peer.place,
    onlineProject: peer.online_project,
   })
   const candidate: TeamPanelAgent = {
    ...peer,
    id,
    watch_key: watchKey,
    person_id: peer.owner_id,
    person: peer.owner_name || 'Teammate',
    pair_expires_at: pairExpiresAtFor(peer),
    co_owner_read: coOwnerRead || undefined,
    chat_readable: Boolean(peer.chat_invited || peer.can_pair_write || coOwnerRead),
    terminal: peer.kind === 'terminal',
    mine: false,
    online: !!peer.online,
    place: peer.place || '',
   }
   if (!teammateAccessLevel(candidate)) continue
   trackRow(candidate)
   rows.push(candidate)
  }
  if (crew.projectId === projectId) {
   const addInherited = (item: { key?: string; name: string; ownerId?: string; owner?: string; place?: string; coOwnerRead?: boolean; purpose?: string; onOpen?: () => void }) => {
    if (!item.ownerId || !item.key) return
    if (!isOnlineProjectBuilderRead({ view: team.view, projectId, key: item.key, ownerId: item.ownerId, place: item.place, rowCoOwnerRead: item.coOwnerRead })) return
    const existing = rows.find(r => !r.mine && (r.watch_key === item.key || r.id === item.key))
    if (existing) {
     existing.co_owner_read = true
     return
    }
    const person = team.view?.people?.find(p => p.user_id === item.ownerId)
    const built: TeamPanelAgent = {
     id: item.key,
     watch_key: item.key,
     name: item.name,
     person_id: item.ownerId,
     person: person?.name || item.owner || 'Teammate',
     avatar_url: person?.avatar_url,
     avatar_color: person?.avatar_color,
     avatar_icon: person?.avatar_icon,
     connection: target?.connection,
     mine: false,
     online: true,
     place: item.place || 'server',
     chat_readable: true,
     co_owner_read: true,
     can_message: false,
     purpose: item.purpose || '',
     onOpen: item.onOpen,
    }
    trackRow(built)
    rows.push(built)
   }
   for (const a of crew.agents || []) addInherited({ ...a, purpose: a.info?.purpose })
   for (const c of crew.closed || []) addInherited({ ...c, onOpen: () => { void c.open() } })
  }
 }
 const viewerId = team.view.people?.find(p => p.you)?.user_id || user || ''
 const pinScope = resolveSharedPinScope({ viewer: viewerId, server: target.connection || server || 'local', project: projectId, machine: target.sshConnection, folder: target.folderId })
 const hasNoOwnChats = roster.own.length === 0
 // Own rows come only from the own-agent Team projection, and remain out of the default teammate list.
 for(const agent of roster.own) rows.push({...agent,id:agent.id||agent.key,watch_key:agent.watch_key||agent.key,person_id:agent.owner_id,person:agent.owner_name,mine:true,in_team:Boolean(agent.in_team),online:Boolean(agent.online)||Boolean(agent.online_project)||agent.activity==='running'||agent.activity==='waiting',activity:agent.activity,place:agent.place})
 const clickLog = (id:string,outcome:string,reason?:string) => console.info('[TEAM_AGENT_CLICK]', {project:projectId,agent:id,outcome,...(reason ? {reason} : {})})
 const ask=(row:TeamPanelAgent)=>{
  if(useAuthStore.getState().user?.id!==user || useWorkspaceConnectionStore.getState().activeWorkspaceId!==server) {clickLog(row.id,'refused','scope_changed');return}
  if(row.projectTab && target) {openTerminalConversation(projectId,target,{id:row.projectTab,name:row.name},false,'project');return}
  const entry=roster.byId.get(row.id)
  if (unifiedShare && !row.mine) {
   const access = teammateAccessLevel(row)
   if (access === 'ask') {
    if (row.address && target) {
     clickLog(row.id,'direct_ask_opened')
     launchDirectAskAgent(projectId, target, teamPanelAgentToPinned(row, projectId, target.connection, Date.now(), pinScope.folder))
     return
    }
   } else if (access === 'view' || access === 'collaborate') {
    if ((entry?.kind === 'terminal' || row.terminal) && (entry?.id || row.id) && target) {
     openTerminalConversation(projectId, target, { id: entry?.id || row.id, name: entry?.name || row.name }, false)
     return
    }
    if (row.onOpen) { clickLog(row.id,'chat_opened'); row.onOpen(); return }
    if (row.co_owner_read && (row.watch_key || row.id) && row.person_id) {
     clickLog(row.id,'chat_opened')
     openTeammateAgent(projectId, row.watch_key || row.id, row.person_id)
     return
    }
   }
  }
  // A teammate's agent whose chat you can't read (not paired with you) is never opened: the click drafts an ask in your
  // own agent instead (owner, 15 Dec 12:28). The server decides readability (chat_invited / chat_private_line).
  if(teamRowAction(row)==='Ask') {
   if(unifiedShare && row.address && target) {
    clickLog(row.id,'direct_ask_opened')
    launchDirectAskAgent(projectId, target, teamPanelAgentToPinned(row, projectId, target.connection, Date.now(), pinScope.folder))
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
   const admitted=roster.reachable.has(row.id) || (!!entry && (roster.paired.includes(entry) || (unifiedShare && teammateAccessLevel(entry) !== null && teammateAccessLevel(entry) !== 'ask')))
   const agent=admitted&&!entry?.mine?entry:undefined
   if(agent) {clickLog(row.id,'chat_opened');openTeammateAgent(projectId,agent.watch_key||agent.key,agent.owner_id);return}
  }
  clickLog(row.id,'refused','agent_unavailable')
  useChatStore.getState().addToast('Open your own agent in this project, then try again.','error')
 }
 const openProject=(id:string)=>{const project=id.replace(/^project:/,'');if(target?.connection)openProjectInPlace(target.connection,{surface:'work',id:project},'team_panel');else window.open(`/projects/${encodeURIComponent(project)}`,'_blank','noopener')}
 const current=activeTabMeta.hasActiveTab ? openChatTeamAgent(team,projectId) : undefined
 const sharedRow = team.view.online_agents_v1 && team.view.panel_kind !== 'mac_team' ? <SharedWithTeamRow teamName={team.view.team.name} agents={team.view.shared_with_team || []} onAsk={agent => { if (target) launchDirectAskAgent(projectId, { project: agent.project_id, connection: target.connection }, { id: agent.id, address: agent.address, name: agent.name, purpose: agent.purpose, projectId: agent.project_id, projectName: agent.project_name, connection: target.connection, source: 'org' }) }} /> : null
 return <>{sharedRow}<TeamPanel viewerScope={JSON.stringify([server,user,target?.connection,target?.project])} overlaps={current?.overlaps} connection={target?.connection} target={target||undefined} teamName={team.view.team.name} onlineProjects={team.view.online_projects} onOpenProject={openProject} onCatchUp={triggerCatchUp} files={team.view.panel_kind!=='online_team' && (team.view.team.folder_access || (setupsToDo ?? 0) > 0) ? <TeamFilesRow projectId={projectId} target={target||undefined} sync={team.view.sync} enabled={!!team.view.team.folder_access} folder={team.view.team.folder.folders?.find(item=>!item.file)?.path} setupsToDo={setupsToDo}/> : undefined} panelKind={team.view.panel_kind} selectedPerson={selectedPerson} onPersonSelect={onPersonSelect} people={team.view.people} scope={scope} agents={rows} onAsk={ask} list={list} sectionDisplay={sectionDisplay} unifiedShare={unifiedShare} pinScope={pinScope} projectId={projectId} hasNoOwnChats={hasNoOwnChats} keepPin={keepPin}/></>
}
