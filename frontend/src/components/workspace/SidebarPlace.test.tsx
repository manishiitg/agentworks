// @vitest-environment happy-dom
import { renderToStaticMarkup } from 'react-dom/server'
import { expect, it, vi } from 'vitest'
import { AgentPlaceMark } from '../chat/AgentIcon'
import { SidebarPlace } from './SidebarPlace'

const windowPlace = vi.hoisted(() => ({ id: 'local', mac: true }))
vi.mock('../../utils/desktopConnection', () => ({ getRawActiveWorkspaceId: () => windowPlace.id }))
vi.mock('../../products/productSurfaceConfig', () => ({ isLocalDeployment: () => windowPlace.mac }))
vi.mock('../../stores/useConnectedWorkStore', () => ({
  useConnectedWorkStore: (select: (s: unknown) => unknown) => select({ connections: [
    { id: 'cloud', name: 'Online' }, { id: 'box', name: 'build-01', kind: 'ssh' },
  ] }),
}))

// #7685: the active remote window omits its connection, as does a local Mac.
it('leaves Mac rows bare and matches chat marks for online and machine rows', () => {
  const row = (connection?: string) => renderToStaticMarkup(<SidebarPlace connection={connection} />)
  const cloud = renderToStaticMarkup(<AgentPlaceMark place="server" />)
  const machine = renderToStaticMarkup(<AgentPlaceMark place="ssh" label="build-01" />)
  expect(row()).toBe('')
  expect(row('cloud')).toBe(cloud)
  expect(row('box')).toBe(machine)
  windowPlace.mac = false
  expect(row()).toBe(cloud)
  windowPlace.id = 'box'
  expect(row()).toBe(machine)
})
