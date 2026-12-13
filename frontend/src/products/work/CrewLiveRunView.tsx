import { useEffect, useMemo, useRef, useState } from 'react'
import { ExternalLink } from 'lucide-react'
import { runAgentActivityApi, type AgentActivityItem } from '../../api/runAgentActivity'
import { runEvidenceApi, type RunEvidenceItem } from '../../api/runEvidence'
import { crewTaskStepsApi, type CrewTaskStep } from '../../api/crewTaskSteps'
import { crewScriptGraphApi } from '../../api/crewScriptGraph'
import type { RelaySourceGraph } from '../../components/workflow/relayGraphAnnotations'
import type { RunFolderInfo, RunPythonAgent, RunPythonStep } from '../../services/api-types'
import { formatCost, formatDuration } from '../../components/workflow/costs/helpers'
import { requestOpenProjectFile } from '../../utils/projectFileLinks'
import { mergeAgentActivity } from './CrewAgentActivity'
import { CrewRunFiles } from './CrewRunFiles'
import { CrewRunLog } from './CrewRunLog'
import { runTaskName, taskFileName, taskStepRows } from './CrewWorkflowTasks'
import { runState } from './runDescriptions'

const ACTIVITY_POLL_MS = 2_000

export type LiveStepStatus = 'running' | 'done' | 'failed' | 'waiting'

export type LiveStepItem = {
  id: string
  num: string
  title: string
  kind: 'script' | 'agent'
  status: LiveStepStatus
  duration?: string
  summary?: string
  description?: string
  parallelGroup?: string
  step?: RunPythonStep
  agents: RunPythonAgent[]
}

function toStepStatus(raw?: string): LiveStepStatus {
  if (raw === 'running') return 'running'
  if (raw === 'completed' || raw === 'succeeded' || raw === 'finished') return 'done'
  if (raw === 'failed' || raw === 'error') return 'failed'
  return 'waiting'
}

function stepDurationText(step?: RunPythonStep, agents: RunPythonAgent[] = []): string | undefined {
  if (step?.duration_ms !== undefined && step.duration_ms > 0) return formatDuration(step.duration_ms)
  const agentDuration = agents.reduce((sum, item) => sum + (item.duration_ms ?? 0), 0)
  if (agentDuration > 0) return formatDuration(agentDuration)
  if (step?.status === 'running' || agents.some(item => item.status === 'running')) {
    const startIso = step?.started_at || agents[0]?.started_at
    if (startIso) {
      const elapsed = Date.now() - new Date(startIso).getTime()
      if (!Number.isNaN(elapsed) && elapsed >= 0) return `${formatDuration(elapsed)}…`
    }
    return 'running…'
  }
  return undefined
}

/**
 * Builds the ordered step rail for a Python workflow run (#7543): combines planned code steps (so unreached steps show
 * as Waiting / Not run), recorded python_steps, and python_agents (including any loose agent() calls outside a @step).
 */
