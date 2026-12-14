import type { NativeSkillChoice } from '../api/skills'

// Preserve provider-qualified names. Search names, never descriptions (#3302).
export function slashSkills(skills: readonly NativeSkillChoice[], search: string) {
  const query = search.trim().toLowerCase()
  return skills.filter(skill => {
    const name = skill.name.toLowerCase()
    return skill.shortcut?.toLowerCase().startsWith(query) || name.startsWith(query) || name.slice(name.lastIndexOf(':') + 1).startsWith(query)
  }).sort((a, b) => Number(b.id.startsWith('plugin:')) - Number(a.id.startsWith('plugin:'))
    || a.source.localeCompare(b.source) || a.name.localeCompare(b.name))
}

// Match the same whitespace normalization as executeSlashCommandFromQuery.
export function slashToken(text: string) {
  return text.match(/^\s*\/\s*([^\s/]+)(?=\s|$)/)?.[1]
}

export function needsShortcutCatalog(name: string, source?: string) {
  return source !== 'builtin' || name === 'review' || name === 'discuss'
}

// An empty argument is valid. Undefined means the selected token was edited
// away: never dispatch its opaque ID or infer a new one from arbitrary text.
export function skillArguments(text: string, name: string): string | undefined {
  text = text.replace(/^\s*\/\s*/, '/')
  const token = '/' + name
  if (!text.startsWith(token)) return undefined
  const rest = text.slice(token.length)
  return rest && !/^\s/.test(rest) ? undefined : rest.trimStart()
}

export function skillDraft(skill: Pick<NativeSkillChoice, 'name' | 'id'>, text: string, previous?: string) {
  const args = previous ? skillArguments(text, previous) ?? text : text
  return { inputText: '/' + skill.name + ' ' + args.trim(), requestedSkillId: skill.id, inlineSkillName: skill.name }
}
