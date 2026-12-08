// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import { PinnedGoalBar } from './PinnedGoalBar'
import type { PollingEvent } from '../../services/api-types'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })
const goalEvent = (id: string, goal: Record<string, unknown> | null) => ({ id, type: 'native_goal_updated', data: { update: { provider: 'codex-cli', native_session_id: 'thread', goal } } }) as PollingEvent

// PLAT-746-1037: the goal is pinned above the chat from the newest server goal update, shows its state and reason, and its
// buttons send the same /goal commands a person types; with no controls offered (not the owner) it is only shown.
it('pins the newest goal, shows the blocked reason, sends goal commands and disappears when cleared', async () => {
  const send = vi.fn()
  const host = document.createElement('div')
  const root = createRoot(host)
  const events = [goalEvent('1', { objective: 'old goal', status: 'active' }), goalEvent('2', { objective: 'ship the release', status: 'blocked', last_check: 'Needs a review', tokens_used: 4210, time_used_seconds: 125 })]
  try {
    await act(async () => root.render(<PinnedGoalBar events={events} onCommand={send} />))
    expect(host.querySelector('[role="status"]')?.textContent).toBe('Blocked')
    expect(host.textContent).toContain('ship the release')
    expect(host.textContent).not.toContain('old goal')
    expect(host.textContent).toContain('Needs a review')
    expect(host.textContent).toContain('2m 5s · 4,210 tokens')
    const buttons = [...host.querySelectorAll('button')].map(button => button.textContent)
    expect(buttons).toEqual(['ship the release', 'Resume', 'Clear'])
    await act(async () => [...host.querySelectorAll('button')].find(button => button.textContent === 'Resume')!.click())
    await act(async () => [...host.querySelectorAll('button')].find(button => button.textContent === 'Clear')!.click())
    expect(send.mock.calls).toEqual([['/goal resume']])
    let dialog = document.querySelector('[role="dialog"]')!
    expect(dialog.textContent).toContain('ship the release')
    await act(async () => [...dialog.querySelectorAll('button')].find(button => button.textContent === 'Cancel')!.click())
    expect(document.querySelector('[role="dialog"]')).toBeNull()
    expect(send.mock.calls).toEqual([['/goal resume']])
    await act(async () => [...host.querySelectorAll('button')].find(button => button.textContent === 'Clear')!.click())
    dialog = document.querySelector('[role="dialog"]')!
    await act(async () => [...dialog.querySelectorAll('button')].find(button => button.textContent === 'Clear goal')!.click())
    expect(send.mock.calls).toEqual([['/goal resume'], ['/goal clear']])
    expect(document.querySelector('[role="dialog"]')).toBeNull()
    // Pause is not destructive, Clear is hidden while active, and changing chats/goals dismisses an old confirmation.
    const active = [goalEvent('3', { objective: 'next goal', status: 'active' })]
    await act(async () => root.render(<PinnedGoalBar events={active} onCommand={send} />))
    expect([...host.querySelectorAll('button')].map(button => button.textContent)).toEqual(['next goal', 'Pause'])
    await act(async () => [...host.querySelectorAll('button')].find(button => button.textContent === 'Pause')!.click())
    expect(send).toHaveBeenLastCalledWith('/goal pause')
    const paused = [goalEvent('3b', { objective: 'next goal', status: 'paused' })]
    await act(async () => root.render(<PinnedGoalBar events={paused} onCommand={send} />))
    await act(async () => [...host.querySelectorAll('button')].find(button => button.textContent === 'Clear')!.click())
    expect(document.querySelector('[role="dialog"]')).not.toBeNull()
    await act(async () => root.render(<PinnedGoalBar events={[goalEvent('4', { objective: 'different goal', status: 'paused' })]} onCommand={send} />))
    expect(document.querySelector('[role="dialog"]')).toBeNull()
    const longObjective = '🚀'.repeat(140)
    await act(async () => root.render(<PinnedGoalBar events={[goalEvent('5', { objective: longObjective, status: 'paused' })]} onCommand={send} />))
    await act(async () => [...host.querySelectorAll('button')].find(button => button.textContent === 'Clear')!.click())
    dialog = document.querySelector('[role="dialog"]')!
    expect(dialog.textContent).toContain('🚀'.repeat(120) + '…')
    expect(dialog.textContent).not.toContain(longObjective)
    // Clearing a completed goal removes it immediately with no confirmation dialog.
    send.mockClear()
    await act(async () => root.render(<PinnedGoalBar events={[goalEvent('6', { objective: 'finished goal', status: 'complete' })]} onCommand={send} />))
    expect([...host.querySelectorAll('button')].map(button => button.textContent)).toEqual(['finished goal', 'Clear'])
    await act(async () => [...host.querySelectorAll('button')].find(button => button.textContent === 'Clear')!.click())
    expect(document.querySelector('[role="dialog"]')).toBeNull()
    expect(send.mock.calls).toEqual([['/goal clear']])

    await act(async () => root.render(<PinnedGoalBar events={[goalEvent('3', { objective: 'x', status: 'active' })]} />))
    expect([...host.querySelectorAll('button')].map(button => button.textContent)).toEqual(['x'])
    await act(async () => root.render(<PinnedGoalBar events={[...events, goalEvent('4', null)]} onCommand={send} />))
    expect(host.querySelector('section')).toBeNull()
  } finally { await act(async () => root.unmount()) }
})

