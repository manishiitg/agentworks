import type { ActiveSessionInfo, PollingEvent } from '../services/api-types'
import type { ChatTab } from '../stores/useChatStore'
import type { TeamNeed } from '../products/work/TeamActivity'
import type { TeamTarget } from '../products/work/teamApi'
import {
  codingAgentQuestionCards,
  questionsOfThisTurn,
  withClosedQuestions,
  type CodingAgentQuestionPrompt,
} from './codingAgentQuestions'
import { canFallbackParseNextSteps, currentNextStepsEvent, nextStepsOf, stripNextSteps, type NextSteps } from './nextSteps'
import { attachmentDisplayName, getDisplaySafeUserMessageContent, getUserMessageAttachmentPaths } from './chatMessageContent'
import { isProductProjectSession, isVisibleActivitySession } from './activitySessions'
import { finishedAtMs, finishedStatusKind } from './processMonitorFormat'
import { runtimeNeedsUserInput, sessionRuntimeStatus } from './runtimeActivity'
import { isInternalChildSession } from './workflowSessionKinds'

/** The phone has one home, the Inbox ('needs': what waits on you, what is running, then every chat), and the open chat. */
export type MobileCompanionTab = 'needs' | 'chat'
export type MobileProjectScope = 'all' | 'current'

export const MOBILE_RECENTLY_FINISHED_WINDOW_MS = 24 * 60 * 60_000
export const MOBILE_RECENTLY_FINISHED_INITIAL_LIMIT = 5
export const MOBILE_RECENT_AGENTS_WINDOW_MS = 3 * 60 * 60_000
export const MOBILE_RECENT_AGENTS_INITIAL_LIMIT = 8

export interface StepUsageBadge {
  /** Full text shown on Need cards and approval headers, e.g. "Last step: 6 turns · $0.14". */
  label: string
  /** Compact text for rows and switcher items, e.g. "6 turns · $0.14". */
  shortLabel: string
  /** Highlighted in amber when the previous step was expensive or long. */
  heavy: boolean
  turns?: number
  costUsd?: number
  estimated?: boolean
}

export type UnifiedNeedKind = 'approval' | 'plan' | 'question' | 'waiting' | 'choice' | 'team' | 'unread'

export interface TurnContextPreview {
  /** Cleaned user message that initiated this turn (omitted when unavailable). */
  userMessage?: string
  /** Formatted assistant reply text for this turn (with raw ```next fences stripped). */
  assistantMessage?: string
}

export type UnifiedNeedItem =
  | {
      id: string
      kind: 'approval' | 'plan' | 'question'
      tabId: string
      sessionId: string
      agentName: string
      projectId?: string
      projectName: string
      cli?: string
      prompt: CodingAgentQuestionPrompt
      stepStat: StepUsageBadge | null
      turnContext: TurnContextPreview
      session?: ActiveSessionInfo
    }
  | {
      id: string
      kind: 'waiting'
      tabId?: string
      sessionId: string
      agentName: string
      projectId?: string
      projectName: string
      cli?: string
      waitingMessage: string
      session: ActiveSessionInfo
      stepStat: StepUsageBadge | null
      turnContext: TurnContextPreview
    }
  | {
      id: string
      kind: 'choice'
      tabId: string
      sessionId: string
      eventId: string
      agentName: string
      projectId?: string
      projectName: string
      cli?: string
      steps: NextSteps
      stepStat: StepUsageBadge | null
      turnContext: TurnContextPreview
      session?: ActiveSessionInfo
    }
  | {
      id: string
      kind: 'team'
      need: TeamNeed
      teamTarget: TeamTarget
      teamName: string
      agentName: string
      projectId?: string
      projectName: string
      stepStat: StepUsageBadge | null
    }
  | {
      id: string
      kind: 'unread'
      tabId?: string
      sessionId: string
      agentName: string
      projectId?: string
      projectName: string
      cli?: string
      outcome: 'completed' | 'failed' | 'stopped'
      finishedAtMs: number
      summary: string
      stepStat: StepUsageBadge | null
      turnContext: TurnContextPreview
      session?: ActiveSessionInfo
    }

export interface RecentlyFinishedItem {
  id: string
  sessionId: string
  tabId?: string
  projectId?: string
  projectName: string
  agentName: string
  cli?: string
  outcome: 'completed' | 'failed' | 'stopped'
  finishedAtMs: number
  summary: string
  stepStat: StepUsageBadge | null
  turnContext: TurnContextPreview
  unread: boolean
  session?: ActiveSessionInfo
}

export function matchesMobileScope(
  itemProjectId: string | undefined | null,
  scope: MobileProjectScope,
  currentProjectId?: string | null,
): boolean {
  if (scope === 'all' || !currentProjectId) return true
  return itemProjectId === currentProjectId
}

export function formatRelativeTimeShort(timestampMs: number, now = Date.now()): string {
  if (!Number.isFinite(timestampMs) || timestampMs <= 0) return ''
  const diffSec = Math.max(0, Math.floor((now - timestampMs) / 1000))
  if (diffSec < 45) return 'just now'
  const mins = Math.floor(diffSec / 60)
  if (mins < 60) return `${mins}m ago`
  const hours = Math.floor(mins / 60)
  if (hours < 24) return `${hours}h ago`
  const days = Math.floor(hours / 24)
  return `${days}d ago`
}

const VALID_TABS: ReadonlySet<string> = new Set(['needs', 'chat'])

export function mobileCompanionTabFromSearch(search: string): MobileCompanionTab | null {
  if (!search) return null
  const params = new URLSearchParams(search.startsWith('?') ? search.slice(1) : search)
  const raw = (params.get('mobile_tab') || '').trim().toLowerCase()
  if (raw === 'active' || raw === 'chats') return 'needs'
  if (raw === 'changes') return 'chat'
  return VALID_TABS.has(raw) ? (raw as MobileCompanionTab) : null
}

