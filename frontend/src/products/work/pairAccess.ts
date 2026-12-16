import type { CrewShareAsk } from './teamApi'

export type PairAccessLevel = 'view' | 'type'

/**
 * Per-chat Pairing access contract (#8510): structural mirror of the server's
 * optional pair_access payload until schema generation lands with the backend.
 * Absent pair_access means existing typing behavior ({ default: 'type' }).
 */
export type PairAccess = {
  default: PairAccessLevel
  people?: Record<string, PairAccessLevel>
}

export type CrewShareAskWithPairAccess = CrewShareAsk & {
  pair_access_enabled?: boolean
  pair_access?: PairAccess
}

export type PairAccessPayload = {
  pair: 'only_me' | 'chosen' | 'whole_team'
  people: string[]
  pair_access: PairAccess
}

export function isPairAccessEnabled(ask?: CrewShareAsk): boolean {
  return Boolean((ask as CrewShareAskWithPairAccess | undefined)?.pair_access_enabled)
}

export function readPairAccess(raw?: PairAccess): { default: PairAccessLevel; people: Record<string, PairAccessLevel> } {
  const defaultLevel: PairAccessLevel = raw?.default === 'view' ? 'view' : 'type'
  const people: Record<string, PairAccessLevel> = {}
  if (raw?.people) {
    for (const [id, level] of Object.entries(raw.people)) {
      if (id && (level === 'view' || level === 'type')) people[id] = level
    }
  }
  return { default: defaultLevel, people }
}

export function personPairAccess(raw: PairAccess | undefined, userId: string): PairAccessLevel {
  const normalized = readPairAccess(raw)
  return normalized.people[userId] ?? normalized.default
}

/** Explicit per-person access map for every currently chosen teammate, preserving existing typing defaults. */
export function chosenAccessMap(chosenIds: string[], raw?: PairAccess): Record<string, PairAccessLevel> {
  const out: Record<string, PairAccessLevel> = {}
  for (const id of chosenIds) {
    if (id) out[id] = personPairAccess(raw, id)
  }
  return out
}

/** Whole Team exceptions: only teammates whose level differs from the Team default. */
export function wholeTeamExceptions(raw?: PairAccess): Record<string, PairAccessLevel> {
  const normalized = readPairAccess(raw)
  const out: Record<string, PairAccessLevel> = {}
  for (const [id, level] of Object.entries(normalized.people)) {
    if (level !== normalized.default) out[id] = level
  }
  return out
}

export function offPairPayload(): PairAccessPayload {
  return { pair: 'only_me', people: [], pair_access: { default: 'type' } }
}

export function chosenPairPayload(levels: Record<string, PairAccessLevel>, orderedIds?: string[]): PairAccessPayload {
  const ids = (orderedIds || Object.keys(levels)).filter(id => id && (levels[id] === 'view' || levels[id] === 'type'))
  for (const id of Object.keys(levels)) {
    if (id && (levels[id] === 'view' || levels[id] === 'type') && !ids.includes(id)) ids.push(id)
  }
  if (ids.length === 0) return offPairPayload()
  const peopleMap: Record<string, PairAccessLevel> = {}
  for (const id of ids) peopleMap[id] = levels[id]
  return {
    pair: 'chosen',
    people: ids,
    pair_access: { default: 'view', people: peopleMap },
  }
}

export function wholeTeamPairPayload(defaultLevel: PairAccessLevel, exceptions: Record<string, PairAccessLevel> = {}): PairAccessPayload {
  const filtered: Record<string, PairAccessLevel> = {}
  for (const [id, level] of Object.entries(exceptions)) {
    if (id && (level === 'view' || level === 'type') && level !== defaultLevel) filtered[id] = level
  }
  return {
    pair: 'whole_team',
    people: [],
    pair_access: Object.keys(filtered).length > 0 ? { default: defaultLevel, people: filtered } : { default: defaultLevel },
  }
}
