import { describe, expect, it } from 'vitest'
import { mergeAgentActivity } from './CrewAgentActivity'

// #6485: a tool's end record replaces its running line where it first appeared, so the live list does not repeat tools.
describe('mergeAgentActivity', () => {
  it('replaces a running tool with its result and appends the rest', () => {
    const start = { at: '2026-12-09T10:31:03Z', kind: 'tool' as const, id: 'c1', tool: 'shell', text: 'grep -c ERROR', status: 'running' as const }
    const said = { at: '2026-12-09T10:31:04Z', kind: 'said' as const, text: 'Checking' }
    const end = { ...start, status: 'completed' as const, result: '12' }
    expect(mergeAgentActivity([start, said], [end])).toEqual([end, said])
  })
})
