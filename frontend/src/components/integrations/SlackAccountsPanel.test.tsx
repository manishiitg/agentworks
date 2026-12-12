// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

const { apiGet, apiPost } = vi.hoisted(() => ({
  apiGet: vi.fn(),
  apiPost: vi.fn(),
}))

vi.mock('../../services/api', () => ({
  default: { get: apiGet, post: apiPost },
}))
vi.mock('../../stores/useAuthStore', () => ({
  useAuthStore: (selector: (s: { user?: { is_admin?: boolean } }) => unknown) => selector({ user: { is_admin: true } }),
}))

vi.mock('../../stores/useChatStore', () => ({
  useChatStore: (selector: (s: { chatTabs: Record<string, { sessionId: string }> }) => unknown) => selector({ chatTabs: { 'tab-1': { sessionId: 'sess-1' } } }),
}))

import SlackAccountsPanel from './SlackAccountsPanel'

type Row = Record<string, unknown>
const account = (over: Row): Row => ({
  id: 'c-1', owner: 'default', label: 'My Slack account', mine: true, selected: false, connected: true,
  can_add: true, can_detach: false, can_manage: true, can_reconnect: true, ...over,
})
const accounts = (rows: Row[], extra: Row = {}) => ({ data: { can_connect: true, sign_in_ready: true, redirect_uri: 'https://example.com/api/oauth/callback', accounts: rows, ...extra } })

function setInputValue(input: HTMLInputElement, value: string) {
  const setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set
  setter?.call(input, value)
  input.dispatchEvent(new Event('input', { bubbles: true }))
}
const button = (host: HTMLElement, text: string) => Array.from(host.querySelectorAll('button')).find(b => b.textContent?.trim() === text) as HTMLButtonElement | undefined

let host: HTMLDivElement
let root: Root
async function render(onStatus?: (status: string) => void, tabId?: string) {
  host = document.createElement('div')
  document.body.appendChild(host)
  root = createRoot(host)
  await act(async () => { root.render(<SlackAccountsPanel workspacePath="Crew/demo" tabId={tabId} onStatus={onStatus} />) })
}

beforeEach(() => {
  ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  apiGet.mockReset()
  apiPost.mockReset()
})
afterEach(() => {
  act(() => { root?.unmount() })
  host?.remove()
  vi.restoreAllMocks()
})

it('shows one card for the workspace used here, with rare actions in its menu', async () => {
  apiGet.mockResolvedValue(accounts([account({ team_name: 'Acme Workspace', user_name: 'alex', selected: true, can_add: false, can_detach: true })]))
  const onStatus = vi.fn()
  await render(onStatus)

  expect(host.textContent).toContain('Acme Workspace')
  expect(host.textContent).toContain('● Connected · @alex · used in this project')
  expect(onStatus).toHaveBeenLastCalledWith('Using Acme Workspace')
  expect(button(host, 'Sign in with Slack')).toBeUndefined()

  await act(async () => { (host.querySelector('button[aria-label="More for Acme Workspace"]') as HTMLButtonElement).click() })
  const items = Array.from(host.querySelectorAll('[role="menuitem"]')).map(item => item.textContent)
  expect(items).toEqual(['Sign in to another workspace', 'Sign in again', 'Use your own Slack app…', 'Stop using it in this project', 'Disconnect Slack'])
})

it('offers one Sign in with Slack button when nothing is connected', async () => {
  vi.spyOn(window, 'open').mockImplementation(() => null)
  apiGet.mockResolvedValue(accounts([]))
  apiPost.mockResolvedValueOnce({ data: { connection_id: 'c-new', auth_url: 'https://slack.com/oauth/v2_user/authorize?client_id=1.2' } })
  const onStatus = vi.fn()
  await render(onStatus)

  expect(onStatus).toHaveBeenLastCalledWith('Not connected')
  await act(async () => { button(host, 'Sign in with Slack')!.click() })
  expect(apiPost).toHaveBeenCalledWith('/api/integrations/slack/accounts', { action: 'connect', workspace_path: '', connection_id: undefined, connection_owner: undefined }, { connection: undefined })
  expect(host.textContent).toContain('We opened Slack in your default browser')
  expect(button(host, 'Copy sign-in link')).toBeTruthy()
  expect(onStatus).toHaveBeenLastCalledWith('Finish signing in')
})

