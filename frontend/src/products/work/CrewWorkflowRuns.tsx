import { stepChecks } from './workflowStepChecks'
import { lazy, Suspense, useCallback, useEffect, useState, type ReactNode } from 'react'
import { ArrowLeft } from 'lucide-react'
import { agentApi } from '../../services/api'
import { crewScriptGraphApi } from '../../api/crewScriptGraph'
import { runEvidenceApi, type RunEvidenceItem } from '../../api/runEvidence'
import type { RelaySourceGraph } from '../../components/workflow/relayGraphAnnotations'
import type { ExecutionInspectionTarget, RunFolderInfo, RunMetadata, RunPythonStep, WorkspaceStepInspection } from '../../services/api-types'
import { MarkdownRenderer } from '../../components/ui/MarkdownRenderer'
import { AiStepTag, PageCard, PageRow, RowButton, RunDot } from '../../components/automation/AutomationKit'
import { CrewRunStepCard } from './CrewRunStepCard'
import { CrewAgentActivity } from './CrewAgentActivity'
import { failureLine, howStarted, runDayLabel, runState, runStatusLine, stoppedLabel } from './runDescriptions'
import { workflowRunsApi, type WorkflowRunsPage } from '../../api/workflowRuns'
import { useChatStore } from '../../stores/useChatStore'
import { openAgentTab } from '../../utils/openAgentTab'
import { CrewRunCost } from './CrewRunCost'
import { CrewRunFiles } from './CrewRunFiles'
import { CrewRunRow } from './CrewRunRow'
import { CrewRunLog } from './CrewRunLog'
import { CrewRunTimeline } from './CrewRunTimeline'
import { runTaskName, taskFileName, taskStepRows } from './CrewWorkflowTasks'
import { crewTaskStepsApi, type CrewTaskStep } from '../../api/crewTaskSteps'
import { useCostsData } from '../../components/workflow/costs/useCostsData'
import { formatCost, formatDuration } from '../../components/workflow/costs/helpers'

const Costs = lazy(() => import('../../components/workflow/CostsPopup'))
const Inspect = lazy(() => import('../../components/chat/StepInspectionPanel'))

type Dot = 'running' | 'finished' | 'stopped' | 'idle'

function stepDot(status: string): Dot {
  if (status === 'running') return 'running'
  if (status === 'completed' || status === 'succeeded') return 'finished'
  if (status === 'failed' || status === 'error') return 'stopped'
  return 'idle'
}

function startedAt(folder: RunFolderInfo) {
  return folder.metadata?.started_at || folder.metadata?.created_at || ''
}

/** Clock time for today, the short date for earlier days. */
function whenLabel(iso: string) {
  const at = new Date(iso)
  if (!iso || Number.isNaN(at.getTime())) return ''
  return at.toDateString() === new Date().toDateString()
    ? at.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
    : at.toLocaleDateString([], { month: 'short', day: 'numeric' })
}

/** A run's name for people: "Today 09:00", "Yesterday 18:30", "Mon 2 Nov 09:00" (the folder name when it has no start time). */
function runTitle(folder: RunFolderInfo) {
  const at = new Date(startedAt(folder))
  if (Number.isNaN(at.getTime())) return folder.name
  const time = at.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
  const day = at.toDateString()
  if (day === new Date().toDateString()) return `Today ${time}`
  if (day === new Date(Date.now() - 86_400_000).toDateString()) return `Yesterday ${time}`
  return `${at.toLocaleDateString([], { weekday: 'short', day: 'numeric', month: 'short' })} ${time}`
}

/** A run's clock time, for its row under the day header. */
function whenTime(iso: string) {
  const at = new Date(iso)
  return !iso || Number.isNaN(at.getTime()) ? '' : at.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
}

/** Every run's total spend, added up by the server: one small read for the whole list. */
function useRunTotals(workspacePath: string, refreshKey: number) {
  const [totals, setTotals] = useState<Record<string, number> | null>(null)
  useEffect(() => {
    let current = true
    agentApi.getRunCostTotals(workspacePath)
      .then(response => { if (current) setTotals(Object.fromEntries((response.runs ?? []).map(run => [run.run_folder, run.total_cost_usd]))) })
      .catch(() => { if (current) setTotals({}) })
    return () => { current = false }
  }, [workspacePath, refreshKey])
  return totals
}

function useRunInspections(workspacePath: string, runFolder: string, attempt?: string, status?: string) {
  const [records, setRecords] = useState<WorkspaceStepInspection[]>([])
  const [cursor, setCursor] = useState<string | null>(null)
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(true)
  const load = useCallback(async (after?: string) => {
    setLoading(true)
    setError('')
    try {
      const page = await agentApi.getWorkspaceStepInspections(workspacePath, { cursor: after })
      const matches = page.items.filter(record => record.inspection.workspace_path === workspacePath && record.inspection.run_folder === runFolder)
      setRecords(current => (after ? [...current, ...matches] : matches))
      setCursor(page.next_cursor)
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not load step records.')
    } finally {
      setLoading(false)
    }
  }, [workspacePath, runFolder, attempt, status])
  useEffect(() => { void load() }, [load])
  return { records, cursor, error, loading, loadMore: () => void load(cursor ?? undefined) }
}

