import { LoadingIndicator } from './ui/LoadingIndicator'
import { AppearanceSurfaceDecorations } from './appearance/AppearanceDecorations'
import { groupBackgroundShells, endedBackgroundShell, type BackgroundShellGroup } from '../utils/backgroundShellGroups'
import { NativeBackgroundTaskLine, backgroundTaskLine } from './events/NativeBackgroundTaskLine'
import { groupTranscriptMessages, type CompactMessageGroup } from '../utils/compactMessageGroups'
import { BackgroundWakeNotice, isAutomaticContinueNotice } from './chat/BackgroundWakeNotice'
import { AutomationRunPill } from './chat/AutomationRunPill'
import { thinkingSummary } from '../utils/thinkingSummary'
import { useChatDisplayStore } from '../stores/useChatDisplayStore'
import { useChatStore } from '../stores/useChatStore'
import { ReplyFileChanges } from './chat/ReplyFileChanges'
import { MessageLimitTag } from './chat/ContextRing'
import { EditMessageButton, EditResendEditor, MessageEditContext, RewindConfirmEditor, type MessageEditActions } from './chat/EditResendMessage'
import { quoteIntoComposer } from './chat/ReplyQuote'
import {
  MessageContextMenuContext,
  MessageContextMenuPortal,
  copyTextToClipboard,
  markdownToPlainText,
  selectedTextWithin,
  shouldBypassMessageContextMenu,
  type MessageContextMenuEntry,
  type MessageContextMenuRequest,
} from './chat/MessageContextMenu'
import { replyFileChangesByMessage, replyPullRequestsByMessage, replyReviewOutcomeByMessage } from '../utils/replyFileChanges'
import { ReplyReviewOutcome } from './chat/ReplyReviewOutcome'
import { ReplyLinkedPullRequests } from './chat/ReplyLinkedPullRequests'
import { ReplyEmailWatchOffers, ReplySlackReadOffers, ReplySlackWaits, useSessionSlackWaits } from './chat/ReplySlackWaits'
import { ReplyLinkWatchOffers } from './chat/ReplyLinkWatchOffers'
import { SlackDraftCards } from './chat/SlackDraftCards'
import { emailSendTargetsByReply, linkWatchOffersByReply, slackReadTargetsByReply, slackWaitsByReply } from '../utils/slackWaits'
import { TranscriptFind } from './chat/TranscriptFind'
import { ChatTurnRail } from './chat/ChatTurnRail'
import {
  CHAT_TURN_RAIL_MIN_TURNS,
  extractChatTurnRailEntries,
  loadSavedTurnPoints,
  stableUserMessageSavedKey,
  toggleSavedTurnPoint,
  type ChatTurnRailEntry,
  type VisibleIndexRange,
} from '../utils/chatTurnRail'
import { transcriptSearchText } from '../utils/transcriptSearch'
import { CodingAgentQuestionCard } from './CodingAgentQuestionCard'
import { WorkingStatus } from './chat/WorkingStatus'
import { currentTurnActivity, currentTurnPhase, type TurnPhase } from '../utils/turnStart'
import { codingAgentQuestionCards, planChangesText, withClosedQuestions, type CodingAgentQuestionAnswerHandler } from '../utils/codingAgentQuestions'
import { AgentRuntimeActivityIndicator } from './AgentRuntimeActivityIndicator'
import type { ChatRuntimeActivity } from '../utils/chatRuntimeActivity'
import React, { memo, createContext, useContext, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore } from 'react'
import { Virtuoso, type VirtuosoHandle } from 'react-virtuoso'
import { prependedIndex, transcriptReadingState, useTranscriptScroll, type TranscriptReadingState } from './useTranscriptScroll'
import { AlertCircle, ArrowUpRight, Bookmark, Bot, CheckCircle2, ChevronDown, ChevronRight, CircleDashed, FilePlus, FileText, Globe, Hourglass, ListChecks, Mic, Pencil, RotateCcw, Search, Send, Terminal as TerminalIcon, Wrench, XCircle } from 'lucide-react'
import { describeToolStep, isBackgroundWaitTool, summarizeSteps, type StepDescription, type StepKind } from '../utils/describeToolStep'
import { isVoiceMessage } from '../voice/voiceMessages'
import { WorkspaceImage } from './ui/WorkspaceImage'
import { getDisplaySafeUserMessageContent, getUserMessageAttachmentPaths, isImageAttachmentPath, attachmentDisplayName } from '../utils/chatMessageContent'
import { InspectExecutionButton } from './chat/InspectExecutionButton'
import { readInspectionTarget } from '../utils/stepInspection'
import { RunInspectionButton } from './chat/RunInspectionButton'
import { EventDispatcher } from './events/EventDispatcher'
import { isCaptureMode } from '../utils/captureMode'
import { agentApi } from '../services/api'
import { PinnedGoalBar } from './events/PinnedGoalBar'
import { ConversationMarkdownRenderer } from './ui/MarkdownRenderer'
import { ChatFilePathText } from './ui/chatFilePathLinks'
import { ChatElementDisclosureContext, ChatVisualRepairContext, type FixChatVisual } from './ui/ChatElement'
import { failureHints, normalizeProductChatFailure } from '../platform/chat/productChatFailure'
import { TID } from '../testids'
import {
  buildTranscriptItems,
  transcriptServerPosition,
  collapseTurnFailures,
  turnFailureText,
  isCancelledTurnFailure,
  internalTranscriptMessageTitle,
  isExecutionPromptTranscriptMessage,
  isInternalTranscriptMessage,
  parseAutomationRunReceipt,
  pairToolCalls,
  runActivity,
  isInspectableBackgroundActivity,
  shouldCollapseTranscriptUserMessage,
  transcriptUserMessagePreview,
  type PairedToolCall,
  type LiveToolOutput,
  selectTerminalEvents,
  assistantReplyText,
  type TranscriptItem,
} from '../utils/terminalEventTranscript'
import { withToolCallVisibility } from '../utils/toolCallVisibility'
import { SubagentChatPanel } from './events/SubagentChatPanel'
import { formatDurationCompact } from '../utils/duration'
import { formatElapsed, turnDoneWord } from './chat/workingWords'
import { liveUsageSummary, type LiveUsageSummary } from './terminalUsage'
import { ContextMeter } from './chat/ContextMeter'
import { formatToolCallArguments, formatToolCallResult } from '../utils/toolCallFormatting'
import type { PollingEvent, TerminalSnapshot } from '../services/api-types'
import { parseProductInteraction, type ProductInteraction } from '../../shared/session/interactions'
import { ConversationContinuityNotice, isConversationContinuityNotice } from './ConversationContinuityNotice'
import { ChatCompactingContext, DeliveryFailedResend, DeliveryTick } from './events/system/DeliveryTick'
import { QueuedInboxStatus, QueuedMessageControls, QueuedMessageNotice, queuedMessageDelivered } from './chat/QueuedMessageControls'
import { useQueuedMessageControlsStore } from '../stores/useQueuedMessageControlsStore'
import type { PendingQueuedMessage } from '../../shared/session/types'
import { StrandedProvisionalActions, StrandedProvisionalNotice, useStrandedProvisionalRecovery } from './chat/StrandedProvisionalControls'
import { deliveryTickState } from './events/system/deliveryTickState'
import { UsageLimitRecoveryNotice } from './chat/UsageLimitRecoveryNotice'
import { CapacityHandoffNotice } from './chat/CapacityHandoffNotice'
import { QueuedProviderLabel } from './chat/ProviderChangeNotice'
import { askAIDisplayText, hasAskAIMessage } from '../utils/askAIMessage'
import { artifactCommentsMessage } from '../utils/artifactCommentsMessage'
import { ArtifactCommentsCard } from './ArtifactCommentsCard'
import { isChatDeliveryTelemetryEvent, paintedTelemetryTransport, recordChatDeliveryTelemetry } from '../utils/chatDeliveryTelemetry'
import { ShowFullContentButton, chatArtifactRef, useChatArtifactText } from './ChatArtifactExpander'
import { WebSearchToolCallDisplay } from './events/tools/ToolCallSpecialRender/WebSearchToolCallDisplay'
import { isWebSearchToolCall } from '../utils/webSearchToolCall'
import { isAgentMessageSendToolCall, parseAgentMessageSend, sentMessageFallbackName } from '../utils/agentMessageSend'
import { AgentMessageIdentity } from './AgentMessageIdentity'
import { AgentInboxMessage, agentInboxMessage, agentInboxPreview } from './AgentInboxMessage'
import { Avatar } from './ui/Avatar'
import { AgentSetupDraft, parseAgentDraft } from './chat/AgentSetupDraft'
import { NextStepsSlotHost } from './chat/NextStepsCard'
import { formatChatClock } from '../utils/relativeTime'


// Message text sizes multiply --chat-scale (default 1), so a product can offer
// a bigger reading size without coupling the transcript to its zoom control.
type WorkingStep = Extract<TranscriptItem, { kind: 'tools' | 'thinking' }>

type TranscriptRenderItem = TranscriptItem | CompactMessageGroup | BackgroundShellGroup | {
  kind: 'live'
  key: string
  text: string
  status: string
  sessionId?: string
} | {
  // Consecutive thinking and tool batches between two replies, folded into one row (owner 2026-10-27).
  kind: 'working'
  key: string
  events: PollingEvent[]
  steps: WorkingStep[]
}

function samePollingEventList(a: PollingEvent[], b: PollingEvent[]): boolean {
  if (a === b) return true
  if (a.length !== b.length) return false
  for (let i = 0; i < a.length; i++) {
    if (a[i] !== b[i]) return false
  }
  return true
}

function sameTranscriptItem(a: TranscriptItem, b: TranscriptItem): boolean {
  if (a === b) return true
  if (a.kind !== b.kind || a.key !== b.key) return false
  switch (a.kind) {
    case 'event':
      return b.kind === 'event' && a.event === b.event
    case 'tools':
      return b.kind === 'tools' && a.toolCount === b.toolCount && samePollingEventList(a.events, b.events)
    case 'thinking':
      return (
        b.kind === 'thinking' &&
        a.text === b.text &&
        a.assistantUpdate === b.assistantUpdate &&
        samePollingEventList(a.events, b.events)
      )
  }
}

function sameTranscriptRenderItem(a: TranscriptRenderItem, b: TranscriptRenderItem): boolean {
  if (a === b) return true
  if (a.kind !== b.kind || a.key !== b.key) return false
  switch (a.kind) {
    case 'event':
      return b.kind === 'event' && sameTranscriptItem(a, b)
    case 'tools':
      return b.kind === 'tools' && sameTranscriptItem(a, b)
    case 'thinking':
      return b.kind === 'thinking' && sameTranscriptItem(a, b)
    case 'live':
      return b.kind === 'live' && a.text === b.text && a.status === b.status && a.sessionId === b.sessionId
    case 'working':
      return (
        b.kind === 'working' &&
        a.steps.length === b.steps.length &&
        samePollingEventList(a.events, b.events) &&
        a.steps.every((step, idx) => sameTranscriptItem(step, b.steps[idx]))
      )
    case 'message_group':
      return (
        b.kind === 'message_group' &&
        a.category === b.category &&
        a.label === b.label &&
        samePollingEventList(a.events, b.events)
      )
    case 'shell_group':
      return (
        b.kind === 'shell_group' &&
        a.count === b.count &&
        a.rows.length === b.rows.length &&
        samePollingEventList(a.events, b.events) &&
        a.rows.every((row, idx) => sameTranscriptItem(row, b.rows[idx]))
      )
  }
}

/** Structural row sharing: preserve unchanged row object identities across event appends
 * so memoized row components and Virtuoso skip re-rendering historical turns (#8293). */
export function reuseTranscriptRenderItems(
  prev: TranscriptRenderItem[],
  next: TranscriptRenderItem[],
): { items: TranscriptRenderItem[]; reused: number; rebuilt: number } {
  if (prev.length === 0 || next.length === 0) {
    return { items: next, reused: 0, rebuilt: next.length }
  }
  const prevByKey = new Map<string, TranscriptRenderItem>()
  for (const item of prev) prevByKey.set(item.key, item)
  let reused = 0
  let rebuilt = 0
  let identicalArray = prev.length === next.length
  const out = next.map((item, idx) => {
    const candidate = prevByKey.get(item.key)
    if (candidate && sameTranscriptRenderItem(candidate, item)) {
      reused += 1
      if (identicalArray && prev[idx] !== candidate) identicalArray = false
      return candidate
    }
    rebuilt += 1
    identicalArray = false
    return item
  })
  return { items: identicalArray ? prev : out, reused, rebuilt }
}

function isWorkingStep(item: TranscriptItem): item is WorkingStep {
  return item.kind === 'tools' || (item.kind === 'thinking' && !item.assistantUpdate)
}

// Chat joins tools across hidden thinking; inspectors retain the complete Working row.
// Both keep the first step key so a growing run preserves its open/closed state.
function groupWorkingSteps(items: TranscriptItem[], showThinking?: boolean): TranscriptRenderItem[] {
  const out: TranscriptRenderItem[] = []
  let run: WorkingStep[] = []
  const flush = () => {
    if (showThinking !== undefined && run.length) {
      // Chat keeps one optional tool disclosure across invisible summaries.
      // Build a new item once, without mutating the recorded batches.
      const tools = run.filter((step): step is Extract<TranscriptItem, { kind: 'tools' }> => step.kind === 'tools')
      out.push({ kind: 'tools', key: tools[0].key, events: tools.flatMap(step => step.events), toolCount: tools.reduce((count, step) => count + step.toolCount, 0) })
    } else if (run.length > 1) out.push({ kind: 'working', key: `working:${run[0].key}`, events: run.flatMap(step => step.events), steps: run })
    else out.push(...run)
    run = []
  }
  for (const item of items) {
    // Main chat separates optional provider summaries from tools. Execution
    // inspectors keep their existing complete recorded-event view.
    if (showThinking !== undefined && item.kind === 'thinking' && !item.assistantUpdate) {
      if (showThinking) { flush(); out.push(item) }
      continue
    }
    // Hidden thinking is no boundary; visible thinking and message cards are.
    if (showThinking !== undefined && item.kind === 'tools') { run.push(item); continue }
    if (isWorkingStep(item)) { run.push(item); continue }
    flush()
    out.push(item)
  }
  flush()
  return out
}

type TranscriptFooterSnapshot = {
  activity?: ChatRuntimeActivity
  hasPinnedBackgroundTask?: boolean
  usage?: LiveUsageSummary
  turnStartedAt?: number
  lastOutputAt?: number
  turnPhase?: TurnPhase
  nextStepsSlot?: string
}

class TranscriptFooterStore {
  private snapshot: TranscriptFooterSnapshot
  private listeners = new Set<() => void>()

  constructor(initial: TranscriptFooterSnapshot) {
    this.snapshot = initial
  }

  getSnapshot = () => this.snapshot

  subscribe = (listener: () => void) => {
    this.listeners.add(listener)
    return () => {
      this.listeners.delete(listener)
    }
  }

  publish(next: TranscriptFooterSnapshot): boolean {
    const prev = this.snapshot
    if (
      prev.activity?.state === next.activity?.state &&
      prev.activity?.label === next.activity?.label &&
      prev.hasPinnedBackgroundTask === next.hasPinnedBackgroundTask &&
      prev.usage === next.usage &&
      prev.turnStartedAt === next.turnStartedAt &&
      prev.lastOutputAt === next.lastOutputAt &&
      prev.turnPhase?.phase === next.turnPhase?.phase &&
      prev.turnPhase?.text === next.turnPhase?.text &&
      prev.turnPhase?.since === next.turnPhase?.since &&
      prev.turnPhase?.waitingFor === next.turnPhase?.waitingFor &&
      prev.turnPhase?.quietMinutes === next.turnPhase?.quietMinutes &&
      prev.nextStepsSlot === next.nextStepsSlot
    ) {
      return false
    }
    this.snapshot = next
    for (const listener of this.listeners) listener()
    return true
  }
}

const EMPTY_FOOTER_SNAPSHOT: TranscriptFooterSnapshot = {}
const subscribeNoopFooter = () => () => {}
const getEmptyFooterSnapshot = () => EMPTY_FOOTER_SNAPSHOT

type TranscriptHistoryContext = {
  hasOlder: boolean
  loadingOlder: boolean
  onLoadOlder: () => void
  footerStore: TranscriptFooterStore
}

const BACKGROUND_ACTIVITY_LABELS = new Set(['background running', 'waiting for background agents'])

function omitRunningWaitFromTools(item: Extract<TranscriptItem, { kind: 'tools' }>): Extract<TranscriptItem, { kind: 'tools' }> | null {
  const pairs = pairToolCalls(item.events)
  const hidden = new Set<PollingEvent>()
  let remainingCount = 0
  for (const pair of pairs) {
    if (pair.status === 'running' && isBackgroundWaitTool(pair.name)) {
      for (const event of pair.events) hidden.add(event)
    } else {
      remainingCount += 1
    }
  }
  if (hidden.size === 0) return item
  if (remainingCount === 0) return null
  const remainingEvents = item.events.filter(event => !hidden.has(event))
  if (remainingEvents.length === 0) return null
  return { ...item, events: remainingEvents, toolCount: remainingCount }
}

// While a running background task has its pinned card above the composer (ChatAgentsStrip),
// drop running background-wait tool calls (wait_for_background_tasks, TaskOutput, etc.) from
// live step rows so the same task is not shown twice (#5506). Completed waits still appear.
function omitRunningBackgroundWaitTools(items: TranscriptRenderItem[]): TranscriptRenderItem[] {
  let changed = false
  const out: TranscriptRenderItem[] = []
  for (const item of items) {
    if (item.kind === 'tools') {
      const next = omitRunningWaitFromTools(item)
      if (next !== item) changed = true
      if (next) out.push(next)
      continue
    }
    if (item.kind === 'working') {
      let stepChanged = false
      const nextSteps: WorkingStep[] = []
      for (const step of item.steps) {
        if (step.kind === 'tools') {
          const next = omitRunningWaitFromTools(step)
          if (next !== step) stepChanged = true
          if (next) nextSteps.push(next)
        } else {
          nextSteps.push(step)
        }
      }
      if (!stepChanged) { out.push(item); continue }
      changed = true
      if (nextSteps.length === 0) continue
      if (nextSteps.length === 1) out.push(nextSteps[0])
      else out.push({ ...item, steps: nextSteps, events: nextSteps.flatMap(step => step.events) })
      continue
    }
    out.push(item)
  }
  return changed ? out : items
}

// Keep history navigation inside the virtual scroller. A fixed sibling header
// can flash during tab hydration and change the viewport while rows settle.
const TranscriptHistoryHeader = ({ context }: { context?: TranscriptHistoryContext }) => {
  if (!context?.hasOlder && !context?.loadingOlder) return null
  return <div className="flex justify-center px-3 py-1.5 text-[11px]" data-testid="transcript-history-header">
    <button type="button" onClick={context.onLoadOlder} disabled={context.loadingOlder}
      className="rounded px-2 py-0.5 text-muted-foreground hover:bg-muted hover:text-foreground disabled:cursor-wait disabled:opacity-60">
      {context.loadingOlder ? 'Loading earlier messages…' : 'Load earlier messages'}
    </button>
  </div>
}

// The agent's working state sits under the last message, inside the scroller, so it is visible while
// reading the end of a very long reply (at the top of the turn it scrolled out of sight). The row has the
// same minimum height whether or not the agent is working; it grows by one small line only when a tip appears.
const ACTIVITY_TEXT: Record<string, string> = {
  running: 'Working…',
  'background running': 'Background agent running…',
  'waiting for input': 'Waiting for your input',
}
// The right side of the same row carries the chat's live context fill (PLAT-554), a
// single truncating line inside the min-h-7 row; it grows by one small line only when a tip appears under the working line.
const TranscriptActivityFooter = ({ context }: { context?: TranscriptHistoryContext }) => {
  const footerStore = context?.footerStore
  const footer = useSyncExternalStore(
    footerStore ? footerStore.subscribe : subscribeNoopFooter,
    footerStore ? footerStore.getSnapshot : getEmptyFooterSnapshot,
    footerStore ? footerStore.getSnapshot : getEmptyFooterSnapshot,
  )
  const activity = footer.activity
  // When a background task already has a pinned card above the composer, drop the
  // redundant background-only footer line (#5506) instead of repeating it.
  const hideBackgroundActivity = Boolean(
    footer.hasPinnedBackgroundTask && activity && BACKGROUND_ACTIVITY_LABELS.has(activity.label),
  )
  const working = activity !== undefined && activity.state !== 'ready' && !hideBackgroundActivity
  const usage = footer.usage
  return <>
  {footer.nextStepsSlot && <NextStepsSlotHost slotId={footer.nextStepsSlot} />}
  <div data-testid="transcript-activity-footer" className="flex min-h-7 min-w-0 items-center gap-2 px-3 py-0.5 text-xs text-muted-foreground">
    {working && <>
      {activity.label === 'running'
        // WorkingStatus owns the one shared working indicator.
        ? <WorkingStatus className="truncate" startedAt={footer.turnStartedAt} lastOutputAt={footer.lastOutputAt} phase={footer.turnPhase} />
        : <>
          <AgentRuntimeActivityIndicator state={activity.state} label={activity.label} />
          <span className="truncate">{ACTIVITY_TEXT[activity.label] ?? activity.label}</span>
        </>}
    </>}
    {usage?.contextText && <div className="ml-auto flex min-w-0 shrink items-center gap-2">
      <span data-testid="transcript-context-meter" className="flex shrink-0 items-center gap-1.5" title={usage.contextTitle}>
        {usage.windowTokens > 0 && <ContextMeter decorative className="w-12" used={usage.usedTokens} windowTokens={usage.windowTokens} />}
        <span className="tabular-nums">{usage.contextText}</span>
      </span>
    </div>}
  </div>
  </>
}
const transcriptComponents = { Header: TranscriptHistoryHeader, Footer: TranscriptActivityFooter }

