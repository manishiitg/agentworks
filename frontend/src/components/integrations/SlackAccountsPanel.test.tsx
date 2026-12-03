// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { beforeEach, expect, it, vi } from 'vitest'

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
vi.mock('./SlackSignInSetup', () => ({
  SlackSignInSetup: () => null,
}))

import SlackAccountsPanel from './SlackAccountsPanel'

function setInputValue(input: HTMLInputElement, value: string) {
  const setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set
  setter?.call(input, value)
  input.dispatchEvent(new Event('input', { bubbles: true }))
}

beforeEach(() => {
  ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  apiGet.mockReset()
  apiPost.mockReset()
})

it('shows Slack workspace name, handle, and domain when available and falls back to label otherwise', async () => {
  apiGet.mockResolvedValue({
    data: {
      can_connect: true,
      sign_in_ready: true,
      redirect_uri: 'https://example.com/api/oauth/callback',
      accounts: [{
        id: 'c-1234abcd',
        owner: 'default',
        label: 'My Slack account',
        team_name: 'Acme Workspace',
        team_domain: 'acme-team.slack.com',
        user_name: 'alex',
        mine: true,
        selected: true,
        connected: true,
        can_add: false,
        can_detach: true,
        can_manage: true,
        can_reconnect: true,
      }],
    },
  })

  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  await act(async () => { root.render(<SlackAccountsPanel workspacePath="Crew/demo" />) })

  expect(host.textContent).toContain('Acme Workspace')
  expect(host.textContent).toContain('@alex')
  expect(host.textContent).toContain('acme-team.slack.com · Connected · Used by this Project')
  expect(host.textContent).toContain('Connect another Slack')

  // Falls back cleanly when identity metadata isn't present yet.
  apiGet.mockResolvedValue({
    data: {
      can_connect: true,
      sign_in_ready: true,
      accounts: [{
        id: 'c-5678ef01',
        owner: 'default',
        label: 'My Slack account',
        mine: true,
        selected: false,
        connected: false,
        can_add: true,
        can_detach: false,
        can_manage: true,
        can_reconnect: true,
      }],
    },
  })

  const host2 = document.createElement('div')
  document.body.appendChild(host2)
  const root2 = createRoot(host2)
  await act(async () => { root2.render(<SlackAccountsPanel workspacePath="Crew/demo" />) })

  expect(host2.textContent).toContain('My Slack account')
  expect(host2.textContent).toContain('Needs sign-in · Not used by this Project')
  act(() => { root.unmount(); root2.unmount() })
  host.remove()
  host2.remove()
})

it('supports switching between multiple personal Slack workspaces and connecting another with its own Slack app', async () => {
  const openSpy = vi.spyOn(window, 'open').mockImplementation(() => null)
  apiGet.mockResolvedValue({
    data: {
      can_connect: true,
      sign_in_ready: true,
      redirect_uri: 'https://example.com/api/oauth/callback',
      accounts: [
        {
          id: 'c-1111aaaa',
          owner: 'default',
          label: 'Acme Corp',
          team_name: 'Acme Corp',
          team_domain: 'acme.slack.com',
          user_name: 'alex',
          mine: true,
          selected: true,
          connected: true,
          can_add: false,
          can_detach: true,
          can_manage: true,
          can_reconnect: true,
        },
        {
          id: 'c-2222bbbb',
          owner: 'default',
          label: 'Northstar Labs',
          team_name: 'Northstar Labs',
          team_domain: 'northstar.slack.com',
          user_name: 'alex',
          mine: true,
          selected: false,
          connected: true,
          can_add: true,
          can_detach: false,
          can_manage: true,
          can_reconnect: true,
        },
      ],
    },
  })
  apiPost.mockResolvedValueOnce({ data: { connection_id: 'c-2222bbbb', selected: true, switched: true } })
  apiPost.mockResolvedValueOnce({ data: { connection_id: 'c-3333cccc', auth_url: 'https://slack.com/oauth/v2_user/authorize?client_id=999.888', next: 'Open this link and sign in with Slack.' } })

  const onStatus = vi.fn()
  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  await act(async () => { root.render(<SlackAccountsPanel workspacePath="Crew/demo" onStatus={onStatus} />) })

  expect(onStatus).toHaveBeenCalledWith('Using Acme Corp')
  const switchBtn = Array.from(host.querySelectorAll('button')).find(b => b.textContent === 'Switch here') as HTMLButtonElement
  expect(switchBtn).toBeTruthy()

  await act(async () => { switchBtn.click() })
  expect(apiPost).toHaveBeenCalledWith('/api/integrations/slack/accounts', {
    action: 'attach',
    workspace_path: 'Crew/demo',
    connection_id: 'c-2222bbbb',
    connection_owner: 'default',
  })

  const connectAnother = Array.from(host.querySelectorAll('button')).find(b => b.textContent?.includes('Connect another Slack')) as HTMLButtonElement
  expect(connectAnother).toBeTruthy()
  await act(async () => { connectAnother.click() })

  const continueBtn = Array.from(host.querySelectorAll('button')).find(b => b.textContent === 'Continue in Slack') as HTMLButtonElement
  expect(continueBtn.disabled).toBe(true)

  const labelInput = host.querySelector('input[aria-label="Workspace name"]') as HTMLInputElement
  const clientInput = host.querySelector('input[aria-label="Workspace Slack client ID"]') as HTMLInputElement
  const secretInput = host.querySelector('input[type="password"]') as HTMLInputElement
  await act(async () => {
    setInputValue(labelInput, 'Bluejay Studio')
    setInputValue(clientInput, '999.888')
    setInputValue(secretInput, 'example-workspace-secret')
  })
  expect(continueBtn.disabled).toBe(false)

  const form = host.querySelector('form[aria-label="Connect another Slack workspace"]') as HTMLFormElement
  await act(async () => {
    form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
  })
  expect(apiPost).toHaveBeenLastCalledWith('/api/integrations/slack/accounts', {
    action: 'connect',
    workspace_path: '',
    connection_id: undefined,
    connection_owner: undefined,
    label: 'Bluejay Studio',
    client_id: '999.888',
    client_secret: 'example-workspace-secret',
  })

  openSpy.mockRestore()
  act(() => { root.unmount() })
  host.remove()
})
