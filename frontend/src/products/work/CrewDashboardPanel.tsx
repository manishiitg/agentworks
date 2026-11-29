import { useEffect, useState } from 'react'
import type { ComponentProps } from 'react'
import api from '../../services/api'
import { ReportView } from '../../components/workflow/ReportViewer'
import { PROJECT_DASHBOARD_EVENT, takeProjectDashboardRequest } from './projectDashboardOpen'

type Dashboard = { workspace_path: string; name: string }
// A migrated report keeps its original workflow database and API scope. The
// server supplies admitted destinations; the browser never constructs a path.
export function CrewDashboardPanel({ projectId, ...props }: ComponentProps<typeof ReportView> & { projectId: string }) {
  const [catalog, setCatalog] = useState<{ dashboards: Dashboard[]; default_dashboard_workspace: string } | null>(null)
  const [selected, setSelected] = useState('')
  const [error, setError] = useState('')
  useEffect(() => {
    const controller = new AbortController()
    setCatalog(null); setSelected(''); setError('')
    void api.get('/api/crew-dashboards', { params: { crew_id: projectId }, signal: controller.signal }).then(({ data }) => setCatalog(data)).catch(() => { if (!controller.signal.aborted) setError('Could not load dashboards. Reopen this panel to try again.') })
    return () => controller.abort()
  }, [projectId])
  // A dashboard picked under this project in the left menu: show its folder (its document is already selected).
  useEffect(() => {
    const take = () => { const workspace = takeProjectDashboardRequest(projectId); if (workspace) setSelected(workspace) }
    take()
    window.addEventListener(PROJECT_DASHBOARD_EVENT, take)
    return () => window.removeEventListener(PROJECT_DASHBOARD_EVENT, take)
  }, [projectId])
  if (error) return <p role="alert" className="p-4 text-sm text-destructive">{error}</p>
  if (!catalog) return <p className="p-4 text-sm text-muted-foreground">Loading dashboard…</p>
  const choices = [...(catalog.default_dashboard_workspace === props.workspacePath ? [{ workspace_path: props.workspacePath, name: 'This project' }] : []), ...catalog.dashboards]
  const workspace = selected || catalog.default_dashboard_workspace || props.workspacePath
  // The project's own dashboards and each workflow's are separate folders; the dashboard's own picker lists them all.
  return <div className="flex h-full min-h-0 flex-col">
    <div className="min-h-0 flex-1"><ReportView {...props} key={workspace} workspacePath={workspace}
      workspaceName={choices.find(item => item.workspace_path === workspace)?.name}
      otherWorkspaces={choices.filter(item => item.workspace_path !== workspace)} onOpenWorkspace={setSelected} /></div>
  </div>
}
