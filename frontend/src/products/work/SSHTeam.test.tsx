// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

const mocks = vi.hoisted(() => ({
  apiGet: vi.fn(),
  apiRequest: vi.fn(),
  openExternal: vi.fn(),
  fetchMock: vi.fn(),
  connections: [
    { id: 'mac-srv-1', name: 'Company Server', server: 'https://team.example.com', kind: 'server' },
    { id: 'ssh-1', name: 'devbox', server: 'http://ssh-1.agentworks.invalid', kind: 'ssh', ssh_state: 'online' },
  ],
  remoteConnByProject: {
    'proj-ssh': 'ssh-1',
    'proj-ssh-bound': 'ssh-1',
  } as Record<string, string>,
  teamTabState: {
    unbound: true,
    error: '',
    retry: vi.fn(),
  } as Record<string, unknown>,
}))

vi.mock('../../services/api', async importOriginal => ({
  ...(await importOriginal<typeof import('../../services/api')>()),
  default: {
    get: (...args: unknown[]) => mocks.apiGet(...args),
    request: (...args: unknown[]) => mocks.apiRequest(...args),
  },
  getAuthToken: () => 'tok-1',
  getDesktopApiBaseUrl: () => 'http://127.0.0.1:8000',
  getLocalApiBaseUrl: () => 'http://127.0.0.1:8000',
  directRemoteApi: {
    getStatus: vi.fn().mockResolvedValue({ status: 'off', method: 'instant', devices: [] }),
    start: vi.fn(),
    stop: vi.fn(),
  },
}))

vi.mock('../../stores/useConnectedWorkStore', async importOriginal => ({
  ...(await importOriginal<typeof import('../../stores/useConnectedWorkStore')>()),
  hasDesktopConnections: () => true,
  useConnectedWorkStore: Object.assign(
    (selector: (s: { connections: typeof mocks.connections; refresh: () => Promise<void> }) => unknown) =>
      selector({ connections: mocks.connections, refresh: vi.fn().mockResolvedValue(undefined) }),
    {
      getState: () => ({ connections: mocks.connections, refresh: vi.fn().mockResolvedValue(undefined) }),
    },
  ),
}))

vi.mock('../../stores/useWorkspaceConnectionStore', async importOriginal => ({
  ...(await importOriginal<typeof import('../../stores/useWorkspaceConnectionStore')>()),
  getRawActiveWorkspaceId: () => 'local',
  useWorkspaceConnectionStore: Object.assign(
    (selector: (s: { activeWorkspaceId: string }) => unknown) => selector({ activeWorkspaceId: 'local' }),
    { getState: () => ({ activeWorkspaceId: 'local' }) },
  ),
}))

vi.mock('../../stores/useAuthStore', async importOriginal => ({
  ...(await importOriginal<typeof import('../../stores/useAuthStore')>()),
  useAuthStore: Object.assign(
    (selector: (s: { user: { id: string } }) => unknown) => selector({ user: { id: 'default' } }),
    { getState: () => ({ user: { id: 'default' } }) },
  ),
}))

vi.mock('../../stores/useCapabilitiesStore', async importOriginal => ({
  ...(await importOriginal<typeof import('../../stores/useCapabilitiesStore')>()),
  useCapabilitiesStore: Object.assign(
    (selector?: (s: { capabilities: { local_mode: boolean } }) => unknown) =>
      selector ? selector({ capabilities: { local_mode: true } }) : { capabilities: { local_mode: true } },
    { getState: () => ({ capabilities: { local_mode: true } }) },
  ),
}))

vi.mock('../../stores/useChatStore', async importOriginal => ({
  ...(await importOriginal<typeof import('../../stores/useChatStore')>()),
  useChatStore: Object.assign(
    (selector: (s: { chatTabs: Record<string, unknown> }) => unknown) => selector({ chatTabs: {} }),
    { getState: () => ({ addToast: vi.fn(), chatTabs: {} }) },
  ),
}))

vi.mock('../../utils/remoteSessions', async importOriginal => ({
  ...(await importOriginal<typeof import('../../utils/remoteSessions')>()),
  remoteProjectConnection: (projectId?: string) => (projectId ? mocks.remoteConnByProject[projectId] : undefined),
  registerRemoteProject: vi.fn(),
  registerRemoteSession: vi.fn(),
}))

vi.mock('../../utils/desktopConnection', async importOriginal => ({
  ...(await importOriginal<typeof import('../../utils/desktopConnection')>()),
  getRawActiveWorkspaceId: () => 'local',
}))

vi.mock('../../components/workspace/laptopAccess', () => ({
  laptopSettingsEndpoint: () => undefined,
}))