it('shows a signed-out workspace with Sign in again', async () => {
  apiGet.mockResolvedValue(accounts([account({ connected: false, selected: true, can_add: false })]))
  await render()
  expect(host.textContent).toContain('My Slack account')
  expect(host.textContent).toContain('● Signed out · sign in again to keep using it')
  expect(button(host, 'Sign in again')).toBeTruthy()
})

it('puts the sign-in link inside the card of the workspace it signs in to, and the header never says Using', async () => {
  vi.spyOn(window, 'open').mockImplementation(() => null)
  apiGet.mockResolvedValue(accounts([
    account({ id: 'c-1111aaaa', team_name: 'Acme Corp', selected: true, can_add: false, can_detach: true }),
    account({ id: 'c-2222bbbb', team_name: 'Northstar Labs', connected: false }),
  ]))
  apiPost.mockResolvedValueOnce({ data: { connection_id: 'c-2222bbbb', auth_url: 'https://slack.com/oauth/v2_user/authorize?client_id=9.8' } })
  const onStatus = vi.fn()
  await render(onStatus)
  expect(onStatus).toHaveBeenLastCalledWith('Using Acme Corp')

  await act(async () => { button(host, 'Sign in again')!.click() })
  const box = host.querySelector('[role="group"][aria-label="Sign-in link for Northstar Labs"]')
  expect(box).toBeTruthy()
  expect(box?.textContent).toContain('This link is for Northstar Labs')
  expect(button(box as HTMLElement, 'Copy sign-in link for Northstar Labs')).toBeTruthy()
  expect(host.textContent).toContain('● Signing in…')
  expect(onStatus).toHaveBeenLastCalledWith('Finish signing in')

  await act(async () => { button(box as HTMLElement, 'Cancel')!.click() })
  expect(host.querySelector('[role="group"]')).toBeNull()
  expect(onStatus).toHaveBeenLastCalledWith('Using Acme Corp')
})

it('switches workspaces and connects another with its own Slack app from the menu', async () => {
  apiGet.mockResolvedValue(accounts([
    account({ id: 'c-1111aaaa', team_name: 'Acme Corp', selected: true, can_add: false, can_detach: true }),
    account({ id: 'c-2222bbbb', team_name: 'Northstar Labs' }),
  ]))
  apiPost.mockResolvedValueOnce({ data: { connection_id: 'c-2222bbbb', selected: true, switched: true } })
  apiPost.mockResolvedValueOnce({ data: { connection_id: 'c-3333cccc', message: 'Saved.' } })
  await render()

  await act(async () => { button(host, 'Switch here')!.click() })
  expect(apiPost).toHaveBeenCalledWith('/api/integrations/slack/accounts', { action: 'attach', workspace_path: 'Crew/demo', connection_id: 'c-2222bbbb', connection_owner: 'default' }, { connection: undefined })
  expect(host.textContent).toContain('Switched this project to Northstar Labs.')

  await act(async () => { (host.querySelector('button[aria-label="More for Acme Corp"]') as HTMLButtonElement).click() })
  await act(async () => { button(host, 'Use your own Slack app…')!.click() })
  const form = host.querySelector('form[aria-label="Connect another Slack workspace"]') as HTMLFormElement
  expect(form).toBeTruthy()
  await act(async () => {
    setInputValue(host.querySelector('input[aria-label="Workspace name"]') as HTMLInputElement, 'Bluejay Studio')
    setInputValue(host.querySelector('input[aria-label="Workspace Slack client ID"]') as HTMLInputElement, '999.888')
    setInputValue(host.querySelector('input[type="password"]') as HTMLInputElement, 'example-workspace-secret')
  })
  await act(async () => { form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true })) })
  expect(apiPost).toHaveBeenLastCalledWith('/api/integrations/slack/accounts', {
    action: 'connect', workspace_path: '', connection_id: undefined, connection_owner: undefined,
    label: 'Bluejay Studio', client_id: '999.888', client_secret: 'example-workspace-secret',
  }, { connection: undefined })
})

it('tells people to ask their admin when Slack sign-in is not set up, and still offers their own app', async () => {
  apiGet.mockResolvedValue(accounts([], { sign_in_ready: false }))
  await render()
  expect(host.textContent).toContain('Slack sign-in isn’t set up yet.')
  expect(button(host, 'Set it up')).toBeTruthy()
  expect(button(host, 'Use your own Slack app…')).toBeTruthy()
  expect(button(host, 'Sign in with Slack')).toBeUndefined()
})

