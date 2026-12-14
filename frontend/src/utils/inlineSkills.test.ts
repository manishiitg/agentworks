import { expect, it } from 'vitest'
import { skillArguments, skillDraft, slashSkills, slashToken, needsShortcutCatalog } from './inlineSkills'
import { skillMessageLabel } from './chatMessageContent'

const skills = Array.from({ length: 42 }, (_, i) => ({
  id: 'plugin:' + i, name: 'review-' + i, provider: 'local',
  description: 'Not a search term', source: i < 27 ? 'Plugin · A' : 'Plugin · B',
}))

it('browses all commands by source and never caps search at eight', () => {
  const menu = slashSkills([...skills].reverse(), '')
  expect(menu.map(s => s.source)).toEqual(skills.map(s => s.source))
  expect(slashSkills(skills, 'REVIEW')).toHaveLength(42)
  expect(slashSkills(skills, 'search')).toHaveLength(0)
  expect(slashSkills([{ ...skills[0], name: 'example:check' }], 'check')).toHaveLength(1)
})

it('sends arguments separately and displays the command once', () => {
  for (const args of ['', 'check this', 'first\nsecond']) {
    const draft = skillDraft(skills[0], args)
    expect(draft.inputText).toBe('/review-0 ' + args)
    expect(draft.requestedSkillId).toBe(skills[0].id)
    const body = skillArguments(draft.inputText, draft.inlineSkillName)
    expect(body).toBe(args)
    expect(skillMessageLabel(body!, draft.requestedSkillId, draft.inlineSkillName)).toBe(draft.inputText.trimEnd())
  }
})

it('drops the old binding on token edits and replaces rather than stacking commands', () => {
  for (const text of ['', '/review-01', 'text /review-0', '/other']) {
    expect(skillArguments(text, 'review-0')).toBeUndefined()
  }
  expect(skillArguments('/review-0', 'review-0')).toBe('')
  expect(skillDraft(skills[1], '/review-0 topic', 'review-0')).toEqual({
    inputText: '/review-1 topic', inlineSkillName: 'review-1', requestedSkillId: 'plugin:1',
  })
})

it('finds the original shortcut even when the plugin has a collision alias', () => {
  const aliased = { ...skills[0], name: 'p-12345678-check', shortcut: 'check' }
  expect(slashSkills([aliased], 'check')).toEqual([aliased])
})

it('matches the submitted slash command even with leading whitespace', () => {
  for (const input of ['  /review topic', '\n/  review topic']) {
    expect(slashToken(input)).toBe('review')
    expect(skillArguments(input, 'review')).toBe('topic')
  }
  expect(needsShortcutCatalog('compact', 'builtin')).toBe(false)
  expect(needsShortcutCatalog('review', 'builtin')).toBe(true)
  expect(needsShortcutCatalog('check', undefined)).toBe(true)
})
