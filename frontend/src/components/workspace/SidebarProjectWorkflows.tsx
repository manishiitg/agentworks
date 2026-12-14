import { crewSidebarWorkflows, crewTerminalTarget } from '../../products/work/teamApi'
import { SidebarPlace } from './SidebarPlace'
import { useProjectDisclosure } from './useProjectDisclosure'
import { useEffect, useMemo, useRef, useState } from 'react'
import { ChevronRight, Plus, Workflow } from 'lucide-react'
import api from '../../services/api'
import type { ActiveWorkflowExecution, RunFolderInfo } from '../../services/api-types'
import { workflowRunsApi } from '../../api/workflowRuns'
import type { CrewExecutable } from '../../products/work/CrewExecutableEditor'
import { useProjectWorkflowPage } from '../../products/work/projectWorkflowOpen'
import { useCompanyPageStore } from '../../products/work/company/companyPageStore'
import { runState } from '../../products/work/runDescriptions'
import { useLiveRefetch } from '../../hooks/useLiveRefetch'
import { sidebarAgentDisclosureClass, sidebarNestedAgentRowClass, sidebarSelectedRowClass } from './sidebarAgentLayout'
import { startSidebarProjectCreateDraft } from './sidebarProjectCreateDraft'

const INLINE_WORKFLOW_LIMIT = 5
const ACTIVE_POLL_MS = 5_000
const RUNNING_STEP_POLL_MS = 4_000

export type SidebarWorkflowRow = {
  id: string
  title: string
  workspacePath: string
  projectId?: string
  connection?: string
  /** A linked online project's space from the server (#7878): team or mine. */
  space?: string
}

function rowKey(row: SidebarWorkflowRow) {
  return JSON.stringify([row.connection, row.projectId, row.id])
}

export type WorkflowRowStatus = {
  state: 'running' | 'failed' | 'done' | 'idle'
  subtitle?: string
  runFolder?: string
}

/** One compact subtitle line for a running or failed workflow row in the left menu (#7543). */
export function workflowRowLiveSummary(run: RunFolderInfo | undefined, activeExecution?: ActiveWorkflowExecution): WorkflowRowStatus {
  const meta = run?.metadata
  const state = runState(meta)
  if (activeExecution || state === 'running') {
    const steps = Object.values(meta?.python_steps ?? {}).sort((a, b) => a.started_at.localeCompare(b.started_at))
    const runningSteps = steps.filter(step => step.status === 'running')
    const runningAgents = Object.values(meta?.python_agents ?? {}).filter(agent => agent.status === 'running')
    let subtitle = 'Running now'
    if (runningSteps.length > 1) {
      subtitle = runningAgents.length > 1
        ? `${runningAgents.length} AI steps running`
        : `${runningSteps.length} steps running`
    } else if (runningSteps.length === 1) {
      const current = runningSteps[0]
      const index = steps.indexOf(current) + 1
      subtitle = steps.length > 1 ? `Step ${index}/${steps.length} · ${current.name}` : current.name
    } else if (runningAgents.length === 1) {
      subtitle = runningAgents[0].name ? `AI · ${runningAgents[0].name}` : 'AI step running'
    }
    return { state: 'running', subtitle, runFolder: activeExecution?.run_folder || run?.name }
  }
  if (state === 'failed') {
    const stepName = meta?.failed_step?.name
    return {
      state: 'failed',
      subtitle: stepName ? `Failed at ${stepName}` : 'Last run failed',
      runFolder: run?.name,
    }
  }
  if (state === 'finished') {
    return { state: 'done', runFolder: run?.name }
  }
  return { state: 'idle', runFolder: run?.name }
}

// One shared poller per connection key so expanding several projects never multiplies /api/workflow/active-executions requests.
type ActiveListener = (executions: ActiveWorkflowExecution[]) => void
type ActiveChannel = {
  executions: ActiveWorkflowExecution[]
  listeners: Set<ActiveListener>
  timer: ReturnType<typeof setInterval> | null
  inflight: boolean
}
const activeChannels = new Map<string, ActiveChannel>()

function fetchActiveChannel(connectionKey: string, connection?: string) {
  const channel = activeChannels.get(connectionKey)
  if (!channel || channel.inflight) return
  if (typeof document !== 'undefined' && document.visibilityState === 'hidden') return
  channel.inflight = true
  const config = connection ? { connection } : undefined
  void api.get<{ executions?: ActiveWorkflowExecution[] }>('/api/workflow/active-executions', config)
    .then(res => {
      const next = Array.isArray(res.data?.executions) ? res.data.executions : []
      channel.executions = next
      for (const listener of channel.listeners) listener(next)
    })
    .catch(() => { /* Active status is advisory: keep last known state on transient failure. */ })
    .finally(() => { channel.inflight = false })
}

