// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, expect, it, vi } from 'vitest'
import * as desktop from '../../utils/desktopConnection'
import * as reader from './sidebarChats'
import { SidebarThreadsView } from './SidebarThreadsView'
import { invalidateChatIdentity } from '../../utils/chatIdentity'
import { clearSideChatListCache } from '../../products/work/sideChatListCache'
import { reportClientEvent } from '../../services/clientEvents'
import { agentApi } from '../../services/api'
import { useChatStore } from '../../stores/useChatStore'
import { useProductSurfaceStore } from '../../stores/useProductSurfaceStore'

const f = vi.hoisted(() => ({
  scoped: undefined as undefined | ((projects: ReadonlySet<string>) => void),
  openProductWorkspace: vi.fn(),
  openAppProduct: vi.fn(),
  openAgentTab: vi.fn(),
  teamByProject: {} as Record<string, import('../../products/work/teamApi').TeamTabState>,
}))

vi.mock('../../services/clientEvents', () => ({ reportClientEvent: vi.fn() }))
vi.mock('../../hooks/useLiveRefetch', () => ({ useLiveRefetch: (_: unknown, options: { refetchProjects?: typeof f.scoped }) => { f.scoped = options.refetchProjects } }))
vi.mock('../../products/work/teamApi', async actual => {
  const real = await actual<typeof import('../../products/work/teamApi')>()
  return { ...real, useTeamTabs: () => f.teamByProject }
})
vi.mock('../../utils/productWorkspaceNavigation', () => ({ openProductWorkspace: f.openProductWorkspace }))
vi.mock('../../utils/appNavigation', () => ({ openAppProduct: f.openAppProduct }))
vi.mock('../../utils/openAgentTab', () => ({ openAgentTab: f.openAgentTab }))

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

afterEach(() => {
  clearSideChatListCache()
  f.teamByProject = {}
  window.localStorage.clear()
  useChatStore.setState({ activeSessionsCache: [], activeTabId: null, chatTabs: {} })
  useProductSurfaceStore.setState({ selectedWorkProjectId: null })
  vi.restoreAllMocks()
  vi.clearAllMocks()
})

it('groups threads into Active now and Recent, filters, pins, and opens a thread', async () => {
  const spy = vi.spyOn(agentApi, 'listAgentProfileSideChats').mockImplementation(async (_profile, projectId) => {
    if (projectId === 'p1') {
      return [
        { can_write: true, pinned: true, conversation_key: 'p1', name: 'Main', is_default_agent: true, session_id: 's-main', last_message_at: '2026-11-25T10:00:00Z' },
        { can_write: true, pinned: true, conversation_key: 'p1:chat:ui', name: 'UI review', session_id: 's-ui', provider: 'claude-code', last_message_at: '2026-11-25T12:00:00Z' },
      ]
    }
    return [
      { can_write: true, pinned: true, conversation_key: 'p2:chat:rel', name: 'Release check', session_id: 's-rel', last_message_at: '2026-11-25T11:30:00Z' },
    ]
  })
  useChatStore.setState({
    activeSessionsCache: [
      { session_id: 's-ui', status: 'running', crew_project_id: 'p1' } as never,
      { session_id: 's-rel', status: 'idle', needs_user_input: true, crew_project_id: 'p2' } as never,
    ],
  })

  const host = document.createElement('div')
  document.body.append(host)
  const root = createRoot(host)
  const projects = [{ id: 'p1', name: 'Acme' }, { id: 'p2', name: 'Release' }]
  try {
    await act(async () => {
      root.render(<SidebarThreadsView projects={projects} scope="local:owner" />)
      await Promise.resolve()
      await Promise.resolve()
    })
    expect(spy).toHaveBeenCalledTimes(2)
    expect(host.querySelector('[aria-label="Filter threads"]')).toBeNull()
    const activeItems = [...host.querySelectorAll('section[aria-label="Active threads"] [role="listitem"]')]
    expect(activeItems[0].textContent).toContain('Release check') // Needs you first
    expect(activeItems[0].textContent).toContain('Needs you')
    expect(activeItems[0].querySelector('[data-thread-status-dot]')).toBeTruthy()
    expect(activeItems[1].textContent).toContain('UI review')
    expect(activeItems[1].textContent).not.toContain('Working')
    expect(activeItems[1].querySelector('svg, img, [aria-label]')).toBeTruthy()
    const recentSection = host.querySelector('section[aria-label="Recent threads"]')!
    expect(recentSection.textContent).toContain('Main')
    expect(recentSection.querySelector('[data-thread-status-dot]')).toBeNull()

    // Pin Main.
    const pinMain = host.querySelector<HTMLButtonElement>('button[aria-label="Pin Main"]')!
    await act(async () => pinMain.click())
    expect(host.querySelector('section[aria-label="Pinned threads"]')?.textContent).toContain('Main')

    // Clicking UI review navigates to its project and agent.
    const uiRow = [...host.querySelectorAll<HTMLButtonElement>('[role="listitem"]')].find(b => b.textContent?.includes('UI review'))!
    await act(async () => uiRow.click())
    expect(f.openProductWorkspace).toHaveBeenCalledWith('work')
    expect(f.openAppProduct).toHaveBeenCalledWith({ surface: 'work', id: 'p1', agent: 'ui' })
  } finally {
    await act(async () => root.unmount())
    host.remove()
  }
})

