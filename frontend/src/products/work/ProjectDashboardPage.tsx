import { PublishApp } from './PublishApp'
import { ExternalLink } from 'lucide-react'
import api from '../../services/api'
import { ReportView } from '../../components/workflow/ReportViewer'
import { useChatStore } from '../../stores/useChatStore'
import { useProjectDashboardPage, type ProjectDashboardPage as OpenPage } from './projectDashboardOpen'
import { MotionDashboardVideoActions, useMotionPage } from './MotionDashboardVideos'

const iconButton = 'inline-flex h-8 w-8 items-center justify-center rounded-md border border-border bg-background/95 text-muted-foreground shadow-sm backdrop-blur-sm transition-colors hover:bg-muted hover:text-foreground'

/** The app's own link from the server (its short link when it has one), opened in the system browser from the
 * Mac app or in a new tab on the website. */
async function openInBrowser(workspace: string, path?: string) {
  try {
    const { data } = await api.post<{ dashboards?: { dashboard_id?: string; document_path?: string; short_url?: string; url?: string }[] }>('/api/dashboards', { workspace, action: 'list' })
    const rows = (data.dashboards || []).filter(row => row.short_url || row.url)
    const row = (path && rows.find(item => item.document_path === path)) || (!path && (rows.find(item => item.dashboard_id === 'overview') || rows[0])) || undefined
    const link = row?.short_url || row?.url
    if (!link) { useChatStore.getState().addToast('This app has no link yet.', 'info'); return }
    if (window.electronAPI?.openExternal) window.electronAPI.openExternal(link)
    else window.open(link, '_blank', 'noopener,noreferrer')
  } catch {
    useChatStore.getState().addToast('Could not get this app’s link.', 'error')
  }
}

/** A project's app full width in the main area, opened from the left menu. Its own header carries the title,
 * Open in browser, Refresh and × (back to the agent); no second header on top. */
export default function ProjectDashboardPage() {
  const page = useProjectDashboardPage(state => state.page)
  if (!page) return null
  return <DashboardPage key={`${page.workspace}|${page.path || ''}`} page={page} />
}

function DashboardPage({ page }: { page: OpenPage }) {
  const close = useProjectDashboardPage(state => state.close)
  // A motion page also offers Export video (people who build it) and Videos (everyone who opens it), owner 9 Dec.
  const motion = useMotionPage(page.workspace, page.path)
  const actions = <><PublishApp page={page} />{motion && <MotionDashboardVideoActions workspace={page.workspace} page={motion} />}<button type="button" onClick={() => void openInBrowser(page.workspace, page.path)} aria-label="Open in browser" title={window.electronAPI?.openExternal ? 'Open in your browser' : 'Open in a new tab'} className={iconButton}><ExternalLink className="h-3.5 w-3.5" /></button></>
  return <div className="h-full min-h-0 bg-background">
    <ReportView workspacePath={page.workspace} documentPath={page.path} publishedView headerActions={actions} onClose={close} />
  </div>
}