export function buildLiveRunSteps(
  folder: RunFolderInfo,
  codeSteps: Record<string, CrewTaskStep[]>,
  outline: RelaySourceGraph | null,
  tasks: string[],
): LiveStepItem[] {
  const meta = folder.metadata
  const isRunning = runState(meta) === 'running'
  const persistedSteps = Object.values(meta?.python_steps ?? {}).sort((a, b) => a.started_at.localeCompare(b.started_at))
  const allAgents = Object.values(meta?.python_agents ?? {}).sort((a, b) => a.started_at.localeCompare(b.started_at))
  const attachedAgentIds = new Set<string>()
  const agentsForStep = (step?: RunPythonStep): RunPythonAgent[] => {
    if (!step) return []
    const matched = allAgents.filter(agent => agent.step_execution_id === step.id || agent.step_execution_id === step.execution_id)
    for (const agent of matched) attachedAgentIds.add(agent.id)
    return matched
  }

  const task = runTaskName(tasks, meta)
  const taskFileSteps = task ? (codeSteps[taskFileName(task)] ?? []) : []
  const items: LiveStepItem[] = []

  if (taskFileSteps.length > 0) {
    const rows = taskStepRows(taskFileSteps, persistedSteps)
    rows.forEach((row, idx) => {
      const step = row.recorded
      const agents = agentsForStep(step)
      const status = step ? toStepStatus(step.status) : 'waiting'
      const kind: 'script' | 'agent' = agents.length > 0 || row.kind === 'agent' ? 'agent' : 'script'
      const activeAgent = agents.find(item => item.status === 'running') ?? agents.find(item => item.status === 'failed') ?? agents[agents.length - 1]
      const summary = step?.detail
        || activeAgent?.detail
        || (status === 'running' ? (activeAgent?.name ? `${activeAgent.name} working…` : 'Working…')
          : status === 'waiting' ? (isRunning ? 'Waiting to start' : 'Not run') : undefined)
      items.push({
        id: step?.id || row.key,
        num: String(idx + 1),
        title: row.title,
        kind,
        status,
        duration: stepDurationText(step, agents),
        summary,
        description: row.description,
        parallelGroup: step?.parallel_group,
        step,
        agents,
      })
    })
  } else {
    const usedSteps = new Set<RunPythonStep>()
    const outlineNodes = (outline?.nodes ?? []).filter(node => !node.id.startsWith('other-') && (node.type === 'script' || node.type === 'agent'))
    let idx = 0
    for (const node of outlineNodes) {
      const matched = persistedSteps.filter(step => !usedSteps.has(step) && step.source_call && step.source_call === node.call)
      if (matched.length === 0) {
        idx += 1
        items.push({
          id: `outline:${node.id}`,
          num: String(idx),
          title: node.label,
          kind: node.type === 'agent' ? 'agent' : 'script',
          status: 'waiting',
          summary: isRunning ? 'Waiting to start' : 'Not reached',
          agents: [],
        })
        continue
      }
      for (const step of matched) {
        usedSteps.add(step)
        idx += 1
        const agents = agentsForStep(step)
        const status = toStepStatus(step.status)
        const kind: 'script' | 'agent' = agents.length > 0 || node.type === 'agent' ? 'agent' : 'script'
        const activeAgent = agents.find(item => item.status === 'running') ?? agents[agents.length - 1]
        items.push({
          id: step.id,
          num: String(idx),
          title: matched.length === 1 ? node.label : step.name,
          kind,
          status,
          duration: stepDurationText(step, agents),
          summary: step.detail || activeAgent?.detail || (status === 'running' ? 'Working…' : undefined),
          parallelGroup: step.parallel_group,
          step,
          agents,
        })
      }
    }
    for (const step of persistedSteps) {
      if (usedSteps.has(step)) continue
      idx += 1
      const agents = agentsForStep(step)
      const status = toStepStatus(step.status)
      const activeAgent = agents.find(item => item.status === 'running') ?? agents[agents.length - 1]
      items.push({
        id: step.id,
        num: String(idx),
        title: step.name,
        kind: agents.length > 0 ? 'agent' : 'script',
        status,
        duration: stepDurationText(step, agents),
        summary: step.detail || activeAgent?.detail || (status === 'running' ? 'Working…' : undefined),
        parallelGroup: step.parallel_group,
        step,
        agents,
      })
    }
  }

  // Include any agent() calls that ran outside a @step decorator so they are first-class in the rail.
  const looseAgents = allAgents.filter(agent => !attachedAgentIds.has(agent.id))
  for (const agent of looseAgents) {
    items.push({
      id: `agent:${agent.id}`,
      num: String(items.length + 1),
      title: agent.name || 'AI step',
      kind: 'agent',
      status: toStepStatus(agent.status),
      duration: stepDurationText(undefined, [agent]),
      summary: agent.detail || (agent.status === 'running' ? 'Working…' : undefined),
      agents: [agent],
    })
  }

  return items
}

function pickInitialStepId(steps: LiveStepItem[]): string | undefined {
  return steps.find(step => step.status === 'running')?.id
    ?? steps.find(step => step.status === 'failed')?.id
    ?? [...steps].reverse().find(step => step.kind === 'agent' && step.status !== 'waiting')?.id
    ?? [...steps].reverse().find(step => step.status !== 'waiting')?.id
    ?? steps[0]?.id
}

function dotClasses(status: LiveStepStatus): string {
  switch (status) {
    case 'running': return 'bg-amber-500 animate-pulse'
    case 'done': return 'bg-emerald-500'
    case 'failed': return 'bg-destructive'
    default: return 'border border-muted-foreground/50 bg-transparent'
  }
}

