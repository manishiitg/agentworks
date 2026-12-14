import { afterEach, expect, it, vi } from 'vitest'
import { agentApi } from '../../services/api'
import type { AgentProfileSideChat } from '../../services/api-types'
import { invalidateChatIdentity } from '../../utils/chatIdentity'
import { clearSideChatListCache, listProjectSideChats, peekProjectSideChats, withCreatedChats } from './sideChatListCache'

const chat = (key: string): AgentProfileSideChat => ({
  can_write: true,
  conversation_key: key,
  name: key,
  pinned: true,
  session_id: `sess-${key}`,
})

afterEach(() => {
  clearSideChatListCache()
  vi.restoreAllMocks()
})

it('deduplicates concurrent and fresh reads and returns isolated copies', async () => {
  let resolveFetch!: (rows: AgentProfileSideChat[]) => void
  const spy = vi.spyOn(agentApi, 'listAgentProfileSideChats').mockImplementation(
    () => new Promise<AgentProfileSideChat[]>(resolve => { resolveFetch = resolve }),
  )

  const first = listProjectSideChats('work', 'proj-1', true)
  const second = listProjectSideChats('work', 'proj-1', true)
  expect(spy).toHaveBeenCalledOnce()

  resolveFetch([chat('main')])
  const [rowsA, rowsB] = await Promise.all([first, second])
  expect(rowsA).toEqual([chat('main')])
  expect(rowsB).toEqual([chat('main')])

  // Mutating one caller's returned array must not corrupt the cached copy.
  rowsA.push(chat('mutated'))
  const cached = await listProjectSideChats('work', 'proj-1', true)
  expect(spy).toHaveBeenCalledOnce()
  expect(cached).toEqual([chat('main')])

  // Force bypasses cache and refreshes it for subsequent callers.
  spy.mockResolvedValueOnce([chat('main'), chat('helper')])
  const forced = await listProjectSideChats('work', 'proj-1', true, true)
  expect(spy).toHaveBeenCalledTimes(2)
  expect(forced).toEqual([chat('main'), chat('helper')])

  const afterForce = await listProjectSideChats('work', 'proj-1', true)
  expect(spy).toHaveBeenCalledTimes(2)
  expect(afterForce).toEqual([chat('main'), chat('helper')])
})

it('isolates cached entries across chat identity changes', async () => {
  const spy = vi.spyOn(agentApi, 'listAgentProfileSideChats')
    .mockResolvedValueOnce([chat('account-a')])
    .mockResolvedValueOnce([chat('account-b')])

  expect(await listProjectSideChats('work', 'proj-1', true)).toEqual([chat('account-a')])
  expect(peekProjectSideChats('work', 'proj-1', true)).toEqual([chat('account-a')])
  invalidateChatIdentity()
  expect(peekProjectSideChats('work', 'proj-1', true)).toBeNull()
  expect(await listProjectSideChats('work', 'proj-1', true)).toEqual([chat('account-b')])
  expect(spy).toHaveBeenCalledTimes(2)
})

it('keeps distinct new chats through a stale sidebar read and honors a confirmed hide', () => {
  const first = { ...chat('a'), name: 'New chat' }
  const second = { ...chat('b'), name: 'New chat' }
  const oldRows = [chat('existing')]
  const confirmed = withCreatedChats([first], [second])
  expect(withCreatedChats(oldRows, confirmed)).toEqual([second, first, ...oldRows])
  const hidden = { ...first, pinned: false }
  expect(withCreatedChats([hidden, ...oldRows], confirmed)).toEqual([second, hidden, ...oldRows])
})

it('does not return a warm agent list after a refused refresh', async () => {
  vi.spyOn(agentApi, 'listAgentProfileSideChats')
    .mockResolvedValueOnce([chat('before')])
    .mockRejectedValueOnce({ response: { status: 403 } })
    .mockResolvedValueOnce([])
  await listProjectSideChats('work', 'proj', true)
  await expect(listProjectSideChats('work', 'proj', true, true)).rejects.toBeTruthy()
  expect(peekProjectSideChats('work', 'proj', true)).toBeNull()
  expect(await listProjectSideChats('work', 'proj', true)).toEqual([])
})

it('rejects superseded reads and their subscribers after a forced refresh refuses access', async () => {
  let finish!: (rows: AgentProfileSideChat[]) => void
  const refused = { response: { status: 403 } }
  vi.spyOn(agentApi, 'listAgentProfileSideChats')
    .mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    .mockRejectedValueOnce(refused)
  const older = listProjectSideChats('work', 'proj', true)
  const shared = listProjectSideChats('work', 'proj', true)
  await expect(listProjectSideChats('work', 'proj', true, true)).rejects.toBe(refused)
  finish([chat('revoked')])
  await expect(older).rejects.toBe(refused)
  await expect(shared).rejects.toBe(refused)
  expect(peekProjectSideChats('work', 'proj', true)).toBeNull()
})
