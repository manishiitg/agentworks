import { describe, expect, it } from 'vitest'
import type { PollingEvent } from '../types'
import {
  collapseAutomationRunReceipts,
  formatAutomationDuration,
  parseAutomationRunReceipt,
} from './automationRunReceipt'

function makeReceiptEvent(
  id: string,
  timestamp: string,
  content: string,
  automation: Record<string, unknown>,
): PollingEvent {
  return {
    id,
    type: 'streaming_chunk',
    timestamp,
    data: {
      type: 'streaming_chunk',
      data: {
        source: 'transcript',
        content,
        metadata: { automation },
      },
    } as unknown as PollingEvent['data'],
  }
}

describe('automationRunReceipt (#5555)', () => {
  it('collapses start and finish receipts in place by run_id and computes duration', () => {
    const started = makeReceiptEvent(
      'automation-receipt:run_1:started',
      '2026-12-03T14:00:00Z',
      'GitHub PR opened · started',
      {
        run_id: 'run_1',
        workflow_id: 'wf_pr',
        crew_id: 'crew_1',
        trigger_id: 'wh_1',
        trigger_name: 'GitHub PR opened',
        trigger_kind: 'webhook',
        status: 'started',
        started_at: '2026-12-03T14:00:00Z',
      },
    )
    const middleChat: PollingEvent = {
      id: 'msg_mid',
      type: 'llm_generation_end',
      timestamp: '2026-12-03T14:00:05Z',
      data: { content: 'Working on your question.' } as unknown as PollingEvent['data'],
    }
    const completed = makeReceiptEvent(
      'automation-receipt:run_1:completed',
      '2026-12-03T14:00:14Z',
      'GitHub PR opened · completed\n\nRun files: `Workflow/pr-review/runs/run-20261203-1400`',
      {
        run_id: 'run_1',
        workflow_id: 'wf_pr',
        crew_id: 'crew_1',
        trigger_id: 'wh_1',
        trigger_name: 'GitHub PR opened',
        trigger_kind: 'webhook',
        status: 'completed',
        run_folder: 'run-20261203-1400',
        workspace_path: 'Workflow/pr-review',
        completed_at: '2026-12-03T14:00:14Z',
        duration_ms: 14000,
      },
    )

    const collapsed = collapseAutomationRunReceipts([started, middleChat, completed])
    expect(collapsed).toHaveLength(2)
    expect(collapsed[0].id).toBe('automation-receipt:run_1:started')
    expect(collapsed[1].id).toBe('msg_mid')

    const parsed = parseAutomationRunReceipt(collapsed[0])
    expect(parsed).toMatchObject({
      runId: 'run_1',
      workflowId: 'wf_pr',
      crewId: 'crew_1',
      triggerName: 'GitHub PR opened',
      triggerKind: 'webhook',
      status: 'completed',
      runFolder: 'run-20261203-1400',
      workspacePath: 'Workflow/pr-review',
      durationMs: 14000,
    })
    expect(formatAutomationDuration(parsed?.durationMs)).toBe('14s')
  })

  it('parses legacy persisted receipts without rich metadata and ignores status=update', () => {
    const legacyFail = makeReceiptEvent(
      'automation-receipt:run_old:failed',
      '2026-12-03T13:12:00Z',
      'Deploy check · failed\n\nTimed out waiting for staging\nRun files: `Workflow/deploy/runs/run-old-1`',
      {
        run_id: 'run_old',
        workflow_id: 'wf_deploy',
        trigger_id: 'tr_1',
        status: 'failed',
      },
    )
    expect(parseAutomationRunReceipt(legacyFail)).toMatchObject({
      runId: 'run_old',
      workflowId: 'wf_deploy',
      triggerName: 'Deploy check',
      triggerKind: 'schedule',
      status: 'failed',
      workspacePath: 'Workflow/deploy',
      runFolder: 'run-old-1',
      error: 'Timed out waiting for staging',
    })

    const scriptUpdate = makeReceiptEvent(
      'automation-receipt:note_1:update',
      '2026-12-03T13:13:00Z',
      'PR review · update\n\nChecked 3 files.',
      {
        run_id: 'note_1',
        workflow_id: 'wf_pr',
        trigger_id: '',
        status: 'update',
      },
    )
    expect(parseAutomationRunReceipt(scriptUpdate)).toBeNull()
  })
})