vi.mock('./codeLocalFiles', () => ({
  useLocalFileDevices: () => ({ devices: [] }),
}))

vi.mock('./MacSharedAgents', () => ({
  openCrewAccess: vi.fn(),
  openCrewAskThread: vi.fn(),
  openCrewFilesFolder: vi.fn(),
  hasPendingCrewAccess: () => true,
  pendingCrewAccessSection: () => 'team',
  pendingCrewTeamSection: () => undefined,
  crewAccessDestination: (s: string) => s,
}))

vi.mock('./useTeamSetupsList', () => ({
  useTeamSetupsList: () => ({ data: undefined, error: '', version: 0 }),
}))

vi.mock('../../services/liveFeed', () => {
  // YourComputerPanel wakes on its project's feed (#8001): forProject, getStatus and onStatus.
  const liveFeed = { subscribe: () => () => {}, getStatus: () => 'live', onStatus: () => () => {}, forProject: () => liveFeed }
  return { liveFeed }
})

import { YourComputerPanel } from './YourComputerPanel'
import { CrewWhereRow, CrewWorksElsewhere } from './CrewWorksElsewhere'
import { TeamTab } from './TeamTab'
import { teamRequest } from './teamApi'
import { invalidateChatIdentity } from '../../utils/chatIdentity'

const flush = async () => {
  for (let i = 0; i < 4; i++) {
    await act(async () => { await Promise.resolve() })
  }
}

let root: ReturnType<typeof createRoot> | undefined
afterEach(async () => {
  await act(async () => root?.unmount())
  root = undefined
  document.body.innerHTML = ''
  vi.restoreAllMocks()
  invalidateChatIdentity() // forget the shared crew-sync binding read (#8074)
})

beforeEach(() => {
  vi.clearAllMocks()
  vi.stubGlobal('fetch', mocks.fetchMock)
  Object.assign(window, { electronAPI: { openExternal: mocks.openExternal } })
})

