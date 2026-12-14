// @vitest-environment happy-dom
import { expect, it, vi } from 'vitest'

const online = vi.hoisted(() => vi.fn())
vi.mock('./teamApi', () => ({ onlineAgentSideChats: online }))
vi.mock('./sshChatPlaces', () => ({ sshAgentSideChats: async () => [{ conversation_key: 'box:chat:a' }] }))
vi.mock('./onlinePlaces', () => ({ onlinePlaceSideChats: async () => [] }))
const { agentsElsewhere, lastAgentsElsewhere } = await import('./agentsElsewhere')

// Owner, 10 Dec: the left menu dropped a project's online and machine agents when another project was opened.
it('keeps a project’s online and machine agents for the left menu, also when its server can’t be reached', async () => {
  online.mockResolvedValueOnce([{ conversation_key: 'srv:chat:b' }]).mockRejectedValueOnce(new Error('offline'))
  const keys = (rows: { conversation_key: string }[]) => rows.map(row => row.conversation_key)
  expect(keys(await agentsElsewhere('work', 'p'))).toEqual(['srv:chat:b', 'box:chat:a'])
  expect(keys(await agentsElsewhere('work', 'p'))).toEqual(['srv:chat:b', 'box:chat:a'])
  expect(keys(lastAgentsElsewhere('work', 'p'))).toEqual(['srv:chat:b', 'box:chat:a'])
})

it('forgets refused agents without removing independently admitted machine agents', async () => {
  online.mockResolvedValueOnce([{ conversation_key: 'linked' }]).mockRejectedValueOnce({ status: 403 })
  await agentsElsewhere('work', 'other')
  expect((await agentsElsewhere('work', 'other')).map(row => row.conversation_key)).toEqual(['box:chat:a'])
})
