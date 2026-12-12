// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { CrewReferencePicker, clearCrewReferenceCache } from './CrewReferencePicker'
import api from '../services/api'
import { loadProductProjects } from '../platform/chat/productProjects'
import { registerRemoteProject, unregisterRemoteProject } from '../utils/remoteSessions'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

vi.mock('../services/api', async importOriginal => {
  const actual = await importOriginal<typeof import('../services/api')>()
  return {
    ...actual,
    default: { ...actual.default, get: vi.fn() },
  }
})

vi.mock('../platform/chat/productProjects', () => ({
  loadProductProjects: vi.fn(async () => []),
}))

describe('CrewReferencePicker SSH machine routing (#7236)', () => {
  let root: ReturnType<typeof createRoot> | undefined

  afterEach(async () => {
    await act(async () => root?.unmount())
    document.body.innerHTML = ''
    unregisterRemoteProject('ssh-proj-99')
    clearCrewReferenceCache()
    vi.clearAllMocks()
  })

  it('routes project and agent-directory lookups to the SSH machine connection for SSH projects', async () => {
    registerRemoteProject('ssh-proj-99', 'ssh-box-1')
    vi.mocked(loadProductProjects).mockResolvedValue([
      { id: 'ssh-proj-99', title: 'Devbox Repo', workspacePath: 'Crew/ssh-proj-99' } as never,
      { id: 'ssh-proj-other', title: 'Other Linux Repo', workspacePath: 'Crew/ssh-proj-other' } as never,
    ])
    vi.mocked(api.get).mockImplementation(async (url: string) => {
      if (url === '/api/agent-directory') {
        return {
          data: {
            has_remote: true,
            agents: [{ agent_id: 'a1', kind: 'agent', name: 'Linux Helper', crew_id: 'ssh-proj-99', target: 'agent:default/a1' }],
          },
        } as never
      }
      if (url === '/api/agent-directory/remote') {
        return { data: { agents: [] } } as never
      }
      return { data: {} } as never
    })

    const host = document.createElement('div')
    document.body.appendChild(host)
    root = createRoot(host)
    await act(async () => {
      root!.render(
        <CrewReferencePicker
          ref={null}
          isOpen
          searchQuery=""
          projectId="ssh-proj-99"
          listId="test-crew-ref-list"
          position={{ bottom: 0, left: 0 }}
          onActiveOptionChange={() => {}}
          onSelectCrew={() => {}}
          onClose={() => {}}
        />,
      )
    })
    await act(async () => { await Promise.resolve(); await Promise.resolve() })

    expect(loadProductProjects).toHaveBeenCalledWith(
      expect.any(String),
      expect.any(String),
      expect.objectContaining({ includeOwnSharedProjects: true, connection: 'ssh-box-1' }),
    )
    expect(api.get).toHaveBeenCalledWith(
      '/api/agent-directory',
      expect.objectContaining({ connection: 'ssh-box-1' }),
    )
    expect(api.get).toHaveBeenCalledWith(
      '/api/agent-directory/remote',
      expect.objectContaining({ connection: 'ssh-box-1' }),
    )
    expect(host.textContent).toContain('Linux Helper')
    expect(host.textContent).toContain('Other Linux Repo')
  })
})
