import { afterEach, describe, expect, it, vi } from 'vitest'
import { agentApi } from '../../services/api'
import { loadProductProjects, parseProductProjectManifest } from './productProjects'

describe('empty Crew manifest (PLAT-746-885)', () => {
  it('opens a newly created Crew without requiring a Main chat', () => {
    const manifest = { schema_version: 1, product: 'work', id: 'example-crew', title: 'Example' }
    expect(parseProductProjectManifest(JSON.stringify(manifest), 'Crew/example', 'work'))
      .toMatchObject({ id: 'example-crew', sessionId: '' })
    expect(parseProductProjectManifest(JSON.stringify({ ...manifest, product: 'code' }), 'Code/example', 'code')).toBeNull()
  })
})

describe('Remote Route (#7963)', () => {
  afterEach(() => vi.restoreAllMocks())

  it('opens a project on the owner’s computer without reading files on the server', async () => {
    vi.spyOn(agentApi, 'listOwnSharedProjects').mockResolvedValue({
      projects: [{ id: 'route-1', title: 'Laptop project', workspace_path: 'remote-route/route-1', files_path: '', remote_route: true }],
    })
    const read = vi.spyOn(agentApi, 'getPlannerFileContent')
    const projects = await loadProductProjects('Crew', 'work', { includeOwnSharedProjects: true })
    expect(projects).toEqual([expect.objectContaining({ id: 'route-1', title: 'Laptop project', workspacePath: 'remote-route/route-1' })])
    expect(read).not.toHaveBeenCalled()
  })
})