// Clean view = the SAME rich event components the tree used, laid out as one
// flat chronological conversation for a single terminal.
//
// The rail is the hierarchy now: every agent and sub-agent owns its own
// terminal entry, so parent/child nesting inside a transcript is redundant.
// What lived in EventHierarchy (tree layout, parent resolution, owned log
// panels) is deliberately NOT reproduced — only its two load-bearing
// behaviours are: virtualization, and collapsing consecutive tool calls.
//
// This replaces a renderer that parsed terminal TEXT into synthesized rows.
// That approach could not reuse the event components, so user messages
// rendered raw and every tool call degraded to an anonymous line.
//
// Selection/grouping logic lives in utils/terminalEventTranscript.ts so it can
// be unit-tested without pulling React in.

// ONE card per tool call — not one per event.
//
// A single call arrives as two events and the transcript used to draw a card
// for each. That was worse than verbose, it was misleading: the start event
// never carries arguments, so its "Arguments: (no arguments)" section was
// permanently empty, while the end event held both the arguments and the
// result behind a disclosure. The reader saw two boxes, the useful one closed.
//
// This renders the pair as one thing — identity from the start, args + result
// from the end — and deliberately does NOT nest the old per-event cards, which
// is what produced triplicated server names, boxes inside boxes, and a scroll
// container fighting itself.
const PREVIEW_LIMIT = 600
const AGENT_RESPONSE_EVENT_TYPES = new Set([
  'agent_end',
  'background_agent_completed',
  'llm_generation_end',
  'orchestrator_agent_end',
  'unified_completion',
])

function transcriptEventPayload(event: PollingEvent): Record<string, unknown> {
  const outer = event.data
  if (!outer || typeof outer !== 'object') return {}
  const nested = (outer as { data?: unknown }).data
  return nested && typeof nested === 'object'
    ? nested as Record<string, unknown>
    : outer as Record<string, unknown>
}

function assistantResponseText(event: PollingEvent): string {
  if (!AGENT_RESPONSE_EVENT_TYPES.has(event.type || '')) return ''
  return assistantReplyText(event)
}

// The streamed text stays on screen for a moment after the turn ends, and the finished reply is
// added as a normal row meanwhile. Showing both doubled a long answer, then collapsed it: a big
// jump. When the finished reply already says what the live text says, the live row is dropped, so
// the swap happens inside one frame.
export function liveTextAlreadyCommitted(items: TranscriptRenderItem[], liveText: string): boolean {
  const live = liveText.replace(/\s+/g, ' ').trim().toLowerCase()
  if (!live) return false
  for (let index = items.length - 1; index >= 0; index--) {
    const item = items[index]
    if (item.kind !== 'event') continue
    if (item.event.type === 'user_message') return false
    const answer = assistantResponseText(item.event).replace(/\s+/g, ' ').trim().toLowerCase()
    if (!answer) continue
    return answer === live || answer.startsWith(live) || live.startsWith(answer)
  }
  return false
}

function presentationActivity(event: PollingEvent): { label: string; title: string; destination: string; detail: string } | null {
	if (event.type !== 'presentation_updated') return null
	const payload = transcriptEventPayload(event)
	const title = typeof payload.title === 'string' && payload.title.trim()
		? payload.title.trim()
		: 'Production item'
	const activity = payload.activity && typeof payload.activity === 'object'
		? payload.activity as Record<string, unknown>
		: {}
	// New events always provide these values from product.yaml. The neutral
	// fallback keeps old persisted events readable without recreating a
	// kind-to-panel map in the frontend.
	const label = typeof activity.label === 'string' && activity.label.trim() ? activity.label.trim() : 'Production update'
	const destination = typeof activity.destination === 'string' && activity.destination.trim() ? activity.destination.trim() : 'Production panel'
	const detail = typeof activity.detail === 'string' && activity.detail.trim() ? activity.detail.trim() : 'Updated'
	return { label, title, destination, detail }
}

function transcriptTimestamp(event: PollingEvent): string {
  const payload = transcriptEventPayload(event)
  const rawTimestamp = event.timestamp || (typeof payload.timestamp === 'string' ? payload.timestamp : '')
  return rawTimestamp && Number.isFinite(Date.parse(rawTimestamp))
    ? formatChatClock(rawTimestamp)
    : ''
}

// The event the transcript renders as the agent's reply for a turn.
function isAgentResponseEvent(event: PollingEvent): boolean {
  if (parseAutomationRunReceipt(event)) return false
  return AGENT_RESPONSE_EVENT_TYPES.has(event.type || '') && Boolean(assistantResponseText(event))
}

interface UserMessageTurnActions {
  savedPoints: ReadonlySet<string>
  toggleSavePoint: (savedKey: string) => void
  forkFromMessage?: (eventId: string) => void | Promise<void>
  forkingFromMessage?: boolean
  canSave: boolean
  quoteTabId?: string
}

const UserMessageTurnActionsContext = createContext<UserMessageTurnActions | null>(null)

const TranscriptEvent = memo(function TranscriptEvent({ event, itemKey, setupMode, onSendMessage, onRetryLastMessage, onResendMessage, onFixVisual, compactUserBottom = false, inTurn = false, renderInteraction, assistantLabel, assistantIcon, hideTimestamp = false, latestUser = false, latestFailure = true, turnUserEventId, turnSavedKey }: {
  event: PollingEvent
  itemKey?: string
  setupMode?: "share" | "edit"
  onSendMessage?: (msg: string) => void
  onRetryLastMessage?: () => void | Promise<void>
  /** Resends a user message whose delivery failed. */
  onResendMessage?: (msg: string) => void
  onFixVisual?: FixChatVisual
  compactUserBottom?: boolean
  /** Rendered inside a turn block that already draws the border and header. */
  inTurn?: boolean
  renderInteraction?: (interaction: ProductInteraction, event: PollingEvent) => React.ReactNode
  assistantLabel?: string
  assistantIcon?: React.ReactNode
  /** The turn's clock is shown elsewhere or not at all; draw no time on this row. */
  hideTimestamp?: boolean
  /** The person's latest message: its row shows the message's count against the limit for each message. */
  latestUser?: boolean
  /** True when this failure is the latest unresolved turn failure (so recovery/fallback controls apply). */
  latestFailure?: boolean
  /** Owning user message event ID for this assistant turn, enabling Fork from here on replies. */
  turnUserEventId?: string
  /** Owning user message save key for this assistant turn, enabling Save point on replies. */
  turnSavedKey?: string
}) {
  if (event.type === 'product_interaction') {
    const interaction = parseProductInteraction(event)
    return interaction && renderInteraction ? <>{renderInteraction(interaction, event)}</> : null
  }
  const payload = transcriptEventPayload(event)
  const content = typeof payload.content === 'string' ? payload.content.trim() : ''
  const timestamp = hideTimestamp ? '' : transcriptTimestamp(event)

  const run = runActivity(event)
  if (run) return <RunActivityEvent {...run} timestamp={timestamp} event={event} />

  const automationRun = parseAutomationRunReceipt(event)
  if (automationRun) return <AutomationRunPill receipt={automationRun} timestamp={timestamp} />

  if (isInspectableBackgroundActivity(event)) {
    const target = readInspectionTarget((payload.metadata as Record<string, unknown> | undefined)?.inspection)
    if (target) return <div data-testid="terminal-inspectable-background-activity" className="my-3 rounded-lg border border-border/60 bg-muted/40 px-3 py-2">
      <div className="flex min-w-0 items-center gap-2 text-[11px] text-muted-foreground">
        <CircleDashed className="h-3.5 w-3.5 shrink-0 text-primary/70" aria-hidden="true" />
        <span className="min-w-0 truncate font-medium text-foreground/85">{target.name || 'Background work'}</span>
        <span className="shrink-0">{event.type === 'background_agent_started' ? 'Running' : event.type === 'background_agent_terminated' ? 'Stopped' : String(payload.status || 'Completed')}</span>
        <InspectExecutionButton target={target} label={target.name === 'Workflow Review' ? 'Inspect review' : 'Inspect'} />
      </div>
    </div>
  }

  // A failed turn: one card, in plain words, with the raw error behind a
  // disclosure. collapseTurnFailures already reduced the server's three
  // failure events to the last one.
  if (isCancelledTurnFailure(event)) return null
  const failureText = turnFailureText(event)
  if (failureText) {
    return <TurnFailureMessage sessionId={event.session_id || ''} eventId={event.id} failure={normalizeProductChatFailure(failureText, failureHints(payload))} timestamp={timestamp} onRetry={onRetryLastMessage} latestFailure={latestFailure} />
  }

  const presentation = presentationActivity(event)
  if (presentation) {
    return <PresentationActivityEvent {...presentation} timestamp={timestamp} />
  }

  if (isInternalTranscriptMessage(event)) {
    return <InternalActivityEvent title={internalTranscriptMessageTitle(event)} content={content} timestamp={timestamp} />
  }

  // Different runtime transports carry a completed agent answer in different
  // fields.  They are all agent responses, so render them with one component
  // and one type scale instead of falling through to several event cards.
  const responseContent = assistantResponseText(event)
  if (AGENT_RESPONSE_EVENT_TYPES.has(event.type || '') && responseContent) {
    if (responseContent.includes('```agent-setup')) {
      const draft = parseAgentDraft(responseContent)
      if (draft) return setupMode && onResendMessage
        ? <AgentSetupDraft key={event.id} draft={draft} share={setupMode==='share'} send={onResendMessage} />
        : <p className="text-sm text-muted-foreground">Agent card draft · {draft.purpose}</p>
    }
    return <ChatVisualRepairContext.Provider value={onFixVisual}>
      <AssistantTranscriptMessage event={event} content={responseContent} timestamp={timestamp} framed={!inTurn} label={assistantLabel} icon={assistantIcon} turnUserEventId={turnUserEventId} turnSavedKey={turnSavedKey} />
    </ChatVisualRepairContext.Provider>
  }

  // A generation that ended with no text (the turn only ran tools) has nothing
  // to show; its usage is summarised on the turn, not as a debug card.
  if (event.type === 'llm_generation_end') return null

  if (isExecutionPromptTranscriptMessage(event)) {
    return <EventDispatcher event={event} onSendMessage={onSendMessage} compact hideOrchestratorContext />
  }

  if (event.type !== 'user_message') {
    return <EventDispatcher event={event} onSendMessage={onSendMessage} compact hideOrchestratorContext />
  }

  const storedMetadata = payload.metadata && typeof payload.metadata === 'object'
    ? payload.metadata as Record<string, unknown>
    : undefined
  if (isAutomaticContinueNotice(storedMetadata?.system_notice_kind)) {
    return <BackgroundWakeNotice metadata={storedMetadata} details={content} />
  }
  // Native/replayed user messages can carry the request context without the
  // preparer's attachments metadata. Use the same parser as the chat history.
  const attachmentPaths = getUserMessageAttachmentPaths(content)
  const metadata: Record<string, unknown> | undefined = messageAttachmentPaths(storedMetadata).length === 0 && attachmentPaths.length > 0
    ? { ...storedMetadata, attachments: attachmentPaths }
    : storedMetadata
  // The server keeps the typed text beside a wrapped prompt (continuity
  // notice), so the user's own message renders instead of the wrapper.
  const displayContent = typeof metadata?.display_content === 'string' ? metadata.display_content.trim() : ''
  const inboxMessage = agentInboxMessage(metadata)
  if (inboxMessage) return <><AgentInboxMessage sessionID={event.session_id} message={inboxMessage} timestamp={timestamp} artifact={chatArtifactRef(event)} queueStatus={<><QueuedInboxStatus sessionId={event.session_id} metadata={metadata} /><QueuedMessageControls sessionId={event.session_id} metadata={metadata} /></>} /><QueuedMessageNotice sessionId={event.session_id} metadata={metadata} /></>
  if (isConversationContinuityNotice(content)) {
    const notice = <ConversationContinuityNotice content={content} timestamp={timestamp} />
    if (!displayContent) return notice
    return <>{notice}<UserTranscriptMessage content={displayContent} timestamp={timestamp} eventTimestamp={event.timestamp} metadata={metadata} compactBottom={compactUserBottom} onResend={onResendMessage} sessionId={event.session_id} editEventId={event.id} editSequence={event.sequence} itemKey={itemKey} limitTag={latestUser} /></>
  }
  // A message another agent sent into this chat (Pulse messaging the Builder
  // chat) shows who sent it, with that agent's icon, on the agent side.

  return <UserTranscriptMessage content={displayContent || content || (messageAttachmentPaths(metadata).length > 0 ? '' : 'Message')} timestamp={timestamp} eventTimestamp={event.timestamp} metadata={metadata} compactBottom={compactUserBottom} onResend={onResendMessage} sessionId={event.session_id} editEventId={event.id} editSequence={event.sequence} itemKey={itemKey} limitTag={latestUser} />
})




// The files a person attached to their message: a thumbnail for an image (click to open it larger), a name chip for any
// other file. The paths come with the message, so the same shows after a reload; the path text itself is not shown.
const UserAttachments: React.FC<{ paths: string[] }> = ({ paths }) => {
  const [open, setOpen] = useState<string | null>(null)
  const nameOf = attachmentDisplayName
  return (
    <div data-testid="user-message-attachments" className="mb-1 flex flex-wrap justify-end gap-2">
      {paths.map(path => isImageAttachmentPath(path) ? (
        <button key={path} type="button" aria-label={`Open ${nameOf(path)}`} onClick={() => setOpen(path)} className="overflow-hidden rounded-md border border-border bg-muted/30">
          <WorkspaceImage path={path} alt={nameOf(path)} className="max-h-28 max-w-[10rem] object-cover" />
        </button>
      ) : (
        <span key={path} title={nameOf(path)} className="inline-flex max-w-[14rem] items-center gap-1 rounded-md border border-border bg-muted/30 px-2 py-1 text-xs text-foreground">
          <FileText className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
          <span className="truncate">{nameOf(path)}</span>
        </span>
      ))}
      {open && (
        <div role="dialog" aria-label={nameOf(open)} className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 p-6" onClick={() => setOpen(null)}>
          <WorkspaceImage path={open} alt={nameOf(open)} className="max-h-full max-w-full rounded-md object-contain" />
        </div>
      )}
    </div>
  )
}

// The server records the attachments on the stored message as {path, name, kind}; an older message or a row not yet stored
// carries plain paths, read from its request context.
function messageAttachmentPaths(metadata?: Record<string, unknown>): string[] {
  const value = metadata?.attachments
  if (!Array.isArray(value)) return []
  const paths = value.map(item => typeof item === 'string' ? item : item && typeof item === 'object' && typeof (item as { path?: unknown }).path === 'string' ? (item as { path: string }).path : '')
  return paths.filter(path => path.trim() !== '')
}

// A teammate typing in a shared chat (team_pair) sits on the left with their name, so only the person's own messages
// are on the right (#8880).
const TeammateSender: React.FC<{ name: string }> = ({ name }) => (
  <div data-testid="teammate-message-sender" className="mb-1 inline-flex items-center gap-1.5 px-0.5 text-[11.5px]">
    <Avatar name={name} className="h-4 w-4 text-[9px]" />
    <span className="truncate font-medium text-foreground/90">{name}</span>
    <span className="text-[11px] font-normal text-muted-foreground">· Teammate</span>
  </div>
)

