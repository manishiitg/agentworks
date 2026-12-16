import type { DesktopConnection, DesktopInventory, DesktopProject, OnlinePlace } from '../../services/desktopConnections'
import { connectedProjectKey } from '../../utils/connectedWorkPresentation'
import { remoteProjectConnection, windowOwnsProject } from '../../utils/remoteSessions'

export type MenuProject = DesktopProject & { selected?: boolean }

/**
 * Projects you build or work in (owner, co-owner, Team member) are listed; a dashboard shared with you is not
 * (owner, 10 Nov). The server's role says which; without one, fall back to owned or Builder (#5012).
 */
export const isSidebarMenuListed = (project: Pick<DesktopProject, 'role' | 'owned_by_caller' | 'mode'>): boolean =>
  project.role
    ? project.role !== 'none' && project.role !== 'reader'
    : !(project.owned_by_caller === false && project.mode === 'run')

// A co-owner builds too. Use the server's ownership bit on local rows
// without a role, and never treat a missing role and bit as ownership.
export const ownsSidebarProject = (project: Pick<DesktopProject, 'role' | 'owned_by_caller'>): boolean =>
  project.role ? project.role === 'owner' && project.owned_by_caller !== false : project.owned_by_caller === true

export function isOpenSidebarProject(
  project: Pick<MenuProject, 'id' | 'kind' | 'selected'> & { connection: { id: string } },
  activeConnectionId: string,
  selectedWorkProjectId: string | null | undefined,
): boolean {
  return project.connection.id === activeConnectionId
    ? Boolean(project.selected) && remoteProjectConnection(selectedWorkProjectId) === undefined
    : project.kind === 'crew' && project.id === selectedWorkProjectId && remoteProjectConnection(project.id) === project.connection.id
}

export function collectSidebarMenuProjects<T extends MenuProject>({
  activeConnectionId,
  activeProjects,
  connections,
  inventory,
  selectedWorkProjectId,
  onlinePlaces = [],
  captureMode = false,
  includeListedElsewhere = false,
}: {
  activeConnectionId: string
  activeProjects: readonly T[]
  connections: readonly DesktopConnection[]
  inventory: Record<string, DesktopInventory>
  selectedWorkProjectId: string | null | undefined
  /** A project made for an online project's agents here or on a machine (#6952): they list in that project's own row. */
  onlinePlaces?: readonly OnlinePlace[]
  captureMode?: boolean
  /** The Projects page keeps a project whose chats another project already lists (listed_in); the menu leaves it out. */
  includeListedElsewhere?: boolean
}): Array<T & { connection: DesktopConnection }> {
  // A whole place belongs to its host, not to every project sharing its ID (#6952).
  const inOnlineProject = new Set(onlinePlaces.filter(place => place.whole).map(place =>
    connectedProjectKey(place.kind === 'ssh' ? place.machine || '' : 'local', 'crew', place.place_project),
  ))
  // The active list can include a remote crew opened in place. Show it under its
  // own connection, but never offer a remote row whose ID would open here (#7937).
  const here = activeProjects.filter(project => {
    const remote = remoteProjectConnection(project.id)
    return !remote || !inventory[remote]?.projects?.some(row => row.kind === project.kind && row.id === project.id)
  })
  const hereIds = new Set(here.map(project => project.id))
  const projectsForConnection = (connection: DesktopConnection): readonly T[] => {
    if (connection.id === activeConnectionId) return here
    return ((inventory[connection.id]?.projects || []) as T[]).filter(project =>
      !hereIds.has(project.id) && !windowOwnsProject(project.id),
    )
  }

  return connections
    .flatMap(connection => projectsForConnection(connection)
      .map(project => ({ ...project, connection }))
      .filter(project => {
        if (project.kind !== 'crew') return false
        const open = isOpenSidebarProject(project, activeConnectionId, selectedWorkProjectId)
        if (captureMode || open) return open
        if (!isSidebarMenuListed(project)) return false
        return includeListedElsewhere || (!project.listed_in && !inOnlineProject.has(connectedProjectKey(connection.id, project.kind, project.id)))
      }))
    .sort((a, b) =>
      a.name.localeCompare(b.name)
      || a.connection.name.localeCompare(b.connection.name)
      || a.connection.id.localeCompare(b.connection.id)
      || a.id.localeCompare(b.id),
    )
}
