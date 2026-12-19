import { personPairAccess, readPairAccess, wholeTeamExceptions, type PairAccessInput } from './pairAccess'
import type {
  TeamAudiencePerson,
  TeamOrgAudienceTeam,
  TeamPairState,
  TeamShareAccessChange,
  TeamShareAccessLevel,
  TeamShareTargetKind,
  TeamTabPerson,
} from './teamApi'

export type SharePermissionLevel = Exclude<TeamShareAccessLevel, 'none'>
export type ShareAccessLevel = TeamShareAccessLevel
export type ShareTargetKind = TeamShareTargetKind
export type ShareAccessChange = TeamShareAccessChange

export interface ShareAudiencePersonLike extends TeamAudiencePerson {
  avatar_url?: string
  avatar_icon?: string
  avatar_color?: string
}

export type ShareOrgTeamLike = TeamOrgAudienceTeam

export interface ShareOrgPersonLike {
  user_id: string
  name: string
  username?: string
}

export interface ShareRecipient {
  key: string
  target: ShareTargetKind
  id?: string
  name: string
  subtitle?: string
  avatar_url?: string
  avatar_icon?: string
  avatar_color?: string
  supportsFullChat: boolean
}

export interface ShareAccessRow extends ShareRecipient {
  level: SharePermissionLevel
  inheritedRole?: string
}

export interface ShareInheritedRow {
  user_id: string
  name: string
  role: 'Owner' | 'Co-owner'
  avatar_url?: string
  avatar_icon?: string
  avatar_color?: string
}

export interface ShareAccessSource {
  shared?: boolean
  org_shared?: boolean
  ask_people?: ShareAudiencePersonLike[]
  org_ask_teams?: ShareOrgTeamLike[]
  org_ask_people?: ShareAudiencePersonLike[]
  pair?: string | TeamPairState
  audience?: string
  people?: ShareAudiencePersonLike[]
  pair_access?: PairAccessInput
}

export const SHARE_LEVEL_META: Record<SharePermissionLevel, { label: string; help: string }> = {
  ask: {
    label: 'Can ask',
    help: 'They can ask questions without seeing your chat.',
  },
  view: {
    label: 'Can view',
    help: 'They can read past and future messages, but can’t reply.',
  },
  collaborate: {
    label: 'Can collaborate',
    help: 'They can read past and future messages and reply.',
  },
}

export function shareTargetKey(target: ShareTargetKind, id?: string): string {
  return id ? `${target}:${id}` : target
}

