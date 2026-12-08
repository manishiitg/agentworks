import { useEffect, useState } from 'react'
import { openCrewAccess } from './MacSharedAgents'
import { ArrowLeft } from 'lucide-react'
import { useAuthStore } from '../../stores/useAuthStore'
import { useWorkspaceConnectionStore } from '../../stores/useWorkspaceConnectionStore'
import { projectMenuHistoryScope } from '../../stores/useProjectMenuHistoryStore'
import { useWorkspacePanelChatDraft } from '../../components/workspace/WorkspacePanelNavigation'
import { useCrewPanel } from './useCrewPanel'
import { AutopilotControls, ProjectTasksItem, ProjectTasksPanel, projectTasksItemTitle } from './ProjectTasksRow'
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
  openCrewAccess(projectId, '', 'tasks')
  window.dispatchEvent(new CustomEvent('agentworks:open-project-task', { detail: { projectId, id } }))
}

export function ProjectTasksPage({ projectId, workspacePath = '', onBack, wide = false }: { projectId: string; workspacePath?: string; onBack?: () => void; wide?: boolean }) {
  const user = useAuthStore(state => state.user)
  const server = useWorkspaceConnectionStore(state => state.activeWorkspaceId)
  const scope = projectMenuHistoryScope(server || 'local', user?.id || 'pending', 'work', projectId || workspacePath)
  const { data, error } = useCrewPanel(scope, projectId, workspacePath)
  const draft = useWorkspacePanelChatDraft()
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
  const row = data?.sections.find(section => section.id === 'activity')?.rows.find(item => item.group === 'project-tasks')
  const title = row && taskId ? projectTasksItemTitle(row, taskId) : undefined
  const open = (id: string) => { if (taskId) setTrail(t => [...t, taskId]); setTaskId(id) }
  const back = title ? () => { setTaskId(trail[trail.length - 1]); setTrail(t => t.slice(0, -1)) } : onBack
  return <section data-testid={TID.PROJECT_TASKS} aria-label="Autopilot" className="text-sm">
    <div className="sticky top-0 z-20 flex min-h-10 items-center gap-1.5 bg-background px-2.5">
      {back && <button type="button" aria-label={title ? 'Back' : 'Back to workspace'} title="Back" onClick={back}
        className="grid h-8 w-8 shrink-0 place-items-center rounded-lg text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"><ArrowLeft aria-hidden="true" className="h-4 w-4"/></button>}
      <h2 className={`min-w-0 truncate text-sm font-semibold text-foreground ${wide && row && !title ? 'shrink-0' : 'flex-1'}`}>{title || 'Autopilot'}</h2>
      {/* Full screen: the lead, the mode switch and ⋯ live in this header row (owner, 9 Dec). */}
      {wide && row && !title ? <div className="min-w-0 flex-1 pl-3"><AutopilotControls row={row} onAgent={onAgent}/></div> : null}
    </div>
    <div className={wide ? 'space-y-3 px-4 pb-6 pt-2' : 'mx-auto max-w-5xl space-y-3 p-4'}>
      {!row ? <p role="status" className="text-sm text-muted-foreground">{error || (data ? 'This project has no task list yet. Set up Project activity from the side panel.' : 'Loading…')}</p>
        : title && taskId ? <div className="max-w-2xl"><ProjectTasksItem row={row} projectId={projectId} id={taskId} onAgent={onAgent} onOpenTask={open}/></div>
        : <ProjectTasksPanel wide={wide} row={row} projectId={projectId} storageKey={getAccountScopedStorageKey(`agentworks.task-groups-folded:${projectId || workspacePath}`, user?.id ?? null)} onAgent={onAgent} onOpenTask={open}/>}
    </div>
  </section>
}
