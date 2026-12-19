import { useState, useEffect, useLayoutEffect, useRef, useMemo, useImperativeHandle, type Ref } from 'react'
import { Bot, Users } from 'lucide-react'
import api from '../services/api'
import { useAuthStore } from '../stores/useAuthStore'
import { useWorkspaceConnectionStore } from '../stores/useWorkspaceConnectionStore'
import { captureChatIdentity, isChatIdentityCurrent, onChatIdentityInvalidate } from '../utils/chatIdentity'
import { loadProductProjects } from '../platform/chat/productProjects'
import { WORK_PROFILE_ID, WORK_PROJECTS_ROOT } from '../products/work/workData'
import { EntityIdentityIcon } from './ui/EntityIdentityIcon'
import { AGENTWORKS_SUBTITLE, AgentWorksIcon, agentWorksFirst, isOwnAgentWorks } from './ui/AgentWorksIdentity'
import { isPlainPickerKey } from '../utils/composerReferences'
import { normalizeWorkspacePath } from '../utils/workspacePathUtils'
import { LINKED_PROJECTS_CHANGED_EVENT } from '../products/work/WorkLinkedProjectsPanel'
import { remoteProjectConnection } from '../utils/remoteSessions'
import { useConnectedWorkStore } from '../stores/useConnectedWorkStore'
import { isLocalDeployment } from '../products/productSurfaceConfig'
import { fetchSiblingSshMachines, type SiblingSshMachine } from '../products/work/siblingSshMachines'
import { useTeamTab, type TeamTabPerson } from '../products/work/teamApi'
import type { TeamPanelAgent } from '../products/work/TeamPanel'
import { AgentCardOnHover } from '../products/work/AgentCardPreview'
import { AgentFace } from '../products/work/AgentFace'
import { AgentPlaceIcon } from '../products/work/AgentPlaceIcon'
import {
  parseUnifiedNodeFromWorkspacePath,
  resolveUnifiedHubRoute,
  unifiedNodeKey,
  unifiedProjectWorkspacePath,
  useUnifiedDirectory,
} from '../products/work/unifiedDirectory'

type ReferenceSectionKey = 'this_project' | 'team' | 'cli' | 'linked' | 'projects'

export interface CrewReference {
  presetId: string
  label: string
  workspacePath: string
  /** Set for `#agent:` items: exact directory target, re-verified by the server on send. */
  target?: string
  /** Set when an `#agent:` was picked via project drill-down for one-turn agent-only reach. */
  projectId?: string
  /** Display name of the drilled project. */
  projectName?: string
  /** SSH/remote connection ID when this project lives on a connected SSH machine. */
  connectionId?: string
  /** Display name of the SSH machine when this project lives on one. */
  machineName?: string
  /** Stable agent identifier (chat_id / target) for saving a specific-agent link. */
  agentId?: string
  /** Conversation key for filtering out the current chat at render time. */
  chatId?: string
  /** Owning project ID for filtering out the current chat at render time. */
  ownerCrewId?: string
  kind: 'agent' | 'project' | 'person'
  section: ReferenceSectionKey
  icon?: string
  secondaryLabel?: string
  /** Short differentiator pill when multiple live agents share the same cleaned display label. */
  disambiguator?: string
  badge?: string
  shared?: boolean
  linked?: boolean
  online?: boolean
  /** Where a Team or online agent runs and whose it is, for its icon and card (the same as in the Agents list). */
  listed?: TeamPanelAgent
  /** Extra identity strings matched during search (e.g. teammate owner, linked project name, renamed project title). */
  matchAliases?: string[]
  /** The person's own AgentWorks (server role "agentworks"): own icon, listed first. */
  agentWorks?: boolean
}

export interface MentionPickerItem {
  id: string
  target: string
  kind: 'own_agent' | 'team_member' | 'team_agent' | 'linked_agent' | 'org_agent'
  name: string
  purpose?: string
  owner?: string
  owner_id?: string
  project_id?: string
  project_name?: string
  device_id?: string
  machine_name?: string
  place?: string
  machine_kind?: string
  icon?: string
  chat_id?: string
  agent_id?: string
  online?: boolean
  is_main?: boolean
  shared_agents?: number
  /** Teams this person shares with the viewer (team_member rows only). */
  teams?: string[]
}

export interface MentionPickerLinkedGroup {
  project_id: string
  project_name: string
  device_id?: string
  machine_name?: string
  agents: MentionPickerItem[]
}

export interface MentionPickerSearchHint {
  agent_name: string
  project_id: string
  project_name: string
  workspace_path?: string
  can_link: boolean
  owner_name?: string
}

export interface MentionPickerPayload {
  project_id: string
  can_link?: boolean
  owner_name?: string
  footer_hint?: string
  own_agents: MentionPickerItem[]
  team_members: MentionPickerItem[]
  team_agents: MentionPickerItem[]
  org_agents?: MentionPickerItem[]
  linked_projects: MentionPickerLinkedGroup[]
  search_hint?: MentionPickerSearchHint
}

export function buildGroupsFromMentionPicker(
  payload: MentionPickerPayload,
  rawQuery: string,
): { groups: Array<{ key: string; title: string; items: CrewReference[] }>; flatItems: CrewReference[] } {
  const q = rawQuery.trim().toLowerCase()
  const matches = (item: MentionPickerItem, groupTitle?: string) => {
    if (!q) return true
    const hay = [item.name, item.purpose, item.owner, item.project_name, item.machine_name, ...(item.teams || []), groupTitle]
      .filter(Boolean)
      .join(' ')
      .toLowerCase()
    return hay.includes(q)
  }

  const toRef = (
    item: MentionPickerItem,
    section: ReferenceSectionKey,
    opts?: { linked?: boolean; groupTitle?: string },
  ): CrewReference => {
    const isPerson = item.kind === 'team_member'
    const badge = isPerson
      ? 'Teammate'
      : item.kind === 'team_agent'
        ? (item.owner || 'Team')
        : item.kind === 'org_agent'
        ? (item.project_name || item.owner || 'Organization')
        : item.kind === 'linked_agent'
          ? (item.is_main ? 'Main' : item.online ? 'Online' : undefined)
          : (item.online ? 'Online' : undefined)
    const secondaryLabel = isPerson
      ? [
          (item.teams || []).join(', '),
          item.shared_agents && item.shared_agents > 0
            ? `${item.shared_agents} shared ${item.shared_agents === 1 ? 'agent' : 'agents'}`
            : 'Ask directly',
        ].filter(Boolean).join(' · ')
      : (item.purpose || undefined)
    return {
      presetId: isPerson ? `person:${item.owner_id || item.target}` : `agent:${item.target}`,
      label: item.name,
      workspacePath: item.target,
      kind: isPerson ? 'person' : 'agent',
      section,
      agentId: item.agent_id,
      chatId: item.chat_id,
      ownerCrewId: item.project_id,
      projectId: item.project_id,
      machineName: item.machine_name,
      linked: opts?.linked,
      online: item.online,
      ...(item.kind === 'team_agent' || item.kind === 'org_agent' || item.kind === 'own_agent' && item.place ? { listed: {
        id: item.id, name: item.name, purpose: item.purpose, person: item.owner || '', person_id: item.owner_id, mine: item.kind === 'own_agent',
        address: item.target, can_message: true, online: item.online === true, place: item.place || '', icon: item.icon, machine_kind: item.machine_kind, machine_name: item.machine_name,
      } } : {}),
      badge,
      secondaryLabel,
      matchAliases: [item.owner, item.project_name, item.machine_name, ...(item.teams || []), opts?.groupTitle].filter(Boolean) as string[],
    }
  }

  const groups: Array<{ key: string; title: string; items: CrewReference[] }> = []

  const ownItems = (payload.own_agents || [])
    .filter(item => matches(item, 'Your agents'))
    .map(item => toRef(item, 'this_project'))
  if (ownItems.length > 0) {
    groups.push({ key: 'this_project', title: 'Your agents', items: ownItems })
  }

  const memberItems = (payload.team_members || [])
    .filter(item => matches(item, 'Team members'))
    .map(item => toRef(item, 'team'))
  if (memberItems.length > 0) {
    groups.push({ key: 'team_members', title: 'Team members', items: memberItems })
  }

  const teamAgentItems = (payload.team_agents || [])
    .filter(item => matches(item, 'AI Teammates'))
    .map(item => toRef(item, 'team'))
  if (teamAgentItems.length > 0) {
    groups.push({ key: 'team_agents', title: 'AI Teammates', items: teamAgentItems })
  }

  // The person's own online agents from their other projects come in the same list, marked own_agent.
  const ownOnlineItems = (payload.org_agents || [])
    .filter(item => item.kind === 'own_agent' && matches(item, 'Your online agents'))
    .map(item => ({ ...toRef(item, 'team', { groupTitle: 'Your online agents' }), badge: item.project_name || 'Online' }))
  if (ownOnlineItems.length > 0) {
    groups.push({ key: 'own_online_agents', title: 'Your online agents', items: ownOnlineItems })
  }

  const orgAgentItems = (payload.org_agents || [])
    .filter(item => item.kind !== 'own_agent' && matches(item, 'Organization'))
    .map(item => toRef(item, 'team', { groupTitle: 'Organization' }))
  if (orgAgentItems.length > 0) {
    groups.push({ key: 'org_agents', title: 'Organization', items: orgAgentItems })
  }

  for (const lg of payload.linked_projects || []) {
    const title = lg.machine_name ? `${lg.project_name} · ${lg.machine_name}` : lg.project_name
    const linkedItems = (lg.agents || [])
      .filter(item => matches(item, title))
      .map(item => toRef(item, 'linked', { linked: true, groupTitle: title }))
    if (linkedItems.length > 0) {
      const key = `linked:${lg.device_id ? `${lg.device_id}:` : ''}${lg.project_id}`
      groups.push({ key, title, items: linkedItems })
    }
  }

  return {
    groups,
    flatItems: groups.flatMap(g => g.items),
  }
}

export interface DirectoryAgentRow {
  id?: string
  agent_id?: string
  target?: string
  kind?: string
  name?: string
  label?: string
  agent_name?: string
  owner?: string
  owner_id?: string
  team_name?: string
  team_project_id?: string
  crew_id?: string
  crew_name?: string
  chat_id?: string
  conversation_id?: string
  purpose?: string
  description?: string
  group?: string
  parent?: string
  provider?: string
  network?: string
  connection_id?: string
  created_at?: string
  last_online_at?: string
  last_seen_at?: string
  online?: boolean
  hidden?: boolean
  yours?: boolean
}

const SECTION_ORDER: Array<{ key: ReferenceSectionKey; title: string }> = [
  { key: 'this_project', title: 'This project' },
  { key: 'team', title: 'Team' },
  { key: 'cli', title: 'Connected CLIs' },
  { key: 'linked', title: 'Project agents' },
  { key: 'projects', title: 'Projects' },
]

const PROVIDER_LABELS: Record<string, string> = {
  claude: 'Claude Code',
  'claude-code': 'Claude Code',
  codex: 'Codex',
  cursor: 'Cursor',
  muse: 'Muse',
  pi: 'Pi',
  agy: 'Antigravity',
}

const referenceRowKey = (item: CrewReference) => item.presetId

function formatProviderLabel(provider?: string): string | undefined {
  const key = (provider || '').trim().toLowerCase()
  if (!key || key === 'agentworks') return undefined
  return PROVIDER_LABELS[key] || provider
}

