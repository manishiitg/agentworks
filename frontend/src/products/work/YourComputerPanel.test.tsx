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
const live = vi.hoisted(() => ({ notices: new Set<() => void>() }))
vi.mock('../../services/liveFeed', () => {
  const feed = {
    subscribe: (_kinds: string[], _workflow: string | null, onChange: () => void) => { live.notices.add(onChange); return () => { live.notices.delete(onChange) } },
    forProject: () => feed,
    getStatus: () => 'live',
    onStatus: () => () => {},
  }
  return { liveFeed: feed }
})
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

// #8001: crew-sync was polled every 5 s per panel (~1,600 req/h on a Mac). It is read on mount, after a
// crew_panel notice for the project (one read per burst), and otherwise once a minute.
it('reads crew-sync status on crew_panel notices instead of every 5 s', async () => {
  vi.mocked(api.get).mockResolvedValue({ data: { place: 'mac' } })
  const host = document.createElement('div'), root = createRoot(host)
  function Probe() {
    const place = useYourComputerSummary(true, 'woken-proj')
    return <span>{place || 'none'}</span>
  }
  try {
    await act(async () => { root.render(<Probe />); await Promise.resolve() })
    expect(api.get).toHaveBeenCalledTimes(1)
    await act(async () => { vi.advanceTimersByTime(55_000); await Promise.resolve() })
    expect(api.get).toHaveBeenCalledTimes(1)
    await act(async () => { live.notices.forEach(notify => { notify(); notify(); notify() }); vi.advanceTimersByTime(1_000); await Promise.resolve() })
    expect(api.get).toHaveBeenCalledTimes(2)
    await act(async () => { vi.advanceTimersByTime(5_000); await Promise.resolve() })
    expect(api.get).toHaveBeenCalledTimes(3) // the 60 s fallback
  } finally {
    await act(async () => root.unmount())
  }
  expect(live.notices.size).toBe(0)
})

// Remote Control, a task's page and Artifacts stay in the side pane next to the chat; only Autopilot opened wide takes the full width (owner, 8 Dec).
it('uses the side pane for Remote Control, task pages and Artifacts and Team and full width for wide Autopilot', () => {
  expect(accessSectionUsesFullWidth('mac')).toBe(false)
  expect(accessSectionUsesFullWidth('mac', 'mac')).toBe(false)
  expect(accessSectionUsesFullWidth('team', 'mac')).toBe(false)
  expect(accessSectionUsesFullWidth('team', 'team')).toBe(false)
  expect(accessSectionUsesFullWidth('team')).toBe(false)
  expect(accessSectionUsesFullWidth('tasks')).toBe(false)
  expect(accessSectionUsesFullWidth('tasks', 'mac')).toBe(false)
  expect(accessSectionUsesFullWidth('autopilot', 'mac')).toBe(true)
  expect(accessSectionUsesFullWidth('artifacts')).toBe(false)
  expect(accessSectionUsesFullWidth('dashboards')).toBe(false)
})