it('shows an error card when loading fails and retries on click', async () => {
  const spy = vi.spyOn(agentApi, 'listAgentProfileSideChats')
    .mockRejectedValueOnce(new Error('network'))
    .mockResolvedValueOnce([{ can_write: true, pinned: true, conversation_key: 'p1', name: 'Main', is_default_agent: true, session_id: 's1' }])

  const host = document.createElement('div')
  document.body.append(host)
  const root = createRoot(host)
  try {
    await act(async () => {
      root.render(<SidebarThreadsView projects={[{ id: 'p1', name: 'Acme' }]} scope="local:owner" />)
      await Promise.resolve()
      await Promise.resolve()
    })
    expect(host.querySelector('[role="alert"]')?.textContent).toContain('Couldn’t load recent threads')
    const retry = [...host.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent === 'Try again')!
    await act(async () => {
      retry.click()
      await Promise.resolve()
      await Promise.resolve()
    })
    expect(spy).toHaveBeenCalledTimes(2)
    expect(host.textContent).toContain('Main')
  } finally {
    await act(async () => root.unmount())
    host.remove()
  }
})

it('shows hover-only automation mark on scheduled threads without reach badge', async () => {
  vi.spyOn(agentApi, 'listAgentProfileSideChats').mockResolvedValue([
    { can_write: true, pinned: true, conversation_key: 'p1', name: 'Main', is_default_agent: true, session_id: 's-main', last_message_at: '2026-11-25T10:00:00Z' },
    { can_write: true, pinned: true, conversation_key: 'p1:chat:idle', name: 'Quiet', session_id: 's-idle', last_message_at: '2026-11-25T09:00:00Z' },
  ])
  f.teamByProject = {
    p1: {
      unbound: true,
      error: '',
      localSetups: {
        main: {
          reach: 'team',
          starts_on_own: true,
          automations: [
            { tab: 'main', kind: 'Schedule', name: 'Speed check', line: 'every 3 h · next in 1 h', on: true },
            { tab: 'main', kind: 'Watcher', name: 'Alert watch', line: 'when an event arrives', on: true },
            { tab: 'main', kind: 'Workflow', name: 'Nightly sync', line: 'every day at 02:00', on: true },
          ],
        },
      },
    },
  }

  const host = document.createElement('div')
  document.body.append(host)
  const root = createRoot(host)
  try {
    await act(async () => {
      root.render(<SidebarThreadsView projects={[{ id: 'p1', name: 'Acme' }]} scope="local:owner" />)
      await Promise.resolve()
      await Promise.resolve()
    })
    const rows = [...host.querySelectorAll<HTMLButtonElement>('[role="listitem"]')]
    const mainRow = rows.find(row => row.textContent?.includes('Main'))!
    const quietRow = rows.find(row => row.textContent?.includes('Quiet'))!
    const mark = mainRow.querySelector('[role="img"]')!
    expect(mark).toBeTruthy()
    expect(mark.className).toContain('hidden')
    expect(mark.className).toContain('group-hover/thread:inline-flex')
    expect(mark.getAttribute('aria-label')).toContain('Schedule: Speed check')
    expect(mark.getAttribute('aria-label')).toContain('Watcher: Alert watch')
    expect(mark.getAttribute('aria-label')).toContain('Workflow: Nightly sync')
    expect(mark.getAttribute('aria-label')).not.toContain('Shared with team')
    expect(quietRow.querySelector('[role="img"]')).toBeNull()
  } finally {
    await act(async () => root.unmount())
    host.remove()
  }
})

