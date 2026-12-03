import { useState, useEffect, useLayoutEffect, useRef, useMemo, useImperativeHandle, type Ref } from 'react'
import { Bot, Users } from 'lucide-react'
import api from '../services/api'
import { useAuthStore } from '../stores/useAuthStore'
import { useWorkspaceConnectionStore } from '../stores/useWorkspaceConnectionStore'
import { captureChatIdentity, isChatIdentityCurrent } from '../utils/chatIdentity'
import { loadProductProjects } from '../platform/chat/productProjects'
import { WORK_PROFILE_ID, WORK_PROJECTS_ROOT } from '../products/work/workData'
import { EntityIdentityIcon } from './ui/EntityIdentityIcon'
import { AGENTWORKS_SUBTITLE, AgentWorksIcon, agentWorksFirst, isOwnAgentWorks } from './ui/AgentWorksIdentity'
import { isPlainPickerKey } from '../utils/composerReferences'
import { normalizeWorkspacePath } from '../utils/workspacePathUtils'
import { LINKED_PROJECTS_CHANGED_EVENT } from '../products/work/WorkLinkedProjectsPanel'

type ReferenceSectionKey = 'this_project' | 'team' | 'linked' | 'projects'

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
  /** Stable agent identifier (chat_id / target) for saving a specific-agent link. */
  agentId?: string
  /** Conversation key for filtering out the current chat at render time. */
  chatId?: string
  /** Owning project ID for filtering out the current chat at render time. */
  ownerCrewId?: string
  kind: 'agent' | 'project'
  section: ReferenceSectionKey
  icon?: string
  secondaryLabel?: string
  badge?: string
  shared?: boolean
  linked?: boolean
  online?: boolean
  /** Extra identity strings matched during search (e.g. teammate owner, linked project name, renamed project title). */
  matchAliases?: string[]
  /** The person's own AgentWorks (server role "agentworks"): own icon, listed first. */
  agentWorks?: boolean
}

interface DirectoryAgentRow {
  id?: string
  target?: string
  kind?: string
  name?: string
  label?: string
  agent_name?: string
  owner?: string
  team_name?: string
  team_project_id?: string
  crew_id?: string
  crew_name?: string
  chat_id?: string
  purpose?: string
  description?: string
  group?: string
  parent?: string
  provider?: string
  online?: boolean
  hidden?: boolean
  yours?: boolean
}

