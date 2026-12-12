// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { CrewReferencePicker, clearCrewReferenceCache } from './CrewReferencePicker'
import api from '../services/api'
import { loadProductProjects } from '../platform/chat/productProjects'
import { useTeamTab } from '../products/work/teamApi'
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

vi.mock('../products/work/teamApi', () => ({
  useTeamTab: vi.fn(() => ({ error: '', retry: () => {} })),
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

  it('lists every joined Team member even with no shared agents, excludes viewer/invited, and puts people first (#7480)', async () => {
    vi.mocked(useTeamTab).mockReturnValue({
      error: '',
      retry: () => {},
      view: {
        team: { on: true, name: 'Core' },
        people: [
          { user_id: 'u-self', name: 'Me', you: true, active: true, can_remove: false },
          { user_id: 'u-priya', name: 'Priya', you: false, active: true, doing: 'Fixing auth', can_remove: true },
          { user_id: 'u-dev', name: 'Dev', you: false, active: false, can_remove: true },
          { user_id: 'u-invited', name: 'Pending Person', you: false, note: 'invited', active: false, can_remove: true },
        ],
      } as never,
    })
    vi.mocked(loadProductProjects).mockResolvedValue([
      { id: 'proj-team', title: 'Core', workspacePath: 'Crew/proj-team' } as never,
    ])
    vi.mocked(api.get).mockImplementation(async (url: string) => {
      if (url === '/api/agent-directory') {
        return {
          data: {
            agents: [
              { agent_id: 'ta-1', kind: 'team_agent', name: 'Dev Agent', owner_id: 'u-dev', owner: 'Dev', team_name: 'Core', target: 'agent:dev/a1', online: true },
            ],
          },
        } as never
      }
      return { data: {} } as never
    })

    const onSelect = vi.fn()
    const host = document.createElement('div')
    document.body.appendChild(host)
    root = createRoot(host)
    await act(async () => {
      root!.render(
        <CrewReferencePicker
          ref={null}
          isOpen
          searchQuery=""
          projectId="proj-team"
          listId="test-team-people-list"
          position={{ bottom: 0, left: 0 }}
          onActiveOptionChange={() => {}}
          onSelectCrew={onSelect}
          onClose={() => {}}
        />,
      )
    })
    await act(async () => { await Promise.resolve(); await Promise.resolve() })

    const text = host.textContent || ''
    // Priya has 0 shared agents yet still appears with her doing line; Dev has 1 shared agent.
    expect(text).toContain('Priya')
    expect(text).toContain('Dev')
    expect(text).toContain('1 shared agent')
    expect(text).toContain('Teammate')
    // Viewer and pending invite are excluded.
    expect(text).not.toContain('Pending Person')
    expect(text).not.toContain('Me')
    // People appear before Team agents.
    expect(text.indexOf('Priya')).toBeLessThan(text.indexOf('Dev Agent'))
    expect(text.indexOf('Dev')).toBeLessThan(text.indexOf('Dev Agent'))
    // Selecting Priya emits stable person:<user_id> with her doing line as secondaryLabel.
    const priyaOption = host.querySelector('[role="option"][aria-label="Priya"]') as HTMLElement | null
    expect(priyaOption).not.toBeNull()
    expect(priyaOption?.getAttribute('title')).toContain('Fixing auth')
    await act(async () => { priyaOption?.click() })
    expect(onSelect).toHaveBeenCalledWith(expect.objectContaining({
      target: 'person:u-priya',
      label: 'Priya',
      kind: 'person',
      badge: 'Teammate',
      secondaryLabel: 'Fixing auth',
    }))
  })
})
