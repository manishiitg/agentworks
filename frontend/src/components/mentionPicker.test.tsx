// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createRef } from 'react'
import { CrewReferencePicker, buildGroupsFromMentionPicker, clearCrewReferenceCache, type CrewReferencePickerHandle, type MentionPickerPayload } from './CrewReferencePicker'
import { TeamLinkedProjectsSection } from '../products/work/TeamLinkedProjectsSection'
import api from '../services/api'

;(globalThis as unknown as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('buildGroupsFromMentionPicker (#7862)', () => {
  const payload: MentionPickerPayload = {
    project_id: 'proj-a',
    own_agents: [
      { id: 'a-main', target: 'agent:u/main', kind: 'own_agent', name: 'Storefront (Main)', project_id: 'proj-a', online: true, is_main: true },
    ],
    team_members: [
      { id: 'person:u-b', target: 'person:u-b', kind: 'team_member', name: 'Riya', owner_id: 'u-b', project_id: 'proj-a', shared_agents: 1, teams: ['Storefront', 'Backend'] },
    ],
    team_agents: [
      { id: 'b-bill', target: 'agent:b/billing', kind: 'team_agent', name: 'Billing', owner: 'Riya', owner_id: 'u-b', project_id: 'proj-a', online: true },
    ],
    linked_projects: [
      {
        project_id: 'proj-b',
        project_name: 'Backend API',
        agents: [
          { id: 'pb-main', target: 'agent:u/b-main', kind: 'linked_agent', name: 'Backend API (Main)', project_id: 'proj-b', project_name: 'Backend API', is_main: true, online: true },
          { id: 'pb-api', target: 'agent:u/api-worker', kind: 'linked_agent', name: 'API Worker', project_id: 'proj-b', project_name: 'Backend API', online: true },
        ],
      },
    ],
  }

  it('returns exact server group order: Your agents -> Team members -> Shared agents -> Linked project', () => {
    const { groups, flatItems } = buildGroupsFromMentionPicker(payload, '')
    expect(groups.map(g => g.title)).toEqual(['Your agents', 'Team members', 'Shared agents', 'Backend API'])
    expect(flatItems).toHaveLength(5)
    expect(groups[1].items[0].kind).toBe('person')
    expect(groups[1].items[0].badge).toBe('Teammate')
    expect(groups[1].items[0].secondaryLabel).toContain('Storefront, Backend')
    expect(groups[3].items.every(i => i.kind === 'agent' && i.linked)).toBe(true)
    expect(groups[3].items[0].badge).toBe('Main')
  })

  it('filters strictly within server groups on search', () => {
    const { groups } = buildGroupsFromMentionPicker(payload, 'api')
    expect(groups.map(g => g.title)).toEqual(['Backend API'])
    expect(groups[0].items.map(i => i.label)).toEqual(['Backend API (Main)', 'API Worker'])
  })

  it('includes admitted cross-project Organization agents under Organization (#8903)', () => {
    const withOrg: MentionPickerPayload = {
      ...payload,
      org_agents: [
        {
          id: 'agent:sec/reviewer',
          target: 'agent:sec/reviewer',
          kind: 'org_agent',
          name: 'Security Reviewer',
          purpose: 'Security policy Q&A',
          owner: 'Sam',
          project_id: 'sec-proj',
          project_name: 'Security Desk',
          online: true,
        },
      ],
    }
    const { groups } = buildGroupsFromMentionPicker(withOrg, '')
    expect(groups.map(g => g.title)).toEqual(['Your agents', 'Team members', 'Shared agents', 'Organization', 'Backend API'])
    const orgGroup = groups.find(g => g.key === 'org_agents')
    expect(orgGroup?.items).toHaveLength(1)
    expect(orgGroup?.items[0].badge).toBe('Security Desk')
    expect(orgGroup?.items[0].online).toBe(true)

    const own = { ...withOrg.org_agents![0], id: 'agent:me/notes', target: 'agent:me/notes', kind: 'own_agent' as const, name: 'Release notes', project_name: 'Docs online' }
    const both = buildGroupsFromMentionPicker({ ...withOrg, org_agents: [...withOrg.org_agents!, own] }, '')
    expect(both.groups.map(g => g.title)).toEqual(['Your agents', 'Team members', 'Shared agents', 'Your online agents', 'Organization', 'Backend API'])
    expect(both.groups[3].items.map(i => [i.label, i.badge])).toEqual([['Release notes', 'Docs online']])

    const filtered = buildGroupsFromMentionPicker(withOrg, 'security')
    expect(filtered.groups.map(g => g.title)).toEqual(['Organization'])
  })
})

describe('TeamLinkedProjectsSection (#7862)', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    clearCrewReferenceCache()
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(() => {
    act(() => root.unmount())
    container.remove()
    vi.restoreAllMocks()
  })

  it('allows owner to link and unlink a project in one action', async () => {
    const getSpy = vi.spyOn(api, 'get').mockResolvedValueOnce({
      data: {
        can_edit: true,
        linked_projects: [],
        available_projects: [{ id: 'proj-b', name: 'Backend API', workspace_path: 'Crew/backend-api' }],
      },
    } as never)
    const postSpy = vi.spyOn(api, 'post').mockResolvedValueOnce({
      data: {
        can_edit: true,
        linked_projects: [{ id: 'proj-b', name: 'Backend API', workspace_path: 'Crew/backend-api' }],
        available_projects: [],
      },
    } as never)
    const deleteSpy = vi.spyOn(api, 'delete').mockResolvedValueOnce({
      data: {
        can_edit: true,
        linked_projects: [],
        available_projects: [{ id: 'proj-b', name: 'Backend API', workspace_path: 'Crew/backend-api' }],
      },
    } as never)

    await act(async () => {
      root.render(<TeamLinkedProjectsSection projectId="proj-a" />)
    })
    expect(getSpy).toHaveBeenCalledTimes(1)

    const openBtn = Array.from(container.querySelectorAll('button')).find(b => b.textContent?.includes('Link project'))
    expect(openBtn).toBeTruthy()
    await act(async () => {
      openBtn!.click()
    })

    const linkBtn = Array.from(container.querySelectorAll('button')).find(b => b.textContent === 'Link')
    expect(linkBtn).toBeTruthy()
    await act(async () => {
      linkBtn!.click()
    })
    expect(postSpy).toHaveBeenCalledWith(
      '/api/crews/proj-a/linked-projects',
      { workspace_path: 'Crew/backend-api' },
      { skipSessionContext: true },
    )
    expect(container.textContent).toContain('Backend API')

    const unlinkBtn = container.querySelector('button[aria-label="Unlink Backend API"]') as HTMLButtonElement | null
    expect(unlinkBtn).toBeTruthy()
    await act(async () => {
      unlinkBtn!.click()
    })
    expect(deleteSpy).toHaveBeenCalledTimes(1)
  })

  it('shows linked projects read-only for non-owner Team members', async () => {
    vi.spyOn(api, 'get').mockResolvedValueOnce({
      data: {
        can_edit: false,
        linked_projects: [{ id: 'proj-b', name: 'Backend API', workspace_path: 'Crew/backend-api' }],
        available_projects: [],
      },
    } as never)

    await act(async () => {
      root.render(<TeamLinkedProjectsSection projectId="proj-a" />)
    })

    expect(container.textContent).toContain('Backend API')
    expect(Array.from(container.querySelectorAll('button')).some(b => b.textContent?.includes('Link project'))).toBe(false)
    expect(container.querySelector('button[aria-label="Unlink Backend API"]')).toBeNull()
  })
})

