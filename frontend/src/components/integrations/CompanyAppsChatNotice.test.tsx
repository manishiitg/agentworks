// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { beforeEach, expect, it, vi } from 'vitest'

const { apiGet, apiPost } = vi.hoisted(() => ({ apiGet: vi.fn(), apiPost: vi.fn() }))
vi.mock('../../services/api', () => ({ default: { get: apiGet, post: apiPost } }))

import { CompanyAppsChatNotice, OPEN_COMPANY_APP_SETUP_EVENT, type CompanyAppSetupRequest } from './CompanyAppsChatNotice'
import { usePanelSwitcherStore } from '../../stores/usePanelSwitcherStore'
import { SIGN_IN_WAIT_MS } from './useCompanyApps'

beforeEach(() => {
  ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  apiGet.mockReset(); apiPost.mockReset()
  localStorage.clear()
  usePanelSwitcherStore.setState({ entries: {} })
  vi.useRealTimers()
})

async function render() {
  const host = document.createElement('div')
  document.body.appendChild(host)
  await act(async () => { createRoot(host).render(<CompanyAppsChatNotice workspacePath="Crew/demo"><p data-testid="next-notice">next</p></CompanyAppsChatNotice>) })
  return host
}
const button = (host: HTMLElement, text: string) => Array.from(host.querySelectorAll('button')).find(b => b.textContent === text || b.getAttribute('aria-label') === text) as HTMLButtonElement

// Owner, 14 Dec: organization apps (not Brain) show in the chat like plugins and Team onboarding, with one-click Connect.
it('offers the organization apps the person has not connected, without Brain', async () => {
  apiGet.mockResolvedValue({ data: { collapsed: false, panel_hidden: false, to_connect: 3, apps: [
    { name: 'Brain', state: 'use_here', needs_you: true },
    { name: 'Slack', state: 'connect', needs_you: true, opens: 'mcp:slack-account' },
    { name: 'Google', state: 'connect', needs_you: true, opens: 'mcp:gmail' },
    { name: 'Sentry', state: 'connected' },
    { name: 'Linear', state: 'waiting_for_admin' },
  ] } })
  const host = await render()
  const notice = host.querySelector('[data-testid="company-apps-chat-notice"]') as HTMLElement
  expect(notice.textContent).toContain('Your organization uses Slack and Google')
  expect(button(host, 'Connect Slack')).toBeTruthy()
  expect(button(host, 'Connect Google')).toBeTruthy()
  expect(notice.textContent).not.toContain('Brain')
  expect(notice.textContent).not.toContain('Linear')
  // One notice at a time: the next one waits.
  expect(host.querySelector('[data-testid="next-notice"]')).toBeNull()

  // Slack connects in the project's own setup screen, opened by the panel.
  apiPost.mockResolvedValue({ data: { name: 'Slack', open: 'mcp:slack-account' } })
  const opened: string[] = []
  const panel = (event: Event) => { const detail = (event as CustomEvent<CompanyAppSetupRequest>).detail; detail.handled = true; opened.push(detail.screen) }
  window.addEventListener(OPEN_COMPANY_APP_SETUP_EVENT, panel)
  await act(async () => { button(host, 'Connect Slack').click() })
  window.removeEventListener(OPEN_COMPANY_APP_SETUP_EVENT, panel)
  expect(apiPost).toHaveBeenCalledWith('/api/company-apps/connect', { workspace_path: 'Crew/demo', name: 'Slack' })
  expect(opened).toEqual(['mcp:slack-account'])
})

it('says where to connect when no panel can open the setup screen', async () => {
  apiGet.mockResolvedValue({ data: { collapsed: false, panel_hidden: false, to_connect: 1, apps: [{ name: 'Slack', state: 'connect', needs_you: true }] } })
  apiPost.mockResolvedValue({ data: { name: 'Slack', open: 'mcp:slack-account' } })
  const host = await render()
  await act(async () => { button(host, 'Connect Slack').click() })
  expect(host.querySelector('[role="alert"]')?.textContent).toContain('Connections › Slack')
})

it('dismisses for this project until a new app needs the person', async () => {
  apiGet.mockResolvedValue({ data: { collapsed: false, panel_hidden: false, to_connect: 1, apps: [{ name: 'Slack', state: 'connect', needs_you: true }] } })
  const host = await render()
  await act(async () => { button(host, 'Dismiss organization apps notice').click() })
  expect(host.querySelector('[data-testid="company-apps-chat-notice"]')).toBeNull()
  expect(host.querySelector('[data-testid="next-notice"]')).toBeTruthy()

  apiGet.mockResolvedValue({ data: { collapsed: false, panel_hidden: false, to_connect: 2, apps: [
    { name: 'Slack', state: 'connect', needs_you: true },
    { name: 'Notion', state: 'connect', needs_you: true },
  ] } })
  const again = await render()
  expect(again.querySelector('[data-testid="company-apps-chat-notice"]')?.textContent).toContain('Slack and Notion')
})

it('shows the next notice when nothing needs the person', async () => {
  apiGet.mockResolvedValue({ data: { collapsed: false, panel_hidden: false, to_connect: 0, apps: [{ name: 'Slack', state: 'connected' }, { name: 'Brain', state: 'ask_access', needs_you: true }] } })
  const host = await render()
  expect(host.querySelector('[data-testid="company-apps-chat-notice"]')).toBeNull()
  expect(host.querySelector('[data-testid="next-notice"]')).toBeTruthy()
})

// Gap from the MCP install review (14 Dec): with another screen open on the right, Connect opened nothing.
it('opens the setup screen from the toolbar when the project panel is not showing', async () => {
  apiGet.mockResolvedValue({ data: { collapsed: false, panel_hidden: false, to_connect: 1, apps: [{ name: 'Slack', state: 'connect', needs_you: true }] } })
  apiPost.mockResolvedValue({ data: { name: 'Slack', open: 'mcp:slack-account' } })
  const open = vi.fn()
  usePanelSwitcherStore.getState().register('work', { panels: [{ id: 'mcp:slack-account', label: 'Slack' }], open })
  usePanelSwitcherStore.getState().setToolbarMinimized(true)
  const host = await render()
  await act(async () => { button(host, 'Connect Slack').click() })
  expect(open).toHaveBeenCalledWith('mcp:slack-account')
  expect(usePanelSwitcherStore.getState().toolbarMinimized).toBe(false)
  expect(host.querySelector('[role="alert"]')).toBeNull()
})

// Gap from the MCP install review (14 Dec): a sign-in left unfinished said "Finish signing in…" for good.
it('goes back to Connect when a sign-in is left unfinished', async () => {
  vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'Date'] })
  apiGet.mockResolvedValue({ data: { collapsed: false, panel_hidden: false, to_connect: 1, apps: [{ name: 'Notion', state: 'connect', needs_you: true }] } })
  apiPost.mockResolvedValue({ data: { name: 'Notion', auth_url: 'https://example.com/sign-in' } })
  const opened = vi.spyOn(window, 'open').mockReturnValue(null)
  const host = await render()
  await act(async () => { button(host, 'Connect Notion').click() })
  expect(button(host, 'Finish signing in…')).toBeTruthy()
  // Still open: the button can start a new sign-in.
  expect(button(host, 'Finish signing in…').disabled).toBe(false)
  await act(async () => { vi.advanceTimersByTime(SIGN_IN_WAIT_MS + 10_000) })
  expect(button(host, 'Connect Notion')).toBeTruthy()
  expect(host.textContent).toContain('Sign-in wasn’t finished')
  opened.mockRestore()
})
