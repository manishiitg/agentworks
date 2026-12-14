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
  getRunFiles: vi.fn(),
  getFileContent: vi.fn(),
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
vi.mock('../../api/crewRunFiles', () => ({
  crewRunFilesApi: { get: mocks.getRunFiles },
}))
vi.mock('../../services/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../services/api')>()
  return {
    ...actual,
    agentApi: {
      ...actual.agentApi,
      getPlannerFileContent: mocks.getFileContent,
    },
  }
})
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
  mocks.getRunFiles.mockResolvedValue([])
  mocks.getFileContent.mockResolvedValue({ success: true, data: { content: '' } })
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
          s1: { execution_id: 's1', id: 's1', name: 'Fetch logs', started_at: '2026-12-13T09:00:00Z', status: 'completed', duration_ms: 4000, source_call: '', log_note: '' },
          s2: { execution_id: 's2', id: 's2', name: 'Analyze', started_at: '2026-12-13T09:00:05Z', status: 'running', source_call: '', duration_ms: 0, log_note: '' },
        },
        python_agents: {
          a1: { id: 'a1', name: 'Log analyst', provider: 'agy-cli', model: 'gemini-4-hydrogen-high', step_execution_id: 's2', started_at: '2026-12-13T09:00:06Z', status: 'running', duration_ms: 0 },
          a2: { id: 'a2', name: 'Helper outside step', provider: 'claude-code', model: 'claude-sonnet-5-5', started_at: '2026-12-13T09:00:08Z', status: 'completed', duration_ms: 0 },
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

  it('orders recorded steps chronologically and skips phantom static AST branch steps (#7684)', () => {
    const folder: RunFolderInfo = {
      name: 'run-order',
      metadata: {
        created_at: '2026-12-13T09:00:00Z',
        status: 'completed',
        python_steps: {
          s_prep: { execution_id: 's_prep', id: 's_prep', name: 'Prepare payload', source_call: 'main.py:10', started_at: '2026-12-13T09:00:00Z', status: 'completed', duration_ms: 100, log_note: '' },
          s_par1: { execution_id: 's_par1', id: 's_par1', name: 'Codex checker', started_at: '2026-12-13T09:00:01Z', status: 'completed', duration_ms: 10000, parallel_group: 'g1', source_call: '', log_note: '' },
          s_par2: { execution_id: 's_par2', id: 's_par2', name: 'AGY scout', started_at: '2026-12-13T09:00:01Z', status: 'completed', duration_ms: 12000, parallel_group: 'g1', source_call: '', log_note: '' },
          s_verify: { execution_id: 's_verify', id: 's_verify', name: 'Verify and save', source_call: 'main.py:50', started_at: '2026-12-13T09:00:14Z', status: 'completed', duration_ms: 200, log_note: '' },
        },
      },
    }
    const outline = {
      nodes: [
        { id: 'n1', label: 'Prepare payload', type: 'script', call: 'main.py:10' },
        { id: 'n2', label: 'Fail demo branch scout', type: 'script', call: 'main.py:30' },
        { id: 'n3', label: 'Verify and save', type: 'script', call: 'main.py:50' },
      ],
      edges: [],
      errors: [],
    }
    const steps = buildLiveRunSteps(folder, {}, outline as never, [])
    expect(steps.map(s => s.title)).toEqual(['Prepare payload', 'Codex checker', 'AGY scout', 'Verify and save'])
  })
})