/** The checks and messages one run made (server-written, read once per opened run and again when its status changes). */
function useRunEvidence(workspacePath: string, runFolder: string, status?: string) {
  const [items, setItems] = useState<RunEvidenceItem[]>([])
  useEffect(() => {
    let current = true
    runEvidenceApi.get(workspacePath, runFolder).then(next => { if (current) setItems(next) }).catch(() => { if (current) setItems([]) })
    return () => { current = false }
  }, [workspacePath, runFolder, status])
  return items
}

/** A Python workflow's source outline, so an opened run can list its steps in order, including those it never reached. */
function useScriptOutline(workspacePath: string, enabled: boolean) {
  const [outline, setOutline] = useState<RelaySourceGraph | null>(null)
  useEffect(() => {
    let current = true
    if (!enabled) { setOutline(null); return }
    crewScriptGraphApi.get(workspacePath).then(graph => { if (current) setOutline(graph.nodes.length && !graph.errors.length ? graph : null) }).catch(() => { if (current) setOutline(null) })
    return () => { current = false }
  }, [workspacePath, enabled])
  return outline
}

/** `kind`: plain Python (`script`) or a step an agent works out (`agent`). */
type StepLine = { key: string; title: string; kind: 'script' | 'agent'; record?: WorkspaceStepInspection; persisted?: RunPythonStep }

/**
 * A run's step lines: the source outline in order (each with its records, or "not reached"), then any step the outline
 * does not name. A step the run recorded in its own metadata (python_steps) fills in when no inspection row exists for
 * its attempt; an inspection row, when present, is the richer one and wins.
 */
export function runStepLines(records: WorkspaceStepInspection[], outline: RelaySourceGraph | null, persistedSteps: RunPythonStep[] = []): StepLine[] {
  // A step the run inspected is an agent's; a step the script labelled (@step) is plain Python. The outline, when it names the step, says which.
  const recordLine = (record: WorkspaceStepInspection, title?: string, kind: StepLine['kind'] = 'agent'): StepLine => ({ key: `${record.inspection.session_id}:${record.inspection.execution_id}`, title: title || record.inspection.name || record.inspection.step_id || '', kind, record })
  const persistedLine = (step: RunPythonStep, title?: string, kind: StepLine['kind'] = 'script'): StepLine => ({ key: `persisted:${step.id}`, title: title || step.name, kind, persisted: step })
  const extra = [...persistedSteps].filter(step => !records.some(record => record.inspection.execution_id === step.id)).sort((a, b) => a.started_at.localeCompare(b.started_at))
  if (!outline) return [...records.map(record => recordLine(record)), ...extra.map(step => persistedLine(step))]
  const named = outline.nodes.filter(node => !node.id.startsWith('other-') && (node.type === 'script' || node.type === 'agent'))
  const used = new Set<WorkspaceStepInspection | RunPythonStep>()
  const lines = named.flatMap((node): StepLine[] => {
    // The same call can appear in two cases (a helper called from two branches) and the run records only the call, so a record is shown once, at the first row that names it.
    const fromRecords = records.filter(record => !used.has(record) && record.inspection.source_call && record.inspection.source_call === node.call)
    const fromMetadata = extra.filter(step => !used.has(step) && step.source_call && step.source_call === node.call)
    fromRecords.forEach(record => used.add(record))
    fromMetadata.forEach(step => used.add(step))
    const one = fromRecords.length + fromMetadata.length === 1 && named.filter(other => other.call === node.call).length === 1
    const kind: StepLine['kind'] = node.type === 'agent' ? 'agent' : 'script'
    const found = [...fromRecords.map(record => recordLine(record, one ? node.label : undefined, kind)), ...fromMetadata.map(step => persistedLine(step, one ? node.label : undefined, kind))]
    return found.length ? found : [{ key: `outline:${node.id}`, title: node.label, kind }]
  })
  return [...lines, ...records.filter(record => !used.has(record)).map(record => recordLine(record)), ...extra.filter(step => !used.has(step)).map(step => persistedLine(step))]
}

export type RunsView = { run: string | null; costs: boolean; detail: 'log' | 'costs' | null }
export const noRunsView: RunsView = { run: null, costs: false, detail: null }

type RunAsk = NonNullable<RunMetadata['python_asks']>[string]

