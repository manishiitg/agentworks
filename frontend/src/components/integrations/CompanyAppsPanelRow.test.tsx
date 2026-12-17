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
  localStorage.clear()
})

function Panel({ onMore }: { onMore: () => void }) {
  const companyApps = useCompanyApps('Crew/demo')
  return <CompanyAppsPanelRow companyApps={companyApps} onOpenConnections={onMore} openKey="test.company-apps-open"/>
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
    { name: 'Slack', state: 'connected' },
    { name: 'Google', state: 'connected' },
    { name: 'GitHub', state: 'connected' },
  ] } })
  apiPost.mockResolvedValue({ data: {} })
  const more = vi.fn()
  const host = await render(more)
  // Folded by default (owner, 9 Dec): one line with connected/total; a click opens it and is remembered.
  expect(host.textContent).toContain('Organization')
  expect(host.textContent).toContain('4 of 9')
  expect(host.textContent).not.toContain('4 of 9 connected')
  expect(host.textContent).toContain('4 to connect')
  expect(host.querySelector('[data-testid="company-app-panel-Jam"]')).toBeNull()
  await act(async () => { (host.querySelector('[aria-expanded="false"]') as HTMLButtonElement).click() })
  expect(localStorage.getItem('test.company-apps-open')).toBe('1')
  expect(host.querySelector('[data-testid="company-app-panel-Jam"]')?.textContent).toContain('Connect')
  expect(host.querySelector('[data-testid="company-app-panel-Notion"]')?.textContent).toContain('Sign in')
  // Connected apps are listed after the ones needing the person (teammate, 9 Dec), without a button.
  expect(host.querySelector('[data-testid="company-app-panel-Sentry"]')?.textContent).toContain('Connected')
  expect(host.querySelector('[data-testid="company-app-panel-Sentry"] button')).toBeNull()
  expect(host.querySelector('[data-testid="company-app-panel-Linear"]')).toBeNull()
  await act(async () => { button(host, '+2 more').click() })
  expect(more).toHaveBeenCalled()
  await act(async () => { button(host, 'Hide organization on this panel').click() })
  expect(apiPost).toHaveBeenCalledWith('/api/company-apps/view', { panel_hidden: true })
  expect(host.querySelector('[data-testid="company-apps-panel-row"]')).toBeNull()
})

it('shows nothing when no app is connected or needs the person', async () => {
  apiGet.mockResolvedValue({ data: { collapsed: false, panel_hidden: false, to_connect: 0, apps: [{ name: 'Jam', state: 'waiting_for_admin' }] } })
  const host = await render()
  expect(host.textContent).toBe('')
})

// Owner, 9 Dec: Brain and company accounts — people without access ask an admin; a company account needs no sign-in.
it('offers Ask for access and shows a company account as such', async () => {
  apiGet.mockResolvedValue({ data: { collapsed: false, panel_hidden: false, to_connect: 1, apps: [
    { name: 'Brain', state: 'ask_access', needs_you: true },
    { name: 'Sentry', state: 'connected', company_account: true },
  ] } })
  apiPost.mockResolvedValue({ data: { name: 'Brain', asked: true, message: 'Asked. An administrator sees it in Organization › Connections.' } })
  const host = await render()
  await act(async () => { (host.querySelector('[aria-expanded="false"]') as HTMLButtonElement).click() })
  expect(host.querySelector('[data-testid="company-app-panel-Sentry"]')?.textContent).toContain('Connected · organization account')
  // Brain shows its own product mark, not a "B" initial tile (owner, 9 Dec).
  const brain = host.querySelector('[data-testid="company-app-panel-Brain"]') as HTMLElement
  expect(brain.querySelector('svg.lucide-brain')).toBeTruthy()
  expect(brain.querySelector('span[aria-hidden="true"]')?.textContent).toBe('')
  await act(async () => { button(host, 'Ask for access').click() })
  expect(apiPost).toHaveBeenCalledWith('/api/company-apps/connect', { workspace_path: 'Crew/demo', name: 'Brain' })
  expect(host.textContent).toContain('Asked. An administrator sees it in Organization › Connections.')
})

it('shows a copy-link icon next to Finish signing in for Google and logs without the URL', async () => {
  const authUrl = 'https://accounts.google.com/o/oauth2/v2/auth?state=secret-token-123'
  apiGet.mockResolvedValue({ data: { collapsed: false, panel_hidden: false, to_connect: 1, apps: [
    { name: 'Google', state: 'connect', needs_you: true },
  ] } })
  apiPost.mockResolvedValueOnce({ data: { name: 'Google', auth_url: authUrl, connection_id: 'gmail_001' } })
  const opened = vi.spyOn(window, 'open').mockReturnValue(null)
  const writeText = vi.fn().mockResolvedValue(undefined)
  Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })
  const info = vi.spyOn(console, 'info').mockImplementation(() => {})
  const host = await render()
  await act(async () => { (host.querySelector('[aria-expanded="false"]') as HTMLButtonElement).click() })
  await act(async () => { button(host, 'Connect').click() })
  const googleRow = host.querySelector('[data-testid="company-app-panel-Google"]') as HTMLElement
  expect(googleRow.textContent).toContain('Finish signing in…')
  const copyBtn = button(googleRow, 'Copy Google sign-in link')
  expect(copyBtn).toBeTruthy()
  await act(async () => { copyBtn.click() })
  expect(writeText).toHaveBeenCalledWith(authUrl)
  expect(copyBtn.getAttribute('title')).toBe('Link copied')
  expect(info).toHaveBeenCalledWith('[GOOGLE_CONNECT] event=link_copied', { surface: 'organization_panel' })
  expect(JSON.stringify(info.mock.calls)).not.toContain('secret-token-123')
  opened.mockRestore()
  info.mockRestore()
})

it('shows linked Vault key badge and mentions linked key when connected (#8818)', async () => {
  apiGet.mockResolvedValue({ data: { collapsed: false, panel_hidden: false, to_connect: 1, apps: [
    { name: 'Sentry', state: 'connect', needs_you: true, linked_key: 'SENTRY_AUTH_TOKEN' },
  ] } })
  apiPost.mockResolvedValueOnce({ data: { name: 'Sentry', connected: true, linked_key: 'SENTRY_AUTH_TOKEN' } })
  const host = await render()
  await act(async () => { (host.querySelector('[aria-expanded="false"]') as HTMLButtonElement).click() })
  const sentryRow = host.querySelector('[data-testid="company-app-panel-Sentry"]') as HTMLElement
  expect(sentryRow.textContent).toContain('Key: SENTRY_AUTH_TOKEN')
  await act(async () => { button(sentryRow, 'Connect').click() })
  expect(host.textContent).toContain('Linked key SENTRY_AUTH_TOKEN was also attached.')
})
