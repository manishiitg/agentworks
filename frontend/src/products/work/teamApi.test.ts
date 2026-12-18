// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

const { request, get, liveSubscribe, liveUnsubscribe, liveCallbacks, connectedWorkConnections } = vi.hoisted(() => {
  const liveUnsubscribe = vi.fn()
  const liveCallbacks: Array<(notice?: { kind: string; project?: string }) => void> = []
  const liveSubscribe = vi.fn((_kinds: unknown, _conn: unknown, cb: (notice?: { kind: string; project?: string }) => void) => {
    liveCallbacks.push(cb)
    return liveUnsubscribe
  })
  const connectedWorkConnections: Array<{ id: string; kind?: string }> = []
  return {
    request: vi.fn(),
    get: vi.fn(),
    liveSubscribe,
    liveUnsubscribe,
    liveCallbacks,
    connectedWorkConnections,
  }
})

vi.mock('../../services/api', () => ({
  default: { request, get },
  getAuthToken: () => 'tok',
  getDesktopApiBaseUrl: () => 'http://127.0.0.1:8000',
  getLocalApiBaseUrl: () => 'http://127.0.0.1:8000',
  onAuthTokenChange: () => () => {},
}))
vi.mock('../../services/liveFeed', () => ({
  liveFeed: { subscribe: liveSubscribe },
}))
vi.mock('../../stores/useAuthStore', () => ({
  useAuthStore: (select: (s: { user: { id: string } }) => unknown) => select({ user: { id: 'viewer' } }),
}))
vi.mock('../../stores/useWorkspaceConnectionStore', () => ({
  useWorkspaceConnectionStore: (select: (s: { activeWorkspaceId: string }) => unknown) => select({ activeWorkspaceId: 'local' }),
}))
vi.mock('../../stores/useCapabilitiesStore', () => ({
  useCapabilitiesStore: { getState: () => ({ capabilities: { local_mode: true } }) },
}))
vi.mock('../../stores/useConnectedWorkStore', () => ({
  hasDesktopConnections: () => true,
  useConnectedWorkStore: { getState: () => ({ connections: connectedWorkConnections }) },
}))
vi.mock('../../utils/desktopConnection', () => ({
  getRawActiveWorkspaceId: () => 'local',
}))

import { crewTerminalTarget, forgetOnlineProjects, isSteadyTeamRefusal, linkedAgentProjects, onlineAgentSideChats, saveTeamAgentAccess, saveTeamAgentRule, teamChanged, teamFailure, teamRequest, teamSideChats, useChatTeam, useTeamTab } from './teamApi'
import { invalidateChatIdentity } from '../../utils/chatIdentity'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

function steadyRefusalError(reason = 'not_team_project', message = 'not in this Team') {
  return Object.assign(new Error(message), {
    response: { status: 403, data: { error: { code: 'team_forbidden', reason, message } } },
  })
}

function remoteFetchResponse(status: number, body: unknown) {
  return {
    ok: status >= 200 && status < 300,
    status,
    json: async () => body,
    text: async () => JSON.stringify(body),
  } as unknown as Response
}

beforeEach(() => {
  request.mockReset()
  get.mockReset()
  liveSubscribe.mockClear()
  liveUnsubscribe.mockClear()
  liveCallbacks.length = 0
  invalidateChatIdentity()
})

afterEach(() => {
  vi.useRealTimers()
  vi.restoreAllMocks()
  invalidateChatIdentity()
})

