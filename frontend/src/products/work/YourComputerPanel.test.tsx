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

// #4651: after a 403 crew_sync_forbidden refusal, stop polling GET /api/crew-sync/{project}.
it('stops polling crew-sync status after a 403 refusal', async () => {
  vi.mocked(api.get).mockRejectedValue({ response: { status: 403, data: { error: { code: 'crew_sync_forbidden' } } } })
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
