// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { AgentRowLine } from './SidebarAgentRowLine'
import { SidebarProjectDashboards } from './SidebarProjectDashboards'
import { sidebarExpansionKey, useSidebarExpansionStore } from '../../stores/useSidebarExpansionStore'

const mocks = vi.hoisted(() => ({
  crewDashboardsTab: vi.fn(),
  apiGet: vi.fn(),
}))

vi.mock('../../products/work/teamApi', () => ({
  crewDashboardsTab: (...args: unknown[]) => mocks.crewDashboardsTab(...args),
  // A project with no Team binding: its Team's projects are not read anywhere else.
  crewTerminalTarget: (project: string) => Promise.resolve({ project }),
}))
vi.mock('../../services/api', () => ({
  default: { get: (...args: unknown[]) => mocks.apiGet(...args) },
}))

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })
const host = document.createElement('div')
document.body.append(host)
const root = createRoot(host)

afterEach(async () => {
  await act(async () => root.render(null))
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

  it('AgentRowLine keeps only status dot visible at rest while revealing Team, schedule, CLI icon and age on hover (#4840)', async () => {
    const recentIso = new Date(Date.now() - 5 * 60_000).toISOString()
    await act(async () => root.render(
      <AgentRowLine
        name="chat & coding agents"
        inTeam={{ on: true, share: { inTeam: true, chatShare: 'live' as const } }}
        setup={{ reach: '' as const, starts_on_own: true, automations: [{ tab: 'main', kind: 'Schedule', name: 'Daily', line: '9 AM', on: true }] }}
        lastAt={recentIso}
        provider="claude-code"
        state="done"
        onClick={() => {}}
      />
    ))
    const button = host.querySelector('button')!
    expect(button.className).toContain('group')

    const teamMark = host.querySelector('[aria-label*="Team: everyone"]')!
    expect(teamMark.className).toContain('hidden')
    expect(teamMark.className).toContain('group-hover:inline-flex')

    const agoSpan = [...host.querySelectorAll('span')].find(el => el.textContent === '5m')!
    expect(agoSpan.className).toContain('hidden')
    expect(agoSpan.className).toContain('group-hover:inline')

    const scheduleMark = host.querySelector('[aria-label*="Daily"]')!
    expect(scheduleMark.className).toContain('hidden')
    expect(scheduleMark.className).toContain('group-hover:inline-flex')

    const cliMark = host.querySelector('[aria-label="Claude Code"]')!
    expect(cliMark.className).toContain('hidden')
    expect(cliMark.className).toContain('group-hover:inline-flex')

    const doneMark = host.querySelector('[data-theme-agent-state="done"]')!
    expect(doneMark.className).not.toContain('hidden')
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
    const toggle = [...host.querySelectorAll('button')].find(b => b.textContent?.includes('Dashboards · 8'))!
    expect(toggle).toBeTruthy()
    expect(toggle.getAttribute('aria-expanded')).toBe('false')

    await act(async () => toggle.click())
    const rowsBefore = host.querySelectorAll('[role="listitem"]')
    expect(rowsBefore).toHaveLength(5)
    expect(host.textContent).toContain('Dashboard 5')
    expect(host.textContent).not.toContain('Dashboard 6')

    const showAllBtn = [...host.querySelectorAll('button')].find(b => b.textContent?.includes('All 8 dashboards…'))!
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
})
