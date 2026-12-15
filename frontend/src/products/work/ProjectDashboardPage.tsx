import { canPublishLocalApp, PublishApp } from './PublishApp'
import { AppUsesChips } from './AppUsesChips'
import { useEffect, useRef } from 'react'
import { Ellipsis, ExternalLink, RefreshCw, Trash2 } from 'lucide-react'
import { fillOpenChatDraft } from '../../utils/agentPurposeDraft'
import { getRawActiveWorkspaceId } from '../../utils/desktopConnection'
import api from '../../services/api'
import { ReportView } from '../../components/workflow/ReportViewer'
import { useChatStore } from '../../stores/useChatStore'
import { projectDashboardKey, useProjectDashboardPage, type ProjectDashboardPage as OpenPage } from './projectDashboardOpen'
import { MotionDashboardVideoActions, useMotionPage } from './MotionDashboardVideos'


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

/** A project's full-width app. Actions float over the page; Close returns to the agent. */
export default function ProjectDashboardPage() {
  const page = useProjectDashboardPage(state => state.page)
  if (!page) return null
  return <DashboardPage key={projectDashboardKey(page)} page={page} />
}

function DashboardPage({ page }: { page: OpenPage }) {
  const close = useProjectDashboardPage(state => state.close)
  // A motion page also offers Export video (people who build it) and Videos (everyone who opens it), owner 9 Dec.
  const motion = useMotionPage(page.workspace, page.path)
  const more = useRef<HTMLDetailsElement>(null)
  useEffect(() => {
    const menu = more.current
    if (!menu) return
    const dismiss = (event: Event) => {
      if (menu.open && !menu.contains(event.target as Node) && !menu.querySelector('dialog[open]')) menu.open = false
    }
    const escape = (event: KeyboardEvent) => {
      if (event.key !== 'Escape' || !menu.open || menu.querySelector('dialog[open]')) return
      menu.open = false
      menu.querySelector('summary')?.focus()
    }
    document.addEventListener('pointerdown', dismiss)
    document.addEventListener('focusin', dismiss)
    document.addEventListener('keydown', escape)
    return () => {
      document.removeEventListener('pointerdown', dismiss)
      document.removeEventListener('focusin', dismiss)
      document.removeEventListener('keydown', escape)
    }
  }, [])
  function draftRemoval() {
    const id = page.removableId
    if (!id) return
    if (more.current) more.current.open = false
    const prompt = `Remove only the app with ID ${JSON.stringify(id)} in this project's workspace ${JSON.stringify(page.workspace)}. Check the project and app match first. Use dashboard action=delete and verify it is no longer listed. Keep files, data, workflows, agents, schedules and any other copies.`
    const sameConnection = !page.connection || page.connection === getRawActiveWorkspaceId()
    const drafted = sameConnection && fillOpenChatDraft(page.projectId, prompt)
    console.info('[APPS] event=remove_draft', { project: page.projectId, app: id, drafted, reason: drafted ? undefined : sameConnection ? 'no_own_chat' : 'different_connection' })
    if (drafted) close()
    else useChatStore.getState().addToast('Open your own agent chat in the app’s project, then try again.', 'info')
  }
  // One small floating menu (owner, 15 Dec: people just use the app; Move online, what it uses and Refresh live in
  // the menu). Keep the controls mounted: dismissing the menu must not cancel export progress.
  const actions = (reload: () => void) => <details ref={more} className="relative">
    <summary aria-label="App menu" title="App menu" className="inline-flex h-7 w-7 cursor-pointer list-none items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-muted hover:text-foreground [&::-webkit-details-marker]:hidden">
      <Ellipsis className="h-4 w-4" />
    </summary>
    <div className="absolute right-0 top-9 z-50 flex w-64 max-w-[85vw] flex-col gap-1 rounded-lg border border-border bg-popover p-1.5 text-popover-foreground shadow-lg [&>button]:justify-start [&>button]:border-0 [&>button]:text-left [&>button]:shadow-none">
      {canPublishLocalApp(page) && <PublishApp page={page} share />}
      <AppUsesChips page={page} inMenu />
      <button type="button" onClick={() => { if (more.current) more.current.open = false; reload() }} className="flex h-8 items-center gap-2 rounded-md px-2 text-xs hover:bg-muted">
        <RefreshCw className="h-3.5 w-3.5" />Refresh
      </button>
      <PublishApp page={page} />
      <button type="button" onClick={() => { if (more.current) more.current.open = false; void openInBrowser(page.workspace, page.path) }} className="flex h-8 items-center gap-2 rounded-md px-2 text-xs hover:bg-muted">
        <ExternalLink className="h-3.5 w-3.5" />Open in browser
      </button>
      {motion && <MotionDashboardVideoActions workspace={page.workspace} page={motion} />}
      {page.removableId && <button type="button" onClick={draftRemoval} className="flex items-center gap-2 rounded-md px-2 py-1.5 text-xs hover:bg-muted">
        <Trash2 className="h-3.5 w-3.5" />
        <span>Remove app…<span className="block text-muted-foreground">Draft a request to your agent</span></span>
      </button>}
    </div>
  </details>
  return <div className="h-full min-h-0 bg-background">
    <ReportView workspacePath={page.workspace} documentPath={page.path} publishedView compactActions={actions} onClose={close} />
  </div>
}
