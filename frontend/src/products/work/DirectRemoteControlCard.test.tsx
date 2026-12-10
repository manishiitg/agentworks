// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { DirectRemoteControlCard } from './DirectRemoteControlCard'
import { DIRECT_REMOTE_CHANGED_EVENT } from './useCrewPanel'
import { agentApi, directRemoteApi, getLocalApiBaseUrl, type DirectRemoteStatusResponse } from '../../services/api'

vi.mock('../../components/providers/ProvidersOverview', () => ({
  ConnectServerForm: () => <div data-testid="connect-server-form">Connect Server Form</div>,
}))

vi.mock('./TeamTab', () => ({
  AskButton: () => <button type="button">Ask</button>,
  teamCard: 'space-y-2.5 rounded-xl border border-border px-4 py-3 text-sm',
}))

vi.mock('./RemoteControlPhoneQr', () => ({
  RemoteControlPhoneQr: ({ reachLink, directRemote }: { reachLink: string; directRemote?: boolean }) => (
    <div data-testid="mock-phone-qr" data-direct={String(Boolean(directRemote))}>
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
  tailscale_available: true,
  has_domain_token: false,
  devices: [],
}

function findButtonByText(container: HTMLElement, text: string): HTMLButtonElement {
  const match = Array.from(container.querySelectorAll('button')).find(btn => btn.textContent?.trim() === text)
  if (!match) {
    throw new Error(`Button "${text}" not found in:\n${container.textContent}`)
  }
  return match
}

describe('DirectRemoteControlCard (unified simplified Remote Control)', () => {
  beforeEach(() => {
    vi.restoreAllMocks()
  })

  it('defaults to Via server when a server exists, hides off-state QR controls, and lets user switch to Just this Mac', async () => {
    vi.spyOn(directRemoteApi, 'getStatus').mockResolvedValue(baseStatus)
    const startDirectSpy = vi.spyOn(directRemoteApi, 'start').mockResolvedValue({
      ...baseStatus,
      status: 'on',
      url: 'https://amber-cedar-4821.trycloudflare.com',
      host: 'amber-cedar-4821.trycloudflare.com',
    })
    const onServerTurnOn = vi.fn()

    const host = document.createElement('div')
    const root = createRoot(host)
    try {
      await act(async () => root.render(
        <DirectRemoteControlCard
          projectId="proj-1"
          connections={[{ id: 'srv-1', host: 'agents.example.com' }]}
          onServerTurnOn={onServerTurnOn}
          onServerConnected={vi.fn()}
        />,
      ))

      // Defaults to Via server when a server is signed in.
      const viaServerBtn = findButtonByText(host, 'Via server')
      expect(viaServerBtn.getAttribute('aria-pressed')).toBe('true')
      expect(host.textContent).toContain('agents.example.com')

      // Off-state hides Website and phone / Hide QR clutter; Details is collapsed.
      expect(host.textContent).not.toContain('Website and phone')
      expect(host.textContent).not.toContain('Hide QR')
      const details = host.querySelector('details')
      expect(details).not.toBeNull()
      expect(details?.open).toBe(false)

      // Switch to Just this computer / Mac and turn on Direct Remote Control.
      const localBtn = Array.from(host.querySelectorAll('button')).find(b => b.textContent?.startsWith('Just '))
      expect(localBtn).toBeDefined()
      await act(async () => { localBtn!.click() })
      expect(localBtn?.getAttribute('aria-pressed')).toBe('true')

      const turnOnBtn = findButtonByText(host, 'Turn on Remote Control')
      await act(async () => { turnOnBtn.click() })

      expect(startDirectSpy).toHaveBeenCalledWith({
        method: 'instant',
        domain_url: undefined,
        domain_token: undefined,
        auto_install: true,
        project_id: 'proj-1',
      }, undefined)
      expect(onServerTurnOn).not.toHaveBeenCalled()
      expect(host.textContent).toContain('Online · MacBook Pro')
      const qr = host.querySelector('[data-testid="mock-phone-qr"]')
      expect(qr?.getAttribute('data-direct')).toBe('true')
      expect(qr?.textContent).toContain('https://amber-cedar-4821.trycloudflare.com/projects/proj-1')
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('defaults to Just this computer when no servers are connected and turns on with one click', async () => {
    vi.spyOn(directRemoteApi, 'getStatus').mockResolvedValue(baseStatus)
    const startSpy = vi.spyOn(directRemoteApi, 'start').mockResolvedValue({
      ...baseStatus,
      status: 'on',
      url: 'https://amber-cedar-4821.trycloudflare.com',
      host: 'amber-cedar-4821.trycloudflare.com',
    })

    const host = document.createElement('div')
    const root = createRoot(host)
    try {
      await act(async () => root.render(<DirectRemoteControlCard projectId="proj-1" onServerConnected={vi.fn()} />))
      const localBtn = Array.from(host.querySelectorAll('button')).find(b => b.textContent?.startsWith('Just '))
      expect(localBtn?.getAttribute('aria-pressed')).toBe('true')

      const turnOnBtn = findButtonByText(host, 'Turn on Remote Control')
      await act(async () => { turnOnBtn.click() })
      expect(startSpy).toHaveBeenCalledTimes(1)
      expect(host.querySelector('[data-testid="mock-phone-qr"]')).not.toBeNull()
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('lists signed-in devices in Direct mode and revokes one on Sign out', async () => {
    vi.spyOn(directRemoteApi, 'getStatus').mockResolvedValue({
      ...baseStatus,
      status: 'on',
      url: 'https://amber-cedar-4821.trycloudflare.com',
      host: 'amber-cedar-4821.trycloudflare.com',
      devices: [
        {
          id: 'sess-1',
          name: 'iPhone · Safari',
          method: 'instant',
          signed_in_at: new Date().toISOString(),
          seen_at: new Date().toISOString(),
        },
      ],
    })
    const revokeSpy = vi.spyOn(directRemoteApi, 'revokeDevice').mockResolvedValue({
      ...baseStatus,
      status: 'on',
      url: 'https://amber-cedar-4821.trycloudflare.com',
      host: 'amber-cedar-4821.trycloudflare.com',
      devices: [],
    })

    const host = document.createElement('div')
    const root = createRoot(host)
    try {
      await act(async () => root.render(<DirectRemoteControlCard projectId="proj-1" onServerConnected={vi.fn()} />))
      expect(host.textContent).toContain('iPhone · Safari')
      const signOutBtn = findButtonByText(host, 'Sign out')
      await act(async () => { signOutBtn.click() })

      expect(revokeSpy).toHaveBeenCalledWith('sess-1', undefined)
      expect(host.textContent).not.toContain('iPhone · Safari')
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('hides the connection mode switcher when locked by a Team', async () => {
    vi.spyOn(directRemoteApi, 'getStatus').mockResolvedValue(baseStatus)

    const host = document.createElement('div')
    const root = createRoot(host)
    try {
      await act(async () => root.render(
        <DirectRemoteControlCard
          projectId="proj-1"
          connections={[{ id: 'srv-1', host: 'agents.example.com' }]}
          serverBinding={{ connectionId: 'srv-1', peerServer: 'https://agents.example.com', peerProjectId: 'peer-1', host: 'agents.example.com', name: 'agents.example.com' }}
          serverOnline
          serverLocked="Stays on while the Team is on"
          onServerConnected={vi.fn()}
        />,
      ))
      expect(host.textContent).toContain('Stays on while the Team is on')
      expect(host.querySelector('[aria-label="Connection mode"]')).toBeNull()
      expect(host.querySelector('[data-testid="mock-phone-qr"]')?.getAttribute('data-direct')).toBe('false')
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('shows policy refusal state and offers switching to Via server', async () => {
    vi.spyOn(directRemoteApi, 'getStatus').mockResolvedValue({
      ...baseStatus,
      status: 'refused',
      refusal_reason: 'Direct links are disabled by your workspace policy.',
    })

    const host = document.createElement('div')
    const root = createRoot(host)
    try {
      await act(async () => root.render(<DirectRemoteControlCard projectId="proj-1" onServerConnected={vi.fn()} />))
      expect(host.textContent).toContain('Direct links are disabled by your workspace policy.')
      const viaBtn = findButtonByText(host, 'Use Via server')
      await act(async () => { viaBtn.click() })
      expect(host.querySelector('[data-testid="connect-server-form"]')).not.toBeNull()
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('does not poll status while off, polls every 5s while on, and stops polling once turned off', async () => {
    vi.useFakeTimers()
    const getStatusSpy = vi.spyOn(directRemoteApi, 'getStatus').mockResolvedValue(baseStatus)
    vi.spyOn(directRemoteApi, 'start').mockResolvedValue({
      ...baseStatus,
      status: 'on',
      url: 'https://amber-cedar-4821.trycloudflare.com',
      host: 'amber-cedar-4821.trycloudflare.com',
    })
    vi.spyOn(directRemoteApi, 'stop').mockResolvedValue(baseStatus)

    const host = document.createElement('div')
    const root = createRoot(host)
    try {
      await act(async () => root.render(<DirectRemoteControlCard projectId="proj-1" onServerConnected={vi.fn()} />))
      expect(getStatusSpy).toHaveBeenCalledTimes(1)

      // While status is off, advancing 15s must not poll again.
      await act(async () => { await vi.advanceTimersByTimeAsync(15000) })
      expect(getStatusSpy).toHaveBeenCalledTimes(1)

      // Turn on Direct Remote Control -> polling starts (every 5s).
      getStatusSpy.mockResolvedValue({
        ...baseStatus,
        status: 'on',
        url: 'https://amber-cedar-4821.trycloudflare.com',
        host: 'amber-cedar-4821.trycloudflare.com',
      })
      const turnOnBtn = findButtonByText(host, 'Turn on Remote Control')
      const changedEvents: Event[] = []
      const onChanged = (event: Event) => { changedEvents.push(event) }
      window.addEventListener(DIRECT_REMOTE_CHANGED_EVENT, onChanged)
      try {
        await act(async () => { turnOnBtn.click() })
        expect(changedEvents.length).toBe(1)

        await act(async () => { await vi.advanceTimersByTimeAsync(10000) })
        expect(getStatusSpy).toHaveBeenCalledTimes(3)

        // Turn off via the switch -> polling stops immediately and notifies panel.
        const toggle = host.querySelector('button[role="switch"]') as HTMLButtonElement | null
        expect(toggle).not.toBeNull()
        await act(async () => { toggle!.click() })
        expect(changedEvents.length).toBe(2)

        const callsAfterStop = getStatusSpy.mock.calls.length
        await act(async () => { await vi.advanceTimersByTimeAsync(15000) })
        expect(getStatusSpy).toHaveBeenCalledTimes(callsAfterStop)
      } finally {
        window.removeEventListener(DIRECT_REMOTE_CHANGED_EVENT, onChanged)
      }
    } finally {
      await act(async () => root.unmount())
      vi.useRealTimers()
    }
  })

  it('shows Connecting… without a QR code while waiting for tunnel readiness, then shows error on timeout', async () => {
    vi.spyOn(directRemoteApi, 'getStatus').mockResolvedValue(baseStatus)
    let resolveStart!: (value: DirectRemoteStatusResponse) => void
    vi.spyOn(directRemoteApi, 'start').mockImplementation(
      () => new Promise<DirectRemoteStatusResponse>(resolve => { resolveStart = resolve }),
    )

    const host = document.createElement('div')
    const root = createRoot(host)
    try {
      await act(async () => root.render(<DirectRemoteControlCard projectId="proj-1" onServerConnected={vi.fn()} />))
      const turnOnBtn = findButtonByText(host, 'Turn on Remote Control')
      await act(async () => { turnOnBtn.click() })

      expect(host.textContent).toContain('Connecting…')
      expect(host.textContent).not.toContain('Online ·')
      expect(host.querySelector('[data-testid="mock-phone-qr"]')).toBeNull()

      await act(async () => {
        resolveStart({
          ...baseStatus,
          status: 'error',
          error: "Cloudflare link didn't finish DNS setup in time. Try again, or use Tailscale or Your own domain.",
        })
      })

      expect(host.textContent).toContain("Cloudflare link didn't finish DNS setup in time.")
      expect(host.querySelector('[data-testid="mock-phone-qr"]')).toBeNull()
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('hides Just this Mac and keeps a server-bound project on server mode even when the machine-wide Direct Remote tunnel is on (#6424, #6496)', async () => {
    vi.spyOn(directRemoteApi, 'getStatus').mockResolvedValue({
      ...baseStatus,
      status: 'on',
      url: 'https://other-project-tunnel.trycloudflare.com',
      host: 'other-project-tunnel.trycloudflare.com',
    })

    const host = document.createElement('div')
    const root = createRoot(host)
    try {
      await act(async () => root.render(
        <DirectRemoteControlCard
          projectId="proj-server"
          connections={[{ id: 'srv-1', host: 'agents.example.com' }]}
          serverBinding={{
            connectionId: 'srv-1',
            peerServer: 'https://agents.example.com',
            peerProjectId: 'peer-proj-1',
            host: 'agents.example.com',
            name: 'Server',
          }}
          serverOnline
          onServerConnected={vi.fn()}
        />,
      ))

      expect(host.querySelector('[aria-label="Connection mode"]')).toBeNull()
      expect(host.textContent).not.toContain('Just this')
      const qr = host.querySelector('[data-testid="mock-phone-qr"]')
      expect(qr?.getAttribute('data-direct')).toBe('false')
      expect(qr?.textContent).toContain('https://agents.example.com/projects/peer-proj-1')
      expect(qr?.textContent).not.toContain('other-project-tunnel.trycloudflare.com')
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('respects explicit empty apiBaseUrl from tunnel runtime-config even in DEV mode', () => {
    const win = window as Window & { __APP_RUNTIME_CONFIG__?: { apiBaseUrl?: string } }
    const prev = win.__APP_RUNTIME_CONFIG__
    try {
      win.__APP_RUNTIME_CONFIG__ = { apiBaseUrl: '' }
      expect(getLocalApiBaseUrl()).toBe('')
    } finally {
      win.__APP_RUNTIME_CONFIG__ = prev
    }
  })

  it('scopes Direct Remote Control to selected projects, manages checklist, and stops only removed projects (#6897)', async () => {
    vi.spyOn(agentApi, 'listOwnSharedProjects').mockResolvedValue({
      projects: [
        { id: 'proj-1', title: 'Invoice Helper', workspace_path: 'Crew/invoice-helper', files_path: 'Crew/invoice-helper/_files' },
        { id: 'proj-2', title: 'Quarterly Taxes', workspace_path: 'Crew/quarterly-taxes', files_path: 'Crew/quarterly-taxes/_files' },
      ],
    })
    vi.spyOn(directRemoteApi, 'getStatus').mockResolvedValue({
      ...baseStatus,
      status: 'on',
      url: 'https://amber-cedar-4821.trycloudflare.com',
      host: 'amber-cedar-4821.trycloudflare.com',
      scope: 'selected',
      allowed_projects: ['proj-2'],
    })
    const setProjectsSpy = vi.spyOn(directRemoteApi, 'setProjects').mockImplementation(async input => {
      if (input.add_project_id === 'proj-1') {
        return {
          ...baseStatus,
          status: 'on',
          url: 'https://amber-cedar-4821.trycloudflare.com',
          host: 'amber-cedar-4821.trycloudflare.com',
          scope: 'selected',
          allowed_projects: ['proj-1', 'proj-2'],
        }
      }
      return {
        ...baseStatus,
        status: 'on',
        url: 'https://amber-cedar-4821.trycloudflare.com',
        host: 'amber-cedar-4821.trycloudflare.com',
        scope: 'selected',
        allowed_projects: ['proj-2'],
      }
    })
    const stopAllSpy = vi.spyOn(directRemoteApi, 'stop').mockResolvedValue({
      ...baseStatus,
      status: 'off',
      allowed_projects: [],
    })

    const host = document.createElement('div')
    const root = createRoot(host)
    try {
      await act(async () => root.render(
        <DirectRemoteControlCard projectId="proj-1" onServerConnected={vi.fn()} />,
      ))

      // Tunnel is running for proj-2 only: proj-1 shows Off for this project and hides QR.
      expect(host.textContent).toContain('Off for this project')
      expect(host.textContent).toContain('1 of 2 projects')
      expect(host.querySelector('[data-testid="mock-phone-qr"]')).toBeNull()
      const toggle = host.querySelector('[role="switch"]') as HTMLButtonElement
      expect(toggle.getAttribute('aria-checked')).toBe('false')

      // Include proj-1 without restarting the tunnel.
      const includeBtn = findButtonByText(host, 'Include Invoice Helper on phone')
      await act(async () => { includeBtn.click() })
      expect(setProjectsSpy).toHaveBeenCalledWith({ add_project_id: 'proj-1' }, undefined)
      expect(host.textContent).toContain('Online · MacBook Pro')
      expect(host.textContent).toContain('2 of 2 projects')
      expect(host.querySelector('[data-testid="mock-phone-qr"]')).not.toBeNull()

      // Expand Manage checklist and click Stop all (shown when 2+ projects are enabled).
      const manageBtn = findButtonByText(host, 'Manage')
      await act(async () => { manageBtn.click() })
      expect(host.textContent).toContain('Projects reachable on phone')
      expect(host.textContent).toContain('This project')
      const stopAllBtn = findButtonByText(host, 'Stop all')
      await act(async () => { stopAllBtn.click() })
      expect(stopAllSpy).toHaveBeenCalledWith(undefined, true)
    } finally {
      await act(async () => root.unmount())
    }
  })
})
