import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import {
  Activity,
  AlertCircle,
  Bell,
  BellOff,
  Check,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  CircleHelp,
  FileCode2,
  GitBranch,
  Laptop,
  Loader2,
  MessageSquare,
  RefreshCw,
  Settings,
  ShieldQuestion,
  Sparkles,
  Square,
  X,
} from 'lucide-react'
import { agentApi } from '../../services/api'
import type { ActiveSessionInfo } from '../../services/api-types'
import {
  gitActionError,
  workspaceGitApi,
  type GitChangedFile,
  type GitRepo,
} from '../../services/workspaceGit'
import {
  loadNotifySettings,
  notifyDeviceId,
  notifyDevicesChangedEvent,
  notifyErrorToast,
  notifyNeedsHomeScreen,
  NOTIFY_HOME_SCREEN_HINT,
  saveNotifyNeedsMe,
  turnNotificationsOff,
  turnNotificationsOn,
  webPushSupported,
  type NotifySettings,
} from '../../services/notifications'
import { useChatStore, type ChatTab } from '../../stores/useChatStore'
import { useCrewAgentsStore } from '../chat/AgentCard'
import { useProductNavigationToolbarStore } from '../../stores/useProductNavigationToolbarStore'
import { useLiveRefetch } from '../../hooks/useLiveRefetch'
import { activateTab } from '../../utils/activateTab'
import { fillLastAgentDraft, fillOwnTabDraft } from '../../utils/agentPurposeDraft'
import { isProductProjectSession, isVisibleActivitySession } from '../../utils/activitySessions'
import { isWorkProductSession, openGlobalActivitySession, openGlobalTab } from '../../utils/globalProductNavigation'
import { runtimeNeedsUserInput, sessionRuntimeStatus } from '../../utils/runtimeActivity'
import { sendWorkspacePaneMessageToChat } from '../../utils/workspacePaneChat'
import { isInternalChildSession } from '../../utils/workflowSessionKinds'
import { NeedCard } from '../../products/work/ActivitySection'
import { refreshCrewPlace, useYourComputerSummary } from '../../products/work/YourComputerPanel'
import { teamRequest, type TeamTarget } from '../../products/work/teamApi'
import type { TeamNeedAnswer } from '../../products/work/TeamActivity'
import { useTeamCrews } from './TeamMonitor'
import { MarkdownRenderer } from '../ui/MarkdownRenderer'
import {
  collectRecentlyFinished,
  collectUnifiedNeeds,
  extractLastStepStats,
  formatRelativeTimeShort,
  isMacRelayedSessionId,
  matchesMobileScope,
  MOBILE_RECENTLY_FINISHED_INITIAL_LIMIT,
  mobileCompanionTabFromSearch,
  mobileSessionProjectId,
  mobileTabProjectId,
  type MobileCompanionTab,
  type MobileProjectScope,
  type RecentlyFinishedItem,
  type StepUsageBadge,
  type TeamNeedSource,
  type TurnContextPreview,
  type UnifiedNeedItem,
} from '../../utils/mobileCompanion'

const APPROVAL_BUTTON_TEXT: Record<string, string> = { Allow: 'Approve', Deny: 'Decline' }
const RECENT_SEEN_STORAGE_KEY = 'agentworks:mobile-recent-seen:v1'
const RECENT_SEEN_MAX_ENTRIES = 200

function loadSeenFinishedMap(): Record<string, number> {
  try {
    const raw = window.localStorage.getItem(RECENT_SEEN_STORAGE_KEY)
    if (!raw) return {}
    const parsed = JSON.parse(raw) as unknown
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return {}
    const out: Record<string, number> = {}
    for (const [k, v] of Object.entries(parsed as Record<string, unknown>)) {
      if (typeof v === 'number' && Number.isFinite(v) && v > 0) out[k] = v
    }
    return out
  } catch {
    return {}
  }
}

function saveSeenFinishedMap(map: Record<string, number>) {
  try {
    const entries = Object.entries(map)
      .sort((a, b) => b[1] - a[1])
      .slice(0, RECENT_SEEN_MAX_ENTRIES)
    window.localStorage.setItem(RECENT_SEEN_STORAGE_KEY, JSON.stringify(Object.fromEntries(entries)))
  } catch {
    /* ignore storage quota / private mode */
  }
}

interface HandledItem {
  id: string
  agentName: string
  projectId?: string
  projectName?: string
  summary: string
  outcome: string
}

interface MobileCompanionProps {
  projectId: string
  projectName: string
  workspacePath: string
  activeTabId: string | null
  activeSessionId: string | null
  chatOnly: boolean
  onOpenWorkspace?: () => void
  chat: ReactNode
}

function StepPill({ stat, compact = false }: { stat: StepUsageBadge | null; compact?: boolean }) {
  if (!stat) return null
  return (
    <span
      className={`inline-flex shrink-0 items-center rounded-full px-2 py-0.5 font-mono text-[10.5px] leading-tight ${
        stat.heavy
          ? 'bg-amber-500/15 text-amber-800 dark:text-amber-300'
          : 'bg-muted text-muted-foreground'
      }`}
    >
      {compact ? stat.shortLabel : stat.label}
    </span>
  )
}

function ProjectPill({ name, show }: { name?: string; show: boolean }) {
  if (!show || !name) return null
  return (
    <span className="inline-flex max-w-[140px] shrink-0 items-center truncate rounded-md bg-muted px-1.5 py-0.5 text-[10.5px] font-medium leading-tight text-muted-foreground">
      {name}
    </span>
  )
}

function TurnContextBlock({
  itemId,
  agentName,
  turnContext,
  fallbackSummary,
  skipAssistantIfSameAs,
  expandedUser,
  expandedAi,
  onToggleUser,
  onToggleAi,
}: {
  itemId: string
  agentName: string
  turnContext?: TurnContextPreview
  fallbackSummary?: string
  skipAssistantIfSameAs?: string
  expandedUser: ReadonlySet<string>
  expandedAi: ReadonlySet<string>
  onToggleUser: (id: string) => void
  onToggleAi: (id: string) => void
}) {
  const userMessage = turnContext?.userMessage?.trim() || ''
  const rawAi = turnContext?.assistantMessage?.trim() || fallbackSummary?.trim() || ''
  const assistantMessage =
    skipAssistantIfSameAs && rawAi.toLowerCase() === skipAssistantIfSameAs.trim().toLowerCase() ? '' : rawAi

  if (!userMessage && !assistantMessage) return null

  const isLongUser = userMessage.length > 140 || userMessage.includes('\n')
  const isUserOpen = expandedUser.has(itemId)
  const isLongAi = assistantMessage.length > 260 || assistantMessage.split('\n').length > 5
  const isAiOpen = expandedAi.has(itemId)

  return (
    <div className="space-y-2.5" data-testid="mobile-need-turn-context">
      {userMessage && (
        <div className="space-y-1">
          <div className="text-[10px] font-semibold uppercase tracking-wider text-muted-foreground">You</div>
          <div
            className={`rounded-r-lg border-l-2 border-border bg-muted/60 px-2.5 py-1.5 text-xs leading-relaxed text-foreground whitespace-pre-wrap break-words ${
              isLongUser && !isUserOpen ? 'line-clamp-2' : ''
            }`}
          >
            {userMessage}
          </div>
          {isLongUser && (
            <button
              type="button"
              onClick={() => onToggleUser(itemId)}
              className="text-[11.5px] font-medium text-muted-foreground hover:text-foreground"
            >
              {isUserOpen ? 'Show less' : 'Show full message'}
            </button>
          )}
        </div>
      )}

      {assistantMessage && (
        <div className="space-y-1">
          <div className="text-[10px] font-semibold uppercase tracking-wider text-muted-foreground">{agentName}</div>
          <div className="relative">
            <div className={isLongAi && !isAiOpen ? 'max-h-40 overflow-hidden' : ''}>
              <MarkdownRenderer
                content={assistantMessage}
                compactImages
                disablePathLinking
                className="text-[12.5px] leading-relaxed"
              />
            </div>
            {isLongAi && !isAiOpen && (
              <div
                aria-hidden="true"
                className="pointer-events-none absolute inset-x-0 bottom-0 h-11 bg-gradient-to-t from-card via-card/90 to-transparent"
              />
            )}
          </div>
          {isLongAi && (
            <button
              type="button"
              onClick={() => onToggleAi(itemId)}
              className="text-[11.5px] font-medium text-muted-foreground hover:text-foreground"
            >
              {isAiOpen ? 'Show less' : 'Show full response'}
            </button>
          )}
        </div>
      )}
    </div>
  )
}

function ProjectScopeBar({
  scope,
  projectName,
  onChange,
}: {
  scope: MobileProjectScope
  projectName: string
  onChange: (next: MobileProjectScope) => void
}) {
  return (
    <div
      role="tablist"
      aria-label="Project scope"
      className="mb-3 inline-flex max-w-full items-center rounded-lg border border-border bg-muted/40 p-0.5"
    >
      <button
        type="button"
        role="tab"
        aria-selected={scope === 'all'}
        data-testid="mobile-scope-all"
        onClick={() => onChange('all')}
        className={`shrink-0 rounded-md px-2.5 py-1 text-[11.5px] font-medium transition-colors ${
          scope === 'all'
            ? 'bg-background text-foreground shadow-sm'
            : 'text-muted-foreground hover:text-foreground'
        }`}
      >
        All projects
      </button>
      <button
        type="button"
        role="tab"
        aria-selected={scope === 'current'}
        data-testid="mobile-scope-current"
        onClick={() => onChange('current')}
        className={`max-w-[180px] truncate rounded-md px-2.5 py-1 text-[11.5px] font-medium transition-colors ${
          scope === 'current'
            ? 'bg-background text-foreground shadow-sm'
            : 'text-muted-foreground hover:text-foreground'
        }`}
      >
        {projectName}
      </button>
    </div>
  )
}

