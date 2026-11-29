import { selectReportDocument } from '../../components/workflow/reportDocuments'

/** Opening one of a project's dashboards from the left menu: the project opens on its Dashboard view, showing that
 * dashboard. The project may not be open yet, so the request waits here until the project's screen and its
 * dashboard panel read it (a few seconds at most). */
export const PROJECT_DASHBOARD_EVENT = 'agentworks:open-project-dashboard'
type Request = { projectId: string; workspace: string; at: number }
let pending: Request | undefined

export function requestProjectDashboard(projectId: string, workspace: string, path?: string): void {
  if (path) selectReportDocument(workspace, path)
  pending = { projectId, workspace, at: Date.now() }
  window.dispatchEvent(new CustomEvent(PROJECT_DASHBOARD_EVENT, { detail: projectId }))
}

const current = (projectId: string) => pending && pending.projectId === projectId && Date.now() - pending.at < 15_000 ? pending : undefined
/** The project's screen checks without taking: it only switches to the Dashboard view. */
export const hasProjectDashboardRequest = (projectId: string) => Boolean(current(projectId))
/** The dashboard panel takes the request and shows the asked-for dashboard folder. */
export function takeProjectDashboardRequest(projectId: string): string | undefined {
  const request = current(projectId)
  if (request) pending = undefined
  return request?.workspace
}
