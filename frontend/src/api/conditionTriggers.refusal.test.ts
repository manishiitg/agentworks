// @vitest-environment happy-dom
import { beforeEach, describe, expect, it, vi } from 'vitest'

const { get, crewPanel } = vi.hoisted(() => ({ get: vi.fn(), crewPanel: new Map<string, () => void>() }))

vi.mock('axios', () => ({ default: { get: (...args: unknown[]) => get(...args), post: vi.fn() } }))
vi.mock('../services/api', () => ({ getApiBaseUrl: () => '', getAuthToken: () => '' }))
vi.mock('../services/liveFeed', () => {
  const feed = {
    subscribe: (_kinds: string[], _workflow: unknown, onChange: () => void, project: string) => {
      crewPanel.set(project, onChange)
      return () => { crewPanel.delete(project) }
    },
  }
  return { liveFeed: { ...feed, forProject: () => feed } }
})

import { conditionTriggersApi, invalidateConditionTriggersCache } from './conditionTriggers'

const refused = { response: { status: 403, data: { code: 'project_unavailable' } } }

beforeEach(() => {
  invalidateConditionTriggersCache()
  get.mockReset()
  crewPanel.clear()
})

// Team health 18 Dec: a teammate's app asked for a refused project's Watcher list 2,479 times in two hours (up to 3 a
// second), because the shared list dropped the failed read and every caller asked the server again.
describe('Watcher list after a 403', () => {
  it('answers every caller from the refusal until that project changes', async () => {
    get.mockRejectedValue(refused)
    await expect(conditionTriggersApi.list('p-gone')).rejects.toBe(refused)
    await expect(conditionTriggersApi.list('p-gone')).rejects.toBe(refused)
    await expect(conditionTriggersApi.list('p-gone', 'work', true)).rejects.toBe(refused)
    expect(get).toHaveBeenCalledTimes(1)

    // Another project is still asked.
    get.mockResolvedValue({ data: { triggers: [] } })
    await conditionTriggersApi.list('p-other')
    expect(get).toHaveBeenCalledTimes(2)

    // Access changes: a crew_panel notice for the project asks again.
    crewPanel.get('p-gone')?.()
    await conditionTriggersApi.list('p-gone')
    expect(get).toHaveBeenCalledTimes(3)
  })

  it('asks again after team-updated for that project', async () => {
    get.mockRejectedValueOnce(refused)
    await expect(conditionTriggersApi.list('p-gone')).rejects.toBe(refused)
    window.dispatchEvent(new CustomEvent('agentworks:team-updated', { detail: { project: 'p-gone' } }))
    get.mockResolvedValue({ data: { triggers: [] } })
    await conditionTriggersApi.list('p-gone')
    expect(get).toHaveBeenCalledTimes(2)
  })

  it('does not remember other failures', async () => {
    get.mockRejectedValueOnce({ response: { status: 502 } })
    await expect(conditionTriggersApi.list('p-flaky')).rejects.toBeTruthy()
    get.mockResolvedValue({ data: { triggers: [] } })
    await conditionTriggersApi.list('p-flaky')
    expect(get).toHaveBeenCalledTimes(2)
  })
})
