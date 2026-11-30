import React, { useCallback, useEffect, useMemo, useState } from 'react'
import { createPortal } from 'react-dom'
import { Bot, CalendarClock, CheckCircle2, Clock, Loader2, MessageSquare, Pause, Play, Square, Webhook, XCircle } from 'lucide-react'
import type { ActiveSessionInfo, RunningWorkflowInfo } from '../services/api-types'
import { useChatStore, type ChatTab } from '../stores/useChatStore'
import { useGlobalPresetStore } from '../stores/useGlobalPresetStore'
import {
  isScheduledWorkflowSession,
} from '../utils/workflowSessionRestore'
import { isLocalActivityFallbackTab } from '../utils/activityFallback'
import { hasLiveBackgroundAgents, isProductProjectSession, isVisibleActivitySession, nonWorkflowActivityTitle } from '../utils/activitySessions'
import { runtimeNeedsUserInput } from '../utils/runtimeActivity'
import {
  GLOBAL_ACTIVITY_REFRESH_MS,
  headerStatusLabel,
  statusTone,
} from '../utils/globalActivityMonitorStatus'
import { workflowTriggerLabel, isInternalChildSession } from '../utils/workflowSessionKinds'
import { isWorkProductSession, openGlobalActivitySession, openGlobalTab } from '../utils/globalProductNavigation'
import { WorkflowIcon } from './workflow/WorkflowIcon'
import type { CustomPreset } from '../types/preset'
import { EntityIdentityIcon } from './ui/EntityIdentityIcon'
import { CodingCliIcon } from './chat/CodingCliIcon'
import { activityTypeLabels, botPlatformLabel, crewActivityTitle, crewProjectLabel, sessionOriginLabel, titleWithoutOrigin, type ActivityType } from '../utils/globalActivityPresentation'
import { agentApi } from '../services/api'
import { deriveStuckReason, finishedAtMs, finishedStatusKind, formatBurn, formatElapsed, formatLiveStepLabel, RECENTLY_FINISHED_LIMIT, RECENTLY_FINISHED_WINDOW_MS } from '../utils/processMonitorFormat'
import { useLiveRefetch } from '../hooks/useLiveRefetch'
import { collectLocalPromptNeeds, MonitorNeedsYouSection, useSoloNeedsYou } from './MonitorNeedsYouSection'

type ActivityMonitorItem =
  | { type: 'session'; id: string; session: ActiveSessionInfo }
  | { type: 'builder-tab'; id: string; tab: ChatTab }

function activityType(session: ActiveSessionInfo): ActivityType {
  const triggerLabel = workflowTriggerLabel({ sessionId: session.session_id, triggeredBy: session.triggered_by })
  if (triggerLabel) return triggerLabel
  const trigger = (session.triggered_by || '').toLowerCase()
  const sessionID = session.session_id.toLowerCase()
  if (session.bot_platform || trigger.includes('bot') || trigger.includes('slack') || trigger.includes('whatsapp') || sessionID.startsWith('bot-')) {
    return 'Bot'
  }
  return 'Chat'
}

const activityTypeIcons: Record<ActivityType, typeof Webhook> = {
  Scheduled: CalendarClock,
  Webhook,
  Manual: Play,
  Bot,
  Chat: MessageSquare,
}

function ActivityTypeIcon({ type, platform }: { type: ActivityType; platform?: string }) {
  const Icon = activityTypeIcons[type]
  const label = type === 'Bot' && platform ? `${platform} bot conversation` : activityTypeLabels[type]
  return (
    <span className="inline-flex items-center gap-1 opacity-75" title={label} aria-label={label}>
      <Icon className="h-3 w-3" aria-hidden="true" />
      {type === 'Bot' && platform && <span className="text-[10px] leading-none">{platform}</span>}
    </span>
  )
}

function isWorkflowSession(session: ActiveSessionInfo): boolean {
  return session.agent_mode?.toLowerCase().includes('workflow') ?? false
}

