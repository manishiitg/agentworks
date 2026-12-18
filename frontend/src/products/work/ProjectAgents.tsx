import { ModeStrip } from './TeammateChatMode'
import { teamRoster } from './teamRoster'
import { openAskAgent, openTerminalConversation, useShownTerminalConversation } from './terminalConversationSelection'
import { SharedChatComposer, type AskAgentRuntime } from './TeamAgentAsk'
import { canAskSeparatelyFromAgent, directAskAgentFromTeamRow, isPairExpiredCode, isPairRevokedCode, isUnifiedShareEnabled, usePairCountdown } from './unifiedShareReceiver'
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
import { AgentRowLine, agentRowThemeProps } from '../../components/workspace/SidebarAgentRowLine'
import { workConversationKey } from '../../utils/workConversationKey'
import { useTeamTab, linkedAgentProjects, teamRequest, teamFailure, type TeamTarget, type PairQueuedMessage } from './teamApi'
import type { ProjectChatStatus } from './TerminalConversation'
import { isLocalDeployment } from '../productSurfaceConfig'

type Activity = {type: string; timestamp?: string; data: Record<string, unknown>}
type Line = { activity?: Activity[]; role: string; text: string; sender?: string; mine?: boolean; at?: string; client_id?: string; delivery?: string }
type PendingLine = Line & { client_id: string; after: number }
type Transcript = AskAgentRuntime & { can_pair_write?: boolean; pair_expires_at?: string; lines?: Line[]; purpose?: string; queue?: PairQueuedMessage[]; working: boolean; partial?: string; revision: string; cursor: number }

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
type Selection = { tab: string; title: string }
type ReportRows = (connection: string | undefined, project: string, tabs: string[]) => void
type Props = { pairedKeys?: ReadonlySet<string>; reportRows?: ReportRows; project: string; connection?: string; label?: string; parentProject?: string }

function errorText(error: unknown) {
  return error instanceof Error ? error.message : 'Could not open this agent. Try again.'
}

/** Use the linked server project, never the local Team ID, for list, read and send. */
export function LinkedProjectAgents({ project, reportRows }: {project: string; reportRows?: ReportRows}) {
  const team = useTeamTab(project, 'local').view
  const pairedKeys = teamRoster(team).onlineKeys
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
    <ProjectAgents pairedKeys={pairedKeys} reportRows={reportRows} key={connection + ':' + online.project_id} project={online.project_id} connection={connection} label={online.name} parentProject={project} />
  )}</>
}