it('shows Worker or Child and parent name on nested thread subtitles with clean fallbacks', async () => {
  vi.spyOn(agentApi, 'listAgentProfileSideChats').mockResolvedValue([
    { can_write: true, pinned: true, conversation_key: 'p1:chat:lead', name: 'Frontend lead', session_id: 's-lead', last_message_at: '2026-11-25T10:00:00Z' },
    { can_write: true, pinned: false, conversation_key: 'p1:chat:hidden-parent', name: 'Archived lead', session_id: 's-hidden', last_message_at: '2026-11-25T08:00:00Z' },
    { can_write: true, pinned: true, conversation_key: 'p1:chat:worker', name: 'Layout check', session_id: 's-worker', forked_from: 'p1:chat:lead', worker: true, last_message_at: '2026-11-25T12:00:00Z' },
    { can_write: true, pinned: true, conversation_key: 'p1:chat:child', name: 'Second opinion', session_id: 's-child', forked_from: 'p1:chat:hidden-parent', worker: false, last_message_at: '2026-11-25T11:30:00Z' },
    { can_write: true, pinned: true, conversation_key: 'p1:chat:orphan-worker', name: 'Orphan worker', session_id: 's-ow', forked_from: 'p1:chat:deleted', worker: true, last_message_at: '2026-11-25T11:00:00Z' },
    { can_write: true, pinned: true, conversation_key: 'p1:chat:orphan-child', name: 'Orphan child', session_id: 's-oc', forked_from: 'p1:chat:deleted', last_message_at: '2026-11-25T10:30:00Z' },
  ])
  useChatStore.setState({
    activeSessionsCache: [
      { session_id: 's-worker', status: 'idle', needs_user_input: true, crew_project_id: 'p1' } as never,
    ],
  })

  const host = document.createElement('div')
  document.body.append(host)
  const root = createRoot(host)
  try {
    await act(async () => {
      root.render(<SidebarThreadsView projects={[{ id: 'p1', name: 'Acme' }]} scope="local:owner" />)
      await Promise.resolve()
      await Promise.resolve()
    })
    const rowByName = (label: string) =>
      [...host.querySelectorAll<HTMLButtonElement>('[role="listitem"]')].find(row => row.querySelector(`[title="${label}"]`)?.textContent === label)!

    const leadRow = rowByName('Frontend lead')
    expect(leadRow.querySelector('[data-thread-relation]')).toBeNull()
    expect(leadRow.querySelector('[title="Acme"]')).toBeTruthy()

    const workerRow = rowByName('Layout check')
    const workerBadge = workerRow.querySelector('[data-thread-relation="worker"]')!
    expect(workerBadge).toBeTruthy()
    expect(workerBadge.getAttribute('aria-label')).toBe('Worker')
    expect(workerBadge.querySelector('svg')).toBeTruthy()
    expect(workerRow.textContent).toContain('Frontend lead')
    expect(workerRow.textContent).toContain('Needs you')
    expect(workerRow.textContent).not.toContain('Worker')
    expect(workerRow.textContent).not.toContain('Child')
    expect(workerRow.querySelector('[title="Acme · Worker for Frontend lead · Needs you"]')).toBeTruthy()

    const childRow = rowByName('Second opinion')
    expect(childRow.querySelector('[data-thread-relation="child"]')?.textContent).toBe('Child')
    expect(childRow.textContent).toContain('Archived lead')
    expect(childRow.querySelector('[title="Acme · Child of Archived lead"]')).toBeTruthy()

    const orphanWorkerRow = rowByName('Orphan worker')
    const orphanWorkerBadge = orphanWorkerRow.querySelector('[data-thread-relation="worker"]')!
    expect(orphanWorkerBadge).toBeTruthy()
    expect(orphanWorkerBadge.querySelector('svg')).toBeTruthy()
    expect(orphanWorkerRow.querySelector('[title="Acme · Worker"]')).toBeTruthy()

    const orphanChildRow = rowByName('Orphan child')
    expect(orphanChildRow.querySelector('[data-thread-relation="child"]')?.textContent).toBe('Child')
    expect(orphanChildRow.querySelector('[title="Acme · Child"]')).toBeTruthy()
  } finally {
    await act(async () => root.unmount())
    host.remove()
  }
})

