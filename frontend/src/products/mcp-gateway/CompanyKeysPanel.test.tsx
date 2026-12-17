// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { beforeEach, expect, it, vi } from 'vitest'

const { getCompanyKeys, saveCompanyKey, updateCompanyKeyAccess, deleteCompanyKey, revealGlobalSecret } = vi.hoisted(() => ({
  getCompanyKeys: vi.fn(),
  saveCompanyKey: vi.fn(),
  updateCompanyKeyAccess: vi.fn(),
  deleteCompanyKey: vi.fn(),
  revealGlobalSecret: vi.fn(),
}))

vi.mock('../../api/secrets', () => ({
  secretsApi: {
    getCompanyKeys,
    saveCompanyKey,
    updateCompanyKeyAccess,
    deleteCompanyKey,
    revealGlobalSecret,
    moveCompanyKeys: vi.fn(),
  },
}))

import { CompanyKeysPanel } from './CompanyKeysPanel'

beforeEach(() => {
  ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  getCompanyKeys.mockReset()
  saveCompanyKey.mockReset()
  updateCompanyKeyAccess.mockReset()
  deleteCompanyKey.mockReset()
  revealGlobalSecret.mockReset()
})

it('renders scoped Org/Team/User keys and Add key drawer for admins', async () => {
  getCompanyKeys.mockResolvedValue({
    on: true,
    admin: true,
    keys: ['OPENAI_API_KEY', 'STRIPE_API_KEY'],
    items: [
      { name: 'OPENAI_API_KEY', access: 'organization', audience_label: 'Everyone', updated_by: 'admin' },
      {
        name: 'STRIPE_API_KEY',
        access: 'scoped',
        audience_label: 'Engineering',
        allowed_teams: [{ id: 'cteam_eng', name: 'Engineering' }],
        updated_by: 'admin',
      },
    ],
    available_teams: [{ id: 'cteam_eng', name: 'Engineering' }],
    available_users: [{ id: 'priya', name: 'Priya', email: 'priya@example.com' }],
  })

  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  await act(async () => {
    root.render(<CompanyKeysPanel />)
  })

  expect(host.textContent).toContain('OPENAI_API_KEY')
  expect(host.textContent).toContain('STRIPE_API_KEY')
  expect(host.textContent).toContain('Engineering')
  expect(host.textContent).toContain('Everyone')

  // Open "+ Add key" drawer and switch to Specific teams & people
  const addBtn = Array.from(host.querySelectorAll('button')).find(b => b.textContent?.includes('Add key'))
  expect(addBtn).toBeTruthy()
  await act(async () => {
    addBtn!.click()
  })
  expect(host.textContent).toContain('Specific teams & people')

  // Open inline Access editor on STRIPE_API_KEY
  const accessBtns = Array.from(host.querySelectorAll('button')).filter(b => b.textContent?.trim() === 'Access')
  expect(accessBtns.length).toBe(2)
  await act(async () => {
    accessBtns[1].click()
  })
  expect(host.textContent).toContain('Who can use STRIPE_API_KEY')

  await act(async () => {
    root.unmount()
  })
  host.remove()
})

it('renders a clean read-only list for non-admin members', async () => {
  getCompanyKeys.mockResolvedValue({
    on: true,
    admin: false,
    keys: ['STRIPE_API_KEY'],
    items: [{ name: 'STRIPE_API_KEY', access: 'scoped', audience_label: 'Engineering' }],
  })

  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  await act(async () => {
    root.render(<CompanyKeysPanel />)
  })

  expect(host.textContent).toContain('STRIPE_API_KEY')
  expect(host.textContent).toContain('Ready')
  expect(host.textContent).not.toContain('Add key')
  expect(host.textContent).not.toContain('Manage via chat')

  await act(async () => {
    root.unmount()
  })
  host.remove()
})