function sessionTitle(session: ActiveSessionInfo, workflow?: RunningWorkflowInfo, fallbackWorkflowName?: string | null): string {
  if (isWorkflowSession(session)) {
    const workflowFolder = (workflow?.workspace_path || session.workspace_path)?.split('/').filter(Boolean).pop()
    const hasBackgroundWork = hasLiveBackgroundAgents(session)
    const scheduled = isScheduledWorkflowSession(session, workflow)

    if (scheduled) {
      return (
        workflow?.preset_name ||
        session.preset_name ||
        session.workflow_name ||
        session.workflow_label ||
        workflowFolder ||
        fallbackWorkflowName ||
        workflow?.title ||
        session.title ||
        session.query ||
        'Automation'
      )
    }

    return (
      workflow?.preset_name ||
      session.preset_name ||
      session.workflow_name ||
      session.workflow_label ||
      workflow?.title ||
      session.title ||
      workflowFolder ||
      fallbackWorkflowName ||
      (hasBackgroundWork ? 'Automation background task' : '') ||
      session.query ||
      'Automation'
    )
  }

  return nonWorkflowActivityTitle(session)
}

function displaySessionTitle(
  session: ActiveSessionInfo,
  tab?: ChatTab,
  workflow?: RunningWorkflowInfo,
  fallbackWorkflowName?: string | null,
): string {
  if (isWorkflowSession(session)) {
    // For view-only (schedule/bot) tabs, tab.name is a type label ("Schedule", "WhatsApp"),
    // not the actual workflow name — skip it and resolve the real workflow title instead.
    const genericTabName = (tab?.name || '').trim().toLowerCase()
    const tabNameIsTypeLabel = genericTabName === 'schedule' || genericTabName === 'webhook' ||
      genericTabName === 'scheduled run' ||
      genericTabName === 'bot' ||
      genericTabName === 'whatsapp' ||
      genericTabName === 'slack'
    if (tab?.name && tab.name !== 'Automation Builder' && !tab.metadata?.isViewOnly && !tabNameIsTypeLabel) {
      return tab.name
    }
    return sessionTitle(session, workflow, fallbackWorkflowName)
  }

  if (isWorkProductSession(session)) {
    return crewActivityTitle(tab, sessionTitle(session, workflow))
  }

  return tab?.name || sessionTitle(session, workflow)
}

function timeAgo(value?: string | number | null): string {
  if (value === undefined || value === null || value === '') return ''
  const ms = typeof value === 'number' ? value : new Date(value).getTime()
  if (Number.isNaN(ms)) return ''
  const minutes = Math.max(0, Math.floor((Date.now() - ms) / 60000))
  if (minutes < 1) return 'just now'
  if (minutes < 60) return `${minutes}m ago`
  const hours = Math.floor(minutes / 60)
  if (hours < 24) return `${hours}h ago`
  return `${Math.floor(hours / 24)}d ago`
}

function normalizedActivityIdentity(value?: string | null): string {
  return (value || '').trim().replace(/\/+$/, '').toLowerCase()
}

function pushActivityKey(keys: string[], prefix: string, value?: string | null): void {
  const normalized = normalizedActivityIdentity(value)
  if (normalized) keys.push(`${prefix}:${normalized}`)
}

function activityKeysForSession(session: ActiveSessionInfo, workflow?: RunningWorkflowInfo): string[] {
  const keys: string[] = []
  pushActivityKey(keys, 'session', session.session_id)
  pushActivityKey(keys, 'preset', session.preset_query_id || workflow?.preset_query_id)
  pushActivityKey(keys, 'workspace', workflow?.workspace_path || session.workspace_path)
  return keys
}

function activityKeysForTab(tab: ChatTab): string[] {
  const keys: string[] = []
  pushActivityKey(keys, 'session', tab.sessionId)
  pushActivityKey(keys, 'preset', tab.metadata?.presetQueryId)
  return keys
}

function workflowPresetForActivity(
  presets: CustomPreset[],
  session?: ActiveSessionInfo,
  tab?: ChatTab,
): CustomPreset | undefined {
  const presetID = normalizedActivityIdentity(session?.preset_query_id || tab?.metadata?.presetQueryId)
  if (presetID) {
    const byID = presets.find(preset => normalizedActivityIdentity(preset.id) === presetID)
    if (byID) return byID
  }

  const workspacePath = normalizedActivityIdentity(session?.workspace_path)
  if (workspacePath) {
    const byPath = presets.find(preset => {
      const presetPath = normalizedActivityIdentity(preset.selectedFolder?.filepath)
      return presetPath && (presetPath === workspacePath || workspacePath.endsWith(`/${presetPath}`))
    })
    if (byPath) return byPath
  }

  return undefined
}

