import { describe, expect, it } from 'vitest'
import { billedPerUseUSD, cacheHitPercent, inputBreakdown, planEquivalentUSD, tokenSummary } from './costTokens'
import type { CostAggregate } from '../services/api-types'

// Regression (#4905): tokenSummary used to subtract only cache_read_tokens while KPI cards
// subtracted cache_read_tokens + cache_write_tokens, showing 320M vs 276M for the same user.
describe('costTokens accounting consistency', () => {
  const sample: CostAggregate = {
    input_tokens: 2_420_000_000,
    prompt_tokens: 2_420_000_000,
    completion_tokens: 11_500_000,
    reasoning_tokens: 0,
    cache_read_tokens: 2_100_000_000,
    cache_write_tokens: 44_000_000,
    total_cost_usd: 414.46,
    call_count: 100,
    llm_generation_duration_ms: 0,
    provider_actual_cost_usd: 10.25,
    token_estimate_cost_usd: 2.0,
    subscription_shadow_cost_usd: 402.21,
  }

  it('agrees on fresh input between tokenSummary and inputBreakdown when cache writes are present', () => {
    const breakdown = inputBreakdown(sample)
    expect(breakdown.fresh).toBe(276_000_000)
    expect(breakdown.writes).toBe(44_000_000)
    expect(tokenSummary(sample)).toContain('276M fresh input')
    expect(tokenSummary(sample)).toContain('44M cache write')
  })

  it('splits API billed vs subscription plan equivalent and computes cache reuse', () => {
    expect(billedPerUseUSD(sample)).toBeCloseTo(12.25)
    expect(planEquivalentUSD(sample)).toBeCloseTo(402.21)
    expect(cacheHitPercent(sample)).toBeCloseTo((2_100_000_000 / 2_420_000_000) * 100, 3)
  })
})
