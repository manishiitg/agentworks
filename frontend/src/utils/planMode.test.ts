import { describe, expect, it } from 'vitest'
import { answersPlanCard, approvesPlan, isPlanToggleKey, planNeedsStartButton, rejectsPlan } from './planMode'

const key = (k: string, mods: Partial<{ shiftKey: boolean; ctrlKey: boolean; metaKey: boolean; altKey: boolean; isComposing: boolean }> = {}) =>
  ({ key: k, shiftKey: false, ctrlKey: false, metaKey: false, altKey: false, ...mods })

describe('Plan switch (#3699)', () => {
  it('toggles on Shift+Tab only', () => {
    expect(isPlanToggleKey(key('Tab', { shiftKey: true }))).toBe(true)
    expect(isPlanToggleKey(key('Tab'))).toBe(false)
    expect(isPlanToggleKey(key('Tab', { shiftKey: true, metaKey: true }))).toBe(false)
    expect(isPlanToggleKey(key('Tab', { shiftKey: true, isComposing: true }))).toBe(false)
    expect(isPlanToggleKey(key('Enter', { shiftKey: true }))).toBe(false)
  })
  it('offers Start for Codex and Cursor, and for Claude when its plan card never came', () => {
    expect(planNeedsStartButton('codex-cli')).toBe(true)
    expect(planNeedsStartButton('cursor-cli')).toBe(true)
    expect(planNeedsStartButton('agy-cli')).toBe(true)
    expect(planNeedsStartButton('claude-code')).toBe(true)
    expect(planNeedsStartButton(undefined)).toBe(false)
  })
  // #5573: Reject cancels the plan and leaves Plan, like Approve; typed changes (no label) keep planning.
  it('Approve and Reject on the Claude plan card turn Plan off; typed changes keep it', () => {
    expect(approvesPlan([{ id: 'plan', selectedLabels: ['Approve'] }])).toBe(true)
    expect(approvesPlan([{ id: 'plan', selectedLabels: ['Reject'] }])).toBe(false)
    expect(approvesPlan([{ id: '0', selectedLabels: ['Approve'] }])).toBe(false)
    expect(rejectsPlan([{ id: 'plan', selectedLabels: ['Reject'] }])).toBe(true)
    expect(rejectsPlan([{ id: 'plan', selectedLabels: [] }])).toBe(false)
  })

  it('treats any answer to the plan card as the card having come', () => {
    expect(answersPlanCard([{ id: 'plan' }])).toBe(true)
    expect(answersPlanCard([{ id: '0' }])).toBe(false)
  })
})
