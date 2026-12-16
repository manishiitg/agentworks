import { canPublishLocalApp, PublishApp } from './PublishApp'
import { sidebarGroupKey, useSidebarAppGroups } from '../../components/workspace/sidebarAppGroups'
import { startAppMoveOnline } from '../../components/workspace/SidebarProjectDashboards'
import type { ProjectDashboardPage } from './projectDashboardOpen'

/** Where the app answers from, the same choice as an agent's (#8041, owner 16 Dec): This Mac, or Online 24/7. Online
 *  hands the move to the app's agent: it moves itself online with Continue online and then the app into the same
 *  project. An app already online keeps Update online for a new version. */
export function AppAnswersFrom({ page }: { page: ProjectDashboardPage }) {
  const group = useSidebarAppGroups(state => page.appId ? state.apps[sidebarGroupKey(page.projectId, page.connection)]?.[page.appId] : undefined)
  if (!page.appId || !group || group.can_move === false || !canPublishLocalApp(page)) return null
  if (group.online) return <PublishApp page={page} share />
  const agent = group.agents[0]
  return <div className="flex flex-wrap items-center gap-2 px-2 py-1 text-xs">
    <span className="text-muted-foreground">Answers from</span>
    <div role="radiogroup" aria-label="Answers from" className="inline-flex overflow-hidden rounded-lg border border-border">
      <button type="button" role="radio" aria-checked className="bg-success/10 px-2 py-1 font-semibold text-success">This Mac</button>
      <button type="button" role="radio" aria-checked={false} onClick={() => startAppMoveOnline(page, agent)} title={agent ? `${agent.name} moves online and takes this app with it` : 'The project’s agent moves online and takes this app with it'}
        className="border-l border-border px-2 py-1 hover:bg-muted">Online 24/7</button>
    </div>
  </div>
}