const UserTranscriptMessage: React.FC<{ content: string; timestamp: string; eventTimestamp?: string; metadata?: Record<string, unknown>; compactBottom?: boolean; onResend?: (text: string) => void; sessionId?: string; editEventId?: string; editSequence?: number; itemKey?: string; limitTag?: boolean }> = ({ content: rawContent, timestamp, eventTimestamp, metadata, compactBottom = false, onResend, sessionId, editEventId, editSequence, itemKey, limitTag = false }) => {
  const isTeamPair = metadata?.source === 'team_pair'
  const pairSender = isTeamPair && typeof metadata?.sender_label === 'string' && metadata.sender_label.trim() ? metadata.sender_label.trim() : ''
  const effectiveRaw = isTeamPair && typeof metadata?.display_content === 'string' ? metadata.display_content : rawContent
  const content = getDisplaySafeUserMessageContent(effectiveRaw)
  const artifactComments = artifactCommentsMessage(effectiveRaw)
  const messageEdit = useContext(MessageEditContext)
  const turnActions = useContext(UserMessageTurnActionsContext)
  const openContextMenu = useContext(MessageContextMenuContext)
  // Edit and resend (#3134): only a saved row of the person's own message (never a teammate's Chat together message, #4863).
  const canEdit = Boolean(messageEdit && !isTeamPair && !artifactComments && editEventId && typeof editSequence === 'number' && editSequence > 0 && content.trim())
  const canRewind = Boolean(canEdit && messageEdit?.rewind)
  const canFork = Boolean(!isTeamPair && metadata?.provisional !== true && editEventId && typeof editSequence === 'number' && editSequence > 0 && turnActions?.forkFromMessage)
  const savedKey = stableUserMessageSavedKey(editEventId, metadata, itemKey)
  const canSave = Boolean(turnActions?.canSave && savedKey && metadata?.source !== 'agent_message')
  const isSaved = Boolean(canSave && turnActions?.savedPoints.has(savedKey))
  const [editing, setEditing] = useState(false)
  const [rewinding, setRewinding] = useState(false)
  const [forkingThis, setForkingThis] = useState(false)
  const activeInlineAction = editing || rewinding
  const editor = canEdit && editing
    ? <EditResendEditor eventId={editEventId!} sequence={editSequence!} text={content} onClose={() => setEditing(false)} />
    : canRewind && rewinding
      ? <RewindConfirmEditor eventId={editEventId!} sequence={editSequence!} text={content} onClose={() => setRewinding(false)} />
      : null
  const handleFork = async () => {
    if (!canFork || !editEventId || !turnActions?.forkFromMessage || turnActions.forkingFromMessage || forkingThis) return
    setForkingThis(true)
    try {
      await turnActions.forkFromMessage(editEventId)
    } finally {
      setForkingThis(false)
    }
  }
  const handleContextMenu = (event: React.MouseEvent<HTMLElement>) => {
    if (!openContextMenu || shouldBypassMessageContextMenu(event)) return
    const selected = selectedTextWithin(event.currentTarget)
    const quoteTabId = turnActions?.quoteTabId
    const hasText = Boolean(content.trim())
    const items: MessageContextMenuEntry[] = []
    if (selected) {
      items.push({ kind: 'item', id: 'copy-selection', label: 'Copy selection', onSelect: () => { void copyTextToClipboard(selected) } })
      if (quoteTabId) {
        items.push({ kind: 'item', id: 'quote-selection', label: 'Quote selection', onSelect: () => { quoteIntoComposer(quoteTabId, selected) } })
      }
      items.push({ kind: 'separator', id: 'sep-selection' })
    }
    if (hasText) {
      const plain = markdownToPlainText(content) || content
      items.push({ kind: 'item', id: 'copy', label: 'Copy message', onSelect: () => { void copyTextToClipboard(plain) } })
      items.push({ kind: 'item', id: 'copy-markdown', label: 'Copy message as Markdown', onSelect: () => { void copyTextToClipboard(content) } })
    }
    if (hasText && quoteTabId) {
      if (items.length > 0) items.push({ kind: 'separator', id: 'sep-quote' })
      items.push({ kind: 'item', id: 'attach-context', label: 'Attach message as context', onSelect: () => { quoteIntoComposer(quoteTabId, content) } })
    }
    const turnItems: MessageContextMenuEntry[] = []
    if (canEdit && !activeInlineAction) {
      const blocked = Boolean(messageEdit?.disabledReason)
      turnItems.push({
        kind: 'item',
        id: 'edit',
        label: 'Edit',
        description: 'Rewinds to here, then sends your edit',
        disabled: blocked,
        title: messageEdit?.disabledReason,
        onSelect: () => { setRewinding(false); setEditing(true) },
      })
    }
    if (canRewind && !activeInlineAction) {
      const blocked = Boolean(messageEdit?.disabledReason)
      turnItems.push({
        kind: 'item',
        id: 'rewind',
        label: 'Rewind to here',
        description: 'Takes this and what follows out of the conversation',
        disabled: blocked,
        title: messageEdit?.disabledReason,
        onSelect: () => { setEditing(false); setRewinding(true) },
      })
    }
    if (canFork) {
      turnItems.push({
        kind: 'item',
        id: 'fork',
        label: forkingThis ? 'Forking…' : 'Fork from here',
        description: 'Starts a new chat, keeps this one',
        disabled: Boolean(turnActions?.forkingFromMessage || forkingThis),
        onSelect: handleFork,
      })
    }
    if (canSave) {
      turnItems.push({
        kind: 'item',
        id: 'save-point',
        label: isSaved ? 'Remove saved point' : 'Save point',
        onSelect: () => { turnActions?.toggleSavePoint(savedKey) },
      })
    }
    if (turnItems.length > 0) {
      if (items.length > 0) items.push({ kind: 'separator', id: 'sep-turn' })
      items.push(...turnItems)
    }
    if (items.length === 0) return
    event.preventDefault()
    openContextMenu({ x: event.clientX, y: event.clientY, items })
  }
  const hoverItems: React.ReactNode[] = []
  if (canEdit && !activeInlineAction) {
    hoverItems.push(<EditMessageButton key="edit" onEdit={() => { setRewinding(false); setEditing(true) }} />)
  }
  if (canFork && !activeInlineAction) {
    hoverItems.push(
      <button
        key="fork"
        type="button"
        data-testid={TID.CHAT_MESSAGE_FORK}
        disabled={Boolean(turnActions?.forkingFromMessage || forkingThis)}
        title="Fork from here"
        onClick={() => void handleFork()}
        className="rounded px-1 font-medium transition-colors hover:text-foreground focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-primary disabled:cursor-wait disabled:opacity-50"
      >
        {forkingThis ? 'Forking…' : 'Fork'}
      </button>,
    )
  }
  if (canSave && !isSaved && !activeInlineAction) {
    hoverItems.push(
      <button
        key="save"
        type="button"
        data-testid={TID.CHAT_MESSAGE_SAVE}
        aria-pressed={false}
        title="Save point"
        onClick={() => turnActions?.toggleSavePoint(savedKey)}
        className="rounded px-1 font-medium transition-colors hover:text-foreground focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-primary"
      >
        Save
      </button>,
    )
  }
  const hoverActions = hoverItems.length > 0 ? (
    <span
      data-testid="chat-message-hover-actions"
      className={`inline-flex flex-wrap items-center justify-end gap-x-0.5 transition-opacity duration-150 ${forkingThis ? 'pointer-events-auto opacity-100' : 'pointer-events-none opacity-0 group-hover/user-msg:pointer-events-auto group-hover/user-msg:opacity-100 group-focus-within/user-msg:pointer-events-auto group-focus-within/user-msg:opacity-100 [@media(hover:none)]:pointer-events-auto [@media(hover:none)]:opacity-100'}`}
    >
      {hoverItems.map((node, index) => (
        <React.Fragment key={index}>
          {index > 0 && <span aria-hidden="true" className="text-border">·</span>}
          {node}
        </React.Fragment>
      ))}
      {isSaved && !activeInlineAction && <span aria-hidden="true" className="ml-0.5 text-border">·</span>}
    </span>
  ) : null
  const savedBadge = isSaved && !activeInlineAction ? (
    <button
      type="button"
      data-testid={TID.CHAT_MESSAGE_SAVE}
      aria-pressed={true}
      aria-label="Remove saved point"
      title="Remove saved point"
      onClick={() => turnActions?.toggleSavePoint(savedKey)}
      className="inline-flex items-center gap-0.5 rounded px-1 font-medium text-primary transition-colors hover:text-primary/80 focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-primary"
    >
      <Bookmark className="h-2.5 w-2.5 fill-current" aria-hidden="true" />
      <span>Saved</span>
    </button>
  ) : null
  // Ask AI blocks collapse to their plain-words request; the builder-only
  // instructions stay one click away behind the usual expansion toggle.
  const askAI = hasAskAIMessage(content)
  const collapsible = !artifactComments && (askAI || shouldCollapseTranscriptUserMessage(content))
  const [expanded, setExpanded] = useState(false)
  const shown = expanded
    ? content
    : askAI
      ? askAIDisplayText(content)
      : collapsible
        ? transcriptUserMessagePreview(content)
        : content
  const attachments = messageAttachmentPaths(metadata)
  const stranded = useStrandedProvisionalRecovery({
    sessionId,
    eventId: editEventId,
    eventTimestamp,
    editSequence,
    metadata,
    content,
    attachments,
    onResend,
  })
  // The receipt row appears for a timestamped row, a delivery verdict, or interactive turn actions;
  // plain untimestamped rows render exactly as before.
  const showReceipt = Boolean(timestamp) || deliveryTickState(metadata) !== null || stranded.active || Boolean(hoverActions) || Boolean(savedBadge)

  if (!collapsible) {
    return (
      <div data-testid={TID.CHAT_MESSAGE} data-role="user" data-theme-message-role={pairSender ? 'teammate' : 'user'} onContextMenu={handleContextMenu} className={`group/user-msg ${pairSender ? 'mr-auto items-start text-left' : 'ml-auto items-end text-right'} mt-2 flex max-w-[90%] flex-col md:max-w-[75%] ${compactBottom ? 'mb-1' : 'mb-2'}`}>
        {pairSender && <TeammateSender name={pairSender} />}
        {attachments.length > 0 && <UserAttachments paths={attachments} />}
        {editor ? <div className="w-full rounded-2xl bg-muted px-4 py-3">{editor}</div> : artifactComments ? <ArtifactCommentsCard message={artifactComments} /> : shown !== '' && <div data-theme-message-body="" data-testid="transcript-user-bubble" className={`max-w-full whitespace-pre-wrap break-words rounded-2xl ${pairSender ? 'rounded-tl-md border border-sky-500/15 bg-sky-500/[0.05] dark:bg-sky-400/[0.07]' : 'bg-muted'} px-4 py-3 text-left text-[length:calc(14px*var(--chat-scale,1))] leading-[calc(20px*var(--chat-scale,1))] text-foreground`}><ChatFilePathText text={shown} /></div>}
        {showReceipt && (
          <div data-theme-message-meta="" className={`mt-0.5 flex flex-wrap items-center ${pairSender ? 'justify-start' : 'justify-end'} gap-x-2 text-[10px] leading-4 text-muted-foreground`}>
            {!stranded.active && <DeliveryFailedResend metadata={metadata} text={content} onResend={onResend} sessionId={sessionId} />}
            {(metadata?.source === 'owner_app' || metadata?.source === 'agent_message') && typeof metadata.sender_label === 'string' && <AgentMessageIdentity inboxID={typeof metadata.agent_message_inbox === 'string' ? metadata.agent_message_inbox : undefined} messageID={typeof metadata.message_id === 'string' ? metadata.message_id : undefined} sessionID={sessionId} fallback={metadata.sender_label} />}
            {hoverActions}
            {savedBadge}
            {isVoiceMessage(metadata?.client_message_id) && <Mic aria-label="Sent by voice" className="h-3 w-3" />}
            {timestamp && <span className="tabular-nums">{timestamp}</span>}
            {limitTag && sessionId && <MessageLimitTag sessionId={sessionId} />}
            <span className="inline-flex items-center gap-1"><QueuedProviderLabel metadata={metadata} /><DeliveryTick metadata={metadata} sessionId={sessionId} /></span>
            <QueuedMessageControls sessionId={sessionId} metadata={metadata} />
            <StrandedProvisionalActions recovery={stranded} />
          </div>
        )}
        <QueuedMessageNotice sessionId={sessionId} metadata={metadata} />
        <StrandedProvisionalNotice recovery={stranded} />
      </div>
    )
  }

  return (
    <article data-testid={TID.CHAT_MESSAGE} data-role="user" data-theme-message-role={pairSender ? 'teammate' : 'user'} onContextMenu={handleContextMenu} className={`group/user-msg ${pairSender ? 'mr-auto border-sky-500/15 bg-sky-500/[0.05] dark:bg-sky-400/[0.07]' : 'ml-auto border-border bg-muted/30'} mt-4 w-[min(92%,52rem)] rounded-lg border px-4 py-3 text-left ${compactBottom ? 'mb-1' : 'mb-4'}`}>
      {pairSender && <div className="mb-1.5"><TeammateSender name={pairSender} /></div>}
      {attachments.length > 0 && <UserAttachments paths={attachments} />}
      {editor ?? <div data-theme-message-body="" className="whitespace-pre-wrap break-words text-[length:calc(13px*var(--chat-scale,1))] leading-[calc(24px*var(--chat-scale,1))] text-foreground/90"><ChatFilePathText text={shown} /></div>}
      <div className="mt-1 flex items-center gap-2">
        <button
          type="button"
          onClick={() => setExpanded(value => !value)}
          className="text-[11px] font-medium text-muted-foreground transition-colors hover:text-foreground"
        >
          {expanded ? 'Show less' : 'Show full message'}
        </button>
        <div data-theme-message-meta="" className="ml-auto flex flex-wrap items-center justify-end gap-x-2 text-[10px] leading-4 text-muted-foreground">
          {!stranded.active && <DeliveryFailedResend metadata={metadata} text={content} onResend={onResend} sessionId={sessionId} />}
          {(metadata?.source === 'owner_app' || metadata?.source === 'agent_message') && typeof metadata.sender_label === 'string' && <AgentMessageIdentity inboxID={typeof metadata.agent_message_inbox === 'string' ? metadata.agent_message_inbox : undefined} messageID={typeof metadata.message_id === 'string' ? metadata.message_id : undefined} sessionID={sessionId} fallback={metadata.sender_label} />}
          {hoverActions}
          {savedBadge}
            {isVoiceMessage(metadata?.client_message_id) && <Mic aria-label="Sent by voice" className="h-3 w-3" />}
          {timestamp && <span className="tabular-nums">{timestamp}</span>}
          {limitTag && sessionId && <MessageLimitTag sessionId={sessionId} />}
          <span className="inline-flex items-center gap-1"><QueuedProviderLabel metadata={metadata} /><DeliveryTick metadata={metadata} sessionId={sessionId} /></span>
            <QueuedMessageControls sessionId={sessionId} metadata={metadata} />
            <StrandedProvisionalActions recovery={stranded} />
        </div>
      </div>
      <QueuedMessageNotice sessionId={sessionId} metadata={metadata} />
      <StrandedProvisionalNotice recovery={stranded} />
    </article>
  )
}

// The turn's header line: who spoke, when a product names it. It sits at the top
// of the agent's block, which starts at the turn's first tool call when there
// is one, so tool work reads as part of the reply rather than a stray chip.
const AssistantTurnHeader = memo(function AssistantTurnHeader({ label = 'Agent' }: { event?: PollingEvent; timestamp?: string; label?: string; icon?: React.ReactNode }) {
  // The header names the speaker only when a product gives one; there is no robot mark, and the timing lives in the
  // closing summary line (TurnDoneSummary). With nothing to say the row is empty and takes no space.
  if (label === 'Agent') return <div data-testid="terminal-clear-assistant-header" aria-label={label} />
  return (
    <div data-testid="terminal-clear-assistant-header" aria-label={label} className="mb-2 flex items-center gap-2 text-[10px] font-semibold uppercase tracking-[0.12em] text-muted-foreground">
      <span>{label}</span>
    </div>
  )
})

// "✻ Brewed for 1m 12s · done 8:05 PM": one muted line closing a finished turn. The duration and the finish time are the
// server's own (the reply event's duration and timestamp); with no duration only "done 8:05 PM" is shown. The word is
// fixed per turn (from its event id), so it never changes on a redraw.
const TurnDoneSummary = memo(function TurnDoneSummary({ done }: { done: TurnDone }) {
  const finished = formatChatClock(done.at)
  const text = done.durationNs > 0
    ? `${turnDoneWord(done.key)} for ${formatElapsed(done.durationNs / 1_000_000)} · done ${finished}`
    : `done ${finished}`
  return <div data-testid="terminal-clear-turn-done" className="mt-2 text-[11px] text-muted-foreground">✻&#xFE0E; {text}</div>
})

// Keep the shared AgentWorks/Work conversation rail close to the pane edge.
// The row already supplies horizontal padding, so a second full padding step
// made every assistant turn look unnecessarily inset.
const AGENT_BLOCK_CLASS = 'pl-1 pr-1'
// #3049: each Markdown root trims its last paragraph margin. Keep ordinary
// paragraph rhythm between native blocks even when intervening steps are hidden;
// live and committed carriers use the same spacing, with no repeated turn chrome.
const NATIVE_PROSE_CLASS = 'pb-2'

const SearchMatchContext = createContext<string | null>(null)
const DisclosureContext = createContext<Map<string, boolean> | null>(null)
function useDisclosure(key: string, initial = false) {
  const cache = useContext(DisclosureContext)
  const [value, setValue] = useState(() => cache?.get(key) ?? initial)
  const searchMatch = useContext(SearchMatchContext)
  useEffect(() => {
    if (searchMatch) { setValue(true); cache?.set(key, true) }
  }, [searchMatch, cache, key])
  const toggle = useCallback(() => setValue(previous => {
    const next = !previous
    cache?.set(key, next)
    return next
  }), [cache, key])
  return [value, toggle] as const
}

// Each original message keeps its own expansion and admitted queue controls.
const CompactMessages = memo(function CompactMessages({
  item,
  setupMode,
  onSendMessage,
  onResendMessage,
  onFixVisual,
  renderInteraction,
  assistantLabel,
  assistantIcon,
}: {
  item: CompactMessageGroup
  setupMode?: 'share' | 'edit'
  onSendMessage?: (msg: string) => void
  onResendMessage?: (msg: string) => void
  onFixVisual?: FixChatVisual
  renderInteraction?: (interaction: ProductInteraction, event: PollingEvent) => React.ReactNode
  assistantLabel?: string
  assistantIcon?: React.ReactNode
}) {
  const [open, toggle] = useDisclosure(`messages:${item.key}`)
  return <section className="my-2 text-xs text-muted-foreground" data-testid="compact-message-group">
    <button type="button" aria-expanded={open} onClick={toggle} className="flex items-center gap-1 py-1 text-left hover:text-foreground">
      {open ? <ChevronDown className="h-3 w-3" aria-hidden /> : <ChevronRight className="h-3 w-3" aria-hidden />}
      {item.category === 'interrupted' ? `Interrupted ×${item.events.length}` : <><AgentMessageIdentity inboxID={agentInboxMessage(transcriptEventPayload(item.events[0]).metadata as Record<string, unknown> | undefined)?.inboxID} messageID={agentInboxMessage(transcriptEventPayload(item.events[0]).metadata as Record<string, unknown> | undefined)?.messageID} sessionID={item.events[0].session_id} fallback={agentInboxMessage(transcriptEventPayload(item.events[0]).metadata as Record<string, unknown> | undefined)?.sender} /><span>· {item.events.length} messages</span></>}
    </button>
    {open && <div className="border-l border-border pl-3">{item.events.map(event => <div key={event.id} data-transcript-key={event.id}><TranscriptEvent event={event} setupMode={setupMode} onSendMessage={onSendMessage} onResendMessage={onResendMessage} onFixVisual={onFixVisual} renderInteraction={renderInteraction} assistantLabel={assistantLabel} assistantIcon={assistantIcon} /></div>)}</div>}
  </section>
})

// Shell summaries keep their real command records and linked tool inspection,
// without nesting a separate "1 step" disclosure around every ended shell.
const CompactShells = memo(function CompactShells({ item }: { item: BackgroundShellGroup }) {
  const [open, toggle] = useDisclosure(`shells:${item.key}`)
  const showTools = useChatDisplayStore(state => state.showTools)
  const single = item.count === 1 ? item.events.map(endedBackgroundShell).find(Boolean) : undefined
  if (single && !showTools) return <NativeBackgroundTaskLine record={single} />
  return <section className="my-1 text-xs text-muted-foreground" data-testid="compact-shell-group">
    <button type="button" aria-expanded={open} onClick={toggle} className="flex items-center gap-1 py-1 text-left hover:text-foreground">
      {open ? <ChevronDown className="h-3 w-3" aria-hidden /> : <ChevronRight className="h-3 w-3" aria-hidden />}
      {single ? backgroundTaskLine(single, Date.now()) : `${item.count} commands ran in the background`}
    </button>
    {open && <div className="border-l border-border pl-3">{item.rows.map(row => row.kind === 'event'
      ? <div key={row.key} data-transcript-key={row.key}><NativeBackgroundTaskLine record={endedBackgroundShell(row.event)!} /></div>
      : row.kind === 'tools' && showTools ? <div key={row.key} data-transcript-key={row.key}>{pairToolCalls(row.events).map(pair => <ToolCallCard key={pair.key} pair={pair} row />)}</div> : null)}</div>}
  </section>
})

// Where an item sits in its agent turn. A turn is everything between two user
// messages: tool batches, thoughts, replies, presentation and activity rows.
type TurnDone = { key: string; durationNs: number; at: string }
type TurnSlot = { widgetScope?: string; agent: boolean; first: boolean; last: boolean; header?: PollingEvent; showTime: boolean; done?: TurnDone; turnUserEventId?: string; turnSavedKey?: string }

function sameTurnDone(a: TurnDone | undefined, b: TurnDone | undefined): boolean {
  if (a === b) return true
  if (!a || !b) return false
  return a.key === b.key && a.durationNs === b.durationNs && a.at === b.at
}

function sameTurnSlot(a: TurnSlot, b: TurnSlot): boolean {
  if (a === b) return true
  return (
    a.widgetScope === b.widgetScope &&
    a.agent === b.agent &&
    a.first === b.first &&
    a.last === b.last &&
    a.header === b.header &&
    a.showTime === b.showTime &&
    a.turnUserEventId === b.turnUserEventId &&
    a.turnSavedKey === b.turnSavedKey &&
    sameTurnDone(a.done, b.done)
  )
}

function reuseTurnSlots(
  prev: { keys: string[]; slots: TurnSlot[] },
  nextKeys: string[],
  nextSlots: TurnSlot[],
): TurnSlot[] {
  if (prev.slots.length === 0 || nextSlots.length === 0) return nextSlots
  const prevByKey = new Map<string, TurnSlot>()
  for (let i = 0; i < prev.keys.length && i < prev.slots.length; i++) {
    prevByKey.set(prev.keys[i], prev.slots[i])
  }
  let identicalArray = prev.slots.length === nextSlots.length
  const out = nextSlots.map((slot, i) => {
    const candidate = prevByKey.get(nextKeys[i])
    if (candidate && sameTurnSlot(candidate, slot)) {
      if (identicalArray && prev.slots[i] !== candidate) identicalArray = false
      return candidate
    }
    identicalArray = false
    return slot
  })
  return identicalArray ? prev.slots : out
}

// Agent turns share one clock: the first turn, and any turn more than this
// long after the previous labelled one. User rows always carry their own
// time next to the delivery receipt.
const TIME_LABEL_GAP_MS = 5 * 60 * 1000

function itemTime(item: TranscriptRenderItem | undefined): number {
  if (!item || item.kind === 'live') return NaN
  const event = item.kind === 'event' ? item.event : item.events[0]
  if (!event) return NaN
  const payload = transcriptEventPayload(event)
  return Date.parse(event.timestamp || (typeof payload.timestamp === 'string' ? payload.timestamp : ''))
}

function isUserItem(item: TranscriptRenderItem | undefined): boolean {
  return item?.kind === 'message_group' || (item?.kind === 'event' && item.event.type === 'user_message')
}

function isQueuedUserItem(
  item: TranscriptRenderItem | undefined,
  queuedMessages?: Record<string, PendingQueuedMessage>,
): boolean {
  if (!item || item.kind !== 'event' || item.event.type !== 'user_message') return false
  const payload = transcriptEventPayload(item.event)
  const metadata = payload.metadata && typeof payload.metadata === 'object'
    ? payload.metadata as Record<string, unknown>
    : undefined
  if (!metadata) return false
  if (deliveryTickState(metadata) === 'queued') return true
  if (queuedMessageDelivered(metadata)) return false
  const clientId = typeof metadata.client_message_id === 'string' ? metadata.client_message_id : ''
  const queued = clientId ? queuedMessages?.[clientId] : undefined
  return Boolean(queued && !queued.started)
}

function buildTurnSlots(data: TranscriptRenderItem[]): TurnSlot[] {
  const slots: TurnSlot[] = []
  let inTurn = false
  let userKey = 'initial'
  let currentTurnUserEventId: string | undefined
  let currentTurnSavedKey: string | undefined
  let replyIndex = 0
  let lastLabelled = NaN
  const decideTime = (item: TranscriptRenderItem): boolean => {
    const at = itemTime(item)
    if (!Number.isFinite(at)) return false
    if (Number.isFinite(lastLabelled) && at - lastLabelled < TIME_LABEL_GAP_MS) return false
    lastLabelled = at
    return true
  }
  data.forEach((item, index) => {
    if (isUserItem(item)) {
      inTurn = false
      userKey = item.key
      replyIndex = 0
      currentTurnUserEventId = undefined
      currentTurnSavedKey = undefined
      if (item.kind === 'event' && item.event.type === 'user_message') {
        const payload = transcriptEventPayload(item.event)
        const metadata = payload.metadata && typeof payload.metadata === 'object'
          ? payload.metadata as Record<string, unknown>
          : undefined
        const isTeamPair = metadata?.source === 'team_pair'
        if (!isTeamPair && metadata?.provisional !== true && item.event.id && typeof item.event.sequence === 'number' && item.event.sequence > 0) {
          currentTurnUserEventId = item.event.id
        }
        if (metadata?.source !== 'agent_message') {
          currentTurnSavedKey = stableUserMessageSavedKey(item.event.id, metadata, item.key) || undefined
        }
      }
      // User rows always show their time; still advance the label clock so
      // agent-turn grouping behaves exactly as before.
      decideTime(item)
      slots.push({ agent: false, first: false, last: false, showTime: item.kind !== 'live' })
      return
    }
    const first = !inTurn
    inTurn = true
    // A live message and its canonical reply occupy the same reply position.
    // Event/virtual-list keys differ, but the reader's disclosure choice does not.
    const widgetScope = `${userKey}:reply:${replyIndex}`
    if (item.kind === 'event' && isAgentResponseEvent(item.event)) replyIndex++
    const next = data[index + 1]
    slots.push({ widgetScope, agent: true, first, last: !next || isUserItem(next), showTime: first && decideTime(item), turnUserEventId: currentTurnUserEventId, turnSavedKey: currentTurnSavedKey })
  })
  // The header carries the turn's reply metadata (turn, duration, time): the
  // turn's first reply, or its first event while there is no reply yet.
  slots.forEach((slot, index) => {
    if (!slot.first) return
    for (let j = index; j < data.length && slots[j]?.agent; j++) {
      const item = data[j]
      if (item.kind === 'event' && isAgentResponseEvent(item.event)) {
        slot.header = item.event
        return
      }
    }
    const item = data[index]
    slot.header = item.kind === 'event' ? item.event : item.kind === 'live' ? undefined : item.events[0]
  })
  // The turn's closing summary: the last reply of the block, with the server's own duration and finish time.
  slots.forEach((slot, index) => {
    if (!slot.agent || !slot.last) return
    for (let j = index; j >= 0 && slots[j]?.agent; j--) {
      const item = data[j]
      if (item.kind === 'event' && isAgentResponseEvent(item.event)) {
        const payload = transcriptEventPayload(item.event)
        // Restored narration is progress, even when it uses the reply event shape.
        if (payload.restored_intermediate_update === true) continue
        const at = item.event.timestamp || (typeof payload.timestamp === 'string' ? payload.timestamp : '')
        if (at && Number.isFinite(Date.parse(at))) {
          slot.done = { key: item.event.id || at, durationNs: typeof payload.duration === 'number' && payload.duration > 0 ? payload.duration : 0, at }
        }
        return
      }
      if (slots[j]?.first) return
    }
  })
  return slots
}

