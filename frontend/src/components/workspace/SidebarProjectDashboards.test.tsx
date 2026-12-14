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
vi.mock('../../services/api', () => ({ default: { get: async () => ({ data: {} }) } }))
vi.mock('../../products/work/company/companyPageStore', () => ({ useCompanyPageStore: { getState: () => ({ setOpen: vi.fn() }) } }))
vi.mock('./sidebarProjectCreateDraft', () => ({ startSidebarProjectCreateDraft: vi.fn() }))
vi.mock('./SidebarPlace', () => ({ SidebarPlace: () => null }))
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
