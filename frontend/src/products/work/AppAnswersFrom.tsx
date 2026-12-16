import { canPublishLocalApp, PublishApp } from './PublishApp'
import { sidebarGroupKey, useSidebarAppGroups } from '../../components/workspace/sidebarAppGroups'
import { openAppAgent } from '../../components/workspace/SidebarProjectDashboards'
import { openProjectInPlace } from '../../utils/openProjectInPlace'
import { getRawActiveWorkspaceId } from '../../utils/desktopConnection'
import { useAppMoveRequest } from './appOnlineMove'
import type { ProjectDashboardPage } from './projectDashboardOpen'

/** Where the app answers from, the same choice as an agent's (#8041, owner 16 Dec): This Mac, or Online 24/7. Online
 *  hands the move to the app's agent: it moves itself online with Continue online and then the app into the same
 *  project. An app already online keeps Update online for a new version. */
export function AppAnswersFrom({ page, onStart }: { page: ProjectDashboardPage; onStart: () => void }) {
  const group = useSidebarAppGroups(state => page.appId ? state.apps[sidebarGroupKey(page.projectId, page.connection)]?.[page.appId] : undefined)
  if (!page.appId || !group || group.can_move === false || !canPublishLocalApp(page)) return null
  if (group.online) return <PublishApp page={page} share />
  const appId = page.appId
  const agent = group.agents[0]
  function moveOnline() {
    const chatKey = agent ? `${page.projectId}:chat:${agent.id}` : page.projectId
    console.info(`[APP_GROUPS] event=move_online_start app=${appId} agent=${agent ? 'linked' : 'main'}`)
    useAppMoveRequest.getState().ask({ project: page.projectId, chatKey, app: { id: appId, title: page.title } })
    onStart()
    if (agent) openAppAgent(page.projectId, agent.id, page.connection)
    else openProjectInPlace(page.connection || getRawActiveWorkspaceId(), { surface: 'work', id: page.projectId }, 'app_move_online')
  }
  return <div className="flex flex-wrap items-center gap-2 px-2 py-1 text-xs">
    <span className="text-muted-foreground">Answers from</span>
    <div role="radiogroup" aria-label="Answers from" className="inline-flex overflow-hidden rounded-lg border border-border">
      <button type="button" role="radio" aria-checked className="bg-success/10 px-2 py-1 font-semibold text-success">This Mac</button>
      <button type="button" role="radio" aria-checked={false} onClick={moveOnline} title={agent ? `${agent.name} moves online and takes this app with it` : 'The project’s agent moves online and takes this app with it'}
        className="border-l border-border px-2 py-1 hover:bg-muted">Online 24/7</button>
    </div>
  </div>
}
