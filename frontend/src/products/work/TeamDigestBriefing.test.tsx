// @vitest-environment happy-dom
import { describe, expect, it } from 'vitest'
import { parseTeamDigestBriefing } from './TeamDigestBriefing'

// #5700: pins the Team digest markdown parser used by the structured Briefing view
// so standard digests split cleanly into Needs attention, Highlights, per-person status counts,
// and custom non-standard digests gracefully fall back to raw markdown.
describe('parseTeamDigestBriefing', () => {
  it('parses Needs attention, Highlights, person sections with status counts, links, and Added today', () => {
    const md = `# Team summary · 2026-12-04

## Needs attention
- \`frontend/src/version.ts\` changed on two branches — resolve overlap. (overlap)
- PR #473 merged while CI pending. [PR #473](https://github.com/example/repo/pull/473)

## Highlights
- PR reviewer fixed end to end: resolved \`GetDocument\` regression and verified webhook reviews. [#551](https://github.com/example/repo/issues/551), [PR #552](https://github.com/example/repo/pull/552)
- Webhooks moving to live chats instead of hidden sessions. (Ops agent)

## Alex K.
- **Done:** Shipped \`GetDocument\` regression fix. [PR #552](https://github.com/example/repo/pull/552) (Release agent)
- **In progress:** Run-pill UI for webhook receipts.
- **Blocked:** \`frontend/src/version.ts\` branch overlap. (overlap)

## Added today
- **1 decision** to team/DECISIONS.md
- **3 facts** to team/KNOWLEDGE.md
`
    const parsed = parseTeamDigestBriefing(md)
    expect(parsed.structured).toBe(true)
    expect(parsed.title).toBe('Team summary · 2026-12-04')
    expect(parsed.needsAttention).toHaveLength(2)
    expect(parsed.needsAttention[0].badge).toBe('Overlap')
    expect(parsed.needsAttention[1].badge).toBe('CI / Deploy')
    expect(parsed.needsAttention[1].links).toEqual([{ label: 'PR #473', url: 'https://github.com/example/repo/pull/473' }])

    expect(parsed.highlights).toHaveLength(2)
    expect(parsed.highlights[0].title).toBe('PR reviewer fixed end to end')
    expect(parsed.highlights[0].detail).toContain('GetDocument')
    expect(parsed.highlights[0].links).toHaveLength(2)
    expect(parsed.highlights[1].agentTag).toBe('Ops agent')

    expect(parsed.people).toHaveLength(1)
    expect(parsed.people[0].name).toBe('Alex K.')
    expect(parsed.people[0].doneCount).toBe(1)
    expect(parsed.people[0].inProgressCount).toBe(1)
    expect(parsed.people[0].blockedCount).toBe(1)
    expect(parsed.people[0].items[0].agentTag).toBe('Release agent')

    expect(parsed.decisionsAdded).toBe(1)
    expect(parsed.factsAdded).toBe(3)
  })

  it('marks custom non-standard prose digests as unstructured so raw markdown renders cleanly', () => {
    const parsed = parseTeamDigestBriefing('Just a plain custom paragraph with no standard headings.')
    expect(parsed.structured).toBe(false)
  })

  it('ignores unsafe non-http link schemes', () => {
    const parsed = parseTeamDigestBriefing('## Highlights\n- Safe title: check [bad](javascript:alert(1)) now.')
    expect(parsed.highlights[0].links).toEqual([])
  })
})