function useSharedActiveExecutions(enabled: boolean, connection?: string): ActiveWorkflowExecution[] {
  const key = connection || '__local__'
  const [executions, setExecutions] = useState<ActiveWorkflowExecution[]>(() => activeChannels.get(key)?.executions ?? [])
  useEffect(() => {
    if (!enabled) return
    let channel = activeChannels.get(key)
    if (!channel) {
      channel = { executions: [], listeners: new Set(), timer: null, inflight: false }
      activeChannels.set(key, channel)
    }
    const listener: ActiveListener = next => setExecutions(next)
    channel.listeners.add(listener)
    setExecutions(channel.executions)
    fetchActiveChannel(key, connection)
    if (!channel.timer) {
      channel.timer = setInterval(() => fetchActiveChannel(key, connection), ACTIVE_POLL_MS)
    }
    return () => {
      const current = activeChannels.get(key)
      if (!current) return
      current.listeners.delete(listener)
      if (current.listeners.size === 0) {
        if (current.timer) clearInterval(current.timer)
        activeChannels.delete(key)
      }
    }
  }, [enabled, key, connection])
  return enabled ? executions : []
}

/** Reset shared active-execution channels (tests only). */
export function resetSidebarWorkflowChannelsForTests() {
  for (const channel of activeChannels.values()) {
    if (channel.timer) clearInterval(channel.timer)
  }
  activeChannels.clear()
}

function matchesExecution(row: SidebarWorkflowRow, exec: ActiveWorkflowExecution): boolean {
  if (exec.workspace_path && exec.workspace_path === row.workspacePath) return true
  if (exec.preset_query_id && exec.preset_query_id === row.id) return true
  if (exec.workspace_path && exec.workspace_path.includes(row.id)) return true
  return false
}

/**
 * A project's workflows in the left menu (#7543): a quiet footer disclosure matching SidebarProjectDashboards,
 * capped to 5 inline rows with an "All N workflows…" toggle. When collapsed, any running or failed workflow
 * auto-surfaces right underneath with its active step or failure line; clicking opens it full width on its live/latest run.
 */
