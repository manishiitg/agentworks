import { useEffect, useRef, useState } from 'react'
import { useLiveRefetch } from '../../hooks/useLiveRefetch'
import { useProjectRefusalStop } from '../../hooks/useProjectRefusalStop'
import { captureChatIdentity, isChatIdentityCurrent } from '../../utils/chatIdentity'
import { teamRequest, type TeamTarget } from './teamApi'
import type { TeamSetupList } from './TeamSetups'

// The composer, folded header and Setup sometimes mount together. Only
// the first subscriber reads and polls; hand off when it unmounts.
type Result = { data?: TeamSetupList; error: string }
const listeners = new Map<string, Map<(result: Result) => void, () => void>>()

/** The same bounded list/count read for the compact link and full Team tab. */
export function useTeamSetupsList(target:TeamTarget|undefined,projectId:string,enabled:boolean) {
 const scope=JSON.stringify([captureChatIdentity(),projectId,target?.project,target?.connection,target?.sshConnection,target?.localProject,target?.folderId])
 const [state,setState]=useState<{scope:string;data?:TeamSetupList;version:number;error:string}>()
 const refresh=useRef(()=>{})
 // A 403 (the person can't read this project's Team kit) stops the timer reads until the project's Team or access
 // changes; it was re-asked every 12-15 s before (team health 15 Dec).
 const {stopped,noteRefusal}=useProjectRefusalStop(projectId,()=>refresh.current(),'team_setups')
 const noteRef=useRef(noteRefusal)
 noteRef.current=noteRefusal
 useEffect(()=>{
  if(!target||!enabled)return
  const group = listeners.get(scope) ?? new Map<(result: Result) => void, () => void>()
  listeners.set(scope, group)
  const receive = (result: Result) => setState(old => ({ scope, ...result, version: (old?.version ?? 0) + 1 }))
  const identity = captureChatIdentity()
  let reading = false
  const read = async () => {
   if (reading || group.keys().next().value !== receive) return
   reading = true
   let result: Result
   try {
    result = { data: await teamRequest<TeamSetupList>(target, '/checklists'), error: '' }
   } catch (e) {
    noteRef.current(e)
    result = { error: 'Could not load the Team kit. Try again.' }
   } finally { reading = false }
   if (group.has(receive) && isChatIdentityCurrent(identity)) group.forEach((_, notify) => notify(result))
  }
  refresh.current = () => { void read() }
  window.addEventListener('agentworks:team-updated', read)
  group.set(receive, refresh.current)
  group.values().next().value?.()
  return () => {
   const first = group.keys().next().value === receive
   group.delete(receive)
   refresh.current = () => {}
   window.removeEventListener('agentworks:team-updated', read)
   if (!group.size) listeners.delete(scope)
   else if (first) group.values().next().value?.()
  }
 },[scope,enabled,target?.project,target?.connection])
 useLiveRefetch(()=>{ if(!stopped.current) refresh.current() },{kinds:['crew_panel'],project:projectId,scopeKey:scope,enabled:enabled&&!!target,fallbackMs:15000,safetyMs:60000,minIntervalMs:3000})
 return state?.scope===scope&&enabled?state:{data:undefined,version:0,error:''}
}
