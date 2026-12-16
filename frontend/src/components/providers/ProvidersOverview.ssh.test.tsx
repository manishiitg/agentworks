// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { ServersOverview } from './ProvidersOverview'
import type { ProviderManifestEntry } from '../../services/llm-config-api'

const api = vi.hoisted(() => ({
  desktopRequest: vi.fn(),
  recheckSSHSandbox: vi.fn(),
  getSSHMachineHealth: vi.fn(),
  getSSHMachineLogs: vi.fn(),
  restartSSHMachine: vi.fn(),
}))

vi.mock('../../services/desktopConnections', () => ({
  desktopRequest: api.desktopRequest,
  desktopMachineRequest: api.desktopRequest,
  recheckSSHSandbox: api.recheckSSHSandbox,
  getSSHMachineHealth: api.getSSHMachineHealth,
  getSSHMachineLogs: api.getSSHMachineLogs,
  restartSSHMachine: api.restartSSHMachine,
}))
vi.mock('../../products/work/MachineAITools', () => ({
  MachineAIAccountsModal: ({ server, onClose }: { server: { id: string; name: string }; onClose: () => void }) => (
    <div data-testid="mock-machine-ai-modal" data-server-id={server.id}>
      AI accounts on {server.name}
      <button type="button" onClick={onClose}>Close modal</button>
    </div>
  ),
}))
vi.mock('../../stores/useConnectedWorkStore', () => ({
  useConnectedWorkStore: { getState: () => ({ refresh: vi.fn() }) },
}))
vi.mock('../workspace/ConnectedServersMenuItem', () => ({
  takePendingServerAddress: () => '',
}))
vi.mock('../../utils/desktopConnection', () => ({
  getRawActiveWorkspaceId: () => 'local',
}))
vi.mock('../../utils/openOnServerWebsite', () => ({
  openOnServerWebsite: vi.fn(),
}))

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

const providers = [{ id: 'claude-code', display_name: 'Claude Code' }] as ProviderManifestEntry[]

const button = (root: HTMLElement, text: string) => {
  const found = [...root.querySelectorAll('button')].find(b => b.textContent?.trim() === text)
  if (!found) throw new Error(`no button "${text}"`)
  return found as HTMLButtonElement
}

