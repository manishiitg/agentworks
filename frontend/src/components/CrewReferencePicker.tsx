import { useState, useEffect, useLayoutEffect, useRef, useMemo, useImperativeHandle, type Ref } from 'react'
import { Bot, Layers, Users } from 'lucide-react'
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

type ReferenceSectionKey = 'this_project' | 'team' | 'linked' | 'projects'

export interface CrewReference {
  presetId: string
  label: string
  workspacePath: string
  /** Set for `#agent:` items: exact directory target, re-verified by the server on send. */
  target?: string
  kind: 'agent' | 'project'
  section: ReferenceSectionKey
  icon?: string
  secondaryLabel?: string
  badge?: string
  shared?: boolean
  linked?: boolean
  online?: boolean
  hidden?: boolean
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
  { key: 'linked', title: 'Linked & other agents' },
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

function agentInitials(label: string): string {
  const parts = label.trim().split(/\s+/).filter(Boolean)
  if (parts.length === 0) return 'A'
  if (parts.length === 1) return parts[0].slice(0, 2).toUpperCase()
  return (parts[0][0] + parts[1][0]).toUpperCase()
}

function buildDirectoryItems(
  rows: DirectoryAgentRow[],
  thisCrewId: string,
  currentConversationKey?: string,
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
    if (rowKind === 'goal' || rowKind === 'relay') continue

    const target = (row.target || row.id || '').trim()
    if (!target) continue
    const targetKey = target.toLowerCase()
    if (seenTargets.has(targetKey)) continue

    if (
      currentConversationKey &&
      row.chat_id === currentConversationKey &&
      (!thisCrewId || !row.crew_id || row.crew_id === thisCrewId)
    ) {
      continue
    }
    seenTargets.add(targetKey)

    const label = (row.name || row.label || row.agent_name || 'Agent').trim()
    let section: ReferenceSectionKey = 'linked'
    if (rowKind === 'team_agent') {
      section = 'team'
    } else if (thisCrewId && row.crew_id === thisCrewId) {
      section = 'this_project'
    }

    const purpose = (row.purpose || row.description || '').trim()
    const owner = (row.owner || '').trim()
    const teamName = (row.team_name || '').trim()
    const crewName = (row.crew_name || '').trim()
    const providerName = formatProviderLabel(row.provider)

    const badge = row.hidden ? 'Hidden' : section === 'team' && owner ? owner : undefined

    let secondaryLabel: string | undefined
    if (section === 'this_project') {
      secondaryLabel = purpose || (row.group ? `Group: ${row.group}` : undefined)
    } else if (section === 'team') {
      // Owner is already shown in the badge unless Hidden takes the badge slot.
      secondaryLabel = row.hidden
        ? [owner, purpose || teamName].filter(Boolean).join(' · ') || undefined
        : purpose || teamName || undefined
    } else {
      secondaryLabel = [crewName || providerName, purpose].filter(Boolean).join(' · ') || undefined
    }
    const matchAliases: string[] = []
    if (section === 'team' && owner && !row.yours) {
      matchAliases.push(owner)
    } else if (section === 'linked' && crewName) {
      matchAliases.push(crewName)
    }

    agents.push({
      presetId: `agent:${target}`,
      label,
      workspacePath: '',
      target,
      kind: 'agent',
      section,
      secondaryLabel,
      badge,
      online: row.online === true,
      hidden: row.hidden === true,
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
    if (queryTokens.every(token => combined.includes(token))) return 1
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
}

let lastReferences: CachedReferences | null = null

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
  const listRef = useRef<HTMLDivElement>(null)
  const userID = useAuthStore(state => state.user?.id)
  const workspaceID = useWorkspaceConnectionStore(state => state.activeWorkspaceId)
  const trimmedProjectId = (projectId || '').trim()
  const scopeKey = `${captureChatIdentity()}:${workspaceID}:${userID ?? ''}:${trimmedProjectId}:${currentConversationKey ?? ''}`

  useLayoutEffect(() => {
    setSelectedPresetId(null)
  }, [isOpen, searchQuery, scopeKey])

  const [referenceResult, setReferenceResult] = useState<{
    scopeKey: string
    projects: CrewReference[]
    agents: CrewReference[]
    status: 'loading' | 'ready' | 'error'
  } | null>(null)

  // Reuse this scope's last list while refreshing both the project catalog and
  // the caller's live reach-scoped agent directory in parallel.
  useEffect(() => {
    const cached = lastReferences?.scopeKey === scopeKey ? lastReferences : null
    setReferenceResult({
      scopeKey,
      projects: cached?.projects ?? [],
      agents: cached?.agents ?? [],
      status: 'loading',
    })
    if (!isOpen) return
    let cancelled = false
    const identity = captureChatIdentity()

    const projectsPromise = loadProductProjects(WORK_PROJECTS_ROOT, WORK_PROFILE_ID, { includeOwnSharedProjects: true })
    const agentsPromise = trimmedProjectId
      ? api
          .get<{ agents?: DirectoryAgentRow[]; this_crew?: string }>('/api/agent-directory', {
            skipSessionContext: true,
            params: { view: 'message', crew: trimmedProjectId },
          })
          .then(res => res.data)
      : Promise.resolve(null)

    void Promise.allSettled([projectsPromise, agentsPromise]).then(([projRes, agentRes]) => {
      if (cancelled || !isChatIdentityCurrent(identity)) return

      const directoryOk = agentRes.status === 'fulfilled' && agentRes.value != null
      const { agents, linkedCrewIds } = directoryOk
        ? buildDirectoryItems(
            agentRes.value?.agents || [],
            agentRes.value?.this_crew || trimmedProjectId,
            currentConversationKey,
          )
        : { agents: [] as CrewReference[], linkedCrewIds: new Set<string>() }

      const projectsOk = projRes.status === 'fulfilled'
      const projects: CrewReference[] = projectsOk
        ? projRes.value.map(crew => {
            const label = crew.identity?.name?.trim() || crew.title
            const agentWorks = isOwnAgentWorks(crew)
            const alternateTitle = !agentWorks && label !== crew.title ? crew.title : undefined
            return {
              presetId: `crew:${crew.id}`,
              label,
              secondaryLabel: agentWorks ? AGENTWORKS_SUBTITLE : alternateTitle,
              matchAliases: alternateTitle ? [alternateTitle] : [],
              agentWorks,
              workspacePath: crew.workspacePath,
              kind: 'project',
              section: 'projects',
              shared: !!crew.shared && crew.shared.canBuild !== true,
              linked: linkedCrewIds.has(crew.id),
              icon: crew.identity?.icon,
            }
          })
        : []

      if (!projectsOk && !directoryOk) {
        lastReferences = { scopeKey, projects: [], agents: [] }
        setReferenceResult({ scopeKey, projects: [], agents: [], status: 'error' })
        return
      }

      lastReferences = { scopeKey, projects, agents }
      setReferenceResult({ scopeKey, projects, agents, status: 'ready' })
    })

    return () => {
      cancelled = true
    }
  }, [isOpen, scopeKey, trimmedProjectId, currentConversationKey])

  const excludedPath = normalizeWorkspacePath(excludeWorkspacePath || '')
  const { allAgents, allProjects } = useMemo(() => {
    const active = isOpen && referenceResult?.scopeKey === scopeKey ? referenceResult : null
    const rawProjects = active?.projects || []
    const visibleProjects = excludedPath
      ? rawProjects.filter(item => normalizeWorkspacePath(item.workspacePath) !== excludedPath)
      : rawProjects
    return {
      allAgents: active?.agents || [],
      allProjects: agentWorksFirst(visibleProjects, item => !!item.agentWorks),
    }
  }, [isOpen, referenceResult, scopeKey, excludedPath])

  const hasAnyAgents = allAgents.length > 0
  const query = searchQuery.toLowerCase().trim()

  const { groups, flatItems } = useMemo(() => {
    const compactQuery = query ? normalizeCompact(query) : ''
    const queryTokens = query ? tokenizeQuery(query) : []

    const builtGroups: Array<{ key: ReferenceSectionKey; title: string; items: CrewReference[] }> = []
    const builtFlat: CrewReference[] = []

    for (const section of SECTION_ORDER) {
      const candidates =
        section.key === 'projects'
          ? allProjects
          : allAgents.filter(item => item.section === section.key && (!item.hidden || !!query))
      if (candidates.length === 0) continue

      let rows: CrewReference[]
      if (!query) {
        rows = candidates
      } else {
        const scored: Array<{ item: CrewReference; score: number }> = []
        for (const item of candidates) {
          const score = matchItemScore(item, query, compactQuery, queryTokens)
          if (score > 0) scored.push({ item, score })
        }
        if (scored.length === 0) continue
        rows = sortScoredItems(scored)
      }

      builtGroups.push({ key: section.key, title: section.title, items: rows })
      builtFlat.push(...rows)
    }

    return { groups: builtGroups, flatItems: builtFlat }
  }, [allAgents, allProjects, query])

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

  const status = referenceResult?.scopeKey === scopeKey ? referenceResult?.status : undefined
  const loadingReferences = !status || status === 'loading'
  const loadError = status === 'error'
  const nothingMatches = isOpen && !loadError && !loadingReferences && !!query && flatItems.length === 0

  // Keyboard-first picker: Enter / Tab pick the active row, arrows & Ctrl+N/P
  // wrap through matches, and Escape dismisses without editing the draft.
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
        onClose()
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

  const showSectionHeaders = hasAnyAgents

  return (
    <div
      className="fixed z-50 w-[min(420px,calc(100vw-16px))] rounded-lg border border-border bg-popover text-popover-foreground shadow-lg"
      style={{ bottom: `${position.bottom}px`, left: `${position.left}px` }}
    >
      {/* Header */}
      <div className="px-3 py-2 border-b border-border bg-secondary flex items-center gap-2">
        <Layers className="w-4 h-4 text-muted-foreground shrink-0" />
        <span className="text-sm font-medium truncate">References</span>
      </div>

      {/* List */}
      <div ref={listRef} id={listId} role="listbox" aria-label="References" className="overflow-y-auto max-h-72">
        {flatItems.length === 0 ? (
          <div className="px-3 py-4 text-center text-muted-foreground text-sm">
            {loadingReferences
              ? 'Loading references… You can still send.'
              : loadError
                ? 'Could not load references. You can still send.'
                : 'No available references. You can still send.'}
          </div>
        ) : (
          groups.map((group, groupIndex) => (
            <div key={group.key}>
              {showSectionHeaders && (
                <div
                  className={`px-3 pt-2 pb-1 flex items-center justify-between text-[10px] font-semibold uppercase tracking-wide text-muted-foreground ${
                    groupIndex > 0 ? 'border-t border-border/70 mt-1' : ''
                  }`}
                >
                  <span>{group.title}</span>
                  <span>{group.items.length}</span>
                </div>
              )}
              {group.items.map(item => {
                const isSelected = selectedItem === item
                const tooltip =
                  item.kind === 'agent'
                    ? [item.label, item.secondaryLabel, item.target].filter(Boolean).join('\n')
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
                    className={`px-3 py-1.5 cursor-pointer flex items-center gap-2 text-sm transition-colors ${
                      isSelected
                        ? 'bg-primary/10 text-primary border-l-2 border-primary'
                        : 'hover:bg-secondary'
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
                        className={`relative inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-md text-[10px] font-semibold ${
                          item.section === 'team'
                            ? 'bg-primary/15 text-primary'
                            : 'bg-muted text-foreground'
                        }`}
                      >
                        {item.section === 'team' ? (
                          <Users className="h-3.5 w-3.5" />
                        ) : item.section === 'linked' ? (
                          <Bot className="h-3.5 w-3.5" />
                        ) : (
                          agentInitials(item.label)
                        )}
                        {item.online && (
                          <span className="absolute -bottom-0.5 -right-0.5 h-2 w-2 rounded-full bg-[hsl(var(--success))] ring-1 ring-popover" />
                        )}
                      </span>
                    )}
                    <div className="flex-1 min-w-0">
                      <div className="flex min-w-0 items-center gap-1.5">
                        <div className="truncate font-medium">{item.label}</div>
                        {item.kind === 'project' && item.linked && (
                          <span className="shrink-0 rounded bg-muted px-1 py-0.5 text-[10px] leading-none text-muted-foreground">
                            Linked
                          </span>
                        )}
                        {item.kind === 'project' && item.shared && (
                          <span className="shrink-0 text-[10px] text-muted-foreground">Shared</span>
                        )}
                        {item.kind === 'agent' && item.badge && (
                          <span className="shrink-0 rounded bg-muted px-1.5 py-0.5 text-[10px] leading-none text-muted-foreground">
                            {item.badge}
                          </span>
                        )}
                      </div>
                      {item.kind === 'project' && item.agentWorks && (
                        <div className="truncate text-xs text-muted-foreground">{AGENTWORKS_SUBTITLE}</div>
                      )}
                      {item.kind === 'agent' && item.secondaryLabel && (
                        <div className="truncate text-xs text-muted-foreground">{item.secondaryLabel}</div>
                      )}
                    </div>
                    {isSelected && (
                      <span className="shrink-0 text-[11px] font-medium text-primary/80">↵</span>
                    )}
                  </div>
                )
              })}
            </div>
          ))
        )}
      </div>
      {flatItems.length > 0 && loadingReferences && (
        <div className="border-t border-border px-3 py-1.5 text-xs text-muted-foreground" role="status">
          Loading references…
        </div>
      )}

      {/* Footer */}
      <div className="px-3 py-2 border-t border-border bg-secondary text-xs text-muted-foreground">
        ↑↓ move · Enter / Tab select · Esc close
      </div>
    </div>
  )
}

export default CrewReferencePicker
