// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import api, { agentApi } from '../../services/api'
import { useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import { folderConnection, registerRemoteProject, remoteProjectConnection, remoteSessionConnection, setRemoteActivePaneProject, unregisterRemoteProject } from '../../utils/remoteSessions'
import { createSSHChat, linkSSHMachineFolder, listSSHMachineChoices, sshAgentSideChats, sshConnectionUnavailableReason } from './sshChatPlaces'

describe('sshChatPlaces (#6730)', () => {
  const runtimeWindow = window as Window & {
    __APP_RUNTIME_CONFIG__?: { deploymentMode?: string }
    electronAPI?: { getDesktopConnection?: () => string }
  }
  const prevConfig = runtimeWindow.__APP_RUNTIME_CONFIG__
  const prevElectron = runtimeWindow.electronAPI

  afterEach(() => {
    vi.restoreAllMocks()
    runtimeWindow.__APP_RUNTIME_CONFIG__ = prevConfig
    runtimeWindow.electronAPI = prevElectron
    unregisterRemoteProject('ssh-proj-1')
  })

  it('registers remote project + session for linked SSH chats and marks kind=ssh', async () => {
    runtimeWindow.__APP_RUNTIME_CONFIG__ = { deploymentMode: 'local' }
    runtimeWindow.electronAPI = { getDesktopConnection: () => 'local' }
    useConnectedWorkStore.setState({
      connections: [
        { id: 'local', name: 'Local', server: '' },
        { id: 'ssh-box', name: 'gpu-1', server: '', kind: 'ssh', ssh_state: 'online' },
      ],
    })
    const apiGetSpy = vi.spyOn(api, 'get').mockResolvedValueOnce({
      data: {
        project_id: 'mac-proj',
        workspace_path: 'Crew/mac-proj',
        can_edit: true,
        linked_projects: [
          {
            id: 'ssh-proj-1',
            name: 'gpu-app',
            // As the server sends it: a link reference, and no folder on the machine.
            workspace_path: 'machine:ssh:ssh-box:ssh-proj-1',
            owner: 'me',
            access: 'owner',
            connection_id: 'ssh-box',
            machine_name: 'gpu-1',
          },
        ],
        available_projects: [],
      },
    } as never)
    vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce({
      ok: true,
      json: async () => [
        {
          session_id: 'ssh-sess-1',
          conversation_key: 'ssh-proj-1:chat:train',
          name: 'Training run',
          can_write: true,
        },
      ],
    } as Response)

    // Real report (9 Dec, #6771): the chat list's poll replaced the opened project's folders with the link reference, so
    // its Files pane asked this Mac, which refused, and stayed empty.
    registerRemoteProject('ssh-proj-1', 'ssh-box', 'Crew/gpu-app', 'Crew/gpu-app/_files')
    const rows = await sshAgentSideChats('work', 'mac-proj', 'local')
    expect(apiGetSpy).toHaveBeenCalledWith('/api/crews/mac-proj/linked-projects', { skipSessionContext: true, params: { saved_only: 1 } })
    setRemoteActivePaneProject('ssh-proj-1')
    expect(folderConnection('Crew/gpu-app/_files')).toBe('ssh-box')
    setRemoteActivePaneProject(undefined)
    expect(rows).toHaveLength(1)
    expect(rows[0].online_project).toEqual({
      id: 'ssh-proj-1',
      name: 'gpu-app',
      connection: 'ssh-box',
      kind: 'ssh',
      machineName: 'gpu-1',
    })
    expect(remoteProjectConnection('ssh-proj-1')).toBe('ssh-box')
    expect(remoteSessionConnection('ssh-sess-1')).toBe('ssh-box')
  })

  it('uses desktop-connections tunnel state for SSH unreachable reason instead of 502 text', () => {
    useConnectedWorkStore.setState({
      connections: [
        { id: 'local', name: 'Local', server: '' },
        { id: 'ssh-1', name: 'dev-box', server: '', kind: 'ssh', ssh_state: 'offline', ssh_error: 'SSH key permission denied' },
        { id: 'ssh-2', name: 'gpu-2', server: '', kind: 'ssh', ssh_state: 'reconnecting' },
      ],
    })
    expect(sshConnectionUnavailableReason('ssh-1')).toBe('SSH key permission denied')
    expect(sshConnectionUnavailableReason('ssh-2')).toBe('Reconnecting to gpu-2…')
    expect(sshConnectionUnavailableReason('missing')).toBe('This SSH machine is no longer connected.')
  })

  it('creates a new chat on a linked SSH project and registers its remote session', async () => {
    useConnectedWorkStore.setState({
      connections: [
        { id: 'local', name: 'Local', server: '' },
        { id: 'ssh-box', name: 'gpu-1', server: '', kind: 'ssh', ssh_state: 'online' },
      ],
    })
    vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce({
      ok: true,
      json: async () => ({
        conversation_key: 'ssh-proj-1:chat:new12345',
        session_id: 'ssh-new-sess',
      }),
    } as Response)

    const created = await createSSHChat('work', {
      id: 'ssh-proj-1',
      name: 'gpu-app',
      connectionId: 'ssh-box',
      machineName: 'gpu-1',
      workspacePath: 'Crew/gpu-app',
    }, 'Benchmark')

    expect(created).toEqual({
      conversation_key: 'ssh-proj-1:chat:new12345',
      session_id: 'ssh-new-sess',
      name: 'Benchmark',
    })
    expect(remoteProjectConnection('ssh-proj-1')).toBe('ssh-box')
    expect(remoteSessionConnection('ssh-new-sess')).toBe('ssh-box')
  })

  // Real report (9 Dec, #6754): a chat on a machine made its folder without asking. The folder picked is the one used
  // and linked; one this project already uses there is reused, not linked again.
  it('uses the folder picked on an SSH machine, and reuses one already linked', async () => {
    runtimeWindow.__APP_RUNTIME_CONFIG__ = { deploymentMode: 'local' }
    runtimeWindow.electronAPI = { getDesktopConnection: () => 'local' }
    useConnectedWorkStore.setState({
      connections: [
        { id: 'local', name: 'Local', server: '' },
        { id: 'ssh-box', name: 'gpu-1', server: '', kind: 'ssh', ssh_state: 'online' },
      ],
    })
    const reply = { project_id: 'mac-proj', workspace_path: 'Crew/mac-proj', can_edit: true, linked_projects: [], available_projects: [] }
    vi.spyOn(api, 'get').mockResolvedValueOnce({ data: { ...reply, ssh_machines: [{ connection_id: 'ssh-box' }] } } as never)
    const [machine] = await listSSHMachineChoices('mac-proj', 'local')
    expect(machine).toMatchObject({ connectionId: 'ssh-box', machineName: 'gpu-1', linked: [] })

    const create = vi.spyOn(agentApi, 'createProductProject').mockResolvedValue({
      id: 'ssh-proj-1', workspace_path: 'Crew/gpu-app', files_path: 'Crew/gpu-app', folder: '/home/dev/code/app',
      product_manifest: { schema_version: 1, product: 'work', id: 'ssh-proj-1', title: 'mac-proj', session_id: 'work:project:ssh-proj-1', created_at: '2026-12-09T00:00:00Z', updated_at: '2026-12-09T00:00:00Z' },
      runtime_manifest: { schema_version: 1, id: 'ssh-proj-1', label: 'mac-proj', capabilities: {} },
    })
    const post = vi.spyOn(api, 'post').mockResolvedValue({ data: reply } as never)
    const target = await linkSSHMachineFolder('mac-proj', 'mac-proj', machine, '/home/dev/code/app')
    expect(create.mock.calls[0][1]).toMatchObject({ root_path: '/home/dev/code/app' })
    expect(create.mock.calls[0][2]).toBe('ssh-box')
    expect(target).toMatchObject({ id: 'ssh-proj-1', connectionId: 'ssh-box', folder: '/home/dev/code/app' })
    expect(post.mock.calls[0].slice(0, 2)).toEqual(['/api/crews/mac-proj/linked-projects', { workspace_path: 'machine:ssh:ssh-box:ssh-proj-1', folder: '/home/dev/code/app' }])

    expect(await linkSSHMachineFolder('mac-proj', 'mac-proj', { ...machine, linked: [target] }, '/home/dev/code/app')).toBe(target)
    expect(post).toHaveBeenCalledTimes(1)
  })
})
