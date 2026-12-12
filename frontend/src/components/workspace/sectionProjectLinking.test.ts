// @vitest-environment happy-dom
import { beforeEach, describe, expect, it, vi } from 'vitest'
import api from '../../services/api'
import {
  executeSectionLinkOperations,
  linkAllProjectsInSection,
  prepareSectionLinkCandidates,
  prepareSectionUnlinkCandidates,
  unlinkAllProjectsInSection,
  type SectionProjectRef,
} from './sectionProjectLinking'

vi.mock('../../services/api', async importOriginal => {
  const actual = await importOriginal<typeof import('../../services/api')>()
  return {
    ...actual,
    default: {
      get: vi.fn(),
      post: vi.fn(),
      delete: vi.fn(),
    },
  }
})

const mockApi = api as unknown as {
  get: ReturnType<typeof vi.fn>
  post: ReturnType<typeof vi.fn>
  delete: ReturnType<typeof vi.fn>
}

const macA: SectionProjectRef = {
  id: 'proj-a',
  name: 'Web app',
  connectionId: 'local',
  connectionKind: 'local',
  connectionName: 'This Mac',
  ownedByCaller: true,
  offline: false,
}

const macB: SectionProjectRef = {
  id: 'proj-b',
  name: 'Design kit',
  connectionId: 'local',
  connectionKind: 'local',
  connectionName: 'This Mac',
  ownedByCaller: true,
  offline: false,
}

const sshProj: SectionProjectRef = {
  id: 'proj-ssh',
  name: 'API service',
  connectionId: 'ssh-1',
  connectionKind: 'ssh',
  connectionName: 'dev-box',
  ownedByCaller: true,
  offline: false,
}

const sharedProj: SectionProjectRef = {
  id: 'proj-shared',
  name: 'Partner analytics',
  connectionId: 'local',
  connectionKind: 'local',
  connectionName: 'This Mac',
  ownedByCaller: false,
  offline: false,
}

const offlineSSH: SectionProjectRef = {
  id: 'proj-off',
  name: 'Offline worker',
  connectionId: 'ssh-off',
  connectionKind: 'ssh',
  connectionName: 'build-02',
  ownedByCaller: true,
  offline: true,
}

describe('sectionProjectLinking', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('prepares link candidates across Mac, SSH, shared, and offline siblings while skipping already linked ones', async () => {
    mockApi.get.mockResolvedValueOnce({
      data: {
        can_edit: true,
        linked_projects: [{ id: 'proj-already', name: 'Already', workspace_path: 'Crew/already' }],
        available_projects: [
          { id: 'proj-b', name: 'Design kit', workspace_path: 'Crew/proj-b' },
          { id: 'proj-ssh', name: 'API service', workspace_path: 'machine:ssh:ssh-1:proj-ssh', connection_id: 'ssh-1' },
        ],
      },
    })

    const alreadyLinked: SectionProjectRef = { ...macB, id: 'proj-already', name: 'Already' }
    const candidates = await prepareSectionLinkCandidates(
      macA,
      [alreadyLinked, macB, sshProj, sharedProj, offlineSSH],
      'local',
    )

    expect(candidates).toHaveLength(4)
    expect(candidates[0].operation).toEqual({
      targetId: 'proj-b',
      targetName: 'Design kit',
      sourceProjectId: 'proj-a',
      sourceConnection: undefined,
      workspacePath: 'Crew/proj-b',
    })
    expect(candidates[1].operation).toEqual({
      targetId: 'proj-ssh',
      targetName: 'API service',
      sourceProjectId: 'proj-a',
      sourceConnection: undefined,
      workspacePath: 'machine:ssh:ssh-1:proj-ssh',
    })
    expect(candidates[2].operation).toBeUndefined()
    expect(candidates[2].disabledReason).toContain('Not owned by you')
    expect(candidates[3].operation).toBeUndefined()
    expect(candidates[3].disabledReason).toContain('offline')
  })

  it('initiates SSH->Mac section links from the Mac side for bidirectional linking', async () => {
    mockApi.get.mockResolvedValueOnce({
      data: { can_edit: true, linked_projects: [], available_projects: [] },
    })

    const candidates = await prepareSectionLinkCandidates(sshProj, [macA], 'local')
    expect(candidates).toHaveLength(1)
    expect(candidates[0].operation).toEqual({
      targetId: 'proj-a',
      targetName: 'Web app',
      sourceProjectId: 'proj-a',
      sourceConnection: undefined,
      workspacePath: 'machine:ssh:ssh-1:proj-ssh',
    })
  })

  it('prepares unlink candidates using saved_only=1 and returns only linked siblings', async () => {
    mockApi.get.mockResolvedValueOnce({
      data: {
        can_edit: true,
        linked_projects: [
          { id: 'proj-b', name: 'Design kit', workspace_path: 'Crew/proj-b' },
        ],
        available_projects: [],
      },
    })

    const candidates = await prepareSectionUnlinkCandidates(macA, [macB, sshProj], 'local')
    expect(mockApi.get).toHaveBeenCalledWith(
      '/api/crews/proj-a/linked-projects',
      expect.objectContaining({ params: { saved_only: '1' } }),
    )
    expect(candidates).toHaveLength(1)
    expect(candidates[0].operation?.workspacePath).toBe('Crew/proj-b')
  })

  it('reports partial failures cleanly on executeSectionLinkOperations', async () => {
    mockApi.post
      .mockResolvedValueOnce({ data: { linked_projects: [], available_projects: [], can_edit: true } })
      .mockRejectedValueOnce(new Error('SSH machine offline'))

    const res = await executeSectionLinkOperations('link', [
      { targetId: 'proj-b', targetName: 'Design kit', sourceProjectId: 'proj-a', workspacePath: 'Crew/proj-b' },
      { targetId: 'proj-ssh', targetName: 'API service', sourceProjectId: 'proj-a', workspacePath: 'machine:ssh:ssh-1:proj-ssh' },
    ])
    expect(res.succeeded).toHaveLength(1)
    expect(res.failed).toHaveLength(1)
    expect(res.failed[0].message).toContain('SSH machine offline')
  })

  it('links and unlinks all pairs in an existing section', async () => {
    mockApi.get.mockResolvedValueOnce({
      data: {
        can_edit: true,
        linked_projects: [],
        available_projects: [{ id: 'proj-b', name: 'Design kit', workspace_path: 'Crew/proj-b' }],
      },
    })
    mockApi.post.mockResolvedValueOnce({ data: { can_edit: true, linked_projects: [], available_projects: [] } })
    const linked = await linkAllProjectsInSection([macA, macB], 'local')
    expect(linked.succeeded).toHaveLength(1)

    mockApi.get.mockResolvedValueOnce({
      data: {
        can_edit: true,
        linked_projects: [{ id: 'proj-b', name: 'Design kit', workspace_path: 'Crew/proj-b' }],
        available_projects: [],
      },
    })
    mockApi.delete.mockResolvedValueOnce({ data: { can_edit: true, linked_projects: [], available_projects: [] } })
    const unlinked = await unlinkAllProjectsInSection([macA, macB], 'local')
    expect(unlinked.succeeded).toHaveLength(1)
  })
})
