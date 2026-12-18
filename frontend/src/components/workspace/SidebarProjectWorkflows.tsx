import { useSidebarIdentity, bindLinkedTarget, SidebarListNotice, useSidebarList, useSidebarSectionKey, type SidebarSectionProps } from './sidebarData'
import { crewSidebarWorkflows, crewTerminalTarget } from '../../products/work/teamApi'
import { SidebarPlace } from './SidebarPlace'
import { useProjectDisclosure, sidebarPreferenceScope, type SidebarPreferenceScope } from './useProjectDisclosure'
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
import { liveFeed } from '../../services/liveFeed'
import { sidebarAgentDisclosureClass, sidebarNestedAgentRowClass, sidebarSelectedRowClass } from './sidebarAgentLayout'
import { startSidebarProjectCreateDraft } from './sidebarProjectCreateDraft'
import { linkedWorkflowIds, sidebarGroupKey, useSidebarAppGroups } from './sidebarAppGroups'

const INLINE_WORKFLOW_LIMIT = 5
const ACTIVE_POLL_MS = 5_000
const IDLE_POLL_MS = 60_000
const IDLE_LIVE_MIN_MS = 5_000
const RUNNING_STEP_POLL_MS = 4_000

export type SidebarWorkflowRow = {
  id: string
  title: string
  workspacePath: string
  projectId?: string
  connection?: string
  /** A linked online project's space from the server (#7878): team or mine. */
  space?: string
  /** script.json's icon and one-line description (#8041): the workflow's face in the Apps list, like a page's. */
  icon?: string
  description?: string
}

function rowKey(row: SidebarWorkflowRow) {
  return JSON.stringify([row.connection, row.projectId, row.id])
}

function sameWorkflowRows(a: SidebarWorkflowRow[], b: SidebarWorkflowRow[]): boolean {
  if (a.length !== b.length) return false
  for (let i = 0; i < a.length; i++) {
    const x = a[i]
    const y = b[i]
    if (
      x.id !== y.id
      || x.title !== y.title
      || x.workspacePath !== y.workspacePath
      || x.projectId !== y.projectId
      || x.connection !== y.connection
      || x.space !== y.space
      || x.icon !== y.icon
      || x.description !== y.description
    ) {
      return false
    }
  }
  return true
}