const ASSISTANT_ARTIFACT_KEYS = ['content', 'final_result', 'result'] as const

const AssistantTranscriptMessage: React.FC<{ event: PollingEvent; content: string; timestamp: string; label?: string; icon?: React.ReactNode; framed?: boolean; turnUserEventId?: string; turnSavedKey?: string }> = ({ event, content, timestamp, label = 'Agent', icon, framed = true, turnUserEventId, turnSavedKey }) => {
  const artifact = useMemo(() => typeof event.reply_remainder === 'string' ? null : chatArtifactRef(event), [event])
  const nativeBlock = Boolean((transcriptEventPayload(event).metadata as Record<string, unknown> | undefined)?.assistant_block_id)
  const full = useChatArtifactText(artifact, ASSISTANT_ARTIFACT_KEYS)
  const turnActions = useContext(UserMessageTurnActionsContext)
  const openContextMenu = useContext(MessageContextMenuContext)
  const bodyRef = useRef<HTMLDivElement>(null)
  const [forkingThis, setForkingThis] = useState(false)
  const rawMarkdown = full.text || content
  const canFork = Boolean(turnUserEventId && turnActions?.forkFromMessage)
  const canSave = Boolean(turnActions?.canSave && turnSavedKey)
  const isSaved = Boolean(canSave && turnSavedKey && turnActions?.savedPoints.has(turnSavedKey))

  const handleFork = async () => {
    if (!canFork || !turnUserEventId || !turnActions?.forkFromMessage || turnActions.forkingFromMessage || forkingThis) return
    setForkingThis(true)
    try {
      await turnActions.forkFromMessage(turnUserEventId)
    } finally {
      setForkingThis(false)
    }
  }

  const handleContextMenu = (ev: React.MouseEvent<HTMLElement>) => {
    if (!openContextMenu || shouldBypassMessageContextMenu(ev)) return
    const selected = selectedTextWithin(ev.currentTarget)
    const quoteTabId = turnActions?.quoteTabId
    const plainText = (bodyRef.current?.innerText?.trim() || markdownToPlainText(rawMarkdown) || rawMarkdown).trim()
    const items: MessageContextMenuEntry[] = []
    if (selected) {
      items.push({ kind: 'item', id: 'copy-selection', label: 'Copy selection', onSelect: () => { void copyTextToClipboard(selected) } })
      if (quoteTabId) {
        items.push({ kind: 'item', id: 'quote-selection', label: 'Quote selection', onSelect: () => { quoteIntoComposer(quoteTabId, selected) } })
      }
      items.push({ kind: 'separator', id: 'sep-selection' })
    }
    if (rawMarkdown.trim()) {
      items.push({ kind: 'item', id: 'copy', label: 'Copy message', onSelect: () => { void copyTextToClipboard(plainText) } })
      items.push({ kind: 'item', id: 'copy-markdown', label: 'Copy message as Markdown', onSelect: () => { void copyTextToClipboard(rawMarkdown) } })
    }
    if (rawMarkdown.trim() && quoteTabId) {
      if (items.length > 0) items.push({ kind: 'separator', id: 'sep-quote' })
      items.push({ kind: 'item', id: 'attach-context', label: 'Attach message as context', onSelect: () => { quoteIntoComposer(quoteTabId, plainText) } })
    }
    const turnItems: MessageContextMenuEntry[] = []
    if (canFork) {
      turnItems.push({
        kind: 'item',
        id: 'fork',
        label: forkingThis ? 'Forking…' : 'Fork from here',
        description: 'Starts a new chat, keeps this one',
        disabled: Boolean(turnActions?.forkingFromMessage || forkingThis),
        onSelect: handleFork,
      })
    }
    if (canSave && turnSavedKey) {
      turnItems.push({
        kind: 'item',
        id: 'save-point',
        label: isSaved ? 'Remove saved point' : 'Save point',
        onSelect: () => { turnActions?.toggleSavePoint(turnSavedKey) },
      })
    }
    if (turnItems.length > 0) {
      if (items.length > 0) items.push({ kind: 'separator', id: 'sep-turn' })
      items.push(...turnItems)
    }
    if (items.length === 0) return
    ev.preventDefault()
    openContextMenu({ x: ev.clientX, y: ev.clientY, items })
  }

  return (
    <article data-testid={TID.CHAT_MESSAGE} data-role="assistant" data-theme-message-role="assistant" onContextMenu={handleContextMenu} className={framed ? `my-4 ${AGENT_BLOCK_CLASS}` : nativeBlock ? NATIVE_PROSE_CLASS : 'py-1'}>
      {framed && <AssistantTurnHeader event={event} timestamp={timestamp} label={label} icon={icon} />}
      <div ref={bodyRef} className="[&_li]:!text-[length:calc(14px*var(--chat-scale,1))] [&_p]:!text-[length:calc(14px*var(--chat-scale,1))] [&_li]:!leading-[calc(24px*var(--chat-scale,1))] [&_p]:!leading-[calc(24px*var(--chat-scale,1))]">
        <ConversationMarkdownRenderer content={rawMarkdown} framed={false} maxHeight="none" copyableCode />
      </div>
      {artifact && !full.text && (
        <ShowFullContentButton ref_={artifact} loading={full.loading} error={full.error} onLoad={() => { void full.load() }} label="Show full response" />
      )}
    </article>
  )
}


const TurnFailureMessage: React.FC<{ sessionId: string; eventId: string; failure: ReturnType<typeof normalizeProductChatFailure>; timestamp: string; onRetry?: () => void | Promise<void>; latestFailure?: boolean }> = ({ failure, timestamp, onRetry, sessionId, eventId, latestFailure = true }) => {
  const [open, setOpen] = useState(false)
  const [retrying, setRetrying] = useState(false)
  // A cancel is something the person did, not a fault: one quiet line, not a full error card.
  if (failure.code === 'cancelled') {
    return (
      <div data-testid={TID.CHAT_ERROR_CARD} data-kind={failure.code} className="my-1 flex items-center gap-2 text-[11px] text-muted-foreground">
        <XCircle className="h-3 w-3 shrink-0" />
        <span>{failure.title}</span>
        {timestamp && <span className="tabular-nums">{timestamp}</span>}
        {failure.retryable && onRetry && (
          <button
            type="button"
            disabled={retrying}
            className="underline-offset-2 hover:text-foreground hover:underline disabled:opacity-50"
            onClick={async () => {
              setRetrying(true)
              try { await onRetry() } finally { setRetrying(false) }
            }}
          >
            {retrying ? 'Retrying…' : 'Retry'}
          </button>
        )}
      </div>
    )
  }
  const hardError = !failure.retryable && failure.code !== 'delivery_uncertain'
  // Retry is on every failed reply (owner 8 Dec: a dropped connection came back as "model not available"), except
  // when it isn't known whether the message arrived: sending it again could run it twice.
  const canRetry = Boolean(onRetry) && failure.code !== 'delivery_uncertain'
  return (
    <article data-testid={TID.CHAT_ERROR_CARD} data-kind={failure.code} className="my-2 rounded-lg border border-border/70 bg-muted/30 px-3 py-2">
      <div className="flex items-start gap-2.5">
        <AlertCircle className={`mt-0.5 h-3.5 w-3.5 shrink-0 ${hardError ? 'text-destructive/75' : 'text-warning/80'}`} />
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-baseline gap-x-2 text-[length:calc(12.5px*var(--chat-scale,1))] leading-snug">
            <span className="font-medium text-foreground">{failure.title}</span>
            {failure.message && <span className="text-muted-foreground">{failure.message}</span>}
            {timestamp && <span className="ml-auto shrink-0 text-[10px] tabular-nums text-muted-foreground">{timestamp}</span>}
          </div>
          {latestFailure && failure.code === 'quota_exhausted' && <UsageLimitRecoveryNotice sessionId={sessionId} eventId={eventId} />}
          {latestFailure && failure.code === 'model_capacity' && <CapacityHandoffNotice sessionId={sessionId} eventId={eventId} />}
          {(failure.actionUrl || canRetry || failure.technicalDetails) && (
            <div className="mt-1.5 flex flex-wrap items-center gap-x-2.5 gap-y-1">
              {canRetry && onRetry && (
                <button
                  type="button"
                  disabled={retrying}
                  className="inline-flex items-center gap-1 rounded-md border border-border bg-background/70 px-2 py-0.5 text-[11px] font-medium text-foreground transition-colors hover:bg-muted disabled:opacity-50"
                  onClick={async () => {
                    setRetrying(true)
                    try { await onRetry() } finally { setRetrying(false) }
                  }}
                >
                  <RotateCcw className="h-3 w-3" />
                  {retrying ? 'Retrying…' : failure.code === 'model_capacity' ? 'Try again' : 'Retry'}
                </button>
              )}
              {failure.actionUrl && (
                <a
                  href={failure.actionUrl}
                  target="_blank"
                  rel="noreferrer"
                  className="inline-flex rounded-md border border-border bg-background/70 px-2 py-0.5 text-[11px] font-medium text-foreground hover:bg-muted"
                >
                  {failure.actionLabel || 'Open provider'}
                </a>
              )}
              {failure.technicalDetails && (
                <button
                  type="button"
                  onClick={() => setOpen(value => !value)}
                  aria-expanded={open}
                  className="inline-flex items-center gap-0.5 text-[11px] text-muted-foreground transition-colors hover:text-foreground"
                >
                  {open ? <ChevronDown className="h-3 w-3" /> : <ChevronRight className="h-3 w-3" />}
                  Details
                </button>
              )}
            </div>
          )}
          {failure.technicalDetails && open && (
            <pre className="mt-2 max-h-40 overflow-auto whitespace-pre-wrap break-words rounded-md border border-border/60 bg-background/60 p-2 text-[10px] leading-relaxed text-muted-foreground">{failure.technicalDetails}</pre>
          )}
        </div>
      </div>
    </article>
  )
}

const InternalActivityEvent: React.FC<{ title: string; content: string; timestamp: string }> = ({ title, content, timestamp }) => {
  const [open, setOpen] = useState(false)
  return (
    <div data-theme-message-role="system" data-testid="terminal-clear-system-activity" className="my-3 border-y border-border/60 py-2">
      <button
        type="button"
        onClick={() => setOpen(value => !value)}
        aria-expanded={open}
        className="flex w-full items-center gap-2 text-left text-[11px] text-muted-foreground transition-colors hover:text-foreground"
      >
        <CircleDashed className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
        <span className="truncate">Automation update · {title}</span>
        {timestamp && <span className="ml-auto shrink-0 tabular-nums text-muted-foreground">{timestamp}</span>}
        {open ? <ChevronDown className="h-3.5 w-3.5 shrink-0" /> : <ChevronRight className="h-3.5 w-3.5 shrink-0" />}
      </button>
      {open && (
        // These are agent-written notes — headings, bullets, bold, inline code.
        // A <pre> showed the raw markup: "### Close-out", "**step-x**", stray
        // backticks. Render it the way the same text renders in a reply.
        <div className="mt-2 max-h-56 overflow-auto rounded-lg bg-muted/60 p-3 [&_li]:!text-[12px] [&_p]:!text-[12px]">
          <ConversationMarkdownRenderer content={content} framed={false} maxHeight="none" copyableCode />
        </div>
      )}
    </div>
  )
}

const PresentationActivityEvent: React.FC<{ label: string; title: string; destination: string; detail: string; timestamp: string }> = ({ label, title, destination, detail, timestamp }) => (
  // Token-driven so it reads on light and dark products alike: the earlier
  // violet-on-violet palette hid the title on a light surface.
  <div data-testid="terminal-clear-presentation-activity" className="my-3 rounded-lg border border-border/60 bg-muted/40 px-3 py-2">
    <div className="flex items-center gap-2 text-[11px] text-muted-foreground">
      <CircleDashed className="h-3.5 w-3.5 shrink-0 text-primary/70" />
      <span className="truncate"><span className="font-medium text-foreground/85">{label}</span> · <span className="text-foreground">{title}</span></span>
      <span className="hidden shrink-0 sm:inline">{detail} in {destination}</span>
      {timestamp && <span className="ml-auto shrink-0 tabular-nums">{timestamp}</span>}
    </div>
  </div>
)

// Running a step, the workflow, or an evaluation is the headline action of a
// workflow turn, so it gets the same compact activity row a presentation gets
// rather than disappearing into a collapsed "N tool calls" chip.
const RunActivityEvent: React.FC<{ label: string; target: string; state: 'starting' | 'started' | 'reviewing' | 'failed'; timestamp: string; event: PollingEvent }> = ({ label, target, state, timestamp, event }) => (
  <div data-testid="terminal-clear-run-activity" className="my-3 rounded-lg border border-border/60 bg-muted/40 px-3 py-2">
    <div className="flex items-center gap-2 text-[11px] text-muted-foreground">
      {state === 'failed'
        ? <CircleDashed className="h-3.5 w-3.5 shrink-0 text-red-500" aria-hidden="true" />
        : <CircleDashed className="h-3.5 w-3.5 shrink-0 text-primary/70" aria-hidden="true" />}
      <span className="truncate">
        <span className="font-medium text-foreground/85">{label}</span>
        {target && <> · <span className="text-foreground">{target}</span></>}
      </span>
      <span className="hidden shrink-0 sm:inline">
        {state === 'failed' ? 'could not start' : state === 'reviewing' ? 'step waiting' : state === 'starting' ? 'requested' : 'started'}
      </span>
      {timestamp && <span className="ml-auto shrink-0 tabular-nums">{timestamp}</span>}
      <RunInspectionButton event={event} />
    </div>
  </div>
)

const BackgroundCommandContext = createContext<boolean>(false)
const BACKGROUND_COMMAND_DELAY_MS = 30_000
const NATIVE_CLAUDE_SERVERS = new Set(['', 'claude-code', 'cli'])

function isNativeForegroundBash(pair: PairedToolCall): boolean {
  if (pair.status !== 'running' || pair.liveOutput?.stopId || !pair.callId) return false
  if (pair.name.trim().toLowerCase() !== 'bash') return false
  const server = (pair.server || '').trim().toLowerCase()
  if (!NATIVE_CLAUDE_SERVERS.has(server)) return false
  if (pair.args) {
    try {
      const parsed = JSON.parse(pair.args) as Record<string, unknown>
      if (parsed && typeof parsed === 'object' && parsed.run_in_background === true) return false
    } catch {
      // Ignore partial or non-JSON args while streaming.
    }
  }
  return true
}

function parseCommandStartedAt(raw?: string): number | null {
  if (!raw || raw.startsWith('0001-')) return null
  const parsed = Date.parse(raw)
  return Number.isFinite(parsed) && parsed > 0 ? parsed : null
}

function backgroundableCommandTarget(pairs: PairedToolCall[]): { sessionId: string; toolCallId: string; startedAt: number | null } | null {
  const current = [...pairs].reverse().find(isNativeForegroundBash)
  if (!current || !current.callId) return null
  const sessionId = current.events.find(event => event.session_id)?.session_id
  if (!sessionId) return null
  const startedAt = parseCommandStartedAt(current.events[0]?.timestamp)
  return { sessionId, toolCallId: current.callId, startedAt }
}

function useBackgroundCommandReady(toolCallId: string | null, startedAt: number | null): boolean {
  const firstSeenRef = useRef<{ id: string; at: number } | null>(null)
  if (toolCallId && startedAt === null) {
    if (!firstSeenRef.current || firstSeenRef.current.id !== toolCallId) {
      firstSeenRef.current = { id: toolCallId, at: Date.now() }
    }
  } else if (!toolCallId || (firstSeenRef.current && firstSeenRef.current.id !== toolCallId)) {
    firstSeenRef.current = null
  }
  const effectiveStart = toolCallId
    ? (startedAt ?? firstSeenRef.current?.at ?? Date.now())
    : null

  const [readyForId, setReadyForId] = useState<string | null>(() =>
    toolCallId && effectiveStart !== null && Date.now() - effectiveStart >= BACKGROUND_COMMAND_DELAY_MS
      ? toolCallId
      : null,
  )
  useEffect(() => {
    if (!toolCallId || effectiveStart === null) {
      setReadyForId(null)
      return
    }
    const remaining = BACKGROUND_COMMAND_DELAY_MS - (Date.now() - effectiveStart)
    if (remaining <= 0) {
      setReadyForId(toolCallId)
      return
    }
    setReadyForId(null)
    const timer = window.setTimeout(() => setReadyForId(toolCallId), remaining)
    return () => window.clearTimeout(timer)
  }, [toolCallId, effectiveStart])
  if (!toolCallId || effectiveStart === null) return false
  return readyForId === toolCallId || Date.now() - effectiveStart >= BACKGROUND_COMMAND_DELAY_MS
}

// Moves one running foreground command to the background (#7099).
const BackgroundCommandButton: React.FC<{ sessionId: string; toolCallId: string }> = ({ sessionId, toolCallId }) => {
  const [state, setState] = useState<'ready' | 'moving' | 'failed'>('ready')
  const move = (e: React.MouseEvent) => {
    e.stopPropagation()
    if (state === 'moving') return
    setState('moving')
    agentApi.backgroundSessionCommand(sessionId, toolCallId).then(
      () => {
        setState('ready')
        useChatStore.getState().addToast('Moved to background', 'info')
      },
      () => setState('failed'),
    )
  }
  if (state === 'failed') {
    return (
      <span className="ml-1 inline-flex flex-wrap items-center gap-1.5 text-[11px] text-destructive" data-testid="background-command-error">
        <span>Couldn’t move that command to the background. Press ⌘↵ to queue your message, or Stop to end it.</span>
        <button type="button" onClick={move} className="shrink-0 rounded border border-border bg-card px-1.5 py-0.5 text-[10px] text-foreground hover:bg-muted">
          Try again
        </button>
      </span>
    )
  }
  return (
    <button
      type="button"
      onClick={move}
      disabled={state === 'moving'}
      data-testid="move-to-background-button"
      title="Move this command to the background (Ctrl+B)"
      className="ml-1 inline-flex shrink-0 items-center gap-1 rounded border border-border bg-card px-1.5 py-0.5 text-[10px] leading-4 text-foreground hover:bg-muted disabled:opacity-60"
    >
      <ArrowUpRight className="h-3 w-3 shrink-0" aria-hidden="true" />
      <span>{state === 'moving' ? 'Moving…' : 'Move to background'}</span>
      <span className="hidden text-[9px] text-muted-foreground sm:inline">⌃B</span>
    </button>
  )
}

const RunningCommandBackgroundAction: React.FC<{ pairs: PairedToolCall[]; running: boolean }> = ({ pairs, running }) => {
  const canBackground = useContext(BackgroundCommandContext)
  const target = running && canBackground ? backgroundableCommandTarget(pairs) : null
  const ready = useBackgroundCommandReady(target ? target.toolCallId : null, target ? target.startedAt : null)
  if (!target || !ready) return null
  return <BackgroundCommandButton sessionId={target.sessionId} toolCallId={target.toolCallId} />
}

const TOOL_ARTIFACT_KEYS = ['result', 'output', 'error'] as const

