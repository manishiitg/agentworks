// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import { useProjectDashboardPage } from '../../products/work/projectDashboardOpen'
import { folderConnection, registerRemoteProject, setRemoteActivePaneProject, unregisterRemoteProject } from '../../utils/remoteSessions'
import { SidebarProjectDashboards } from './SidebarProjectDashboards'

vi.mock('../../hooks/useLiveRefetch', () => ({ useLiveRefetch: () => {} }))
vi.mock('../../services/api', () => ({ default: { get: async () => ({ data: {} }) } }))
vi.mock('../../products/work/company/companyPageStore', () => ({ useCompanyPageStore: { getState: () => ({ setOpen: vi.fn() }) } }))
vi.mock('./sidebarProjectCreateDraft', () => ({ startSidebarProjectCreateDraft: vi.fn() }))
vi.mock('./SidebarPlace', () => ({ SidebarPlace: () => null }))
vi.mock('../../products/work/teamApi', () => ({
  crewTerminalTarget: async () => ({ project: 'peer', localProject: 'notes', connection: 'online' }),
  crewDashboardsTab: async ({ connection }: { connection?: string }) => ({
    filter: 'sidebar',
    workspace: 'Crew/notes',
    items: [{ kind: 'dashboard', title: connection || 'local', path: 'summary', workspace: 'Crew/notes' }],
  }),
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
