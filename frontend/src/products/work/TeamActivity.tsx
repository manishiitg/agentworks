import { useEffect, useRef, useState } from 'react'
import { useLiveRefetch } from '../../hooks/useLiveRefetch'
import { useAuthStore } from '../../stores/useAuthStore'
import { useWorkspaceConnectionStore } from '../../stores/useWorkspaceConnectionStore'
import { teamFailure, teamRequest, type TeamTarget } from './teamApi'
import { type TaskFile, type TaskFileContent } from './TaskAttachments'

// The Team's Needs-you cards. The Team page's Activity tab was removed (owner, 29 Nov, #4730: "not useful at all");
// the same Team read still carries the cards, so the side panel and the Team monitor keep them.
/** A Needs-you card (#2853): an agent asks one person, who answers with one of its buttons. The server decides who may answer (for_me). */
export type TeamNeed = { id:string; line:string; message?:string; link?:string; links?:string[]; files?:TaskFile[]; task?:string; task_title?:string; for:string; for_me:boolean; buttons:string[]; agent:string; person:string; mine?:boolean; at:string }
export type TeamNeedAnswer = { note?:string; choose_agent?:{id:string;name:string;online:boolean}[] }
type ActivityView = {needs?:TeamNeed[];refresh_after_ms?:number}

// The last read per account, server and Team: the side panel shows its cards at once and refreshes behind them (#2965 speed).
const activityCache=new Map<string,ActivityView>()
const remember=(key:string,value:ActivityView)=>{activityCache.delete(key);activityCache.set(key,value);if(activityCache.size>30)activityCache.delete(activityCache.keys().next().value as string)}

/** The Team's Needs-you cards, refreshed on crew_panel notices. */
export function useTeamActivity(target: TeamTarget | undefined, projectId: string, enabled = true) {
  const user = useAuthStore(state => state.user?.id)
  const server = useWorkspaceConnectionStore(state => state.activeWorkspaceId)
  const scope = JSON.stringify([user, server, target?.connection, target?.project, projectId])
  const [loadedScope, setLoadedScope] = useState('')
  const [view, setView] = useState<ActivityView>()
  const [error, setError] = useState('')
  const loadRef = useRef<() => void>(() => {})
  useEffect(() => {
    if (!target || !enabled) return
    let active = true, request = 0
    let boundary: ReturnType<typeof setTimeout> | undefined
    setView(activityCache.get(scope)); setError(''); setLoadedScope(scope)
    const load = () => {
      clearTimeout(boundary)
      const sequence = ++request
      void teamRequest<ActivityView>(target, '/activity')
        .then(data => {
          if (!active || sequence !== request) return
          remember(scope, data)
          setView(data); setError('')
          if (data.refresh_after_ms && data.refresh_after_ms > 0) boundary = setTimeout(load, data.refresh_after_ms)
        })
        .catch(reason => { if (active && sequence === request) { activityCache.delete(scope); setView(undefined); setError(teamFailure(reason).message) } })
    }
    loadRef.current = load
    load()
    window.addEventListener('agentworks:team-updated', load)
    return () => { active = false; clearTimeout(boundary); loadRef.current = () => {}; window.removeEventListener('agentworks:team-updated', load) }
  }, [target?.project, target?.connection, projectId, scope, enabled])
  useLiveRefetch(()=>loadRef.current(),{kinds:['crew_panel'],project:projectId,scopeKey:scope,enabled:enabled&&!!target,fallbackMs:15000,safetyMs:60000,minIntervalMs:3000})
  // One click is the person's answer; the server sends it on and the card leaves on the next read.
  const answer=async(need:string,button:string,helper?:string,comment?:string)=>{
    if(!target)throw new Error('The Team is unavailable.')
    const out=await teamRequest<TeamNeedAnswer>(target,'/work','POST',{op:'work_answer',need,button,...(helper?{helper}:{}),...(comment?{comment}:{})})
    if(!out.choose_agent)loadRef.current()
    return out
  }
  // A card's file opens through its task: the card is the request, so the same check applies.
  const openFile=(need:string,file:TaskFile)=>{if(!target)return Promise.reject(new Error('The Team is unavailable.'));return teamRequest<TaskFileContent>(target,`/activity?task=${encodeURIComponent(need)}&file=${encodeURIComponent(file.id)}`)}
  return { answer, openFile, view: loadedScope === scope ? view : undefined, error: loadedScope === scope ? error : '', reload: () => loadRef.current() }
}
