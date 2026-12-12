import { describe, expect, it } from 'vitest'
import { agentContextRefs, referenceKind, referenceTag, workflowContextPaths, workflowContextRefs } from './referenceTags'
import { getComposerTrigger } from './composerReferences'

// Protects #7215 PR 4: #person:<owner> teammate tags format cleanly, serialize through agentContextRefs
// (never workflowContextRefs), and do not re-trigger the # picker once inserted.
describe('#person teammate references', () => {
  it('formats, serializes with stable owner user_id target, and avoids re-triggering the # picker', () => {
    const person = { presetId: 'person:u-riya-1', label: 'Riya', workspacePath: '', target: 'person:u-riya-1' }
    const agent = { presetId: 'agent:agent:riya/backend', label: 'Backend', workspacePath: '', target: 'agent:riya/backend' }
    const crew = { presetId: 'crew:proj-1', label: 'Alpha', workspacePath: 'Crew/proj-1' }

    expect(referenceKind(person)).toBe('person')
    expect(referenceTag(person)).toBe('#person:Riya')
    expect(agentContextRefs([person, agent, crew])).toEqual([
      { target: 'person:u-riya-1', label: 'Riya' },
      { target: 'agent:riya/backend', label: 'Backend' },
    ])
    expect(workflowContextRefs([person, agent, crew])).toEqual([
      { path: 'Crew/proj-1', label: 'Alpha', kind: 'crew' },
    ])
    expect(workflowContextPaths([person, agent, crew])).toEqual(['Crew/proj-1'])
    expect(getComposerTrigger('Ask #person:Riya', 'Ask #person:Riya'.length)).toBeNull()
    expect(getComposerTrigger('Ask #Riya', 'Ask #Riya'.length)).toMatchObject({ kind: '#', query: 'Riya' })
  })
})
