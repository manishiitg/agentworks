// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import MacRemoteControlSettings from './MacRemoteControlSettings'
import { MacRemoteControlSidebarButton } from './MacRemoteControlSidebarButton'
import { agentApi, directRemoteApi, type DirectRemoteStatusResponse } from '../../services/api'
import { openWorkspaceSettings } from '../../utils/workspaceSettingsNavigation'

vi.mock('../../utils/workspaceSettingsNavigation', () => ({
  openWorkspaceSettings: vi.fn(),
}))

vi.mock('../../products/productSurfaceConfig', () => ({
  isLocalDeployment: () => true,
}))

const mockConnectionsState: { connections: Array<{ id: string; name: string; server: string; kind?: string }> } = {
  connections: [],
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
  allowed_projects: ['proj-1'],
  scope: 'selected',
}

describe('Full Mac app Remote Control (#6929)', () => {
  beforeEach(() => {
    vi.restoreAllMocks()
    window.localStorage.clear()
    mockConnectionsState.connections = []
    vi.mocked(openWorkspaceSettings).mockClear()
    vi.spyOn(agentApi, 'listOwnSharedProjects').mockResolvedValue({
      projects: [
        { id: 'proj-1', title: 'Invoice Helper', workspace_path: 'Crew/invoice-helper', files_path: 'Crew/invoice-helper/_files' },
        { id: 'proj-2', title: 'Quarterly Taxes', workspace_path: 'Crew/quarterly-taxes', files_path: 'Crew/quarterly-taxes/_files' },
      ],
    })
  })

  afterEach(() => {
    document.body.innerHTML = ''
  })

  it('defaults to Full Mac app (all projects) and switches to Selected projects only in Settings', async () => {
    vi.spyOn(directRemoteApi, 'getStatus').mockResolvedValue({
      ...baseStatus,
      status: 'on',
      url: 'https://amber-cedar.trycloudflare.com',
      host: 'amber-cedar.trycloudflare.com',
      scope: undefined,
      allowed_projects: [],
    })
    const setProjectsSpy = vi.spyOn(directRemoteApi, 'setProjects').mockResolvedValue({
      ...baseStatus,
      status: 'on',
      url: 'https://amber-cedar.trycloudflare.com',
      host: 'amber-cedar.trycloudflare.com',
      scope: 'selected',
      allowed_projects: ['proj-1'],
    })

    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => root.render(<MacRemoteControlSettings />))

      expect(host.textContent).toContain('Online · MacBook Pro')
      expect(host.textContent).not.toContain('Projects reachable on phone')
      const qr = host.querySelector('[data-testid="mock-full-mac-qr"]')
      expect(qr?.getAttribute('data-return-to')).toBe('/')
      expect(qr?.getAttribute('data-direct')).toBe('true')

      const selectedRadio = Array.from(host.querySelectorAll<HTMLButtonElement>('[role="radio"]'))
        .find(el => el.textContent?.includes('Selected projects only'))!
      expect(selectedRadio).toBeDefined()
      await act(async () => { selectedRadio.click() })

      expect(setProjectsSpy).toHaveBeenCalledWith({ scope: 'selected' })
      expect(host.textContent).toContain('Projects reachable on phone')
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
      scope: undefined,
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
      expect(btn?.getAttribute('aria-label')).toContain('Full')
      expect(btn?.querySelector('[data-remote-status="on"]')).not.toBeNull()

      await act(async () => { btn!.click() })
      const popover = host.querySelector('[data-testid="sidebar-remote-control-popover"]')
      expect(popover).not.toBeNull()
      expect(popover?.textContent).toContain('Remote Control · Online')
      expect(popover?.textContent).toContain('amber-cedar.trycloudflare.com')
      expect(popover?.textContent).toContain('Website and phone')
      expect(popover?.textContent).toContain('Open')
      expect(popover?.textContent).toContain('Hide QR')
      expect(popover?.querySelector('[data-testid="mock-full-mac-qr"]')?.getAttribute('data-return-to')).toBe('/')
      expect(popover?.textContent).toContain('1 signed-in device')

      // Clicking Change opens the link method switcher (Instant / Tailscale / Your own domain).
      const changeBtn = Array.from(popover!.querySelectorAll<HTMLButtonElement>('button'))
        .find(el => el.textContent?.trim() === 'Change')!
      expect(changeBtn).toBeDefined()
      await act(async () => { changeBtn.click() })
      expect(popover?.textContent).toContain('Tailscale (private)')
      expect(popover?.textContent).toContain('Your own domain')

      const settingsLink = Array.from(popover!.querySelectorAll<HTMLButtonElement>('button'))
        .find(el => el.textContent?.includes('Change scope or devices'))!
      await act(async () => { settingsLink.click() })
      expect(openWorkspaceSettings).toHaveBeenCalledWith('connections', 'remote')
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('shows PWA guidance when no Home Screen app is connected and hides it once a PWA device connects (#6962)', async () => {
    // 1. Instant link with browser-only device shows the amber Instant-link PWA tip.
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

    // 2. Tailscale with browser-only device shows fixed-link tip with expandable steps + Browser tab badge in Settings.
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

    // 3. Once any device reports pwa: true, tip disappears and Home Screen app badge shows in Settings & popover footer.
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

  it('defaults to Via server when signed into a server network and lets users switch servers or to Just this Mac (#7024)', async () => {
    mockConnectionsState.connections = [
      { id: 'conn-1', name: 'Primary', server: 'https://primary.example.com', kind: 'server' },
      { id: 'conn-2', name: 'Secondary', server: 'https://secondary.example.com', kind: 'server' },
      { id: 'ssh-1', name: 'Build Box', server: '', kind: 'ssh' },
    ]
    vi.spyOn(directRemoteApi, 'getStatus').mockResolvedValue({
      ...baseStatus,
      status: 'on',
      method: 'instant',
      url: 'https://amber-cedar.trycloudflare.com',
      host: 'amber-cedar.trycloudflare.com',
      scope: 'all',
    })

    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => root.render(<><MacRemoteControlSidebarButton /><MacRemoteControlSettings /></>))

      // Popover defaults to Via server (primary.example.com), not the Cloudflare quick tunnel.
      const btn = host.querySelector<HTMLButtonElement>('[data-testid="sidebar-remote-control-button"]')!
      expect(btn.getAttribute('aria-label')).toContain('primary.example.com')
      await act(async () => { btn.click() })
      const popover = host.querySelector('[data-testid="sidebar-remote-control-popover"]')!
      expect(popover.textContent).toContain('primary.example.com')
      expect(popover.querySelector('[data-testid="direct-remote-pwa-tip"]')).toBeNull()
      const popQr = popover.querySelector('[data-testid="mock-full-mac-qr"]')
      expect(popQr?.getAttribute('data-direct')).toBe('false')
      expect(popQr?.getAttribute('data-connection-id')).toBe('conn-1')
      expect(popQr?.getAttribute('data-return-to')).toBe('/')

      // Switch to second server inside the popover.
      const changeBtn = Array.from(popover.querySelectorAll<HTMLButtonElement>('button'))
        .find(el => el.textContent?.trim() === 'Change')!
      await act(async () => { changeBtn.click() })
      const secondOpt = Array.from(popover.querySelectorAll<HTMLButtonElement>('[role="radio"]'))
        .find(el => el.textContent?.includes('secondary.example.com'))!
      await act(async () => { secondOpt.click() })
      expect(popover.querySelector('[data-testid="mock-full-mac-qr"]')?.getAttribute('data-connection-id')).toBe('conn-2')

      // Switch to Just this Mac to access the direct tunnel.
      const localBtn = Array.from(popover.querySelectorAll<HTMLButtonElement>('button'))
        .find(el => el.textContent?.includes('Just'))!
      await act(async () => { localBtn.click() })
      expect(popover.querySelector('[data-testid="mock-full-mac-qr"]')?.getAttribute('data-direct')).toBe('true')
      expect(popover.textContent).toContain('amber-cedar.trycloudflare.com')

      // Settings page also defaulted to Via server (primary.example.com).
      const settings = host.querySelector('[data-testid="mac-remote-control-settings"]')!
      expect(settings.textContent).toContain('Online · primary.example.com')
      expect(settings.querySelector('[data-testid="mock-full-mac-qr"]')?.getAttribute('data-connection-id')).toBe('conn-1')
    } finally {
      await act(async () => root.unmount())
    }
  })
})
