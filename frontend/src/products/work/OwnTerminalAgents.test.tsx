// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { beforeEach, expect, it, vi } from 'vitest'
import { clearOwnTerminalAgentsCache, OwnTerminalAgents, type OwnTerminalAgent } from './OwnTerminalAgents'

const { open, rows, teamRequestMock, useLiveRefetchMock } = vi.hoisted(() => ({
  open: vi.fn(),
  teamRequestMock: vi.fn(),
  useLiveRefetchMock: vi.fn(),
  rows: ['Working', 'Waiting for you', 'Idle', 'Offline'].map((activity, i) => ({
    id: String(i), name: `Native ${i}`, activity, audience: 'whole_team',
    provider: 'codex-cli', provider_name: 'Codex', address: `agent:native-${i}`,
    online: true, presence: 'online', // Must not override the server activity.
  })) as OwnTerminalAgent[],
}))
vi.mock('./teamApi', () => ({
  crewTerminalTarget: async (project: string) => ({ project }),
  teamRequest: (...args: unknown[]) => teamRequestMock(...args),
  isSteadyTeamRefusal: (err: unknown) => {
    const e = err as { status?: number; reason?: string } | null | undefined
    return e?.status === 403 && ['not_team_project', 'not_team_member', 'owner_inactive', 'owner_mismatch', 'account_mismatch'].includes(e.reason || '')
  },
  teamUpdateMatchesProject: (event: Event, ...projects: Array<string | undefined>) => {
    const project = (event as CustomEvent<{ project?: string } | undefined>).detail?.project
    return !project || projects.includes(project)
  },
}))
vi.mock('./terminalConversationSelection', () => ({ openTerminalConversation: open, useShownTerminalConversation: (projectId: string) => projectId === 'crew' ? { agent: { id: '2' } } : undefined }))
vi.mock('../../stores/useAuthStore', () => ({ useAuthStore: (select: (s: unknown) => unknown) => select({ user: { id: 'owner' } }) }))
vi.mock('../../hooks/useLiveRefetch', () => ({ useLiveRefetch: (...args: unknown[]) => useLiveRefetchMock(...args) }))
vi.mock('../../utils/desktopConnection', () => ({ getRawActiveWorkspaceId: () => 'local' }))
vi.mock('../../utils/chatIdentity', async importOriginal => ({
  ...(await importOriginal<typeof import('../../utils/chatIdentity')>()),
  captureChatIdentity: () => 1,
  isChatIdentityCurrent: () => true,
  onChatIdentityInvalidate: () => () => {},
}))
Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

beforeEach(() => {
  clearOwnTerminalAgentsCache()
  open.mockReset()
  teamRequestMock.mockReset()
  useLiveRefetchMock.mockReset()
  teamRequestMock.mockResolvedValue({ agents: rows })
})

// PLAT-746-1049: terminal rows used to show only online, even during a real turn.
it('shows server activity with the shared working and waiting marks, retaining the main-chat opener', async () => {
  const host = document.createElement('div')
  const root = createRoot(host)
  try {
    await act(async () => root.render(<OwnTerminalAgents projectId="crew" connection="local" />))
    const buttons = [...host.querySelectorAll('button')]
    expect(buttons).toHaveLength(4)
    expect(buttons[2].getAttribute('aria-current')).toBe('page')
    expect(buttons[0].getAttribute('aria-current')).toBeNull()
    // Calm row (owner, 7 Dec): state and sharing are in the hover text; the row shows the working or needs-you
    // mark, otherwise the people icon when shared.
    for (const [i, row] of buttons.entries()) {
      expect(row.getAttribute('title')).toContain(rows[i].activity)
      expect(row.textContent).toBe(rows[i].name)
      expect(!!row.querySelector('[aria-label^="Paired with the whole Team"]')).toBe(i >= 2)
    }
    expect(buttons[0].querySelector('[data-theme-agent-state="running"]')).toBeTruthy()
    expect(buttons[1].querySelector('[data-theme-agent-state="waiting"]')).toBeTruthy()
    expect(buttons[2].querySelector('[data-theme-agent-state]')).toBeNull()
    expect(buttons[3].querySelector('[data-theme-agent-state]')).toBeNull()
    await act(async () => buttons[0].click())
    expect(open).toHaveBeenCalledWith('crew', { project: 'crew' }, rows[0], true)
  } finally { await act(async () => root.unmount()) }
})

// #5871: stop polling /terminal-agents on steady 403 reasons (not_team_project), keep polling on transient team_read_failed.
it('stops useLiveRefetch on steady 403 not_team_project and re-arms only on matching or unscoped team-updated (#5871)', async () => {
  teamRequestMock.mockRejectedValueOnce(Object.assign(new Error('No team'), { status: 403, code: 'team_forbidden', reason: 'not_team_project' }))
  const host = document.createElement('div')
  const root = createRoot(host)
  try {
    await act(async () => {
      root.render(<OwnTerminalAgents projectId="remote-no-team" connection="conn-1" />)
      await Promise.resolve()
      await Promise.resolve()
    })
    expect(teamRequestMock).toHaveBeenCalledTimes(1)
    const lastOptions = useLiveRefetchMock.mock.calls.at(-1)?.[1] as { enabled?: boolean; connection?: string; ignoreUnscopedSessions?: boolean }
    expect(lastOptions?.enabled).toBe(false)
    expect(lastOptions?.connection).toBe('conn-1')
    expect(lastOptions?.ignoreUnscopedSessions).toBe(true)

    // Unrelated project update must not re-arm polling.
    await act(async () => {
      window.dispatchEvent(new CustomEvent('agentworks:team-updated', { detail: { project: 'other-proj' } }))
      await Promise.resolve()
    })
    expect(teamRequestMock).toHaveBeenCalledTimes(1)
    expect((useLiveRefetchMock.mock.calls.at(-1)?.[1] as { enabled?: boolean })?.enabled).toBe(false)

    // Matching project update re-arms polling and fetches again.
    teamRequestMock.mockResolvedValueOnce({ agents: rows })
    await act(async () => {
      window.dispatchEvent(new CustomEvent('agentworks:team-updated', { detail: { project: 'remote-no-team' } }))
      await Promise.resolve()
      await Promise.resolve()
    })
    expect(teamRequestMock).toHaveBeenCalledTimes(2)
    expect((useLiveRefetchMock.mock.calls.at(-1)?.[1] as { enabled?: boolean })?.enabled).toBe(true)

    // Transient 403 (team_read_failed) leaves polling enabled.
    await act(async () => { root.unmount() })
    useLiveRefetchMock.mockReset()
    teamRequestMock.mockReset()
    teamRequestMock.mockRejectedValueOnce(Object.assign(new Error('Read failed'), { status: 403, code: 'team_forbidden', reason: 'team_read_failed' }))
    const root2 = createRoot(host)
    try {
      await act(async () => {
        root2.render(<OwnTerminalAgents projectId="remote-transient" connection="conn-1" />)
        await Promise.resolve()
        await Promise.resolve()
      })
      expect((useLiveRefetchMock.mock.calls.at(-1)?.[1] as { enabled?: boolean })?.enabled).toBe(true)
    } finally {
      await act(async () => root2.unmount())
    }
  } finally {
    await act(async () => root.unmount())
  }
})
