import type { NativeSkillChoice, PluginShortcut } from '../api/skills'

// Preserve provider-qualified names. Search names, never descriptions (#3302).
export function slashSkills(skills: readonly NativeSkillChoice[], search: string) {
  const query = search.trim().toLowerCase()
  return skills.filter(skill => {
    const name = skill.name.toLowerCase()
    return skill.shortcut?.toLowerCase().startsWith(query) || name.startsWith(query) || name.slice(name.lastIndexOf(':') + 1).startsWith(query)
  }).sort((a, b) => Number(b.id.startsWith('plugin:')) - Number(a.id.startsWith('plugin:'))
    || a.source.localeCompare(b.source) || a.name.localeCompare(b.name))
}

// Undefined hides both the suggestions and the slash-only browse entry.
export function skillSuggestions(skills: readonly NativeSkillChoice[], search: string, prefix: '/' | '$', showInSlash: boolean) {
  if (prefix === '/' && !showInSlash) return undefined
  const matches = slashSkills(skills, search)
  return prefix === '/' ? matches : matches.map(skill => skill.group || !skill.source ? skill : {
    ...skill, group: { id: 'source:' + skill.source, name: skill.source },
  })
}

// Reserve currency and shell-like tokens for ordinary text in Work chats.
export function isDollarSkillQuery(query: string) {
  return !query || /^[a-z][a-zA-Z0-9_:-]*$/.test(query)
}

// Match the same whitespace normalization as executeSlashCommandFromQuery.
export function slashToken(text: string) {
  const dollar = text.match(/^\s*\$(\S+)/)?.[1]
  if (dollar && isDollarSkillQuery(dollar)) return dollar
  return text.match(/^\s*\/\s*([^\s/]+)(?=\s|$)/)?.[1]
}

export function needsShortcutCatalog(name: string, source?: string) {
  return source !== 'builtin' || name === 'review' || name === 'discuss'
}

// An empty argument is valid. Undefined means the selected token was edited
// away: never dispatch its opaque ID or infer a new one from arbitrary text.
export function skillArguments(text: string, name: string): string | undefined {
  text = text.trimStart().replace(/^\s*\/\s*/, '/')
  const token = (text.startsWith('$') ? '$' : '/') + name
  if (!text.startsWith(token)) return undefined
  const rest = text.slice(token.length)
  return rest && !/^\s/.test(rest) ? undefined : rest.trimStart()
}

// Binding a typed shortcut must not move the caret or rewrite a partial name.
export function typedSkillDraft(inputText: string, inlineSkillName: string, requestedSkillId: string) {
  return { inputText, inlineSkillName, requestedSkillId }
}

export function skillDraft(skill: Pick<NativeSkillChoice, 'name' | 'id'>, text: string, previous?: string, prefix: '/' | '$' = '/') {
  const args = previous ? skillArguments(text, previous) ?? text : text
  return typedSkillDraft(prefix + skill.name + ' ' + args.trim(), skill.name, skill.id)
}

// A slash default may point to a built-in. Never run or offer it for $,
// and never replace an unavailable plugin default with a different plugin.
export function skillShortcutRow(row: PluginShortcut | undefined, name: string, prefix: '/' | '$') {
  if (!row || prefix === '/') return row
  const builtin = 'agentworks.' + name
  const choices = row.choices.filter(choice => choice.id !== builtin)
  return { ...row, choices }
}

export type SkillSendTrigger = 'enter' | 'queue' | 'send' | 'voice' | 'form' | 'limit' | 'panel'

// The draft ref changes synchronously on consumption, before React re-renders.
export function skillSendBlock(trigger: SkillSendTrigger, submitted: string, current: string, args: string) {
  if (submitted !== current) return 'stale'
  if (!args.trim() && (trigger === 'enter' || trigger === 'queue')) return 'needs_text'
  if (!args.trim() && (trigger === 'form' || trigger === 'voice' || trigger === 'panel')) return 'implicit'
  return undefined
}
