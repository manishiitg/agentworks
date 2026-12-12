// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { AgentPlaces } from './AgentPlaces'
import { onlineHostServer } from './onlinePlaces'
import { useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import { registerRemoteProject, unregisterRemoteProject } from '../../utils/remoteSessions'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

let teamTabState: {
  target?: { project: string; connection?: string; localProject?: string; sshConnection?: string }
  unbound?: boolean
  view?: { online_projects?: Array<{ project_id: string; name: string; can_make_agents?: boolean }> }
} = { unbound: true }

vi.mock('./teamApi', () => ({
  useTeamTab: () => teamTabState,
  createOnlineAgent: vi.fn(),
  createOnlineProjectForMac: vi.fn(),
  forgetOnlineProjects: vi.fn(),
  teamChanged: vi.fn(),
  teamFailure: (cause: unknown) => ({ message: String(cause) }),
}))

vi.mock('./sshChatPlaces', () => ({
  createSSHChat: vi.fn(),
  linkSSHMachineFolder: vi.fn(),
  listSSHMachineChoices: vi.fn(async () => []),
  sshConnectionUnavailableReason: () => undefined,
}))

vi.mock('./ConnectSSHModal', () => ({ ConnectSSHModal: () => null }))

describe('AgentPlaces SSH and relay twin identity (#7236)', () => {
  let root: ReturnType<typeof createRoot> | undefined

  afterEach(async () => {
    await act(async () => root?.unmount())
    document.body.innerHTML = ''
    unregisterRemoteProject('ssh-proj-1')
    unregisterRemoteProject('relay-twin-1')
    unregisterRemoteProject('hosted-proj-1')
    useConnectedWorkStore.setState({ connections: [], inventory: {}, onlinePlaces: [] })
    teamTabState = { unbound: true }
  })

  it('never offers This Mac for an unbound SSH machine project', async () => {
    useConnectedWorkStore.setState({
      connections: [{ id: 'ssh-box', name: 'devbox', server: '', kind: 'ssh', ssh_state: 'online' }],
      inventory: {},
      onlinePlaces: [],
    })
    registerRemoteProject('ssh-proj-1', 'ssh-box')
    teamTabState = { unbound: true }

    const host = document.createElement('div')
    document.body.appendChild(host)
    root = createRoot(host)
    await act(async () => {
      root!.render(<AgentPlaces tabId="t1" projectId="ssh-proj-1" projectName="Devbox Repo" />)
    })

    expect(host.textContent).not.toContain('This Mac')
    expect(host.querySelector('[data-testid="agent-places"]')).toBeNull()
  })

  it('offers the SSH machine and Online (never This Mac) for a Team-paired SSH project', async () => {
    useConnectedWorkStore.setState({
      connections: [
        { id: 'ssh-box', name: 'devbox', server: '', kind: 'ssh', ssh_state: 'online' },
        { id: 'srv-1', name: 'Example Server', server: 'https://example.com', kind: 'server' },
      ],
      inventory: {},
      onlinePlaces: [],
    })
    registerRemoteProject('ssh-proj-1', 'ssh-box')
    teamTabState = {
      target: { project: 'ssh-proj-1', connection: 'srv-1', sshConnection: 'ssh-box' },
      view: { online_projects: [{ project_id: 'online-1', name: 'Online Team', can_make_agents: true }] },
    }

    const host = document.createElement('div')
    document.body.appendChild(host)
    root = createRoot(host)
    await act(async () => {
      root!.render(<AgentPlaces tabId="t1" projectId="ssh-proj-1" projectName="Devbox Repo" />)
    })

    // Starts on the machine; Online shows only after Change (#7277).
    expect(host.textContent).toContain('Runs on devbox')
    expect(host.textContent).not.toContain('Online')
    await act(async () => { (host.querySelector('[data-testid="agent-places-change"]') as HTMLButtonElement).click() })
    expect(host.textContent).toContain('Online')
    expect(host.textContent).not.toContain('This Mac')
  })

  it('does not treat a server relay twin (location=mac) as a server-hosted project', () => {
    const prevElectron = (window as unknown as { electronAPI?: unknown }).electronAPI
    ;(window as unknown as { electronAPI?: unknown }).electronAPI = { getDesktopConnection: () => 'local' }
    try {
      useConnectedWorkStore.setState({
        connections: [{ id: 'srv-1', name: 'Example Server', server: 'https://example.com', kind: 'server' }],
        inventory: {
          'srv-1': {
            status: 'connected',
            projects: [
              { id: 'relay-twin-1', name: 'Devbox Repo', kind: 'crew', location: 'mac', mac: { device_id: 'dev-1', name: 'devbox', machine_kind: 'linux', online: true } },
              { id: 'hosted-proj-1', name: 'Hosted Project', kind: 'crew', location: 'server' },
            ],
          },
        },
        onlinePlaces: [],
      })
      registerRemoteProject('relay-twin-1', 'srv-1')
      registerRemoteProject('hosted-proj-1', 'srv-1')

      expect(onlineHostServer('relay-twin-1')).toBeUndefined()
      expect(onlineHostServer('hosted-proj-1')?.id).toBe('srv-1')
    } finally {
      ;(window as unknown as { electronAPI?: unknown }).electronAPI = prevElectron
    }
  })
})