// #5871: steady 403 reasons stop re-asking for that project while transient 403s stay retryable.
it('stops teamRequest on steady 403 reason, ignores unrelated project updates, and retries transient team_read_failed', async () => {
  request.mockRejectedValue(steadyRefusalError('not_team_project'))
  await expect(teamRequest({ project: 'p1' }, '/terminal-agents')).rejects.toThrow('not in this Team')
  await expect(teamRequest({ project: 'p1' }, '/terminal-agents')).rejects.toThrow('not in this Team')
  expect(request).toHaveBeenCalledTimes(1)

  // An update for another project must not re-arm p1.
  teamChanged('other-project')
  await expect(teamRequest({ project: 'p1' }, '/terminal-agents')).rejects.toThrow('not in this Team')
  expect(request).toHaveBeenCalledTimes(1)

  // A matching project update or unscoped membership update re-arms p1.
  teamChanged('p1')
  request.mockResolvedValueOnce({ data: { agents: [] } })
  await expect(teamRequest({ project: 'p1' }, '/terminal-agents')).resolves.toEqual({ agents: [] })
  expect(request).toHaveBeenCalledTimes(2)

  // Transient 403 (team_read_failed) must NOT stop future reads.
  request.mockRejectedValueOnce(steadyRefusalError('team_read_failed', 'temporary read failure'))
  await expect(teamRequest({ project: 'p-transient' }, '/terminal-agents')).rejects.toThrow('temporary read failure')
  request.mockResolvedValueOnce({ data: { agents: ['recovered'] } })
  await expect(teamRequest({ project: 'p-transient' }, '/terminal-agents')).resolves.toEqual({ agents: ['recovered'] })
  expect(request).toHaveBeenCalledTimes(4)

  // Account switch / logout clears stopped endpoints (#5774, #5871).
  request.mockRejectedValueOnce(steadyRefusalError('not_team_member', 'forbidden for user A'))
  await expect(teamRequest({ project: 'p2' }, '/terminal-agents')).rejects.toThrow('forbidden for user A')
  invalidateChatIdentity()
  request.mockResolvedValueOnce({ data: { agents: ['user-b'] } })
  await expect(teamRequest({ project: 'p2' }, '/terminal-agents')).resolves.toEqual({ agents: ['user-b'] })
  expect(request).toHaveBeenCalledTimes(6)
})

it('exposes error.reason on remote connection fetch and stops polling on steady 403 (#5871)', async () => {
  const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(
    remoteFetchResponse(403, { error: { code: 'team_forbidden', reason: 'not_team_project', message: 'No team' } }),
  )
  let caught: unknown
  try {
    await teamRequest({ project: 'remote-p', connection: 'conn-1' }, '/tab')
  } catch (err) {
    caught = err
  }
  expect(teamFailure(caught)).toMatchObject({ status: 403, code: 'team_forbidden', reason: 'not_team_project', message: 'No team' })
  expect(isSteadyTeamRefusal(caught)).toBe(true)

  // Second read stays stopped without hitting fetch again.
  await expect(teamRequest({ project: 'remote-p', connection: 'conn-1' }, '/tab')).rejects.toThrow('No team')
  expect(fetchMock).toHaveBeenCalledTimes(1)

  // Transient team_read_failed on remote connection does NOT stop subsequent reads.
  fetchMock.mockResolvedValueOnce(
    remoteFetchResponse(403, { error: { code: 'team_forbidden', reason: 'team_read_failed', message: 'Read failed' } }),
  )
  await expect(teamRequest({ project: 'remote-transient', connection: 'conn-1' }, '/tab')).rejects.toThrow('Read failed')
  fetchMock.mockResolvedValueOnce(remoteFetchResponse(200, { ok: true }))
  await expect(teamRequest({ project: 'remote-transient', connection: 'conn-1' }, '/tab')).resolves.toEqual({ ok: true })
  expect(fetchMock).toHaveBeenCalledTimes(3)
})

async function flushMicrotasks() {
  for (let i = 0; i < 10; i++) await Promise.resolve()
}

it('loads a sidebar opened after a hidden passive subscription without resuming background polling (#7568)', async () => {
  vi.useFakeTimers()
  vi.spyOn(document, 'hidden', 'get').mockReturnValue(true)
  const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(
    remoteFetchResponse(200, { team: { on: true, folder: { id: 'folder' } }, agents: [] }),
  )
  function Probe({ open }: { open: boolean }) {
    const state = useTeamTab('hidden-team', 'conn-1', open ? 'sidebar' : undefined)
    return React.createElement('span', null, state.target?.folderId)
  }
  const host = document.createElement('div')
  const root = createRoot(host)
  try {
    const passive = React.createElement(Probe, { open: false })
    await act(async () => { root.render(React.createElement(React.Fragment, null, passive)) })
    expect(fetchMock).not.toHaveBeenCalled()
    await act(async () => { root.render(React.createElement(React.Fragment, null, passive, React.createElement(Probe, { open: true }))) })
    await act(async () => { await flushMicrotasks() })
    expect(host.textContent).toBe('folderfolder')
    await act(async () => { vi.advanceTimersByTime(120000); await flushMicrotasks() })
    expect(fetchMock).toHaveBeenCalledTimes(1)
  } finally {
    await act(async () => root.unmount())
  }
})

