import { openTerminalConversation, useShownTerminalConversation } from './terminalConversationSelection'
import { SharedChatComposer, type AskAgentRuntime } from './TeamAgentAsk'
import { followTranscriptLatest } from '../../components/useTranscriptScroll'
import { captureChatIdentity } from '../../utils/chatIdentity'
import ChatArea from '../../components/ChatArea'
import { ProjectMediaConnection } from '../../components/ui/ConversationImageRoot'
import { normalizeTranscriptChunkEvents } from '../../utils/transcriptChunkUpdates'
import { coalesceNativeHelperActivity } from '../../utils/nativeHelperActivity'
import { chatRuntimeActivity } from '../../utils/chatRuntimeActivity'
import type { PollingEvent } from '../../services/api-types'
import { agentApi } from '../../services/api'
import { useEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Users, X } from 'lucide-react'
import { AgentRowLine, agentRowThemeProps } from '../../components/workspace/SidebarAgentRowLine'
import { linkedAgentProjects, teamRequest, teamFailure, type TeamTarget, type PairQueuedMessage } from './teamApi'
import type { ProjectChatStatus } from './TerminalConversation'
import { isLocalDeployment } from '../productSurfaceConfig'

type Review = { title: string; people: string[]; project_apps: string[]; schedules: string[]; review_key: string }
type Activity = {type: string; timestamp?: string; data: Record<string, unknown>}
type Line = { activity?: Activity[]; role: string; text: string; sender?: string; mine?: boolean; at?: string; client_id?: string; delivery?: string }
type PendingLine = Line & { client_id: string; after: number }
type Transcript = AskAgentRuntime & { lines?: Line[]; purpose?: string; queue?: PairQueuedMessage[]; working: boolean; partial?: string; revision: string; cursor: number }

// Feed only the project's display projection into the normal chat renderer.
// Do not borrow the personal tab's session, controls, tools or event store.
function sharedEvents(lines: Line[]): PollingEvent[] {
  const events: PollingEvent[] = []
  for (const [index,row] of lines.entries()) {
    const id = row.client_id || 'shared:' + index
    const sender = row.mine ? (row.delivery ? 'You · ' + row.delivery : 'You') : row.sender || 'Project member'
    const type = row.role === 'user' ? 'user_message' : 'unified_completion'
    const data = row.role === 'user'
      ? {content:row.text, metadata:{source:'team_pair', sender_label:sender}}
      : {final_result:row.text}
    events.push({id, sequence:events.length + 1, type, timestamp:row.at, data:{type, data}})
    row.activity?.forEach((step, i) => {
      events.push({id:id + ':' + i, sequence:events.length + 1, type:step.type, timestamp:step.timestamp,
        data:{type:step.type, data:step.data}})
    })
  }
  return coalesceNativeHelperActivity(normalizeTranscriptChunkEvents(events))
}
type Selection = { tab: string; title: string; review?: boolean }
type ReportRows = (connection: string | undefined, project: string, tabs: string[]) => void
type Props = { reportRows?: ReportRows; project: string; connection?: string; source?: string; label?: string; parentProject?: string }

function errorText(error: unknown) {
  return error instanceof Error ? error.message : 'Could not open this agent. Try again.'
}

/** Use the linked server project, never the local Team ID, for list, read and send. */
export function LinkedProjectAgents({ project, reportRows }: {project: string; reportRows?: ReportRows}) {
  const [targets, setTargets] = useState<Awaited<ReturnType<typeof linkedAgentProjects>>>([])
  useEffect(() => {
    let generation = 0
    const refresh = async () => {
      const current = ++generation
      const next = await linkedAgentProjects(project, 'local').catch(() => [])
      if (current !== generation) return
      setTargets(next)
    }
    void refresh()
    window.addEventListener('focus', refresh)
    window.addEventListener('project-agents-changed', refresh)
    return () => {
      generation++
      window.removeEventListener('focus', refresh)
      window.removeEventListener('project-agents-changed', refresh)
    }
  }, [project])
  return <>{targets.map(({online, connection}) =>
    <ProjectAgents reportRows={reportRows} key={connection + ':' + online.project_id} project={online.project_id} connection={connection} label={online.name} parentProject={project} />
  )}</>
}