/** Read the server's answer only on expansion; its normal file grants still decide access. */
function AskAnswer({ path }: { path: string }) {
  const [text, setText] = useState<string | null>(null)
  useEffect(() => {
    let current = true
    setText(null)
    agentApi.getPlannerFileContent(path).then(response => {
      if (current && response.success && typeof response.data?.content === 'string') setText(response.data.content)
    }).catch(() => { /* A refused file read adds nothing to the receipt. */ })
    return () => { current = false }
  }, [path])
  if (text === null) return null
  return <>
    <p className="whitespace-pre-wrap break-words">{text.slice(0, 4096)}{text.length > 4096 ? '…' : ''}</p>
    <MarkdownRenderer content={`[Open full reply](#workspace/${encodeURIComponent(path)})`} />
  </>
}

function AskRow({ ask }: { ask: RunAsk }) {
  const [open, setOpen] = useState(false)
  const status = ask.status === 'replied' ? 'replied'
    : ask.status === 'pending' ? 'waiting for a reply (sent, do not resend)'
    : ask.status === 'refused' ? `refused${ask.detail ? `: ${ask.detail}` : ''}`
    : ask.status === 'unknown' ? 'receipt unclear (do not resend)'
    : 'status unavailable'
  const answer = ask.status === 'replied' ? ask.answer_file : undefined
  return <PageRow title={`Asked ${ask.crew}: ${status}`}
    lines={ask.status !== 'replied' && ask.status !== 'refused' ? [ask.detail] : undefined}
    open={open} onToggle={answer ? () => setOpen(value => !value) : undefined}>
    {answer ? <AskAnswer path={answer} /> : undefined}
  </PageRow>
}

const RUNS_PAGE = 25
type RunFilter = 'all' | 'failed' | 'running'
const LIST_ERROR = "Couldn't load this workflow's runs. The server didn't answer; nothing about the runs has changed."

/** One page of runs from the server, filtered and counted there (#6485). It reads again when the polled runs change. */
function useRunsPage(workspacePath: string, filter: RunFilter, task: string, limit: number, refreshKey: string) {
  const [page, setPage] = useState<WorkflowRunsPage | null>(null)
  const [error, setError] = useState('')
  useEffect(() => {
    let current = true
    workflowRunsApi.list(workspacePath, { status: filter === 'all' ? undefined : filter, task: task || undefined, limit })
      .then(next => { if (current) { setPage(next); setError('') } })
      .catch(() => { if (current) setError(LIST_ERROR) })
    return () => { current = false }
  }, [workspacePath, filter, task, limit, refreshKey])
  return { page, error }
}

/** A chat tab's name for the session a run's updates went to, and a way to open it. */
function useUpdatesChat(sessionId?: string) {
  const tab = useChatStore(state => sessionId ? Object.values(state.chatTabs).find(item => item.sessionId === sessionId) : undefined)
  return tab ? { name: tab.name, open: () => { openAgentTab(tab.tabId) } } : undefined
}

function UpdatesTo({ sessionId }: { sessionId?: string }) {
  const chat = useUpdatesChat(sessionId)
  if (!sessionId) return null
  return <>updates → {chat ? chat.name : 'a chat'}</>
}