function formatClock(iso: string): string {
  const at = new Date(iso)
  return Number.isNaN(at.getTime()) ? '' : at.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit' })
}

function LiveAgentStream({ workspacePath, runFolder, agent }: { workspacePath: string; runFolder: string; agent: RunPythonAgent }) {
  const live = agent.status === 'running'
  const [items, setItems] = useState<AgentActivityItem[]>([])
  const [loaded, setLoaded] = useState(false)
  const [error, setError] = useState('')
  const [retryTick, setRetryTick] = useState(0)
  const [expandedTools, setExpandedTools] = useState<Set<string>>(() => new Set())
  const offsetRef = useRef(0)

  useEffect(() => {
    setItems([])
    setLoaded(false)
    setError('')
    setExpandedTools(new Set())
    offsetRef.current = 0
  }, [workspacePath, runFolder, agent.id])

  useEffect(() => {
    let active = true
    let timer: ReturnType<typeof setTimeout> | undefined
    const read = async () => {
      try {
        const page = await runAgentActivityApi.get(workspacePath, runFolder, agent.id, offsetRef.current)
        if (!active) return
        offsetRef.current = page.next
        if (page.items.length > 0) {
          setItems(existing => mergeAgentActivity(existing, page.items))
          // Auto-expand any failed tool call so errors are immediately readable without an extra click.
          const errored = page.items.filter(item => item.kind === 'tool' && item.status === 'error' && item.id).map(item => item.id!)
          if (errored.length > 0) {
            setExpandedTools(prev => {
              const next = new Set(prev)
              errored.forEach(id => next.add(id))
              return next
            })
          }
        }
        setError('')
        setLoaded(true)
      } catch {
        if (active) setError("Couldn't load live agent activity. The run is still active — try again or open the full conversation.")
      }
      if (active && live) timer = setTimeout(() => { void read() }, ACTIVITY_POLL_MS)
    }
    void read()
    return () => { active = false; clearTimeout(timer) }
  }, [workspacePath, runFolder, agent.id, live, retryTick])

  const asked = items.filter(item => item.kind === 'asked')
  const timeline = items.filter(item => item.kind !== 'asked')
  const runningTool = timeline.find(item => item.kind === 'tool' && item.status === 'running')
  const toolCount = timeline.filter(item => item.kind === 'tool').length
  const transcriptPath = `${workspacePath}/runs/${runFolder}/logs/helpers/${agent.id}-provider.log`

  const toggleTool = (key: string) => {
    setExpandedTools(prev => {
      const next = new Set(prev)
      if (!next.delete(key)) next.add(key)
      return next
    })
  }

  return <div data-testid="live-agent-stream" className="space-y-3">
    <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-muted-foreground">
      <span className="tabular-nums">
        {agent.name ? `${agent.name} · ` : ''}
        {live ? 'Working now' : agent.status === 'failed' ? 'Stopped with error' : 'Finished'}
        {loaded ? ` · ${toolCount} tool${toolCount === 1 ? '' : 's'}` : ''}
        {agent.duration_ms ? ` · ${formatDuration(agent.duration_ms)}` : ''}
      </span>
      <button
        type="button"
        onClick={() => requestOpenProjectFile({ path: transcriptPath }, true)}
        className="inline-flex items-center gap-1 font-medium text-primary hover:underline"
      >
        Full conversation <ExternalLink aria-hidden="true" className="h-3 w-3" />
      </button>
    </div>

    {error && (
      <div role="alert" className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-destructive/40 bg-destructive/5 px-3 py-2 text-xs text-destructive">
        <span>{error}</span>
        <button type="button" onClick={() => setRetryTick(v => v + 1)} className="rounded-md border border-destructive/40 bg-card px-2.5 py-1 font-medium hover:bg-muted">Try again</button>
      </div>
    )}

    {asked.length > 0 && (
      <details className="rounded-lg border border-border bg-muted/40 text-xs">
        <summary className="flex cursor-pointer list-none items-center gap-1.5 px-3 py-2 text-muted-foreground [&::-webkit-details-marker]:hidden">
          <span className="shrink-0 whitespace-nowrap font-medium text-foreground">Given to {agent.name || 'this agent'}:</span>
          <span className="truncate">{asked.map(item => item.text).join(' ')}</span>
        </summary>
        <div className="border-t border-dashed border-border px-3 py-2 whitespace-pre-wrap break-words text-foreground/90">
          {asked.map(item => item.text).join('\n\n')}
        </div>
      </details>
    )}

    {!error && !loaded && (
      <div className="space-y-2 py-2">
        <div className="h-8 w-2/3 animate-pulse rounded-md bg-muted" />
        <div className="h-10 animate-pulse rounded-md bg-muted" />
      </div>
    )}

    {!error && loaded && timeline.length === 0 && (
      <p className="py-2 text-xs text-muted-foreground">{live ? 'Starting… waiting for the agent’s first action.' : 'No tool calls or messages were recorded for this agent.'}</p>
    )}

    <div className="space-y-2">
      {timeline.map((item, idx) => {
        if (item.kind === 'said') {
          return (
            <div key={`say:${idx}`} className="rounded-lg border-l-[3px] border-violet-500/65 bg-muted/45 px-3 py-2 text-[13.5px] leading-relaxed">
              <time className="mb-0.5 block text-[11px] tabular-nums text-muted-foreground">{formatClock(item.at)}{agent.name ? ` · ${agent.name}` : ''}</time>
              <p className="whitespace-pre-wrap break-words">{item.text}</p>
            </div>
          )
        }
        const key = item.id || `tool:${idx}`
        const isOpen = expandedTools.has(key)
        const isErr = item.status === 'error'
        const isToolRunning = item.status === 'running'
        const hasBody = Boolean(item.result || (item.text && item.text.length > 60))
        const borderTone = isErr
          ? 'border-destructive/50 bg-destructive/5'
          : isToolRunning
            ? 'border-amber-500/50 bg-amber-500/5'
            : 'border-border bg-background/60'
        const dotTone = isErr ? 'bg-destructive' : isToolRunning ? 'bg-amber-500 animate-pulse' : 'bg-emerald-500'
        return (
          <div key={key} className={`overflow-hidden rounded-lg border ${borderTone}`}>
            <button
              type="button"
              aria-expanded={hasBody ? isOpen : undefined}
              onClick={() => hasBody && toggleTool(key)}
              className={`flex w-full min-w-0 items-center gap-2 px-3 py-2 text-left text-xs ${hasBody ? 'hover:bg-muted/50' : 'cursor-default'}`}
            >
              <span aria-hidden="true" className={`h-2 w-2 shrink-0 rounded-full ${dotTone}`} />
              <span className="shrink-0 font-semibold text-foreground">{item.tool || 'tool'}</span>
              {item.text && (
                <code className="max-w-[260px] truncate rounded bg-muted px-1.5 py-0.5 font-mono text-[11px] text-foreground/90" title={item.text}>
                  {item.text}
                </code>
              )}
              <span className={`ml-auto truncate text-[11px] ${isErr ? 'font-medium text-destructive' : 'text-muted-foreground'}`}>
                {isToolRunning ? 'running…' : item.result || formatClock(item.at)}
              </span>
            </button>
            {hasBody && isOpen && (
              <div className="border-t border-dashed border-border bg-card px-3 py-2 font-mono text-[11.5px] leading-relaxed whitespace-pre-wrap break-words text-foreground/90">
                {item.text && item.text.length > 60 && <div className="mb-1 text-muted-foreground">Input: {item.text}</div>}
                {item.result && <div>{item.result}</div>}
              </div>
            )}
          </div>
        )
      })}
    </div>

    {agent.status === 'failed' && agent.detail && (
      <div role="alert" className="rounded-lg border border-destructive/40 bg-destructive/5 px-3 py-2 text-xs text-destructive whitespace-pre-wrap break-words">
        {agent.detail}
      </div>
    )}

    {live && (
      <div className="flex items-center gap-2 rounded-lg bg-amber-500/10 px-3 py-2 text-xs font-medium text-amber-600 dark:text-amber-400">
        <span aria-hidden="true" className="h-2 w-2 animate-pulse rounded-full bg-amber-500" />
        <span>Agent is working… {runningTool?.tool ? `waiting for ${runningTool.tool}` : 'thinking'}</span>
      </div>
    )}
  </div>
}

