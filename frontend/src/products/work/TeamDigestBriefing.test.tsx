// @vitest-environment happy-dom
import { describe, expect, it } from 'vitest'
import { hasStructuredBriefing } from './TeamDigestBriefing'

// #5703: pins the structured-vs-markdown fallback decision in TeamDigestBriefing
// (all JSON parsing and link sanitization now lives on the backend).
describe('hasStructuredBriefing', () => {
  it('returns true when backend provides attention, highlights, or people', () => {
    expect(hasStructuredBriefing({ highlights: [{ title: 'Shipped fix' }] })).toBe(true)
    expect(hasStructuredBriefing({ needs_attention: [{ text: 'Overlap on version.ts' }] })).toBe(true)
    expect(hasStructuredBriefing({ people: [{ name: 'Alex', items: [{ status: 'done', text: 'Merged PR' }] }] })).toBe(true)
  })

  it('returns false when absent or empty so plain Markdown renders directly', () => {
    expect(hasStructuredBriefing(undefined)).toBe(false)
    expect(hasStructuredBriefing({ decisions_added: 1 })).toBe(false)
  })
})
