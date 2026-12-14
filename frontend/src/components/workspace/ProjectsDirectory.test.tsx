// @vitest-environment happy-dom
import { act } from 'react'
import { registerRemoteProject, unregisterRemoteProject } from '../../utils/remoteSessions'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import { DesktopConnections } from './DesktopConnections'
import { SidebarActions } from './SidebarActions'
import { WorkspaceProjectsProvider } from './WorkspaceProjectsProvider'
import ProjectsDirectory from './ProjectsDirectory'
import { openAppProduct, useProjectsPage } from '../../utils/appNavigation'
import { connectedProjectKey } from '../../utils/connectedWorkPresentation'
import { connectedWorkHistoryScope, useProjectMenuHistoryStore } from '../../stores/useProjectMenuHistoryStore'
import { useSidebarExpansionStore } from '../../stores/useSidebarExpansionStore'
import { useProductSurfaceStore } from '../../stores/useProductSurfaceStore'
import { agentApi } from '../../services/api'
import { useSidebarProjectAction } from '../../products/work/sidebarProjectActions'

const f = vi.hoisted(() => ({
  open: vi.fn(),
  sideChats: vi.fn(async () => []),
  user: { id: 'owner', allowed_products: ['work'] },
}))
vi.mock('../../hooks/useLiveRefetch', () => ({ useLiveRefetch: () => {} }))
vi.mock('../../hooks/useElsewhereChats', () => ({ useElsewhereChats: () => {} }))
vi.mock('../../stores/useConnectedWorkStore', async () => {
  const { captureChatIdentity } = await import('../../utils/chatIdentity')
  const connections = [{ id: 'local', name: 'Local' }, { id: 'remote', name: 'Team space' }]
  const state = () => ({ identity: captureChatIdentity(), activity: { remote: {
    status: 'connected', sessions: [{ crew_project_id: 'gamma', needs_user_input: true, last_activity: '2026-01-02T12:00:00Z' }],
  } }, inventory: { remote: {
    status: 'connected', projects: [{ id: 'gamma', kind: 'crew', name: 'Gamma' }],
  } } })
  return {
    hasDesktopConnections: () => true,
    connectedLocations: () => connections,
    useConnectedWorkPolling: () => {},
    useConnectedWorkStore: (select?: (value: unknown) => unknown) => select ? select(state()) : state(),
  }
})
vi.mock('../../stores/useAuthStore', async original => ({
  ...await original<typeof import('../../stores/useAuthStore')>(),
  useAuthStore: Object.assign((select: (state: unknown) => unknown) => select({ user: f.user }), {
    getState: () => ({ user: f.user }),
    subscribe: () => () => {},
  }),
}))
vi.mock('../chat/AgentCard', () => ({
  useCrewAgentsStore: (select: (state: unknown) => unknown) => select({ agents: [], projectId: '' }),
}))
vi.mock('./WorkspaceTopToolbar', () => ({ WorkspaceTopToolbar: ({ children }: { children: React.ReactNode }) => <header>{children}</header> }))
vi.mock('./SidebarServerGroup', () => ({
  openSidebarProject: f.open,
  SidebarProjectRow: ({ name, onNewAgent, onSettings, onDeleteProject }: { name: string; onNewAgent?: () => void; onSettings?: () => void; onDeleteProject?: () => void }) => <div>{name}{onNewAgent && <button onClick={onNewAgent}>Add agent in {name}</button>}{onSettings && <button onClick={onSettings}>Settings for {name}</button>}{onDeleteProject && <button onClick={onDeleteProject}>Delete {name}</button>}</div>,
}))
vi.mock('../../products/work/teamApi', () => ({
  useTeamTab: () => null, teamSideChats: async () => [],
  agentSetupForTab: () => null, teamAgentFor: () => undefined, teamAgentForTab: () => null,
  crewDashboardsTab: async () => ({ workspace: '', items: [] }),
  crewTerminalTarget: (project: string) => Promise.resolve({ project }),
}))
vi.mock('../../products/work/OwnTerminalAgents', () => ({ OwnTerminalAgents: () => null }))
vi.mock('../../services/llm-config-api', () => ({
  llmConfigService: {
    getMenuFilter: async () => ({ network: '', filter: 'all' }),
    setMenuFilter: async (value: unknown) => value,
  },
}))
vi.mock('../../utils/quickNavigation', () => ({ quickNavigationItems: () => [], openQuickNavigation: vi.fn() }))

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })
const row = (id: string, name: string, fields = {}) => ({
  id, name, profile_id: 'work' as const, kind: 'crew' as const, mode: 'builder' as const,
  owned_by_caller: true, workspace_id: 'local', workspace_path: '', ...fields,
})