it('stops watchTeamTab timers, liveFeed, and second-subscriber retry on steady 403 and re-arms on retry or matching update (#5871)', async () => {
  vi.useFakeTimers()
  const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(
    remoteFetchResponse(403, { error: { code: 'team_forbidden', reason: 'not_team_project', message: 'No team' } }),
  )

  let retryFn: (() => void) | undefined
  function Probe({ second = false }: { second?: boolean }) {
    const state = useTeamTab('remote-non-team', 'conn-1')
    if (!second) retryFn = state.retry
    return React.createElement('span', { 'data-testid': second ? 'second' : 'first' }, state.view ? 'ok' : state.error)
  }

  const host = document.createElement('div')
  const root = createRoot(host)
  try {
    await act(async () => {
      root.render(React.createElement(Probe))
      await flushMicrotasks()
    })
    expect(fetchMock).toHaveBeenCalledTimes(1)
    expect(liveUnsubscribe).toHaveBeenCalledTimes(1)

    // Mounting a second subscriber on the errored entry must not re-fetch while stopped.
    await act(async () => {
      root.render(React.createElement(React.Fragment, null, React.createElement(Probe), React.createElement(Probe, { second: true })))
      await flushMicrotasks()
    })
    expect(fetchMock).toHaveBeenCalledTimes(1)

    // Advancing 20 minutes, firing visibilitychange, or unrelated team-updated must not poll.
    await act(async () => {
      vi.advanceTimersByTime(20 * 60_000)
      document.dispatchEvent(new Event('visibilitychange'))
      teamChanged('some-other-project')
      await flushMicrotasks()
    })
    expect(fetchMock).toHaveBeenCalledTimes(1)

    // Explicit retry() re-arms and reads afresh.
    fetchMock.mockResolvedValueOnce(remoteFetchResponse(200, { team: { on: true, folder: { id: 'f1' } }, agents: [] }))
    await act(async () => {
      retryFn?.()
      await flushMicrotasks()
    })
    expect(fetchMock).toHaveBeenCalledTimes(2)
    expect(host.querySelector('[data-testid="first"]')?.textContent).toBe('ok')
  } finally {
    await act(async () => root.unmount())
  }
})

it('stops onlineAgentSideChats /tab reads on steady 403 not_team_project until forgetOnlineProjects (#5871)', async () => {
  get.mockResolvedValue({ data: { binding: { connection_id: 'conn-1', peer_project_id: 'peer-p', side: 'local' } } })
  const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(
    remoteFetchResponse(403, { error: { code: 'team_forbidden', reason: 'not_team_project', message: 'No team' } }),
  )

  expect(await onlineAgentSideChats('work', 'local-p', 'local')).toEqual([])
  expect(fetchMock).toHaveBeenCalledTimes(1)

  // Second call stays stopped without hitting /tab again.
  expect(await onlineAgentSideChats('work', 'local-p', 'local')).toEqual([])
  expect(fetchMock).toHaveBeenCalledTimes(1)

  // Unrelated project update does not re-arm.
  teamChanged('unrelated-p')
  expect(await onlineAgentSideChats('work', 'local-p', 'local')).toEqual([])
  expect(fetchMock).toHaveBeenCalledTimes(1)

  // forgetOnlineProjects re-arms.
  forgetOnlineProjects('local-p')
  fetchMock.mockResolvedValueOnce(remoteFetchResponse(200, { online_projects: [] }))
  expect(await onlineAgentSideChats('work', 'local-p', 'local')).toEqual([])
  expect(fetchMock).toHaveBeenCalledTimes(2)
})

// #7449: the chat and its Team live under different IDs on the same server.
it('uses the joined Team for an online tab and clears it on a switch to an unlinked chat', async () => {
  vi.spyOn(globalThis, 'fetch').mockImplementation(async input => {
    const route = String(input)
    if (route.endsWith('/connections/conn-1/api/crew-teams/online/chat-team?key=mine')) {
      return remoteFetchResponse(200, { project: 'joined', agent: 'agent-1' })
    }
    if (route.endsWith('/connections/conn-1/api/crew-teams/joined/tab')) {
      return remoteFetchResponse(200, { team: { on: true, name: 'Team A', folder: { id: 'f' } }, agents: [{ mine: true, id: 'agent-1' }] })
    }
    return remoteFetchResponse(200, {})
  })
  function Probe({ chat }: { chat: string }) {
    const { state, agent } = useChatTeam('online', chat, 'conn-1')
    return React.createElement('span', null, agent ? [state.target?.project, agent.id, state.view?.team.name].join('/') : '')
  }
  const host = document.createElement('div')
  const root = createRoot(host)
  try {
    await act(async () => { root.render(React.createElement(Probe, { chat: 'mine' })) })
    expect(host.textContent).toBe('joined/agent-1/Team A')
    await act(async () => { root.render(React.createElement(Probe, { chat: 'other' })) })
    expect(host.textContent).toBe('')
  } finally {
    await act(async () => { root.unmount() })
  }
})

