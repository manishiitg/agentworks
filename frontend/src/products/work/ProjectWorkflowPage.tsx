import { Suspense, useCallback, useEffect, useMemo, useState } from 'react'
import { ArrowLeft, Play, Square, Workflow, X } from 'lucide-react'
import { isAxiosError } from 'axios'
import api, { agentApi } from '../../services/api'
import type { ActiveWorkflowExecution, RunFolderInfo } from '../../services/api-types'
import { callExternal } from '../../api/externalCall'
import { useWorkspaceState } from '../../components/workflow/hooks/useWorkspaceState'
import { useCostsData } from '../../components/workflow/costs/useCostsData'
import { formatCost, formatDuration } from '../../components/workflow/costs/helpers'
import { useLiveRefetch } from '../../hooks/useLiveRefetch'
import { useChatStore } from '../../stores/useChatStore'
import { openAgentTab } from '../../utils/openAgentTab'
import { openWorkspacePaneChatWithDraft } from '../../utils/workspacePaneChat'
import { CrewExecutableEditor, type CrewExecutable, workflowTaskNames } from './CrewExecutableEditor'
import { CrewLiveRunView } from './CrewLiveRunView'
import { CrewWorkflowRuns, noRunsView, type RunsView } from './CrewWorkflowRuns'
import { failureLine, howStarted, runState } from './runDescriptions'
import { useProjectWorkflowPage, type ProjectWorkflowPage as OpenWorkflowPage } from './projectWorkflowOpen'
import { useRunWatch } from './useRunWatch'

type WorkflowTab = 'live' | 'runs' | 'steps'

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

/**
 * Full-width workflow view opened directly from the left menu (#7543): opens on the active live run (or latest run)
 * with a split Step rail + Live agent activity view, plus tabs for Runs history and Steps.
 */
export default function ProjectWorkflowPage() {
  const page = useProjectWorkflowPage(state => state.page)
  if (!page) return null
  return <WorkflowPageBody key={`${page.projectId}:${page.workflowId}:${page.connection ?? ''}`} page={page} />
}

