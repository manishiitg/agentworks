// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { beforeEach, expect, it, vi } from 'vitest'

const { apiGet, apiPut, apiDelete } = vi.hoisted(() => ({ apiGet: vi.fn(), apiPut: vi.fn(), apiDelete: vi.fn() }))
vi.mock('../../../services/api', () => ({ default: { get: apiGet, put: apiPut, delete: apiDelete } }))
// The company Vault table reads on its own (CompanyVaultSharedTable.test.tsx); kept out of these request sequences.
vi.mock('./CompanyVaultSharedTable', () => ({ CompanyVaultSharedTable: () => null }))
// Google, Slack and GitHub rows come from the sign-in apps list (SignInAppsPanel.test.tsx), shown once inside Built in.
vi.mock('./SignInAppsPanel', () => ({ SignInAppsPanel: ({ rowsOnly }: { rowsOnly?: boolean }) => <div data-testid="sign-in-rows" data-rows-only={String(!!rowsOnly)}/> }))
vi.mock('../../../components/ui/ConfirmationDialog', () => ({
  default: ({ isOpen, onConfirm, title }: { isOpen: boolean; onConfirm: () => void; title: string }) =>
    isOpen ? <div role="dialog"><p>{title}</p><button type="button" onClick={onConfirm}>Confirm remove</button></div> : null,
}))

import { CompanyAppsPanel } from './CompanyAppsPanel'

const REDIRECT = 'https://agents.example.com/api/oauth/callback'
const list = (apps: unknown[], catalog: unknown[] = []) => ({ data: { redirect_uri: REDIRECT, apps, catalog } })

beforeEach(() => {
  ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  apiGet.mockReset(); apiPut.mockReset(); apiDelete.mockReset()
})

async function render() {
  const host = document.createElement('div')
  document.body.appendChild(host)
  await act(async () => { createRoot(host).render(<CompanyAppsPanel />) })
  return host
}
const button = (host: HTMLElement, text: string) => Array.from(host.querySelectorAll('button')).find(b => b.textContent?.includes(text)) as HTMLButtonElement
function setInputValue(input: HTMLInputElement, value: string) {
  Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set?.call(input, value)
  input.dispatchEvent(new Event('input', { bubbles: true }))
}

it('adds an app from the picker and says it now shows in every project', async () => {
  apiGet.mockResolvedValueOnce(list([], [{ name: 'Linear', needs_company_app: false }, { name: 'Asana', needs_company_app: true }]))
    .mockResolvedValueOnce(list([{ name: 'Linear', needs_company_app: false, ready: true, in_catalog: true }], [{ name: 'Asana', needs_company_app: true }]))
  apiPut.mockResolvedValueOnce({ data: { added: 'Linear' } })
  const host = await render()
  expect(host.textContent).toContain('No connections yet')
  await act(async () => { button(host, 'Add connection').click() })
  expect(host.textContent).toContain('Ready right away')
  expect(host.textContent).toContain('Needs an organization app')
  await act(async () => { button(host, 'Linear').click() })
  expect(apiPut).toHaveBeenCalledWith('/api/admin/company-apps/Linear')
  expect(host.textContent).toContain('Linear added. It now shows in every project’s Connections list.')
  expect((host.querySelector('[data-testid="company-app-Linear"]') as HTMLElement).textContent).toContain('Nothing to set up')
})

it('sets up a company app inline and removes an app after confirming', async () => {
  apiGet.mockResolvedValueOnce(list([{ name: 'Asana', needs_company_app: true, app_key: 'asana', ready: false, in_catalog: true }]))
    .mockResolvedValueOnce(list([{ name: 'Asana', needs_company_app: true, app_key: 'asana', ready: true, in_catalog: true }]))
    .mockResolvedValueOnce(list([]))
  apiPut.mockResolvedValueOnce({ data: { saved: 'asana' } })
  apiDelete.mockResolvedValueOnce({ data: { removed: true } })
  const host = await render()
  const row = host.querySelector('[data-testid="company-app-Asana"]') as HTMLElement
  expect(row.textContent).toContain('Needs setup')
  await act(async () => { button(row, 'Set up').click() })
  expect(host.textContent).toContain(REDIRECT)
  await act(async () => { setInputValue(host.querySelector('input[aria-label="Asana client ID"]') as HTMLInputElement, 'asana-id') })
  const secret = host.querySelector('input[type="password"]') as HTMLInputElement
  await act(async () => { setInputValue(secret, 'example-secret') })
  await act(async () => { button(host, 'Save Asana app').click() })
  expect(apiPut).toHaveBeenCalledWith('/api/admin/mcp-apps/asana', { client_id: 'asana-id', client_secret: 'example-secret' })
  expect(host.textContent).toContain('Asana app saved. People can now connect Asana in any project.')
  expect(host.textContent).not.toContain('example-secret')
  await act(async () => { button(host, 'Remove').click() })
  await act(async () => { button(host, 'Confirm remove').click() })
  expect(apiDelete).toHaveBeenCalledWith('/api/admin/company-apps/Asana')
  expect(host.textContent).toContain('Accounts people already connected keep working.')
})