// #4604: Antigravity has no pause or resume. Its bar says Working with Stop while the /goal turn runs, and Stopped
// with Start again after it; both send the same /goal commands, which the server answers for agy. Cursor (#4623) too.
it.each(['agy-cli', 'cursor-cli'])('shows Stop and Start again for a %s goal', async provider => {
  const send = vi.fn()
  const host = document.createElement('div')
  const root = createRoot(host)
  const agyGoal = (id: string, status: string) => ({ id, type: 'native_goal_updated', data: { update: { provider, native_session_id: 'agy_sess', goal: { objective: 'make the tests pass', status } } } }) as PollingEvent
  try {
    await act(async () => root.render(<PinnedGoalBar events={[agyGoal('1', 'active')]} onCommand={send} />))
    expect(host.querySelector('[role="status"]')?.textContent).toBe('Working')
    expect([...host.querySelectorAll('button')].map(button => button.textContent)).toEqual(['make the tests pass', 'Stop'])
    await act(async () => [...host.querySelectorAll('button')].find(button => button.textContent === 'Stop')!.click())
    await act(async () => root.render(<PinnedGoalBar events={[agyGoal('1', 'active'), agyGoal('2', 'paused')]} onCommand={send} />))
    expect(host.querySelector('[role="status"]')?.textContent).toBe('Stopped')
    expect([...host.querySelectorAll('button')].map(button => button.textContent)).toEqual(['make the tests pass', 'Start again', 'Clear'])
    await act(async () => [...host.querySelectorAll('button')].find(button => button.textContent === 'Start again')!.click())
    expect(send.mock.calls).toEqual([['/goal pause'], ['/goal resume']])
    await act(async () => root.render(<PinnedGoalBar events={[agyGoal('3', 'complete')]} onCommand={send} />))
    expect(host.querySelector('[role="status"]')?.textContent).toBe('Done')
    expect([...host.querySelectorAll('button')].map(button => button.textContent)).toEqual(['make the tests pass', 'Clear'])
    await act(async () => [...host.querySelectorAll('button')].find(button => button.textContent === 'Clear')!.click())
    expect(document.querySelector('[role="dialog"]')).toBeNull()
    expect(send.mock.calls).toEqual([['/goal pause'], ['/goal resume'], ['/goal clear']])
  } finally {
    await act(async () => root.unmount())
  }
})

// #4626: Claude Code's goal works the same way, and its bar shows Claude's latest unmet check while it works.
it('shows Stop and the latest check for a Claude Code goal', async () => {
  const host = document.createElement('div')
  const root = createRoot(host)
  const claudeGoal = { id: '1', type: 'native_goal_updated', data: { update: { provider: 'claude-code', native_session_id: 'claude_sess', goal: { objective: 'ship the fix', status: 'active', checks: 1, last_check: 'The tests have not been run yet.' } } } } as PollingEvent
  try {
    await act(async () => root.render(<PinnedGoalBar events={[claudeGoal]} onCommand={vi.fn()} />))
    expect(host.querySelector('[role="status"]')?.textContent).toBe('Working')
    expect([...host.querySelectorAll('button')].map(button => button.textContent)).toEqual(['ship the fix', 'Stop'])
    expect(host.textContent).toContain('Not done yet: The tests have not been run yet.')
  } finally {
    await act(async () => root.unmount())
  }
})

// #4628: Muse reports its own progress; the bar shows it with what Muse works on now and next, and keeps Pause.
it('shows progress and now/next for a Muse goal', async () => {
  const host = document.createElement('div')
  const root = createRoot(host)
  const museGoal = { id: '1', type: 'native_goal_updated', data: { update: { provider: 'muse-cli', native_session_id: 'muse_sess', goal: { objective: 'make the tests pass', status: 'active', percent_complete: 140, current_work: 'fixing the drag test', next_work: 'rerun the suite' } } } } as PollingEvent
  try {
    await act(async () => root.render(<PinnedGoalBar events={[museGoal]} onCommand={vi.fn()} />))
    expect(host.querySelector('[role="progressbar"]')?.getAttribute('aria-valuenow')).toBe('100')
    expect(host.textContent).toContain('Now: fixing the drag test · Next: rerun the suite')
    expect([...host.querySelectorAll('button')].map(button => button.textContent)).toEqual(['make the tests pass', 'Pause'])
  } finally {
    await act(async () => root.unmount())
  }
})