function fileStatusBadge(status: GitChangedFile['status']) {
  switch (status) {
    case 'added':
    case 'untracked':
      return { text: status === 'untracked' ? '?' : 'A', cls: 'bg-emerald-500/15 text-emerald-700 dark:text-emerald-300' }
    case 'deleted':
      return { text: 'D', cls: 'bg-destructive/15 text-destructive' }
    case 'renamed':
      return { text: 'R', cls: 'bg-sky-500/15 text-sky-700 dark:text-sky-300' }
    case 'conflict':
      return { text: '!', cls: 'bg-amber-500/20 text-amber-800 dark:text-amber-300' }
    default:
      return { text: 'M', cls: 'bg-amber-500/15 text-amber-700 dark:text-amber-300' }
  }
}

function DiffLines({ diff, truncated }: { diff: string; truncated: boolean }) {
  if (!diff.trim()) {
    return <p className="px-3 py-2 text-xs text-muted-foreground">No textual diff available for this file.</p>
  }
  const lines = diff.split('\n')
  return (
    <div className="overflow-x-auto border-t border-border bg-muted/30 font-mono text-[11px] leading-5">
      <div className="min-w-max py-1.5">
        {lines.map((line, idx) => {
          const isAdd = line.startsWith('+') && !line.startsWith('+++')
          const isDel = line.startsWith('-') && !line.startsWith('---')
          const isHunk = line.startsWith('@@')
          const cls = isAdd
            ? 'bg-emerald-500/10 text-emerald-800 dark:text-emerald-300'
            : isDel
              ? 'bg-destructive/10 text-destructive'
              : isHunk
                ? 'bg-muted/70 text-muted-foreground'
                : 'text-foreground/80'
          return (
            <div key={idx} className={`whitespace-pre px-3 ${cls}`}>
              {line || ' '}
            </div>
          )
        })}
      </div>
      {truncated && (
        <p className="border-t border-border px-3 py-1.5 font-sans text-[11px] text-muted-foreground">
          Diff truncated for mobile view. Open on your Mac to inspect the full file.
        </p>
      )}
    </div>
  )
}

function BottomSheet({
  open,
  title,
  onClose,
  children,
}: {
  open: boolean
  title: string
  onClose: () => void
  children: ReactNode
}) {
  if (!open) return null
  return (
    <div className="fixed inset-0 z-50 flex flex-col justify-end bg-foreground/30 backdrop-blur-[1px]" role="dialog" aria-modal="true" aria-label={title}>
      <button type="button" aria-label="Close" onClick={onClose} className="min-h-12 flex-1 cursor-default" />
      <div className="max-h-[82vh] overflow-y-auto rounded-t-2xl border-t border-border bg-background pb-[max(1rem,env(safe-area-inset-bottom))] shadow-2xl">
        <div className="sticky top-0 z-10 flex items-center justify-between border-b border-border bg-background/95 px-4 py-3 backdrop-blur-sm">
          <h2 className="text-sm font-semibold text-foreground">{title}</h2>
          <button
            type="button"
            onClick={onClose}
            aria-label="Close"
            className="inline-flex h-8 w-8 items-center justify-center rounded-full text-muted-foreground hover:bg-muted hover:text-foreground"
          >
            <X className="h-4 w-4" />
          </button>
        </div>
        <div className="p-4">{children}</div>
      </div>
    </div>
  )
}

