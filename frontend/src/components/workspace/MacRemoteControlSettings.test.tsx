// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import MacRemoteControlSettings from './MacRemoteControlSettings'
import { MacRemoteControlSidebarButton } from './MacRemoteControlSidebarButton'
import { directRemoteApi, type DirectRemoteStatusResponse } from '../../services/api'
import { startSSHServerSignIn } from '../../services/desktopConnections'
import { openWorkspaceSettings } from '../../utils/workspaceSettingsNavigation'

vi.mock('../../utils/workspaceSettingsNavigation', () => ({
  openWorkspaceSettings: vi.fn(),
}))

vi.mock('../../services/desktopConnections', () => ({
  startSSHServerSignIn: vi.fn(),
}))

vi.mock('../../products/productSurfaceConfig', () => ({
  isLocalDeployment: () => true,
}))

const mockConnectionsState: {
  connections: Array<{ id: string; name: string; server: string; kind?: string; ssh_state?: string }>
  inventory: Record<string, { projects: Array<{ id: string; name: string; kind: string }>; status: string }>
} = {
  connections: [],
  inventory: {},
}

vi.mock('../../stores/useConnectedWorkStore', () => ({
  useConnectedWorkStore: <T,>(selector: (state: typeof mockConnectionsState) => T) => selector(mockConnectionsState),
}))

vi.mock('../../products/work/RemoteControlPhoneQr', () => ({
  RemoteControlPhoneQr: ({
    reachLink,
    returnToOverride,
    directRemote,
    desktopConnectionId,
  }: {
    reachLink: string
    returnToOverride?: string
    directRemote?: boolean
    desktopConnectionId?: string
  }) => (
    <div
      data-testid="mock-full-mac-qr"
      data-return-to={returnToOverride}
      data-direct={String(Boolean(directRemote))}
      data-connection-id={desktopConnectionId || ''}
    >
      {reachLink}
    </div>
  ),
}))

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

const baseStatus: DirectRemoteStatusResponse = {
  status: 'off',
  method: 'instant',
  mac_name: 'MacBook Pro',
  helper_installed: true,
  tailscale_available: false,
  has_domain_token: false,
  devices: [],
  allowed_projects: [],
  scope: 'all',
  server_relay_enabled: false,
}