const ToolCallCard: React.FC<{ pair: PairedToolCall; row?: boolean; live?: boolean }> = ({ pair, row = false, live = false }) => {
  const [open, toggleOpen] = useDisclosure(`tool:${pair.key}`)
  const artifact = useMemo(() => {
    for (const event of pair.events) {
      const ref = chatArtifactRef(event)
      if (ref) return ref
    }
    return null
  }, [pair.events])
  const fullOutput = useChatArtifactText(artifact, TOOL_ARTIFACT_KEYS)
  const hasDetail = Boolean(pair.args || pair.result)
  const resultFormatting = useMemo(
    () => pair.result ? formatToolCallResult(pair.result) : null,
    [pair.result],
  )
  const displayStatus = resultFormatting?.isError ? 'error' : pair.status

  const mark = displayStatus === 'error' ? '✗' : displayStatus === 'ok' ? '✓' : '⋯'
  const markClass =
    displayStatus === 'error' ? 'text-red-400' : displayStatus === 'ok' ? 'text-emerald-400' : 'text-muted-foreground'
  // Shared formatter rather than a local one: the local copy assumed milliseconds
  // while the wire value is nanoseconds, and it had no minutes branch, so long
  // calls printed absurd second counts.
  const duration =
    pair.durationNs != null && pair.durationNs > 0 ? formatDurationCompact(pair.durationNs) : null
  // The server says when a command runs on its own and how to stop it (#3131).
  const liveStop = pair.liveOutput?.done ? undefined : pair.liveOutput?.stopId
  const sessionId = pair.events.find(event => event.session_id)?.session_id
  // A Codex helper agent shows as its spawnAgent step; Open shows its own conversation, live (#3132).
  const helperCallId = pair.name === 'spawnAgent' && sessionId ? pair.callId : undefined
  const [helperOpen, setHelperOpen] = useState(false)
  // The line says what the step did in plain words (#3307); the tool's own name stays in its details.
  const step = useMemo(() => stepOf(pair), [pair])
  const StepIcon = STEP_ICONS[step.kind]

  return (
    <div
      data-theme-surface="tool" data-theme-tool-state={displayStatus}
      data-testid="terminal-clear-tool-call"
      className={row ? 'border-b border-border/60 last:border-b-0' : `rounded border ${
        displayStatus === 'error'
          ? 'border-red-300/70 bg-red-50/70 dark:border-red-900/80 dark:bg-red-950/20'
          : 'border-border/70 bg-card'
      }`}
    >
      <div className="flex items-center">
      <button
        type="button"
        onClick={toggleOpen}
        aria-expanded={open}
        className="flex w-full items-center gap-2 px-2 py-1.5 text-left text-xs hover:bg-muted/60"
      >
        {displayStatus === 'ok' ? <StepIcon className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" /> : <span role={displayStatus==='running' ? 'img' : undefined} aria-label={displayStatus==='running' ? 'Tool running' : undefined} className={`shrink-0 font-mono ${markClass}`}>{mark}</span>}
        <span title={pair.name} className={`min-w-0 truncate ${displayStatus === 'error' ? 'text-red-700 dark:text-red-300' : 'text-foreground'}`}>{displayStatus === 'running' ? `${step.live}…` : step.done}</span>
        {!row && pair.server && !/^api[-_]bridge$/.test(pair.server) && (
          <span className="shrink-0 rounded bg-muted px-1.5 py-0.5 text-[10px] text-muted-foreground">
            {pair.server}
          </span>
        )}
        {duration && <span className="shrink-0 tabular-nums text-[10px] text-muted-foreground">{duration}</span>}
        {displayStatus === 'error' && (
          <span className="shrink-0 rounded bg-red-100/80 px-1.5 py-0.5 text-[10px] text-red-700 dark:bg-red-950 dark:text-red-300">
            failed
          </span>
        )}
        {liveStop && (
          <span className="shrink-0 rounded bg-muted px-1.5 py-0.5 text-[10px] text-muted-foreground">still running</span>
        )}
        {open
          ? <ChevronDown className="ml-auto h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-label="Hide tool details" />
          : <ChevronRight className="ml-auto h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-label="Show tool details" />}
      </button>
      {liveStop && sessionId && <StopCommandButton sessionId={sessionId} stopId={liveStop} />}
      {!liveStop && live && displayStatus === 'running' && <RunningCommandBackgroundAction pairs={[pair]} running />}
      {helperCallId && <button type="button" onClick={() => setHelperOpen(true)} className="mr-1 shrink-0 rounded px-2 py-1 text-[11px] text-primary hover:bg-muted">Open</button>}
      </div>
      {helperOpen && helperCallId && sessionId && <SubagentChatPanel sessionId={sessionId} toolCallId={helperCallId} title="Helper agent" onClose={() => setHelperOpen(false)} />}

      {open && (
        <div className="space-y-2 border-t border-border/70 px-2 py-2">
          <p className="text-[10px] text-muted-foreground">Tool: <span className="font-mono">{pair.name}</span>{pair.server && !/^api[-_]bridge$/.test(pair.server) ? ` · ${pair.server}` : ''}</p>
          {pair.args && <ToolCallField label={row ? 'Input' : 'Arguments'} value={pair.args} />}
          {(fullOutput.text || pair.result) && <ToolCallField label="Output" value={fullOutput.text || pair.result || ''} />}
          {pair.liveOutput?.text && (
            <LiveOutputField output={pair.liveOutput} />
          )}
          {artifact && !fullOutput.text && (
            <ShowFullContentButton ref_={artifact} loading={fullOutput.loading} error={fullOutput.error} onLoad={() => { void fullOutput.load() }} label="Load full output" />
          )}
          {!hasDetail && (
            <p className="text-[11px] leading-5 text-muted-foreground">
              This coding-CLI call did not retain its arguments or output. New calls will include them once the bridge trace update is running.
            </p>
          )}
        </div>
      )}
    </div>
  )
}

// A command that outlived its reply: its output so far, newest at the end.
const LiveOutputField: React.FC<{ output: LiveToolOutput }> = ({ output }) => (
  <div className="min-w-0" data-testid="tool-live-output">
    <div className="mb-0.5 text-[10px] font-medium uppercase tracking-wide text-muted-foreground">
      {output.done ? 'Last output' : 'Output so far'}
    </div>
    {output.dropped && <p className="text-[10px] text-muted-foreground">Earlier output is not shown.</p>}
    <pre className="max-h-64 overflow-auto whitespace-pre-wrap rounded bg-muted/50 p-1.5 font-mono text-[11px] text-foreground">{output.text}</pre>
  </div>
)

// Stops one command that runs on its own, through the chat's background-work Stop.
const StopCommandButton: React.FC<{ sessionId: string; stopId: string }> = ({ sessionId, stopId }) => {
  const [state, setState] = useState<'ready' | 'stopping' | 'failed'>('ready')
  const stop = () => {
    setState('stopping')
    agentApi.stopSessionBackgroundWork(sessionId, stopId).then(() => setState('ready'), () => setState('failed'))
  }
  return (
    <button type="button" onClick={stop} disabled={state === 'stopping'}
      className="mr-1 shrink-0 rounded border border-border px-1.5 py-0.5 text-[10px] text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-60">
      {state === 'stopping' ? 'Stopping…' : state === 'failed' ? 'Could not stop. Try again' : 'Stop'}
    </button>
  )
}

// Long args/results must scroll INSIDE their own box. Letting them size the
// card is what broke scrolling once a tool was opened: a multi-KB result grew
// the row past the viewport and took the transcript's scroll with it.
const ToolCallField: React.FC<{ label: string; value: string }> = ({ label, value }) => {
  const [full, setFull] = useState(false)
  const formatted = useMemo(
    () => label === 'Arguments' || label === 'Input' ? formatToolCallArguments(value) : formatToolCallResult(value),
    [label, value],
  )
  const isLong = formatted.text.length > PREVIEW_LIMIT
  const shown = full || !isLong ? formatted.text : `${formatted.text.slice(0, PREVIEW_LIMIT)}…`
  return (
    <div className="min-w-0">
      <div className="mb-0.5 flex items-center gap-1.5 text-[10px] font-medium uppercase tracking-wide text-muted-foreground">
        <span>{label}</span>
        {formatted.format !== 'text' && (
          <span className="rounded bg-muted px-1 py-0.5 text-[9px] tracking-normal text-muted-foreground">
            {formatted.format}
          </span>
        )}
        {formatted.isError && (
          <span className="rounded bg-red-100 px-1 py-0.5 text-[9px] tracking-normal text-red-700 dark:bg-red-950 dark:text-red-300">
            error
          </span>
        )}
      </div>
      <pre className={`max-h-64 overflow-auto whitespace-pre-wrap break-words rounded border p-2 text-[11px] leading-5 ${
        formatted.isError
          ? 'border-red-200 bg-red-50 text-red-800 dark:border-red-900/70 dark:bg-red-950/30 dark:text-red-200'
          : 'border-border/60 bg-muted/40 text-foreground/90'
      }`}>
        {shown}
      </pre>
      {isLong && (
        <button
          type="button"
          onClick={() => setFull(prev => !prev)}
          className="mt-1 text-[10px] text-muted-foreground hover:text-foreground"
        >
          {full ? 'Show less' : `Show all (${formatted.text.length.toLocaleString()} chars)`}
        </button>
      )}
    </div>
  )
}

// Bold-headed provider summaries use the existing thinking disclosure. Other
// supplied thinking keeps its current Show thinking presentation.
// Execution inspectors retain their recorded-event disclosure.
const ThinkingBatch = memo(function ThinkingBatch({ item, live, showText = false }: { item: Extract<TranscriptItem, { kind: 'thinking' }>; live: boolean; showText?: boolean }) {
  const [expanded, toggle] = useDisclosure(`thinking:${item.key}`, false)
  const summary = item.assistantUpdate ? null : thinkingSummary(item.text)
  const hasText = Boolean((summary ? summary.body : item.text).trim())

  if (item.assistantUpdate) {
    return (
      <div data-testid="terminal-assistant-update" className="my-2 text-foreground">
        <ConversationMarkdownRenderer content={item.text} framed={false} maxHeight="none" copyableCode />
      </div>
    )
  }

  if (showText && !summary) {
    return hasText ? (
      <p
        data-testid="terminal-clear-thinking-batch-content"
        data-theme-surface="thinking"
        className="my-2 whitespace-pre-wrap break-words text-sm leading-relaxed text-muted-foreground"
      >
        {item.text}
      </p>
    ) : null
  }

  return (
    <div data-testid="terminal-clear-thinking-batch" data-theme-surface="thinking" className="my-1">
      <button
        type="button"
        onClick={hasText ? toggle : undefined}
        aria-expanded={hasText ? expanded : undefined}
        data-testid="terminal-clear-thinking-batch-toggle"
        className="flex items-center gap-1 py-1 text-left text-[11px] text-muted-foreground transition-colors hover:text-foreground"
      >
        <span>Thinking{live ? <span aria-hidden="true" className="aw-thinking-dots inline-block w-4 text-left" /> : null}</span>
        {summary && <span className="min-w-0 truncate">· {summary.title}</span>}
        {hasText && (expanded
          ? <ChevronDown className="h-3 w-3 shrink-0" />
          : <ChevronRight className="h-3 w-3 shrink-0" />)}
      </button>
      {hasText && expanded && (
        <div
          data-testid="terminal-clear-thinking-batch-content"
          className="mt-1 whitespace-pre-wrap break-words border-l border-border pl-3 text-xs leading-5 text-muted-foreground"
        >
          {summary ? <ConversationMarkdownRenderer content={summary.body} framed={false} maxHeight="none" /> : item.text}
        </div>
      )}
    </div>
  )
})

function workingDuration(steps: WorkingStep[]): string {
  const times = steps.flatMap(step => step.events).map(event => Date.parse(event.timestamp || '')).filter(Number.isFinite)
  if (times.length < 2) return ''
  const seconds = Math.round((Math.max(...times) - Math.min(...times)) / 1000)
  if (seconds < 1) return ''
  return seconds < 60 ? `${seconds}s` : `${Math.floor(seconds / 60)}m ${seconds % 60}s`
}

// One closed row for all the steps between two replies; opening it lists every step in order.
const WorkingGroup = memo(function WorkingGroup({ item, live, phase, toolLayout }: { item: Extract<TranscriptRenderItem, { kind: 'working' }>; live: boolean; phase?: TurnPhase; toolLayout?: 'grouped' | 'rows' }) {
  const [expanded, toggle] = useDisclosure(item.key, false)
  const tools = item.steps.reduce((sum, step) => sum + (step.kind === 'tools' ? step.toolCount : 0), 0)
  const duration = workingDuration(item.steps)
  const pairs = useMemo(() => pairToolCalls(item.events), [item.events])
  const completed = pairs.every(tool => tool.status !== 'running')
  const summary = tools ? `${tools} ${tools === 1 ? 'step' : 'steps'}` : ''
  const label = live ? phase?.text || 'Working' : completed && duration ? `Worked for ${duration}` : 'Activity'
  return (
    <div data-testid="terminal-working-group" data-theme-turn-live={live ? "true" : "false"} className="my-1">
      <div className="flex flex-wrap items-center gap-1">
        <button
          type="button"
          onClick={toggle}
          aria-expanded={expanded}
          className="flex items-center gap-1 py-1 text-left text-[11px] text-muted-foreground transition-colors hover:text-foreground"
        >
          <span>{label}</span>{live && <LoadingIndicator className="h-3 w-3" />}
          {summary && <span>· {summary}</span>}
          {expanded ? <ChevronDown className="h-3 w-3 shrink-0" /> : <ChevronRight className="h-3 w-3 shrink-0" />}
        </button>
        {!expanded && <RunningCommandBackgroundAction pairs={pairs} running={live} />}
      </div>
      {expanded && (
        <div data-testid="terminal-working-group-steps" className="mt-1 border-l border-border pl-3">
          {item.steps.map((step, index) => step.kind === 'thinking'
            ? <ThinkingBatch key={step.key} item={step} live={live && index === item.steps.length - 1} />
            : <ToolBatch key={step.key} item={step} toolLayout={toolLayout} live={live} />)}
        </div>
      )}
    </div>
  )
})

// A web search is something the reader wants to see (what was looked up, what
// came back), so it gets its own collapsed card instead of hiding inside the
// "N tool calls" chip. The other calls keep their chip, split around the
// searches so the order of what happened is preserved.
type ToolBatchSegment =
  | { kind: 'search'; pair: PairedToolCall }
  | { kind: 'message'; pair: PairedToolCall }
  | { kind: 'tools'; key: string; pairs: PairedToolCall[] }

function segmentToolBatch(batchKey: string, pairs: PairedToolCall[], showSearch: boolean): ToolBatchSegment[] {
  const segments: ToolBatchSegment[] = []
  for (const pair of pairs) {
    if (showSearch && isWebSearchToolCall(pair.name, pair.args)) {
      segments.push({ kind: 'search', pair })
      continue
    }
    // A message this chat sent to another agent is shown like one it receives, not hidden in the chip.
    if (isAgentMessageSendToolCall(pair.name) && parseAgentMessageSend(pair.name, pair.args, pair.result, pair.status)) {
      segments.push({ kind: 'message', pair })
      continue
    }
    const last = segments[segments.length - 1]
    if (last?.kind === 'tools') last.pairs.push(pair)
    // The first chip keeps the batch's own key so its open/closed state
    // survives from before searches were split out.
    else segments.push({ kind: 'tools', key: segments.length === 0 ? batchKey : `${batchKey}:${pair.key}`, pairs: [pair] })
  }
  return segments
}

const WebSearchCard: React.FC<{ pair: PairedToolCall }> = ({ pair }) => {
  const [open, toggleOpen] = useDisclosure(`search:${pair.key}`)
  const failed = useMemo(() => pair.status === 'error' || (pair.result ? formatToolCallResult(pair.result).isError : false), [pair.result, pair.status])
  const duration = pair.durationNs != null && pair.durationNs > 0 ? formatDurationCompact(pair.durationNs) : null
  return (
    <div data-testid="terminal-clear-web-search" className="my-1">
      <WebSearchToolCallDisplay
        name={pair.name}
        args={pair.args}
        result={pair.result}
        status={failed ? 'error' : pair.status}
        duration={duration}
        open={open}
        onToggle={toggleOpen}
      />
    </div>
  )
}

// A message this chat sent to another agent, shown like the cards for messages it receives (#8971): a send icon,
// "To <agent>", whether it went, and a one-line preview; the full text behind a click. No "You →" and no photo: the
// photo beside "You" read as "You <person> → <agent>".
const MessageSentCard: React.FC<{ pair: PairedToolCall }> = ({ pair }) => {
  const [open, toggleOpen] = useDisclosure(`sent:${pair.key}`)
  const view = useMemo(() => parseAgentMessageSend(pair.name, pair.args, pair.result, pair.status), [pair.name, pair.args, pair.result, pair.status])
  if (!view) return null
  const preview = agentInboxPreview(view.message)
  return (
    <div data-testid="terminal-clear-message-sent" className="my-1 w-[min(100%,52rem)] overflow-hidden rounded-lg border border-border/60 bg-muted/25">
      <button
        type="button"
        onClick={toggleOpen}
        aria-expanded={open}
        className="block w-full px-3 py-2 text-left transition-colors hover:bg-muted/40"
      >
        <span className="flex min-w-0 items-center gap-2 text-[11px] text-muted-foreground">
          <span aria-hidden="true" className="inline-flex h-5 w-5 shrink-0 items-center justify-center text-muted-foreground"><Send className="h-3.5 w-3.5" /></span>
          <span className="shrink-0">To</span>
          <span className="min-w-0 shrink truncate text-[12.5px] font-medium text-foreground"><AgentMessageIdentity inboxID={view.inboxID} messageID={view.messageID} sent avatar={false} fallback={sentMessageFallbackName(view)} /></span>
          <span data-testid="message-sent-state" className={`shrink-0 whitespace-nowrap ${view.failed ? 'text-red-500 dark:text-red-400' : ''}`}>· {view.state}</span>
          <ChevronDown className={`ml-auto h-3.5 w-3.5 shrink-0 transition-transform ${open ? 'rotate-180' : ''}`} />
        </span>
        {!open && preview && <span className="mt-1 line-clamp-1 pl-7 text-[length:calc(12.5px*var(--chat-scale,1))] leading-[1.45] text-muted-foreground">{preview}</span>}
      </button>
      {open && (
        <div className="max-h-56 overflow-auto border-t border-border/50 px-3.5 py-2.5 [&_li]:!text-[12px] [&_p]:!text-[12px]">
          <ConversationMarkdownRenderer content={view.message} framed={false} maxHeight="none" copyableCode />
          {view.failed && view.error && <p className="mt-2 whitespace-pre-wrap text-red-500 dark:text-red-400">{view.error}</p>}
        </div>
      )}
    </div>
  )
}

// turnWorking: the turn is still working. A step that has not ended stays live then even when thinking or reply text
// came after it: Antigravity hands a long command to the background after ten seconds and keeps thinking and writing
// while it runs, which left the running step without its "running" line and timer (#3919).
const ToolBatch = memo(function ToolBatch({ item, toolLayout, live: lastLive = false, turnWorking = false }: { item: Extract<TranscriptItem, { kind: 'tools' }>; toolLayout?: 'grouped' | 'rows'; live?: boolean; turnWorking?: boolean }) {
  const showTools = useChatDisplayStore(state => state.showTools)
  const pairs = useMemo(() => pairToolCalls(item.events), [item.events])
  const live = lastLive || (turnWorking && pairs.some(pair => pair.status === 'running'))
  const rows = toolLayout === 'rows' && showTools
  const segments = useMemo(() => segmentToolBatch(item.key, pairs, rows), [item.key, pairs, rows])
  if (!rows && segments.length === 1 && segments[0].kind === 'tools') {
    return showTools ? <ToolCallGroup pairs={pairs} toolCount={item.toolCount} live={live} /> : <WorkSummary pairs={pairs} toolCount={item.toolCount} live={live} />
  }
  return (
    <>
      {segments.map(segment => segment.kind === 'search'
        ? <WebSearchCard key={segment.pair.key} pair={segment.pair} />
        : segment.kind === 'message'
          ? <MessageSentCard key={segment.pair.key} pair={segment.pair} />
          : rows ? <div key={segment.key} data-testid="terminal-clear-tool-rows" className="my-1 border-l border-border pl-3"><StepRows pairs={segment.pairs} live={live} /></div>
          : showTools ? <ToolCallGroup key={segment.key} pairs={segment.pairs} toolCount={segment.pairs.length} live={live} /> : <WorkSummary key={segment.key} pairs={segment.pairs} toolCount={segment.pairs.length} live={live} />)}
    </>
  )
})

// Enabling Tool calls permits inspection; it never expands the transcript.
// Unmounted when disabled so turning it back on starts closed again.
const ToolCallGroup: React.FC<{ pairs: PairedToolCall[]; toolCount: number; live: boolean }> = ({ pairs, live }) => {
  const [open, setOpen] = React.useState(false)
  const running = live && pairs.some(pair => pair.status === 'running')
  return <div className="my-1" data-testid="terminal-tool-call-group" data-theme-tools-running={running ? "true" : "false"}>
    <div className="flex flex-wrap items-center gap-1">
      <button type="button" aria-expanded={open} onClick={() => setOpen(value => !value)}
        className="flex min-w-0 max-w-full items-center gap-1 py-1 text-left text-[11px] text-muted-foreground hover:text-foreground">
        <StepsHeadline pairs={pairs} running={running} />
        {open ? <ChevronDown aria-hidden="true" className="h-3 w-3" /> : <ChevronRight aria-hidden="true" className="h-3 w-3" />}
      </button>
      {!open && <RunningCommandBackgroundAction pairs={pairs} running={running} />}
    </div>
    {open && <div className="border-l border-border pl-3"><StepRows pairs={pairs} live={running} /></div>}
  </div>
}

// Tool calls off is a status, never a disclosure: old saved expansion state cannot reveal tool payloads.
// Incoming/outgoing message cards remain independent conversation content.
const WorkSummary: React.FC<{ pairs: PairedToolCall[]; toolCount: number; live: boolean }> = ({ pairs, live }) => {
  const running = live && pairs.some(pair => pair.status === 'running')
  return <div data-testid="terminal-work-summary" data-theme-tools-running={running ? "true" : "false"} className="my-1 flex min-w-0 flex-wrap items-center gap-1 py-1 text-[11px] text-muted-foreground">
    <StepsHeadline pairs={pairs} running={running} />
    <RunningCommandBackgroundAction pairs={pairs} running={running} />
  </div>
}

const STEP_ICONS: Record<StepKind, React.ComponentType<{ className?: string; 'aria-hidden'?: boolean | 'true' }>> = {
  read: FileText, edit: Pencil, create: FilePlus, run: TerminalIcon, search: Search, web: Globe, open: Globe, helper: Bot, plan: ListChecks, wait: Hourglass, other: Wrench,
}

function stepOf(pair: PairedToolCall): StepDescription {
  return describeToolStep({ name: pair.name, server: pair.server, args: pair.args, result: pair.result })
}

// Isolated 1s elapsed-seconds leaf so ticking a running step never re-renders
// StepsHeadline or re-runs describeToolStep every second (#7593).
const ElapsedSeconds = memo(function ElapsedSeconds({ startedAt }: { startedAt: number }) {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    setNow(Date.now())
    const timer = window.setInterval(() => { if (!document.hidden) setNow(Date.now()) }, 1000)
    return () => window.clearInterval(timer)
  }, [startedAt])
  return now > startedAt ? <> · {formatElapsed(now - startedAt)}</> : null
})

// The closed line of a run of steps (#3307): while working, the step running
// now and for how long; when done, what was read, changed and run.
const StepsHeadline: React.FC<{ pairs: PairedToolCall[]; running: boolean }> = memo(({ pairs, running }) => {
  const current = running ? [...pairs].reverse().find(pair => pair.status === 'running') : undefined
  const startedAt = current ? Date.parse(current.events[0]?.timestamp || '') : NaN
  if (current) {
    return (
      <span className="min-w-0 truncate">
        {stepOf(current).live}…{Number.isFinite(startedAt) ? <ElapsedSeconds startedAt={startedAt} /> : null}
      </span>
    )
  }
  // No failure count here (owner, 20 Nov): agents often retry a failed tool, so a red count alarms people
  // for nothing. A failed step is still marked in the open list.
  return <span className="min-w-0 truncate">{summarizeSteps(pairs.map(stepOf))}</span>
})

