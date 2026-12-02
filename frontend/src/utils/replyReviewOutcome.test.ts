import { describe, expect, it } from 'vitest'
import type { PollingEvent } from '../services/api-types'
import { replyReviewOutcomeByMessage } from './replyFileChanges'

const reply = (id: string, sequence: number) => ({ id, type: 'assistant_message', session_id: 'chat', sequence, data: { data: { content: 'done' } } }) as unknown as PollingEvent
const outcome = (start: number, end: number, threads: unknown[]) => ({
  id: `review-outcome:${start}`, type: 'reply_review_outcome', session_id: 'chat', sequence: end + 3,
  data: { data: { threads, start_sequence: start, end_sequence: end, workspace_path: 'Crew/p', snapshot_id: 'snap', decided_by: 'model' } },
}) as unknown as PollingEvent

describe('replyReviewOutcomeByMessage', () => {
  it('binds an outcome to the last reply inside its turn, even when it arrives after the next turn', () => {
    const events = [reply('r1', 5), reply('r2', 8), reply('r3', 12), outcome(4, 9, [{ id: 't1', status: 'addressed' }, { id: 't2', status: 'asked' }])]
    const result = replyReviewOutcomeByMessage(events, new Set(['r1', 'r2', 'r3']))
    expect([...result.keys()]).toEqual(['r2'])
    expect(result.get('r2')).toMatchObject({ sessionId: 'chat', workspacePath: 'Crew/p', snapshotId: 'snap', threads: [{ id: 't1', status: 'addressed' }, { id: 't2', status: 'asked' }] })
  })

  it('skips untouched or malformed entries and outcomes with nothing to show', () => {
    const events = [reply('r1', 5), outcome(4, 6, [{ id: 't1', status: 'untouched' }, { status: 'addressed' }, null])]
    expect(replyReviewOutcomeByMessage(events, new Set(['r1'])).size).toBe(0)
  })
})
