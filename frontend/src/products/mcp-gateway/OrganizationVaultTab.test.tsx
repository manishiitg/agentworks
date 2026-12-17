// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { beforeEach, expect, it, vi } from 'vitest'

const state = vi.hoisted(() => ({
  user: { id: 'u1', is_admin: true, is_vault_reader: false } as { id: string; is_admin?: boolean; is_vault_reader?: boolean } | null,
  base: 'https://vault.example.com' as string | null,
  local: false,
  connections: [] as Array<{ id: string; name: string; server: string; kind?: string; ssh?: unknown }>,
  inventory: {} as Record<string, { status: string }>,
  checkAuth: vi.fn(),
  lastConnectProps: null as { connection?: string; networkLabel?: string; hasSwitcher?: boolean } | null,
}))

vi.mock('../../stores/useAuthStore', () => ({
  useAuthStore: (selector: (s: { user: typeof state.user; checkAuth: typeof state.checkAuth }) => unknown) =>
    selector({ user: state.user, checkAuth: state.checkAuth }),
}))

vi.mock('../../stores/useConnectedWorkStore', () => ({
  connectedLocations: (s: { connections: typeof state.connections }) => s.connections,
  useConnectedWorkStore: (selector: (s: { connections: typeof state.connections; inventory: typeof state.inventory }) => unknown) =>
    selector({ connections: state.connections, inventory: state.inventory }),
}))

vi.mock('../productSurfaceConfig', () => ({
  gatewayBaseUrl: () => state.base,
  isLocalDeployment: () => state.local,
}))

vi.mock('./CompanyKeysPanel', () => ({
  CompanyKeysPanel: () => <div data-testid="mock-keys-panel">Keys panel</div>,
}))

vi.mock('./CompanyMCPsPanel', () => ({
  CompanyMCPsPanel: ({ readOnly }: { readOnly?: boolean }) => (
    <div data-testid="mock-mcps-panel" data-readonly={String(Boolean(readOnly))}>
      Organization MCPs ({readOnly ? 'read-only' : 'admin'})
    </div>
  ),
}))

vi.mock('./GatewayConnectPanel', () => ({
  GatewayConnectPanel: (props: { connection?: string; networkLabel?: string; networkSwitcher?: unknown }) => {
    state.lastConnectProps = {
      connection: props.connection,
      networkLabel: props.networkLabel,
      hasSwitcher: Boolean(props.networkSwitcher),
    }
    return <div data-testid="mock-connect-panel" data-connection={props.connection || ''}>Endpoint panel</div>
  },
}))

import { OrganizationMcpEndpointTab, OrganizationVaultTab } from './OrganizationVaultTab'
import { openOrganizationVaultPanel, useCompanyPageStore } from '../work/company/companyPageStore'

beforeEach(() => {
  ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  state.user = { id: 'u1', is_admin: true, is_vault_reader: false }
  state.base = 'https://vault.example.com'
  state.local = false
  state.connections = []
  state.inventory = {}
  state.lastConnectProps = null
  state.checkAuth.mockReset()
  useCompanyPageStore.setState({
    open: true,
    tab: 'vault',
    vaultView: 'keys',
    vaultEndpoint: false,
    vaultBrowseCatalog: false,
  })
})

it('shows only Keys with no sub-nav rail for regular members', async () => {
  state.user = { id: 'm1', is_admin: false, is_vault_reader: false }
  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)

  await act(async () => {
    root.render(<OrganizationVaultTab />)
  })

  expect(host.querySelector('[data-testid="mock-keys-panel"]')).toBeTruthy()
  expect(host.querySelector('[aria-label="Vault sections"]')).toBeNull()
  expect(host.textContent).not.toContain('MCP endpoint')

  await act(async () => { root.unmount() })
  host.remove()
})