export function buildShareAccessState({
  source,
  teamName,
  teammates,
  allPeople,
  ownerId,
  coOwnerReadIds,
  meId,
}: {
  source?: ShareAccessSource
  teamName: string
  teammates: TeamTabPerson[]
  allPeople?: TeamTabPerson[]
  ownerId?: string
  coOwnerReadIds?: string[]
  meId?: string
}): {
  directRows: ShareAccessRow[]
  inheritedRows: ShareInheritedRow[]
  directKeys: Set<string>
  teamLevel: SharePermissionLevel | null
} {
  const byId = new Map<string, TeamTabPerson>()
  for (const person of allPeople || teammates) {
    if (person.user_id) byId.set(person.user_id, person)
  }

  const inheritedById = new Map<string, ShareInheritedRow>()
  for (const id of coOwnerReadIds || []) {
    if (!id || id === meId) continue
    const person = byId.get(id)
    const role: 'Owner' | 'Co-owner' = id === ownerId ? 'Owner' : 'Co-owner'
    inheritedById.set(id, {
      user_id: id,
      name: person?.name || role,
      role,
      avatar_url: person?.avatar_url,
      avatar_icon: person?.avatar_icon,
      avatar_color: person?.avatar_color,
    })
  }

  const directRows: ShareAccessRow[] = []
  const directKeys = new Set<string>()
  const personRowIds = new Set<string>()
  const pairMode = typeof source?.pair === 'string' ? source.pair : source?.audience || 'only_me'
  const pairDefault = readPairAccess(source?.pair_access).default

  let teamLevel: SharePermissionLevel | null = null
  if (pairMode === 'whole_team') {
    teamLevel = pairDefault === 'view' ? 'view' : 'collaborate'
  } else if (source?.shared) {
    teamLevel = 'ask'
  }
  if (teamLevel) {
    const key = shareTargetKey('team')
    directKeys.add(key)
    directRows.push({
      key,
      target: 'team',
      name: teamName || 'This Team',
      subtitle: 'Team',
      supportsFullChat: true,
      level: teamLevel,
    })
  }

  if (source?.org_shared) {
    const key = shareTargetKey('org')
    directKeys.add(key)
    directRows.push({
      key,
      target: 'org',
      name: 'Everyone in Organization',
      subtitle: 'Organization',
      supportsFullChat: false,
      level: 'ask',
    })
  }

  const pushPersonRow = (person: ShareAudiencePersonLike, level: SharePermissionLevel) => {
    const id = person.user_id
    if (!id || personRowIds.has(id)) return
    const known = byId.get(id)
    const key = shareTargetKey('person', id)
    personRowIds.add(id)
    directKeys.add(key)
    directRows.push({
      key,
      target: 'person',
      id,
      name: person.name || known?.name || id,
      avatar_url: person.avatar_url || known?.avatar_url,
      avatar_icon: person.avatar_icon || known?.avatar_icon,
      avatar_color: person.avatar_color || known?.avatar_color,
      supportsFullChat: true,
      level,
      inheritedRole: inheritedById.get(id)?.role,
    })
  }

  if (pairMode === 'whole_team') {
    const exceptions = wholeTeamExceptions(source?.pair_access)
    for (const [id, level] of Object.entries(exceptions)) {
      const known = byId.get(id)
      pushPersonRow(
        { user_id: id, name: known?.name || id, avatar_url: known?.avatar_url, avatar_icon: known?.avatar_icon, avatar_color: known?.avatar_color },
        level === 'view' ? 'view' : 'collaborate',
      )
    }
  } else if (pairMode === 'chosen') {
    for (const person of source?.people || []) {
      const level = personPairAccess(source?.pair_access, person.user_id) === 'view' ? 'view' : 'collaborate'
      pushPersonRow(person, level)
    }
  }

  for (const person of source?.ask_people || []) {
    pushPersonRow(person, 'ask')
  }

  for (const team of source?.org_ask_teams || []) {
    if (!team.team_id) continue
    const key = shareTargetKey('org_team', team.team_id)
    if (directKeys.has(key)) continue
    directKeys.add(key)
    directRows.push({
      key,
      target: 'org_team',
      id: team.team_id,
      name: team.name || team.team_id,
      subtitle: 'Org team',
      supportsFullChat: false,
      level: 'ask',
    })
  }

  for (const person of source?.org_ask_people || []) {
    if (!person.user_id || personRowIds.has(person.user_id)) continue
    const key = shareTargetKey('org_person', person.user_id)
    if (directKeys.has(key)) continue
    directKeys.add(key)
    directRows.push({
      key,
      target: 'org_person',
      id: person.user_id,
      name: person.name || person.user_id,
      subtitle: 'Organization',
      avatar_url: person.avatar_url,
      avatar_icon: person.avatar_icon,
      avatar_color: person.avatar_color,
      supportsFullChat: false,
      level: 'ask',
    })
  }

  // Keep inherited Owner/Co-owner visibility honest whenever they are not already shown with a direct full-chat row.
  const inheritedRows: ShareInheritedRow[] = []
  for (const [id, row] of inheritedById) {
    const direct = directRows.find(entry => entry.target === 'person' && entry.id === id)
    if (direct && (direct.level === 'view' || direct.level === 'collaborate')) continue
    inheritedRows.push(row)
  }

  return { directRows, inheritedRows, directKeys, teamLevel }
}

