// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { beforeEach, expect, it, vi } from 'vitest'

const { apiGet, apiPut, apiDelete } = vi.hoisted(() => ({ apiGet: vi.fn(), apiPut: vi.fn(), apiDelete: vi.fn() }))
vi.mock('../../../services/api', () => ({ default: { get: apiGet, put: apiPut, delete: apiDelete } }))
vi.mock('../../../components/ui/ConfirmationDialog', () => ({
  default: ({ isOpen, onConfirm, title, message }: { isOpen: boolean; onConfirm: () => void; title: string; message: string }) =>
    isOpen ? <div role="dialog"><p>{title}</p><p>{message}</p><button type="button" onClick={onConfirm}>Confirm remove</button></div> : null,
}))

import { SignInAppsPanel } from './SignInAppsPanel'
import { parseGoogleClientFile } from './signInApps'

const REDIRECT = 'https://agents.example.com/api/oauth/callback'
const setup = (apps: unknown[]) => ({ data: { redirect_uri: REDIRECT, apps } })

beforeEach(() => {
  ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  apiGet.mockReset(); apiPut.mockReset(); apiDelete.mockReset()
})

async function render() {
  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  await act(async () => { root.render(<SignInAppsPanel />) })
  return host
}
const button = (host: HTMLElement, text: string) => Array.from(host.querySelectorAll('button')).find(b => b.textContent === text) as HTMLButtonElement
function setInputValue(input: HTMLInputElement, value: string) {
  Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set?.call(input, value)
  input.dispatchEvent(new Event('input', { bubbles: true }))
}

it('lists Google and Slack, says which was set during deployment, and never asks for a file to be uploaded by people', async () => {
  apiGet.mockResolvedValueOnce(setup([
    { key: 'google', configured: true, client_id: 'a.apps.googleusercontent.com', set_during_deploy: true, updated_at: '2026-12-01T00:00:00Z' },
    { key: 'slack', configured: false, scopes: ['chat:write'] },
  ]))
  const host = await render()
  const google = host.querySelector('[data-testid="sign-in-app-google"]') as HTMLElement
  const slack = host.querySelector('[data-testid="sign-in-app-slack"]') as HTMLElement
  expect(google.textContent).toContain('Ready')
  expect(google.textContent).toContain('Set during deployment')
  expect(slack.textContent).toContain('Not set up')
  expect(button(slack, 'Set up')).toBeTruthy()
  expect(button(google, 'Change')).toBeTruthy()
})

it('saves the Google app from the downloaded client file without showing the secret', async () => {
  apiGet.mockResolvedValueOnce(setup([{ key: 'google', configured: false }, { key: 'slack', configured: false }]))
    .mockResolvedValueOnce(setup([{ key: 'google', configured: true, client_id: 'new.apps.googleusercontent.com' }, { key: 'slack', configured: false }]))
  apiPut.mockResolvedValueOnce({ data: { saved: 'google' } })
  const host = await render()
  await act(async () => { button(host.querySelector('[data-testid="sign-in-app-google"]') as HTMLElement, 'Set up').click() })
  expect(host.textContent).toContain(REDIRECT)
  const file = new File([JSON.stringify({ web: { client_id: 'new.apps.googleusercontent.com', client_secret: 'example-secret', project_id: 'demo' } })], 'client_secret_1.json', { type: 'application/json' })
  const input = host.querySelector('input[aria-label="Google client file"]') as HTMLInputElement
  Object.defineProperty(input, 'files', { value: [file], configurable: true })
  await act(async () => { input.dispatchEvent(new Event('change', { bubbles: true })) })
  await vi.waitFor(() => expect(host.textContent).toContain('client_secret_1.json'))
  expect(host.textContent).not.toContain('example-secret')
  await act(async () => { (host.querySelector('form') as HTMLFormElement).dispatchEvent(new Event('submit', { bubbles: true, cancelable: true })) })
  expect(apiPut).toHaveBeenCalledWith('/api/admin/mcp-apps/google', { client_id: 'new.apps.googleusercontent.com', client_secret: 'example-secret', project_id: 'demo' })
  expect(host.textContent).toContain('Google app saved. People can now connect Google in Settings › Apps without uploading anything.')
  expect(host.querySelector('form')).toBeNull()
})

it('saves the Slack app, shows the server refusal, and removes an app after confirming', async () => {
  apiGet.mockResolvedValue(setup([{ key: 'google', configured: true, client_id: 'g' }, { key: 'slack', configured: false }]))
  apiPut.mockRejectedValueOnce({ response: { data: { error: "enter the app's client secret" } } })
  apiDelete.mockResolvedValueOnce({ data: { removed: 'google' } })
  const host = await render()
  await act(async () => { button(host.querySelector('[data-testid="sign-in-app-slack"]') as HTMLElement, 'Set up').click() })
  const save = button(host, 'Save Slack app')
  expect(save.disabled).toBe(true)
  await act(async () => {
    setInputValue(host.querySelector('input[aria-label="Slack client ID"]') as HTMLInputElement, '111.222')
    setInputValue(host.querySelector('input[type="password"]') as HTMLInputElement, 'x')
  })
  await act(async () => { (host.querySelector('form') as HTMLFormElement).dispatchEvent(new Event('submit', { bubbles: true, cancelable: true })) })
  expect(apiPut).toHaveBeenCalledWith('/api/admin/mcp-apps/slack', { client_id: '111.222', client_secret: 'x' })
  expect(host.querySelector('[role="alert"]')?.textContent).toContain("enter the app's client secret")

  await act(async () => { button(host.querySelector('[data-testid="sign-in-app-google"]') as HTMLElement, 'Change').click() })
  await act(async () => { button(host.querySelector('[data-testid="sign-in-app-google"]') as HTMLElement, 'Remove').click() })
  expect(host.querySelector('[role="dialog"]')?.textContent).toContain('Remove the Google app?')
  await act(async () => { button(host, 'Confirm remove').click() })
  expect(apiDelete).toHaveBeenCalledWith('/api/admin/mcp-apps/google')
  expect(host.textContent).toContain('Google app removed.')
})