// Owner, 9 Dec: a company app can be one company account from the company Vault, and people's asks for access
// (Brain, company accounts) wait here for an admin.
it('makes an app one company account from the company Vault and closes access requests', async () => {
  apiGet.mockImplementation(async (url: string) => url === '/api/admin/company-apps-vault'
    ? { data: { items: [{ kind: 'mcp', id: 'c1', label: 'Sentry · company' }, { kind: 'shared_secret', id: 'DATADOG_API_KEY', label: 'DATADOG_API_KEY' }] } }
    : { data: { redirect_uri: REDIRECT, catalog: [], apps: [{ name: 'Sentry', needs_company_app: false, ready: true, in_catalog: true }],
      builtins: [{ name: 'Brain', kind: 'brain', ready: true }], requests: [{ id: 'r1', app: 'Brain', person: 'asha', project: 'Launch plan', at: '2026-12-09T00:00:00Z' }] } })
  apiPut.mockResolvedValue({ data: { added: 'Sentry' } })
  apiDelete.mockResolvedValue({ data: { closed: true } })
  const host = await render()
  expect(host.querySelector('[data-testid="company-builtin-Brain"]')?.textContent).toContain('Brain access')
  expect(host.querySelector('[data-testid="company-app-request-r1"]')?.textContent).toContain('asha asked for Brain from Launch plan')
  const row = host.querySelector('[data-testid="company-app-Sentry"]') as HTMLElement
  expect(row.textContent).toContain('Each person signs in')
  await act(async () => { button(row, 'Who signs in').click() })
  await act(async () => { (row.querySelectorAll('input[type="radio"]')[1] as HTMLInputElement).click() })
  const select = await vi.waitFor(() => row.querySelector('select[aria-label="Organization Vault item"]') as HTMLSelectElement)
  await act(async () => { select.value = 'mcp:c1'; select.dispatchEvent(new Event('change', { bubbles: true })) })
  await act(async () => { button(row, 'Save').click() })
  expect(apiPut).toHaveBeenCalledWith('/api/admin/company-apps/Sentry', { signs_in: 'company', vault_kind: 'mcp', vault_item: 'c1' })
  expect(host.textContent).toContain('Sentry now uses one organization account (Sentry · company)')
  await act(async () => { button(host.querySelector('[data-testid="company-app-request-r1"]') as HTMLElement, 'Done').click() })
  expect(apiDelete).toHaveBeenCalledWith('/api/admin/company-app-requests/r1')
})

it('lists each built-in app once, with one Add connection button (#7339)', async () => {
  apiGet.mockResolvedValueOnce({ data: { redirect_uri: REDIRECT, apps: [], catalog: [],
    builtins: [{ name: 'Google', kind: 'google', ready: false }, { name: 'Slack', kind: 'slack', ready: true }, { name: 'Brain', kind: 'brain', ready: true }] } })
  const host = await render()
  const rows = host.querySelectorAll('[data-testid="sign-in-rows"]')
  expect(rows.length).toBe(1)
  expect(rows[0].getAttribute('data-rows-only')).toBe('true')
  expect(host.querySelector('[data-testid="company-builtin-Google"]')).toBeNull()
  expect(host.querySelector('[data-testid="company-builtin-Slack"]')).toBeNull()
  expect(host.querySelector('[data-testid="company-builtin-Brain"]')).toBeTruthy()
  expect(host.textContent).not.toContain('Sign-in apps tab')
  expect(Array.from(host.querySelectorAll('button')).filter(b => b.textContent === 'Add connection').length).toBe(1)
})