describe('Team for SSH projects (#6402)', () => {
  it('picks the company server for devbox from the servers on this Mac (no address to type) and uses relayed SSH server sign-in', async () => {
    mocks.apiGet.mockResolvedValue({
      data: {
        place: 'offline',
        machine_kind: 'linux',
        machine_name: 'devbox',
        binding: null,
        access_here: 'mac',
        access_tabs: [
          { id: 'mac', label: 'Remote Control', group: 'online' },
          { id: 'team', label: 'Team', group: 'team' },
        ],
      },
    })
    mocks.fetchMock.mockImplementation(async (input: string, init?: RequestInit) => {
      const url = String(input)
      if (url.endsWith('/api/connections/ssh-1/api/desktop-connections') && (!init?.method || init.method === 'GET')) {
        return new Response(JSON.stringify({ connections: [], machine_name: 'devbox', machine_kind: 'linux' }), { status: 200 })
      }
      if (url.endsWith('/api/connections/ssh-1/api/crew-sync/proj-ssh')) {
        return new Response(JSON.stringify({ binding: null }), { status: 200 })
      }
      if (url.endsWith('/api/connections/ssh-1/api/crew-teams/proj-ssh/tab')) {
        return new Response(JSON.stringify({ agents: [] }), { status: 200 })
      }
      if (url.endsWith('/api/desktop-connections/ssh/connections/ssh-1/server-sign-in') && init?.method === 'POST') {
        return new Response(JSON.stringify({ state: 'st-1', url: 'https://team.example.com/desktop/connect?state=st-1' }), { status: 200 })
      }
      if (url.endsWith('/api/connections/ssh-1/api/desktop-connections/sign-in/st-1')) {
        return new Response(JSON.stringify({ connection_id: 'srv-on-devbox', error: '' }), { status: 200 })
      }
      return new Response(JSON.stringify({}), { status: 200 })
    })

    const host = document.createElement('div')
    document.body.appendChild(host)
    root = createRoot(host)
    await act(async () => {
      root!.render(<YourComputerPanel projectId="proj-ssh" />)
    })
    await flush()

    expect(host.textContent).toContain('Your files stay on devbox.')
    expect(host.querySelector('input[type="url"]')).toBeNull()
    const picker = host.querySelector('select') as HTMLSelectElement
    expect(picker.value).toBe('https://team.example.com')

    const signInBtn = Array.from(host.querySelectorAll('button')).find(b => b.textContent?.trim() === 'Link')!
    await act(async () => { signInBtn.click() })
    await flush()

    expect(mocks.fetchMock).toHaveBeenCalledWith(
      'http://127.0.0.1:8000/api/desktop-connections/ssh/connections/ssh-1/server-sign-in',
      expect.objectContaining({ method: 'POST', body: JSON.stringify({ server: 'https://team.example.com' }) }),
    )
    expect(mocks.openExternal).toHaveBeenCalledWith('https://team.example.com/desktop/connect?state=st-1')
    expect(mocks.fetchMock).toHaveBeenCalledWith(
      'http://127.0.0.1:8000/api/connections/ssh-1/api/desktop-connections/sign-in/st-1',
      expect.objectContaining({ method: 'GET' }),
    )
  })

  it('lists Teams by name on devbox, shows the one-line move notice, and posts Join to devbox', async () => {
    mocks.fetchMock.mockImplementation(async (input: string, init?: RequestInit) => {
      const url = String(input)
      if (url.endsWith('/api/connections/ssh-1/api/crew-sync/proj-ssh')) {
        return new Response(JSON.stringify({ binding: null }), { status: 200 })
      }
      if (url.endsWith('/api/connections/ssh-1/api/crew-teams/proj-ssh/tab')) {
        return new Response(JSON.stringify({ agents: [] }), { status: 200 })
      }
      if (url.endsWith('/api/connections/ssh-1/api/crew-teams/proj-ssh/people')) {
        return new Response(JSON.stringify({ blocked: '' }), { status: 200 })
      }
      if (url.endsWith('/api/connections/ssh-1/api/connections/srv-1/api/crew-teams')) {
        return new Response(JSON.stringify({
          invites: [],
          teams: [{ project_id: 'team-1', name: 'Platform', owner_name: 'Owner', on: true, folder_access: true, where: 'mac', machine_name: 'MacBook Pro' }],
        }), { status: 200 })
      }
      if (url.includes('/api/connections/ssh-1/api/desktop-connections/srv-1/crew-teams/team-1/join') && (!init?.method || init.method === 'GET')) {
        return new Response(JSON.stringify({
          folder: '/home/dev/AgentWorks/Platform',
          move_notice: 'Your agents in Platform will work on devbox; MacBook Pro stops being used for Platform. Want both machines? Use Linked projects.',
        }), { status: 200 })
      }
      if (url.endsWith('/api/connections/ssh-1/api/desktop-connections/srv-1/crew-teams/team-1/join') && init?.method === 'POST') {
        return new Response(JSON.stringify({
          project_id: 'local-joined-1',
          notice: 'Joined Platform · its own project · files syncing to /home/dev/AgentWorks/Platform',
          move_notice: 'Your agents in Platform will work on devbox; MacBook Pro stops being used for Platform. Want both machines? Use Linked projects.',
        }), { status: 200 })
      }
      return new Response(JSON.stringify({}), { status: 200 })
    })

    const onJoined = vi.fn()
    const host = document.createElement('div')
    document.body.appendChild(host)
    root = createRoot(host)
    await act(async () => {
      root!.render(
        <TeamTab
          projectId="proj-ssh"
          goOnline={{
            servers: [{ id: 'srv-1', name: 'team.example.com' }],
            go: vi.fn().mockResolvedValue(true),
            signIn: vi.fn(),
            machineName: 'devbox',
            sshConnectionId: 'ssh-1',
            onJoined,
          }}
        />,
      )
    })
    await flush()

    expect(host.textContent).toContain('Join a Team on devbox')
    expect(host.textContent).toContain('Platform')

    const joinBtn = Array.from(host.querySelectorAll('button')).find(b => b.textContent?.includes('Join on devbox'))!
    await act(async () => { joinBtn.click() })
    await flush()

    expect(host.textContent).toContain('/home/dev/AgentWorks/Platform')
    expect(host.textContent).toContain('Your agents in Platform will work on devbox; MacBook Pro stops being used for Platform. Want both machines? Use Linked projects.')

    const newFolderBtn = Array.from(host.querySelectorAll('button')).find(b => b.textContent?.includes('New folder'))!
    await act(async () => { newFolderBtn.click() })
    await flush()

    expect(mocks.fetchMock).toHaveBeenCalledWith(
      'http://127.0.0.1:8000/api/connections/ssh-1/api/desktop-connections/srv-1/crew-teams/team-1/join',
      expect.objectContaining({ method: 'POST', body: JSON.stringify({ new: true }) }),
    )
    expect(onJoined).toHaveBeenCalled()
  })

  it('routes teamRequest through the SSH machine to its saved Team server', async () => {
    mocks.fetchMock.mockResolvedValue(new Response(JSON.stringify({ ok: true }), { status: 200 }))
    await teamRequest({ project: 'team-1', connection: 'srv-1', sshConnection: 'ssh-1' }, '/tab')
    expect(mocks.fetchMock).toHaveBeenCalledWith(
      'http://127.0.0.1:8000/api/connections/ssh-1/api/connections/srv-1/api/crew-teams/team-1/tab',
      expect.objectContaining({ method: 'GET' }),
    )
  })

  it('renders Linux machine wording without saying Mac in CrewWhereRow and CrewWorksElsewhere', async () => {
    mocks.fetchMock.mockImplementation(async (input: string) => {
      const url = String(input)
      if (url.endsWith('/api/connections/ssh-1/api/crew-sync/proj-ssh-bound')) {
        return new Response(JSON.stringify({ binding: { connection_id: 'srv-1', peer_project_id: 'team-1', side: 'local' } }), { status: 200 })
      }
      if (url.endsWith('/api/connections/ssh-1/api/connections/srv-1/api/crew-teams/team-1/tab')) {
        return new Response(JSON.stringify({
          team: {
            project_id: 'team-1',
            name: 'Platform',
            owner_id: 'owner-1',
            on: true,
            where: 'mac',
            machine_kind: 'linux',
            machine_name: 'devbox',
            folder: { id: 'f-1' },
            people: [],
            revision: 1,
            can_manage: false,
            folder_access: true,
            registry_version: 1,
          },
          agents: [],
          people: [],
          reachable: [],
          live: { project_id: 'team-1', name: 'Platform', agents: [], idle: [], people: [], summary: '' },
          asks: {},
          help: [],
          intro: '',
          can_switch: false,
          can_leave: true,
          can_add_folder: false,
          can_remove_folder: false,
        }), { status: 200 })
      }
      return new Response(JSON.stringify({ agents: [] }), { status: 200 })
    })

    const host = document.createElement('div')
    document.body.appendChild(host)
    root = createRoot(host)
    await act(async () => {
      root!.render(<><CrewWhereRow projectId="proj-ssh-bound" /><CrewWorksElsewhere projectId="proj-ssh-bound" /></>)
    })
    await flush()

    expect(host.textContent).toContain('On devbox')
    expect(host.textContent).toContain('your agents here work on devbox')
    expect(host.textContent).not.toContain('this Mac')
  })
})

