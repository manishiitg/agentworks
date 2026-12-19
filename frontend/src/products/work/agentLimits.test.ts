import { describe, expect, it } from 'vitest'
import { formatAgentLimits, parseAgentLimits } from './agentLimits'

describe('agent limits', () => {
  it('reads the card lines out of the one limits text and writes them back', () => {
    const text = "Can: Draft release notes\nWon't: Change code\nAnswer in German"
    const limits = parseAgentLimits(text)
    expect(limits).toEqual({ can: ['Draft release notes'], cannot: ['Change code'], other: 'Answer in German' })
    expect(formatAgentLimits(limits)).toBe(text)
  })

  it('keeps limits written before the card existed, and drops empty lines', () => {
    expect(parseAgentLimits('Read and draft only')).toEqual({ can: [], cannot: [], other: 'Read and draft only' })
    expect(formatAgentLimits({ can: ['', ' Plan '], cannot: [''], other: '' })).toBe('Can: Plan')
  })
})
