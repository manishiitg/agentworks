// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { beforeEach, expect, it, vi } from 'vitest'

const mocks = vi.hoisted(() => ({
  adminList: vi.fn(),
}))

vi.mock('../../api/companyApps', () => ({
  companyAppsApi: {
    adminList: mocks.adminList,
  },
}))

import { CompanyMCPsPanel } from './CompanyMCPsPanel'
import { useCompanyPageStore } from '../work/company/companyPageStore'

beforeEach(() => {
  ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  mocks.adminList.mockReset()
  useCompanyPageStore.setState({ teamFilter: null })
})

async function render(readOnly = false) {
  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  await act(async () => {
    root.render(<CompanyMCPsPanel readOnly={readOnly} />)
  })
  return { host, unmount: async () => { await act(async () => { root.unmount() }); host.remove() } }
}

const findButton = (el: HTMLElement, text: string) =>
  Array.from(el.querySelectorAll('button')).find(b => b.textContent?.includes(text)) as HTMLButtonElement | undefined

it('renders a view-only Organization MCPs list (catalog + custom + linked keys) with Manage via chat for admins (#8818)', async () => {
  mocks.adminList.mockResolvedValueOnce({
    apps: [
      {
        name: 'Notion',
        needs_company_app: false,
        ready: true,
        in_catalog: true,
        access: 'organization',
        audience_label: 'Everyone',
      },
      {
        name: 'Sentry',
        custom: true,
        url: 'https://mcp.sentry.dev/mcp',
        ready: true,
        in_catalog: false,
        access: 'scoped',
        audience_label: 'Engineering, Alex',
        linked_key: 'SENTRY_AUTH_TOKEN',
      },
    ],
    catalog: [],
  })

  const { host, unmount } = await render(false)

  expect(host.textContent).toContain('Notion')
  expect(host.textContent).toContain('Everyone')
  expect(host.textContent).toContain('Sentry')
  expect(host.textContent).toContain('Custom')
  expect(host.textContent).toContain('Engineering, Alex')
  expect(host.textContent).toContain('Key: SENTRY_AUTH_TOKEN')
  expect(host.textContent).toContain('https://mcp.sentry.dev/mcp')

  // View-only UI: no Add MCP drawer, Access editor, Remove button, or tool browser
  expect(host.textContent).not.toContain('Add MCP')
  expect(host.textContent).not.toContain('View tools')
  expect(findButton(host, 'Access')).toBeUndefined()
  expect(host.querySelector('button[aria-label="Remove Notion"]')).toBeNull()

  // Admin sees Manage via chat toggle
  const manageBtn = findButton(host, 'Manage via chat')
  expect(manageBtn).toBeTruthy()
  await act(async () => {
    manageBtn!.click()
  })
  expect(host.querySelector('[data-testid="org-mcps-chat-guide"]')?.textContent).toContain('Add Sentry MCP')

  await unmount()
})

it('hides Manage via chat in readOnly mode for non-admins', async () => {
  mocks.adminList.mockResolvedValueOnce({
    apps: [{ name: 'Notion', needs_company_app: false, ready: true, in_catalog: true, audience_label: 'Everyone' }],
    catalog: [],
  })
  const { host, unmount } = await render(true)
  expect(host.textContent).toContain('Notion')
  expect(findButton(host, 'Manage via chat')).toBeUndefined()
  expect(host.querySelector('[data-testid="org-mcps-chat-guide"]')).toBeNull()
  await unmount()
})
