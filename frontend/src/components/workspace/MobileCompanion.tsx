import { ChatShareButton } from '../../products/work/PairButton'
import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import {
  AlertCircle,
  ArrowLeft,
  Bell,
  BellOff,
  Check,
  CheckCircle2,
  ChevronRight,
  CircleHelp,
  Laptop,
  MessageSquare,
  Settings,
  ShieldQuestion,
  Square,
  X,
} from 'lucide-react'
import { agentApi } from '../../services/api'
import type { ActiveSessionInfo, PollingEvent } from '../../services/api-types'
import {
  browserTimezone,
  loadNotifySettings,
  notifyDeviceId,
  notifyDevicesChangedEvent,
  notifyErrorToast,
  notifyNeedsHomeScreen,
  NOTIFY_HOME_SCREEN_HINT,
  saveNotifyNeedsMe,
  saveNotifyPrefs,
  turnNotificationsOff,
  turnNotificationsOn,
  webPushSupported,
  type NotifyPhoneMode,
  type NotifySettings,
} from '../../services/notifications'
import { useChatStore, type ChatTab } from '../../stores/useChatStore'
import { PhoneAgentSlack, useCrewAgentsStore } from '../chat/AgentCard'
import { AgentShareIcon, agentTeamShareFromRow, describeAgentShare, onlyMeShare } from '../chat/AgentInTeamMark'
import { AgentPlaceMark } from '../chat/AgentIcon'
import { useProductNavigationToolbarStore } from '../../stores/useProductNavigationToolbarStore'
import { useLiveRefetch } from '../../hooks/useLiveRefetch'
import { openAgentTab } from '../../utils/openAgentTab'
import { isProductProjectSession, isVisibleActivitySession } from '../../utils/activitySessions'
import { isWorkProductSession, openGlobalActivitySession, openGlobalTab } from '../../utils/globalProductNavigation'
import { runtimeNeedsUserInput, sessionRuntimeStatus } from '../../utils/runtimeActivity'
import { sendWorkspacePaneMessageToChat } from '../../utils/workspacePaneChat'
import { isInternalChildSession } from '../../utils/workflowSessionKinds'
import { NeedCard } from '../../products/work/ActivitySection'
import { refreshCrewPlace, useYourComputerSummary } from '../../products/work/YourComputerPanel'
import { HeaderAgentSharing } from '../../products/work/ShareCrew'
import { teamAgentForTab, teamRequest, useTeamTab, type TeamTarget } from '../../products/work/teamApi'
import type { TeamNeedAnswer } from '../../products/work/TeamActivity'
import { useTeamCrews } from './TeamMonitor'
import { MobilePwaInstallBar } from './MobilePwaInstallBar'
import { MarkdownRenderer } from '../ui/MarkdownRenderer'
import {
  collectRecentAgents,
  collectRecentlyFinished,
  collectUnifiedNeeds,
  formatRelativeTimeShort,
  isMacRelayedSessionId,
  MOBILE_RECENT_AGENTS_INITIAL_LIMIT,
  mobileCompanionTabFromSearch,
  mobileSessionProjectId,
  promoteUnreadNeeds,
  type MobileCompanionTab,
  type RecentAgentItem,
  type TeamNeedSource,
  type TurnContextPreview,
  type UnifiedNeedItem,
} from '../../utils/mobileCompanion'

import { getAccountScopedStorageKey } from '../../utils/chatIdentity'

const APPROVAL_BUTTON_TEXT: Record<string, string> = { Allow: 'Approve', Deny: 'Decline' }
const RECENT_SEEN_STORAGE_BASE = 'agentworks:mobile-recent-seen:v1'
const RECENT_SEEN_MAX_ENTRIES = 200

function loadSeenFinishedMap(): Record<string, number> {
  try {
    const raw = window.localStorage.getItem(getAccountScopedStorageKey(RECENT_SEEN_STORAGE_BASE))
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
    window.localStorage.setItem(getAccountScopedStorageKey(RECENT_SEEN_STORAGE_BASE), JSON.stringify(Object.fromEntries(entries)))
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
  activeTabId: string | null
  activeSessionId: string | null
  chatOnly: boolean
  onOpenWorkspace?: () => void
  chat: ReactNode
}

function ProjectPill({ name, show }: { name?: string; show: boolean }) {
  if (!show || !name) return null
  return (
    <span className="inline-flex max-w-[140px] shrink-0 items-center truncate rounded-md bg-muted px-1.5 py-0.5 text-[10.5px] font-medium leading-tight text-muted-foreground">
      {name}
    </span>
  )
}

function shouldIgnoreCardOpenClick(target: EventTarget | null, currentTarget: EventTarget): boolean {
  if (typeof window !== 'undefined' && window.getSelection()?.toString().trim()) return true
  if (!(target instanceof Element)) return false
  const interactive = target.closest('button, a, input, textarea, select, [role="button"]')
  return Boolean(interactive && interactive !== currentTarget)
}

function TurnContextBlock({
  itemId,
  agentName,
  turnContext,
  fallbackSummary,
  skipAssistantIfSameAs,
  loading = false,
  expandedUser,
  onToggleUser,
}: {
  itemId: string
  agentName: string
  turnContext?: TurnContextPreview
  fallbackSummary?: string
  skipAssistantIfSameAs?: string
  loading?: boolean
  expandedUser: ReadonlySet<string>
  onToggleUser: (id: string) => void
}) {
  const userMessage = turnContext?.userMessage?.trim() || ''
  const rawAi = turnContext?.assistantMessage?.trim() || fallbackSummary?.trim() || ''
  const assistantMessage =
    skipAssistantIfSameAs && rawAi.toLowerCase() === skipAssistantIfSameAs.trim().toLowerCase() ? '' : rawAi

  if (!userMessage && !assistantMessage) {
    if (!loading) return null
    return (
      <p className="text-xs text-muted-foreground" data-testid="mobile-need-turn-loading">
        Loading reply…
      </p>
    )
  }

  const isLongUser = userMessage.length > 140 || userMessage.includes('\n')
  const isUserOpen = expandedUser.has(itemId)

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
              onClick={e => {
                e.stopPropagation()
                onToggleUser(itemId)
              }}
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
          <MarkdownRenderer
            content={assistantMessage}
            compactImages
            disablePathLinking
            className="text-[12.5px] leading-relaxed"
          />
        </div>
      )}
    </div>
  )
}

const SWIPE_MARK_READ_THRESHOLD_PX = 72
const SWIPE_MAX_OFFSET_PX = 132

