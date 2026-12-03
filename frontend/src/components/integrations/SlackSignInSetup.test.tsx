// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { beforeEach, expect, it, vi } from 'vitest'

const { apiGet, apiPut } = vi.hoisted(() => ({
  apiGet: vi.fn(),
  apiPut: vi.fn(),
}))

vi.mock('../../services/api', () => ({
  default: { get: apiGet, put: apiPut },
}))
vi.mock('../../stores/useAuthStore', () => ({
  useAuthStore: (selector: (s: { user?: { is_admin?: boolean } }) => unknown) => selector({ user: { is_admin: true } }),
}))

import { SlackSignInSetup } from './SlackSignInSetup'

function setInputValue(input: HTMLInputElement, value: string) {
  const setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set
  setter?.call(input, value)
  input.dispatchEvent(new Event('input', { bubbles: true }))
}

beforeEach(() => {
  ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  apiGet.mockReset()
  apiPut.mockReset()
})

it('collapses the card and shows saved feedback after saving a Slack sign-in app', async () => {
  apiGet
    .mockResolvedValueOnce({
      data: {
        redirect_uri: 'https://example.com/api/oauth/callback',
        apps: [{ key: 'slack', configured: false }],
      },
    })
    .mockResolvedValueOnce({
      data: {
        redirect_uri: 'https://example.com/api/oauth/callback',
        apps: [{ key: 'slack', configured: true, client_id: '111.222' }],
      },
    })
  apiPut.mockResolvedValueOnce({ data: { saved: 'slack', client_id: '111.222' } })
  const onSaved = vi.fn().mockResolvedValue(undefined)

  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  await act(async () => { root.render(<SlackSignInSetup onSaved={onSaved} />) })

  const details = host.querySelector('details') as HTMLDetailsElement
  expect(details.open).toBe(true)

  const clientInput = host.querySelector('input[aria-label="Slack client ID"]') as HTMLInputElement
  const secretInput = host.querySelector('input[type="password"]') as HTMLInputElement
  const form = host.querySelector('form') as HTMLFormElement

  await act(async () => {
    setInputValue(clientInput, '111.222')
    setInputValue(secretInput, 'example-secret')
  })
  await act(async () => {
    form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
  })

  expect(apiPut).toHaveBeenCalledWith('/api/admin/mcp-apps/slack', {
    client_id: '111.222',
    client_secret: 'example-secret',
  })
  expect(onSaved).toHaveBeenCalledTimes(1)
  expect(details.open).toBe(false)
  expect(host.textContent).toContain('Default Slack sign-in app · Ready')
  expect(host.textContent).toContain('Default sign-in setup saved. Choose Connect my Slack above, then approve access in Slack.')

  // Re-opening shows clear guidance on why Save stays disabled until a secret is entered.
  const summary = host.querySelector('summary') as HTMLElement
  await act(async () => { summary.click() })
  expect(details.open).toBe(true)
  const submit = host.querySelector('button[type="submit"]') as HTMLButtonElement
  expect(submit.disabled).toBe(true)
  expect(host.textContent).toContain('Already saved. Enter the client secret to save changes.')
  expect(secretInput.placeholder).toBe('Saved — enter client secret to update')

  act(() => { root.unmount() })
  host.remove()
})

it('points to Account settings → Reconnect when saving with an existing Slack account', async () => {
  apiGet.mockResolvedValue({
    data: {
      redirect_uri: 'https://example.com/api/oauth/callback',
      apps: [{ key: 'slack', configured: true, client_id: '111.222' }],
    },
  })
  apiPut.mockResolvedValueOnce({ data: { saved: 'slack', client_id: '111.222' } })
  const onSaved = vi.fn().mockResolvedValue(undefined)

  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  await act(async () => { root.render(<SlackSignInSetup onSaved={onSaved} hasAccount />) })

  const details = host.querySelector('details') as HTMLDetailsElement
  expect(details.open).toBe(false)

  const summary = host.querySelector('summary') as HTMLElement
  await act(async () => { summary.click() })
  expect(details.open).toBe(true)

  const secretInput = host.querySelector('input[type="password"]') as HTMLInputElement
  const form = host.querySelector('form') as HTMLFormElement
  await act(async () => { setInputValue(secretInput, 'rotated-secret') })
  await act(async () => { form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true })) })

  expect(details.open).toBe(false)
  expect(host.textContent).toContain('Default sign-in setup saved. To sign in with this app, use Connect another Slack or Account settings → Reconnect above.')

  act(() => { root.unmount() })
  host.remove()
})
