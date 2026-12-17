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

vi.mock('./GatewayGroupsPanel', () => ({
  GatewayGroupsPanel: () => <div data-testid="mock-groups-panel">Groups panel</div>,
}))

vi.mock('./GatewayUsersPanel', () => ({
  GatewayUsersPanel: () => <div data-testid="mock-users-panel">Users panel</div>,
}))

vi.mock('./GatewayAuditPanel', () => ({
  GatewayAuditPanel: ({ tab }: { tab: string }) => <div data-testid="mock-audit-panel">Audit ({tab})</div>,
}))

vi.mock('./GatewayConnectPanel', () => ({
  GatewayConnectPanel: () => <div data-testid="mock-connect-panel">Endpoint panel</div>,
}))

import { OrganizationVaultTab } from './OrganizationVaultTab'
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
    vaultAccessTab: 'groups',
  })
})

it('shows only Keys with no sub-tab bar for regular members', async () => {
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

it('renders Keys, MCPs (with inline catalog), Access, Audit, and MCP endpoint drawer for admins', async () => {
  const infoSpy = vi.spyOn(console, 'info').mockImplementation(() => {})
  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)

  await act(async () => {
    root.render(<OrganizationVaultTab />)
  })

  expect(host.querySelector('[data-testid="mock-keys-panel"]')).toBeTruthy()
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

  // Switch to Access -> Groups & Users
  const accessBtn = Array.from(host.querySelectorAll('button')).find(b => b.textContent === 'Access')
  await act(async () => { accessBtn!.click() })
  expect(host.querySelector('[data-testid="mock-groups-panel"]')).toBeTruthy()

  const usersBtn = Array.from(host.querySelectorAll('button')).find(b => b.textContent?.trim() === 'Users')
  await act(async () => { usersBtn!.click() })
  expect(host.querySelector('[data-testid="mock-users-panel"]')).toBeTruthy()

  // Switch to Audit -> Logs & Analysis
  const auditBtn = Array.from(host.querySelectorAll('button')).find(b => b.textContent === 'Audit')
  await act(async () => { auditBtn!.click() })
  expect(host.querySelector('[data-testid="mock-audit-panel"]')?.textContent).toContain('logs')

  const analysisBtn = Array.from(host.querySelectorAll('button')).find(b => b.textContent?.trim() === 'Analysis')
  await act(async () => { analysisBtn!.click() })
  expect(host.querySelector('[data-testid="mock-audit-panel"]')?.textContent).toContain('analysis')

  // Toggle MCP endpoint drawer
  const endpointBtn = Array.from(host.querySelectorAll('button')).find(b => b.textContent?.includes('MCP endpoint'))
  await act(async () => { endpointBtn!.click() })
  expect(host.querySelector('[data-testid="mock-connect-panel"]')).toBeTruthy()

  infoSpy.mockRestore()
  await act(async () => { root.unmount() })
  host.remove()
})

it('hides Users management panel for Vault readers and shows reader notice on MCPs', async () => {
  state.user = { id: 'r1', is_admin: false, is_vault_reader: true }
  useCompanyPageStore.setState({ vaultView: 'mcps', vaultAccessTab: 'users' })

  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)

  await act(async () => {
    root.render(<OrganizationVaultTab />)
  })

  expect(host.textContent).toContain('Ask an administrator to connect or change MCP servers.')

  const accessBtn = Array.from(host.querySelectorAll('button')).find(b => b.textContent === 'Access')
  await act(async () => { accessBtn!.click() })
  expect(host.querySelector('[data-testid="mock-users-panel"]')).toBeNull()
  expect(host.textContent).toContain('Accounts are managed by administrators.')

  await act(async () => { root.unmount() })
  host.remove()
})

it('maps legacy standalone Vault panel names into Organization › Vault sub-views', () => {
  openOrganizationVaultPanel('servers')
  expect(useCompanyPageStore.getState()).toMatchObject({ open: true, tab: 'vault', vaultView: 'mcps', vaultBrowseCatalog: false, vaultEndpoint: false })

  openOrganizationVaultPanel('available-mcps')
  expect(useCompanyPageStore.getState()).toMatchObject({ open: true, tab: 'vault', vaultView: 'mcps', vaultBrowseCatalog: true })

  openOrganizationVaultPanel('people')
  expect(useCompanyPageStore.getState()).toMatchObject({ open: true, tab: 'vault', vaultView: 'access', vaultAccessTab: 'users' })

  openOrganizationVaultPanel('audit')
  expect(useCompanyPageStore.getState()).toMatchObject({ open: true, tab: 'vault', vaultView: 'audit' })

  openOrganizationVaultPanel('connect')
  expect(useCompanyPageStore.getState()).toMatchObject({ open: true, tab: 'vault', vaultEndpoint: true })

  openOrganizationVaultPanel('secrets')
  expect(useCompanyPageStore.getState()).toMatchObject({ open: true, tab: 'vault', vaultView: 'keys', vaultEndpoint: false })
})
