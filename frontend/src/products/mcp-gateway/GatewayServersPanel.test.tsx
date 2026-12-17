// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { beforeEach, expect, it, vi } from 'vitest'

const mocks = vi.hoisted(() => ({
  listConnectors: vi.fn(),
  listCatalog: vi.fn(),
  listTools: vi.fn(),
  getCompanyMCPAccess: vi.fn(),
  updateCompanyMCPAccess: vi.fn(),
  adminList: vi.fn(),
  addApp: vi.fn(),
  removeApp: vi.fn(),
  saveApp: vi.fn(),
  refreshTools: vi.fn(),
}))

vi.mock('./gatewayAdminApi', () => ({
  listConnectors: mocks.listConnectors,
  listCatalog: mocks.listCatalog,
  listTools: mocks.listTools,
  getCompanyMCPAccess: mocks.getCompanyMCPAccess,
  updateCompanyMCPAccess: mocks.updateCompanyMCPAccess,
  syncConnector: vi.fn(),
  approveTool: vi.fn(),
}))

vi.mock('../../api/companyApps', () => ({
  companyAppsApi: {
    adminList: mocks.adminList,
    add: mocks.addApp,
    remove: mocks.removeApp,
    saveApp: mocks.saveApp,
  },
}))

vi.mock('../../stores/useMCPStore', () => ({
  useMCPStore: (selector: (s: { toolList: unknown[]; refreshTools: () => void; isLoadingTools: boolean; toolsError: string | null }) => unknown) =>
    selector({ toolList: [], refreshTools: mocks.refreshTools, isLoadingTools: false, toolsError: null }),
}))

vi.mock('../../components/integrations/useVaultSetupDraft', () => ({
  useVaultSetupDraft: () => ({ open: vi.fn(), error: null }),
}))

vi.mock('../../components/ui/ConfirmationDialog', () => ({
  default: ({ isOpen, onConfirm, title }: { isOpen: boolean; onConfirm: () => void; title: string }) =>
    isOpen ? <div role="dialog"><p>{title}</p><button type="button" onClick={onConfirm}>Confirm</button></div> : null,
}))

import { TooltipProvider } from '../../components/ui/tooltip'
import { GatewayServersPanel } from './GatewayServersPanel'
import { useCompanyPageStore } from '../work/company/companyPageStore'

beforeEach(() => {
  ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  Object.values(mocks).forEach(fn => fn.mockReset())
  useCompanyPageStore.setState({ teamFilter: null })
  mocks.listTools.mockResolvedValue({ tools: [], access: [] })
  mocks.listCatalog.mockResolvedValue({
    providers: [
      { Slug: 'sentry', Name: 'Sentry', OAuth: false },
      { Slug: 'dropbox', Name: 'Dropbox', OAuth: true },
    ],
  })
  mocks.listConnectors.mockResolvedValue({
    connectors: [
      { ID: 'shared-sentry', Provider: 'sentry', Label: 'Sentry Prod', Status: 'active', VaultID: '' },
      { ID: 'personal-dropbox', Provider: 'dropbox', Label: 'My Dropbox', Status: 'active', VaultID: 'personal-vault-1' },
    ],
  })
  mocks.getCompanyMCPAccess.mockResolvedValue({
    admin: true,
    items: {
      'shared-sentry': {
        connector_id: 'shared-sentry',
        access: 'organization',
        read_only: false,
        audience_label: 'Everyone',
        linked_key: 'SENTRY_AUTH_TOKEN',
      },
    },
    available_teams: [{ id: 't-eng', name: 'Engineering' }],
    available_users: [{ id: 'u1', name: 'Alex' }],
    available_keys: ['SENTRY_AUTH_TOKEN', 'LINEAR_API_KEY'],
  })
  mocks.adminList.mockResolvedValue({
    apps: [
      {
        name: 'Notion',
        needs_company_app: false,
        ready: true,
        in_catalog: true,
        signs_in: 'each',
        access: 'organization',
        audience_label: 'Everyone',
        linked_key: 'LINEAR_API_KEY',
      },
    ],
    catalog: [
      { name: 'Dropbox', needs_company_app: true },
      { name: 'Linear', needs_company_app: false },
    ],
    available_teams: [{ id: 't-eng', name: 'Engineering' }],
    available_users: [{ id: 'u1', name: 'Alex' }],
    available_keys: ['SENTRY_AUTH_TOKEN', 'LINEAR_API_KEY'],
  })
  mocks.updateCompanyMCPAccess.mockResolvedValue({ connector_id: 'shared-sentry', access: 'organization', read_only: false, audience_label: 'Everyone', linked_key: 'LINEAR_API_KEY' })
  mocks.addApp.mockResolvedValue(undefined)
})