/** The Runs tab: one card whose header says how the week went and what it cost, filters, then the runs by day. A run opens in its own row, with why it failed, how it started, what it was given, its steps and what its AI steps did. */
export function CrewWorkflowRuns({ workflowId, workspacePath, script = false, tasks = [], folders, loading, onAsk, hideAsk = false, view, onView }: {
  workflowId: string
  workspacePath: string
  /** Which run (or the Costs view) is open. The page owns it so its back arrow can close it first. */
  view: RunsView
  onView: (view: RunsView) => void
  /** A saved Python workflow: its source outline orders the opened run's steps. */
  script?: boolean
  /** The workflow's task names, when it has several: each run says which one it executed. */
  tasks?: string[]
  /** The newest runs, polled by the page: a change reads the list again. */
  folders: RunFolderInfo[]
  loading: boolean
  onRefresh: () => Promise<void>
  onAsk: (task: string) => void | Promise<void>
  /** Hide the repeated Ask buttons on the card header and every run row (used in full-width History & costs). */
  hideAsk?: boolean
}) {
  const open = view.run
  const showCosts = view.costs
  const setOpen = (run: string | null) => onView({ run, costs: false, detail: null })
  const setShowCosts = (costs: boolean) => onView({ run: null, costs, detail: null })
  const [filter, setFilter] = useState<RunFilter>('all')
  const [taskFilter, setTaskFilter] = useState('')
  const [limit, setLimit] = useState(RUNS_PAGE)
  const [retry, setRetry] = useState(0)
  const polled = folders.map(folder => [folder.name, folder.metadata?.status, folder.metadata?.completed_at, Object.keys(folder.metadata?.python_steps ?? {}).length, Object.keys(folder.metadata?.python_agents ?? {}).length].join(':')).join('|')
  const { page, error } = useRunsPage(workspacePath, filter, taskFilter, limit, `${polled}#${retry}`)
  const listed = page?.folders ?? []
  const totals = useRunTotals(workspacePath, folders.length)
  // The steps written in each Python file, so an opened run can list every step of its task, run or not.
  const [codeSteps, setCodeSteps] = useState<Record<string, CrewTaskStep[]>>(() => crewTaskStepsApi.peek(workspacePath) ?? {})
  useEffect(() => {
    let current = true
    if (script) crewTaskStepsApi.get(workspacePath).then(files => { if (current) setCodeSteps(files) }).catch(() => { /* Without them an opened run shows what it recorded. */ })
    return () => { current = false }
  }, [workspacePath, script])
  const costOf = (name: string) => totals?.[name]
  // The polled copy of a run is the freshest; the page's copy covers older runs.
  const findRun = (name: string) => folders.find(folder => folder.name === name) ?? listed.find(folder => folder.name === name)
  const opened = open ? findRun(open) : undefined
  if (open && !opened && !loading && page) return <p role="alert" className="p-3 text-sm text-destructive">Run view unavailable.</p>
  if (showCosts) return <div className="space-y-3">
    <button type="button" onClick={() => setShowCosts(false)} className="flex items-center gap-1 text-xs text-muted-foreground hover:text-foreground"><ArrowLeft className="h-3.5 w-3.5" /> Back to runs</button>
    <div className="h-[70vh] min-h-96 overflow-hidden rounded-xl border border-border"><Suspense fallback={<p className="p-4 text-sm text-muted-foreground">Loading…</p>}>
      <Costs workspacePath={workspacePath} runFolders={listed.map(folder => folder.name)} selectedRunFolder={null} />
    </Suspense></div>
  </div>
  const summary = page?.summary
  const weekAgo = Date.now() - 7 * 86_400_000
  const startOfToday = new Date(new Date().toDateString()).getTime()
  const costsLoaded = totals !== null && Object.values(totals).some(amount => amount > 0)
  const spend = (since: number) => listed.filter(folder => new Date(startedAt(folder)).getTime() >= since).reduce((sum, folder) => sum + (costOf(folder.name) ?? 0), 0)
  const headline = [
    summary ? `${summary.week_runs} run${summary.week_runs === 1 ? '' : 's'} this week` : '',
    summary?.week_failed ? `${summary.week_failed} failed` : '',
    costsLoaded && filter === 'all' && !taskFilter ? `${formatCost(spend(weekAgo))} this week · ${formatCost(spend(startOfToday))} today` : '',
  ].filter(Boolean).join(' · ')
  const taskChoices = page?.tasks ?? []
  const filtered = filter !== 'all' || taskFilter !== ''
  let lastDay = ''
  return <PageCard title="Runs" testId="workflow-runs"
    hint={<>{headline}{headline && ' · '}<button type="button" onClick={() => setShowCosts(true)} className="text-primary hover:underline">Costs by day and step</button></>}
    onAsk={hideAsk ? undefined : () => onAsk("Tell me how this workflow's recent runs went.")}>
    {(page?.summary.total ?? 0) > 0 && <div className="flex flex-wrap items-center gap-1.5 px-4 pb-3" role="group" aria-label="Filter runs">
      <RowButton pressed={filter === 'all'} onClick={() => { setFilter('all'); setLimit(RUNS_PAGE) }}>All</RowButton>
      <RowButton pressed={filter === 'failed'} onClick={() => { setFilter('failed'); setLimit(RUNS_PAGE) }}>Failed ({summary?.failed ?? 0})</RowButton>
      <RowButton pressed={filter === 'running'} onClick={() => { setFilter('running'); setLimit(RUNS_PAGE) }}>Running ({summary?.running ?? 0})</RowButton>
      {taskChoices.length > 1 && <select aria-label="Task" value={taskFilter} onChange={event => { setTaskFilter(event.target.value); setLimit(RUNS_PAGE) }}
        className="rounded-full border border-border bg-background px-2 py-0.5 text-xs">
        <option value="">All tasks</option>
        {taskChoices.map(name => <option key={name} value={name}>{name}</option>)}
      </select>}
    </div>}
    {error && <div role="alert" className="mx-4 mb-3 flex items-center justify-between gap-3 rounded-lg border border-destructive/40 px-3 py-2 text-xs text-destructive">
      <span>{error}</span><RowButton onClick={() => setRetry(value => value + 1)}>Try again</RowButton>
    </div>}
    {!page && !error && <p className="px-4 py-3 text-xs text-muted-foreground">Loading runs…</p>}
    {page && page.summary.total === 0 && <p className="px-4 py-3 text-xs text-muted-foreground">No runs yet. Run it from your project chat (“run {workflowId}”), or give it a schedule so it runs by itself. Each run shows here with how it started, what it was given and what it found.</p>}
    {page && page.summary.total > 0 && listed.length === 0 && <p className="px-4 py-3 text-xs text-muted-foreground">No {filter === 'all' ? '' : `${filter} `}runs{taskFilter ? ` of ${taskFilter}` : ''}. <button type="button" className="text-primary hover:underline" onClick={() => { setFilter('all'); setTaskFilter('') }}>Show all runs</button></p>}
    {listed.map(listedFolder => {
      const folder = findRun(listedFolder.name) ?? listedFolder
      const meta = folder.metadata
      const state = runState(meta)
      const cost = costOf(folder.name)
      const isOpen = opened?.name === folder.name
      const day = runDayLabel(startedAt(folder))
      const header = day !== lastDay ? <p className="border-t border-border bg-muted/40 px-4 py-1 text-[11px] font-semibold uppercase tracking-wide text-muted-foreground">{day}</p> : null
      lastDay = day
      const task = runTaskName(tasks, meta)
      const time = whenTime(startedAt(folder)) || folder.name
      const second = [meta?.input_preset || '', meta?.updates_to ? 'updates' : ''].filter(Boolean)
      return <div key={folder.name}>
        {header}
        <CrewRunRow testId={`run-${folder.name}`} lead={<RunDot state={state === 'failed' ? 'stopped' : state === 'stopped' ? 'idle' : state} />}
          title={<>{time}{task && <span className="font-normal text-muted-foreground"> · {task}</span>}</>}
          lines={[
            <span className={state === 'failed' ? 'text-red-600 dark:text-red-400' : undefined}>{runStatusLine(folder)}</span>,
            second.length ? <>{meta?.input_preset}{meta?.input_preset && meta?.updates_to ? ' · ' : ''}<UpdatesTo sessionId={meta?.updates_to} /></> : undefined,
          ]}
          aside={cost ? formatCost(cost) : undefined}
          showDetails={!script}
          detail={isOpen ? view.detail : null} onDetail={detail => onView({ run: folder.name, costs: false, detail })} onAsk={hideAsk ? undefined : () => onAsk(`Tell me what happened in the run "${folder.name}".`)}
          open={isOpen} onToggle={() => setOpen(isOpen ? null : folder.name)}>
          {isOpen && <OpenedRun key={`${workflowId}:${folder.name}`} workflowId={workflowId} workspacePath={workspacePath} script={script} folder={folder} task={task} codeSteps={codeSteps} cost={cost} costKnown={totals !== null} detail={view.detail} onAsk={onAsk} />}
        </CrewRunRow>
      </div>
    })}
    {page && listed.length > 0 && <div className="flex items-center justify-between gap-3 border-t border-border px-4 py-2.5 text-xs text-muted-foreground">
      <span>Showing {listed.length} of {page.matched}{filtered ? ' matching' : ''}</span>
      {page.matched > listed.length && <RowButton onClick={() => setLimit(value => value + RUNS_PAGE)}>Show older runs</RowButton>}
    </div>}
  </PageCard>
}