const RAW_GENERATED_AGENT_ID_RE = /^(?:team-agent|fork|chat|agent|session|tab)[-_][0-9a-f]{6,}(?:-[0-9a-f]{4,}){0,4}$/i
const BARE_UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i
const TRAILING_UUID_RE = /[\s_-]+[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i
const TRAILING_HEX_ID_RE = /[-_][0-9a-f]{8,}$/i

function cleanAgentDisplayLabel(row: DirectoryAgentRow, providerLabel?: string): string {
  const candidates = [row.name, row.label, row.agent_name]
  for (const raw of candidates) {
    const trimmed = (raw || '').trim()
    if (!trimmed) continue
    if (RAW_GENERATED_AGENT_ID_RE.test(trimmed) || BARE_UUID_RE.test(trimmed)) continue
    const stripped = trimmed
      .replace(TRAILING_UUID_RE, '')
      .replace(TRAILING_HEX_ID_RE, '')
      .trim()
    if (stripped) return stripped
  }
  return providerLabel || 'Agent'
}

const isPlaceholderProjectTitle = (title?: string): boolean => {
  const clean = (title || '').trim().toLowerCase()
  return !clean || clean === 'new project'
}

function collectDirectoryProjectNames(rows: DirectoryAgentRow[]): Map<string, string> {
  const names = new Map<string, string>()
  for (const row of rows) {
    const id = (row.crew_id || '').trim()
    if (!id) continue
    const rowKind = (row.kind || '').trim()
    if (rowKind === 'crew') {
      const name = (row.name || row.label || '').trim()
      if (name && !isPlaceholderProjectTitle(name)) names.set(id, name)
    } else if (!names.has(id)) {
      const name = (row.crew_name || '').trim()
      if (name && !isPlaceholderProjectTitle(name)) names.set(id, name)
    }
  }
  return names
}

function cleanNetworkLabel(network?: string): string | undefined {
  const raw = (network || '').trim()
  if (!raw) return undefined
  return raw.replace(/^https?:\/\//i, '').replace(/\/.*$/, '').trim() || undefined
}

function extractShortAgentTag(row: DirectoryAgentRow): string | undefined {
  const candidates = [row.name, row.agent_name, row.label, row.target, row.agent_id]
  for (const raw of candidates) {
    const trimmed = (raw || '').trim()
    if (!trimmed) continue
    const uuidMatch = trimmed.match(/([0-9a-f]{4})[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i)
    if (uuidMatch) return uuidMatch[1].toLowerCase()
    const hexMatch = trimmed.match(/[-_]([0-9a-f]{4})[0-9a-f]{4,}$/i)
    if (hexMatch) return hexMatch[1].toLowerCase()
  }
  const fallback = (row.agent_id || row.target || '').replace(/[^a-zA-Z0-9]/g, '')
  return fallback.length >= 4 ? fallback.slice(-4).toLowerCase() : undefined
}

function directoryRowPriority(row: DirectoryAgentRow): number {
  let score = 0
  if (!isRemoteDirectoryRow(row)) score += 4
  if (row.online === true) score += 2
  if ((row.purpose || row.description || '').trim()) score += 1
  return score
}

function rowRecencyMs(row: DirectoryAgentRow): number {
  let latest = 0
  for (const raw of [row.last_seen_at, row.last_online_at, row.created_at]) {
    if (!raw) continue
    const ts = Date.parse(raw)
    if (Number.isFinite(ts) && ts > latest) latest = ts
  }
  return latest
}

function isUnnamedAutoCliRow(row: DirectoryAgentRow): boolean {
  const rowKind = (row.kind || '').trim()
  if (rowKind === 'team_agent' || rowKind === 'crew' || rowKind === 'goal' || rowKind === 'crew_agent') return false
  if ((row.crew_id || '').trim()) return false
  if ((row.purpose || row.description || '').trim()) return false
  const rawName = (row.name || row.label || row.agent_name || '').trim()
  if (!rawName) return false
  return TRAILING_HEX_ID_RE.test(rawName) || TRAILING_UUID_RE.test(rawName)
}

function isBetterAutoCliRow(candidate: DirectoryAgentRow, current: DirectoryAgentRow): boolean {
  const candOnline = candidate.online === true
  const currOnline = current.online === true
  if (candOnline !== currOnline) return candOnline
  const candRecency = rowRecencyMs(candidate)
  const currRecency = rowRecencyMs(current)
  if (candRecency !== currRecency) return candRecency > currRecency
  const candLocal = !isRemoteDirectoryRow(candidate)
  const currLocal = !isRemoteDirectoryRow(current)
  if (candLocal !== currLocal) return candLocal
  return false
}

/**
 * Collapse duplicate projections of the same registered agent_id (e.g. local + remote mirror),
 * and collapse unnamed auto-attached CLI sessions (e.g. multiple `claude-<folder>-<hex>` sessions
 * on the same host with no custom name or purpose) down to the single latest session.
 */
function dedupeDirectoryRows(rows: DirectoryAgentRow[]): DirectoryAgentRow[] {
  const bestByAgentId = new Map<string, { index: number; score: number }>()
  const byAgentId: Array<DirectoryAgentRow | null> = []

  for (const row of rows) {
    const rowKind = (row.kind || '').trim()
    if (rowKind === 'crew' || rowKind === 'goal' || rowKind === 'crew_agent') {
      byAgentId.push(row)
      continue
    }
    const agentId = (row.agent_id || '').trim().toLowerCase()
    if (!agentId) {
      byAgentId.push(row)
      continue
    }
    const score = directoryRowPriority(row)
    const existing = bestByAgentId.get(agentId)
    if (!existing) {
      const idx = byAgentId.length
      byAgentId.push(row)
      bestByAgentId.set(agentId, { index: idx, score })
    } else if (score > existing.score) {
      byAgentId[existing.index] = null
      const idx = byAgentId.length
      byAgentId.push(row)
      bestByAgentId.set(agentId, { index: idx, score })
    }
  }

  const bestByAutoCli = new Map<string, { index: number; row: DirectoryAgentRow }>()
  const out: Array<DirectoryAgentRow | null> = []
  for (const row of byAgentId) {
    if (!row) continue
    if (!isUnnamedAutoCliRow(row)) {
      out.push(row)
      continue
    }
    const providerKey = (formatProviderLabel(row.provider) || row.provider || '').trim().toLowerCase()
    const baseLabel = cleanAgentDisplayLabel(row, formatProviderLabel(row.provider)).toLowerCase()
    const networkKey = (cleanNetworkLabel(row.network) || '').toLowerCase()
    const cliKey = `${providerKey}\0${baseLabel}\0${networkKey}`
    const existing = bestByAutoCli.get(cliKey)
    if (!existing) {
      const idx = out.length
      out.push(row)
      bestByAutoCli.set(cliKey, { index: idx, row })
    } else if (isBetterAutoCliRow(row, existing.row)) {
      out[existing.index] = null
      const idx = out.length
      out.push(row)
      bestByAutoCli.set(cliKey, { index: idx, row })
    }
  }
  return out.filter((row): row is DirectoryAgentRow => row !== null)
}

function buildDirectoryItems(
  rows: DirectoryAgentRow[],
  thisCrewId: string,
  projectsById?: Map<string, { label: string; workspacePath: string }>,
  teamPeople?: DirectoryTeamPersonRow[],
  viewerUserId?: string,
): { agents: CrewReference[]; linkedCrewIds: Set<string> } {
  const linkedCrewIds = new Set<string>()
  const agents: CrewReference[] = []
  const rowByPresetId = new Map<string, DirectoryAgentRow>()
  const seenTargets = new Set<string>()

  for (const row of dedupeDirectoryRows(rows)) {
    const rowKind = (row.kind || '').trim()
    if (rowKind === 'crew') {
      if (row.crew_id && row.crew_id !== thisCrewId) linkedCrewIds.add(row.crew_id)
      continue
    }
    if (rowKind === 'goal' || rowKind === 'crew_agent') continue
    if (row.hidden === true) continue

    const target = (row.target || row.id || '').trim()
    if (!target) continue
    const targetKey = target.toLowerCase()
    if (seenTargets.has(targetKey)) continue
    seenTargets.add(targetKey)

    const providerName = formatProviderLabel(row.provider)
    const networkName = cleanNetworkLabel(row.network)
    const label = cleanAgentDisplayLabel(row, providerName)
    const rowCrewId = (row.crew_id || '').trim()
    let section: ReferenceSectionKey = 'linked'
    if (rowKind === 'team_agent') {
      section = 'team'
    } else if (thisCrewId && rowCrewId === thisCrewId) {
      section = 'this_project'
    } else if (!rowCrewId) {
      section = 'cli'
    }

    const purpose = (row.purpose || row.description || '').trim()
    const owner = (row.owner || '').trim()
    const teamName = (row.team_name || '').trim()
    const projMeta = rowCrewId ? projectsById?.get(rowCrewId) : undefined
    const rawCrewName = (row.crew_name || '').trim()
    const crewName = (!isPlaceholderProjectTitle(projMeta?.label) ? (projMeta?.label ?? '') : (rawCrewName || projMeta?.label || '')).trim()

    const cliBadge = [providerName, networkName].filter(Boolean).join(' · ') || (!row.yours ? owner : '') || undefined
    const badge =
      section === 'team'
        ? owner || undefined
        : section === 'cli'
          ? cliBadge
          : section === 'linked'
            ? crewName || providerName || undefined
            : undefined

    let secondaryLabel: string | undefined
    if (section === 'this_project') {
      secondaryLabel = purpose || (row.group ? `Group: ${row.group}` : undefined)
    } else if (section === 'team') {
      secondaryLabel = purpose || (teamName ? `${teamName} team` : undefined)
    } else if (section === 'cli') {
      secondaryLabel = purpose || cliBadge || undefined
    } else {
      secondaryLabel = purpose || crewName || providerName || undefined
    }
    const matchAliases: string[] = []
    if (section === 'team') {
      if (owner && !row.yours) matchAliases.push(owner)
      if (teamName) matchAliases.push(teamName)
    } else if (section === 'cli') {
      if (providerName) matchAliases.push(providerName)
      if (networkName) matchAliases.push(networkName)
      if (owner && !row.yours) matchAliases.push(owner)
    } else if (section === 'linked') {
      if (crewName) matchAliases.push(crewName)
      if (rawCrewName && rawCrewName !== crewName) matchAliases.push(rawCrewName)
    }

    const isOtherProjectAgent = section === 'linked' && Boolean(rowCrewId) && rowCrewId !== thisCrewId
    const presetId = `agent:${target}`
    rowByPresetId.set(presetId, row)
    agents.push({
      presetId,
      label,
      workspacePath: isOtherProjectAgent ? (projMeta?.workspacePath || '') : '',
      target,
      chatId: (row.chat_id || '').trim() || undefined,
      ownerCrewId: rowCrewId || undefined,
      ...(isOtherProjectAgent
        ? {
            projectId: rowCrewId,
            projectName: crewName || undefined,
            agentId: (row.chat_id || target).trim(),
          }
        : {}),
      kind: 'agent',
      section,
      secondaryLabel,
      badge,
      online: row.online === true,
      matchAliases,
    })
  }

  // When multiple distinct agents in the same section share a cleaned display label
  // (e.g. two live Claude Code sessions in the same folder), attach a short tag so rows aren't identical.
  const bySectionAndLabel = new Map<string, CrewReference[]>()
  for (const agent of agents) {
    const key = `${agent.section}\0${agent.label.toLowerCase()}`
    const bucket = bySectionAndLabel.get(key)
    if (bucket) {
      bucket.push(agent)
    } else {
      bySectionAndLabel.set(key, [agent])
    }
  }
  for (const bucket of bySectionAndLabel.values()) {
    if (bucket.length <= 1) continue
    for (const agent of bucket) {
      const sourceRow = rowByPresetId.get(agent.presetId)
      if (!sourceRow) continue
      const tag = extractShortAgentTag(sourceRow)
      if (tag) agent.disambiguator = tag
    }
  }

  // Build one `#person:<user_id>` reference per teammate in this project's Team (#7215, #7480),
  // keyed by stable user_id (never display name) so same-name teammates don't merge and renames don't break refs.
  // Sources: every joined Team member from the Team view (excluding the viewer and pending invites) plus
  // any shared-agent counts from admitted `team_agent` rows.
  const teamOwners = new Map<string, { ownerId: string; label: string; count: number; online: boolean; teamName: string; doing: string }>()
  for (const agent of agents) {
    if (agent.section !== 'team') continue
    const sourceRow = rowByPresetId.get(agent.presetId)
    const ownerId = (sourceRow?.owner_id || '').trim()
    const ownerLabel = (sourceRow?.owner || '').trim()
    if (!ownerId || !ownerLabel) continue
    const existing = teamOwners.get(ownerId)
    const teamName = (sourceRow?.team_name || '').trim()
    if (existing) {
      existing.count += 1
      existing.online = existing.online || Boolean(agent.online)
      if (!existing.teamName && teamName) existing.teamName = teamName
    } else {
      teamOwners.set(ownerId, { ownerId, label: ownerLabel, count: 1, online: Boolean(agent.online), teamName, doing: '' })
    }
  }
  const trimmedViewerId = (viewerUserId || '').trim()
  for (const person of teamPeople || []) {
    if (person.you || person.note === 'invited') continue
    const personId = (person.user_id || '').trim()
    if (!personId || (trimmedViewerId && personId === trimmedViewerId)) continue
    const personLabel = (person.name || '').trim()
    const personDoing = (person.doing || '').trim()
    const personTeamName = (person.team_name || '').trim()
    const personOnline = Boolean(person.presence?.online || person.active)
    const existing = teamOwners.get(personId)
    if (existing) {
      if (personLabel) existing.label = personLabel
      existing.online = existing.online || personOnline
      if (!existing.doing && personDoing) existing.doing = personDoing
      if (!existing.teamName && personTeamName) existing.teamName = personTeamName
    } else {
      teamOwners.set(personId, {
        ownerId: personId,
        label: personLabel || 'Teammate',
        count: 0,
        online: personOnline,
        teamName: personTeamName,
        doing: personDoing,
      })
    }
  }
  for (const entry of teamOwners.values()) {
    const secondaryLabel = entry.count > 0
      ? (entry.count === 1 ? '1 shared agent' : `${entry.count} shared agents`)
      : (entry.doing || undefined)
    const aliases = ['teammate', entry.teamName, entry.doing].filter(Boolean)
    agents.push({
      presetId: `person:${entry.ownerId}`,
      label: entry.label,
      workspacePath: '',
      target: `person:${entry.ownerId}`,
      kind: 'person',
      section: 'team',
      secondaryLabel,
      badge: 'Teammate',
      online: entry.online,
      matchAliases: aliases,
    })
  }

  // Within each agent section: people first in Team, then online first, then alphabetical.
  const sectionRank: Record<ReferenceSectionKey, number> = {
    this_project: 0,
    team: 1,
    cli: 2,
    linked: 3,
    projects: 4,
  }
  agents.sort((a, b) => {
    if (a.section !== b.section) return sectionRank[a.section] - sectionRank[b.section]
    if ((a.kind === 'person') !== (b.kind === 'person')) return a.kind === 'person' ? -1 : 1
    if (Boolean(a.online) !== Boolean(b.online)) return a.online ? -1 : 1
    const byLabel = a.label.localeCompare(b.label)
    if (byLabel !== 0) return byLabel
    return (a.disambiguator || '').localeCompare(b.disambiguator || '')
  })

  return { agents, linkedCrewIds }
}

function normalizeCompact(value: string): string {
  return value.toLowerCase().replace(/[^\p{L}\p{N}]+/gu, '')
}

function tokenizeQuery(query: string): string[] {
  return query
    .toLowerCase()
    .split(/[-_:\s]+/)
    .filter(Boolean)
}

function matchScoreForText(text: string, query: string, compactQuery: string, queryTokens: string[]): number {
  const lower = text.toLowerCase().trim()
  if (!lower) return 0
  if (lower === query) return 5
  if (lower.startsWith(query)) return 4
  const words = lower.split(/[^\p{L}\p{N}]+/u).filter(Boolean)
  if (words.some(word => word.startsWith(query))) return 3
  if (lower.includes(query)) return 2
  if (queryTokens.length > 1 && queryTokens.every(token => lower.includes(token))) return 2
  if (compactQuery.length >= 2) {
    const compact = normalizeCompact(lower)
    if (compact.startsWith(compactQuery)) return 2
    if (compact.includes(compactQuery)) return 1
  }
  return 0
}

function matchItemScore(item: CrewReference, query: string, compactQuery: string, queryTokens: string[]): number {
  const labelScore = matchScoreForText(item.label, query, compactQuery, queryTokens)
  if (labelScore > 0) return labelScore * 10
  if (!item.matchAliases?.length) return 0
  let bestAlias = 0
  for (const alias of item.matchAliases) {
    bestAlias = Math.max(bestAlias, matchScoreForText(alias, query, compactQuery, queryTokens))
  }
  if (bestAlias > 0) return bestAlias
  if (queryTokens.length > 1) {
    const combined = `${item.label} ${item.matchAliases.join(' ')}`.toLowerCase()
    if (queryTokens.every(token => combined.includes(token))) return 15
  }
  return 0
}

function sortScoredItems(scored: Array<{ item: CrewReference; score: number }>): CrewReference[] {
  return scored
    .sort((a, b) => {
      if (a.score !== b.score) return b.score - a.score
      if (a.item.kind === 'agent' && b.item.kind === 'agent' && Boolean(a.item.online) !== Boolean(b.item.online)) {
        return a.item.online ? -1 : 1
      }
      return a.item.label.localeCompare(b.item.label)
    })
    .map(entry => entry.item)
}

function isCtrlNavKey(event: KeyboardEvent): 'down' | 'up' | null {
  if (event.isComposing || event.keyCode === 229 || !event.ctrlKey || event.metaKey || event.altKey || event.shiftKey) {
    return null
  }
  const key = event.key.toLowerCase()
  if (key === 'n') return 'down'
  if (key === 'p') return 'up'
  return null
}

/** A list the server already narrowed for this picker: a teammate pairing gets what the chat owner's turn can reach
 * (#6275). The picker shows it as is and never loads its own directory for it. */
export interface CrewReferenceSourceData {
  projects: Array<{ id: string; title: string; workspace_path: string; shared?: boolean }>
  agents: DirectoryAgentRow[]
  this_project_id?: string
  mention_picker?: MentionPickerPayload
}
export interface CrewReferenceSource {
  status: 'loading' | 'ready' | 'error'
  data?: CrewReferenceSourceData
}

export interface CrewReferencePickerHandle {
  handleKeyDown: (event: KeyboardEvent) => boolean
}

interface CrewReferencePickerProps {
  ref: Ref<CrewReferencePickerHandle>
  isOpen: boolean
  onClose: () => void
  onSelectCrew: (crew: CrewReference) => void
  listId: string
  onActiveOptionChange: (id?: string) => void
  searchQuery: string
  position: { bottom: number; left: number }
  excludeWorkspacePath?: string
  projectId?: string
  currentConversationKey?: string
  source?: CrewReferenceSource
}

interface CachedProjectSummary {
  id: string
  title: string
  workspacePath: string
  agentWorks: boolean
  sharedReadOnly: boolean
}

interface DirectoryTeamPersonRow {
  user_id: string
  name?: string
  team_project_id?: string
  team_name?: string
  you?: boolean
  note?: string
  active?: boolean
  doing?: string
  presence?: { online?: boolean }
}

interface GlobalReferenceCache {
  scopeKey: string
  projects: CachedProjectSummary[]
  rawAgents: DirectoryAgentRow[]
  localTeamPeople?: DirectoryTeamPersonRow[]
  remoteTeamPeople?: DirectoryTeamPersonRow[]
  hasProjects: boolean
  hasAgents: boolean
  projectsUpdatedAt: number
  agentsUpdatedAt: number
  updatedAt: number
  lastError: boolean
}

const REFERENCE_BG_REFRESH_MS = 180_000
const REFERENCE_OPEN_STALE_MS = 15_000
const REFERENCE_PERSIST_MAX_AGE_MS = 24 * 60 * 60 * 1000
const REFERENCE_STORAGE_PREFIX = 'agentworks:crew-ref-cache:v1:'

const globalReferenceCache = new Map<string, GlobalReferenceCache>()
const mentionPickerCache = new Map<string, { status: 'loading' | 'ready' | 'error'; data?: MentionPickerPayload; updatedAt: number }>()
const inFlightMentionRefresh = new Map<string, Promise<void>>()
const inFlightProjectsRefresh = new Map<string, Promise<boolean>>()
const inFlightAgentsRefresh = new Map<string, Promise<boolean>>()
const inFlightRemoteAgentsRefresh = new Map<string, Promise<void>>()
const referenceCacheListeners = new Set<() => void>()
const activeWarmersByScope = new Map<string, { count: number; stop: () => void }>()

function isRemoteDirectoryRow(row: DirectoryAgentRow): boolean {
  const key = (row.target || row.id || '').trim()
  return key.startsWith('network:')
}

function mergeDirectoryAgentRows(localRows: DirectoryAgentRow[], remoteRows: DirectoryAgentRow[]): DirectoryAgentRow[] {
  if (remoteRows.length === 0) return localRows
  const seen = new Set<string>()
  const out: DirectoryAgentRow[] = []
  for (const row of localRows) {
    const key = (row.target || row.id || '').trim()
    if (key) seen.add(key)
    out.push(row)
  }
  for (const row of remoteRows) {
    const key = (row.target || row.id || '').trim()
    if (key && seen.has(key)) continue
    if (key) seen.add(key)
    out.push(row)
  }
  return out
}

function notifyReferenceCacheListeners() {
  for (const listener of referenceCacheListeners) {
    try {
      listener()
    } catch {
      // Ignore individual subscriber errors.
    }
  }
}

onChatIdentityInvalidate(() => {
  globalReferenceCache.clear()
  mentionPickerCache.clear()
  inFlightMentionRefresh.clear()
  inFlightProjectsRefresh.clear()
  inFlightAgentsRefresh.clear()
  inFlightRemoteAgentsRefresh.clear()
  projectAgentsCache.clear()
  notifyReferenceCacheListeners()
})

/** Test helper to clear the in-memory and persisted reference cache between test cases. */
export function clearCrewReferenceCache() {
  globalReferenceCache.clear()
  mentionPickerCache.clear()
  inFlightMentionRefresh.clear()
  inFlightProjectsRefresh.clear()
  inFlightAgentsRefresh.clear()
  inFlightRemoteAgentsRefresh.clear()
  projectAgentsCache.clear()
  if (typeof globalThis.localStorage !== 'undefined') {
    try {
      for (let i = globalThis.localStorage.length - 1; i >= 0; i--) {
        const key = globalThis.localStorage.key(i)
        if (key && key.startsWith(REFERENCE_STORAGE_PREFIX)) {
          globalThis.localStorage.removeItem(key)
        }
      }
    } catch {
      // Ignore storage errors in tests.
    }
  }
  notifyReferenceCacheListeners()
}

function referenceStorageKey(workspaceID: string, userID?: string, remoteConnId?: string): string {
  const scope = remoteConnId ? `${workspaceID}:conn:${remoteConnId}` : workspaceID
  return `${REFERENCE_STORAGE_PREFIX}${scope}:${userID ?? ''}`
}

function mergeDirectoryTeamPeople(
  ...lists: Array<DirectoryTeamPersonRow[] | undefined>
): DirectoryTeamPersonRow[] {
  const byId = new Map<string, DirectoryTeamPersonRow>()
  for (const list of lists) {
    for (const person of list || []) {
      const id = (person?.user_id || '').trim()
      if (!id) continue
      const existing = byId.get(id)
      if (!existing) {
        byId.set(id, person)
      } else {
        byId.set(id, {
          ...person,
          ...existing,
          name: existing.name || person.name,
          team_name: existing.team_name || person.team_name,
          team_project_id: existing.team_project_id || person.team_project_id,
          doing: existing.doing || person.doing,
          active: Boolean(existing.active || person.active),
          presence: existing.presence?.online ? existing.presence : (person.presence ?? existing.presence),
          you: Boolean(existing.you || person.you),
        })
      }
    }
  }
  return Array.from(byId.values())
}

function hydrateGlobalCache(globalScopeKey: string, storageKey: string, allowStorage: boolean): GlobalReferenceCache | null {
  const existing = globalReferenceCache.get(globalScopeKey)
  if (existing) return existing
  if (!allowStorage || typeof globalThis.localStorage === 'undefined') return null
  try {
    const raw = globalThis.localStorage.getItem(storageKey)
    if (!raw) return null
    const parsed = JSON.parse(raw) as {
      projects?: CachedProjectSummary[]
      rawAgents?: DirectoryAgentRow[]
      localTeamPeople?: DirectoryTeamPersonRow[]
      remoteTeamPeople?: DirectoryTeamPersonRow[]
      updatedAt?: number
    }
    if (!parsed || typeof parsed.updatedAt !== 'number') return null
    if (Date.now() - parsed.updatedAt > REFERENCE_PERSIST_MAX_AGE_MS) return null
    const projects = Array.isArray(parsed.projects) ? parsed.projects : []
    const rawAgents = Array.isArray(parsed.rawAgents) ? parsed.rawAgents : []
    const localTeamPeople = Array.isArray(parsed.localTeamPeople) ? parsed.localTeamPeople : []
    const remoteTeamPeople = Array.isArray(parsed.remoteTeamPeople) ? parsed.remoteTeamPeople : []
    if (projects.length === 0 && rawAgents.length === 0 && localTeamPeople.length === 0 && remoteTeamPeople.length === 0) return null
    const entry: GlobalReferenceCache = {
      scopeKey: globalScopeKey,
      projects,
      rawAgents,
      localTeamPeople,
      remoteTeamPeople,
      hasProjects: projects.length > 0,
      hasAgents: rawAgents.length > 0 || localTeamPeople.length > 0 || remoteTeamPeople.length > 0,
      projectsUpdatedAt: parsed.updatedAt,
      agentsUpdatedAt: parsed.updatedAt,
      // Mark hydrated snapshots as immediately eligible for a silent background refresh
      // while still rendering synchronously at 0ms.
      updatedAt: Math.min(parsed.updatedAt, Date.now() - REFERENCE_OPEN_STALE_MS),
      lastError: false,
    }
    globalReferenceCache.set(globalScopeKey, entry)
    return entry
  } catch {
    return null
  }
}

function persistGlobalCache(storageKey: string, entry: GlobalReferenceCache) {
  if (typeof globalThis.localStorage === 'undefined') return
  try {
    globalThis.localStorage.setItem(
      storageKey,
      JSON.stringify({
        projects: entry.projects,
        rawAgents: entry.rawAgents,
        ...(entry.localTeamPeople?.length ? { localTeamPeople: entry.localTeamPeople } : {}),
        ...(entry.remoteTeamPeople?.length ? { remoteTeamPeople: entry.remoteTeamPeople } : {}),
        updatedAt: entry.updatedAt,
      }),
    )
  } catch {
    // Ignore quota or private-browsing storage errors.
  }
}

function getOrCreateCacheEntry(globalScopeKey: string): GlobalReferenceCache {
  let entry = globalReferenceCache.get(globalScopeKey)
  if (!entry) {
    entry = {
      scopeKey: globalScopeKey,
      projects: [],
      rawAgents: [],
      hasProjects: false,
      hasAgents: false,
      projectsUpdatedAt: 0,
      agentsUpdatedAt: 0,
      updatedAt: 0,
      lastError: false,
    }
    globalReferenceCache.set(globalScopeKey, entry)
  }
  return entry
}

async function refreshGlobalReferences(
  globalScopeKey: string,
  storageKey: string,
  includeAgents: boolean,
  force = false,
  includeRemote = true,
  connection?: string,
): Promise<boolean> {
  const identity = captureChatIdentity()
  const connOpt = connection ? { connection } : {}

  const runProjects = (): Promise<boolean> => {
    if (!force) {
      const existing = inFlightProjectsRefresh.get(globalScopeKey)
      if (existing) return existing
    }
    const p = loadProductProjects(WORK_PROJECTS_ROOT, WORK_PROFILE_ID, { includeOwnSharedProjects: true, ...(connection ? { connection } : {}) })
      .then(crews => {
        if (!isChatIdentityCurrent(identity)) return false
        const entry = getOrCreateCacheEntry(globalScopeKey)
        entry.projects = crews.map(crew => ({
          id: crew.id,
          title: crew.title,
          workspacePath: crew.workspacePath,
          agentWorks: isOwnAgentWorks(crew),
          sharedReadOnly: !!crew.shared && crew.shared.canBuild !== true,
        }))
        entry.hasProjects = true
        entry.projectsUpdatedAt = Date.now()
        entry.updatedAt = Date.now()
        entry.lastError = false
        if (includeAgents) persistGlobalCache(storageKey, entry)
        notifyReferenceCacheListeners()
        return true
      })
      .catch(() => false)
      .finally(() => {
        if (inFlightProjectsRefresh.get(globalScopeKey) === p) {
          inFlightProjectsRefresh.delete(globalScopeKey)
        }
      })
    inFlightProjectsRefresh.set(globalScopeKey, p)
    return p
  }

  const runRemoteAgents = (): void => {
    if (!force && inFlightRemoteAgentsRefresh.has(globalScopeKey)) return
    const rp = api
      .get<{ agents?: DirectoryAgentRow[]; team_people?: DirectoryTeamPersonRow[] }>('/api/agent-directory/remote', {
        skipSessionContext: true,
        params: { view: 'message' },
        ...connOpt,
      })
      .then(res => {
        if (!isChatIdentityCurrent(identity)) return
        const remoteRows = res.data?.agents || []
        const entry = getOrCreateCacheEntry(globalScopeKey)
        const currentLocal = entry.rawAgents.filter(row => !isRemoteDirectoryRow(row))
        entry.rawAgents = mergeDirectoryAgentRows(currentLocal, remoteRows)
        entry.remoteTeamPeople = Array.isArray(res.data?.team_people) ? res.data.team_people : []
        entry.hasAgents = true
        entry.agentsUpdatedAt = Date.now()
        entry.updatedAt = Date.now()
        persistGlobalCache(storageKey, entry)
        notifyReferenceCacheListeners()
      })
      .catch(() => undefined)
      .finally(() => {
        if (inFlightRemoteAgentsRefresh.get(globalScopeKey) === rp) {
          inFlightRemoteAgentsRefresh.delete(globalScopeKey)
        }
      })
    inFlightRemoteAgentsRefresh.set(globalScopeKey, rp)
  }

  const runAgents = (): Promise<boolean> => {
    if (!includeAgents) return Promise.resolve(false)
    if (!force) {
      const existing = inFlightAgentsRefresh.get(globalScopeKey)
      if (existing) return existing
    }
    const p = api
      .get<{ agents?: DirectoryAgentRow[]; team_people?: DirectoryTeamPersonRow[]; this_crew?: string; has_remote?: boolean }>('/api/agent-directory', {
        skipSessionContext: true,
        params: { view: 'message', scope: 'local' },
        ...connOpt,
      })
      .then(res => {
        if (!isChatIdentityCurrent(identity)) return false
        const entry = getOrCreateCacheEntry(globalScopeKey)
        const localRows = res.data?.agents || []
        const hasRemote = res.data?.has_remote === true
        const priorRemote = hasRemote ? entry.rawAgents.filter(isRemoteDirectoryRow) : []
        entry.rawAgents = mergeDirectoryAgentRows(localRows, priorRemote)
        entry.localTeamPeople = Array.isArray(res.data?.team_people) ? res.data.team_people : []
        if (!hasRemote) entry.remoteTeamPeople = []
        entry.hasAgents = true
        entry.agentsUpdatedAt = Date.now()
        entry.updatedAt = Date.now()
        entry.lastError = false
        persistGlobalCache(storageKey, entry)
        notifyReferenceCacheListeners()
        if (hasRemote && (includeRemote || priorRemote.length === 0)) {
          runRemoteAgents()
        }
        return true
      })
      .catch(() => false)
      .finally(() => {
        if (inFlightAgentsRefresh.get(globalScopeKey) === p) {
          inFlightAgentsRefresh.delete(globalScopeKey)
        }
      })
    inFlightAgentsRefresh.set(globalScopeKey, p)
    return p
  }

  const [projectsOk, agentsOk] = await Promise.all([runProjects(), runAgents()])
  if (!isChatIdentityCurrent(identity)) return false
  if (!projectsOk && !agentsOk) {
    const existing = globalReferenceCache.get(globalScopeKey)
    if (!existing || (!existing.hasProjects && !existing.hasAgents)) {
      const entry = getOrCreateCacheEntry(globalScopeKey)
      entry.lastError = true
      notifyReferenceCacheListeners()
    }
    return false
  }
  return true
}

/**
 * Keeps the global `#` project + agent directory cache warm continuously in the background
 * (mounted in ChatInput so it never unmounts when the `#` menu closes).
 */
export function useWarmCrewReferences(projectId?: string) {
  const userID = useAuthStore(state => state.user?.id)
  const workspaceID = useWorkspaceConnectionStore(state => state.activeWorkspaceId)
  const trimmedProjectId = (projectId || '').trim()
  const remoteConnId = trimmedProjectId ? (remoteProjectConnection(trimmedProjectId) || '') : ''
  const globalScopeKey = `${captureChatIdentity()}:${workspaceID}:${remoteConnId}:${userID ?? ''}`
  const storageKey = referenceStorageKey(workspaceID, userID, remoteConnId || undefined)

  useEffect(() => {
    if (!trimmedProjectId) return

    // Defer initial localStorage hydration / background fetch off the tab-switch
    // paint frame so remounting ChatInput stays fast (#7609).
    const warmTimerId = window.setTimeout(() => {
      const existingEntry = hydrateGlobalCache(globalScopeKey, storageKey, true)
      if (!existingEntry || !existingEntry.hasAgents || Date.now() - existingEntry.updatedAt >= REFERENCE_BG_REFRESH_MS / 2) {
        void refreshGlobalReferences(globalScopeKey, storageKey, true, false, true, remoteConnId || undefined)
      }
    }, 0)

    const active = activeWarmersByScope.get(globalScopeKey)
    if (active) {
      active.count += 1
    } else {
      const triggerIfStale = (minAgeMs: number, force = false, includeRemote = true) => {
        const cur = globalReferenceCache.get(globalScopeKey)
        if (force || !cur || !cur.hasAgents || Date.now() - cur.updatedAt >= minAgeMs) {
          void refreshGlobalReferences(globalScopeKey, storageKey, true, force, includeRemote, remoteConnId || undefined)
        }
      }

      const intervalId = window.setInterval(() => {
        if (typeof document !== 'undefined' && document.visibilityState === 'hidden') return
        // Background timer refreshes local rows without hammering WAN /api/agent-directory/remote (#6839);
        // remote rows refresh on cold start, picker open, window focus, or link changes.
        triggerIfStale(REFERENCE_BG_REFRESH_MS / 2, false, false)
      }, REFERENCE_BG_REFRESH_MS)

      const onFocus = () => {
        triggerIfStale(REFERENCE_OPEN_STALE_MS, false)
      }
      const onVisibilityChange = () => {
        if (typeof document !== 'undefined' && document.visibilityState === 'visible') {
          triggerIfStale(REFERENCE_OPEN_STALE_MS, false)
        }
      }
      const onLinksChanged = () => {
        triggerIfStale(0, true)
      }

      window.addEventListener('focus', onFocus)
      document.addEventListener('visibilitychange', onVisibilityChange)
      window.addEventListener(LINKED_PROJECTS_CHANGED_EVENT, onLinksChanged)

      activeWarmersByScope.set(globalScopeKey, {
        count: 1,
        stop: () => {
          window.clearInterval(intervalId)
          window.removeEventListener('focus', onFocus)
          document.removeEventListener('visibilitychange', onVisibilityChange)
          window.removeEventListener(LINKED_PROJECTS_CHANGED_EVENT, onLinksChanged)
        },
      })
    }

    return () => {
      window.clearTimeout(warmTimerId)
      const entry = activeWarmersByScope.get(globalScopeKey)
      if (!entry) return
      entry.count -= 1
      if (entry.count <= 0) {
        entry.stop()
        activeWarmersByScope.delete(globalScopeKey)
      }
    }
  }, [globalScopeKey, storageKey, trimmedProjectId, remoteConnId])
}

function projectGlobalCacheForView(
  entry: GlobalReferenceCache,
  trimmedProjectId: string,
  teamPeople?: TeamTabPerson[],
  viewerUserId?: string,
): { projects: CrewReference[]; agents: CrewReference[] } {
  const dirProjectNames = collectDirectoryProjectNames(entry.rawAgents)
  const projectsById = new Map<string, { label: string; workspacePath: string }>()
  for (const crew of entry.projects) {
    const dirName = dirProjectNames.get(crew.id)
    const label = isPlaceholderProjectTitle(crew.title) && dirName ? dirName : crew.title
    projectsById.set(crew.id, { label, workspacePath: crew.workspacePath })
  }

  const mergedTeamPeople = mergeDirectoryTeamPeople(teamPeople, entry.localTeamPeople, entry.remoteTeamPeople)
  const { agents, linkedCrewIds } = entry.hasAgents || mergedTeamPeople.length > 0
    ? buildDirectoryItems(entry.hasAgents ? entry.rawAgents : [], trimmedProjectId, projectsById, mergedTeamPeople, viewerUserId)
    : { agents: [] as CrewReference[], linkedCrewIds: new Set<string>() }

  const projects: CrewReference[] = entry.hasProjects
    ? entry.projects.map(crew => {
        const dirName = dirProjectNames.get(crew.id)
        const label = isPlaceholderProjectTitle(crew.title) && dirName ? dirName : crew.title
        const matchAliases = dirName && dirName.toLowerCase() !== label.toLowerCase() ? [dirName] : []
        return {
          presetId: `crew:${crew.id}`,
          label,
          secondaryLabel: crew.agentWorks ? AGENTWORKS_SUBTITLE : undefined,
          matchAliases,
          agentWorks: crew.agentWorks,
          workspacePath: crew.workspacePath,
          kind: 'project',
          section: 'projects',
          shared: crew.sharedReadOnly,
          linked: linkedCrewIds.has(crew.id),
        }
      })
    : []

  return { projects, agents }
}

interface CachedProjectAgents {
  status: 'loading' | 'ready' | 'error'
  errorMessage?: string
  agents: CrewReference[]
}

const projectAgentsCache = new Map<string, CachedProjectAgents>()

function buildDrilledProjectAgents(
  rows: DirectoryAgentRow[],
  project: CrewReference,
  targetProjectId: string,
  projectIds?: string[],
): CrewReference[] {
  const matchIds = new Set<string>([targetProjectId, ...(projectIds || [])].map(id => (id || '').trim()).filter(Boolean))
  const out: CrewReference[] = []
  const seenTargets = new Set<string>()
  for (const row of dedupeDirectoryRows(rows)) {
    const rowKind = (row.kind || '').trim()
    if (rowKind === 'crew' || rowKind === 'goal' || rowKind === 'crew_agent') continue
    if (row.hidden === true) continue
    if (!matchIds.has((row.crew_id || '').trim()) && !matchIds.has((row.team_project_id || '').trim())) continue

    const rawTarget = (row.target || row.id || '').trim()
    if (!rawTarget) continue
    const target = project.workspacePath.startsWith('machine:device:')
      ? `${project.workspacePath}:${(row.chat_id || row.conversation_id || rawTarget).trim()}`
      : (project.connectionId && !rawTarget.startsWith('network:')
          ? `network:${project.connectionId}:${rawTarget}`
          : rawTarget)
    const key = target.toLowerCase()
    if (seenTargets.has(key)) continue
    seenTargets.add(key)

    const providerLabel = formatProviderLabel(row.provider)
    const label = cleanAgentDisplayLabel(row, providerLabel)
    const purpose = (row.purpose || row.description || '').trim() || undefined
    const owner = (row.owner || '').trim()
    const badge = rowKind === 'team_agent'
      ? (owner || undefined)
      : (providerLabel || (row.online ? 'Online' : undefined))
    out.push({
      presetId: `agent:${target}`,
      label,
      workspacePath: project.workspacePath,
      target,
      projectId: targetProjectId,
      projectName: project.label,
      agentId: (row.chat_id || target).trim(),
      kind: 'agent',
      section: 'linked',
      secondaryLabel: purpose,
      badge,
      online: row.online === true,
      matchAliases: rowKind === 'team_agent' && owner ? [owner] : [],
    })
  }
  out.sort((a, b) => {
    if (Boolean(a.online) !== Boolean(b.online)) return a.online ? -1 : 1
    return a.label.localeCompare(b.label)
  })
  return out
}

export function CrewReferencePicker({
  ref,
  isOpen,
  onClose,
  onSelectCrew,
  listId,
  onActiveOptionChange,
  searchQuery,
  position,
  excludeWorkspacePath,
  projectId,
  currentConversationKey,
  source,
}: CrewReferencePickerProps) {
  const rowID = (item: CrewReference) => `${listId}-${encodeURIComponent(referenceRowKey(item))}`
  const [selectedPresetId, setSelectedPresetId] = useState<string | null>(null)
  const [drillStateMeta, setDrillStateMeta] = useState<{ project: CrewReference; baseQuery: string } | null>(null)
  const [drillState, setDrillState] = useState<CachedProjectAgents | null>(null)
  const drillProject = drillStateMeta?.project ?? null
  const enterDrill = (project: CrewReference) => setDrillStateMeta({ project, baseQuery: searchQuery.toLowerCase().trim() })
  const exitDrill = () => setDrillStateMeta(null)
  const listRef = useRef<HTMLDivElement>(null)
  const userID = useAuthStore(state => state.user?.id)
  const workspaceID = useWorkspaceConnectionStore(state => state.activeWorkspaceId)
  const connectedConnections = useConnectedWorkStore(state => state.connections)
  const connectedInventory = useConnectedWorkStore(state => state.inventory)
  const trimmedProjectId = (projectId || '').trim()
  const remoteConnId = trimmedProjectId ? (remoteProjectConnection(trimmedProjectId) || '') : ''
  const remoteConn = useMemo(
    () => (remoteConnId ? connectedConnections?.find(c => c.id === remoteConnId) : undefined),
    [connectedConnections, remoteConnId],
  )
  const sshRemoteConnId = isLocalDeployment() && remoteConn?.kind === 'ssh' ? remoteConn.id : ''
  const hubRoute = useMemo(
    () => resolveUnifiedHubRoute(connectedConnections, remoteConnId),
    [connectedConnections, remoteConnId],
  )
  const unifiedDir = useUnifiedDirectory({
    enabled: isOpen && !source,
    route: hubRoute,
  })
  const teamTab = useTeamTab(isOpen && !source ? trimmedProjectId : undefined, remoteConnId || undefined)
  const teamPeople = teamTab.view?.team?.on ? teamTab.view.people : undefined
  const [siblingSshMachines, setSiblingSshMachines] = useState<SiblingSshMachine[]>([])

  useEffect(() => {
    // Only fan out over direct SSH when the company-server unified directory is unavailable (#7456).
    if (!isOpen || !sshRemoteConnId || source || unifiedDir.data) {
      setSiblingSshMachines([])
      return
    }
    let cancelled = false
    void fetchSiblingSshMachines(sshRemoteConnId, connectedConnections)
      .then(result => {
        if (!cancelled) setSiblingSshMachines(result.siblings)
      })
      .catch(() => {
        if (!cancelled) setSiblingSshMachines([])
      })
    return () => {
      cancelled = true
    }
  }, [isOpen, sshRemoteConnId, connectedConnections, source, unifiedDir.data])
  const globalScopeKey = `${captureChatIdentity()}:${workspaceID}:${remoteConnId}:${userID ?? ''}`
  const storageKey = referenceStorageKey(workspaceID, userID, remoteConnId || undefined)
  const scopeKey = `${globalScopeKey}:${trimmedProjectId}:${currentConversationKey ?? ''}`

  useLayoutEffect(() => {
    setSelectedPresetId(null)
  }, [isOpen, searchQuery, scopeKey, drillProject])

  useEffect(() => {
    if (!isOpen) {
      setDrillStateMeta(null)
      setDrillState(null)
    }
  }, [isOpen, scopeKey])

  const [cacheVersion, setCacheVersion] = useState(0)
  useEffect(() => {
    const listener = () => setCacheVersion(v => v + 1)
    referenceCacheListeners.add(listener)
    return () => {
      referenceCacheListeners.delete(listener)
    }
  }, [])

  // Fetch server-decided scoped # mention picker payload for the active project (#7862).
  useEffect(() => {
    if (!isOpen || source || !trimmedProjectId) return
    const existing = mentionPickerCache.get(scopeKey)
    const fresh = existing && existing.status === 'ready' && Date.now() - existing.updatedAt < REFERENCE_OPEN_STALE_MS
    if (fresh || inFlightMentionRefresh.has(scopeKey)) return
    const identity = captureChatIdentity()
    if (!existing) {
      mentionPickerCache.set(scopeKey, { status: 'loading', updatedAt: Date.now() })
      notifyReferenceCacheListeners()
    }
    const connOpt = remoteConnId ? { workspaceConnectionId: remoteConnId } : {}
    const req = api
      .get<{ mention_picker?: MentionPickerPayload }>('/api/agent-directory', {
        skipSessionContext: true,
        params: {
          crew: trimmedProjectId,
          view: 'mention',
          ...(currentConversationKey ? { current_chat: currentConversationKey } : {}),
        },
        ...connOpt,
      })
      .then(res => {
        if (!isChatIdentityCurrent(identity)) return
        const mp = res.data?.mention_picker
        if (mp) {
          mentionPickerCache.set(scopeKey, { status: 'ready', data: mp, updatedAt: Date.now() })
        } else {
          mentionPickerCache.set(scopeKey, { status: 'ready', updatedAt: Date.now() })
        }
        notifyReferenceCacheListeners()
      })
      .catch(() => {
        if (!isChatIdentityCurrent(identity)) return
        const cur = mentionPickerCache.get(scopeKey)
        if (!cur?.data) {
          mentionPickerCache.set(scopeKey, { status: 'error', updatedAt: Date.now() })
          notifyReferenceCacheListeners()
        }
      })
      .finally(() => {
        if (inFlightMentionRefresh.get(scopeKey) === req) {
          inFlightMentionRefresh.delete(scopeKey)
        }
      })
    inFlightMentionRefresh.set(scopeKey, req)
  }, [isOpen, source, trimmedProjectId, scopeKey, remoteConnId, currentConversationKey])

  // On open: render immediately from the global warm cache / localStorage snapshot (0ms),
  // and only trigger a silent background refresh when stale (or on non-project test contexts).
  useEffect(() => {
    if (!isOpen || source) return
    const cached = hydrateGlobalCache(globalScopeKey, storageKey, Boolean(trimmedProjectId))
    const needsAgents = Boolean(trimmedProjectId) && !cached?.hasAgents
    const isStale = !cached || needsAgents || Date.now() - cached.updatedAt >= REFERENCE_OPEN_STALE_MS
    if (!trimmedProjectId) {
      void refreshGlobalReferences(globalScopeKey, storageKey, false, true, true, remoteConnId || undefined)
    } else if (isStale) {
      void refreshGlobalReferences(globalScopeKey, storageKey, true, false, true, remoteConnId || undefined)
    }
  }, [isOpen, globalScopeKey, storageKey, trimmedProjectId, remoteConnId, source])

  const excludedPath = normalizeWorkspacePath(excludeWorkspacePath || '')
  const { allAgents, allProjects, cacheStatus } = useMemo(() => {
    void cacheVersion
    if (!isOpen) {
      return { allAgents: [] as CrewReference[], allProjects: [] as CrewReference[], cacheStatus: 'loading' as const }
    }
    if (source) {
      if (source.status !== 'ready' || !source.data) {
        return { allAgents: [] as CrewReference[], allProjects: [] as CrewReference[], cacheStatus: source.status === 'error' ? ('error' as const) : ('loading' as const) }
      }
      const projected = projectGlobalCacheForView({
        scopeKey: 'source',
        projects: source.data.projects.map(project => ({ id: project.id, title: project.title, workspacePath: project.workspace_path, agentWorks: false, sharedReadOnly: !!project.shared })),
        rawAgents: source.data.agents,
        hasProjects: true,
        hasAgents: true,
        projectsUpdatedAt: 0,
        agentsUpdatedAt: 0,
        updatedAt: 0,
        lastError: false,
      }, source.data.this_project_id || trimmedProjectId)
      return { allAgents: projected.agents, allProjects: projected.projects, cacheStatus: 'ready' as const }
    }
    const entry = hydrateGlobalCache(globalScopeKey, storageKey, Boolean(trimmedProjectId))
    if ((!entry || (!entry.hasProjects && !entry.hasAgents)) && !unifiedDir.data && !teamPeople?.length) {
      return {
        allAgents: [] as CrewReference[],
        allProjects: [] as CrewReference[],
        cacheStatus: entry?.lastError ? ('error' as const) : ('loading' as const),
      }
    }
    const projected = entry && (entry.hasProjects || entry.hasAgents)
      ? projectGlobalCacheForView(entry, trimmedProjectId, teamPeople, userID)
      : teamPeople?.length
        ? { agents: buildDirectoryItems([], trimmedProjectId, undefined, teamPeople, userID).agents, projects: [] as CrewReference[] }
        : { agents: [] as CrewReference[], projects: [] as CrewReference[] }
    const extraProjects: CrewReference[] = []
    if (unifiedDir.data) {
      const seenPaths = new Set(projected.projects.map(p => normalizeWorkspacePath(p.workspacePath)))
      const seenLocalProjectIds = new Set(
        projected.projects
          .filter(p => !p.workspacePath.startsWith('machine:'))
          .map(p => (p.projectId || '').trim())
          .filter(Boolean),
      )
      for (const p of unifiedDir.data.projects) {
        if (!p.project_id) continue
        const wsPath = unifiedProjectWorkspacePath(p)
        const normPath = normalizeWorkspacePath(wsPath)
        if (seenPaths.has(normPath)) continue
        if (p.host_kind === 'server' && seenLocalProjectIds.has(p.project_id)) continue
        seenPaths.add(normPath)
        const machineLabel = (p.machine_name || (p.host_kind === 'server' ? 'Online' : '')).trim() || undefined
        extraProjects.push({
          presetId: p.host_kind === 'device' && p.device_id
            ? `crew:device:${p.device_id}:${p.project_id}`
            : `crew:${p.project_id}`,
          projectId: p.project_id,
          label: (p.name || p.project_id).trim(),
          workspacePath: wsPath,
          machineName: machineLabel,
          secondaryLabel: machineLabel,
          matchAliases: machineLabel ? [machineLabel] : [],
          kind: 'project',
          section: 'projects',
        })
      }
    } else if (isLocalDeployment() && !remoteConnId) {
      for (const conn of connectedConnections || []) {
        if (conn.kind !== 'ssh') continue
        const inv = connectedInventory?.[conn.id]
        if (!inv || !Array.isArray(inv.projects)) continue
        const machineLabel = (conn.name || 'SSH machine').trim()
        for (const p of inv.projects) {
          if (p.kind !== 'crew' || !p.id) continue
          extraProjects.push({
            presetId: `crew:ssh:${conn.id}:${p.id}`,
            projectId: p.id,
            label: (p.name || p.id).trim(),
            workspacePath: `machine:ssh:${conn.id}:${p.id}`,
            connectionId: conn.id,
            machineName: machineLabel,
            secondaryLabel: machineLabel,
            matchAliases: [machineLabel],
            kind: 'project',
            section: 'projects',
          })
        }
      }
    } else if (isLocalDeployment() && sshRemoteConnId && siblingSshMachines.length > 0) {
      for (const sibling of siblingSshMachines) {
        const inv = connectedInventory?.[sibling.connectionId]
        if (!inv || !Array.isArray(inv.projects)) continue
        for (const p of inv.projects) {
          if (p.kind !== 'crew' || !p.id) continue
          extraProjects.push({
            presetId: `crew:device:${sibling.deviceId}:${p.id}`,
            projectId: p.id,
            label: (p.name || p.id).trim(),
            workspacePath: `machine:device:${sibling.deviceId}:${p.id}`,
            connectionId: sibling.connectionId,
            machineName: sibling.machineName,
            secondaryLabel: sibling.machineName,
            matchAliases: [sibling.machineName],
            kind: 'project',
            section: 'projects',
          })
        }
      }
    }
    const mergedProjects = extraProjects.length > 0 ? [...projected.projects, ...extraProjects] : projected.projects
    const visibleProjects = excludedPath
      ? mergedProjects.filter(item => normalizeWorkspacePath(item.workspacePath) !== excludedPath)
      : mergedProjects
    const visibleAgents = currentConversationKey
      ? projected.agents.filter(item => !(item.chatId === currentConversationKey && (!trimmedProjectId || !item.ownerCrewId || item.ownerCrewId === trimmedProjectId)))
      : projected.agents
    return {
      allAgents: visibleAgents,
      allProjects: agentWorksFirst(visibleProjects, item => !!item.agentWorks),
      cacheStatus: 'ready' as const,
    }
  }, [isOpen, cacheVersion, globalScopeKey, storageKey, excludedPath, currentConversationKey, trimmedProjectId, remoteConnId, sshRemoteConnId, siblingSshMachines, connectedConnections, connectedInventory, source, unifiedDir.data, teamPeople, userID])

  const activeMentionPicker = useMemo(() => {
    void cacheVersion
    if (!isOpen) return undefined
    if (source) return source.data?.mention_picker
    if (!trimmedProjectId) return undefined
    return mentionPickerCache.get(scopeKey)?.data
  }, [isOpen, source, trimmedProjectId, scopeKey, cacheVersion])

  const hasAnyAgents = allAgents.length > 0 || Boolean(activeMentionPicker)
  const query = searchQuery.toLowerCase().trim()

  // Support `#project/agent` shortcut syntax in addition to explicit `→` / click drill-down.
  const slashDrill = useMemo(() => {
    if (drillProject || !query.includes('/')) return null
    const slashIdx = query.indexOf('/')
    const projPart = query.slice(0, slashIdx).trim()
    const agentPart = query.slice(slashIdx + 1).trim()
    if (!projPart) return null
    const compactProj = normalizeCompact(projPart)
    const tokensProj = tokenizeQuery(projPart)
    let best: { item: CrewReference; score: number } | null = null
    for (const proj of allProjects) {
      const score = matchItemScore(proj, projPart, compactProj, tokensProj)
      if (score > 0 && (!best || score > best.score)) {
        best = { item: proj, score }
      }
    }
    return best ? { project: best.item, agentQuery: agentPart } : null
  }, [drillProject, query, allProjects])

  const effectiveDrillProject = drillProject || slashDrill?.project || null
  const effectiveDrillProjectId = effectiveDrillProject
    ? (effectiveDrillProject.projectId || effectiveDrillProject.presetId.replace(/^crew:/, ''))
    : ''
  const effectiveDrillQuery = drillStateMeta
    ? (query.includes('/')
        ? query.slice(query.indexOf('/') + 1).trim()
        : (drillStateMeta.baseQuery && query.startsWith(drillStateMeta.baseQuery)
            ? query.slice(drillStateMeta.baseQuery.length).trim()
            : query))
    : (slashDrill?.agentQuery ?? '')

  // Fetch agents for the drilled project when entering drill-down.
  useEffect(() => {
    if (!isOpen || !effectiveDrillProject || !effectiveDrillProjectId) {
      setDrillState(null)
      return
    }
    // A server-narrowed list already holds every agent it may offer; never widen it with the viewer's own directory.
    if (source) {
      setDrillState({ status: 'ready', agents: allAgents.filter(agent => agent.projectId === effectiveDrillProjectId) })
      return
    }
    const drillConnId = effectiveDrillProject.connectionId || remoteConnId || undefined
    const drillWorkspace = (effectiveDrillProject.workspacePath || '').trim()
    const cacheKey = `${scopeKey}:${drillConnId || ''}:${drillWorkspace}:${effectiveDrillProjectId}`
    const cached = projectAgentsCache.get(cacheKey)
    const isCrossMachineDrill = drillWorkspace.startsWith('machine:')

    // Serve drill-down agents directly from the unified SWR directory when present (0ms, works with Mac off, #7456).
    if (unifiedDir.data) {
      const drillNode = parseUnifiedNodeFromWorkspacePath(drillWorkspace, effectiveDrillProjectId)
      if (drillNode) {
        const drillKey = unifiedNodeKey(drillNode)
        const unifiedAgents: CrewReference[] = unifiedDir.data.agents
          .filter(ag => unifiedNodeKey({ host_kind: ag.host_kind, device_id: ag.device_id, project_id: ag.project_id }) === drillKey)
          .map(ag => {
            const selector = (ag.conversation_id || ag.device_tab || ag.agent_id || ag.target).trim()
            const target = drillWorkspace.startsWith('machine:device:')
              ? `${drillWorkspace}:${selector}`
              : (ag.target || selector)
            return {
              presetId: `agent:${target}`,
              label: (ag.name || ag.agent_id).trim(),
              workspacePath: drillWorkspace,
              target,
              projectId: effectiveDrillProjectId,
              projectName: effectiveDrillProject.label,
              agentId: selector,
              kind: 'agent' as const,
              section: 'linked' as const,
              secondaryLabel: ag.purpose,
              badge: ag.online ? 'Online' : undefined,
              online: ag.online === true,
              matchAliases: [],
            }
          })
        const projectInUnified = unifiedDir.data.projects.some(p => unifiedNodeKey(p) === drillKey)
        if (unifiedAgents.length > 0 || (isCrossMachineDrill && projectInUnified)) {
          unifiedAgents.sort((a, b) => {
            if (Boolean(a.online) !== Boolean(b.online)) return a.online ? -1 : 1
            return a.label.localeCompare(b.label)
          })
          const ready: CachedProjectAgents = { status: 'ready', agents: unifiedAgents }
          projectAgentsCache.set(cacheKey, ready)
          setDrillState(ready)
          return
        }
      }
    }
    const preloaded = allAgents.filter(a => {
      if (a.projectId !== effectiveDrillProjectId) return false
      if (isCrossMachineDrill) {
        if (a.workspacePath && a.workspacePath === drillWorkspace) return true
        if (drillWorkspace.startsWith('machine:ssh:') && effectiveDrillProject.connectionId) {
          return Boolean(a.target?.startsWith(`network:${effectiveDrillProject.connectionId}:`))
        }
        return false
      }
      if (a.workspacePath?.startsWith('machine:')) return false
      if (a.connectionId && a.connectionId !== (remoteConnId || '')) return false
      return true
    })
    if (cached && cached.status === 'ready') {
      setDrillState(cached)
    } else if (preloaded.length > 0) {
      setDrillState({ status: 'ready', agents: preloaded })
    } else {
      setDrillState({ status: 'loading', agents: cached?.agents ?? [] })
    }
    let cancelled = false
    const identity = captureChatIdentity()
    const drillConnOpt = drillConnId ? { connection: drillConnId } : {}
    void api
      .get<{ agents?: DirectoryAgentRow[]; this_project_ids?: string[]; has_remote?: boolean }>('/api/agent-directory', {
        skipSessionContext: true,
        params: { view: 'message', crew: effectiveDrillProjectId, scope: 'local' },
        ...drillConnOpt,
      })
      .then(res => {
        if (cancelled || !isChatIdentityCurrent(identity)) return
        const localRows = res.data?.agents || []
        const thisProjectIds = res.data?.this_project_ids
        const agents = buildDrilledProjectAgents(
          localRows,
          effectiveDrillProject,
          effectiveDrillProjectId,
          thisProjectIds,
        )
        const ready: CachedProjectAgents = { status: 'ready', agents }
        projectAgentsCache.set(cacheKey, ready)
        setDrillState(ready)
        if (res.data?.has_remote === true) {
          void api
            .get<{ agents?: DirectoryAgentRow[]; this_project_ids?: string[] }>('/api/agent-directory/remote', {
              skipSessionContext: true,
              params: { view: 'message', crew: effectiveDrillProjectId },
              ...drillConnOpt,
            })
            .then(remoteRes => {
              if (cancelled || !isChatIdentityCurrent(identity)) return
              const remoteRows = remoteRes.data?.agents || []
              if (remoteRows.length === 0) return
              const mergedRows = mergeDirectoryAgentRows(localRows, remoteRows)
              const mergedAgents = buildDrilledProjectAgents(
                mergedRows,
                effectiveDrillProject,
                effectiveDrillProjectId,
                remoteRes.data?.this_project_ids || thisProjectIds,
              )
              const mergedReady: CachedProjectAgents = { status: 'ready', agents: mergedAgents }
              projectAgentsCache.set(cacheKey, mergedReady)
              setDrillState(mergedReady)
            })
            .catch(() => undefined)
        }
      })
      .catch((cause: unknown) => {
        if (cancelled || !isChatIdentityCurrent(identity)) return
        const err = cause as { response?: { status?: number; data?: { message?: string; error?: string } } }
        const status = err?.response?.status
        const msg = status === 404 || status === 403
          ? `You can't browse agents in ${effectiveDrillProject.label}. Ask the project owner to share it, or pick another project.`
          : (err?.response?.data?.message || `Could not load agents in ${effectiveDrillProject.label}.`)
        setDrillState({ status: 'error', errorMessage: msg, agents: [] })
      })
    return () => {
      cancelled = true
    }
  }, [isOpen, scopeKey, effectiveDrillProject, effectiveDrillProjectId, source, unifiedDir.data])

  const { groups, flatItems } = useMemo(() => {
    if (effectiveDrillProject) {
      const candidates = drillState?.agents || []
      let rows: CrewReference[]
      if (!effectiveDrillQuery) {
        rows = candidates
      } else {
        const compactQ = normalizeCompact(effectiveDrillQuery)
        const tokensQ = tokenizeQuery(effectiveDrillQuery)
        const scored: Array<{ item: CrewReference; score: number }> = []
        for (const item of candidates) {
          const score = matchItemScore(item, effectiveDrillQuery, compactQ, tokensQ)
          if (score > 0) scored.push({ item, score })
        }
        rows = sortScoredItems(scored)
      }
      return {
        groups: rows.length > 0 ? [{ key: 'linked' as ReferenceSectionKey, title: effectiveDrillProject.label, items: rows }] : [],
        flatItems: rows,
      }
    }

    if (!effectiveDrillProject && activeMentionPicker) {
      return buildGroupsFromMentionPicker(activeMentionPicker, query)
    }

    const compactQuery = query ? normalizeCompact(query) : ''
    const queryTokens = query ? tokenizeQuery(query) : []

    const scoredGroups: Array<{ key: ReferenceSectionKey; title: string; items: CrewReference[]; bestScore: number; orderIndex: number }> = []

    for (let orderIndex = 0; orderIndex < SECTION_ORDER.length; orderIndex++) {
      const section = SECTION_ORDER[orderIndex]
      // Keep the empty `#` list compact:
      // - Standalone Connected CLIs are hidden at rest and appear as soon as you type.
      // - Other projects' agents are reachable via `Projects -> agents ›` or by typing.
      if (!query && section.key === 'cli') continue
      if (!query && section.key === 'linked' && allProjects.length > 0) continue
      const candidates =
        section.key === 'projects'
          ? allProjects
          : allAgents.filter(item => item.section === section.key)
      if (candidates.length === 0) continue

      let rows: CrewReference[]
      let bestScore = 0
      if (!query) {
        rows = candidates
      } else {
        const scored: Array<{ item: CrewReference; score: number }> = []
        for (const item of candidates) {
          const score = matchItemScore(item, query, compactQuery, queryTokens)
          if (score > 0) {
            scored.push({ item, score })
            if (score > bestScore) bestScore = score
          }
        }
        if (scored.length === 0) continue
        rows = sortScoredItems(scored)
      }

      scoredGroups.push({ key: section.key, title: section.title, items: rows, bestScore, orderIndex })
    }

    if (query) {
      scoredGroups.sort((a, b) => (b.bestScore - a.bestScore) || (a.orderIndex - b.orderIndex))
    }

    const builtGroups = scoredGroups.map(({ key, title, items }) => ({ key, title, items }))
    const builtFlat = scoredGroups.flatMap(group => group.items)

    return { groups: builtGroups, flatItems: builtFlat }
  }, [effectiveDrillProject, effectiveDrillQuery, drillState?.agents, allAgents, allProjects, query, activeMentionPicker])

  // Always highlight the top visible match so Enter / Tab select immediately
  // and arrow keys (or Ctrl+N / Ctrl+P) move straight down the list.
  const explicitIndex = flatItems.findIndex(item => referenceRowKey(item) === selectedPresetId)
  const selectedIndex = explicitIndex >= 0 ? explicitIndex : flatItems.length > 0 ? 0 : -1
  const selectedItem = flatItems[selectedIndex]
  const activeOption = isOpen && selectedItem ? rowID(selectedItem) : undefined
  useLayoutEffect(() => {
    onActiveOptionChange(activeOption)
  }, [activeOption, onActiveOptionChange])
  useEffect(() => {
    if (selectedIndex >= 0) {
      listRef.current?.querySelectorAll<HTMLElement>('[role="option"]')[selectedIndex]?.scrollIntoView({ block: 'nearest' })
    }
  }, [activeOption, selectedIndex])

  const [fetchedSearchHint, setFetchedSearchHint] = useState<{ query: string; status: 'loading' | 'ready'; hint?: MentionPickerSearchHint } | null>(null)
  const [linkingHintProject, setLinkingHintProject] = useState(false)

  useEffect(() => {
    if (!isOpen || source || !trimmedProjectId || !query || flatItems.length > 0 || !activeMentionPicker) {
      setFetchedSearchHint(null)
      return
    }
    let cancelled = false
    setFetchedSearchHint({ query, status: 'loading' })
    const timer = window.setTimeout(() => {
      const connOpt = remoteConnId ? { workspaceConnectionId: remoteConnId } : {}
      void api
        .get<{ mention_picker?: MentionPickerPayload }>('/api/agent-directory', {
          skipSessionContext: true,
          params: {
            crew: trimmedProjectId,
            view: 'mention',
            query,
            ...(currentConversationKey ? { current_chat: currentConversationKey } : {}),
          },
          ...connOpt,
        })
        .then(res => {
          if (cancelled) return
          setFetchedSearchHint({ query, status: 'ready', hint: res.data?.mention_picker?.search_hint })
        })
        .catch(() => {
          if (cancelled) return
          setFetchedSearchHint({ query, status: 'ready', hint: undefined })
        })
    }, 150)
    return () => {
      cancelled = true
      window.clearTimeout(timer)
    }
  }, [isOpen, source, trimmedProjectId, query, flatItems.length, activeMentionPicker, remoteConnId, currentConversationKey])

  const effectiveSearchHint =
    query && flatItems.length === 0
      ? (source ? activeMentionPicker?.search_hint : fetchedSearchHint?.query === query ? fetchedSearchHint.hint : undefined)
      : undefined
  const searchHintLoading =
    !source && Boolean(query && flatItems.length === 0 && activeMentionPicker && fetchedSearchHint?.query === query && fetchedSearchHint.status === 'loading')

  const handleOpenTeamLinkedProjects = () => {
    if (!trimmedProjectId) return
    onClose()
    window.dispatchEvent(new CustomEvent('agentworks:open-team-linked-projects', { detail: { projectId: trimmedProjectId } }))
  }

  const handleLinkFromSearchHint = async (hint: MentionPickerSearchHint) => {
    if (!trimmedProjectId || !hint.workspace_path || linkingHintProject) return
    setLinkingHintProject(true)
    try {
      const connOpt = remoteConnId ? { workspaceConnectionId: remoteConnId } : {}
      await api.post(
        `/api/crews/${encodeURIComponent(trimmedProjectId)}/linked-projects`,
        { workspace_path: hint.workspace_path },
        { skipSessionContext: true, ...connOpt },
      )
      setFetchedSearchHint(null)
      clearCrewReferenceCache()
    } finally {
      setLinkingHintProject(false)
    }
  }

  const loadingReferences = effectiveDrillProject
    ? (!drillState || drillState.status === 'loading')
    : activeMentionPicker
      ? false
      : cacheStatus === 'loading'
  const loadError = effectiveDrillProject ? drillState?.status === 'error' : activeMentionPicker ? false : cacheStatus === 'error'
  const nothingMatches = !effectiveDrillProject && isOpen && !loadError && !loadingReferences && !!query && flatItems.length === 0 && !effectiveSearchHint && !searchHintLoading

  // Keyboard-first picker: Enter / Tab pick the active row, arrows & Ctrl+N/P
  // wrap through matches, ArrowRight drills into a project's agents, ArrowLeft
  // returns to the root list, and Escape backs out or dismisses.
  useImperativeHandle(ref, () => ({
    handleKeyDown(event) {
      if (!isOpen || nothingMatches) return false
      const ctrlNav = isCtrlNavKey(event)
      if (ctrlNav && flatItems.length > 0) {
        const delta = ctrlNav === 'down' ? 1 : -1
        const next = selectedIndex < 0 ? 0 : (selectedIndex + delta + flatItems.length) % flatItems.length
        setSelectedPresetId(referenceRowKey(flatItems[next]))
        return true
      }
      if (!isPlainPickerKey(event)) return false
      if (event.key === 'Escape') {
        if (drillProject) {
          exitDrill()
          return true
        }
        onClose()
        return true
      }
      if (event.key === 'ArrowLeft' && drillProject) {
        exitDrill()
        return true
      }
      if (event.key === 'ArrowRight' && !effectiveDrillProject && selectedItem?.kind === 'project') {
        enterDrill(selectedItem)
        return true
      }
      if ((event.key === 'Enter' || event.key === 'Tab') && selectedItem) {
        onSelectCrew(selectedItem)
        return true
      }
      if ((event.key === 'ArrowDown' || event.key === 'ArrowUp') && flatItems.length > 0) {
        const delta = event.key === 'ArrowDown' ? 1 : -1
        const next = selectedIndex < 0 ? 0 : (selectedIndex + delta + flatItems.length) % flatItems.length
        setSelectedPresetId(referenceRowKey(flatItems[next]))
        return true
      }
      return false
    },
  }))

  useEffect(() => {
    if (nothingMatches) onClose()
  }, [nothingMatches, onClose])

  if (!isOpen || nothingMatches) return null

  const showSectionHeaders = !effectiveDrillProject && hasAnyAgents
  const activePreview = selectedItem
    ? selectedItem.kind === 'agent'
      ? selectedItem.secondaryLabel || (effectiveDrillProject ? `Agent in ${effectiveDrillProject.label} (this turn only)` : '')
      : selectedItem.agentWorks
        ? AGENTWORKS_SUBTITLE
        : selectedItem.linked
          ? (selectedItem.machineName ? `${selectedItem.machineName} · Linked project · → to pick one agent` : 'Linked project · → to pick one agent')
          : selectedItem.shared
            ? 'Shared project · → to pick one agent'
            : selectedItem.machineName
              ? `${selectedItem.machineName} · Whole project · → to pick one agent`
              : selectedItem.secondaryLabel || 'Whole project · → to pick one agent'
    : ''

  return (
    <div
      onMouseDown={e => e.preventDefault()}
      className="fixed z-50 w-[min(380px,calc(100vw-16px))] rounded-xl border border-border bg-popover p-1.5 text-popover-foreground shadow-xl"
      style={{ bottom: `${position.bottom}px`, left: `${position.left}px` }}
    >
      {effectiveDrillProject && (
        <div className="mb-1 flex items-center justify-between gap-2 border-b border-border/60 px-2 pb-1.5 pt-0.5">
          <div className="flex min-w-0 items-center gap-1.5">
            {drillProject && (
              <button
                type="button"
                onMouseDown={e => e.preventDefault()}
                onClick={exitDrill}
                className="shrink-0 rounded px-1.5 py-0.5 text-[11.5px] text-muted-foreground hover:bg-accent hover:text-foreground"
                title="Back to all references (←)"
              >
                ← Back
              </button>
            )}
            <span className="truncate text-xs font-medium text-foreground">
              {effectiveDrillProject.label}
            </span>
          </div>
          <button
            type="button"
            onMouseDown={e => e.preventDefault()}
            onClick={() => onSelectCrew(effectiveDrillProject)}
            className="shrink-0 rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-accent hover:text-foreground"
            title="Tag the whole project (files, database, and all agents) for this turn"
          >
            Whole project
          </button>
        </div>
      )}

      {/* List */}
      <div ref={listRef} id={listId} role="listbox" aria-label="References" className="max-h-72 overflow-y-auto">
        {flatItems.length === 0 ? (
          effectiveSearchHint ? (
            <div className="flex items-center justify-between gap-2 rounded-lg px-2.5 py-2 text-xs text-foreground" data-mention-search-hint>
              <span className="min-w-0 flex-1">
                <span className="font-medium">{effectiveSearchHint.agent_name}</span> is in{' '}
                <span className="font-medium">{effectiveSearchHint.project_name}</span>.{' '}
                {effectiveSearchHint.can_link
                  ? `Link ${effectiveSearchHint.project_name} to use it here`
                  : `Ask ${effectiveSearchHint.owner_name || 'the project owner'} to link it`}
              </span>
              {effectiveSearchHint.can_link && effectiveSearchHint.workspace_path && (
                <button
                  type="button"
                  disabled={linkingHintProject}
                  onMouseDown={e => e.preventDefault()}
                  onClick={() => void handleLinkFromSearchHint(effectiveSearchHint)}
                  className="shrink-0 rounded bg-primary px-2 py-1 text-[11px] font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
                >
                  {linkingHintProject ? 'Linking…' : 'Link'}
                </button>
              )}
            </div>
          ) : (
            <div className="px-2.5 py-3.5 text-center text-xs text-muted-foreground">
              {loadingReferences || searchHintLoading
                ? effectiveDrillProject
                  ? `Loading agents in ${effectiveDrillProject.label}…`
                  : 'Loading… You can still send.'
                : loadError
                  ? (effectiveDrillProject && drillState?.errorMessage) || 'Could not load references. You can still send.'
                  : effectiveDrillProject
                    ? effectiveDrillQuery
                      ? `No matching agents in ${effectiveDrillProject.label}.`
                      : `No selectable agents in ${effectiveDrillProject.label}.`
                    : 'No available references. You can still send.'}
            </div>
          )
        ) : (
          groups.map((group, groupIndex) => (
            <div key={group.key}>
              {showSectionHeaders && (
                <div
                  className={`px-2.5 pt-1.5 pb-1 text-[11px] font-medium text-muted-foreground/80 ${
                    groupIndex > 0 ? 'mt-1 border-t border-border/60 pt-2' : ''
                  }`}
                >
                  {group.title}
                </div>
              )}
              {group.items.map(item => {
                const isSelected = selectedItem === item
                const rightMeta =
                  item.kind === 'agent' || item.kind === 'person'
                    ? item.badge
                    : item.machineName
                      ? (item.linked ? `${item.machineName} · Linked` : item.machineName)
                      : item.linked
                        ? 'Linked'
                        : item.shared
                          ? 'Shared'
                          : undefined
                const tooltip =
                  item.kind === 'agent' || item.kind === 'person'
                    ? [item.label, item.badge, item.secondaryLabel, item.kind === 'agent' ? item.target : ''].filter(Boolean).join('\n')
                    : [item.secondaryLabel, item.shared ? 'Shared with you · Open from Artifacts' : '', item.workspacePath]
                        .filter(Boolean)
                        .join('\n') || item.label
                const row = (
                  <div
                    key={item.presetId}
                    id={rowID(item)}
                    role="option"
                    aria-label={item.label}
                    aria-selected={isSelected}
                    title={item.listed ? undefined : tooltip}
                    className={`flex cursor-pointer items-center gap-2.5 rounded-lg px-2.5 py-1.5 text-[13px] transition-colors ${
                      isSelected
                        ? 'bg-accent text-foreground'
                        : 'text-foreground hover:bg-accent/50'
                    }`}
                    onMouseDown={e => e.preventDefault()}
                    onClick={() => onSelectCrew(item)}
                  >
                    {item.kind === 'project' ? (
                      item.agentWorks ? (
                        <AgentWorksIcon />
                      ) : (
                        <EntityIdentityIcon icon={item.icon} label={item.label} />
                      )
                    ) : (
                      <span
                        aria-hidden="true"
                        className={`relative inline-flex h-4 w-4 shrink-0 items-center justify-center ${
                          isSelected ? 'text-foreground' : 'text-muted-foreground'
                        }`}
                      >
                        {item.section === 'team' ? (
                          <Users className="h-3.5 w-3.5" />
                        ) : (
                          <AgentFace icon={item.listed?.icon} className="h-4 w-4 text-sm"><Bot className="h-3.5 w-3.5" /></AgentFace>
                        )}
                        {item.online && (
                          <span className="absolute -bottom-0.5 -right-0.5 h-1.5 w-1.5 rounded-full bg-[hsl(var(--success))] ring-1 ring-popover" />
                        )}
                      </span>
                    )}
                    <div className="flex min-w-0 flex-1 items-center gap-2">
                      <span className="truncate font-medium">{item.label}</span>
                      {item.disambiguator && (
                        <span
                          className="shrink-0 rounded-full border border-border/70 bg-background/70 px-1.5 py-0 text-[10px] font-normal text-muted-foreground"
                          data-reference-disambiguator
                        >
                          {item.disambiguator}
                        </span>
                      )}
                      {rightMeta && (
                        <span title={item.machineName}
                          className={`ml-auto max-w-[120px] truncate text-right text-[11.5px] text-muted-foreground/80 ${item.machineName ? 'min-w-0 flex-1' : 'shrink-0'}`}>
                          {rightMeta}
                        </span>
                      )}
                      {item.listed && <AgentPlaceIcon agent={item.listed} className="h-3 w-3" />}
                    </div>
                    {item.kind === 'project' ? (
                      <button
                        type="button"
                        onMouseDown={e => e.preventDefault()}
                        onClick={e => {
                          e.stopPropagation()
                          enterDrill(item)
                        }}
                        aria-label={`Browse agents in ${item.label}`}
                        title={`Pick a specific agent in ${item.label} (→)`}
                        className={`shrink-0 rounded px-1.5 py-0.5 text-[11px] transition-colors ${
                          isSelected
                            ? 'bg-background/80 text-foreground hover:bg-background'
                            : 'text-muted-foreground/80 hover:bg-background/60 hover:text-foreground'
                        }`}
                      >
                        agents ›
                      </button>
                    ) : (
                      isSelected && (
                        <span className="shrink-0 text-[11px] text-muted-foreground">↵</span>
                      )
                    )}
                  </div>
                )
                return item.listed ? <AgentCardOnHover key={item.presetId} agent={item.listed}>{row}</AgentCardOnHover> : row
              })}
            </div>
          ))
        )}
      </div>
      {flatItems.length > 0 && loadingReferences && (
        <div className="mt-1 border-t border-border/60 px-2.5 pt-1 text-[11px] text-muted-foreground" role="status">
          Loading…
        </div>
      )}

      {!effectiveDrillProject && activeMentionPicker?.footer_hint && (
        <div className="mt-1 border-t border-border/60 px-2.5 pt-1.5 pb-1 text-[11.5px]" data-mention-footer-hint>
          {activeMentionPicker.can_link ? (
            <button
              type="button"
              onMouseDown={e => e.preventDefault()}
              onClick={handleOpenTeamLinkedProjects}
              className="w-full text-left text-muted-foreground hover:text-primary"
            >
              {activeMentionPicker.footer_hint}
            </button>
          ) : (
            <span className="text-muted-foreground/80">{activeMentionPicker.footer_hint}</span>
          )}
        </div>
      )}

      {/* Calm footer: active item preview + quiet key hints */}
      <div className="mt-1 flex items-center justify-between gap-3 border-t border-border/60 px-2.5 pt-1.5 pb-0.5 text-[11px] text-muted-foreground/80">
        <span className="min-w-0 flex-1 truncate text-muted-foreground" data-reference-preview>
          {activePreview}
        </span>
        <span className="shrink-0 text-muted-foreground/70">
          {effectiveDrillProject ? '↑↓ · ↵ select · ← back · esc' : '↑↓ · ↵ / tab · → agents · esc'}
        </span>
      </div>
    </div>
  )
}

export default CrewReferencePicker
