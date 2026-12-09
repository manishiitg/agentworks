// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import { Globe } from 'lucide-react'
import api from '../../services/api'
import { CrewOnlineRow } from './CrewOnlineRow'
import { YourComputerPanel } from './YourComputerPanel'
import { openCrewAccess } from './MacSharedAgents'
import { crewProjectMenuItems } from './crewProjectMenu'
import { registerRemoteProject, unregisterRemoteProject } from '../../utils/remoteSessions'
import { desktopLabels } from '../../utils/desktopPlatform'
import type { ProductPanel } from '../productPanels'
import type { WorkWorkspaceView } from './WorkWorkspacePane'

vi.mock('../../services/api', () => ({ default: { get: vi.fn() }, getAuthToken: () => '', getDesktopApiBaseUrl: () => '', getLocalApiBaseUrl: () => '', onAuthTokenChange: () => () => {} }))
vi.mock('../../services/desktopConnections', () => ({ desktopRequest: vi.fn() }))
vi.mock('../../stores/useChatStore', () => ({ useChatStore: { getState: () => ({ chatTabs: {} }) } }))
vi.mock('../../utils/sessionRestore', () => ({ hydrateTabEvents: vi.fn() }))
vi.mock('../../utils/activateTab', () => ({ activateTab: vi.fn() }))
vi.mock('../../stores/useConnectedWorkStore', () => ({ hasDesktopConnections: () => false, useConnectedWorkStore: (select: (state: unknown) => unknown) => select({ connections: [] }) }))
vi.mock('../../utils/desktopConnection', () => ({ getRawActiveWorkspaceId: () => 'local' }))
vi.mock('./codeLocalFiles', () => ({ useLocalFileDevices: () => ({ devices: [] }) }))
vi.mock('./CodeFilesPanel', () => ({ CodeLocalFilesSettings: () => null }))
vi.mock('../../components/providers/ProvidersOverview', () => ({ ConnectServerForm: () => null }))
vi.mock('./TeamTab', () => ({ AskButton: () => null, teamCard: '' }))
vi.mock('./ShareCrew', () => ({ ShareCrew: () => null }))
vi.mock('./teamApi', () => ({ useTeamTab: () => ({}) }))
vi.mock('./CrewDashboardsTab', () => ({ CrewDashboardsTab: ({ projectId }: { projectId: string }) => <p>Artifacts for {projectId}</p> }))
vi.mock('./RemoteControlPhoneQr', () => ({ RemoteControlPhoneQr: ({ targetProjectId }: { targetProjectId: string }) => <div data-testid="rc-phone-qr">QR for {targetProjectId}</div> }))
Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

// Owner screenshot regression: Artifacts is a sibling destination, not an
// Online tab. Old target events and saved tab choices must still reach it.
it('opens old Artifacts links as a standalone page and leaves only Online tabs', async () => {
  vi.mocked(api.get).mockResolvedValue({ data: {
    access_here: 'server', access_tabs: [
      { id: 'mac', label: 'Remote Control', group: 'online' },
      { id: 'dashboards', label: 'Artifacts', group: 'online' },
    ],
  } } as never)
  localStorage.setItem('agentworks:crew-access-tab:artifacts-test', 'dashboards')
  const host = document.createElement('div'), root = createRoot(host)
  const fullScreenCalls: boolean[] = []
  try {
    await act(async () => root.render(<YourComputerPanel projectId="artifacts-test" onFullScreen={full => fullScreenCalls.push(full)} />))
    expect(host.querySelector('[aria-label="Artifacts page"]')?.textContent).toContain('Artifacts for artifacts-test')
    expect(host.querySelector('[role="tablist"]')).toBeNull()
    // Artifacts stay in the side pane next to the chat (owner, 8 Dec).
    expect(fullScreenCalls.at(-1)).not.toBe(true)
    await act(async () => openCrewAccess('artifacts-test', '', 'mac'))
    expect(host.querySelector('[role="tablist"]')).toBeNull()
    expect(host.querySelector(`section[aria-label="${desktopLabels().ThisComputer}"]`)).not.toBeNull()
    // #5764: QR opens directly when Remote Control is on, and Hide QR collapses it.
    expect(host.querySelector('[data-testid="rc-phone-qr"]')?.textContent).toContain('QR for artifacts-test')
    const toggleQr = [...host.querySelectorAll('button')].find(btn => btn.textContent === 'Hide QR')
    expect(toggleQr).toBeDefined()
    await act(async () => toggleQr!.click())
    expect(host.querySelector('[data-testid="rc-phone-qr"]')).toBeNull()
    expect(fullScreenCalls.at(-1)).toBe(false)
    await act(async () => openCrewAccess('artifacts-test', '', 'dashboards'))
    expect(host.querySelector('[aria-label="Artifacts page"]')).not.toBeNull()
    expect(fullScreenCalls.at(-1)).toBe(false)
    await act(async () => openCrewAccess('artifacts-test', '', 'artifacts'))
    expect(host.querySelector('[aria-label="Artifacts page"]')).not.toBeNull()
    const panels: ProductPanel<WorkWorkspaceView>[] = [{ id: 'mcp', label: 'Connections', icon: Globe }]
    const items = crewProjectMenuItems({ panels })
    expect(items.filter(item => item.group === 'Share').map(item => item.id)).toEqual(['mcp:team', 'mcp:artifacts'])
    expect(items.find(item => item.id === 'mcp:slack-bot')?.group).toBe('Integrations')
    expect(items.find(item => item.id === 'mcp:message-agents')).toBeUndefined()
    // Chat history is omitted from the Crew Project Menu (#6492).
    expect(crewProjectMenuItems({ panels: [...panels, { id: 'history', label: 'Chat history', icon: Globe }] }).find(item => item.id === 'history')).toBeUndefined()
  } finally {
    await act(async () => root.unmount())
    localStorage.removeItem('agentworks:crew-access-tab:artifacts-test')
  }
})

