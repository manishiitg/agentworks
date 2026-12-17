// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { beforeEach, expect, it, vi } from 'vitest'

const { apiGet, apiDelete } = vi.hoisted(() => ({ apiGet: vi.fn(), apiDelete: vi.fn() }))
vi.mock('../../../services/api', () => ({ default: { get: apiGet, delete: apiDelete } }))
// Google, Slack and GitHub rows come from the sign-in apps list (SignInAppsPanel.test.tsx), shown once inside Built in.
vi.mock('./SignInAppsPanel', () => ({
  SignInAppsPanel: ({ rowsOnly }: { rowsOnly?: boolean }) => <div data-testid="sign-in-rows" data-rows-only={String(!!rowsOnly)} />,
}))

import { CompanyAppsPanel } from './CompanyAppsPanel'
import { useCompanyPageStore } from './companyPageStore'

beforeEach(() => {
  ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  apiGet.mockReset()
  apiDelete.mockReset()
  useCompanyPageStore.setState({ open: true, tab: 'signin', vaultView: 'keys', vaultBrowseCatalog: false, vaultEndpoint: false })
})

async function render() {
  const host = document.createElement('div')
  document.body.appendChild(host)
  await act(async () => {
    createRoot(host).render(<CompanyAppsPanel />)
  })
  return host
}
const button = (host: HTMLElement, text: string) =>
  Array.from(host.querySelectorAll('button')).find(b => b.textContent?.includes(text)) as HTMLButtonElement

it('shows core built-in connections (Google, Slack, GitHub + Brain) and links other MCPs to Vault › MCPs (#8818)', async () => {
  apiGet.mockResolvedValueOnce({
    data: {
      apps: [{ name: 'Notion', needs_company_app: false, ready: true, in_catalog: true }],
      catalog: [{ name: 'Linear', needs_company_app: false }],
      builtins: [
        { name: 'Google', kind: 'sign_in', ready: true },
        { name: 'Slack', kind: 'sign_in', ready: true },
        { name: 'GitHub', kind: 'sign_in', ready: true },
        { name: 'Brain', kind: 'brain', ready: true },
      ],
    },
  })
  const host = await render()
  const rows = host.querySelectorAll('[data-testid="sign-in-rows"]')
  expect(rows.length).toBe(1)
  expect(rows[0].getAttribute('data-rows-only')).toBe('true')
  expect(host.querySelector('[data-testid="company-builtin-Brain"]')?.textContent).toContain('Brain access')
  // Generic MCP picker and Picked-by-you list are moved to Organization › Vault › MCPs.
  expect(host.textContent).not.toContain('Add connection')
  expect(host.textContent).not.toContain('Picked by you')
  expect(host.querySelector('[data-testid="company-connections-vault-link"]')?.textContent).toContain('Vault › MCPs')

  await act(async () => {
    button(host, 'Open Vault › MCPs').click()
  })
  expect(useCompanyPageStore.getState()).toMatchObject({ open: true, tab: 'vault', vaultView: 'mcps' })
  host.remove()
})

it('shows and closes open access requests', async () => {
  apiGet
    .mockResolvedValueOnce({
      data: {
        apps: [],
        catalog: [],
        builtins: [{ name: 'Brain', kind: 'brain', ready: true }],
        requests: [{ id: 'r1', app: 'Brain', person: 'asha', project: 'Launch plan', at: '2026-12-09T00:00:00Z' }],
      },
    })
    .mockResolvedValueOnce({
      data: {
        apps: [],
        catalog: [],
        builtins: [{ name: 'Brain', kind: 'brain', ready: true }],
        requests: [],
      },
    })
  apiDelete.mockResolvedValueOnce({ data: { closed: true } })
  const host = await render()
  const reqRow = host.querySelector('[data-testid="company-app-request-r1"]') as HTMLElement
  expect(reqRow.textContent).toContain('asha asked for Brain from Launch plan')
  await act(async () => {
    button(reqRow, 'Done').click()
  })
  expect(apiDelete).toHaveBeenCalledWith('/api/admin/company-app-requests/r1')
  host.remove()
})
