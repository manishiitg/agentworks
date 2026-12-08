// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { beforeEach, expect, it, vi } from 'vitest'

const { apiGet, show } = vi.hoisted(() => ({ apiGet: vi.fn(), show: vi.fn() }))

vi.mock('../../services/api', () => ({ default: { get: apiGet } }))
vi.mock('../../stores/useAuthStore', () => ({
  useAuthStore: (selector: (s: { user?: { is_admin?: boolean } }) => unknown) => selector({ user: { is_admin: true } }),
}))
vi.mock('../../products/work/company/companyPageStore', () => ({
  useCompanyPageStore: { getState: () => ({ show }) },
}))

import { SlackSignInSetup } from './SlackSignInSetup'

beforeEach(() => {
  ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  apiGet.mockReset()
  show.mockReset()
})

async function render() {
  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  await act(async () => { root.render(<SlackSignInSetup onSaved={vi.fn()} />) })
  return host
}

// #6306: the Slack app is set up in Company › Sign-in apps; the project panel only points there.
it('shows whether the default Slack app is ready and opens Company › Sign-in apps', async () => {
  apiGet.mockResolvedValueOnce({ data: { redirect_uri: 'https://example.com/api/oauth/callback', apps: [{ key: 'slack', configured: false }] } })
  const host = await render()
  expect(host.textContent).toContain('Default Slack sign-in app · Not set up')
  expect(host.querySelector('form')).toBeNull()
  const open = Array.from(host.querySelectorAll('button')).find(button => button.textContent === 'Open Sign-in apps') as HTMLButtonElement
  await act(async () => { open.click() })
  expect(show).toHaveBeenCalledWith('signin')
})

it('says Ready once the app is set, and hides when this server has no Slack sign-in', async () => {
  apiGet.mockResolvedValueOnce({ data: { redirect_uri: 'x', apps: [{ key: 'slack', configured: true }] } })
  expect((await render()).textContent).toContain('Default Slack sign-in app · Ready')
  apiGet.mockResolvedValueOnce({ data: { redirect_uri: 'x', apps: [{ key: 'google', configured: true }] } })
  expect((await render()).textContent).toBe('')
})
