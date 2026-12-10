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

vi.mock('../../products/work/RemoteControlPhoneQr', () => ({
  RemoteControlPhoneQr: ({ reachLink, returnToOverride, directRemote }: { reachLink: string; returnToOverride?: string; directRemote?: boolean }) => (
    <div data-testid="mock-full-mac-qr" data-return-to={returnToOverride} data-direct={String(Boolean(directRemote))}>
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
})
