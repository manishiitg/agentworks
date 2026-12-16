import { expect, it, vi } from 'vitest'
import api from '../../services/api'
import { linkedAgentProjects, teamRequest, teamSideChats } from './teamApi'
vi.mock('../../services/api', () => ({ default: { get: vi.fn() }, getAuthToken: () => 'test', onAuthTokenChange: vi.fn(), getDesktopApiBaseUrl: () => 'http://desktop', getLocalApiBaseUrl: () => 'http://local' }))
vi.mock('../../utils/desktopConnection', () => ({ getRawActiveWorkspaceId: () => 'local' }))
vi.mock('../../services/liveFeed', () => ({ liveFeed: { subscribe: () => () => {} } }))
vi.mock('../../stores/useConnectedWorkStore', () => ({ hasDesktopConnections: () => true, useConnectedWorkStore: {} }))
vi.mock('../../utils/remoteSessions', async original => ({ ...await original<typeof import('../../utils/remoteSessions')>(), registerRemoteSession: vi.fn(), registerRemoteProject: vi.fn() }))

it('loads only admitted teammates through each unopened Mac Crew own binding', async () => {
  vi.mocked(api.get).mockResolvedValue({ data: { binding: { connection_id: 'saved', peer_project_id: 'online', side: 'local' } } } as never)
  const fetch = vi.fn().mockResolvedValue({ ok: true, json: async () => [
    { conversation_key: 'online:chat:member', session_id: 'member-session', can_write: false, co_owner_read: true, tab_owner_id: 'member', name: 'Main' },
    { conversation_key: 'online:chat:own', session_id: 'own-session', can_write: true, tab_owner_id: 'owner' },
    { conversation_key: 'online:chat:copy', session_id: 'copy-session', can_write: false, on_your_mac: true, tab_owner_id: 'member' },
  ] })
  vi.stubGlobal('fetch', fetch)
  try {
    const rows = await teamSideChats('work', 'unopened')
    expect(rows.map(row => row.conversation_key)).toEqual(['unopened:team:online:chat:member'])
    expect(rows[0].co_owner_read).toBeUndefined()
    expect(fetch.mock.calls[0][0]).toContain('/saved/api/agent-profiles/work/side-chats?project_id=online')
    // A failed read is not "no teammates": callers keep the last rows, so grouped teammates do not flicker (owner, 20 Nov).
    fetch.mockResolvedValueOnce({ ok: false, json: async () => [] })
    await expect(teamSideChats('work', 'unopened')).rejects.toThrow()
  } finally { vi.unstubAllGlobals() }
})

it('lists a teammate\'s chat in an online project of the Team under the key and owner the Team panel opens (#5061, #6793)', async () => {
  vi.mocked(api.get).mockResolvedValue({ data: { binding: { connection_id: 'saved', peer_project_id: 'team-peer', side: 'local' } } } as never)
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ ok: true, json: async () => [
    { conversation_key: 'team-peer:team:srv-proj:chat:helper', session_id: 'helper-session', can_write: false, tab_owner_id: 'project:srv-proj/teammate', name: 'Helper' },
  ] }))
  try {
    expect(await teamSideChats('work', 'mac-proj')).toEqual([
      expect.objectContaining({ conversation_key: 'mac-proj:team:srv-proj:chat:helper', tab_owner_id: 'project:srv-proj/teammate', can_write: false }),
    ])
  } finally { vi.unstubAllGlobals() }
})

// #7787: the Team copy locates the project, but the project itself authorizes access.
it('opens the linked project list on the Mac without requiring agent creation rights', async () => {
  vi.mocked(api.get).mockResolvedValue({ data: { binding: { connection_id: 'saved', peer_project_id: 'team-copy', side: 'local' } } } as never)
  const fetch = vi.fn()
    .mockResolvedValueOnce({ ok: true, json: async () => ({ online_projects: [{ project_id: 'shared', name: 'Shared', can_make_agents: false }] }) })
    .mockResolvedValueOnce({ ok: true, json: async () => ({ agents: { demo: 'Demo' } }) })
  vi.stubGlobal('fetch', fetch)
  try {
    const [target] = await linkedAgentProjects('mac-local')
    const result = await teamRequest({connection: target.connection, project: target.online.project_id}, '/project-agents')
    expect(result).toEqual({agents: {demo: 'Demo'}})
    expect(fetch.mock.calls[0][0]).toContain('/saved/api/crew-teams/team-copy/tab')
    expect(fetch.mock.calls[1][0]).toContain('/saved/api/crew-teams/shared/project-agents')
  } finally { vi.unstubAllGlobals() }
})