// Step lines in order; reads in a row fold into one "Read N files" line.
const StepRows: React.FC<{ pairs: PairedToolCall[]; live?: boolean }> = ({ pairs, live = false }) => {
  const runs: PairedToolCall[][] = []
  for (const pair of pairs) {
    const last = runs[runs.length - 1]
    const isRead = stepOf(pair).kind === 'read' && pair.status === 'ok'
    if (isRead && last && stepOf(last[0]).kind === 'read' && last[0].status === 'ok') last.push(pair)
    else runs.push([pair])
  }
  return <>{runs.map(run => run.length > 1
    ? <ReadRun key={run[0].key} pairs={run} />
    : <ToolCallCard key={run[0].key} pair={run[0]} row live={live} />)}</>
}

const ReadRun: React.FC<{ pairs: PairedToolCall[] }> = ({ pairs }) => {
  const [open, toggleOpen] = useDisclosure(`reads:${pairs[0].key}`)
  return <div className="border-b border-border/60 last:border-b-0">
    <button type="button" onClick={toggleOpen} aria-expanded={open}
      className="flex w-full items-center gap-2 px-2 py-1.5 text-left text-xs hover:bg-muted/60">
      <FileText className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
      <span className="min-w-0 truncate text-foreground">Read {pairs.length} files</span>
      {open ? <ChevronDown className="ml-auto h-3.5 w-3.5 shrink-0 text-muted-foreground" /> : <ChevronRight className="ml-auto h-3.5 w-3.5 shrink-0 text-muted-foreground" />}
    </button>
    {open && <div className="ml-3 border-l border-border pl-2">{pairs.map(pair => <ToolCallCard key={pair.key} pair={pair} row />)}</div>}
  </div>
}

interface TerminalEventTranscriptProps {
  /** Stable chat/terminal identity for restoring reading position. */
  scrollKey?: string
  /** The chat whose summary and next-steps card sits in this transcript's footer, after the last reply. */
  nextStepsSlot?: string
  events: PollingEvent[] | undefined
  terminal: TerminalSnapshot | null | undefined
  // Full terminal list for the session. Required for a correct main-agent
  // transcript (it needs to know which events sibling owned terminals already
  // claim) — see selectTerminalEvents. Optional here only because an owned
  // terminal's own scoping does not need it.
  siblingTerminals?: TerminalSnapshot[]
  onSendMessage?: (msg: string) => void
  onAnswerCodingAgentQuestion?: CodingAgentQuestionAnswerHandler
  closedCodingAgentQuestions?: ReadonlySet<string>
  /** The pending prompt with this ID is shown above the message box instead of here. */
  dockedCodingAgentQuestion?: string
  onRetryLastMessage?: () => void | Promise<void>
  /** Resends a user message whose delivery failed. */
  onResendMessage?: (msg: string) => void
  onFixVisual?: FixChatVisual
  loading?: boolean
  loadingOlder?: boolean
  hasOlder?: boolean
  error?: string
  onLoadOlder?: () => void
  onRetry?: () => void
  /** Transient response text from SSE. It is intentionally not persisted as
   * individual protocol events, but belongs in the readable live transcript. */
  streamingChatUIMode?: 'progressive' | 'complete'
  liveStreamSessionId?: string
  hasStreamingText?: boolean
  hasStreamingStatus?: boolean
  streamingText?: string
  streamingGeneration?: { id: string; sequence: number; nativeBlock?: boolean }
  streamingStatus?: string
  /** Optional product skin for the transcript backdrop. AgentWorks keeps its
   * existing default; product surfaces can use their own visual identity. */
  surfaceClassName?: string
  /** Inspection can show each recorded tool directly, with one disclosure for input/output. */
  toolLayout?: 'grouped' | 'rows'
  /** Product interactions to show in place, inside the agent's turn, with the
   * product's own rendering (a celebration, an inline scene). Other
   * interaction kinds stay on the side channel. */
  productRows?: { kinds: string[]; render: (interaction: ProductInteraction, event: PollingEvent) => React.ReactNode }
  /** What the agent is called in turn headers ("Agent" by default; a product passes its own name, e.g. "Quill"). */
  assistantLabel?: string
  /** A small mark identifying the turn (a product's logo); the default agent Bot glyph when unset. */
  assistantIcon?: React.ReactNode
  /** Main chat lifecycle, scoped to this chat; never inferred from a retained terminal. */
  runtimeActivity?: ChatRuntimeActivity
  /** True when the pinned task strip above the composer owns at least one running background task (#5506). */
  hasPinnedBackgroundTask?: boolean
  /** Server-decided: owner can move a running foreground command to the background (#7099). */
  canBackgroundCommand?: boolean
  /** Opt in only on the mounted main chat, never an execution inspector. */
  searchable?: boolean
  /** Pause, Resume and Clear of the pinned goal bar (main chat only): sends the /goal command the person would type. */
  onGoalCommand?: (command: string) => void
  /** Edit and resend on the person's own messages (#3134); only the owner's own chat passes it. */
  messageEdit?: MessageEditActions
  /** Fork the chat through a chosen user message and its reply (#5430); only the owner's own writable chat passes it. */
  onForkFromMessage?: (eventId: string) => void | Promise<void>
  forkingFromMessage?: boolean
  /** Tab ID of the mounted writable composer for "Attach message as context" / "Quote selection". */
  quoteTabId?: string
}