it('local mode: no Slack bot, keeps My Slack account and Remote Control', () => {
  const runtimeWindow = window as Window & { __APP_RUNTIME_CONFIG__?: { deploymentMode?: string } }
  const previous = runtimeWindow.__APP_RUNTIME_CONFIG__
  runtimeWindow.__APP_RUNTIME_CONFIG__ = { deploymentMode: 'local' }
  try {
    const panels: ProductPanel<WorkWorkspaceView>[] = [{ id: 'mcp', label: 'Connections', icon: Globe }]
    const items = crewProjectMenuItems({ panels })
    expect(items.find(item => item.id === 'mcp:slack-bot')).toBeUndefined()
    // Remote Control (reach a Mac project from your phone) shows only on the Mac; server projects are always on the web.
    expect(items.find(item => item.id === 'mcp:online')?.group).toBe('Share')
    // AgentBridge has no row any more (#4510): each agent's menu says how other agents message it.
    expect(items.find(item => item.id === 'mcp:agentbridge')).toBeUndefined()
    expect(items.find(item => item.id === 'mcp:slack-account')?.group).toBe('Integrations')
    // A server project opened in the Mac app is always on the web: neither row (owner screenshot, 27 Nov).
    registerRemoteProject('server-project', 'srv')
    const server = crewProjectMenuItems({ panels, projectId: 'server-project' })
    expect(server.find(item => item.id === 'mcp:online')).toBeUndefined()
    // #6730: an online chat's right pane hides Mac-only items (Folders on this Mac, Computer use).
    const onlinePane = crewProjectMenuItems({ panels, projectId: 'server-project', hideMacOnly: true })
    expect(onlinePane.find(item => item.id === 'mcp:mac-folders')).toBeUndefined()
    expect(onlinePane.find(item => item.id === 'mcp:computer-use')).toBeUndefined()
    // An SSH machine project shows Remote Control so the user can turn on Direct Remote Control on the SSH machine (#6369).
    const ssh = crewProjectMenuItems({ panels, projectId: 'server-project', isSSHProject: true })
    expect(ssh.find(item => item.id === 'mcp:online')?.group).toBe('Share')
    unregisterRemoteProject('server-project')
  } finally {
    runtimeWindow.__APP_RUNTIME_CONFIG__ = previous
  }
})

// Owner screenshot regression: never render both an Online group header and
// a nested Mac online destination. The one row keeps status and its dot.
it('shows one Remote Control destination with on and off status', async () => {
  const host = document.createElement('div'), root = createRoot(host), onOpen = vi.fn()
  try {
    await act(async () => root.render(<CrewOnlineRow state="mac" onOpen={onOpen} />))
    expect(host.querySelectorAll('button')).toHaveLength(1)
    expect(host.textContent).toBe('Remote ControlOn')
    expect(host.querySelector('.bg-emerald-500')).not.toBeNull()
    await act(async () => host.querySelector('button')!.click())
    expect(onOpen).toHaveBeenCalledOnce()
    await act(async () => root.render(<CrewOnlineRow state="offline" onOpen={onOpen} />))
    expect(host.textContent).toBe('Remote ControlOff')
    expect(host.querySelector('.bg-muted-foreground')).not.toBeNull()
  } finally { await act(async () => root.unmount()) }
})