it('reads Google client files and refuses anything else', () => {
  expect(parseGoogleClientFile('{"installed":{"client_id":"i","client_secret":"s"}}')).toEqual({ client_id: 'i', client_secret: 's' })
  expect(() => parseGoogleClientFile('not json')).toThrow(/not the client file/)
  expect(() => parseGoogleClientFile('{"web":{"client_id":"i"}}')).toThrow(/no client ID and secret/)
})

// Teammate, 9 Dec: the sign-in apps must show every permission and step an admin needs, from the server's catalog.
it('guides the admin through every API and permission the server asks for, folded once the app is set up', async () => {
  apiGet.mockResolvedValueOnce(setup([
    { key: 'google', configured: false, servers: ['GoogleGmail', 'GooglePeople'], scopes: ['https://www.googleapis.com/auth/gmail.readonly', 'https://www.googleapis.com/auth/contacts.readonly'] },
    { key: 'slack', configured: true, client_id: 's', scopes: ['chat:write', 'search:read.public'] },
  ]))
  const host = await render()
  await act(async () => { button(host.querySelector('[data-testid="sign-in-app-google"]') as HTMLElement, 'Set up').click() })
  const google = host.querySelector('[data-testid="sign-in-app-google"]') as HTMLElement
  expect(google.textContent).toContain('gmailmcp.googleapis.com')
  expect(google.textContent).toContain('people.googleapis.com')
  expect(google.textContent).not.toContain('drivemcp.googleapis.com')
  expect(google.textContent).toContain('gmail.readonly')
  expect(google.textContent).toContain('Use this client for an AI-powered agent')
  expect(google.textContent).toContain(REDIRECT)
  await act(async () => { button(host, 'Cancel').click() })
  await act(async () => { button(host.querySelector('[data-testid="sign-in-app-slack"]') as HTMLElement, 'Change').click() })
  const slack = host.querySelector('[data-testid="sign-in-app-slack"]') as HTMLElement
  expect(slack.textContent).not.toContain('search:read.public')
  await act(async () => { (slack.querySelector('button[aria-expanded="false"]') as HTMLButtonElement).click() })
  expect(slack.textContent).toContain('search:read.public')
  expect(slack.textContent).toContain('User Token Scopes')
})

// #7300: the Slack card offers the server's app manifest first, with the step-by-step guide folded as the fallback.
it('offers the Slack app manifest from the server, with step by step folded', async () => {
  const manifest = 'display_information:\n  name: AgentWorks\noauth_config:\n  redirect_urls:\n    - "' + REDIRECT + '"\n'
  apiGet.mockResolvedValue(setup([{ key: 'slack', configured: false, scopes: ['chat:write', 'search:read.public'], manifest }]))
  const writeText = vi.fn().mockResolvedValue(undefined)
  Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })
  const host = await render()
  await act(async () => { button(host.querySelector('[data-testid="sign-in-app-slack"]') as HTMLElement, 'Set up').click() })
  const box = host.querySelector('[data-testid="slack-manifest-setup"]') as HTMLElement
  expect(box.textContent).toContain('all 2 user scopes')
  expect(box.querySelector('pre')?.textContent).toBe(manifest)
  await act(async () => { button(box, 'Copy app manifest (YAML)').click() })
  expect(writeText).toHaveBeenCalledWith(manifest)
  const steps = Array.from(host.querySelectorAll('button')).find(b => b.textContent?.startsWith('Step-by-step setup instead')) as HTMLButtonElement
  expect(steps.getAttribute('aria-expanded')).toBe('false')
})

it('shows only the app rows inside Company › Apps, leaving out apps this server does not use', async () => {
  apiGet.mockResolvedValueOnce({ data: { redirect_uri: REDIRECT, apps: [{ key: 'google', configured: true }, { key: 'github', configured: false }] } })
  const host = document.createElement('div')
  document.body.appendChild(host)
  await act(async () => { createRoot(host).render(<SignInAppsPanel rowsOnly />) })
  expect(host.querySelector('h2')).toBeNull()
  expect(host.querySelector('[data-testid="sign-in-app-google"]')).toBeTruthy()
  expect(host.querySelector('[data-testid="sign-in-app-github"]')).toBeTruthy()
  expect(host.querySelector('[data-testid="sign-in-app-slack"]')).toBeNull()
  expect(host.textContent).not.toContain('People connect in')
})
