// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'

const teamCatchUpGetMock = vi.fn()
const teamCatchUpPostMock = vi.fn()

vi.mock('./teamApi', () => ({
  teamCatchUpGet: (...args: unknown[]) => teamCatchUpGetMock(...args),
  teamCatchUpPost: (...args: unknown[]) => teamCatchUpPostMock(...args),
  teamAskTeamPost: vi.fn(),
  teamFailure: (err: unknown) => ({ message: err instanceof Error ? err.message : String(err) }),
}))

vi.mock('../../components/ui/MarkdownRenderer', () => ({
  MarkdownRenderer: ({ content }: { content: string }) => <div data-testid="md">{content}</div>,
}))

vi.mock('../../stores/useChatStore', () => ({
  useChatStore: { getState: () => ({ addToast: vi.fn() }) },
}))

import { formatCatchUpRunWindow, shouldAutoOpenCatchUpPicker, TeamCatchUpModal } from './TeamCatchUp'
import type { TeamCatchUpRun, TeamCatchUpView } from './teamApi'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

function makeView(overrides: Partial<TeamCatchUpView> = {}): TeamCatchUpView {
  return {
    project_id: 'proj-1',
    team_name: 'Example Team',
    generated_at: '2026-12-04T02:46:00Z',
    last_catch_up_at: '2026-12-02T03:21:56Z',
    last_catch_up_label: '2 Dec 03:21 UTC',
    new_agents_count: 3,
    roster: [{ user_id: 'u2', name: 'Teammate' }],
    own_agents: [{ id: 'a1', name: 'My agent', address: 'agent:me/a1', online: true }],
    ...overrides,
  }
}

function makeRun(overrides: Partial<TeamCatchUpRun> = {}): TeamCatchUpRun {
  return {
    id: 'cu-old',
    status: 'done',
    period: 'since_last',
    window_label: 'Since today 03:16 UTC',
    since_at: '2026-12-02T03:16:52Z',
    until_at: '2026-12-02T03:21:56Z',
    scope_label: 'entire team',
    started_at: '2026-12-02T03:21:56Z',
    completed_at: '2026-12-02T03:22:07Z',
    total_agents_read: 2,
    total_turns_read: 4,
    summary: 'Old catch-up body',
    mark_moved: true,
    ...overrides,
  }
}

async function flush() {
  await act(async () => {
    await Promise.resolve()
    await Promise.resolve()
  })
}

afterEach(() => {
  teamCatchUpGetMock.mockReset()
  teamCatchUpPostMock.mockReset()
})

describe('TeamCatchUp live date/time and stale-run reopen (#5568)', () => {
  it('formats stored window labels against the current day instead of reusing stale "today"', () => {
    const run = makeRun()
    const twoDaysLater = new Date('2026-12-04T08:16:00Z')
    const label = formatCatchUpRunWindow(run, twoDaysLater)
    expect(label.toLowerCase()).not.toContain('today')
    expect(label).toMatch(/^Since /)
  })

  it('opens the New picker when the last summary was already seen and newer work exists', async () => {
    teamCatchUpGetMock.mockResolvedValue(makeView({ new_agents_count: 3, run: makeRun({ mark_moved: true }) }))
    const host = document.createElement('div')
    document.body.append(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(<TeamCatchUpModal target={{ project: 'proj-1' }} onClose={vi.fn()} />)
      })
      await flush()
      expect(teamCatchUpGetMock).toHaveBeenCalledWith({ project: 'proj-1' }, false, expect.any(AbortSignal))
      expect(teamCatchUpPostMock).not.toHaveBeenCalled()
      expect(host.textContent).toContain('3 teammate agents worked since your last catch-up')
      expect(host.textContent).toContain('Previous summary')
      expect(host.textContent).not.toContain('Old catch-up body')
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })

  it('opens the New picker for a stale (>24h) seen summary even with 0 new work, and keeps a fresh (<24h) one (#5695)', () => {
    const now = new Date('2026-12-04T12:00:00Z')
    const stale = makeView({
      generated_at: now.toISOString(),
      new_agents_count: 0,
      run: makeRun({ mark_moved: true, completed_at: '2026-12-02T03:22:07Z' }),
    })
    expect(shouldAutoOpenCatchUpPicker(stale, now)).toBe(true)

    const fresh = makeView({
      generated_at: now.toISOString(),
      new_agents_count: 0,
      run: makeRun({ mark_moved: true, completed_at: '2026-12-04T10:30:00Z' }),
    })
    expect(shouldAutoOpenCatchUpPicker(fresh, now)).toBe(false)
  })

  it('shows a fresh unread finished summary even when newer work exists and acknowledges it (#5304)', async () => {
    const unread = makeView({
      generated_at: '2026-12-04T12:00:00Z',
      new_agents_count: 2,
      run: makeRun({ mark_moved: false, completed_at: '2026-12-04T11:30:00Z', summary: 'Unread summary body' }),
    })
    const acked = makeView({
      generated_at: '2026-12-04T12:00:00Z',
      new_agents_count: 2,
      run: makeRun({ mark_moved: true, completed_at: '2026-12-04T11:30:00Z', summary: 'Unread summary body' }),
    })
    teamCatchUpGetMock.mockResolvedValue(unread)
    teamCatchUpPostMock.mockResolvedValue(acked)
    const onMarkMoved = vi.fn()

    const host = document.createElement('div')
    document.body.append(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <TeamCatchUpModal target={{ project: 'proj-1' }} onClose={vi.fn()} onMarkMoved={onMarkMoved} />,
        )
      })
      await flush()
      expect(host.textContent).toContain('Unread summary body')
      expect(host.textContent).toContain('Written ')
      expect(teamCatchUpPostMock).toHaveBeenCalledWith({ project: 'proj-1' }, { action: 'mark_seen' })
      expect(onMarkMoved).toHaveBeenCalledTimes(1)
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })
})
