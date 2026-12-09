// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import api from '../../services/api'
import { accessSectionUsesFullWidth, useYourComputerSummary } from './YourComputerPanel'

vi.mock('../../services/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../services/api')>()
  return { ...actual, default: { get: vi.fn() } }
})
vi.mock('../../services/desktopConnections', () => ({ desktopRequest: vi.fn() }))
vi.mock('../../stores/useConnectedWorkStore', () => ({
  hasDesktopConnections: () => false,
  useConnectedWorkStore: (select: (state: unknown) => unknown) => select({ connections: [] }),
}))
vi.mock('../../utils/desktopConnection', () => ({ getRawActiveWorkspaceId: () => 'local' }))
vi.mock('./teamApi', () => ({ teamChanged: vi.fn() }))
Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

beforeEach(() => { vi.useFakeTimers() })
afterEach(() => { vi.useRealTimers(); vi.clearAllMocks() })

// #4651, #6687: after a 403 crew_sync_forbidden refusal, stop polling GET /api/crew-sync/{project}
// and do not restart polling across remounts or non-own team-updated broadcasts.
it('stops polling crew-sync status after a 403 refusal across remounts and team-updated', async () => {
  vi.mocked(api.get).mockRejectedValue({ response: { status: 403, data: { error: { code: 'crew_sync_forbidden', reason: 'crew_sync_forbidden' } } } })
  const host = document.createElement('div'), root = createRoot(host)
  function Probe() {
    const place = useYourComputerSummary(true, 'refused-proj')
    return <span>{place || 'none'}</span>
  }
  try {
    await act(async () => { root.render(<Probe />); await Promise.resolve() })
    expect(api.get).toHaveBeenCalledTimes(1)
    await act(async () => { vi.advanceTimersByTime(30_000); await Promise.resolve() })
    expect(api.get).toHaveBeenCalledTimes(1)
    // Unscoped non-own team-updated broadcast and remount must not restart 403 polling.
    await act(async () => { window.dispatchEvent(new Event('agentworks:team-updated')); await Promise.resolve() })
    await act(async () => { root.unmount() })
    const root2 = createRoot(host)
    try {
      await act(async () => { root2.render(<Probe />); await Promise.resolve() })
      await act(async () => { vi.advanceTimersByTime(30_000); await Promise.resolve() })
      expect(api.get).toHaveBeenCalledTimes(1)
    } finally {
      await act(async () => root2.unmount())
    }
  } finally {
    await act(async () => root.unmount())
  }
})

// Remote Control, a task's page and Artifacts stay in the side pane next to the chat; Team and Autopilot opened wide take the full width (owner, 8 Dec).
it('uses the side pane for Remote Control, task pages and Artifacts and full width for Team and wide Autopilot', () => {
  expect(accessSectionUsesFullWidth('mac')).toBe(false)
  expect(accessSectionUsesFullWidth('mac', 'mac')).toBe(false)
  expect(accessSectionUsesFullWidth('team', 'mac')).toBe(false)
  expect(accessSectionUsesFullWidth('team', 'team')).toBe(true)
  expect(accessSectionUsesFullWidth('team')).toBe(true)
  expect(accessSectionUsesFullWidth('tasks')).toBe(false)
  expect(accessSectionUsesFullWidth('tasks', 'mac')).toBe(false)
  expect(accessSectionUsesFullWidth('autopilot', 'mac')).toBe(true)
  expect(accessSectionUsesFullWidth('artifacts')).toBe(false)
  expect(accessSectionUsesFullWidth('dashboards')).toBe(false)
})
