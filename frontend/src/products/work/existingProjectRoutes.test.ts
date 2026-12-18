import { describe, expect, it } from 'vitest'
import type { DesktopProject } from '../../services/desktopConnections'
import type { FolderProject } from './FolderChoice'
import { addExistingProjectRoutes, hasProjectRoute, linkedProjectAt } from './existingProjectRoutes'

const server = { id: 'company', name: 'Cloud', online: true }
const home = (): FolderProject => ({ id: 'home', name: 'Project', place: 'This Mac' })
const cloud: DesktopProject = { kind: 'crew', id: 'online', name: 'Project', listed_in: 'home', location: 'server' }
const relay: DesktopProject = { ...cloud, id: 'relay', location: 'mac', mac: { device_id: 'device', name: 'Laptop', online: true } }

describe('New → Existing project routes', () => {
  for (const rows of [[relay, cloud], [cloud, relay]]) {
    it('picks the online project with ' + rows[0].id + ' first on the same connection', () => {
      const local = home()
      expect(addExistingProjectRoutes([local], server, rows)).toEqual([])
      const picked = linkedProjectAt(local, server)!
      expect(picked).toMatchObject({ id: 'online', connection: server.id, location: 'server', home: home() })
      expect(hasProjectRoute(picked, [local])).toBe(true)
      expect(local.copies).toHaveLength(1)
      expect(local.connection).toBeUndefined()
    })
  }

  it('keeps This Mac but offers no cloud route when only the relay remains', () => {
    const local = home()
    addExistingProjectRoutes([local], server, [cloud])
    const picked = linkedProjectAt(local, server)!
    const refreshed = home()
    addExistingProjectRoutes([refreshed], server, [relay])
    expect(linkedProjectAt(refreshed, server)).toBeUndefined()
    expect(hasProjectRoute(picked, [refreshed])).toBe(false)
    expect(hasProjectRoute(local, [refreshed])).toBe(true)
  })

  it('labels a standalone Mac explicitly and rejects a stale cloud selection even with the same ID', () => {
    const [online] = addExistingProjectRoutes([], server, [cloud])
    const rows = addExistingProjectRoutes([], server, [{ ...relay, id: cloud.id }])
    expect(rows[0]).toMatchObject({ location: 'mac', mac: relay.mac, place: 'Mac · Laptop' })
    expect(hasProjectRoute(online, rows)).toBe(false)
    expect(hasProjectRoute(rows[0], rows)).toBe(true)
  })

  it('keeps SSH independent and honours legacy inventory without location', () => {
    const local = home()
    const ssh = { ...server, id: 'machine', kind: 'ssh' }
    addExistingProjectRoutes([local], ssh, [{ ...cloud, location: undefined }])
    expect(linkedProjectAt(local, ssh)?.connection).toBe('machine')
    expect(linkedProjectAt(local, server)).toBeUndefined()
  })
})