it('ignores unscoped sessions notices and reuses resolved crew-sync binding across reloads (#7913)', async () => {
  vi.useFakeTimers()
  get.mockResolvedValue({ data: { binding: { connection_id: 'conn-1', peer_project_id: 'peer-1', side: 'local' } } })
  request.mockResolvedValue({ data: { agents: [] } })
  const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(
    remoteFetchResponse(200, { team: { on: true, folder: { id: 'f1' } }, agents: [] }),
  )
  function Probe() {
    const state = useTeamTab('mac-proj', 'local')
    return React.createElement('span', null, state.target?.folderId || '')
  }
  const host = document.createElement('div')
  const root = createRoot(host)
  try {
    await act(async () => {
      root.render(React.createElement(Probe))
      await flushMicrotasks()
    })
    expect(get).toHaveBeenCalledTimes(1)
    expect(fetchMock).toHaveBeenCalledTimes(1)

    // Unscoped global sessions notice must NOT trigger a reload.
    await act(async () => {
      vi.advanceTimersByTime(20_000)
      liveCallbacks.forEach(cb => cb({ kind: 'sessions', project: '' }))
      vi.advanceTimersByTime(100)
      await flushMicrotasks()
    })
    expect(get).toHaveBeenCalledTimes(1)
    expect(fetchMock).toHaveBeenCalledTimes(1)

    // Scoped crew_panel notice reloads /tab WITHOUT re-fetching /api/crew-sync/{project}.
    await act(async () => {
      liveCallbacks.forEach(cb => cb({ kind: 'crew_panel', project: 'mac-proj' }))
      vi.advanceTimersByTime(0)
      await flushMicrotasks()
    })
    expect(get).toHaveBeenCalledTimes(1)
    expect(fetchMock).toHaveBeenCalledTimes(2)

    // Explicit team-updated invalidates the remembered binding so /api/crew-sync/{project} is re-read.
    await act(async () => {
      teamChanged('mac-proj')
      await flushMicrotasks()
    })
    expect(get).toHaveBeenCalledTimes(2)
  } finally {
    await act(async () => { root.unmount() })
    vi.useRealTimers()
  }
})

// #8074: every sidebar/terminal/agents caller re-read GET /api/crew-sync/{project} on each load
// (1,231 reads/h on one Mac). One read is now shared until the binding can change.
it('shares one crew-sync binding read across callers until crew_panel or team-updated (#8074)', async () => {
  get.mockResolvedValue({ data: { binding: { connection_id: 'conn-1', peer_project_id: 'peer-1', side: 'local' } } })
  const info = vi.spyOn(console, 'info').mockImplementation(() => {})
  const expected = { connection: 'conn-1', project: 'peer-1', localProject: 'mac-proj' }
  await expect(Promise.all([crewTerminalTarget('mac-proj', 'local'), crewTerminalTarget('mac-proj', 'local')])).resolves.toEqual([expected, expected])
  await expect(crewTerminalTarget('mac-proj', 'local')).resolves.toEqual(expected)
  expect(get).toHaveBeenCalledTimes(1)

  // The server announces a binding write with a crew_panel notice for the project.
  liveCallbacks.forEach(cb => cb({ kind: 'crew_panel', project: 'mac-proj' }))
  expect(info).toHaveBeenCalledWith('[CREW_TEAM] event=mac_binding_shared', { project: 'mac-proj', callers: 3, reads: 1, reason: 'crew_panel' })
  get.mockResolvedValueOnce({ data: {} })
  await expect(crewTerminalTarget('mac-proj', 'local')).resolves.toEqual({ project: 'mac-proj' })
  expect(get).toHaveBeenCalledTimes(2)

  teamChanged('mac-proj')
  await expect(crewTerminalTarget('mac-proj', 'local')).resolves.toEqual(expected)
  expect(get).toHaveBeenCalledTimes(3)

  // A failed read is not kept: the next caller reads again.
  get.mockRejectedValueOnce(Object.assign(new Error('down'), { response: { status: 502 } }))
  teamChanged('mac-proj')
  await expect(crewTerminalTarget('mac-proj', 'local')).rejects.toThrow('down')
  await expect(crewTerminalTarget('mac-proj', 'local')).resolves.toEqual(expected)
  expect(get).toHaveBeenCalledTimes(5)
})

