import { describe, expect, it } from 'vitest'
import type { ActiveSessionInfo } from '../services/api-types'
import { deriveStuckReason, finishedAtMs, finishedStatusKind, formatBurn, formatElapsed, formatLiveStepLabel, STUCK_IDLE_MS } from './processMonitorFormat'

const baseSession = (overrides: Partial<ActiveSessionInfo> = {}): ActiveSessionInfo => ({
  session_id: 's1',
  agent_mode: 'simple',
  status: 'running',
  last_activity: new Date('2026-11-30T00:00:00Z').toISOString(),
  created_at: new Date('2026-11-30T00:00:00Z').toISOString(),
  is_synthetic_turn: false,
  ...overrides,
})

describe('processMonitorFormat (#4895)', () => {
  it('formats elapsed durations across seconds, minutes, and hours', () => {
    const now = Date.parse('2026-11-30T01:15:30Z')
    expect(formatElapsed('2026-11-30T01:14:45Z', now)).toBe('45s')
    expect(formatElapsed('2026-11-30T01:09:30Z', now)).toBe('6m')
    expect(formatElapsed('2026-11-30T00:03:30Z', now)).toBe('1h 12m')
    expect(formatElapsed(undefined, now)).toBe('')
  })

  it('prefers dollar cost when priced and falls back to compact tokens otherwise', () => {
    expect(formatBurn(0.42, 84000)).toEqual({ label: '$0.42', isCost: true, title: '$0.42 (84k tok)' })
    expect(formatBurn(0.003, 1200)).toEqual({ label: '<$0.01', isCost: true, title: '<$0.01 (1k tok)' })
    expect(formatBurn(0, 54000)).toEqual({ label: '54k tok', isCost: false, title: 'Subscription / unpriced (54k tok)' })
    expect(formatBurn(undefined, 1_450_000)).toEqual({ label: '1.4M tok', isCost: false, title: 'Subscription / unpriced (1.4M tok)' })
    expect(formatBurn(0, 0)).toBeNull()
  })

  it('detects stuck sessions from server stuck_reason or idle duration while running', () => {
    const now = Date.parse('2026-11-30T00:20:00Z')
    expect(deriveStuckReason(baseSession({ stuck_reason: 'Looping · 3 failed builds' }), 'running', now)).toBe('Looping · 3 failed builds')
    const idleIso = new Date(now - STUCK_IDLE_MS - 60_000).toISOString()
    expect(deriveStuckReason(baseSession({ last_activity: idleIso }), 'running', now)).toBe('Stuck · idle 11m')
    const freshIso = new Date(now - 30_000).toISOString()
    expect(deriveStuckReason(baseSession({ last_activity: freshIso }), 'running', now)).toBeNull()
    expect(deriveStuckReason(baseSession({ last_activity: idleIso }), 'needs-input', now)).toBeNull()
  })

  it('strips MCP prefixes from live step labels and classifies finished sessions', () => {
    expect(formatLiveStepLabel('Running mcp__api-bridge__wait_for_background…')).toBe('Running wait_for_background…')
    expect(formatLiveStepLabel('Running run_command…')).toBe('Running run_command…')
    expect(finishedStatusKind(baseSession({ status: 'completed' }))).toBe('completed')
    expect(finishedStatusKind(baseSession({ status: 'error' }))).toBe('failed')
    expect(finishedStatusKind(baseSession({ status: 'stopped' }))).toBe('stopped')
    expect(finishedAtMs(baseSession({ last_activity: '2026-11-30T01:00:00Z' }))).toBe(Date.parse('2026-11-30T01:00:00Z'))
  })
})
