// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { agentTeamShareFromRow } from '../chat/AgentInTeamMark'
import { AgentRowLine } from './SidebarAgentRowLine'
import { SidebarProjectDashboards } from './SidebarProjectDashboards'
import { sidebarExpansionKey, useSidebarExpansionStore } from '../../stores/useSidebarExpansionStore'

const mocks = vi.hoisted(() => ({
  crewDashboardsTab: vi.fn(),
  apiGet: vi.fn(),
  startCreateDraft: vi.fn(),
}))

vi.mock('../../services/clientEvents', () => ({ reportClientEvent: vi.fn() }))
vi.mock('./sidebarProjectCreateDraft', () => ({
  startSidebarProjectCreateDraft: (...args: unknown[]) => mocks.startCreateDraft(...args),
  startSidebarDraft: vi.fn(),
}))

vi.mock('../../products/work/teamApi', () => ({
  crewDashboardsTab: (...args: unknown[]) => mocks.crewDashboardsTab(...args),
  // A project with no Team binding: its Team's projects are not read anywhere else.
  crewTerminalTarget: (project: string) => Promise.resolve({ project }),
}))
vi.mock('../../services/api', async importOriginal => ({  ...await importOriginal<typeof import('../../services/api')>(),
  default: { get: (...args: unknown[]) => mocks.apiGet(...args) },
}))

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })
const host = document.createElement('div')
document.body.append(host)
const root = createRoot(host)

afterEach(async () => {
  await act(async () => root.render(null))
  window.localStorage.clear()
  vi.clearAllMocks()
  useSidebarExpansionStore.setState({ expanded: {} })
})