export function isMacRelayedSessionId(sessionId?: string | null): boolean {
  return typeof sessionId === 'string' && sessionId.startsWith('paired-mac-')
}

export function formatCostUsd(costUsd: number, estimated = false): string {
  const prefix = estimated ? '~$' : '$'
  if (costUsd >= 10) return `${prefix}${costUsd.toFixed(1)}`
  if (costUsd >= 0.01 || costUsd === 0) return `${prefix}${costUsd.toFixed(2)}`
  return `${prefix}${costUsd.toFixed(3)}`
}

export function formatStepUsage(turns?: number, costUsd?: number, estimated = false): StepUsageBadge | null {
  const validTurns = typeof turns === 'number' && Number.isFinite(turns) && turns > 0 ? Math.round(turns) : undefined
  const validCost = typeof costUsd === 'number' && Number.isFinite(costUsd) && costUsd > 0 ? costUsd : undefined
  if (validTurns === undefined && validCost === undefined) return null

  const parts: string[] = []
  if (validTurns !== undefined) parts.push(`${validTurns} ${validTurns === 1 ? 'turn' : 'turns'}`)
  if (validCost !== undefined) parts.push(formatCostUsd(validCost, estimated))
  const shortLabel = parts.join(' · ')
  const heavy = (validCost !== undefined && validCost >= 1.0) || (validTurns !== undefined && validTurns >= 20)

  return {
    label: `Last step: ${shortLabel}`,
    shortLabel,
    heavy,
    turns: validTurns,
    costUsd: validCost,
    estimated,
  }
}

const asRecord = (value: unknown): Record<string, unknown> | undefined =>
  value && typeof value === 'object' && !Array.isArray(value) ? (value as Record<string, unknown>) : undefined

const finitePositive = (value: unknown): number | undefined =>
  typeof value === 'number' && Number.isFinite(value) && value > 0 ? value : undefined

/** Extracts a rough turns + cost reference for the previous/active step from transcript events and session metadata. */
export function extractLastStepStats(
  events?: PollingEvent[],
  session?: Pick<ActiveSessionInfo, 'turn_count' | 'cost_usd'> | null,
): StepUsageBadge | null {
  let turns: number | undefined
  let costUsd: number | undefined
  let estimated = false

  if (events && events.length > 0) {
    let seenUserMessage = false
    for (let i = events.length - 1; i >= 0; i--) {
      const event = events[i]
      if (event.type === 'user_message') {
        if (turns !== undefined || costUsd !== undefined) break
        if (seenUserMessage) break
        seenUserMessage = true
        continue
      }

      if (
        event.type !== 'token_usage' &&
        event.type !== 'step_token_usage' &&
        event.type !== 'status_line' &&
        event.type !== 'unified_completion'
      ) {
        continue
      }

      const outer = asRecord(event.data)
      const data = asRecord(outer?.data) ?? outer
      if (!data) continue
      const gen = asRecord(data.generation_info)
      const additional = asRecord(gen?.Additional) ?? asRecord(gen?.additional)

      if (turns === undefined) {
        turns =
          finitePositive(data.llm_call_count) ??
          finitePositive(data.turn_count) ??
          finitePositive(data.turns) ??
          finitePositive(gen?.llm_call_count)
      }
      if (costUsd === undefined) {
        costUsd =
          finitePositive(data.total_cost_usd) ??
          finitePositive(data.cost_usd) ??
          finitePositive(gen?.total_cost_usd) ??
          finitePositive(gen?.cost_usd)
      }
      if (
        data.token_usage_estimated === true ||
        data.usage_estimated === true ||
        gen?.token_usage_estimated === true ||
        additional?.token_usage_estimated === true
      ) {
        estimated = true
      }

      if (turns !== undefined && costUsd !== undefined) break
    }
  }

  if (turns === undefined) turns = finitePositive(session?.turn_count)
  if (costUsd === undefined) costUsd = finitePositive(session?.cost_usd)

  return formatStepUsage(turns, costUsd, estimated)
}

export interface TeamNeedSource {
  need: TeamNeed
  teamTarget: TeamTarget
  teamName: string
}

export interface CollectUnifiedNeedsInput {
  chatTabs: Record<string, ChatTab>
  tabEvents: Record<string, PollingEvent[]>
  activeSessions: ActiveSessionInfo[]
  teamNeeds: TeamNeedSource[]
  /** Unread finished turns to promote into Needs you below blocking/choice/team items (#5755). */
  unreadFinished?: RecentlyFinishedItem[]
  closedQuestionIds?: ReadonlySet<string>
  dismissedChoiceIds?: ReadonlySet<string>
  currentProjectId?: string
  defaultProjectName?: string
  projectNamesById?: ReadonlyMap<string, string>
}

export function mobileTabProjectId(tab?: Pick<ChatTab, 'metadata'> | null): string | undefined {
  const explicit = tab?.metadata?.agentProfileProjectId?.trim()
  if (explicit) return explicit
  const key = tab?.metadata?.agentProfileConversationKey?.trim()
  if (!key) return undefined
  return key.split(':')[0]?.trim() || undefined
}

export function mobileSessionProjectId(
  session?: Pick<ActiveSessionInfo, 'session_id' | 'preset_query_id' | 'crew_project_id'> | null,
  tab?: Pick<ChatTab, 'metadata'> | null,
): string | undefined {
  if (session?.crew_project_id?.trim()) return session.crew_project_id.trim()
  const fromTab = mobileTabProjectId(tab)
  if (fromTab) return fromTab
  const preset = session?.preset_query_id?.trim()
  if (preset) return preset
  if (session?.session_id?.startsWith('work:project:')) {
    return session.session_id.slice('work:project:'.length).split(':')[0]?.trim() || undefined
  }
  return undefined
}