// #4951: live ticking elapsed time and token delta while a goal runs across every CLI provider.
it('ticks elapsed time live and derives goal token delta from live usage events across providers', async () => {
  vi.useFakeTimers()
  vi.setSystemTime(new Date('2026-11-30T10:01:05.000Z'))
  const host = document.createElement('div')
  const root = createRoot(host)
  const events: PollingEvent[] = [
    // Pre-goal baseline usage must be subtracted so only this goal's tokens are counted.
    { id: 'pre-status', type: 'status_line', timestamp: '2026-11-30T09:59:00.000Z', data: { data: { total_input_tokens: 1000, total_output_tokens: 500 } } } as PollingEvent,
    { id: 'g1', type: 'native_goal_updated', timestamp: '2026-11-30T10:00:00.000Z', data: { update: { provider: 'claude-code', native_session_id: 'claude_1', goal: { objective: 'fix all lint errors', status: 'active' } } } } as PollingEvent,
    { id: 'live-status', type: 'status_line', timestamp: '2026-11-30T10:00:30.000Z', data: { data: { total_input_tokens: 3400, total_output_tokens: 1100 } } } as PollingEvent,
    // Overlapping llm_generation_end with smaller total must not double-count on top of status_line.
    { id: 'llm1', type: 'llm_generation_end', timestamp: '2026-11-30T10:00:40.000Z', data: { data: { usage_metrics: { total_tokens: 1200 } } } } as PollingEvent,
  ]
  try {
    await act(async () => root.render(<PinnedGoalBar events={events} onCommand={vi.fn()} />))
    expect(host.querySelector('[data-testid="pinned-goal-stats"]')?.textContent).toBe('1m 5s · 3,000 tokens')

    await act(async () => { vi.advanceTimersByTime(5000) })
    expect(host.querySelector('[data-testid="pinned-goal-stats"]')?.textContent).toBe('1m 10s · 3,000 tokens')

    // Pausing stops the live clock and locks elapsed seconds at pause time.
    const pausedEvents: PollingEvent[] = [
      ...events,
      { id: 'g2', type: 'native_goal_updated', timestamp: '2026-11-30T10:01:10.000Z', data: { update: { provider: 'claude-code', native_session_id: 'claude_1', goal: { objective: 'fix all lint errors', status: 'paused' } } } } as PollingEvent,
    ]
    await act(async () => root.render(<PinnedGoalBar events={pausedEvents} onCommand={vi.fn()} />))
    await act(async () => { vi.advanceTimersByTime(10000) })
    expect(host.querySelector('[data-testid="pinned-goal-stats"]')?.textContent).toBe('1m 10s · 3,000 tokens')
  } finally {
    await act(async () => root.unmount())
    vi.useRealTimers()
  }
})

it('accumulates per-step llm_generation_end tokens when status_line is absent and ticks server time_used_seconds', async () => {
  vi.useFakeTimers()
  vi.setSystemTime(new Date('2026-11-30T10:00:15.000Z'))
  const host = document.createElement('div')
  const root = createRoot(host)
  const events: PollingEvent[] = [
    { id: 'g1', type: 'native_goal_updated', timestamp: '2026-11-30T10:00:00.000Z', data: { update: { provider: 'codex-cli', native_session_id: 'codex_1', goal: { objective: 'ship release', status: 'active', time_used_seconds: 60 } } } } as PollingEvent,
    { id: 'l1', type: 'llm_generation_end', timestamp: '2026-11-30T10:00:05.000Z', data: { data: { usage_metrics: { prompt_tokens: 1500, completion_tokens: 500 } } } } as PollingEvent,
    { id: 'l2', type: 'llm_generation_end', timestamp: '2026-11-30T10:00:10.000Z', data: { data: { usage_metrics: { total_tokens: 2500 } } } } as PollingEvent,
  ]
  try {
    await act(async () => root.render(<PinnedGoalBar events={events} onCommand={vi.fn()} />))
    expect(host.querySelector('[data-testid="pinned-goal-stats"]')?.textContent).toBe('1m 15s · 4,500 tokens')
    await act(async () => { vi.advanceTimersByTime(3000) })
    expect(host.querySelector('[data-testid="pinned-goal-stats"]')?.textContent).toBe('1m 18s · 4,500 tokens')
  } finally {
    await act(async () => root.unmount())
    vi.useRealTimers()
  }
})
