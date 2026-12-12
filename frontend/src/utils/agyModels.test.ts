import { describe, expect, it } from 'vitest'
import { agyEffortChoices, agyModelChoices, agyModelId, agyModelName, agyModelParts } from './agyModels'

const listed = [
  { id: 'gemini-4-neon-xhigh', label: 'Gemini 4 Neon (Extra High)' },
  { id: 'gemini-4-neon-high', label: 'Gemini 4 Neon (High)' },
  { id: 'gemini-4-neon-medium', label: 'Gemini 4 Neon (Medium)' },
  { id: 'gemini-4-neon-low', label: 'Gemini 4 Neon (Low)' },
  { id: 'gemini-3.8-flash-high', label: 'gemini-3.8-flash-high' },
  { id: 'gemini-3.8-flash-low', label: 'gemini-3.8-flash-low' },
]

describe('Antigravity models in the composer', () => {
  it('splits the effort out of the model id', () => {
    expect(agyModelParts('gemini-4-neon-high')).toEqual({ base: 'gemini-4-neon', effort: 'high' })
    expect(agyModelParts('gemini-4-neon-xhigh')).toEqual({ base: 'gemini-4-neon', effort: 'xhigh' })
    expect(agyModelParts('gemini-4-neon-minimal')).toEqual({ base: 'gemini-4-neon', effort: 'minimal' })
    expect(agyModelParts('gemini-4-neon-max')).toEqual({ base: 'gemini-4-neon', effort: 'max' })
    expect(agyModelParts('auto')).toEqual({ base: 'auto', effort: '' })
  })
  it('names the model without its effort, also before the list loads', () => {
    expect(agyModelName('gemini-4-neon-high', 'Gemini 4 Neon (High)')).toBe('Gemini 4 Neon')
    expect(agyModelName('gemini-4-neon-xhigh', 'Gemini 4 Neon (XHigh)')).toBe('Gemini 4 Neon')
    expect(agyModelName('gemini-4-neon-minimal', 'Gemini 4 Neon (Minimal)')).toBe('Gemini 4 Neon')
    expect(agyModelName('gemini-4-neon-high')).toBe('Gemini 4 Neon')
    expect(agyModelName('gemini-3.8-flash-low', 'gemini-3.8-flash-low')).toBe('Gemini 3.8 Flash')
  })
  it('lists each model once and its efforts lowest first', () => {
    expect(agyModelChoices(listed)).toEqual([{ id: 'gemini-4-neon', label: 'Gemini 4 Neon' }, { id: 'gemini-3.8-flash', label: 'Gemini 3.8 Flash' }])
    expect(agyEffortChoices(listed, 'gemini-4-neon-high').map(choice => choice.label)).toEqual(['Low', 'Medium', 'High', 'Extra High'])
    expect(agyEffortChoices([], 'gemini-4-neon-xhigh').map(choice => choice.id)).toEqual(['low', 'medium', 'high', 'xhigh'])
  })
  it('keeps the effort when switching model if offered, else High', () => {
    expect(agyModelId(listed, 'gemini-3.8-flash', 'low')).toBe('gemini-3.8-flash-low')
    expect(agyModelId(listed, 'gemini-3.8-flash', 'xhigh')).toBe('gemini-3.8-flash-high')
    expect(agyModelId(listed, 'gemini-4-neon', 'medium')).toBe('gemini-4-neon-medium')
  })
  it('handles Anthropic Claude and Orchestrator slugs offered by Antigravity', () => {
    const withClaude = [
      ...listed,
      { id: 'gemini-pro-orchestrator-neon', label: 'Orchestrator (Neon)' },
      { id: 'claude-opus-5-5-low', label: 'Claude Opus 5.5 (Low)' },
      { id: 'claude-opus-5-5-medium', label: 'Claude Opus 5.5 (Medium)' },
      { id: 'claude-opus-5-5-high', label: 'Claude Opus 5.5 (High)' },
    ]
    expect(agyModelParts('claude-opus-5-5-high')).toEqual({ base: 'claude-opus-5-5', effort: 'high' })
    expect(agyModelName('claude-opus-5-5-high', 'Claude Opus 5.5 (High)')).toBe('Claude Opus 5.5')
    expect(agyEffortChoices(withClaude, 'claude-opus-5-5-high').map(choice => choice.id)).toEqual(['low', 'medium', 'high'])
    expect(agyModelId(withClaude, 'claude-opus-5-5', 'xhigh')).toBe('claude-opus-5-5-high')
    expect(agyModelParts('gemini-pro-orchestrator-neon')).toEqual({ base: 'gemini-pro-orchestrator-neon', effort: '' })
  })
})
