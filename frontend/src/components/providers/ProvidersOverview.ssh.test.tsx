// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { ServersOverview } from './ProvidersOverview'
import type { ProviderManifestEntry } from '../../services/llm-config-api'

const api = vi.hoisted(() => ({
  desktopRequest: vi.fn(),
  recheckSSHSandbox: vi.fn(),
}))

vi.mock('../../services/desktopConnections', () => ({
  desktopRequest: api.desktopRequest,
  recheckSSHSandbox: api.recheckSSHSandbox,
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
          sandbox: { level: 'reduced', reason: 'no_passwordless_sudo', fix_command: fixCmd },
        },
        {
          id: 'ssh-offline',
          name: 'office-linux-pc',
          kind: 'ssh',
          target: 'alex@office.example.com',
          reachable: false,
          sandbox: { level: 'reduced', reason: 'no_passwordless_sudo', fix_command: fixCmd },
        },
        {
          id: 'ssh-gpu',
          name: 'gpu-box',
          kind: 'ssh',
          target: 'ops@gpu.example.com',
          reachable: true,
          sandbox: { level: 'full', reason: 'installed' },
        },
      ],
      cells: {},
    })
    api.recheckSSHSandbox.mockResolvedValue({
      connection_id: 'ssh-devbox',
      sandbox: { level: 'full', reason: 'present' },
    })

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

      // Offline reduced machine: Re-check is disabled with an offline notice.
      await act(async () => { button(sections[1], 'Fix sandbox').click() })
      const recheckOffline = button(sections[1], 'Re-check')
      expect(recheckOffline.disabled).toBe(true)
      expect(sections[1].textContent).toContain("Can't re-check while office-linux-pc is offline")
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })
})