it('keeps only admitted threads on a partial refresh and never reuses them for another account', async () => {
  const row = (name: string) => ({ can_write: true, conversation_key: name, name, pinned: true, session_id: name })
  let round = 0
  vi.spyOn(agentApi, 'listAgentProfileSideChats').mockImplementation(async (_profile, id) => {
    if (round === 2) throw new Error('offline')
    if (id === 'first') return [row('Kept')]
    if (id === 'second' && !round) return [row('Removed')]
    if (id === 'second') throw { status: 403 }
    throw new Error('offline')
  })
  const host = document.createElement('div')
  const root = createRoot(host)
  const projects = ['first', 'second', 'third'].map(id => ({ id, name: id }))
  try {
    await act(async () => root.render(<SidebarThreadsView projects={projects} scope="one" />))
    expect(host.textContent).toContain('Removed')
    round++
    await act(async () => host.querySelector<HTMLButtonElement>('[role="alert"] button')!.click())
    expect(host.textContent).toContain('Kept')
    expect(host.textContent).not.toContain('Removed')
    round++
    await act(async () => invalidateChatIdentity())
    expect(host.textContent).not.toContain('Kept')
    expect(host.querySelector('[role="alert"]')).not.toBeNull()
  } finally {
    await act(async () => root.unmount())
  }
})

it('does not relist unchanged projects on reorder, addition or another project’s notice', async () => {
  const spy = vi.spyOn(agentApi, 'listAgentProfileSideChats').mockResolvedValue([])
  const root = createRoot(document.createElement('div'))
  const counts = () => {
    const reads: Record<string, number> = {}
    for (const [, id] of spy.mock.calls) if (id) reads[id] = (reads[id] ?? 0) + 1
    return reads
  }
  const show = (...ids: string[]) => root.render(<SidebarThreadsView projects={ids.map(id => ({ id, name: id }))} scope="one" />)
  try {
    await act(async () => show('a', 'b'))
    clearSideChatListCache() // prove no reads, even outside the fresh window
    await act(async () => show('b', 'a'))
    await act(async () => show('b', 'a', 'c'))
    expect(counts()).toEqual({ a: 1, b: 1, c: 1 })
    await act(async () => f.scoped!(new Set(['b', 'elsewhere'])))
    expect(counts()).toEqual({ a: 1, b: 2, c: 1 })
    expect(reportClientEvent).toHaveBeenCalledWith('project_menu_listed', {
      detail: expect.stringMatching(/^lists_before=3,after=1,ms=\d+$/),
    })
  } finally {
    await act(async () => root.unmount())
  }
})

it('keeps a pin on its connection across activation, never on a same-ID thread or another account', async () => {
  let active = 'local'
  vi.spyOn(desktop, 'getRawActiveWorkspaceId').mockImplementation(() => active)
  vi.spyOn(reader, 'sidebarChats').mockImplementation(async (_project, connection) => [{
    can_write: true, conversation_key: 'shared', pinned: true, name: connection ?? active, session_id: 'same',
  }])
  const host = document.createElement('div')
  const root = createRoot(host)
  const show = (scope: string) => root.render(<SidebarThreadsView scope={scope} projects={
    ['local', 'online'].map(id => ({ id: 'shared', name: 'Shared', connection: id === active ? undefined : { id } }))
  } />)
  const pinned = () => host.querySelectorAll('button[aria-pressed="true"]')
  try {
    await act(async () => show('one'))
    await act(async () => host.querySelector<HTMLButtonElement>('button[aria-label="Pin online"]')!.click())
    active = 'online'
    await act(async () => show('one'))
    expect(pinned()).toHaveLength(1)
    expect(pinned()[0].parentElement?.textContent).toContain('online')
    await act(async () => show('two'))
    expect(pinned()).toHaveLength(0)
    await act(async () => show('one'))
    expect(pinned()).toHaveLength(1)
  } finally {
    await act(async () => root.unmount())
  }
})
