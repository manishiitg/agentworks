// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { agentApi } from '../../services/api'
import { registerRemoteProject, unregisterRemoteProject } from '../../utils/remoteSessions'
import { CREW_PRODUCT } from './projectProduct'
import {
  cachedRemoteWorkSession,
  invalidateRemoteWorkSession,
  loadRemoteWorkSession,
} from './workSessions'

describe('loadRemoteWorkSession (#7089)', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    invalidateRemoteWorkSession()
    unregisterRemoteProject('proj-target')
    unregisterRemoteProject('proj-shared')
  })

  it('fetches product.json and workflow.json only for the target remote project, caches it, and dedupes concurrent loads', async () => {
    registerRemoteProject('proj-target', 'srv-1')

    const listOwnSpy = vi.spyOn(agentApi, 'listOwnSharedProjects').mockResolvedValue({
      projects: [
        { id: 'proj-other-1', workspace_path: 'Crew/other-1', files_path: 'Crew/other-1/_files' },
        { id: 'proj-other-2', workspace_path: 'Crew/other-2', files_path: 'Crew/other-2/_files' },
        { id: 'proj-target', workspace_path: 'Crew/target-app', files_path: 'Crew/target-app/_files' },
      ],
    } as never)
    const listSharedSpy = vi.spyOn(agentApi, 'listSharedProjects').mockResolvedValue({ projects: [] } as never)
    const fileSpy = vi.spyOn(agentApi, 'getPlannerFileContent').mockImplementation(async (filepath: string) => {
      if (filepath === 'Crew/target-app/product.json') {
        return {
          data: {
            content: JSON.stringify({
              schema_version: 1,
              product: 'work',
              id: 'proj-target',
              title: 'Target App',
              session_id: 'code:project:proj-target',
            }),
          },
        } as never
      }
      if (filepath === 'Crew/target-app/workflow.json') {
        return { data: { content: JSON.stringify({ selected_servers: [] }) } } as never
      }
      throw new Error(`Unexpected file read for unrelated project: ${filepath}`)
    })

    // Two concurrent callers (e.g. resolveProductRoute + WorkSurface) share one in-flight load.
    const [first, second] = await Promise.all([
      loadRemoteWorkSession(CREW_PRODUCT, 'proj-target'),
      loadRemoteWorkSession(CREW_PRODUCT, 'proj-target'),
    ])

    expect(first?.id).toBe('proj-target')
    expect(first?.connectionId).toBe('srv-1')
    expect(second).toBe(first)
    expect(listOwnSpy).toHaveBeenCalledTimes(1)
    expect(listSharedSpy).not.toHaveBeenCalled()
    expect(fileSpy.mock.calls.map(call => call[0]).sort()).toEqual([
      'Crew/target-app/product.json',
      'Crew/target-app/workflow.json',
    ])

    // Synchronous cache lookup + repeat load hit memory with zero additional requests.
    expect(cachedRemoteWorkSession('proj-target')).toBe(first)
    const third = await loadRemoteWorkSession(CREW_PRODUCT, 'proj-target')
    expect(third).toBe(first)
    expect(listOwnSpy).toHaveBeenCalledTimes(1)
    expect(fileSpy).toHaveBeenCalledTimes(2)
  })

  it('falls back to listSharedProjects only when the remote project is not in owned projects', async () => {
    registerRemoteProject('proj-shared', 'srv-1')

    vi.spyOn(agentApi, 'listOwnSharedProjects').mockResolvedValue({
      projects: [{ id: 'proj-other', workspace_path: 'Crew/other', files_path: 'Crew/other/_files' }],
    } as never)
    const fileSpy = vi.spyOn(agentApi, 'getPlannerFileContent')
    const sharedSpy = vi.spyOn(agentApi, 'listSharedProjects').mockResolvedValue({
      projects: [
        {
          id: 'proj-shared',
          title: 'Shared Team Project',
          workspace_path: 'Crew/shared-team',
          files_path: 'Crew/shared-team/_files',
          owner_id: 'owner-1',
          can_build: true,
        },
      ],
    } as never)

    const loaded = await loadRemoteWorkSession(CREW_PRODUCT, 'proj-shared')
    expect(loaded?.id).toBe('proj-shared')
    expect(loaded?.connectionId).toBe('srv-1')
    expect(fileSpy).not.toHaveBeenCalled()
    expect(sharedSpy).toHaveBeenCalledTimes(1)
  })
})
