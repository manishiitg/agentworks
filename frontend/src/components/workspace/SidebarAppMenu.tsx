import { Cloud, ExternalLink, Trash2 } from 'lucide-react'
import api from '../../services/api'
import { useChatStore } from '../../stores/useChatStore'
import { fillOpenChatDraft } from '../../utils/agentPurposeDraft'
import { getRawActiveWorkspaceId } from '../../utils/desktopConnection'
import { canPublishLocalApp, PublishApp } from '../../products/work/PublishApp'
import { MotionDashboardVideoActions, useMotionPage } from '../../products/work/MotionDashboardVideos'
import type { ProjectDashboardPage } from '../../products/work/projectDashboardOpen'
import { startAppMoveOnline } from './appActions'
import type { AppGroup } from './sidebarAppGroups'

const item = 'flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-xs text-foreground hover:bg-muted [&>svg]:h-3.5 [&>svg]:w-3.5 [&>svg]:shrink-0'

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

function draftRemoval(page: ProjectDashboardPage) {
  const id = page.removableId
  if (!id) return
  const prompt = `Remove only the app with ID ${JSON.stringify(id)} in this project's workspace ${JSON.stringify(page.workspace)}. Check the project and app match first. Use dashboard action=delete and verify it is no longer listed. Keep files, data, workflows, agents, schedules and any other copies.`
  const sameConnection = !page.connection || page.connection === getRawActiveWorkspaceId()
  const drafted = sameConnection && fillOpenChatDraft(page.projectId, prompt)
  console.info('[APPS] event=remove_draft', { project: page.projectId, app: id, drafted, reason: drafted ? undefined : sameConnection ? 'no_own_chat' : 'different_connection' })
  if (!drafted) useChatStore.getState().addToast('Open your own agent chat in the app’s project, then try again.', 'info')
}

/** Every action for one app, in its ⋯ in the left menu (owner, 16 Dec: "remove this from the dashboard page and move
 *  it to the left menu, so the dashboard is clean"). What the app uses is under its arrow; the page updates itself. */
export function SidebarAppMenu({ page, group, onDone }: { page: ProjectDashboardPage; group?: AppGroup; onDone: () => void }) {
  const motion = useMotionPage(page.workspace, page.path)
  const local = canPublishLocalApp(page)
  const canMove = local && !!group && group.can_move !== false && !group.online
  return <div className="flex flex-col gap-0.5 [&>button]:justify-start [&>button]:border-0 [&>button]:text-left [&>button]:shadow-none">
    {canMove && <button type="button" role="menuitem" className={item} onClick={() => { onDone(); startAppMoveOnline(page, group?.agents[0]) }}
      title={group?.agents[0] ? `${group.agents[0].name} moves to the cloud and takes this app with it` : 'The project’s agent moves to the cloud and takes this app with it'}>
      <Cloud aria-hidden="true" /><span>Move to cloud</span>
    </button>}
    {local && group?.online && group.can_move !== false && <PublishApp page={page} share />}
    {local && <PublishApp page={page} />}
    <button type="button" role="menuitem" className={item} onClick={() => { onDone(); void openInBrowser(page.workspace, page.path) }}>
      <ExternalLink aria-hidden="true" /><span>Open in browser</span>
    </button>
    {motion && <MotionDashboardVideoActions workspace={page.workspace} page={motion} />}
    {page.removableId && <button type="button" role="menuitem" className={item} onClick={() => { onDone(); draftRemoval(page) }}>
      <Trash2 aria-hidden="true" /><span>Remove app…<span className="block text-muted-foreground">Draft a request to your agent</span></span>
    </button>}
  </div>
}
