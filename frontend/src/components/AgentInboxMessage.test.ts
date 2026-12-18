import { expect, it } from 'vitest'
import { agentInboxMessage, agentInboxPreview } from './AgentInboxMessage'

it('PLAT-746 presents admitted Mac messages without requiring network-only fields', () => {
  expect(agentInboxMessage({ source: 'agent_message', sender_label: 'Reviewer', display_content: 'Actual reply', shared_message_id: 'reply' })?.body).toBe('Actual reply')
  expect(agentInboxMessage({ source: 'owner_app', sender_label: 'Reviewer', display_content: '[Agent message from Reviewer]' })).toBeNull()
  expect(agentInboxMessage({ source: 'agent_message', sender_label: 'Reviewer' })).toBeNull()
})

it('PLAT-746 shows an agent message as a short plain preview until opened', () => {
  expect(agentInboxPreview('\n## Done: PR merged\n\nMore detail')).toBe('Done: PR merged More detail')
  expect(agentInboxPreview('x'.repeat(400))).toHaveLength(281)
})

it('#8880 takes the sender origin only from the server stamp', () => {
  const base = { source: 'agent_message', sender_label: 'Watcher: Staging alerts', display_content: 'Queue depth high' }
  expect(agentInboxMessage({ ...base, sender_origin: 'watcher', watcher_app: 'slack' })).toMatchObject({ origin: 'watcher', watcherApp: 'slack' })
  // An unstamped row is never guessed from its "Watcher:" label, and an unknown app gets no brand icon.
  expect(agentInboxMessage(base)).toMatchObject({ origin: 'agent', watcherApp: '' })
  expect(agentInboxMessage({ ...base, sender_origin: 'watcher', watcher_app: 'example' })?.watcherApp).toBe('')
})
