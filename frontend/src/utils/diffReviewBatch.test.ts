import { describe, expect, it } from 'vitest'
import {
  diffLinesInRange,
  formatDiffLinesQuestion,
  formatDiffLineRangeLabel,
  formatDiffReviewBatchMessage,
  type DiffReviewComment,
} from './diffReviewBatch'

const makeComment = (overrides: Partial<DiffReviewComment> = {}): DiffReviewComment => ({
  id: 'c1',
  filePath: 'src/api/checkout.ts',
  scopeLabel: 'not committed yet',
  side: 'after',
  startLine: 22,
  endLine: 22,
  snippet: '  headers: { "Content-Type": "application/json" },',
  body: 'Send an Idempotency-Key header on POST retries.',
  createdAt: 1,
  ...overrides,
})

describe('diffReviewBatch formatting', () => {
  it('formats single, range, and before-side line labels', () => {
    expect(formatDiffLineRangeLabel({ side: 'after', startLine: 22, endLine: 22 })).toBe('L22')
    expect(formatDiffLineRangeLabel({ side: 'after', startLine: 27, endLine: 25 })).toBe('L25–L27')
    expect(formatDiffLineRangeLabel({ side: 'before', startLine: 10, endLine: 12 })).toBe('before L10–L12')
  })

  it('batches multi-file comments with optional overall note and quoted snippets', () => {
    const message = formatDiffReviewBatchMessage(
      [
        makeComment(),
        makeComment({
          id: 'c2',
          filePath: 'src/api/checkout.ts',
          side: 'after',
          startLine: 25,
          endLine: 27,
          snippet: 'if (res.status < 500) throw new Error(`HTTP ${res.status}`)',
          body: 'Do not retry 4xx errors.',
        }),
        makeComment({
          id: 'c3',
          filePath: 'src/hooks/useCart.ts',
          side: 'before',
          startLine: 40,
          endLine: 40,
          snippet: '',
          body: 'Keep the previous guard.',
        }),
      ],
      'Keep changes minimal.',
    )

    expect(message).toContain('Please address these 3 review comments (not committed yet):')
    expect(message).toContain('Overall note: Keep changes minimal.')
    expect(message).toContain('1. `src/api/checkout.ts:22`\n   > `headers: { "Content-Type": "application/json" },`\n   Send an Idempotency-Key header on POST retries.')
    expect(message).toContain("2. `src/api/checkout.ts:25-27`\n   > `if (res.status < 500) throw new Error('HTTP ${res.status}')`\n   Do not retry 4xx errors.")
    expect(message).toContain('3. `src/hooks/useCart.ts:40` (before)\n   Keep the previous guard.')
  })

  it('annotates per-item scope when comments span multiple review scopes and preserves server context', () => {
    const message = formatDiffReviewBatchMessage(
      [
        makeComment({ id: 'a', scopeLabel: 'not committed yet' }),
        makeComment({ id: 'b', scopeLabel: 'changes in this chat', filePath: 'src/app.ts', startLine: 4, endLine: 4 }),
      ],
      '',
      { b: 'In src/app.ts, after line 4 of the saved file comparison:\nconst x = 1' },
    )

    expect(message).toContain('Please address these 2 review comments:\n\n1. `src/api/checkout.ts:22` · not committed yet')
    expect(message).toContain('2. In src/app.ts, after line 4 of the saved file comparison:\n   const x = 1\n   Send an Idempotency-Key header on POST retries.')
  })
})

describe('diffLinesInRange', () => {
  const diff = [
    'diff --git a/src/orders.ts b/src/orders.ts',
    '--- a/src/orders.ts',
    '+++ b/src/orders.ts',
    '@@ -12,4 +12,6 @@ export function createOrder()',
    ' const a = 1',
    '-const total = sum(items)',
    '+const total = sum(items, qty)',
    '+if (total > MAX) {',
    '+  throw new Error()',
    ' }',
  ].join('\n')

  it('returns the new code between two lines, skipping removed lines', () => {
    expect(diffLinesInRange(diff, 'after', 13, 15)).toEqual(['const total = sum(items, qty)', 'if (total > MAX) {', '  throw new Error()'])
  })

  it('returns the old code for the before side, in either order', () => {
    expect(diffLinesInRange(diff, 'before', 13, 12)).toEqual(['const a = 1', 'const total = sum(items)'])
  })
})

describe('formatDiffLinesQuestion', () => {
  it('names the lines, quotes the code and keeps the typed question', () => {
    const text = formatDiffLinesQuestion({ filePath: 'src/orders.ts', side: 'after', startLine: 15, endLine: 13 }, ['a', 'b'], ' why? ')
    expect(text).toBe('About `src/orders.ts:13-15`:\n```\na\nb\n```\n\nwhy?')
  })

  it('marks old lines and leaves room to type when nothing was asked yet', () => {
    const text = formatDiffLinesQuestion({ filePath: 'x.go', side: 'before', startLine: 4, endLine: 4 }, [])
    expect(text).toBe('About `x.go:4 (before this change)`:\n\n')
  })
})