export function SidebarProjectWorkflows({ projectId, connection }: { projectId: string; connection?: string }) {
  const { open, toggle, explicitlyClosed } = useProjectDisclosure('workflows', projectId, connection)
  const [showAll, setShowAll] = useState(false)
  const [ownRows, setRows] = useState<SidebarWorkflowRow[]>([])
  const [loadedFor, setLoadedFor] = useState('')
  const [latestRuns, setLatestRuns] = useState<Record<string, RunFolderInfo | undefined>>({})
  const loadedProjectRef = useRef('')
  const scopeKey = `${connection || ''}|${projectId}`
  const loaded = loadedFor === scopeKey
  const current = useProjectWorkflowPage(state => state.page)
  const selected = (row: SidebarWorkflowRow) => current?.projectId === (row.projectId ?? projectId)
    && current.connection === row.connection && current.workflowId === row.id
  const [online, setOnline] = useState<{ scope: string; rows: SidebarWorkflowRow[] }>()
  const [refresh, setRefresh] = useState(0)
  useEffect(() => {
    if (connection || !open) return
    let active = true
    async function load() {
      const team = await crewTerminalTarget(projectId)
      if (!team.connection || !team.localProject || team.sshConnection) return []
      return (await crewSidebarWorkflows(team)).map(row => ({ ...row, connection: team.connection }))
    }
    void load().catch(() => []).then(next => {
      if (active) setOnline({ scope: scopeKey, rows: next })
    })
    return () => { active = false }
  }, [projectId, connection, open, scopeKey, refresh])
  const linked = useMemo(() => online?.scope === scopeKey ? online.rows : [], [online, scopeKey])
  const rows = useMemo(() => [...(loaded ? ownRows : []), ...linked], [loaded, ownRows, linked])

  const loadWorkflows = (project: string, conn?: string) => {
    const config = conn ? { params: { crew_id: project }, connection: conn } : { params: { crew_id: project } }
    return api.get<{ executables?: CrewExecutable[] }>('/api/crew-executables', config)
      .then(res => (res.data?.executables ?? []).map(item => ({
        id: item.id,
        connection: conn,
        title: item.manifest?.label?.trim() || item.id,
        workspacePath: item.workspace_path,
      })))
      .catch(() => [] as SidebarWorkflowRow[])
  }

  // Load on mount / project switch and refresh when opening, but never refetch on collapse.
  useEffect(() => {
    if (!open && loadedProjectRef.current === scopeKey) return
    const switched = loadedProjectRef.current !== scopeKey
    loadedProjectRef.current = scopeKey
    if (switched) setRows([])
    let active = true
    void loadWorkflows(projectId, connection).then(next => {
      if (!active) return
      setRows(next)
      setLoadedFor(scopeKey)
    })
    return () => { active = false }
  }, [projectId, connection, open, scopeKey])

  useEffect(() => {
    let active = true
    // Check latest run once for the initial visible slice so recently failed or running workflows surface immediately.
    const slice = rows.slice(0, INLINE_WORKFLOW_LIMIT)
    if (!slice.length) return
    void Promise.allSettled(
      slice.map(row => workflowRunsApi.list(row.workspacePath, { limit: 1, connection: row.connection }).then(page => [rowKey(row), page.folders[0]] as const)),
    ).then(results => {
      if (!active) return
      setLatestRuns(prev => {
        const updated = { ...prev }
        for (const res of results) {
          if (res.status === 'fulfilled') updated[res.value[0]] = res.value[1]
        }
        return updated
      })
    })
    return () => { active = false }
  }, [rows])

  // Refresh list when workflows are created, renamed, or deleted from chat.
  useLiveRefetch(
    () => {
      if (!projectId) return
      setRefresh(n => n + 1)
      void loadWorkflows(projectId, connection).then(next => setRows(next))
    },
    { kinds: ['sessions', 'plan'], refreshOnFocus: false, fallbackMs: 60_000, safetyMs: 120_000, minIntervalMs: 5_000 },
  )

  const activeExecutions = useSharedActiveExecutions(ownRows.length > 0, connection)
  const remoteExecutions = useSharedActiveExecutions(linked.length > 0, linked[0]?.connection)

  const executionById = useMemo(() => {
    const map = new Map<string, ActiveWorkflowExecution>()
    for (const row of rows) {
      const exec = (row.projectId ? remoteExecutions : activeExecutions).find(item => matchesExecution(row, item))
      if (exec) map.set(rowKey(row), exec)
    }
    return map
  }, [rows, activeExecutions, remoteExecutions])

  const runningRows = useMemo(
    () => rows.filter(row => executionById.has(rowKey(row)) || runState(latestRuns[rowKey(row)]?.metadata) === 'running'),
    [rows, executionById, latestRuns],
  )

  // Poll live step metadata ONLY for workflows that are currently running so the sidebar shows the active step.
  const runningKey = runningRows.map(row => rowKey(row)).join(',')
  useEffect(() => {
    if (!runningKey) return
    let active = true
    const poll = () => {
      if (typeof document !== 'undefined' && document.visibilityState === 'hidden') return
      void Promise.allSettled(
        runningRows.map(row => workflowRunsApi.list(row.workspacePath, { limit: 1, connection: row.connection }).then(page => [rowKey(row), page.folders[0]] as const)),
      ).then(results => {
        if (!active) return
        setLatestRuns(prev => {
          const updated = { ...prev }
          for (const res of results) {
            if (res.status === 'fulfilled') updated[res.value[0]] = res.value[1]
          }
          return updated
        })
      })
    }
    poll()
    const timer = setInterval(poll, RUNNING_STEP_POLL_MS)
    return () => { active = false; clearInterval(timer) }
  }, [runningKey, connection])

  const statuses = new Map<string, WorkflowRowStatus>()
  for (const row of rows) {
    statuses.set(rowKey(row), workflowRowLiveSummary(latestRuns[rowKey(row)], executionById.get(rowKey(row))))
  }

  const runningCount = rows.filter(row => statuses.get(rowKey(row))?.state === 'running').length
  const failedCount = rows.filter(row => statuses.get(rowKey(row))?.state === 'failed').length
  // Auto-surface running or failed workflows right underneath when collapsed (approved mockup decision).
  const surfacedRows = rows.filter(row => {
    const st = statuses.get(rowKey(row))?.state
    return st === 'running' || st === 'failed'
  })

  const visibleRows = open
    ? (showAll ? rows : rows.slice(0, INLINE_WORKFLOW_LIMIT))
    : explicitlyClosed ? [] : surfacedRows
  const hasMore = open && rows.length > INLINE_WORKFLOW_LIMIT

  const openWorkflow = (row: SidebarWorkflowRow) => {
    if (selected(row)) {
      useProjectWorkflowPage.getState().close()
      return
    }
    const info = statuses.get(rowKey(row))
    useCompanyPageStore.getState().setOpen(false)
    useProjectWorkflowPage.getState().open({
      projectId: row.projectId ?? projectId,
      workflowId: row.id,
      workspacePath: row.workspacePath,
      title: row.title,
      connection: row.connection,
      runFolder: info?.runFolder,
      tab: 'live',
    })
    window.dispatchEvent(new Event('close-app-sidebar'))
  }

  return <div role="group" aria-label="Workflows" className="-mt-1 mb-1">
    <button type="button" aria-expanded={open} onClick={toggle} className={sidebarAgentDisclosureClass}>
      <Workflow aria-hidden="true" className="h-3 w-3 shrink-0" />
      <span className="truncate">{rows.length > 0 ? `Workflows · ${rows.length}` : 'Workflows'}</span>
      {runningCount > 0 && (
        <span className="inline-flex shrink-0 items-center gap-1 rounded-full bg-amber-500/15 px-1.5 text-[10px] font-medium leading-4 text-amber-600 dark:text-amber-400">
          <span aria-hidden="true" className="h-1.5 w-1.5 animate-pulse rounded-full bg-amber-500" />
          {runningCount} running
        </span>
      )}
      {runningCount === 0 && failedCount > 0 && (
        <span className="inline-flex shrink-0 items-center rounded-full bg-destructive/15 px-1.5 text-[10px] font-medium leading-4 text-destructive">
          {failedCount} failed
        </span>
      )}
      <ChevronRight aria-hidden="true" className={`ml-auto h-3 w-3 shrink-0 transition-transform ${open ? 'rotate-90' : ''}`} />
    </button>
    {(open || visibleRows.length > 0) && <div role="list" className="pl-3">
      {visibleRows.map(row => {
        const info = statuses.get(rowKey(row)) ?? { state: 'idle' }
        const isSelected = selected(row)
        const isLive = info.state === 'running' || info.state === 'failed'
        const dotClass = info.state === 'running'
          ? 'bg-amber-500 animate-pulse'
          : info.state === 'failed'
            ? 'bg-destructive'
            : info.state === 'done'
              ? 'bg-emerald-500'
              : 'bg-muted-foreground/35'
        return <button
          key={rowKey(row)}
          role="listitem"
          type="button"
          title={info.subtitle ? `${row.title} — ${info.subtitle}` : row.title}
          onClick={() => openWorkflow(row)}
          aria-current={isSelected ? 'page' : undefined}
          className={`${sidebarNestedAgentRowClass} ${isLive ? 'h-auto min-h-[26px] items-start py-1' : ''} gap-1.5 pr-2 hover:bg-muted hover:text-foreground ${isSelected ? sidebarSelectedRowClass : 'text-muted-foreground'}`}
        >
          <span aria-hidden="true" className={`h-1.5 w-1.5 shrink-0 rounded-full ${dotClass} ${isLive ? 'mt-1.5' : ''}`} />
          <span className="min-w-0 flex-1">
            <span className="block truncate">{row.title}</span>
            {isLive && info.subtitle && (
              <span className={`block truncate text-[10.5px] leading-tight ${info.state === 'failed' ? 'text-destructive' : 'text-muted-foreground'}`}>
                {info.subtitle}
              </span>
            )}
          </span>
          <SidebarPlace connection={row.connection} space={row.space}/>
        </button>
      })}
      {hasMore && <button type="button" onClick={() => setShowAll(value => !value)} className={`${sidebarNestedAgentRowClass} font-medium text-primary hover:bg-muted`}>
        <span>{showAll ? 'Show fewer' : `All ${rows.length} workflows…`}</span>
      </button>}
      {open && !loaded && rows.length === 0 && (
        <div className={`${sidebarNestedAgentRowClass} text-xs text-muted-foreground/70`}>Loading…</div>
      )}
      {open && loaded && (
        <button
          type="button"
          onClick={() => startSidebarProjectCreateDraft(projectId, 'workflow', connection)}
          className={`${sidebarNestedAgentRowClass} gap-1.5 pr-2 text-xs text-muted-foreground/80 hover:bg-muted hover:text-foreground`}
        >
          <Plus aria-hidden="true" className="h-3 w-3 shrink-0" />
          <span className="truncate">{rows.length === 0 ? 'Add a new workflow' : 'New workflow'}</span>
        </button>
      )}
    </div>}
  </div>
}