describe('CrewLiveRunView (#7543, #7648)', () => {
  it('shows parallel steps grouped with CLI badges and switches steps on click', async () => {
    const folder: RunFolderInfo = {
      name: 'run-par',
      metadata: {
        created_at: '2026-12-13T09:00:00Z',
        status: 'running',
        python_steps: {
          p1: { execution_id: 'p1', id: 'p1', name: 'Collect snapshots', started_at: '2026-12-13T09:00:00Z', status: 'completed', duration_ms: 3000, source_call: '', log_note: '' },
          p2a: { execution_id: 'p2a', id: 'p2a', name: 'Inspect API errors', started_at: '2026-12-13T09:00:04Z', status: 'running', parallel_group: 'pg-1', source_call: '', duration_ms: 0, log_note: '' },
          p2b: { execution_id: 'p2b', id: 'p2b', name: 'Inspect worker queue', started_at: '2026-12-13T09:00:04Z', status: 'running', parallel_group: 'pg-1', source_call: '', duration_ms: 0, log_note: '' },
        },
        python_agents: {
          agA: { id: 'agA', name: 'API analyst', provider: 'agy-cli', model: 'gemini-4-hydrogen-high', step_execution_id: 'p2a', started_at: '2026-12-13T09:00:05Z', status: 'running', duration_ms: 0 },
          agB: { id: 'agB', name: 'Worker analyst', provider: 'claude-code', model: 'claude-sonnet-5-5', step_execution_id: 'p2b', started_at: '2026-12-13T09:00:05Z', status: 'running', duration_ms: 0 },
        },
      },
    }

    mocks.getActivity.mockImplementation((_ws: string, _run: string, agentId: string) => {
      if (agentId === 'agA') {
        return Promise.resolve({
          items: [
            { at: '2026-12-13T09:00:05Z', kind: 'asked', text: 'Check API latency spikes.' },
            { at: '2026-12-13T09:00:07Z', kind: 'said', text: 'Found p95 jump on /api/checkout.' },
            { at: '2026-12-13T09:00:08Z', kind: 'tool', id: 't1', tool: 'query_metrics', text: 'route=/api/checkout', args: '{"route":"/api/checkout"}', status: 'running' },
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
    // Non-AI steps are labeled Script (not Python-specific) and AI steps show both CLI and model in the rail (#7675).
    const stepScript = host.querySelector('[data-testid="live-step-p1"]') as HTMLButtonElement
    expect(stepScript.textContent).toContain('Script')
    expect(stepScript.textContent).not.toContain('Python')
    const stepA = host.querySelector('[data-testid="live-step-p2a"]') as HTMLButtonElement
    expect(stepA.textContent).toContain('AGY')
    expect(stepA.textContent).toContain('gemini-4-hydrogen-high')
    expect(host.textContent).toContain('AGY · gemini-4-hydrogen-high')
    expect(host.textContent).toContain('Found p95 jump on /api/checkout.')
    expect(host.textContent).toContain('Agent is working… waiting for query_metrics')
    // No redundant Full conversation button.
    expect(host.textContent).not.toContain('Full conversation')

    // Clicking the parallel sibling step switches to Claude Code Worker analyst and shows model in the rail too.
    const stepB = host.querySelector('[data-testid="live-step-p2b"]') as HTMLButtonElement
    expect(stepB.textContent).toContain('Claude Code')
    expect(stepB.textContent).toContain('claude-sonnet-5-5')
    await act(async () => stepB.click())
    expect(host.textContent).toContain('Claude Code · claude-sonnet-5-5')
    expect(host.textContent).toContain('4 dead-letter jobs in pdf-export.')
  })

  it('defaults completed AI steps to Input + Output + file chips, and expands Agent trace for debugging (#7648, #7659)', async () => {
    const folder: RunFolderInfo = {
      name: 'run-7648',
      metadata: {
        created_at: '2026-12-13T09:00:00Z',
        status: 'completed',
        python_agents: {
          'python-11111111-2222-3333-4444-555555555555': {
            id: 'python-11111111-2222-3333-4444-555555555555',
            name: 'AGY Scout',
            provider: 'agy-cli',
            model: 'gemini-4-hydrogen-high',
            started_at: '2026-12-13T09:00:00Z',
            duration_ms: 0,
            status: 'completed',
          },
        },
      },
    }

    mocks.getRunFiles.mockResolvedValue([
      { name: 'agy_note.json', path: 'Workflow/wf-1/runs/run-7648/agy_note.json', size: 142 },
      { name: 'dashboard.png', path: 'Workflow/wf-1/runs/run-7648/dashboard.png', size: 4096 },
    ])

    mocks.getActivity.mockResolvedValue({
      items: [
        { at: '2026-12-13T09:00:01Z', kind: 'asked', text: 'Write agy_note.json.' },
        { at: '2026-12-13T09:00:02Z', kind: 'thinking', text: 'Planning output JSON.', delta: true },
        {
          at: '2026-12-13T09:00:03Z',
          kind: 'tool',
          id: 'agy-step-2',
          tool: 'write_file',
          text: 'agy_note.json',
          args: '{"Path":"agy_note.json","Content":"{\\"ok\\":true}"}',
          status: 'completed',
          result: 'Created file.',
          full_result: 'Created file agy_note.json (142 bytes).',
        },
        { at: '2026-12-13T09:00:04Z', kind: 'said', text: 'Wrote [agy_note.json](file:///Users/me/run/agy_note.json) and created `dashboard.png`.' },
      ],
      next: 240,
    })

    mocks.getFileContent.mockImplementation((path: string) => {
      if (path.endsWith('agy_note.json')) {
        return Promise.resolve({ success: true, data: { content: '{"cli":"agy-cli","ok":true}' } })
      }
      if (path.endsWith('dashboard.png')) {
        return Promise.resolve({ success: true, data: { content: 'data:image/png;base64,iVBORw0KGgoAAAANSUhEUg==', is_image: true } })
      }
      return Promise.resolve({ success: true, data: { content: '2026-12-13T09:00:03Z [tool_call] {"tool_name":"write_file"}' } })
    })

    await act(async () => root.render(<CrewLiveRunView workspacePath="Workflow/wf-1" folder={folder} tasks={[]} />))

    // Completed step shows Input, Markdown Output (no raw file:// URLs), and file chip by default; debug trace is collapsed.
    expect(host.querySelector('[data-testid="agent-input-card"]')?.textContent).toContain('Write agy_note.json.')
    const outputCard = host.querySelector('[data-testid="agent-output-card"]')!
    expect(outputCard.textContent).toContain('agy_note.json')
    expect(outputCard.textContent).not.toContain('file:///Users')
    expect(host.querySelector('[data-testid="agent-trace-body"]')).toBeNull()

    // Clicking the output file chip opens the inline file preview directly without opening the trace.
    const outputChip = host.querySelector('[data-testid="output-file-chip-agy_note.json"]') as HTMLButtonElement
    expect(outputChip).toBeTruthy()
    await act(async () => outputChip.click())
    expect(mocks.getFileContent).toHaveBeenCalledWith('Workflow/wf-1/runs/run-7648/agy_note.json')
    expect(host.querySelector('[data-testid="project-file-preview"]')?.textContent).toContain('"cli": "agy-cli"')

    // Clicking an image file renders <img> instead of raw base64 text (#7684).
    const imgBtn = host.querySelector('[data-testid="output-file-chip-dashboard.png"]') as HTMLButtonElement
    expect(imgBtn).toBeTruthy()
    await act(async () => imgBtn.click())
    const previewImg = host.querySelector('[data-testid="project-file-preview-image"]') as HTMLImageElement
    expect(previewImg).toBeTruthy()
    expect(previewImg.getAttribute('src')).toContain('data:image/png;base64,')
    expect(host.querySelector('[data-testid="project-file-preview"]')?.textContent).not.toContain('iVBORw0KGgo')

    // Expanding Agent trace reveals thinking, tool calls with full args/output, and Raw tab.
    const traceToggle = host.querySelector('[data-testid="agent-trace-toggle"]') as HTMLButtonElement
    await act(async () => traceToggle.click())
    expect(host.querySelector('[data-testid="agent-trace-body"]')).toBeTruthy()

    const toolBtn = Array.from(host.querySelectorAll('button')).find(b => b.textContent?.includes('write_file')) as HTMLButtonElement
    await act(async () => toolBtn.click())
    expect(host.textContent).toContain('Arguments')
    expect(host.textContent).toContain('Created file agy_note.json (142 bytes).')

    // Switch trace to Raw -> loads raw provider log inline.
    const rawTab = Array.from(host.querySelectorAll('button[role="tab"]')).find(b => b.textContent === 'Raw') as HTMLButtonElement
    await act(async () => rawTab.click())
    expect(host.querySelector('[data-testid="agent-raw-log"]')?.textContent).toContain('[tool_call]')
  })
})
