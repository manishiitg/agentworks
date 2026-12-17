// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { beforeEach, expect, it, vi } from 'vitest'

const state = vi.hoisted(() => ({
  user: { id: 'u1', is_admin: true, is_vault_reader: false } as { id: string; is_admin?: boolean; is_vault_reader?: boolean } | null,
  base: 'https://vault.example.com' as string | null,
  checkAuth: vi.fn(),
}))

vi.mock('../../stores/useAuthStore', () => ({
  useAuthStore: (selector: (s: { user: typeof state.user; checkAuth: typeof state.checkAuth }) => unknown) =>
    selector({ user: state.user, checkAuth: state.checkAuth }),
}))

vi.mock('../productSurfaceConfig', () => ({
  gatewayBaseUrl: () => state.base,
}))

vi.mock('./CompanyKeysPanel', () => ({
  CompanyKeysPanel: () => <div data-testid="mock-keys-panel">Keys panel</div>,
}))

vi.mock('./GatewayServersPanel', () => ({
  GatewayServersPanel: ({ view, onBrowse }: { view: string; onBrowse?: () => void }) => (
    <div data-testid="mock-servers-panel" data-view={view}>
      Servers ({view})
      {onBrowse && (
        <button type="button" onClick={onBrowse}>
          Connect MCP
        </button>
      )}
    </div>
  ),
}))

vi.mock('./GatewayConnectPanel', () => ({
  GatewayConnectPanel: () => <div data-testid="mock-connect-panel">Endpoint panel</div>,
}))

import { OrganizationMcpEndpointTab, OrganizationVaultTab } from './OrganizationVaultTab'
import { openOrganizationVaultPanel, useCompanyPageStore } from '../work/company/companyPageStore'

beforeEach(() => {
  ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  state.user = { id: 'u1', is_admin: true, is_vault_reader: false }
  state.base = 'https://vault.example.com'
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

it('renders Keys, MCPs (with inline catalog), and MCP endpoint without Groups or Audit tabs', async () => {
  const infoSpy = vi.spyOn(console, 'info').mockImplementation(() => {})
  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)

  await act(async () => {
    root.render(<OrganizationVaultTab />)
  })

  expect(host.querySelector('[data-testid="mock-keys-panel"]')).toBeTruthy()
  expect(host.textContent).not.toContain('Access')
  expect(host.textContent).not.toContain('Audit')
  expect(infoSpy).toHaveBeenCalledWith(expect.stringContaining('[VAULT] event=org_vault_view_changed role=admin view=keys'))

  // Switch to MCPs and open inline catalog
  const mcpsBtn = Array.from(host.querySelectorAll('button')).find(b => b.textContent === 'MCPs')
  expect(mcpsBtn).toBeTruthy()
  await act(async () => { mcpsBtn!.click() })
  expect(host.querySelector('[data-testid="mock-servers-panel"]')?.getAttribute('data-view')).toBe('connected')

  const connectBtn = Array.from(host.querySelectorAll('button')).find(b => b.textContent === 'Connect MCP')
  await act(async () => { connectBtn!.click() })
  expect(host.querySelector('[data-testid="mock-servers-panel"]')?.getAttribute('data-view')).toBe('available')
  expect(host.textContent).toContain('Back to connected')

  // MCP endpoint moved to its own top-level Organization tab (not inside Vault's left rail)
  expect(Array.from(host.querySelectorAll('button')).some(b => b.textContent?.includes('MCP endpoint'))).toBe(false)

  await act(async () => { root.render(<OrganizationMcpEndpointTab />) })
  expect(host.querySelector('[data-testid="mock-connect-panel"]')).toBeTruthy()

  infoSpy.mockRestore()
  await act(async () => { root.unmount() })
  host.remove()
})

it('shows reader notice on MCPs for Vault readers', async () => {
  state.user = { id: 'r1', is_admin: false, is_vault_reader: true }
  useCompanyPageStore.setState({ vaultView: 'mcps' })

  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)

  await act(async () => {
    root.render(<OrganizationVaultTab />)
  })

  expect(host.textContent).toContain('Ask an administrator to connect or change MCP servers.')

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
