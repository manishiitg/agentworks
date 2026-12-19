// @vitest-environment happy-dom
import { afterEach, expect, it, vi } from 'vitest'
import api, { agentApi } from './api'

afterEach(() => { vi.restoreAllMocks() })

it('never stops the chat on screen when the project has no chat of its own', async () => {
  const post = vi.spyOn(api, 'post').mockResolvedValue({ data: {} })
  await agentApi.stopSession('', true)
  await agentApi.cancelCurrentTurn('')
  expect(post).not.toHaveBeenCalled()
  await agentApi.stopSession('session-1', true)
  expect(post.mock.calls[0][2]?.headers).toEqual({ 'X-Session-ID': 'session-1' })
})
