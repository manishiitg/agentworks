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
