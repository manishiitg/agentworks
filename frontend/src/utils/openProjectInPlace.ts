import { openAppProduct } from './appNavigation'
import { getRawActiveWorkspaceId } from './desktopConnection'
import { openProductWorkspace } from './productWorkspaceNavigation'
import { parseProductRoute, type ProductRoute } from './productRoutes'
import { reportClientEvent } from '../services/clientEvents'
import { registerRemoteProject, unregisterRemoteProject } from './remoteSessions'

/** Open a Crew wherever it lives without reloading the window (#3383). A project on another connection is noted
 * first, so its requests, chats and files go to its own server through this Mac's sign-in. Every place that opens a
 * project (the left menu, the quick switcher, Home, the Team monitor, notifications) uses this one.
 * from says which, for the server's log (#6751). */
export function openProjectInPlace(connectionId: string, route: ProductRoute & { id: string }, from: string) {
  // Only include desktop connection IDs, never an address or a display name.
  const source = /^[a-z0-9_.-]{1,64}$/.test(from) ? from : 'unknown'
  const detail = /^(local|[a-f0-9]{32})$/.test(connectionId) ? `${source},conn=${connectionId}` : source
  reportClientEvent('project_opened', { project: route.id, detail: detail.length <= 64 ? detail : source })
  if (connectionId !== getRawActiveWorkspaceId()) registerRemoteProject(route.id, connectionId)
  else unregisterRemoteProject(route.id)
  window.dispatchEvent(new Event('close-app-sidebar'))
  openProductWorkspace('work')
  openAppProduct(route)
}

// A notification click for a Crew opens it here instead of reloading the window (desktop/lib/connections.js).
if (typeof window !== 'undefined') window.electronAPI?.onOpenProjectInPlace?.(({ connection, route }) => {
  const target = parseProductRoute(route)
  if (target?.surface === 'work' && target.id) openProjectInPlace(connection, { ...target, id: target.id }, 'notification')
})