const SECTION_ORDER: Array<{ key: ReferenceSectionKey; title: string }> = [
  { key: 'this_project', title: 'This project' },
  { key: 'team', title: 'Team' },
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

function buildDirectoryItems(
  rows: DirectoryAgentRow[],
  thisCrewId: string,
  projectsById?: Map<string, { label: string; workspacePath: string }>,
): { agents: CrewReference[]; linkedCrewIds: Set<string> } {
  const linkedCrewIds = new Set<string>()
  const agents: CrewReference[] = []
  const seenTargets = new Set<string>()

  for (const row of rows) {
    const rowKind = (row.kind || '').trim()
    if (rowKind === 'crew') {
      if (row.crew_id && row.crew_id !== thisCrewId) linkedCrewIds.add(row.crew_id)
      continue
    }
    if (rowKind === 'goal' || rowKind === 'relay' || rowKind === 'crew_agent') continue
    if (row.hidden === true) continue

    const target = (row.target || row.id || '').trim()
    if (!target) continue
    const targetKey = target.toLowerCase()
    if (seenTargets.has(targetKey)) continue
    seenTargets.add(targetKey)

    const providerName = formatProviderLabel(row.provider)
    const label = cleanAgentDisplayLabel(row, providerName)
    const rowCrewId = (row.crew_id || '').trim()
    let section: ReferenceSectionKey = 'linked'
    if (rowKind === 'team_agent') {
      section = 'team'
    } else if (thisCrewId && rowCrewId === thisCrewId) {
      section = 'this_project'
    }

    const purpose = (row.purpose || row.description || '').trim()
    const owner = (row.owner || '').trim()
    const teamName = (row.team_name || '').trim()
    const projMeta = rowCrewId ? projectsById?.get(rowCrewId) : undefined
    const rawCrewName = (row.crew_name || '').trim()
    const crewName = (!isPlaceholderProjectTitle(projMeta?.label) ? (projMeta?.label ?? '') : (rawCrewName || projMeta?.label || '')).trim()

    const badge =
      section === 'team'
        ? owner || undefined
        : section === 'linked'
          ? crewName || providerName || undefined
          : undefined

    let secondaryLabel: string | undefined
    if (section === 'this_project') {
      secondaryLabel = purpose || (row.group ? `Group: ${row.group}` : undefined)
    } else if (section === 'team') {
      secondaryLabel = purpose || (teamName ? `${teamName} team` : undefined)
    } else {
      secondaryLabel = purpose || crewName || providerName || undefined
    }
    const matchAliases: string[] = []
    if (section === 'team') {
      if (owner && !row.yours) matchAliases.push(owner)
      if (teamName) matchAliases.push(teamName)
    } else if (section === 'linked') {
      if (crewName) matchAliases.push(crewName)
      if (rawCrewName && rawCrewName !== crewName) matchAliases.push(rawCrewName)
    }

    const isOtherProjectAgent = section === 'linked' && Boolean(rowCrewId) && rowCrewId !== thisCrewId
    agents.push({
      presetId: `agent:${target}`,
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

  // Within each agent section: online first, then alphabetical.
  const sectionRank: Record<ReferenceSectionKey, number> = {
    this_project: 0,
    team: 1,
    linked: 2,
    projects: 3,
  }
  agents.sort((a, b) => {
    if (a.section !== b.section) return sectionRank[a.section] - sectionRank[b.section]
    if (Boolean(a.online) !== Boolean(b.online)) return a.online ? -1 : 1
    return a.label.localeCompare(b.label)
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
}

interface CachedReferences {
  scopeKey: string
  projects: CrewReference[]
  agents: CrewReference[]
  updatedAt: number
}

const REFERENCE_BG_REFRESH_MS = 60_000
const referenceCacheByScope = new Map<string, CachedReferences>()
const inFlightReferenceRefresh = new Map<string, Promise<CachedReferences | null>>()

async function fetchScopeReferences(
  cacheScopeKey: string,
  trimmedProjectId: string,
  force = false,
): Promise<CachedReferences | null> {
  if (!force) {
    const existing = inFlightReferenceRefresh.get(cacheScopeKey)
    if (existing) return existing
  }

  const promise = (async (): Promise<CachedReferences | null> => {
    const projectsPromise = loadProductProjects(WORK_PROJECTS_ROOT, WORK_PROFILE_ID, { includeOwnSharedProjects: true })
    const agentsPromise = trimmedProjectId
      ? api
          .get<{ agents?: DirectoryAgentRow[]; this_crew?: string }>('/api/agent-directory', {
            skipSessionContext: true,
            params: { view: 'message' },
          })
          .then(res => res.data)
      : Promise.resolve(null)

    const [projRes, agentRes] = await Promise.allSettled([projectsPromise, agentsPromise])
    const projectsOk = projRes.status === 'fulfilled'
    const directoryOk = agentRes.status === 'fulfilled' && agentRes.value != null
    if (!projectsOk && !directoryOk) return null

    const rawDirRows = directoryOk ? (agentRes.value?.agents || []) : []
    const dirProjectNames = collectDirectoryProjectNames(rawDirRows)

    const projectsById = new Map<string, { label: string; workspacePath: string }>()
    if (projectsOk) {
      for (const crew of projRes.value) {
        const dirName = dirProjectNames.get(crew.id)
        const label = isPlaceholderProjectTitle(crew.title) && dirName ? dirName : crew.title
        projectsById.set(crew.id, { label, workspacePath: crew.workspacePath })
      }
    }

    const { agents, linkedCrewIds } = directoryOk
      ? buildDirectoryItems(
          rawDirRows,
          agentRes.value?.this_crew || trimmedProjectId,
          projectsById,
        )
      : { agents: [] as CrewReference[], linkedCrewIds: new Set<string>() }

    const projects: CrewReference[] = projectsOk
      ? projRes.value.map(crew => {
          const dirName = dirProjectNames.get(crew.id)
          const label = isPlaceholderProjectTitle(crew.title) && dirName ? dirName : crew.title
          const agentWorks = isOwnAgentWorks(crew)
          const matchAliases = dirName && dirName.toLowerCase() !== label.toLowerCase() ? [dirName] : []
          return {
            presetId: `crew:${crew.id}`,
            label,
            secondaryLabel: agentWorks ? AGENTWORKS_SUBTITLE : undefined,
            matchAliases,
            agentWorks,
            workspacePath: crew.workspacePath,
            kind: 'project',
            section: 'projects',
            shared: !!crew.shared && crew.shared.canBuild !== true,
            linked: linkedCrewIds.has(crew.id),
          }
        })
      : []

    const entry: CachedReferences = { scopeKey: cacheScopeKey, projects, agents, updatedAt: Date.now() }
    referenceCacheByScope.set(cacheScopeKey, entry)
    return entry
  })().finally(() => {
    if (inFlightReferenceRefresh.get(cacheScopeKey) === promise) {
      inFlightReferenceRefresh.delete(cacheScopeKey)
    }
  })

  inFlightReferenceRefresh.set(cacheScopeKey, promise)
  return promise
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
  for (const row of rows) {
    const rowKind = (row.kind || '').trim()
    if (rowKind === 'crew' || rowKind === 'goal' || rowKind === 'relay' || rowKind === 'crew_agent') continue
    if (row.hidden === true) continue
    if (!matchIds.has((row.crew_id || '').trim()) && !matchIds.has((row.team_project_id || '').trim())) continue

    const target = (row.target || row.id || '').trim()
    if (!target) continue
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
  const trimmedProjectId = (projectId || '').trim()
  const cacheScopeKey = `${captureChatIdentity()}:${workspaceID}:${userID ?? ''}:${trimmedProjectId}`
  const scopeKey = `${cacheScopeKey}:${currentConversationKey ?? ''}`

  useLayoutEffect(() => {
    setSelectedPresetId(null)
  }, [isOpen, searchQuery, scopeKey, drillProject])

  useEffect(() => {
    if (!isOpen) {
      setDrillStateMeta(null)
      setDrillState(null)
    }
  }, [isOpen, scopeKey])

  const [referenceResult, setReferenceResult] = useState<{
    scopeKey: string
    projects: CrewReference[]
    agents: CrewReference[]
    status: 'loading' | 'ready' | 'error'
  } | null>(() => {
    const warm = referenceCacheByScope.get(cacheScopeKey)
    return warm ? { scopeKey: cacheScopeKey, projects: warm.projects, agents: warm.agents, status: 'ready' } : null
  })

  // Background pre-warm on mount + periodic background refresh + refresh on link changes,
  // so typing `#` opens immediately from a warm cache with zero loading wait.
  useEffect(() => {
    if (!trimmedProjectId) return
    let cancelled = false
    const identity = captureChatIdentity()

    const warm = async () => {
      const entry = await fetchScopeReferences(cacheScopeKey, trimmedProjectId)
      if (cancelled || !isChatIdentityCurrent(identity) || !entry) return
      setReferenceResult({ scopeKey: cacheScopeKey, projects: entry.projects, agents: entry.agents, status: 'ready' })
    }

    const existing = referenceCacheByScope.get(cacheScopeKey)
    if (existing) {
      setReferenceResult({ scopeKey: cacheScopeKey, projects: existing.projects, agents: existing.agents, status: 'ready' })
    }
    if (!existing || Date.now() - existing.updatedAt >= REFERENCE_BG_REFRESH_MS / 2) {
      void warm()
    }

    const intervalId = window.setInterval(() => {
      if (typeof document !== 'undefined' && document.visibilityState === 'hidden') return
      void warm()
    }, REFERENCE_BG_REFRESH_MS)

    const onLinksChanged = () => {
      void warm()
    }
    window.addEventListener(LINKED_PROJECTS_CHANGED_EVENT, onLinksChanged)

    return () => {
      cancelled = true
      window.clearInterval(intervalId)
      window.removeEventListener(LINKED_PROJECTS_CHANGED_EVENT, onLinksChanged)
    }
  }, [cacheScopeKey, trimmedProjectId])

  // On open: immediately show the warm cache (0ms), then refresh in background (stale-while-revalidate).
  useEffect(() => {
    const cached = referenceCacheByScope.get(cacheScopeKey) ?? null
    setReferenceResult({
      scopeKey: cacheScopeKey,
      projects: cached?.projects ?? [],
      agents: cached?.agents ?? [],
      status: cached ? 'ready' : 'loading',
    })
    if (!isOpen) return
    let cancelled = false
    const identity = captureChatIdentity()

    void fetchScopeReferences(cacheScopeKey, trimmedProjectId, true).then(entry => {
      if (cancelled || !isChatIdentityCurrent(identity)) return
      if (!entry) {
        if (!cached) {
          setReferenceResult({ scopeKey: cacheScopeKey, projects: [], agents: [], status: 'error' })
        }
        return
      }
      setReferenceResult({ scopeKey: cacheScopeKey, projects: entry.projects, agents: entry.agents, status: 'ready' })
    })

    return () => {
      cancelled = true
    }
  }, [isOpen, cacheScopeKey, trimmedProjectId])

  const excludedPath = normalizeWorkspacePath(excludeWorkspacePath || '')
  const { allAgents, allProjects } = useMemo(() => {
    const active = isOpen && referenceResult?.scopeKey === cacheScopeKey ? referenceResult : null
    const rawProjects = active?.projects || []
    const visibleProjects = excludedPath
      ? rawProjects.filter(item => normalizeWorkspacePath(item.workspacePath) !== excludedPath)
      : rawProjects
    const rawAgents = active?.agents || []
    const visibleAgents = currentConversationKey
      ? rawAgents.filter(item => !(item.chatId === currentConversationKey && (!trimmedProjectId || !item.ownerCrewId || item.ownerCrewId === trimmedProjectId)))
      : rawAgents
    return {
      allAgents: visibleAgents,
      allProjects: agentWorksFirst(visibleProjects, item => !!item.agentWorks),
    }
  }, [isOpen, referenceResult, cacheScopeKey, excludedPath, currentConversationKey, trimmedProjectId])

  const hasAnyAgents = allAgents.length > 0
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
    ? effectiveDrillProject.presetId.replace(/^crew:/, '')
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
    const cacheKey = `${scopeKey}:${effectiveDrillProjectId}`
    const cached = projectAgentsCache.get(cacheKey)
    const preloaded = allAgents.filter(a => a.projectId === effectiveDrillProjectId)
    if (cached && cached.status === 'ready') {
      setDrillState(cached)
    } else if (preloaded.length > 0) {
      setDrillState({ status: 'ready', agents: preloaded })
    } else {
      setDrillState({ status: 'loading', agents: cached?.agents ?? [] })
    }
    let cancelled = false
    const identity = captureChatIdentity()
    void api
      .get<{ agents?: DirectoryAgentRow[]; this_project_ids?: string[] }>('/api/agent-directory', {
        skipSessionContext: true,
        params: { view: 'message', crew: effectiveDrillProjectId },
      })
      .then(res => {
        if (cancelled || !isChatIdentityCurrent(identity)) return
        const agents = buildDrilledProjectAgents(
          res.data?.agents || [],
          effectiveDrillProject,
          effectiveDrillProjectId,
          res.data?.this_project_ids,
        )
        const ready: CachedProjectAgents = { status: 'ready', agents }
        projectAgentsCache.set(cacheKey, ready)
        setDrillState(ready)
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
  }, [isOpen, scopeKey, effectiveDrillProject, effectiveDrillProjectId])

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

    const compactQuery = query ? normalizeCompact(query) : ''
    const queryTokens = query ? tokenizeQuery(query) : []

    const scoredGroups: Array<{ key: ReferenceSectionKey; title: string; items: CrewReference[]; bestScore: number; orderIndex: number }> = []

    for (let orderIndex = 0; orderIndex < SECTION_ORDER.length; orderIndex++) {
      const section = SECTION_ORDER[orderIndex]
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
  }, [effectiveDrillProject, effectiveDrillQuery, drillState?.agents, allAgents, allProjects, query])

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

  const status = referenceResult?.scopeKey === cacheScopeKey ? referenceResult?.status : undefined
  const loadingReferences = effectiveDrillProject
    ? (!drillState || drillState.status === 'loading')
    : (!status || status === 'loading')
  const loadError = effectiveDrillProject ? drillState?.status === 'error' : status === 'error'
  const nothingMatches = !effectiveDrillProject && isOpen && !loadError && !loadingReferences && !!query && flatItems.length === 0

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
          ? 'Linked project · → to pick one agent'
          : selectedItem.shared
            ? 'Shared project · → to pick one agent'
            : selectedItem.secondaryLabel || 'Whole project · → to pick one agent'
    : ''

  return (
    <div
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
          <div className="px-2.5 py-3.5 text-center text-xs text-muted-foreground">
            {loadingReferences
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
                  item.kind === 'agent'
                    ? item.badge
                    : item.linked
                      ? 'Linked'
                      : item.shared
                        ? 'Shared'
                        : undefined
                const tooltip =
                  item.kind === 'agent'
                    ? [item.label, item.badge, item.secondaryLabel, item.target].filter(Boolean).join('\n')
                    : [item.secondaryLabel, item.shared ? 'Shared with you · Open from Artifacts' : '', item.workspacePath]
                        .filter(Boolean)
                        .join('\n') || item.label
                return (
                  <div
                    key={item.presetId}
                    id={rowID(item)}
                    role="option"
                    aria-label={item.label}
                    aria-selected={isSelected}
                    title={tooltip}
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
                          <Bot className="h-3.5 w-3.5" />
                        )}
                        {item.online && (
                          <span className="absolute -bottom-0.5 -right-0.5 h-1.5 w-1.5 rounded-full bg-[hsl(var(--success))] ring-1 ring-popover" />
                        )}
                      </span>
                    )}
                    <div className="flex min-w-0 flex-1 items-center gap-2">
                      <span className="truncate font-medium">{item.label}</span>
                      {rightMeta && (
                        <span className="ml-auto max-w-[120px] shrink-0 truncate text-[11.5px] text-muted-foreground/80">
                          {rightMeta}
                        </span>
                      )}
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
