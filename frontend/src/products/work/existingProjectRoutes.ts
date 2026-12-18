import type { DesktopProject } from '../../services/desktopConnections'
import type { FolderProject } from './FolderChoice'
import type { StartServer } from './StartPage'

// A connection can list both a Mac reached via the server and a project running there.
export function isMacRelay(row: Pick<DesktopProject, 'location' | 'mac'>) {
  return row.location === 'mac' || !!row.mac
}

// Attach linked destinations only to the picker’s fresh local rows, never to inventory.
export function addExistingProjectRoutes(local: FolderProject[], server: StartServer, projects: readonly DesktopProject[]) {
  const homes = new Map(local.map(row => [row.id, row]))
  const remote: FolderProject[] = []
  for (const item of projects) {
    if (item.kind !== 'crew') continue
    const { id, location, mac } = item
    const route = { id, connection: server.id, location, mac }
    const home = item.listed_in && homes.get(item.listed_in)
    const relay = server.kind !== 'ssh' && isMacRelay(route)
    if (home) {
      // The Mac is already selectable as the home, not a second cloud destination.
      if (!relay) home.copies = [...(home.copies || []), route]
      continue
    }
    if (homes.has(id) || item.owned_by_caller === false || item.shared_line || (item.role && item.role !== 'owner')) continue
    remote.push({ ...route, name: item.name, place: relay ? (mac?.name ? 'Mac · ' + mac.name : 'Mac') : server.name })
  }
  return remote
}

export function linkedProjectAt(home: FolderProject, server: StartServer): FolderProject | undefined {
  const copies = home.copies?.filter(row => row.connection === server.id && (server.kind === 'ssh' || !isMacRelay(row)))
  const copy = copies?.find(row => row.location === 'server') ?? copies?.[0]
  return copy && { ...home, ...copy, place: server.name, copies: undefined, home }
}

// A surviving home alone doesn't prove the selected destination is still there.
export function hasProjectRoute(target: FolderProject, projects: FolderProject[]) {
  const rows = target.home ? projects.find(p => !p.connection && p.id === target.home?.id)?.copies : projects
  return rows?.some(row => row.id === target.id && row.connection === target.connection &&
    isMacRelay(row) === isMacRelay(target) && row.mac?.device_id === target.mac?.device_id) ?? false
}
