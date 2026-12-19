import { useMemo, useState, type ReactNode } from 'react'
import { Clock, Eye, LayoutGrid, Webhook, Workflow } from 'lucide-react'
import { useCrewAgentsStore } from '../../components/chat/AgentCard'
import { OPEN_SLACK_WATCHES_EVENT } from '../../components/chat/ReplySlackWaits'
import { useChatStore } from '../../stores/useChatStore'
import { openAgentTab } from '../../utils/openAgentTab'
import { remoteProjectConnection } from '../../utils/remoteSessions'
import { addPlacePrompt, agentRunLine, fixAgentRunPrompt, markAgentRunFixing, setAgentRunEnabled, useAgentRunFixing, useAgentRuns, type AgentRun } from './agentRuns'
import { useProjectDashboardPage } from './projectDashboardOpen'
import { PlaceIcon } from './SharePlacesPanel'

const KIND_ICON = { schedule: Clock, watcher: Eye, webhook: Webhook, workflow: Workflow, app: LayoutGrid } as const
const linkClass = 'shrink-0 rounded font-medium text-primary hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-60 max-md:min-h-10'
const buttonClass = 'shrink-0 rounded-md border border-border px-2 py-0.5 font-medium text-foreground hover:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-60 max-md:min-h-10'

type Ask = (prompt: string) => unknown

function RunRow({ run, session, projectId, onAsk, onLeave }: { run: AgentRun; session: string; projectId?: string; onAsk?: Ask; onLeave?: () => void }) {
  const fixing = useAgentRunFixing(session, run)
  const [busy, setBusy] = useState(false)
  const failed = run.status === 'failed' && run.enabled && !fixing
  const line = agentRunLine(run, fixing)
  const Icon = KIND_ICON[run.kind as keyof typeof KIND_ICON] || Clock
  const toggle = async () => {
    setBusy(true)
    try { await setAgentRunEnabled(session, run, !run.enabled) }
    catch { useChatStore.getState().addToast(`Could not ${run.enabled ? 'pause' : 'resume'} it. Try again.`, 'error') }
    finally { setBusy(false) }
  }
  return <li data-testid="agent-run" data-kind={run.kind} data-status={!run.enabled ? 'paused' : run.status || 'ok'} className="flex min-w-0 items-start gap-2 py-1.5">
    <span className="mt-0.5 shrink-0 text-muted-foreground">{run.service ? <PlaceIcon id={run.service} className="h-3.5 w-3.5" /> : <Icon aria-hidden="true" className="h-3.5 w-3.5" />}</span>
    <span className="min-w-0 flex-1">
      <span className="block break-words font-medium text-foreground">{run.title}</span>
      {line && <span title={line} className={`line-clamp-2 break-words text-[11px] ${failed ? 'text-destructive' : 'text-muted-foreground'}`}>{line}</span>}
    </span>
    <span className="flex shrink-0 items-center gap-2 text-[11px]">
      {failed && onAsk && <button type="button" className={buttonClass} aria-label={`Ask the agent to fix: ${run.title}`} onClick={() => { markAgentRunFixing(session, run); onAsk(fixAgentRunPrompt(run)) }}>Fix</button>}
      {run.service === 'slack' && run.can_pause && <button type="button" className={linkClass} aria-label={`Change: ${run.title}`} onClick={() => {
        onLeave?.()
        window.dispatchEvent(new CustomEvent(OPEN_SLACK_WATCHES_EVENT, { detail: { sessionId: session } }))
      }}>Change</button>}
      {run.can_pause && <button type="button" disabled={busy} className={linkClass} aria-label={`${run.enabled ? 'Pause' : 'Resume'}: ${run.title}`} onClick={() => void toggle()}>{run.enabled ? 'Pause' : 'Resume'}</button>}
      {run.group === 'app' && projectId && run.app_path && <button type="button" className={linkClass} aria-label={`Open ${run.title}`} onClick={() => {
        onLeave?.()
        useProjectDashboardPage.getState().open({ projectId, workspace: run.workspace_path || '', path: run.app_path, title: run.title, connection: remoteProjectConnection(projectId) })
      }}>Open</button>}
    </span>
  </li>
}

/** Says where the agent should answer, in words; the agent sets it up. */
function AddPlace({ onAsk }: { onAsk: Ask }) {
  const [where, setWhere] = useState<string>()
  if (where === undefined) return <button type="button" className={`${linkClass} py-1`} onClick={() => setWhere('')}>Add Slack or an app</button>
  const send = () => { if (where.trim()) { onAsk(addPlacePrompt(where)); setWhere(undefined) } }
  return <form className="space-y-2 py-1.5" onSubmit={event => { event.preventDefault(); send() }}>
    <label className="block space-y-1"><span className="font-medium">Where should it answer?</span>
      <input autoFocus value={where} maxLength={300} placeholder="For example, answer in #support" onChange={event => setWhere(event.target.value)}
        onKeyDown={event => { if (event.key === 'Escape') { event.stopPropagation(); setWhere(undefined) } }}
        className="w-full rounded-md border border-border bg-background px-2 py-1.5 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring max-md:text-base" /></label>
    <div className="flex justify-end gap-2">
      <button type="button" className={buttonClass} onClick={() => setWhere(undefined)}>Cancel</button>
      <button type="submit" disabled={!where.trim()} className="rounded-md bg-primary px-2 py-0.5 font-medium text-primary-foreground hover:bg-primary/90 disabled:opacity-60 max-md:min-h-10">Set up</button>
    </div>
  </form>
}

