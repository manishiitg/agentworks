import { QuickSwitcherResultGroups } from './QuickSwitcherResultGroups'
import { openProjectInPlace } from '../utils/openProjectInPlace'
import { quickSwitcherArtifactID, uniqueQuickSwitcherArtifacts, quickSwitcherMatches, quickSwitcherMatchRank as itemSearchMatchRank, quickSwitcherGroups } from '../utils/quickSwitcherResults'
import { SearchMatch } from './chat/SearchMatch'
import api, { agentApi } from '../services/api'
import { projectFilesFolder, requestOpenProjectFile } from '../utils/projectFileLinks'
import { workspaceGitApi } from '../services/workspaceGit'
import { openAgentTab } from '../utils/openAgentTab'
import { loadDashboardDirectory, dashboardDisplayName, dashboardDirectoryLink } from '../services/dashboardDirectory'
import { schedulerApi } from '../api/scheduler'
import { timeScheduledJobs } from './scheduler/scheduleRuns/helpers'
import { useWorkspaceConnectionStore } from '../stores/useWorkspaceConnectionStore'
import { useAppStore } from '../stores/useAppStore'
import { currentChatFindRoot, openCurrentChatFind } from '../utils/transcriptSearch'
import { panelSearchAliases } from './workspace/workspacePanelGroups'
import React, { useState, useEffect, useRef, useMemo, useCallback } from 'react'
import { isWorkSideChatTab } from '../products/work/workTabs'
import { Activity, CalendarClock, Cpu, FileText, Layers, LayoutGrid, MessageSquare, PanelRight, Plus, Plug, PlugZap, ScrollText, Search, Users, X } from 'lucide-react'
import { useGlobalPresetStore } from '../stores/useGlobalPresetStore'
import { useModeStore } from '../stores/useModeStore'
import { useChatStore } from '../stores'
import type { ChatTab } from '../stores/useChatStore'
import type { CustomPreset, PredefinedPreset } from '../types/preset'
import type { ActiveSessionInfo } from '../services/api-types'
import { sessionOriginLabel, titleWithoutOrigin } from '../utils/globalActivityPresentation'
import { workflowSurfaceForPreset } from '../utils/workflowNavigation'
import { scopeQuickSwitcherToAgentWorks } from '../utils/quickSwitcherScope'
import { openWorkflowPresetPage, pickWorkflowActiveSession, workflowSessionBotPlatform } from '../utils/workflowSessionRestore'
import { runtimeHasBackgroundAgents, runtimeNeedsUserInput, sessionRuntimeStatus } from '../utils/runtimeActivity'
import { hasIdleAliveCodingAgent, isVisibleActivitySession, nonWorkflowActivityTitle } from '../utils/activitySessions'
import { isLocalActivityFallbackTab } from '../utils/activityFallback'
import { isWorkProductSession, openGlobalActivitySession, openGlobalTab, workProjectIdForTab } from '../utils/globalProductNavigation'
import type { WorkSession } from '../products/work/workSessions'
import { useProductSurfaceStore } from '../stores/useProductSurfaceStore'
import { usePanelSwitcherStore } from '../stores/usePanelSwitcherStore'
import { useAuthStore } from '../stores/useAuthStore'
import { connectedLocations, hasDesktopConnections, useConnectedWorkStore } from '../stores/useConnectedWorkStore'
import type { DesktopConnection } from '../services/desktopConnections'
import { isChatIdentityCurrent } from '../utils/chatIdentity'
import { isCaptureMode } from '../utils/captureMode'
import { getRawActiveWorkspaceId } from '../utils/desktopConnection'
import { useWorkspaceProjects } from './workspace/WorkspaceProjectsProvider'
import { collectSidebarMenuProjects, isOpenSidebarProject, type MenuProject } from './workspace/sidebarMenuProjects'
import { openSidebarProject } from './workspace/SidebarServerGroup'
import { visibleProductSurfaceIDs } from '../products/productSurfaceConfig'
import { EntityIdentityIcon } from './ui/EntityIdentityIcon'
import { AGENTWORKS_SUBTITLE, AgentWorksIcon, isOwnAgentWorks } from './ui/AgentWorksIdentity'
import { openQuickNavigation, quickNavigationItems, type QuickNavigationItem, type QuickNavigationScope } from '../utils/quickNavigation'
import { openProductWorkspace } from '../utils/productWorkspaceNavigation'
import { ProductSurfaceIcon } from './ProductSurfaceIcon'
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from './ui/tooltip'

interface QuickSwitcherProps {
  isOpen: boolean
  onClose: () => void
  initialQuery?: string
}

interface WorkflowItem {
  type: 'workflow'
  id: string
  label: string
  subtitle: string
  /** Details kept out of the row but still matched by search. */
  searchText?: string
  isActive: boolean
  lastAccessedAt: number
  preset: CustomPreset | PredefinedPreset
  activeSession?: ActiveSessionInfo
  hasLocalActivity: boolean
}

interface ChatTabItem {
  type: 'chat'
  id: string
  label: string
  subtitle: string
  /** Details kept out of the row but still matched by search. */
  searchText?: string
  isActive: boolean
  lastAccessedAt: number
  tabId: string
  /** Parent Goal for a named Builder chat. */
  preset?: CustomPreset | PredefinedPreset
  activeSession?: ActiveSessionInfo
  hasLocalActivity: boolean
}

interface ActiveWorkItem {
  type: 'active'
  id: string
  label: string
  subtitle: string
  /** Details kept out of the row but still matched by search. */
  searchText?: string
  isActive: boolean
  lastAccessedAt: number
  session: ActiveSessionInfo
  /** Already shown through its tab, Crew or automation row; listed on its
   * own only under @active, which shows every running session. */
  activeScopeOnly?: boolean
  tabId?: string
  mode: 'workflow' | 'multi-agent'
}

interface CrewChatItem {
  /** A project. */
  type: 'crew'
  id: string
  label: string
  subtitle: string
  /** Details kept out of the row but still matched by search. */
  searchText?: string
  isActive: boolean
  lastAccessedAt: number
  /** Open chat tab for this Crew; absent for a Crew listed from the directory. */
  tabId?: string
  /** Crew project to open when there is no tab yet. */
  projectId?: string
  /** The connected network a Crew lives on, when it is not this one (the left menu's list). */
  connectionId?: string
  projectLabel?: string
  activeSession?: ActiveSessionInfo
  hasLocalActivity: boolean
  icon?: string
  /** The person's own AgentWorks (server role "agentworks"). */
  agentWorks?: boolean
}

interface PanelItem {
  type: 'panel'
  id: string
  label: string
  subtitle: string
  searchText: string
  isActive: false
  lastAccessedAt: 0
  activeSession?: undefined
  hasLocalActivity: false
  panelId: string
  sectionId?: string
}

type ChatFindItem = Omit<PanelItem, 'type' | 'panelId' | 'sectionId'> & { type: 'chat-find' }
const chatFindItem: ChatFindItem = { type: 'chat-find', id: 'chat:find', label: 'Find in this chat', subtitle: 'Search loaded messages and steps · Ctrl/Cmd+F', searchText: 'search conversation find text', isActive: false, lastAccessedAt: 0, hasLocalActivity: false }

type ResourceItem = { chatId?: string; sender?: string; at?: string; filepath?: string; type: 'artifact' | 'schedule' | 'message' | 'file'; id: string; label: string; subtitle: string; searchText: string; href?: string; scheduledProduct?: 'work' | 'agentworks'; isActive: false; lastAccessedAt: 0; activeSession?: undefined; hasLocalActivity: false }
type SearchCategory = 'quick' | 'all' | 'chat' | 'crew' | 'artifact' | 'schedule' | 'file'
const searchCategories: { id: SearchCategory; label: string }[] = [{ id: 'quick', label: 'Quick' }, { id: 'all', label: 'All' }, { id: 'chat', label: 'Chats' }, { id: 'crew', label: 'Projects' }, { id: 'file', label: 'Files' }, { id: 'artifact', label: 'Artifacts' }, { id: 'schedule', label: 'Schedules' }]
type QuickSwitcherItem = ResourceItem | ChatFindItem | PanelItem | WorkflowItem | ChatTabItem | CrewChatItem | ActiveWorkItem | QuickNavigationItem

const isChatDestination = (item: QuickSwitcherItem) => item.type === 'chat' || (item.type === 'crew' && !!item.tabId)