function isWorkLikeSession(session: Pick<ActiveSessionInfo, 'session_id' | 'workspace_path' | 'crew_project_id'>): boolean {
  if (session.crew_project_id) return true
  if (session.session_id.startsWith('work:project:')) return true
  const workspace = (session.workspace_path || '').trim().replace(/\\/g, '/').replace(/^\/+|\/+$/g, '')
  return /^Crew\/[^/]+(?:\/|$)/i.test(workspace)
}

function resolveProjectName(
  projectId: string | undefined,
  session: ActiveSessionInfo | undefined,
  projectNamesById: ReadonlyMap<string, string> | undefined,
  currentProjectId: string | undefined,
  defaultProjectName: string | undefined,
): string {
  const preset = session?.preset_name?.trim()
  if (preset) return preset
  if (projectId) {
    const mapped = projectNamesById?.get(projectId)?.trim()
    if (mapped) return mapped
    if (projectId === currentProjectId && defaultProjectName?.trim()) return defaultProjectName.trim()
  }
  return defaultProjectName?.trim() || 'Project'
}

function isExcludedMobileTab(tab: ChatTab): boolean {
  return Boolean(
    tab.metadata?.isViewOnly ||
      tab.metadata?.isScheduledRun ||
      tab.metadata?.isBotRun ||
      tab.metadata?.isExecutionRun ||
      tab.metadata?.agentProfileTabCanWrite === false ||
      tab.metadata?.agentProfileTabPinned === false,
  )
}

function tabCliLabel(tab?: ChatTab, session?: ActiveSessionInfo): string | undefined {
  const provider = session?.runtime?.provider || ''
  if (/claude/i.test(provider)) return 'Claude'
  if (/codex|openai|gpt/i.test(provider)) return 'Codex'
  if (/gemini|agy/i.test(provider)) return 'Gemini'
  if (tab?.metadata?.agentProfileChatLocation === 'mac' || isMacRelayedSessionId(tab?.sessionId || session?.session_id)) {
    return 'Mac'
  }
  return undefined
}

const KIND_PRIORITY: Record<UnifiedNeedKind, number> = {
  approval: 0,
  plan: 1,
  question: 2,
  waiting: 3,
  choice: 4,
  team: 5,
  unread: 6,
}

function sortUnifiedNeeds(items: UnifiedNeedItem[]): UnifiedNeedItem[] {
  return items.sort((a, b) => {
    const priorityDiff = KIND_PRIORITY[a.kind] - KIND_PRIORITY[b.kind]
    if (priorityDiff !== 0) return priorityDiff
    if (a.kind === 'unread' && b.kind === 'unread') {
      return b.finishedAtMs - a.finishedAtMs
    }
    return 0
  })
}

/**
 * Promotes only unread failed turns ("Couldn't finish") into the Needs-you feed
 * (below blocking prompts, next-action choices, and Team requests, sorted newest
 * first). Normal completed/stopped replies stay in Recent agents (3h) so Needs
 * you holds only actionable/blocking items (#6428).
 */
export function promoteUnreadNeeds(
  baseNeeds: UnifiedNeedItem[],
  recentlyFinished: RecentlyFinishedItem[],
): UnifiedNeedItem[] {
  if (!recentlyFinished.length) return baseNeeds
  const coveredSessions = new Set<string>()
  for (const item of baseNeeds) {
    if (item.kind !== 'team') coveredSessions.add(item.sessionId)
  }

  const promoted: UnifiedNeedItem[] = []
  for (const recent of recentlyFinished) {
    if (!recent.unread || recent.outcome !== 'failed' || !recent.sessionId || coveredSessions.has(recent.sessionId)) continue
    coveredSessions.add(recent.sessionId)
    promoted.push({
      id: `unread:${recent.sessionId}:${recent.finishedAtMs}`,
      kind: 'unread',
      tabId: recent.tabId,
      sessionId: recent.sessionId,
      agentName: recent.agentName,
      projectId: recent.projectId,
      projectName: recent.projectName,
      cli: recent.cli,
      outcome: recent.outcome,
      finishedAtMs: recent.finishedAtMs,
      summary: recent.summary,
      stepStat: recent.stepStat,
      turnContext: recent.turnContext,
      session: recent.session,
    })
  }
  if (promoted.length === 0) return baseNeeds
  return sortUnifiedNeeds([...baseNeeds, ...promoted])
}

/**
 * Merges every actionable pause waiting on the user into one deduplicated, priority-ordered list:
 * 1. Pending coding-agent command/plan approvals and clarifications from open tabs
 * 2. Active sessions waiting for user input whose prompt isn't in an open tab yet
 * 3. Completed replies ending with a `next` choice card
 * 4. Team Needs-you cards addressed to this user (`for_me`)
 * 5. Unread finished agent turns without a blocking prompt or `next` choice card (#5755)
 */
