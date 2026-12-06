import { describe, expect, it } from 'vitest'
import type { PollingEvent } from '../types'
import { conversationToRestoredEvents } from '../restore'
import {
  collapseAutomationRunReceipts,
  formatAutomationDuration,
  parseAutomationRunReceipt,
} from './automationRunReceipt'
import { buildTranscriptItems } from './terminalEventTranscript'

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

  it('survives buildTranscriptItems transcript-chunk normalization across multiple runs (#5555 regression)', () => {
    const run1Start = makeReceiptEvent(
      'automation-receipt:run_a:started',
      '2026-12-06T09:55:00Z',
      'pr-opened · started',
      {
        run_id: 'run_a',
        workflow_id: 'wf_pr',
        trigger_id: 'wh_1',
        trigger_name: 'pr-opened',
        trigger_kind: 'webhook',
        status: 'started',
        started_at: '2026-12-06T09:55:00Z',
      },
    )
    const run1Done = makeReceiptEvent(
      'automation-receipt:run_a:completed',
      '2026-12-06T09:55:23Z',
      'pr-opened · completed\n\nRun files: `Workflow/pr-review/runs/run-aaa`',
      {
        run_id: 'run_a',
        workflow_id: 'wf_pr',
        trigger_id: 'wh_1',
        trigger_name: 'pr-opened',
        trigger_kind: 'webhook',
        status: 'completed',
        run_folder: 'run-aaa',
        workspace_path: 'Workflow/pr-review',
        started_at: '2026-12-06T09:55:00Z',
        completed_at: '2026-12-06T09:55:23Z',
        duration_ms: 23000,
      },
    )
    const run2Start = makeReceiptEvent(
      'automation-receipt:run_b:started',
      '2026-12-06T09:56:00Z',
      'pr-opened · started',
      {
        run_id: 'run_b',
        workflow_id: 'wf_pr',
        trigger_id: 'wh_1',
        trigger_name: 'pr-opened',
        trigger_kind: 'webhook',
        status: 'started',
        started_at: '2026-12-06T09:56:00Z',
      },
    )

    const items = buildTranscriptItems([run1Start, run1Done, run2Start])
    const receipts = items
      .filter((item): item is Extract<typeof item, { kind: 'event' }> => item.kind === 'event')
      .map(item => parseAutomationRunReceipt(item.event))
      .filter(Boolean)

    expect(receipts).toHaveLength(2)
    expect(receipts[0]).toMatchObject({
      runId: 'run_a',
      status: 'completed',
      runFolder: 'run-aaa',
      durationMs: 23000,
    })
    expect(receipts[1]).toMatchObject({
      runId: 'run_b',
      status: 'started',
    })
  })

  it('preserves automation receipts through conversation_history restore and ui_events merge (#5555 regression)', () => {
    const startMeta = {
      run_id: 'run_hist_1',
      workflow_id: 'wf_pr',
      trigger_id: 'wh_1',
      trigger_name: 'pr-opened',
      trigger_kind: 'webhook',
      status: 'started',
      started_at: '2026-12-06T09:55:00Z',
    }
    const doneMeta = {
      ...startMeta,
      status: 'completed',
      run_folder: 'run-hist-folder',
      workspace_path: 'Workflow/pr-review',
      completed_at: '2026-12-06T09:55:19Z',
      duration_ms: 19000,
    }
    const restored = conversationToRestoredEvents({
      session_id: 'sess-1',
      conversation_history: [
        { Role: 'human', Parts: [{ Text: 'Watch PRs here' }], resume_order: 0 },
        {
          Role: 'ai',
          Parts: [{ Text: 'pr-opened · started' }],
          automation_receipt_id: 'run_hist_1:started',
          automation: startMeta,
          resume_order: 1,
        },
        {
          Role: 'ai',
          Parts: [{ Text: 'pr-opened · completed\n\nRun files: `Workflow/pr-review/runs/run-hist-folder`' }],
          automation_receipt_id: 'run_hist_1:completed',
          automation: doneMeta,
          resume_order: 2,
        },
      ],
      ui_events: [
        makeReceiptEvent('automation-receipt:run_hist_1:started', '2026-12-06T09:55:00Z', 'pr-opened · started', startMeta),
        makeReceiptEvent(
          'automation-receipt:run_hist_1:completed',
          '2026-12-06T09:55:19Z',
          'pr-opened · completed\n\nRun files: `Workflow/pr-review/runs/run-hist-folder`',
          doneMeta,
        ),
      ],
    })

    expect(restored.some(event => event.type === 'unified_completion')).toBe(false)

    const items = buildTranscriptItems(restored)
    const receipts = items
      .filter((item): item is Extract<typeof item, { kind: 'event' }> => item.kind === 'event')
      .map(item => parseAutomationRunReceipt(item.event))
      .filter(Boolean)

    expect(receipts).toHaveLength(1)
    expect(receipts[0]).toMatchObject({
      runId: 'run_hist_1',
      status: 'completed',
      runFolder: 'run-hist-folder',
      workspacePath: 'Workflow/pr-review',
      durationMs: 19000,
    })
  })
})
