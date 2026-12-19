// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import api from '../../services/api'
import { WorkLinkedProjectsPanel, type CrewLinkedProjectsResponse } from './WorkLinkedProjectsPanel'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

let host: HTMLDivElement
let root: Root

beforeEach(() => {
  host = document.createElement('div')
  document.body.append(host)
  root = createRoot(host)
})

afterEach(async () => {
  await act(async () => root.unmount())
  host.remove()
  vi.restoreAllMocks()
})

it('lists, links, and unlinks projects via the linked-projects API', async () => {
  const initial: CrewLinkedProjectsResponse = {
    project_id: 'beta',
    workspace_path: 'Crew/beta',
    can_edit: true,
    linked_projects: [],
    available_projects: [
      { id: 'alpha', name: 'Alpha', workspace_path: 'Crew/alpha', owner: 'you', access: 'owner' },
    ],
  }
  const afterLink: CrewLinkedProjectsResponse = {
    ...initial,
    linked_projects: initial.available_projects,
    available_projects: [],
  }

  const getSpy = vi.spyOn(api, 'get').mockImplementation(async (url: string) => {
    if (url === '/api/agent-directory') return { data: { agents: [] } } as never
    return { data: initial } as never
  })
  const postSpy = vi.spyOn(api, 'post').mockResolvedValue({ data: afterLink } as never)
  const deleteSpy = vi.spyOn(api, 'delete').mockResolvedValue({ data: initial } as never)

  await act(async () => root.render(<WorkLinkedProjectsPanel projectId="beta" canEdit />))

  expect(getSpy).toHaveBeenCalledWith('/api/crews/beta/linked-projects', { skipSessionContext: true })
  expect(host.textContent).toContain('No linked projects yet')
  expect(host.textContent).toContain('Alpha')

  const openLinkBtn = [...host.querySelectorAll('button')].find(btn => btn.textContent?.trim() === 'Link')
  expect(openLinkBtn).toBeDefined()
  await act(async () => { openLinkBtn!.click() })

  const allAgentsBtn = [...host.querySelectorAll('button')].find(btn => btn.textContent?.trim().startsWith('All agents'))
  expect(allAgentsBtn).toBeDefined()
  await act(async () => { allAgentsBtn!.click() })

  const confirmLinkBtn = [...host.querySelectorAll('button')].find(btn => btn.textContent?.trim() === 'Link')
  expect(confirmLinkBtn).toBeDefined()
  await act(async () => { confirmLinkBtn!.click() })

  expect(postSpy).toHaveBeenCalledWith(
    '/api/crews/beta/linked-projects',
    { workspace_path: 'Crew/alpha', agents: [] },
    { skipSessionContext: true },
  )
  expect(host.textContent).toContain('1 linked')

  const removeBtn = host.querySelector<HTMLButtonElement>('button[aria-label="Remove Alpha"]')
  expect(removeBtn).toBeDefined()
  await act(async () => { removeBtn!.click() })

  expect(deleteSpy).toHaveBeenCalledWith(
    '/api/crews/beta/linked-projects',
    { params: { workspace_path: 'Crew/alpha' }, skipSessionContext: true },
  )
  expect(host.textContent).toContain('0 linked')
})