export function buildShareCandidates({
  teamOn,
  teamName,
  teammates,
  canOrgShare,
  orgTeams,
  orgPeople,
  existingKeys,
  meId,
  outsidersCanPair = false,
}: {
  teamOn: boolean
  teamName: string
  teammates: TeamTabPerson[]
  canOrgShare: boolean
  orgTeams?: ShareOrgTeamLike[]
  orgPeople?: ShareOrgPersonLike[]
  existingKeys: Set<string>
  meId?: string
  /** Online Agents v1 (#9057): people outside the Team may also pair, not only ask. */
  outsidersCanPair?: boolean
}): ShareRecipient[] {
  const out: ShareRecipient[] = []
  const teammateIds = new Set<string>()

  if (teamOn && !existingKeys.has(shareTargetKey('team'))) {
    out.push({
      key: shareTargetKey('team'),
      target: 'team',
      name: teamName || 'This Team',
      subtitle: 'Team',
      supportsFullChat: true,
    })
  }

  for (const person of teammates) {
    if (!person.user_id || person.user_id === meId) continue
    teammateIds.add(person.user_id)
    const key = shareTargetKey('person', person.user_id)
    if (existingKeys.has(key)) continue
    out.push({
      key,
      target: 'person',
      id: person.user_id,
      name: person.name,
      avatar_url: person.avatar_url,
      avatar_icon: person.avatar_icon,
      avatar_color: person.avatar_color,
      supportsFullChat: true,
    })
  }

  if (canOrgShare) {
    if (!existingKeys.has(shareTargetKey('org'))) {
      out.push({
        key: shareTargetKey('org'),
        target: 'org',
        name: 'Everyone in Organization',
        subtitle: 'Organization · Ask only',
        supportsFullChat: false,
      })
    }
    for (const team of orgTeams || []) {
      if (!team.team_id) continue
      const key = shareTargetKey('org_team', team.team_id)
      if (existingKeys.has(key)) continue
      out.push({
        key,
        target: 'org_team',
        id: team.team_id,
        name: team.name,
        subtitle: 'Org team · Ask only',
        supportsFullChat: false,
      })
    }
    for (const person of orgPeople || []) {
      if (!person.user_id || person.user_id === meId || teammateIds.has(person.user_id)) continue
      const key = shareTargetKey('org_person', person.user_id)
      if (existingKeys.has(key)) continue
      out.push({
        key,
        target: 'org_person',
        id: person.user_id,
        name: person.name,
        subtitle: outsidersCanPair
          ? (person.username ? `@${person.username} · Organization` : 'Organization')
          : (person.username ? `@${person.username} · Ask only` : 'Organization · Ask only'),
        supportsFullChat: outsidersCanPair,
      })
    }
  }

  return out
}

export function buildShareChangesForRecipients(
  recipients: readonly ShareRecipient[],
  level: SharePermissionLevel,
): ShareAccessChange[] {
  return recipients.map(recipient => {
    const effective = recipient.supportsFullChat ? level : 'ask'
    // A person outside the Team who pairs is saved on the agent's own Pairing list (target person, #9057).
    const target = recipient.target === 'org_person' && effective !== 'ask' ? 'person' : recipient.target
    return {
      target,
      ...(recipient.id ? { id: recipient.id } : {}),
      level: effective,
    }
  })
}

/** The header pill (owner, 19 Dec): who can ask and how many can collaborate, each only when on. The rest is in the hover. */
export function sharePill(source: ShareAccessSource | undefined, fullAudience: string, fullPeople: number): { ask: string; collaborate: string } {
  const named = (source?.ask_people?.length || 0) + (source?.org_ask_teams?.length || 0) + (source?.org_ask_people?.length || 0)
  return {
    ask: source?.org_shared ? 'Org' : source?.shared ? 'Team' : named ? String(named) : '',
    collaborate: fullAudience === 'whole_team' ? 'Team' : fullAudience === 'chosen' && fullPeople ? String(fullPeople) : '',
  }
}

export function buildShareStatusItems({
  source,
  fullLabel,
  time,
  inheritedCount,
  placeNames,
}: {
  source?: ShareAccessSource
  fullLabel: string
  time: string
  inheritedCount: number
  placeNames?: string[]
}): string[] {
  const askPeople = source?.ask_people || []
  const orgTeams = source?.org_ask_teams || []
  const orgPeople = source?.org_ask_people || []
  const scopedOrgCount = orgTeams.length + orgPeople.length
  const namedAskCount = askPeople.length + scopedOrgCount
  const askParts: string[] = []
  if (source?.shared) askParts.push('Team')
  if (source?.org_shared) {
    askParts.push('Org')
  } else if (scopedOrgCount > 0) {
    askParts.push('Selected people & Teams')
  }

  let askLabel = ''
  if (askParts.length > 0) {
    askLabel = `${askParts.join(' + ')} can ask`
  } else if (namedAskCount === 1) {
    const single = askPeople[0]?.name || orgTeams[0]?.name || orgPeople[0]?.name || '1 person'
    askLabel = `${single} can ask`
  } else if (namedAskCount > 1) {
    askLabel = `${namedAskCount} can ask`
  }

  return [
    askLabel,
    fullLabel && [fullLabel, time].filter(Boolean).join(' · '),
    inheritedCount > 0 && 'Inherited project access',
    ...(placeNames || []),
  ].filter((entry): entry is string => Boolean(entry))
}
