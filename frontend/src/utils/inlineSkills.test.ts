import { expect, it } from 'vitest'
import { skillSendBlock, skillSuggestions, typedSkillDraft, skillShortcutRow, skillArguments, skillDraft, slashSkills, slashToken, needsShortcutCatalog } from './inlineSkills'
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

it('binds either prefix to the same skill and strips only its leading token', () => {
  for (const prefix of ['/', '$'] as const) {
    const draft = skillDraft(skills[0], 'first\nsecond $HOME', undefined, prefix)
    expect(draft.inputText).toBe(prefix + 'review-0 first\nsecond $HOME')
    expect(draft.requestedSkillId).toBe(skills[0].id)
    expect(slashToken(draft.inputText)).toBe('review-0')
    expect(skillArguments(draft.inputText, 'review-0')).toBe('first\nsecond $HOME')
    expect(skillArguments(prefix + 'review-01', 'review-0')).toBeUndefined()
  }
  expect(skillDraft(skills[1], '$review-0 topic', 'review-0', '$').inputText).toBe('$review-1 topic')
})

it('does not interpret money, shell syntax or paths as dollar shortcuts', () => {
  for (const input of ['$50', '$PATH', '$MY_VAR', '${HOME}', '$home/path', '$(pwd)', '$ ask', 'echo $home']) {
    expect(slashToken(input)).toBeUndefined()
  }
  expect(slashToken('$example:check text')).toBe('example:check')
})

it('never dispatches a saved built-in command through the skills-only prefix', () => {
  const choices = [skills[0], skills[1], { ...skills[0], id: 'agentworks.review' }]
  const row = { choices, selected: 'agentworks.review', saved: true }
  expect(skillShortcutRow(row, 'review', '/')).toBe(row)
  expect(skillShortcutRow(row, 'review', '$')).toEqual({ choices: choices.slice(0, 2), saved: true, selected: row.selected })
  const saved = { ...row, selected: skills[1].id }
  expect(skillShortcutRow(saved, 'review', '$')?.selected).toBe(skills[1].id)
  expect(skillShortcutRow({ ...row, selected: undefined }, 'review', '$')?.saved).toBe(true)
})

it('binds typed shortcuts without inserting a space before the rest of a longer name', () => {
  for (const prefix of ['/', '$']) {
    const inputText = '  ' + prefix + 'review'
    const bound = typedSkillDraft(inputText, 'review', 'plugin:1')
    expect(bound).toEqual({ inputText, inlineSkillName: 'review', requestedSkillId: 'plugin:1' })
    expect(skillArguments(bound.inputText + '-code', 'review')).toBeUndefined()
    expect(slashToken(bound.inputText + '-code')).toBe('review-code')
  }
})

it('hides only slash suggestions and groups dollar suggestions by plugin or source', () => {
  const local = { ...skills[0], id: 'native:one', source: 'Workspace' }
  const plugin = { ...skills[1], group: { id: 'a', name: 'Review' } }
  for (const show of [false, true]) {
    const entries = [local, plugin]
    expect(skillSuggestions(entries, '', '/', show)?.length ?? 0).toBe(show ? 2 : 0)
    expect(skillSuggestions(entries, '', '$', show)?.map(skill => skill.group?.name)).toEqual(['Review', 'Workspace'])
  }
})

it('keeps skill-only drafts on Enter but allows an explicit Send', () => {
  for (const draft of ['/brainstorming ', '$brainstorming ']) {
    const args = skillArguments(draft, 'brainstorming')!
    expect(skillSendBlock('form', draft, draft, args)).toBe('implicit')
    expect(skillSendBlock('voice', draft, draft, args)).toBe('implicit')
    expect(skillSendBlock('enter', draft, '', args)).toBe('stale')
    for (const key of ['enter', 'queue'] as const) {
      expect(skillSendBlock(key, draft, draft, args)).toBe('needs_text')
      expect(skillSendBlock(key, draft, draft, '  \n')).toBe('needs_text')
      expect(skillSendBlock(key, draft+'plan', draft+'plan', 'plan')).toBeUndefined()
    }
    expect(skillSendBlock('send', draft, draft, args)).toBeUndefined()
    expect(skillSendBlock('voice', draft+'plan', draft+'plan', 'plan')).toBeUndefined()
  }
})