const TerminalEventTranscriptInner: React.FC<TerminalEventTranscriptProps & { readingState: TranscriptReadingState; readingKey?: string; serverPhase?: TurnPhase }> = ({
  events,
  terminal,
  siblingTerminals,
  onSendMessage,
  onGoalCommand,
  onAnswerCodingAgentQuestion,
  closedCodingAgentQuestions,
  dockedCodingAgentQuestion,
  onRetryLastMessage,
  onResendMessage,
  onFixVisual,
  onForkFromMessage,
  forkingFromMessage = false,
  quoteTabId,
  loading = false,
  loadingOlder = false,
  hasOlder = false,
  error,
  onLoadOlder,
  onRetry,
  streamingChatUIMode = 'complete',
  liveStreamSessionId,
  hasStreamingText,
  hasStreamingStatus,
  streamingText = '',
  streamingGeneration,
  streamingStatus = '',
  surfaceClassName,
  toolLayout,
  productRows,
  assistantLabel = 'Agent',
  assistantIcon,
  runtimeActivity,
  hasPinnedBackgroundTask = false,
  canBackgroundCommand = false,
  nextStepsSlot,
  searchable = false,
  readingState,
  readingKey,
  serverPhase: serverPhaseProp,
}) => {
  const showThinking = useChatDisplayStore(state => state.showThinking)
  const showTurnRailPref = useChatDisplayStore(state => state.showTurnRail)
  const rootRef = useRef<HTMLDivElement | null>(null)
  const [searchMatch, setSearchMatch] = useState<{ key: string; query: string } | null>(null)
  const [visibleRange, setVisibleRange] = useState<VisibleIndexRange | null>(null)
  const [railJumpKey, setRailJumpKey] = useState<string | null>(null)
  const [railScrollerEl, setRailScrollerEl] = useState<HTMLElement | null>(null)
  const [railScrollActive, setRailScrollActive] = useState(false)
  const [railEdgeHovered, setRailEdgeHovered] = useState(false)
  const railJumpTimerRef = useRef<number | null>(null)
  const railScrollTimerRef = useRef<number | null>(null)
  const railEdgeTimerRef = useRef<number | null>(null)
  const railScrollerRef = useRef<HTMLElement | null>(null)
  const railMeasureFrameRef = useRef<number | null>(null)
  const virtuosoRef = useRef<VirtuosoHandle | null>(null)
  const disclosureValues = useContext(DisclosureContext)
  const keptKinds = productRows?.kinds.join('\u0000') ?? ''
  const keepInteractionKinds = useMemo(() => new Set(keptKinds ? keptKinds.split('\u0000') : []), [keptKinds])
  const renderInteraction = productRows?.render
  // selectTerminalEvents only reads terminal identity fields (never volatile
  // status/status_meta poll fields). Keying on identity prevents every terminal
  // poll from rebuilding scoped -> items -> listData -> Virtuoso itemContent (#7898).
  const terminalScopeKey = terminal
    ? `${terminal.session_id ?? ''}\u0000${terminal.terminal_id ?? ''}\u0000${terminal.execution_id ?? ''}\u0000${terminal.execution_kind ?? ''}\u0000${terminal.owner_id ?? ''}\u0000${terminal.step_id ?? ''}`
    : ''
  // eslint-disable-next-line react-hooks/exhaustive-deps
  const scopedTerminal = useMemo(() => terminal, [terminalScopeKey])
  // The main chat pins its goal above the conversation, so the goal card is not repeated inside it.
  const scoped = useMemo(
    () => selectTerminalEvents(searchable ? events?.filter(event => event.type !== 'native_goal_updated') : events, scopedTerminal, siblingTerminals, keepInteractionKinds),
    [events, scopedTerminal, siblingTerminals, keepInteractionKinds, searchable],
  )
  const telemetrySessionKey = terminal?.session_id || terminal?.terminal_id || ''
  const sessionOpenedAtRef = useRef<{ key: string; at: number }>({ key: telemetrySessionKey, at: Date.now() })
  if (sessionOpenedAtRef.current.key !== telemetrySessionKey) {
    sessionOpenedAtRef.current = { key: telemetrySessionKey, at: Date.now() }
  }
  const latestTelemetryEvent = useMemo(
    () => [...scoped].reverse().find(isChatDeliveryTelemetryEvent),
    [scoped],
  )
  useEffect(() => {
    if (!latestTelemetryEvent) return
    const openedAt = sessionOpenedAtRef.current.at
    const frame = window.requestAnimationFrame(() => {
      const sessionId = latestTelemetryEvent.session_id || terminal?.session_id || ''
      const transport = paintedTelemetryTransport(latestTelemetryEvent.timestamp, openedAt)
      recordChatDeliveryTelemetry('painted', sessionId, [latestTelemetryEvent], transport, terminal?.terminal_id)
    })
    return () => window.cancelAnimationFrame(frame)
  }, [latestTelemetryEvent, terminal?.session_id, terminal?.terminal_id])
  const questions = useMemo(() => codingAgentQuestionCards(scoped), [scoped])
  // context_cancelled is the agent library's debug event, emitted once per
  // internal turn (T0, T1): one cancel showed three times beside the turn's own
  // "Response cancelled" (owner, 2026-10-08). The chat keeps only that one.
  const rawItems = useMemo<TranscriptRenderItem[]>(
    () => {
      const rows = groupWorkingSteps(withToolCallVisibility(collapseTurnFailures(buildTranscriptItems(scoped.filter(event => !questions.hiddenEvents.has(event.id) && event.type !== 'context_cancelled')))), searchable ? showThinking : undefined)
      return searchable ? groupTranscriptMessages(groupBackgroundShells(rows, readingState.anchor?.key), readingState.anchor?.key) : rows
    },
    [scoped, questions, searchable, showThinking, readingState.anchor?.key],
  )
  const prevSharedItemsRef = useRef<TranscriptRenderItem[]>([])
  const rowSharingPerfRef = useRef({ reused: 0, rebuilt: 0 })
  const itemsResult = useMemo(() => {
    const completed = new Map<string, string>()
    for (const item of rawItems) {
      if (item.kind === 'event' && item.event.generation_id && typeof item.event.reply_remainder !== 'string' && isAgentResponseEvent(item.event)
        && transcriptEventPayload(item.event).restored_intermediate_update !== true) completed.set(item.event.generation_id, item.key)
    }
    const keyed = rawItems.map(item => item.kind === 'event' && item.event.generation_id && completed.get(item.event.generation_id) === item.key
      ? { ...item, key: `generation:${item.event.generation_id}` } : item)
    const deduped = hasPinnedBackgroundTask ? omitRunningBackgroundWaitTools(keyed) : keyed
    let nextItems = deduped
    if (isCaptureMode()) {
      // In screenshot capture mode (?capture=1), hide retry/error lines older than the last assistant reply.
      let lastReplyIdx = -1
      for (let i = deduped.length - 1; i >= 0; i--) {
        const entry = deduped[i]
        if (entry.kind === 'event' && isAgentResponseEvent(entry.event)) {
          lastReplyIdx = i
          break
        }
      }
      if (lastReplyIdx > 0) {
        nextItems = deduped.filter((entry, idx) => {
          if (idx >= lastReplyIdx || entry.kind !== 'event') return true
          const type = entry.event.type || ''
          if (type === 'llm_generation_with_retry' || type === 'agent_error' || type === 'error') return false
          return !turnFailureText(entry.event)
        })
      }
    }
    const hadPrev = prevSharedItemsRef.current.length > 0
    const shared = reuseTranscriptRenderItems(prevSharedItemsRef.current, nextItems)
    return { ...shared, hadPrev }
  }, [rawItems, hasPinnedBackgroundTask])
  const items = itemsResult.items
  useLayoutEffect(() => {
    prevSharedItemsRef.current = itemsResult.items
    if (itemsResult.hadPrev) {
      rowSharingPerfRef.current.reused += itemsResult.reused
      rowSharingPerfRef.current.rebuilt += itemsResult.rebuilt
    }
  }, [itemsResult])
  const replyAliases = useMemo(() => {
    const aliases = new Map<string, string[]>()
    const nativeRows = new Map<string, string>()
    for (const item of items) {
      if (item.kind !== 'event' || !isAgentResponseEvent(item.event)) continue
      aliases.set(item.event.id, [item.event.id])
      if (item.event.generation_id) nativeRows.set(item.event.generation_id, item.event.id)
    }
    // Change reviews and PR links still belong to the canonical completion.
    // Attach them to its explicit native reply carrier, never match prose.
    for (const event of scoped) {
      if (!event.reply_blocks_complete || !event.generation_id || aliases.has(event.id)) continue
      const row = nativeRows.get(event.generation_id)
      if (row) aliases.get(row)?.push(event.id)
    }
    return aliases
  }, [items, scoped])
  const replyIds = useMemo(() => new Set([...replyAliases.values()].flat()), [replyAliases])
  const fileChanges = useMemo(() => replyFileChangesByMessage(events ?? [], replyIds), [events, replyIds])
  const linkedPullRequests = useMemo(() => replyPullRequestsByMessage(events ?? [], replyIds), [events, replyIds])
  const reviewOutcomes = useMemo(() => replyReviewOutcomeByMessage(events ?? [], replyIds), [events, replyIds])
  // Slack messages this chat sent, with their reply waits (#5550), under the reply that followed each send.
  // The chat screen passes terminal={null} (#5646): the chat's session comes from its own events.
  const slackSessionId = useMemo(() => terminal?.session_id || [...(events ?? [])].reverse().find(event => event.session_id)?.session_id || '', [terminal?.session_id, events])
  const queuedMessages = useQueuedMessageControlsStore(state => (slackSessionId ? state.bySession[slackSessionId]?.messages : undefined))
  const { waits: slackWaits, projectTriggers, refresh: refreshSlackWaits } = useSessionSlackWaits(slackSessionId)
  const slackWaitRows = useMemo(() => slackWaitsByReply(items.flatMap(item => item.kind === 'event' && isAgentResponseEvent(item.event) && item.event.id ? [{ id: item.event.id, timestamp: item.event.timestamp, session_id: item.event.session_id }] : []), slackWaits, slackSessionId), [items, slackWaits, slackSessionId])
  const slackReadOfferRows = useMemo(() => slackReadTargetsByReply(events ?? [], replyIds, projectTriggers.length ? projectTriggers : slackWaits, slackSessionId), [events, replyIds, projectTriggers, slackWaits, slackSessionId])
  const emailSendOfferRows = useMemo(() => emailSendTargetsByReply(events ?? [], replyIds, projectTriggers, slackSessionId), [events, replyIds, projectTriggers, slackSessionId])
  const linkWatchOfferRows = useMemo(() => linkWatchOffersByReply(events ?? [], replyIds, projectTriggers.length ? projectTriggers : slackWaits, slackSessionId), [events, replyIds, projectTriggers, slackWaits, slackSessionId])
  // Retry belongs to the latest human turn, never an older failed message
  // after the user has continued the conversation.
  const retryItem = useMemo(() => [...items].reverse().find(item =>
    item.kind === 'event' && (item.event.type === 'user_message' || isAgentResponseEvent(item.event) || turnFailureText(item.event)),
  ), [items])
  const [isAtTranscriptEnd, setIsAtTranscriptEnd] = useState(true)
  const atBottomPendingRef = useRef<boolean | null>(null)
  const atBottomFrameRef = useRef<number | null>(null)
  const handleAtBottomStateChange = useCallback((atBottom: boolean) => {
    atBottomPendingRef.current = atBottom
    if (atBottomFrameRef.current !== null) return
    atBottomFrameRef.current = window.requestAnimationFrame(() => {
      atBottomFrameRef.current = null
      const next = atBottomPendingRef.current
      if (next !== null) {
        setIsAtTranscriptEnd(prev => (prev === next ? prev : next))
      }
    })
  }, [])
  useEffect(() => () => {
    if (atBottomFrameRef.current !== null) window.cancelAnimationFrame(atBottomFrameRef.current)
  }, [])
  // Start with a lean overscan on initial mount so tab-switch first paint only
  // renders visible rows, then expand to the full scroll buffer after paint (#8300).
  const [fullViewportOverscan, setFullViewportOverscan] = useState(false)
  useEffect(() => {
    const frame = window.requestAnimationFrame(() => setFullViewportOverscan(true))
    return () => window.cancelAnimationFrame(frame)
  }, [])
  const hasLiveText = liveStreamSessionId ? Boolean(hasStreamingText) : Boolean(streamingText.trim())
  const hasLiveStatus = liveStreamSessionId ? Boolean(hasStreamingStatus) : Boolean(streamingStatus)
  const hideBackgroundActivity = Boolean(
    hasPinnedBackgroundTask && runtimeActivity && BACKGROUND_ACTIVITY_LABELS.has(runtimeActivity.label),
  )
  const listData = useMemo<TranscriptRenderItem[]>(() => {
    const completed = streamingGeneration ? [...items].reverse().find(item => item.kind === 'event'
      && item.event.generation_id === streamingGeneration.id && typeof item.event.reply_remainder !== 'string' && isAgentResponseEvent(item.event)
      && transcriptEventPayload(item.event).restored_intermediate_update !== true) : undefined
    // A real generation completion replaces its live carrier under the same
    // row key. Intermediate narration remains separately journalled as before.
    if (completed) return items
    const snapshotLiveText = liveStreamSessionId ? (useChatStore.getState().streamingText[liveStreamSessionId] || '') : streamingText
    let lastNonQueued: TranscriptRenderItem | undefined
    for (let i = items.length - 1; i >= 0; i--) {
      if (!isQueuedUserItem(items[i], queuedMessages)) { lastNonQueued = items[i]; break }
    }
    const showLive = ((hasLiveText || hasLiveStatus) && !liveTextAlreadyCommitted(items, snapshotLiveText))
      || (runtimeActivity?.state !== undefined && runtimeActivity.state !== 'ready' && !hideBackgroundActivity && (!lastNonQueued || isUserItem(lastNonQueued)))
    if (!showLive) return items
    const live: TranscriptRenderItem = { kind: 'live', key: streamingGeneration ? `generation:${streamingGeneration.id}` : '__live-stream__', text: streamingText, status: streamingStatus, sessionId: liveStreamSessionId }
    // Without native framing there is no earlier block position to preserve.
    // Keep the unframed live row after the thinking/steps already received.
    if (!streamingGeneration?.nativeBlock) return [...items, live]
    const at = items.findIndex(item => {
      if (item.kind === 'live') return false
      const first = item.kind === 'event' ? item.event : item.events[0]
      if (!first) return false
      const position = transcriptServerPosition(first)
      if (position !== undefined) return position > streamingGeneration.sequence
      return item.kind === 'event' && item.event.type === 'user_message'
        && transcriptEventPayload(item.event).metadata != null
        && (transcriptEventPayload(item.event).metadata as Record<string, unknown>).provisional === true
    })
    return at < 0 ? [...items, live] : [...items.slice(0, at), live, ...items.slice(at)]
  }, [items, queuedMessages, streamingGeneration, hasLiveStatus, hasLiveText, liveStreamSessionId, streamingStatus, streamingText, runtimeActivity?.state, hideBackgroundActivity])
  // The person's latest started message bounds the current live turn for
  // running steps and background-command targeting (#7195, #8630). Queued
  // user bubbles sit at the bottom waiting for a future turn and must not
  // collapse the running turn above them.
  const latestUserIndex = useMemo(() => {
    for (let i = listData.length - 1; i >= 0; i--) {
      if (isUserItem(listData[i]) && !isQueuedUserItem(listData[i], queuedMessages)) return i
    }
    return -1
  }, [listData, queuedMessages])
  const lastActiveItemIndex = useMemo(() => {
    for (let i = listData.length - 1; i >= 0; i--) {
      const item = listData[i]
      if (isQueuedUserItem(item, queuedMessages)) continue
      if (item.kind === 'live' && !hasLiveText) continue
      return i
    }
    return -1
  }, [listData, queuedMessages, hasLiveText])
  const setupItem = listData[latestUserIndex]
  const setupEvent = setupItem?.kind === 'event' ? setupItem.event : setupItem?.kind === 'message_group' ? setupItem.events.at(-1) : undefined
  const setupPayload = setupEvent && transcriptEventPayload(setupEvent)
  const setupText = String((setupPayload?.metadata as {display_content?:string} | undefined)?.display_content || setupPayload?.content || '').trim()
  const setupMode = setupText.startsWith('Set up my agent card to share the agent only.') ? 'share' as const
    : setupText.startsWith('Edit my agent card without changing sharing.') ? 'edit' as const : undefined
  // Ctrl+B moves the current live turn's foreground Bash command to the background (#7099, #7195).
  const turnActiveNow = runtimeActivity !== undefined && runtimeActivity.state !== 'ready'
  const activeBackgroundCommand = useMemo(() => {
    if (!canBackgroundCommand || !turnActiveNow) return null
    for (let i = lastActiveItemIndex; i > latestUserIndex; i--) {
      const item = listData[i]
      if (item.kind !== 'tools' && item.kind !== 'working') continue
      const target = backgroundableCommandTarget(pairToolCalls(item.events))
      if (target) return target
    }
    return null
  }, [canBackgroundCommand, turnActiveNow, listData, lastActiveItemIndex, latestUserIndex])
  const backgroundShortcutInFlightRef = useRef(false)
  useEffect(() => {
    if (!activeBackgroundCommand) return
    const onKeyDown = (e: KeyboardEvent) => {
      if (!e.ctrlKey || e.metaKey || e.altKey || e.shiftKey || e.key.toLowerCase() !== 'b') return
      if (backgroundShortcutInFlightRef.current) return
      e.preventDefault()
      backgroundShortcutInFlightRef.current = true
      agentApi.backgroundSessionCommand(activeBackgroundCommand.sessionId, activeBackgroundCommand.toolCallId).then(
        () => { useChatStore.getState().addToast('Moved to background', 'info') },
        () => { useChatStore.getState().addToast('Couldn’t move that command to the background. Press ⌘↵ to queue your message, or Stop to end it.', 'error') },
      ).finally(() => { backgroundShortcutInFlightRef.current = false })
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [activeBackgroundCommand])

  const latestUserKey = useMemo(() => {
    for (let i = listData.length - 1; i >= 0; i--) {
      const item = listData[i]
      if (item.kind === 'event' && item.event.type === 'user_message') return item.key
    }
    return undefined
  }, [listData])
  const searchRows = useCallback(() => listData.map(item => ({ key: item.key, text: item.kind === 'working'
    ? item.steps.map(transcriptSearchText).join('\n')
    : item.kind === 'shell_group' ? item.rows.map(transcriptSearchText).join('\n')
    : item.kind === 'message_group' ? item.events.map(event => transcriptSearchText({ kind: 'event', key: event.id, event })).join('\n')
    : item.kind === 'live' ? (item.sessionId ? (useChatStore.getState().streamingText[item.sessionId] || '') : item.text) : transcriptSearchText(item) })), [listData])
  const prevTurnSlotsRef = useRef<{ keys: string[]; slots: TurnSlot[] }>({ keys: [], slots: [] })
  const turnSlots = useMemo(() => {
    const slots = buildTurnSlots(listData)
    const completions = new Map(scoped.filter(event => event.reply_blocks_complete && event.generation_id).map(event => [event.generation_id, event]))
    // Native blocks replace only the aggregate prose, not its existing done
    // time/duration. Match the server's row identity, never answer text.
    const doneRows = new Map(listData.flatMap(item => item.kind === 'event' ? [[item.event.id, item.event] as const] : []))
    for (const slot of slots) {
      const row = slot.done ? doneRows.get(slot.done.key) : undefined
      const end = row?.generation_id ? completions.get(row.generation_id) : undefined
      const native = row && (transcriptEventPayload(row).metadata as Record<string, unknown> | undefined)?.assistant_block_id
      // Finishing a text block is not finishing the agent turn. Preserve one
      // existing done/steps summary only where the canonical end points.
      if (native && !end) { slot.done = undefined; continue }
      if (slot.done && end) {
        const payload = transcriptEventPayload(end)
        slot.done = { key:end.id, at:end.timestamp || slot.done.at, durationNs: typeof payload.duration === 'number' ? payload.duration : slot.done.durationNs }
      }
    }
    return reuseTurnSlots(prevTurnSlotsRef.current, listData.map(item => item.key), slots)
  }, [listData, scoped])
  useLayoutEffect(() => {
    prevTurnSlotsRef.current = { keys: listData.map(item => item.key), slots: turnSlots }
  }, [listData, turnSlots])
  const workingNow = runtimeActivity !== undefined && runtimeActivity.state !== 'ready'

  const keysRef = useRef<string[]>([])
  const keys = useMemo(() => {
    const next = listData.map(item => item.key)
    const prev = keysRef.current
    if (prev.length === next.length && prev.every((k, i) => k === next[i])) return prev
    keysRef.current = next
    return next
  }, [listData])
  // Derive Virtuoso's inverse-pagination index purely from the last committed
  // keys snapshot so appending or prepending rows updates data + firstItemIndex
  // in the same render without calling setState during render (#7593).
  const paginationRef = useRef({ keys, first: 1_000_000 })
  const firstItemIndex = paginationRef.current.keys === keys
    ? paginationRef.current.first
    : prependedIndex(paginationRef.current.keys, keys, paginationRef.current.first)
  useLayoutEffect(() => {
    paginationRef.current = { keys, first: firstItemIndex }
  }, [keys, firstItemIndex])
  const scroll = useTranscriptScroll(keys, readingState, virtuosoRef, readingKey,
    hasOlder && !loadingOlder && !error ? onLoadOlder : undefined)
  const selectSearchMatch = useCallback((key: string | null, query: string) => {
    setSearchMatch(key ? { key, query } : null)
    if (key) scroll.jumpToKey(key)
  }, [scroll.jumpToKey])
  useEffect(() => () => {
    if (railJumpTimerRef.current !== null) window.clearTimeout(railJumpTimerRef.current)
  }, [])
  const keyIndexMap = useMemo(() => {
    const map = new Map<string, number>()
    for (let i = 0; i < keys.length; i++) map.set(keys[i], i)
    return map
  }, [keys])
  const keyIndexMapRef = useRef(keyIndexMap)
  keyIndexMapRef.current = keyIndexMap
  const firstItemIndexRef = useRef(firstItemIndex)
  firstItemIndexRef.current = firstItemIndex
  const turnRailEntries = useMemo(
    () => (searchable ? extractChatTurnRailEntries(items) : []),
    [searchable, items],
  )
  const showTurnRail = searchable && showTurnRailPref && turnRailEntries.length >= CHAT_TURN_RAIL_MIN_TURNS
  const railRevealed = showTurnRail && (railScrollActive || railEdgeHovered)
  const railRevealedRef = useRef(railRevealed)
  railRevealedRef.current = railRevealed
  const railMeasurePerfRef = useRef({ measured: 0, skippedHidden: 0, itemContentRebuilds: 0 })
  const turnRailScopeKey = useMemo(
    () => terminal?.session_id || events?.find(event => event.session_id)?.session_id || readingKey || '',
    [events, readingKey, terminal?.session_id],
  )
  const [savedTurnPoints, setSavedTurnPoints] = useState<Set<string>>(() => loadSavedTurnPoints(turnRailScopeKey))
  useEffect(() => {
    setSavedTurnPoints(loadSavedTurnPoints(turnRailScopeKey))
  }, [turnRailScopeKey])
  const handleToggleSavePoint = useCallback((savedKey: string) => {
    if (!turnRailScopeKey || !savedKey) return
    setSavedTurnPoints(current => toggleSavedTurnPoint(turnRailScopeKey, savedKey, current))
  }, [turnRailScopeKey])
  const [contextMenu, setContextMenu] = useState<MessageContextMenuRequest | null>(null)
  const closeContextMenu = useCallback(() => setContextMenu(null), [])
  const userMessageTurnActions = useMemo<UserMessageTurnActions>(() => ({
    savedPoints: savedTurnPoints,
    toggleSavePoint: handleToggleSavePoint,
    forkFromMessage: onForkFromMessage,
    forkingFromMessage,
    canSave: Boolean(searchable && turnRailScopeKey),
    quoteTabId,
  }), [savedTurnPoints, handleToggleSavePoint, onForkFromMessage, forkingFromMessage, searchable, turnRailScopeKey, quoteTabId])
  const measureVisibleViewportRange = useCallback((fallback?: VisibleIndexRange) => {
    railMeasurePerfRef.current.measured += 1
    const scroller = railScrollerRef.current
    if (scroller) {
      const scrollerRect = scroller.getBoundingClientRect()
      if (scrollerRect.height > 0) {
        let minIdx = Number.POSITIVE_INFINITY
        let maxIdx = -1
        const rows = scroller.querySelectorAll<HTMLElement>('[data-transcript-key]')
        for (const row of rows) {
          const rect = row.getBoundingClientRect()
          if (rect.height <= 0) continue
          if (rect.bottom <= scrollerRect.top || rect.top >= scrollerRect.bottom) continue
          const key = row.dataset.transcriptKey
          if (!key) continue
          const idx = keyIndexMapRef.current.get(key)
          if (idx === undefined) continue
          if (idx < minIdx) minIdx = idx
          if (idx > maxIdx) maxIdx = idx
        }
        if (maxIdx >= minIdx) {
          setVisibleRange(prev => (prev && prev.startIndex === minIdx && prev.endIndex === maxIdx ? prev : { startIndex: minIdx, endIndex: maxIdx }))
          return
        }
      }
    }
    if (fallback) {
      setVisibleRange(prev => (prev && prev.startIndex === fallback.startIndex && prev.endIndex === fallback.endIndex ? prev : fallback))
    }
  }, [])
  const scheduleViewportMeasure = useCallback((fallback?: VisibleIndexRange) => {
    if (railMeasureFrameRef.current !== null) return
    railMeasureFrameRef.current = window.requestAnimationFrame(() => {
      railMeasureFrameRef.current = null
      measureVisibleViewportRange(fallback)
    })
  }, [measureVisibleViewportRange])
  const clearRailRevealTimers = useCallback(() => {
    if (railScrollTimerRef.current !== null) {
      window.clearTimeout(railScrollTimerRef.current)
      railScrollTimerRef.current = null
    }
    if (railEdgeTimerRef.current !== null) {
      window.clearTimeout(railEdgeTimerRef.current)
      railEdgeTimerRef.current = null
    }
  }, [])
  const revealRailForScroll = useCallback(() => {
    setRailScrollActive(true)
    if (railScrollTimerRef.current !== null) window.clearTimeout(railScrollTimerRef.current)
    railScrollTimerRef.current = window.setTimeout(() => {
      railScrollTimerRef.current = null
      setRailScrollActive(false)
    }, 1400)
  }, [])
  useEffect(() => () => {
    if (railMeasureFrameRef.current !== null) window.cancelAnimationFrame(railMeasureFrameRef.current)
    clearRailRevealTimers()
  }, [clearRailRevealTimers])
  useEffect(() => {
    clearRailRevealTimers()
    setRailScrollActive(false)
    setRailEdgeHovered(false)
  }, [clearRailRevealTimers, showTurnRail, turnRailScopeKey])
  useEffect(() => {
    if (!showTurnRail || !railScrollerEl) return
    const onScroll = () => {
      if (!railRevealedRef.current) {
        railMeasurePerfRef.current.skippedHidden += 1
        return
      }
      scheduleViewportMeasure()
    }
    const onWheel = (event: WheelEvent) => {
      if (Math.abs(event.deltaY) > 0) revealRailForScroll()
    }
    const onTouchMove = () => revealRailForScroll()
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'PageUp' || event.key === 'PageDown' || event.key === 'Home' || event.key === 'End') {
        revealRailForScroll()
      }
    }
    railScrollerEl.addEventListener('scroll', onScroll, { passive: true })
    railScrollerEl.addEventListener('wheel', onWheel, { passive: true })
    railScrollerEl.addEventListener('touchmove', onTouchMove, { passive: true })
    railScrollerEl.addEventListener('keydown', onKeyDown)
    if (railRevealedRef.current) scheduleViewportMeasure()
    return () => {
      railScrollerEl.removeEventListener('scroll', onScroll)
      railScrollerEl.removeEventListener('wheel', onWheel)
      railScrollerEl.removeEventListener('touchmove', onTouchMove)
      railScrollerEl.removeEventListener('keydown', onKeyDown)
    }
  }, [showTurnRail, railScrollerEl, scheduleViewportMeasure, revealRailForScroll])
  useEffect(() => {
    if (railRevealed) scheduleViewportMeasure()
  }, [railRevealed, scheduleViewportMeasure])
  // Keep scrollerRef and rangeChanged referentially stable across event updates:
  // react-virtuoso puts scrollerRef in its scroll-listener useEffect deps, so
  // changing its identity on every event tears down (scrollerRef(null)) and
  // re-attaches the scroller + scrollContainerState, causing visible flicker (#7150).
  const handleScrollerRef = useCallback((element: HTMLElement | Window | null) => {
    const next = element instanceof HTMLElement ? element : null
    railScrollerRef.current = next
    setRailScrollerEl(prev => (prev === next ? prev : next))
    scroll.scrollerRef(element)
    if (railRevealedRef.current && next) scheduleViewportMeasure()
  }, [scroll.scrollerRef, scheduleViewportMeasure])
  const handleRailZoneMouseMove = useCallback((event: React.MouseEvent<HTMLDivElement>) => {
    if (!showTurnRail) return
    const rect = event.currentTarget.getBoundingClientRect()
    const inEdgeZone = rect.right - event.clientX <= 28
    if (inEdgeZone) {
      if (railEdgeHovered || railEdgeTimerRef.current !== null) return
      railEdgeTimerRef.current = window.setTimeout(() => {
        railEdgeTimerRef.current = null
        setRailEdgeHovered(true)
      }, 140)
    } else {
      if (railEdgeTimerRef.current !== null) {
        window.clearTimeout(railEdgeTimerRef.current)
        railEdgeTimerRef.current = null
      }
      if (railEdgeHovered) setRailEdgeHovered(false)
    }
  }, [railEdgeHovered, showTurnRail])
  const handleRailZoneMouseLeave = useCallback(() => {
    if (railEdgeTimerRef.current !== null) {
      window.clearTimeout(railEdgeTimerRef.current)
      railEdgeTimerRef.current = null
    }
    setRailEdgeHovered(false)
  }, [])
  const handleRangeChanged = useCallback((range: { startIndex: number; endIndex: number }) => {
    if (!railRevealedRef.current) {
      railMeasurePerfRef.current.skippedHidden += 1
      return
    }
    const base = firstItemIndexRef.current
    const startIndex = Math.max(0, range.startIndex - base)
    const endIndex = Math.max(startIndex, range.endIndex - base)
    scheduleViewportMeasure({ startIndex, endIndex })
  }, [scheduleViewportMeasure])
  const handleJumpToTurn = useCallback((entry: ChatTurnRailEntry) => {
    scroll.jumpToKey(entry.key)
    setRailJumpKey(entry.key)
    if (railJumpTimerRef.current !== null) window.clearTimeout(railJumpTimerRef.current)
    railJumpTimerRef.current = window.setTimeout(() => {
      railJumpTimerRef.current = null
      setRailJumpKey(null)
    }, 1200)
  }, [scroll.jumpToKey])
  const handleForkFromTurn = useCallback((entry: ChatTurnRailEntry) => {
    if (!onForkFromMessage || !entry.eventId) return
    void onForkFromMessage(entry.eventId)
  }, [onForkFromMessage])
  // A changed latest row can come from history hydration or an incoming agent,
  // not only a send. The composer explicitly calls followTranscriptLatest;
  // cached transcript refreshes must not override a deliberate reading anchor.
  // Lock the first non-empty starting position via a ref committed in
  // useLayoutEffect instead of calling setState during render (#7593).
  const initialPositionRef = useRef<{ index: number; align: 'start' | 'end'; offset?: number } | null>(null)
  let initialPosition = initialPositionRef.current
  if (!initialPosition && keys.length > 0) {
    const anchorIndex = readingState.anchor ? keys.indexOf(readingState.anchor.key) : -1
    initialPosition = readingState.following || !readingState.deliberate || anchorIndex < 0
      ? { index: keys.length - 1, align: 'end' }
      : { index: anchorIndex, align: 'start', offset: readingState.anchor!.offset }
  }
  useLayoutEffect(() => {
    if (!initialPositionRef.current && initialPosition) {
      initialPositionRef.current = initialPosition
    }
  }, [initialPosition])

  const { preserveReadingPosition } = scroll
  const handleEarlierMessages = useCallback(() => {
    if (!hasOlder) return
    preserveReadingPosition()
    onLoadOlder?.()
  }, [hasOlder, onLoadOlder, preserveReadingPosition])

  const statusMeta = terminal?.status?.status_meta as Record<string, unknown> | undefined
  const usageKey = statusMeta ? JSON.stringify([statusMeta.context_used_tokens, statusMeta.context_window_tokens]) : ''
  // Keyed on the values, not the snapshot object: every terminal poll creates
  // a new object and would otherwise re-render the footer for nothing.
  // eslint-disable-next-line react-hooks/exhaustive-deps
  const usage = useMemo(() => liveUsageSummary(statusMeta), [usageKey])
  const turnActivity = useMemo(() => currentTurnActivity(events), [events])
  const turnStartedAt = turnActivity?.turnStartedAt
  const lastOutputAt = turnActivity?.lastActivityAt
  const serverPhase = useMemo(
    () => (serverPhaseProp !== undefined ? serverPhaseProp : currentTurnPhase(events)),
    [serverPhaseProp, events],
  )
  // A quiet turn names the step it waits on, unless that step is already a running row at the end of the chat:
  // then the working line would repeat it (owner, 5 Dec), so it says only how long nothing has changed.
  const runningStepShown = useMemo(() => {
    for (let i = items.length - 1; i >= 0; i--) {
      const item = items[i]
      if (isQueuedUserItem(item, queuedMessages)) continue
      return workingNow && (item.kind === 'tools' || item.kind === 'working') && pairToolCalls(item.events).some(tool => tool.status === 'running')
    }
    return false
  }, [items, queuedMessages, workingNow])
  const waitingOnPinnedBackground = Boolean(hasPinnedBackgroundTask && serverPhase?.waitingFor === 'a background command')
  const prevTurnPhaseRef = useRef<TurnPhase | undefined>(undefined)
  const turnPhase = useMemo(() => {
    const next = serverPhase?.waitingFor && (runningStepShown || waitingOnPinnedBackground)
      ? { ...serverPhase, text: `Still working · no update for ${serverPhase.quietMinutes ?? 0} min` }
      : serverPhase
    const prev = prevTurnPhaseRef.current
    if (
      prev === next ||
      (prev !== undefined && next !== undefined &&
        prev.phase === next.phase &&
        prev.text === next.text &&
        prev.since === next.since &&
        prev.waitingFor === next.waitingFor &&
        prev.quietMinutes === next.quietMinutes)
    ) {
      return prev
    }
    prevTurnPhaseRef.current = next
    return next
  }, [serverPhase, runningStepShown, waitingOnPinnedBackground])

  // Deliver volatile footer state through a per-instance external store so
  // activity/usage/timestamp updates only re-render TranscriptActivityFooter
  // instead of invalidating Virtuoso's context and re-measuring the list (#7898).
  const footerSnapshot = useMemo<TranscriptFooterSnapshot>(() => ({
    activity: runtimeActivity,
    hasPinnedBackgroundTask,
    usage,
    turnStartedAt,
    lastOutputAt,
    turnPhase,
    nextStepsSlot,
  }), [runtimeActivity, hasPinnedBackgroundTask, usage, turnStartedAt, lastOutputAt, turnPhase, nextStepsSlot])
  const footerStoreRef = useRef<TranscriptFooterStore | null>(null)
  if (!footerStoreRef.current) {
    footerStoreRef.current = new TranscriptFooterStore(footerSnapshot)
  }
  const footerStore = footerStoreRef.current
  const footerPerfRef = useRef({ footerUpdates: 0, contextChanges: 0, wasWorking: false })
  useEffect(() => {
    if (footerStore.publish(footerSnapshot)) {
      footerPerfRef.current.footerUpdates += 1
    }
  }, [footerStore, footerSnapshot])

  const historyContext = useMemo<TranscriptHistoryContext>(() => ({
    hasOlder: Boolean(hasOlder && onLoadOlder),
    loadingOlder,
    onLoadOlder: handleEarlierMessages,
    footerStore,
  }), [hasOlder, loadingOlder, onLoadOlder, handleEarlierMessages, footerStore])

  const prevHistoryContextRef = useRef<TranscriptHistoryContext | null>(null)
  useEffect(() => {
    if (prevHistoryContextRef.current !== null && prevHistoryContextRef.current !== historyContext) {
      footerPerfRef.current.contextChanges += 1
    }
    prevHistoryContextRef.current = historyContext
  }, [historyContext])

  useEffect(() => {
    const perf = footerPerfRef.current
    if (perf.wasWorking && !workingNow && perf.footerUpdates > 0) {
      console.info(
        `[MESSAGE_LIST_PERF] event=turn_footer_summary footer_updates=${perf.footerUpdates} virtuoso_context_changes=${perf.contextChanges}`
      )
      perf.footerUpdates = 0
      perf.contextChanges = 0
    }
    if (perf.wasWorking && !workingNow) {
      const sharing = rowSharingPerfRef.current
      if (sharing.reused + sharing.rebuilt > 0) {
        console.info(`[MESSAGE_LIST_PERF] event=row_sharing reused=${sharing.reused} rebuilt=${sharing.rebuilt}`)
        sharing.reused = 0
        sharing.rebuilt = 0
      }
      const railPerf = railMeasurePerfRef.current
      if (railPerf.measured + railPerf.skippedHidden + railPerf.itemContentRebuilds > 0) {
        console.info(
          `[MESSAGE_LIST_PERF] event=rail_measure_summary measured=${railPerf.measured} skipped_hidden=${railPerf.skippedHidden} item_content_rebuilds=${railPerf.itemContentRebuilds}`,
        )
        railPerf.measured = 0
        railPerf.skippedHidden = 0
        railPerf.itemContentRebuilds = 0
      }
    }
    perf.wasWorking = workingNow
  }, [workingNow])
  useEffect(() => () => {
    const sharing = rowSharingPerfRef.current
    if (sharing.reused + sharing.rebuilt > 0) {
      console.info(`[MESSAGE_LIST_PERF] event=row_sharing reused=${sharing.reused} rebuilt=${sharing.rebuilt}`)
      sharing.reused = 0
      sharing.rebuilt = 0
    }
    const railPerf = railMeasurePerfRef.current
    if (railPerf.measured + railPerf.skippedHidden + railPerf.itemContentRebuilds > 0) {
      console.info(
        `[MESSAGE_LIST_PERF] event=rail_measure_summary measured=${railPerf.measured} skipped_hidden=${railPerf.skippedHidden} item_content_rebuilds=${railPerf.itemContentRebuilds}`,
      )
      railPerf.measured = 0
      railPerf.skippedHidden = 0
      railPerf.itemContentRebuilds = 0
    }
  }, [])

  const hasRuntimeActivity = Boolean(runtimeActivity)
  const streamingNativeBlock = streamingGeneration?.nativeBlock
  const terminalSessionId = terminal?.session_id
  // Keep Virtuoso's itemContent callback referentially stable across event-only
  // streaming appends: Virtuoso already re-renders changed rows when data={listData}
  // updates, whereas changing itemContent on every event forces Virtuoso to re-render
  // mounted rows and run internal useLayoutEffect measurement passes (#8517).
  const renderDataRef = useRef({
    firstItemIndex,
    turnSlots,
    questions,
    lastActiveItemIndex,
    hasLiveText,
    retryItem,
    listData,
    latestUserIndex,
    latestUserKey,
    replyAliases,
    fileChanges,
    linkedPullRequests,
    reviewOutcomes,
    slackWaitRows,
    slackReadOfferRows,
    emailSendOfferRows,
    linkWatchOfferRows,
    turnStartedAt,
    setupMode,
  })
  renderDataRef.current = {
    firstItemIndex,
    turnSlots,
    questions,
    lastActiveItemIndex,
    hasLiveText,
    retryItem,
    listData,
    latestUserIndex,
    latestUserKey,
    replyAliases,
    fileChanges,
    linkedPullRequests,
    reviewOutcomes,
    slackWaitRows,
    slackReadOfferRows,
    emailSendOfferRows,
    linkWatchOfferRows,
    turnStartedAt,
    setupMode,
  }
  const renderTranscriptItem = useCallback((absoluteIndex: number, item: TranscriptRenderItem) => {
    const rd = renderDataRef.current
    const index = absoluteIndex - rd.firstItemIndex
    // Contain message margins inside the measured row. Collapsed margins
    // otherwise leave unmeasured space at the end of the virtual list.
    const slot = rd.turnSlots[index]
    const testId = item.kind === 'event' ? `terminal-clear-event-${item.event.id || item.key}` : undefined
    const question = item.kind === 'event' ? rd.questions.cards.get(item.event.id) : undefined
    const questionPrompt = question ? withClosedQuestions(question, closedCodingAgentQuestions) : question
    const planChanges = questionPrompt ? planChangesText(questionPrompt) : ''
    const body = questionPrompt
      ? <>
        <CodingAgentQuestionCard prompt={questionPrompt} onAnswer={onAnswerCodingAgentQuestion} docked={questionPrompt.promptId === dockedCodingAgentQuestion} />
        {planChanges && <UserTranscriptMessage content={planChanges} timestamp={questionPrompt.answeredAt && Number.isFinite(Date.parse(questionPrompt.answeredAt)) ? formatChatClock(questionPrompt.answeredAt) : ''} sessionId={item.kind === 'event' ? item.event.session_id : undefined} />}
      </>
      : item.kind === 'live'
      ? <LiveAssistantTranscript nativeBlock={streamingNativeBlock} chatUIStreamMode={streamingChatUIMode} sessionId={item.sessionId} text={item.text} status={item.status} showWriting={!hasRuntimeActivity} />
      : item.kind === 'message_group'
      ? <CompactMessages item={item} setupMode={index > rd.latestUserIndex ? rd.setupMode : undefined} onSendMessage={onSendMessage} onResendMessage={onResendMessage} onFixVisual={onFixVisual} renderInteraction={renderInteraction} assistantLabel={assistantLabel} assistantIcon={assistantIcon} />
      : item.kind === 'shell_group'
      ? <CompactShells item={item} />
      : item.kind === 'working'
      ? <WorkingGroup item={item} live={workingNow && index === rd.lastActiveItemIndex && !rd.hasLiveText} phase={workingNow && index === rd.lastActiveItemIndex && !rd.hasLiveText ? turnPhase : undefined} toolLayout={toolLayout} />
      : item.kind === 'tools'
      ? <ToolBatch item={item} toolLayout={toolLayout} live={workingNow && index === rd.lastActiveItemIndex && !rd.hasLiveText} turnWorking={workingNow && index > rd.latestUserIndex && index <= rd.lastActiveItemIndex} />
      : item.kind === 'thinking'
        ? <ThinkingBatch item={item} live={index === rd.lastActiveItemIndex && !rd.hasLiveText} showText={searchable && showThinking} />
        : (
          <TranscriptEvent
            event={item.event}
            itemKey={item.key}
            onSendMessage={onSendMessage}
            onResendMessage={onResendMessage}
            onFixVisual={onFixVisual}
            onRetryLastMessage={item === rd.retryItem ? onRetryLastMessage : undefined}
            latestFailure={item === rd.retryItem}
            compactUserBottom={rd.listData[index + 1]?.kind === 'tools' || rd.listData[index + 1]?.kind === 'working'}
            inTurn={Boolean(slot?.agent)}
            renderInteraction={renderInteraction}
            assistantLabel={assistantLabel}
            assistantIcon={assistantIcon}
            hideTimestamp={!(slot?.showTime ?? true)}
            setupMode={index > rd.latestUserIndex ? rd.setupMode : undefined}
            latestUser={item.key === rd.latestUserKey}
            turnUserEventId={slot?.turnUserEventId}
            turnSavedKey={slot?.turnSavedKey}
          />
        )
    const match = searchMatch?.key === item.key ? searchMatch.query : null
    const origins = item.kind === 'event' ? rd.replyAliases.get(item.event.id) || [item.event.id] : []
    const changeRef = origins.map(id => rd.fileChanges.get(id)).find(Boolean)
    const linkedPRs = origins.map(id => rd.linkedPullRequests.get(id)).find(Boolean)
    const reviewOutcome = origins.map(id => rd.reviewOutcomes.get(id)).find(Boolean)
    const slackWaitsHere = item.kind === 'event' && item.event.id ? rd.slackWaitRows.get(item.event.id) : undefined
    const slackReadOffersHere = item.kind === 'event' ? origins.map(id => rd.slackReadOfferRows.get(id)).find(Boolean) : undefined
    const emailSendOffersHere = item.kind === 'event' ? origins.map(id => rd.emailSendOfferRows.get(id)).find(Boolean) : undefined
    const linkWatchOffersHere = item.kind === 'event' ? origins.map(id => rd.linkWatchOfferRows.get(id)).find(Boolean) : undefined
    const turnStreamingNow = Boolean(workingNow && index === rd.lastActiveItemIndex)
    const replySessionId = item.kind === 'event' ? item.event.session_id || terminalSessionId || '' : ''
    const displayedBody = (
      <SearchMatchContext.Provider value={match}>
        {body}
        {changeRef && <ReplyFileChanges reference={changeRef} />}
        {linkedPRs && item.kind === 'event' && (
          <ReplyLinkedPullRequests
            pullRequests={linkedPRs}
            sessionId={replySessionId}
            workspacePath={changeRef?.workspacePath}
            cardGroups={changeRef?.summary?.groups}
          />
        )}
        {slackWaitsHere && (
          <ReplySlackWaits
            waits={slackWaitsHere}
            sessionId={slackSessionId}
            onChange={refreshSlackWaits}
          />
        )}
        {slackReadOffersHere && (
          <ReplySlackReadOffers
            offers={slackReadOffersHere}
            sessionId={slackSessionId}
            streaming={turnStreamingNow}
            onStarted={refreshSlackWaits}
          />
        )}
        {!slackReadOffersHere && emailSendOffersHere && (
          <ReplyEmailWatchOffers
            offers={emailSendOffersHere}
            sessionId={slackSessionId}
            streaming={turnStreamingNow}
          />
        )}
        {!slackWaitsHere && !slackReadOffersHere && !emailSendOffersHere && linkWatchOffersHere && linkWatchOffersHere.length > 0 && (
          <ReplyLinkWatchOffers
            offers={linkWatchOffersHere}
            sessionId={slackSessionId}
            streaming={turnStreamingNow}
            onStarted={refreshSlackWaits}
          />
        )}
        {reviewOutcome && <ReplyReviewOutcome outcome={reviewOutcome} />}
      </SearchMatchContext.Provider>
    )
    const matchStyle = match
      ? 'ring-1 ring-inset ring-yellow-400/70 bg-yellow-400/5'
      : railJumpKey === item.key
        ? 'rounded-lg ring-1 ring-inset ring-primary/50 bg-primary/5 transition-colors duration-300'
        : ''
    if (!slot?.agent) {
      return <div data-theme-chat-row="" data-transcript-key={item.key} data-testid={testId} className={`flow-root px-3 py-0.5 ${matchStyle}`}>{displayedBody}</div>
    }
    // One block per agent turn: the header once at the top, then every
    // tool batch, thought and reply of that turn on the same rail.
    return (
      <div data-theme-chat-row="" data-transcript-key={item.key} data-testid={testId} className={`flow-root px-2 max-md:px-3 ${matchStyle}`}>
        <div className={`${AGENT_BLOCK_CLASS} ${slot.first ? 'mt-4' : ''} ${slot.last ? 'mb-2' : ''}`}>
          {slot.first && <AssistantTurnHeader event={slot.header} label={assistantLabel} />}
          <ChatElementDisclosureContext.Provider value={disclosureContextFor(disclosureValues, slot.widgetScope ?? item.key)}>
            {displayedBody}
          </ChatElementDisclosureContext.Provider>
          {/* The server's active turn also owns replies before a queued user bubble. */}
          {slot.last && slot.done && !(rd.turnStartedAt !== undefined && Date.parse(slot.done.at) >= rd.turnStartedAt) && !(workingNow && index === rd.lastActiveItemIndex) && <TurnDoneSummary done={slot.done} />}
        </div>
      </div>
    )
  }, [
    closedCodingAgentQuestions,
    onAnswerCodingAgentQuestion,
    dockedCodingAgentQuestion,
    streamingNativeBlock,
    streamingChatUIMode,
    hasRuntimeActivity,
    onSendMessage,
    onResendMessage,
    onFixVisual,
    renderInteraction,
    assistantLabel,
    assistantIcon,
    workingNow,
    turnPhase,
    toolLayout,
    searchable,
    showThinking,
    onRetryLastMessage,
    searchMatch,
    slackWaits,
    projectTriggers,
    terminalSessionId,
    slackSessionId,
    refreshSlackWaits,
    railJumpKey,
    disclosureValues,
  ])
  const prevRenderItemRef = useRef<typeof renderTranscriptItem | null>(null)
  useEffect(() => {
    if (prevRenderItemRef.current !== null && prevRenderItemRef.current !== renderTranscriptItem) {
      railMeasurePerfRef.current.itemContentRebuilds += 1
    }
    prevRenderItemRef.current = renderTranscriptItem
  }, [renderTranscriptItem])

  if (listData.length === 0) {
    const state = (terminal?.state || '').trim().toLowerCase()
    const failed = state === 'failed' || state === 'error' || state === 'stale'
    const completed = state === 'completed' || state === 'closing'
    const Icon = error ? XCircle : failed ? XCircle : completed ? CheckCircle2 : CircleDashed
    const title = loading
      ? 'Loading conversation…'
      : error
        ? 'Conversation could not be loaded.'
        : failed
      ? 'This agent did not finish.'
      : completed
        ? 'This agent completed.'
        : 'Waiting for this agent to begin.'
    const detail = loading ? 'Fetching saved messages…' : error || (completed || failed
      ? 'Conversation details are not available for this retained run.'
      : 'Its conversation will appear here when the first event arrives.')
    return (
      <div
        data-theme-surface="empty"
        data-testid="terminal-clear-view-empty"
        className={`flex min-w-0 flex-1 items-center justify-center overflow-y-auto px-5 py-8 ${surfaceClassName ?? 'bg-background'}`}
      >
        <div className="flex max-w-md items-start gap-3 text-left">
          <Icon
            className={`mt-0.5 h-5 w-5 shrink-0 ${
              error || failed
                ? 'text-red-400'
                : completed
                  ? 'text-emerald-400'
                  : loading
                    ? 'animate-spin text-cyan-400'
                    : 'text-cyan-400'
            }`}
          />
          <div>
            <div className="text-sm font-medium text-foreground">{title}</div>
            <div className="mt-1 text-xs leading-5 text-muted-foreground">{detail}</div>
            {error && onRetry && (
              <button
                type="button"
                onClick={onRetry}
                className="mt-3 rounded border border-border px-2.5 py-1 text-xs text-foreground/90 hover:bg-muted"
              >
                Retry
              </button>
            )}
          </div>
        </div>
      </div>
    )
  }

  return (
    <div
      ref={rootRef}
      data-chat-find-root={searchable ? '' : undefined}
      tabIndex={-1}
      data-theme-surface="chat"
      data-testid={TID.CHAT_MESSAGES}
      className={`relative flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden ${surfaceClassName ?? 'bg-background'}`}
      onClickCapture={scroll.preserveDisclosure}
    >
      <AppearanceSurfaceDecorations target="chat" />
      {searchable && <PinnedGoalBar events={events} onCommand={onGoalCommand} />}
      {searchable && <TranscriptFind rootRef={rootRef} rows={searchRows} onSelect={selectSearchMatch} hasOlder={hasOlder} loadingOlder={loadingOlder} onLoadOlder={onLoadOlder} />}
      {error && (
        <div className="flex shrink-0 items-center border-b border-red-900/60 bg-red-950/25 px-3 py-1.5 text-[11px] text-red-300">
          <span className="truncate">Refresh failed: {error}</span>
          {onRetry && (
            <button type="button" onClick={onRetry} className="ml-auto shrink-0 text-red-200 hover:text-white">
              Retry
            </button>
          )}
        </div>
      )}
      {/* Virtualized: the tree inherited this from EventHierarchy. A flat list
          that rendered every event would regress long sessions badly. */}
      <BackgroundCommandContext.Provider value={canBackgroundCommand}>
      <UserMessageTurnActionsContext.Provider value={userMessageTurnActions}>
      <MessageContextMenuContext.Provider value={setContextMenu}>
      <div
        className={`relative flex min-h-0 flex-1 flex-col ${showTurnRail ? 'md:pr-4' : ''}`}
        onMouseMove={showTurnRail ? handleRailZoneMouseMove : undefined}
        onMouseLeave={showTurnRail ? handleRailZoneMouseLeave : undefined}
      >
      {showTurnRail && (
        <ChatTurnRail
          turns={turnRailEntries}
          visibleRange={visibleRange}
          scopeKey={turnRailScopeKey}
          revealed={railScrollActive || railEdgeHovered}
          hasOlder={hasOlder}
          loadingOlder={loadingOlder}
          onLoadOlder={onLoadOlder ? handleEarlierMessages : undefined}
          onJumpToTurn={handleJumpToTurn}
          onForkFromTurn={onForkFromMessage ? handleForkFromTurn : undefined}
          forkingFromTurn={forkingFromMessage}
          savedPoints={savedTurnPoints}
          onToggleSavePoint={handleToggleSavePoint}
        />
      )}
      <Virtuoso
        // Virtuoso reads initialTopMostItemIndex only when it mounts. A chat
        // opened while its history is still loading mounted at index 0 and then
        // jumped to the bottom once rows arrived (0 -> 40,328 -> 45,948 px,
        // 2026-10-07). Remount once, while the list is still empty, when the
        // starting position is known, so it opens at the bottom (or the saved
        // reading position) without a visible jump.
        key={initialPosition ? 'positioned' : 'loading'}
        ref={virtuosoRef}
        data={listData}
        components={transcriptComponents}
        context={historyContext}
        className={`min-h-0 flex-1 [overflow-anchor:none] ${searchable ? 'no-scrollbar' : 'custom-scrollbar'}`}
        style={scroll.positioned ? undefined : VIRTUOSO_HIDDEN_STYLE}
        scrollerRef={handleScrollerRef}
        rangeChanged={showTurnRail ? handleRangeChanged : undefined}
        atBottomStateChange={handleAtBottomStateChange}
        atBottomThreshold={24}
        firstItemIndex={firstItemIndex}
        followOutput={false}
        totalListHeightChanged={scroll.heightChanged}
        tabIndex={0}
        aria-label="Conversation messages"
        // Render a lean buffer on the initial mount frame for fast tab switches,
        // then expand well beyond the viewport after paint so scrolling has no pop-in (#8300).
        increaseViewportBy={fullViewportOverscan ? VIRTUOSO_INCREASE_VIEWPORT_BY : VIRTUOSO_INITIAL_VIEWPORT_BY}
        initialTopMostItemIndex={initialPosition ?? 0}
        computeItemKey={computeTranscriptItemKey}
        itemContent={renderTranscriptItem}
      />
      <SlackDraftCards
        sessionId={slackSessionId}
        waits={slackWaits}
        refreshSignal={events?.length ?? 0}
        onChanged={refreshSlackWaits}
      />
      </div>
      </MessageContextMenuContext.Provider>
      </UserMessageTurnActionsContext.Provider>
      </BackgroundCommandContext.Provider>
      <MessageContextMenuPortal menu={contextMenu} onClose={closeContextMenu} />
      {!scroll.following && !isAtTranscriptEnd && (
        <div className="absolute inset-x-0 bottom-3 z-10 flex justify-center pointer-events-none">
          <button type="button" onClick={scroll.jumpToLatest} className="pointer-events-auto flex items-center gap-1 rounded-full border border-border bg-background px-3 py-1.5 text-xs text-foreground shadow-md hover:bg-muted">
            <ChevronDown className="h-3.5 w-3.5" /> Jump to latest
          </button>
        </div>
      )}
    </div>
  )
}