export function MobileCompanion({
  projectId,
  projectName,
  workspacePath,
  activeTabId,
  activeSessionId,
  chatOnly,
  onOpenWorkspace,
  chat,
}: MobileCompanionProps) {
  const [tab, setTab] = useState<MobileCompanionTab>(() => mobileCompanionTabFromSearch(window.location.search) || 'chat')
  const [projectScope, setProjectScope] = useState<MobileProjectScope>('all')
  const [needFilter, setNeedFilter] = useState<'all' | 'approvals' | 'choices' | 'team'>('all')
  const [showAllRecent, setShowAllRecent] = useState(false)
  const [seenFinishedAt, setSeenFinishedAt] = useState<Record<string, number>>(() => loadSeenFinishedMap())
  const [relativeNow, setRelativeNow] = useState(() => Date.now())
  const [switcherOpen, setSwitcherOpen] = useState(false)
  const [alertsOpen, setAlertsOpen] = useState(false)
  const [macSettingsNoticeOpen, setMacSettingsNoticeOpen] = useState(false)
  const [nudgeDismissed, setNudgeDismissed] = useState(false)

  // Track closed/dismissed/handled/expanded states locally during this phone session.
  const [closedQuestions, setClosedQuestions] = useState<ReadonlySet<string>>(() => new Set())
  const [dismissedChoices, setDismissedChoices] = useState<ReadonlySet<string>>(() => new Set())
  const [expandedUserMsgs, setExpandedUserMsgs] = useState<ReadonlySet<string>>(() => new Set())
  const [expandedAiReplies, setExpandedAiReplies] = useState<ReadonlySet<string>>(() => new Set())
  const [busyNeedId, setBusyNeedId] = useState<string | null>(null)
  const [needError, setNeedError] = useState<Record<string, string>>({})
  const [handled, setHandled] = useState<HandledItem[]>([])
  const [stoppingSessionId, setStoppingSessionId] = useState<string | null>(null)

  const toggleExpandedUser = useCallback((id: string) => {
    setExpandedUserMsgs(prev => {
      const next = new Set(prev)
      if (next.has(id)) next.delete(id)
      else next.add(id)
      return next
    })
  }, [])

  const toggleExpandedAi = useCallback((id: string) => {
    setExpandedAiReplies(prev => {
      const next = new Set(prev)
      if (next.has(id)) next.delete(id)
      else next.add(id)
      return next
    })
  }, [])

  // Register the mobile sidebar menu slot so AppSidebar's hamburger drawer button stays reachable.
  const ownLeadingSlot = useRef<HTMLDivElement | null>(null)
  const registerLeading = useCallback((node: HTMLDivElement | null) => {
    const previous = ownLeadingSlot.current
    ownLeadingSlot.current = node
    if (node || useProductNavigationToolbarStore.getState().leadingTarget === previous) {
      useProductNavigationToolbarStore.setState({ leadingTarget: node })
    }
  }, [])
  useEffect(() => {
    return () => {
      if (ownLeadingSlot.current && useProductNavigationToolbarStore.getState().leadingTarget === ownLeadingSlot.current) {
        useProductNavigationToolbarStore.setState({ leadingTarget: null })
      }
    }
  }, [])

  // Sync URL ?mobile_tab= changes (e.g. tapping a Web Push notification while app is open).
  useEffect(() => {
    const syncFromUrl = () => {
      const requested = mobileCompanionTabFromSearch(window.location.search)
      if (requested) setTab(requested)
    }
    window.addEventListener('popstate', syncFromUrl)
    return () => window.removeEventListener('popstate', syncFromUrl)
  }, [])

  // Store subscriptions.
  const chatTabs = useChatStore(state => state.chatTabs)
  const tabEvents = useChatStore(state => state.tabEvents)
  const activeSessionsCache = useChatStore(state => state.activeSessionsCache)
  const getActiveSessions = useChatStore(state => state.getActiveSessions)
  const addToast = useChatStore(state => state.addToast)

  // Keep active sessions fresh on mobile.
  useEffect(() => {
    if (!document.hidden) void getActiveSessions(true).catch(() => [])
  }, [getActiveSessions])
  useLiveRefetch(() => { void getActiveSessions(true).catch(() => []) }, {
    kinds: ['sessions', 'schedules'],
    fallbackMs: 30_000,
  })

  // Mac connection status for this project.
  const computerPlace = useYourComputerSummary(Boolean(projectId), projectId)
  const isMacProject = chatOnly || computerPlace === 'mac' || computerPlace === 'mac_off' || isMacRelayedSessionId(activeSessionId)
  const macOnline = computerPlace === 'mac' || (isMacProject && computerPlace !== 'mac_off')

  // Team Needs-you cards across Crews.
  const { sources: teamSources } = useTeamCrews()
  const teamNeeds = useMemo<TeamNeedSource[]>(() => {
    const out: TeamNeedSource[] = []
    for (const source of teamSources) {
      for (const crew of source.crews) {
        const live = crew.team_live
        if (!live?.needs?.length) continue
        const target: TeamTarget = {
          project: live.project_id || crew.id,
          connection: live.connection || (source.connectionId === 'local' ? undefined : source.connectionId),
        }
        for (const need of live.needs) {
          out.push({ need, teamTarget: target, teamName: live.name || crew.name })
        }
      }
    }
    return out
  }, [teamSources])

  // Web Push notification status on this phone.
  const [notifySettings, setNotifySettings] = useState<NotifySettings | null>(null)
  const [notifyBusy, setNotifyBusy] = useState(false)
  const [notifyError, setNotifyError] = useState('')
  const reloadNotify = useCallback(() => {
    void loadNotifySettings()
      .then(data => {
        setNotifySettings(data)
        setNotifyError('')
      })
      .catch(() => {
        /* ignore offline/unsupported */
      })
  }, [])
  useEffect(() => {
    reloadNotify()
    window.addEventListener(notifyDevicesChangedEvent, reloadNotify)
    return () => window.removeEventListener(notifyDevicesChangedEvent, reloadNotify)
  }, [reloadNotify])

  const thisDeviceId = useMemo(() => notifyDeviceId(), [])
  const pushEnabledHere = Boolean(notifySettings?.devices.some(d => d.id === thisDeviceId))
  const needsHomeScreen = useMemo(() => notifyNeedsHomeScreen(), [])
  const pushSupported = useMemo(() => webPushSupported(), [])

  const handleTogglePush = async (enable: boolean) => {
    if (!notifySettings) return
    setNotifyBusy(true)
    setNotifyError('')
    try {
      const devices = enable ? await turnNotificationsOn(notifySettings, true) : await turnNotificationsOff()
      setNotifySettings(prev => (prev ? { ...prev, devices } : prev))
      addToast(enable ? 'Phone alerts turned on.' : 'Phone alerts turned off.', 'success')
    } catch (err) {
      const [msg, tone] = notifyErrorToast(err)
      setNotifyError(msg)
      addToast(msg, tone)
    } finally {
      setNotifyBusy(false)
    }
  }

  const handleToggleNeedsMe = async (enabled: boolean) => {
    setNotifyBusy(true)
    try {
      const updated = await saveNotifyNeedsMe(enabled)
      setNotifySettings(updated)
    } catch (err) {
      const [msg, tone] = notifyErrorToast(err)
      addToast(msg, tone)
    } finally {
      setNotifyBusy(false)
    }
  }

  // Visible active sessions: match GlobalActivityMonitor's exact visibility predicate so
  // old idle/completed server sessions never flood the phone's Active or Switcher lists (#4936).
  const visibleSessions = useMemo(
    () =>
      activeSessionsCache.filter(
        session =>
          !isInternalChildSession({
            parentSessionId: session.parent_session_id,
            sessionKind: session.session_kind,
          }) &&
          (!isProductProjectSession(session) || isWorkProductSession(session)) &&
          isVisibleActivitySession(session),
      ),
    [activeSessionsCache],
  )

  const crewAgentsState = useCrewAgentsStore()

  // Live own Mac/Team agent activity reported via TeamMonitor (immediate fallback for running/waiting Mac turns).
  const ownTeamLiveActivity = useMemo(() => {
    const byName = new Map<string, { activity: 'running' | 'waiting'; line?: string }>()
    for (const source of teamSources) {
      for (const crew of source.crews) {
        const live = crew.team_live
        if (!live?.agents?.length) continue
        if ((live.project_id || crew.id) !== projectId) continue
        for (const agent of live.agents) {
          if (!agent.you) continue
          if (agent.activity === 'running' || agent.activity === 'waiting') {
            byName.set(agent.name.trim().toLowerCase(), {
              activity: agent.activity,
              line: agent.waiting || agent.doing || agent.last_message,
            })
          }
        }
      }
    }
    return byName
  }, [teamSources, projectId])

  // Keep relative timestamps fresh while browsing Needs you.
  useEffect(() => {
    if (tab !== 'needs') return
    setRelativeNow(Date.now())
    const id = window.setInterval(() => setRelativeNow(Date.now()), 30_000)
    return () => window.clearInterval(id)
  }, [tab])

  // Map project IDs -> display names from current project, Teams, and active session summaries.
  const projectNamesById = useMemo(() => {
    const names = new Map<string, string>()
    if (projectId && projectName) names.set(projectId, projectName)
    for (const source of teamSources) {
      for (const crew of source.crews) {
        const crewName = crew.team_live?.name || crew.name
        if (crew.id && crewName) names.set(crew.id, crewName)
        if (crew.team_live?.project_id && crewName) names.set(crew.team_live.project_id, crewName)
      }
    }
    for (const session of activeSessionsCache) {
      const pid = mobileSessionProjectId(session)
      if (pid && session.preset_name?.trim() && !names.has(pid)) {
        names.set(pid, session.preset_name.trim())
      }
    }
    return names
  }, [projectId, projectName, teamSources, activeSessionsCache])

  // Unified Needs-you inbox (all projects, then filtered by scope + category).
  const unifiedNeeds = useMemo(
    () =>
      collectUnifiedNeeds({
        chatTabs,
        tabEvents,
        activeSessions: visibleSessions,
        teamNeeds,
        closedQuestionIds: closedQuestions,
        dismissedChoiceIds: dismissedChoices,
        currentProjectId: projectId,
        defaultProjectName: projectName,
        projectNamesById,
      }),
    [chatTabs, tabEvents, visibleSessions, teamNeeds, closedQuestions, dismissedChoices, projectId, projectName, projectNamesById],
  )

  const scopedNeeds = useMemo(
    () => unifiedNeeds.filter(item => matchesMobileScope(item.projectId, projectScope, projectId)),
    [unifiedNeeds, projectScope, projectId],
  )

  const filteredNeeds = useMemo(() => {
    if (needFilter === 'all') return scopedNeeds
    if (needFilter === 'approvals') {
      return scopedNeeds.filter(item => item.kind === 'approval' || item.kind === 'plan' || item.kind === 'question' || item.kind === 'waiting')
    }
    if (needFilter === 'choices') return scopedNeeds.filter(item => item.kind === 'choice')
    return scopedNeeds.filter(item => item.kind === 'team')
  }, [scopedNeeds, needFilter])

  // Recently finished turns across projects (excludes anything already live or waiting in Needs you).
  const excludeRecentSessions = useMemo(() => {
    const ids = new Set<string>()
    for (const item of unifiedNeeds) {
      if (item.kind !== 'team') ids.add(item.sessionId)
    }
    for (const session of visibleSessions) {
      if (session.session_id) ids.add(session.session_id)
    }
    for (const t of Object.values(chatTabs)) {
      if (t.isStreaming && t.sessionId) ids.add(t.sessionId)
    }
    return ids
  }, [unifiedNeeds, visibleSessions, chatTabs])

  const recentlyFinished = useMemo(
    () =>
      collectRecentlyFinished({
        chatTabs,
        tabEvents,
        activeSessions: activeSessionsCache,
        excludeSessionIds: excludeRecentSessions,
        seenFinishedAt,
        scope: projectScope,
        currentProjectId: projectId,
        defaultProjectName: projectName,
        projectNamesById,
        now: relativeNow,
      }),
    [
      chatTabs,
      tabEvents,
      activeSessionsCache,
      excludeRecentSessions,
      seenFinishedAt,
      projectScope,
      projectId,
      projectName,
      projectNamesById,
      relativeNow,
    ],
  )

  const unreadRecentCount = useMemo(() => recentlyFinished.filter(item => item.unread).length, [recentlyFinished])
  const visibleRecentlyFinished = useMemo(
    () => (showAllRecent ? recentlyFinished : recentlyFinished.slice(0, MOBILE_RECENTLY_FINISHED_INITIAL_LIMIT)),
    [recentlyFinished, showAllRecent],
  )

  const markFinishedRead = useCallback((sessionId: string, finishedAtMs: number) => {
    setSeenFinishedAt(prev => {
      const nextStamp = Math.max(prev[sessionId] || 0, finishedAtMs, Date.now())
      if (prev[sessionId] && prev[sessionId] >= finishedAtMs) return prev
      const next = { ...prev, [sessionId]: nextStamp }
      saveSeenFinishedMap(next)
      return next
    })
  }, [])

  const handleMarkAllRecentRead = useCallback(() => {
    setSeenFinishedAt(prev => {
      const next = { ...prev }
      let changed = false
      const nowStamp = Date.now()
      for (const item of recentlyFinished) {
        if (item.unread) {
          next[item.sessionId] = Math.max(next[item.sessionId] || 0, item.finishedAtMs, nowStamp)
          changed = true
        }
      }
      if (!changed) return prev
      saveSeenFinishedMap(next)
      return next
    })
  }, [recentlyFinished])

  // If the user is actively viewing a chat whose turn just finished, mark it read automatically.
  useEffect(() => {
    if (tab !== 'chat' || !activeSessionId) return
    const match = recentlyFinished.find(item => item.sessionId === activeSessionId && item.unread)
    if (match) markFinishedRead(match.sessionId, match.finishedAtMs)
  }, [tab, activeSessionId, recentlyFinished, markFinishedRead])

  // Agent roster for Active tab and Switcher sheet: live running/waiting sessions across work +
  // this project's own non-archived agents in the laptop's exact left-menu order (#4936).
  const agentRoster = useMemo(() => {
    const bySession = new Map<
      string,
      {
        key: string
        tab?: ChatTab
        session?: ActiveSessionInfo
        name: string
        projectId?: string
        project: string
        status: 'needs' | 'running' | 'idle'
        subtitle: string
        stepStat: StepUsageBadge | null
        isCurrent: boolean
        order: number
      }
    >()

    const needSessions = new Set(
      unifiedNeeds
        .filter((item): item is Exclude<UnifiedNeedItem, { kind: 'team' }> => item.kind !== 'team')
        .map(item => item.sessionId),
    )

    for (const session of visibleSessions) {
      if (!session.session_id) continue
      const matchingTab = Object.values(chatTabs).find(t => t.sessionId === session.session_id)
      const needs = needSessions.has(session.session_id) || runtimeNeedsUserInput(session)
      const running = Boolean(matchingTab?.isStreaming) || sessionRuntimeStatus(session) === 'busy'
      const events = tabEvents[session.session_id]
      const sessionProjectId = mobileSessionProjectId(session, matchingTab)
      bySession.set(session.session_id, {
        key: session.session_id,
        tab: matchingTab,
        session,
        name: matchingTab?.name?.trim() || session.title?.trim() || 'Agent',
        projectId: sessionProjectId,
        project:
          session.preset_name?.trim() ||
          (sessionProjectId ? projectNamesById.get(sessionProjectId) : undefined) ||
          projectName,
        status: needs ? 'needs' : running ? 'running' : 'idle',
        subtitle: needs
          ? session.waiting_message?.trim() || 'Waiting for your input'
          : running
            ? session.runtime_state?.phase === 'starting'
              ? 'Starting…'
              : 'Working…'
            : session.git_branch
              ? `Branch: ${session.git_branch}`
              : 'Ready',
        stepStat: extractLastStepStats(events, session),
        isCurrent: Boolean(matchingTab && matchingTab.tabId === activeTabId) || session.session_id === activeSessionId,
        order: -1,
      })
    }

    // Add this project's own non-archived agents in the exact order shown in the laptop left menu.
    const projectOwnTabs: Array<{ tab: ChatTab; name: string; order: number; activity?: 'running' | 'waiting' | null }> = []
    if (crewAgentsState.projectId === projectId && crewAgentsState.agents.length > 0) {
      for (const [idx, agent] of crewAgentsState.agents.entries()) {
        if (agent.ownerId || agent.sidebarHidden) continue
        const tab = chatTabs[agent.tabId]
        if (!tab?.sessionId) continue
        projectOwnTabs.push({
          tab,
          name: agent.name || tab.name?.trim() || 'Agent',
          order: agent.sidebarOrder ?? idx,
          activity: agent.activity,
        })
      }
    } else {
      for (const t of Object.values(chatTabs)) {
        if (!t.sessionId) continue
        if (t.metadata?.agentProfileProjectId !== projectId) continue
        if (t.metadata?.isViewOnly || t.metadata?.isScheduledRun || t.metadata?.isBotRun || t.metadata?.isExecutionRun) continue
        if (t.metadata?.agentProfileTabCanWrite === false || t.metadata?.agentProfileTabPinned === false) continue
        projectOwnTabs.push({
          tab: t,
          name: t.name?.trim() || 'Agent',
          order: t.metadata?.agentProfileTabPosition || 9999,
        })
      }
    }

    for (const entry of projectOwnTabs) {
      const t = entry.tab
      const sessionId = t.sessionId!
      if (bySession.has(sessionId)) continue
      const liveHint = ownTeamLiveActivity.get(entry.name.trim().toLowerCase())
      const needs = needSessions.has(sessionId) || entry.activity === 'waiting' || liveHint?.activity === 'waiting'
      const running = Boolean(t.isStreaming) || entry.activity === 'running' || liveHint?.activity === 'running'
      bySession.set(sessionId, {
        key: sessionId,
        tab: t,
        name: entry.name,
        projectId,
        project: projectName,
        status: needs ? 'needs' : running ? 'running' : 'idle',
        subtitle: needs
          ? liveHint?.line || 'Waiting for you'
          : running
            ? liveHint?.line || 'Working…'
            : 'Ready',
        stepStat: extractLastStepStats(tabEvents[sessionId], null),
        isCurrent: t.tabId === activeTabId,
        order: entry.order,
      })
    }

    const rank = { needs: 0, running: 1, idle: 2 }
    return [...bySession.values()].sort(
      (a, b) => rank[a.status] - rank[b.status] || Number(b.isCurrent) - Number(a.isCurrent) || a.order - b.order,
    )
  }, [
    visibleSessions,
    chatTabs,
    tabEvents,
    unifiedNeeds,
    projectName,
    projectId,
    projectNamesById,
    activeTabId,
    activeSessionId,
    crewAgentsState,
    ownTeamLiveActivity,
  ])

  const scopedRoster = useMemo(
    () => agentRoster.filter(row => matchesMobileScope(row.projectId, projectScope, projectId)),
    [agentRoster, projectScope, projectId],
  )

  const runningCount = useMemo(() => scopedRoster.filter(a => a.status === 'running').length, [scopedRoster])
  const currentTab = activeTabId ? chatTabs[activeTabId] : undefined
  const currentAgentName = currentTab?.name?.trim() || agentRoster.find(a => a.isCurrent)?.name || 'Chat'
  const currentAgentStatus = agentRoster.find(a => a.isCurrent)?.status || (currentTab?.isStreaming ? 'running' : 'idle')

  // Open a tab or session in Chat view (switches projects automatically when needed).
  const openAgentInChat = useCallback(
    async (opts: { tabId?: string; session?: ActiveSessionInfo }) => {
      if (opts.tabId && chatTabs[opts.tabId]) {
        const targetProjectId = mobileTabProjectId(chatTabs[opts.tabId])
        if (targetProjectId && targetProjectId !== projectId) {
          openGlobalTab(opts.tabId)
        } else {
          activateTab(opts.tabId)
        }
        setTab('chat')
        setSwitcherOpen(false)
        return
      }
      if (opts.session) {
        await openGlobalActivitySession(opts.session)
        setTab('chat')
        setSwitcherOpen(false)
      }
    },
    [chatTabs, projectId],
  )

  const handleOpenRecentFinished = useCallback(
    async (item: RecentlyFinishedItem) => {
      markFinishedRead(item.sessionId, item.finishedAtMs)
      await openAgentInChat({ tabId: item.tabId, session: item.session })
    },
    [markFinishedRead, openAgentInChat],
  )

  // Answer coding-agent approval/plan/question directly from Needs-you tab.
  const handleAnswerPrompt = async (
    item: Extract<UnifiedNeedItem, { kind: 'approval' | 'plan' | 'question' }>,
    label: string,
  ) => {
    const question = item.prompt.questions[0]
    if (!question) return
    setBusyNeedId(item.id)
    setNeedError(prev => ({ ...prev, [item.id]: '' }))
    try {
      await agentApi.submitCodingAgentQuestion(item.sessionId, item.prompt.provider, item.prompt.promptId, [
        { id: question.id, selectedLabels: [label] },
      ])
      setHandled(prev => [
        {
          id: `${item.id}:${Date.now()}`,
          agentName: item.agentName,
          projectId: item.projectId,
          projectName: item.projectName,
          summary: question.question.slice(0, 72),
          outcome: item.kind === 'approval' ? (APPROVAL_BUTTON_TEXT[label] || label) : label,
        },
        ...prev.slice(0, 9),
      ])
      addToast(`${item.agentName}: sent "${item.kind === 'approval' ? (APPROVAL_BUTTON_TEXT[label] || label) : label}".`, 'success')
    } catch (err) {
      const msg = err instanceof Error ? err.message : 'Could not send answer.'
      if (/no longer pending|unavailable/i.test(msg)) {
        setClosedQuestions(prev => new Set(prev).add(item.prompt.promptId))
      } else {
        setNeedError(prev => ({ ...prev, [item.id]: msg }))
      }
    } finally {
      setBusyNeedId(null)
    }
  }

  // Answer a `next` choice card directly from Needs-you tab.
  const handlePickChoice = async (
    item: Extract<UnifiedNeedItem, { kind: 'choice' }>,
    optionText: string,
  ) => {
    setBusyNeedId(item.id)
    setNeedError(prev => ({ ...prev, [item.id]: '' }))
    try {
      setDismissedChoices(prev => new Set(prev).add(item.eventId))
      if (item.projectId && item.projectId !== projectId) {
        openGlobalTab(item.tabId)
      } else {
        activateTab(item.tabId)
      }
      setTab('chat')
      await sendWorkspacePaneMessageToChat({ tabId: item.tabId, message: optionText })
      setHandled(prev => [
        {
          id: `${item.id}:${Date.now()}`,
          agentName: item.agentName,
          projectId: item.projectId,
          projectName: item.projectName,
          summary: item.steps.question.slice(0, 72),
          outcome: optionText,
        },
        ...prev.slice(0, 9),
      ])
    } catch (err) {
      const msg = err instanceof Error ? err.message : 'Could not send choice.'
      setNeedError(prev => ({ ...prev, [item.id]: msg }))
    } finally {
      setBusyNeedId(null)
    }
  }

  // Answer a Team Needs-you card.
  const handleAnswerTeamNeed = (item: Extract<UnifiedNeedItem, { kind: 'team' }>) => async (
    needId: string,
    button: string,
    helper?: string,
    comment?: string,
  ): Promise<TeamNeedAnswer> => {
    const out = await teamRequest<TeamNeedAnswer>(item.teamTarget, '/work', 'POST', {
      op: 'work_answer',
      need: needId,
      button,
      ...(helper ? { helper } : {}),
      ...(comment ? { comment } : {}),
    })
    window.dispatchEvent(new Event('agentworks:team-updated'))
    if (!out.choose_agent) {
      setHandled(prev => [
        {
          id: `${item.id}:${Date.now()}`,
          agentName: item.agentName,
          projectId: item.projectId,
          projectName: item.projectName,
          summary: item.need.line.slice(0, 72),
          outcome: button || 'Note sent',
        },
        ...prev.slice(0, 9),
      ])
    }
    return out
  }

  // Stop a running session from Active tab.
  const handleStopSession = async (sessionId: string, agentName: string) => {
    setStoppingSessionId(sessionId)
    try {
      await agentApi.cancelCurrentTurn(sessionId)
      addToast(`Stopping ${agentName}…`, 'info')
      void getActiveSessions(true).catch(() => [])
    } catch {
      addToast(`Could not stop ${agentName}.`, 'error')
    } finally {
      setStoppingSessionId(null)
    }
  }

  // Changes tab state (read-only git status + per-file diff, works over Mac relay or local/server workspace).
  const [repos, setRepos] = useState<GitRepo[]>([])
  const [changesLoading, setChangesLoading] = useState(false)
  const [changesError, setChangesError] = useState('')
  const [expandedFile, setExpandedFile] = useState<string | null>(null)
  const [diffs, setDiffs] = useState<Record<string, { loading: boolean; diff: string; truncated: boolean; error?: string }>>({})

  const loadChanges = useCallback(async () => {
    if (isMacProject && !macOnline) {
      setChangesError('Your Mac is offline. Open AgentWorks on your Mac to inspect uncommitted changes.')
      return
    }
    setChangesLoading(true)
    setChangesError('')
    try {
      const useMacRelay = isMacRelayedSessionId(activeSessionId) || (chatOnly && Boolean(activeSessionId))
      const data = useMacRelay && activeSessionId
        ? await workspaceGitApi.macSessionChangesStatus(activeSessionId)
        : workspacePath
          ? await workspaceGitApi.status(workspacePath)
          : []
      setRepos(data)
    } catch (err) {
      const msg = gitActionError(err)
      setChangesError(
        /doesn't have this feature|needs an update|not supported|unsupported/i.test(msg)
          ? 'Restart or update the AgentWorks app on your Mac to view uncommitted changes from your phone.'
          : msg,
      )
    } finally {
      setChangesLoading(false)
    }
  }, [activeSessionId, chatOnly, isMacProject, macOnline, workspacePath])

  useEffect(() => {
    if (tab === 'changes') {
      void loadChanges()
    }
  }, [tab, loadChanges])

  const toggleFileDiff = async (repoRoot: string, filePath: string) => {
    const key = `${repoRoot}::${filePath}`
    if (expandedFile === key) {
      setExpandedFile(null)
      return
    }
    setExpandedFile(key)
    if (diffs[key] && !diffs[key].error) return
    setDiffs(prev => ({ ...prev, [key]: { loading: true, diff: '', truncated: false } }))
    try {
      const useMacRelay = isMacRelayedSessionId(activeSessionId) || (chatOnly && Boolean(activeSessionId))
      const res =
        useMacRelay && activeSessionId
          ? await workspaceGitApi.macSessionChangesDiff(activeSessionId, repoRoot, filePath)
          : await workspaceGitApi.diff(workspacePath, repoRoot, filePath)
      setDiffs(prev => ({ ...prev, [key]: { loading: false, diff: res.diff, truncated: res.truncated } }))
    } catch (err) {
      setDiffs(prev => ({
        ...prev,
        [key]: { loading: false, diff: '', truncated: false, error: gitActionError(err) },
      }))
    }
  }

  const askAboutFile = (filePath: string) => {
    const prompt = `Look at ${filePath}: `
    const filled = activeTabId ? fillOwnTabDraft(activeTabId, prompt) : fillLastAgentDraft(projectId, prompt)
    if (!filled) {
      fillLastAgentDraft(projectId, prompt)
    }
    setTab('chat')
  }

  const totalChangedFiles = useMemo(() => repos.reduce((sum, r) => sum + (r.files?.length || 0), 0), [repos])

  return (
    <div className="flex flex-1 h-full min-h-0 w-full flex-col overflow-hidden bg-background" data-testid="mobile-companion">
      {/* Compact single-row mobile companion header */}
      <header className="z-30 flex shrink-0 items-center gap-1.5 border-b border-border bg-background/95 px-2.5 py-2 backdrop-blur-sm">
        <div ref={registerLeading} data-product-navigation-leading-slot className="contents empty:hidden" />

        {/* Quick agent switcher */}
        <button
          type="button"
          onClick={() => setSwitcherOpen(true)}
          data-testid="mobile-agent-switcher-trigger"
          className="flex min-w-0 flex-1 items-center gap-2 rounded-lg px-2 py-1 text-left transition-colors hover:bg-muted/70 active:bg-muted"
        >
          <span
            aria-hidden="true"
            className={`h-2 w-2 shrink-0 rounded-full ${
              currentAgentStatus === 'needs'
                ? 'bg-amber-500'
                : currentAgentStatus === 'running'
                  ? 'animate-pulse bg-emerald-500'
                  : 'bg-muted-foreground/40'
            }`}
          />
          <span className="min-w-0 flex-1">
            <span className="block truncate text-[13px] font-semibold leading-tight text-foreground">
              {currentAgentName}
            </span>
            <span className="flex items-center gap-1 truncate text-[11px] leading-tight text-muted-foreground">
              <span className="truncate">{projectName}</span>
              {isMacProject && (
                <>
                  <span aria-hidden="true">·</span>
                  <span className={macOnline ? 'text-emerald-600 dark:text-emerald-400' : 'text-amber-600 dark:text-amber-400'}>
                    {macOnline ? 'Mac on' : 'Mac off'}
                  </span>
                </>
              )}
            </span>
          </span>
          <ChevronDown className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
        </button>

        {/* Phone alerts bell */}
        <button
          type="button"
          onClick={() => setAlertsOpen(true)}
          aria-label={pushEnabledHere ? 'Phone alerts on' : 'Turn on phone alerts'}
          data-testid="mobile-alerts-button"
          className="relative inline-flex h-9 w-9 shrink-0 items-center justify-center rounded-lg text-muted-foreground transition-colors hover:bg-muted hover:text-foreground"
        >
          {pushEnabledHere ? <Bell className="h-4 w-4 text-foreground" /> : <BellOff className="h-4 w-4" />}
          {!pushEnabledHere && (
            <span aria-hidden="true" className="absolute right-2 top-2 h-1.5 w-1.5 rounded-full bg-amber-500" />
          )}
        </button>

        {/* Project / Mac settings button */}
        <button
          type="button"
          onClick={() => {
            if (chatOnly) setMacSettingsNoticeOpen(true)
            else onOpenWorkspace?.()
          }}
          aria-label="Project settings"
          data-testid="mobile-settings-button"
          className="inline-flex h-9 w-9 shrink-0 items-center justify-center rounded-lg text-muted-foreground transition-colors hover:bg-muted hover:text-foreground"
        >
          <Settings className="h-4 w-4" />
        </button>
      </header>

      {/* Main content area — Chat stays mounted so SSE streams and drafts never drop */}
      <div className="relative flex min-h-0 flex-1 flex-col overflow-hidden">
        <div className={tab === 'chat' ? 'flex min-h-0 flex-1 flex-col overflow-hidden' : 'hidden'} aria-hidden={tab !== 'chat'}>
          {chat}
        </div>

        {/* NEEDS YOU TAB */}
        {tab === 'needs' && (
          <div className="flex-1 overflow-y-auto px-3 py-3" data-testid="mobile-needs-tab">
            <ProjectScopeBar scope={projectScope} projectName={projectName} onChange={setProjectScope} />

            {/* Inline push nudge when alerts are off */}
            {!pushEnabledHere && !nudgeDismissed && (
              <div className="mb-3 rounded-xl border border-amber-500/35 bg-amber-500/5 p-3">
                <div className="flex items-start gap-2.5">
                  <Bell className="mt-0.5 h-4 w-4 shrink-0 text-amber-600 dark:text-amber-400" />
                  <div className="min-w-0 flex-1">
                    <p className="text-xs font-semibold text-foreground">Get pinged when an agent needs you</p>
                    <p className="mt-0.5 text-[11.5px] leading-relaxed text-muted-foreground">
                      {needsHomeScreen
                        ? NOTIFY_HOME_SCREEN_HINT
                        : 'Receive a private alert on this phone for approvals, choices, and finished Mac turns.'}
                    </p>
                    <div className="mt-2 flex items-center gap-2">
                      {!needsHomeScreen && pushSupported && notifySettings && (
                        <button
                          type="button"
                          disabled={notifyBusy}
                          onClick={() => void handleTogglePush(true)}
                          className="rounded-md bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground hover:bg-primary/90 disabled:opacity-50"
                        >
                          {notifyBusy ? 'Turning on…' : 'Turn on alerts'}
                        </button>
                      )}
                      <button
                        type="button"
                        onClick={() => setNudgeDismissed(true)}
                        className="rounded-md px-2 py-1.5 text-xs text-muted-foreground hover:text-foreground"
                      >
                        Not now
                      </button>
                    </div>
                  </div>
                </div>
              </div>
            )}

            {/* Filter chips only when there are more than 3 waiting items */}
            {scopedNeeds.length > 3 && (
              <div className="mb-3 flex gap-1.5 overflow-x-auto pb-0.5">
                {(
                  [
                    ['all', `All (${scopedNeeds.length})`],
                    ['approvals', 'Approvals'],
                    ['choices', 'Choices'],
                    ['team', 'Team'],
                  ] as const
                ).map(([key, label]) => (
                  <button
                    key={key}
                    type="button"
                    onClick={() => setNeedFilter(key)}
                    className={`shrink-0 rounded-full px-3 py-1 text-xs font-medium transition-colors ${
                      needFilter === key
                        ? 'bg-foreground text-background'
                        : 'border border-border bg-background text-muted-foreground hover:text-foreground'
                    }`}
                  >
                    {label}
                  </button>
                ))}
              </div>
            )}

            {filteredNeeds.length === 0 ? (
              <div
                className={`flex flex-col items-center justify-center rounded-2xl border border-dashed border-border px-5 text-center ${
                  recentlyFinished.length > 0 ? 'py-6' : 'py-10'
                }`}
              >
                <CheckCircle2 className="mb-2 h-7 w-7 text-emerald-500" />
                <p className="text-sm font-semibold text-foreground">You&apos;re all caught up</p>
                <p className="mt-1 max-w-xs text-xs text-muted-foreground">
                  {projectScope === 'all'
                    ? 'Approvals, choices, and Team requests across your projects will appear here.'
                    : `Nothing waiting on you in ${projectName}.`}
                </p>
                <button
                  type="button"
                  onClick={() => setTab('active')}
                  className="mt-3.5 rounded-lg border border-border bg-background px-3.5 py-1.5 text-xs font-medium text-foreground hover:bg-muted"
                >
                  View active agents ({runningCount} running)
                </button>
              </div>
            ) : (
              <div className="space-y-3">
                {filteredNeeds.map(item => {
                  const showProject = projectScope === 'all' && Boolean(item.projectName)
                  if (item.kind === 'approval' || item.kind === 'plan' || item.kind === 'question') {
                    const q = item.prompt.questions[0]
                    if (!q) return null
                    const isApproval = item.kind === 'approval'
                    const options = isApproval
                      ? [...q.options].sort((a, b) => Number(a.label === 'Allow') - Number(b.label === 'Allow'))
                      : q.options
                    const isBusy = busyNeedId === item.id
                    return (
                      <article
                        key={item.id}
                        className="overflow-hidden rounded-xl border border-amber-400/50 bg-card shadow-sm dark:border-amber-500/40"
                      >
                        <div className="flex flex-wrap items-center gap-1.5 px-3.5 pt-3 pb-2 text-[11px]">
                          <span className="inline-flex items-center gap-1 font-semibold text-amber-800 dark:text-amber-300">
                            {isApproval ? (
                              <ShieldQuestion className="h-3.5 w-3.5" />
                            ) : (
                              <CircleHelp className="h-3.5 w-3.5" />
                            )}
                            {isApproval ? 'Approval needed' : item.kind === 'plan' ? 'Plan ready' : q.header || 'Question'}
                          </span>
                          <span className="text-muted-foreground">·</span>
                          <span className="truncate font-medium text-foreground">{item.agentName}</span>
                          <ProjectPill name={item.projectName} show={showProject} />
                          {item.cli && (
                            <span className="rounded bg-muted px-1.5 py-px text-[10px] text-muted-foreground">
                              {item.cli}
                            </span>
                          )}
                          <div className="ml-auto">
                            <StepPill stat={item.stepStat} />
                          </div>
                        </div>

                        <div className="space-y-2.5 px-3.5 pb-3">
                          <TurnContextBlock
                            itemId={item.id}
                            agentName={item.agentName}
                            turnContext={item.turnContext}
                            skipAssistantIfSameAs={q.question}
                            expandedUser={expandedUserMsgs}
                            expandedAi={expandedAiReplies}
                            onToggleUser={toggleExpandedUser}
                            onToggleAi={toggleExpandedAi}
                          />

                          <p
                            className={`max-h-36 overflow-y-auto whitespace-pre-wrap break-words rounded-lg ${
                              isApproval
                                ? 'border border-border bg-muted/70 px-2.5 py-2 font-mono text-[12px] text-foreground'
                                : item.kind === 'plan'
                                  ? 'border border-amber-400/40 bg-amber-500/5 px-2.5 py-2 text-[12.5px] leading-relaxed text-foreground'
                                  : 'text-[13px] font-medium text-foreground'
                            }`}
                          >
                            {q.question}
                          </p>
                        </div>

                        <div className="border-t border-border bg-muted/20 px-3.5 py-2.5">
                          <div className="flex flex-wrap items-center gap-2">
                            {options.slice(0, 4).map(opt => {
                              const primary = isApproval ? opt.label === 'Allow' : opt.label === 'Approve'
                              return (
                                <button
                                  key={opt.label}
                                  type="button"
                                  disabled={isBusy}
                                  onClick={() => void handleAnswerPrompt(item, opt.label)}
                                  className={`min-h-9 rounded-lg px-3.5 py-1.5 text-xs font-medium disabled:opacity-50 ${
                                    primary
                                      ? 'bg-primary text-primary-foreground hover:bg-primary/90'
                                      : 'border border-border bg-background text-foreground hover:bg-muted'
                                  }`}
                                >
                                  {isBusy ? 'Sending…' : isApproval ? APPROVAL_BUTTON_TEXT[opt.label] || opt.label : opt.label}
                                </button>
                              )
                            })}
                            <button
                              type="button"
                              onClick={() => void openAgentInChat({ tabId: item.tabId })}
                              className="ml-auto text-xs font-medium text-muted-foreground hover:text-foreground"
                            >
                              Open chat
                            </button>
                          </div>
                          {needError[item.id] && (
                            <p role="alert" className="mt-2 text-xs text-destructive">
                              {needError[item.id]}
                            </p>
                          )}
                        </div>
                      </article>
                    )
                  }

                  if (item.kind === 'waiting') {
                    return (
                      <article
                        key={item.id}
                        className="overflow-hidden rounded-xl border border-amber-400/50 bg-card shadow-sm dark:border-amber-500/40"
                      >
                        <div className="flex flex-wrap items-center gap-1.5 px-3.5 pt-3 pb-2 text-[11px]">
                          <span className="inline-flex items-center gap-1 font-semibold text-amber-800 dark:text-amber-300">
                            <AlertCircle className="h-3.5 w-3.5" />
                            Waiting on you
                          </span>
                          <span className="text-muted-foreground">·</span>
                          <span className="truncate font-medium text-foreground">{item.agentName}</span>
                          <ProjectPill name={item.projectName} show={showProject} />
                          <div className="ml-auto">
                            <StepPill stat={item.stepStat} />
                          </div>
                        </div>

                        <div className="space-y-2.5 px-3.5 pb-3">
                          <TurnContextBlock
                            itemId={item.id}
                            agentName={item.agentName}
                            turnContext={item.turnContext}
                            skipAssistantIfSameAs={item.waitingMessage}
                            expandedUser={expandedUserMsgs}
                            expandedAi={expandedAiReplies}
                            onToggleUser={toggleExpandedUser}
                            onToggleAi={toggleExpandedAi}
                          />
                          <div className="space-y-0.5">
                            {(item.turnContext.userMessage || item.turnContext.assistantMessage) && (
                              <div className="text-[10px] font-semibold uppercase tracking-wider text-muted-foreground">
                                Status
                              </div>
                            )}
                            <p className="text-[12.5px] leading-relaxed text-foreground">{item.waitingMessage}</p>
                          </div>
                        </div>

                        <div className="flex justify-end border-t border-border bg-muted/20 px-3.5 py-2.5">
                          <button
                            type="button"
                            onClick={() => void openAgentInChat({ tabId: item.tabId, session: item.session })}
                            className="min-h-9 rounded-lg bg-primary px-3.5 py-1.5 text-xs font-medium text-primary-foreground hover:bg-primary/90"
                          >
                            Open chat
                          </button>
                        </div>
                      </article>
                    )
                  }

                  if (item.kind === 'choice') {
                    const isBusy = busyNeedId === item.id
                    return (
                      <article key={item.id} className="overflow-hidden rounded-xl border border-border bg-card shadow-sm">
                        <div className="flex flex-wrap items-center gap-1.5 px-3.5 pt-3 pb-2 text-[11px]">
                          <span className="inline-flex items-center gap-1 font-semibold text-primary">
                            <Sparkles className="h-3.5 w-3.5" />
                            Next step
                          </span>
                          <span className="text-muted-foreground">·</span>
                          <span className="truncate font-medium text-foreground">{item.agentName}</span>
                          <ProjectPill name={item.projectName} show={showProject} />
                          <div className="ml-auto flex items-center gap-1.5">
                            <StepPill stat={item.stepStat} />
                            <button
                              type="button"
                              aria-label="Dismiss choice"
                              onClick={() => setDismissedChoices(prev => new Set(prev).add(item.eventId))}
                              className="rounded p-0.5 text-muted-foreground hover:bg-muted hover:text-foreground"
                            >
                              <X className="h-3.5 w-3.5" />
                            </button>
                          </div>
                        </div>

                        <div className="px-3.5 pb-3">
                          <TurnContextBlock
                            itemId={item.id}
                            agentName={item.agentName}
                            turnContext={item.turnContext}
                            fallbackSummary={item.steps.summary}
                            expandedUser={expandedUserMsgs}
                            expandedAi={expandedAiReplies}
                            onToggleUser={toggleExpandedUser}
                            onToggleAi={toggleExpandedAi}
                          />
                        </div>

                        <div className="border-t border-border bg-muted/20 px-3.5 py-2.5">
                          <p className="text-[13px] font-semibold text-foreground">{item.steps.question}</p>
                          <div className="mt-2.5 flex flex-wrap items-center gap-2">
                            {item.steps.options.map((opt, idx) => (
                              <button
                                key={`${opt.text}-${idx}`}
                                type="button"
                                disabled={isBusy}
                                onClick={() => void handlePickChoice(item, opt.text)}
                                className={`min-h-9 rounded-lg px-3 py-1.5 text-left text-xs font-medium disabled:opacity-50 ${
                                  idx === 0
                                    ? 'bg-primary text-primary-foreground hover:bg-primary/90'
                                    : 'border border-border bg-background text-foreground hover:bg-muted'
                                }`}
                              >
                                {opt.text}
                              </button>
                            ))}
                            <button
                              type="button"
                              onClick={() => void openAgentInChat({ tabId: item.tabId })}
                              className="ml-auto text-xs font-medium text-muted-foreground hover:text-foreground"
                            >
                              Open chat
                            </button>
                          </div>
                          {needError[item.id] && (
                            <p role="alert" className="mt-2 text-xs text-destructive">
                              {needError[item.id]}
                            </p>
                          )}
                        </div>
                      </article>
                    )
                  }

                  // Team Needs-you card
                  if (item.kind !== 'team') return null
                  return (
                    <div key={item.id} className="overflow-hidden rounded-xl border border-amber-400/50 bg-card shadow-sm">
                      {showProject && (
                        <div className="flex items-center gap-1.5 border-b border-border/60 bg-muted/25 px-3 py-1.5 text-[10.5px] text-muted-foreground">
                          <ProjectPill name={item.projectName} show />
                          <span>Team request</span>
                        </div>
                      )}
                      <ul>
                        <NeedCard need={item.need} onAnswer={handleAnswerTeamNeed(item)} />
                      </ul>
                    </div>
                  )
                })}
              </div>
            )}

            {/* Recently finished turns */}
            {recentlyFinished.length > 0 && (
              <section className="mt-5" data-testid="mobile-recently-finished">
                <div className="mb-2 flex items-center justify-between gap-2 px-1">
                  <h3 className="text-[11px] font-semibold uppercase tracking-wider text-muted-foreground">
                    Recently finished ({recentlyFinished.length})
                  </h3>
                  {unreadRecentCount > 0 && (
                    <button
                      type="button"
                      onClick={handleMarkAllRecentRead}
                      className="text-[11.5px] font-medium text-primary hover:underline"
                    >
                      Mark all read
                    </button>
                  )}
                </div>
                <div className="divide-y divide-border overflow-hidden rounded-xl border border-border bg-card">
                  {visibleRecentlyFinished.map(item => {
                    const isFailed = item.outcome === 'failed'
                    const isStopped = item.outcome === 'stopped'
                    const dotClass = isFailed
                      ? 'bg-destructive'
                      : item.unread
                        ? 'bg-emerald-500'
                        : 'bg-muted-foreground/35'
                    const showMeta = projectScope === 'all' || Boolean(item.stepStat) || Boolean(item.cli)
                    return (
                      <button
                        key={item.id}
                        type="button"
                        onClick={() => void handleOpenRecentFinished(item)}
                        className="flex w-full items-start gap-2.5 px-3 py-2.5 text-left transition-colors hover:bg-muted/40 active:bg-muted/60"
                      >
                        <span
                          aria-label={isFailed ? 'Failed' : item.unread ? 'Unread' : 'Read'}
                          className={`mt-1.5 h-2 w-2 shrink-0 rounded-full ${dotClass}`}
                        />
                        <div className="min-w-0 flex-1">
                          <div className="flex items-center gap-1.5">
                            <span
                              className={`min-w-0 flex-1 truncate text-[13px] ${
                                item.unread || isFailed ? 'font-semibold text-foreground' : 'font-medium text-foreground/90'
                              }`}
                            >
                              {item.agentName}
                            </span>
                            {isFailed && (
                              <span className="shrink-0 rounded-full bg-destructive/15 px-2 py-0.5 text-[10px] font-medium text-destructive">
                                Couldn&apos;t finish
                              </span>
                            )}
                            {isStopped && (
                              <span className="shrink-0 rounded-full bg-muted px-2 py-0.5 text-[10px] font-medium text-muted-foreground">
                                Stopped
                              </span>
                            )}
                            <span className="shrink-0 text-[11px] tabular-nums text-muted-foreground">
                              {formatRelativeTimeShort(item.finishedAtMs, relativeNow)}
                            </span>
                          </div>
                          <p className="mt-0.5 truncate text-xs text-muted-foreground">{item.summary}</p>
                          {showMeta && (
                            <div className="mt-1.5 flex flex-wrap items-center gap-1.5">
                              <ProjectPill name={item.projectName} show={projectScope === 'all'} />
                              <StepPill stat={item.stepStat} compact />
                              {item.cli && (
                                <span className="rounded bg-muted px-1.5 py-px text-[10px] text-muted-foreground">
                                  {item.cli}
                                </span>
                              )}
                            </div>
                          )}
                        </div>
                        <ChevronRight className="mt-1 h-4 w-4 shrink-0 text-muted-foreground/60" aria-hidden="true" />
                      </button>
                    )
                  })}
                </div>
                {recentlyFinished.length > MOBILE_RECENTLY_FINISHED_INITIAL_LIMIT && (
                  <button
                    type="button"
                    onClick={() => setShowAllRecent(prev => !prev)}
                    className="mt-2 w-full rounded-lg border border-border bg-background py-2 text-xs font-medium text-muted-foreground hover:bg-muted hover:text-foreground"
                  >
                    {showAllRecent
                      ? 'Show fewer'
                      : `Show ${recentlyFinished.length - MOBILE_RECENTLY_FINISHED_INITIAL_LIMIT} more`}
                  </button>
                )}
              </section>
            )}

            {/* Handled just now — 2-line layout so long summaries never overlap the outcome pill */}
            {handled.length > 0 && (
              <section className="mt-5" data-testid="mobile-handled-just-now">
                <h3 className="mb-2 px-1 text-[11px] font-semibold uppercase tracking-wider text-muted-foreground">
                  Handled just now
                </h3>
                <div className="divide-y divide-border overflow-hidden rounded-xl border border-border bg-card">
                  {handled.map(entry => (
                    <div key={entry.id} className="px-3 py-2.5 text-xs">
                      <div className="flex items-center gap-2">
                        <Check className="h-3.5 w-3.5 shrink-0 text-emerald-500" />
                        <span className="min-w-0 flex-1 truncate font-medium text-foreground">{entry.agentName}</span>
                        <span
                          title={entry.outcome}
                          className="max-w-[165px] shrink-0 truncate rounded-full bg-muted px-2 py-0.5 text-[10.5px] font-medium text-foreground"
                        >
                          {entry.outcome}
                        </span>
                      </div>
                      <div className="mt-0.5 flex items-center gap-1.5 pl-6 text-[11.5px] text-muted-foreground">
                        <span className="min-w-0 flex-1 truncate">{entry.summary}</span>
                        {projectScope === 'all' && entry.projectId && entry.projectId !== projectId && entry.projectName && (
                          <ProjectPill name={entry.projectName} show />
                        )}
                      </div>
                    </div>
                  ))}
                </div>
              </section>
            )}
          </div>
        )}

        {/* ACTIVE AGENTS TAB */}
        {tab === 'active' && (
          <div className="flex-1 overflow-y-auto px-3 py-3" data-testid="mobile-active-tab">
            <ProjectScopeBar scope={projectScope} projectName={projectName} onChange={setProjectScope} />

            {/* Mac / Cloud connection status */}
            <div
              className={`mb-3 flex items-center gap-3 rounded-xl border p-3 ${
                isMacProject && !macOnline
                  ? 'border-amber-500/40 bg-amber-500/5'
                  : 'border-border bg-card'
              }`}
            >
              <div
                className={`flex h-9 w-9 shrink-0 items-center justify-center rounded-lg ${
                  isMacProject && !macOnline
                    ? 'bg-amber-500/15 text-amber-700 dark:text-amber-300'
                    : 'bg-emerald-500/10 text-emerald-600 dark:text-emerald-400'
                }`}
              >
                <Laptop className="h-4 w-4" />
              </div>
              <div className="min-w-0 flex-1">
                <p className="text-xs font-semibold text-foreground">
                  {isMacProject ? (macOnline ? 'Mac connected' : 'Mac offline') : 'Cloud workspace'}
                </p>
                <p className="truncate text-[11px] text-muted-foreground">
                  {isMacProject
                    ? macOnline
                      ? projectScope === 'all'
                        ? `All projects · ${runningCount} running`
                        : `${projectName} · relaying live over Remote Control`
                      : 'Wake or open AgentWorks on your Mac to resume.'
                    : projectScope === 'all'
                      ? `All projects · ${runningCount} running`
                      : `${projectName} · running on server`}
                </p>
              </div>
              {isMacProject && !macOnline && (
                <button
                  type="button"
                  onClick={() => {
                    refreshCrewPlace(projectId)
                    void getActiveSessions(true).catch(() => [])
                  }}
                  className="shrink-0 rounded-lg border border-border bg-background px-2.5 py-1.5 text-xs font-medium text-foreground hover:bg-muted"
                >
                  Retry
                </button>
              )}
            </div>

            {scopedRoster.length === 0 ? (
              <div className="rounded-xl border border-dashed border-border px-4 py-8 text-center text-xs text-muted-foreground">
                No active agents yet. Open the Chat tab to start one.
              </div>
            ) : (
              <div className="space-y-4">
                {(
                  [
                    ['needs', 'Needs you'],
                    ['running', 'Running'],
                    ['idle', 'This project'],
                  ] as const
                ).map(([groupKey, heading]) => {
                  const rows = scopedRoster.filter(item => item.status === groupKey)
                  if (!rows.length) return null
                  return (
                    <section key={groupKey}>
                      <h3 className="mb-1.5 px-1 text-[11px] font-semibold uppercase tracking-wider text-muted-foreground">
                        {heading} ({rows.length})
                      </h3>
                      <div className="divide-y divide-border overflow-hidden rounded-xl border border-border bg-card">
                        {rows.map(row => (
                          <div key={row.key} className="flex items-center gap-2.5 px-3 py-2.5">
                            <button
                              type="button"
                              onClick={() => void openAgentInChat({ tabId: row.tab?.tabId, session: row.session })}
                              className="flex min-w-0 flex-1 items-center gap-2.5 text-left"
                            >
                              <span
                                aria-hidden="true"
                                className={`h-2.5 w-2.5 shrink-0 rounded-full ${
                                  row.status === 'needs'
                                    ? 'bg-amber-500'
                                    : row.status === 'running'
                                      ? 'animate-pulse bg-emerald-500'
                                      : 'bg-muted-foreground/40'
                                }`}
                              />
                              <div className="min-w-0 flex-1">
                                <div className="flex items-center gap-1.5">
                                  <span className="truncate text-[13px] font-semibold text-foreground">{row.name}</span>
                                  {row.isCurrent && (
                                    <span className="shrink-0 rounded bg-primary/10 px-1.5 py-px text-[10px] font-medium text-primary">
                                      Open
                                    </span>
                                  )}
                                  <ProjectPill
                                    name={row.project}
                                    show={projectScope === 'all' && Boolean(row.projectId && row.projectId !== projectId)}
                                  />
                                </div>
                                <div className="mt-0.5 flex flex-wrap items-center gap-1.5 text-[11px] text-muted-foreground">
                                  <span className="truncate">{row.subtitle}</span>
                                  <StepPill stat={row.stepStat} compact />
                                </div>
                              </div>
                            </button>
                            {row.status === 'running' && row.session && (
                              <button
                                type="button"
                                disabled={stoppingSessionId === row.session.session_id}
                                onClick={() => void handleStopSession(row.session!.session_id, row.name)}
                                aria-label={`Stop ${row.name}`}
                                className="inline-flex h-8 shrink-0 items-center gap-1 rounded-lg border border-destructive/40 bg-destructive/5 px-2.5 text-[11px] font-medium text-destructive hover:bg-destructive/10 disabled:opacity-50"
                              >
                                <Square className="h-3 w-3 fill-current" />
                                Stop
                              </button>
                            )}
                          </div>
                        ))}
                      </div>
                    </section>
                  )
                })}
              </div>
            )}
          </div>
        )}

        {/* CHANGES TAB */}
        {tab === 'changes' && (
          <div className="flex-1 overflow-y-auto px-3 py-3" data-testid="mobile-changes-tab">
            <div className="mb-3 flex items-center justify-between gap-2">
              <div className="flex min-w-0 items-center gap-1.5 text-xs text-muted-foreground">
                <GitBranch className="h-3.5 w-3.5 shrink-0" />
                <span className="truncate font-medium text-foreground">
                  {repos[0]?.branch || 'Working tree'}
                </span>
                {repos.length > 0 && (
                  <span className="shrink-0">
                    · {totalChangedFiles} {totalChangedFiles === 1 ? 'file' : 'files'}
                  </span>
                )}
              </div>
              <button
                type="button"
                disabled={changesLoading}
                onClick={() => void loadChanges()}
                className="inline-flex items-center gap-1 rounded-lg border border-border bg-background px-2.5 py-1.5 text-xs font-medium text-foreground hover:bg-muted disabled:opacity-50"
              >
                <RefreshCw className={`h-3.5 w-3.5 ${changesLoading ? 'animate-spin' : ''}`} />
                Refresh
              </button>
            </div>

            {changesLoading && repos.length === 0 ? (
              <div className="flex items-center justify-center py-12 text-xs text-muted-foreground">
                <Loader2 className="mr-2 h-4 w-4 animate-spin" />
                Loading changes…
              </div>
            ) : changesError ? (
              <div className="rounded-xl border border-amber-500/40 bg-amber-500/5 p-4 text-center">
                <p className="text-xs font-medium text-foreground">{changesError}</p>
                <button
                  type="button"
                  onClick={() => {
                    if (isMacProject) refreshCrewPlace(projectId)
                    void loadChanges()
                  }}
                  className="mt-3 rounded-lg bg-primary px-3.5 py-1.5 text-xs font-medium text-primary-foreground hover:bg-primary/90"
                >
                  Try again
                </button>
              </div>
            ) : totalChangedFiles === 0 ? (
              <div className="rounded-xl border border-dashed border-border px-4 py-10 text-center">
                <FileCode2 className="mx-auto mb-2 h-7 w-7 text-muted-foreground/60" />
                <p className="text-sm font-medium text-foreground">Working tree is clean</p>
                <p className="mt-1 text-xs text-muted-foreground">
                  Uncommitted file edits made by your agents will show up here for quick review.
                </p>
              </div>
            ) : (
              <div className="space-y-4">
                {repos
                  .filter(repo => repo.files && repo.files.length > 0)
                  .map(repo => (
                    <section key={repo.root || 'root'}>
                      {repos.length > 1 && (
                        <h3 className="mb-1.5 flex items-center gap-1.5 px-1 text-[11px] font-semibold text-muted-foreground">
                          <span className="truncate">{repo.root || projectName}</span>
                          <span>·</span>
                          <span className="font-mono">{repo.branch}</span>
                        </h3>
                      )}
                      <div className="space-y-2">
                        {repo.files.map(file => {
                          const key = `${repo.root}::${file.path}`
                          const isOpen = expandedFile === key
                          const badge = fileStatusBadge(file.status)
                          const diffState = diffs[key]
                          return (
                            <div key={key} className="overflow-hidden rounded-xl border border-border bg-card">
                              <button
                                type="button"
                                onClick={() => void toggleFileDiff(repo.root, file.path)}
                                className="flex w-full items-center gap-2 px-3 py-2.5 text-left hover:bg-muted/40"
                              >
                                {isOpen ? (
                                  <ChevronDown className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
                                ) : (
                                  <ChevronRight className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
                                )}
                                <span
                                  className={`inline-flex h-5 w-5 shrink-0 items-center justify-center rounded font-mono text-[10px] font-bold ${badge.cls}`}
                                >
                                  {badge.text}
                                </span>
                                <span className="min-w-0 flex-1 truncate font-mono text-xs text-foreground">
                                  {file.path}
                                </span>
                              </button>

                              {isOpen && (
                                <div>
                                  {diffState?.loading ? (
                                    <div className="flex items-center gap-2 border-t border-border px-3 py-3 text-xs text-muted-foreground">
                                      <Loader2 className="h-3.5 w-3.5 animate-spin" />
                                      Loading diff…
                                    </div>
                                  ) : diffState?.error ? (
                                    <p className="border-t border-border px-3 py-2 text-xs text-destructive">
                                      {diffState.error}
                                    </p>
                                  ) : diffState ? (
                                    <DiffLines diff={diffState.diff} truncated={diffState.truncated} />
                                  ) : null}
                                  <div className="flex justify-end border-t border-border bg-background px-3 py-2">
                                    <button
                                      type="button"
                                      onClick={() => askAboutFile(file.path)}
                                      className="rounded-lg border border-border bg-background px-3 py-1.5 text-xs font-medium text-foreground hover:bg-muted"
                                    >
                                      Ask agent about this file
                                    </button>
                                  </div>
                                </div>
                              )}
                            </div>
                          )
                        })}
                      </div>
                    </section>
                  ))}
              </div>
            )}
          </div>
        )}
      </div>

      {/* Mobile bottom tab bar */}
      <nav
        aria-label="Mobile companion navigation"
        data-testid="mobile-companion-nav"
        className="z-30 grid shrink-0 grid-cols-4 border-t border-border bg-background/95 pb-[env(safe-area-inset-bottom)] backdrop-blur-sm"
      >
        {(
          [
            {
              id: 'needs' as const,
              label: 'Needs you',
              icon: ShieldQuestion,
              badge: scopedNeeds.length,
              badgeCls: 'bg-amber-500 text-amber-950',
            },
            {
              id: 'active' as const,
              label: 'Active',
              icon: Activity,
              badge: runningCount,
              badgeCls: 'bg-emerald-500/20 text-emerald-700 dark:text-emerald-300',
            },
            {
              id: 'chat' as const,
              label: 'Chat',
              icon: MessageSquare,
              badge: 0,
              badgeCls: '',
            },
            {
              id: 'changes' as const,
              label: 'Changes',
              icon: FileCode2,
              badge: totalChangedFiles,
              badgeCls: 'bg-muted text-muted-foreground',
            },
          ]
        ).map(item => {
          const Icon = item.icon
          const active = tab === item.id
          return (
            <button
              key={item.id}
              type="button"
              onClick={() => setTab(item.id)}
              aria-current={active ? 'page' : undefined}
              data-testid={`mobile-tab-${item.id}`}
              className={`relative flex min-h-[52px] flex-col items-center justify-center gap-0.5 px-1 py-1.5 text-[11px] font-medium transition-colors ${
                active ? 'text-primary' : 'text-muted-foreground hover:text-foreground'
              }`}
            >
              <span className="relative inline-flex">
                <Icon className="h-[18px] w-[18px]" aria-hidden="true" />
                {item.badge > 0 && (
                  <span
                    className={`absolute -right-2.5 -top-1.5 inline-flex min-w-[16px] items-center justify-center rounded-full px-1 text-[10px] font-bold leading-4 ${item.badgeCls}`}
                  >
                    {item.badge > 9 ? '9+' : item.badge}
                  </span>
                )}
              </span>
              <span className="truncate">{item.label}</span>
            </button>
          )
        })}
      </nav>

      {/* Switch Agent Bottom Sheet */}
      <BottomSheet open={switcherOpen} title="Switch agent" onClose={() => setSwitcherOpen(false)}>
        {agentRoster.length === 0 ? (
          <p className="text-xs text-muted-foreground">No active agents found.</p>
        ) : (
          <div className="divide-y divide-border overflow-hidden rounded-xl border border-border">
            {agentRoster.map(row => (
              <button
                key={row.key}
                type="button"
                onClick={() => void openAgentInChat({ tabId: row.tab?.tabId, session: row.session })}
                className={`flex w-full items-center gap-3 px-3.5 py-3 text-left transition-colors hover:bg-muted/60 ${
                  row.isCurrent ? 'bg-primary/5' : ''
                }`}
              >
                <span
                  className={`h-2.5 w-2.5 shrink-0 rounded-full ${
                    row.status === 'needs'
                      ? 'bg-amber-500'
                      : row.status === 'running'
                        ? 'animate-pulse bg-emerald-500'
                        : 'bg-muted-foreground/40'
                  }`}
                />
                <div className="min-w-0 flex-1">
                  <div className="flex items-center gap-2">
                    <span className="truncate text-sm font-semibold text-foreground">{row.name}</span>
                    <StepPill stat={row.stepStat} compact />
                  </div>
                  <p className="truncate text-xs text-muted-foreground">
                    {row.project} · {row.subtitle}
                  </p>
                </div>
                {row.isCurrent && <Check className="h-4 w-4 shrink-0 text-primary" />}
              </button>
            ))}
          </div>
        )}
      </BottomSheet>

      {/* Phone Alerts Bottom Sheet */}
      <BottomSheet open={alertsOpen} title="Phone alerts" onClose={() => setAlertsOpen(false)}>
        <div className="space-y-4 text-xs">
          <div className="flex items-center justify-between gap-3 rounded-xl border border-border bg-card p-3.5">
            <div className="min-w-0">
              <p className="text-sm font-semibold text-foreground">
                {pushEnabledHere ? 'Alerts are on for this phone' : 'Alerts are off on this phone'}
              </p>
              <p className="mt-0.5 text-muted-foreground">
                {needsHomeScreen
                  ? NOTIFY_HOME_SCREEN_HINT
                  : 'Private push notifications when your Mac agent needs approval or finishes a turn.'}
              </p>
            </div>
            {!needsHomeScreen && pushSupported && notifySettings && (
              <button
                type="button"
                disabled={notifyBusy}
                onClick={() => void handleTogglePush(!pushEnabledHere)}
                className={`shrink-0 rounded-lg px-3.5 py-2 text-xs font-medium disabled:opacity-50 ${
                  pushEnabledHere
                    ? 'border border-border bg-background text-foreground hover:bg-muted'
                    : 'bg-primary text-primary-foreground hover:bg-primary/90'
                }`}
              >
                {notifyBusy ? 'Saving…' : pushEnabledHere ? 'Turn off' : 'Turn on'}
              </button>
            )}
          </div>

          {notifySettings && (
            <label className="flex items-center justify-between gap-3 rounded-xl border border-border bg-card p-3.5">
              <div>
                <p className="text-sm font-medium text-foreground">Needs-you alerts</p>
                <p className="text-muted-foreground">Notify when an agent pauses for approval or a Team request arrives.</p>
              </div>
              <input
                type="checkbox"
                checked={notifySettings.needs_me}
                disabled={notifyBusy}
                onChange={e => void handleToggleNeedsMe(e.target.checked)}
                className="h-4 w-4 accent-primary"
              />
            </label>
          )}

          {notifyError && (
            <p role="alert" className="rounded-lg bg-destructive/10 px-3 py-2 text-destructive">
              {notifyError}
            </p>
          )}
        </div>
      </BottomSheet>

      {/* Mac-only Settings Refusal Sheet */}
      <BottomSheet
        open={macSettingsNoticeOpen}
        title="Settings live on your Mac"
        onClose={() => setMacSettingsNoticeOpen(false)}
      >
        <div className="space-y-4">
          <p className="text-sm leading-relaxed text-muted-foreground">
            This project lives on your Mac. Change folders, connections, and Team settings in the AgentWorks app on your
            Mac.
          </p>
          <button
            type="button"
            onClick={() => setMacSettingsNoticeOpen(false)}
            className="w-full rounded-lg bg-primary py-2.5 text-sm font-medium text-primary-foreground hover:bg-primary/90"
          >
            Back to chat
          </button>
        </div>
      </BottomSheet>
    </div>
  )
}
