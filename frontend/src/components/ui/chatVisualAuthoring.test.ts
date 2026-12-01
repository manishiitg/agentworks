import { expect, it } from 'vitest'
import { authorChatVisual } from './chatVisualAuthoring'
import { compileChatVisual } from './chatVisualSpec'

it('authors a sequence that streams into the same visual the finished reply saves', () => {
  const sequence = {
    title: 'Handoff',
    participants: [{ id: 'lead', title: 'Lead' }, { id: 'worker', title: 'Worker' }],
    messages: [
      { from: 'lead', to: 'worker', label: 'Review' },
      { from: 'worker', to: 'lead', label: 'Findings', reply: true },
    ],
  }
  const result = authorChatVisual({ sequence })
  if ('error' in result) throw new Error(result.error)
  const lines = result.markdown.split('\n').slice(1, -1)
  const partial = compileChatVisual(lines.slice(0, -1).join('\n'), true)
  expect(partial?.elements.visual.props.messages).toEqual(sequence.messages.slice(0, 1))
  expect(compileChatVisual(lines.join('\n'))?.elements.visual.props).toEqual(sequence)
})

it('authors a diagram with groups, node cues, and semantic edges, and rejects unknown group IDs', () => {
  const diagram = {
    title: 'Request flow',
    direction: 'vertical' as const,
    groups: [{ id: 'srv', title: 'Server' }],
    nodes: [
      { id: 'in', title: 'Handler', group: 'srv', badge: 'API', code: 'server.go:10' },
      { id: 'out', title: 'Error', group: 'srv' },
    ],
    edges: [{ from: 'in', to: 'out', label: 'invalid', style: 'error' as const }],
  }
  const result = authorChatVisual({ diagram })
  if ('error' in result) throw new Error(result.error)
  const lines = result.markdown.split('\n').slice(1, -1)
  // Groups must be emitted before nodes so streaming never sees an undeclared group reference.
  expect(lines.findIndex(line => line.includes('/props/groups/-'))).toBeLessThan(lines.findIndex(line => line.includes('/props/nodes/-')))
  expect(compileChatVisual(lines.join('\n'))?.elements.visual.props).toEqual(diagram)

  const bad = authorChatVisual({
    diagram: { title: 'Bad group', nodes: [{ id: 'a', title: 'A', group: 'missing' }], edges: [] },
  })
  expect('error' in bad && bad.error).toContain('Use an ID from groups')
})

it('authors compare and schema widgets and validates schema relation entity IDs', () => {
  const compare = {
    title: 'Before vs After caching',
    columns: [
      { id: 'before', title: 'Before', badge: 'Current', items: [{ label: 'Latency', value: '240ms per request', tone: 'negative' as const }] },
      { id: 'after', title: 'After', badge: 'Proposed', emphasis: true, items: [{ label: 'Latency', value: '12ms from cache', code: 'cache.Get(key)', tone: 'positive' as const }] },
    ],
  }
  const compareResult = authorChatVisual({ compare })
  if ('error' in compareResult) throw new Error(compareResult.error)
  const compareLines = compareResult.markdown.split('\n').slice(1, -1)
  expect(compileChatVisual(compareLines.join('\n'))?.elements.visual.props).toEqual(compare)

  const schema = {
    title: 'Chat persistence model',
    direction: 'horizontal' as const,
    entities: [
      { id: 'users', title: 'users', badge: 'Table', fields: [{ name: 'id', type: 'uuid', key: 'pk' as const }] },
      { id: 'sessions', title: 'sessions', badge: 'Table', fields: [{ name: 'id', type: 'uuid', key: 'pk' as const }, { name: 'user_id', type: 'uuid', key: 'fk' as const }] },
    ],
    relations: [{ from: 'users', to: 'sessions', cardinality: '1:N' as const, label: 'owns' }],
  }
  const schemaResult = authorChatVisual({ schema })
  if ('error' in schemaResult) throw new Error(schemaResult.error)
  const schemaLines = schemaResult.markdown.split('\n').slice(1, -1)
  expect(schemaLines.findIndex(line => line.includes('/props/entities/-'))).toBeLessThan(schemaLines.findIndex(line => line.includes('/props/relations/-')))
  expect(compileChatVisual(schemaLines.join('\n'))?.elements.visual.props).toEqual(schema)

  const badSchema = authorChatVisual({
    schema: { title: 'Bad relation', entities: [{ id: 'a', title: 'A', fields: [{ name: 'id', type: 'uuid' }] }], relations: [{ from: 'a', to: 'missing' }] },
  })
  expect('error' in badSchema && badSchema.error).toContain('Use an ID from entities')
})
