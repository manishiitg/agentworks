// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { useScheduleRunsData } from './useScheduleRunsData'
import { schedulerApi } from '../../../api/scheduler'
import { useConnectedWorkStore } from '../../../stores/useConnectedWorkStore'
import { useWorkspaceConnectionStore } from '../../../stores/useWorkspaceConnectionStore'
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
    useWorkspaceConnectionStore.setState({ activeWorkspaceId: 'local' })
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

  it('merges schedules from connected online company servers, skips signed-out servers, and routes actions (#7516)', async () => {
    const prevElectron = (window as unknown as { electronAPI?: unknown }).electronAPI
    ;(window as unknown as { electronAPI?: unknown }).electronAPI = { getDesktopConnection: () => 'local' }
    try {
      useConnectedWorkStore.setState({
        connections: [
          { id: 'local', name: 'Local', server: '' },
          { id: 'srv-acme', name: 'Acme', server: 'https://acme.example.com' },
          { id: 'srv-signed-out', name: 'Old Server', server: 'https://old.example.com' },
          { id: 'ssh-devbox', name: 'devbox', server: '', kind: 'ssh', ssh_state: 'online' },
        ],
        inventory: {
          'srv-acme': { status: 'connected', projects: [] },
          'srv-signed-out': { status: 'sign_in', projects: [] },
        },
        onlinePlaces: [],
      })

      const localJob = makeJob('product-project:work:local-1:j1', 'Daily Mac check', 'Mac Project')
      const onlineJob = makeJob('product-project:work:online-1:j3', 'Online digest', 'Online Project')
      const sshJob = makeJob('product-project:work:ssh-1:j2', 'Nightly Linux build', 'Linux Repo')
      vi.mocked(schedulerApi.listJobs).mockImplementation(async (params) => {
        if (params?.connection === 'srv-acme') return { jobs: [onlineJob], total: 1, limit: 100, offset: 0 }
        if (params?.connection === 'ssh-devbox') return { jobs: [sshJob], total: 1, limit: 100, offset: 0 }
        return { jobs: [localJob], total: 1, limit: 100, offset: 0 }
      })
      vi.mocked(schedulerApi.disableJob).mockResolvedValue({ ...onlineJob, enabled: false })
      vi.mocked(schedulerApi.getJobRuns).mockResolvedValue({ runs: [], total: 0, limit: 200, offset: 0 })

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

      expect(schedulerApi.listJobs).toHaveBeenCalledWith(expect.objectContaining({ connection: 'srv-acme' }))
      expect(schedulerApi.listJobs).toHaveBeenCalledWith(expect.objectContaining({ connection: 'ssh-devbox' }))
      expect(schedulerApi.listJobs).not.toHaveBeenCalledWith(expect.objectContaining({ connection: 'srv-signed-out' }))
      expect(schedulerApi.listJobs).not.toHaveBeenCalledWith(expect.objectContaining({ connection: 'local' }))
      expect(latest!.panelJobs.map(j => j.id)).toEqual([localJob.id, onlineJob.id, sshJob.id])

      const taggedOnline = latest!.panelJobs.find(j => j.id === onlineJob.id)
      expect(taggedOnline?.workflow_label).toBe('Online Project · Acme')

      await act(async () => { await latest!.handleToggle(taggedOnline!) })
      expect(schedulerApi.disableJob).toHaveBeenCalledWith(onlineJob.id, 'srv-acme')

      await act(async () => { await latest!.toggleRunHistory(taggedOnline!) })
      expect(schedulerApi.getJobRuns).toHaveBeenCalledWith(onlineJob.id, 200, 0, 'srv-acme')
    } finally {
      ;(window as unknown as { electronAPI?: unknown }).electronAPI = prevElectron
    }
  })

  it('aggregates local Mac and SSH schedules when global Schedules is opened from an online server workspace (#7516)', async () => {
    const prevElectron = (window as unknown as { electronAPI?: unknown }).electronAPI
    ;(window as unknown as { electronAPI?: unknown }).electronAPI = { getDesktopConnection: () => 'srv-acme' }
    try {
      useWorkspaceConnectionStore.setState({ activeWorkspaceId: 'srv-acme' })
      useConnectedWorkStore.setState({
        connections: [
          { id: 'local', name: 'Local', server: '' },
          { id: 'srv-acme', name: 'Acme', server: 'https://acme.example.com' },
          { id: 'ssh-devbox', name: 'devbox', server: '', kind: 'ssh', ssh_state: 'online' },
        ],
        inventory: {},
        onlinePlaces: [],
      })

      const onlineJob = makeJob('product-project:work:online-1:j3', 'Online digest', 'Online Project')
      const localJob = makeJob('product-project:work:local-1:j1', 'Daily Mac check', 'Mac Project')
      const sshJob = makeJob('product-project:work:ssh-1:j2', 'Nightly Linux build', 'Linux Repo')
      vi.mocked(schedulerApi.listJobs).mockImplementation(async (params) => {
        if (params?.connection === 'local') return { jobs: [localJob], total: 1, limit: 100, offset: 0 }
        if (params?.connection === 'ssh-devbox') return { jobs: [sshJob], total: 1, limit: 100, offset: 0 }
        return { jobs: [onlineJob], total: 1, limit: 100, offset: 0 }
      })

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

      expect(schedulerApi.listJobs).toHaveBeenCalledWith(expect.objectContaining({ connection: 'local' }))
      expect(schedulerApi.listJobs).toHaveBeenCalledWith(expect.objectContaining({ connection: 'ssh-devbox' }))
      expect(schedulerApi.listJobs).not.toHaveBeenCalledWith(expect.objectContaining({ connection: 'srv-acme' }))
      expect(latest!.panelJobs.map(j => j.id)).toEqual([onlineJob.id, localJob.id, sshJob.id])
      expect(latest!.panelJobs.find(j => j.id === localJob.id)?.workflow_label).toBe('Mac Project · This Mac')
    } finally {
      ;(window as unknown as { electronAPI?: unknown }).electronAPI = prevElectron
    }
  })
})