describe('ServersOverview SSH sandbox status (#6557)', () => {
  afterEach(() => { vi.clearAllMocks() })

  it('shows Reduced sandbox badge, expands fix drawer, and upgrades to Full sandbox on Re-check', async () => {
    const fixCmd = "printf 'abi <abi/4.0>,\\n' | sudo tee /etc/apparmor.d/agentworks-ssh-userns-dev >/dev/null"
    api.desktopRequest.mockResolvedValue({
      places: [
        {
          id: 'ssh-devbox',
          name: 'devbox',
          kind: 'ssh',
          target: 'dev@box.example.com',
          reachable: true,
          status: 'connected',
          sandbox: { level: 'reduced', reason: 'no_passwordless_sudo', fix_command: fixCmd },
        },
        {
          id: 'ssh-offline',
          name: 'office-linux-pc',
          kind: 'ssh',
          target: 'alex@office.example.com',
          reachable: false,
          status: 'unreachable',
          sandbox: { level: 'reduced', reason: 'no_passwordless_sudo', fix_command: fixCmd },
        },
        {
          id: 'ssh-gpu',
          name: 'gpu-box',
          kind: 'ssh',
          target: 'ops@gpu.example.com',
          reachable: true,
          status: 'connected',
          sandbox: { level: 'full', reason: 'installed' },
        },
      ],
      cells: {
        'claude-code': {
          'ssh-devbox': { state: 'ready', use: 'Company + yours' },
          'ssh-gpu': { state: 'ready', use: 'Company' },
        },
      },
    })
    api.recheckSSHSandbox.mockResolvedValue({
      connection_id: 'ssh-devbox',
      sandbox: { level: 'full', reason: 'present' },
    })
    api.getSSHMachineHealth.mockImplementation(async (id: string) => (
      id === 'ssh-gpu'
        ? { cpu_percent: 78, mem_used_bytes: 27e9, mem_total_bytes: 32e9, disk_used_percent: 91, disk_free_bytes: 9e9, disk_total_bytes: 100e9, active_chats: 4, service_mgr: 'systemd', uptime_seconds: 950400, version: 'v1.25.181' }
        : { cpu_percent: 24, mem_used_bytes: 4.2e9, mem_total_bytes: 16e9, disk_used_percent: 62, disk_free_bytes: 76e9, disk_total_bytes: 200e9, active_chats: 2, service_mgr: 'systemd', uptime_seconds: 367200, version: 'v1.25.181' }
    ))
    api.getSSHMachineLogs.mockResolvedValue({ service: 'agent', lines: 1, text: '[SERVER] event=unix_listener_ready' })
    api.restartSSHMachine.mockResolvedValue({ ok: true, connection_id: 'ssh-devbox', service_mgr: 'systemd', survives_reboot: true })

    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => { root.render(<ServersOverview providers={providers} />) })
      await act(async () => { await Promise.resolve() })

      // SSH rows never show "Open website".
      expect([...host.querySelectorAll('button')].some(b => b.textContent?.trim() === 'Open website')).toBe(false)
      expect(host.textContent).toContain('Reduced sandbox')
      expect(host.textContent).toContain('Full sandbox')
      expect(host.textContent).toContain('File limits only')
      expect(host.textContent).toContain('Commands & files sandboxed')

      const sections = [...host.querySelectorAll('section')]
      expect(sections).toHaveLength(3)

      // Online reduced machine: open drawer, see command, click Re-check -> upgrades to Full sandbox.
      await act(async () => { button(sections[0], 'Fix sandbox').click() })
      expect(sections[0].textContent).toContain(fixCmd)
      const recheckOnline = button(sections[0], 'Re-check')
      expect(recheckOnline.disabled).toBe(false)
      await act(async () => { recheckOnline.click() })
      expect(api.recheckSSHSandbox).toHaveBeenCalledWith('ssh-devbox')
      expect(sections[0].textContent).toContain('Full sandbox')
      expect(sections[0].querySelector('[data-testid="ssh-sandbox-drawer"]')).toBeNull()

      // Offline reduced machine: Re-check, AI accounts, Logs, and Restart are disabled.
      await act(async () => { button(sections[1], 'Fix sandbox').click() })
      const recheckOffline = button(sections[1], 'Re-check')
      expect(recheckOffline.disabled).toBe(true)
      expect(sections[1].textContent).toContain("Can't re-check while office-linux-pc is offline")
      expect(button(sections[1], 'AI accounts').disabled).toBe(true)
      expect(button(sections[1], 'Logs').disabled).toBe(true)
      expect(button(sections[1], 'Restart').disabled).toBe(true)

      // Online SSH cards show accurate company / company + yours badges and open AI accounts modal.
      expect(sections[0].textContent).toContain('✓ company + yours')
      expect(sections[2].textContent).toContain('✓ company')
      await act(async () => { button(sections[0], 'AI accounts').click() })
      expect(host.querySelector('[data-testid="mock-machine-ai-modal"]')?.getAttribute('data-server-id')).toBe('ssh-devbox')
      await act(async () => { button(host, 'Close modal').click() })
      expect(host.querySelector('[data-testid="mock-machine-ai-modal"]')).toBeNull()

      // Online machines show live CPU/Memory/Disk metrics and Low disk badge (>=90%).
      expect(sections[0].textContent).toContain('24%')
      expect(sections[0].textContent).toContain('2 running')
      expect(sections[2].textContent).toContain('Low disk')

      // Open Logs drawer and load agent.log tail.
      await act(async () => { button(sections[0], 'Logs').click() })
      await act(async () => { await Promise.resolve() })
      expect(api.getSSHMachineLogs).toHaveBeenCalledWith('ssh-devbox', 'agent', 120)
      expect(sections[0].textContent).toContain('[SERVER] event=unix_listener_ready')

      // Inline Restart confirm -> calls restartSSHMachine.
      await act(async () => { button(sections[0], 'Restart').click() })
      expect(sections[0].querySelector('[data-testid="ssh-restart-confirm"]')).not.toBeNull()
      await act(async () => { button(sections[0], 'Restart service').click() })
      expect(api.restartSSHMachine).toHaveBeenCalledWith('ssh-devbox')
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })
})
