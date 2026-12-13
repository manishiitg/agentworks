// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { beforeEach, expect, it, vi } from 'vitest'

const { apiGet } = vi.hoisted(() => ({ apiGet: vi.fn() }))
vi.mock('../../../services/api', () => ({ default: { get: apiGet } }))

import { CompanyVaultSharedTable } from './CompanyVaultSharedTable'

beforeEach(() => {
  ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  apiGet.mockReset()
})

async function render() {
  const host = document.createElement('div')
  document.body.appendChild(host)
  await act(async () => { createRoot(host).render(<CompanyVaultSharedTable/>) })
  return host
}

// Owner, 9 Dec: admins see what each company Vault item is shared with, so they can check what people will see.
it('lists each company Vault item with its groups and people', async () => {
  apiGet.mockResolvedValue({ data: { available: true, items: [
    { kind: 'mcp', id: 'c-linear', name: 'Linear', groups: ['Engineering', 'Payments'], people: 3 },
    { kind: 'shared_secret', id: 'OPENAI_API_KEY', name: 'OPENAI_API_KEY', groups: [], people: 0, everyone: true },
  ] } })
  const host = await render()
  expect(apiGet).toHaveBeenCalledWith('/api/admin/company-apps-vault-shared')
  expect(host.querySelector('[data-testid="company-vault-shared-admin-c-linear"]')?.textContent).toBe('LinearconnectionEngineering, Payments3')
  expect(host.querySelector('[data-testid="company-vault-shared-admin-OPENAI_API_KEY"]')?.textContent).toContain('Everyone · organization key')
})

it('shows nothing when this admin cannot read the company Vault', async () => {
  apiGet.mockResolvedValue({ data: { available: false, items: [] } })
  const host = await render()
  expect(host.textContent).toBe('')
})
