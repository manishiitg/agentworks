// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import { QuickSwitcher } from './QuickSwitcher'
import { WorkspaceProjectsProvider } from './workspace/WorkspaceProjectsProvider'
import { usePanelSwitcherStore } from '../stores/usePanelSwitcherStore'
import { useProductSurfaceStore } from '../stores/useProductSurfaceStore'
import { localConnection, useConnectedWorkStore } from '../stores/useConnectedWorkStore'
import { remoteRequestConnection, setServerProjectList, setWindowProjectList } from '../utils/remoteSessions'
import { captureChatIdentity } from '../utils/chatIdentity'

const fixture = vi.hoisted(() => ({
  post: vi.fn(async () => ({
    data: {
      results: [{ session_id: 'chat', id: 'one', title: 'Release review', sender: 'Assistant', snippet: 'The release notes are ready.' }],
      next_cursor: '',
    },
  })),
  findFiles: vi.fn(),
  listWorkspaceNavigation: vi.fn(async () => ({ workspaces: [] as Array<Record<string, unknown>> })),
  loadWorkSessionsIncludingShared: vi.fn(async () => [
    { id: 'planning', title: 'Release planning' }, { id: 'archive', title: 'Release archive' },
  ]),
  chats: {
    activeTabId: null,
    chatTabs: {
      release: { tabId: 'release', name: 'Release review', metadata: { mode: 'multi-agent' } },
      monitor: { tabId: 'monitor', name: 'Watch release', isStreaming: true, metadata: { mode: 'multi-agent' } },
      planner: { tabId: 'planner', name: 'Release planner', metadata: { agentProfileId: 'work', agentProfileProjectId: 'planning', agentProfileConversationKey: 'planning:chat:planner' } },
    },
    activeSessionsCache: [],
    getActiveSessions: vi.fn(async () => []),
  },
  presets: { activePresetIds: {}, workflowPresets: [], recentPresetOrder: [], recentPresetAccessedAt: {}, workflowPresetsLoaded: true },
  auth: { user: { id: 'owner' }, isMultiUserMode: false },
}))
vi.mock('../hooks/useLiveRefetch', () => ({ useLiveRefetch: () => {} }))
vi.mock('../services/api', async importOriginal => {
  const actual = await importOriginal<typeof import('../services/api')>()
  return {
    ...actual,
    default: { ...actual.default, post: fixture.post },
    agentApi: { ...actual.agentApi, listWorkspaceNavigation: fixture.listWorkspaceNavigation },
  }
})
vi.mock('../services/workspaceGit', () => ({ workspaceGitApi: { find: fixture.findFiles } }))
vi.mock('../utils/projectFileLinks', () => ({ projectFilesFolder: () => 'project-files', requestOpenProjectFile: vi.fn() }))
vi.mock('../services/dashboardDirectory', () => ({ loadDashboardDirectory: async () => ({ dashboards: [] }) }))
vi.mock('../api/scheduler', () => ({ schedulerApi: { listJobs: async () => ({ jobs: [], total: 0 }) } }))
vi.mock('../products/work/workSessions', () => ({ loadWorkSessionsIncludingShared: fixture.loadWorkSessionsIncludingShared }))
vi.mock('../stores', () => ({ useChatStore: Object.assign((select: (state: typeof fixture.chats) => unknown) => select(fixture.chats), { getState: () => fixture.chats }) }))
vi.mock('../stores/useGlobalPresetStore', () => ({ useGlobalPresetStore: Object.assign((select: (state: typeof fixture.presets) => unknown) => select(fixture.presets), { getState: () => fixture.presets }) }))
vi.mock('../stores/useAuthStore', async importOriginal => ({
  ...await importOriginal<typeof import('../stores/useAuthStore')>(),
  useAuthStore: Object.assign((select: (state: typeof fixture.auth) => unknown) => select(fixture.auth), { getState: () => fixture.auth }),
}))
Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

