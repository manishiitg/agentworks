import { describe, expect, it } from 'vitest'
import { failureLine, howStarted, runState, runStatusLine } from './runDescriptions'

const created_at = '2026-12-09T10:30:00Z'

// #6485: a run row says how it started and why it failed, from what the server saved on the run.
describe('run descriptions', () => {
  it('names the schedule or webhook that started a run and labels direct chat triggers as from chat', () => {
    expect(howStarted({ created_at, status: 'completed', triggered_by: 'cron', trigger_label: 'Daily 10:30' })).toBe('by schedule “Daily 10:30”')
    expect(howStarted({ created_at, status: 'completed', triggered_by: 'webhook' })).toBe('by webhook')
    expect(howStarted({ created_at, status: 'completed', triggered_by: 'webhook', trigger_label: 'GitHub PR' })).toBe('by webhook “GitHub PR”')
    expect(howStarted({ created_at, status: 'completed', triggered_by: 'webhook', updates_to: 'product-abc' })).toBe('from chat')
    expect(howStarted({ created_at, status: 'completed', triggered_by: 'webhook', trigger_label: 'Project invocation' })).toBe('from chat')
  })
  it('says when the server, not a person, stopped the run', () => {
    const stopped = { created_at, status: 'failed', stopped: true, duration_ms: 60_000 }
    expect(runStatusLine({ name: 'run-1', metadata: stopped })).toMatch(/^Stopped · after /)
    expect(runStatusLine({ name: 'run-1', metadata: { ...stopped, error: 'interrupted: server restarted' } })).toMatch(/^Stopped \(interrupted\) · after /)
  })
  it('tells a stopped run from a failed one and says where it failed', () => {
    expect(runState({ created_at, status: 'failed', stopped: true })).toBe('stopped')
    expect(runState({ created_at, status: 'failed' })).toBe('failed')
    expect(failureLine({ created_at, status: 'failed', failed_step: { id: 's1', name: 'Fetch logs' }, error: 'TimeoutError: no answer' })).toBe('Failed at Fetch logs: TimeoutError: no answer')
  })
})