describe('Calm left menu (#4797)', () => {
  it('toggle keeps multiple sibling projects open at the same time (#4801)', () => {
    const k1 = sidebarExpansionKey('local', 'crew', 'local', 'proj-1')
    const k2 = sidebarExpansionKey('local', 'crew', 'local', 'proj-2')
    useSidebarExpansionStore.setState({ expanded: { [k1]: true } })

    useSidebarExpansionStore.getState().toggle(k2, false)

    const { expanded } = useSidebarExpansionStore.getState()
    expect(expanded[k1]).toBe(true)
    expect(expanded[k2]).toBe(true)
  })

  it('AgentRowLine keeps rows calm at rest and reveals schedule, CLI icon and age on hover; the share icon stays (owner, 8–9 Dec; #8197)', async () => {
    const recentIso = new Date(Date.now() - 5 * 60_000).toISOString()
    await act(async () => root.render(
      <AgentRowLine
        name="chat & coding agents"
        teamShare={agentTeamShareFromRow({ mine: true, shared: true })}
        setup={{ reach: 'team' as const, starts_on_own: true, automations: [{ tab: 'main', kind: 'Schedule', name: 'Daily', line: '9 AM', on: true }] }}
        lastAt={recentIso}
        provider="claude-code"
        state="done"
        onClick={() => {}}
      />
    ))
    const button = host.querySelector('button')!
    expect(button.className).toContain('group')

    // An agent the Team can ask keeps its team icon visible (#8197); setup.reach stays suppressed.
    const teamMark = button.querySelector('[aria-label="The Team can ask it"]')!
    expect(teamMark.className).not.toContain('hidden')
    expect(button.querySelector('[aria-label*="Shared with team"]')).toBeNull()

    const scheduleMark = button.querySelector('[aria-label*="Daily"]')!
    expect(scheduleMark.className).toContain('hidden')
    expect(scheduleMark.className).toContain('group-hover:inline-flex')

    const cliMark = button.querySelector('[aria-label="Claude Code"]')!
    expect(cliMark.className).toContain('hidden')
    expect(cliMark.className).toContain('group-hover:inline-flex')

    const agoSpan = [...button.querySelectorAll('span')].find(el => el.textContent === '5m')!
    expect(agoSpan.className).toContain('hidden')
    expect(agoSpan.className).toContain('group-hover:inline')

    const tip = button.getAttribute('title') || ''
    for (const part of ['The Team can ask it', 'Daily 9 AM', 'Claude Code', '5m']) expect(tip).toContain(part)

    const doneMark = host.querySelector('[data-theme-agent-state="done"]')!
    expect(doneMark.className).not.toContain('hidden')
  })

  it('AgentRowLine keeps one clean left text spine and quiets nested sub-chats (#6103)', async () => {
    await act(async () => root.render(
      <>
        <AgentRowLine
          name="Team helper"
          person="Ana"
          pairJoin="joined"
          state={null}
          onClick={() => {}}
        />
        <AgentRowLine
          name="Worker child"
          workerFor="Parent"
          nested
          state={null}
          onClick={() => {}}
        />
      </>
    ))
    const [pairedRow, nestedRow] = [...host.querySelectorAll('button[role="listitem"]')]
    expect(pairedRow.firstElementChild?.textContent).toBe('Team helper')
    const pairChildren = [...pairedRow.children]
    const pairSpacerIndex = pairChildren.findIndex(el => el.className.includes('flex-1'))
    const pairMarkIndex = pairChildren.findIndex(el => el.getAttribute('aria-label') === 'Paired with Ana')
    expect(pairSpacerIndex).toBeGreaterThan(-1)
    expect(pairMarkIndex).toBeGreaterThan(pairSpacerIndex)

    expect(nestedRow.getAttribute('data-nested')).toBe('true')
    expect(nestedRow.className).toContain('h-[26px]')
    expect(nestedRow.className).toContain('text-[12.5px]')
    expect(nestedRow.className).toContain('text-muted-foreground')
    expect(nestedRow.firstElementChild?.textContent).toBe('Worker child')
    expect(nestedRow.querySelector('[aria-label^="Worker for"]')).toBeNull()
    expect(nestedRow.getAttribute('title')).toContain('Worker for Parent')
  })

  it('paired rows use only the pairing mark even when shared; Private shows none (#8705)', () => {
    act(() => root.render(<>
      <AgentRowLine name="Paired helper" teamShare={agentTeamShareFromRow({ mine: true, audience: 'chosen', people: [{ name: 'Ben' }, { name: 'Priya' }] })} state={null} onClick={() => {}} />
      <AgentRowLine name="Both helper" teamShare={agentTeamShareFromRow({ mine: true, audience: 'whole_team', shared: true })} state={null} onClick={() => {}} />
      <AgentRowLine name="Private helper" state={null} onClick={() => {}} />
    </>))
    const [paired, both, solo] = [...host.querySelectorAll('button[role="listitem"]')]
    expect(paired.querySelector('[aria-label="Paired with Ben, Priya"]')).not.toBeNull()
    expect(paired.querySelector('svg[class*="lucide-users"]')).toBeNull()
    expect(both.querySelector('[aria-label="Paired with the whole Team · The Team can ask it"]')).not.toBeNull()
    expect(both.querySelectorAll('svg.lucide-arrow-left-right')).toHaveLength(1)
    expect(both.querySelector('svg[class*="lucide-users"]')).toBeNull()
    expect(solo.querySelector('[role="img"][aria-label*="Paired"], [role="img"][aria-label*="Team can ask"]')).toBeNull()
  })

  it('AgentRowLine renders a crisp monochrome card pill for active and folded-ancestor rows (#6184)', async () => {
    await act(async () => root.render(
      <>
        <AgentRowLine name="Selected chat" active state={null} onClick={() => {}} />
        <AgentRowLine name="Folded parent" containsActive state={null} onClick={() => {}} />
      </>
    ))
    const [activeRow, ancestorRow] = [...host.querySelectorAll('button[role="listitem"]')]
    expect(activeRow.getAttribute('aria-current')).toBe('page')
    expect(activeRow.className).toContain('bg-card')
    expect(activeRow.className).toContain('ring-border/75')
    expect(activeRow.className).not.toContain('bg-primary')
    expect(activeRow.firstElementChild?.textContent).toBe('Selected chat')
    expect(activeRow.querySelector('[data-sidebar-active-bar]')).toBeNull()

    expect(ancestorRow.getAttribute('data-contains-active')).toBe('true')
    expect(ancestorRow.className).toContain('bg-card/70')
    expect(ancestorRow.className).not.toContain('bg-primary')
  })

  it('SidebarProjectDashboards uses quiet disclosure and caps inline rows at 5 with an All N dashboards toggle', async () => {
    const items = Array.from({ length: 8 }, (_, idx) => ({
      kind: 'dashboard',
      path: `db/reports/d-${idx + 1}.html`,
      title: `Dashboard ${idx + 1}`,
      workspace: 'Crew/demo',
      from_team: false,
    }))
    // The menu reads live and motion dashboards separately; these are all live ones.
    mocks.crewDashboardsTab.mockImplementation((_target: unknown, kind: string) => Promise.resolve({ workspace: 'Crew/demo', items: kind === 'dashboard' ? items : [] }))
    mocks.apiGet.mockResolvedValue({ data: { dashboards: [] } })

    await act(async () => root.render(<SidebarProjectDashboards projectId="demo" />))
    const toggle = [...host.querySelectorAll('button')].find(b => b.textContent?.includes('Apps · 8'))!
    expect(toggle).toBeTruthy()
    expect(toggle.getAttribute('aria-expanded')).toBe('false')

    await act(async () => toggle.click())
    const rowsBefore = host.querySelectorAll('[role="listitem"]')
    expect(rowsBefore).toHaveLength(5)
    expect(host.textContent).toContain('Dashboard 5')
    expect(host.textContent).not.toContain('Dashboard 6')

    const showAllBtn = [...host.querySelectorAll('button')].find(b => b.textContent?.includes('All 8 apps…'))!
    expect(showAllBtn).toBeTruthy()
    await act(async () => showAllBtn.click())
    expect(host.querySelectorAll('[role="listitem"]')).toHaveLength(8)
    expect(host.textContent).toContain('Show fewer')

    // Collapsing the disclosure must not refetch dashboards-tab or crew-dashboards.
    const tabCallsBeforeCollapse = mocks.crewDashboardsTab.mock.calls.length
    const apiCallsBeforeCollapse = mocks.apiGet.mock.calls.length
    await act(async () => toggle.click())
    expect(toggle.getAttribute('aria-expanded')).toBe('false')
    expect(mocks.crewDashboardsTab.mock.calls.length).toBe(tabCallsBeforeCollapse)
    expect(mocks.apiGet.mock.calls.length).toBe(apiCallsBeforeCollapse)
  })

  it('restores Apps after activation without opening the same project ID on another connection', async () => {
    mocks.crewDashboardsTab.mockResolvedValue({
      filter: 'sidebar', workspace: 'Crew/demo',
      items: [{ kind: 'dashboard', path: 'reports/demo.html', title: 'Example', workspace: 'Crew/demo' }],
    })
    mocks.apiGet.mockResolvedValue({ data: { dashboards: [] } })
    const render = async (connection: string, active = false) => {
      await act(async () => root.render(<SidebarProjectDashboards projectId="demo"
        connection={active ? undefined : connection} preferences={{ account: 'owner', connection }} />))
      return host.querySelector<HTMLButtonElement>('button[aria-expanded]')!
    }
    // Prior explicit connection choices already have the right scope. An
    // empty connection meant whichever workspace was active, not necessarily local.
    localStorage.setItem('agentworks.sidebar.section.["owner","remote","demo","apps"]', 'open')
    localStorage.setItem('agentworks.sidebar.section.["owner","","demo","apps"]', 'open')
    localStorage.setItem('agentworks.sidebar.section.["other","local","demo","apps"]', 'open')
    expect((await render('remote')).getAttribute('aria-expanded')).toBe('true')
    expect((await render('local', true)).getAttribute('aria-expanded')).toBe('false')
    const active = await render('remote', true)
    expect(active.getAttribute('aria-expanded')).toBe('true')
    await act(async () => active.click())
    await act(async () => root.render(null))
    expect((await render('remote')).getAttribute('aria-expanded')).toBe('false')
  })

  it('SidebarProjectDashboards uses one kind=sidebar request on updated servers and renders both live and motion rows', async () => {
    mocks.crewDashboardsTab.mockResolvedValue({
      filter: 'sidebar',
      workspace: 'Crew/demo',
      items: [
        { kind: 'dashboard', path: 'db/reports/sales.html', title: 'Sales', workspace: 'Crew/demo', from_team: false },
        { kind: 'motion', path: 'db/reports/promo.html', title: 'Promo Reel', workspace: 'Crew/demo', from_team: false },
      ],
    })
    mocks.apiGet.mockResolvedValue({ data: { dashboards: [] } })

    await act(async () => root.render(<SidebarProjectDashboards projectId="demo" />))
    expect(mocks.crewDashboardsTab).toHaveBeenCalledTimes(1)
    expect(mocks.crewDashboardsTab).toHaveBeenCalledWith({ project: 'demo', connection: undefined }, 'sidebar')

    const toggle = [...host.querySelectorAll('button')].find(b => b.textContent?.includes('Apps · 2'))!
    expect(toggle).toBeTruthy()
    await act(async () => toggle.click())
    expect(host.textContent).toContain('Sales')
    expect(host.textContent).toContain('Promo Reel')
  })

  it('SidebarProjectDashboards falls back to dashboard+motion when an older server ignores kind=sidebar', async () => {
    mocks.crewDashboardsTab.mockImplementation((_target: unknown, kind: string) => {
      if (kind === 'sidebar') return Promise.resolve({ filter: 'all', workspace: 'Crew/demo', items: [] })
      if (kind === 'dashboard') {
        return Promise.resolve({
          filter: 'dashboard',
          workspace: 'Crew/demo',
          items: [{ kind: 'dashboard', path: 'db/reports/sales.html', title: 'Sales', workspace: 'Crew/demo', from_team: false }],
        })
      }
      return Promise.resolve({
        filter: 'motion',
        workspace: 'Crew/demo',
        items: [{ kind: 'motion', path: 'db/reports/promo.html', title: 'Promo Reel', workspace: 'Crew/demo', from_team: false }],
      })
    })
    mocks.apiGet.mockResolvedValue({ data: { dashboards: [] } })

    await act(async () => root.render(<SidebarProjectDashboards projectId="demo" />))
    expect(mocks.crewDashboardsTab.mock.calls.map(c => c[1])).toEqual(['sidebar', 'dashboard', 'motion'])
    const toggle = [...host.querySelectorAll('button')].find(b => b.textContent?.includes('Apps · 2'))!
    expect(toggle).toBeTruthy()
  })

  it('SidebarProjectDashboards stays visible when empty and offers Add a new app (#7663)', async () => {
    mocks.crewDashboardsTab.mockResolvedValue({ filter: 'sidebar', workspace: 'Crew/demo', items: [] })
    mocks.apiGet.mockResolvedValue({ data: { dashboards: [] } })

    await act(async () => root.render(<SidebarProjectDashboards projectId="demo" />))
    const toggle = host.querySelector<HTMLButtonElement>('button[aria-expanded]')!
    expect(toggle).toBeTruthy()
    expect(toggle.textContent).toBe('Apps')
    expect(toggle.getAttribute('aria-expanded')).toBe('false')

    await act(async () => toggle.click())
    const addBtn = [...host.querySelectorAll('button')].find(b => b.textContent?.includes('Add a new app'))!
    expect(addBtn).toBeTruthy()
    await act(async () => addBtn.click())
    expect(mocks.startCreateDraft).toHaveBeenCalledWith('demo', 'app', undefined)
  })
})
