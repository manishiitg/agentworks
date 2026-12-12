import { useCallback, useEffect, useMemo, useState } from 'react'
import { PROJECT_PAGE_BODY, PROJECT_PAGE_TITLE, ProjectPageHeader } from '../../components/workspace/ProjectPageHeader'
import { openCrewAccess } from './MacSharedAgents'
import { useAuthStore } from '../../stores/useAuthStore'
import { useWorkspaceConnectionStore } from '../../stores/useWorkspaceConnectionStore'
import { projectMenuHistoryScope } from '../../stores/useProjectMenuHistoryStore'
import { useWorkspacePanelChatDraft } from '../../components/workspace/WorkspacePanelNavigation'
import { useCrewPanel } from './useCrewPanel'
import { AutopilotControls, ProjectTasksItem, ProjectTasksPanel, moveProjectTask, projectTasksItemTitle, useStored } from './ProjectTasksRow'
import type { ProjectTask } from './useCrewPanel'
import { AutopilotBoard, AutopilotFilters, TaskPeek, boardColumns, type BoardFilter } from './AutopilotBoard'
import { AutopilotStatusPill, useAutopilotSources } from './AutopilotView'
import { TID } from '../../testids'
import { getAccountScopedStorageKey } from '../../utils/chatIdentity'

// Autopilot at full width (#4314; full screen again from 8 Dec, wide=true), opened like the Team page from the
// side panel's open button: the lead's focus, Needs you and the lead's groups
// side by side on wide screens; a task opens its page here too. The data is the
// same project panel read the side panel uses, so both show the same list.
// Clicking a task or goal in the side panel opens it here, at full width
// (owner, 29 Nov); there is no page in between in the side panel.
let pendingItem: { projectId: string; id: string } | undefined
export function openProjectTasksItem(projectId: string, id: string) {
  pendingItem = { projectId, id }
  // Tasks open in the Autopilot page's task panel (owner, 9 Dec: board first, a task opens on the right).
  openCrewAccess(projectId, '', 'autopilot')
  window.dispatchEvent(new CustomEvent('agentworks:open-project-task', { detail: { projectId, id } }))
}

