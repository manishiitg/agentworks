// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'

const f = vi.hoisted(() => ({ read: vi.fn(), moveUnder: vi.fn() }))
vi.mock('../../services/api', () => ({
  agentApi: { agentGroups: f.read, editAgentGroups: vi.fn(), moveAgentGroupUnder: f.moveUnder },
}))
vi.mock('../../services/liveFeed', () => ({ liveFeed: { subscribe: () => () => {} } }))

import { useAgentGroups, useAgentGroupsStore } from './agentGroups'

// Real bug (28 Nov): an agent made beside its maker joined the maker's group on the server, but the menu kept its
// old groups until the window regained focus, so the new agent showed at the top of the menu.
it('reads the groups again when an agent joins the list', async () => {
  f.read.mockResolvedValueOnce({ a: 'cli' }).mockResolvedValueOnce({ a: 'cli', b: 'cli' })
  let seen: Record<string, string> = {}
  const Probe = ({ roster }: { roster: string }) => { seen = useAgentGroups('crew', roster); return null }
  const root = createRoot(document.createElement('div'))
  await act(async () => { root.render(<Probe roster="a" />) })
  expect(seen).toEqual({ a: 'cli' })
  await act(async () => { root.render(<Probe roster="a b" />) })
  expect(seen).toEqual({ a: 'cli', b: 'cli' })
  expect(f.read).toHaveBeenCalledTimes(2)
  act(() => root.unmount())
})

it('updates saved groups and notifies the project to refresh tabs on moveGroupUnder (#5784)', async () => {
  f.moveUnder.mockResolvedValueOnce({ groups: { skipped: 'Workflows' }, moved: ['a', 'b'], skipped: [{ key: 'skipped', reason: 'Main stays top-level' }] })
  const refresh = vi.fn()
  window.addEventListener('crew-agents-refresh', refresh)
  try {
    const res = await useAgentGroupsStore.getState().moveGroupUnder('crew', 'Workflows', 'cfo', true)
    expect(f.moveUnder).toHaveBeenCalledWith('crew', 'Workflows', 'cfo', true)
    expect(res.moved).toEqual(['a', 'b'])
    expect(useAgentGroupsStore.getState().byProject.crew).toEqual({ skipped: 'Workflows' })
    expect(refresh).toHaveBeenCalledOnce()
    expect((refresh.mock.calls[0][0] as CustomEvent).detail).toEqual({ projectId: 'crew' })
  } finally {
    window.removeEventListener('crew-agents-refresh', refresh)
  }
})
