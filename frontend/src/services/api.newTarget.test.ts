// @vitest-environment happy-dom
import { afterEach, expect, it, vi } from 'vitest'
import api, { agentApi } from './api'

afterEach(() => { vi.restoreAllMocks() })

const request = { conversation_key: 'example:chat:12345678', trigger: 'new_target' }
const refusal = {
  isAxiosError: true, config: { connection: 'machine' },
  response: { status: 400, data: { error: 'invalid product conversation request: json: unknown field "trigger"' } },
}

it('opens the same fresh conversation on a machine predating trigger', async () => {
  const post = vi.spyOn(api, 'post').mockRejectedValueOnce(refusal).mockResolvedValueOnce({ data: { conversation_key: request.conversation_key } })
  await agentApi.resolveAgentProfileConversation('work', request)
  expect(post).toHaveBeenCalledTimes(2)
  expect(post.mock.calls[1][0]).toBe(post.mock.calls[0][0])
  expect(JSON.parse(JSON.stringify(post.mock.calls[1][1]))).toEqual({ conversation_key: request.conversation_key })
  expect(post.mock.calls[1][2]?.connection).toBe('machine')
})

it('never retries an uncertain failure or changes the ordinary empty-chat reuse path', async () => {
  const post = vi.spyOn(api, 'post').mockRejectedValueOnce({ ...refusal, response: { status: 502 } }).mockRejectedValueOnce(refusal)
  await expect(agentApi.resolveAgentProfileConversation('work', request)).rejects.toMatchObject({ response: { status: 502 } })
  await expect(agentApi.resolveAgentProfileConversation('work', { ...request, trigger: 'new_agent' })).rejects.toBe(refusal)
  expect(post).toHaveBeenCalledTimes(2)
})