it('includes projects in Quick, groups agents under their projects, and searches messages only in Chats', async () => {
  const host = document.createElement('div'), root = createRoot(host)
  const input = () => host.querySelector<HTMLInputElement>('[role="combobox"]')!
  const tab = (name: string) => [...host.querySelectorAll<HTMLButtonElement>('[role="tab"]')].find(button => button.textContent === name)!
  const message = () => host.querySelector('[data-navigation-id="message:chat:one"]')
  const project = () => host.querySelector('[data-navigation-id="crew-project:planning"]')
  const unrelatedProject = () => host.querySelector('[data-navigation-id="crew-project:archive"]')
  const flushDebounce = () => act(async () => { await vi.advanceTimersByTimeAsync(400) })
  const panel = { panels: [{ id: 'release', label: 'Release panel' }], open: vi.fn() }
  const surface = useProductSurfaceStore.getState().productSurface
  usePanelSwitcherStore.getState().register(surface, panel)
  vi.useFakeTimers()
  try {
    await act(async () => root.render(<QuickSwitcher isOpen onClose={() => {}} initialQuery="release" />))
    await act(async () => { await vi.dynamicImportSettled() })
    await flushDebounce()
    expect(tab('Quick').getAttribute('aria-selected')).toBe('true')
    const shortcuts = host.querySelector('[aria-label="Quick navigation shortcuts"]')!
    expect(shortcuts.querySelector('[aria-label="All chats"]')).not.toBeNull()
    expect(shortcuts.querySelector('[aria-label="All Goals"]')).toBeNull()
    expect(host.querySelector('[role="option"]')?.getAttribute('data-navigation-id')).toBe('chat:monitor')
    expect(host.querySelector('[data-navigation-id="chat:release"]')).not.toBeNull()
    expect(host.querySelector('[data-navigation-id="panel:release"]')).not.toBeNull()
    expect(project()?.querySelector('[aria-hidden="true"].bg-secondary')).not.toBeNull()
    expect(host.querySelector('[data-navigation-id="crew:planner"]')?.getAttribute('data-navigation-parent')).toBe('crew:planning')
    expect(unrelatedProject()).not.toBeNull()

    await act(async () => usePanelSwitcherStore.getState().register(surface, { ...panel, panels: [{ id: 'release-notes', label: 'Release notes panel' }] }))
    expect(host.querySelector('[data-navigation-id="panel:release"]')).toBeNull()
    expect(host.querySelector('[data-navigation-id="panel:release-notes"]')).not.toBeNull()
    expect(fixture.post).not.toHaveBeenCalled()
    expect(fixture.findFiles).not.toHaveBeenCalled()

    await act(async () => tab('All').click())
    await flushDebounce()
    expect(input().value).toBe('release')
    expect(unrelatedProject()).not.toBeNull()
    expect(fixture.post).not.toHaveBeenCalled()
    expect(fixture.findFiles).not.toHaveBeenCalled()

    await act(async () => tab('Chats').click())
    expect(input().value).toBe('release')
    await flushDebounce()
    expect(fixture.post).toHaveBeenCalledExactlyOnceWith('/api/chat-search', { query: 'release', cursor: '', page: 0 }, expect.objectContaining({ skipSessionContext: true }))
    expect(message()).not.toBeNull()
    expect(host.querySelector('[data-navigation-id="chat:release"]')).not.toBeNull()

    await act(async () => tab('Quick').click())
    await flushDebounce()
    expect(input().value).toBe('release')
    expect(message()).toBeNull()
    expect(fixture.post).toHaveBeenCalledTimes(1)

    await act(async () => root.render(<QuickSwitcher isOpen onClose={() => {}} initialQuery="@crew release" />))
    expect(project()).not.toBeNull()
  } finally {
    await act(async () => root.unmount())
    usePanelSwitcherStore.getState().unregister(surface, panel.open)
    vi.useRealTimers()
  }
})