/**
 * Split Step Rail + Live Agent Activity view for a Python workflow run (#7543).
 */
export function CrewLiveRunView({
  workspacePath,
  folder,
  tasks,
  stepCostById,
}: {
  workspacePath: string
  folder: RunFolderInfo
  tasks: string[]
  stepCostById?: Map<string, number>
}) {
  const [codeSteps, setCodeSteps] = useState<Record<string, CrewTaskStep[]>>(() => crewTaskStepsApi.peek(workspacePath) ?? {})
  const [outline, setOutline] = useState<RelaySourceGraph | null>(null)
  const [evidence, setEvidence] = useState<RunEvidenceItem[]>([])
  const [manualStepId, setManualStepId] = useState<string | null>(null)
  const [activeAgentIndex, setActiveAgentIndex] = useState(0)

  // Reset manual step selection when switching to a different run folder.
  useEffect(() => { setManualStepId(null); setActiveAgentIndex(0) }, [workspacePath, folder.name])

  useEffect(() => {
    let active = true
    crewTaskStepsApi.get(workspacePath).then(files => { if (active) setCodeSteps(files) }).catch(() => undefined)
    crewScriptGraphApi.get(workspacePath).then(graph => { if (active) setOutline(graph.nodes.length && !graph.errors.length ? graph : null) }).catch(() => undefined)
    return () => { active = false }
  }, [workspacePath])

  useEffect(() => {
    let active = true
    runEvidenceApi.get(workspacePath, folder.name).then(items => { if (active) setEvidence(items) }).catch(() => { if (active) setEvidence([]) })
    return () => { active = false }
  }, [workspacePath, folder.name, folder.metadata?.status])

  const steps = useMemo(
    () => buildLiveRunSteps(folder, codeSteps, outline, tasks),
    [folder, codeSteps, outline, tasks],
  )

  const selectedStepId = (manualStepId && steps.some(step => step.id === manualStepId))
    ? manualStepId
    : pickInitialStepId(steps)
  const selectedStep = steps.find(step => step.id === selectedStepId) ?? steps[0]

  useEffect(() => {
    if (!selectedStep) return
    const focusIdx = selectedStep.agents.findIndex(item => item.status === 'running' || item.status === 'failed')
    setActiveAgentIndex(focusIdx >= 0 ? focusIdx : Math.max(0, selectedStep.agents.length - 1))
  }, [selectedStep?.id])

  const allEvidence: RunEvidenceItem[] = evidence.length > 0
    ? evidence
    : (folder.metadata?.python_evidence ?? []).map(item => ({
      kind: item.kind, at: item.at, name: item.name, ok: item.ok, detail: item.detail,
      source_call: item.source_call, step_execution_id: item.step_execution_id, step_name: item.step_name,
    }))

  const doneCount = steps.filter(step => step.status === 'done').length
  const runIsActive = runState(folder.metadata) === 'running'

  // Group consecutive steps that share a parallel_group into one visual bracket.
  const railGroups: Array<{ parallel?: string; items: LiveStepItem[] }> = []
  for (const step of steps) {
    const last = railGroups[railGroups.length - 1]
    if (step.parallelGroup && last?.parallel === step.parallelGroup) {
      last.items.push(step)
    } else if (step.parallelGroup) {
      railGroups.push({ parallel: step.parallelGroup, items: [step] })
    } else {
      railGroups.push({ items: [step] })
    }
  }

  const renderStepButton = (step: LiveStepItem) => {
    const isSelected = step.id === selectedStep?.id
    const subTone = step.status === 'running'
      ? 'font-medium text-amber-600 dark:text-amber-400'
      : step.status === 'failed'
        ? 'text-destructive'
        : 'text-muted-foreground'
    const subLine = [step.duration, step.summary].filter(Boolean).join(' · ')
    return (
      <button
        key={step.id}
        type="button"
        data-testid={`live-step-${step.id}`}
        onClick={() => setManualStepId(step.id)}
        aria-current={isSelected ? 'step' : undefined}
        className={`flex w-full min-w-0 items-start gap-2.5 rounded-lg border px-2.5 py-2 text-left transition-colors ${
          isSelected
            ? 'border-primary/45 bg-primary/5'
            : 'border-transparent hover:bg-muted/65'
        }`}
      >
        <span aria-hidden="true" className={`mt-1.5 h-2 w-2 shrink-0 rounded-full ${dotClasses(step.status)}`} />
        <span className="min-w-0 flex-1">
          <span className="flex min-w-0 items-center gap-1.5">
            <span className="truncate text-[13px] font-medium text-foreground" title={step.title}>
              {step.num}. {step.title}
            </span>
            <span className={`shrink-0 rounded-full border px-1.5 text-[10px] font-semibold leading-4 ${
              step.kind === 'agent'
                ? 'border-violet-500/35 bg-violet-500/10 text-violet-600 dark:text-violet-400'
                : 'border-border bg-muted text-muted-foreground'
            }`}>
              {step.kind === 'agent' ? 'AI' : 'Python'}
            </span>
          </span>
          {subLine && (
            <span className={`mt-0.5 block truncate text-[11.5px] tabular-nums ${subTone}`}>
              {subLine}
            </span>
          )}
        </span>
      </button>
    )
  }

  if (steps.length === 0) {
    return (
      <div className="space-y-3">
        <div className="rounded-xl border border-border bg-card p-5 text-sm text-muted-foreground">
          {runIsActive
            ? 'This run just started — steps and agent activity will appear here as soon as the first step begins.'
            : 'No individual step records were saved for this run. Check the run files or log below.'}
        </div>
        <div className="rounded-xl border border-border bg-card">
          <CrewRunFiles workspacePath={workspacePath} runFolder={folder.name} />
          <CrewRunLog workspacePath={workspacePath} runFolder={folder.name} />
        </div>
      </div>
    )
  }

  const selectedIndex = selectedStep ? steps.indexOf(selectedStep) : -1
  const previousStep = selectedIndex > 0 ? steps[selectedIndex - 1] : undefined
  const selectedStepEvidence = selectedStep?.step
    ? allEvidence.filter(item => item.step_execution_id === selectedStep.step?.id || item.step_execution_id === selectedStep.step?.execution_id || item.step_name === selectedStep.title)
    : []
  const selectedCost = selectedStep
    ? (stepCostById?.get(selectedStep.step?.id ?? '') ?? stepCostById?.get(selectedStep.title))
    : undefined
  const activeAgent = selectedStep?.agents[activeAgentIndex] ?? selectedStep?.agents[0]

  return (
    <div data-testid="crew-live-run-view" className="grid grid-cols-1 items-start gap-4 md:grid-cols-[270px_minmax(0,1fr)]">
      {/* Left: Step rail */}
      <section aria-label="Workflow steps" className="overflow-hidden rounded-xl border border-border bg-card">
        <div className="flex items-center justify-between border-b border-border px-3.5 py-2.5 text-xs font-semibold">
          <span>Steps</span>
          <span className="font-normal tabular-nums text-muted-foreground">{doneCount} of {steps.length} done</span>
        </div>
        <div className="space-y-1 p-2">
          {railGroups.map((group, idx) => group.parallel && group.items.length > 1 ? (
            <div key={`par:${group.parallel}:${idx}`} className="space-y-1 rounded-lg border border-dashed border-border bg-muted/35 p-1.5">
              <p className="px-1 text-[10.5px] font-semibold uppercase tracking-wide text-muted-foreground">
                {group.items.some(item => item.status === 'running') ? 'Running in parallel' : 'Ran in parallel'}
              </p>
              {group.items.map(renderStepButton)}
            </div>
          ) : (
            group.items.map(renderStepButton)
          ))}
        </div>
      </section>

      {/* Right: Selected step & live agent activity */}
      {selectedStep && (
        <section aria-label="Selected step activity" className="overflow-hidden rounded-xl border border-border bg-card">
          <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border px-4 py-3">
            <div className="flex min-w-0 items-center gap-2">
              <span aria-hidden="true" className={`h-2 w-2 shrink-0 rounded-full ${dotClasses(selectedStep.status)}`} />
              <h2 className="truncate text-[14.5px] font-semibold text-foreground">{selectedStep.title}</h2>
              <span className={`shrink-0 rounded-full border px-2 text-[10px] font-semibold leading-4 ${
                selectedStep.kind === 'agent'
                  ? 'border-violet-500/35 bg-violet-500/10 text-violet-600 dark:text-violet-400'
                  : 'border-border bg-muted text-muted-foreground'
              }`}>
                {selectedStep.kind === 'agent' ? 'AI agent' : 'Python step'}
              </span>
            </div>
            <div className="flex flex-wrap items-center gap-2.5 text-xs tabular-nums text-muted-foreground">
              <span>
                {selectedStep.status === 'running' ? 'Working now'
                  : selectedStep.status === 'done' ? `Finished${selectedStep.duration ? ` in ${selectedStep.duration}` : ''}`
                    : selectedStep.status === 'failed' ? `Failed${selectedStep.duration ? ` after ${selectedStep.duration}` : ''}`
                      : 'Not started yet'}
              </span>
              {selectedCost !== undefined && selectedCost > 0 && <span>{formatCost(selectedCost)}</span>}
            </div>
          </div>

          <div className="p-4">
            {selectedStep.status === 'waiting' ? (
              <div className="space-y-1.5 text-sm">
                <p className="font-medium text-foreground">
                  {runIsActive
                    ? `Waiting for ${previousStep ? `Step ${previousStep.num} (${previousStep.title})` : 'the previous step'}`
                    : 'Not run'}
                </p>
                {selectedStep.description && <p className="text-xs text-muted-foreground">{selectedStep.description}</p>}
              </div>
            ) : selectedStep.agents.length > 0 && activeAgent ? (
              <div className="space-y-3">
                {selectedStep.agents.length > 1 && (
                  <div className="flex flex-wrap gap-1.5" role="tablist" aria-label="Agents in this step">
                    {selectedStep.agents.map((agent, idx) => (
                      <button
                        key={agent.id}
                        type="button"
                        role="tab"
                        aria-selected={idx === activeAgentIndex}
                        onClick={() => setActiveAgentIndex(idx)}
                        className={`inline-flex items-center gap-1.5 rounded-full border px-2.5 py-1 text-xs font-medium ${
                          idx === activeAgentIndex
                            ? 'border-primary/50 bg-primary/10 text-primary'
                            : 'border-border bg-background text-muted-foreground hover:bg-muted'
                        }`}
                      >
                        <span aria-hidden="true" className={`h-1.5 w-1.5 rounded-full ${dotClasses(toStepStatus(agent.status))}`} />
                        {agent.name || `Agent ${idx + 1}`}
                      </button>
                    ))}
                  </div>
                )}
                <LiveAgentStream workspacePath={workspacePath} runFolder={folder.name} agent={activeAgent} />
              </div>
            ) : (
              <div className="space-y-3">
                {selectedStep.description && <p className="text-xs text-muted-foreground">{selectedStep.description}</p>}
                {selectedStep.step?.detail && (
                  <p className={`whitespace-pre-wrap break-words rounded-lg border px-3 py-2 text-xs ${
                    selectedStep.status === 'failed'
                      ? 'border-destructive/40 bg-destructive/5 text-destructive'
                      : 'border-border bg-muted/40 text-foreground'
                  }`}>
                    {selectedStep.step.detail}
                  </p>
                )}
                {selectedStepEvidence.length > 0 && (
                  <div className="divide-y divide-dashed divide-border rounded-lg border border-border px-3">
                    {selectedStepEvidence.map((item, idx) => (
                      <div key={`${item.kind}:${idx}`} className="flex items-start gap-2 py-2 text-xs">
                        <span aria-hidden="true" className={`mt-1 h-2 w-2 shrink-0 rounded-full ${item.ok === false ? 'bg-destructive' : 'bg-emerald-500'}`} />
                        <div className="min-w-0 flex-1">
                          {item.name && <span className="font-medium text-foreground">{item.name}: </span>}
                          <span className="text-foreground/90">{item.detail}</span>
                        </div>
                        <time className="shrink-0 tabular-nums text-[11px] text-muted-foreground">{formatClock(item.at)}</time>
                      </div>
                    ))}
                  </div>
                )}
                <div className="-mx-4 border-t border-border pt-1">
                  <CrewRunFiles workspacePath={workspacePath} runFolder={folder.name} />
                  <CrewRunLog workspacePath={workspacePath} runFolder={folder.name} />
                </div>
              </div>
            )}
          </div>
        </section>
      )}
    </div>
  )
}
