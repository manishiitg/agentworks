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
})
