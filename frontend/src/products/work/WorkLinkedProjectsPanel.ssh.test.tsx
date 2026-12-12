// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import api from '../../services/api'
import { useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import * as remoteSessions from '../../utils/remoteSessions'
import * as surfaceConfig from '../productSurfaceConfig'
import { WorkLinkedProjectsPanel, type CrewLinkedProjectsResponse } from './WorkLinkedProjectsPanel'
import { clearSiblingSshMachineCache } from './siblingSshMachines'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

let host: HTMLDivElement
let root: Root

beforeEach(() => {
  host = document.createElement('div')
  document.body.append(host)
  root = createRoot(host)
  vi.spyOn(surfaceConfig, 'isLocalDeployment').mockReturnValue(true)
  vi.spyOn(remoteSessions, 'remoteProjectConnection').mockReturnValue('')
  clearSiblingSshMachineCache()
  useConnectedWorkStore.setState({ connections: [] })
})

afterEach(async () => {
  await act(async () => root.unmount())
  host.remove()
  vi.restoreAllMocks()
})

it('shows SSH machine projects with badges, loads remote agents over the SSH connection, and links them', async () => {
  const sshRef = 'machine:ssh:ssh-conn-1:demo-app'
  const initial: CrewLinkedProjectsResponse = {
    project_id: 'mac-main',
    workspace_path: 'Crew/mac-main',
    can_edit: true,
    linked_projects: [
      {
        id: 'offline-proj',
        name: 'Offline Box App',
        workspace_path: 'machine:ssh:ssh-offline:offline-proj',
        owner: 'oldbox',
        access: 'owner',
        connection_id: 'ssh-offline',
        machine_name: 'oldbox',
        machine_offline: true,
        linked_back: true,
      },
    ],
    available_projects: [
      {
        id: 'demo-app',
        name: 'Demo App',
        workspace_path: sshRef,
        owner: 'devbox',
        access: 'owner',
        connection_id: 'ssh-conn-1',
        machine_name: 'devbox',
        can_link_back: true,
      },
    ],
  }
  const afterLink: CrewLinkedProjectsResponse = {
    ...initial,
    linked_projects: [
      ...initial.linked_projects,
      {
        ...initial.available_projects[0],
        agent_mode: 'specific',
        selected_agents: ['demo-app:chat:worker-1'],
        selected_agent_names: ['Worker 1'],
        agent_count: 1,
        linked_back: true,
      },
    ],
    available_projects: [],
  }

  const getSpy = vi.spyOn(api, 'get').mockImplementation(async (url: string) => {
    if (url === '/api/crews/mac-main/linked-projects') return { data: initial } as never
    if (url === '/api/agent-directory') {
      return {
        data: {
          agents: [
            {
              kind: 'connected_agent',
              id: 'agent:dev/chat-1',
              target: 'agent:dev/chat-1',
              crew_id: 'demo-app',
              chat_id: 'demo-app:chat:worker-1',
              name: 'Worker 1',
              online: true,
            },
          ],
        },
      } as never
    }
    return { data: {} } as never
  })
  const postSpy = vi.spyOn(api, 'post').mockResolvedValue({ data: afterLink } as never)

  await act(async () => root.render(<WorkLinkedProjectsPanel projectId="mac-main" canEdit />))

  expect(host.textContent).toContain('devbox')
  expect(host.textContent).toContain('Offline')

  // Offline SSH project disables Choose agents while keeping Remove enabled.
  const chooseBtn = [...host.querySelectorAll('button')].find(btn => btn.textContent?.includes('Choose agents'))
  expect(chooseBtn?.disabled).toBe(true)
  const removeOfflineBtn = host.querySelector<HTMLButtonElement>('button[aria-label="Remove Offline Box App"]')
  expect(removeOfflineBtn?.disabled).toBe(false)

  // Opening Link on Demo App queries /api/agent-directory routed to ssh-conn-1.
  const openLinkBtn = [...host.querySelectorAll('button')].find(btn => btn.textContent?.trim() === 'Link')
  expect(openLinkBtn).toBeDefined()
  await act(async () => { openLinkBtn!.click() })

  expect(getSpy).toHaveBeenCalledWith('/api/agent-directory', {
    connection: 'ssh-conn-1',
    skipSessionContext: true,
    params: { view: 'message', crew: 'demo-app', scope: 'local' },
  })
  expect(host.textContent).toContain('Worker 1')

  // Confirming Link posts the SSH machine target and selected agent.
  const saveLinkBtn = [...host.querySelectorAll('button')].filter(btn => btn.textContent?.trim() === 'Link').pop()
  expect(saveLinkBtn).toBeDefined()
  await act(async () => { saveLinkBtn!.click() })

  expect(postSpy).toHaveBeenCalledWith(
    '/api/crews/mac-main/linked-projects',
    { workspace_path: sshRef, agents: ['demo-app:chat:worker-1'] },
    { skipSessionContext: true },
  )
  expect(host.textContent).toContain('2 linked')
})

it('in an SSH project, lists local Mac projects and links/unlinks both sides', async () => {
  vi.spyOn(remoteSessions, 'remoteProjectConnection').mockReturnValue('ssh-conn-1')
  useConnectedWorkStore.setState({
    connections: [{ id: 'ssh-conn-1', name: 'devbox', server: 'ssh://dev@example.com', kind: 'ssh' } as never],
  })

  const sshInitial: CrewLinkedProjectsResponse = {
    project_id: 'demo-app',
    workspace_path: 'Crew/demo-app',
    can_edit: true,
    linked_projects: [],
    available_projects: [],
  }
  const macTargetRef = 'machine:device:mac-dev-1:ai-work'
  const sshAfterLink: CrewLinkedProjectsResponse = {
    ...sshInitial,
    linked_projects: [
      {
        id: 'ai-work',
        name: 'ai-work',
        workspace_path: macTargetRef,
        owner: 'Work Mac',
        access: 'owner',
        device_id: 'mac-dev-1',
        machine_name: 'Work Mac',
        agent_mode: 'all',
        linked_back: true,
      },
    ],
  }

  const getSpy = vi.spyOn(api, 'get').mockImplementation(async (url: string) => {
    if (url === '/api/crews/demo-app/linked-projects') return { data: sshInitial } as never
    if (url === '/api/desktop-connections') return { data: { device_id: 'mac-dev-1', machine_name: 'Work Mac' } } as never
    if (url === '/api/agent-directory') {
      return {
        data: {
          agents: [
            {
              kind: 'connected_agent',
              id: 'agent:owner/chat-mac',
              target: 'agent:owner/chat-mac',
              crew_id: 'ai-work',
              chat_id: 'ai-work:chat:main',
              name: 'Remote SSH projects',
              online: true,
            },
          ],
        },
      } as never
    }
    return { data: {} } as never
  })
  const postSpy = vi.spyOn(api, 'post').mockImplementation(async (url: string) => {
    if (url === '/api/workspaces') {
      return {
        data: {
          workspaces: [{ id: 'ai-work', name: 'ai-work', workspace_path: 'Crew/ai-work', owner_name: 'you' }],
        },
      } as never
    }
    if (url === '/api/crews/demo-app/linked-projects') return { data: sshAfterLink } as never
    return { data: {} } as never
  })
  const deleteSpy = vi.spyOn(api, 'delete').mockResolvedValue({ data: sshInitial } as never)

  await act(async () => root.render(<WorkLinkedProjectsPanel projectId="demo-app" canEdit />))

  expect(host.textContent).toContain('ai-work')
  expect(host.textContent).toContain('Work Mac')

  const openLinkBtn = [...host.querySelectorAll('button')].find(btn => btn.textContent?.trim() === 'Link')
  await act(async () => { openLinkBtn!.click() })

  expect(getSpy).toHaveBeenCalledWith('/api/agent-directory', {
    connection: '',
    skipSessionContext: true,
    params: { view: 'message', crew: 'ai-work', scope: 'local' },
  })

  const allAgentsBtn = [...host.querySelectorAll('button')].find(btn => btn.textContent?.includes('All agents'))
  await act(async () => { allAgentsBtn!.click() })

  const saveLinkBtn = [...host.querySelectorAll('button')].filter(btn => btn.textContent?.trim() === 'Link').pop()
  await act(async () => { saveLinkBtn!.click() })

  expect(postSpy).toHaveBeenCalledWith(
    '/api/crews/demo-app/linked-projects',
    {
      workspace_path: macTargetRef,
      agents: [],
      machine_name: 'Work Mac',
      project_name: 'ai-work',
      remote_workspace_path: 'Crew/ai-work',
    },
    { skipSessionContext: true },
  )
  expect(postSpy).toHaveBeenCalledWith(
    '/api/crews/ai-work/linked-projects',
    {
      workspace_path: 'machine:ssh:ssh-conn-1:demo-app',
      merge_agents: true,
      skip_link_back: true,
    },
    { connection: '', skipSessionContext: true },
  )

  const removeBtn = host.querySelector<HTMLButtonElement>('button[aria-label="Remove ai-work"]')
  await act(async () => { removeBtn!.click() })

  expect(deleteSpy).toHaveBeenCalledWith(
    '/api/crews/demo-app/linked-projects',
    { params: { workspace_path: macTargetRef }, skipSessionContext: true },
  )
  expect(deleteSpy).toHaveBeenCalledWith(
    '/api/crews/ai-work/linked-projects',
    {
      connection: '',
      params: { workspace_path: 'machine:ssh:ssh-conn-1:demo-app', skip_link_back: '1' },
      skipSessionContext: true,
    },
  )
})

it('links and unlinks sibling SSH machines on the same company server bidirectionally', async () => {
  vi.spyOn(remoteSessions, 'remoteProjectConnection').mockImplementation(id => (id === 'proj-a' ? 'ssh-conn-a' : ''))
  useConnectedWorkStore.setState({
    connections: [
      { id: 'ssh-conn-a', name: 'GPU Box A', server: 'ssh://dev@box-a', kind: 'ssh' },
      { id: 'ssh-conn-b', name: 'GPU Box B', server: 'ssh://dev@box-b', kind: 'ssh' },
      { id: 'ssh-conn-other', name: 'Other Box', server: 'ssh://dev@box-other', kind: 'ssh' },
    ],
  })

  const siblingTargetRef = 'machine:device:dev-ssh-b:proj-b'
  const sshAInitial = {
    project_id: 'proj-a',
    project_name: 'Service A',
    workspace_path: 'Crew/proj-a',
    device_id: 'dev-ssh-a',
    machine_name: 'GPU Box A',
    can_edit: true,
    linked_projects: [],
    available_projects: [],
  }
  const sshAAfterLink = {
    ...sshAInitial,
    linked_projects: [
      {
        id: 'proj-b',
        name: 'Service B',
        workspace_path: siblingTargetRef,
        owner: 'GPU Box B',
        access: 'owner',
        device_id: 'dev-ssh-b',
        machine_name: 'GPU Box B',
        company_server: 'acme.example.com',
        agent_mode: 'all',
        linked_back: true,
      },
    ],
  }

  vi.spyOn(api, 'get').mockImplementation(async (url: string, config?: { connection?: string }) => {
    if (url === '/api/crews/proj-a/linked-projects') return { data: sshAInitial } as never
    if (url === '/api/desktop-connections') {
      if (config?.connection === '') return { data: { device_id: '', machine_name: 'Work Mac' } } as never
      if (config?.connection === 'ssh-conn-a') {
        return {
          data: {
            device_id: 'dev-ssh-a',
            machine_name: 'GPU Box A',
            connections: [{ kind: '', server: 'https://acme.example.com' }],
          },
        } as never
      }
      if (config?.connection === 'ssh-conn-b') {
        return {
          data: {
            device_id: 'dev-ssh-b',
            machine_name: 'GPU Box B',
            connections: [{ kind: '', server: 'https://acme.example.com' }],
          },
        } as never
      }
      if (config?.connection === 'ssh-conn-other') {
        return {
          data: {
            device_id: 'dev-ssh-other',
            machine_name: 'Other Box',
            connections: [{ kind: '', server: 'https://other.example.com' }],
          },
        } as never
      }
    }
    if (url === '/api/agent-directory') {
      return {
        data: {
          agents: [
            {
              kind: 'connected_agent',
              id: 'agent:dev/worker-b',
              target: 'agent:dev/worker-b',
              crew_id: 'proj-b',
              chat_id: 'proj-b:chat:worker-b',
              name: 'Worker B',
              online: true,
            },
          ],
        },
      } as never
    }
    return { data: {} } as never
  })

  const postSpy = vi.spyOn(api, 'post').mockImplementation(async (url: string, _body?: unknown, config?: { connection?: string }) => {
    if (url === '/api/workspaces') {
      if (config?.connection === 'ssh-conn-b') {
        return {
          data: {
            workspaces: [{ id: 'proj-b', name: 'Service B', workspace_path: 'Crew/proj-b', owner_name: 'dev' }],
          },
        } as never
      }
      return { data: { workspaces: [] } } as never
    }
    if (url === '/api/crews/proj-a/linked-projects') return { data: sshAAfterLink } as never
    return { data: {} } as never
  })
  const deleteSpy = vi.spyOn(api, 'delete').mockResolvedValue({ data: sshAInitial } as never)

  await act(async () => root.render(<WorkLinkedProjectsPanel projectId="proj-a" canEdit />))

  expect(host.textContent).toContain('Service B')
  expect(host.textContent).toContain('GPU Box B')
  expect(host.textContent).not.toContain('Other Box')

  const openLinkBtn = [...host.querySelectorAll('button')].find(btn => btn.textContent?.trim() === 'Link')
  await act(async () => { openLinkBtn!.click() })

  const allAgentsBtn = [...host.querySelectorAll('button')].find(btn => btn.textContent?.includes('All agents'))
  await act(async () => { allAgentsBtn!.click() })

  const saveLinkBtn = [...host.querySelectorAll('button')].filter(btn => btn.textContent?.trim() === 'Link').pop()
  await act(async () => { saveLinkBtn!.click() })

  expect(postSpy).toHaveBeenCalledWith(
    '/api/crews/proj-a/linked-projects',
    {
      workspace_path: siblingTargetRef,
      agents: [],
      machine_name: 'GPU Box B',
      project_name: 'Service B',
      remote_workspace_path: 'Crew/proj-b',
      company_server: 'acme.example.com',
    },
    { skipSessionContext: true },
  )
  expect(postSpy).toHaveBeenCalledWith(
    '/api/crews/proj-b/linked-projects',
    {
      workspace_path: 'machine:device:dev-ssh-a:proj-a',
      machine_name: 'GPU Box A',
      project_name: 'Service A',
      company_server: 'acme.example.com',
      merge_agents: true,
      skip_link_back: true,
    },
    { connection: 'ssh-conn-b', skipSessionContext: true },
  )

  const removeBtn = host.querySelector<HTMLButtonElement>('button[aria-label="Remove Service B"]')
  await act(async () => { removeBtn!.click() })

  expect(deleteSpy).toHaveBeenCalledWith(
    '/api/crews/proj-a/linked-projects',
    { params: { workspace_path: siblingTargetRef }, skipSessionContext: true },
  )
  expect(deleteSpy).toHaveBeenCalledWith(
    '/api/crews/proj-b/linked-projects',
    {
      connection: 'ssh-conn-b',
      params: { workspace_path: 'machine:device:dev-ssh-a:proj-a', skip_link_back: '1' },
      skipSessionContext: true,
    },
  )
})

it('marks unavailable SSH peers unavailable instead of routing to local Mac, and supports retrying failed peer unlink', async () => {
  vi.spyOn(remoteSessions, 'remoteProjectConnection').mockImplementation(id => (id === 'proj-a' ? 'ssh-conn-a' : ''))
  useConnectedWorkStore.setState({
    connections: [
      { id: 'ssh-conn-a', name: 'GPU Box A', server: 'ssh://dev@box-a', kind: 'ssh' },
      { id: 'ssh-conn-b', name: 'GPU Box B', server: 'ssh://dev@box-b', kind: 'ssh' },
    ],
  })

  const offlinePeerRef = 'machine:device:dev-offline-peer:proj-off'
  const onlinePeerRef = 'machine:device:dev-ssh-b:proj-b'
  const sshInitial = {
    project_id: 'proj-a',
    project_name: 'Service A',
    workspace_path: 'Crew/proj-a',
    device_id: 'dev-ssh-a',
    machine_name: 'GPU Box A',
    can_edit: true,
    linked_projects: [
      {
        id: 'proj-off',
        name: 'Offline Service',
        workspace_path: offlinePeerRef,
        owner: 'Offline Box',
        access: 'owner',
        device_id: 'dev-offline-peer',
        machine_name: 'Offline Box',
        agent_mode: 'all',
        linked_back: true,
      },
      {
        id: 'proj-b',
        name: 'Service B',
        workspace_path: onlinePeerRef,
        owner: 'GPU Box B',
        access: 'owner',
        device_id: 'dev-ssh-b',
        machine_name: 'GPU Box B',
        company_server: 'acme.example.com',
        agent_mode: 'all',
        linked_back: true,
      },
    ],
    available_projects: [],
  }

  const getSpy = vi.spyOn(api, 'get').mockImplementation(async (url: string, config?: { connection?: string }) => {
    if (url === '/api/crews/proj-a/linked-projects') return { data: sshInitial } as never
    if (url === '/api/desktop-connections') {
      if (config?.connection === '') return { data: { device_id: 'mac-dev-real', machine_name: 'Work Mac' } } as never
      if (config?.connection === 'ssh-conn-a') {
        return { data: { device_id: 'dev-ssh-a', machine_name: 'GPU Box A', connections: [{ kind: '', server: 'https://acme.example.com' }] } } as never
      }
      if (config?.connection === 'ssh-conn-b') {
        return { data: { device_id: 'dev-ssh-b', machine_name: 'GPU Box B', connections: [{ kind: '', server: 'https://acme.example.com' }] } } as never
      }
    }
    return { data: {} } as never
  })
  vi.spyOn(api, 'post').mockResolvedValue({ data: { workspaces: [] } } as never)

  let peerDeleteAttempts = 0
  const deleteSpy = vi.spyOn(api, 'delete').mockImplementation(async (url: string, config?: { connection?: string }) => {
    if (url === '/api/crews/proj-a/linked-projects') {
      return { data: { ...sshInitial, linked_projects: sshInitial.linked_projects.slice(0, 1) } } as never
    }
    if (url === '/api/crews/proj-b/linked-projects' && config?.connection === 'ssh-conn-b') {
      peerDeleteAttempts += 1
      if (peerDeleteAttempts === 1) {
        throw new Error('peer timeout')
      }
      return { data: {} } as never
    }
    return { data: {} } as never
  })

  await act(async () => root.render(<WorkLinkedProjectsPanel projectId="proj-a" canEdit />))

  // 1. Clicking Choose agents on an unavailable SSH peer must NOT query local Mac (connection: '').
  const editBtns = [...host.querySelectorAll('button')].filter(btn => btn.textContent?.includes('Choose agents'))
  await act(async () => { editBtns[0]!.click() })
  expect(host.textContent).toContain('unavailable right now')
  expect(getSpy).not.toHaveBeenCalledWith('/api/agent-directory', expect.objectContaining({ connection: '' }))

  // 2. Unlinking online peer when peer DELETE fails surfaces error + Retry sync; retrying clears it.
  const removeB = host.querySelector<HTMLButtonElement>('button[aria-label="Remove Service B"]')
  await act(async () => { removeB!.click() })
  expect(host.textContent).toContain('the other side may still have access')
  expect(host.textContent).toContain('Retry sync')
  expect(deleteSpy).not.toHaveBeenCalledWith('/api/crews/proj-b/linked-projects', expect.objectContaining({ connection: '' }))

  const retryBtn = [...host.querySelectorAll('button')].find(btn => btn.textContent?.trim() === 'Retry sync')
  await act(async () => { retryBtn!.click() })
  expect(peerDeleteAttempts).toBe(2)
  expect(host.textContent).not.toContain('Retry sync')
})