export function collectUnifiedNeeds(input: CollectUnifiedNeedsInput): UnifiedNeedItem[] {
  const items: UnifiedNeedItem[] = []
  const sessionById = new Map<string, ActiveSessionInfo>()
  for (const session of input.activeSessions) {
    if (session.session_id) sessionById.set(session.session_id, session)
  }

  const coveredPromptSessions = new Set<string>()
  const tabBySessionId = new Map<string, ChatTab>()

  for (const tab of Object.values(input.chatTabs)) {
    if (!tab.sessionId) continue
    tabBySessionId.set(tab.sessionId, tab)
    if (
      tab.metadata?.isViewOnly ||
      tab.metadata?.agentProfileTabCanWrite === false ||
      tab.metadata?.agentProfileTabPinned === false
    ) {
      continue
    }

    const events = input.tabEvents[tab.sessionId] || []
    const session = sessionById.get(tab.sessionId)
    const stepStat = extractLastStepStats(events, session)
    const agentName = tab.name?.trim() || session?.title?.trim() || 'Agent'
    const projectId = mobileSessionProjectId(session, tab) || input.currentProjectId
    const projectName = resolveProjectName(projectId, session, input.projectNamesById, input.currentProjectId, input.defaultProjectName)
    const cli = tabCliLabel(tab, session)

    // 1. Pending coding_agent_question prompt when the tab/session is active or waiting.
    const isLive = Boolean(tab.isStreaming) || runtimeNeedsUserInput(session) || sessionRuntimeStatus(session) === 'busy'
    if (isLive && events.length > 0) {
      const turnKeys = questionsOfThisTurn(events, undefined)
      const prompts = [...codingAgentQuestionCards(events).cards.values()].map(prompt =>
        withClosedQuestions(prompt, input.closedQuestionIds),
      )
      const pending = prompts
        .reverse()
        .find(prompt => prompt.state === 'pending' && turnKeys.has(`${prompt.provider}:${prompt.promptId}`))

      if (pending) {
        const kind: 'approval' | 'plan' | 'question' =
          pending.requestKind === 'command_approval'
            ? 'approval'
            : pending.requestKind === 'plan_approval'
              ? 'plan'
              : 'question'
        coveredPromptSessions.add(tab.sessionId)
        items.push({
          id: `prompt:${tab.sessionId}:${pending.provider}:${pending.promptId}`,
          kind,
          tabId: tab.tabId,
          sessionId: tab.sessionId,
          agentName,
          projectId,
          projectName,
          cli,
          prompt: pending,
          stepStat,
          turnContext: extractTurnContext(events, session),
          session,
        })
        continue
      }
    }

    // 3. Pending Next-steps choice card from backend runtime_state.next_card (#7443), with safe fallback to
    // tabEvents only when runtime_state.next_card is absent on older Macs / offline relay caches.
    // Keep showing the card while a silent agent-to-agent turn runs (#7512).
    // A card needs you unless it asks a teammate: the backend sets next_card_waiting (#8216).
    const backendCard = session?.runtime_state?.next_card_waiting === true ? session.runtime_state.next_card : undefined
    if (!tab.isStreaming || session?.runtime_state?.silent_completion === true) {
      let eventId = ''
      let steps: NextSteps | undefined
      let contextEventId: string | undefined
      if (backendCard && backendCard.question && backendCard.options?.length) {
        eventId = backendCard.event_id || tab.sessionId
        steps = {
          summary: backendCard.summary || '',
          question: backendCard.question,
          options: backendCard.options,
        }
        contextEventId = backendCard.event_id
      } else if (events.length > 0 && canFallbackParseNextSteps(tab.sessionId, session?.runtime_state)) {
        const fallbackEvent = currentNextStepsEvent(events)
        const parsed = nextStepsOf(fallbackEvent)
        if (fallbackEvent && parsed && !parsed.for) {
          eventId = fallbackEvent.id
          steps = parsed
          contextEventId = fallbackEvent.id
        }
      }
      if (steps && eventId && !input.dismissedChoiceIds?.has(eventId)) {
        items.push({
          id: `choice:${tab.sessionId}:${eventId}`,
          kind: 'choice',
          tabId: tab.tabId,
          sessionId: tab.sessionId,
          eventId,
          agentName,
          projectId,
          projectName,
          cli,
          steps,
          stepStat,
          turnContext: extractTurnContext(events, session, contextEventId),
          session,
        })
      }
    }
  }

  // 2. Active sessions flagged as waiting_for_user that didn't already yield a prompt card.
  for (const session of input.activeSessions) {
    if (!session.session_id || coveredPromptSessions.has(session.session_id)) continue
    if (!runtimeNeedsUserInput(session)) continue
    const tab = tabBySessionId.get(session.session_id)
    const events = input.tabEvents[session.session_id]
    const projectId = mobileSessionProjectId(session, tab)
    items.push({
      id: `waiting:${session.session_id}`,
      kind: 'waiting',
      tabId: tab?.tabId,
      sessionId: session.session_id,
      agentName: tab?.name?.trim() || session.title?.trim() || 'Agent',
      projectId,
      projectName: resolveProjectName(projectId, session, input.projectNamesById, input.currentProjectId, input.defaultProjectName),
      cli: tabCliLabel(tab, session),
      waitingMessage: session.waiting_message?.trim() || 'Waiting for your response in chat.',
      session,
      stepStat: extractLastStepStats(events, session),
      turnContext: extractTurnContext(events, session),
    })
  }

  // 4. Team Needs-you cards addressed to this person.
  const seenTeamNeeds = new Set<string>()
  for (const entry of input.teamNeeds) {
    if (!entry.need.for_me || seenTeamNeeds.has(entry.need.id)) continue
    seenTeamNeeds.add(entry.need.id)
    items.push({
      id: `team:${entry.need.id}`,
      kind: 'team',
      need: entry.need,
      teamTarget: entry.teamTarget,
      teamName: entry.teamName,
      agentName: entry.need.agent || 'Team agent',
      projectId: entry.teamTarget.project,
      projectName: entry.teamName || input.defaultProjectName || 'Team',
      stepStat: null,
    })
  }

  const sortedBase = sortUnifiedNeeds(items)
  return input.unreadFinished?.length ? promoteUnreadNeeds(sortedBase, input.unreadFinished) : sortedBase
}

const TERMINAL_EVENT_TYPES = new Set([
  'unified_completion',
  'conversation_end',
  'agent_end',
  'conversation_error',
  'agent_error',
])

