// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { agentApi } from '../../services/api'
import { registerRemoteProject, unregisterRemoteProject } from '../../utils/remoteSessions'
import { CREW_PRODUCT } from './projectProduct'
import {
  cachedRemoteWorkSession,
  deleteWorkSession,
  invalidateRemoteWorkSession,
  loadRemoteWorkSession,
  warmRemoteWorkSession,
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
    expect(loaded?.shared?.canBuild).toBe(true)
    const remove = vi.spyOn(agentApi, 'deleteAgentProfileProject')
    await expect(deleteWorkSession(loaded!)).rejects.toThrow('Only the project owner')
    expect(remove).not.toHaveBeenCalled()
  })

  it('serves stale cached sessions immediately after 60s while revalidating in the background (#7114)', async () => {
    registerRemoteProject('proj-target', 'srv-1')
    let title = 'Initial Title'
    const listOwnSpy = vi.spyOn(agentApi, 'listOwnSharedProjects').mockResolvedValue({
      projects: [{ id: 'proj-target', workspace_path: 'Crew/target-app', files_path: 'Crew/target-app/_files' }],
    } as never)
    vi.spyOn(agentApi, 'getPlannerFileContent').mockImplementation(async (filepath: string) => {
      if (filepath === 'Crew/target-app/product.json') {
        return { data: { content: JSON.stringify({ schema_version: 1, product: 'work', id: 'proj-target', title, session_id: 's1' }) } } as never
      }
      return { data: { content: JSON.stringify({ selected_servers: [] }) } } as never
    })

    const baseNow = 1_700_000_000_000
    const nowSpy = vi.spyOn(Date, 'now').mockReturnValue(baseNow)

    const initial = await warmRemoteWorkSession(CREW_PRODUCT, 'proj-target', 'pinned')
    expect(initial?.title).toBe('Initial Title')
    expect(listOwnSpy).toHaveBeenCalledTimes(1)

    // After 61s (stale but < 30m): returns cached session immediately and kicks off a background refresh.
    title = 'Refreshed Title'
    nowSpy.mockReturnValue(baseNow + 61_000)
    const staleHit = await loadRemoteWorkSession(CREW_PRODUCT, 'proj-target')
    expect(staleHit?.title).toBe('Initial Title')

    // Flush the background revalidation promise chain.
    await vi.waitFor(() => {
      expect(cachedRemoteWorkSession('proj-target')?.title).toBe('Refreshed Title')
    })
    expect(listOwnSpy).toHaveBeenCalledTimes(2)

    // After > 30m: entry is expired.
    nowSpy.mockReturnValue(baseNow + 61_000 + 31 * 60_000)
    expect(cachedRemoteWorkSession('proj-target')).toBeUndefined()
  })
})