function WorkflowPageBody({ page }: { page: OpenWorkflowPage }) {
  const close = useProjectWorkflowPage(state => state.close)
  const [tab, setTab] = useState<WorkflowTab>(page.tab ?? 'live')
  const [stepsSubSection, setStepsSubSection] = useState<'steps' | 'starts' | 'files'>('steps')
  const [runsView, setRunsView] = useState<RunsView>(noRunsView)
  const [pinnedRunFolder, setPinnedRunFolder] = useState<string | null>(page.runFolder ?? null)
  const [executable, setExecutable] = useState<CrewExecutable | null>(null)
  const [actionBusy, setActionBusy] = useState<'start' | 'stop' | null>(null)
  const [actionError, setActionError] = useState('')
  const [activeExec, setActiveExec] = useState<ActiveWorkflowExecution | null>(null)
  const [runTotals, setRunTotals] = useState<Record<string, number>>({})

  // Pick a project chat tab for "Ask in chat" / "Retry" drafts.
  const projectChatTabId = useChatStore(state => {
    const tabs = Object.values(state.chatTabs).filter(item => item.metadata?.agentProfileProjectId === page.projectId)
    const main = tabs.find(item => item.metadata?.agentProfileConversationKey === page.projectId)
    return main?.tabId ?? tabs[0]?.tabId ?? state.activeTabId ?? ''
  })

  const workspace = useWorkspaceState(page.workspacePath, null, false)
  const folders = workspace.state?.run_folders ?? []
  const newestFirst = (a: RunFolderInfo, b: RunFolderInfo) => startedAt(b).localeCompare(startedAt(a))
  const { running: runningRun, starting, watch } = useRunWatch(folders, workspace.refresh)

  // Load workflow metadata (inputs, presets, files, label).
  useEffect(() => {
    let active = true
    const config = page.connection ? { params: { crew_id: page.projectId }, connection: page.connection } : { params: { crew_id: page.projectId } }
    void api.get<{ executables?: CrewExecutable[] }>('/api/crew-executables', config)
      .then(res => {
        if (!active) return
        const found = (res.data?.executables ?? []).find(item => item.id === page.workflowId || item.workspace_path === page.workspacePath)
        if (found) setExecutable(found)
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

  // Track active execution session_id so Stop run works directly.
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
  const isViewingOlderRun = Boolean(pinnedRunFolder && latestRun && shownRun && shownRun.name !== latestRun.name)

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
  const title = executable?.manifest?.label?.trim() || page.title
  const runStatus = shownRun ? runState(shownRun.metadata) : (starting || activeExec ? 'running' : 'idle')
  const isRunning = runStatus === 'running' || Boolean(runningRun) || Boolean(activeExec) || starting
  const failedStepName = shownRun?.metadata?.failed_step?.name
  const canResume = Boolean(shownRun?.metadata?.can_resume && failedStepName)
  const shownCost = shownRun ? runTotals[shownRun.name] : undefined

  const askInChat = async (message: string) => {
    setActionError('')
    try {
      close()
      await openWorkspacePaneChatWithDraft({
        tabId: projectChatTabId,
        message: `${message}\n\nWorkflow: ${title}`,
      })
    } catch (cause) {
      setActionError(extractError(cause, 'Open your project chat to continue.'))
    }
  }

  const handleRunNow = async () => {
    setActionError('')
    setActionBusy('start')
    try {
      await callExternal('runs', { action: 'start', workflow_id: page.workflowId })
      setPinnedRunFolder(null)
      setTab('live')
      watch()
      void workspace.refresh()
      refreshActive()
      useChatStore.getState().addToast(`Started ${title}`, 'info')
    } catch (cause) {
      setActionError(extractError(cause, 'Could not start this workflow. Try running it from your project chat.'))
    } finally {
      setActionBusy(null)
    }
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

  const statusDotTone = runStatus === 'running'
    ? 'bg-amber-500 animate-pulse'
    : runStatus === 'failed'
      ? 'bg-destructive'
      : runStatus === 'finished'
        ? 'bg-emerald-500'
        : 'bg-muted-foreground/40'

  const statusLabel = runStatus === 'running'
    ? (durationText ? `Running · ${durationText}` : 'Running')
    : runStatus === 'failed'
      ? (durationText ? `Failed · ${durationText}` : 'Failed')
      : runStatus === 'finished'
        ? (durationText ? `Done · ${durationText}` : 'Done')
        : runStatus === 'stopped'
          ? 'Stopped'
          : 'Idle'

  return (
    <div data-testid="project-workflow-page" className="flex h-full min-h-0 w-full flex-col bg-background">
      {/* Top header */}
      <header className="flex flex-wrap items-center gap-2.5 border-b border-border bg-card px-5 py-3">
        <div className="flex min-w-0 flex-1 items-center gap-2.5">
          <Workflow aria-hidden="true" className="h-4 w-4 shrink-0 text-muted-foreground" />
          <h1 className="truncate text-[16px] font-semibold text-foreground" title={title}>{title}</h1>
          <span className={`inline-flex shrink-0 items-center gap-1.5 rounded-full border px-2.5 py-0.5 text-xs font-medium tabular-nums ${statusPillTone}`}>
            <span aria-hidden="true" className={`h-2 w-2 rounded-full ${statusDotTone}`} />
            {statusLabel}
          </span>
        </div>

        <div className="inline-flex rounded-lg border border-border bg-muted p-0.5" role="tablist" aria-label="Workflow views">
          {([
            ['live', isRunning ? 'Live run' : 'Latest run'],
            ['runs', folders.length > 0 ? `Runs (${folders.length})` : 'Runs'],
            ['steps', 'Steps'],
          ] as const).map(([id, label]) => (
            <button
              key={id}
              type="button"
              role="tab"
              aria-selected={tab === id}
              onClick={() => setTab(id)}
              className={`rounded-md px-2.5 py-1 text-xs font-medium transition-colors ${
                tab === id
                  ? 'bg-card text-foreground shadow-sm'
                  : 'text-muted-foreground hover:text-foreground'
              }`}
            >
              {label}
            </button>
          ))}
        </div>

        {isRunning ? (
          <button
            type="button"
            disabled={actionBusy === 'stop'}
            onClick={() => void handleStopRun()}
            className="inline-flex items-center gap-1.5 rounded-md border border-destructive/45 bg-card px-3 py-1.5 text-xs font-medium text-destructive transition-colors hover:bg-destructive/10 disabled:opacity-50"
          >
            <Square aria-hidden="true" className="h-3 w-3" />
            {actionBusy === 'stop' ? 'Stopping…' : 'Stop run'}
          </button>
        ) : runStatus === 'failed' && canResume && shownRun ? (
          <button
            type="button"
            onClick={() => void askInChat(`Resume the run "${shownRun.name}". Only the failed part "${failedStepName}" should run again; keep the other results.`)}
            className="inline-flex items-center gap-1.5 rounded-md bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground transition-colors hover:brightness-105"
          >
            Retry from {failedStepName}
          </button>
        ) : (
          <button
            type="button"
            disabled={actionBusy === 'start'}
            onClick={() => void handleRunNow()}
            className="inline-flex items-center gap-1.5 rounded-md bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground transition-colors hover:brightness-105 disabled:opacity-50"
          >
            <Play aria-hidden="true" className="h-3 w-3" />
            {actionBusy === 'start' ? 'Starting…' : 'Run now'}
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

      {/* Compact metadata strip when a run is shown */}
      {tab === 'live' && shownRun && (
        <div className="flex flex-wrap items-center gap-x-4 gap-y-1 border-b border-border bg-background px-5 py-2 text-xs tabular-nums text-muted-foreground">
          {isViewingOlderRun && (
            <button
              type="button"
              onClick={() => setPinnedRunFolder(null)}
              className="inline-flex items-center gap-1 font-medium text-primary hover:underline"
            >
              <ArrowLeft aria-hidden="true" className="h-3 w-3" /> Back to latest run
            </button>
          )}
          <span>
            Started <strong className="font-medium text-foreground">{[runWhenTitle(shownRun), howStarted(shownRun.metadata)].filter(Boolean).join(' · ')}</strong>
          </span>
          {shownCost !== undefined && shownCost > 0 && (
            <span>
              Cost {runStatus === 'running' ? 'so far ' : ''}<strong className="font-medium text-foreground">{formatCost(shownCost)}</strong>
            </span>
          )}
          {updatesSessionId && (
            <span>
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
        </div>
      )}

      {/* Main scrollable body */}
      <div className="min-h-0 flex-1 overflow-auto p-5">
        <div className="mx-auto max-w-6xl space-y-4">
          {(actionError || workspace.error) && (
            <div role="alert" className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-destructive/40 bg-destructive/5 px-4 py-3 text-xs text-destructive">
              <span>{actionError || workspace.error}</span>
              <button type="button" onClick={() => setActionError('')} className="font-medium hover:underline">Dismiss</button>
            </div>
          )}

          {tab === 'live' && shownRun && runStatus === 'failed' && (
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
                    onClick={() => void handleRunNow()}
                    className="rounded-md bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground hover:brightness-105"
                  >
                    Run again from the start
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

          {tab === 'live' && shownRun && runStatus === 'stopped' && (
            <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-border bg-card px-4 py-3">
              <div>
                <p className="text-sm font-semibold text-foreground">Stopped{failedStepName ? ` at ${failedStepName}` : ''}</p>
                <p className="text-xs text-muted-foreground">Finished steps and their files are kept.</p>
              </div>
              <button
                type="button"
                onClick={() => void handleRunNow()}
                className="rounded-md border border-border bg-background px-3 py-1.5 text-xs font-medium text-foreground hover:bg-muted"
              >
                Run again
              </button>
            </div>
          )}

          {tab === 'live' && (
            workspace.loading && !workspace.state ? (
              <div className="grid grid-cols-1 gap-4 md:grid-cols-[270px_minmax(0,1fr)]">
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
              />
            ) : (
              <div className="mx-auto max-w-md rounded-xl border border-border bg-card px-6 py-8 text-center">
                <Workflow aria-hidden="true" className="mx-auto h-5 w-5 text-primary" />
                <h2 className="mt-2 text-sm font-semibold text-foreground">No runs yet</h2>
                <p className="mt-1 text-xs text-muted-foreground">
                  Start a run now, or set up a schedule in Steps so it runs automatically. Live steps and agent tool calls will show here as it runs.
                </p>
                <button
                  type="button"
                  disabled={actionBusy === 'start'}
                  onClick={() => void handleRunNow()}
                  className="mt-4 inline-flex items-center gap-1.5 rounded-md bg-primary px-3.5 py-1.5 text-xs font-medium text-primary-foreground hover:brightness-105 disabled:opacity-50"
                >
                  <Play aria-hidden="true" className="h-3 w-3" /> Run now
                </button>
              </div>
            )
          )}

          {tab === 'runs' && (
            <CrewWorkflowRuns
              workflowId={page.workflowId}
              workspacePath={page.workspacePath}
              script
              tasks={taskNames}
              folders={folders}
              loading={workspace.loading || !workspace.state}
              view={runsView}
              onView={next => {
                if (next.run && !next.costs && !next.detail) {
                  setPinnedRunFolder(next.run)
                  setTab('live')
                  return
                }
                setRunsView(next)
              }}
              onRefresh={workspace.refresh}
              onAsk={askInChat}
            />
          )}

          {tab === 'steps' && (
            executable ? (
              <div className="space-y-3">
                <div className="flex flex-wrap items-center gap-1.5">
                  {([
                    ['steps', 'Tasks & steps'],
                    ['starts', 'Schedules & webhooks'],
                    ['files', 'Code files'],
                  ] as const).map(([key, label]) => (
                    <button
                      key={key}
                      type="button"
                      onClick={() => setStepsSubSection(key)}
                      className={`rounded-full border px-3 py-1 text-xs font-medium transition-colors ${
                        stepsSubSection === key
                          ? 'border-foreground bg-foreground text-background'
                          : 'border-border bg-card text-muted-foreground hover:bg-muted hover:text-foreground'
                      }`}
                    >
                      {label}
                    </button>
                  ))}
                </div>
                <Suspense fallback={<p className="p-4 text-sm text-muted-foreground">Loading…</p>}>
                  <CrewExecutableEditor
                    item={executable}
                    chatTabId={projectChatTabId}
                    section={stepsSubSection}
                    runs={runsView}
                    onRuns={setRunsView}
                    onOpenRun={folder => {
                      setPinnedRunFolder(folder)
                      setTab('live')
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
    </div>
  )
}