const ASSISTANT_REPLY_EVENT_TYPES = new Set([
  'unified_completion',
  'llm_generation_end',
  'agent_end',
  'conversation_end',
  'orchestrator_agent_end',
  'assistant_message',
])

function stripSessionEnvelope(raw: string): string {
  const trimmed = raw.trim()
  if (!trimmed) return ''
  const marker = '[USER MESSAGE]'
  const idx = trimmed.indexOf(marker)
  if (trimmed.startsWith('[AGENTWORKS SESSION]') && idx >= 0) {
    return trimmed.slice(idx + marker.length).trim()
  }
  return trimmed
}

function extractUserEventText(event: PollingEvent): string | undefined {
  const outer = asRecord(event.data)
  const payload = asRecord(outer?.data) ?? outer
  if (!payload) return undefined
  const metadata = asRecord(payload.metadata)
  const displayContent = typeof metadata?.display_content === 'string' ? metadata.display_content.trim() : ''
  const rawContent = typeof payload.content === 'string' ? payload.content : ''
  const cleaned = getDisplaySafeUserMessageContent(stripSessionEnvelope(displayContent || rawContent)).trim()
  if (cleaned) return cleaned

  const rawAttachments = Array.isArray(metadata?.attachments) ? metadata.attachments : []
  const metaPaths = rawAttachments
    .map(item =>
      typeof item === 'string'
        ? item
        : typeof asRecord(item)?.path === 'string'
          ? (asRecord(item)!.path as string)
          : '',
    )
    .filter(p => p.trim() !== '')
  const paths = metaPaths.length > 0 ? metaPaths : getUserMessageAttachmentPaths(rawContent)
  if (paths.length === 1) return attachmentDisplayName(paths[0]) || 'Attachment'
  if (paths.length > 1) return `${paths.length} attachments`
  return undefined
}

