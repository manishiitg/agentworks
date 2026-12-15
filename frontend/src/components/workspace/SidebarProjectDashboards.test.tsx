// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import { useProjectDashboardPage } from '../../products/work/projectDashboardOpen'
import { folderConnection, registerRemoteProject, setRemoteActivePaneProject, unregisterRemoteProject } from '../../utils/remoteSessions'
import { reportClientEvent } from '../../services/clientEvents'
import { crewDashboardsTab } from '../../products/work/teamApi'
import { SidebarProjectDashboards } from './SidebarProjectDashboards'

vi.mock('../../services/clientEvents', () => ({ reportClientEvent: vi.fn() }))
vi.mock('../../hooks/useLiveRefetch', () => ({ useLiveRefetch: () => {} }))
const apiGet = vi.hoisted(() => vi.fn(async (_url: string, _config?: unknown) => ({ data: {} as unknown })))
const apiPost = vi.hoisted(() => vi.fn(async (_url: string, _body?: unknown) => ({ data: {} as unknown })))
vi.mock('../../services/api', async importOriginal => ({ ...(await importOriginal<typeof import('../../services/api')>()), default: { get: apiGet, post: apiPost } }))
vi.mock('../../products/work/company/companyPageStore', () => ({ useCompanyPageStore: { getState: () => ({ setOpen: vi.fn() }) } }))
vi.mock('./sidebarProjectCreateDraft', () => ({ startSidebarProjectCreateDraft: vi.fn(), startSidebarDraft: vi.fn() }))
vi.mock('./SidebarPlace', () => ({ SidebarPlace: () => null }))
vi.mock('./SidebarProjectWorkflows', () => ({ openSidebarWorkflow: vi.fn() }))
vi.mock('../../utils/openAgentTab', () => ({ openAgentTab: vi.fn() }))
vi.mock('../../products/work/teamApi', () => ({
  crewTerminalTarget: async () => ({ project: 'peer', localProject: 'notes', connection: 'online' }),
  crewDashboardsTab: vi.fn(async ({ connection }: { connection?: string }) => ({
    filter: 'sidebar',
    workspace: 'Crew/notes',
    items: [{ kind: 'dashboard', title: connection || 'local', path: 'summary', workspace: 'Crew/notes' }],
  })),
}))

it('switches same-path apps between SSH, Team and local without carrying selection or folder routing across', async () => {
  const host = document.createElement('div')
  const root = createRoot(host)
  registerRemoteProject('pane', 'machine', 'Crew/notes')
  setRemoteActivePaneProject('pane')
  try {
    await act(async () => root.render(<>
      <SidebarProjectDashboards projectId="notes" />
      <SidebarProjectDashboards projectId="notes" connection="machine" />
    </>))
    await act(async () => {
      host.querySelectorAll<HTMLButtonElement>('button[aria-expanded="false"]').forEach(button => button.click())
    })
    for (const title of ['machine', 'online', 'local', 'machine']) {
      const button = host.querySelector<HTMLButtonElement>(`button[title="${title}"]`)!
      await act(async () => button.click())
      expect(host.querySelectorAll('[aria-current="page"]')).toHaveLength(1)
      expect(button.getAttribute('aria-current')).toBe('page')
      expect(folderConnection('Crew/notes/summary')).toBe(title === 'local' ? undefined : title)
    }
    await act(async () => host.querySelector<HTMLButtonElement>('button[title="machine"]')!.click())
    expect(useProjectDashboardPage.getState().page).toBeNull()
    expect(folderConnection('Crew/notes/summary')).toBe('machine')
  } finally {
    await act(async () => root.unmount())
    useProjectDashboardPage.getState().close()
    setRemoteActivePaneProject()
    unregisterRemoteProject('pane')
  }
})

it('does not present failed apps as empty or keep apps from a previous account', async () => {
  const host = document.createElement('div')
  const root = createRoot(host)
  const render = (account: string) => root.render(<SidebarProjectDashboards projectId="other" connection="machine" preferences={{ account, connection: 'machine' }} />)
  const expand = () => host.querySelector<HTMLButtonElement>('button[aria-expanded="false"]')?.click()
  try {
    await act(async () => render('one'))
    await act(async () => expand())
    expect(host.textContent).toContain('machine')
    vi.mocked(crewDashboardsTab).mockRejectedValueOnce(new Error('offline')).mockRejectedValueOnce(new Error('offline'))
    await act(async () => render('two'))
    await act(async () => expand())
    expect(reportClientEvent).toHaveBeenCalledWith('project_menu_listed', expect.objectContaining({
      project: 'other', submission: 'machine', conversation: 'other', detail: expect.stringContaining('reason=network'),
    }))
    expect(host.textContent).not.toContain('machine')
    expect(host.textContent).not.toContain('Add a new app')
    await act(async () => host.querySelector<HTMLButtonElement>('[role="alert"] button')!.click())
    expect(host.textContent).toContain('machine')
  } finally {
    await act(async () => root.unmount())
  }
})