export function ProjectAgents({ project, connection, source, label, reportRows, parentProject = project }: Props) {
  const [agents, setAgents] = useState<Record<string, string>>({})
  const [mine, setMine] = useState<string[]>([])
  const [manage, setManage] = useState(false)
  const [open, setOpen] = useState<Selection>()
  const shown = useShownTerminalConversation(parentProject)
  const show = (tab:string, title:string) => {
    setOpen(undefined)
    openTerminalConversation(parentProject, {project,connection}, {id:tab,name:title}, false, 'project')
  }
  const local = !connection && isLocalDeployment()
  useEffect(() => {
    if (local) return
    let live = true
    let priorCount = -1
    const refresh = () => {
      teamRequest<{ agents: Record<string, string>; mine?: string[]; manage: boolean }>({ project, connection }, '/project-agents')
        .then(data => {
          if (!live) return
          setAgents(data.agents)
          setMine(data.mine ?? [])
          setManage(data.manage)
          const count = Object.keys(data.agents).length
          if (label && count !== priorCount) console.info('[PROJECT_AGENT] event=linked_list', {project, count})
          priorCount = count
        })
        .catch(() => {
          if (!live) return
          if (label && priorCount !== -2) console.info('[PROJECT_AGENT] event=linked_list', {project, reason: 'unavailable'})
          priorCount = -2
          setAgents({})
          setMine([])
          setManage(false)
        })
    }
    refresh()
    window.addEventListener('project-agents-changed', refresh)
    window.addEventListener('focus', refresh)
    return () => {
      live = false
      window.removeEventListener('project-agents-changed', refresh)
      window.removeEventListener('focus', refresh)
    }
  }, [project, connection, local, label])
  useEffect(() => {
    if (!reportRows || source || local) return
    reportRows(connection, project, Object.keys(agents))
    return () => reportRows(connection, project, [])
  }, [reportRows, source, local, connection, project, agents])
  // A project agent is a normal agent that runs on the server and is shared with the project (owner, 13 Dec).
  // Your own copy is already in your agent list (it opens your normal chat with its controls); list only the rest,
  // as ordinary agent rows. The header offers Share only for an agent that is not shared yet.
  const others = Object.entries(agents).filter(([tab]) => !mine.includes(tab))
  if (local || (source ? !manage || !!agents[source] : !others.length)) return null
  return <>
    {source ? <button className="flex items-center gap-1 rounded-md px-2 py-1 text-xs hover:bg-muted" onClick={() => setOpen({ tab: source, title: '', review: true })}>
      <Users size={14} />Share
    </button> : others.map(([tab,title]) => {
      const active = shown?.kind === 'project' && shown.target.project === project && shown.target.connection === connection && shown.agent.id === tab
      return <div key={tab} {...agentRowThemeProps(null, active)} className="group relative rounded-md">
        <AgentRowLine agentId={tab} name={title} place="server" placeLabel={label} inTeam={{on:true}} state={null} active={active} onClick={() => show(tab,title)} />
      </div>
    })}
    {open && createPortal(<ProjectAgentChat onShared={show} target={{project,connection}} selection={open} close={() => setOpen(undefined)} />, document.body)}
  </>
}

