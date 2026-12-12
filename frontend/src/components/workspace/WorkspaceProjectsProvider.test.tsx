// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, expect, it, vi } from 'vitest'
import { WorkspaceProjectsProvider, notifyWorkspaceProjectsChanged, useWorkspaceProjects } from './WorkspaceProjectsProvider'
import { useProductSurfaceStore } from '../../stores/useProductSurfaceStore'
import { agentApi } from '../../services/api'

const f = vi.hoisted(() => ({
  user: { id: 'owner', allowed_products: ['work'] },
}))

vi.mock('../../hooks/useLiveRefetch', () => ({ useLiveRefetch: () => {} }))
vi.mock('../../stores/useAuthStore', async importOriginal => ({
  ...await importOriginal<typeof import('../../stores/useAuthStore')>(),
  useAuthStore: Object.assign((select: (state: unknown) => unknown) => select({ user: f.user }), {
    getState: () => ({ user: f.user }),
    subscribe: () => () => {},
  }),
}))
vi.mock('../../stores/useWorkspaceConnectionStore', async importOriginal => ({
  ...await importOriginal<typeof import('../../stores/useWorkspaceConnectionStore')>(),
  useWorkspaceConnectionStore: Object.assign((select: (state: unknown) => unknown) => select({ activeWorkspaceId: 'local' }), {
    getState: () => ({ activeWorkspaceId: 'local' }),
  }),
}))

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

afterEach(() => {
  useProductSurfaceStore.setState({ selectedWorkProjectId: null })
  vi.restoreAllMocks()
})

const crew = (id: string, name: string) => ({
  id, name, profile_id: 'work' as const, kind: 'crew' as const, mode: 'builder' as const,
  owned_by_caller: true, workspace_id: 'local', workspace_path: '',
})

function Consumer() {
  const { projects } = useWorkspaceProjects()
  return <div data-projects>{projects.map(p => p.id).join(',')}</div>
}

it('does not refetch the project directory when switching between known projects, but refreshes for a new project', async () => {
  const read = vi.spyOn(agentApi, 'listWorkspaceNavigation')
    .mockResolvedValueOnce({ workspaces: [crew('a', 'Alpha'), crew('b', 'Beta')] })
    .mockResolvedValueOnce({ workspaces: [crew('a', 'Alpha'), crew('b', 'Beta'), crew('c', 'Gamma')] })

  const host = document.createElement('div')
  document.body.append(host)
  const root = createRoot(host)
  try {
    await act(async () => {
      root.render(<WorkspaceProjectsProvider><Consumer /></WorkspaceProjectsProvider>)
      await Promise.resolve()
    })
    expect(read).toHaveBeenCalledOnce()
    expect(host.querySelector('[data-projects]')?.textContent).toBe('a,b')

    // Switching between known projects must not refetch the directory.
    await act(async () => {
      useProductSurfaceStore.setState({ selectedWorkProjectId: 'a' })
      await Promise.resolve()
    })
    await act(async () => {
      useProductSurfaceStore.setState({ selectedWorkProjectId: 'b' })
      await Promise.resolve()
    })
    expect(read).toHaveBeenCalledOnce()

    // Selecting a newly created project not yet in the directory triggers a refresh.
    await act(async () => {
      useProductSurfaceStore.setState({ selectedWorkProjectId: 'c' })
      await Promise.resolve()
    })
    expect(read).toHaveBeenCalledTimes(2)
    expect(host.querySelector('[data-projects]')?.textContent).toBe('a,b,c')
  } finally {
    await act(async () => root.unmount())
    host.remove()
  }
})

it('reloads the directory only once for a selected project that does not exist', async () => {
  // A remembered project deleted on the server reloaded the list many times a second.
  const read = vi.spyOn(agentApi, 'listWorkspaceNavigation').mockResolvedValue({ workspaces: [] })
  useProductSurfaceStore.setState({ selectedWorkProjectId: 'gone' })

  const host = document.createElement('div')
  document.body.append(host)
  const root = createRoot(host)
  try {
    await act(async () => {
      root.render(<WorkspaceProjectsProvider><Consumer /></WorkspaceProjectsProvider>)
      for (let i = 0; i < 10; i++) await Promise.resolve()
    })
    expect(read).toHaveBeenCalledTimes(2)
  } finally {
    await act(async () => root.unmount())
    host.remove()
  }
})

// #7242: local project create/rename/remove updates the sidebar immediately without waiting for async list refetch.
it('applies optimistic upsert, rename, and remove immediately and ignores stale in-flight refreshes', async () => {
  let resolveSlow!: (value: { workspaces: ReturnType<typeof crew>[] }) => void
  let resolveFollowUp!: (value: { workspaces: ReturnType<typeof crew>[] }) => void
  const read = vi.spyOn(agentApi, 'listWorkspaceNavigation')
    .mockImplementationOnce(() => new Promise(resolve => { resolveSlow = resolve }))
    .mockImplementationOnce(() => new Promise(resolve => { resolveFollowUp = resolve }))
    .mockResolvedValue({ workspaces: [crew('a', 'Alpha')] })

  const host = document.createElement('div')
  document.body.append(host)
  const root = createRoot(host)
  try {
    await act(async () => {
      root.render(<WorkspaceProjectsProvider><Consumer /></WorkspaceProjectsProvider>)
      await Promise.resolve()
    })
    // Before the initial fetch resolves, create a project optimistically: it appears immediately.
    await act(async () => {
      notifyWorkspaceProjectsChanged({ op: 'upsert', project: { id: 'new-1', name: 'Fresh' } })
    })
    expect(host.querySelector('[data-projects]')?.textContent).toBe('new-1')

    // The older in-flight initial list (without new-1) resolving later must not overwrite it.
    await act(async () => {
      resolveSlow({ workspaces: [crew('a', 'Alpha')] })
      await Promise.resolve()
    })
    expect(host.querySelector('[data-projects]')?.textContent).toBe('new-1')

    // Reconciling the follow-up refresh merges server rows alongside the new project.
    await act(async () => {
      resolveFollowUp({ workspaces: [crew('a', 'Alpha'), crew('new-1', 'Fresh')] })
      await Promise.resolve()
    })
    expect(host.querySelector('[data-projects]')?.textContent).toBe('a,new-1')

    // Rename and remove apply immediately.
    await act(async () => {
      notifyWorkspaceProjectsChanged({ op: 'rename', id: 'new-1', name: 'Fresh Renamed' })
      notifyWorkspaceProjectsChanged({ op: 'remove', id: 'new-1' })
    })
    expect(host.querySelector('[data-projects]')?.textContent).toBe('a')
    expect(read).toHaveBeenCalled()
  } finally {
    await act(async () => root.unmount())
    host.remove()
  }
})
