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
  startSSHBootstrap: vi.fn(),
  getSSHBootstrapJob: vi.fn(),
  recheckSSHSandbox: vi.fn(),
}))

vi.mock('../../services/desktopConnections', () => ({
  ...api,
  getSSHAuthSession: vi.fn(),
  sendSSHAuthInput: vi.fn(),
  stopSSHAuthSession: vi.fn().mockResolvedValue(undefined),
}))
const manifest = vi.hoisted(() => vi.fn())
vi.mock('../../services/llm-config-api', async importOriginal => ({
  ...(await importOriginal<typeof import('../../services/llm-config-api')>()),
  default: { getProviderManifest: manifest },
}))
vi.mock('../../stores/useConnectedWorkStore', () => {
  const store = (selector?: (s: { connections: unknown[] }) => unknown) => selector ? selector({ connections: [] }) : { connections: [] }
  store.getState = () => ({ refresh: vi.fn() })
  return { useConnectedWorkStore: store }
})
vi.mock('../../components/providers/UseMineButton', () => ({ AiPlaceToolAction: () => null, fetchAiPlaces: async () => [] }))
vi.mock('../../components/ui/ModalPortal', () => ({ default: ({ children }: { children: unknown }) => children }))

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

const button = (root: HTMLElement, text: string) => {
  const found = [...root.querySelectorAll('button')].find(b => b.textContent?.trim().startsWith(text))
  if (!found) throw new Error(`no button ${text}`)
  return found as HTMLButtonElement
}