/** The run's input values, read from its frozen inputs.json when it is opened. */
function useRunInputs(workspacePath: string, runFolder: string) {
  const [inputs, setInputs] = useState<Record<string, string>>({})
  useEffect(() => {
    let current = true
    agentApi.getPlannerFileContent(`${workspacePath}/runs/${runFolder}/inputs.json`).then(response => {
      if (!current || !response.success || typeof response.data?.content !== 'string') return
      try {
        const parsed = JSON.parse(response.data.content) as unknown
        const values = parsed && typeof parsed === 'object' && 'values' in parsed ? (parsed as { values: unknown }).values : parsed
        if (values && typeof values === 'object') setInputs(Object.fromEntries(Object.entries(values as Record<string, unknown>).map(([key, value]) => [key, typeof value === 'string' ? value : JSON.stringify(value)])))
      } catch { /* An unreadable record shows the saved setting only. */ }
    }).catch(() => { /* No inputs record: the run used the saved setting as it was. */ })
    return () => { current = false }
  }, [workspacePath, runFolder])
  return inputs
}

function Fact({ label, children }: { label: string; children: ReactNode }) {
  return <div className="min-w-0"><p className="text-[11px] text-muted-foreground">{label}</p><div className="break-words text-xs">{children}</div></div>
}

/**
 * The top of an opened Python run (#6485): why it failed and what to do about it, then when and how it started, how long
 * it took and what it cost, what it was given and where its updates went. A failed part is retried on its own only when
 * the server allows it (can_resume); otherwise the run is offered again from the start.
 */