// Custom product renderers can keep their existing live-text cue until they
// opt into the shared lifecycle indicator.
const LiveAssistantTranscript: React.FC<{ nativeBlock?: boolean; sessionId?: string; text: string; status: string; showWriting: boolean; chatUIStreamMode: 'progressive' | 'complete' }> = memo(({ sessionId, text: propText, status: propStatus, showWriting, chatUIStreamMode, nativeBlock }) => {
  const storeText = useChatStore(state => (sessionId ? state.streamingText[sessionId] || '' : ''))
  const storeStatus = useChatStore(state => (sessionId ? state.streamingStatus[sessionId] || '' : ''))
  const text = sessionId ? storeText : propText
  const status = sessionId ? storeStatus : propStatus
  return text ? (
    <article data-testid={TID.CHAT_MESSAGE} data-role="assistant" data-theme-message-role="assistant" className={nativeBlock ? NATIVE_PROSE_CLASS : 'py-1'}>
      <div className="[&_li]:!text-[length:calc(14px*var(--chat-scale,1))] [&_p]:!text-[length:calc(14px*var(--chat-scale,1))] [&_li]:!leading-[calc(24px*var(--chat-scale,1))] [&_p]:!leading-[calc(24px*var(--chat-scale,1))]">
        <ConversationMarkdownRenderer chatElementStream={chatUIStreamMode === 'progressive' ? 'progressive' : 'pending'} content={text} framed={false} maxHeight="none" copyableCode />
      </div>
      {showWriting && <span aria-label="Writing" className="mt-1 inline-block h-1.5 w-1.5 animate-pulse rounded-full bg-cyan-400" />}
    </article>
  ) : status ? (
    // Virtuoso receives this row whenever the backend has tool/status progress
    // but no assistant prose yet. Returning null made it a zero-height item,
    // which breaks its measurements and leaves new user messages off-screen.
    // Keep it visually quiet while giving the virtual list a real anchor for
    // the one-time tool/status scroll.
    <div aria-hidden="true" className="h-px" data-testid="terminal-live-status-anchor" />
  ) : null
})

const VIRTUOSO_INITIAL_VIEWPORT_BY = { top: 200, bottom: 100 }
const VIRTUOSO_INCREASE_VIEWPORT_BY = { top: 1200, bottom: 600 }
const VIRTUOSO_HIDDEN_STYLE: React.CSSProperties = { visibility: 'hidden' }
const computeTranscriptItemKey = (_: number, item: TranscriptRenderItem) => item.key
const disclosureContextCache = new WeakMap<Map<string, boolean>, Map<string, { values: Map<string, boolean>; scope: string }>>()
function disclosureContextFor(values: Map<string, boolean> | null | undefined, scope: string) {
  if (!values) return null
  let byScope = disclosureContextCache.get(values)
  if (!byScope) {
    byScope = new Map()
    disclosureContextCache.set(values, byScope)
  }
  let ctx = byScope.get(scope)
  if (!ctx) {
    ctx = { values, scope }
    byScope.set(scope, ctx)
  }
  return ctx
}

// Memoized: the parent re-renders on every terminal poll, and re-rendering the
// whole transcript each time would defeat EventDispatcher's own memoization.
export const TerminalEventTranscript = memo(function TerminalEventTranscript(props: TerminalEventTranscriptProps) {
  const key = props.scrollKey ?? props.terminal?.terminal_id ?? props.events?.find(event => event.session_id)?.session_id
  const readingState = useMemo(() => key ? transcriptReadingState(key) : { following: true, disclosures: new Map<string, boolean>() }, [key])
  const turnPhase = useMemo(() => currentTurnPhase(props.events), [props.events])
  const compacting = turnPhase?.phase === 'compacting' ? (turnPhase.text || 'Compacting this chat') : ''
  return <ChatCompactingContext.Provider value={compacting}><DisclosureContext.Provider value={readingState.disclosures}>
    <MessageEditContext.Provider value={props.messageEdit ?? null}>
      <TerminalEventTranscriptInner key={key ?? 'unscoped'} {...props} readingState={readingState} readingKey={key} serverPhase={turnPhase} />
    </MessageEditContext.Provider>
  </DisclosureContext.Provider></ChatCompactingContext.Provider>
})
