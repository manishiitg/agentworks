// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { DirectRemoteControlCard } from './DirectRemoteControlCard'
import { directRemoteApi, type DirectRemoteStatusResponse } from '../../services/api'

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

describe('DirectRemoteControlCard', () => {
  beforeEach(() => {
    vi.restoreAllMocks()
  })

  it('turns on Direct Remote Control with one click and opens Phone QR', async () => {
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
      const turnOnBtn = findButtonByText(host, 'Turn on Remote Control')
      await act(async () => { turnOnBtn.click() })

      expect(startSpy).toHaveBeenCalledWith({
        method: 'instant',
        domain_url: undefined,
        domain_token: undefined,
        auto_install: true,
      })
      expect(host.textContent).toContain('Online · MacBook Pro')
      const qr = host.querySelector('[data-testid="mock-phone-qr"]')
      expect(qr?.getAttribute('data-direct')).toBe('true')
      expect(qr?.textContent).toContain('https://amber-cedar-4821.trycloudflare.com/projects/proj-1')
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('lists signed-in devices and revokes one on Sign out', async () => {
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

      expect(revokeSpy).toHaveBeenCalledWith('sess-1')
      expect(host.textContent).not.toContain('iPhone · Safari')
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('shows Managed refusal state and expands server sign-in form', async () => {
    vi.spyOn(directRemoteApi, 'getStatus').mockResolvedValue({
      ...baseStatus,
      status: 'refused',
      refusal_reason: 'Direct links are disabled by your workspace policy.',
    })

    const host = document.createElement('div')
    const root = createRoot(host)
    try {
      await act(async () => root.render(<DirectRemoteControlCard projectId="proj-1" onServerConnected={vi.fn()} />))
      expect(host.textContent).toContain('Managed')
      expect(host.textContent).toContain('Direct links are disabled by your workspace policy.')
      const serverBtn = findButtonByText(host, 'Sign in to a server')
      await act(async () => { serverBtn.click() })
      expect(host.querySelector('[data-testid="connect-server-form"]')).not.toBeNull()
    } finally {
      await act(async () => root.unmount())
    }
  })
})
