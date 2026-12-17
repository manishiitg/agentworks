// @vitest-environment happy-dom
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { fetchChatContextShared, resetChatContextEventPerfStatsForTest } from './useChatContextView'
import { agentApi } from '../../services/api'
import type { ChatContextView } from '../../services/api-types'
import { useChatStore } from '../../stores/useChatStore'
import { invalidateChatIdentity } from '../../utils/chatIdentity'

const refusal = (status: number, reason?: string) => Object.assign(new Error('refused'), { response: { status, data: { error: 'no', reason } } })
const ask = (reasonKey: string) => fetchChatContextShared('chat', true, reasonKey).then(() => 'read', () => 'refused')

beforeEach(() => {
  vi.useFakeTimers()
  resetChatContextEventPerfStatsForTest()
  useChatStore.setState({ chatTabs: {}, tabEvents: {} })
})
afterEach(() => { vi.useRealTimers(); vi.restoreAllMocks(); resetChatContextEventPerfStatsForTest() })

it("asks once for a teammate's chat, whatever happens in it, until the sign-in changes", async () => {
  const read = vi.spyOn(agentApi, 'getChatContext').mockRejectedValue(refusal(404, 'not_owner'))
  for (const reason of ['', 'poll:1', 'rev:e1', 'rev:e2', 'account_limits:1']) {
    expect(await ask(reason)).toBe('refused')
    vi.advanceTimersByTime(120_000)
  }
  expect(read).toHaveBeenCalledTimes(1)
  invalidateChatIdentity()
  await ask('')
  expect(read).toHaveBeenCalledTimes(2)
})

it('asks again for a chat not saved yet when a turn reports usage, else once a minute', async () => {
  const view = { session_id: 'chat', used_tokens: 5 } as ChatContextView
  const read = vi.spyOn(agentApi, 'getChatContext').mockRejectedValue(refusal(404, 'not_in_chat_list'))
  await ask('')
  await ask('poll:1')
  expect(read).toHaveBeenCalledTimes(1)
  vi.advanceTimersByTime(61_000)
  await ask('poll:2')
  expect(read).toHaveBeenCalledTimes(2)
  read.mockResolvedValue(view)
  expect(await ask('rev:e1')).toBe('read')
  expect(await ask('poll:3')).toBe('read')
  expect(read).toHaveBeenCalledTimes(4)
})

it('keeps asking after a failure that is not a refusal', async () => {
  const read = vi.spyOn(agentApi, 'getChatContext').mockRejectedValue(refusal(500, 'chat_list_unreadable'))
  await ask('')
  await ask('poll:1')
  expect(read).toHaveBeenCalledTimes(2)
})