it('lets one chat use another of your own workspaces, and only shows the choice with two or more', async () => {
  apiGet.mockImplementation((_url: string, options: { params: Record<string, string> }) => Promise.resolve(accounts([
    account({ id: 'c-1111aaaa', team_name: 'Acme Corp', selected: true, can_add: false, can_detach: true }),
    account({ id: 'c-2222bbbb', team_name: 'Acme Design' }),
  ], options.params.session_id ? { chat_connection_id: '' } : {})))
  apiPost.mockResolvedValueOnce({ data: { connection_id: 'c-2222bbbb', chat_selected: true, scope: 'chat' } })
  await render(undefined, 'tab-1')

  expect(apiGet).toHaveBeenCalledWith('/api/integrations/slack/accounts', { params: { workspace_path: 'Crew/demo', session_id: 'sess-1' }, connection: undefined })
  const picker = host.querySelector('select[aria-label="Slack workspace for this chat"]') as HTMLSelectElement
  expect(picker).toBeTruthy()
  expect(Array.from(picker.options).map(option => option.textContent)).toEqual(['Same as project (Acme Corp)', 'Acme Design'])

  await act(async () => {
    picker.value = 'c-2222bbbb'
    picker.dispatchEvent(new Event('change', { bubbles: true }))
  })
  expect(apiPost).toHaveBeenCalledWith('/api/integrations/slack/accounts', { action: 'attach', scope: 'chat', session_id: 'sess-1', connection_id: 'c-2222bbbb' }, { connection: undefined })
  expect(host.textContent).toContain('This chat now uses Acme Design. Other chats, schedules and Watchers keep Acme Corp.')
})

it('hides the chat choice with only one workspace', async () => {
  apiGet.mockResolvedValue(accounts([account({ team_name: 'Acme Corp', selected: true, can_add: false })]))
  await render(undefined, 'tab-1')
  expect(host.querySelector('select[aria-label="Slack workspace for this chat"]')).toBeNull()
})

it('offers Refresh on a workspace with a problem and shows when it works again', async () => {
  apiGet.mockResolvedValue(accounts([account({ team_name: 'Acme Corp', selected: true, can_add: false, problem: 'signed in to Slack, but Slack has not allowed this app to use its tools yet' })]))
  apiPost.mockResolvedValueOnce({ data: { connection_id: 'c-1', refreshed: true, message: 'Slack is working now.' } })
  await render()
  await act(async () => { button(host, 'Refresh')!.click() })
  expect(apiPost).toHaveBeenCalledWith('/api/integrations/slack/accounts', { action: 'refresh', workspace_path: '', connection_id: 'c-1', connection_owner: 'default' }, { connection: undefined })
  expect(host.textContent).toContain('Slack is working now.')
})

it('shows Make default for other workspaces and Turn on when Slack is turned off here (#7447)', async () => {
  apiGet.mockResolvedValue(accounts([
    account({ id: 'c-1', team_name: 'Acme Corp', selected: true, default_for_all: true, can_add: false, can_detach: true }),
    account({ id: 'c-2', team_name: 'Acme Design', default_for_all: false }),
  ]))
  apiPost.mockResolvedValueOnce({ data: { default_connection_id: 'c-2', message: 'This Slack workspace is now your default across all projects.' } })
  await render()
  expect(host.textContent).toContain('● Connected · all projects')
  await act(async () => { button(host, 'Make default')!.click() })
  expect(apiPost).toHaveBeenCalledWith('/api/integrations/slack/accounts', { action: 'set_default', workspace_path: '', connection_id: 'c-2', connection_owner: 'default' }, { connection: undefined })

  apiGet.mockResolvedValue(accounts([
    account({ id: 'c-1', team_name: 'Acme Corp', selected: false, default_for_all: true }),
  ], { project_off: true }))
  apiPost.mockResolvedValueOnce({ data: { project_off: false, message: 'Slack is back on in this project.' } })
  await render()
  expect(host.textContent).toContain('Slack off in this project')
  await act(async () => { button(host, 'Turn on')!.click() })
  expect(apiPost).toHaveBeenCalledWith('/api/integrations/slack/accounts', { action: 'project_on', workspace_path: 'Crew/demo', connection_id: undefined, connection_owner: undefined }, { connection: undefined })
})