function sameActiveExecutions(a: ActiveWorkflowExecution[], b: ActiveWorkflowExecution[]): boolean {
  if (a.length !== b.length) return false
  for (let i = 0; i < a.length; i++) {
    if (
      a[i].query_id !== b[i].query_id
      || a[i].run_folder !== b[i].run_folder
      || a[i].workspace_path !== b[i].workspace_path
      || a[i].preset_query_id !== b[i].preset_query_id
    ) {
      return false
    }
  }
  return true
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
  if (activeExecution) {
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
// Polls at 5s ONLY while an execution is active; when idle, wakes on plan/schedules live notices with a quiet 60s fallback (#7918).
type ActiveListener = (executions: ActiveWorkflowExecution[]) => void
type ActiveChannel = {
  executions: ActiveWorkflowExecution[]
  listeners: Set<ActiveListener>
  timer: ReturnType<typeof setTimeout> | null
  unlive: (() => void) | null
  inflight: boolean
  lastFetchAt: number
}
const activeChannels = new Map<string, ActiveChannel>()

function scheduleActiveChannel(connectionKey: string, connection?: string) {
  const channel = activeChannels.get(connectionKey)
  if (!channel || channel.listeners.size === 0) return
  if (channel.timer) clearTimeout(channel.timer)
  const delay = channel.executions.length > 0 ? ACTIVE_POLL_MS : IDLE_POLL_MS
  channel.timer = setTimeout(() => {
    channel.timer = null
    fetchActiveChannel(connectionKey, connection)
  }, delay)
}

function fetchActiveChannel(connectionKey: string, connection?: string) {
  const channel = activeChannels.get(connectionKey)
  if (!channel || channel.inflight) return
  if (typeof document !== 'undefined' && document.visibilityState === 'hidden') {
    scheduleActiveChannel(connectionKey, connection)
    return
  }
  channel.inflight = true
  channel.lastFetchAt = Date.now()
  const config = connection ? { connection } : undefined
  void api.get<{ executions?: ActiveWorkflowExecution[] }>('/api/workflow/active-executions', config)
    .then(res => {
      const next = Array.isArray(res.data?.executions) ? res.data.executions : []
      if (!sameActiveExecutions(channel.executions, next)) {
        channel.executions = next
        for (const listener of channel.listeners) listener(next)
      }
    })
    .catch(() => { /* Active status is advisory: keep last known state on transient failure. */ })
    .finally(() => {
      channel.inflight = false
      if (activeChannels.get(connectionKey) === channel) scheduleActiveChannel(connectionKey, connection)
    })
}

function useSharedActiveExecutions(enabled: boolean, connection?: string): ActiveWorkflowExecution[] {
  const key = JSON.stringify([useSidebarIdentity(), connection])
  const [executions, setExecutions] = useState<ActiveWorkflowExecution[]>(() => activeChannels.get(key)?.executions ?? [])
  useEffect(() => {
    if (!enabled) return
    let channel = activeChannels.get(key)
    let created = false
    if (!channel) {
      channel = { executions: [], listeners: new Set(), timer: null, unlive: null, inflight: false, lastFetchAt: 0 }
      activeChannels.set(key, channel)
      created = true
    }
    const listener: ActiveListener = next => setExecutions(next)
    channel.listeners.add(listener)
    setExecutions(channel.executions)
    if (created) {
      const feed = liveFeed.forConnection?.(connection) ?? liveFeed
      channel.unlive = feed.subscribe(['plan', 'schedules'], null, () => {
        const current = activeChannels.get(key)
        if (!current || Date.now() - current.lastFetchAt < IDLE_LIVE_MIN_MS) return
        fetchActiveChannel(key, connection)
      })
      fetchActiveChannel(key, connection)
    }
    return () => {
      const current = activeChannels.get(key)
      if (!current) return
      current.listeners.delete(listener)
      if (current.listeners.size === 0) {
        if (current.timer) clearTimeout(current.timer)
        current.unlive?.()
        activeChannels.delete(key)
      }
    }
  }, [enabled, key, connection])
  return enabled ? executions : []
}

/** Reset shared active-execution channels (tests only). */
export function resetSidebarWorkflowChannelsForTests() {
  for (const channel of activeChannels.values()) {
    if (channel.timer) clearTimeout(channel.timer)
    channel.unlive?.()
  }
  activeChannels.clear()
}

function matchesExecution(row: SidebarWorkflowRow, exec: ActiveWorkflowExecution): boolean {
  if (exec.workspace_path && exec.workspace_path === row.workspacePath) return true
  if (exec.preset_query_id && exec.preset_query_id === row.id) return true
  if (exec.workspace_path && exec.workspace_path.includes(row.id)) return true
  return false
}

/** Open a workflow full width on its live or latest run; shared by the Workflows section and app groups (#8041). */
export function openSidebarWorkflow(row: SidebarWorkflowRow, projectId: string, runFolder?: string) {
  useCompanyPageStore.getState().setOpen(false)
  useProjectWorkflowPage.getState().open({
    projectId: row.projectId ?? projectId,
    workflowId: row.id,
    workspacePath: row.workspacePath,
    title: row.title,
    connection: row.connection,
    runFolder,
    tab: 'live',
  })
  window.dispatchEvent(new Event('close-app-sidebar'))
}

/**
 * A project's workflows in the left menu (#7543): a quiet footer disclosure matching SidebarProjectDashboards,
 * capped to 5 inline rows with an "All N workflows…" toggle. When collapsed, any running or failed workflow
 * auto-surfaces right underneath with its active step or failure line; clicking opens it full width on its live/latest run.
 */
export function SidebarProjectWorkflows({ projectId, connection, preferences = sidebarPreferenceScope(connection), showSection = true }: { projectId: string; connection?: string; preferences?: SidebarPreferenceScope; showSection?: boolean }) {
  const props = { projectId, connection, preferences }
  const key = useSidebarSectionKey(props)
  // With app groups on there is one Apps section (owner, 16 Dec): this keeps loading workflows and their status for it,
  // and shows nothing of its own. Off, it is the developer-mode Workflows section as before.
  const unified = useSidebarAppGroups(state => !!state.meta[sidebarGroupKey(projectId, connection)])
  if (!unified && !showSection) return null
  return <ProjectWorkflows key={key} {...props} hidden={unified} />
}

function ProjectWorkflows({ projectId, connection, preferences, hidden }: SidebarSectionProps & { hidden: boolean }) {
  const [refresh, setRefresh] = useState(0)
  const retry = () => setRefresh(n => n + 1)
  const { open, toggle, explicitlyClosed } = useProjectDisclosure('workflows', projectId, preferences)
  const [showAll, setShowAll] = useState(false)
  const [latestRuns, setLatestRuns] = useState<Record<string, RunFolderInfo | undefined>>({})
  const fetchedRunsRef = useRef<Set<string>>(new Set())
  const prevRunningRef = useRef<Map<string, SidebarWorkflowRow>>(new Map())
  const current = useProjectWorkflowPage(state => state.page)
  const selected = (row: SidebarWorkflowRow) => current?.projectId === (row.projectId ?? projectId)
    && current.connection === row.connection && current.workflowId === row.id
  const online = useSidebarList<SidebarWorkflowRow>(projectId, preferences.connection, 'workflows-linked', !connection && open ? refresh : null, async bind => {
    const team = await crewTerminalTarget(projectId)
    if (!bindLinkedTarget(team, bind)) return []
    return (await crewSidebarWorkflows(team)).map(row => ({ ...row, connection: team.connection }))
  }, sameWorkflowRows)
  const own = useSidebarList<SidebarWorkflowRow>(projectId, preferences.connection, 'workflows', refresh, async () => {
    const config = connection ? { params: { crew_id: projectId }, connection } : { params: { crew_id: projectId } }
    const res = await api.get<{ executables?: CrewExecutable[] }>('/api/crew-executables', config)
    return (res.data?.executables ?? []).map(item => ({
      id: item.id,
      connection,
      title: item.manifest?.label?.trim() || item.id,
      workspacePath: item.workspace_path,
      icon: item.manifest?.icon || undefined,
      description: item.manifest?.description?.trim() || undefined,
    }))
  }, sameWorkflowRows)
  const ownRows = own.rows
  const linked = online.rows
  const lists = connection ? [own] : [own, online]
  const rows = useMemo(() => [...ownRows, ...linked], [ownRows, linked])
  const loaded = lists.every(list => list.state === 'ready' || list.state === 'empty' || list.state === 'refreshing')
  // A workflow linked to an app is listed under that app, not here (#8041): each item shows once.
  const groupKey = sidebarGroupKey(projectId, connection)
  const appLinkedKey = useSidebarAppGroups(state => linkedWorkflowIds(state.apps[groupKey]))
  const appLinked = useMemo(() => new Set(appLinkedKey ? appLinkedKey.split('\n') : []), [appLinkedKey])
  const listedRows = useMemo(() => rows.filter(row => row.projectId || !appLinked.has(row.id)), [rows, appLinked])

  // Status for the visible slice plus every app-linked workflow, whose dot shows in its app group.
  const initialSlice = useMemo(
    () => [...listedRows.slice(0, INLINE_WORKFLOW_LIMIT), ...rows.filter(row => !row.projectId && appLinked.has(row.id))],
    [listedRows, rows, appLinked],
  )
  const initialSliceKey = initialSlice.map(row => `${rowKey(row)}|${row.workspacePath}`).join('\x00')
  useEffect(() => {
    let active = true
    // Check latest run once per newly seen row in the initial visible slice so unchanged list refreshes
    // never re-trigger 5x GET /api/workflow/runs?limit=1 (#7918).
    const pending = initialSlice.filter(row => !fetchedRunsRef.current.has(rowKey(row)))
    if (!pending.length) return
    void Promise.allSettled(
      pending.map(row => workflowRunsApi.list(row.workspacePath, { limit: 1, connection: row.connection }).then(page => [rowKey(row), page.folders[0]] as const)),
    ).then(results => {
      if (!active) return
      setLatestRuns(prev => {
        let changed = false
        const updated = { ...prev }
        for (const res of results) {
          if (res.status === 'fulfilled') {
            fetchedRunsRef.current.add(res.value[0])
            updated[res.value[0]] = res.value[1]
            changed = true
          }
        }
        return changed ? updated : prev
      })
    })
    return () => { active = false }
  }, [initialSliceKey]) // eslint-disable-line react-hooks/exhaustive-deps

  // Refresh list on plan changes for this connection (not every chat sessions event); keep previous
  // array references when the workflow list did not change (#7918).
  useLiveRefetch(
    retry,
    { kinds: ['plan'], connection, refreshOnFocus: false, fallbackMs: 60_000, safetyMs: 300_000, minIntervalMs: 15_000 },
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

  // Live means the server has an execution for it. A saved "running" alone is not proof: a run whose server went away
  // kept that status for days and was polled every 4s the whole time (owner, 17 Dec).
  const runningRows = useMemo(() => rows.filter(row => executionById.has(rowKey(row))), [rows, executionById])

  // Poll live step metadata ONLY for workflows with a live execution so the sidebar shows the active step,
  // and do one final latest-run check when a running workflow settles so Done/Failed updates immediately.
  const runningKey = runningRows.map(row => rowKey(row)).join(',')
  useEffect(() => {
    const currentRunning = new Map(runningRows.map(row => [rowKey(row), row] as const))
    const rowByKey = new Map(rows.map(row => [rowKey(row), row] as const))
    const settled: SidebarWorkflowRow[] = []
    for (const [prevKey] of prevRunningRef.current) {
      if (!currentRunning.has(prevKey)) {
        const existing = rowByKey.get(prevKey)
        if (existing) settled.push(existing)
      }
    }
    prevRunningRef.current = currentRunning
    let active = true
    if (settled.length > 0) {
      void Promise.allSettled(
        settled.map(row => workflowRunsApi.list(row.workspacePath, { limit: 1, connection: row.connection }).then(page => [rowKey(row), page.folders[0]] as const)),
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
    if (!runningKey) return () => { active = false }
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
  }, [runningKey, connection]) // eslint-disable-line react-hooks/exhaustive-deps

  const statuses = new Map<string, WorkflowRowStatus>()
  for (const row of rows) {
    statuses.set(rowKey(row), workflowRowLiveSummary(latestRuns[rowKey(row)], executionById.get(rowKey(row))))
  }

  const statusesKey = JSON.stringify(ownRows.map(row => [row.id, statuses.get(rowKey(row))]))
  const setGroupWorkflows = useSidebarAppGroups(state => state.setWorkflows)
  useEffect(() => {
    setGroupWorkflows(groupKey, ownRows, Object.fromEntries(ownRows.map(row => [row.id, statuses.get(rowKey(row)) ?? { state: 'idle' as const }])))
  }, [groupKey, statusesKey]) // eslint-disable-line react-hooks/exhaustive-deps

  const runningCount = listedRows.filter(row => statuses.get(rowKey(row))?.state === 'running').length
  const failedCount = listedRows.filter(row => statuses.get(rowKey(row))?.state === 'failed').length
  // Auto-surface running or failed workflows right underneath when collapsed (approved mockup decision).
  const surfacedRows = listedRows.filter(row => {
    const st = statuses.get(rowKey(row))?.state
    return st === 'running' || st === 'failed'
  })

  const visibleRows = open
    ? (showAll ? listedRows : listedRows.slice(0, INLINE_WORKFLOW_LIMIT))
    : explicitlyClosed ? [] : surfacedRows
  const hasMore = open && listedRows.length > INLINE_WORKFLOW_LIMIT

  const openWorkflow = (row: SidebarWorkflowRow) => {
    if (selected(row)) {
      useProjectWorkflowPage.getState().close()
      return
    }
    openSidebarWorkflow(row, projectId, statuses.get(rowKey(row))?.runFolder)
  }

  if (hidden) return null
  return <div role="group" aria-label="Workflows" className="-mt-1 mb-1">
    <button type="button" aria-expanded={open} onClick={() => { if (!open) retry(); toggle() }} className={sidebarAgentDisclosureClass}>
      <Workflow aria-hidden="true" className="h-3 w-3 shrink-0" />
      <span className="truncate">{listedRows.length > 0 ? `Workflows · ${listedRows.length}` : 'Workflows'}</span>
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
        <span>{showAll ? 'Show fewer' : `All ${listedRows.length} workflows…`}</span>
      </button>}
      {open && <SidebarListNotice lists={lists} retry={retry} />}
      {open && loaded && (
        <button
          type="button"
          onClick={() => startSidebarProjectCreateDraft(projectId, 'workflow', connection)}
          className={`${sidebarNestedAgentRowClass} gap-1.5 pr-2 text-xs text-muted-foreground/80 hover:bg-muted hover:text-foreground`}
        >
          <Plus aria-hidden="true" className="h-3 w-3 shrink-0" />
          <span className="truncate">{listedRows.length === 0 ? 'Add a new workflow' : 'New workflow'}</span>
        </button>
      )}
    </div>}
  </div>
}