function SwipeToMarkReadCard({
  borderClass,
  ariaLabel,
  onOpen,
  onMarkRead,
  children,
}: {
  borderClass: string
  ariaLabel: string
  onOpen: () => void
  onMarkRead: () => void
  children: ReactNode
}) {
  const [offsetX, setOffsetX] = useState(0)
  const [dragging, setDragging] = useState(false)
  const touchRef = useRef<{
    startX: number
    startY: number
    offsetX: number
    lock: 'h' | 'v' | null
    swiped: boolean
  } | null>(null)

  const handleTouchStart = (e: React.TouchEvent<HTMLElement>) => {
    const touch = e.touches[0]
    if (!touch) return
    touchRef.current = { startX: touch.clientX, startY: touch.clientY, offsetX: 0, lock: null, swiped: false }
  }

  const handleTouchMove = (e: React.TouchEvent<HTMLElement>) => {
    const state = touchRef.current
    const touch = e.touches[0]
    if (!state || !touch) return
    const dx = touch.clientX - state.startX
    const dy = touch.clientY - state.startY
    if (state.lock === null) {
      if (Math.abs(dx) < 10 && Math.abs(dy) < 10) return
      state.lock = Math.abs(dx) > Math.abs(dy) * 1.3 && dx < 0 ? 'h' : 'v'
      if (state.lock === 'h') {
        state.swiped = true
        setDragging(true)
      }
    }
    if (state.lock === 'h') {
      const next = Math.max(-SWIPE_MAX_OFFSET_PX, Math.min(0, dx))
      state.offsetX = next
      setOffsetX(next)
    }
  }

  const finishSwipe = () => {
    const state = touchRef.current
    const finalOffset = state?.offsetX ?? 0
    setDragging(false)
    if (state?.lock === 'h' && finalOffset <= -SWIPE_MARK_READ_THRESHOLD_PX) {
      setOffsetX(0)
      touchRef.current = { startX: 0, startY: 0, offsetX: 0, lock: null, swiped: true }
      onMarkRead()
      return
    }
    setOffsetX(0)
    if (state) {
      touchRef.current = state.swiped ? { startX: 0, startY: 0, offsetX: 0, lock: null, swiped: true } : null
    }
  }

  const readyToMark = offsetX <= -SWIPE_MARK_READ_THRESHOLD_PX

  return (
    <div className="relative overflow-hidden rounded-xl" data-testid="mobile-need-unread-swipe">
      <div
        aria-hidden="true"
        className={`absolute inset-0 flex items-center justify-end gap-1.5 rounded-xl px-4 text-xs font-semibold transition-colors ${
          readyToMark
            ? 'bg-emerald-500/25 text-emerald-700 dark:text-emerald-300'
            : 'bg-emerald-500/12 text-emerald-700/80 dark:text-emerald-300/80'
        }`}
      >
        <Check className="h-4 w-4 shrink-0" />
        <span>Mark read</span>
      </div>
      <article
        role="button"
        tabIndex={0}
        aria-label={ariaLabel}
        data-testid="mobile-need-unread"
        onTouchStart={handleTouchStart}
        onTouchMove={handleTouchMove}
        onTouchEnd={finishSwipe}
        onTouchCancel={finishSwipe}
        onClick={e => {
          if (touchRef.current?.swiped) {
            touchRef.current = null
            return
          }
          if (shouldIgnoreCardOpenClick(e.target, e.currentTarget)) return
          onOpen()
        }}
        onKeyDown={e => {
          if (e.target !== e.currentTarget) return
          if (e.key === 'Enter' || e.key === ' ') {
            e.preventDefault()
            onOpen()
          }
        }}
        style={{ transform: offsetX ? `translateX(${offsetX}px)` : undefined }}
        className={`relative touch-pan-y cursor-pointer overflow-hidden rounded-xl border bg-card shadow-sm hover:bg-muted/15 active:bg-muted/30 ${
          dragging ? '' : 'transition-transform duration-150 ease-out'
        } ${borderClass}`}
      >
        {children}
      </article>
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
    <div data-mobile-sheet="" className="fixed inset-0 z-50 flex flex-col justify-end bg-overlay/60 backdrop-blur-[2px]" role="dialog" aria-modal="true" aria-label={title}>
      <button type="button" aria-label="Close" onClick={onClose} className="min-h-12 w-full max-w-none flex-1 cursor-default" />
      <div className="max-h-[82vh] w-full max-w-none overflow-y-auto rounded-t-2xl border-t border-border bg-background pb-[max(1.25rem,env(safe-area-inset-bottom))] shadow-2xl">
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
  activeTabId,
  activeSessionId,
  chatOnly,
  onOpenWorkspace,
  chat,
}: MobileCompanionProps) {
  const [tab, setTab] = useState<MobileCompanionTab>(() => mobileCompanionTabFromSearch(window.location.search) || 'chat')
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
  const [busyNeedId, setBusyNeedId] = useState<string | null>(null)
  const [needError, setNeedError] = useState<Record<string, string>>({})
  const [handled, setHandled] = useState<HandledItem[]>([])
  const [stoppingSessionId, setStoppingSessionId] = useState<string | null>(null)
  const [previewEventsBySession, setPreviewEventsBySession] = useState<Record<string, PollingEvent[]>>({})
  const [loadingPreviewSessions, setLoadingPreviewSessions] = useState<ReadonlySet<string>>(() => new Set())
  const attemptedPreviewKeysRef = useRef<Set<string>>(new Set())
  const mountedRef = useRef(true)
  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
    }
  }, [])

  const toggleExpandedUser = useCallback((id: string) => {
    setExpandedUserMsgs(prev => {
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

  // Sync URL ?mobile_tab= changes (e.g. tapping a Web Push notification while app is open)
  // and switch to Chat whenever an agent chat is explicitly opened from any drawer or tray.
  useEffect(() => {
    const syncFromUrl = () => {
      const requested = mobileCompanionTabFromSearch(window.location.search)
      if (requested) setTab(requested)
    }
    const onOpenAgentChat = () => {
      setTab('chat')
      setSwitcherOpen(false)
    }
    window.addEventListener('popstate', syncFromUrl)
    window.addEventListener('agentworks:open-agent-chat', onOpenAgentChat)
    return () => {
      window.removeEventListener('popstate', syncFromUrl)
      window.removeEventListener('agentworks:open-agent-chat', onOpenAgentChat)
    }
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

  const handleSavePhonePrefs = async (update: { phone_mode?: NotifyPhoneMode; quiet_start?: string; quiet_end?: string; timezone?: string }) => {
    setNotifyBusy(true)
    setNotifyError('')
    try {
      const updated = await saveNotifyPrefs(update)
      setNotifySettings(updated)
    } catch (err) {
      const [msg, tone] = notifyErrorToast(err)
      setNotifyError(msg)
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
            const hint = { activity: agent.activity, line: agent.waiting || agent.doing || agent.last_message } as const
            // By chat key first: a renamed agent's Team name can lag its tab name (owner, 7 Dec).
            if (agent.chat_key) byName.set(`key:${agent.chat_key}`, hint)
            byName.set(agent.name.trim().toLowerCase(), hint)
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
    const id = window.setInterval(() => { if (!document.hidden) setRelativeNow(Date.now()) }, 30_000)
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

  // Merge local message-only previews for unopened sessions without mutating ChatArea's tabEvents store (#6387).
  const effectiveTabEvents = useMemo(() => {
    const previewIds = Object.keys(previewEventsBySession)
    if (previewIds.length === 0) return tabEvents
    const merged: Record<string, PollingEvent[]> = { ...tabEvents }
    for (const sid of previewIds) {
      if (!merged[sid] || merged[sid].length === 0) {
        merged[sid] = previewEventsBySession[sid]
      }
    }
    return merged
  }, [tabEvents, previewEventsBySession])

  // Unified Needs-you inbox: blocking prompts, next-action choices, Team needs, plus unread finished turns (#5755).
  const baseNeeds = useMemo(
    () =>
      collectUnifiedNeeds({
        chatTabs,
        tabEvents: effectiveTabEvents,
        activeSessions: visibleSessions,
        teamNeeds,
        closedQuestionIds: closedQuestions,
        dismissedChoiceIds: dismissedChoices,
        currentProjectId: projectId,
        defaultProjectName: projectName,
        projectNamesById,
      }),
    [chatTabs, effectiveTabEvents, visibleSessions, teamNeeds, closedQuestions, dismissedChoices, projectId, projectName, projectNamesById],
  )

  // Finished turns across all projects (excludes anything already live or in baseNeeds).
  const excludeRecentSessions = useMemo(() => {
    const ids = new Set<string>()
    for (const item of baseNeeds) {
      if (item.kind !== 'team') ids.add(item.sessionId)
    }
    for (const session of visibleSessions) {
      if (session.session_id) ids.add(session.session_id)
    }
    for (const t of Object.values(chatTabs)) {
      if (t.isStreaming && t.sessionId) ids.add(t.sessionId)
    }
    return ids
  }, [baseNeeds, visibleSessions, chatTabs])

  const allRecentlyFinished = useMemo(
    () =>
      collectRecentlyFinished({
        chatTabs,
        tabEvents: effectiveTabEvents,
        activeSessions: activeSessionsCache,
        excludeSessionIds: excludeRecentSessions,
        seenFinishedAt,
        scope: 'all',
        currentProjectId: projectId,
        defaultProjectName: projectName,
        projectNamesById,
        now: relativeNow,
      }),
    [
      chatTabs,
      effectiveTabEvents,
      activeSessionsCache,
      excludeRecentSessions,
      seenFinishedAt,
      projectId,
      projectName,
      projectNamesById,
      relativeNow,
    ],
  )

  const unifiedNeeds = useMemo(
    () => promoteUnreadNeeds(baseNeeds, allRecentlyFinished),
    [baseNeeds, allRecentlyFinished],
  )

  const unreadNeeds = useMemo(
    () => unifiedNeeds.filter((item): item is Extract<UnifiedNeedItem, { kind: 'unread' }> => item.kind === 'unread'),
    [unifiedNeeds],
  )

  const hasBlockingNeeds = useMemo(
    () => unifiedNeeds.some(item => item.kind !== 'unread'),
    [unifiedNeeds],
  )

  // All non-promoted finished turns (completed/stopped + already-read failures) feed Recent agents (3h),
  // while unread failures stay in Needs you so nothing is ever duplicated (#6428).
  const recentlyFinished = useMemo(
    () => allRecentlyFinished.filter(item => !(item.unread && item.outcome === 'failed')),
    [allRecentlyFinished],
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

  const handleMarkAllUnreadRead = useCallback(() => {
    setSeenFinishedAt(prev => {
      const next = { ...prev }
      let changed = false
      const nowStamp = Date.now()
      for (const item of unreadNeeds) {
        next[item.sessionId] = Math.max(next[item.sessionId] || 0, item.finishedAtMs, nowStamp)
        changed = true
      }
      if (!changed) return prev
      saveSeenFinishedMap(next)
      return next
    })
  }, [unreadNeeds])

  // If the user is actively viewing a chat whose turn just finished, mark it read automatically.
  useEffect(() => {
    if (tab !== 'chat' || !activeSessionId) return
    const match = allRecentlyFinished.find(item => item.sessionId === activeSessionId && item.unread)
    if (match) markFinishedRead(match.sessionId, match.finishedAtMs)
  }, [tab, activeSessionId, allRecentlyFinished, markFinishedRead])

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
        isCurrent: boolean
        order: number
      }
    >()

    const needSessions = new Set(
      baseNeeds
        .filter((item): item is Exclude<UnifiedNeedItem, { kind: 'team' | 'unread' }> => item.kind !== 'team' && item.kind !== 'unread')
        .map(item => item.sessionId),
    )

    const chatTabsBySession = new Map<string, (typeof chatTabs)[string]>()
    for (const t of Object.values(chatTabs)) {
      if (t.sessionId) chatTabsBySession.set(t.sessionId, t)
    }

    for (const session of visibleSessions) {
      if (!session.session_id) continue
      const matchingTab = chatTabsBySession.get(session.session_id)
      const needs = needSessions.has(session.session_id) || runtimeNeedsUserInput(session)
      const running = Boolean(matchingTab?.isStreaming) || sessionRuntimeStatus(session) === 'busy'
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
        isCurrent: Boolean(matchingTab && matchingTab.tabId === activeTabId) || session.session_id === activeSessionId,
        order: -1,
      })
    }

    // Add this project's own non-archived agents in the exact order shown in the laptop left menu.
    const projectOwnTabs: Array<{ tab: ChatTab; name: string; order: number; activity?: 'running' | 'waiting' | null; key?: string }> = []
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
          key: agent.key,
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
      const liveHint = (entry.key ? ownTeamLiveActivity.get(`key:${entry.key}`) : undefined) ?? ownTeamLiveActivity.get(entry.name.trim().toLowerCase())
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
    baseNeeds,
    projectName,
    projectId,
    projectNamesById,
    activeTabId,
    activeSessionId,
    crewAgentsState,
    ownTeamLiveActivity,
  ])

  const runningAgents = useMemo(() => agentRoster.filter(a => a.status === 'running'), [agentRoster])

  // Recently used agents (last 3h) below Needs you / Running now for 1-tap open without duplicating live/unread items (#6397).
  const recentAgents = useMemo(() => {
    const excludeSessions = new Set<string>()
    const excludeTabs = new Set<string>()
    for (const item of unifiedNeeds) {
      if (item.kind !== 'team') {
        excludeSessions.add(item.sessionId)
        if (item.tabId) excludeTabs.add(item.tabId)
      }
    }
    for (const row of runningAgents) {
      if (row.session?.session_id) excludeSessions.add(row.session.session_id)
      if (row.tab?.sessionId) excludeSessions.add(row.tab.sessionId)
      if (row.tab?.tabId) excludeTabs.add(row.tab.tabId)
    }
    return collectRecentAgents({
      projectId,
      projectName,
      activeTabId,
      activeSessionId,
      chatTabs,
      tabEvents: effectiveTabEvents,
      projectAgents: crewAgentsState.projectId === projectId ? crewAgentsState.agents : [],
      recentlyFinished,
      excludeSessionIds: excludeSessions,
      excludeTabIds: excludeTabs,
      now: relativeNow,
    })
  }, [
    unifiedNeeds,
    runningAgents,
    projectId,
    projectName,
    activeTabId,
    activeSessionId,
    chatTabs,
    effectiveTabEvents,
    crewAgentsState,
    recentlyFinished,
    relativeNow,
  ])

  const visibleRecentAgents = useMemo(
    () => (showAllRecent ? recentAgents : recentAgents.slice(0, MOBILE_RECENT_AGENTS_INITIAL_LIMIT)),
    [recentAgents, showAllRecent],
  )

  // Lazily fetch the last few durable message events for visible Needs-you / Recent-agent cards
  // whose tab history isn't loaded yet, so cards show the actual turn reply instead of a placeholder (#6387, #6397).
  const previewTargets = useMemo(() => {
    if (tab !== 'needs') return []
    const seen = new Set<string>()
    const out: Array<{ sessionId: string; key: string; workspacePath?: string }> = []
    const addCandidate = (sessionId: string | undefined, stamp: string, tabId?: string, session?: ActiveSessionInfo) => {
      if (!sessionId || seen.has(sessionId) || out.length >= 10) return
      if (tabEvents[sessionId] && tabEvents[sessionId].length > 0) return
      const key = `${sessionId}:${stamp}`
      if (attemptedPreviewKeysRef.current.has(key)) return
      seen.add(sessionId)
      const workspacePath =
        (tabId ? chatTabs[tabId]?.metadata?.agentProfileWorkspace : undefined) || session?.workspace_path
      out.push({ sessionId, key, workspacePath })
    }
    for (const item of unifiedNeeds) {
      if (item.kind === 'unread') {
        addCandidate(item.sessionId, String(item.finishedAtMs), item.tabId, item.session)
      } else if (item.kind === 'waiting') {
        addCandidate(item.sessionId, item.session.last_activity || 'waiting', item.tabId, item.session)
      }
    }
    for (const item of visibleRecentAgents) {
      addCandidate(item.sessionId, String(item.lastActiveMs), item.tabId, item.session)
    }
    return out
  }, [tab, unifiedNeeds, visibleRecentAgents, tabEvents, chatTabs])

  useEffect(() => {
    if (previewTargets.length === 0) return
    for (const target of previewTargets) {
      attemptedPreviewKeysRef.current.add(target.key)
    }
    setLoadingPreviewSessions(prev => {
      const next = new Set(prev)
      for (const target of previewTargets) next.add(target.sessionId)
      return next
    })

    let cursor = 0
    const worker = async () => {
      while (mountedRef.current) {
        const target = previewTargets[cursor++]
        if (!target) break
        try {
          const resp = await agentApi.getSessionEvents(target.sessionId, undefined, {
            limit: 6,
            compactView: true,
            durableChat: true,
            workspacePath: target.workspacePath,
          })
          if (mountedRef.current && Array.isArray(resp.events) && resp.events.length > 0) {
            setPreviewEventsBySession(prev => ({ ...prev, [target.sessionId]: resp.events }))
          }
        } catch {
          /* ignore offline / unavailable preview */
        } finally {
          if (mountedRef.current) {
            setLoadingPreviewSessions(prev => {
              if (!prev.has(target.sessionId)) return prev
              const next = new Set(prev)
              next.delete(target.sessionId)
              return next
            })
          }
        }
      }
    }

    const workers = Array.from({ length: Math.min(3, previewTargets.length) }, () => worker())
    void Promise.all(workers)
  }, [previewTargets])

  const currentTab = activeTabId ? chatTabs[activeTabId] : undefined
  const currentAgentName = currentTab?.name?.trim() || agentRoster.find(a => a.isCurrent)?.name || 'Chat'
  const currentAgentStatus = agentRoster.find(a => a.isCurrent)?.status || (currentTab?.isStreaming ? 'running' : 'idle')

  // Team sharing control for the phone chat header (#6909): mirrors desktop AgentCard share pill and opens HeaderAgentSharing.
  const [shareSheetOpen, setShareSheetOpen] = useState(false)
  useEffect(() => {
    setShareSheetOpen(false)
  }, [projectId, activeTabId])
  const teamState = useTeamTab(projectId)
  const sharesWithTeam = Boolean(teamState.view?.team?.on || teamState.view?.shared_in)
  const activeCanControl = currentTab?.metadata?.isViewOnly !== true && currentTab?.metadata?.agentProfileTabCanWrite !== false
  const activeConvKey = currentTab?.metadata?.agentProfileConversationKey
  const activeIsDefault = Boolean(
    currentTab?.metadata?.agentProfileIsDefaultAgent === true
    || (activeConvKey && activeConvKey === projectId),
  )
  const activeTeamRow = activeCanControl
    ? teamAgentForTab(teamState, activeConvKey, activeIsDefault, true)
    : undefined
  const activeTeamShare = sharesWithTeam ? agentTeamShareFromRow(activeTeamRow) : undefined
  const activeOnlyMe = Boolean(sharesWithTeam && activeTeamRow?.mine && !activeTeamRow.in_team)
  const headerShareDisplay = activeTeamShare
    ? describeAgentShare(activeTeamShare)
    : activeOnlyMe
      ? onlyMeShare
      : null

  // Open a tab or session in Chat view (routes through openAgentTab so ?agent= updates before activation
  // and WorkSurface never snaps back to the previously opened chat).
  const openAgentInChat = useCallback(
    async (opts: { tabId?: string; sessionId?: string; session?: ActiveSessionInfo }) => {
      const liveTabs = useChatStore.getState().chatTabs
      const targetSessionId = opts.sessionId || opts.session?.session_id
      const directTab = opts.tabId ? liveTabs[opts.tabId] : undefined
      const matchedTab =
        directTab ||
        (targetSessionId
          ? Object.values(liveTabs).find(t => t.sessionId === targetSessionId && !t.metadata?.isViewOnly) ||
            Object.values(liveTabs).find(t => t.sessionId === targetSessionId)
          : undefined)
      if (matchedTab) {
        if (matchedTab.metadata?.agentProfileId === 'work') {
          openAgentTab(matchedTab.tabId)
        } else {
          openGlobalTab(matchedTab.tabId)
        }
        setTab('chat')
        setSwitcherOpen(false)
        return
      }
      const session =
        opts.session ||
        (targetSessionId ? activeSessionsCache.find(s => s.session_id === targetSessionId) : undefined)
      if (session) {
        await openGlobalActivitySession(session)
        setTab('chat')
        setSwitcherOpen(false)
        return
      }
      console.info(
        `[MOBILE] event=open_chat_skipped reason=no_tab_or_session tab=${opts.tabId || 'none'} session=${targetSessionId || 'none'}`,
      )
    },
    [activeSessionsCache],
  )

  const handleOpenRecentAgent = useCallback(
    async (item: RecentAgentItem) => {
      if (item.sessionId) markFinishedRead(item.sessionId, item.lastActiveMs)
      await openAgentInChat({ tabId: item.tabId, sessionId: item.sessionId, session: item.session })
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
      markFinishedRead(item.sessionId, Date.now())
      await openAgentInChat({ tabId: item.tabId, sessionId: item.sessionId, session: item.session })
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

  // Mark an unread reply card read (moves it cleanly into Recently finished).
  const handleMarkUnreadRead = useCallback(
    (item: Extract<UnifiedNeedItem, { kind: 'unread' }>) => {
      markFinishedRead(item.sessionId, item.finishedAtMs)
    },
    [markFinishedRead],
  )

  const handleOpenUnreadInChat = useCallback(
    async (item: Extract<UnifiedNeedItem, { kind: 'unread' }>) => {
      markFinishedRead(item.sessionId, item.finishedAtMs)
      await openAgentInChat({ tabId: item.tabId, sessionId: item.sessionId, session: item.session })
    },
    [markFinishedRead, openAgentInChat],
  )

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

  return (
    <div className="flex flex-1 h-full min-h-0 w-full flex-col overflow-hidden bg-background" data-testid="mobile-companion">
      {/* Compact single-row mobile companion header */}
      <header className="z-30 flex shrink-0 items-center gap-1.5 border-b border-border bg-background/95 px-2.5 py-2 backdrop-blur-sm">
        <div ref={registerLeading} data-product-navigation-leading-slot className="contents empty:hidden" />

        {/* Current agent & project identity (sidebar button opens the full agent list) */}
        <div
          data-testid="mobile-header-identity"
          className="flex min-w-0 flex-1 items-center gap-2 px-1.5 py-1 text-left"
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
        </div>

        {/* Team sharing control (#6909): an icon only, so the name keeps room (owner, 10 Dec); opens the same
            HeaderAgentSharing card as the computer. The agent's Slack button sits beside it while it watches Slack. */}
        {tab === 'chat' && headerShareDisplay && activeTeamRow && (
          <button
            type="button"
            onClick={() => setShareSheetOpen(true)}
            aria-label={headerShareDisplay.tooltip}
            aria-expanded={shareSheetOpen}
            aria-haspopup="dialog"
            title={headerShareDisplay.tooltip}
            data-testid="mobile-header-share-button"
            className={`inline-flex h-9 w-9 shrink-0 items-center justify-center rounded-lg transition-colors hover:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring ${
              headerShareDisplay.tone === 'only-me' ? 'text-muted-foreground hover:text-foreground' : 'text-primary'
            }`}
          >
            <AgentShareIcon info={headerShareDisplay} className="h-4 w-4 shrink-0" />
          </button>
        )}
        {tab === 'chat' && activeTeamRow && currentTab && !currentTab.metadata?.isScheduledRun && !currentTab.metadata?.isBotRun &&
          <ChatShareButton key={activeTeamRow.id || activeTeamRow.key} state={teamState} agent={activeTeamRow} projectId={projectId} />}
        {tab === 'chat' && <PhoneAgentSlack tabId={activeTabId} />}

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

      <MobilePwaInstallBar />

      {/* Main content area — Chat stays mounted so SSE streams and drafts never drop */}
      <div className="relative flex min-h-0 flex-1 flex-col overflow-hidden">
        <div className={tab === 'chat' ? 'flex min-h-0 flex-1 flex-col overflow-hidden' : 'hidden'} aria-hidden={tab !== 'chat'}>
          {chat}
        </div>

        {/* NEEDS YOU TAB — 2-tab quick-triage home with Running now directly below (#5770) */}
        {tab === 'needs' && (
          <div className="flex-1 overflow-y-auto px-3 py-3" data-testid="mobile-needs-tab">
            {/* Mac offline warning banner (quiet when online; header already shows Mac on) */}
            {isMacProject && !macOnline && (
              <div className="mb-3 flex items-center gap-3 rounded-xl border border-amber-500/40 bg-amber-500/5 p-3">
                <div className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg bg-amber-500/15 text-amber-700 dark:text-amber-300">
                  <Laptop className="h-4 w-4" />
                </div>
                <div className="min-w-0 flex-1">
                  <p className="text-xs font-semibold text-foreground">Mac offline</p>
                  <p className="truncate text-[11px] text-muted-foreground">
                    Wake or open AgentWorks on your Mac to resume.
                  </p>
                </div>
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
              </div>
            )}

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

            {unifiedNeeds.length === 0 ? (
              <div className="flex items-center gap-2 rounded-xl border border-dashed border-border px-3.5 py-2.5 text-xs text-muted-foreground">
                <CheckCircle2 className="h-4 w-4 shrink-0 text-emerald-500" />
                <span>
                  <strong className="font-semibold text-foreground">All caught up</strong> — nothing waiting on you.
                </span>
              </div>
            ) : (
              <div>
                <div className="mb-2 flex items-center justify-between gap-2 px-1">
                  <h3 className="text-[11px] font-semibold uppercase tracking-wider text-muted-foreground">
                    Needs you ({unifiedNeeds.length})
                  </h3>
                  {unreadNeeds.length > 1 && (
                    <button
                      type="button"
                      onClick={handleMarkAllUnreadRead}
                      className="shrink-0 text-[11.5px] font-medium text-primary hover:underline"
                    >
                      Mark all read
                    </button>
                  )}
                </div>
                <div className="space-y-3">
                {unifiedNeeds.map(item => {
                  const showProject = Boolean(item.projectName)
                  if (item.kind === 'approval' || item.kind === 'plan' || item.kind === 'question') {
                    const q = item.prompt.questions[0]
                    if (!q) return null
                    const isApproval = item.kind === 'approval'
                    const options = isApproval
                      ? [...q.options].sort((a, b) => Number(a.label === 'Allow') - Number(b.label === 'Allow'))
                      : q.options
                    const isBusy = busyNeedId === item.id
                    const openCard = () => void openAgentInChat({ tabId: item.tabId, sessionId: item.sessionId, session: item.session })
                    return (
                      <article
                        key={item.id}
                        role="button"
                        tabIndex={0}
                        aria-label={`Open ${item.agentName} chat`}
                        onClick={e => {
                          if (shouldIgnoreCardOpenClick(e.target, e.currentTarget)) return
                          openCard()
                        }}
                        onKeyDown={e => {
                          if (e.target !== e.currentTarget) return
                          if (e.key === 'Enter' || e.key === ' ') {
                            e.preventDefault()
                            openCard()
                          }
                        }}
                        className="cursor-pointer overflow-hidden rounded-xl border border-amber-400/50 bg-card shadow-sm transition-colors hover:border-amber-400/80 active:bg-muted/30 dark:border-amber-500/40"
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
                          <div className="ml-auto flex items-center gap-1.5">
                            <ChevronRight className="h-3.5 w-3.5 shrink-0 text-muted-foreground/60" aria-hidden="true" />
                          </div>
                        </div>

                        <div className="space-y-2.5 px-3.5 pb-3">
                          <TurnContextBlock
                            itemId={item.id}
                            agentName={item.agentName}
                            turnContext={item.turnContext}
                            skipAssistantIfSameAs={q.question}
                            expandedUser={expandedUserMsgs}
                            onToggleUser={toggleExpandedUser}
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
                                  onClick={e => {
                                    e.stopPropagation()
                                    void handleAnswerPrompt(item, opt.label)
                                  }}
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
                    const openCard = () => void openAgentInChat({ tabId: item.tabId, sessionId: item.sessionId, session: item.session })
                    return (
                      <article
                        key={item.id}
                        role="button"
                        tabIndex={0}
                        aria-label={`Open ${item.agentName} chat`}
                        onClick={e => {
                          if (shouldIgnoreCardOpenClick(e.target, e.currentTarget)) return
                          openCard()
                        }}
                        onKeyDown={e => {
                          if (e.target !== e.currentTarget) return
                          if (e.key === 'Enter' || e.key === ' ') {
                            e.preventDefault()
                            openCard()
                          }
                        }}
                        className="cursor-pointer overflow-hidden rounded-xl border border-amber-400/50 bg-card shadow-sm transition-colors hover:border-amber-400/80 active:bg-muted/30 dark:border-amber-500/40"
                      >
                        <div className="flex flex-wrap items-center gap-1.5 px-3.5 pt-3 pb-2 text-[11px]">
                          <span className="inline-flex items-center gap-1 font-semibold text-amber-800 dark:text-amber-300">
                            <AlertCircle className="h-3.5 w-3.5" />
                            Waiting on you
                          </span>
                          <span className="text-muted-foreground">·</span>
                          <span className="truncate font-medium text-foreground">{item.agentName}</span>
                          <ProjectPill name={item.projectName} show={showProject} />
                          <div className="ml-auto flex items-center gap-1.5">
                            <ChevronRight className="h-3.5 w-3.5 shrink-0 text-muted-foreground/60" aria-hidden="true" />
                          </div>
                        </div>

                        <div className="space-y-2.5 px-3.5 pb-3">
                          <TurnContextBlock
                            itemId={item.id}
                            agentName={item.agentName}
                            turnContext={item.turnContext}
                            skipAssistantIfSameAs={item.waitingMessage}
                            loading={loadingPreviewSessions.has(item.sessionId)}
                            expandedUser={expandedUserMsgs}
                            onToggleUser={toggleExpandedUser}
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
                      </article>
                    )
                  }

                  if (item.kind === 'choice') {
                    const isBusy = busyNeedId === item.id
                    const openCard = () => void openAgentInChat({ tabId: item.tabId, sessionId: item.sessionId, session: item.session })
                    return (
                      <article
                        key={item.id}
                        role="button"
                        tabIndex={0}
                        aria-label={`Open ${item.agentName} chat`}
                        onClick={e => {
                          if (shouldIgnoreCardOpenClick(e.target, e.currentTarget)) return
                          openCard()
                        }}
                        onKeyDown={e => {
                          if (e.target !== e.currentTarget) return
                          if (e.key === 'Enter' || e.key === ' ') {
                            e.preventDefault()
                            openCard()
                          }
                        }}
                        className="cursor-pointer overflow-hidden rounded-xl border border-border bg-card shadow-sm transition-colors hover:bg-muted/15 active:bg-muted/30"
                      >
                        <div className="flex items-center gap-1.5 px-3.5 pt-3 pb-2 text-[12px]">
                          <span className="truncate font-semibold text-foreground">{item.agentName}</span>
                          <ProjectPill name={item.projectName} show={showProject} />
                          <div className="ml-auto flex items-center gap-1.5">
                            <button
                              type="button"
                              aria-label="Dismiss choice"
                              onClick={e => {
                                e.stopPropagation()
                                setDismissedChoices(prev => new Set(prev).add(item.eventId))
                                markFinishedRead(item.sessionId, Date.now())
                              }}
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
                            onToggleUser={toggleExpandedUser}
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
                                onClick={e => {
                                  e.stopPropagation()
                                  void handlePickChoice(item, opt.text)
                                }}
                                className={`min-h-9 rounded-lg px-3 py-1.5 text-left text-xs font-medium disabled:opacity-50 ${
                                  idx === 0
                                    ? 'bg-primary text-primary-foreground hover:bg-primary/90'
                                    : 'border border-border bg-background text-foreground hover:bg-muted'
                                }`}
                              >
                                {opt.text}
                              </button>
                            ))}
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

                  if (item.kind === 'unread') {
                    const isFailed = item.outcome === 'failed'
                    const isStopped = item.outcome === 'stopped'
                    const borderClass = isFailed
                      ? 'border-destructive/40'
                      : isStopped
                        ? 'border-border'
                        : 'border-emerald-500/40'
                    const dotClass = isFailed
                      ? 'bg-destructive'
                      : isStopped
                        ? 'bg-muted-foreground'
                        : 'bg-emerald-500'
                    const labelClass = isFailed
                      ? 'text-destructive'
                      : isStopped
                        ? 'text-muted-foreground'
                        : 'text-emerald-700 dark:text-emerald-300'
                    const statusLabel = isFailed ? "Couldn't finish" : isStopped ? 'Stopped' : 'New reply'
                    const openCard = () => void handleOpenUnreadInChat(item)
                    return (
                      <SwipeToMarkReadCard
                        key={item.id}
                        borderClass={borderClass}
                        ariaLabel={`Open ${item.agentName} chat`}
                        onOpen={openCard}
                        onMarkRead={() => handleMarkUnreadRead(item)}
                      >
                        <div className="flex flex-wrap items-center gap-1.5 px-3.5 pt-3 pb-2 text-[11px]">
                          <span className={`inline-flex items-center gap-1.5 font-semibold ${labelClass}`}>
                            <span aria-hidden="true" className={`h-2 w-2 shrink-0 rounded-full ${dotClass}`} />
                            {statusLabel}
                          </span>
                          <span className="text-muted-foreground">·</span>
                          <span className="truncate font-medium text-foreground">{item.agentName}</span>
                          <ProjectPill name={item.projectName} show={showProject} />
                          {item.cli && (
                            <span className="rounded bg-muted px-1.5 py-px text-[10px] text-muted-foreground">
                              {item.cli}
                            </span>
                          )}
                          <div className="ml-auto flex items-center gap-1.5">
                            <span className="shrink-0 text-[10.5px] tabular-nums text-muted-foreground">
                              {formatRelativeTimeShort(item.finishedAtMs, relativeNow)}
                            </span>
                            <ChevronRight className="h-3.5 w-3.5 shrink-0 text-muted-foreground/60" aria-hidden="true" />
                          </div>
                        </div>

                        <div className="px-3.5 pb-3">
                          <TurnContextBlock
                            itemId={item.id}
                            agentName={item.agentName}
                            turnContext={item.turnContext}
                            fallbackSummary={item.summary}
                            loading={loadingPreviewSessions.has(item.sessionId)}
                            expandedUser={expandedUserMsgs}
                            onToggleUser={toggleExpandedUser}
                          />
                        </div>
                      </SwipeToMarkReadCard>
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
              </div>
            )}

            {/* Running now — inline directly below Needs you (#5770) */}
            {runningAgents.length > 0 && (
              <section className="mt-5" data-testid="mobile-running-now">
                <h3 className="mb-2 px-1 text-[11px] font-semibold uppercase tracking-wider text-muted-foreground">
                  Running now ({runningAgents.length})
                </h3>
                <div className="divide-y divide-border overflow-hidden rounded-xl border border-border bg-card">
                  {runningAgents.map(row => (
                    <div key={row.key} className="flex items-center gap-2.5 px-3 py-2.5">
                      <button
                        type="button"
                        onClick={() => void openAgentInChat({ tabId: row.tab?.tabId, sessionId: row.tab?.sessionId || row.session?.session_id, session: row.session })}
                        className="flex min-w-0 flex-1 items-center gap-2.5 text-left"
                      >
                        <span
                          aria-hidden="true"
                          className="h-2.5 w-2.5 shrink-0 animate-pulse rounded-full bg-emerald-500"
                        />
                        <div className="min-w-0 flex-1">
                          <div className="flex items-center gap-1.5">
                            <span className="truncate text-[13px] font-semibold text-foreground">{row.name}</span>
                            {row.isCurrent && (
                              <span className="shrink-0 rounded bg-primary/10 px-1.5 py-px text-[10px] font-medium text-primary">
                                Open
                              </span>
                            )}
                            <ProjectPill name={row.project} show={Boolean(row.project)} />
                          </div>
                          <div className="mt-0.5 flex flex-wrap items-center gap-1.5 text-[11px] text-muted-foreground">
                            <span className="truncate">{row.subtitle}</span>
                          </div>
                        </div>
                      </button>
                      {row.session && (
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
            )}

            {/* Recent agents (last 3 hours) + All agents trigger (#6397) */}
            {recentAgents.length > 0 ? (
              <section className="mt-5" data-testid="mobile-recent-agents">
                <div className="mb-2 flex items-center justify-between gap-2 px-1">
                  <h3 className="text-[11px] font-semibold uppercase tracking-wider text-muted-foreground">
                    Recent agents · 3h ({recentAgents.length})
                  </h3>
                  {agentRoster.length > 0 && (
                    <button
                      type="button"
                      onClick={() => setSwitcherOpen(true)}
                      data-testid="mobile-all-agents-button"
                      className="shrink-0 text-[11.5px] font-medium text-primary hover:underline"
                    >
                      All agents
                    </button>
                  )}
                </div>
                <div className="divide-y divide-border overflow-hidden rounded-xl border border-border bg-card">
                  {visibleRecentAgents.map(item => {
                    const isFailed = item.outcome === 'failed'
                    const isStopped = item.outcome === 'stopped'
                    const showCrossProject = Boolean(item.projectId && item.projectId !== projectId && item.projectName)
                    const placed = crewAgentsState.projectId === projectId ? crewAgentsState.agents.find(agent => agent.tabId === item.tabId) : undefined
                    const rawPreview =
                      item.summary ||
                      item.userMessage ||
                      (item.sessionId && loadingPreviewSessions.has(item.sessionId) ? 'Loading reply…' : '')
                    const previewLine = rawPreview
                      ? rawPreview
                          .replace(/\[([^\]]+)\]\([^)]+\)/g, '$1')
                          .replace(/[*_`]+/g, '')
                          .replace(/\s+/g, ' ')
                          .trim()
                      : ''
                    return (
                      <button
                        key={item.id}
                        type="button"
                        onClick={() => void handleOpenRecentAgent(item)}
                        className="flex w-full items-start gap-2.5 px-3 py-2.5 text-left transition-colors hover:bg-muted/40 active:bg-muted/60"
                      >
                        <div className="min-w-0 flex-1">
                          <div className="flex items-center gap-1.5">
                            <span
                              className={`min-w-0 flex-1 truncate text-[13px] ${
                                isFailed ? 'font-semibold text-foreground' : 'font-medium text-foreground/90'
                              }`}
                            >
                              {item.agentName}
                            </span>
                            <AgentPlaceMark place={placed?.place} label={placed?.placeLabel} />
                            {item.isCurrent && (
                              <span className="shrink-0 rounded bg-primary/10 px-1.5 py-px text-[10px] font-medium text-primary">
                                Open
                              </span>
                            )}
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
                              {formatRelativeTimeShort(item.lastActiveMs, relativeNow)}
                            </span>
                          </div>
                          {previewLine && (
                            <p className="mt-0.5 truncate text-xs text-muted-foreground">{previewLine}</p>
                          )}
                          {showCrossProject && (
                            <div className="mt-1.5 flex flex-wrap items-center gap-1.5">
                              <ProjectPill name={item.projectName} show={showCrossProject} />
                            </div>
                          )}
                        </div>
                        <ChevronRight className="mt-0.5 h-4 w-4 shrink-0 text-muted-foreground/60" aria-hidden="true" />
                      </button>
                    )
                  })}
                </div>
                {recentAgents.length > MOBILE_RECENT_AGENTS_INITIAL_LIMIT && (
                  <button
                    type="button"
                    onClick={() => setShowAllRecent(prev => !prev)}
                    className="mt-2 w-full rounded-lg border border-border bg-background py-2 text-xs font-medium text-muted-foreground hover:bg-muted hover:text-foreground"
                  >
                    {showAllRecent
                      ? 'Show fewer'
                      : `Show ${recentAgents.length - MOBILE_RECENT_AGENTS_INITIAL_LIMIT} more`}
                  </button>
                )}
              </section>
            ) : agentRoster.length > 0 ? (
              <section className="mt-5" data-testid="mobile-recent-agents-empty">
                <button
                  type="button"
                  onClick={() => setSwitcherOpen(true)}
                  data-testid="mobile-all-agents-button"
                  className="flex w-full items-center justify-between gap-2 rounded-xl border border-border bg-card px-3.5 py-2.5 text-left transition-colors hover:bg-muted/40 active:bg-muted/60"
                >
                  <span className="min-w-0 truncate text-xs font-medium text-foreground">
                    Agents in {projectName} ({agentRoster.length})
                  </span>
                  <span className="inline-flex shrink-0 items-center gap-1 text-xs font-medium text-primary">
                    All agents
                    <ChevronRight className="h-3.5 w-3.5" aria-hidden="true" />
                  </span>
                </button>
              </section>
            ) : null}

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
                        {entry.projectId && entry.projectId !== projectId && entry.projectName && (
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
      </div>

      {/* Mobile bottom tab bar — 2 tabs only: Needs you and Chat (#5770) */}
      <nav
        aria-label="Mobile companion navigation"
        data-testid="mobile-companion-nav"
        className="z-30 grid shrink-0 grid-cols-2 border-t border-border bg-background/95 pb-[env(safe-area-inset-bottom)] backdrop-blur-sm"
      >
        {(
          [
            {
              id: 'needs' as const,
              label: 'Needs you',
              icon: ShieldQuestion,
              badge: unifiedNeeds.length,
              badgeCls: hasBlockingNeeds
                ? 'bg-amber-500 text-amber-950'
                : 'bg-emerald-500 text-emerald-950',
            },
            {
              id: 'chat' as const,
              label: 'Chat',
              icon: MessageSquare,
              badge: 0,
              badgeCls: '',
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
                onClick={() => void openAgentInChat({ tabId: row.tab?.tabId, sessionId: row.tab?.sessionId || row.session?.session_id, session: row.session })}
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
            <>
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

              <div className="space-y-2 rounded-xl border border-border bg-card p-3.5">
                <p className="text-sm font-medium text-foreground">When to notify this phone</p>
                <div className="grid grid-cols-3 gap-1.5" role="group" aria-label="Phone delivery mode">
                  {([
                    { id: 'away_only', label: 'Away from Mac' },
                    { id: 'approvals_only', label: 'Approvals only' },
                    { id: 'always', label: 'Always' },
                  ] as const).map(opt => {
                    const active = (notifySettings.phone_mode || 'away_only') === opt.id
                    return (
                      <button
                        key={opt.id}
                        type="button"
                        disabled={notifyBusy}
                        aria-pressed={active}
                        onClick={() => void handleSavePhonePrefs({ phone_mode: opt.id })}
                        className={`rounded-lg px-2 py-2 text-[11.5px] font-medium transition-colors disabled:opacity-50 ${
                          active
                            ? 'bg-primary text-primary-foreground'
                            : 'border border-border bg-background text-muted-foreground hover:bg-muted hover:text-foreground'
                        }`}
                      >
                        {opt.label}
                      </button>
                    )
                  })}
                </div>
                <p className="text-[11px] text-muted-foreground">
                  {(notifySettings.phone_mode || 'away_only') === 'away_only'
                    ? 'Quiet while you are at your Mac; unanswered approvals escalate here after 45s.'
                    : (notifySettings.phone_mode || 'away_only') === 'approvals_only'
                      ? 'Only Needs-you approvals and errors ping your phone.'
                      : 'Always notify your phone, even while active on your Mac.'}
                </p>
              </div>

              <div className="space-y-2 rounded-xl border border-border bg-card p-3.5">
                <label className="flex items-center justify-between gap-3">
                  <div>
                    <p className="text-sm font-medium text-foreground">Quiet hours</p>
                    <p className="text-muted-foreground">Pause non-urgent phone alerts overnight.</p>
                  </div>
                  <input
                    type="checkbox"
                    checked={Boolean(notifySettings.quiet_start && notifySettings.quiet_end)}
                    disabled={notifyBusy}
                    onChange={e => void handleSavePhonePrefs({
                      quiet_start: e.target.checked ? (notifySettings.quiet_start || '23:00') : '',
                      quiet_end: e.target.checked ? (notifySettings.quiet_end || '08:00') : '',
                      timezone: browserTimezone(),
                    })}
                    className="h-4 w-4 accent-primary"
                  />
                </label>
                {Boolean(notifySettings.quiet_start && notifySettings.quiet_end) && (
                  <div className="flex items-center gap-2 pt-1">
                    <input
                      type="time"
                      aria-label="Quiet hours start"
                      value={notifySettings.quiet_start || '23:00'}
                      disabled={notifyBusy}
                      onChange={e => void handleSavePhonePrefs({
                        quiet_start: e.target.value,
                        quiet_end: notifySettings.quiet_end || '08:00',
                        timezone: browserTimezone(),
                      })}
                      className="rounded-lg border border-border bg-background px-2.5 py-1.5 text-xs text-foreground"
                    />
                    <span className="text-muted-foreground">to</span>
                    <input
                      type="time"
                      aria-label="Quiet hours end"
                      value={notifySettings.quiet_end || '08:00'}
                      disabled={notifyBusy}
                      onChange={e => void handleSavePhonePrefs({
                        quiet_start: notifySettings.quiet_start || '23:00',
                        quiet_end: e.target.value,
                        timezone: browserTimezone(),
                      })}
                      className="rounded-lg border border-border bg-background px-2.5 py-1.5 text-xs text-foreground"
                    />
                  </div>
                )}
              </div>
            </>
          )}

          {notifyError && (
            <p role="alert" className="rounded-lg bg-destructive/10 px-3 py-2 text-destructive">
              {notifyError}
            </p>
          )}
        </div>
      </BottomSheet>

      {/* Team Sharing Bottom Sheet (#6909): renders the same server-backed HeaderAgentSharing card as desktop */}
      <BottomSheet
        open={shareSheetOpen && Boolean(activeTeamRow)}
        title={`Sharing · ${currentAgentName}`}
        onClose={() => setShareSheetOpen(false)}
      >
        {activeTeamRow && (
          <div data-testid="mobile-header-share-sheet" className="text-sm">
            <HeaderAgentSharing projectId={projectId} agentKey={activeTeamRow.key} defaultOpen bare />
          </div>
        )}
      </BottomSheet>

      {/* Mac-only Settings Refusal Sheet */}
      <BottomSheet
        open={macSettingsNoticeOpen}
        title="Settings live on your Mac"
        onClose={() => setMacSettingsNoticeOpen(false)}
      >
        <div className="space-y-4">
          <p className="text-sm leading-relaxed text-muted-foreground">
            This project lives on your Mac. Change its folders, connections and Team members in the AgentWorks app on
            your Mac. Who each agent is shared with also changes here, at the top of its chat.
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

/** Compact mobile header shown above the project/settings pane so phones never fall back to the cramped desktop toolbar (#6438). */
export function MobileWorkspaceHeader({
  projectName,
  subtitle = 'Project settings',
  onBack,
}: {
  projectName: string
  subtitle?: string
  onBack: () => void
}) {
  return (
    <header
      data-testid="mobile-workspace-header"
      className="z-30 flex shrink-0 items-center gap-2 border-b border-border bg-background/95 px-2.5 py-2 backdrop-blur-sm"
    >
      <button
        type="button"
        onClick={onBack}
        aria-label="Back to chat"
        data-testid="mobile-workspace-back-button"
        className="inline-flex h-9 shrink-0 items-center gap-1 rounded-lg px-2 text-xs font-medium text-muted-foreground transition-colors hover:bg-muted hover:text-foreground"
      >
        <ArrowLeft className="h-4 w-4" aria-hidden="true" />
        <span>Back</span>
      </button>
      <div className="min-w-0 flex-1 pr-2">
        <div className="truncate text-[13px] font-semibold leading-tight text-foreground">{projectName}</div>
        <div className="truncate text-[11px] leading-tight text-muted-foreground">{subtitle}</div>
      </div>
    </header>
  )
}
