import { expect, it } from 'vitest'
import { registerRemoteProject, remoteRequestConnection, setServerProjectList, setWindowProjectList, unregisterRemoteProject } from '../../utils/remoteSessions'
import { collectSidebarMenuProjects, isOpenSidebarProject, ownsSidebarProject } from './sidebarMenuProjects'

it('scopes a linked machine copy to its own connection, preserving same-name peers and Projects browsing', () => {
  const project = { id: 'shared', kind: 'crew' as const, name: 'Notes' }
  const input = {
    activeConnectionId: 'local',
    activeProjects: [{ ...project, id: 'local-copy' }],
    connections: ['local', 'machine', 'online'].map(id => ({ id, name: id, server: '' })),
    inventory: {
      machine: { status: 'connected' as const, projects: [project] },
      online: { status: 'connected' as const, projects: [project, { ...project, id: 'host' }, { ...project, id: 'linked', listed_in: 'host' }] },
    },
    onlinePlaces: [{ connection: 'online', online_project: 'host', kind: 'ssh' as const, machine: 'machine', place_project: 'shared', whole: true }],
    selectedWorkProjectId: null,
  }
  const menu = collectSidebarMenuProjects(input)
  expect(menu.map(row => [row.connection.id, row.id])).toEqual([['local', 'local-copy'], ['online', 'host'], ['online', 'shared']])
  expect(collectSidebarMenuProjects({ ...input, includeListedElsewhere: true })).toHaveLength(5)
  registerRemoteProject('linked', 'online')
  try {
    const selected = collectSidebarMenuProjects({ ...input, selectedWorkProjectId: 'linked' })
    expect(selected.filter(row => isOpenSidebarProject(row, 'local', 'linked')).map(row => row.id)).toEqual(['linked'])
  } finally {
    unregisterRemoteProject('linked')
  }
})

it('offers only routable same-name projects in the menu, Projects and switcher when the window owns an ID', () => {
  const local = { id: 'shared', name: 'Notes', kind: 'crew' as const, selected: true }
  const remote = { ...local, id: 'other', selected: false }
  const input = {
    activeConnectionId: 'local',
    activeProjects: [local, remote], // an in-place project is also present in the active list
    connections: ['local', 'online'].map(id => ({ id, name: id, server: '' })),
    inventory: { online: { status: 'connected' as const, projects: [local, remote] } },
    selectedWorkProjectId: 'shared',
  }
  setWindowProjectList(['shared'])
  setServerProjectList('online', ['shared', 'other'])
  registerRemoteProject('shared', 'online') // stale in-place registration cannot beat the window
  try {
    for (const includeListedElsewhere of [false, true]) {
      const rows = collectSidebarMenuProjects({ ...input, includeListedElsewhere })
      expect(rows.map(row => [row.connection.id, row.id])).toEqual([['local', 'shared'], ['online', 'other']])
      for (const row of rows) {
        const selected = rows.filter(candidate => isOpenSidebarProject(candidate, 'local', row.id))
        expect(selected).toEqual([row])
        const target = remoteRequestConnection({ url: '/api/agent-profiles/work/side-chats', params: { project_id: row.id } })
        expect(target ?? 'local').toBe(row.connection.id)
      }
    }
  } finally {
    unregisterRemoteProject('shared')
    setServerProjectList('online', [])
    setWindowProjectList([])
  }
})

it('shows project removal only to the owner, not other builders or unresolved rows', () => {
  expect(ownsSidebarProject({ role: 'owner', owned_by_caller: true })).toBe(true)
  expect(ownsSidebarProject({ owned_by_caller: true })).toBe(true)
  expect(ownsSidebarProject({ role: 'co_owner', owned_by_caller: true })).toBe(false)
  expect(ownsSidebarProject({ role: 'user' })).toBe(false)
  expect(ownsSidebarProject({ role: 'owner', owned_by_caller: false })).toBe(false)
  expect(ownsSidebarProject({})).toBe(false)
})