// The project's Team agents (an online agent its owner or co-owner switched to Team): everyone in the project uses
// it in its maker's own conversation (owner, 13 Dec, PLAT-746-2191). The server decides what is listed.
export function ProjectAgents({ project, connection, label, pairedKeys, reportRows, parentProject = project }: Props) {
  const [agents, setAgents] = useState<Record<string, string>>({})
  const [origins, setOrigins] = useState<Record<string, string>>({})
  const [mine, setMine] = useState<string[]>([])
  const shown = useShownTerminalConversation(parentProject)
  const show = (tab:string, title:string) => {
    openTerminalConversation(parentProject, {project,connection}, {id:tab,name:title}, false, 'project')
  }
  const local = !connection && isLocalDeployment()
  useEffect(() => {
    if (local) return
    let live = true
    let priorCount = -1
    const refresh = () => {
      teamRequest<{ agents: Record<string, string>; mine?: string[]; continued_from_mac?: Record<string, string> }>({ project, connection }, '/project-agents')
        .then(data => {
          if (!live) return
          setAgents(data.agents)
          setMine(data.mine ?? [])
          setOrigins(data.continued_from_mac ?? {})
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
          setOrigins({})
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
  const tabs = useMemo(() => Object.keys(agents).filter(tab =>
    mine.includes(tab) || !pairedKeys?.has(workConversationKey(project, tab))
  ), [agents, mine, pairedKeys, project])
  const merged = Object.keys(agents).length - tabs.length
  useEffect(() => {
    if (merged) console.info('[PROJECT_AGENT] event=paired_rows_merged', { project, count: merged })
  }, [project, merged])
  useEffect(() => {
    if (!reportRows || local) return
    reportRows(connection, project, tabs)
    return () => reportRows(connection, project, [])
  }, [reportRows, local, connection, project, tabs])
  // Your own Team agent is already in your agent list (it opens your normal chat with its controls); list only the
  // rest, as ordinary agent rows.
  const others = tabs.filter(tab => !mine.includes(tab))
  if (local || !others.length) return null
  return <>
    {others.map(tab => {
      const title = agents[tab]
      const active = shown?.kind === 'project' && shown.target.project === project && shown.target.connection === connection && shown.agent.id === tab
      return <div key={tab} {...agentRowThemeProps(null, active)} className="group relative rounded-md">
        <AgentRowLine agentId={tab} name={title} continuedFromMac={origins[tab]} place="server" placeLabel={label} state={null} active={active} onClick={() => show(tab,title)} />
      </div>
    })}
  </>
}

export function ProjectAgentChat({target,selection,onStatus}: {onStatus?:(status:ProjectChatStatus)=>void; target: TeamTarget; selection: Selection}) {
  const {project,connection} = target
  const scrollKey = JSON.stringify(['project-chat', captureChatIdentity(), connection, project, selection.tab])
  const team = useTeamTab(target.localProject || project)
  const unifiedShare = isUnifiedShareEnabled(team.view)
  const matchedKey = workConversationKey(project, selection.tab)
  const matchedAgent = team.view?.agents?.find(row => row.watch_key === matchedKey || row.key === matchedKey || row.tab === selection.tab)
  const matchedReach = team.view?.reachable?.find(row => row.project_tab === selection.tab || (matchedAgent?.id && row.agent_id === matchedAgent.id))
  const ownerLabel = matchedAgent?.owner_name || matchedReach?.person || team.view?.team?.name || 'the project'
  const canSwitchToAsk = Boolean(unifiedShare && canAskSeparatelyFromAgent(matchedAgent, matchedReach))
  const directAskAgent = canSwitchToAsk ? directAskAgentFromTeamRow(target.localProject || project, team.view?.team?.name, connection, matchedAgent, matchedReach, ownerLabel) : null
  const [canPairWrite,setCanPairWrite] = useState(false)
  const [pairExpiresAt,setPairExpiresAt] = useState<string | undefined>(undefined)
  const [sessionEnded,setSessionEnded] = useState('')
  const [lines,setLines] = useState<Line[]>()
  const [outgoing,setOutgoing] = useState<PendingLine[]>([])
  const [runtime,setRuntime] = useState<AskAgentRuntime>()
  const [purpose,setPurpose] = useState<string>()
  const [queue,setQueue] = useState<PairQueuedMessage[]>([])
  const events = useMemo(() => lines && sharedEvents([...lines, ...outgoing.filter(row=>row.delivery!=='Queued')]), [lines, outgoing])
  const clearChat = () => { setCanPairWrite(false); setPairExpiresAt(undefined); setLines(undefined); setOutgoing([]); setRuntime(undefined); setQueue([]); setPurpose(undefined) }
  const [working,setWorking] = useState(false)
  const [partial,setPartial] = useState('')
  const [error,setError] = useState('')
  const [retry,setRetry] = useState(0)
  const countdown = usePairCountdown(unifiedShare ? pairExpiresAt : undefined)
  const expired = Boolean(countdown?.expired) || Boolean(sessionEnded)
  const expiredDispatched = useRef('')
  useEffect(() => {
    if (!countdown?.expired) return
    const key = `${project}:${selection.tab}:${pairExpiresAt || ''}`
    if (expiredDispatched.current === key) return
    expiredDispatched.current = key
    if (typeof window !== 'undefined') {
      window.dispatchEvent(new CustomEvent('agentworks:team-updated', { detail: { own: true, project: target.localProject || project } }))
    }
  }, [countdown?.expired, pairExpiresAt, project, selection.tab, target.localProject])
  const effectiveCanPairWrite = canPairWrite && !expired
  const online = !!lines && !error && !expired
  useEffect(() => { onStatus?.({working,online,purpose,canPairWrite:effectiveCanPairWrite,pairExpiresAt,unifiedShare,ownerName:ownerLabel}) }, [onStatus,working,online,purpose,effectiveCanPairWrite,pairExpiresAt,unifiedShare,ownerLabel])
  const tab = encodeURIComponent(selection.tab)
  const path = '/project-agents?tab=' + tab
  useEffect(() => {
    let live = true
    let controller: AbortController | undefined
    let timer: number | undefined
    let since = ''
    setSessionEnded('')
    const load = async () => {
      controller = new AbortController()
      const {signal} = controller
      const timeout = window.setTimeout(() => controller?.abort(), 20000)
      try {
        const data = await teamRequest<Transcript>({project,connection},path+since,'GET',undefined,false,signal)
        if (!live) return
        // Permission may change even when the transcript revision has not.
        setCanPairWrite(data.can_pair_write === true)
        setPairExpiresAt(data.pair_expires_at || undefined)
        setSessionEnded('')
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
        if (!transient) {
          clearChat()
          if (isPairExpiredCode(code) || (unifiedShare && isPairRevokedCode(code))) {
            setSessionEnded(isPairExpiredCode(code) ? 'This shared session ended.' : errorText(e))
            if (typeof window !== 'undefined') {
              window.dispatchEvent(new CustomEvent('agentworks:team-updated', { detail: { own: true, project: target.localProject || project } }))
            }
          } else {
            setError(errorText(e))
          }
          return
        }
        setError(code === 'history_pending' ? 'Waiting for the conversation…' : 'Reconnecting…')
        timer = window.setTimeout(load, 2500)
      } finally { window.clearTimeout(timeout) }
    }
    const resume = () => { if (!document.hidden) setRetry(n => n + 1) }
    document.addEventListener('visibilitychange', resume)
    window.addEventListener('online', resume)
    void load()
    return () => {
      live = false; controller?.abort(); window.clearTimeout(timer)
      document.removeEventListener('visibilitychange', resume)
      window.removeEventListener('online', resume)
    }
  }, [project,connection,path,retry])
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
      const failure = teamFailure(cause)
      console.warn('[PROJECT_AGENT] event=send_failed', {project, tab, submission, reason:failure.code || 'send_failed'})
      if (isPairExpiredCode(failure.code) || (unifiedShare && isPairRevokedCode(failure.code))) {
        clearChat(); setPartial(''); setWorking(false)
        setSessionEnded(isPairExpiredCode(failure.code) ? 'This shared session ended.' : errorText(cause))
        if (typeof window !== 'undefined') {
          window.dispatchEvent(new CustomEvent('agentworks:team-updated', { detail: { own: true, project: target.localProject || project } }))
        }
      } else if ([401,403,404].includes(failure.status || 0)) {
        clearChat(); setPartial(''); setWorking(false); setError(errorText(cause))
        setRetry(n => n + 1)
      }
      throw cause
    }
    setError('')
    setRetry(n => n + 1)
  }
  const title = selection.title
  const openAskSeparately = () => {
    if (directAskAgent) {
      openAskAgent(target.localProject || project, target, directAskAgent)
    }
  }
  return <div className="relative flex min-h-0 flex-1 flex-col">
    {unifiedShare && (events || expired) && (
      <div role="status" data-testid="full-chat-banner" data-mode={expired ? 'expired' : effectiveCanPairWrite ? 'read_reply' : 'view_only'}
        className={`flex shrink-0 items-center justify-between gap-2 border-b px-4 py-1.5 text-xs ${expired ? 'border-amber-500/35 bg-amber-500/10' : effectiveCanPairWrite ? 'border-emerald-500/25 bg-emerald-500/10' : 'border-border bg-muted/40'}`}>
        <span className="min-w-0 truncate">
          {expired
            ? 'This shared session ended'
            : <>In <strong className="font-semibold">{ownerLabel}&apos;s</strong> live chat · <strong className="font-semibold">{effectiveCanPairWrite ? 'Read & reply' : 'View only'}</strong>{countdown?.label && <> · <span data-testid="full-chat-countdown" className="font-medium">⏱ {countdown.label}</span></>}</>}
        </span>
      </div>
    )}
    <div data-teammate-transcript className="flex min-h-0 flex-1 flex-col overflow-hidden">
      <ProjectMediaConnection.Provider value={connection ?? null}>
        <ChatArea compact tabId={null} sharedTranscript={{
          events, scrollKey, runtimeActivity:chatRuntimeActivity({isStreaming:working}),
          loading:!events && !error && !expired, streamingText:partial,
        }} />
      </ProjectMediaConnection.Provider>
    </div>
    {error && <div role="alert" className="text-destructive">{error} <button className="underline" onClick={() => {setError('');setRetry(n=>n+1)}}>Refresh</button></div>}
    {expired && (
      <div role="status" data-testid="shared-session-ended" className="mx-3 my-3">
        <ModeStrip mode="private" title={sessionEnded || 'This shared session ended.'} actions={directAskAgent && (
          <button type="button" data-testid="switch-to-ask-button" onClick={openAskSeparately} className="shrink-0 rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground hover:bg-primary/90">Switch to Ask</button>
        )}>
          {directAskAgent ? 'You can still ask this agent separately without reading its chat history.' : 'Your access to this live chat has ended.'}
        </ModeStrip>
      </div>
    )}
    {!expired && events && !effectiveCanPairWrite && (
      unifiedShare
        ? <div role="status" className="mx-3 my-3"><ModeStrip mode="view" title="View only" actions={directAskAgent && (
            <button type="button" data-testid="ask-separately-button" onClick={openAskSeparately} className="shrink-0 rounded-md border border-border bg-background px-2.5 py-1 text-xs font-medium text-foreground hover:bg-muted">Ask separately</button>
          )}>{directAskAgent ? `Keeps your Q&A outside ${ownerLabel}'s chat.` : 'The owner can grant Read & reply access under Share.'}</ModeStrip></div>
        : <ModeStrip mode="view" title="View only">The owner can let you type under Pairing.</ModeStrip>
    )}
    {!expired && events && effectiveCanPairWrite && <SharedChatComposer tabId={selection.tab} target={target} agentId={selection.tab} name={title}
      person="Project owners" place="online" runtime={runtime} working={working} joined sendProject={sendProject} projectEvents={events}
      projectQueue={[...queue,...outgoing.filter(row=>row.delivery==='Queued').map(row=>({
        id:row.client_id,message:row.text,sender_label:'You',can_cancel:false,started:false,
      }))]} onPairEnded={(message, code) => {
        if (isPairExpiredCode(code) || (unifiedShare && isPairRevokedCode(code))) {
          setSessionEnded(isPairExpiredCode(code) ? 'This shared session ended.' : message)
        } else {
          setError(message)
        }
      }} />}
  </div>
}
