// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { beforeEach, expect, it, vi } from 'vitest'

const mocks = vi.hoisted(() => ({
  adminList: vi.fn(),
  add: vi.fn(),
  remove: vi.fn(),
  saveApp: vi.fn(),
}))

vi.mock('../../api/companyApps', () => ({
  companyAppsApi: {
    adminList: mocks.adminList,
    add: mocks.add,
    remove: mocks.remove,
    saveApp: mocks.saveApp,
  },
}))

vi.mock('../../components/ui/ConfirmationDialog', () => ({
  default: ({ isOpen, onConfirm, title }: { isOpen: boolean; onConfirm: () => void; title: string }) =>
    isOpen ? <div role="dialog"><p>{title}</p><button type="button" onClick={onConfirm}>Confirm</button></div> : null,
}))

import { CompanyMCPsPanel } from './CompanyMCPsPanel'
import { useCompanyPageStore } from '../work/company/companyPageStore'

beforeEach(() => {
  ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  Object.values(mocks).forEach(fn => fn.mockReset())
  useCompanyPageStore.setState({ teamFilter: null, vaultBrowseCatalog: false })
  mocks.add.mockResolvedValue(undefined)
  mocks.remove.mockResolvedValue(undefined)
  mocks.saveApp.mockResolvedValue(undefined)
})

async function render(readOnly = false) {
  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  await act(async () => {
    root.render(<CompanyMCPsPanel readOnly={readOnly} />)
  })
  return { host, unmount: async () => { await act(async () => { root.unmount() }); host.remove() } }
}

const findButton = (el: HTMLElement, text: string) =>
  Array.from(el.querySelectorAll('button')).find(b => b.textContent?.includes(text)) as HTMLButtonElement

it('lists offered MCPs with linked keys, adds from inline catalog, and updates audience + linked_key (#8818)', async () => {
  mocks.adminList
    .mockResolvedValueOnce({
      apps: [
        {
          name: 'Sentry',
          needs_company_app: false,
          ready: true,
          in_catalog: true,
          access: 'organization',
          audience_label: 'Everyone',
          linked_key: 'SENTRY_AUTH_TOKEN',
        },
      ],
      catalog: [
        { name: 'Notion', needs_company_app: false },
        { name: 'Dropbox', needs_company_app: true },
      ],
      available_teams: [{ id: 'cteam_eng', name: 'Engineering' }],
      available_users: [{ id: 'u1', name: 'Alex' }],
      available_keys: ['SENTRY_AUTH_TOKEN', 'LINEAR_API_KEY'],
    })
    .mockResolvedValueOnce({
      apps: [
        {
          name: 'Notion',
          needs_company_app: false,
          ready: true,
          in_catalog: true,
          access: 'organization',
          audience_label: 'Everyone',
        },
        {
          name: 'Sentry',
          needs_company_app: false,
          ready: true,
          in_catalog: true,
          access: 'organization',
          audience_label: 'Everyone',
          linked_key: 'SENTRY_AUTH_TOKEN',
        },
      ],
      catalog: [{ name: 'Dropbox', needs_company_app: true }],
      available_teams: [{ id: 'cteam_eng', name: 'Engineering' }],
      available_users: [{ id: 'u1', name: 'Alex' }],
      available_keys: ['SENTRY_AUTH_TOKEN', 'LINEAR_API_KEY'],
    })
    .mockResolvedValueOnce({
      apps: [
        {
          name: 'Notion',
          needs_company_app: false,
          ready: true,
          in_catalog: true,
          access: 'organization',
          audience_label: 'Everyone',
        },
        {
          name: 'Sentry',
          needs_company_app: false,
          ready: true,
          in_catalog: true,
          access: 'scoped',
          allowed_teams: [{ id: 'cteam_eng', name: 'Engineering' }],
          audience_label: 'Engineering',
          linked_key: 'LINEAR_API_KEY',
        },
      ],
      catalog: [{ name: 'Dropbox', needs_company_app: true }],
      available_teams: [{ id: 'cteam_eng', name: 'Engineering' }],
      available_users: [{ id: 'u1', name: 'Alex' }],
      available_keys: ['SENTRY_AUTH_TOKEN', 'LINEAR_API_KEY'],
    })

  const { host, unmount } = await render()

  expect(host.textContent).toContain('Sentry')
  expect(host.textContent).toContain('Key: SENTRY_AUTH_TOKEN')
  // Pure list: no gateway connections, no tools browser, no Shared/Each mode toggle.
  expect(host.textContent).not.toContain('View tools')
  expect(host.textContent).not.toContain('Shared account')
  expect(host.textContent).not.toContain('Finish setup in chat')

  // Open inline "+ Add MCP" drawer and add Notion in one click
  await act(async () => {
    findButton(host, 'Add MCP').click()
  })
  const addNotion = host.querySelector('[data-testid="org-mcp-catalog-Notion"]') as HTMLButtonElement
  await act(async () => {
    addNotion.click()
  })
  expect(mocks.add).toHaveBeenCalledWith('Notion', { signs_in: 'each', access: 'organization' })
  expect(host.textContent).toContain('Notion added')

  // Edit Sentry audience (Engineering team) + linked Vault key (LINEAR_API_KEY)
  const sentryRow = host.querySelector('[data-testid="org-mcp-Sentry"]') as HTMLElement
  await act(async () => {
    findButton(sentryRow, 'Access').click()
  })
  await act(async () => {
    findButton(sentryRow, 'Specific teams & people').click()
  })
  await act(async () => {
    findButton(sentryRow, 'Engineering').click()
  })
  const keySelect = sentryRow.querySelector('select[aria-label="Linked Vault key for Sentry"]') as HTMLSelectElement
  await act(async () => {
    keySelect.value = 'LINEAR_API_KEY'
    keySelect.dispatchEvent(new Event('change', { bubbles: true }))
  })
  await act(async () => {
    findButton(sentryRow, 'Save access').click()
  })

  expect(mocks.add).toHaveBeenLastCalledWith('Sentry', {
    signs_in: 'each',
    access: 'scoped',
    allowed_teams: ['cteam_eng'],
    allowed_users: [],
    linked_key: 'LINEAR_API_KEY',
  })

  await unmount()
})

it('hides admin actions in readOnly mode', async () => {
  mocks.adminList.mockResolvedValueOnce({
    apps: [{ name: 'Notion', needs_company_app: false, ready: true, in_catalog: true, audience_label: 'Everyone' }],
    catalog: [{ name: 'Linear', needs_company_app: false }],
  })
  const { host, unmount } = await render(true)
  expect(host.textContent).toContain('Notion')
  expect(host.textContent).not.toContain('Add MCP')
  expect(findButton(host, 'Access')).toBeUndefined()
  await unmount()
})
