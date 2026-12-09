import { describe, expect, it } from 'vitest'
import { planFromQuestion, planReplyText, summarizePlan } from './planSummary'
import type { PollingEvent } from '../services/api-types'

describe('summarizePlan', () => {
  it('takes the title, step count and first line from a markdown plan', () => {
    const plan = planFromQuestion('Approve this plan?\n# Add rate limiting\n\nUploads have no limit.\n\n1. Add a limiter.\n2. Wire it in.\n3. Tests.')
    expect(summarizePlan(plan)).toEqual({ title: 'Add rate limiting', steps: 3, peek: 'Uploads have no limit.', body: plan })
  })

  it('counts bullets when there are no numbered steps, and drops a "Plan:" prefix', () => {
    const summary = summarizePlan('Plan: tidy the docs\n- one\n- two')
    expect(summary.title).toBe('tidy the docs')
    expect(summary.steps).toBe(2)
    expect(summary.peek).toBe('one')
  })

  it('handles an empty plan', () => {
    expect(summarizePlan('')).toEqual({ title: 'Plan', steps: 0, peek: '', body: '' })
  })

  it('strips markdown links, backticks and inline bold from the title and peek line', () => {
    const plan = 'Created the implementation plan: [implementation_plan.md](file:///workspace/implementation_plan.md) (`draft`).\n\nSee [docs](https://example.com) and **details**.'
    const summary = summarizePlan(plan)
    expect(summary.title).toBe('Created the implementation plan: implementation_plan.md (draft).')
    expect(summary.peek).toBe('See docs and details.')
  })

  it('extracts tilde-fenced agentworks-plan blocks containing embedded backtick code blocks', () => {
    const reply = [
      'Created the implementation plan. Two decisions to confirm.',
      '',
      '~~~~~agentworks-plan',
      '# Company Skills ACLs',
      '',
      '1. Add store table:',
      '```sql',
      'CREATE TABLE acl (id TEXT);',
      '```',
      '2. Wire routes.',
      '~~~~~',
    ].join('\n')
    const event = {
      id: 'ev-1',
      type: 'unified_completion',
      timestamp: '2026-12-09T09:41:03Z',
      data: { data: { final_result: reply } },
    } as unknown as PollingEvent
    const extracted = planReplyText(event)
    expect(extracted).toContain('# Company Skills ACLs')
    expect(extracted).toContain('CREATE TABLE acl (id TEXT);')
    expect(summarizePlan(extracted)).toMatchObject({ title: 'Company Skills ACLs', steps: 2 })
  })

  it('still extracts backtick-fenced agentworks-plan blocks', () => {
    const reply = 'Summary\n\n```agentworks-plan\n# Small Plan\n1. Step one\n```'
    const event = {
      id: 'ev-2',
      type: 'unified_completion',
      timestamp: '2026-12-09T09:41:03Z',
      data: { data: { final_result: reply } },
    } as unknown as PollingEvent
    expect(planReplyText(event)).toBe('# Small Plan\n1. Step one')
  })
})
