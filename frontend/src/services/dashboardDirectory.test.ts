// @vitest-environment happy-dom
import { describe, expect, it } from 'vitest'
import { macRelayedDashboardLink } from './dashboardDirectory'

describe('macRelayedDashboardLink', () => {
  it('rewrites Mac localhost short links and report URLs with mac_project', () => {
    window.history.replaceState({}, '', '/projects/demo')
    const shortRes = macRelayedDashboardLink('http://127.0.0.1:18743/d/23456789ab', 'proj-1')
    expect(shortRes).toEqual({ path: '/d/23456789ab?mac_project=proj-1', isLocalHost: true })

    const reportRes = macRelayedDashboardLink('http://localhost:5173/report?path=Q3Jldy9kZW1v&document=db/reports/managed/x/index.html', 'proj-1')
    expect(reportRes?.isLocalHost).toBe(true)
    expect(reportRes?.path).toContain('/report?')
    expect(reportRes?.path).toContain('path=Q3Jldy9kZW1v')
    expect(reportRes?.path).toContain('mac_project=proj-1')
  })

  it('ignores external origins and non-dashboard paths', () => {
    expect(macRelayedDashboardLink('https://example.com/d/23456789ab', 'proj-1')).toBeNull()
    expect(macRelayedDashboardLink('http://127.0.0.1:18743/settings', 'proj-1')).toBeNull()
    expect(macRelayedDashboardLink('http://127.0.0.1:18743/d/23456789ab', '')).toBeNull()
  })
})
