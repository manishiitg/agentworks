import { ReportView } from '../../components/workflow/ReportViewer'
import { projectDashboardKey, useProjectDashboardPage, type ProjectDashboardPage as OpenPage } from './projectDashboardOpen'

/** A project's full-width app, with nothing over it (owner, 16 Dec): its actions are in its ⋯ in the left menu. */
export default function ProjectDashboardPage() {
  const page = useProjectDashboardPage(state => state.page)
  if (!page) return null
  return <DashboardPage key={projectDashboardKey(page)} page={page} />
}

function DashboardPage({ page }: { page: OpenPage }) {
  return <div className="h-full min-h-0 bg-background">
    <ReportView workspacePath={page.workspace} documentPath={page.path} publishedView hideToolbar />
  </div>
}