// #8041: an app's saved links decide what shows under it in the left menu: its agent and schedules, never its tables.
it('shows an app as a group with the agent and schedules from its saved links, without tables', async () => {
  const host = document.createElement('div')
  const root = createRoot(host)
  const listApps = vi.mocked(crewDashboardsTab).getMockImplementation()
  vi.mocked(crewDashboardsTab).mockImplementation(async () => ({
    filter: 'sidebar', workspace: 'Crew/shop',
    items: [{ id: 'orders', kind: 'dashboard', title: 'Orders board', path: 'orders', workspace: 'Crew/shop' }],
  }) as never)
  apiGet.mockImplementation(async (url: string) => ({ data: url === '/api/crew-app-uses'
    ? { apps: { orders: { agents: [{ id: 'helper', name: 'Orders helper' }], workflows: [], tables: 2, schedules: [{ id: 'daily', name: 'Daily refresh', cron: '0 8 * * *', enabled: true }] } } }
    : {} }))
  try {
    await act(async () => root.render(<SidebarProjectDashboards projectId="shop" connection="machine" preferences={{ account: 'groups', connection: 'machine' }} />))
    await act(async () => host.querySelector<HTMLButtonElement>('button[aria-expanded="false"]')!.click())
    for (let i = 0; i < 3; i++) await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)) })
    expect(apiGet).toHaveBeenCalledWith('/api/crew-app-uses', expect.objectContaining({ params: { crew_id: 'shop', apps: 'orders' } }))
    const group = host.querySelector<HTMLButtonElement>('button[aria-label="Show what Orders board uses"]')!
    await act(async () => group.click())
    expect(host.textContent).toContain('Orders helper')
    expect(host.textContent).not.toContain('table')
    expect(host.textContent).toContain('Daily refresh')
  } finally {
    await act(async () => root.unmount())
    apiGet.mockImplementation(async () => ({ data: {} }))
    if (listApps) vi.mocked(crewDashboardsTab).mockImplementation(listApps)
  }
})

// #8041: once an app is moved online it shows once. Its name opens the online copy; the Mac copy sits behind it as a
// backup the person can remove from the menu.
it('puts the Mac copy of a moved app behind the online one', async () => {
  const host = document.createElement('div')
  const root = createRoot(host)
  const listApps = vi.mocked(crewDashboardsTab).getMockImplementation()
  vi.mocked(crewDashboardsTab).mockImplementation(async ({ connection }: { connection?: string }) => (connection
    ? { filter: 'sidebar', workspace: 'Crew/peer', items: [{ id: 'app-orders', kind: 'dashboard', title: 'Orders online', path: 'db/reports/managed/app-orders/index.html', workspace: 'Crew/peer' }] }
    : { filter: 'sidebar', workspace: 'Crew/shop', items: [{ id: 'orders', kind: 'dashboard', title: 'Orders board', path: 'db/reports/managed/orders/index.html', workspace: 'Crew/shop', can_delete: true }] }) as never)
  apiGet.mockImplementation(async (url: string) => ({ data: url === '/api/crew-app-uses'
    ? { apps: { orders: { agents: [], workflows: [], tables: 0, online: { project: 'peer', dashboard: 'app-orders' } } } }
    : url === '/api/crew-dashboards' ? { dashboards: [] } : {} }))
  try {
    await act(async () => root.render(<SidebarProjectDashboards projectId="shop" />))
    await act(async () => host.querySelector<HTMLButtonElement>('button[aria-expanded="false"]')!.click())
    for (let i = 0; i < 4; i++) await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)) })
    expect(host.textContent).not.toContain('Orders online')
    await act(async () => host.querySelector<HTMLButtonElement>('button[title="Orders board"]')!.click())
    expect(useProjectDashboardPage.getState().page?.connection).toBe('online')
    await act(async () => host.querySelector<HTMLButtonElement>('button[aria-label="Show what Orders board uses"]')!.click())
    expect(host.textContent).toContain('Mac copy')
    const remove = [...host.querySelectorAll<HTMLButtonElement>('button')].find(button => button.textContent === 'Remove the Mac copy')!
    await act(async () => remove.click())
    expect(apiPost).toHaveBeenCalledWith('/api/dashboards', { action: 'delete', workspace: 'Crew/shop', dashboard_id: 'orders' })
  } finally {
    await act(async () => root.unmount())
    useProjectDashboardPage.getState().close()
    apiGet.mockImplementation(async () => ({ data: {} }))
    if (listApps) vi.mocked(crewDashboardsTab).mockImplementation(listApps)
  }
})