it('lists shared projects and routes same-name projects in Quick, preferring this window on an ID clash', async () => {
  fixture.loadWorkSessionsIncludingShared.mockClear()
  fixture.listWorkspaceNavigation.mockResolvedValueOnce({
    workspaces: [
      { id: 'owned-proj', name: 'Ops Hub', profile_id: 'work', mode: 'builder', role: 'owner', owned_by_caller: true, workspace_id: 'work:owned-proj', workspace_path: 'Crew/owned-proj' },
      { id: 'user-shared', name: 'Ops Shared User', profile_id: 'work', mode: 'run', role: 'user', owned_by_caller: false, owner_name: 'Teammate', shared_line: 'Shared by Teammate', workspace_id: 'work:user-shared', workspace_path: 'Crew/user-shared' },
      { id: 'reader-dash', name: 'Ops Shared Dashboard', profile_id: 'work', mode: 'run', role: 'reader', owned_by_caller: false, owner_name: 'Teammate', workspace_id: 'work:reader-dash', workspace_path: 'Crew/reader-dash' },
    ],
  })
  const prevConnected = useConnectedWorkStore.getState()
  useConnectedWorkStore.setState({
    identity: captureChatIdentity(),
    connections: [localConnection, { id: 'srv-1', name: 'Team Server', server: 'https://server.example.com' }],
    inventory: {
      'srv-1': {
        status: 'connected',
        projects: [
          { id: 'owned-proj', name: 'Ops Server Copy', kind: 'crew', mode: 'builder', role: 'owner', owned_by_caller: true },
          { id: 'remote-in-place', name: 'Ops Hub', kind: 'crew', mode: 'builder', role: 'co_owner', owned_by_caller: false },
          { id: 'remote-reader', name: 'Ops Remote Dashboard', kind: 'crew', mode: 'run', role: 'reader', owned_by_caller: false },
        ],
      },
    },
  })
  // Direct store seeding skips the inventory refresh that normally records these routes.
  const serverProjects = useConnectedWorkStore.getState().inventory['srv-1'].projects!
  setServerProjectList('srv-1', serverProjects.map(project => project.id))
  const destination = (id: string) => remoteRequestConnection({
    url: '/api/agent-profiles/work/side-chats', params: { project_id: id },
  })
  const host = document.createElement('div'), root = createRoot(host)
  try {
    await act(async () => {
      root.render(
        <WorkspaceProjectsProvider>
          <QuickSwitcher isOpen onClose={() => {}} initialQuery="ops" />
        </WorkspaceProjectsProvider>,
      )
      await Promise.resolve()
    })
    await act(async () => { await Promise.resolve() })
    expect(fixture.loadWorkSessionsIncludingShared).not.toHaveBeenCalled()
    expect(host.querySelectorAll('[data-navigation-id="crew-project:owned-proj"]')).toHaveLength(1)
    expect(host.querySelector('[data-navigation-id="crew-network:srv-1:owned-proj"]')).toBeNull()
    expect(destination('owned-proj')).toBeUndefined()
    expect(host.querySelector('[data-navigation-id="crew-project:user-shared"]')).not.toBeNull()
    expect(host.querySelector('[data-navigation-id="crew-project:reader-dash"]')).toBeNull()
    expect(host.querySelectorAll('[data-navigation-id="crew-network:srv-1:remote-in-place"]')).toHaveLength(1)
    expect(destination('remote-in-place')).toBe('srv-1')
    expect(host.querySelector('[data-navigation-id="crew-project:remote-in-place"]')).toBeNull()
    expect(host.querySelector('[data-navigation-id="crew-network:srv-1:remote-reader"]')).toBeNull()
  } finally {
    await act(async () => root.unmount())
    setWindowProjectList([])
    setServerProjectList('srv-1', [])
    useConnectedWorkStore.setState({
      identity: prevConnected.identity,
      connections: prevConnected.connections,
      inventory: prevConnected.inventory,
    })
  }
})
