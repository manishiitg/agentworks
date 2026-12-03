// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it } from 'vitest'
import { useWorkflowRunNavigation } from '../../products/work/workflowRunNavigation'
import { AutomationRunPill } from './AutomationRunPill'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

describe('AutomationRunPill (#5555)', () => {
  afterEach(() => {
    useWorkflowRunNavigation.setState({ target: null })
  })

  it('renders a compact static Started/Done pill and opens the run in Workflows -> Runs', async () => {
    const host = document.createElement('div')
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <AutomationRunPill
            receipt={{
              runId: 'run_1',
              workflowId: 'wf_pr',
              crewId: 'crew_demo',
              triggerName: 'GitHub PR opened',
              triggerKind: 'webhook',
              status: 'started',
            }}
            timestamp="14:02"
          />,
        )
      })
      expect(host.textContent).toContain('GitHub PR opened')
      expect(host.textContent).toContain('Started')
      expect(host.textContent).not.toContain('Workflow/')

      await act(async () => {
        root.render(
          <AutomationRunPill
            receipt={{
              runId: 'run_1',
              workflowId: 'wf_pr',
              crewId: 'crew_demo',
              triggerName: 'GitHub PR opened',
              triggerKind: 'webhook',
              status: 'completed',
              runFolder: 'run-20261203-1402',
              workspacePath: 'Workflow/pr-review',
              durationMs: 14000,
            }}
            timestamp="14:02"
          />,
        )
      })
      expect(host.textContent).toContain('Done · 14s')

      const openBtn = Array.from(host.querySelectorAll('button')).find(b => b.textContent?.includes('Open run'))
      expect(openBtn).toBeDefined()
      await act(async () => {
        openBtn!.click()
      })
      expect(useWorkflowRunNavigation.getState().target).toEqual({
        crewId: 'crew_demo',
        executableId: 'wf_pr',
        workspacePath: 'Workflow/pr-review',
        runFolder: 'run-20261203-1402',
        section: 'runs',
      })
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('keeps failure details collapsed behind a disclosure chevron', async () => {
    const host = document.createElement('div')
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <AutomationRunPill
            receipt={{
              runId: 'run_err',
              workflowId: 'wf_deploy',
              crewId: 'crew_demo',
              triggerName: 'Deploy check',
              triggerKind: 'schedule',
              status: 'failed',
              durationMs: 6000,
              error: 'Smoke check timed out after 5s',
            }}
          />,
        )
      })
      expect(host.textContent).toContain('Failed · 6s')
      expect(host.querySelector('[data-testid="automation-run-error"]')).toBeNull()

      const toggle = host.querySelector<HTMLButtonElement>('button[aria-label="Show error details"]')
      expect(toggle).not.toBeNull()
      await act(async () => {
        toggle!.click()
      })
      expect(host.querySelector('[data-testid="automation-run-error"]')?.textContent).toContain('Smoke check timed out after 5s')
    } finally {
      await act(async () => root.unmount())
    }
  })
})
