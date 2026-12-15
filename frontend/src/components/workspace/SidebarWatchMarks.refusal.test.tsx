// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const { list, crewPanel } = vi.hoisted(() => ({ list: vi.fn(), crewPanel: new Map<string, () => void>() }))

vi.mock('../../api/conditionTriggers', () => ({
  CONDITION_TRIGGERS_CHANGED_EVENT: 'agentworks:condition-triggers-changed',
  conditionTriggersApi: { list: (...args: unknown[]) => list(...args) },
}))
vi.mock('../../services/liveFeed', () => {
  const feed = {
    subscribe: (kinds: string[], _workflow: unknown, onChange: () => void, project: string) => {
      if (kinds.includes('crew_panel')) crewPanel.set(project, onChange)
      return () => { crewPanel.delete(project) }
    },
  }
  return { liveFeed: { ...feed, forProject: () => feed }, liveFeedForProject: () => feed }
})

import { useProjectActiveWatches } from './SidebarWatchMarks'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

function Probe({ project }: { project: string }) {
  useProjectActiveWatches(project)
  return null
}

let root: Root | null = null
let host: HTMLDivElement | null = null
beforeEach(() => {
  vi.useFakeTimers()
  list.mockReset()
  crewPanel.clear()
})
afterEach(() => {
  act(() => root?.unmount())
  host?.remove()
  root = null
  host = null
  vi.useRealTimers()
})

async function mount(project: string) {
  host = document.createElement('div')
  document.body.appendChild(host)
  root = createRoot(host)
  await act(async () => root!.render(<Probe project={project} />))
}

// Team health 15 Dec: the left menu re-asked every minute for the watches of projects the person could no longer open
// (476 refusals a day for two projects). A 403 stops the poll until that project's access or Team changes.
describe('left-menu watches stop polling a refused project', () => {
  it('stops after a 403 and resumes on team-updated or a crew_panel notice for that project', async () => {
    list.mockRejectedValue({ response: { status: 403 } })
    await mount('p-gone')
    expect(list).toHaveBeenCalledTimes(1)

    await act(async () => { vi.advanceTimersByTime(5 * 60_000) })
    await act(async () => { window.dispatchEvent(new Event('focus')) })
    expect(list).toHaveBeenCalledTimes(1)

    // Another project's change does not wake it; this project's does, once.
    await act(async () => { window.dispatchEvent(new CustomEvent('agentworks:team-updated', { detail: { project: 'other' } })) })
    expect(list).toHaveBeenCalledTimes(1)
    await act(async () => { window.dispatchEvent(new CustomEvent('agentworks:team-updated', { detail: { project: 'p-gone' } })) })
    expect(list).toHaveBeenCalledTimes(2)

    // Still refused: stopped again; a crew_panel notice for the project asks once more.
    await act(async () => { vi.advanceTimersByTime(3 * 60_000) })
    expect(list).toHaveBeenCalledTimes(2)
    list.mockResolvedValue({ triggers: [] })
    await act(async () => { crewPanel.get('p-gone')?.() })
    expect(list).toHaveBeenCalledTimes(3)

    // Readable again: the minute poll is back.
    await act(async () => { vi.advanceTimersByTime(60_000) })
    expect(list).toHaveBeenCalledTimes(4)
  })

  it('keeps polling after a failure that is not a refusal', async () => {
    list.mockRejectedValue({ response: { status: 502 } })
    await mount('p-flaky')
    await act(async () => { vi.advanceTimersByTime(2 * 60_000) })
    expect(list).toHaveBeenCalledTimes(3)
  })
})