/** Your own running work, rendered in the header's Agent Process Monitor pill (#4861, #4895).
 * Stays mounted for the dock count and reports its summary; its list renders into the pill's
 * popover slot while open. Includes all running/waiting project agents, including open tabs. */
export type OwnActivitySummary = { working: number; needsInput: number; stuck?: number; totalCount?: number }
export const GlobalActivityMonitor: React.FC<{
  slot: HTMLElement | null
  onSummary: (summary: OwnActivitySummary) => void
  onClose: () => void
}> = ({ slot, onSummary, onClose }) => {
  const [stateFilter, setStateFilter] = useState<'all' | 'attention'>('all')
  const [confirmingStopId, setConfirmingStopId] = useState<string | null>(null)
  const [stoppingId, setStoppingId] = useState<string | null>(null)
  const [closedPromptIds, setClosedPromptIds] = useState<Set<string>>(() => new Set())
  useEffect(() => { if (!slot) setConfirmingStopId(null) }, [slot])
  const activeSessionsCache = useChatStore(state => state.activeSessionsCache)
  const getActiveSessions = useChatStore(state => state.getActiveSessions)
  const chatTabs = useChatStore(state => state.chatTabs)
  const tabEvents = useChatStore(state => state.tabEvents)
  const { soloNeeds, answerSoloNeed } = useSoloNeedsYou()
  const workflowPresets = useGlobalPresetStore(state => state.workflowPresets)
  const currentWorkflowPreset = useGlobalPresetStore(state => {
    const presetId = state.activePresetIds.workflow
    return state.workflowPresets.find(preset => preset.id === presetId) ?? null
  })
  const currentWorkflowPresetName = currentWorkflowPreset?.label ?? null

  useEffect(() => {
    // Initial load; after that the live feed drives refreshes. This surface
    // promises live state, so it bypasses the shared 30-second cache.
    if (!document.hidden) void getActiveSessions(true).catch(() => [])
  }, [getActiveSessions])
  // Session/schedule changes arrive as live notices; GLOBAL_ACTIVITY_REFRESH_MS
  // polling only while the feed is down. getActiveSessions coalesces overlaps.
  useLiveRefetch(() => { void getActiveSessions(true).catch(() => []) }, {
    kinds: ['sessions', 'schedules'],
    fallbackMs: GLOBAL_ACTIVITY_REFRESH_MS,
  })

  // Process Monitor tracks the current Mac / workspace only (owner, 30 Nov).
  const currentSessions = activeSessionsCache
  const activeSessions = useMemo(() => {
    return currentSessions.filter(session =>
      !isInternalChildSession({
        parentSessionId: session.parent_session_id,
        sessionKind: session.session_kind,
      }) &&
      (!isProductProjectSession(session) || isWorkProductSession(session)) &&
      isVisibleActivitySession(session)
    )
  }, [currentSessions])

  // Include all running/waiting agents (including open project tabs and the active chat)
  // so the Process Monitor pill always reflects the full parallel workload (#4895).
  const visibleSessions = activeSessions

  const visibleActivityKeys = useMemo(() => {
    const keys = new Set<string>()
    visibleSessions.forEach(session => {
      activityKeysForSession(session)
        .forEach(key => keys.add(key))
    })
    return keys
  }, [visibleSessions])

  // Local tab background-agent state is only a fallback. If the backend already
  // exposes the same session/preset/workflow, render the backend-backed item once.
  const fallbackBuilderTabs = useMemo(
    () => Object.values(chatTabs).filter(tab =>
      (!tab.metadata?.agentProfileId || tab.metadata.agentProfileId === 'work') &&
      isLocalActivityFallbackTab(tab) &&
      !activityKeysForTab(tab).some(key => visibleActivityKeys.has(key))
    ),
    [chatTabs, visibleActivityKeys],
  )

  const sortedSessions = useMemo(() => {
    return [...visibleSessions].sort((a, b) => {
      if (runtimeNeedsUserInput(a) !== runtimeNeedsUserInput(b)) {
        return runtimeNeedsUserInput(a) ? -1 : 1
      }
      if (isWorkflowSession(a) !== isWorkflowSession(b)) {
        return isWorkflowSession(a) ? -1 : 1
      }
      return new Date(b.last_activity).getTime() - new Date(a.last_activity).getTime()
    })
  }, [visibleSessions])

  const activityItems = useMemo<ActivityMonitorItem[]>(() => [
    ...sortedSessions.map(session => ({
      type: 'session' as const,
      id: `session:${session.session_id}`,
      session,
    })),
    ...fallbackBuilderTabs.map(tab => ({
      type: 'builder-tab' as const,
      id: `builder-tab:${tab.tabId}`,
      tab,
    })),
  ].sort((a, b) => {
    const rank = (item: ActivityMonitorItem) => item.type === 'session' && runtimeNeedsUserInput(item.session) ? 0 : 1
    return rank(a) - rank(b)
  }), [sortedSessions, fallbackBuilderTabs])
  const recentlyFinishedItems = useMemo(() => {
    const activeIds = new Set(activityItems.filter(item => item.type === 'session').map(item => item.session.session_id))
    const now = Date.now()
    return currentSessions
      .filter(session => {
        if (activeIds.has(session.session_id)) return false
        if (isInternalChildSession({ parentSessionId: session.parent_session_id, sessionKind: session.session_kind })) return false
        if (isProductProjectSession(session) && !isWorkProductSession(session)) return false
        if (isVisibleActivitySession(session)) return false
        const doneAt = finishedAtMs(session)
        return doneAt > 0 && now - doneAt <= RECENTLY_FINISHED_WINDOW_MS
      })
      .map(session => ({
        id: `recent:${session.session_id}`,
        session,
        doneAt: finishedAtMs(session),
      }))
      .sort((a, b) => b.doneAt - a.doneAt)
      .slice(0, RECENTLY_FINISHED_LIMIT)
  }, [activityItems, currentSessions])

  const dockRunningActivityCount = useMemo(() => {
    const busySessionIds = new Set<string>()
    for (const session of activeSessions) {
      const tone = statusTone(session)
      if (tone === 'running' || tone === 'background' || tone === 'needs-input') {
        busySessionIds.add(session.session_id)
      }
    }

    let localBusyTabCount = 0
    for (const tab of Object.values(chatTabs)) {
      if (!tab.isStreaming && !tab.isSyntheticTurn) continue
      if (tab.sessionId && busySessionIds.has(tab.sessionId)) continue
      localBusyTabCount += 1
    }

    return busySessionIds.size + localBusyTabCount
  }, [activeSessions, chatTabs])

  useEffect(() => {
    const api = (window as Window & { electronAPI?: { setRunningActivity?: (value: { count: number }) => void } }).electronAPI
    if (!api?.setRunningActivity) return
    api.setRunningActivity({ count: dockRunningActivityCount })
  }, [dockRunningActivityCount])

  useEffect(() => {
    return () => {
      const api = (window as Window & { electronAPI?: { setRunningActivity?: (value: { count: number }) => void } }).electronAPI
      api?.setRunningActivity?.({ count: 0 })
    }
  }, [])

  const openActiveWorkInQuickSwitcher = useCallback(() => {
    window.dispatchEvent(new CustomEvent('open-quick-switcher', {
      detail: { query: '@active ' },
    }))
  }, [])

  const handleOpenSession = useCallback(async (session: ActiveSessionInfo) => {
    // A workflow pill represents the workflow, not whichever reviewer/step
    // most recently emitted activity. Resolve the preset again and let the
    // canonical workflow navigation path choose its root main-agent session.
    const workflowPreset = workflowPresetForActivity(workflowPresets, session)
    await openGlobalActivitySession(session, {
      title: sessionTitle(session, undefined, workflowPreset?.label),
      source: 'global-activity-monitor',
    })
  }, [workflowPresets])

  const localPrompts = useMemo(
    () => collectLocalPromptNeeds(chatTabs, tabEvents, visibleSessions, closedPromptIds),
    [chatTabs, tabEvents, visibleSessions, closedPromptIds],
  )
  const coveredPromptSessionIds = useMemo(
    () => new Set(localPrompts.map(item => item.sessionId)),
    [localPrompts],
  )

  const aggregate = useMemo(() => {
    let uncoveredWaiting = 0
    let working = 0
    let stuck = 0
    let totalCost = 0
    const now = Date.now()
    for (const item of activityItems) {
      if (item.type === 'builder-tab') {
        if (item.tab.isStreaming || item.tab.isSyntheticTurn) working += 1
        continue
      }
      const tone = statusTone(item.session)
      if (typeof item.session.cost_usd === 'number' && Number.isFinite(item.session.cost_usd) && item.session.cost_usd > 0) {
        totalCost += item.session.cost_usd
      }
      if (tone === 'needs-input') {
        if (!coveredPromptSessionIds.has(item.session.session_id)) uncoveredWaiting += 1
      } else if (tone === 'running' || tone === 'background') {
        working += 1
        if (deriveStuckReason(item.session, tone, now)) stuck += 1
      }
    }
    const needsCards = localPrompts.length + soloNeeds.length
    const needsInput = needsCards + uncoveredWaiting
    return { needsInput, needsCards, uncoveredWaiting, working, stuck, totalCount: activityItems.length, totalCost }
  }, [activityItems, coveredPromptSessionIds, localPrompts.length, soloNeeds.length])

  const hasActiveWork = aggregate.working > 0 || aggregate.needsInput > 0
  useEffect(() => {
    onSummary({ working: aggregate.working, needsInput: aggregate.needsInput, stuck: aggregate.stuck, totalCount: aggregate.totalCount })
  }, [aggregate.working, aggregate.needsInput, aggregate.stuck, aggregate.totalCount, onSummary])

  const markPromptClosed = useCallback((promptId: string) => {
    setClosedPromptIds(prev => {
      const next = new Set(prev)
      next.add(promptId)
      return next
    })
  }, [])

  const stopSessionTurn = useCallback(async (item: Extract<ActivityMonitorItem, { type: 'session' }>, label: string) => {
    setStoppingId(item.id)
    try {
      await agentApi.cancelCurrentTurn(item.session.session_id)
      void getActiveSessions(true).catch(() => [])
      useChatStore.getState().addToast(`Stopped ${label}`, 'info')
    } catch {
      useChatStore.getState().addToast(`Could not stop ${label}`, 'error')
    } finally {
      setStoppingId(null)
      setConfirmingStopId(null)
    }
  }, [getActiveSessions])

  const selectSession = useCallback((session: ActiveSessionInfo) => {
    onClose()
    void handleOpenSession(session)
  }, [handleOpenSession, onClose])

  const selectBuilderTab = useCallback((tabId: string) => {
    onClose()
    openGlobalTab(tabId)
  }, [onClose])

  const showQuickSwitcher = useCallback(() => {
    onClose()
    openActiveWorkInQuickSwitcher()
  }, [openActiveWorkInQuickSwitcher, onClose])

  if (!hasActiveWork || !slot) return null

  const count = activityItems.length
  const attentionCount = aggregate.uncoveredWaiting + aggregate.stuck
  const nowMs = Date.now()
  const displayedActivity = stateFilter === 'attention'
    ? activityItems.filter(item => {
      if (item.type !== 'session') return false
      const t = statusTone(item.session)
      return t === 'needs-input' || Boolean(deriveStuckReason(item.session, t, nowMs))
    })
    : activityItems
  return createPortal(
        <div data-testid="own-activity" className="flex flex-col gap-1">
          <div className="min-h-0 max-h-[30rem] space-y-0.5 overflow-y-auto pb-1">
            <MonitorNeedsYouSection
              localPrompts={localPrompts}
              soloNeeds={soloNeeds}
              onAnswerSoloNeed={answerSoloNeed}
              onOpenTab={selectBuilderTab}
              onPromptClosed={markPromptClosed}
            />
            {count > 0 && (
              <>
                <div className="flex items-center justify-between gap-2 px-2 pb-0.5 pt-1">
                  <div className="flex min-w-0 items-center gap-2">
                    <span className="text-[10px] font-semibold uppercase tracking-wide text-muted-foreground">Active agents · {count}</span>
                    {aggregate.totalCost > 0 && <span className="text-[11px] tabular-nums text-muted-foreground">Burn ${aggregate.totalCost.toFixed(2)}</span>}
                  </div>
                </div>
                {attentionCount > 0 && (
                  <div className="flex items-center gap-1 px-2 pb-0.5">
                    {([['all', `All (${count})`], ['attention', `Needs attention (${attentionCount})`]] as const).map(([key, label]) => (
                      <button
                        key={key}
                        type="button"
                        onClick={() => setStateFilter(key)}
                        className={`rounded-full px-2 py-0.5 text-[11px] transition-colors ${stateFilter === key ? 'bg-muted font-medium text-foreground' : 'border border-border text-muted-foreground hover:text-foreground'}`}
                      >
                        {label}
                      </button>
                    ))}
                  </div>
                )}
              </>
            )}
            {displayedActivity.map(item => {
              if (item.type === 'builder-tab') {
                const builderBusy = item.tab.isStreaming || item.tab.isSyntheticTurn
                const isCrewBuilder = item.tab.metadata?.agentProfileId === 'work'
                const builderPreset = isCrewBuilder ? undefined : workflowPresetForActivity(workflowPresets, undefined, item.tab) ?? currentWorkflowPreset ?? undefined
                const builderName = isCrewBuilder
                  ? item.tab.metadata?.agentProfileIdentityName || item.tab.metadata?.agentProfileProjectTitle || 'Project'
                  : builderPreset?.label || ((item.tab.name && item.tab.name !== 'Automation Builder') ? item.tab.name : currentWorkflowPresetName)
                const builderTitle = builderName || (isCrewBuilder ? 'Project' : 'Automation')
                return (
                  <button
                    key={item.id}
                    type="button"
                    role="menuitem"
                    onClick={() => selectBuilderTab(item.tab.tabId)}
                    title={builderBusy ? 'Builder is processing — wait before sending a message' : 'Builder is idle — ready for your next message'}
                    className="flex w-full items-center gap-2 rounded-lg px-2 py-2 text-left text-sm transition-colors hover:bg-muted"
                  >
                    {builderBusy
                      ? <Loader2 className="h-3.5 w-3.5 shrink-0 animate-spin text-info" />
                      : <span className="h-2 w-2 shrink-0 rounded-full bg-[hsl(var(--success))]" />}
                    {isCrewBuilder
                      ? <EntityIdentityIcon icon={item.tab.metadata?.agentProfileProjectIcon} label={builderTitle} />
                      : <WorkflowIcon icon={builderPreset?.icon} label={builderTitle} />}
                    <span className="min-w-0 flex-1 truncate text-foreground">{builderTitle}</span>
                    <span className="whitespace-nowrap text-[11px] text-muted-foreground">
                      {timeAgo(item.tab.lastStreamingStartedAt ?? item.tab.lastAccessedAt)}
                    </span>
                  </button>
                )
              }

              const session = item.session
              const tab = Object.values(chatTabs).find(t => t.sessionId === session.session_id)
              const workflowPreset = isWorkflowSession(session)
                ? workflowPresetForActivity(workflowPresets, session, tab)
                : undefined
              const fallbackName = workflowPreset?.label || null
              const tone = statusTone(session)
              const origin = sessionOriginLabel(session)
              const title = titleWithoutOrigin(displaySessionTitle(session, tab, undefined, fallbackName), origin)
              const type = activityType(session)
              const crewSession = isWorkProductSession(session)
              const projectLabel = crewSession ? crewProjectLabel(tab) : ''
              const cliProvider = tab?.metadata?.agentProfileEngine || tab?.metadata?.agentProfileChatProvider || session.runtime?.provider || ''
              const statusLabel = headerStatusLabel(session)
              const waitingTitle = session.waiting_message ? ` · ${session.waiting_message}` : ''
              const stuckReason = deriveStuckReason(session, tone, nowMs)
              const elapsed = formatElapsed(session.runtime_state?.started_at || session.created_at, nowMs)
              const turnsLabel = typeof session.turn_count === 'number' && session.turn_count > 0 ? `${session.turn_count}t` : ''
              const burn = formatBurn(session.cost_usd, session.total_tokens)
              const gitLabel = session.git_branch
                ? `${session.git_branch}${typeof session.touched_files_count === 'number' && session.touched_files_count > 0 ? ` · ${session.touched_files_count}f` : ''}`
                : ''
              const canStop = tone === 'running' || tone === 'background' || tone === 'needs-input'
              const isConfirming = confirmingStopId === item.id
              const isStopping = stoppingId === item.id
              const rawQuerySnippet = (session.query || '').replace(/\s+/g, ' ').trim()
              const querySnippet = /^\[(?:Background command stopped|App restarted)/i.test(rawQuerySnippet) ? '' : rawQuerySnippet
              const liveAction = tone === 'needs-input' && session.waiting_message
                ? session.waiting_message
                : formatLiveStepLabel(session.current_execution_name)
                  || (querySnippet && querySnippet !== title ? querySnippet : '')
                  || (tone === 'background' || session.has_running_background_agents ? 'Background task running…' : (origin !== 'Chat' ? origin : 'Working…'))
              const stepText = liveAction
              const jumpToRow = () => { selectSession(session) }
              return (
                <div
                  key={item.id}
                  role="menuitem"
                  tabIndex={0}
                  onClick={jumpToRow}
                  onKeyDown={event => { if (event.key === 'Enter' || event.key === ' ') { event.preventDefault(); jumpToRow() } }}
                  title={`${title} · ${origin} · ${statusLabel}${waitingTitle}`}
                  className={`group flex w-full cursor-pointer items-start gap-2 rounded-lg px-2 py-2 text-left text-sm transition-colors ${stuckReason ? 'bg-[hsl(var(--destructive)/0.06)] hover:bg-[hsl(var(--destructive)/0.12)]' : 'hover:bg-muted'}`}
                >
                  <span className="relative mt-0.5 flex h-4 w-4 shrink-0 items-center justify-center">
                    {tone === 'paused' ? <Pause className="h-3.5 w-3.5 text-muted-foreground" />
                      : isWorkflowSession(session)
                        ? <WorkflowIcon icon={workflowPreset?.icon} label={title} />
                        : cliProvider
                          ? <CodingCliIcon provider={cliProvider} />
                          : crewSession
                            ? <EntityIdentityIcon icon={tab?.metadata?.agentProfileProjectIcon} label={tab?.metadata?.agentProfileIdentityName || title} />
                            : <Clock className="h-3.5 w-3.5 text-muted-foreground" />}
                    {(stuckReason || tone === 'needs-input') && (
                      <span
                        aria-label={stuckReason ? 'Stuck' : 'Waiting'}
                        className={`absolute -bottom-0.5 -right-0.5 h-2 w-2 rounded-full border border-popover ${stuckReason ? 'bg-destructive' : 'bg-[hsl(var(--warning))]'}`}
                      />
                    )}
                  </span>
                  <div className="flex min-w-0 flex-1 flex-col gap-0.5">
                    <div className="flex min-w-0 items-center gap-2">
                      <span className="min-w-0 flex-1 truncate text-[13px] font-medium text-foreground">
                        {title}
                        {projectLabel && projectLabel !== title && <span className="ml-1.5 text-[11.5px] font-normal text-muted-foreground">{projectLabel}</span>}
                      </span>
                      {gitLabel && <span className="hidden max-w-[140px] shrink-0 truncate font-mono text-[10.5px] text-muted-foreground sm:inline" title={gitLabel}>{gitLabel}</span>}
                      <span className="flex shrink-0 items-center gap-2 text-[11px] tabular-nums text-muted-foreground">
                        {(elapsed || turnsLabel) && <span>{[elapsed, turnsLabel].filter(Boolean).join(' · ')}</span>}
                        {burn && <span title={burn.title} className={burn.isCost ? 'font-medium text-foreground' : 'text-muted-foreground'}>{burn.label}</span>}
                      </span>
                    </div>
                    <div className="flex min-w-0 items-center gap-1.5">
                      {stuckReason && <span className="shrink-0 rounded-full bg-[hsl(var(--destructive)/0.14)] px-1.5 py-px text-[10px] font-semibold text-destructive">{stuckReason}</span>}
                      <span className={`min-w-0 flex-1 truncate text-[11px] leading-tight ${tone === 'needs-input' ? 'text-[hsl(var(--warning))]' : 'text-muted-foreground'}`}>{stepText}</span>
                      {type !== 'Chat' && <ActivityTypeIcon type={type} platform={type === 'Bot' ? botPlatformLabel(session.bot_platform, session.session_id) : undefined} />}
                      {(tone === 'needs-input' || canStop) && (
                        <span className="flex shrink-0 items-center gap-1">
                          {tone === 'needs-input' && (
                            <button
                              type="button"
                              onClick={event => { event.stopPropagation(); jumpToRow() }}
                              className="rounded-md border border-[hsl(var(--warning)/0.5)] bg-[hsl(var(--warning)/0.12)] px-1.5 py-0.5 text-[10.5px] font-medium text-[hsl(var(--warning))]"
                            >
                              Review →
                            </button>
                          )}
                          {canStop && (isConfirming ? (
                            <button
                              type="button"
                              disabled={isStopping}
                              onClick={event => { event.stopPropagation(); void stopSessionTurn(item, title) }}
                              className="rounded-md border border-destructive bg-destructive px-1.5 py-0.5 text-[10.5px] font-medium text-destructive-foreground disabled:opacity-50"
                            >
                              {isStopping ? 'Stopping…' : 'Confirm stop'}
                            </button>
                          ) : (
                            <button
                              type="button"
                              onClick={event => { event.stopPropagation(); setConfirmingStopId(item.id) }}
                              className="rounded-md px-1.5 py-0.5 text-[10.5px] font-medium text-muted-foreground/75 transition-colors hover:bg-[hsl(var(--destructive)/0.12)] hover:text-destructive"
                            >
                              Stop
                            </button>
                          ))}
                        </span>
                      )}
                    </div>
                  </div>
                </div>
              )
            })}
            {count > 0 && !displayedActivity.length && <p className="px-2 py-4 text-xs text-muted-foreground">No active agents match this filter.</p>}
            {stateFilter === 'all' && recentlyFinishedItems.length > 0 && (
              <div className="mt-1 border-t border-border pt-1.5">
                <div className="px-2 pb-1 text-[10px] font-semibold uppercase tracking-wide text-muted-foreground">
                  Recently finished · {recentlyFinishedItems.length}
                </div>
                {recentlyFinishedItems.map(item => {
                  const session = item.session
                  const tab = Object.values(chatTabs).find(t => t.sessionId === session.session_id)
                  const workflowPreset = isWorkflowSession(session)
                    ? workflowPresetForActivity(workflowPresets, session, tab)
                    : undefined
                  const origin = sessionOriginLabel(session)
                  const title = titleWithoutOrigin(displaySessionTitle(session, tab, undefined, workflowPreset?.label || null), origin)
                  const crewSession = isWorkProductSession(session)
                  const projectLabel = crewSession ? crewProjectLabel(tab) : ''
                  const cliProvider = tab?.metadata?.agentProfileEngine || tab?.metadata?.agentProfileChatProvider || session.runtime?.provider || ''
                  const kind = finishedStatusKind(session)
                  const burn = formatBurn(session.cost_usd, session.total_tokens)
                  const jumpToFinished = () => { selectSession(session) }
                  return (
                    <button
                      key={item.id}
                      type="button"
                      role="menuitem"
                      onClick={jumpToFinished}
                      title={`${title} · ${kind} ${timeAgo(item.doneAt)}`}
                      className="flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-xs transition-colors hover:bg-muted"
                    >
                      <span className="shrink-0">
                        {kind === 'failed'
                          ? <XCircle className="h-3.5 w-3.5 text-destructive" aria-label="Failed" />
                          : kind === 'stopped'
                            ? <Square className="h-3 w-3 text-muted-foreground" aria-label="Stopped" />
                            : <CheckCircle2 className="h-3.5 w-3.5 text-[hsl(var(--success))]" aria-label="Completed" />}
                      </span>
                      {cliProvider && <CodingCliIcon provider={cliProvider} />}
                      <span className="min-w-0 flex-1 truncate font-medium text-foreground/85">
                        {title}
                        {projectLabel && projectLabel !== title && <span className="ml-1.5 font-normal text-muted-foreground">{projectLabel}</span>}
                      </span>
                      <span className="flex shrink-0 items-center gap-2 text-[11px] tabular-nums text-muted-foreground">
                        <span>{timeAgo(item.doneAt)}</span>
                        {burn && <span title={burn.title}>{burn.label}</span>}
                      </span>
                    </button>
                  )
                })}
              </div>
            )}
          </div>
          <button
            type="button"
            onClick={showQuickSwitcher}
            className="w-full border-t border-border px-2 pb-1 pt-1.5 text-left text-[11px] text-muted-foreground transition-colors hover:text-foreground"
          >
            Show all in ⌘K →
          </button>
        </div>,
        slot,
  )
}