it('never sends an SSH machine server connection ID directly to this Mac proxy in linkedAgentProjects/teamSideChats (#7913)', async () => {
  connectedWorkConnections.length = 0
  connectedWorkConnections.push({ id: 'ssh-box', kind: 'ssh' })
  const fetchMock = vi.spyOn(globalThis, 'fetch')
  try {
    expect(await linkedAgentProjects('ssh-proj', 'ssh-box')).toEqual([])
    expect(await teamSideChats('work', 'ssh-proj', 'ssh-box')).toEqual([])
    expect(fetchMock).not.toHaveBeenCalled()
  } finally {
    connectedWorkConnections.length = 0
  }
})

it('drops refused linked agents even when another project is offline during the same read', async () => {
  get.mockResolvedValue({ data: { binding: { connection_id: 'conn-1', peer_project_id: 'peer', side: 'local' } } })
  const projects = ['a', 'b', 'c'].map(project_id => ({ project_id, name: project_id, can_make_agents: true }))
  const rows = (key: string) => remoteFetchResponse(200, [{ session_id: key, conversation_key: key }])
  vi.spyOn(globalThis, 'fetch')
    .mockResolvedValueOnce(remoteFetchResponse(200, { online_projects: projects }))
    .mockResolvedValueOnce(rows('a')).mockResolvedValueOnce(rows('b')).mockResolvedValueOnce(rows('c'))
    .mockResolvedValueOnce(remoteFetchResponse(403, {}))
    .mockResolvedValueOnce(remoteFetchResponse(503, {}))
    .mockResolvedValueOnce(rows('updated'))
  const before = await onlineAgentSideChats('work', 'mixed', 'local')
  const after = await onlineAgentSideChats('work', 'mixed', 'local', before)
  expect(after.map(row => row.conversation_key)).toEqual(['b', 'updated'])
})

it('sends atomic recipient-first access_changes and raw ask_people/pair_timer via saveTeamAgentAccess and saveTeamAgentRule (#9008)', async () => {
  const response = {
    pair: 'chosen',
    pair_access: { default: 'view', people: { rakesh: 'type' } },
    pair_timer_enabled: false,
    people: { active: true, scope: 'chosen', people: [{ user_id: 'ayush', name: 'Ayush' }, { user_id: 'rakesh', name: 'Rakesh' }] },
    share: false,
    ask_people: [{ user_id: 'maya', name: 'Maya' }],
    org_shared: false,
    org_ask_teams: [],
    org_ask_people: [],
    when_others_ask: '',
    has_rule: false,
    purpose: 'Launch planner',
    tab: 'launch',
    questions_only: false,
  }
  request.mockResolvedValueOnce({ data: response })
  const saved = await saveTeamAgentAccess(
    { project: 'team-proj', localProject: 'local-only', localShareKeys: { a: 'b' } },
    'agent-1',
    [
      { target: 'person', id: 'maya', level: 'ask' },
      { target: 'person', id: 'ayush', level: 'view' },
      { target: 'person', id: 'rakesh', level: 'collaborate' },
    ],
  )
  expect(saved).toEqual(response)
  expect(request).toHaveBeenCalledWith(expect.objectContaining({
    url: '/api/crew-teams/team-proj/agent-rule',
    method: 'POST',
    data: {
      agent_key: 'agent-1',
      access_changes: [
        { target: 'person', id: 'maya', level: 'ask' },
        { target: 'person', id: 'ayush', level: 'view' },
        { target: 'person', id: 'rakesh', level: 'collaborate' },
      ],
    },
  }))

  // Remote connection target proxies cleanly and supports legacy pair_timer='end' early stop (#9007).
  const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(remoteFetchResponse(200, { ...response, pair: 'only_me', people: undefined }))
  const ended = await saveTeamAgentRule({ project: 'remote-proj', connection: 'conn-1' }, { agent_key: 'agent-1', pair_timer: 'end' })
  expect(ended.pair).toBe('only_me')
  expect(fetchMock).toHaveBeenCalledWith(
    'http://127.0.0.1:8000/api/connections/conn-1/api/crew-teams/remote-proj/agent-rule',
    expect.objectContaining({
      method: 'POST',
      body: JSON.stringify({ agent_key: 'agent-1', pair_timer: 'end' }),
    }),
  )
})