describe('Mac-level Remote Control (#6929, #7423)', () => {
  beforeEach(() => {
    vi.restoreAllMocks()
    window.localStorage.clear()
    mockConnectionsState.connections = []
    mockConnectionsState.inventory = {}
    vi.mocked(openWorkspaceSettings).mockClear()
    vi.mocked(startSSHServerSignIn).mockReset()
  })

  afterEach(() => {
    document.body.innerHTML = ''
  })

  it('shows Mac-level all-projects + SSH coverage in Settings with no Selected projects only or opt-out toggles (#7423)', async () => {
    vi.spyOn(directRemoteApi, 'getStatus').mockResolvedValue({
      ...baseStatus,
      status: 'on',
      url: 'https://amber-cedar.trycloudflare.com',
      host: 'amber-cedar.trycloudflare.com',
      scope: 'all',
      places: [
        { id: 'local', name: 'MacBook Pro', kind: 'local', online: true, project_count: 5 },
        { id: 'ssh-1', name: 'build-box-linux', kind: 'ssh', online: true, project_count: 6 },
        { id: 'ssh-2', name: 'ml-gpu-node', kind: 'ssh', online: false, project_count: 3 },
      ],
    })

    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => root.render(<MacRemoteControlSettings />))

      expect(host.textContent).toContain('Online · MacBook Pro')
      expect(host.textContent).toContain('2 machines · 14 projects')
      expect(host.textContent).toContain('build-box-linux')
      expect(host.textContent).toContain('ml-gpu-node')
      expect(host.textContent).toContain('Offline')
      // Mac-level only: no Selected projects only option or per-project/machine opt-out switches.
      expect(host.textContent).not.toContain('Selected projects only')
      expect(host.textContent).not.toContain('Projects reachable on phone')
      expect(host.querySelectorAll('[role="switch"]').length).toBe(1)

      const qr = host.querySelector('[data-testid="mock-full-mac-qr"]')
      expect(qr?.getAttribute('data-return-to')).toBe('/')
      expect(qr?.getAttribute('data-direct')).toBe('true')
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('renders a compact inline QR icon button with status dot, opens the quick QR popover, and links to Settings', async () => {
    vi.spyOn(directRemoteApi, 'getStatus').mockResolvedValue({
      ...baseStatus,
      status: 'on',
      url: 'https://amber-cedar.trycloudflare.com',
      host: 'amber-cedar.trycloudflare.com',
      scope: 'all',
      places: [
        { id: 'local', name: 'MacBook Pro', kind: 'local', online: true, project_count: 4 },
        { id: 'ssh-1', name: 'build-box-linux', kind: 'ssh', online: true, project_count: 3 },
      ],
      devices: [
        { id: 'd1', name: 'iPhone · Safari', method: 'instant', signed_in_at: new Date().toISOString(), seen_at: new Date().toISOString() },
      ],
    })

    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => root.render(<MacRemoteControlSidebarButton />))

      const btn = host.querySelector<HTMLButtonElement>('[data-testid="sidebar-remote-control-button"]')
      expect(btn).not.toBeNull()
      expect(btn?.getAttribute('aria-label')).toContain('Remote Control · On')
      expect(btn?.querySelector('[data-remote-status="on"]')).not.toBeNull()

      await act(async () => { btn!.click() })
      const popover = host.querySelector('[data-testid="sidebar-remote-control-popover"]')
      expect(popover).not.toBeNull()
      expect(popover?.textContent).toContain('Remote Control · Online')
      expect(popover?.textContent).toContain('1 machine · 7 projects')
      expect(popover?.textContent).toContain('amber-cedar.trycloudflare.com')
      expect(popover?.textContent).toContain('Website and phone')
      expect(popover?.textContent).toContain('Open')
      expect(popover?.textContent).toContain('Hide QR')
      expect(popover?.querySelector('[data-testid="mock-full-mac-qr"]')?.getAttribute('data-return-to')).toBe('/')
      expect(popover?.textContent).toContain('1 signed-in device')

      // Expanding Details shows the read-only places breakdown without any opt-out switches.
      const detailsBtn = Array.from(popover!.querySelectorAll<HTMLButtonElement>('button'))
        .find(el => el.textContent?.trim() === 'Details')!
      expect(detailsBtn).toBeDefined()
      await act(async () => { detailsBtn.click() })
      expect(popover?.querySelector('[data-testid="remote-control-places-list"]')?.textContent).toContain('build-box-linux')
      expect(popover?.querySelectorAll('[role="switch"]').length).toBe(1)

      // Clicking Change opens the link method switcher (Instant / Tailscale / Your own domain).
      const changeBtn = Array.from(popover!.querySelectorAll<HTMLButtonElement>('button'))
        .find(el => el.textContent?.trim() === 'Change')!
      expect(changeBtn).toBeDefined()
      await act(async () => { changeBtn.click() })
      expect(popover?.textContent).toContain('Tailscale (private)')
      expect(popover?.textContent).toContain('Your own domain')

      const settingsLink = Array.from(popover!.querySelectorAll<HTMLButtonElement>('button'))
        .find(el => el.textContent?.includes('Settings →'))!
      await act(async () => { settingsLink.click() })
      expect(openWorkspaceSettings).toHaveBeenCalledWith('connections', 'remote')
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('shows PWA guidance when no Home Screen app is connected and hides it once a PWA device connects (#6962)', async () => {
    vi.spyOn(directRemoteApi, 'getStatus').mockResolvedValue({
      ...baseStatus,
      status: 'on',
      method: 'instant',
      tailscale_available: true,
      url: 'https://amber-cedar.trycloudflare.com',
      host: 'amber-cedar.trycloudflare.com',
      scope: 'all',
      devices: [
        { id: 'd1', name: 'iPhone · Safari', method: 'instant', signed_in_at: new Date().toISOString(), seen_at: new Date().toISOString(), pwa: false },
      ],
    })

    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => root.render(<MacRemoteControlSidebarButton />))
      const btn = host.querySelector<HTMLButtonElement>('[data-testid="sidebar-remote-control-button"]')!
      await act(async () => { btn.click() })
      const instantTip = host.querySelector('[data-testid="direct-remote-pwa-tip"]')
      expect(instantTip?.getAttribute('data-variant')).toBe('instant')
      expect(instantTip?.textContent).toContain('Want the phone Home Screen app?')
      expect(instantTip?.textContent).toContain('Use Tailscale')
    } finally {
      await act(async () => root.unmount())
    }

    vi.spyOn(directRemoteApi, 'getStatus').mockResolvedValue({
      ...baseStatus,
      status: 'on',
      method: 'tailscale',
      url: 'https://studio-mac.tail8a4f.ts.net',
      host: 'studio-mac.tail8a4f.ts.net',
      scope: 'all',
      devices: [
        { id: 'd1', name: 'iPhone · Safari', method: 'tailscale', signed_in_at: new Date().toISOString(), seen_at: new Date().toISOString(), pwa: false },
      ],
    })
    const host2 = document.createElement('div')
    document.body.appendChild(host2)
    const root2 = createRoot(host2)
    try {
      await act(async () => root2.render(<MacRemoteControlSettings />))
      const fixedTip = host2.querySelector('[data-testid="direct-remote-pwa-tip"]')
      expect(fixedTip?.getAttribute('data-variant')).toBe('fixed')
      expect(fixedTip?.textContent).toContain('Install the Home Screen app on your phone')
      expect(host2.querySelector('[data-testid="device-browser-badge"]')?.textContent).toBe('Browser tab')

      const howBtn = Array.from(fixedTip!.querySelectorAll<HTMLButtonElement>('button'))
        .find(el => el.textContent?.includes('How to install'))!
      await act(async () => { howBtn.click() })
      expect(fixedTip?.textContent).toContain('Add to Home Screen')
    } finally {
      await act(async () => root2.unmount())
    }

    vi.spyOn(directRemoteApi, 'getStatus').mockResolvedValue({
      ...baseStatus,
      status: 'on',
      method: 'tailscale',
      url: 'https://studio-mac.tail8a4f.ts.net',
      host: 'studio-mac.tail8a4f.ts.net',
      scope: 'all',
      devices: [
        { id: 'd-pwa', name: 'iPhone · Safari', method: 'tailscale', signed_in_at: new Date().toISOString(), seen_at: new Date().toISOString(), pwa: true },
      ],
    })
    const host3 = document.createElement('div')
    document.body.appendChild(host3)
    const root3 = createRoot(host3)
    try {
      await act(async () => root3.render(<><MacRemoteControlSettings /><MacRemoteControlSidebarButton /></>))
      expect(host3.querySelector('[data-testid="direct-remote-pwa-tip"]')).toBeNull()
      expect(host3.querySelector('[data-testid="device-pwa-badge"]')?.textContent).toBe('Home Screen app')

      const btn = host3.querySelector<HTMLButtonElement>('[data-testid="sidebar-remote-control-button"]')!
      await act(async () => { btn.click() })
      const popover = host3.querySelector('[data-testid="sidebar-remote-control-popover"]')
      expect(popover?.querySelector('[data-testid="direct-remote-pwa-tip"]')).toBeNull()
      expect(popover?.textContent).toContain('Home Screen app')
    } finally {
      await act(async () => root3.unmount())
    }
  })

  it('defaults to Via server, toggles Mac-level server relay across Mac + SSH machines, and switches servers or to Just this Mac (#7024, #7423)', async () => {
    mockConnectionsState.connections = [
      { id: 'conn-1', name: 'Primary', server: 'https://primary.example.com', kind: 'server' },
      { id: 'conn-2', name: 'Secondary', server: 'https://secondary.example.com', kind: 'server' },
      { id: 'ssh-1', name: 'Build Box', server: '', kind: 'ssh', ssh_state: 'online' },
    ]
    const places = [
      { id: 'local', name: 'MacBook Pro', kind: 'local' as const, online: true, project_count: 5, relayed_count: 5 },
      { id: 'ssh-1', name: 'Build Box', kind: 'ssh' as const, online: true, project_count: 4, relayed_count: 0, server_signed_in: false },
    ]
    vi.spyOn(directRemoteApi, 'getStatus').mockResolvedValue({
      ...baseStatus,
      status: 'on',
      method: 'instant',
      url: 'https://amber-cedar.trycloudflare.com',
      host: 'amber-cedar.trycloudflare.com',
      scope: 'all',
      server_relay_enabled: true,
      server_connection_id: 'conn-1',
      places,
    })
    const setServerRelaySpy = vi.spyOn(directRemoteApi, 'setServerRelay').mockImplementation(async input => ({
      ...baseStatus,
      status: 'on',
      method: 'instant',
      url: 'https://amber-cedar.trycloudflare.com',
      host: 'amber-cedar.trycloudflare.com',
      scope: 'all',
      server_relay_enabled: input.enabled,
      server_connection_id: input.connection_id || 'conn-1',
      places,
    }))
    vi.mocked(startSSHServerSignIn).mockResolvedValue({ state: 'st-1', url: 'https://primary.example.com/sign-in' })
    const openSpy = vi.spyOn(window, 'open').mockImplementation(() => null)

    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => root.render(<><MacRemoteControlSidebarButton /><MacRemoteControlSettings /></>))

      // Popover defaults to Via server (primary.example.com) and shows Mac + SSH summary.
      const btn = host.querySelector<HTMLButtonElement>('[data-testid="sidebar-remote-control-button"]')!
      expect(btn.getAttribute('aria-label')).toContain('primary.example.com')
      await act(async () => { btn.click() })
      const popover = host.querySelector('[data-testid="sidebar-remote-control-popover"]')!
      expect(popover.textContent).toContain('primary.example.com')
      expect(popover.textContent).toContain('1 machine · 9 projects')
      expect(popover.querySelector('[data-testid="direct-remote-pwa-tip"]')).toBeNull()
      const popQr = popover.querySelector('[data-testid="mock-full-mac-qr"]')
      expect(popQr?.getAttribute('data-direct')).toBe('false')
      expect(popQr?.getAttribute('data-connection-id')).toBe('conn-1')
      expect(popQr?.getAttribute('data-return-to')).toBe('/')

      // Switch to second server inside the popover re-syncs Via server relay onto conn-2.
      const changeBtn = Array.from(popover.querySelectorAll<HTMLButtonElement>('button'))
        .find(el => el.textContent?.trim() === 'Change')!
      await act(async () => { changeBtn.click() })
      const secondOpt = Array.from(popover.querySelectorAll<HTMLButtonElement>('[role="radio"]'))
        .find(el => el.textContent?.includes('secondary.example.com'))!
      await act(async () => { secondOpt.click() })
      expect(setServerRelaySpy).toHaveBeenCalledWith({ enabled: true, connection_id: 'conn-2' })
      expect(popover.querySelector('[data-testid="mock-full-mac-qr"]')?.getAttribute('data-connection-id')).toBe('conn-2')

      // Toggling the Via server switch OFF calls setServerRelay({ enabled: false }).
      const popSwitch = popover.querySelector<HTMLButtonElement>('[role="switch"]')!
      await act(async () => { popSwitch.click() })
      expect(setServerRelaySpy).toHaveBeenCalledWith({ enabled: false, connection_id: 'conn-2' })
      expect(popover.textContent).toContain('Turn on Remote Control')

      // Switch to Just this Mac to access the direct tunnel.
      const localBtn = Array.from(popover.querySelectorAll<HTMLButtonElement>('button'))
        .find(el => el.textContent?.includes('Just'))!
      await act(async () => { localBtn.click() })
      expect(popover.querySelector('[data-testid="mock-full-mac-qr"]')?.getAttribute('data-direct')).toBe('true')
      expect(popover.textContent).toContain('amber-cedar.trycloudflare.com')

      // Settings page shows unsigned SSH machine with one-click Sign in button.
      const settings = host.querySelector('[data-testid="mac-remote-control-settings"]')!
      expect(settings.textContent).toContain('Online · primary.example.com')
      const signInBtn = Array.from(settings.querySelectorAll<HTMLButtonElement>('button'))
        .find(el => el.textContent?.trim() === 'Sign in')!
      expect(signInBtn).toBeDefined()
      await act(async () => { signInBtn.click() })
      expect(startSSHServerSignIn).toHaveBeenCalledWith('ssh-1', 'https://primary.example.com')
      expect(openSpy).toHaveBeenCalledWith('https://primary.example.com/sign-in', '_blank', 'noopener,noreferrer')
    } finally {
      await act(async () => root.unmount())
    }
  })
})
