// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

const mocks = vi.hoisted(() => ({
  getStatus: vi.fn(),
  start: vi.fn(),
  stop: vi.fn(),
  createQRCode: vi.fn(),
  getQRCodeStatus: vi.fn(),
  revokeQRCode: vi.fn(),
  revokeDevice: vi.fn(),
  revokeAllDevices: vi.fn(),
}))

vi.mock('../../services/api', async importOriginal => ({
  ...(await importOriginal<typeof import('../../services/api')>()),
  directRemoteApi: {
    getStatus: (...args: unknown[]) => mocks.getStatus(...args),
    start: (...args: unknown[]) => mocks.start(...args),
    stop: (...args: unknown[]) => mocks.stop(...args),
    createQRCode: (...args: unknown[]) => mocks.createQRCode(...args),
    getQRCodeStatus: (...args: unknown[]) => mocks.getQRCodeStatus(...args),
    revokeQRCode: (...args: unknown[]) => mocks.revokeQRCode(...args),
    revokeDevice: (...args: unknown[]) => mocks.revokeDevice(...args),
    revokeAllDevices: (...args: unknown[]) => mocks.revokeAllDevices(...args),
  },
  authApi: {
    createPhoneLoginCode: vi.fn(),
    getPhoneLoginCodeStatus: vi.fn(),
    revokePhoneLoginCode: vi.fn(),
  },
}))

vi.mock('./TeamTab', () => ({
  AskButton: () => null,
  teamCard: 'team-card',
}))

vi.mock('qrcode', () => ({
  default: { toDataURL: vi.fn().mockResolvedValue('data:image/png;base64,abc') },
  toDataURL: vi.fn().mockResolvedValue('data:image/png;base64,abc'),
}))

import { DirectRemoteControlCard } from './DirectRemoteControlCard'

const flush = async () => {
  await act(async () => { await Promise.resolve(); await Promise.resolve() })
}

let root: ReturnType<typeof createRoot> | undefined
afterEach(async () => {
  await act(async () => root?.unmount())
  root = undefined
  document.body.innerHTML = ''
})

beforeEach(() => {
  vi.clearAllMocks()
  mocks.getStatus.mockResolvedValue({
    status: 'off',
    method: 'instant',
    mac_name: 'devbox',
    helper_installed: true,
    tailscale_available: false,
    has_domain_token: false,
    devices: [],
  })
  mocks.start.mockResolvedValue({
    status: 'on',
    method: 'instant',
    url: 'https://demo-tunnel.trycloudflare.com',
    host: 'demo-tunnel.trycloudflare.com',
    mac_name: 'devbox',
    helper_installed: true,
    tailscale_available: false,
    has_domain_token: false,
    devices: [],
  })
  mocks.stop.mockResolvedValue({
    status: 'off',
    method: 'instant',
    mac_name: 'devbox',
    helper_installed: true,
    tailscale_available: false,
    has_domain_token: false,
    devices: [],
  })
  mocks.createQRCode.mockResolvedValue({
    code_id: 'qr-1',
    login_url: 'https://demo-tunnel.trycloudflare.com/auth/phone#code=abcdef0123456789',
    expires_at: new Date(Date.now() + 120_000).toISOString(),
    ttl_seconds: 120,
  })
  mocks.revokeQRCode.mockResolvedValue(undefined)
})

describe('DirectRemoteControlCard on SSH machines (#6369)', () => {
  it('routes status, start, QR code, and stop calls to the SSH machine and offers Choose server when the machine has none', async () => {
    const host = document.createElement('div')
    document.body.appendChild(host)
    root = createRoot(host)
    await act(async () => {
      root!.render(
        <DirectRemoteControlCard
          projectId="proj-ssh"
          directConnectionId="ssh-conn-1"
          machineName="devbox"
          onServerConnected={vi.fn()}
        />,
      )
    })
    await flush()

    expect(mocks.getStatus).toHaveBeenCalledWith('ssh-conn-1')
    expect(host.textContent).toContain('devbox')
    expect(host.textContent).toContain('Runs directly on devbox')
    expect(host.textContent).toContain('Choose server')
    expect(host.querySelector('[aria-label="Connection mode"]')).toBeNull()

    const turnOnBtn = Array.from(host.querySelectorAll('button')).find(btn => btn.textContent?.includes('Turn on Remote Control'))!
    await act(async () => { turnOnBtn.click() })
    await flush()

    expect(mocks.start).toHaveBeenCalledWith(
      expect.objectContaining({ method: 'instant', auto_install: true }),
      'ssh-conn-1',
    )
    expect(mocks.createQRCode).toHaveBeenCalledWith(
      '/projects/proj-ssh?mobile_tab=needs',
      'ssh-conn-1',
    )
    expect(host.textContent).toContain('demo-tunnel.trycloudflare.com')

    const toggle = host.querySelector('[role="switch"]') as HTMLButtonElement
    await act(async () => { toggle.click() })
    await flush()
    expect(mocks.stop).toHaveBeenCalledWith('ssh-conn-1')
  })
})