it('renders Keys, pure Organization MCPs (even without gateway base), and MCP endpoint tab', async () => {
  const infoSpy = vi.spyOn(console, 'info').mockImplementation(() => {})
  state.base = null
  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)

  await act(async () => {
    root.render(<OrganizationVaultTab />)
  })

  expect(host.querySelector('[data-testid="mock-keys-panel"]')).toBeTruthy()
  expect(infoSpy).toHaveBeenCalledWith(expect.stringContaining('[VAULT] event=org_vault_view_changed role=admin view=keys'))

  // Switch to MCPs — renders pure CompanyMCPsPanel even when gateway base is absent
  const mcpsBtn = Array.from(host.querySelectorAll('button')).find(b => b.textContent === 'MCPs')
  expect(mcpsBtn).toBeTruthy()
  await act(async () => { mcpsBtn!.click() })
  expect(host.querySelector('[data-testid="mock-mcps-panel"]')?.getAttribute('data-readonly')).toBe('false')

  // MCP endpoint moved to its own top-level Organization tab (not inside Vault's left rail)
  expect(Array.from(host.querySelectorAll('button')).some(b => b.textContent?.includes('MCP endpoint'))).toBe(false)

  state.base = 'https://vault.example.com'
  await act(async () => { root.render(<OrganizationMcpEndpointTab />) })
  expect(host.querySelector('[data-testid="mock-connect-panel"]')).toBeTruthy()

  infoSpy.mockRestore()
  await act(async () => { root.unmount() })
  host.remove()
})

it('passes readOnly to CompanyMCPsPanel for Vault readers', async () => {
  state.user = { id: 'r1', is_admin: false, is_vault_reader: true }
  useCompanyPageStore.setState({ vaultView: 'mcps' })

  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)

  await act(async () => {
    root.render(<OrganizationVaultTab />)
  })

  expect(host.querySelector('[data-testid="mock-mcps-panel"]')?.getAttribute('data-readonly')).toBe('true')

  await act(async () => { root.unmount() })
  host.remove()
})

it('maps legacy standalone Vault panel names into Keys, MCPs, or MCP endpoint', () => {
  openOrganizationVaultPanel('servers')
  expect(useCompanyPageStore.getState()).toMatchObject({ open: true, tab: 'vault', vaultView: 'mcps', vaultBrowseCatalog: false, vaultEndpoint: false })

  openOrganizationVaultPanel('available-mcps')
  expect(useCompanyPageStore.getState()).toMatchObject({ open: true, tab: 'vault', vaultView: 'mcps', vaultBrowseCatalog: true })

  openOrganizationVaultPanel('access')
  expect(useCompanyPageStore.getState()).toMatchObject({ open: true, tab: 'vault', vaultView: 'mcps' })

  openOrganizationVaultPanel('connect')
  expect(useCompanyPageStore.getState()).toMatchObject({ open: true, tab: 'endpoint', vaultEndpoint: true })

  openOrganizationVaultPanel('secrets')
  expect(useCompanyPageStore.getState()).toMatchObject({ open: true, tab: 'vault', vaultView: 'keys', vaultEndpoint: false })
})

it('resolves connected network server on Mac and never falls back to localhost', async () => {
  state.local = true
  state.base = null
  state.connections = [
    { id: 'local', name: 'Local', server: '' },
    { id: 'org-1', name: 'Acme Org', server: 'https://org.example.com' },
  ]
  state.inventory = { 'org-1': { status: 'connected' } }

  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)

  await act(async () => { root.render(<OrganizationMcpEndpointTab />) })
  expect(host.querySelector('[data-testid="mock-connect-panel"]')?.getAttribute('data-connection')).toBe('org-1')
  expect(state.lastConnectProps).toEqual({ connection: 'org-1', networkLabel: 'Acme Org', hasSwitcher: false })

  // Disconnected: shows network prompt instead of localhost
  state.inventory = {}
  await act(async () => { root.render(<OrganizationMcpEndpointTab />) })
  expect(host.querySelector('[data-testid="mock-connect-panel"]')).toBeNull()
  expect(host.textContent).toContain('Connect to your organization server')

  await act(async () => { root.unmount() })
  host.remove()
})
