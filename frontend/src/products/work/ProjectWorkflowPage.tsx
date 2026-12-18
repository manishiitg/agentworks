import { MoveWorkflow } from './MoveWorkflow'
import { Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { ArrowLeft, ChevronDown, Play, SlidersHorizontal, Square, UserRound, Workflow, X } from 'lucide-react'
import { isAxiosError } from 'axios'
import api, { agentApi } from '../../services/api'
import type { ActiveWorkflowExecution, RunFolderInfo } from '../../services/api-types'
import { callExternal } from '../../api/externalCall'
import { useWorkspaceState } from '../../components/workflow/hooks/useWorkspaceState'
import { useCostsData } from '../../components/workflow/costs/useCostsData'
import { formatCost, formatDuration } from '../../components/workflow/costs/helpers'
import { useLiveRefetch } from '../../hooks/useLiveRefetch'
import { useChatStore } from '../../stores/useChatStore'
import { useProductSurfaceStore } from '../../stores/useProductSurfaceStore'
import { fillOpenChatDraft, fillOwnTabDraft } from '../../utils/agentPurposeDraft'
import { getRawActiveWorkspaceId } from '../../utils/desktopConnection'
import { openAgentTab } from '../../utils/openAgentTab'
import { openProjectInPlace } from '../../utils/openProjectInPlace'
import { OPEN_PROJECT_FILE_EVENT, registerProjectFileOpener, type OpenProjectFileRequest } from '../../utils/projectFileLinks'
import { workConversationAgent } from '../../utils/workConversationKey'
import { requestSidebarProjectAction } from './sidebarProjectActions'
import { CrewExecutableEditor, type CrewExecutable, workflowTaskNames } from './CrewExecutableEditor'
import { CrewLiveRunView } from './CrewLiveRunView'
import { CrewWorkflowRuns, noRunsView, type RunsView } from './CrewWorkflowRuns'
import { ProjectFilePreviewPane } from './ProjectFileModal'
import { PageIcon } from '../../components/workflow/PageIcon'
import { failureLine, howStarted, runState, stoppedLabel } from './runDescriptions'
import { useProjectWorkflowPage, type ProjectWorkflowPage as OpenWorkflowPage } from './projectWorkflowOpen'
import { useRunWatch } from './useRunWatch'

/** Runs, Schedules, Setup: a workflow's schedules sit on its own page, not in the left menu (owner, 16 Dec). */
type PrimaryTab = 'runs' | 'schedules' | 'setup'
type RunFilter = 'all' | 'failed' | 'running'

function startedAt(folder: RunFolderInfo): string {
  return folder.metadata?.started_at || folder.metadata?.created_at || ''
}

function runWhenTitle(folder: RunFolderInfo): string {
  const iso = startedAt(folder)
  const at = new Date(iso)
  if (!iso || Number.isNaN(at.getTime())) return folder.name
  const time = at.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
  const day = at.toDateString()
  if (day === new Date().toDateString()) return `Today ${time}`
  if (day === new Date(Date.now() - 86_400_000).toDateString()) return `Yesterday ${time}`
  return `${at.toLocaleDateString([], { weekday: 'short', day: 'numeric', month: 'short' })} ${time}`
}

function runStatusDot(status: string): string {
  if (status === 'running') return 'bg-amber-500 animate-pulse'
  if (status === 'failed') return 'bg-destructive'
  if (status === 'finished') return 'bg-emerald-500'
  return 'bg-muted-foreground/45'
}

function extractError(cause: unknown, fallback: string): string {
  if (isAxiosError(cause)) {
    const data = cause.response?.data
    if (typeof data === 'string' && data.trim()) return data.trim()
    if (data && typeof data === 'object') {
      const msg = (data as { error?: { message?: string } | string; message?: string }).error
      if (typeof msg === 'string' && msg.trim()) return msg.trim()
      if (msg && typeof msg === 'object' && typeof msg.message === 'string' && msg.message.trim()) return msg.message.trim()
      if (typeof (data as { message?: string }).message === 'string') return (data as { message: string }).message
    }
  }
  return cause instanceof Error ? cause.message : fallback
}

function coerceInputValue(raw: string, type?: string): unknown {
  if (type === 'boolean') return raw === 'true'
  if (type === 'integer') {
    const parsed = Number.parseInt(raw, 10)
    return Number.isNaN(parsed) ? raw : parsed
  }
  if (type === 'number') {
    const parsed = Number.parseFloat(raw)
    return Number.isNaN(parsed) ? raw : parsed
  }
  return raw
}

/**
 * Full-width workflow workspace (#7543, #7648): 2 top tabs (Runs | Setup), single smart Run control,
 * compact top run-switcher bar, and inline right-side file preview for created files.
 */
export default function ProjectWorkflowPage() {
  const page = useProjectWorkflowPage(state => state.page)
  if (!page) return null
  return <WorkflowPageBody key={`${page.projectId}:${page.workflowId}:${page.connection ?? ''}`} page={page} />
}

function WorkflowPageBody({ page }: { page: OpenWorkflowPage }) {
  const close = useProjectWorkflowPage(state => state.close)
  const [tab, setTab] = useState<PrimaryTab>(page.tab === 'steps' ? 'setup' : page.tab === 'schedules' ? 'schedules' : 'runs')
  const [setupSection, setSetupSection] = useState<'steps' | 'files'>('steps')
  const [showCosts, setShowCosts] = useState(false)
  const [runsView, setRunsView] = useState<RunsView>(noRunsView)
  const [pinnedRunFolder, setPinnedRunFolder] = useState<string | null>(page.runFolder ?? null)
  const [runMenuOpen, setRunMenuOpen] = useState(false)
  const [runFilter, setRunFilter] = useState<RunFilter>('all')
  const [startMenuOpen, setStartMenuOpen] = useState(false)
  const [customInputsOpen, setCustomInputsOpen] = useState(false)
  const [customDraft, setCustomDraft] = useState<Record<string, string>>({})
  const [openFilePath, setOpenFilePath] = useState<string | null>(null)
  const [executable, setExecutable] = useState<CrewExecutable | null>(null)
  const [projectAgents, setProjectAgents] = useState<Array<{ id: string; name: string }>>([])
  const [savingLinkedAgent, setSavingLinkedAgent] = useState(false)
  const [actionBusy, setActionBusy] = useState<'start' | 'stop' | null>(null)
  const [actionError, setActionError] = useState('')
  const [activeExec, setActiveExec] = useState<ActiveWorkflowExecution | null>(null)
  const [runTotals, setRunTotals] = useState<Record<string, number>>({})

  const startMenuRef = useRef<HTMLDivElement>(null)
  const runMenuRef = useRef<HTMLDivElement>(null)

  // Pick a project chat tab for "Ask in chat" / Setup editor drafts, preferring the workflow's linked agent (#7684).
  const projectChatTabId = useChatStore(state => {
    const tabs = Object.values(state.chatTabs).filter(item => item.metadata?.agentProfileProjectId === page.projectId)
    const linked = executable?.linked_agent
      ? tabs.find(item => item.metadata?.agentProfileConversationKey === executable.linked_agent)
      : undefined
    const main = tabs.find(item => item.metadata?.agentProfileConversationKey === page.projectId)
    return linked?.tabId ?? main?.tabId ?? tabs[0]?.tabId ?? ''
  })

  const workspace = useWorkspaceState(page.workspacePath, null, false)
  const folders = workspace.state?.run_folders ?? []
  const newestFirst = (a: RunFolderInfo, b: RunFolderInfo) => startedAt(b).localeCompare(startedAt(a))
  const { running: runningRun, starting, watch } = useRunWatch(folders, workspace.refresh)

  // Register file opener so clicking any created file or #workspace link opens the inline preview pane (#7648).
  useEffect(() => {
    const unregister = registerProjectFileOpener(page.workspacePath)
    const onOpenFile = (event: Event) => {
      const detail = (event as CustomEvent<OpenProjectFileRequest>).detail
      if (!detail?.path) return
      setOpenFilePath(detail.path)
    }
    window.addEventListener(OPEN_PROJECT_FILE_EVENT, onOpenFile)
    return () => {
      window.removeEventListener(OPEN_PROJECT_FILE_EVENT, onOpenFile)
      unregister()
    }
  }, [page.workspacePath])

  // Close popovers on outside click.
  useEffect(() => {
    if (!startMenuOpen && !runMenuOpen) return
    const onPointerDown = (event: MouseEvent) => {
      if (startMenuOpen && startMenuRef.current && !startMenuRef.current.contains(event.target as Node)) {
        setStartMenuOpen(false)
        setCustomInputsOpen(false)
      }
      if (runMenuOpen && runMenuRef.current && !runMenuRef.current.contains(event.target as Node)) {
        setRunMenuOpen(false)
      }
    }
    window.addEventListener('mousedown', onPointerDown)
    return () => window.removeEventListener('mousedown', onPointerDown)
  }, [startMenuOpen, runMenuOpen])

  // Load workflow metadata (inputs, presets, files, label, linked_agent) and this project's agents.
  useEffect(() => {
    let active = true
    const config = page.connection ? { params: { crew_id: page.projectId }, connection: page.connection } : { params: { crew_id: page.projectId } }
    void api.get<{ executables?: CrewExecutable[]; agents?: Array<{ id: string; name: string }> }>('/api/crew-executables', config)
      .then(res => {
        if (!active) return
        setProjectAgents(res.data?.agents ?? [])
        const found = (res.data?.executables ?? []).find(item => item.id === page.workflowId || item.workspace_path === page.workspacePath)
        if (found) {
          setExecutable(found)
          setCustomDraft(Object.fromEntries((found.inputs ?? []).map(inp => [inp.name, inp.value ?? ''])))
        }
      })
      .catch(() => undefined)
    return () => { active = false }
  }, [page.projectId, page.workflowId, page.workspacePath, page.connection])

  // Refresh workspace state on mount and live events.
  useEffect(() => { void workspace.refresh() }, [workspace.refresh])
  useLiveRefetch(
    () => { void workspace.refresh() },
    { kinds: ['sessions', 'plan'], workflow: page.workspacePath, fallbackMs: 15_000, minIntervalMs: 1_500 },
  )

  // Track active execution session_id so Stop works directly.
  const refreshActive = useCallback(() => {
    void agentApi.getActiveExecutions(page.workspacePath)
      .then(res => {
        const match = (res.executions ?? []).find(item => item.workspace_path === page.workspacePath || item.preset_query_id === page.workflowId)
        setActiveExec(match ?? null)
      })
      .catch(() => undefined)
  }, [page.workspacePath, page.workflowId])

  useEffect(() => {
    refreshActive()
    if (!runningRun && !starting) return
    const timer = setInterval(refreshActive, 4_000)
    return () => clearInterval(timer)
  }, [refreshActive, runningRun?.name, starting])

  // Load run totals for cost display.
  useEffect(() => {
    let active = true
    agentApi.getRunCostTotals(page.workspacePath)
      .then(res => {
        if (active) setRunTotals(Object.fromEntries((res.runs ?? []).map(item => [item.run_folder, item.total_cost_usd])))
      })
      .catch(() => undefined)
    return () => { active = false }
  }, [page.workspacePath, folders.length, runningRun?.metadata?.status])

  const sortedFolders = useMemo(() => [...folders].sort(newestFirst), [folders])
  const latestRun = runningRun ?? sortedFolders[0]
  const shownRun = (pinnedRunFolder ? sortedFolders.find(item => item.name === pinnedRunFolder) : undefined) ?? latestRun

  const failedCount = useMemo(() => sortedFolders.filter(f => runState(f.metadata) === 'failed').length, [sortedFolders])
  const runningCount = useMemo(() => sortedFolders.filter(f => runState(f.metadata) === 'running').length, [sortedFolders])
  const filteredFolders = useMemo(() => {
    if (runFilter === 'failed') return sortedFolders.filter(f => runState(f.metadata) === 'failed')
    if (runFilter === 'running') return sortedFolders.filter(f => runState(f.metadata) === 'running')
    return sortedFolders
  }, [sortedFolders, runFilter])

  // Step-level cost breakdown for the shown run.
  const stepCostsData = useCostsData({ workspacePath: page.workspacePath, selectedRunFolder: shownRun?.name ?? null, runOnly: true })
  const stepCostById = useMemo(() => {
    const map = new Map<string, number>()
    const rows = stepCostsData.runCosts.find(item => item.runFolder === shownRun?.name)?.costSummary?.stepCosts ?? []
    for (const row of rows) {
      if (row.totalCost !== undefined) {
        if (row.stepID) map.set(row.stepID, row.totalCost)
        if (row.stepTitle) map.set(row.stepTitle, row.totalCost)
      }
    }
    return map
  }, [stepCostsData.runCosts, shownRun?.name])

  const updatesSessionId = shownRun?.metadata?.updates_to
  const updatesTab = useChatStore(state => updatesSessionId ? Object.values(state.chatTabs).find(item => item.sessionId === updatesSessionId) : undefined)

  const taskNames = useMemo(() => workflowTaskNames(executable?.inputs), [executable?.inputs])
  const presets = executable?.input_presets ?? []
  const declaredInputs = executable?.inputs ?? []
  const hasRunChoices = presets.length > 0 || taskNames.length > 0 || declaredInputs.length > 0

  const title = executable?.manifest?.label?.trim() || page.title
  const runStatus = shownRun ? runState(shownRun.metadata) : (starting || activeExec ? 'running' : 'idle')
  const isRunning = runStatus === 'running' || Boolean(runningRun) || Boolean(activeExec) || starting
  const failedStepName = shownRun?.metadata?.failed_step?.name
  const canResume = Boolean(shownRun?.metadata?.can_resume && failedStepName)
  const shownCost = shownRun ? runTotals[shownRun.name] : undefined

  const handleLinkedAgentChange = async (nextAgentKey: string) => {
    if (!executable) return
    const prev = executable.linked_agent ?? ''
    if (nextAgentKey === prev) return
    setSavingLinkedAgent(true)
    setActionError('')
    setExecutable(curr => (curr ? { ...curr, linked_agent: nextAgentKey || undefined } : curr))
    try {
      const config = page.connection ? { params: { crew_id: page.projectId }, connection: page.connection } : { params: { crew_id: page.projectId } }
      await api.patch('/api/crew-executables', { id: executable.id, linked_agent: nextAgentKey }, config)
      const label = projectAgents.find(a => a.id === nextAgentKey)?.name
      useChatStore.getState().addToast(label ? `Linked agent set to ${label}` : 'Linked agent cleared', 'info')
    } catch (cause) {
      setExecutable(curr => (curr ? { ...curr, linked_agent: prev || undefined } : curr))
      setActionError(extractError(cause, 'Could not update the linked agent.'))
    } finally {
      setSavingLinkedAgent(false)
    }
  }

  // Route Ask-in-chat drafts to this workflow's linked agent -> run updates_to chat -> project agent,
  // opening that project and exact agent in place first when clicked from another project (#7684).
  const askInChat = async (message: string) => {
    setActionError('')
    const fullMessage = `${message}\n\nWorkflow: ${title}`
    const targetAgentKey = executable?.linked_agent || updatesTab?.metadata?.agentProfileConversationKey || ''
    const activeConnection = getRawActiveWorkspaceId()
    const targetConnection = page.connection || activeConnection
    const isCurrentProject = targetConnection === activeConnection
      && useProductSurfaceStore.getState().selectedWorkProjectId === page.projectId

    close()

    if (isCurrentProject) {
      const tabs = Object.values(useChatStore.getState().chatTabs).filter(item => item.metadata?.agentProfileProjectId === page.projectId)
      const matchedTab = (targetAgentKey ? tabs.find(item => item.metadata?.agentProfileConversationKey === targetAgentKey) : undefined)
        ?? (updatesSessionId ? tabs.find(item => item.sessionId === updatesSessionId) : undefined)
        ?? (projectChatTabId ? tabs.find(item => item.tabId === projectChatTabId) : undefined)
      if (matchedTab && fillOwnTabDraft(matchedTab.tabId, fullMessage)) {
        openAgentTab(matchedTab.tabId)
        return
      }
      if (!targetAgentKey && fillOpenChatDraft(page.projectId, fullMessage)) {
        return
      }
    }

    const agentParam = targetAgentKey
      ? (targetAgentKey === page.projectId ? 'main' : workConversationAgent(targetAgentKey))
      : undefined
    requestSidebarProjectAction(
      page.projectId,
      'draft',
      () => openProjectInPlace(
        targetConnection,
        { surface: 'work', id: page.projectId, ...(agentParam ? { agent: agentParam } : {}) },
        'workflow_ask_in_chat',
      ),
      { draft: fullMessage, agentKey: targetAgentKey || undefined },
    )
  }

  const startWorkflow = async (opts?: { preset?: string; inputs?: Record<string, unknown>; label?: string }) => {
    setActionError('')
    setActionBusy('start')
    setStartMenuOpen(false)
    setCustomInputsOpen(false)
    try {
      await callExternal('runs', {
        action: 'start',
        workflow_id: page.workflowId,
        ...(opts?.preset ? { input_preset: opts.preset } : {}),
        ...(opts?.inputs ? { inputs: opts.inputs } : {}),
      })
      setPinnedRunFolder(null)
      setShowCosts(false)
      setTab('runs')
      watch()
      void workspace.refresh()
      refreshActive()
      useChatStore.getState().addToast(`Started ${opts?.label ? `${title} (${opts.label})` : title}`, 'info')
    } catch (cause) {
      setActionError(extractError(cause, 'Could not start this workflow. Try running it from your project chat.'))
    } finally {
      setActionBusy(null)
    }
  }

  const handleCustomSubmit = () => {
    const typed: Record<string, unknown> = {}
    for (const inp of declaredInputs) {
      const raw = customDraft[inp.name]
      if (raw !== undefined && raw !== '') {
        typed[inp.name] = coerceInputValue(raw, inp.type)
      }
    }
    void startWorkflow({ inputs: typed, label: 'custom inputs' })
  }

  const handleStopRun = async () => {
    setActionError('')
    if (!activeExec?.session_id) {
      await askInChat(`Stop the running workflow "${title}".`)
      return
    }
    setActionBusy('stop')
    try {
      await agentApi.stopSession(activeExec.session_id, true)
      useChatStore.getState().addToast(`Stopping ${title}…`, 'info')
      void workspace.refresh()
      refreshActive()
    } catch (cause) {
      setActionError(extractError(cause, 'Could not stop this run. Only the project owner can stop it — ask them in chat.'))
    } finally {
      setActionBusy(null)
    }
  }

  const durationText = (() => {
    if (!shownRun?.metadata) return ''
    if (shownRun.metadata.duration_ms && shownRun.metadata.duration_ms > 0) return formatDuration(shownRun.metadata.duration_ms)
    if (runStatus === 'running') {
      const iso = startedAt(shownRun)
      if (iso) {
        const elapsed = Date.now() - new Date(iso).getTime()
        if (!Number.isNaN(elapsed) && elapsed >= 0) return formatDuration(elapsed)
      }
    }
    return ''
  })()

  const statusPillTone = runStatus === 'running'
    ? 'border-amber-500/40 bg-amber-500/12 text-amber-600 dark:text-amber-400'
    : runStatus === 'failed'
      ? 'border-destructive/40 bg-destructive/10 text-destructive'
      : runStatus === 'finished'
        ? 'border-emerald-500/35 bg-emerald-500/10 text-emerald-600 dark:text-emerald-400'
        : 'border-border bg-muted text-muted-foreground'

  const statusLabel = runStatus === 'running'
    ? (durationText ? `Running · ${durationText}` : 'Running')
    : runStatus === 'failed'
      ? (durationText ? `Failed · ${durationText}` : 'Failed')
      : runStatus === 'finished'
        ? (durationText ? `Done · ${durationText}` : 'Done')
        : runStatus === 'stopped'
          ? stoppedLabel(shownRun?.metadata)
          : 'Idle'

  return (
    <div data-testid="project-workflow-page" className="flex h-full min-h-0 w-full flex-col bg-background">
      {/* Compact full-width header */}
      <header className="flex flex-wrap items-center gap-2 border-b border-border bg-card px-4 py-2.5">
        <div className="flex min-w-0 flex-1 items-center gap-2">
          <PageIcon icon={executable?.manifest?.icon} fallback={Workflow} className="h-4 w-4" />
          <h1 className="truncate text-[15px] font-semibold text-foreground" title={executable?.manifest?.description ? `${title} — ${executable.manifest.description}` : title}>{title}</h1>
          <span className={`inline-flex shrink-0 items-center gap-1.5 rounded-full border px-2.5 py-0.5 text-xs font-medium tabular-nums ${statusPillTone}`}>
            <span aria-hidden="true" className={`h-1.5 w-1.5 rounded-full ${runStatusDot(runStatus)}`} />
            {statusLabel}
          </span>
          {projectAgents.length > 0 && executable && (
            <label
              className="hidden sm:inline-flex shrink-0 items-center gap-1 rounded-md border border-border bg-background px-2 py-0.5 text-[11px] text-muted-foreground"
              title="Agent that owns this workflow and receives 'Ask in chat' questions"
            >
              <UserRound aria-hidden="true" className="h-3 w-3 shrink-0" />
              <select
                aria-label="Linked agent"
                data-testid="workflow-linked-agent-select"
                disabled={savingLinkedAgent}
                value={executable.linked_agent ?? ''}
                onChange={e => void handleLinkedAgentChange(e.target.value)}
                className="max-w-[140px] truncate bg-transparent text-[11px] font-medium text-foreground focus:outline-none disabled:opacity-50"
              >
                <option value="">No linked agent</option>
                {projectAgents.map(agent => (
                  <option key={agent.id} value={agent.id}>{agent.name}</option>
                ))}
              </select>
            </label>
          )}
        </div>

        <MoveWorkflow page={page}/>
        {/* 2 primary tabs: Runs | Setup (#7648) */}
        <div className="inline-flex rounded-lg border border-border bg-muted p-0.5" role="tablist" aria-label="Workflow views">
          {([
            ['runs', folders.length > 0 ? `Runs (${folders.length})` : 'Runs'],
            ['schedules', 'Schedules'],
            ['setup', 'Setup'],
          ] as const).map(([id, label]) => (
            <button
              key={id}
              type="button"
              role="tab"
              aria-selected={tab === id}
              onClick={() => { setTab(id); setShowCosts(false) }}
              className={`rounded-md px-3 py-1 text-xs font-medium transition-colors ${
                tab === id
                  ? 'bg-card text-foreground shadow-sm'
                  : 'text-muted-foreground hover:text-foreground'
              }`}
            >
              {label}
            </button>
          ))}
        </div>

        {/* Single smart Run / Stop control (#7648 Q2+Q7) */}
        {isRunning ? (
          <button
            type="button"
            disabled={actionBusy === 'stop'}
            onClick={() => void handleStopRun()}
            className="inline-flex items-center gap-1.5 rounded-md border border-destructive/45 bg-card px-3 py-1.5 text-xs font-medium text-destructive transition-colors hover:bg-destructive/10 disabled:opacity-50"
          >
            <Square aria-hidden="true" className="h-3 w-3" />
            {actionBusy === 'stop' ? 'Stopping…' : 'Stop'}
          </button>
        ) : hasRunChoices ? (
          <div ref={startMenuRef} className="relative inline-flex">
            <button
              type="button"
              disabled={actionBusy === 'start'}
              onClick={() => void startWorkflow()}
              className="inline-flex items-center gap-1.5 rounded-l-md bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground transition-colors hover:brightness-105 disabled:opacity-50"
            >
              <Play aria-hidden="true" className="h-3 w-3" />
              {actionBusy === 'start' ? 'Starting…' : 'Run'}
            </button>
            <button
              type="button"
              aria-label="Choose preset or inputs"
              aria-expanded={startMenuOpen}
              disabled={actionBusy === 'start'}
              onClick={() => { setStartMenuOpen(v => !v); setCustomInputsOpen(false) }}
              className="inline-flex items-center rounded-r-md border-l border-primary-foreground/25 bg-primary px-2 py-1.5 text-primary-foreground transition-colors hover:brightness-105 disabled:opacity-50"
            >
              <ChevronDown aria-hidden="true" className="h-3.5 w-3.5" />
            </button>

            {startMenuOpen && (
              <div
                data-testid="workflow-run-menu"
                className="absolute right-0 top-full z-40 mt-1.5 w-72 overflow-hidden rounded-xl border border-border bg-card shadow-xl"
              >
                {!customInputsOpen ? (
                  <div className="p-1.5">
                    {presets.length > 0 && (
                      <>
                        <p className="px-2 py-1 text-[10.5px] font-semibold uppercase tracking-wide text-muted-foreground">Presets</p>
                        {presets.map(preset => (
                          <button
                            key={preset.name}
                            type="button"
                            onClick={() => void startWorkflow({ preset: preset.name, label: preset.name })}
                            className="flex w-full items-center justify-between gap-2 rounded-lg px-2.5 py-1.5 text-left text-xs text-foreground hover:bg-muted"
                          >
                            <span className="truncate font-medium">{preset.name}</span>
                            <Play aria-hidden="true" className="h-3 w-3 shrink-0 text-muted-foreground" />
                          </button>
                        ))}
                      </>
                    )}
                    {presets.length === 0 && taskNames.length > 0 && (
                      <>
                        <p className="px-2 py-1 text-[10.5px] font-semibold uppercase tracking-wide text-muted-foreground">Tasks</p>
                        {taskNames.map(taskName => (
                          <button
                            key={taskName}
                            type="button"
                            onClick={() => void startWorkflow({ inputs: { task: taskName }, label: taskName })}
                            className="flex w-full items-center justify-between gap-2 rounded-lg px-2.5 py-1.5 text-left text-xs text-foreground hover:bg-muted"
                          >
                            <span className="truncate font-medium">{taskName}</span>
                            <Play aria-hidden="true" className="h-3 w-3 shrink-0 text-muted-foreground" />
                          </button>
                        ))}
                      </>
                    )}
                    {declaredInputs.length > 0 && (
                      <div className="mt-1 border-t border-border pt-1">
                        <button
                          type="button"
                          onClick={() => setCustomInputsOpen(true)}
                          className="flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-xs font-medium text-muted-foreground hover:bg-muted hover:text-foreground"
                        >
                          <SlidersHorizontal aria-hidden="true" className="h-3.5 w-3.5" />
                          Custom inputs…
                        </button>
                      </div>
                    )}
                  </div>
                ) : (
                  <div className="space-y-2.5 p-3">
                    <div className="flex items-center justify-between">
                      <span className="text-xs font-semibold text-foreground">Run with custom inputs</span>
                      <button type="button" onClick={() => setCustomInputsOpen(false)} className="text-[11px] text-muted-foreground hover:text-foreground">Back</button>
                    </div>
                    <div className="space-y-2">
                      {declaredInputs.map(inp => {
                        const enumVals = Array.isArray(inp.schema?.enum) ? inp.schema!.enum!.map(String) : []
                        const val = customDraft[inp.name] ?? ''
                        return (
                          <label key={inp.name} className="block space-y-1 text-xs">
                            <span className="font-medium text-foreground">{inp.name}</span>
                            {enumVals.length > 0 ? (
                              <select
                                value={val}
                                onChange={e => setCustomDraft(prev => ({ ...prev, [inp.name]: e.target.value }))}
                                className="w-full rounded-md border border-border bg-background px-2 py-1 text-xs text-foreground"
                              >
                                {enumVals.map(opt => <option key={opt} value={opt}>{opt}</option>)}
                              </select>
                            ) : inp.type === 'boolean' ? (
                              <select
                                value={val || 'false'}
                                onChange={e => setCustomDraft(prev => ({ ...prev, [inp.name]: e.target.value }))}
                                className="w-full rounded-md border border-border bg-background px-2 py-1 text-xs text-foreground"
                              >
                                <option value="false">false</option>
                                <option value="true">true</option>
                              </select>
                            ) : (
                              <input
                                type={inp.type === 'integer' || inp.type === 'number' ? 'number' : 'text'}
                                value={val}
                                placeholder={inp.description || inp.value || ''}
                                onChange={e => setCustomDraft(prev => ({ ...prev, [inp.name]: e.target.value }))}
                                className="w-full rounded-md border border-border bg-background px-2 py-1 text-xs text-foreground"
                              />
                            )}
                          </label>
                        )
                      })}
                    </div>
                    <button
                      type="button"
                      onClick={handleCustomSubmit}
                      className="inline-flex w-full items-center justify-center gap-1.5 rounded-md bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground hover:brightness-105"
                    >
                      <Play aria-hidden="true" className="h-3 w-3" /> Start run
                    </button>
                  </div>
                )}
              </div>
            )}
          </div>
        ) : (
          <button
            type="button"
            disabled={actionBusy === 'start'}
            onClick={() => void startWorkflow()}
            className="inline-flex items-center gap-1.5 rounded-md bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground transition-colors hover:brightness-105 disabled:opacity-50"
          >
            <Play aria-hidden="true" className="h-3 w-3" />
            {actionBusy === 'start' ? 'Starting…' : 'Run'}
          </button>
        )}

        <button
          type="button"
          onClick={close}
          aria-label="Close workflow"
          title="Back to chat"
          className="inline-flex h-8 w-8 items-center justify-center rounded-md border border-border bg-background text-muted-foreground transition-colors hover:bg-muted hover:text-foreground"
        >
          <X aria-hidden="true" className="h-4 w-4" />
        </button>
      </header>

      {/* Compact top run-switcher bar inside Runs tab (#7648 Q6); replaced by clean back bar in History & costs (#7684) */}
      {tab === 'runs' && showCosts && (
        <div className="flex items-center justify-between gap-2 border-b border-border bg-card/50 px-4 py-2 text-xs">
          <button
            type="button"
            onClick={() => setShowCosts(false)}
            className="inline-flex items-center gap-1.5 font-medium text-primary hover:underline"
          >
            <ArrowLeft aria-hidden="true" className="h-3.5 w-3.5" />
            Back to latest run
          </button>
          <span className="text-muted-foreground">Click any run below to open its steps and files</span>
        </div>
      )}
      {tab === 'runs' && !showCosts && sortedFolders.length > 0 && shownRun && (
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5 border-b border-border bg-card/50 px-4 py-2 text-xs">
          <div ref={runMenuRef} className="relative">
            <button
              type="button"
              data-testid="run-switcher-button"
              aria-expanded={runMenuOpen}
              onClick={() => setRunMenuOpen(v => !v)}
              className="inline-flex items-center gap-2 rounded-lg border border-border bg-background px-2.5 py-1 text-xs font-medium text-foreground hover:bg-muted"
            >
              <span aria-hidden="true" className={`h-2 w-2 rounded-full ${runStatusDot(runStatus)}`} />
              <span className="tabular-nums">{runWhenTitle(shownRun)}</span>
              {shownRun.metadata?.input_preset && (
                <span className="max-w-[200px] truncate text-muted-foreground">· {shownRun.metadata.input_preset}</span>
              )}
              {durationText && <span className="tabular-nums text-muted-foreground">· {durationText}</span>}
              <ChevronDown aria-hidden="true" className="h-3.5 w-3.5 text-muted-foreground" />
            </button>

            {runMenuOpen && (
              <div
                data-testid="run-switcher-menu"
                className="absolute left-0 top-full z-40 mt-1.5 w-80 overflow-hidden rounded-xl border border-border bg-card shadow-xl"
              >
                <div className="flex items-center gap-1 border-b border-border p-2">
                  {([
                    ['all', `All (${sortedFolders.length})`],
                    ['failed', `Failed (${failedCount})`],
                    ['running', `Running (${runningCount})`],
                  ] as const).map(([f, label]) => (
                    <button
                      key={f}
                      type="button"
                      onClick={() => setRunFilter(f)}
                      className={`rounded-full px-2.5 py-0.5 text-[11px] font-medium ${
                        runFilter === f
                          ? 'bg-primary text-primary-foreground'
                          : 'bg-muted text-muted-foreground hover:text-foreground'
                      }`}
                    >
                      {label}
                    </button>
                  ))}
                </div>
                <div className="max-h-72 overflow-y-auto p-1">
                  {filteredFolders.length === 0 ? (
                    <p className="px-3 py-4 text-center text-xs text-muted-foreground">No matching runs.</p>
                  ) : (
                    filteredFolders.map(folder => {
                      const st = runState(folder.metadata)
                      const dur = folder.metadata?.duration_ms ? formatDuration(folder.metadata.duration_ms) : ''
                      const cost = runTotals[folder.name]
                      const selected = folder.name === shownRun.name
                      return (
                        <button
                          key={folder.name}
                          type="button"
                          onClick={() => {
                            setPinnedRunFolder(folder.name === latestRun?.name ? null : folder.name)
                            setShowCosts(false)
                            setRunMenuOpen(false)
                          }}
                          className={`flex w-full items-start gap-2 rounded-lg px-2.5 py-2 text-left text-xs ${
                            selected ? 'bg-primary/10 text-foreground' : 'hover:bg-muted/70'
                          }`}
                        >
                          <span aria-hidden="true" className={`mt-1 h-2 w-2 shrink-0 rounded-full ${runStatusDot(st)}`} />
                          <span className="min-w-0 flex-1">
                            <span className="flex items-center justify-between gap-2">
                              <span className="font-medium text-foreground">{runWhenTitle(folder)}</span>
                              <span className="tabular-nums text-[11px] text-muted-foreground">
                                {[dur, cost !== undefined && cost > 0 ? formatCost(cost) : ''].filter(Boolean).join(' · ')}
                              </span>
                            </span>
                            <span className="block truncate text-[11px] text-muted-foreground">
                              {[folder.metadata?.input_preset, howStarted(folder.metadata)].filter(Boolean).join(' · ') || folder.name}
                            </span>
                          </span>
                        </button>
                      )
                    })
                  )}
                </div>
              </div>
            )}
          </div>

          <span className="tabular-nums text-muted-foreground">
            {howStarted(shownRun.metadata)}
          </span>
          {shownCost !== undefined && shownCost > 0 && (
            <span className="tabular-nums text-muted-foreground">
              Cost <strong className="font-medium text-foreground">{formatCost(shownCost)}</strong>
            </span>
          )}
          {updatesSessionId && (
            <span className="text-muted-foreground">
              Updates →{' '}
              {updatesTab ? (
                <button type="button" onClick={() => openAgentTab(updatesTab.tabId)} className="font-medium text-primary hover:underline">
                  {updatesTab.name} ↗
                </button>
              ) : (
                <span>a chat that is not open here</span>
              )}
            </span>
          )}
          <button
            type="button"
            onClick={() => setShowCosts(v => !v)}
            className="ml-auto font-medium text-primary hover:underline"
          >
            {showCosts ? 'Back to run' : 'History & costs'}
          </button>
        </div>
      )}

      {/* Full-width scrollable workspace (#7648 Q1) */}
      <div className="min-h-0 flex-1 overflow-auto px-4 py-3">
        <div className="w-full space-y-3">
          {(actionError || workspace.error) && (
            <div role="alert" className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-destructive/40 bg-destructive/5 px-4 py-2.5 text-xs text-destructive">
              <span>{actionError || workspace.error}</span>
              <button type="button" onClick={() => setActionError('')} className="font-medium hover:underline">Dismiss</button>
            </div>
          )}

          {tab === 'runs' && !showCosts && shownRun && runStatus === 'failed' && (
            <div role="alert" className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-destructive/40 bg-destructive/5 px-4 py-3">
              <div className="min-w-0 flex-1">
                <p className="text-sm font-semibold text-foreground">{failedStepName ? `Failed at ${failedStepName}` : 'This run failed'}</p>
                {shownRun.metadata?.error && (
                  <p className="mt-0.5 whitespace-pre-wrap break-words text-xs text-foreground/90">{shownRun.metadata.error}</p>
                )}
              </div>
              <div className="flex flex-wrap gap-2">
                {canResume ? (
                  <button
                    type="button"
                    onClick={() => void askInChat(`Resume the run "${shownRun.name}". Only the failed part "${failedStepName}" should run again; keep the other results.`)}
                    className="rounded-md bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground hover:brightness-105"
                  >
                    Retry from {failedStepName}
                  </button>
                ) : (
                  <button
                    type="button"
                    onClick={() => void startWorkflow()}
                    className="rounded-md bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground hover:brightness-105"
                  >
                    Run again
                  </button>
                )}
                <button
                  type="button"
                  onClick={() => void askInChat(`Why did the run "${shownRun.name}" fail? ${failureLine(shownRun.metadata)}`)}
                  className="rounded-md border border-border bg-card px-3 py-1.5 text-xs font-medium text-foreground hover:bg-muted"
                >
                  Ask why in chat
                </button>
              </div>
            </div>
          )}

          {tab === 'runs' && !showCosts && shownRun && runStatus === 'stopped' && (
            <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-border bg-card px-4 py-2.5">
              <div>
                <p className="text-sm font-semibold text-foreground">{stoppedLabel(shownRun.metadata)}{failedStepName ? ` at ${failedStepName}` : ''}</p>
                <p className="text-xs text-muted-foreground">Finished steps and their files are kept.</p>
              </div>
              <button
                type="button"
                onClick={() => void startWorkflow()}
                className="rounded-md border border-border bg-background px-3 py-1.5 text-xs font-medium text-foreground hover:bg-muted"
              >
                Run again
              </button>
            </div>
          )}

          {tab === 'runs' && showCosts && (
            <CrewWorkflowRuns
              workflowId={page.workflowId}
              workspacePath={page.workspacePath}
              script
              tasks={taskNames}
              folders={folders}
              loading={workspace.loading || !workspace.state}
              hideAsk
              view={runsView}
              onView={next => {
                if (next.run && !next.costs && !next.detail) {
                  setPinnedRunFolder(next.run)
                  setShowCosts(false)
                  return
                }
                setRunsView(next)
              }}
              onRefresh={workspace.refresh}
              onAsk={askInChat}
            />
          )}

          {tab === 'runs' && !showCosts && (
            workspace.loading && !workspace.state ? (
              <div className="grid grid-cols-1 gap-3 md:grid-cols-[260px_minmax(0,1fr)]">
                <div className="space-y-2.5 rounded-xl border border-border bg-card p-4">
                  <div className="h-3 w-1/2 animate-pulse rounded bg-muted" />
                  <div className="h-10 animate-pulse rounded bg-muted" />
                  <div className="h-10 animate-pulse rounded bg-muted" />
                </div>
                <div className="space-y-3 rounded-xl border border-border bg-card p-4">
                  <div className="h-4 w-1/3 animate-pulse rounded bg-muted" />
                  <div className="h-12 animate-pulse rounded bg-muted" />
                  <div className="h-12 animate-pulse rounded bg-muted" />
                </div>
              </div>
            ) : shownRun ? (
              <CrewLiveRunView
                workspacePath={page.workspacePath}
                folder={shownRun}
                tasks={taskNames}
                stepCostById={stepCostById}
                openFilePath={openFilePath}
                onOpenFile={setOpenFilePath}
                onCloseFile={() => setOpenFilePath(null)}
              />
            ) : (
              <div className="mx-auto max-w-md rounded-xl border border-border bg-card px-6 py-8 text-center">
                <Workflow aria-hidden="true" className="mx-auto h-5 w-5 text-primary" />
                <h2 className="mt-2 text-sm font-semibold text-foreground">No runs yet</h2>
                <p className="mt-1 text-xs text-muted-foreground">
                  Start a run from the top bar, or add one in Schedules. Live steps, agent activity, and created files appear here as it runs.
                </p>
                <button
                  type="button"
                  disabled={actionBusy === 'start'}
                  onClick={() => void startWorkflow()}
                  className="mt-4 inline-flex items-center gap-1.5 rounded-md bg-primary px-3.5 py-1.5 text-xs font-medium text-primary-foreground hover:brightness-105 disabled:opacity-50"
                >
                  <Play aria-hidden="true" className="h-3 w-3" /> Run now
                </button>
              </div>
            )
          )}

          {(tab === 'setup' || tab === 'schedules') && (
            executable ? (
              <div className="space-y-3">
                {tab === 'setup' && <div className="flex flex-wrap items-center gap-1.5">
                  {([
                    ['steps', 'Steps'],
                    ['files', 'Code'],
                  ] as const).map(([key, label]) => (
                    <button
                      key={key}
                      type="button"
                      onClick={() => setSetupSection(key)}
                      className={`rounded-full border px-3 py-1 text-xs font-medium transition-colors ${
                        setupSection === key
                          ? 'border-foreground bg-foreground text-background'
                          : 'border-border bg-card text-muted-foreground hover:bg-muted hover:text-foreground'
                      }`}
                    >
                      {label}
                    </button>
                  ))}
                </div>}
                <Suspense fallback={<p className="p-4 text-sm text-muted-foreground">Loading…</p>}>
                  <CrewExecutableEditor
                    item={executable}
                    chatTabId={projectChatTabId}
                    section={tab === 'schedules' ? 'starts' : setupSection}
                    runs={runsView}
                    onRuns={setRunsView}
                    simplified
                    onOpenRun={folder => {
                      setPinnedRunFolder(folder)
                      setShowCosts(false)
                      setTab('runs')
                    }}
                  />
                </Suspense>
              </div>
            ) : (
              <p className="p-4 text-sm text-muted-foreground">Loading workflow details…</p>
            )
          )}
        </div>
      </div>

      {/* File preview drawer when opening code/files from Setup or History (#7648) */}
      {openFilePath && (tab !== 'runs' || showCosts) && (
        <ProjectFilePreviewPane path={openFilePath} onClose={() => setOpenFilePath(null)} mode="drawer" />
      )}
    </div>
  )
}
