import { LocationFilter } from './workspace/LocationFilter'
import React, { useCallback, useEffect, useMemo, useState } from 'react'
import { createPortal } from 'react-dom'
import { AlertCircle, Bot, CalendarClock, CheckCircle2, Clock, Loader2, MessageSquare, Pause, Play, Square, Webhook, XCircle } from 'lucide-react'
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
import { connectedLocations, connectedActivity, hasDesktopConnections, useConnectedWorkPolling, useConnectedWorkStore } from '../stores/useConnectedWorkStore'
import { getRawActiveWorkspaceId } from '../utils/desktopConnection'
import { openConnectedActivity, restoreConnectedActivity } from '../utils/connectedActivityNavigation'
import api, { agentApi } from '../services/api'
import { deriveStuckReason, finishedAtMs, finishedStatusKind, formatBurn, formatElapsed, formatLiveStepLabel, RECENTLY_FINISHED_LIMIT, RECENTLY_FINISHED_WINDOW_MS } from '../utils/processMonitorFormat'
import { useLiveRefetch } from '../hooks/useLiveRefetch'

type ActivityLocation = { locationId: string; locationName?: string; stale?: boolean }
type ActivityMonitorItem = ActivityLocation & (
  | { type: 'session'; id: string; session: ActiveSessionInfo }
  | { type: 'builder-tab'; id: string; tab: ChatTab })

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
export const GlobalActivityMonitor: React.FC<{ slot: HTMLElement | null; onSummary: (summary: OwnActivitySummary) => void; onClose: () => void; wide?: boolean; onToggleWide?: () => void }> = ({ slot, onSummary, onClose, wide = false, onToggleWide }) => {
  const desktop = hasDesktopConnections()
  const activeLocation = getRawActiveWorkspaceId()
  const connections = useConnectedWorkStore(connectedLocations)
  const remoteActivity = useConnectedWorkStore(connectedActivity)
  const [locationFilter, setLocationFilter] = useState('all')
  const [stateFilter, setStateFilter] = useState<'all' | 'attention'>('all')
  const [confirmingStopId, setConfirmingStopId] = useState<string | null>(null)
  const [stoppingId, setStoppingId] = useState<string | null>(null)
  useEffect(() => { if (!slot) setConfirmingStopId(null) }, [slot])
  useEffect(() => { if (locationFilter !== 'all' && !connections.some(connection => connection.id === locationFilter)) setLocationFilter('all') }, [connections, locationFilter])
  const locationName = connections.find(connection => connection.id === activeLocation)?.name || (activeLocation === 'local' ? 'Local' : 'Server')
  useEffect(() => { if (desktop) void restoreConnectedActivity() }, [desktop, activeLocation])
  useConnectedWorkPolling(desktop)
  const activeSessionsCache = useChatStore(state => state.activeSessionsCache)
  const getActiveSessions = useChatStore(state => state.getActiveSessions)
  const chatTabs = useChatStore(state => state.chatTabs)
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

  const currentActivity = desktop ? remoteActivity[activeLocation] : undefined
  const currentLocationStale = Boolean(currentActivity && currentActivity.status !== 'connected')
  const currentSessions = currentLocationStale ? currentActivity!.sessions : activeSessionsCache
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
      id: `${activeLocation}:session:${session.session_id}`,
      locationId: activeLocation, locationName: desktop ? locationName : undefined, stale: currentLocationStale,
      session,
    })),
    ...fallbackBuilderTabs.map(tab => ({
      type: 'builder-tab' as const,
      id: `${activeLocation}:builder-tab:${tab.tabId}`,
      locationId: activeLocation, locationName: desktop ? locationName : undefined, stale: currentLocationStale,
      tab,
    })),
    ...(!desktop ? [] : connections.filter(connection => connection.id !== activeLocation).flatMap(connection =>
      (remoteActivity[connection.id]?.sessions || []).filter(session =>
        !isInternalChildSession({ parentSessionId: session.parent_session_id, sessionKind: session.session_kind }) &&
        (!isProductProjectSession(session) || isWorkProductSession(session)) && isVisibleActivitySession(session))
        .map(session => ({ type: 'session' as const, id: `${connection.id}:session:${session.session_id}`, session,
          locationId: connection.id, locationName: connection.name, stale: remoteActivity[connection.id]?.status !== 'connected',
        })))),
  ].sort((a, b) => {
    const rank = (item: ActivityMonitorItem) => item.stale ? 3 : item.type === 'session' && runtimeNeedsUserInput(item.session) ? 0 : 1
    return rank(a) - rank(b)
  }), [sortedSessions, fallbackBuilderTabs, desktop, connections, remoteActivity, activeLocation, locationName, currentLocationStale])
  const filteredActivity = activityItems.filter(item => locationFilter === 'all' || item.locationId === locationFilter)
  const unavailable = desktop ? connections.filter(connection => remoteActivity[connection.id]?.status && remoteActivity[connection.id].status !== 'connected') : []
  const recentlyFinishedItems = useMemo(() => {
    const activeIds = new Set(activityItems.filter(item => item.type === 'session').map(item => `${item.locationId}:${item.session.session_id}`))
    const now = Date.now()
    const collect = (sessions: ActiveSessionInfo[], locationId: string, locationNameValue?: string, stale?: boolean) =>
      sessions.filter(session => {
        if (stale) return false
        if (activeIds.has(`${locationId}:${session.session_id}`)) return false
        if (isInternalChildSession({ parentSessionId: session.parent_session_id, sessionKind: session.session_kind })) return false
        if (isProductProjectSession(session) && !isWorkProductSession(session)) return false
        if (isVisibleActivitySession(session)) return false
        const doneAt = finishedAtMs(session)
        return doneAt > 0 && now - doneAt <= RECENTLY_FINISHED_WINDOW_MS
      }).map(session => ({
        id: `${locationId}:recent:${session.session_id}`,
        locationId,
        locationName: locationNameValue,
        session,
        doneAt: finishedAtMs(session),
      }))
    const all = [
      ...collect(currentSessions, activeLocation, desktop ? locationName : undefined, currentLocationStale),
      ...(!desktop ? [] : connections.filter(connection => connection.id !== activeLocation).flatMap(connection =>
        collect(remoteActivity[connection.id]?.sessions || [], connection.id, connection.name, remoteActivity[connection.id]?.status !== 'connected'))),
    ]
    return all
      .filter(item => locationFilter === 'all' || item.locationId === locationFilter)
      .sort((a, b) => b.doneAt - a.doneAt)
      .slice(0, RECENTLY_FINISHED_LIMIT)
  }, [activityItems, currentSessions, activeLocation, desktop, locationName, currentLocationStale, connections, remoteActivity, locationFilter])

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

    const remoteBusy = activityItems.filter(item => item.locationId !== activeLocation && !item.stale && item.type === 'session' && ['running', 'background', 'needs-input'].includes(statusTone(item.session))).length
    return (currentLocationStale ? 0 : busySessionIds.size + localBusyTabCount) + remoteBusy
  }, [activeSessions, chatTabs, activityItems, activeLocation, currentLocationStale])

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

  const aggregate = useMemo(() => {
    let needsInput = 0
    let working = 0
    let stuck = 0
    let totalCost = 0
    const now = Date.now()
    for (const item of activityItems) {
      if (item.stale) continue
      if (item.type === 'builder-tab') {
        if (item.tab.isStreaming || item.tab.isSyntheticTurn) working += 1
        continue
      }
      const tone = statusTone(item.session)
      if (typeof item.session.cost_usd === 'number' && Number.isFinite(item.session.cost_usd) && item.session.cost_usd > 0) {
        totalCost += item.session.cost_usd
      }
      if (tone === 'needs-input') needsInput += 1
      else if (tone === 'running' || tone === 'background') {
        working += 1
        if (deriveStuckReason(item.session, tone, now)) stuck += 1
      }
    }
    return { needsInput, working, stuck, totalCount: activityItems.length, totalCost }
  }, [activityItems])

  const hasActiveWork = aggregate.working > 0 || aggregate.needsInput > 0
  useEffect(() => {
    onSummary({ working: aggregate.working, needsInput: aggregate.needsInput, stuck: aggregate.stuck, totalCount: aggregate.totalCount })
  }, [aggregate.working, aggregate.needsInput, aggregate.stuck, aggregate.totalCount, onSummary])

  const stopSessionTurn = useCallback(async (item: Extract<ActivityMonitorItem, { type: 'session' }>, label: string) => {
    setStoppingId(item.id)
    try {
      if (item.locationId === activeLocation) {
        await agentApi.cancelCurrentTurn(item.session.session_id)
        void getActiveSessions(true).catch(() => [])
      } else {
        await api.post(`/api/connections/${encodeURIComponent(item.locationId)}/api/session/cancel-turn`, {}, {
          headers: { 'X-Session-ID': item.session.session_id },
        })
        void useConnectedWorkStore.getState().refreshActivity()
      }
      useChatStore.getState().addToast(`Stopped ${label}`, 'info')
    } catch {
      useChatStore.getState().addToast(`Could not stop ${label}`, 'error')
    } finally {
      setStoppingId(null)
      setConfirmingStopId(null)
    }
  }, [activeLocation, getActiveSessions])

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
  const attentionCount = aggregate.needsInput + aggregate.stuck
  const checkingActivity = desktop && connections.some(connection => !remoteActivity[connection.id])
  const nowMs = Date.now()
  const displayedActivity = stateFilter === 'attention'
    ? filteredActivity.filter(item => {
      if (item.type !== 'session' || item.stale) return false
      const t = statusTone(item.session)
      return t === 'needs-input' || Boolean(deriveStuckReason(item.session, t, nowMs))
    })
    : filteredActivity
  return createPortal(
        <div data-testid="own-activity" className="flex flex-col gap-1">
          <div className="flex items-center justify-between gap-2 px-2 pb-0.5 pt-1">
            <div className="flex min-w-0 items-center gap-2">
              <span className="text-[10px] font-semibold uppercase tracking-wide text-muted-foreground">Active agents · {count}</span>
              {aggregate.totalCost > 0 && <span className="text-[11px] tabular-nums text-muted-foreground">Burn ${aggregate.totalCost.toFixed(2)}</span>}
            </div>
            <div className="flex shrink-0 items-center gap-1.5">
              {desktop && <LocationFilter label="Activity location" value={locationFilter} onChange={setLocationFilter} connections={connections} />}
              {onToggleWide && count >= 4 && (
                <button
                  type="button"
                  onClick={onToggleWide}
                  className="rounded-md border border-border px-2 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground"
                >
                  {wide ? 'Compact' : 'Expand'}
                </button>
              )}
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
          <div className="min-h-0 max-h-96 space-y-0.5 overflow-y-auto pb-1">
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
                    {item.stale ? <AlertCircle className="h-3.5 w-3.5 shrink-0 text-muted-foreground" /> : builderBusy
                      ? <Loader2 className="h-3.5 w-3.5 shrink-0 animate-spin text-info" />
                      : <span className="h-2 w-2 shrink-0 rounded-full bg-[hsl(var(--success))]" />}
                    {isCrewBuilder
                      ? <EntityIdentityIcon icon={item.tab.metadata?.agentProfileProjectIcon} label={builderTitle} />
                      : <WorkflowIcon icon={builderPreset?.icon} label={builderTitle} />}
                    <span className="min-w-0 flex-1 truncate text-foreground">{builderTitle}{item.locationName && <span className="block truncate text-[11px] text-muted-foreground">{item.locationName}</span>}</span>
                    <span className="whitespace-nowrap text-[11px] text-muted-foreground">
                      {timeAgo(item.tab.lastStreamingStartedAt ?? item.tab.lastAccessedAt)}
                    </span>
                  </button>
                )
              }

              const session = item.session
              const tab = item.locationId === activeLocation ? Object.values(chatTabs).find(t => t.sessionId === session.session_id) : undefined
              const workflowPreset = item.locationId === activeLocation && isWorkflowSession(session)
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
              const showRemoteLocation = Boolean(item.locationName) && item.locationId !== activeLocation
              const statusLabel = headerStatusLabel(session)
              const waitingTitle = session.waiting_message ? ` · ${session.waiting_message}` : ''
              const stuckReason = item.stale ? null : deriveStuckReason(session, tone, nowMs)
              const elapsed = formatElapsed(session.runtime_state?.started_at || session.created_at, nowMs)
              const turnsLabel = typeof session.turn_count === 'number' && session.turn_count > 0 ? `${session.turn_count}t` : ''
              const burn = formatBurn(session.cost_usd, session.total_tokens)
              const gitLabel = session.git_branch
                ? `${session.git_branch}${typeof session.touched_files_count === 'number' && session.touched_files_count > 0 ? ` · ${session.touched_files_count}f` : ''}`
                : ''
              const canStop = !item.stale && (tone === 'running' || tone === 'background' || tone === 'needs-input')
              const isConfirming = confirmingStopId === item.id
              const isStopping = stoppingId === item.id
              const querySnippet = (session.query || '').replace(/\s+/g, ' ').trim()
              const liveAction = tone === 'needs-input' && session.waiting_message
                ? session.waiting_message
                : formatLiveStepLabel(session.current_execution_name)
                  || (querySnippet && querySnippet !== title ? querySnippet : '')
                  || (item.stale ? 'Last known activity' : origin !== 'Chat' ? origin : 'Working…')
              const metaPrefix = [
                projectLabel && projectLabel !== title ? projectLabel : '',
                showRemoteLocation ? item.locationName : '',
              ].filter(Boolean).join(' · ')
              const stepText = metaPrefix ? `${metaPrefix} · ${liveAction}` : liveAction
              const jumpToRow = () => {
                if (item.locationId === activeLocation) selectSession(session)
                else { onClose(); void openConnectedActivity(item.locationId, session.session_id, session.crew_project_id) }
              }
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
                  <span className="mt-1 shrink-0">
                    {item.stale ? <AlertCircle className="h-3.5 w-3.5 text-muted-foreground" /> : stuckReason
                      ? <span className="block h-2 w-2 rounded-full bg-destructive" aria-label="Stuck" />
                      : tone === 'needs-input'
                        ? <span className="block h-2 w-2 rounded-full bg-[hsl(var(--warning))]" aria-label="Waiting" />
                        : tone === 'running' || tone === 'background'
                          ? <span className="block h-2 w-2 rounded-full bg-info motion-safe:animate-pulse" aria-label="Running" />
                          : tone === 'paused'
                            ? <Pause className="h-3.5 w-3.5 text-muted-foreground" />
                            : <Clock className="h-3.5 w-3.5 text-muted-foreground" />}
                  </span>
                  <span className="mt-0.5 shrink-0">
                    {isWorkflowSession(session)
                      ? <WorkflowIcon icon={workflowPreset?.icon} label={title} />
                      : cliProvider
                        ? <CodingCliIcon provider={cliProvider} />
                        : crewSession
                          ? <EntityIdentityIcon icon={tab?.metadata?.agentProfileProjectIcon} label={tab?.metadata?.agentProfileIdentityName || title} />
                          : null}
                  </span>
                  <div className="flex min-w-0 flex-1 flex-col gap-0.5">
                    <div className="flex min-w-0 items-center gap-2">
                      <span className="min-w-0 flex-1 truncate text-[13px] font-medium text-foreground">{title}</span>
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
            {!displayedActivity.length && <p className="px-2 py-4 text-xs text-muted-foreground">{checkingActivity ? 'Loading activity…' : 'No active agents match this filter.'}</p>}
            {stateFilter === 'all' && recentlyFinishedItems.length > 0 && (
              <div className="mt-1 border-t border-border pt-1.5">
                <div className="px-2 pb-1 text-[10px] font-semibold uppercase tracking-wide text-muted-foreground">
                  Recently finished · {recentlyFinishedItems.length}
                </div>
                {recentlyFinishedItems.map(item => {
                  const session = item.session
                  const tab = item.locationId === activeLocation ? Object.values(chatTabs).find(t => t.sessionId === session.session_id) : undefined
                  const workflowPreset = item.locationId === activeLocation && isWorkflowSession(session)
                    ? workflowPresetForActivity(workflowPresets, session, tab)
                    : undefined
                  const origin = sessionOriginLabel(session)
                  const title = titleWithoutOrigin(displaySessionTitle(session, tab, undefined, workflowPreset?.label || null), origin)
                  const crewSession = isWorkProductSession(session)
                  const projectLabel = crewSession ? crewProjectLabel(tab) : ''
                  const cliProvider = tab?.metadata?.agentProfileEngine || tab?.metadata?.agentProfileChatProvider || session.runtime?.provider || ''
                  const kind = finishedStatusKind(session)
                  const burn = formatBurn(session.cost_usd, session.total_tokens)
                  const jumpToFinished = () => {
                    if (item.locationId === activeLocation) selectSession(session)
                    else { onClose(); void openConnectedActivity(item.locationId, session.session_id, session.crew_project_id) }
                  }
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
            {unavailable.filter(connection => locationFilter === 'all' || connection.id === locationFilter).map(connection => <button key={connection.id} role="menuitem" className="block w-full rounded-lg border-t border-border px-2 py-2 text-left text-[11px] text-muted-foreground hover:bg-muted" onClick={() => void useConnectedWorkStore.getState().refreshActivity()}>
              {connection.name} · {remoteActivity[connection.id].status === 'sign_in' ? 'Sign in again in Connections' : 'Disconnected · Retry'}
              {remoteActivity[connection.id].updatedAt && <span className="block">Last updated {timeAgo(remoteActivity[connection.id].updatedAt)}</span>}
            </button>)}
          </div>
          <button
            type="button"
            onClick={showQuickSwitcher}
            className="w-full border-t border-border px-2 pb-1 pt-1.5 text-left text-[11px] text-muted-foreground transition-colors hover:text-foreground"
          >
            {desktop ? `Search ${locationName} in ⌘K →` : 'Show all in ⌘K →'}
          </button>
        </div>,
        slot,
  )
}
