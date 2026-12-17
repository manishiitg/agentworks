// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const mocks = vi.hoisted(() => ({
  apiGet: vi.fn(),
  target: vi.fn(),
  linked: vi.fn(),
  workflowRunsList: vi.fn(),
  openWorkflow: vi.fn(),
  setCompanyOpen: vi.fn(),
  startCreateDraft: vi.fn(),
  useLiveRefetch: vi.fn(),
  liveFeedListeners: [] as Array<() => void>,
  liveFeedForConnection: vi.fn(),
}))

vi.mock('../../products/work/teamApi', () => ({ crewTerminalTarget: mocks.target, crewSidebarWorkflows: mocks.linked }))
vi.mock('../../stores/useAuthStore', () => ({ useAuthStore: () => 'owner' }))
vi.mock('../../services/api', async importOriginal => ({
  ...await importOriginal<typeof import('../../services/api')>(),
  default: { get: mocks.apiGet },
}))
vi.mock('../../api/workflowRuns', () => ({
  workflowRunsApi: { list: mocks.workflowRunsList },
}))
vi.mock('../../products/work/projectWorkflowOpen', () => ({
  useProjectWorkflowPage: Object.assign(
    (selector: (s: { page: null }) => unknown) => selector({ page: null }),
    { getState: () => ({ page: null, open: mocks.openWorkflow, close: vi.fn() }) },
  ),
}))
vi.mock('../../products/work/company/companyPageStore', () => ({
  useCompanyPageStore: { getState: () => ({ setOpen: mocks.setCompanyOpen }) },
}))
vi.mock('../../services/clientEvents', () => ({ reportClientEvent: vi.fn() }))
vi.mock('../../hooks/useLiveRefetch', () => ({
  useLiveRefetch: (...args: unknown[]) => mocks.useLiveRefetch(...args),
}))
vi.mock('../../services/liveFeed', () => {
  const subscribe = vi.fn((_kinds: unknown, _workflow: unknown, cb: () => void) => {
    mocks.liveFeedListeners.push(cb)
    return () => {
      const idx = mocks.liveFeedListeners.indexOf(cb)
      if (idx >= 0) mocks.liveFeedListeners.splice(idx, 1)
    }
  })
  const feed = {
    subscribe,
    forConnection: (connection?: string, project?: string) => {
      mocks.liveFeedForConnection(connection, project)
      return feed
    },
  }
  return { liveFeed: feed }
})
vi.mock('./sidebarProjectCreateDraft', () => ({
  startSidebarProjectCreateDraft: (...args: unknown[]) => mocks.startCreateDraft(...args),
}))

import type { ActiveWorkflowExecution } from '../../services/api-types'
import {
  SidebarProjectWorkflows,
  resetSidebarWorkflowChannelsForTests,
  workflowRowLiveSummary,
} from './SidebarProjectWorkflows'

let host: HTMLDivElement
let root: Root