async function render(view: 'connected' | 'available' = 'connected') {
  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  await act(async () => {
    root.render(
      <TooltipProvider>
        <GatewayServersPanel base="https://vault.example.com" view={view} />
      </TooltipProvider>,
    )
  })
  return { host, unmount: async () => { await act(async () => { root.unmount() }); host.remove() } }
}

const findButton = (el: HTMLElement, text: string) =>
  Array.from(el.querySelectorAll('button')).find(b => b.textContent?.includes(text)) as HTMLButtonElement

it('hides personal VaultID connectors, merges Each-person and Shared MCPs, and saves linked_key (#8818)', async () => {
  const { host, unmount } = await render('connected')

  // Personal connector (VaultID != "") must be hidden from Organization › Vault › MCPs.
  expect(host.textContent).not.toContain('My Dropbox')
  expect(host.textContent).toContain('1 personal user connection is hidden here')

  // Both Shared account (Sentry Prod) and Each person signs in (Notion) appear in one unified list with linked keys.
  expect(host.textContent).toContain('Sentry Prod')
  expect(host.textContent).toContain('Shared account')
  expect(host.textContent).toContain('Key: SENTRY_AUTH_TOKEN')
  expect(host.textContent).toContain('Notion')
  expect(host.textContent).toContain('Each person signs in')
  expect(host.textContent).toContain('Key: LINEAR_API_KEY')

  // Filter to Each person signs in
  await act(async () => {
    findButton(host, 'Each person signs in · 1').click()
  })
  expect(host.textContent).toContain('Notion')
  expect(host.textContent).not.toContain('Sentry Prod')

  // Filter back to All and edit linked_key on Sentry Prod
  await act(async () => {
    findButton(host, 'All · 2').click()
  })
  const sentryCard = host.querySelector('article[aria-label="Sentry Prod server"]') as HTMLElement
  await act(async () => {
    findButton(sentryCard, 'Access').click()
  })
  const keySelect = sentryCard.querySelector('select[aria-label="Linked Vault key for Sentry Prod"]') as HTMLSelectElement
  expect(keySelect.value).toBe('SENTRY_AUTH_TOKEN')
  await act(async () => {
    keySelect.value = 'LINEAR_API_KEY'
    keySelect.dispatchEvent(new Event('change', { bubbles: true }))
  })
  await act(async () => {
    findButton(sentryCard, 'Save access').click()
  })
  expect(mocks.updateCompanyMCPAccess).toHaveBeenCalledWith('shared-sentry', {
    access: 'organization',
    allowed_teams: [],
    allowed_users: [],
    read_only: false,
    linked_key: 'LINEAR_API_KEY',
  })

  await unmount()
})

it('enables a catalog MCP as Each person signs in with an optional linked Vault key', async () => {
  const { host, unmount } = await render('available')

  const addDropbox = host.querySelector('[data-testid="gateway-add-dropbox"]') as HTMLButtonElement
  expect(addDropbox).toBeTruthy()
  await act(async () => {
    addDropbox.click()
  })

  const keySelect = host.querySelector('select[aria-label="Linked Vault key for Dropbox"]') as HTMLSelectElement
  expect(keySelect).toBeTruthy()
  await act(async () => {
    keySelect.value = 'SENTRY_AUTH_TOKEN'
    keySelect.dispatchEvent(new Event('change', { bubbles: true }))
  })
  await act(async () => {
    findButton(host, 'Enable Dropbox').click()
  })

  expect(mocks.addApp).toHaveBeenCalledWith('Dropbox', {
    signs_in: 'each',
    access: 'organization',
    linked_key: 'SENTRY_AUTH_TOKEN',
  })

  await unmount()
})