describe('CrewReferencePicker hints (#7892)', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    clearCrewReferenceCache()
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(() => {
    act(() => root.unmount())
    container.remove()
    vi.restoreAllMocks()
  })

  it('shows clickable footer hint for owner and plain text for non-owner', async () => {
    const pickerRef = createRef<CrewReferencePickerHandle>()
    await act(async () => {
      root.render(
        <CrewReferencePicker
          ref={pickerRef}
          isOpen
          onClose={vi.fn()}
          onSelectCrew={vi.fn()}
          listId="mention-list"
          onActiveOptionChange={vi.fn()}
          searchQuery=""
          position={{ bottom: 40, left: 20 }}
          projectId="proj-a"
          source={{
            status: 'ready',
            data: {
              projects: [],
              agents: [],
              mention_picker: {
                project_id: 'proj-a',
                can_link: true,
                footer_hint: 'Need an agent from another project? Link a project',
                own_agents: [{ id: 'a1', target: 'agent:u/main', kind: 'own_agent', name: 'Main', project_id: 'proj-a' }],
                team_members: [],
                team_agents: [],
                linked_projects: [],
              },
            },
          }}
        />,
      )
    })
    const footerBtn = container.querySelector('[data-mention-footer-hint] button')
    expect(footerBtn?.textContent).toContain('Need an agent from another project? Link a project')

    await act(async () => {
      root.render(
        <CrewReferencePicker
          ref={pickerRef}
          isOpen
          onClose={vi.fn()}
          onSelectCrew={vi.fn()}
          listId="mention-list"
          onActiveOptionChange={vi.fn()}
          searchQuery=""
          position={{ bottom: 40, left: 20 }}
          projectId="proj-a"
          source={{
            status: 'ready',
            data: {
              projects: [],
              agents: [],
              mention_picker: {
                project_id: 'proj-a',
                can_link: false,
                footer_hint: 'Ask the project owner to link a project',
                own_agents: [{ id: 'a1', target: 'agent:u/main', kind: 'own_agent', name: 'Main', project_id: 'proj-a' }],
                team_members: [],
                team_agents: [],
                linked_projects: [],
              },
            },
          }}
        />,
      )
    })
    expect(container.querySelector('[data-mention-footer-hint] button')).toBeNull()
    expect(container.querySelector('[data-mention-footer-hint]')?.textContent).toContain('Ask the project owner to link a project')
  })

  it('shows search-miss hint with Link button for owner and ask-owner text for non-owner', async () => {
    const pickerRef = createRef<CrewReferencePickerHandle>()
    await act(async () => {
      root.render(
        <CrewReferencePicker
          ref={pickerRef}
          isOpen
          onClose={vi.fn()}
          onSelectCrew={vi.fn()}
          listId="mention-list"
          onActiveOptionChange={vi.fn()}
          searchQuery="gamma"
          position={{ bottom: 40, left: 20 }}
          projectId="proj-a"
          source={{
            status: 'ready',
            data: {
              projects: [],
              agents: [],
              mention_picker: {
                project_id: 'proj-a',
                can_link: true,
                footer_hint: 'Need an agent from another project? Link a project',
                own_agents: [],
                team_members: [],
                team_agents: [],
                linked_projects: [],
                search_hint: {
                  agent_name: 'Gamma Bot',
                  project_id: 'proj-g',
                  project_name: 'Gamma Ops',
                  workspace_path: 'Crew/gamma-ops',
                  can_link: true,
                  owner_name: 'Alex',
                },
              },
            },
          }}
        />,
      )
    })
    const hint = container.querySelector('[data-mention-search-hint]')
    expect(hint?.textContent).toContain('Gamma Bot is in Gamma Ops. Link Gamma Ops to use it here')
    expect(hint?.querySelector('button')?.textContent).toBe('Link')

    await act(async () => {
      root.render(
        <CrewReferencePicker
          ref={pickerRef}
          isOpen
          onClose={vi.fn()}
          onSelectCrew={vi.fn()}
          listId="mention-list"
          onActiveOptionChange={vi.fn()}
          searchQuery="gamma"
          position={{ bottom: 40, left: 20 }}
          projectId="proj-a"
          source={{
            status: 'ready',
            data: {
              projects: [],
              agents: [],
              mention_picker: {
                project_id: 'proj-a',
                can_link: false,
                footer_hint: 'Ask the project owner to link a project',
                own_agents: [],
                team_members: [],
                team_agents: [],
                linked_projects: [],
                search_hint: {
                  agent_name: 'Gamma Bot',
                  project_id: 'proj-g',
                  project_name: 'Gamma Ops',
                  can_link: false,
                  owner_name: 'Alex',
                },
              },
            },
          }}
        />,
      )
    })
    const hintNonOwner = container.querySelector('[data-mention-search-hint]')
    expect(hintNonOwner?.textContent).toContain('Gamma Bot is in Gamma Ops. Ask Alex to link it')
    expect(hintNonOwner?.querySelector('button')).toBeNull()
  })
})
