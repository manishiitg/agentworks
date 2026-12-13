// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { RunFolderInfo } from '../../services/api-types'

const mocks = vi.hoisted(() => ({
  getActivity: vi.fn(),
  getEvidence: vi.fn(),
  getTaskSteps: vi.fn(),
  getGraph: vi.fn(),
  openFile: vi.fn(),
}))

vi.mock('../../api/runAgentActivity', () => ({
  runAgentActivityApi: { get: mocks.getActivity },
}))
vi.mock('../../api/runEvidence', () => ({
  runEvidenceApi: { get: mocks.getEvidence },
}))
vi.mock('../../api/crewTaskSteps', () => ({
  crewTaskStepsApi: { peek: () => undefined, get: mocks.getTaskSteps },
}))
vi.mock('../../api/crewScriptGraph', () => ({
  crewScriptGraphApi: { get: mocks.getGraph },
}))
vi.mock('../../utils/projectFileLinks', () => ({
  requestOpenProjectFile: mocks.openFile,
}))
vi.mock('./CrewRunFiles', () => ({
  CrewRunFiles: () => null,
}))
vi.mock('./CrewRunLog', () => ({
  CrewRunLog: () => null,
}))

import { CrewLiveRunView, buildLiveRunSteps } from './CrewLiveRunView'

let host: HTMLDivElement
let root: Root

beforeEach(() => {
  ;(globalThis as unknown as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  host = document.createElement('div')
  document.body.appendChild(host)
  root = createRoot(host)
  vi.clearAllMocks()
  mocks.getEvidence.mockResolvedValue([])
  mocks.getTaskSteps.mockResolvedValue({})
  mocks.getGraph.mockResolvedValue({ nodes: [], edges: [], errors: [] })
})

afterEach(async () => {
  await act(async () => root.unmount())
  host.remove()
})

describe('buildLiveRunSteps (#7543)', () => {
  it('merges recorded steps, attached agents, and loose agent calls', () => {
    const folder: RunFolderInfo = {
      name: 'run-1',
      metadata: {
        created_at: '2026-12-13T09:00:00Z',
        status: 'running',
        python_steps: {
          s1: { execution_id: 's1', id: 's1', name: 'Fetch logs', started_at: '2026-12-13T09:00:00Z', status: 'completed', duration_ms: 4000 },
          s2: { execution_id: 's2', id: 's2', name: 'Analyze', started_at: '2026-12-13T09:00:05Z', status: 'running' },
        },
        python_agents: {
          a1: { id: 'a1', name: 'Log analyst', step_execution_id: 's2', started_at: '2026-12-13T09:00:06Z', status: 'running' },
          a2: { id: 'a2', name: 'Helper outside step', started_at: '2026-12-13T09:00:08Z', status: 'completed' },
        },
      },
    }
    const steps = buildLiveRunSteps(folder, {}, null, [])
    expect(steps).toHaveLength(3)
    expect(steps[0]).toMatchObject({ title: 'Fetch logs', kind: 'script', status: 'done' })
    expect(steps[1]).toMatchObject({ title: 'Analyze', kind: 'agent', status: 'running' })
    expect(steps[1].agents).toHaveLength(1)
    expect(steps[2]).toMatchObject({ title: 'Helper outside step', kind: 'agent', status: 'done' })
  })
})

describe('CrewLiveRunView (#7543)', () => {
  it('shows parallel steps grouped, streams live AI agent activity, and switches steps on click', async () => {
    const folder: RunFolderInfo = {
      name: 'run-par',
      metadata: {
        created_at: '2026-12-13T09:00:00Z',
        status: 'running',
        python_steps: {
          p1: { execution_id: 'p1', id: 'p1', name: 'Collect snapshots', started_at: '2026-12-13T09:00:00Z', status: 'completed', duration_ms: 3000 },
          p2a: { execution_id: 'p2a', id: 'p2a', name: 'Inspect API errors', started_at: '2026-12-13T09:00:04Z', status: 'running', parallel_group: 'pg-1' },
          p2b: { execution_id: 'p2b', id: 'p2b', name: 'Inspect worker queue', started_at: '2026-12-13T09:00:04Z', status: 'running', parallel_group: 'pg-1' },
        },
        python_agents: {
          agA: { id: 'agA', name: 'API analyst', step_execution_id: 'p2a', started_at: '2026-12-13T09:00:05Z', status: 'running' },
          agB: { id: 'agB', name: 'Worker analyst', step_execution_id: 'p2b', started_at: '2026-12-13T09:00:05Z', status: 'running' },
        },
      },
    }

    mocks.getActivity.mockImplementation((_ws: string, _run: string, agentId: string) => {
      if (agentId === 'agA') {
        return Promise.resolve({
          items: [
            { at: '2026-12-13T09:00:05Z', kind: 'asked', text: 'Check API latency spikes.' },
            { at: '2026-12-13T09:00:07Z', kind: 'said', text: 'Found p95 jump on /api/checkout.' },
            { at: '2026-12-13T09:00:08Z', kind: 'tool', id: 't1', tool: 'query_metrics', text: 'route=/api/checkout', status: 'running' },
          ],
          next: 120,
        })
      }
      return Promise.resolve({
        items: [
          { at: '2026-12-13T09:00:07Z', kind: 'said', text: '4 dead-letter jobs in pdf-export.' },
        ],
        next: 80,
      })
    })

    await act(async () => root.render(<CrewLiveRunView workspacePath="Workflow/wf-1" folder={folder} tasks={[]} />))

    expect(host.textContent).toContain('Running in parallel')
    expect(host.textContent).toContain('1 of 3 done')
    // Auto-selects the first running step (Inspect API errors) and renders its live agent stream.
    expect(host.textContent).toContain('Found p95 jump on /api/checkout.')
    expect(host.textContent).toContain('query_metrics')
    expect(host.textContent).toContain('Agent is working… waiting for query_metrics')

    // Clicking the parallel sibling step switches the live agent pane to Worker analyst.
    const stepB = host.querySelector('[data-testid="live-step-p2b"]') as HTMLButtonElement
    await act(async () => stepB.click())
    expect(host.textContent).toContain('4 dead-letter jobs in pdf-export.')
  })
})
