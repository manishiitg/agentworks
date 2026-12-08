// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { ConnectSSHModal } from './ConnectSSHModal'

const api = vi.hoisted(() => ({
  listSSHHosts: vi.fn(),
  probeSSHHost: vi.fn(),
  fixSSHKeyPermissions: vi.fn(),
  trustSSHHost: vi.fn(),
  startSSHAuthSession: vi.fn(),
}))

vi.mock('../../services/desktopConnections', () => ({
  ...api,
  getSSHAuthSession: vi.fn(),
  getSSHBootstrapJob: vi.fn(),
  sendSSHAuthInput: vi.fn(),
  startSSHBootstrap: vi.fn(),
  stopSSHAuthSession: vi.fn().mockResolvedValue(undefined),
}))
vi.mock('../../stores/useConnectedWorkStore', () => ({ useConnectedWorkStore: { getState: () => ({ refresh: vi.fn() }) } }))
vi.mock('../../components/ui/ModalPortal', () => ({ default: ({ children }: { children: unknown }) => children }))

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

const button = (root: HTMLElement, text: string) => {
  const found = [...root.querySelectorAll('button')].find(b => b.textContent?.trim().startsWith(text))
  if (!found) throw new Error(`no button ${text}`)
  return found as HTMLButtonElement
}

async function open() {
  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  await act(async () => { root.render(<ConnectSSHModal onConnected={vi.fn()} onClose={vi.fn()} />) })
  const input = host.querySelector('#ssh-target-input') as HTMLInputElement
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(input, 'ubuntu@203.0.113.10')
    input.dispatchEvent(new Event('input', { bubbles: true }))
  })
  return { host, done: async () => { await act(async () => root.unmount()); host.remove() } }
}

describe('Connect SSH machine (#6304)', () => {
  afterEach(() => { vi.clearAllMocks(); Object.assign(window, { electronAPI: undefined }) })

  it('connects with a chosen key file, and Fix it makes a too-open key usable before checking again', async () => {
    api.listSSHHosts.mockResolvedValue({ hosts: [], ssh_available: true })
    api.probeSSHHost
      .mockResolvedValueOnce({ status: 'key_permissions', error: 'too open', uid: 0, is_root: false, socket_exists: false, installed: false })
      .mockResolvedValueOnce({ status: 'unreachable', error: 'later', uid: 0, is_root: false, socket_exists: false, installed: false })
    api.fixSSHKeyPermissions.mockResolvedValue({ identity_file: '/Users/owner/Downloads/server.pem', fixed: true })
    Object.assign(window, { electronAPI: { pickSSHKeyFile: vi.fn().mockResolvedValue('/Users/owner/Downloads/server.pem') } })
    const { host, done } = await open()
    try {
      await act(async () => { button(host, 'A key file').click() })
      expect(host.textContent).toContain('server.pem')
      await act(async () => { button(host, 'Check machine').click() })
      expect(api.probeSSHHost).toHaveBeenLastCalledWith(expect.objectContaining({ identity_file: '/Users/owner/Downloads/server.pem' }))
      await act(async () => { button(host, 'Fix it').click() })
      expect(api.fixSSHKeyPermissions).toHaveBeenCalledWith('/Users/owner/Downloads/server.pem')
      expect(api.probeSSHHost).toHaveBeenCalledTimes(2)
    } finally { await done() }
  })

  it('trusts a new machine by the fingerprints it showed, instead of typing yes', async () => {
    api.listSSHHosts.mockResolvedValue({ hosts: [], ssh_available: true })
    api.probeSSHHost
      .mockResolvedValueOnce({ status: 'auth_required', auth_reason: 'host_key', host_keys: [{ type: 'ED25519', fingerprint: 'SHA256:abc' }], uid: 0, is_root: false, socket_exists: false, installed: false })
      .mockResolvedValueOnce({ status: 'unreachable', error: 'later', uid: 0, is_root: false, socket_exists: false, installed: false })
    api.trustSSHHost.mockResolvedValue({ trusted: 1 })
    const { host, done } = await open()
    try {
      await act(async () => { button(host, 'Check machine').click() })
      expect(host.textContent).toContain('SHA256:abc')
      expect(api.startSSHAuthSession).not.toHaveBeenCalled()
      await act(async () => { button(host, 'Trust this machine').click() })
      expect(api.trustSSHHost).toHaveBeenCalledWith({ target: 'ubuntu@203.0.113.10', port: undefined, fingerprints: ['SHA256:abc'] })
    } finally { await done() }
  })
})
