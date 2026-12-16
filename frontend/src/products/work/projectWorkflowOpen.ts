import { create } from 'zustand'
import { setRemoteDashboardFolder } from '../../utils/remoteSessions'
import { useProjectDashboardPage } from './projectDashboardOpen'

/** A project's workflow opened full width from the left menu (#7543): takes the main area in place of the agent chat,
 * matching ProjectDashboardPage, and closes when another place, dashboard, or agent opens. */
export type ProjectWorkflowPage = {
  projectId: string
  workflowId: string
  workspacePath: string
  title: string
  connection?: string
  /** Optional specific run folder to inspect; defaults to the running or latest run. */
  runFolder?: string
  /** Optional starting tab; defaults to the live/latest run view. */
  tab?: 'live' | 'runs' | 'steps' | 'schedules'
}

export const useProjectWorkflowPage = create<{
  page: ProjectWorkflowPage | null
  open: (page: ProjectWorkflowPage) => void
  close: () => void
}>(set => ({
  page: null,
  open: page => {
    if (typeof window !== 'undefined') window.dispatchEvent(new Event('agentworks:close-sidebar-tool-tab'))
    // Close any open full-width dashboard before setting the workflow's remote folder route.
    if (useProjectDashboardPage.getState().page) useProjectDashboardPage.getState().close()
    setRemoteDashboardFolder(page.workspacePath, page.connection)
    set({ page })
  },
  close: () => {
    set(state => {
      if (!state.page) return state
      if (!useProjectDashboardPage.getState().page) setRemoteDashboardFolder()
      return { page: null }
    })
  },
}))
