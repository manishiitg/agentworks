import { describe, expect, it } from 'vitest'
import { parseTeamCatchUpBlock, teamCatchUpMarkdown } from './TeamCatchUpBlock'

// #5204: the writer's reply reaches the card with a forwarded-from header line before the JSON block.
describe('parseTeamCatchUpBlock', () => {
  it('reads the block after a header and drops items without text', () => {
    const reply = "Auto-forwarded from Agent's chat (not a reply)\n\n```team-catchup\n" + JSON.stringify({
      needs_you: [],
      people: [{ name: 'Maya', items: [
        { kind: 'done', text: 'Merged nav polish', source: { label: 'PR #509', url: 'https://example.com/pr/509' } },
        { kind: 'in progress', text: 'Search filters', source: { label: '10:12 turn' } },
        { kind: 'done', text: '' },
      ] }],
      quiet: ['Alex'],
    }) + '\n```'
    const brief = parseTeamCatchUpBlock(reply)!
    expect(brief.people[0].items.map(i => i.kind)).toEqual(['done', 'in_progress'])
    expect(teamCatchUpMarkdown(brief)).toContain('[PR #509](https://example.com/pr/509)')
  })

  it('returns null for Markdown or broken JSON so the card shows the reply as written', () => {
    expect(parseTeamCatchUpBlock('## Maya\n- **Done:** Merged nav polish')).toBeNull()
    expect(parseTeamCatchUpBlock('```team-catchup\n{"people": [\n```')).toBeNull()
  })
})