function RunFacts({ workspacePath, folder, cost, costKnown, steps, onAsk }: { workspacePath: string; folder: RunFolderInfo; cost?: number; costKnown: boolean; steps: { title: string; cost: number }[]; onAsk?: (message: string) => void }) {
  const meta = folder.metadata
  const state = runState(meta)
  const inputs = useRunInputs(workspacePath, folder.name)
  const chat = useUpdatesChat(meta?.updates_to)
  const step = meta?.failed_step?.name
  const again = () => onAsk?.(`Run this workflow again from the start with the same inputs as the run "${folder.name}".`)
  const paid = steps.filter(item => item.cost > 0)
  const costText = !costKnown ? '' : cost && cost > 0 ? formatCost(cost) : 'no cost'
  return <div className="space-y-3 px-4 py-2" data-testid="run-summary">
    {state === 'failed' && <div role="alert" className="rounded-lg border border-red-500/40 bg-red-500/5 px-3 py-2.5">
      <p className="text-sm font-semibold">{step ? `Failed at ${step}` : 'This run failed'}</p>
      {meta?.error && <p className="mt-0.5 whitespace-pre-wrap break-words text-xs">{meta.error}</p>}
      {meta?.can_resume === false && step && <p className="mt-2 rounded-md bg-muted/60 px-2.5 py-1.5 text-xs">This run's failed part can't be retried on its own (for example, the workflow's code changed after this run). Run it again from the start instead.</p>}
      <div className="mt-2 flex flex-wrap gap-1.5">
        {meta?.can_resume && step
          ? <RowButton primary onClick={() => onAsk?.(`Resume the run "${folder.name}". Only the failed part "${step}" should run again; keep the other results.`)}>Retry from {step}</RowButton>
          : <RowButton primary onClick={again}>Run again from the start</RowButton>}
        <RowButton onClick={() => onAsk?.(`Why did the run "${folder.name}" fail? ${failureLine(meta)}`)}>Ask why</RowButton>
      </div>
    </div>}
    {state === 'stopped' && <div className="rounded-lg border border-border bg-muted/50 px-3 py-2.5">
      <p className="text-sm font-semibold">{stoppedLabel(meta)}{step ? ` at ${step}` : ''}</p>
      <p className="mt-0.5 text-xs text-muted-foreground">Finished steps and their files are kept.</p>
      <div className="mt-2"><RowButton onClick={again}>Run again</RowButton></div>
    </div>}
    <div className="grid grid-cols-1 gap-x-6 gap-y-2 sm:grid-cols-2">
      <Fact label="Started">{[runTitle(folder), howStarted(meta)].filter(Boolean).join(' · ')}</Fact>
      <Fact label="Took · cost">{[meta?.status === 'running' ? 'still running' : meta?.duration_ms ? formatDuration(meta.duration_ms) : '', costText].filter(Boolean).join(' · ') || '—'}
        {cost !== undefined && cost > 0 && paid.length > 1 && <span className="block text-muted-foreground">{paid.map(item => `${item.title} ${formatCost(item.cost)}`).join(' · ')}</span>}</Fact>
      <Fact label="Given">{meta?.input_preset || 'The default inputs'}
        {Object.keys(inputs).length > 0 && <span className="mt-0.5 flex flex-wrap gap-1">{Object.entries(inputs).map(([key, value]) => <span key={key} className="rounded border border-border bg-muted/50 px-1.5 text-[11px]">{key} {value}</span>)}</span>}</Fact>
      <Fact label="Updates went to">{meta?.updates_to
        ? chat ? <button type="button" className="text-primary hover:underline" onClick={chat.open}>{chat.name} ↗</button> : 'a chat that is not open here'
        : 'Kept in the run log'}</Fact>
    </div>
  </div>
}

function OpenedRun({ workflowId, workspacePath, script, folder, task, codeSteps, cost, costKnown, detail, onAsk }: {
  workflowId: string
  /** The task this run executed, when the page can tell. */
  task?: string
  /** The steps written in each Python file of the workflow. */
  codeSteps: Record<string, CrewTaskStep[]>
  workspacePath: string
  script: boolean
  folder: RunFolderInfo
  cost?: number
  /** The run totals have been read, so a missing cost means none. */
  costKnown: boolean
  detail: RunsView['detail']
  /** Asks this Crew's chat about the run (a step, or resuming it). */
  onAsk?: (message: string) => void
}) {
  const { records, cursor, error, loading, loadMore } = useRunInspections(workspacePath, folder.name, folder.metadata?.execution_id, folder.metadata?.status)
  const outline = useScriptOutline(workspacePath, script)
  const fetchedEvidence = useRunEvidence(workspacePath, folder.name, folder.metadata?.status)
  // The run's own metadata keeps the latest checks and messages too: used when the read returns none.
  const evidence: RunEvidenceItem[] = fetchedEvidence.length ? fetchedEvidence : (folder.metadata?.python_evidence ?? []).map(item => ({ kind: item.kind, at: item.at, name: item.name, ok: item.ok, detail: item.detail, source_call: item.source_call, step_execution_id: item.step_execution_id, step_name: item.step_name }))
  const persistedSteps = Object.values(folder.metadata?.python_steps ?? {})
  const lines = runStepLines(records, outline, persistedSteps)
  // A script's own run is recorded as one wrapper line named after the workflow; its real steps follow.
  const visibleLines = script ? lines.filter(line => line.record?.inspection.step_id !== workflowId) : lines
  // A script run of a known task lists every step of that task's code: each with what the run recorded, or "Not run".
  const taskRows = script && task && records.length === 0 ? taskStepRows(codeSteps[taskFileName(task)] ?? [], [...persistedSteps].sort((a, b) => a.started_at.localeCompare(b.started_at))) : []
  const useTaskRows = taskRows.length > 0
  const checkLines = stepChecks(evidence)
  const checks = evidence.filter(item => item.kind === 'check')
  const messages = evidence.filter(item => item.kind === 'notify')
  // The one opened run's step costs, read for that run only.
  const stepCosts = useCostsData({ workspacePath, selectedRunFolder: folder.name, runOnly: true }).runCosts.find(run => run.runFolder === folder.name)?.costSummary?.stepCosts ?? []
  const [target, setTarget] = useState<ExecutionInspectionTarget | null>(null)
  const stepCost = (record: WorkspaceStepInspection) => stepCosts.find(step => (record.inspection.step_id && step.stepID === record.inspection.step_id) || step.stepTitle === record.inspection.name)?.totalCost
  const meta = folder.metadata
  const costRows = stepCosts.map(step => ({ title: step.stepTitle || step.stepID || 'Step', cost: step.totalCost ?? 0 }))
  const started = startedAt(folder)
  // #3618: a run that used parallel() opens on its timeline; any run with recorded steps can switch. Narrow screens
  // always get the list.
  const ranTogether = persistedSteps.some(step => step.parallel_group)
  const [layout, setLayout] = useState<'timeline' | 'list' | null>(null)
  const shown = layout ?? (ranTogether ? 'timeline' : 'list')
  const timeline = script && persistedSteps.length > 0 && shown === 'timeline'
  const listClass = timeline ? 'md:hidden' : ''
  // With the List/Timeline switch, its row is the Steps heading on wide screens.
  const headingClass = script && persistedSteps.length > 0 ? 'md:hidden' : ''
  // #6485: each agent() call shows what its agent did, under the step it ran in. Calls outside a shown step (and, on
  // the timeline, every call) are listed after the steps.
  const agents = Object.values(meta?.python_agents ?? {}).sort((a, b) => a.started_at.localeCompare(b.started_at))
  const agentsIn = (stepId?: string) => stepId ? agents.filter(agent => agent.step_execution_id === stepId) : []
  const shownStepIds = new Set(persistedSteps.map(step => step.id))
  const looseAgents = agents.filter(agent => !agent.step_execution_id || !shownStepIds.has(agent.step_execution_id))
  const activity = (list: typeof agents) => list.map(agent => <CrewAgentActivity key={agent.id} workspacePath={workspacePath} runFolder={folder.name} agent={agent} />)
  return <div className="-mx-4 -my-3 space-y-1 py-2">
    {error && <p role="alert" className="px-4 py-3 text-xs text-destructive">{error}</p>}
    {script
      ? <RunFacts workspacePath={workspacePath} folder={folder} cost={cost} costKnown={costKnown} steps={costRows} onAsk={onAsk} />
      : <>
        {detail === 'costs' && <CrewRunCost total={cost} known={costKnown} steps={costRows} />}
        {detail === 'log' && <CrewRunLog workspacePath={workspacePath} runFolder={folder.name} />}
      </>}
    {script && persistedSteps.length > 0 && <div className="hidden items-center justify-between px-4 pt-3 md:flex">
      <p className="text-xs font-semibold">Steps{task ? ` of ${task}` : ''}</p>
      <div className="flex gap-1">
        <RowButton pressed={shown === 'list'} onClick={() => setLayout('list')}>List</RowButton>
        <RowButton pressed={shown === 'timeline'} onClick={() => setLayout('timeline')}>Timeline</RowButton>
      </div>
    </div>}
    {timeline && <div className="hidden md:block"><CrewRunTimeline steps={persistedSteps}
      costOf={step => stepCosts.find(item => item.stepID === step.id || item.stepTitle === step.name)?.totalCost}
      onAskStep={onAsk ? step => onAsk(`Tell me what the step "${step.name}" did in the run "${folder.name}".`) : undefined}
      onAskResume={onAsk ? step => onAsk(`Resume the run "${folder.name}". Only the failed part "${step.name}" should run again; keep the other results.`) : undefined} /></div>}
    <div className={listClass}>
    {useTaskRows && <p className={`px-4 pt-3 text-xs font-semibold ${headingClass}`}>Steps{task ? ` of ${task}` : ''}</p>}
    {useTaskRows && taskRows.map((row, index) => {
      const step = row.recorded
      const waiting = meta?.status === 'running' ? 'Waiting to start' : undefined
      return <div key={row.key} className="px-4 py-1.5"><CrewRunStepCard title={row.title} kind={row.kind} description={row.description} position={`Step ${index + 1} of ${taskRows.length}`}
        state={step ? stepDot(step.status) : 'idle'}
        when={step ? [whenLabel(step.started_at), step.duration_ms !== undefined ? formatDuration(step.duration_ms) : ''].filter(Boolean).join(' · ') : waiting}
        checks={step ? checkLines.get(step.id) : undefined} detail={step?.detail} />{activity(agentsIn(step?.id))}</div>
    })}
    {!useTaskRows && visibleLines.length > 0 && <p className={`px-4 pt-3 text-xs font-semibold ${headingClass}`}>Steps</p>}
    {!useTaskRows && visibleLines.map(line => {
      const record = line.record
      const step = line.persisted
      if (step) return <div key={line.key} className="px-4 py-1.5"><CrewRunStepCard title={line.title} kind={line.kind} state={stepDot(step.status)}
        when={[whenLabel(step.started_at), step.duration_ms !== undefined ? formatDuration(step.duration_ms) : ''].filter(Boolean).join(' · ')} checks={checkLines.get(step.id)} detail={step.detail} />{activity(agentsIn(step.id))}</div>
      if (!record) return <PageRow key={line.key} lead={<RunDot state="idle" />} title={line.title} lines={[meta?.status === 'running' ? 'Not started yet' : 'Not reached']} />
      const spent = stepCost(record)
      const isOpen = target?.execution_id === record.inspection.execution_id && target.session_id === record.inspection.session_id
      return <PageRow key={line.key} lead={<RunDot state={stepDot(record.status)} />} title={<>{line.title}<AiStepTag kind={line.kind} /></>}
        lines={[[whenLabel(record.inspection.started_at), record.duration].filter(Boolean).join(' · '), checkLines.get(record.inspection.execution_id)]} aside={spent ? formatCost(spent) : undefined}
        open={isOpen} onToggle={() => setTarget(isOpen ? null : record.inspection)}>
        <div className="h-[60vh] min-h-72 overflow-hidden rounded-lg border border-border bg-background"><Suspense fallback={<p className="p-3 text-xs text-muted-foreground">Loading…</p>}><Inspect target={record.inspection} /></Suspense></div>
      </PageRow>
    })}
    </div>
    {timeline && agents.length > looseAgents.length && <div className="hidden space-y-1 px-4 py-1.5 md:block">
      <p className="text-xs font-semibold">What the AI steps did</p>
      {activity(agents.filter(agent => !looseAgents.includes(agent)))}
    </div>}
    {looseAgents.length > 0 && <div className="space-y-1 px-4 py-1.5">
      <p className="text-xs font-semibold">{persistedSteps.length ? 'AI steps outside a step' : 'AI steps'}</p>
      {activity(looseAgents)}
    </div>}
    {!!meta?.python_resume_calls?.length && <>
      <p className="px-4 pt-3 text-xs font-semibold">Calls during Resume</p>
      {meta.python_resume_calls.map((call, index) => <PageRow key={`resume:${index}`} title={call.key} lines={[call.reused ? 'Reused saved result' : 'Ran again']} aside={whenLabel(call.at)} />)}
    </>}
    {Object.values(meta?.python_asks ?? {}).map(ask => <AskRow key={ask.id} ask={ask} />)}
    {checks.length > 0 && <>
      <p className="px-4 pt-3 text-xs font-semibold">Checks</p>
      {checks.map((item, index) => <PageRow key={`check:${index}`} lead={<RunDot state={item.ok === false ? 'stopped' : 'finished'} />} title={item.name || 'Check'} lines={[item.detail]} aside={whenLabel(item.at)} />)}
    </>}
    {messages.length > 0 && <>
      <p className="px-4 pt-3 text-xs font-semibold">Messages</p>
      {messages.map((item, index) => <PageRow key={`notify:${index}`} title={item.detail} aside={whenLabel(item.at)} />)}
    </>}
    {cursor && <div className="px-4 py-3"><RowButton disabled={loading} onClick={loadMore}>{loading ? 'Loading…' : 'Load more steps'}</RowButton></div>}
    {script && <>
      <CrewRunFiles workspacePath={workspacePath} runFolder={folder.name} />
      <CrewRunLog workspacePath={workspacePath} runFolder={folder.name} />
    </>}
    {meta?.status === 'failed' && !loading && visibleLines.length === 0 && <p role="alert" className="px-4 py-3 text-xs text-red-600 dark:text-red-400">This run stopped.</p>}
    {!loading && records.length === 0 && persistedSteps.length === 0 && <p className="px-4 py-3 text-xs text-muted-foreground">No step records were saved for this run. The full log may still be available.</p>}
  </div>
}