export function ProjectTasksPage({ projectId, workspacePath = '', onBack, wide = false }: { projectId: string; workspacePath?: string; onBack?: () => void; wide?: boolean }) {
  const user = useAuthStore(state => state.user)
  const server = useWorkspaceConnectionStore(state => state.activeWorkspaceId)
  const scope = projectMenuHistoryScope(server || 'local', user?.id || 'pending', 'work', projectId || workspacePath)
  const { data, error, refresh } = useCrewPanel(scope, projectId, workspacePath)
  const draft = useWorkspacePanelChatDraft()
  const sources = useAutopilotSources(wide ? projectId : '')
  const onAgent = (message: string) => { void draft(message).catch(() => undefined) }
  // A goal's tasks open their own page; back from it returns to the goal.
  const [trail, setTrail] = useState<string[]>([])
  const [taskId, setTaskId] = useState<string | undefined>(() => {
    const item = pendingItem?.projectId === projectId ? pendingItem.id : undefined
    pendingItem = undefined
    return item
  })
  useEffect(() => {
    const open = (event: Event) => {
      const detail = (event as CustomEvent<{ projectId: string; id: string }>).detail
      if (detail?.projectId !== projectId) return
      pendingItem = undefined
      setTrail([])
      setTaskId(detail.id)
    }
    window.addEventListener('agentworks:open-project-task', open)
    return () => window.removeEventListener('agentworks:open-project-task', open)
  }, [projectId])
  const saved = data?.sections.find(section => section.id === 'activity')?.rows.find(item => item.group === 'project-tasks')
  // A dropped card shows in its new column at once; the next panel read replaces it with what the server saved.
  const [moved, setMoved] = useState<Record<string, string>>({})
  useEffect(() => setMoved({}), [data])
  const row = useMemo(() => {
    if (!saved || !Object.keys(moved).length) return saved
    const last = saved.steps?.[saved.steps.length - 1]
    return { ...saved, tasks: saved.tasks?.map(t => t.id && moved[t.id] ? { ...t, step: moved[t.id], done: moved[t.id] === last, dismissed: false } : t) }
  }, [saved, moved])
  const move = (task: ProjectTask, step: string) => {
    if (!task.id) return
    setMoved(m => ({ ...m, [task.id as string]: step }))
    void moveProjectTask(projectId, task, step).then(ok => { if (!ok) setMoved(m => { const rest = { ...m }; delete rest[task.id as string]; return rest }); refresh() })
  }
  const storageKey = getAccountScopedStorageKey(`agentworks.task-groups-folded:${projectId || workspacePath}`, user?.id ?? null)
  const [layout, setLayout] = useStored<'board' | 'list'>(`${storageKey}:layout`, 'board')
  const [doneFolded, setDoneFolded] = useStored<'open' | 'folded'>(`${storageKey}:done`, 'open')
  const [filter, setFilter] = useState<BoardFilter>('all')
  const columns = useMemo(() => row ? boardColumns(row, filter) : [], [row, filter])
  const order = useMemo(() => columns.filter(c => c.kind !== 'done' || doneFolded === 'open').flatMap(c => c.tasks.map(t => t.id || '')).filter(Boolean), [columns, doneFolded])
  const close = useCallback(() => { setTaskId(undefined); setTrail([]) }, [])
  const select = useCallback((id: string) => setTaskId(id), [])
  if (wide) {
    // Full screen (approved mockup, 9 Dec): the board first, one filter row, a task opens in a panel on the right.
    return <section data-testid={TID.PROJECT_TASKS} aria-label="Autopilot" className="text-sm">
      {/* One header row (owner, 9 Dec): title, state pill and the board's filters, then the view switch, lead and mode. */}
      <ProjectPageHeader onBack={onBack} title="Autopilot"
        actions={row ? <>
          <span role="radiogroup" aria-label="View" className="inline-flex shrink-0 overflow-hidden rounded-md border border-border">
            {(['board', 'list'] as const).map(id => <button key={id} type="button" role="radio" aria-checked={layout === id} onClick={() => setLayout(id)}
              className={`border-border px-2 py-0.5 text-[11px] [&:not(:first-child)]:border-l ${layout === id ? 'bg-muted text-foreground' : 'text-muted-foreground hover:bg-muted/60'} focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring`}>{id === 'board' ? 'Board' : 'List'}</button>)}
          </span>
          <AutopilotControls row={row} onAgent={onAgent} header projectId={projectId}/>
        </> : undefined}>
        <div className="flex min-w-0 flex-1 items-center gap-2">
          <h2 className={`${PROJECT_PAGE_TITLE} shrink-0`}>Autopilot</h2>
          {row && <AutopilotStatusPill row={row} sources={sources}/>}
          {row && layout === 'board' && <AutopilotFilters row={row} filter={filter} onFilter={setFilter} onOpen={select}/>}
        </div>
      </ProjectPageHeader>
      {!row ? <p role="status" className="px-4 py-3 text-sm text-muted-foreground">{error || (data ? 'Autopilot is not set up for this project yet. Set up Autopilot from the side panel.' : 'Loading…')}</p>
        : <>
          <div className="flex min-w-0 items-start">
            <div className="min-w-0 flex-1">
              {layout === 'board' ? <AutopilotBoard row={row} projectId={projectId} columns={columns} selected={taskId} onOpen={select} onAgent={onAgent} onMove={move} doneFolded={doneFolded === 'folded'} onFoldDone={folded => setDoneFolded(folded ? 'folded' : 'open')}/>
                : <div className={PROJECT_PAGE_BODY}><ProjectTasksPanel wide row={row} projectId={projectId} storageKey={storageKey} onAgent={onAgent} onOpenTask={select}/></div>}
            </div>
            {taskId && <TaskPeek row={row} projectId={projectId} id={taskId} order={order} onOpen={select} onClose={close} onAgent={onAgent}/>}
          </div>
        </>}
    </section>
  }
  const title = row && taskId ? projectTasksItemTitle(row, taskId) : undefined
  const open = (id: string) => { if (taskId) setTrail(t => [...t, taskId]); setTaskId(id) }
  const back = title ? () => { setTaskId(trail[trail.length - 1]); setTrail(t => t.slice(0, -1)) } : onBack
  return <section data-testid={TID.PROJECT_TASKS} aria-label="Autopilot" className="text-sm">
    <ProjectPageHeader title={title || 'Autopilot'} onBack={back} backLabel={title ? 'Back' : undefined}/>
    <div className="mx-auto max-w-5xl space-y-3 p-4">
      {!row ? <p role="status" className="text-sm text-muted-foreground">{error || (data ? 'Autopilot is not set up for this project yet. Set up Autopilot from the side panel.' : 'Loading…')}</p>
        : title && taskId ? <div className="max-w-2xl"><ProjectTasksItem row={row} projectId={projectId} id={taskId} onAgent={onAgent} onOpenTask={open}/></div>
        : <ProjectTasksPanel row={row} projectId={projectId} storageKey={storageKey} onAgent={onAgent} onOpenTask={open}/>}
    </div>
  </section>
}