export function ProjectAgentChat({target,selection,close,onShared,onStatus}: {onStatus?:(status:ProjectChatStatus)=>void; target: TeamTarget; selection: Selection; close: () => void; onShared?: (tab:string,title:string)=>void}) {
  const {project,connection} = target
  const scrollKey = JSON.stringify(['project-chat', captureChatIdentity(), connection, project, selection.tab])
  const reviewing = !!selection.review
  const [review,setReview] = useState<Review>()
  const [lines,setLines] = useState<Line[]>()
  const [outgoing,setOutgoing] = useState<PendingLine[]>([])
  const [runtime,setRuntime] = useState<AskAgentRuntime>()
  const [purpose,setPurpose] = useState<string>()
  const [queue,setQueue] = useState<PairQueuedMessage[]>([])
  const events = useMemo(() => lines && sharedEvents([...lines, ...outgoing.filter(row=>row.delivery!=='Queued')]), [lines, outgoing])
  const clearChat = () => { setLines(undefined); setOutgoing([]); setRuntime(undefined); setQueue([]); setPurpose(undefined) }
  const [working,setWorking] = useState(false)
  const [partial,setPartial] = useState('')
  const [error,setError] = useState('')
  const [pending,setPending] = useState(false)
  const [retry,setRetry] = useState(0)
  const online = !!lines && !error
  useEffect(() => { onStatus?.({working,online,purpose}) }, [onStatus,working,online,purpose])
  const tab = encodeURIComponent(selection.tab)
  const path = (reviewing ? '/project-agent/review' : '/project-agents') + '?tab=' + tab
  useEffect(() => {
    let live = true
    let controller: AbortController | undefined
    let timer: number | undefined
    let since = ''
    const load = async () => {
      controller = new AbortController()
      const {signal} = controller
      const timeout = window.setTimeout(() => controller?.abort(), 20000)
      try {
        if (reviewing) {
          const next = await teamRequest<Review>({project,connection},path,'GET',undefined,false,signal)
          if (live) setReview(next)
          return
        }
        const data = await teamRequest<Transcript>({project,connection},path+since,'GET',undefined,false,signal)
        if (!live) return
        const queued = data.queue ?? []
        setQueue(queued)
        if (data.lines) {
          const receipts = new Set(data.lines.flatMap(row => row.mine && row.client_id ? [row.client_id] : []))
          setLines(data.lines)
          const snapshot = data.lines
          // Never merge transcript turns by text. A receipt replaces only this
          // sender's provisional copy. If only model history survived, retire
          // acknowledged previews at a newer idle snapshot, never on a stale
          // read or while another request is still being uploaded or queued.
          setOutgoing(current => current.length ? current.filter(row => {
            if (receipts.has(row.client_id) || queued.some(q=>q.id===row.client_id)) return false
            if (row.delivery === 'Sending…' || data.working || data.queue === null) return true
            return !snapshot.slice(row.after).some(line => line.role === 'user' && !line.at && !line.client_id && !line.mine && line.text === row.text)
          }) : current)
          console.info('[PROJECT_AGENT] event=transcript_received', {project, tab, lines:data.lines.length, receipts:receipts.size, working:data.working})
        }
        setRuntime({cli:data.cli,engine:data.engine,model_id:data.model_id,reasoning_effort:data.reasoning_effort})
        setPurpose(data.purpose)
        setWorking(Boolean(data.working))
        setPartial(data.partial || '')
        setError('')
        since = data.revision ? '&revision='+encodeURIComponent(data.revision)+'&after='+data.cursor : ''
        timer = window.setTimeout(load, since ? 350 : 4000)
      } catch (e) {
        if (!live) return
        const {status,code} = teamFailure(e)
        const transient = !status || status >= 500 || status === 408 || status === 429 || code === 'history_pending'
        setWorking(false)
        setPartial('')
        if (reviewing || !transient) {
          setReview(undefined)
          clearChat()
          setError(errorText(e))
          return
        }
        setError(code === 'history_pending' ? 'Waiting for the conversation…' : 'Reconnecting…')
        timer = window.setTimeout(load, 2500)
      } finally { window.clearTimeout(timeout) }
    }
    const resume = () => { if (!document.hidden) setRetry(n => n + 1) }
    if (!reviewing) {
      document.addEventListener('visibilitychange', resume)
      window.addEventListener('online', resume)
    }
    void load()
    return () => {
      live = false; controller?.abort(); window.clearTimeout(timer)
      document.removeEventListener('visibilitychange', resume)
      window.removeEventListener('online', resume)
    }
  }, [project,connection,path,reviewing,retry])
  // Keep uploads scoped to the signed-in sender. Reuse successful uploads on retry.
  const uploads = useRef(new WeakMap<File, string>())
  async function sendProject(text: string, files: File[], submission: string, mode: 'steer' | 'queue') {
    // Only this mounted project chat can own the optimistic row. A POST
    // acknowledges delivery, not a saved transcript or a completed answer.
    followTranscriptLatest(scrollKey)
    setOutgoing(old => [...old, {role:'user', mine:true, text:text || files.map(f => f.name).join(', '),
      client_id:submission, after:lines?.length || 0, delivery:'Sending…'}])
    try {
      const paths: string[] = []
      for (const file of files) {
        const saved = uploads.current.get(file) || (await agentApi.uploadCrewChatFile(file, project, connection)).filepath
        if (!saved) throw new Error('The file did not arrive. Attach it again.')
        uploads.current.set(file, saved)
        paths.push(saved)
      }
      const message = paths.length ? [text, '📁 Files in context: ' + paths.join(', ')].filter(Boolean).join('\n\n') : text
      const receipt = await teamRequest<{delivery_status?:string}>(target, path, 'POST', {message, submission_id:submission, delivery_mode:mode})
      const delivery = receipt?.delivery_status === 'queued_for_turn' ? 'Queued' : 'Sent'
      setOutgoing(old => old.map(row => row.client_id === submission ? {...row,delivery} : row))
      console.info('[PROJECT_AGENT] event=acknowledged', {project, tab, submission, mode, delivery})
    } catch (cause) {
      setOutgoing(old => old.filter(row => row.client_id !== submission))
      console.warn('[PROJECT_AGENT] event=send_failed', {project, tab, submission, reason:teamFailure(cause).code || 'send_failed'})
      if ([401,403,404].includes(teamFailure(cause).status || 0)) {
        clearChat(); setPartial(''); setWorking(false); setError(errorText(cause))
        setRetry(n => n + 1)
      }
      throw cause
    }
    setError('')
    setRetry(n => n + 1)
  }
  async function promote() {
    if (pending || !review) return
    setPending(true); setError('')
    try {
      await teamRequest(target,path,'POST',{review_key:review.review_key})
      window.dispatchEvent(new Event('project-agents-changed'))
      onShared?.(selection.tab, review.title)
    } catch(e) { setError(errorText(e)); setReview(undefined) }
    finally { setPending(false) }
  }
  const title = review?.title || selection.title
  const body = <>
      {reviewing ? review ? <>
        <p>Everyone with project access can read <strong>all previous messages</strong> in {title}, type in the same chat and use its shared memory. This includes people who join later.</p>
        <details><summary className="cursor-pointer font-medium">People with access · {review.people.length}</summary><p className="mt-2">{review.people.join(', ')}</p></details>
        <div><strong>Project accounts only</strong><p>{review.project_apps.join(', ') || 'No project apps'} · Company AI account. Personal logins aren’t shared.</p></div>
        <div><strong>Schedules</strong><p>{review.schedules.length ? review.schedules.join(', ') + ' · No second copy.' : 'No schedules'}</p></div>
        <p className="text-muted-foreground">Instructions and skills stay with this chat. Project owners and co-owners manage setup.</p>
      </> : !error && <p>Checking project access and setup…</p> : <>
        <div data-teammate-transcript className="flex min-h-0 flex-1 flex-col overflow-hidden">
          <ProjectMediaConnection.Provider value={connection ?? null}>
            <ChatArea compact tabId={null} sharedTranscript={{
              events, scrollKey, runtimeActivity:chatRuntimeActivity({isStreaming:working}),
              loading:!events && !error, streamingText:partial,
            }} />
          </ProjectMediaConnection.Provider>
        </div>
      </>}
      {error && <div role="alert" className="text-destructive">{error} <button className="underline" onClick={() => {setError('');setRetry(n=>n+1)}}>Refresh</button></div>}
      {reviewing ? <form onSubmit={e=>{e.preventDefault();void promote()}} className="flex items-center justify-end gap-2">
        <button type="button" onClick={close}>Cancel</button>
        <button className="rounded-lg bg-primary px-3 py-2 font-medium text-primary-foreground disabled:opacity-50" disabled={pending || !review}>Share</button>
      </form> : events && <SharedChatComposer tabId={selection.tab} target={target} agentId={selection.tab} name={title}
        person="Project owners" place="online" runtime={runtime} working={working} joined sendProject={sendProject} projectEvents={events}
        projectQueue={[...queue,...outgoing.filter(row=>row.delivery==='Queued').map(row=>({
          id:row.client_id,message:row.text,sender_label:'You',can_cancel:false,started:false,
        }))]} onPairEnded={setError} />}
  </>
  if (!reviewing) return <div className="relative flex min-h-0 flex-1 flex-col">
    {body}
  </div>
  return <div className="fixed inset-0 z-[200] flex items-center justify-center bg-overlay/60 p-4" onKeyDown={e => { if (e.key==='Escape') close() }}>
    <section role="dialog" aria-modal="true" aria-label="Share agent" className="flex max-h-[85dvh] w-full max-w-xl flex-col gap-4 overflow-auto rounded-xl border bg-background p-5 text-sm text-foreground shadow-xl">
      <header className="flex items-center justify-between"><h2 className="text-lg font-semibold">{reviewing ? 'Share this agent with the project?' : title}</h2><button aria-label="Close" onClick={close}><X size={18}/></button></header>
      {body}
    </section>
  </div>
}
