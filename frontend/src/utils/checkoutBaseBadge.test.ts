import { describe, expect, it } from 'vitest'
import type { ChatCheckout } from './chatChangedPaths'
import { checkoutBaseBadge, fetchedAgo } from './checkoutBaseBadge'

const now = 1_800_000_000
const checkout = (base_state?: ChatCheckout['base_state']): ChatCheckout => ({
  root: 'billing-api-wt', name: 'billing-api', branch: 'fix-tax', not_committed: 0, unpushed: 0, sync: 'up to date', files: [], files_count: 0, changed: [], base_state,
})

describe('checkoutBaseBadge', () => {
  it('shows nothing when current or unknown', () => {
    expect(checkoutBaseBadge(checkout(), now)).toBeNull()
    expect(checkoutBaseBadge(checkout({ base: 'origin/main', behind: 0, ahead: 3, fetched_at: now - 60 }), now)).toBeNull()
  })

  it('says how far behind and asks for a rebase', () => {
    const badge = checkoutBaseBadge(checkout({ base: 'origin/main', behind: 4, ahead: 2, fetched_at: now - 12 * 60 }), now)!
    expect(badge.tone).toBe('behind')
    expect(badge.label).toBe('4 behind main')
    expect(badge.fetched).toBe('fetched 12 min ago')
    expect(badge.stale).toBe(false)
    expect(badge.ask).toBe('In billing-api-wt, bring main into fix-tax: fetch, then rebase onto origin/main. Fix any conflicts, then tell me what changed.')
  })

  it('names the clashing files', () => {
    const badge = checkoutBaseBadge(checkout({ base: 'origin/main', behind: 2, ahead: 1, conflict: 'would_conflict', conflict_files: ['tax/round.go'], fetched_at: now - 3 * 86400 }), now)!
    expect(badge.tone).toBe('conflict')
    expect(badge.label).toBe('conflicts with main')
    expect(badge.files).toEqual(['tax/round.go'])
    expect(badge.stale).toBe(true)
    expect(badge.ask).toContain('clashes with main in: tax/round.go')
  })

  it('flags a rebase left half done', () => {
    const badge = checkoutBaseBadge(checkout({ base: 'origin/main', behind: 0, ahead: 0, conflict: 'rebase', conflict_files: ['a.go', 'b.go'] }), now)!
    expect(badge.label).toBe('rebase half done')
    expect(badge.detail).toContain('2 files still have conflicts')
    expect(badge.askLabel).toBe('Ask the agent to finish it')
    expect(badge.fetched).toBe('never fetched')
  })
})

describe('fetchedAgo', () => {
  it('rounds to minutes, hours and days', () => {
    expect(fetchedAgo(now - 30, now)).toBe('fetched just now')
    expect(fetchedAgo(now - 5 * 3600, now)).toBe('fetched 5 h ago')
    expect(fetchedAgo(now - 5 * 86400, now)).toBe('fetched 5 days ago')
  })
})