type QuickSwitcherRow = QuickSwitcherItem & { treeChild?: boolean; treeLastChild?: boolean; treeParentLabel?: string }

const projectTreeKey = (item: QuickSwitcherItem): string | undefined =>
  item.type === 'crew' && item.projectId ? `crew:${item.projectId}`
    : (item.type === 'workflow' || item.type === 'chat') && item.preset ? `workflow:${item.preset.id}` : undefined

/** Keep one linear keyboard list; indentation does not introduce a drill-down mode. */
const projectChatTree = (ranked: QuickSwitcherItem[], inventory: QuickSwitcherItem[]): QuickSwitcherRow[] => {
  const parents = new Map<string, WorkflowItem | CrewChatItem>()
  for (const item of inventory) {
    const key = projectTreeKey(item)
    if (key && (item.type === 'workflow' || (item.type === 'crew' && !item.tabId))) parents.set(key, item)
  }
  const groups = new Map<string, QuickSwitcherItem[]>()
  for (const item of ranked) {
    const key = projectTreeKey(item)
    if (key) {
      const group = groups.get(key) ?? []
      group.push(item); groups.set(key, group)
    }
  }
  const seen = new Set<string>()
  const rows: QuickSwitcherRow[] = []
  for (const item of ranked) {
    const key = projectTreeKey(item)
    if (!key) { rows.push(item); continue }
    if (seen.has(key)) continue
    seen.add(key)
    const children = groups.get(key)!.filter((child): child is CrewChatItem | ChatTabItem => (child.type === 'crew' || child.type === 'chat') && !!child.tabId)
    let parent = parents.get(key)
    if (!parent && item.type === 'crew') {
      parent = { ...item, id: `crew-project:${item.projectId}`, label: item.projectLabel || item.label,
        subtitle: 'Project', tabId: undefined, isActive: false, activeSession: undefined, hasLocalActivity: false }
    }
    if (parent) {
      const representedSession = parent.activeSession && children.some(child => itemActiveSession(child)?.session_id === parent.activeSession?.session_id)
      rows.push(children.length ? { ...parent, isActive: false,
        activeSession: representedSession ? undefined : parent.activeSession,
        hasLocalActivity: children.some(child => child.hasLocalActivity) ? false : parent.hasLocalActivity } : parent)
      rows.push(...children.map((child, index) => ({ ...child, treeChild: true, treeLastChild: index === children.length - 1, treeParentLabel: parent!.label })))
    } else rows.push(...groups.get(key)!)
  }
  return rows
}

const EMPTY_CHAT_TABS: Record<string, ChatTab> = {}
const EMPTY_ACTIVE_SESSIONS: ActiveSessionInfo[] = []
const EMPTY_WORKFLOW_PRESETS: Array<CustomPreset | PredefinedPreset> = []
const EMPTY_RECENT_PRESET_ORDER: string[] = []
const EMPTY_RECENT_PRESET_ACCESSED_AT: Record<string, number> = {}

const isWorkflowSession = (session: ActiveSessionInfo): boolean => {
  return session.agent_mode === 'workflow' ||
    session.agent_mode === 'workflow_phase' ||
    !!session.workflow_name ||
    !!session.workflow_label ||
    !!session.workspace_path ||
    !!session.preset_query_id
}

const activeSessionLabel = (session: ActiveSessionInfo): string => {
  if (isWorkProductSession(session)) {
    return session.current_execution_name ||
      session.title ||
      session.workspace_path?.split('/').filter(Boolean).pop() ||
      session.query ||
      'Project work'
  }
  if (isWorkflowSession(session)) {
    return session.workflow_label ||
      session.workflow_name ||
      session.preset_name ||
      session.workspace_path?.split('/').filter(Boolean).pop() ||
      session.title ||
      'Goal'
  }
  return nonWorkflowActivityTitle(session)
}

const activeSessionStatusLabel = (session: ActiveSessionInfo): string => {
  if (runtimeNeedsUserInput(session)) return 'waiting for input'
  const bgCount = session.running_background_agent_count ?? 0
  if (bgCount > 0) return `${bgCount} working`
  if (runtimeHasBackgroundAgents(session)) return 'working'
  if (hasIdleAliveCodingAgent(session) && sessionRuntimeStatus(session) === 'stopped') return 'idle'
  return sessionRuntimeStatus(session)
}


const normalizeWorkspacePath = (path?: string): string => (path || '').replace(/\/+$/, '')

const findTabForSession = (tabs: Record<string, ChatTab>, sessionId: string): ChatTab | undefined => {
  return Object.values(tabs).find(tab => tab.sessionId === sessionId)
}

const workflowSessionMatchesPreset = (
  session: ActiveSessionInfo,
  preset: CustomPreset | PredefinedPreset,
  tabs: Record<string, ChatTab>,
): boolean => {
  if (!isWorkflowSession(session)) return false
  if (session.preset_query_id === preset.id) return true
  if (
    normalizeWorkspacePath(session.workspace_path) &&
    normalizeWorkspacePath(session.workspace_path) === normalizeWorkspacePath(preset.selectedFolder?.filepath)
  ) return true
  const tab = findTabForSession(tabs, session.session_id)
  return tab?.metadata?.presetQueryId === preset.id
}

const itemTypeRank = (item: QuickSwitcherItem): number => {
  if (item.type === 'active') return 0
  if (item.type === 'crew') return 1
  if (item.type === 'chat') return 1
  if (item.type === 'workflow') return 2
  return 3
}

const itemActiveSession = (item: QuickSwitcherItem): ActiveSessionInfo | undefined => {
  if (item.type === 'active') return item.session
  return item.activeSession
}

const tabHasRunningWork = (tab: ChatTab): boolean =>
  !tab.isCompleted && (tab.isStreaming || tab.isSyntheticTurn || isLocalActivityFallbackTab(tab))

const itemHasRunningWork = (item: QuickSwitcherItem): boolean => {
  const session = itemActiveSession(item)
  if (session) return sessionRuntimeStatus(session) === 'busy' || runtimeHasBackgroundAgents(session) || runtimeNeedsUserInput(session)
  return item.type !== 'active' && item.hasLocalActivity
}

const compareItemActivity = (a: QuickSwitcherItem, b: QuickSwitcherItem): number => {
  const aRunning = itemHasRunningWork(a)
  const bRunning = itemHasRunningWork(b)
  if (aRunning !== bRunning) return aRunning ? -1 : 1
  if (a.isActive !== b.isActive) return a.isActive ? -1 : 1
  return b.lastAccessedAt - a.lastAccessedAt
}

// The row shows only the state (and a bot origin); the rest is debugging detail
// that stays searchable through activeSessionSearchText (owner, 2026-10-07).
const activeSessionSuffix = (session?: ActiveSessionInfo): string => {
  if (!session) return ''
  const source = workflowSessionBotPlatform(session)
  return ` · ${activeSessionStatusLabel(session)}${source ? ` · ${source}` : ''}`
}

const activeSessionSearchText = (session?: ActiveSessionInfo): string =>
  session ? `${session.current_execution_name || ''} ${session.session_id}` : ''

function QuickNavigationIcon({ item }: { item: QuickNavigationItem }) {
  const surface = item.surface ?? (item.scope === 'workflows' ? 'agentworks' : item.scope === 'crew' ? 'work' : undefined)
  if (item.action === 'create' || item.scope === 'create') return <Plus className="h-4 w-4 shrink-0" aria-hidden="true" />
  if (surface) return <ProductSurfaceIcon surface={surface} />
  const Icon = item.scope === 'panels' ? PanelRight : item.scope === 'products' ? LayoutGrid : item.scope === 'chats' ? MessageSquare
    : item.action === 'providers' ? Cpu : item.action === 'users' ? Users : item.action === 'mcp' ? Plug
    : item.action === 'schedules' ? CalendarClock
    : item.action === 'vault-audit' ? ScrollText : item.action === 'vault-connect' ? PlugZap : Activity
  return <Icon className="h-4 w-4 shrink-0" aria-hidden="true" />
}