/** True when a raw snippet has no readable text (e.g. a lone closing ``` fence or divider from session.last_line). */
function isEmptyMarkdownSnippet(text: string): boolean {
  const trimmed = text.trim()
  if (!trimmed) return true
  if (/^(?:`{3,}|~{3,})[^\n]*$/.test(trimmed)) return true
  if (/^[-*_]{3,}$/.test(trimmed)) return true
  return false
}

/**
 * Extracts the turn's user prompt and formatted AI response leading up to a Needs-you pause or
 * choice card, stripping raw ```next blocks and falling back to session metadata when no open
 * transcript is mounted yet (#5548).
 */
export function extractTurnContext(
  events?: PollingEvent[],
  session?: Pick<ActiveSessionInfo, 'query' | 'last_line'> | null,
  anchorEventId?: string,
): TurnContextPreview {
  let userMessage: string | undefined
  let assistantMessage: string | undefined

  if (events && events.length > 0) {
    let startIdx = events.length - 1
    if (anchorEventId) {
      for (let i = events.length - 1; i >= 0; i--) {
        if (events[i].id === anchorEventId) {
          startIdx = i
          break
        }
      }
    }

    for (let i = startIdx; i >= 0; i--) {
      const ev = events[i]
      if (ev.type === 'user_message') {
        const text = extractUserEventText(ev)
        if (text) {
          userMessage = text
          break
        }
        continue
      }
      if (!assistantMessage && ev.type && ASSISTANT_REPLY_EVENT_TYPES.has(ev.type)) {
        const raw = extractEventText(ev.data)
        const cleaned = stripNextSteps(raw).trim()
        if (!isEmptyMarkdownSnippet(cleaned)) assistantMessage = cleaned
      }
    }
  }

  if (!userMessage && session?.query?.trim()) {
    const cleaned = getDisplaySafeUserMessageContent(stripSessionEnvelope(session.query)).trim()
    if (cleaned) userMessage = cleaned
  }
  if (!assistantMessage && session?.last_line?.trim()) {
    const cleaned = stripNextSteps(session.last_line).trim()
    if (!isEmptyMarkdownSnippet(cleaned)) assistantMessage = cleaned
  }

  return {
    ...(userMessage ? { userMessage } : {}),
    ...(assistantMessage ? { assistantMessage } : {}),
  }
}

function extractEventText(value: unknown, depth = 0): string {
  if (depth > 3) return ''
  if (Array.isArray(value)) {
    const parts = value
      .map(item => (typeof item === 'string' ? item : extractEventText(item, depth + 1)))
      .map(part => part.trim())
      .filter(Boolean)
    return parts.join('\n')
  }
  const rec = asRecord(value)
  if (!rec) return ''
  for (const key of ['final_result', 'content', 'display_content', 'error', 'message', 'text']) {
    const raw = rec[key]
    if (typeof raw === 'string' && raw.trim()) return raw
    if (Array.isArray(raw)) {
      const joined = extractEventText(raw, depth + 1)
      if (joined) return joined
    }
  }
  for (const key of ['data', 'result', 'response']) {
    const nested = extractEventText(rec[key], depth + 1)
    if (nested) return nested
  }
  return ''
}

function cleanOneLineSummary(raw: string): string {
  // Strip fenced ```next ... ``` blocks and markdown formatting noise to keep a crisp 1-line preview.
  const withoutNext = raw.replace(/```next[\s\S]*?(?:```|$)/gi, '').trim()
  if (!withoutNext) return ''
  const firstLine =
    withoutNext
      .split(/\r?\n/)
      .map(line => line.replace(/^#+\s*/, '').replace(/^[-*]\s+/, '').trim())
      .find(line => !isEmptyMarkdownSnippet(line)) || ''
  if (!firstLine) return ''
  if (firstLine.length <= 140) return firstLine
  return `${firstLine.slice(0, 139).trimEnd()}…`
}

export function extractLatestAssistantSummary(
  events?: PollingEvent[],
  session?: Pick<ActiveSessionInfo, 'last_line'> | null,
  outcome: 'completed' | 'failed' | 'stopped' = 'completed',
): string {
  if (events && events.length > 0) {
    for (let i = events.length - 1; i >= 0; i--) {
      const event = events[i]
      if (event.type === 'user_message') break
      if (!event.type || (!ASSISTANT_REPLY_EVENT_TYPES.has(event.type) && !TERMINAL_EVENT_TYPES.has(event.type))) {
        continue
      }
      const summary = cleanOneLineSummary(extractEventText(event.data))
      if (summary) return summary
    }
  }
  const fromSession = cleanOneLineSummary(session?.last_line || '')
  if (fromSession) return fromSession
  if (outcome === 'failed') return 'Turn stopped with an error.'
  if (outcome === 'stopped') return 'Stopped before finishing.'
  return ''
}

export interface CollectRecentlyFinishedInput {
  chatTabs: Record<string, ChatTab>
  tabEvents: Record<string, PollingEvent[]>
  activeSessions: ActiveSessionInfo[]
  excludeSessionIds?: ReadonlySet<string>
  seenFinishedAt?: Readonly<Record<string, number>>
  scope: MobileProjectScope
  currentProjectId?: string
  defaultProjectName?: string
  projectNamesById?: ReadonlyMap<string, string>
  now?: number
  windowMs?: number
}

const GENERIC_AGENT_NAMES = new Set(['', 'agent', 'mac agent', 'chat', 'new chat'])

/**
 * Stable per-project chat-agent key used to collapse multiple finished sessions
 * from the same agent (e.g. after New chat, scheduled runs, or relayed conversation
 * rotation) so Recently finished only keeps the latest chat per agent (#5575).
 */
function recentlyFinishedAgentKey(opts: {
  projectId?: string
  projectName?: string
  agentName?: string
  tab?: ChatTab
  sessionId: string
}): string {
  const normalizedName = (opts.agentName || '').trim().toLowerCase()
  if (!GENERIC_AGENT_NAMES.has(normalizedName)) {
    const projectKey = (opts.projectId || opts.projectName || '').trim().toLowerCase()
    return `agent:${projectKey}::${normalizedName}`
  }
  const convKey = opts.tab?.metadata?.agentProfileConversationKey?.trim()
  if (convKey) return `conv:${convKey}`
  if (opts.tab?.tabId) return `tab:${opts.tab.tabId}`
  return `session:${opts.sessionId}`
}

/**
 * Collects recently completed, failed, or stopped turns for the mobile Recently finished section.
 * Works across all projects by default (combining backend activeSessionsCache — including relayed
 * Mac turns — with any open non-archived writable tabs), strictly excluding running, waiting,
 * teammate, archived, and internal child sessions, and keeping only the latest finished chat per agent.
 */
export function collectRecentlyFinished(input: CollectRecentlyFinishedInput): RecentlyFinishedItem[] {
  const now = input.now ?? Date.now()
  const windowMs = input.windowMs ?? MOBILE_RECENTLY_FINISHED_WINDOW_MS
  const tabBySessionId = new Map<string, ChatTab>()
  for (const tab of Object.values(input.chatTabs)) {
    if (tab.sessionId) tabBySessionId.set(tab.sessionId, tab)
  }

  // Track agents that already have a live, waiting, or Needs-you session so an older
  // finished session for the same agent does not leak into Recently finished (#5575).
  const excludedAgentKeys = new Set<string>()
  const markExcludedAgent = (opts: {
    projectId?: string
    projectName?: string
    agentName?: string
    tab?: ChatTab
    sessionId: string
  }) => {
    const key = recentlyFinishedAgentKey(opts)
    if (!key.startsWith('session:')) excludedAgentKeys.add(key)
  }

  for (const session of input.activeSessions) {
    const sid = session.session_id
    if (!sid) continue
    if (
      isInternalChildSession({
        parentSessionId: session.parent_session_id,
        sessionKind: session.session_kind,
      })
    ) {
      continue
    }
    const tab = tabBySessionId.get(sid)
    const isExcluded = Boolean(input.excludeSessionIds?.has(sid)) || isVisibleActivitySession(session, now) || Boolean(tab?.isStreaming)
    if (!isExcluded) continue
    const projectId = mobileSessionProjectId(session, tab)
    const projectName = resolveProjectName(projectId, session, input.projectNamesById, input.currentProjectId, input.defaultProjectName)
    markExcludedAgent({
      projectId,
      projectName,
      agentName: tab?.name?.trim() || session.title?.trim(),
      tab,
      sessionId: sid,
    })
  }
  for (const tab of Object.values(input.chatTabs)) {
    const sid = tab.sessionId
    if (!sid || isExcludedMobileTab(tab)) continue
    if (!tab.isStreaming && !input.excludeSessionIds?.has(sid)) continue
    const projectId = mobileTabProjectId(tab) || input.currentProjectId
    const projectName = resolveProjectName(projectId, undefined, input.projectNamesById, input.currentProjectId, input.defaultProjectName)
    markExcludedAgent({
      projectId,
      projectName,
      agentName: tab.name?.trim(),
      tab,
      sessionId: sid,
    })
  }

  const bySession = new Map<string, { item: RecentlyFinishedItem; agentKey: string }>()

  // 1. Backend session cache (covers all projects + Mac relay turns even when tabs aren't mounted).
  for (const session of input.activeSessions) {
    const sid = session.session_id
    if (!sid || input.excludeSessionIds?.has(sid)) continue
    if (
      isInternalChildSession({
        parentSessionId: session.parent_session_id,
        sessionKind: session.session_kind,
      })
    ) {
      continue
    }
    if (isProductProjectSession(session) && !isWorkLikeSession(session)) continue
    if (isVisibleActivitySession(session, now)) continue

    const tab = tabBySessionId.get(sid)
    if (tab && (tab.isStreaming || isExcludedMobileTab(tab))) continue

    const doneAt = finishedAtMs(session)
    if (doneAt <= 0 || now - doneAt > windowMs) continue

    const projectId = mobileSessionProjectId(session, tab)
    if (!matchesMobileScope(projectId, input.scope, input.currentProjectId)) continue

    const projectName = resolveProjectName(projectId, session, input.projectNamesById, input.currentProjectId, input.defaultProjectName)
    const agentName = tab?.name?.trim() || session.title?.trim() || 'Agent'
    const agentKey = recentlyFinishedAgentKey({ projectId, projectName, agentName, tab, sessionId: sid })
    if (excludedAgentKeys.has(agentKey)) continue

    const outcome = finishedStatusKind(session)
    const events = input.tabEvents[sid]
    const seenAt = input.seenFinishedAt?.[sid] || 0
    bySession.set(sid, {
      agentKey,
      item: {
        id: `recent:${sid}`,
        sessionId: sid,
        tabId: tab?.tabId,
        projectId,
        projectName,
        agentName,
        cli: tabCliLabel(tab, session),
        outcome,
        finishedAtMs: doneAt,
        summary: extractLatestAssistantSummary(events, session, outcome),
        stepStat: extractLastStepStats(events, session),
        turnContext: extractTurnContext(events, session),
        unread: doneAt > seenAt,
        session,
      },
    })
  }

  // 2. Open writable non-archived tabs with a recent terminal transcript event (fallback when cache doesn't have it).
  for (const tab of Object.values(input.chatTabs)) {
    const sid = tab.sessionId
    if (!sid || tab.isStreaming || input.excludeSessionIds?.has(sid) || bySession.has(sid)) continue
    if (isExcludedMobileTab(tab)) continue

    const events = input.tabEvents[sid]
    if (!events || events.length === 0) continue

    let terminalEvent: PollingEvent | undefined
    for (let i = events.length - 1; i >= 0; i--) {
      const ev = events[i]
      if (ev.type === 'user_message') break
      if (ev.type && TERMINAL_EVENT_TYPES.has(ev.type)) {
        terminalEvent = ev
        break
      }
    }
    if (!terminalEvent?.timestamp) continue
    const doneAt = Date.parse(terminalEvent.timestamp)
    if (!Number.isFinite(doneAt) || doneAt <= 0 || now - doneAt > windowMs) continue

    const projectId = mobileTabProjectId(tab) || input.currentProjectId
    if (!matchesMobileScope(projectId, input.scope, input.currentProjectId)) continue

    const projectName = resolveProjectName(projectId, undefined, input.projectNamesById, input.currentProjectId, input.defaultProjectName)
    const agentName = tab.name?.trim() || 'Agent'
    const agentKey = recentlyFinishedAgentKey({ projectId, projectName, agentName, tab, sessionId: sid })
    if (excludedAgentKeys.has(agentKey)) continue

    const outcome: 'completed' | 'failed' =
      terminalEvent.type === 'conversation_error' || terminalEvent.type === 'agent_error' ? 'failed' : 'completed'
    const seenAt = input.seenFinishedAt?.[sid] || 0

    bySession.set(sid, {
      agentKey,
      item: {
        id: `recent:${sid}`,
        sessionId: sid,
        tabId: tab.tabId,
        projectId,
        projectName,
        agentName,
        cli: tabCliLabel(tab, undefined),
        outcome,
        finishedAtMs: doneAt,
        summary: extractLatestAssistantSummary(events, undefined, outcome),
        stepStat: extractLastStepStats(events, undefined),
        turnContext: extractTurnContext(events, undefined),
        unread: doneAt > seenAt,
      },
    })
  }

  // Keep only the latest finished chat per chat agent within each project (#5575).
  const byAgent = new Map<string, RecentlyFinishedItem>()
  const sorted = [...bySession.values()].sort(
    (a, b) =>
      b.item.finishedAtMs - a.item.finishedAtMs ||
      Number(Boolean(b.item.tabId)) - Number(Boolean(a.item.tabId)),
  )
  for (const entry of sorted) {
    if (!byAgent.has(entry.agentKey)) {
      byAgent.set(entry.agentKey, entry.item)
    }
  }

  return [...byAgent.values()]
}

export interface RecentAgentProjectRow {
  tabId: string
  name: string
  ownerId?: string
  sidebarHidden?: boolean
  lastMessageAt?: string
  sessionId?: string
  session?: ActiveSessionInfo
}

export interface RecentAgentItem {
  id: string
  key: string
  tabId?: string
  sessionId?: string
  projectId?: string
  projectName: string
  agentName: string
  cli?: string
  outcome?: 'completed' | 'failed' | 'stopped'
  lastActiveMs: number
  summary: string
  userMessage?: string
  stepStat: StepUsageBadge | null
  isCurrent: boolean
  session?: ActiveSessionInfo
}

export interface CollectRecentAgentsInput {
  projectId: string
  projectName: string
  activeTabId: string | null
  activeSessionId: string | null
  chatTabs: Record<string, ChatTab>
  tabEvents: Record<string, PollingEvent[]>
  projectAgents: ReadonlyArray<RecentAgentProjectRow>
  recentlyFinished: ReadonlyArray<RecentlyFinishedItem>
  excludeSessionIds?: ReadonlySet<string>
  excludeTabIds?: ReadonlySet<string>
  now?: number
  windowMs?: number
}

function latestEventTimestampMs(events?: PollingEvent[]): number {
  if (!events || events.length === 0) return 0
  for (let i = events.length - 1; i >= 0; i--) {
    const raw = events[i]?.timestamp
    if (!raw) continue
    const parsed = Date.parse(raw)
    if (Number.isFinite(parsed) && parsed > 0) return parsed
  }
  return 0
}

/**
 * Collects recently active agents (default: last 3 hours) for quick 1-tap access below
 * Needs you / Running now (#6397). Combines already-read recently finished turns with
 * this project's own non-archived agents (via server `lastMessageAt`, live session activity,
 * or hydrated events), excluding anything already shown in Needs you or Running now.
 */
export function collectRecentAgents(input: CollectRecentAgentsInput): RecentAgentItem[] {
  const now = input.now ?? Date.now()
  const windowMs = input.windowMs ?? MOBILE_RECENT_AGENTS_WINDOW_MS
  const excludedSessions = input.excludeSessionIds ?? new Set<string>()
  const excludedTabs = input.excludeTabIds ?? new Set<string>()

  const byKey = new Map<string, RecentAgentItem>()
  const sessionToKey = new Map<string, string>()
  const tabToKey = new Map<string, string>()

  const registerKey = (key: string, item: RecentAgentItem) => {
    byKey.set(key, item)
    if (item.sessionId) sessionToKey.set(item.sessionId, key)
    if (item.tabId) tabToKey.set(item.tabId, key)
  }

  // 1. Already-read recently finished turns within the window.
  for (const item of input.recentlyFinished) {
    if (item.unread) continue
    if (item.sessionId && excludedSessions.has(item.sessionId)) continue
    if (item.tabId && excludedTabs.has(item.tabId)) continue
    if (item.finishedAtMs <= 0 || now - item.finishedAtMs > windowMs) continue
    const key = item.sessionId ? `session:${item.sessionId}` : item.tabId ? `tab:${item.tabId}` : item.id
    registerKey(key, {
      id: `recent-agent:${key}`,
      key,
      tabId: item.tabId,
      sessionId: item.sessionId,
      projectId: item.projectId,
      projectName: item.projectName,
      agentName: item.agentName,
      cli: item.cli,
      outcome: item.outcome,
      lastActiveMs: item.finishedAtMs,
      summary: item.summary,
      userMessage: item.turnContext.userMessage,
      stepStat: item.stepStat,
      isCurrent:
        Boolean(item.tabId && item.tabId === input.activeTabId) ||
        Boolean(item.sessionId && item.sessionId === input.activeSessionId),
      session: item.session,
    })
  }

  // 2. Current project's own non-archived agents with message/turn activity within the window.
  const projectCandidates: Array<{
    tabId: string
    name: string
    lastMessageAt?: string
    sessionId?: string
    session?: ActiveSessionInfo
    tab?: ChatTab
  }> = []

  if (input.projectAgents.length > 0) {
    for (const row of input.projectAgents) {
      if (row.ownerId || row.sidebarHidden) continue
      const tab = input.chatTabs[row.tabId]
      if (tab && isExcludedMobileTab(tab)) continue
      projectCandidates.push({
        tabId: row.tabId,
        name: row.name || tab?.name?.trim() || 'Agent',
        lastMessageAt: row.lastMessageAt,
        sessionId: tab?.sessionId || row.sessionId,
        session: row.session,
        tab,
      })
    }
  } else {
    for (const tab of Object.values(input.chatTabs)) {
      if (!tab.sessionId || isExcludedMobileTab(tab)) continue
      if (mobileTabProjectId(tab) !== input.projectId) continue
      projectCandidates.push({
        tabId: tab.tabId,
        name: tab.name?.trim() || 'Agent',
        sessionId: tab.sessionId,
        tab,
      })
    }
  }

  for (const candidate of projectCandidates) {
    const sid = candidate.sessionId
    if (sid && excludedSessions.has(sid)) continue
    if (excludedTabs.has(candidate.tabId)) continue
    const events = sid ? input.tabEvents[sid] : undefined
    const parsedLastMsg = candidate.lastMessageAt ? Date.parse(candidate.lastMessageAt) : 0
    const parsedSessionAct = candidate.session?.last_activity ? Date.parse(candidate.session.last_activity) : 0
    const lastActiveMs = Math.max(
      Number.isFinite(parsedLastMsg) ? parsedLastMsg : 0,
      Number.isFinite(parsedSessionAct) ? parsedSessionAct : 0,
      latestEventTimestampMs(events),
    )
    if (lastActiveMs <= 0 || now - lastActiveMs > windowMs) continue

    const existingKey = (sid ? sessionToKey.get(sid) : undefined) || tabToKey.get(candidate.tabId)
    const isCurrent =
      candidate.tabId === input.activeTabId || Boolean(sid && sid === input.activeSessionId)

    if (existingKey) {
      const existing = byKey.get(existingKey)!
      if (lastActiveMs > existing.lastActiveMs) existing.lastActiveMs = lastActiveMs
      if (!existing.tabId) existing.tabId = candidate.tabId
      if (isCurrent) existing.isCurrent = true
      continue
    }

    const turnContext = extractTurnContext(events, candidate.session)
    const key = sid ? `session:${sid}` : `tab:${candidate.tabId}`
    registerKey(key, {
      id: `recent-agent:${key}`,
      key,
      tabId: candidate.tabId,
      sessionId: sid,
      projectId: input.projectId,
      projectName: input.projectName,
      agentName: candidate.name,
      cli: tabCliLabel(candidate.tab, candidate.session),
      lastActiveMs,
      summary: extractLatestAssistantSummary(events, candidate.session, 'completed'),
      userMessage: turnContext.userMessage,
      stepStat: extractLastStepStats(events, candidate.session),
      isCurrent,
      session: candidate.session,
    })
  }

  return [...byKey.values()].sort(
    (a, b) => b.lastActiveMs - a.lastActiveMs || Number(b.isCurrent) - Number(a.isCurrent),
  )
}
