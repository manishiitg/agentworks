// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { beforeEach, expect, it, vi } from 'vitest'

const { companyKeyNotices } = vi.hoisted(() => ({
  companyKeyNotices: vi.fn(),
}))

vi.mock('../../api/secrets', () => ({
  secretsApi: {
    companyKeyNotices,
  },
}))

import { CompanySecretBanner } from './CompanySecretBanner'

beforeEach(() => {
  ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  companyKeyNotices.mockReset()
})

it('falls through to children when there are no pending key notices', async () => {
  companyKeyNotices.mockResolvedValue({ notices: [] })
  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  await act(async () => {
    root.render(
      <CompanySecretBanner workspacePath="Crew/demo" project="proj-1">
        <div data-testid="fallback">Next notice</div>
      </CompanySecretBanner>,
    )
  })
  expect(host.querySelector('[data-testid="fallback"]')?.textContent).toBe('Next notice')
  await act(async () => {
    root.unmount()
  })
  host.remove()
})

it('shows one compact banner with +more picker and clears on Use all', async () => {
  companyKeyNotices
    .mockResolvedValueOnce({
      notices: [
        { notice_id: 'available:STRIPE_API_KEY:1', kind: 'available', name: 'STRIPE_API_KEY', audience: 'Engineering', updated_by: 'admin', revision: 1 },
        { notice_id: 'available:OPENAI_API_KEY:2', kind: 'available', name: 'OPENAI_API_KEY', audience: 'Everyone', updated_by: 'admin', revision: 2 },
      ],
    })
    .mockResolvedValueOnce({ notices: [] })

  const onChanged = vi.fn()
  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  await act(async () => {
    root.render(
      <CompanySecretBanner workspacePath="Crew/demo" project="proj-1" onChanged={onChanged}>
        <div data-testid="fallback">Next notice</div>
      </CompanySecretBanner>,
    )
  })

  expect(host.textContent).toContain('STRIPE_API_KEY')
  expect(host.textContent).toContain('+1 more')
  expect(host.querySelector('[data-testid="fallback"]')).toBeNull()

  const useAll = Array.from(host.querySelectorAll('button')).find(b => b.textContent?.includes('Use all (2)'))
  expect(useAll).toBeTruthy()
  await act(async () => {
    useAll!.click()
  })

  expect(companyKeyNotices).toHaveBeenLastCalledWith({
    workspace_path: 'Crew/demo',
    project: 'proj-1',
    apply_all: true,
  })
  expect(onChanged).toHaveBeenCalled()
  expect(host.querySelector('[data-testid="fallback"]')?.textContent).toBe('Next notice')

  await act(async () => {
    root.unmount()
  })
  host.remove()
})

it('shows amber notice when a key was removed from Organization Vault', async () => {
  companyKeyNotices.mockResolvedValue({
    notices: [
      { notice_id: 'removed:LEGACY_KEY:3', kind: 'removed', name: 'LEGACY_KEY', audience: 'Organization Vault', revision: 3 },
    ],
  })

  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  await act(async () => {
    root.render(<CompanySecretBanner workspacePath="Crew/demo" project="proj-1" />)
  })

  expect(host.querySelector('[data-testid="company-secret-banner-removed"]')).toBeTruthy()
  expect(host.textContent).toContain('LEGACY_KEY was removed from Organization Vault')

  await act(async () => {
    root.unmount()
  })
  host.remove()
})