beforeEach(() => {
  window.localStorage.clear()
  ;(globalThis as unknown as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  host = document.createElement('div')
  document.body.appendChild(host)
  root = createRoot(host)
  vi.clearAllMocks()
  mocks.liveFeedListeners.length = 0
  mocks.target.mockResolvedValue({ project: "demo" })
  resetSidebarWorkflowChannelsForTests()
})

afterEach(async () => {
  await act(async () => root.unmount())
  host.remove()
  resetSidebarWorkflowChannelsForTests()
})

const liveExecution = { query_id: 'q1', session_id: 's1', run_folder: '', triggered_by: 'manual', started_at: '2026-12-13T09:00:00Z' } as ActiveWorkflowExecution

describe('workflowRowLiveSummary', () => {
  it('does not call a run saved as running live without an execution', () => {
    const run = { name: 'run-0', metadata: { created_at: '2026-12-13T09:00:00Z', status: 'running' } }
    expect(workflowRowLiveSummary(run).state).toBe('idle')
    expect(workflowRowLiveSummary(run, liveExecution).state).toBe('running')
  })

  it('formats single active step and parallel AI steps cleanly', () => {
    const single = workflowRowLiveSummary({
      name: 'run-1',
      metadata: {
        created_at: '2026-12-13T09:00:00Z',
        status: 'running',
        python_steps: {
          s1: { execution_id: 's1', id: 's1', name: 'Fetch logs', started_at: '2026-12-13T09:00:00Z', status: 'completed', source_call: '', duration_ms: 0, log_note: '' },
          s2: { execution_id: 's2', id: 's2', name: 'Analyze anomalies', started_at: '2026-12-13T09:00:10Z', status: 'running', source_call: '', duration_ms: 0, log_note: '' },
        },
      },
    }, liveExecution)
    expect(single.state).toBe('running')
    expect(single.subtitle).toBe('Step 2/2 · Analyze anomalies')

    const parallel = workflowRowLiveSummary({
      name: 'run-2',
      metadata: {
        created_at: '2026-12-13T09:00:00Z',
        status: 'running',
        python_steps: {
          a: { execution_id: 'a', id: 'a', name: 'API', started_at: '2026-12-13T09:00:00Z', status: 'running', parallel_group: 'g1', source_call: '', duration_ms: 0, log_note: '' },
          b: { execution_id: 'b', id: 'b', name: 'Worker', started_at: '2026-12-13T09:00:00Z', status: 'running', parallel_group: 'g1', source_call: '', duration_ms: 0, log_note: '' },
        },
        python_agents: {
          ag1: { id: 'ag1', name: 'API analyst', started_at: '2026-12-13T09:00:01Z', status: 'running', duration_ms: 0 },
          ag2: { id: 'ag2', name: 'Worker analyst', started_at: '2026-12-13T09:00:01Z', status: 'running', duration_ms: 0 },
        },
      },
    }, liveExecution)
    expect(parallel.state).toBe('running')
    expect(parallel.subtitle).toBe('2 AI steps running')
  })

  it('formats failed step subtitle', () => {
    const failed = workflowRowLiveSummary({
      name: 'run-3',
      metadata: { created_at: '2026-12-13T08:00:00Z', status: 'failed', failed_step: { id: 'verify', name: 'Verify totals' } },
    })
    expect(failed.state).toBe('failed')
    expect(failed.subtitle).toBe('Failed at Verify totals')
  })
})

describe('SidebarProjectWorkflows (#7543)', () => {
  it('shows Workflows when empty and opens a creation draft from Add a new workflow (#7663)', async () => {
    mocks.apiGet.mockResolvedValue({ data: { executables: [] } })
    await act(async () => root.render(<SidebarProjectWorkflows projectId="demo" />))

    const toggle = host.querySelector<HTMLButtonElement>('button[aria-expanded]')!
    expect(toggle).toBeTruthy()
    expect(toggle.textContent).toBe('Workflows')
    expect(toggle.getAttribute('aria-expanded')).toBe('false')
    expect(host.querySelectorAll('[role="listitem"]')).toHaveLength(0)

    await act(async () => toggle.click())
    const addBtn = [...host.querySelectorAll('button')].find(b => b.textContent?.includes('Add a new workflow'))!
    expect(addBtn).toBeTruthy()
    await act(async () => addBtn.click())
    expect(mocks.startCreateDraft).toHaveBeenCalledWith('demo', 'workflow', undefined)
  })

  it('caps expanded inline rows at 5 with an All N workflows toggle and does not refetch on collapse', async () => {
    const executables = Array.from({ length: 7 }, (_, i) => ({
      id: `wf-${i + 1}`,
      kind: 'script',
      workspace_path: `Workflow/wf-${i + 1}`,
      manifest: { label: `Workflow ${i + 1}` },
    }))
    mocks.apiGet.mockImplementation((url: string) => {
      if (url === '/api/crew-executables') return Promise.resolve({ data: { executables } })
      return Promise.resolve({ data: { executions: [] } })
    })
    mocks.workflowRunsList.mockResolvedValue({ folders: [], matched: 0, summary: { week_runs: 0, week_failed: 0, running: 0, failed: 0, total: 0 }, tasks: [] })

    await act(async () => root.render(<SidebarProjectWorkflows projectId="demo" />))
    const toggle = [...host.querySelectorAll('button')].find(b => b.textContent?.includes('Workflows · 7'))!
    expect(toggle).toBeTruthy()
    expect(toggle.getAttribute('aria-expanded')).toBe('false')
    // Quiet when idle & collapsed: zero rows underneath.
    expect(host.querySelectorAll('[role="listitem"]')).toHaveLength(0)

    await act(async () => toggle.click())
    expect(host.querySelectorAll('[role="listitem"]')).toHaveLength(5)
    expect(host.textContent).toContain('Workflow 5')
    expect(host.textContent).not.toContain('Workflow 6')

    const showAll = [...host.querySelectorAll('button')].find(b => b.textContent?.includes('All 7 workflows…'))!
    await act(async () => showAll.click())
    expect(host.querySelectorAll('[role="listitem"]')).toHaveLength(7)
    const addAnother = [...host.querySelectorAll('button')].find(b => b.textContent?.includes('New workflow'))!
    expect(addAnother).toBeTruthy()

    const execCallsBeforeCollapse = mocks.apiGet.mock.calls.filter(c => c[0] === '/api/crew-executables').length
    await act(async () => toggle.click())
    expect(toggle.getAttribute('aria-expanded')).toBe('false')
    expect(mocks.apiGet.mock.calls.filter(c => c[0] === '/api/crew-executables').length).toBe(execCallsBeforeCollapse)
  })

  it('restores open and closed across remounts without leaking to another project (#7628)', async () => {
    mocks.apiGet.mockImplementation((url: string) => Promise.resolve({ data: url === '/api/crew-executables'
      ? { executables: [{ id: 'wf', kind: 'script', workspace_path: 'Workflow/wf', manifest: { label: 'Build' } }] }
      : { executions: [] } }))
    mocks.workflowRunsList.mockResolvedValue({ folders: [] })
    const mount = async (id: string, connection?: string, account = 'owner') => {
      await act(async () => root.render(null))
      await act(async () => root.render(<SidebarProjectWorkflows projectId={id} connection={connection} preferences={{ account, connection: 'remote' }} />))
      return host.querySelector<HTMLButtonElement>('button[aria-expanded]')!
    }
    const first = await mount('fold-test', 'remote')
    await act(async () => first.click())
    expect((await mount('other')).getAttribute('aria-expanded')).toBe('false')
    expect((await mount('fold-test', 'remote', 'other')).getAttribute('aria-expanded')).toBe('false')
    // Activating this connection drops the API override, not its sidebar preference.
    const reopened = await mount('fold-test')
    expect(reopened.getAttribute('aria-expanded')).toBe('true')
    await act(async () => reopened.click())
    expect((await mount('fold-test')).getAttribute('aria-expanded')).toBe('false')
  })

  it('auto-surfaces a running workflow when collapsed and opens it full width on click', async () => {
    mocks.apiGet.mockImplementation((url: string) => {
      if (url === '/api/crew-executables') {
        return Promise.resolve({
          data: {
            executables: [
              { id: 'wf-logs', kind: 'script', workspace_path: 'Workflow/wf-logs', manifest: { label: 'Daily log health' } },
              { id: 'wf-idle', kind: 'script', workspace_path: 'Workflow/wf-idle', manifest: { label: 'Release notes' } },
            ],
          },
        })
      }
      return Promise.resolve({
        data: {
          executions: [
            { query_id: 'q1', session_id: 's1', workspace_path: 'Workflow/wf-logs', run_folder: 'run-99', triggered_by: 'cron', started_at: '2026-12-13T09:00:00Z' },
          ],
        },
      })
    })
    mocks.workflowRunsList.mockImplementation((workspacePath: string) => {
      if (workspacePath === 'Workflow/wf-logs') {
        return Promise.resolve({
          folders: [{
            name: 'run-99',
            metadata: {
              status: 'running',
              python_steps: {
                s1: { execution_id: 's1', id: 's1', name: 'Fetch logs', started_at: '2026-12-13T09:00:00Z', status: 'completed' },
                s2: { execution_id: 's2', id: 's2', name: 'Analyze anomalies', started_at: '2026-12-13T09:00:10Z', status: 'running' },
              },
            },
          }],
          matched: 1,
          summary: { week_runs: 1, week_failed: 0, running: 1, failed: 0, total: 1 },
          tasks: [],
        })
      }
      return Promise.resolve({ folders: [], matched: 0, summary: { week_runs: 0, week_failed: 0, running: 0, failed: 0, total: 0 }, tasks: [] })
    })

    // A previously explicit close still suppresses automatic surfacing when
    // this connection becomes active. A different owner keeps the default.
    localStorage.setItem('agentworks.sidebar.section.["owner","remote","demo","workflows"]', 'closed')
    const renderFor = (account: string) => act(async () => root.render(
      <SidebarProjectWorkflows projectId="demo" preferences={{ account, connection: 'remote' }} />,
    ))
    await renderFor('owner')
    expect(host.textContent).toContain('Workflows · 2')
    expect(host.querySelectorAll('[role="listitem"]')).toHaveLength(0)
    await renderFor('other')
    expect(host.textContent).toContain('1 running')
    // Running row auto-surfaced while collapsed; idle row stays hidden.
    const rows = host.querySelectorAll('[role="listitem"]')
    expect(rows).toHaveLength(1)
    expect(rows[0].textContent).toContain('Daily log health')
    expect(rows[0].textContent).toContain('Step 2/2 · Analyze anomalies')

    await act(async () => (rows[0] as HTMLButtonElement).click())
    expect(mocks.openWorkflow).toHaveBeenCalledWith({
      projectId: 'demo',
      workflowId: 'wf-logs',
      workspacePath: 'Workflow/wf-logs',
      title: 'Daily log health',
      connection: undefined,
      runFolder: 'run-99',
      tab: 'live',
    })
  })
})

it('opens a linked workflow through its own project and connection even with a matching local ID', async () => {
  mocks.target.mockResolvedValue({ project: 'team', localProject: 'demo', connection: 'cloud' })
  mocks.linked.mockResolvedValue([{ id: 'same', projectId: 'online', title: 'Shared', workspacePath: 'Workflow/remote' }])
  mocks.apiGet.mockResolvedValue({ data: { executions: [], executables: [{id:'same',workspace_path:'Workflow/local',manifest:{label:'Local'}}] } })
  mocks.workflowRunsList.mockResolvedValue({ folders: [] })
  await act(async () => root.render(<SidebarProjectWorkflows projectId="demo" />))
  const toggle = host.querySelector<HTMLButtonElement>('button[aria-expanded]')!
  if (toggle.getAttribute('aria-expanded') === 'false') await act(async () => toggle.click())
  const remote = host.querySelector<HTMLButtonElement>('button[title="Shared"]')!
  await act(async () => remote.click())
  expect(mocks.openWorkflow).toHaveBeenCalledWith(expect.objectContaining({projectId:'online',workflowId:'same',connection:'cloud',workspacePath:'Workflow/remote'}))
  expect(mocks.workflowRunsList).toHaveBeenCalledWith('Workflow/remote', expect.objectContaining({connection:'cloud'}))

  // A newly linked server failing must not leave the former server's rows.
  mocks.target.mockResolvedValue({ project: 'other', localProject: 'demo', connection: 'other' })
  mocks.linked.mockRejectedValueOnce(new Error('offline'))
  await act(async () => { mocks.useLiveRefetch.mock.calls.at(-1)![0]() })
  expect(host.querySelector('button[title="Shared"]')).toBeNull()
  expect(host.querySelector('button[title="Local"]')).not.toBeNull()
  expect(host.querySelector('[role="alert"]')).not.toBeNull()
})

describe('SidebarProjectWorkflows polling reduction (#7918)', () => {
  it('subscribes only to plan notices on its connection and skips workflowRunsApi.list when rows are unchanged', async () => {
    const initialExecutables = [
      { id: 'wf-1', kind: 'script', workspace_path: 'Workflow/wf-1', manifest: { label: 'Daily sync' } },
      { id: 'wf-2', kind: 'script', workspace_path: 'Workflow/wf-2', manifest: { label: 'Weekly digest' } },
    ]
    let currentExecutables = initialExecutables
    mocks.apiGet.mockImplementation((url: string) => {
      if (url === '/api/crew-executables') return Promise.resolve({ data: { executables: currentExecutables } })
      return Promise.resolve({ data: { executions: [] } })
    })
    mocks.workflowRunsList.mockResolvedValue({ folders: [] })

    await act(async () => root.render(<SidebarProjectWorkflows projectId="demo" connection="ssh-1" />))
    expect(mocks.workflowRunsList).toHaveBeenCalledTimes(2)

    const [liveCb, liveOpts] = mocks.useLiveRefetch.mock.calls.at(-1) as [() => void, { kinds: string[]; connection?: string }]
    expect(liveOpts.kinds).toEqual(['plan'])
    expect(liveOpts.connection).toBe('ssh-1')

    // Refresh returning identical rows must NOT re-trigger workflowRunsApi.list.
    await act(async () => {
      liveCb()
      await Promise.resolve()
      await Promise.resolve()
    })
    expect(mocks.workflowRunsList).toHaveBeenCalledTimes(2)

    // Adding one new workflow fetches latest run ONLY for the new workflow.
    currentExecutables = [
      ...initialExecutables,
      { id: 'wf-3', kind: 'script', workspace_path: 'Workflow/wf-3', manifest: { label: 'Nightly audit' } },
    ]
    await act(async () => {
      liveCb()
      await Promise.resolve()
      await Promise.resolve()
    })
    expect(mocks.workflowRunsList).toHaveBeenCalledTimes(3)
    expect(mocks.workflowRunsList).toHaveBeenLastCalledWith('Workflow/wf-3', { limit: 1, connection: 'ssh-1' })
  })

  it('polls run steps only while the server has a live execution, not for a run saved as running', async () => {
    vi.useFakeTimers()
    try {
      let activeExecutions: Array<Record<string, string>> = []
      mocks.apiGet.mockImplementation((url: string) => Promise.resolve(url === '/api/crew-executables'
        ? { data: { executables: [{ id: 'wf-1', kind: 'script', workspace_path: 'Workflow/wf-1', manifest: { label: 'Build' } }] } }
        : { data: { executions: activeExecutions } }))
      const run = (status: string) => ({ folders: [{ name: 'run-1', metadata: { created_at: '2026-12-13T09:00:00Z', status } }] })
      mocks.workflowRunsList.mockResolvedValue(run('running'))
      await act(async () => root.render(<SidebarProjectWorkflows projectId="demo" />))
      expect(mocks.workflowRunsList).toHaveBeenCalledTimes(1)

      // The run's server is gone: one read, then nothing, and the row does not claim to be running.
      await act(async () => { await vi.advanceTimersByTimeAsync(40_000) })
      expect(mocks.workflowRunsList).toHaveBeenCalledTimes(1)
      expect(host.textContent).not.toContain('1 running')

      // A live execution is polled...
      activeExecutions = [{ query_id: 'q1', session_id: 's1', workspace_path: 'Workflow/wf-1', run_folder: 'run-1', triggered_by: 'manual', started_at: '2026-12-14T00:00:00Z' }]
      await act(async () => {
        mocks.liveFeedListeners.forEach(cb => cb())
        await Promise.resolve()
        await Promise.resolve()
      })
      await act(async () => { await vi.advanceTimersByTimeAsync(8_500) })
      expect(host.textContent).toContain('1 running')
      const whileLive = mocks.workflowRunsList.mock.calls.length
      expect(whileLive).toBeGreaterThanOrEqual(3)

      // ...and once it ends the row reads its result one last time and stops.
      activeExecutions = []
      mocks.workflowRunsList.mockResolvedValue(run('completed'))
      await act(async () => { await vi.advanceTimersByTimeAsync(6_000) })
      const settled = mocks.workflowRunsList.mock.calls.length
      await act(async () => { await vi.advanceTimersByTimeAsync(40_000) })
      expect(mocks.workflowRunsList).toHaveBeenCalledTimes(settled)
      expect(host.textContent).not.toContain('1 running')
    } finally {
      vi.useRealTimers()
    }
  })

  it('does not poll /api/workflow/active-executions every 5s when idle, but polls every 5s while an execution is active', async () => {
    vi.useFakeTimers()
    try {
      let activeExecutions: Array<Record<string, string>> = []
      mocks.apiGet.mockImplementation((url: string) => {
        if (url === '/api/crew-executables') {
          return Promise.resolve({
            data: { executables: [{ id: 'wf-1', kind: 'script', workspace_path: 'Workflow/wf-1', manifest: { label: 'Build' } }] },
          })
        }
        return Promise.resolve({ data: { executions: activeExecutions } })
      })
      mocks.workflowRunsList.mockResolvedValue({ folders: [] })

      await act(async () => root.render(<SidebarProjectWorkflows projectId="demo" connection="conn-remote" />))
      const activeCalls = () => mocks.apiGet.mock.calls.filter(c => c[0] === '/api/workflow/active-executions').length
      expect(activeCalls()).toBe(1)
      expect(mocks.liveFeedForConnection).toHaveBeenCalledWith('conn-remote', undefined)

      // Idle: 30s passes -> ZERO 5s polls.
      await act(async () => {
        await vi.advanceTimersByTimeAsync(30_000)
      })
      expect(activeCalls()).toBe(1)

      // Live-feed plan/schedules notice wakes the idle channel and transitions into active 5s polling.
      activeExecutions = [{ query_id: 'q1', session_id: 's1', workspace_path: 'Workflow/wf-1', run_folder: 'run-1', triggered_by: 'manual', started_at: '2026-12-14T00:00:00Z' }]
      await act(async () => {
        mocks.liveFeedListeners.forEach(cb => cb())
        await Promise.resolve()
        await Promise.resolve()
      })
      expect(activeCalls()).toBe(2)

      // While active: polls again after 5s.
      await act(async () => {
        await vi.advanceTimersByTimeAsync(5_100)
      })
      expect(activeCalls()).toBe(3)
    } finally {
      vi.useRealTimers()
    }
  })
})

it('retains admitted workflows offline, drops them on refusal, and ignores a superseded refresh', async () => {
  const list = (id: string) => ({ data: { executables: [{ id, workspace_path: id }] } })
  mocks.apiGet.mockImplementation(async (url: string) => url.endsWith('executables') ? list('Current') : { data: { executions: [] } })
  mocks.workflowRunsList.mockResolvedValue({ folders: [] })
  await act(async () => root.render(<SidebarProjectWorkflows projectId="demo" connection="remote" />))
  await act(async () => host.querySelector<HTMLButtonElement>('button[aria-expanded]')!.click())
  const refresh = () => mocks.useLiveRefetch.mock.calls.at(-1)![0]()
  mocks.apiGet.mockRejectedValueOnce(new Error('offline'))
  await act(async () => { refresh() })
  expect(host.textContent).toContain('Current')
  let late!: (result: ReturnType<typeof list>) => void
  mocks.apiGet.mockImplementationOnce(() => new Promise(resolve => { late = resolve }))
  await act(async () => host.querySelector<HTMLButtonElement>('[role="alert"] button')!.click())
  mocks.apiGet.mockRejectedValueOnce({ response: { status: 403 } })
  await act(async () => { refresh() })
  await act(async () => late(list('Old')))
  expect(host.querySelector('[role="listitem"]')).toBeNull()
  expect(host.querySelector('[role="alert"]')).not.toBeNull()
  expect(host.textContent).not.toContain('Add a new workflow')
})
