import type { DesktopConnection, DesktopInventory, DesktopProject, OnlinePlace } from '../../services/desktopConnections'
import { remoteProjectConnection } from '../../utils/remoteSessions'

export type MenuProject = DesktopProject & { selected?: boolean }

/**
 * Projects you build or work in (owner, co-owner, Team member) are listed; a dashboard shared with you is not
 * (owner, 10 Nov). The server's role says which; without one, fall back to owned or Builder (#5012).
 */
export const isSidebarMenuListed = (project: Pick<DesktopProject, 'role' | 'owned_by_caller' | 'mode'>): boolean =>
  project.role
    ? project.role !== 'none' && project.role !== 'reader'
    : !(project.owned_by_caller === false && project.mode === 'run')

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
  // The window's own list also carries a server project opened in place; that network's own list has the same ID, so
  // it is listed there, not here. This Mac's projects are never dropped (a stale in-place note must not hide them).
  const elsewhere = new Set(
    connections
      .filter(connection => connection.id !== activeConnectionId)
      .flatMap(connection => (inventory[connection.id]?.projects || []).map(project => project.id)),
  )
  const inOnlineProject = new Set(onlinePlaces.filter(place => place.whole).map(place => place.place_project))
  const projectsForConnection = (connection: DesktopConnection): T[] =>
    connection.id === activeConnectionId
      ? activeProjects.filter(project => !elsewhere.has(project.id))
      : ((inventory[connection.id]?.projects || []) as T[])

  return connections
    .flatMap(connection => projectsForConnection(connection)
      .map(project => ({ ...project, connection }))
      .filter(project => {
        if (project.kind !== 'crew') return false
        const open = isOpenSidebarProject(project, activeConnectionId, selectedWorkProjectId)
        return captureMode ? open : (open || (isSidebarMenuListed(project) && (includeListedElsewhere || (!project.listed_in && !inOnlineProject.has(project.id)))))
      }))
    .sort((a, b) =>
      a.name.localeCompare(b.name)
      || a.connection.name.localeCompare(b.connection.name)
      || a.connection.id.localeCompare(b.connection.id)
      || a.id.localeCompare(b.id),
    )
}