export const QuickSwitcher: React.FC<QuickSwitcherProps> = ({
  isOpen,
  onClose,
  initialQuery = '',
}) => {
  const [query, setQuery] = useState('')
  const [category, setCategory] = useState<SearchCategory>('quick')
  const workspace = useWorkspaceConnectionStore(state => state.activeWorkspaceId)
  const [resources, setResources] = useState<{ scope: string; items: ResourceItem[]; error: string; loading: boolean }>({ scope: '', items: [], error: '', loading: false })
  const [resourceAttempt, setResourceAttempt] = useState(0)
  const [scopeFilter, setScopeFilter] = useState<QuickNavigationScope | null>(null)
  const [selectedIndex, setSelectedIndex] = useState(0)
  const searchInputRef = useRef<HTMLInputElement>(null)
  const listRef = useRef<HTMLDivElement>(null)

  const selectedModeCategory = useModeStore(state => state.selectedModeCategory)
  const productSurface = useProductSurfaceStore(state => state.productSurface)
  const panelEntry = usePanelSwitcherStore(state => isOpen ? state.entries[productSurface] : undefined)
  const isWorkflowMode = selectedModeCategory === 'workflow'
  const isChatMode = selectedModeCategory === 'multi-agent'
  const activePresetId = useGlobalPresetStore(state => state.activePresetIds.workflow)
  // Subscribe only while open. chatTabs changes on streaming event updates, so
  // keeping this inactive when the switcher is closed avoids background churn.
  const activeTabId = useChatStore(state => (isOpen ? state.activeTabId : null))
  const chatTabs = useChatStore(state => (isOpen ? state.chatTabs : EMPTY_CHAT_TABS))
  const activeSessions = useChatStore(state => (isOpen ? state.activeSessionsCache : EMPTY_ACTIVE_SESSIONS))
  const workflowPresets = useGlobalPresetStore(state => (isOpen ? state.workflowPresets : EMPTY_WORKFLOW_PRESETS))
  const recentPresetOrder = useGlobalPresetStore(state => (isOpen ? state.recentPresetOrder : EMPTY_RECENT_PRESET_ORDER))
  const recentPresetAccessedAt = useGlobalPresetStore(state => (isOpen ? state.recentPresetAccessedAt : EMPTY_RECENT_PRESET_ACCESSED_AT))

  // Every Crew in the left menu: reused directly from WorkspaceProjectsProvider when inside AppShell,
  // with a lazy fallback only for standalone mounts outside AppShell.
  const workspaceProjects = useWorkspaceProjects()
  const selectedWorkProjectId = useProductSurfaceStore(state => (isOpen ? state.selectedWorkProjectId : null))
  const [crewInventory, setCrewInventory] = useState<{ scope: string; rows: WorkSession[] }>({ scope: '', rows: [] })
  // The left menu's connected networks (owner, 11 Nov: Cmd+K showed only this Mac's Crews).
  const connectedWork = useConnectedWorkStore()
  const user = useAuthStore(state => state.user)
  const isMultiUserMode = useAuthStore(state => state.isMultiUserMode)
  const resourceScope = `${workspace}:${user?.id || ''}`
  const crewDirectory = crewInventory.scope === resourceScope ? crewInventory.rows : []
  const [messageAttempt, setMessageAttempt] = useState(0)
  const [messageSearch, setMessageSearch] = useState<{ key: string; items: ResourceItem[]; cursor: string; loading: boolean; error: boolean }>({ key: '', items: [], cursor: '', loading: false, error: false })
  const messageBatch = useRef({ key: '', items: [] as ResourceItem[], cursor: '', page: 0 })
  const messageKey = `${resourceScope}:${query.trim()}`
  // All still matches chat names, but only Chats searches the saved messages.
  const messageEnabled = isOpen && !!user && category === 'chat' && !scopeFilter && !query.trim().startsWith('@') && [...query.trim()].length >= 2 && [...query.trim()].length <= 200
  useEffect(() => {
    if (!messageEnabled) {
      // Reopening search must get fresh admission, not resurface snippets
      // cached before a chat was hidden or access was removed.
      messageBatch.current = { key: '', items: [], cursor: '', page: 0 }
      setMessageSearch({ key: '', items: [], cursor: '', loading: false, error: false })
      return
    }
    const controller = new AbortController()
    if (messageBatch.current.key !== messageKey) messageBatch.current = { key: messageKey, items: [], cursor: '', page: 0 }
    const timer = window.setTimeout(() => {
      const previous = messageBatch.current
      setMessageSearch({ ...previous, loading: true, error: false })
      const search = async () => {
        let items = [...previous.items], cursor = previous.cursor
        // One debounced HTTP request per pause; the server batches the bounded
        // journal scan. Older history is explicit, never an eight-call burst.
        const { data } = await api.post<{ results: { session_id: string; id: string; title: string; sender: string; at: string; snippet: string; url: string }[]; next_cursor: string }>('/api/chat-search', { query: query.trim(), cursor, page: previous.page }, { signal: controller.signal, skipSessionContext: true })
        if (controller.signal.aborted) return
        items = [...items, ...data.results.filter(hit => !items.some(item => item.id === `message:${hit.session_id}:${hit.id}`)).map(hit => ({ type: 'message' as const, id: `message:${hit.session_id}:${hit.id}`, chatId: hit.session_id, sender: hit.sender, at: hit.at, label: hit.title, subtitle: hit.snippet, searchText: '', href: hit.url, isActive: false as const, lastAccessedAt: 0 as const, hasLocalActivity: false as const }))]
        cursor = data.next_cursor
        const batch = { key: messageKey, items, cursor, page: previous.page + 1 }
        messageBatch.current = batch
        setMessageSearch({ ...batch, loading: false, error: false })
      }
      void search().catch(() => { if (!controller.signal.aborted) setMessageSearch({ ...messageBatch.current, loading: false, error: true }) })
    }, 350)
    return () => { window.clearTimeout(timer); controller.abort() }
  }, [messageEnabled, messageKey, messageAttempt, query])

  // Files of the open Crew, found by the server's file-name search (the Files tab's search box). Only in the
  // Files tab: a whole-project name search is heavy on a large folder, so typing under All never starts one.
  const filesFolder = isOpen ? projectFilesFolder() : ''
  const fileKey = `${resourceScope}:${filesFolder}:${query.trim()}`
  const fileEnabled = isOpen && !!filesFolder && category === 'file' && !scopeFilter && !query.trim().startsWith('@') && [...query.trim()].length >= 2
  const [fileSearch, setFileSearch] = useState<{ key: string; items: ResourceItem[]; loading: boolean; error: boolean }>({ key: '', items: [], loading: false, error: false })
  useEffect(() => {
    if (!fileEnabled) { setFileSearch({ key: '', items: [], loading: false, error: false }); return }
    const controller = new AbortController()
    setFileSearch({ key: fileKey, items: [], loading: true, error: false })
    const timer = window.setTimeout(() => {
      // Git's file lists answer at once, but skip non-repo and gitignored folders (e.g. reports/).
      // When git returns fewer than 30 matches, also search the workspace folder and merge results (#5004).
      const search = async (): Promise<string[]> => {
        const trimmed = query.trim()
        const found = await workspaceGitApi.find(filesFolder, trimmed, 'name', 30, controller.signal).catch(err => {
          if (controller.signal.aborted) throw err
          return { repos: 0, files: [] as { path: string }[] }
        })
        const gitPaths = found.repos > 0 ? found.files.map(file => `${filesFolder}/${file.path}`) : []
        if (gitPaths.length >= 30) return gitPaths
        const response = await agentApi.searchDocuments({ query: trimmed, search_type: 'filename', folder: filesFolder, limit: 30 }, undefined, controller.signal)
        const folderPaths = ((response?.data?.results ?? []) as { filepath: string; type?: string }[])
          .filter(result => result.type !== 'folder')
          .map(result => result.filepath)
        if (!gitPaths.length) return folderPaths
        const seen = new Set(gitPaths)
        const merged = [...gitPaths]
        for (const path of folderPaths) {
          if (seen.has(path)) continue
          seen.add(path)
          merged.push(path)
          if (merged.length >= 30) break
        }
        return merged
      }
      void search()
        .then(paths => {
          if (controller.signal.aborted) return
          const items = paths.map(filepath => {
            const relative = filepath.startsWith(`${filesFolder}/`) ? filepath.slice(filesFolder.length + 1) : filepath
            return { type: 'file' as const, id: `file:${filepath}`, filepath, label: relative.split('/').pop() || relative, subtitle: relative, searchText: '', isActive: false as const, lastAccessedAt: 0 as const, hasLocalActivity: false as const }
          })
          setFileSearch({ key: fileKey, items, loading: false, error: false })
        })
        .catch(() => { if (!controller.signal.aborted) setFileSearch({ key: fileKey, items: [], loading: false, error: true }) })
    }, 150)
    return () => { window.clearTimeout(timer); controller.abort() }
  }, [fileEnabled, fileKey])

  useEffect(() => {
    if (!isOpen || !user) return
    const controller = new AbortController()
    let cancelled = false
    setResources({ scope: resourceScope, items: [], error: '', loading: true })
    const jobs = async () => {
      const out = []
      for (let offset = 0; ; offset += 200) {
        const page = await schedulerApi.listJobs({ limit: 200, offset })
        if (cancelled) return []
        out.push(...page.jobs)
        if (!page.jobs.length || offset + page.jobs.length >= page.total) return out
      }
    }
    void Promise.allSettled([loadDashboardDirectory(controller.signal), jobs()]).then(([artifacts, schedules]) => {
      if (cancelled) return
      const common = { isActive: false as const, lastAccessedAt: 0 as const, hasLocalActivity: false as const }
      const items: ResourceItem[] = [
        ...(artifacts.status === 'fulfilled' ? uniqueQuickSwitcherArtifacts(artifacts.value.dashboards).map(row => ({ ...common, type: 'artifact' as const, id: quickSwitcherArtifactID(row), label: dashboardDisplayName(row), subtitle: row.project_title || 'Artifact', searchText: `${row.project_title || ''} ${row.title || ''}`, href: dashboardDirectoryLink(row) })) : []),
        ...(schedules.status === 'fulfilled' ? timeScheduledJobs(schedules.value).filter(job => visibleProductSurfaceIDs(user.allowed_products).includes(job.entity_type === 'product' ? 'work' : 'agentworks')).map(job => ({ ...common, type: 'schedule' as const, scheduledProduct: (job.entity_type === 'product' ? 'work' : 'agentworks') as 'work' | 'agentworks', id: `schedule:${job.id}`, label: job.name, subtitle: [job.workflow_label, job.starts, job.status_word || (job.enabled ? 'On' : 'Off'), job.next_run_at ? `Next: ${new Date(job.next_run_at).toLocaleString()}` : ''].filter(Boolean).join(' · '), searchText: `${job.description} ${job.workflow_label || ''} ${job.starts || ''}` })) : []),
      ]
      setResources({ scope: resourceScope, items, loading: false, error: [artifacts.status === 'rejected' || (artifacts.status === 'fulfilled' && artifacts.value.partial) ? 'artifacts' : '', schedules.status === 'rejected' ? 'schedules' : ''].filter(Boolean).join(' and ') })
    })
    return () => { cancelled = true; controller.abort() }
  }, [isOpen, resourceScope, resourceAttempt])

  const navigationItems = useMemo(() => quickNavigationItems(user, productSurface, isMultiUserMode), [user, productSurface, isMultiUserMode])
  const footerItems = navigationItems.filter(item => item.type === 'menu' && item.action !== 'create')
  useEffect(() => {
    if (!isOpen) return
    let cancelled = false
    if (!workspaceProjects.provided) {
      // Loaded lazily: a static import of the Crew product module from the
      // app shell forms an import cycle.
      const sessions = import('../products/work/workSessions')
      void sessions
        .then(module => module.loadWorkSessionsIncludingShared())
        .then(crews => { if (!cancelled) setCrewInventory({ scope: resourceScope, rows: crews }) })
        .catch(() => { if (!cancelled) setCrewInventory({ scope: resourceScope, rows: [] }) })
    }
    // All accessible workflows, even if the workflow view was never opened.
    const presets = useGlobalPresetStore.getState()
    if (!presets.workflowPresetsLoaded) void presets.refreshPresets()
    return () => { cancelled = true }
  }, [isOpen, resourceScope, workspaceProjects.provided])

  // Reset state on open.
  useEffect(() => {
    if (isOpen) {
      setQuery(initialQuery)
      setCategory('quick')
      setScopeFilter(null)
      setSelectedIndex(0)
      // Paint from the subscribed cache immediately. The normal TTL still
      // refreshes stale data without forcing a request into the open path.
      void useChatStore.getState().getActiveSessions()
      setTimeout(() => searchInputRef.current?.focus(), 50)
    }
  }, [isOpen, initialQuery])

  const panelItems = useMemo<PanelItem[]>(() => {
    if (!isOpen || !visibleProductSurfaceIDs(user?.allowed_products).includes(productSurface)) return []
    return (panelEntry?.panels ?? []).filter(panel => panel.id !== 'dashboard' && panel.id !== 'report').flatMap(panel => {
      const common = { type: 'panel' as const, isActive: false as const, lastAccessedAt: 0 as const, hasLocalActivity: false as const, panelId: panel.id }
      return [
        { ...common, id: `panel:${panel.id}`, label: panel.label, subtitle: `Panel${panel.group ? ` · ${panel.group}` : ''}`, searchText: `${panel.label} ${panel.id} ${panel.group ?? ''} ${panelSearchAliases[panel.id] ?? ''}` },
        ...(panel.sections ?? []).map(section => ({
          ...common, id: `panel:${panel.id}:${section.id}`, label: section.label, subtitle: `Panel tab · ${panel.label}`, sectionId: section.id,
          searchText: `${section.label} ${section.id} ${section.keywords ?? ''} ${panel.label} ${panelSearchAliases[panel.id] ?? ''}`,
        })),
      ]
    })
  }, [isOpen, navigationItems, productSurface, panelEntry, user?.allowed_products])

  // All products share navigation; stable product metadata owns project routing.
  const allItems = useMemo<QuickSwitcherItem[]>(() => {
    if (!isOpen) return []

    const { tabs: agentWorksTabs, sessions: agentWorksSessions } = scopeQuickSwitcherToAgentWorks(chatTabs, activeSessions)
    const crewTabs = Object.fromEntries(
      Object.entries(chatTabs).filter(([, tab]) => tab.metadata?.agentProfileId === 'work'),
    )
    const crewSessionIds = new Set(Object.values(crewTabs).map(tab => tab.sessionId).filter(Boolean))
    const sharedSessions = activeSessions.filter(session =>
      agentWorksSessions.some(candidate => candidate.session_id === session.session_id) ||
      crewSessionIds.has(session.session_id) ||
      isWorkProductSession(session),
    )
    const allTabs = { ...agentWorksTabs, ...crewTabs }
    const activeSessionsByID = new Map<string, ActiveSessionInfo>()
    for (const session of sharedSessions.filter(isVisibleActivitySession)) {
      activeSessionsByID.set(session.session_id, session)
    }
    const visibleActiveSessions = Array.from(activeSessionsByID.values())

    const builderStateSuffix = (tab?: ChatTab): string => {
      if (!tab?.hasRunningBgAgents) return ''
      return tab.isStreaming || tab.isSyntheticTurn ? ' · builder busy' : ' · builder idle'
    }

    const chatItems: ChatTabItem[] = Object.values(agentWorksTabs)
      .filter(tab => tab.metadata?.mode === 'multi-agent')
      .sort((a, b) => a.createdAt - b.createdAt)
      .map(tab => {
        const activeSession = tab.sessionId ? visibleActiveSessions.find(session => session.session_id === tab.sessionId) : undefined
        const streamingLabel = tab.isStreaming ? 'Streaming...' : tab.isCompleted ? 'Completed' : tab.sessionId ? 'Active' : 'New'
        return {
          type: 'chat' as const,
          id: `chat:${tab.tabId}`,
          label: tab.name,
          subtitle: `Chat · ${streamingLabel}${builderStateSuffix(tab)}${activeSessionSuffix(activeSession)}`,
          searchText: activeSessionSearchText(activeSession),
          isActive: productSurface === 'agentworks' && isChatMode && tab.tabId === activeTabId,
          lastAccessedAt: tab.lastAccessedAt || tab.createdAt || 0,
          tabId: tab.tabId,
          activeSession,
          hasLocalActivity: tabHasRunningWork(tab),
        }
      })

    const crewItems: CrewChatItem[] = Object.values(crewTabs)
      // Other people's agents (watch-only tabs) are not in the person's own list, as in the tab strip.
      .filter(tab => !tab.metadata?.isScheduledRun && !tab.metadata?.isBotRun && !tab.metadata?.isViewOnly && tab.metadata?.agentProfileTabCanWrite !== false)
      .sort((a, b) => (b.lastAccessedAt || b.createdAt || 0) - (a.lastAccessedAt || a.createdAt || 0))
      .map(tab => {
        const activeSession = tab.sessionId ? visibleActiveSessions.find(session => session.session_id === tab.sessionId) : undefined
        const project = tab.metadata?.agentProfileProjectTitle || 'Project'
        const role = tab.metadata?.agentProfileBuilder ? 'Builder' : isWorkSideChatTab(tab) || tab.metadata?.agentProfileIsDefaultAgent ? tab.name : 'Builder'
        const projectId = workProjectIdForTab(tab) || undefined
        return {
          type: 'crew' as const,
          id: `crew:${tab.tabId}`,
          label: projectId ? role : project,
          projectId,
          projectLabel: project,
          subtitle: projectId ? `${builderStateSuffix(tab)}${activeSessionSuffix(activeSession)}`.replace(/^ · /, '') : `Project · ${role}${builderStateSuffix(tab)}${activeSessionSuffix(activeSession)}`,
          searchText: `${project} ${role} ${activeSessionSearchText(activeSession)}`,
          isActive: productSurface === 'work' && tab.tabId === activeTabId,
          lastAccessedAt: tab.lastAccessedAt || tab.createdAt || 0,
          tabId: tab.tabId,
          activeSession,
          hasLocalActivity: tabHasRunningWork(tab),
        }
      })

    const desktop = hasDesktopConnections()
    const here = getRawActiveWorkspaceId()
    const currentConnected = isChatIdentityCurrent(connectedWork.identity)
    const remoteInventory = currentConnected ? connectedWork.inventory : {}
    const rawLocations = desktop
      ? connectedLocations(connectedWork)
      : currentConnected
        ? connectedWork.connections
        : []
    const effectiveConnections: DesktopConnection[] = rawLocations.some(connection => connection.id === here)
      ? rawLocations
      : [{ id: here, name: '', server: '' }, ...rawLocations]

    const activeSidebarProjects: MenuProject[] = workspaceProjects.provided
      ? workspaceProjects.projects.map(project => ({
          ...project,
          selected: productSurface === 'work' && selectedWorkProjectId === project.id,
        }))
      : crewDirectory.map(crew => ({
          id: crew.id,
          name: crew.title,
          kind: 'crew' as const,
          role: crew.role,
          mode: (crew.shared && !crew.shared.canBuild ? 'run' : 'builder') as 'builder' | 'run',
          owned_by_caller: !crew.shared,
          owner_name: crew.shared?.ownerUsername || crew.shared?.ownerId,
          shared_line: crew.shared ? `Shared by ${crew.shared.ownerUsername || crew.shared.ownerId}` : undefined,
          selected: productSurface === 'work' && selectedWorkProjectId === crew.id,
        }))

    const sidebarCrewItems: CrewChatItem[] = collectSidebarMenuProjects({
      activeConnectionId: here,
      activeProjects: activeSidebarProjects,
      connections: effectiveConnections,
      inventory: remoteInventory,
      onlinePlaces: currentConnected ? connectedWork.onlinePlaces : [],
      selectedWorkProjectId,
      captureMode: isCaptureMode(),
    }).map(project => {
      const isLocal = project.connection.id === here
      const open = isOpenSidebarProject(project, here, selectedWorkProjectId)
      if (isLocal) {
        const agentWorks = isOwnAgentWorks({ role: project.role, shared: project.owned_by_caller === false })
        const owner = project.shared_line
          ? project.shared_line
          : project.owned_by_caller === false && project.owner_name
            ? `shared by ${project.owner_name}`
            : 'yours'
        return {
          type: 'crew' as const,
          id: `crew-project:${project.id}`,
          label: project.name,
          subtitle: agentWorks ? AGENTWORKS_SUBTITLE : `Project · ${owner}`,
          searchText: `${agentWorks ? `${project.name} project` : project.name} ${project.shared_line || ''} ${project.owner_name || ''}`.trim(),
          agentWorks,
          isActive: productSurface === 'work' && open,
          lastAccessedAt: 0,
          projectId: project.id,
          hasLocalActivity: false,
          icon: project.icon,
        }
      }
      return {
        type: 'crew' as const,
        id: `crew-network:${project.connection.id}:${project.id}`,
        label: project.name,
        subtitle: `Project · ${project.connection.id === 'local' ? 'on your Mac' : `on ${project.connection.name}`}${project.shared_line ? ` · ${project.shared_line}` : project.owned_by_caller === false && project.owner_name ? ` · shared by ${project.owner_name}` : ''}`,
        searchText: `${project.name} ${project.connection.name} ${project.shared_line || ''} ${project.owner_name || ''}`.trim(),
        isActive: productSurface === 'work' && open,
        lastAccessedAt: 0,
        projectId: project.id,
        connectionId: project.connection.id,
        hasLocalActivity: false,
        icon: project.icon,
      }
    })

    const workflowItems: WorkflowItem[] = workflowPresets
      .filter(preset => preset.selectedFolder?.filepath)
      .map(preset => {
        const matchingActiveSessions = visibleActiveSessions.filter(session =>
          !isWorkProductSession(session) && workflowSessionMatchesPreset(session, preset, agentWorksTabs),
        )
        const activeSession = pickWorkflowActiveSession(matchingActiveSessions, preset, agentWorksTabs)
        const workflowTab = Object.values(agentWorksTabs).find(tab =>
          tab.metadata?.mode === 'workflow' && tab.metadata?.presetQueryId === preset.id,
        )
        const activeCountSuffix = matchingActiveSessions.length > 1 ? ` · ${matchingActiveSessions.length} active runs` : ''
        return {
          type: 'workflow' as const,
          id: `workflow:${preset.id}`,
          label: preset.label,
          subtitle: `Workflow${builderStateSuffix(workflowTab)}${activeSessionSuffix(activeSession)}${activeCountSuffix}`,
          searchText: `${preset.selectedFolder!.filepath} ${activeSessionSearchText(activeSession)}`,
          isActive: productSurface === workflowSurfaceForPreset(preset.id) && isWorkflowMode && preset.id === activePresetId,
          lastAccessedAt: recentPresetAccessedAt[preset.id] || (() => {
            const recentIndex = recentPresetOrder.indexOf(preset.id)
            return recentIndex >= 0 ? 1_000_000 - recentIndex : 0
          })(),
          preset,
          activeSession,
          hasLocalActivity: !!workflowTab && tabHasRunningWork(workflowTab),
        }
      })

    const listedTabIds = new Set([...chatItems, ...crewItems].map(item => item.tabId))
    const activeItems: ActiveWorkItem[] = visibleActiveSessions
      .map(session => {
        const tab = findTabForSession(allTabs, session.session_id)
        const crew = isWorkProductSession(session)
        const workflow = !crew && isWorkflowSession(session)
        const status = activeSessionStatusLabel(session)
        const current = session.current_execution_name ? ` · ${session.current_execution_name}` : ''
        const origin = sessionOriginLabel(session)
        const coveredByTab = !!tab && listedTabIds.has(tab.tabId)
        const coveredByAutomation = !crew && workflow &&
          workflowItems.some(item => workflowSessionMatchesPreset(session, item.preset, agentWorksTabs))
        return {
          type: 'active' as const,
          id: `active:${session.session_id}`,
          label: titleWithoutOrigin(activeSessionLabel(session), origin),
          subtitle: `${crew ? 'Active project work' : workflow ? 'Active automation' : 'Active chat'} · ${origin} · ${status}${current}`,
          searchText: session.session_id,
          activeScopeOnly: coveredByTab || coveredByAutomation,
          isActive: !!tab && tab.tabId === activeTabId && productSurface === (crew ? 'work' : 'agentworks'),
          lastAccessedAt: tab?.lastAccessedAt || tab?.createdAt || Date.parse(session.last_activity || session.created_at || '') || 0,
          session,
          tabId: tab?.tabId,
          mode: workflow ? 'workflow' : 'multi-agent',
        }
      })

    workflowItems.sort((a, b) => {
      const aIdx = recentPresetOrder.indexOf(a.preset.id)
      const bIdx = recentPresetOrder.indexOf(b.preset.id)
      if (aIdx !== -1 && bIdx !== -1) return aIdx - bIdx
      if (aIdx !== -1) return -1
      if (bIdx !== -1) return 1
      return a.label.localeCompare(b.label)
    })

    const projectItems = [...activeItems, ...crewItems, ...chatItems, ...workflowItems, ...sidebarCrewItems].sort((a, b) => {
      const activityOrder = compareItemActivity(a, b)
      if (activityOrder) return activityOrder
      if (a.type !== b.type) return itemTypeRank(a) - itemTypeRank(b)
      return a.label.localeCompare(b.label)
    })
    const visibleProducts = new Set(visibleProductSurfaceIDs(user?.allowed_products))
    return [...projectItems.filter(item => {
      if (item.type === 'crew') return visibleProducts.has('work')
      if ((item.type === 'workflow' || item.type === 'chat') && item.preset) return visibleProducts.has('agentworks')
      if (item.type === 'active') {
        if (isWorkProductSession(item.session)) return visibleProducts.has('work')
      }
      return visibleProducts.has('agentworks')
    }), ...(resources.scope === resourceScope ? resources.items : []), ...navigationItems.filter(item => item.scope), ...navigationItems.filter(item => !item.scope), ...panelItems, ...(currentChatFindRoot() ? [chatFindItem] : [])]
  }, [isOpen, isWorkflowMode, isChatMode, productSurface, activePresetId, selectedWorkProjectId, chatTabs, activeSessions, activeTabId, workflowPresets, recentPresetOrder, recentPresetAccessedAt, workspaceProjects.provided, workspaceProjects.projects, crewDirectory, connectedWork, navigationItems, panelItems, user?.allowed_products, resources, resourceScope])

  // Filter and sort
  const matchingItems = useMemo<QuickSwitcherItem[]>(() => {
    const rawQuery = query.toLowerCase().trim()
    const scopeMatch = rawQuery.match(/^@(active|workflows?|chats?|tabs|crew|products?|menus?|panels?|create)\s*/)
    const scope = scopeMatch?.[1] || scopeFilter
    const q = scopeMatch ? rawQuery.slice(scopeMatch[0].length).trim() : rawQuery
    const scoped = scope
      ? allItems.filter(item => {
          // Every running session once: its own row, plus tabs whose only
          // activity is local (no server session yet).
          const creates = (surface: string) => item.type === 'menu' && item.action === 'create' && item.surface === surface
          if (scope === 'create') return item.type === 'menu' && item.action === 'create'
          if (scope === 'active') return item.type === 'active' || (!item.activeSession && item.hasLocalActivity)
          if (scope === 'workflow' || scope === 'workflows') return ((item.type === 'workflow' || item.type === 'chat') && item.preset) || creates('agentworks')
          if (scope === 'product' || scope === 'products') return item.type === 'product'
          if (scope === 'panel' || scope === 'panels') return item.type === 'panel'
          if (scope === 'menu' || scope === 'menus') return item.type === 'menu' || item.type === 'panel' || item.type === 'chat-find'
          if (scope === 'crew') return creates('work') || creates('work') || item.type === 'crew' || (item.type === 'active' && !item.activeScopeOnly && (isWorkProductSession(item.session) || isWorkProductSession(item.session)))
          if (scope === 'chat' || scope === 'chats') return isChatDestination(item)
          return item.type === 'chat' || item.type === 'workflow' || item.type === 'crew'
        })
      : allItems.filter(item => item.type !== 'active' || !item.activeScopeOnly)

    const quick = category === 'quick' && !scope
    const categorized = scoped.filter(item => {
      if (category === 'quick') return !quick || isChatDestination(item) || (item.type === 'crew' && !item.tabId) || item.type === 'panel' ||
        (item.type === 'active' && item.mode === 'multi-agent' && itemHasRunningWork(item))
      if (category === 'all') return true
      if (category === 'chat') return isChatDestination(item)
      if (category === 'crew') return (item.type === 'crew' && !item.tabId) || item.type === 'workflow'
      return item.type === category
    })
    if (!q) return categorized

    const filtered = categorized.filter(item => quickSwitcherMatches(item, q))

    filtered.sort((a, b) => {
      if (quick) {
        const runningOrder = Number(itemHasRunningWork(b)) - Number(itemHasRunningWork(a))
        if (runningOrder) return runningOrder
      }
      const aRank = itemSearchMatchRank(a, q)
      const bRank = itemSearchMatchRank(b, q)
      const matchOrder = aRank - bRank
      if (matchOrder) return matchOrder
      const recencyOrder = b.lastAccessedAt - a.lastAccessedAt
      if (recencyOrder) return recencyOrder
      const activityOrder = compareItemActivity(a, b)
      if (activityOrder) return activityOrder
      return a.label.localeCompare(b.label) || a.id.localeCompare(b.id)
    })

    return filtered
  }, [query, scopeFilter, allItems, category])

  const filteredItems = useMemo<QuickSwitcherRow[]>(() => {
    const explicitScope = query.trim().match(/^@(active|workflows?|chats?|tabs|crew|products?|menus?|panels?|create)\s*/i)?.[1]?.toLowerCase()
    const scope = explicitScope || scopeFilter
    // Group matching agents under their projects; Quick includes all sidebar-listed projects.
    const navigation = category === 'chat' || scope === 'active' ? matchingItems : projectChatTree(matchingItems, allItems)
    const messages = messageEnabled && messageSearch.key === messageKey ? messageSearch.items : []
    const grouped = new Map<string, ResourceItem[]>()
    for (const hit of messages) { const key = hit.chatId || hit.id; grouped.set(key, [...(grouped.get(key) || []), hit]) }
    const hits = Array.from(grouped.values()).flat()
    const q = query.trim().toLowerCase()
    // Exact/prefix name matches are the strongest destination; otherwise keep
    // saved-message hits near the top, as in the approved message-search UI.
    const files = fileEnabled && fileSearch.key === fileKey ? fileSearch.items : []
    const rows = q && navigation[0] && itemSearchMatchRank(navigation[0], q) <= 1 ? [...navigation, ...hits, ...files] : [...hits, ...navigation, ...files]
    return quickSwitcherGroups(rows).flatMap(group => group.rows)
  }, [matchingItems, allItems, query, scopeFilter, category, messageEnabled, messageSearch, messageKey, fileEnabled, fileSearch, fileKey])
  const firstMatchRef = useRef<string | undefined>(undefined)
  firstMatchRef.current = filteredItems[0]?.id

  // Read filteredItems via a ref so this effect does NOT fire on every new
  // array reference — only on real user intent changes (query, mode, open).
  // Otherwise streaming re-renders would snap the selection back on each tick.
  const filteredItemsRef = useRef(filteredItems)
  filteredItemsRef.current = filteredItems
  useEffect(() => {
    if (!query.trim() && !scopeFilter) {
      const items = filteredItemsRef.current
      const runningAlternative = items.findIndex(item => itemHasRunningWork(item) && !item.isActive)
      const firstRunning = items.findIndex(itemHasRunningWork)
      const firstNonActive = items.findIndex(item => item.type !== 'menu' && item.type !== 'product' && !item.isActive)
      setSelectedIndex(runningAlternative >= 0 ? runningAlternative : firstRunning >= 0 ? firstRunning : firstNonActive >= 0 ? firstNonActive : 0)
    } else {
      const match = filteredItemsRef.current.findIndex(item => item.id === firstMatchRef.current)
      setSelectedIndex(Math.max(0, match))
    }
  }, [isOpen, isChatMode, isWorkflowMode, query, scopeFilter])

  // Clamp (don't reset) when the list length changes so a narrowing filter
  // keeps a valid index without discarding the user's position.
  useEffect(() => {
    setSelectedIndex(prev => {
      if (filteredItems.length === 0) return 0
      return Math.min(prev, filteredItems.length - 1)
    })
  }, [filteredItems.length])

  useEffect(() => {
    if (listRef.current && selectedIndex >= 0) {
      const el = document.getElementById(`quick-navigation-${encodeURIComponent(filteredItemsRef.current[selectedIndex]?.id || '')}`)
      el?.scrollIntoView({ block: 'nearest', behavior: 'auto' })
    }
  }, [selectedIndex])

  const handleSelect = useCallback(async (item: QuickSwitcherItem) => {
    if (item.type === 'file') {
      onClose()
      if (item.filepath) requestOpenProjectFile({ path: item.filepath }, true)
      return
    }
    if (item.type === 'artifact' || item.type === 'message') {
      if (item.href) { const target = new URL(item.href, window.location.href); if (target.origin === window.location.origin) window.location.assign(target.href) }
      onClose(); return
    }
    if (item.type === 'schedule') {
      if (item.scheduledProduct) openProductWorkspace(item.scheduledProduct)
      const navigation = quickNavigationItems(useAuthStore.getState().user, useProductSurfaceStore.getState().productSurface).find(candidate => candidate.action === 'schedules')
      if (navigation && openQuickNavigation(navigation)) { useAppStore.setState({ schedulesSearchQuery: item.label, schedulesSearchScope: `${getRawActiveWorkspaceId()}:${useAuthStore.getState().user?.id || ''}` }); onClose() }
      return
    }
    if (item.type === 'chat-find') {
      onClose()
      requestAnimationFrame(openCurrentChatFind)
      return
    }
    if (item.type === 'panel') {
      const current = useProductSurfaceStore.getState().productSurface
      if (current !== productSurface || !quickNavigationItems(useAuthStore.getState().user, current).some(candidate => candidate.surface === current)) return
      const entry = usePanelSwitcherStore.getState().entries[current]
      const panel = entry?.panels.find(candidate => candidate.id === item.panelId)
      if (!panel || (item.sectionId && !panel.sections?.some(section => section.id === item.sectionId))) return
      onClose()
      usePanelSwitcherStore.getState().setToolbarMinimized(false)
      entry?.open(item.panelId, item.sectionId)
      return
    }
    if (item.type === 'product' || item.type === 'menu') {
      if (item.scope) {
        const current = useProductSurfaceStore.getState().productSurface
        if (!quickNavigationItems(useAuthStore.getState().user, current).some(candidate => candidate.id === item.id)) return
        setScopeFilter(item.scope); setQuery(''); setSelectedIndex(0)
        if (listRef.current) listRef.current.scrollTop = 0
        searchInputRef.current?.focus()
        return
      }
      if (openQuickNavigation(item)) onClose()
      return
    }
    if (item.type === 'active') {
      // Shared path with the header activity monitor so opening the same session
      // behaves identically from either surface.
      await openGlobalActivitySession(item.session, {
        title: item.label,
        source: 'quick-switcher',
      })
      onClose()
      return
    }

    if (item.type === 'crew' && item.connectionId && item.projectId) {
      const store = useConnectedWorkStore.getState()
      const connection = store.connections.find(candidate => candidate.id === item.connectionId)
      const status = store.inventory[item.connectionId]?.status
      if (item.connectionId !== 'local' && item.connectionId !== getRawActiveWorkspaceId() && status && status !== 'connected') {
        useChatStore.getState().addToast(`Can't reach ${connection?.name || 'the server'} right now, so ${item.label} can't open here. Try again in a minute, or open it on its website.`, 'error')
        onClose()
        return
      }
      openProjectInPlace(item.connectionId, { surface: 'work', id: item.projectId }, 'quick_switcher')
      onClose()
      return
    }

    if (item.type === 'crew' && !item.tabId && item.projectId) {
      const surfaces = useProductSurfaceStore.getState()
      surfaces.setSelectedWorkProjectId(item.projectId)
      openSidebarProject('crew', item.projectId)
      onClose()
      return
    }

    if ((item.type === 'chat' || item.type === 'crew') && item.tabId) {
      console.log(`%c[QuickSwitcher] Switching to chat tab: ${item.label} (${item.tabId})`, 'color: #FF9800; font-weight: bold')
      if (item.type === 'crew') openAgentTab(item.tabId)
      else openGlobalTab(item.tabId)
      onClose()
      return
    }

    if (item.type !== 'workflow') {
      onClose()
      return
    }

    // Workflow switching
    console.log(`%c[QuickSwitcher] Switching to workflow: ${item.label?.slice(0,30)} (${item.id?.slice(0,8)})`, 'color: #FF9800; font-weight: bold')
    console.time('[QuickSwitcher] workflow-switch-total')

    useProductSurfaceStore.getState().setProductSurface(workflowSurfaceForPreset(item.preset.id))
    await openWorkflowPresetPage(item.preset, {
      activeSession: item.activeSession,
      title: item.label,
      source: 'quick-switcher',
    })
    console.timeEnd('[QuickSwitcher] workflow-switch-total')
    onClose()
  }, [onClose, productSurface])

  const handleKeyDown = useCallback((e: React.KeyboardEvent) => {
    if (e.key === 'ArrowDown') {
      e.preventDefault()
      setSelectedIndex(prev => Math.min(prev + 1, filteredItems.length - 1))
    } else if (e.key === 'ArrowUp') {
      e.preventDefault()
      setSelectedIndex(prev => Math.max(prev - 1, 0))
    } else if (e.key === 'Enter') {
      e.preventDefault()
      if (filteredItems.length > 0 && selectedIndex >= 0 && selectedIndex < filteredItems.length) {
        void handleSelect(filteredItems[selectedIndex])
      }
    } else if (e.key === 'Escape') {
      e.preventDefault()
      onClose()
    }
  }, [filteredItems, selectedIndex, handleSelect, onClose])

  if (!isOpen) return null

  const resourceStatus = (kind: 'artifacts' | 'schedules') => {
    if (resources.scope !== resourceScope || (category !== 'all' && category !== (kind === 'artifacts' ? 'artifact' : 'schedule'))) return null
    if (resources.loading) return <p role="status" className="px-4 py-2 text-xs text-muted-foreground">Loading {kind}…</p>
    if (!resources.error.includes(kind)) return null
    return <button type="button" onClick={() => setResourceAttempt(value => value + 1)} className="px-4 py-2 text-xs text-muted-foreground underline">Some {kind} could not load. Retry</button>
  }
  const messageStatus = <div className="flex items-center gap-3 px-4 py-2 text-xs text-muted-foreground">
    {messageSearch.loading ? <span role="status">Searching messages…</span> : messageSearch.error ? <button type="button" className="underline" onClick={() => setMessageAttempt(value => value + 1)}>Message search could not finish. Retry</button> : messageSearch.cursor ? <button type="button" className="underline" onClick={() => setMessageAttempt(value => value + 1)}>{messageSearch.items.length ? 'Search older messages' : 'No matches in messages searched so far · Search older messages'}</button> : <span>{messageSearch.items.length ? 'Message search complete' : 'No matching messages'}</span>}
  </div>

  const placeholder = category === 'quick' && !scopeFilter ? 'Find projects, agents and panels…' : category === 'chat' ? 'Search chat names and messages…' : category === 'file' ? 'Search files in this project…' : 'Search…'
  const emptyText = query ? 'No matching items' : scopeFilter ? 'No items in this list' : category === 'quick' ? 'No projects, agents or panels to switch to.' : 'No work to switch to. Search for a product or menu.'
  return (
    <div
      className="fixed inset-0 z-50 flex items-start justify-center pt-[20vh]"
      onClick={onClose}
    >
      {/* Backdrop */}
      <div className="absolute inset-0 bg-black/50" />

      {/* Dialog */}
      <div
        role="dialog" aria-modal="true" aria-label="Quick navigation"
        className="relative w-[min(46rem,calc(100vw-2rem))] bg-white dark:bg-gray-800 border border-gray-200 dark:border-gray-700 rounded-xl shadow-2xl overflow-hidden text-gray-900 dark:text-gray-100"
        onClick={e => e.stopPropagation()}
      >
        {/* Search input */}
        <div className="flex items-center gap-3 px-4 py-3 border-b border-gray-200 dark:border-gray-700">
          <Search className="w-5 h-5 text-gray-400 flex-shrink-0" />
          {scopeFilter && <button type="button" aria-label="Show all work and navigation" title="Clear filter"
            onClick={() => { setScopeFilter(null); if (listRef.current) listRef.current.scrollTop = 0; searchInputRef.current?.focus() }}
            className="flex shrink-0 items-center gap-1 rounded bg-secondary px-2 py-1 text-xs text-secondary-foreground">
            {navigationItems.find(item => item.scope === scopeFilter)?.label}<X className="h-3 w-3" aria-hidden="true" />
          </button>}
          <input
            ref={searchInputRef}
            role="combobox"
            aria-expanded="true"
            aria-controls="quick-navigation-results"
            aria-autocomplete="list"
            aria-activedescendant={filteredItems[selectedIndex] ? `quick-navigation-${encodeURIComponent(filteredItems[selectedIndex].id)}` : undefined}
            type="text"
            placeholder={placeholder}
            value={query}
            onChange={e => setQuery(e.target.value)}
            onKeyDown={handleKeyDown}
            className="flex-1 bg-transparent text-sm text-foreground placeholder:text-muted-foreground focus:outline-none"
          />
          <kbd className="hidden sm:inline-flex px-1.5 py-0.5 text-[10px] font-mono text-gray-400 bg-gray-100 dark:bg-gray-700 rounded">
            ESC
          </kbd>
        </div>


        <div role="tablist" aria-label="Search categories" className="flex gap-1 overflow-x-auto border-b border-border px-4 py-2">
          {searchCategories.filter(choice => choice.id !== 'file' || filesFolder).map(choice => <button key={choice.id} type="button" role="tab" aria-selected={category === choice.id} onClick={() => { setCategory(choice.id); setScopeFilter(null); setSelectedIndex(0); searchInputRef.current?.focus() }} className={`shrink-0 rounded-md px-2.5 py-1 text-xs ${category === choice.id ? 'bg-muted text-foreground' : 'text-muted-foreground hover:bg-muted'}`}>{choice.label}</button>)}
        </div>
        {/* Item list */}
        <div ref={listRef} id="quick-navigation-results" role="listbox" aria-label="Search results" className="overflow-y-auto max-h-[48vh]">
          {filteredItems.length === 0 ? (
            <div className="px-4 py-8 text-center text-muted-foreground text-sm">
              {emptyText}
            </div>
          ) : (
            null
          )}
          <QuickSwitcherResultGroups rows={filteredItems} footers={{
            artifact: resourceStatus('artifacts'), schedule: resourceStatus('schedules'),
            message: messageEnabled && messageSearch.key === messageKey ? messageStatus : null,
            file: fileEnabled && fileSearch.key === fileKey && (fileSearch.loading || fileSearch.error || !fileSearch.items.length) ? <p role="status" className="px-4 py-2 text-xs text-muted-foreground">{fileSearch.loading ? 'Searching files…' : fileSearch.error ? 'File search could not finish.' : 'No matching files'}</p> : null,
          }} renderRow={(item, index) => {
              const isSelected = index === selectedIndex
              const ItemIcon = item.type === 'file' ? FileText : item.type === 'artifact' ? LayoutGrid : item.type === 'schedule' ? CalendarClock : item.type === 'chat-find' ? Search : item.type === 'panel' ? PanelRight : item.type === 'workflow'
                ? Layers
                : item.type === 'product'
                  ? LayoutGrid
                : item.type === 'menu'
                  ? item.action === 'providers' ? Cpu : item.action === 'users' ? Users : item.action === 'mcp' ? Plug : item.action === 'schedules' ? CalendarClock : Activity
                : item.type === 'crew'
                  ? Users
                : item.type === 'active'
                  ? Activity
                  : MessageSquare
              const activeSession = itemActiveSession(item)
              return (
                <React.Fragment key={item.id}>
                {item.type === 'message' && (filteredItems[index - 1]?.type !== 'message' || (filteredItems[index - 1] as ResourceItem).chatId !== item.chatId) && <h3 className="px-4 pb-1 pt-3 text-xs font-medium text-muted-foreground">{item.label}</h3>}
                <div
                  data-navigation-id={item.id}
                  data-navigation-parent={item.treeChild ? projectTreeKey(item) : undefined}
                  id={`quick-navigation-${encodeURIComponent(item.id)}`}
                  role="option"
                  aria-selected={isSelected}
                  aria-label={item.treeChild ? `${item.treeParentLabel} · ${item.label}` : undefined}
                  className={`relative ${item.treeChild ? 'pl-10 pr-4' : 'px-4'} py-2.5 cursor-pointer flex items-center gap-3 transition-colors ${
                    isSelected
                      ? 'bg-muted'
                      : 'hover:bg-muted/60'
                  }`}
                  onMouseEnter={() => setSelectedIndex(index)}
                  onMouseDown={e => { e.preventDefault(); void handleSelect(item) }}
                >
                  {item.treeChild && <span aria-hidden="true" className={`pointer-events-none absolute left-6 top-0 border-l border-border ${item.treeLastChild ? 'h-1/2' : 'bottom-0'}`} />}
                  {item.treeChild && <span aria-hidden="true" className="pointer-events-none absolute left-6 top-1/2 w-3 border-t border-border" />}
                  {item.treeChild ? <MessageSquare aria-hidden="true" className="h-4 w-4 shrink-0 text-muted-foreground" /> : item.type === 'product' || item.type === 'menu'
                    ? <QuickNavigationIcon item={item} />
                    : item.type === 'crew'
                    ? item.agentWorks ? <AgentWorksIcon /> : <EntityIdentityIcon icon={item.icon} label={item.label} neutral />
                    : <ItemIcon className="w-4 h-4 flex-shrink-0 text-muted-foreground" />}
                  <div className="flex-1 min-w-0">
                    <div className="flex items-center gap-2">
                      <span className="text-sm font-medium truncate text-foreground">
                        {item.type === 'message' ? item.sender || 'Message' : item.label}
                      </span>
                      {!item.treeChild && <span className="text-[10px] px-1.5 py-0.5 rounded-full bg-secondary text-secondary-foreground font-medium flex-shrink-0">
                        {(item.type === 'menu' || item.type === 'product') && item.scope ? 'browse' : item.type === 'menu' && item.action === 'create' ? 'create' : item.type === 'workflow' ? ('Workflow') : item.type === 'crew' ? 'Project' : item.type === 'chat-find' ? 'search' : item.type}
                      </span>}
                      {item.type === 'message' && item.at && <time className="ml-auto shrink-0 text-[10px] text-muted-foreground" dateTime={item.at}>{new Date(item.at).toLocaleString()}</time>}
                      {activeSession && item.type !== 'active' && (
                        runtimeNeedsUserInput(activeSession) ? (
                          <span className="text-[10px] px-1.5 py-0.5 rounded-full bg-secondary text-secondary-foreground font-medium flex-shrink-0">
                            needs input
                          </span>
                        ) : (
                          <span className="text-[10px] px-1.5 py-0.5 rounded-full bg-secondary text-secondary-foreground font-medium flex-shrink-0">
                            active
                          </span>
                        )
                      )}
                      {!activeSession && itemHasRunningWork(item) && (
                        <span className="text-[10px] px-1.5 py-0.5 rounded-full bg-secondary text-secondary-foreground font-medium flex-shrink-0">
                          running
                        </span>
                      )}
                      {item.isActive && (
                        <span className="text-[10px] px-1.5 py-0.5 rounded-full bg-secondary text-secondary-foreground font-medium flex-shrink-0">
                          current
                        </span>
                      )}
                    </div>
                    {item.subtitle && <div className="text-xs text-muted-foreground truncate">{item.type === 'message' ? <SearchMatch text={item.subtitle} query={query} /> : item.subtitle}</div>}

                  </div>
                </div>
                </React.Fragment>
              )
            }} />
        </div>

        {/* Footer */}
        <div className="border-t border-gray-200 bg-gray-50 dark:border-gray-700 dark:bg-gray-900/50">
          <div className="px-4 py-2 text-[11px] text-gray-400 dark:text-gray-500 flex flex-wrap items-center justify-between gap-x-3 gap-y-2">
            <div className="flex items-center gap-3 min-w-0">
              <span><kbd className="px-1 py-0.5 bg-gray-200 dark:bg-gray-600 rounded text-[10px]">↑↓</kbd> navigate</span>
              <span><kbd className="px-1 py-0.5 bg-gray-200 dark:bg-gray-600 rounded text-[10px]">↵</kbd> open</span>
            </div>
            <TooltipProvider delayDuration={150}>
              <nav aria-label="Quick navigation shortcuts" className="order-last flex w-full min-w-0 flex-wrap items-center justify-center gap-1 sm:order-none sm:w-auto sm:flex-1">
                {footerItems.map(item => <Tooltip key={item.id}>
                  <TooltipTrigger asChild><button type="button" aria-label={item.label} title={item.label}
                    aria-pressed={item.scope ? scopeFilter === item.scope : undefined}
                    onClick={() => { void handleSelect(item) }}
                    className={`grid h-7 w-7 shrink-0 place-items-center rounded-md transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary ${item.scope && scopeFilter === item.scope ? 'bg-primary/10 text-primary' : 'text-muted-foreground hover:bg-secondary hover:text-foreground'}`}>
                    <QuickNavigationIcon item={item} />
                  </button></TooltipTrigger>
                  <TooltipContent side="top">{item.label}</TooltipContent>
                </Tooltip>)}
              </nav>
            </TooltipProvider>
            <span className="flex-shrink-0"><kbd className="px-1 py-0.5 bg-gray-200 dark:bg-gray-600 rounded text-[10px]">esc</kbd> close</span>
          </div>
        </div>
      </div>
    </div>
  )
}

export default QuickSwitcher
