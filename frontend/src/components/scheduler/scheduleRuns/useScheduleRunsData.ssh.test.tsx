// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { useScheduleRunsData } from './useScheduleRunsData'
import { schedulerApi } from '../../../api/scheduler'
import { useConnectedWorkStore } from '../../../stores/useConnectedWorkStore'
import type { ScheduledJob } from '../../../services/api-types'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

vi.mock('../../../api/scheduler', () => ({
  schedulerApi: {
    listJobs: vi.fn(),
    getConfig: vi.fn(async () => ({ globally_paused: false })),
    disableJob: vi.fn(),
    enableJob: vi.fn(),
    updateJob: vi.fn(),
    deleteJob: vi.fn(),
    triggerJob: vi.fn(),
    stopJob: vi.fn(),
    getJobRuns: vi.fn(),
    updateConfig: vi.fn(),
  },
}))

vi.mock('../../../hooks/useLiveRefetch', () => ({ useLiveRefetch: () => {} }))
vi.mock('../../../hooks/useCanWriteWorkflow', () => ({ useCanWriteWorkflow: () => true }))

function makeJob(id: string, name: string, label: string): ScheduledJob {
  return {
    id,
    name,
    entity_type: 'product',
    workflow_label: label,
    cron_expression: '0 9 * * *',
    timezone: 'UTC',
    enabled: true,
    created_at: '2026-12-12T00:00:00Z',
    updated_at: '2026-12-12T00:00:00Z',
  } as ScheduledJob
}

describe('useScheduleRunsData SSH machine aggregation (#7236)', () => {
  let root: ReturnType<typeof createRoot> | undefined

  afterEach(async () => {
    await act(async () => root?.unmount())
    document.body.innerHTML = ''
    useConnectedWorkStore.setState({ connections: [], inventory: {}, onlinePlaces: [] })
    vi.clearAllMocks()
  })

  it('merges schedules from connected SSH machines into the Mac global Schedules view and routes toggle to that machine', async () => {
    const prevElectron = (window as unknown as { electronAPI?: unknown }).electronAPI
    ;(window as unknown as { electronAPI?: unknown }).electronAPI = { getDesktopConnection: () => 'local' }
    try {
      useConnectedWorkStore.setState({
        connections: [
          { id: 'ssh-devbox', name: 'devbox', server: '', kind: 'ssh', ssh_state: 'online' },
          { id: 'ssh-offline', name: 'oldbox', server: '', kind: 'ssh', ssh_state: 'offline' },
        ],
        inventory: {},
        onlinePlaces: [],
      })

      const localJob = makeJob('product-project:work:local-1:j1', 'Daily Mac check', 'Mac Project')
      const sshJob = makeJob('product-project:work:ssh-1:j2', 'Nightly Linux build', 'Linux Repo')
      vi.mocked(schedulerApi.listJobs).mockImplementation(async (params) => {
        if (params?.connection === 'ssh-devbox') return { jobs: [sshJob], total: 1, limit: 100, offset: 0 }
        return { jobs: [localJob], total: 1, limit: 100, offset: 0 }
      })
      vi.mocked(schedulerApi.disableJob).mockResolvedValue({ ...sshJob, enabled: false })

      let latest: ReturnType<typeof useScheduleRunsData> | null = null
      function Harness() {
        latest = useScheduleRunsData({ onClose: () => {}, entityType: 'product', productProfileId: 'work' })
        return null
      }

      const host = document.createElement('div')
      document.body.appendChild(host)
      root = createRoot(host)
      await act(async () => { root!.render(<Harness />) })
      await act(async () => { await Promise.resolve(); await Promise.resolve() })

      expect(schedulerApi.listJobs).toHaveBeenCalledWith(expect.objectContaining({ connection: 'ssh-devbox' }))
      expect(schedulerApi.listJobs).not.toHaveBeenCalledWith(expect.objectContaining({ connection: 'ssh-offline' }))
      expect(latest!.panelJobs.map(j => j.id)).toEqual([localJob.id, sshJob.id])
      const tagged = latest!.panelJobs.find(j => j.id === sshJob.id)
      expect(tagged?.workflow_label).toBe('Linux Repo · devbox')

      await act(async () => { await latest!.handleToggle(tagged!) })
      expect(schedulerApi.disableJob).toHaveBeenCalledWith(sshJob.id, 'ssh-devbox')
    } finally {
      ;(window as unknown as { electronAPI?: unknown }).electronAPI = prevElectron
    }
  })
})