it.each([true, false])('checks this Mac project before joining an existing Team (eligible: %s)', async eligible => {
  mocks.apiGet.mockResolvedValue({ data: { binding: null } })
  mocks.apiRequest.mockResolvedValue({ data: { agents: [] } })
  const join = '/api/desktop-connections/srv/crew-teams/design/join'
  mocks.fetchMock.mockImplementation(async (input: string) => {
    const url = String(input)
    if (url.endsWith('/api/connections/srv/api/crew-teams')) return Response.json({
      invites: [{ project_id: 'design', name: 'Design', can_add_to_mac: true }, { project_id: 'other', name: 'Unavailable' }],
      teams: [{ project_id: 'design', name: 'Design', on: true, folder_access: true, where: 'web' }],
    })
    if (url.endsWith(join + '?name=Design&projects=1')) return Response.json({
      projects: [{ project_id: 'other', can_join: true }, { project_id: 'my-project', can_join: eligible, reason: 'Already online' }],
    })
    return Response.json({ project_id: 'my-project' })
  })
  const host = document.createElement('div')
  document.body.appendChild(host)
  root = createRoot(host)
  const onJoined = vi.fn()
  await act(async () => {
    root!.render(<TeamTab projectId="my-project" goOnline={{
      servers: [{ id: 'srv', name: 'Studio' }], go: vi.fn(), signIn: vi.fn(), onJoined,
    }} />)
  })
  await flush()
  expect(host.textContent).toContain('Join an existing Team')
  expect(host.textContent).not.toContain('Unavailable')
  const buttons = (text: string) => Array.from(host.querySelectorAll('button')).filter(b => b.textContent === text)
  expect(buttons('Review')).toHaveLength(1)
  await act(async () => buttons('Review')[0].click())
  await flush()
  const posts = () => mocks.fetchMock.mock.calls.filter(([, init]) => init?.method === 'POST')
  expect(posts()).toHaveLength(0)
  expect(buttons('Join Team')[0].disabled).toBe(!eligible)
  if (!eligible) {
    expect(host.textContent).toContain('Already online')
    return
  }
  await act(async () => buttons('Join Team')[0].click())
  await flush()
  expect(posts()).toEqual([[expect.stringContaining(join), expect.objectContaining({ body: JSON.stringify({ local_project: 'my-project' }) })]])
  expect(onJoined).toHaveBeenCalledOnce()
})
