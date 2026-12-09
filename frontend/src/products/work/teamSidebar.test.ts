import { expect, it, vi } from 'vitest'
import api from '../../services/api'
import { onlineAgentSideChats, teamSideChats } from './teamApi'
vi.mock('../../services/api', () => ({ default: { get: vi.fn() }, getAuthToken: () => 'test', onAuthTokenChange: vi.fn(), getDesktopApiBaseUrl: () => 'http://desktop', getLocalApiBaseUrl: () => 'http://local' }))
vi.mock('../../utils/desktopConnection', () => ({ getRawActiveWorkspaceId: () => 'local' }))
vi.mock('../../stores/useConnectedWorkStore', () => ({ hasDesktopConnections: () => true, useConnectedWorkStore: {} }))
vi.mock('../../utils/remoteSessions', async original => ({ ...await original<typeof import('../../utils/remoteSessions')>(), registerRemoteSession: vi.fn(), registerRemoteProject: vi.fn() }))

it('loads only admitted teammates through each unopened Mac Crew own binding', async () => {
  vi.mocked(api.get).mockResolvedValue({ data: { binding: { connection_id: 'saved', peer_project_id: 'online', side: 'local' } } } as never)
  const fetch = vi.fn().mockResolvedValue({ ok: true, json: async () => [
    { conversation_key: 'online:chat:member', session_id: 'member-session', can_write: false, tab_owner_id: 'member', name: 'Main' },
    { conversation_key: 'online:chat:own', session_id: 'own-session', can_write: true, tab_owner_id: 'owner' },
    { conversation_key: 'online:chat:copy', session_id: 'copy-session', can_write: false, on_your_mac: true, tab_owner_id: 'member' },
  ] })
  vi.stubGlobal('fetch', fetch)
  try {
    const rows = await teamSideChats('work', 'unopened')
    expect(rows.map(row => row.conversation_key)).toEqual(['unopened:team:online:chat:member'])
    expect(fetch.mock.calls[0][0]).toContain('/saved/api/agent-profiles/work/side-chats?project_id=online')
    // A failed read is not "no teammates": callers keep the last rows, so grouped teammates do not flicker (owner, 20 Nov).
    fetch.mockResolvedValueOnce({ ok: false, json: async () => [] })
    await expect(teamSideChats('work', 'unopened')).rejects.toThrow()
  } finally { vi.unstubAllGlobals() }
})

it('tags teammates shared agents from linked online projects with project:<id>/<maker> owner ID (#5061)', async () => {
  vi.mocked(api.get).mockResolvedValue({ data: { binding: { connection_id: 'saved', peer_project_id: 'team-peer', side: 'local' } } } as never)
  const fetch = vi.fn()
    .mockResolvedValueOnce({ ok: true, json: async () => ({ online_projects: [{ id: 'project:srv-proj', project_id: 'srv-proj', name: 'Server Proj', line: 'Online', can_make_agents: true }] }) })
    .mockResolvedValueOnce({ ok: true, json: async () => [
      { conversation_key: 'srv-proj:chat:helper', session_id: 'helper-session', can_write: false, tab_owner_id: 'teammate', name: 'Helper' },
    ] })
  vi.stubGlobal('fetch', fetch)
  try {
    const rows = await onlineAgentSideChats('work', 'mac-proj')
    expect(rows).toEqual([
      expect.objectContaining({
        conversation_key: 'mac-proj:team:srv-proj:chat:helper',
        tab_owner_id: 'project:srv-proj/teammate',
        can_write: false,
      }),
    ])
  } finally { vi.unstubAllGlobals() }
})
