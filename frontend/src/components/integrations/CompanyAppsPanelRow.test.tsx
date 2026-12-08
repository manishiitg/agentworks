// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { beforeEach, expect, it, vi } from 'vitest'

const { apiGet, apiPost } = vi.hoisted(() => ({ apiGet: vi.fn(), apiPost: vi.fn() }))
vi.mock('../../services/api', () => ({ default: { get: apiGet, post: apiPost } }))

import { CompanyAppsPanelRow } from './CompanyAppsPanelRow'
import { useCompanyApps } from './useCompanyApps'

beforeEach(() => {
  ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  apiGet.mockReset(); apiPost.mockReset()
})

function Panel({ onMore }: { onMore: () => void }) {
  const companyApps = useCompanyApps('Crew/demo')
  return <CompanyAppsPanelRow companyApps={companyApps} onOpenConnections={onMore}/>
}
async function render(onMore = () => {}) {
  const host = document.createElement('div')
  document.body.appendChild(host)
  await act(async () => { createRoot(host).render(<Panel onMore={onMore}/>) })
  return host
}
const button = (host: HTMLElement, text: string) => Array.from(host.querySelectorAll('button')).find(b => b.textContent === text || b.getAttribute('aria-label') === text) as HTMLButtonElement

// Owner's pick A (8 Dec): the panel lists only the apps the server says need this person, with one click each.
it('lists the apps that need the person and hides the row for them only', async () => {
  apiGet.mockResolvedValue({ data: { collapsed: false, panel_hidden: false, to_connect: 4, apps: [
    { name: 'Jam', state: 'connect', needs_you: true },
    { name: 'Notion', state: 'sign_in_again', needs_you: true },
    { name: 'Sentry', state: 'connected' },
    { name: 'Linear', state: 'waiting_for_admin' },
    { name: 'Figma', state: 'connect', needs_you: true },
    { name: 'Asana', state: 'use_here', needs_you: true },
  ] } })
  apiPost.mockResolvedValue({ data: {} })
  const more = vi.fn()
  const host = await render(more)
  expect(host.textContent).toContain('4 to connect')
  expect(host.querySelector('[data-testid="company-app-panel-Jam"]')?.textContent).toContain('Connect')
  expect(host.querySelector('[data-testid="company-app-panel-Notion"]')?.textContent).toContain('Sign in')
  expect(host.querySelector('[data-testid="company-app-panel-Sentry"]')).toBeNull()
  expect(host.querySelector('[data-testid="company-app-panel-Linear"]')).toBeNull()
  await act(async () => { button(host, '+1 more').click() })
  expect(more).toHaveBeenCalled()
  await act(async () => { button(host, 'Hide company apps on this panel').click() })
  expect(apiPost).toHaveBeenCalledWith('/api/company-apps/view', { panel_hidden: true })
  expect(host.querySelector('[data-testid="company-apps-panel-row"]')).toBeNull()
})

it('shows nothing when no app needs the person', async () => {
  apiGet.mockResolvedValue({ data: { collapsed: false, panel_hidden: false, to_connect: 0, apps: [{ name: 'Jam', state: 'connected' }] } })
  const host = await render()
  expect(host.textContent).toBe('')
})