function Section({ title, children }: { title: string; children: ReactNode }) {
  return <section aria-label={title} className="pt-2 first:pt-0"><h4 className="text-[11px] font-medium text-muted-foreground">{title}</h4>{children}</section>
}

/** The agent's workers, for the person who maintains it. */
function useWorkers(session: string) {
  const agents = useCrewAgentsStore(state => state.agents)
  const closed = useCrewAgentsStore(state => state.closed)
  const key = useChatStore(state => Object.values(state.chatTabs).find(tab => tab.sessionId === session)?.metadata?.agentProfileConversationKey)
  return useMemo(() => !key ? [] : [
    ...agents.filter(agent => agent.worker && agent.forkedFrom === key).map(agent => ({
      id: agent.key || agent.tabId, name: agent.name, activity: agent.activity, purpose: agent.info?.purpose,
      open: () => { if (agent.onOpen) agent.onOpen(); else openAgentTab(agent.tabId) },
    })),
    ...closed.filter(agent => agent.worker && agent.forkedFrom === key).map(agent => ({
      id: agent.key, name: agent.name, activity: null, purpose: agent.purpose, open: () => { void agent.open() },
    })),
  ], [agents, closed, key])
}

/**
 * Everything one agent runs (#9057): by itself, the places it answers in, its apps, workers and skills. placesOnly is
 * Share › Slack & apps: the same rows, only where other people can reach it.
 */
export function AgentRunsList({ session, projectId, onAsk, onLeave, placesOnly = false }: {
  session: string
  projectId?: string
  /** Sends the agent a message in its chat. */
  onAsk?: Ask
  /** Closes the menu this list is in before it opens something else. */
  onLeave?: () => void
  placesOnly?: boolean
}) {
  const { list, failed, refresh } = useAgentRuns(session, projectId)
  const workers = useWorkers(session)
  if (!list) return <p role="status" className="py-1 text-xs text-muted-foreground">{failed ? <>Couldn’t load this. <button type="button" className={linkClass} onClick={refresh}>Try again</button></> : 'Loading…'}</p>
  const rows = (group: AgentRun['group']) => {
    const runs = list.runs.filter(run => run.group === group)
    return runs.length > 0 && <ul className="divide-y divide-border">{runs.map(run => <RunRow key={run.id} run={run} session={session} projectId={projectId} onAsk={onAsk} onLeave={onLeave} />)}</ul>
  }
  const places = <>{rows('place') || <p className="py-1 text-muted-foreground">Nowhere yet.</p>}{onAsk && <AddPlace onAsk={onAsk} />}</>
  if (placesOnly) return <div className="text-xs">{places}</div>
  const self = rows('self')
  const apps = rows('app')
  return <div data-testid="agent-runs" className="text-xs">
    {self && <Section title="Does by itself">{self}</Section>}
    <Section title="Answers in">{places}</Section>
    {apps && <Section title="Apps">{apps}</Section>}
    {workers.length > 0 && <Section title="Workers"><ul className="divide-y divide-border">{workers.map(worker => <li key={worker.id} className="flex min-w-0 items-start gap-2 py-1.5">
      <span aria-hidden="true" className={`mx-1 mt-1.5 h-1.5 w-1.5 shrink-0 rounded-full ${worker.activity === 'running' ? 'bg-success' : 'bg-muted-foreground/40'}`} />
      <span className="min-w-0 flex-1"><span className="block truncate font-medium text-foreground">{worker.name}</span>
        <span className="block truncate text-[11px] text-muted-foreground">{worker.activity === 'running' ? 'Working now' : worker.activity === 'waiting' ? 'Waiting for an answer' : worker.purpose || 'Idle'}</span></span>
      <button type="button" className={`${linkClass} text-[11px]`} aria-label={`Open ${worker.name}`} onClick={() => { onLeave?.(); worker.open() }}>Open</button>
    </li>)}</ul></Section>}
    {list.skills.length > 0 && <Section title="Skills"><p className="flex flex-wrap gap-1 py-1">
      {list.skills.map(skill => <span key={skill} className="max-w-full truncate rounded-md bg-muted px-1.5 py-0.5 text-[11px]">{skill}</span>)}
      {list.skills_total > list.skills.length && <span className="px-1 py-0.5 text-[11px] text-muted-foreground">and {list.skills_total - list.skills.length} more</span>}
    </p></Section>}
  </div>
}
