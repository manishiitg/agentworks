// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { AgentRowLine } from './SidebarAgentRowLine'
import { SidebarProjectDashboards } from './SidebarProjectDashboards'
import { defaultAppearance } from '../../stores/appearanceTheme'
import { useAppearanceStore } from '../../stores/useAppearanceStore'
import { sidebarExpansionKey, useSidebarExpansionStore } from '../../stores/useSidebarExpansionStore'

const mocks = vi.hoisted(() => ({
  crewDashboardsTab: vi.fn(),
  apiGet: vi.fn(),
}))

vi.mock('../../products/work/teamApi', () => ({
  crewDashboardsTab: (...args: unknown[]) => mocks.crewDashboardsTab(...args),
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
  useAppearanceStore.setState({ current: defaultAppearance(), preview: null, display: null })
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

  it('AgentRowLine defaults to Calm (schedule and CLI icons hover-only, unread dot visible at rest) and supports Detailed (CLI left, quiet schedule right) (#4831)', async () => {
    const recentIso = new Date(Date.now() - 5 * 60_000).toISOString()
    const props = {
      name: 'chat & coding agents',
      inTeam: { on: true, share: { inTeam: true, chatShare: 'live' as const } },
      setup: { reach: '' as const, starts_on_own: true, automations: [{ kind: 'Schedule', name: 'Daily', line: '9 AM', on: true }] },
      lastAt: recentIso,
      provider: 'claude-code',
      state: 'done' as const,
      onClick: () => {},
    }
    await act(async () => root.render(<AgentRowLine {...props} />))
    const button = host.querySelector('button')!
    expect(button.className).toContain('group')

    const teamMark = host.querySelector('[aria-label*="Full chat"]')!
    expect(teamMark.className).toContain('hidden')
    expect(teamMark.className).toContain('group-hover:inline-flex')

    const agoSpan = [...host.querySelectorAll('span')].find(el => el.textContent === '5m')!
    expect(agoSpan.className).toContain('hidden')
    expect(agoSpan.className).toContain('group-hover:inline')

    // Calm (default): schedule clock and CLI icon reveal on hover only; status dot stays visible.
    const calmSchedule = host.querySelector('[aria-label*="Daily"]')!
    expect(calmSchedule.className).toContain('hidden')
    expect(calmSchedule.className).toContain('group-hover:inline-flex')
    const calmCli = host.querySelector('[aria-label="Claude Code"]')!
    expect(calmCli.className).toContain('hidden')
    const doneMark = host.querySelector('[data-theme-agent-state="done"]')!
    expect(doneMark.className).not.toContain('hidden')

    // Detailed mode: CLI icon visible on left before name; quiet schedule clock visible on right.
    await act(async () => {
      useAppearanceStore.setState({ current: { ...defaultAppearance(), layout: { sidebar_icons: 'detailed' } } })
    })
    const detailedCli = host.querySelector('[aria-label="Claude Code"]')!
    const nameSpan = [...host.querySelectorAll('span')].find(el => el.textContent === 'chat & coding agents')!
    const detailedSchedule = host.querySelector('[aria-label*="Daily"]')!
    expect(detailedCli.className).not.toContain('hidden')
    expect(detailedCli.compareDocumentPosition(nameSpan) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(detailedSchedule.className).not.toContain('hidden')
    expect(nameSpan.compareDocumentPosition(detailedSchedule) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('SidebarProjectDashboards uses quiet disclosure and caps inline rows at 5 with an All N dashboards toggle', async () => {
    const items = Array.from({ length: 8 }, (_, idx) => ({
      kind: 'dashboard',
      path: `db/reports/d-${idx + 1}.html`,
      title: `Dashboard ${idx + 1}`,
      workspace: 'Crew/demo',
      from_team: false,
    }))
    mocks.crewDashboardsTab.mockResolvedValue({ workspace: 'Crew/demo', items })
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
  })
})
