/**
 * Antigravity puts the effort in the model id ("gemini-4-neon-high" is Gemini 4 Neon at high effort, its name
 * "Gemini 4 Neon (High)"). The composer shows it like Claude: the model in one chip, its effort in another.
 */
const AGY_EFFORTS = ['minimal', 'low', 'medium', 'high', 'xhigh', 'max'] as const
const AGY_EFFORT_LABEL: Record<string, string> = { minimal: 'Minimal', low: 'Low', medium: 'Medium', high: 'High', xhigh: 'Extra High', max: 'Max' }
const AGY_EFFORT_SUFFIX = new RegExp(`-(${AGY_EFFORTS.join('|')})$`)

export type AgyModelChoice = { id: string; label: string }

/** The model without its effort, and the effort ("" when the id names none). */
export function agyModelParts(modelId: string): { base: string; effort: string } {
  const match = modelId.match(AGY_EFFORT_SUFFIX)
  return match ? { base: modelId.slice(0, -match[0].length), effort: match[1] } : { base: modelId, effort: '' }
}

/** "Gemini 4 Neon" from the listed name ("Gemini 4 Neon (High)" or "Gemini 4 Neon (XHigh)") or, before the list loads, from the id. */
export function agyModelName(modelId: string, listedName?: string): string {
  const name = (listedName || '').replace(/\s*\((?:Minimal|Low|Medium|High|XHigh|Extra High|Max)\)\s*$/i, '').trim()
  if (name && name !== modelId) return name
  const { base } = agyModelParts(modelId)
  return base.split('-').filter(Boolean).map(word => /^[a-z]/.test(word) ? word.charAt(0).toUpperCase() + word.slice(1) : word).join(' ')
}

export function agyEffortLabel(effort: string): string {
  return AGY_EFFORT_LABEL[effort] || (effort ? effort.charAt(0).toUpperCase() + effort.slice(1) : '')
}

/** One choice per model (its ids grouped without the effort), in list order; the choice id is the model base. */
export function agyModelChoices(models: AgyModelChoice[]): AgyModelChoice[] {
  const seen = new Map<string, AgyModelChoice>()
  for (const model of models) {
    const { base } = agyModelParts(model.id)
    if (!seen.has(base)) seen.set(base, { id: base, label: agyModelName(model.id, model.label) })
  }
  return [...seen.values()]
}

/** The efforts a model offers, lowest first. Before the list loads, the current one plus Low, Medium and High. */
export function agyEffortChoices(models: AgyModelChoice[], modelId: string): AgyModelChoice[] {
  const { base, effort } = agyModelParts(modelId)
  const listed = new Set(models.map(model => agyModelParts(model.id)).filter(parts => parts.base === base && parts.effort).map(parts => parts.effort))
  if (!listed.size) {
    for (const fallback of ['low', 'medium', 'high']) listed.add(fallback)
    if (effort) listed.add(effort)
  }
  return AGY_EFFORTS.filter(id => listed.has(id)).map(id => ({ id, label: agyEffortLabel(id) }))
}

/** The id for a model at an effort: the requested effort when that model offers it, else High, else its first. */
export function agyModelId(models: AgyModelChoice[], base: string, effort: string): string {
  const efforts = agyEffortChoices(models, `${base}-${effort || 'high'}`).map(choice => choice.id)
  const pick = [effort, 'high', efforts[0]].find(candidate => candidate && efforts.includes(candidate))
  return pick ? `${base}-${pick}` : base
}
