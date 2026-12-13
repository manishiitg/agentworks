import { useEffect, useMemo, useRef, useState, type MouseEvent as ReactMouseEvent } from 'react'
import { ChevronRight, FileText, RefreshCw } from 'lucide-react'
import { runAgentActivityApi, type AgentActivityItem } from '../../api/runAgentActivity'
import { runEvidenceApi, type RunEvidenceItem } from '../../api/runEvidence'
import { crewRunFilesApi, type CrewRunFileItem } from '../../api/crewRunFiles'
import { crewTaskStepsApi, type CrewTaskStep } from '../../api/crewTaskSteps'
import { crewScriptGraphApi } from '../../api/crewScriptGraph'
import type { RelaySourceGraph } from '../../components/workflow/relayGraphAnnotations'
import { agentApi } from '../../services/api'
import type { RunFolderInfo, RunPythonAgent, RunPythonStep } from '../../services/api-types'
import { formatCost, formatDuration } from '../../components/workflow/costs/helpers'
import { MarkdownRenderer } from '../../components/ui/MarkdownRenderer'
import { requestOpenProjectFile } from '../../utils/projectFileLinks'
import { formatAgentCli, mergeAgentActivity } from './CrewAgentActivity'
import { CrewRunFiles } from './CrewRunFiles'
import { CrewRunLog } from './CrewRunLog'
import { ProjectFilePreviewPane } from './ProjectFileModal'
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

  const isFinished = runState(meta) === 'finished'
  const task = runTaskName(tasks, meta)
  const taskFileSteps = task ? (codeSteps[taskFileName(task)] ?? []) : []
  const items: LiveStepItem[] = []

  if (taskFileSteps.length > 0) {
    const rawRows = taskStepRows(taskFileSteps, persistedSteps)
    // On a completed run, hide unexecuted branch steps so a 100% succeeded run never shows phantom "Not run" items (#7684).
    const rows = isFinished ? rawRows.filter(row => Boolean(row.recorded)) : rawRows
    const recordedRows = rows
      .filter(row => Boolean(row.recorded))
      .sort((a, b) => (a.recorded?.started_at ?? '').localeCompare(b.recorded?.started_at ?? ''))
    const waitingRows = rows.filter(row => !row.recorded)
    const orderedRows = [...recordedRows, ...waitingRows]
    orderedRows.forEach((row, idx) => {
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
    const outlineNodes = (outline?.nodes ?? []).filter(node => !node.id.startsWith('other-') && (node.type === 'script' || node.type === 'agent'))
    const outlineByCall = new Map<string, (typeof outlineNodes)[number]>()
    for (const node of outlineNodes) {
      if (node.call && !outlineByCall.has(node.call)) outlineByCall.set(node.call, node)
    }
    if (persistedSteps.length > 0) {
      // Order recorded steps chronologically by started_at so parallel groups and final verification steps appear in real execution order (#7684).
      persistedSteps.forEach((step, idx) => {
        const agents = agentsForStep(step)
        const matchedNode = step.source_call ? outlineByCall.get(step.source_call) : undefined
        const status = toStepStatus(step.status)
        const kind: 'script' | 'agent' = agents.length > 0 || matchedNode?.type === 'agent' ? 'agent' : 'script'
        const activeAgent = agents.find(item => item.status === 'running') ?? agents[agents.length - 1]
        items.push({
          id: step.id,
          num: String(idx + 1),
          title: step.name || matchedNode?.label || `Step ${idx + 1}`,
          kind,
          status,
          duration: stepDurationText(step, agents),
          summary: step.detail || activeAgent?.detail || (status === 'running' ? 'Working…' : undefined),
          parallelGroup: step.parallel_group,
          step,
          agents,
        })
      })
    } else {
      // Before any step has started, show the static outline preview.
      outlineNodes.forEach((node, idx) => {
        items.push({
          id: `outline:${node.id}`,
          num: String(idx + 1),
          title: node.label,
          kind: node.type === 'agent' ? 'agent' : 'script',
          status: 'waiting',
          summary: isRunning ? 'Waiting to start' : 'Not reached',
          agents: [],
        })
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

function formatJsonBlock(raw?: string): string {
  if (!raw) return ''
  try {
    return JSON.stringify(JSON.parse(raw), null, 2)
  } catch {
    return raw
  }
}

/** Matches a tool call's summary text or args against files created by this run so file chips open inline (#7648). */
function findReferencedRunFile(item: AgentActivityItem, runFiles: CrewRunFileItem[]): CrewRunFileItem | undefined {
  if (!runFiles.length) return undefined
  const haystacks = [item.text, item.args].filter(Boolean) as string[]
  if (!haystacks.length) return undefined
  for (const file of runFiles) {
    const base = file.name.split('/').pop() || file.name
    if (!base || base.length < 3) continue
    if (haystacks.some(h => h.includes(file.name) || h.includes(base))) {
      return file
    }
  }
  return undefined
}

/** Rewrites raw `file:///...` links in agent Markdown into inline run-file links or clean code labels (#7684). */
function formatAgentMarkdown(text: string, runFiles: CrewRunFileItem[]): string {
  return text.replace(/\[([^\]]+)\]\(file:\/\/[^)]+\)/g, (_whole, label: string, _offset: number, _src: string) => {
    const cleanLabel = label.trim()
    const matched = runFiles.find(file => {
      const base = file.name.split('/').pop() || file.name
      return cleanLabel === file.name || cleanLabel === base || cleanLabel.endsWith(`/${file.name}`)
    })
    if (matched) return `[${cleanLabel}](#run-file:${encodeURIComponent(matched.path)})`
    return `\`${cleanLabel}\``
  })
}

function LiveAgentStream({
  workspacePath,
  runFolder,
  agent,
  runFiles,
  onOpenFile,
}: {
  workspacePath: string
  runFolder: string
  agent: RunPythonAgent
  runFiles: CrewRunFileItem[]
  onOpenFile: (path: string) => void
}) {
  const live = agent.status === 'running'
  const failed = agent.status === 'failed'
  const [items, setItems] = useState<AgentActivityItem[]>([])
  const [loaded, setLoaded] = useState(false)
  const [error, setError] = useState('')
  const [retryTick, setRetryTick] = useState(0)
  const [inputExpanded, setInputExpanded] = useState(false)
  const [traceOpen, setTraceOpen] = useState<boolean>(() => live || failed)
  const [expandedTools, setExpandedTools] = useState<Set<string>>(() => new Set())
  const [viewMode, setViewMode] = useState<'activity' | 'raw'>('activity')
  const [rawContent, setRawContent] = useState('')
  const [rawLoading, setRawLoading] = useState(false)
  const [rawError, setRawError] = useState('')
  const [rawTick, setRawTick] = useState(0)
  const offsetRef = useRef(0)

  const transcriptPath = `${workspacePath}/runs/${runFolder}/logs/helpers/${agent.id}-provider.log`

  useEffect(() => {
    setItems([])
    setLoaded(false)
    setError('')
    setInputExpanded(false)
    setTraceOpen(live || failed)
    setExpandedTools(new Set())
    setViewMode('activity')
    setRawContent('')
    setRawError('')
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
        if (active) setError("Couldn't load live agent activity. The run is still active — try again or inspect Raw.")
      }
      if (active && live) timer = setTimeout(() => { void read() }, ACTIVITY_POLL_MS)
    }
    void read()
    return () => { active = false; clearTimeout(timer) }
  }, [workspacePath, runFolder, agent.id, live, retryTick])

  useEffect(() => {
    if (!traceOpen || viewMode !== 'raw') return
    let active = true
    setRawLoading(true)
    setRawError('')
    agentApi.getPlannerFileContent(transcriptPath).then(response => {
      if (!active) return
      if (response.success && typeof response.data?.content === 'string') {
        setRawContent(response.data.content)
      } else {
        setRawError("Couldn't read the raw provider log.")
      }
      setRawLoading(false)
    }).catch(() => {
      if (!active) return
      setRawError("Couldn't read the raw provider log.")
      setRawLoading(false)
    })
    return () => { active = false }
  }, [traceOpen, viewMode, transcriptPath, rawTick])

  const asked = items.filter(item => item.kind === 'asked')
  const timeline = items.filter(item => item.kind !== 'asked')
  const saidItems = timeline.filter(item => item.kind === 'said')
  const finalOutput = saidItems.length > 0 ? saidItems[saidItems.length - 1] : undefined
  const runningTool = timeline.find(item => item.kind === 'tool' && item.status === 'running')
  const toolItems = timeline.filter(item => item.kind === 'tool')
  const thinkingCount = timeline.filter(item => item.kind === 'thinking').length
  const inputText = asked.map(item => item.text).join('\n\n')
  const inputIsLong = inputText.length > 260 || inputText.split('\n').length > 4

  // Deduplicated created files touched by this agent's tools or referenced in its final output (#7659, #7684).
  const agentFiles = useMemo(() => {
    const seen = new Map<string, CrewRunFileItem>()
    for (const tool of toolItems) {
      const matched = findReferencedRunFile(tool, runFiles)
      if (matched && !seen.has(matched.path)) seen.set(matched.path, matched)
    }
    if (finalOutput?.text) {
      for (const file of runFiles) {
        const base = file.name.split('/').pop() || file.name
        if (base && base.length >= 3 && (finalOutput.text.includes(file.name) || finalOutput.text.includes(base))) {
          if (!seen.has(file.path)) seen.set(file.path, file)
        }
      }
    }
    return Array.from(seen.values())
  }, [toolItems, finalOutput?.text, runFiles])

  const traceSummaryParts = [
    toolItems.length > 0 ? `${toolItems.length} tool${toolItems.length === 1 ? '' : 's'}` : '',
    thinkingCount > 0 ? `${thinkingCount} thinking` : '',
    saidItems.length > 1 ? `${saidItems.length} messages` : '',
  ].filter(Boolean)

  const toggleTool = (key: string) => {
    setExpandedTools(prev => {
      const next = new Set(prev)
      if (!next.delete(key)) next.add(key)
      return next
    })
  }

  const handleMarkdownClick = (event: ReactMouseEvent<HTMLDivElement>) => {
    const anchor = (event.target as HTMLElement | null)?.closest('a')
    if (!anchor) return
    const href = anchor.getAttribute('href') || ''
    if (href.startsWith('#run-file:')) {
      event.preventDefault()
      onOpenFile(decodeURIComponent(href.slice('#run-file:'.length)))
    }
  }

  return <div data-testid="live-agent-stream" className="space-y-3">

    {error && (
      <div role="alert" className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-destructive/40 bg-destructive/5 px-3 py-2 text-xs text-destructive">
        <span>{error}</span>
        <button type="button" onClick={() => setRetryTick(v => v + 1)} className="rounded-md border border-destructive/40 bg-card px-2.5 py-1 font-medium hover:bg-muted">Try again</button>
      </div>
    )}

    {!error && !loaded && (
      <div className="space-y-2 py-2">
        <div className="h-8 w-2/3 animate-pulse rounded-md bg-muted" />
        <div className="h-14 animate-pulse rounded-md bg-muted" />
      </div>
    )}

    {/* Default view: Input + Output first (#7659) */}
    {inputText && (
      <div data-testid="agent-input-card" className="rounded-lg border border-border bg-muted/35 px-3.5 py-2.5">
        <div className="mb-1 flex items-center justify-between gap-2">
          <span className="text-[11px] font-semibold uppercase tracking-wide text-muted-foreground">Input</span>
          {inputIsLong && (
            <button
              type="button"
              onClick={() => setInputExpanded(v => !v)}
              className="text-[11px] font-medium text-primary hover:underline"
            >
              {inputExpanded ? 'Show less' : 'Show full input'}
            </button>
          )}
        </div>
        <p className={`whitespace-pre-wrap break-words text-xs leading-relaxed text-foreground/90 ${inputIsLong && !inputExpanded ? 'line-clamp-4' : ''}`}>
          {inputText}
        </p>
      </div>
    )}

    {finalOutput && (
      <div data-testid="agent-output-card" className="rounded-lg border border-border border-l-[3px] border-l-violet-500/70 bg-background px-3.5 py-3">
        <div className="mb-1.5 flex items-center justify-between gap-2">
          <span className="text-[11px] font-semibold uppercase tracking-wide text-muted-foreground">Output</span>
          {formatClock(finalOutput.at) && (
            <time className="text-[11px] tabular-nums text-muted-foreground">{formatClock(finalOutput.at)}</time>
          )}
        </div>
        <div onClick={handleMarkdownClick} className="prose prose-sm max-w-none text-[13.5px] leading-relaxed text-foreground dark:prose-invert">
          <MarkdownRenderer content={formatAgentMarkdown(finalOutput.text, runFiles)} />
        </div>
        {agentFiles.length > 0 && (
          <div className="mt-2.5 flex flex-wrap items-center gap-1.5 border-t border-dashed border-border pt-2">
            <span className="text-[11px] text-muted-foreground">Files:</span>
            {agentFiles.map(file => (
              <button
                key={file.path}
                type="button"
                data-testid={`output-file-chip-${file.name}`}
                onClick={() => onOpenFile(file.path)}
                className="inline-flex items-center gap-1 rounded-full border border-border bg-muted/40 px-2.5 py-0.5 text-xs font-medium text-primary hover:bg-muted"
              >
                <FileText aria-hidden="true" className="h-3 w-3" />
                {file.name}
              </button>
            ))}
          </div>
        )}
      </div>
    )}

    {!live && !failed && loaded && !finalOutput && !error && (
      <p className="py-1 text-xs text-muted-foreground">No text output was recorded for this agent.</p>
    )}

    {failed && agent.detail && (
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

    {/* Collapsible Agent trace for debugging (collapsed by default on completed runs; open when running or failed) (#7659) */}
    <div className="overflow-hidden rounded-lg border border-border bg-card">
      <div className="flex flex-wrap items-center justify-between gap-2 px-3 py-2">
        <button
          type="button"
          data-testid="agent-trace-toggle"
          aria-expanded={traceOpen}
          onClick={() => setTraceOpen(v => !v)}
          className="inline-flex min-w-0 items-center gap-1.5 text-left text-xs font-medium text-muted-foreground hover:text-foreground"
        >
          <ChevronRight aria-hidden="true" className={`h-3.5 w-3.5 shrink-0 transition-transform ${traceOpen ? 'rotate-90' : ''}`} />
          <span className="text-foreground">{live ? 'Live agent trace' : 'Agent trace'}</span>
          {traceSummaryParts.length > 0 && (
            <span className="tabular-nums text-muted-foreground">· {traceSummaryParts.join(' · ')}</span>
          )}
        </button>

        {traceOpen && (
          <div className="flex items-center gap-1.5">
            {viewMode === 'raw' && (
              <button
                type="button"
                onClick={() => setRawTick(v => v + 1)}
                title="Reload raw log"
                className="inline-flex items-center gap-1 rounded-md border border-border bg-background px-2 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground"
              >
                <RefreshCw aria-hidden="true" className={`h-3 w-3 ${rawLoading ? 'animate-spin' : ''}`} />
                Reload
              </button>
            )}
            <div className="inline-flex rounded-md border border-border bg-muted/50 p-0.5 text-[11px]" role="tablist" aria-label="Agent log view">
              <button
                type="button"
                role="tab"
                aria-selected={viewMode === 'activity'}
                onClick={() => setViewMode('activity')}
                className={`rounded px-2 py-0.5 font-medium ${viewMode === 'activity' ? 'bg-card text-foreground shadow-sm' : 'text-muted-foreground hover:text-foreground'}`}
              >
                Trace
              </button>
              <button
                type="button"
                role="tab"
                aria-selected={viewMode === 'raw'}
                onClick={() => setViewMode('raw')}
                className={`rounded px-2 py-0.5 font-medium ${viewMode === 'raw' ? 'bg-card text-foreground shadow-sm' : 'text-muted-foreground hover:text-foreground'}`}
              >
                Raw
              </button>
            </div>
          </div>
        )}
      </div>

      {traceOpen && (
        <div data-testid="agent-trace-body" className="border-t border-border p-3">
          {viewMode === 'raw' ? (
            <div data-testid="agent-raw-log" className="space-y-2">
              {rawLoading && !rawContent && <div className="h-24 animate-pulse rounded-lg bg-muted" />}
              {rawError && (
                <div role="alert" className="rounded-lg border border-destructive/40 bg-destructive/5 px-3 py-2 text-xs text-destructive">
                  {rawError}
                </div>
              )}
              {!rawLoading && !rawError && !rawContent && (
                <p className="py-2 text-xs text-muted-foreground">No transcript lines written yet.</p>
              )}
              {!rawError && rawContent && (
                <pre className="max-h-[60vh] overflow-auto whitespace-pre-wrap break-words rounded-lg border border-border bg-muted/30 p-3 font-mono text-[11.5px] leading-relaxed text-foreground">
                  {rawContent}
                </pre>
              )}
            </div>
          ) : (
            <div className="space-y-2">
              {!error && loaded && timeline.length === 0 && (
                <p className="py-1 text-xs text-muted-foreground">{live ? 'Starting… waiting for the agent’s first action.' : 'No tool calls or thinking steps were recorded.'}</p>
              )}
              {timeline.map((item, idx) => {
                if (item.kind === 'thinking') {
                  return (
                    <div key={`think:${idx}`} className="rounded-lg border border-dashed border-border bg-muted/25 px-3 py-2 text-xs text-muted-foreground">
                      <div className="mb-0.5 flex items-center gap-1.5 text-[11px]">
                        <span className="font-medium text-foreground/75">Thinking</span>
                        {formatClock(item.at) && <time className="tabular-nums">{formatClock(item.at)}</time>}
                      </div>
                      <p className="whitespace-pre-wrap break-words italic">{item.text}</p>
                    </div>
                  )
                }
                if (item.kind === 'said') {
                  return (
                    <div key={`say:${idx}`} onClick={handleMarkdownClick} className="rounded-lg border-l-[3px] border-violet-500/65 bg-muted/45 px-3 py-2 text-xs leading-relaxed">
                      <time className="mb-0.5 block text-[11px] tabular-nums text-muted-foreground">{formatClock(item.at)}{agent.name ? ` · ${agent.name}` : ''}</time>
                      <div className="prose prose-xs max-w-none dark:prose-invert">
                        <MarkdownRenderer content={formatAgentMarkdown(item.text, runFiles)} />
                      </div>
                    </div>
                  )
                }
                const key = item.id || `tool:${idx}`
                const isOpen = expandedTools.has(key)
                const isErr = item.status === 'error'
                const isToolRunning = item.status === 'running'
                const fullOutput = item.full_result || item.result
                const fullArgs = item.args ? formatJsonBlock(item.args) : ''
                const hasBody = Boolean(fullOutput || fullArgs || (item.text && item.text.length > 60))
                const matchedFile = findReferencedRunFile(item, runFiles)
                const borderTone = isErr
                  ? 'border-destructive/50 bg-destructive/5'
                  : isToolRunning
                    ? 'border-amber-500/50 bg-amber-500/5'
                    : 'border-border bg-background/60'
                const dotTone = isErr ? 'bg-destructive' : isToolRunning ? 'bg-amber-500 animate-pulse' : 'bg-emerald-500'
                return (
                  <div key={key} className={`overflow-hidden rounded-lg border ${borderTone}`}>
                    <div className="flex min-w-0 items-center gap-1.5">
                      <button
                        type="button"
                        aria-expanded={hasBody ? isOpen : undefined}
                        onClick={() => hasBody && toggleTool(key)}
                        className={`flex min-w-0 flex-1 items-center gap-2 px-3 py-2 text-left text-xs ${hasBody ? 'hover:bg-muted/50' : 'cursor-default'}`}
                      >
                        <span aria-hidden="true" className={`h-2 w-2 shrink-0 rounded-full ${dotTone}`} />
                        <span className="shrink-0 font-semibold text-foreground">{item.tool || 'tool'}</span>
                        {item.text && (
                          <code className="max-w-[320px] truncate rounded bg-muted px-1.5 py-0.5 font-mono text-[11px] text-foreground/90" title={item.text}>
                            {item.text}
                          </code>
                        )}
                        <span className={`ml-auto truncate text-[11px] ${isErr ? 'font-medium text-destructive' : 'text-muted-foreground'}`}>
                          {isToolRunning ? 'running…' : item.result || formatClock(item.at)}
                        </span>
                      </button>
                      {matchedFile && (
                        <button
                          type="button"
                          data-testid={`tool-file-chip-${matchedFile.name}`}
                          onClick={() => onOpenFile(matchedFile.path)}
                          title={`Open ${matchedFile.name}`}
                          className="mr-2 inline-flex shrink-0 items-center gap-1 rounded-full border border-border bg-card px-2 py-0.5 text-[11px] font-medium text-primary hover:bg-muted"
                        >
                          <FileText aria-hidden="true" className="h-3 w-3" />
                          {matchedFile.name}
                        </button>
                      )}
                    </div>
                    {hasBody && isOpen && (
                      <div className="space-y-2 border-t border-dashed border-border bg-card px-3 py-2.5 font-mono text-[11.5px] leading-relaxed text-foreground/90">
                        {fullArgs ? (
                          <div>
                            <div className="mb-1 font-sans text-[10.5px] font-semibold uppercase tracking-wide text-muted-foreground">Arguments</div>
                            <pre className="max-h-60 overflow-auto whitespace-pre-wrap break-words rounded border border-border bg-muted/30 p-2">{fullArgs}</pre>
                          </div>
                        ) : item.text && item.text.length > 60 ? (
                          <div className="whitespace-pre-wrap break-words text-muted-foreground">Input: {item.text}</div>
                        ) : null}
                        {fullOutput && (
                          <div>
                            <div className="mb-1 font-sans text-[10.5px] font-semibold uppercase tracking-wide text-muted-foreground">{isErr ? 'Error' : 'Output'}</div>
                            <pre className={`max-h-72 overflow-auto whitespace-pre-wrap break-words rounded border p-2 ${isErr ? 'border-destructive/40 bg-destructive/5 text-destructive' : 'border-border bg-muted/30'}`}>{fullOutput}</pre>
                          </div>
                        )}
                      </div>
                    )}
                  </div>
                )
              })}
            </div>
          )}
        </div>
      )}
    </div>
  </div>
}

/**
 * Full-width Step Rail + Files Created + Unified Live Agent Activity + optional right-side File Preview (#7543, #7648).
 */
export function CrewLiveRunView({
  workspacePath,
  folder,
  tasks,
  stepCostById,
  openFilePath,
  onOpenFile,
  onCloseFile,
}: {
  workspacePath: string
  folder: RunFolderInfo
  tasks: string[]
  stepCostById?: Map<string, number>
  /** Optional externally managed file preview path (from ProjectWorkflowPage). */
  openFilePath?: string | null
  onOpenFile?: (path: string) => void
  onCloseFile?: () => void
}) {
  const [codeSteps, setCodeSteps] = useState<Record<string, CrewTaskStep[]>>(() => crewTaskStepsApi.peek(workspacePath) ?? {})
  const [outline, setOutline] = useState<RelaySourceGraph | null>(null)
  const [evidence, setEvidence] = useState<RunEvidenceItem[]>([])
  const [runFiles, setRunFiles] = useState<CrewRunFileItem[]>([])
  const [manualStepId, setManualStepId] = useState<string | null>(null)
  const [activeAgentIndex, setActiveAgentIndex] = useState(0)
  const [localFilePath, setLocalFilePath] = useState<string | null>(null)

  const activeFilePath = openFilePath !== undefined ? openFilePath : localFilePath
  const handleOpenFile = (path: string) => {
    if (onOpenFile) onOpenFile(path)
    else {
      setLocalFilePath(path)
      requestOpenProjectFile({ path }, true)
    }
  }
  const handleCloseFile = () => {
    if (onCloseFile) onCloseFile()
    else setLocalFilePath(null)
  }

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
  const doneCount = steps.filter(step => step.status === 'done').length
  const filesRefreshKey = `${folder.name}:${folder.metadata?.status ?? ''}:${doneCount}`

  useEffect(() => {
    let active = true
    crewRunFilesApi.get(workspacePath, folder.name).then(list => { if (active) setRunFiles(list) }).catch(() => { if (active) setRunFiles([]) })
    return () => { active = false }
  }, [workspacePath, folder.name, filesRefreshKey])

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

  const runIsActive = runState(folder.metadata) === 'running'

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
    const primaryAgent = step.agents.find(a => a.provider || a.model) ?? step.agents[0]
    const cli = primaryAgent ? formatAgentCli(primaryAgent.provider, primaryAgent.model) : null
    const badgeLabel = step.kind === 'agent' ? (cli?.cli ?? 'AI') : 'Script'
    const subLine = [step.duration, cli?.model, step.summary].filter(Boolean).join(' · ')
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
            <span
              title={cli?.full}
              className={`shrink-0 rounded-full border px-1.5 text-[10px] font-semibold leading-4 ${
                step.kind === 'agent'
                  ? 'border-violet-500/35 bg-violet-500/10 text-violet-600 dark:text-violet-400'
                  : 'border-border bg-muted text-muted-foreground'
              }`}
            >
              {badgeLabel}
            </span>
          </span>
          {subLine && (
            <span title={subLine} className={`mt-0.5 block truncate text-[11.5px] tabular-nums ${subTone}`}>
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
          <CrewRunFiles workspacePath={workspacePath} runFolder={folder.name} refreshKey={filesRefreshKey} />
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
  const activeAgentCli = activeAgent ? formatAgentCli(activeAgent.provider, activeAgent.model) : null

  const gridCols = activeFilePath
    ? 'grid-cols-1 md:grid-cols-[260px_minmax(0,1fr)] xl:grid-cols-[260px_minmax(0,1fr)_minmax(340px,42%)]'
    : 'grid-cols-1 md:grid-cols-[260px_minmax(0,1fr)] lg:grid-cols-[280px_minmax(0,1fr)]'

  return (
    <div data-testid="crew-live-run-view" className={`grid items-start gap-3 ${gridCols}`}>
      {/* Left column: Step rail + Files created */}
      <div className="space-y-3">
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

        <CrewRunFiles workspacePath={workspacePath} runFolder={folder.name} refreshKey={filesRefreshKey} card />
      </div>

      {/* Center column: Selected step & unified live agent activity */}
      {selectedStep && (
        <section aria-label="Selected step activity" className="min-w-0 overflow-hidden rounded-xl border border-border bg-card">
          <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border px-4 py-3">
            <div className="flex min-w-0 items-center gap-2">
              <span aria-hidden="true" className={`h-2 w-2 shrink-0 rounded-full ${dotClasses(selectedStep.status)}`} />
              <h2 className="truncate text-[14.5px] font-semibold text-foreground">{selectedStep.title}</h2>
              <span
                title={activeAgentCli?.full}
                className={`shrink-0 rounded-full border px-2 text-[10.5px] font-semibold leading-4 ${
                  selectedStep.kind === 'agent'
                    ? 'border-violet-500/35 bg-violet-500/10 text-violet-600 dark:text-violet-400'
                    : 'border-border bg-muted text-muted-foreground'
                }`}
              >
                {selectedStep.kind === 'agent' ? (activeAgentCli?.full ?? 'AI agent') : 'Script'}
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
                    {selectedStep.agents.map((agent, idx) => {
                      const tabCli = formatAgentCli(agent.provider, agent.model)
                      return (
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
                          <span>{agent.name || `Agent ${idx + 1}`}</span>
                          {tabCli && <span className="text-[10.5px] opacity-75">· {tabCli.full}</span>}
                        </button>
                      )
                    })}
                  </div>
                )}
                <LiveAgentStream
                  workspacePath={workspacePath}
                  runFolder={folder.name}
                  agent={activeAgent}
                  runFiles={runFiles}
                  onOpenFile={handleOpenFile}
                />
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
                  <CrewRunLog workspacePath={workspacePath} runFolder={folder.name} />
                </div>
              </div>
            )}
          </div>
        </section>
      )}

      {/* Right split file preview on xl+; slide-over drawer below xl (#7648) */}
      {activeFilePath && (
        <>
          <div className="hidden xl:block">
            <ProjectFilePreviewPane path={activeFilePath} onClose={handleCloseFile} mode="split" />
          </div>
          <div className="xl:hidden">
            <ProjectFilePreviewPane path={activeFilePath} onClose={handleCloseFile} mode="drawer" />
          </div>
        </>
      )}
    </div>
  )
}
