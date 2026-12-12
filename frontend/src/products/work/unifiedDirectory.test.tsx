// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import api from '../../services/api'
import { useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import { useAuthStore } from '../../stores/useAuthStore'
import * as remoteSessions from '../../utils/remoteSessions'
import * as surfaceConfig from '../productSurfaceConfig'
import { clearCrewReferenceCache, CrewReferencePicker, type CrewReference } from '../../components/CrewReferencePicker'
import { WorkLinkedProjectsPanel, type CrewLinkedProjectsResponse } from './WorkLinkedProjectsPanel'
import {
  clearUnifiedDirectoryCache,
  deleteUnifiedLink,
  fetchUnifiedDirectory,
  resolveUnifiedHubRoute,
  upsertUnifiedLink,
  type UnifiedDirectoryResponse,
} from './unifiedDirectory'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

function sampleDirectory(version = 2): UnifiedDirectoryResponse {
  return {
    company_server: 'https://hub.example.com',
    directory_version: version,
    devices: [
      { device_id: 'dev-ssh-a', machine_name: 'dev-box', online: true, agent_count: 1 },
      { device_id: 'dev-mac-1', machine_name: 'Work Mac', online: false, agent_count: 1 },
    ],
    projects: [
      {
        host_kind: 'server',
        project_id: 'online-ops',
        name: 'Online Ops',
        workspace_path: 'Crew/online-ops',
        company_server: 'https://hub.example.com',
        agent_count: 1,
      },
      {
        host_kind: 'device',
        device_id: 'dev-ssh-a',
        machine_name: 'dev-box',
        project_id: 'backend-api',
        name: 'Backend API',
        company_server: 'https://hub.example.com',
        agent_count: 1,
      },
    ],
    agents: [
      {
        host_kind: 'device',
        device_id: 'dev-ssh-a',
        project_id: 'backend-api',
        agent_id: 'agent-1',
        name: 'API Worker',
        target: 'agent:user/chat-api-1',
        conversation_id: 'chat-api-1',
        purpose: 'Owns backend APIs',
        online: true,
        yours: true,
      },
    ],
    links: [],
  }
}

describe('unifiedDirectory SWR client & Slice 4 wiring (#7456)', () => {
  let host: HTMLDivElement
  let root: Root

  beforeEach(() => {
    host = document.createElement('div')
    document.body.append(host)
    root = createRoot(host)
    clearUnifiedDirectoryCache()
    clearCrewReferenceCache()
    useAuthStore.setState({ user: { id: 'user-1', username: 'alice', email: 'alice@example.com' } as never })
    useConnectedWorkStore.setState({ connections: [] })
    vi.spyOn(remoteSessions, 'remoteProjectConnection').mockReturnValue('')
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    host.remove()
    clearUnifiedDirectoryCache()
    vi.restoreAllMocks()
  })

  it('resolves hub route for Web/Mobile, Mac with company server, and offline Mac', () => {
    expect(resolveUnifiedHubRoute([], '', false)).toEqual({})
    expect(resolveUnifiedHubRoute([{ id: 'ssh-1', kind: 'ssh', name: 'box' }], '', true)).toBeNull()
    expect(
      resolveUnifiedHubRoute(
        [
          { id: 'ssh-1', kind: 'ssh', name: 'box' },
          { id: 'srv-1', kind: 'server', name: 'Company', server: 'https://hub.example.com' },
        ],
        '',
        true,
      ),
    ).toEqual({ connectionId: 'srv-1' })
  })

  it('uses ETag / If-None-Match 304 Not Modified and updates cache on canonical link mutations', async () => {
    const dir = sampleDirectory(3)
    const getSpy = vi.spyOn(api, 'get')
      .mockResolvedValueOnce({
        status: 200,
        headers: { etag: 'W/"udir-3"' },
        data: dir,
      } as never)
      .mockResolvedValueOnce({
        status: 304,
        headers: { etag: 'W/"udir-3"' },
        data: undefined,
      } as never)

    const first = await fetchUnifiedDirectory({ userId: 'user-1', connectionId: 'srv-1' })
    expect(first?.directory_version).toBe(3)
    expect(first?.projects).toHaveLength(2)

    const second = await fetchUnifiedDirectory({ userId: 'user-1', connectionId: 'srv-1', force: true })
    expect(second?.directory_version).toBe(3)
    expect(getSpy).toHaveBeenLastCalledWith(
      '/api/unified-directory',
      expect.objectContaining({
        connection: 'srv-1',
        headers: { 'If-None-Match': 'W/"udir-3"' },
        params: { since_version: 3 },
      }),
    )

    vi.spyOn(api, 'post').mockResolvedValueOnce({
      data: {
        directory_version: 4,
        edge: {
          id: 'device:dev-ssh-a:backend-api<->server::online-ops',
          from: { host_kind: 'server', project_id: 'online-ops' },
          to: { host_kind: 'device', device_id: 'dev-ssh-a', project_id: 'backend-api' },
          agents: ['chat-api-1'],
          company_server: 'https://hub.example.com',
          created_at: '2026-12-12T13:00:00Z',
          updated_at: '2026-12-12T13:00:00Z',
        },
      },
    } as never)

    await upsertUnifiedLink({
      userId: 'user-1',
      connectionId: 'srv-1',
      from: { host_kind: 'server', project_id: 'online-ops' },
      to: { host_kind: 'device', device_id: 'dev-ssh-a', project_id: 'backend-api' },
      agents: ['chat-api-1'],
    })

    const cachedAfterUpsert = await fetchUnifiedDirectory({ userId: 'user-1', connectionId: 'srv-1' })
    expect(cachedAfterUpsert?.directory_version).toBe(4)
    expect(cachedAfterUpsert?.links).toHaveLength(1)

    vi.spyOn(api, 'delete').mockResolvedValueOnce({
      data: { deleted: true, directory_version: 5 },
    } as never)

    await deleteUnifiedLink({
      userId: 'user-1',
      connectionId: 'srv-1',
      from: { host_kind: 'server', project_id: 'online-ops' },
      to: { host_kind: 'device', device_id: 'dev-ssh-a', project_id: 'backend-api' },
    })

    const cachedAfterDelete = await fetchUnifiedDirectory({ userId: 'user-1', connectionId: 'srv-1' })
    expect(cachedAfterDelete?.directory_version).toBe(5)
    expect(cachedAfterDelete?.links).toHaveLength(0)
  })

  it('links and unlinks a cross-device project on Web/Mobile via canonical /api/unified-links without SSH fan-out', async () => {
    vi.spyOn(surfaceConfig, 'isLocalDeployment').mockReturnValue(false)
    const dir = sampleDirectory(2)
    const localResp: CrewLinkedProjectsResponse = {
      project_id: 'online-ops',
      workspace_path: 'Crew/online-ops',
      can_edit: true,
      linked_projects: [],
      available_projects: [],
    }

    const getSpy = vi.spyOn(api, 'get').mockImplementation(async (url: string) => {
      if (url === '/api/unified-directory') {
        return { status: 200, headers: { etag: 'W/"udir-2"' }, data: dir } as never
      }
      if (url === '/api/crews/online-ops/linked-projects') {
        return { status: 200, data: localResp } as never
      }
      throw new Error(`unexpected GET ${url}`)
    })

    const postSpy = vi.spyOn(api, 'post').mockResolvedValue({
      data: {
        directory_version: 3,
        edge: {
          id: 'device:dev-ssh-a:backend-api<->server::online-ops',
          from: { host_kind: 'server', project_id: 'online-ops' },
          to: { host_kind: 'device', device_id: 'dev-ssh-a', project_id: 'backend-api' },
          agents: ['chat-api-1'],
          company_server: 'https://hub.example.com',
          created_at: '2026-12-12T13:00:00Z',
          updated_at: '2026-12-12T13:00:00Z',
        },
      },
    } as never)

    const deleteSpy = vi.spyOn(api, 'delete').mockResolvedValue({
      data: { deleted: true, directory_version: 4 },
    } as never)

    await act(async () => root.render(<WorkLinkedProjectsPanel projectId="online-ops" canEdit />))

    expect(host.textContent).toContain('Backend API')
    expect(host.textContent).toContain('dev-box')

    // Open chooser: agents come from unified directory (0 /api/agent-directory calls).
    const linkBtn = [...host.querySelectorAll('button')].find(b => b.textContent?.trim() === 'Link')
    expect(linkBtn).toBeDefined()
    await act(async () => { linkBtn!.click() })

    expect(host.textContent).toContain('API Worker')
    expect(getSpy.mock.calls.some(([url]) => url === '/api/agent-directory' || url === '/api/agent-directory/remote')).toBe(false)

    // Save link: single canonical POST /api/unified-links.
    const saveBtn = [...host.querySelectorAll('button')].filter(b => b.textContent?.trim() === 'Link').pop()
    expect(saveBtn).toBeDefined()
    await act(async () => { saveBtn!.click() })

    expect(postSpy).toHaveBeenCalledWith(
      '/api/unified-links',
      expect.objectContaining({
        from: { host_kind: 'server', project_id: 'online-ops' },
        to: { host_kind: 'device', device_id: 'dev-ssh-a', project_id: 'backend-api' },
        agents: ['chat-api-1'],
      }),
      expect.objectContaining({ skipSessionContext: true }),
    )

    // Remove link: single canonical DELETE /api/unified-links.
    const removeBtn = host.querySelector<HTMLButtonElement>('button[aria-label="Remove Backend API"]')
    expect(removeBtn).toBeDefined()
    await act(async () => { removeBtn!.click() })

    expect(deleteSpy).toHaveBeenCalledWith(
      '/api/unified-links',
      expect.objectContaining({
        params: { id: 'device:dev-ssh-a:backend-api<->server::online-ops' },
      }),
    )
  })

  it('serves cross-device projects and 0ms drill-down agents in CrewReferencePicker from unified directory on Web/Mobile', async () => {
    vi.spyOn(surfaceConfig, 'isLocalDeployment').mockReturnValue(false)
    const dir = sampleDirectory(2)
    const getSpy = vi.spyOn(api, 'get').mockImplementation(async (url: string) => {
      if (url === '/api/unified-directory') {
        return { status: 200, headers: { etag: 'W/"udir-2"' }, data: dir } as never
      }
      return { status: 200, data: { agents: [], projects: [] } } as never
    })

    const picked: CrewReference[] = []
    await act(async () =>
      root.render(
        <CrewReferencePicker
          ref={null}
          isOpen
          onClose={() => {}}
          onSelectCrew={ref => picked.push(ref)}
          onActiveOptionChange={() => {}}
          listId="test-unified-picker"
          searchQuery="backend/"
          position={{ bottom: 0, left: 0 }}
          projectId="online-ops"
        />,
      ),
    )

    expect(host.textContent).toContain('API Worker')
    expect(getSpy.mock.calls.some(([url]) => url === '/api/agent-directory/remote')).toBe(false)

    const option = [...host.querySelectorAll('[role="option"]')].find(el => el.textContent?.includes('API Worker')) as HTMLElement | undefined
    expect(option).toBeDefined()
    await act(async () => { option!.click() })

    expect(picked).toHaveLength(1)
    expect(picked[0].target).toBe('machine:device:dev-ssh-a:backend-api:chat-api-1')
  })

  it('lists all Team people in CrewReferencePicker with badge Teammate (including members without shared agents) and excludes viewer (#7215)', async () => {
    vi.spyOn(surfaceConfig, 'isLocalDeployment').mockReturnValue(false)
    vi.spyOn(api, 'get').mockImplementation(async (url: string) => {
      if (url === '/api/unified-directory') {
        return { status: 404, data: {} } as never
      }
      if (url === '/api/agent-directory') {
        return {
          status: 200,
          data: {
            agents: [
              {
                kind: 'team_agent',
                id: 'network:conn-1:agent:riya/backend',
                target: 'network:conn-1:agent:riya/backend',
                name: 'Backend',
                owner: 'Riya',
                owner_id: 'u-riya',
                team_name: 'Core',
                team_project_id: 'team-core',
                online: true,
              },
            ],
            team_people: [
              { user_id: 'user-1', name: 'Alice (Self)', team_project_id: 'team-core', team_name: 'Core' },
              { user_id: 'u-riya', name: 'Riya', team_project_id: 'team-core', team_name: 'Core' },
              { user_id: 'u-dev', name: 'Dev', team_project_id: 'team-core', team_name: 'Core' },
            ],
          },
        } as never
      }
      return { status: 200, data: { agents: [], projects: [] } } as never
    })

    const picked: CrewReference[] = []
    await act(async () =>
      root.render(
        <CrewReferencePicker
          ref={null}
          isOpen
          onClose={() => {}}
          onSelectCrew={ref => picked.push(ref)}
          onActiveOptionChange={() => {}}
          listId="test-team-people-picker"
          searchQuery=""
          position={{ bottom: 0, left: 0 }}
          projectId="online-ops"
        />,
      ),
    )

    expect(host.textContent).toContain('Riya')
    expect(host.textContent).toContain('Dev')
    expect(host.textContent).toContain('Teammate')
    expect(host.textContent).not.toContain('Alice (Self)')

    const devOption = [...host.querySelectorAll('[role="option"]')].find(el => el.textContent?.includes('Dev')) as HTMLElement | undefined
    expect(devOption).toBeDefined()
    await act(async () => { devOption!.click() })

    expect(picked).toHaveLength(1)
    expect(picked[0].kind).toBe('person')
    expect(picked[0].target).toBe('person:u-dev')
    expect(picked[0].badge).toBe('Teammate')
  })
})