it('opens Projects from the sidebar and keeps browsing, pins and recent shortcuts distinct', async () => {
  const alpha = row('a', 'Alpha'), beta = row('b', 'Beta')
  const sharedDashboard = { ...row('dash', 'Shared dashboard', { owned_by_caller: false }), mode: 'run' as const }
  const shared = row('shared', 'Shared project', { owned_by_caller: false })
  const inventory = [alpha, beta, sharedDashboard, shared]
  const read = vi.spyOn(agentApi, 'listWorkspaceNavigation').mockResolvedValue({ workspaces: inventory })
  const chats = vi.spyOn(agentApi, 'listAgentProfileSideChats').mockImplementation(f.sideChats)
  const previous = localStorage.getItem('auth-storage')
  localStorage.setItem('auth-storage', JSON.stringify({ state: { user: { id: 'owner' } } }))
  const scope = connectedWorkHistoryScope()
  const key = (id: string) => connectedProjectKey('local', 'crew', id)
  const host = document.createElement('div')
  document.body.append(host)
  const root = createRoot(host)
  window.history.replaceState({}, '', '/')
  function Screen() {
    const projects = useProjectsPage()
    return <><DesktopConnections top={<SidebarActions />} projects={inventory} />{projects && <ProjectsDirectory />}</>
  }
  const side = () => host.querySelector('[aria-label="Connected work"]')!
  const button = (name: string, parent: ParentNode = host) => [...parent.querySelectorAll('button')].find(b => (b.getAttribute('aria-label') || b.textContent)?.trim() === name)!
  const click = async (name: string, parent?: ParentNode) => act(async () => button(name, parent).click())
  try {
    await act(async () => root.render(<WorkspaceProjectsProvider><Screen /></WorkspaceProjectsProvider>))
    // Design A (#7253): All projects opens the unified searchable directory; unpinned projects stay out of the left menu.
    expect(side().textContent).not.toContain('More projects')
    const allProjectsBtn = [...side().querySelectorAll('button')].find(b => b.textContent?.includes('All projects'))!
    expect(allProjectsBtn).toBeTruthy()
    expect(allProjectsBtn.textContent).toContain('4')
    expect(side().textContent).not.toContain('Beta')
    await act(async () => allProjectsBtn.click())
    expect(window.location.pathname).toBe('/projects')
    expect(allProjectsBtn.getAttribute('aria-current')).toBe('page')
    const page = () => host.querySelector('main')!
    expect(page().querySelector('h1')?.textContent).toBe('Projects')
    expect(page().textContent).toContain('Beta')
    expect(page().textContent).not.toContain('Shared dashboard')
    expect(read).toHaveBeenCalledOnce()
    expect(chats).not.toHaveBeenCalled()

    await click('Needs you · 1', page())
    expect(page().textContent).toContain('Gamma')
    expect(page().textContent).not.toContain('Beta')
    expect(page().querySelector('time')?.dateTime).toBe('2026-01-02T12:00:00.000Z')
    await click('Needs you · 1', page())
    expect(page().textContent).toContain('Beta')
    expect(chats).not.toHaveBeenCalled()
    expect(page().querySelector('select')).toBeNull()
    // Tabs for easy navigation (owner, 27 Nov): a server's tab lists only that server's projects; All is the full page.
    const tab = (name: string) => [...page().querySelectorAll<HTMLButtonElement>('[role="tab"]')].find(item => item.textContent?.startsWith(name))!
    await act(async () => tab('Team space').click())
    expect(page().textContent).toContain('Gamma')
    expect(page().textContent).not.toContain('Beta')
    await act(async () => tab('All').click())
    expect(tab('All').getAttribute('aria-selected')).toBe('true')
    expect(page().textContent).not.toContain('Mine')
    expect(page().querySelector('section[aria-label="Yours"]')?.textContent).toContain('Beta')
    expect(page().querySelector('section[aria-label="Yours"]')?.textContent).toContain('Gamma')
    // A server project shows a cloud naming its server (#4331), not grey text; this Mac's own rows have none.
    expect(page().querySelector('section[aria-label="Yours"] [role="img"]')?.getAttribute('aria-label')).toBe('Runs on Team space')
    expect(page().querySelectorAll('section[aria-label="Yours"] [role="img"]')).toHaveLength(1)
    expect(page().querySelector('section[aria-label="Shared with you"]')?.textContent).toContain('Shared project')
    expect(page().querySelector('section[aria-label="Yours"]')?.textContent).not.toContain('Shared project')
    await click('Pin Beta', page())
    expect(button('Unpin Beta', page()).getAttribute('aria-pressed')).toBe('true')
    expect(side().textContent).toContain('Beta')
    expect(side().textContent).not.toContain('Alpha')
    await click('Unpin Beta', page())
    await act(async () => {
      useProductSurfaceStore.setState({ productSurface: 'work', selectedWorkProjectId: 'a' })
      openAppProduct({ surface: 'work', id: 'a' })
    })
    // Opening an unpinned project shows it in Recent while keeping unpinned siblings behind All projects.
    expect(side().querySelector('section[aria-label="Recent projects"]')?.textContent).toContain('Alpha')
    expect(side().textContent).not.toContain('Beta')
    expect(side().textContent).not.toContain('Gamma')
    const newSectionBtn = button('New section', side())
    const allProjectsNav = [...side().querySelectorAll('button')].find(b => b.textContent?.includes('All projects'))!
    expect(newSectionBtn.compareDocumentPosition(allProjectsNav) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    // New section form can be canceled via its Cancel button or by blurring away while empty (#5925).
    await act(async () => newSectionBtn.click())
    expect(side().querySelector('input[aria-label="New section name"]')).not.toBeNull()
    await click('Cancel new section', side())
    expect(side().querySelector('input[aria-label="New section name"]')).toBeNull()
    await act(async () => button('New section', side()).click())
    const newSectionInput = side().querySelector<HTMLInputElement>('input[aria-label="New section name"]')!
    expect(newSectionInput).not.toBeNull()
    // Refreshing project history must not remount the form as the shortcuts change.
    await act(async () => useProjectMenuHistoryStore.getState().setPinned(scope, key('b'), true))
    expect(document.activeElement).toBe(newSectionInput)
    await act(async () => useProjectMenuHistoryStore.getState().setPinned(scope, key('b'), false))
    await act(async () => { newSectionInput.dispatchEvent(new FocusEvent('focusout', { bubbles: true, relatedTarget: allProjectsNav })) })
    expect(side().querySelector('input[aria-label="New section name"]')).toBeNull()

    await act(async () => allProjectsNav.click())
    const query = page().querySelector('input')!
    // Search matches machine/server names as well as project names (#7253).
    await act(async () => { Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(query, 'team space'); query.dispatchEvent(new Event('input', { bubbles: true })) })
    expect(page().textContent).toContain('Gamma')
    expect(page().textContent).not.toContain('Alpha')
    await act(async () => { Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(query, 'beta'); query.dispatchEvent(new Event('input', { bubbles: true })) })
    expect(page().textContent).not.toContain('Alpha')
    await click('Pin Beta', page())
    expect(side().textContent).toContain('Beta')
    expect(useProjectMenuHistoryStore.getState().pinned[scope]).toEqual([key('b')])
    const openBeta = [...page().querySelectorAll<HTMLButtonElement>('li button')].find(row => row.title === 'Beta')!
    await act(async () => openBeta.click())
    expect(f.open).toHaveBeenCalledWith('crew', 'b')
    f.open.mockImplementationOnce((_kind: string, id: string) => openAppProduct({ surface: 'work', id }))
    await click('Add agent in Beta', side())
    expect(window.location.pathname).toBe('/projects/b')
    expect(useSidebarProjectAction.getState().request).toMatchObject({ projectId: 'b', action: 'new' })
    f.open.mockImplementationOnce((_kind: string, id: string) => openAppProduct({ surface: 'work', id }))
    await click('Settings for Beta', side())
    expect(useSidebarProjectAction.getState().request).toMatchObject({ projectId: 'b', action: 'settings' })
    f.open.mockImplementationOnce((_kind: string, id: string) => openAppProduct({ surface: 'work', id }))
    await click('Delete Beta', side())
    expect(useSidebarProjectAction.getState().request).toMatchObject({ projectId: 'b', action: 'delete' })
    await act(async () => openAppProduct({ surface: 'work', id: 'a' }))
    expect(useSidebarProjectAction.getState().request).toBeNull()
  } finally {
    await act(async () => root.unmount())
    host.remove()
    useProjectMenuHistoryStore.setState({ recent: {}, pinned: {}, startHere: {}, sections: {} })
    useSidebarExpansionStore.setState({ expanded: {} })
    window.history.replaceState({}, '', '/')
    if (previous !== null) localStorage.setItem('auth-storage', previous)
    else localStorage.removeItem('auth-storage')
    useProductSurfaceStore.setState({ selectedWorkProjectId: null })
    vi.restoreAllMocks()
  }
})

// #7484: keep unpinned visits reachable below Pinned after a project switch.
it('keeps remote visits below Pinned without duplicating pinned or unvisited projects', async () => {
  const previous = localStorage.getItem('auth-storage')
  const host = document.createElement('div')
  const activeRoot = createRoot(host)
  document.body.appendChild(host)
  const localProjects = Array.from({ length: 6 }, (_, i) => ({
    id: `p${i + 1}`,
    kind: 'crew' as const,
    name: `Project ${i + 1}`,
    mode: 'builder' as const,
    owned_by_caller: true,
    selected: i === 0,
  }))
  try {
    localStorage.setItem('auth-storage', JSON.stringify({ state: { user: f.user } }))
    const scope = connectedWorkHistoryScope()
    const key = (id: string) => connectedProjectKey('local', 'crew', id)
    // 2 pinned (p1, p2) + 4 unpinned local + 1 remote Gamma = 7 total projects.
    useProjectMenuHistoryStore.setState({ pinned: { [scope]: [key('p1'), key('p2')] }, recent: {}, startHere: {}, sections: {} })
    useSidebarExpansionStore.setState({ expanded: {} })
    useProductSurfaceStore.setState({ productSurface: 'work', selectedWorkProjectId: 'p1' })
    await act(async () => activeRoot.render(<DesktopConnections projects={localProjects} />))

    // When the open project (p1) is pinned: no Recent duplicate, no More projects tree, unpinned projects stay hidden.
    expect(host.querySelector('section[aria-label="Recent projects"]')).toBeNull()
    expect(host.querySelector('section[aria-label="Pinned projects"]')?.textContent).toContain('Project 1')
    expect(host.querySelector('section[aria-label="Pinned projects"]')?.textContent).toContain('Project 2')
    expect(host.textContent).not.toContain('Project 5')
    expect(host.textContent).not.toContain('Gamma')
    expect(host.textContent).not.toContain('More projects')
    const allBtn = [...host.querySelectorAll('button')].find(b => b.textContent?.includes('All projects'))!
    expect(allBtn.textContent).toContain('7')

    // Opening an unpinned project (p5) puts it in Recent without shuffling Pinned.
    await act(async () => {
      useProductSurfaceStore.setState({ productSurface: 'work', selectedWorkProjectId: 'p5' })
      activeRoot.render(<DesktopConnections projects={localProjects.map(project => ({ ...project, selected: project.id === 'p5' }))} />)
    })
    expect(host.querySelector('section[aria-label="Recent projects"]')?.textContent).toContain('Project 5')
    expect(host.querySelector('section[aria-label="Pinned projects"]')?.textContent).toContain('Project 1')
    expect(host.querySelector('section[aria-label="Pinned projects"]')?.textContent).toContain('Project 2')
    expect(host.textContent).not.toContain('Project 3')

    registerRemoteProject('gamma', 'remote')
    await act(async () => {
      useProductSurfaceStore.setState({ selectedWorkProjectId: 'gamma' })
      activeRoot.render(<DesktopConnections projects={localProjects.map(project => ({ ...project, selected: false }))} />)
    })
    await act(async () => {
      useProductSurfaceStore.setState({ selectedWorkProjectId: 'p1' })
      activeRoot.render(<DesktopConnections projects={localProjects} />)
    })
    const recentSection = host.querySelector('section[aria-label="Recent projects"]')!
    const pinnedSection = host.querySelector('section[aria-label="Pinned projects"]')!
    expect(recentSection.textContent).toContain('Gamma')
    expect(recentSection.textContent).not.toContain('Project 1')
    expect(pinnedSection.compareDocumentPosition(recentSection) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  } finally {
    unregisterRemoteProject('gamma')
    await act(async () => activeRoot.unmount())
    host.remove()
    useProjectMenuHistoryStore.setState({ recent: {}, pinned: {}, startHere: {}, sections: {} })
    useSidebarExpansionStore.setState({ expanded: {} })
    useProductSurfaceStore.setState({ selectedWorkProjectId: null })
    if (previous !== null) localStorage.setItem('auth-storage', previous)
    else localStorage.removeItem('auth-storage')
  }
})
