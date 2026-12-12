// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

// Owner, 20 Nov (#3383): an agent starting or stopping on another network shows at once, from that network's own
// live stream, instead of after the next 10 s poll.
const { feeds, feed, machine, inventoryHandler, inventoryPaths } = vi.hoisted(() => {
  const machine = { ssh_state: 'online' }
  const inventoryPaths: string[] = []
  const inventoryHandler: { fn?: (path: string) => Promise<{ status: string; projects: Array<{ id: string; name: string; kind: string }> }> } = {}
  const feeds = new Map<string, { status: string; changed?: () => void }>()
  const feed = (base: string) => {
    if (!feeds.has(base)) feeds.set(base, { status: 'live' })
    const entry = feeds.get(base)!
    return { getStatus: () => entry.status, subscribe: (_kinds: unknown, _scope: unknown, changed: () => void) => { entry.changed = changed; return () => { entry.changed = undefined } } }
  }
  return { feeds, feed, machine, inventoryHandler, inventoryPaths }
})
vi.mock('../services/liveFeed', () => ({ liveFeed: feed('active'), connectionLiveFeed: (base: string) => feed(base) }))
vi.mock('../services/desktopConnections', () => ({
  desktopRequest: (path = '') => {
    if (path) {
      inventoryPaths.push(path)
      if (inventoryHandler.fn) return inventoryHandler.fn(path)
      return Promise.resolve({ status: 'connected', projects: [] })
    }
    return Promise.resolve({ connections: [{ id: 'abc', name: 'Server', server: 'https://example.com' }, { id: 'box', name: 'Box', server: '', kind: 'ssh', ...machine }] })
  },
}))
vi.mock('../services/api', () => ({
  agentApi: { getHeaderSummary: () => Promise.resolve({ active_sessions: [] }) },
  getAuthToken: () => 'token', connectionApiBase: (id: string) => id === 'local' ? 'http://mac' : `http://mac/api/connections/${id}`,
}))

import { useConnectedWorkPolling, useConnectedWorkStore } from './useConnectedWorkStore'

const reads: string[] = []
beforeEach(() => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })
  vi.useFakeTimers()
  Object.assign(window, { electronAPI: { getDesktopConnection: () => 'local' } })
  vi.stubGlobal('fetch', vi.fn((url: string) => {
    reads.push(url)
    return Promise.resolve({ ok: true, json: () => Promise.resolve({ active_sessions: [{ session_id: 'running' }] }) })
  }))
})
afterEach(() => { inventoryHandler.fn = undefined; inventoryPaths.length = 0; vi.useRealTimers(); vi.unstubAllGlobals() })

function Menu() { useConnectedWorkPolling(); return null }

it('reads another network\'s activity as soon as its live stream says agents changed', async () => {
  const root = createRoot(document.createElement('div'))
  await act(async () => { root.render(<Menu />) })
  await act(async () => { await vi.advanceTimersByTimeAsync(10) })
  const remote = feeds.get('http://mac/api/connections/abc')
  expect(remote?.changed).toBeTypeOf('function')
  reads.length = 0
  await act(async () => { remote!.changed!(); await vi.advanceTimersByTimeAsync(2_100) })
  expect(reads).toEqual(['http://mac/api/connections/abc/api/header-summary'])
  expect(useConnectedWorkStore.getState().activity.abc?.sessions).toEqual([{ session_id: 'running' }])
  // While its stream is live, the 10 s poll leaves that network alone.
  reads.length = 0
  await act(async () => { await vi.advanceTimersByTimeAsync(10_000) })
  expect(reads).toEqual([])
  await act(async () => { root.unmount() })
  expect(remote?.changed).toBeUndefined()
})

// #6817: the list is first read while the machine's tunnel is still connecting; New agent said so for a minute.
it('shows a machine as online soon after it connects', async () => {
  machine.ssh_state = 'connecting'
  const state = () => useConnectedWorkStore.getState().connections.find(item => item.id === 'box')?.ssh_state
  const root = createRoot(document.createElement('div'))
  await act(async () => { await useConnectedWorkStore.getState().refresh(true); root.render(<Menu />) })
  expect(state()).toBe('connecting')
  machine.ssh_state = 'online'
  await act(async () => { await vi.advanceTimersByTimeAsync(2_100) })
  expect(state()).toBe('online')
  await act(async () => { root.unmount() })
})

// #7242: a project created on a server or SSH machine must appear in the left menu immediately,
// trigger a ?refresh=true inventory fetch, survive a failing follow-up inventory read (e.g. offline
// SSH tunnel), and never be wiped out by an older in-flight refresh.
it('optimistically lists a created remote project, requests ?refresh=true, and survives stale or failing refreshes', async () => {
  await act(async () => { await useConnectedWorkStore.getState().refresh(true) })
  expect(inventoryPaths).toContain('/box/inventory?refresh=true')

  // 1. Follow-up inventory read fails (SSH tunnel offline): newly created project stays in inventory.
  inventoryPaths.length = 0
  inventoryHandler.fn = async () => ({ status: 'unavailable', projects: [] })
  await act(async () => {
    useConnectedWorkStore.getState().upsertProject('box', { id: 'proj-ssh-1', name: 'Alpha Box', kind: 'crew', mode: 'builder', role: 'owner', owned_by_caller: true })
    await Promise.resolve()
  })
  expect(inventoryPaths).toContain('/box/inventory?refresh=true')
  expect(useConnectedWorkStore.getState().inventory.box?.projects.map(p => p.id)).toContain('proj-ssh-1')
  expect(useConnectedWorkStore.getState().inventory.box?.status).toBe('unavailable')

  // 2. An older in-flight refresh that finishes after upsertProject must not wipe out the newer project.
  let resolveStale!: (value: { status: string; projects: Array<{ id: string; name: string; kind: string }> }) => void
  inventoryHandler.fn = path => path.startsWith('/abc/')
    ? new Promise(resolve => { resolveStale = resolve })
    : Promise.resolve({ status: 'connected', projects: [] })
  const refreshPromise = useConnectedWorkStore.getState().refresh(true)
  await act(async () => { await Promise.resolve() })
  inventoryHandler.fn = async () => ({ status: 'connected', projects: [{ id: 'proj-srv-1', name: 'Server One', kind: 'crew' }] })
  await act(async () => {
    useConnectedWorkStore.getState().upsertProject('abc', { id: 'proj-srv-1', name: 'Server One', kind: 'crew', mode: 'builder', role: 'owner', owned_by_caller: true })
    resolveStale({ status: 'connected', projects: [] })
    await refreshPromise
    await Promise.resolve()
  })
  expect(useConnectedWorkStore.getState().inventory.abc?.projects.map(p => p.id)).toContain('proj-srv-1')
})