async function open(onConnected = vi.fn()) {
  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  await act(async () => { root.render(<ConnectSSHModal onConnected={onConnected} onClose={vi.fn()} />) })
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

  // Live bugs: every step showed done but the window stayed on "Setting up your SSH machine…"; and a machine with no
  // AI tool connected silently, so its first chat failed (#6345).
  it('after setup shows the AI tools on the machine, offers to install one, and hands the machine over', async () => {
    api.listSSHHosts.mockResolvedValue({ hosts: [], ssh_available: true })
    api.probeSSHHost.mockResolvedValue({ status: 'ready', uid: 1000, user: 'ubuntu', go_arch: 'amd64', service_mgr: 'systemd', is_root: false, socket_exists: false, installed: false })
    const step = (status: string) => [{ id: 'tunnel', label: 'Open SSH tunnel & connect', status }]
    const connection = { id: 'conn-1', name: 'Test box', ssh: { target: 'ubuntu@203.0.113.10' } }
    api.startSSHBootstrap.mockResolvedValue({ job_id: 'job-1', status: 'running', steps: step('running') })
    api.getSSHBootstrapJob.mockResolvedValue({ job_id: 'job-1', status: 'done', steps: step('done'), connection })
    manifest.mockResolvedValue({ provider_order: ['claude-code'], providers: [{ id: 'claude-code', display_name: 'Claude Code', integration_kind: 'coding_agent', kind: 'local_cli', runtime_available: false, auth_configured: false, install_available: true }] })
    const onConnected = vi.fn()
    const { host, done } = await open(onConnected)
    try {
      await act(async () => { button(host, 'Check machine').click() })
      await act(async () => { button(host, 'Set up').click() })
      await act(async () => { await new Promise(resolve => setTimeout(resolve, 1500)) })
      expect(manifest).toHaveBeenCalledWith('conn-1')
      expect(host.textContent).toContain('AI on this machine')
      button(host, 'Use my Claude Code here')
      expect(button(host, 'Start a chat').disabled).toBe(true)
      await act(async () => { button(host, 'Skip for now').click() })
      expect(onConnected).toHaveBeenCalledWith(connection)
    } finally { await done() }
  })

  it('hides unconfigured Pi npx fallback and shows Sign in / Install for the coding CLIs', async () => {
    api.listSSHHosts.mockResolvedValue({ hosts: [], ssh_available: true })
    api.probeSSHHost.mockResolvedValue({ status: 'ready', uid: 1000, user: 'ubuntu', go_arch: 'amd64', service_mgr: 'systemd', is_root: false, socket_exists: false, installed: false })
    const step = (status: string) => [{ id: 'tunnel', label: 'Open SSH tunnel & connect', status }]
    const connection = { id: 'conn-2', name: 'Linux box', ssh: { target: 'ubuntu@203.0.113.10' } }
    api.startSSHBootstrap.mockResolvedValue({ job_id: 'job-2', status: 'running', steps: step('running') })
    api.getSSHBootstrapJob.mockResolvedValue({ job_id: 'job-2', status: 'done', steps: step('done'), connection })
    manifest.mockResolvedValue({
      provider_order: ['claude-code', 'codex-cli', 'cursor-cli', 'pi-cli', 'muse-cli', 'agy-cli'],
      providers: [
        { id: 'claude-code', display_name: 'Claude Code', integration_kind: 'coding_agent', kind: 'local_cli', runtime_available: false, auth_configured: false, install_available: true },
        { id: 'codex-cli', display_name: 'Codex', integration_kind: 'coding_agent', kind: 'local_cli', runtime_available: false, auth_configured: false, install_available: true },
        { id: 'cursor-cli', display_name: 'Cursor', integration_kind: 'coding_agent', kind: 'local_cli', runtime_available: false, auth_configured: false, install_available: true },
        { id: 'pi-cli', display_name: 'Pi', integration_kind: 'coding_agent', kind: 'local_cli', runtime_available: true, auth_configured: false, install_available: true },
        { id: 'muse-cli', display_name: 'Muse', integration_kind: 'coding_agent', kind: 'local_cli', runtime_available: false, auth_configured: false, install_available: true },
        { id: 'agy-cli', display_name: 'Antigravity', integration_kind: 'coding_agent', kind: 'local_cli', runtime_available: false, auth_configured: false, install_available: true },
      ],
    })
    const { host, done } = await open()
    try {
      await act(async () => { button(host, 'Check machine').click() })
      await act(async () => { button(host, 'Set up').click() })
      await act(async () => { await new Promise(resolve => setTimeout(resolve, 1500)) })
      // Unconfigured Pi (npx fallback) stays hidden; Claude Code / Codex / other CLIs stay offered.
      expect(host.textContent).not.toContain('Installed, not signed in')
      button(host, 'Use my Claude Code here')
      button(host, 'Codex instead')
      button(host, 'Cursor')
      button(host, 'Antigravity')
      button(host, 'Muse')
    } finally { await done() }
  })

  it('shows the sudo note on Step 1 (Pick) only, renders Reduced sandbox with Re-check, and upgrades to Full sandbox (#6557)', async () => {
    api.listSSHHosts.mockResolvedValue({ hosts: [], ssh_available: true })
    api.probeSSHHost.mockResolvedValue({ status: 'ready', uid: 1000, user: 'dev', go_arch: 'amd64', service_mgr: 'systemd', is_root: false, socket_exists: false, installed: false })
    const step = (status: string) => [{ id: 'tunnel', label: 'Open SSH tunnel & connect', status }]
    const fixCmd = "printf 'abi <abi/4.0>,\\n' | sudo tee /etc/apparmor.d/agentworks-ssh-userns-dev >/dev/null"
    const connection = {
      id: 'conn-sb',
      name: 'devbox',
      kind: 'ssh',
      ssh: { target: 'dev@box.example.com' },
      sandbox: { level: 'reduced', reason: 'no_passwordless_sudo', fix_command: fixCmd },
    }
    api.startSSHBootstrap.mockResolvedValue({ job_id: 'job-sb', status: 'running', steps: step('running') })
    api.getSSHBootstrapJob.mockResolvedValue({ job_id: 'job-sb', status: 'done', steps: step('done'), connection })
    api.recheckSSHSandbox
      .mockResolvedValueOnce({ connection_id: 'conn-sb', sandbox: { level: 'reduced', reason: 'no_passwordless_sudo', fix_command: fixCmd } })
      .mockResolvedValueOnce({ connection_id: 'conn-sb', sandbox: { level: 'full', reason: 'present' } })
    manifest.mockResolvedValue({ provider_order: ['claude-code'], providers: [{ id: 'claude-code', display_name: 'Claude Code', integration_kind: 'coding_agent', kind: 'local_cli', runtime_available: true, auth_configured: true }] })

    const { host, done } = await open()
    try {
      // Step 1 (Pick) shows the sudo hint.
      expect(host.querySelector('[data-testid="ssh-sudo-hint"]')?.textContent).toContain('Better security with sudo')
      await act(async () => { button(host, 'Check machine').click() })
      // Step 2 (Review) does NOT repeat the sudo hint (owner decision, 9 Dec).
      expect(host.querySelector('[data-testid="ssh-sudo-hint"]')).toBeNull()

      await act(async () => { button(host, 'Set up').click() })
      await act(async () => { await new Promise(resolve => setTimeout(resolve, 800)) })

      const card = host.querySelector('[data-testid="ssh-sandbox-step"]')
      expect(card?.textContent).toContain('Reduced sandbox')
      expect(card?.textContent).toContain('File limits only')
      expect(card?.textContent).toContain(fixCmd)

      // First Re-check: still reduced.
      await act(async () => { button(host, 'Re-check').click() })
      expect(api.recheckSSHSandbox).toHaveBeenCalledWith('conn-sb')
      expect(card?.textContent).toContain('Still reduced')

      // Second Re-check: upgraded to full sandbox.
      await act(async () => { button(host, 'Re-check').click() })
      expect(card?.textContent).toContain('Full sandbox')
      expect(card?.textContent).toContain('Commands + files')
      expect(card?.textContent).not.toContain(fixCmd)
    } finally { await done() }
  })

  it('shows Full sandbox after setup when the backend reports level=full (#6557)', async () => {
    api.listSSHHosts.mockResolvedValue({ hosts: [], ssh_available: true })
    api.probeSSHHost.mockResolvedValue({ status: 'ready', uid: 1000, user: 'ops', go_arch: 'amd64', service_mgr: 'systemd', is_root: false, socket_exists: false, installed: false })
    const step = (status: string) => [{ id: 'tunnel', label: 'Open SSH tunnel & connect', status }]
    const connection = {
      id: 'conn-full',
      name: 'gpu-box',
      kind: 'ssh',
      ssh: { target: 'ops@gpu.example.com' },
      sandbox: { level: 'full', reason: 'installed' },
    }
    api.startSSHBootstrap.mockResolvedValue({ job_id: 'job-full', status: 'running', steps: step('running') })
    api.getSSHBootstrapJob.mockResolvedValue({ job_id: 'job-full', status: 'done', steps: step('done'), connection })
    manifest.mockResolvedValue({ provider_order: ['claude-code'], providers: [{ id: 'claude-code', display_name: 'Claude Code', integration_kind: 'coding_agent', kind: 'local_cli', runtime_available: true, auth_configured: true }] })

    const { host, done } = await open()
    try {
      await act(async () => { button(host, 'Check machine').click() })
      await act(async () => { button(host, 'Set up').click() })
      await act(async () => { await new Promise(resolve => setTimeout(resolve, 800)) })

      const card = host.querySelector('[data-testid="ssh-sandbox-step"]')
      expect(card?.textContent).toContain('Full sandbox')
      expect(card?.textContent).toContain('Commands + files')
      expect(card?.textContent).not.toContain('Re-check')
    } finally { await done() }
  })
})
