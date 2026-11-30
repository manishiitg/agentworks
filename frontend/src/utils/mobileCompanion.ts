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
import { currentNextStepsEvent, nextStepsOf, type NextSteps } from './nextSteps'
import { runtimeNeedsUserInput, sessionRuntimeStatus } from './runtimeActivity'

export type MobileCompanionTab = 'needs' | 'active' | 'chat' | 'changes'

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

export type UnifiedNeedKind = 'approval' | 'plan' | 'question' | 'waiting' | 'choice' | 'team'

export type UnifiedNeedItem =
  | {
      id: string
      kind: 'approval' | 'plan' | 'question'
      tabId: string
      sessionId: string
      agentName: string
      projectName: string
      cli?: string
      prompt: CodingAgentQuestionPrompt
      stepStat: StepUsageBadge | null
    }
  | {
      id: string
      kind: 'waiting'
      tabId?: string
      sessionId: string
      agentName: string
      projectName: string
      cli?: string
      waitingMessage: string
      session: ActiveSessionInfo
      stepStat: StepUsageBadge | null
    }
  | {
      id: string
      kind: 'choice'
      tabId: string
      sessionId: string
      eventId: string
      agentName: string
      projectName: string
      cli?: string
      steps: NextSteps
      stepStat: StepUsageBadge | null
    }
  | {
      id: string
      kind: 'team'
      need: TeamNeed
      teamTarget: TeamTarget
      teamName: string
      agentName: string
      projectName: string
      stepStat: StepUsageBadge | null
    }

const VALID_TABS: ReadonlySet<string> = new Set(['needs', 'active', 'chat', 'changes'])

export function mobileCompanionTabFromSearch(search: string): MobileCompanionTab | null {
  if (!search) return null
  const params = new URLSearchParams(search.startsWith('?') ? search.slice(1) : search)
  const raw = (params.get('mobile_tab') || '').trim().toLowerCase()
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
  closedQuestionIds?: ReadonlySet<string>
  dismissedChoiceIds?: ReadonlySet<string>
  defaultProjectName?: string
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
}

/**
 * Merges every actionable pause waiting on the user into one deduplicated, priority-ordered list:
 * 1. Pending coding-agent command/plan approvals and clarifications from open tabs
 * 2. Active sessions waiting for user input whose prompt isn't in an open tab yet
 * 3. Completed replies ending with a `next` choice card
 * 4. Team Needs-you cards addressed to this user (`for_me`)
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
    const projectName = input.defaultProjectName || 'Project'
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
          projectName,
          cli,
          prompt: pending,
          stepStat,
        })
        continue
      }
    }

    // 3. Pending Next-steps choice card from the latest completed reply (only when not currently streaming).
    if (!tab.isStreaming && events.length > 0) {
      const nextEvent = currentNextStepsEvent(events)
      const steps = nextStepsOf(nextEvent)
      if (nextEvent && steps && !input.dismissedChoiceIds?.has(nextEvent.id)) {
        items.push({
          id: `choice:${tab.sessionId}:${nextEvent.id}`,
          kind: 'choice',
          tabId: tab.tabId,
          sessionId: tab.sessionId,
          eventId: nextEvent.id,
          agentName,
          projectName,
          cli,
          steps,
          stepStat,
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
    items.push({
      id: `waiting:${session.session_id}`,
      kind: 'waiting',
      tabId: tab?.tabId,
      sessionId: session.session_id,
      agentName: tab?.name?.trim() || session.title?.trim() || 'Agent',
      projectName: session.preset_name?.trim() || input.defaultProjectName || 'Project',
      cli: tabCliLabel(tab, session),
      waitingMessage: session.waiting_message?.trim() || 'Waiting for your response in chat.',
      session,
      stepStat: extractLastStepStats(events, session),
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
      projectName: entry.teamName || input.defaultProjectName || 'Team',
      stepStat: null,
    })
  }

  return items.sort((a, b) => KIND_PRIORITY[a.kind] - KIND_PRIORITY[b.kind])
}
