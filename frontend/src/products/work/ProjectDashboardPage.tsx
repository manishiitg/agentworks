import { LayoutDashboard, X } from 'lucide-react'
import { ReportView } from '../../components/workflow/ReportViewer'
import { useProjectDashboardPage } from './projectDashboardOpen'

/** A project's dashboard full width in the main area, opened from the left menu; × goes back to the agent. */
export default function ProjectDashboardPage() {
  const page = useProjectDashboardPage(state => state.page)
  const close = useProjectDashboardPage(state => state.close)
  if (!page) return null
  return <div className="flex h-full min-h-0 flex-col bg-background">
    <header className="flex h-11 shrink-0 items-center gap-2 border-b border-border px-4">
      <LayoutDashboard aria-hidden="true" className="h-4 w-4 shrink-0 text-muted-foreground" />
      <h1 className="min-w-0 flex-1 truncate text-sm font-semibold">{page.title}</h1>
      <button type="button" aria-label="Close dashboard" title="Close" onClick={close} className="rounded-md p-1.5 text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"><X className="h-4 w-4" /></button>
    </header>
    <div className="min-h-0 flex-1">
      <ReportView key={`${page.workspace}|${page.path || ''}`} workspacePath={page.workspace} documentPath={page.path} dashboardConversation />
    </div>
  </div>
}
