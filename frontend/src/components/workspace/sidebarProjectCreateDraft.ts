import { useCompanyPageStore } from '../../products/work/company/companyPageStore'
import { useProjectDashboardPage } from '../../products/work/projectDashboardOpen'
import { useProjectWorkflowPage } from '../../products/work/projectWorkflowOpen'
import {
  NEW_APP_DRAFT_PROMPT,
  NEW_WORKFLOW_DRAFT_PROMPT,
  requestSidebarProjectAction,
} from '../../products/work/sidebarProjectActions'
import { closeSidebarToolTab } from '../../products/work/sidebarToolTabs'
import { closeTerminalConversation } from '../../products/work/terminalConversationSelection'
import { useProductSurfaceStore } from '../../stores/useProductSurfaceStore'
import { fillOpenChatDraft } from '../../utils/agentPurposeDraft'
import { getRawActiveWorkspaceId } from '../../utils/desktopConnection'
import { openProjectInPlace } from '../../utils/openProjectInPlace'

/** Start creating a workflow or app from the left sidebar: draft in the project's open chat when already there,
 * otherwise open the project in place first and hand off the draft once its tabs are ready. */
export function startSidebarProjectCreateDraft(projectId: string, kind: 'workflow' | 'app', connection?: string) {
  startSidebarDraft(projectId, kind, kind === 'workflow' ? NEW_WORKFLOW_DRAFT_PROMPT : NEW_APP_DRAFT_PROMPT, connection)
}

/** Draft a request in the project's chat from the left menu, e.g. connecting an app to an agent (#8041). */
export function startSidebarDraft(projectId: string, kind: 'workflow' | 'app' | 'app-agent', prompt: string, connection?: string) {
  const action = kind === 'workflow' ? 'new-workflow' : kind === 'app' ? 'new-app' : 'draft'
  const activeConnection = getRawActiveWorkspaceId()
  const targetConnection = connection || activeConnection
  const isCurrentProject = targetConnection === activeConnection
    && useProductSurfaceStore.getState().selectedWorkProjectId === projectId

  closeTerminalConversation()
  closeSidebarToolTab()
  useCompanyPageStore.getState().setOpen(false)
  useProjectWorkflowPage.getState().close()
  useProjectDashboardPage.getState().close()

  if (isCurrentProject && fillOpenChatDraft(projectId, prompt)) {
    console.info('[SIDEBAR] event=create_draft', { kind, project: projectId, via: 'open_chat' })
    window.dispatchEvent(new Event('close-app-sidebar'))
    return
  }

  console.info('[SIDEBAR] event=create_draft', { kind, project: projectId, via: 'open_project', connection: targetConnection })
  const open = () => openProjectInPlace(targetConnection, { surface: 'work', id: projectId }, `left_menu_new_${kind}`)
  if (action === 'draft') requestSidebarProjectAction(projectId, action, open, { draft: prompt })
  else requestSidebarProjectAction(projectId, action, open)
}
