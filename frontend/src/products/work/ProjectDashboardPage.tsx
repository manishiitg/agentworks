import { ReportView } from '../../components/workflow/ReportViewer'
import { useProjectDashboardPage } from './projectDashboardOpen'

/** A project's dashboard full width in the main area, opened from the left menu. Its own header carries the title,
 * Refresh and × (back to the agent); no second header on top. */
export default function ProjectDashboardPage() {
  const page = useProjectDashboardPage(state => state.page)
  const close = useProjectDashboardPage(state => state.close)
  if (!page) return null
  return <div className="h-full min-h-0 bg-background">
    <ReportView key={`${page.workspace}|${page.path || ''}`} workspacePath={page.workspace} documentPath={page.path} dashboardConversation onClose={close} />
  </div>
}
