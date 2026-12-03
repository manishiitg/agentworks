import type { PollingEvent } from '../services/api-types'
import { askAIDisplayText, hasAskAIMessage } from './askAIMessage'
import { attachmentDisplayName, getDisplaySafeUserMessageContent, getUserMessageAttachmentPaths } from './chatMessageContent'
import { stripNextSteps } from './nextSteps'
import { formatChatClock } from './relativeTime'
import {
  assistantReplyText,
  isExecutionPromptTranscriptMessage,
  isInternalTranscriptMessage,
} from './terminalEventTranscript'
import { isAutomaticContinueNotice } from '../components/chat/BackgroundWakeNotice'
import { isConversationContinuityNotice } from '../components/ConversationContinuityNotice'
import { agentInboxMessage } from '../components/AgentInboxMessage'

export const CHAT_TURN_RAIL_MIN_TURNS = 3

const SAVED_POINTS_STORAGE_PREFIX = 'agentworks:chat-saved-points:v1:'
const MAX_SAVED_POINTS_PER_CHAT = 200

const AGENT_RESPONSE_EVENT_TYPES = new Set([
  'agent_end',
  'background_agent_completed',
  'llm_generation_end',
  'orchestrator_agent_end',
  'unified_completion',
])

export type TurnRailSourceItem =
  | { kind: 'event'; key: string; event: PollingEvent }
  | { kind: 'live'; key: string; text: string; status: string }
  | { kind: string; key: string }

export interface ChatTurnRailEntry {
  key: string
  eventId: string
  savedKey: string
  canFork: boolean
  startListIndex: number
  endListIndex: number
  turnNumber: number
  prompt: string
  replyPreview: string
  timestamp: string
}

export interface VisibleIndexRange {
  startIndex: number
  endIndex: number
}

function eventPayload(event: PollingEvent): Record<string, unknown> {
  const outer = event.data
  if (!outer || typeof outer !== 'object') return {}
  const nested = (outer as { data?: unknown }).data
  return nested && typeof nested === 'object'
    ? nested as Record<string, unknown>
    : outer as Record<string, unknown>
}

function messageAttachmentPaths(metadata?: Record<string, unknown>): string[] {
  const value = metadata?.attachments
  if (!Array.isArray(value)) return []
  return value
    .map(item => typeof item === 'string' ? item : item && typeof item === 'object' && typeof (item as { path?: unknown }).path === 'string' ? (item as { path: string }).path : '')
    .filter(path => path.trim() !== '')
}

function extractUserPrompt(event: PollingEvent): string | null {
  if (event.type !== 'user_message') return null
  if (isInternalTranscriptMessage(event) || isExecutionPromptTranscriptMessage(event)) return null

  const payload = eventPayload(event)
  const rawContent = typeof payload.content === 'string' ? payload.content : ''
  const metadata = payload.metadata && typeof payload.metadata === 'object'
    ? payload.metadata as Record<string, unknown>
    : undefined

  if (isAutomaticContinueNotice(metadata?.system_notice_kind)) return null
  if (metadata?.source === 'agent_message' || agentInboxMessage(metadata)) return null

  const displayContent = typeof metadata?.display_content === 'string' ? metadata.display_content.trim() : ''
  if (isConversationContinuityNotice(rawContent) && !displayContent) return null

  const isTeamPair = metadata?.source === 'team_pair'
  const effectiveRaw = isTeamPair && displayContent ? displayContent : (displayContent || rawContent)
  const cleaned = getDisplaySafeUserMessageContent(effectiveRaw)
  const visible = hasAskAIMessage(cleaned) ? askAIDisplayText(cleaned) : cleaned
  const singleLine = visible.replace(/\s+/g, ' ').trim()
  if (singleLine) return singleLine

  const attachments = messageAttachmentPaths(metadata)
  const fallbackAttachments = attachments.length > 0 ? attachments : getUserMessageAttachmentPaths(rawContent)
  if (fallbackAttachments.length === 1) return attachmentDisplayName(fallbackAttachments[0]) || 'Attachment'
  if (fallbackAttachments.length > 1) return `${fallbackAttachments.length} attachments`
  return 'Message'
}

export function cleanReplyPreview(raw: string): string {
  const withoutNext = stripNextSteps(raw || '')
  if (!withoutNext.trim()) return ''
  return withoutNext
    // Drop fenced code delimiters while keeping brief code text readable.
    .replace(/```[^\n]*\n?/g, ' ')
    // Strip markdown links to their readable label.
    .replace(/\[([^\]]+)\]\([^)]+\)/g, '$1')
    // Strip leading heading / quote / bullet markers.
    .replace(/^\s*(?:#{1,6}\s+|>\s+|[-*+]\s+)/gm, '')
    // Strip inline emphasis and backticks.
    .replace(/[*_`~]/g, '')
    .replace(/\s+/g, ' ')
    .trim()
}

function formatEventClock(event: PollingEvent): string {
  const payload = eventPayload(event)
  const rawTimestamp = event.timestamp || (typeof payload.timestamp === 'string' ? payload.timestamp : '')
  return rawTimestamp && Number.isFinite(Date.parse(rawTimestamp))
    ? formatChatClock(rawTimestamp)
    : ''
}

export function stableUserMessageSavedKey(
  eventId: string | undefined,
  metadata: Record<string, unknown> | undefined,
  fallbackKey = '',
): string {
  const provisional = metadata?.provisional === true
  if (!provisional && typeof eventId === 'string' && eventId.trim()) return eventId.trim()
  const clientId = typeof metadata?.client_message_id === 'string' ? metadata.client_message_id.trim() : ''
  if (clientId) return `client:${clientId}`
  return fallbackKey
}

function stableSavedKey(itemKey: string, event: PollingEvent): string {
  const payload = eventPayload(event)
  const metadata = payload.metadata && typeof payload.metadata === 'object'
    ? payload.metadata as Record<string, unknown>
    : undefined
  return stableUserMessageSavedKey(event.id, metadata, itemKey)
}

function canForkEvent(event: PollingEvent): boolean {
  const payload = eventPayload(event)
  const metadata = payload.metadata && typeof payload.metadata === 'object'
    ? payload.metadata as Record<string, unknown>
    : undefined
  if (metadata?.provisional === true || metadata?.source === 'team_pair') return false
  return typeof event.id === 'string' && event.id.trim() !== '' && typeof event.sequence === 'number' && event.sequence > 0
}

/**
 * Extracts ordered user turns from the rendered transcript list so the left-gutter
 * turn rail can show one tick per user turn, track viewport overlap across the
 * whole turn (prompt + reply), and display a compact hover preview.
 */
export function extractChatTurnRailEntries(listData: readonly TurnRailSourceItem[]): ChatTurnRailEntry[] {
  const entries: ChatTurnRailEntry[] = []

  for (let i = 0; i < listData.length; i++) {
    const item = listData[i]
    if (item.kind !== 'event' || !('event' in item)) continue
    const prompt = extractUserPrompt(item.event)
    if (prompt === null) continue

    entries.push({
      key: item.key,
      eventId: item.event.id || '',
      savedKey: stableSavedKey(item.key, item.event),
      canFork: canForkEvent(item.event),
      startListIndex: i,
      endListIndex: i,
      turnNumber: entries.length + 1,
      prompt,
      replyPreview: '',
      timestamp: formatEventClock(item.event),
    })
  }

  for (let t = 0; t < entries.length; t++) {
    const entry = entries[t]
    const nextStart = t + 1 < entries.length ? entries[t + 1].startListIndex : listData.length
    entry.endListIndex = Math.max(entry.startListIndex, nextStart - 1)

    let preview = ''
    for (let i = entry.startListIndex + 1; i < nextStart; i++) {
      const item = listData[i]
      if (item.kind === 'event' && 'event' in item) {
        if (AGENT_RESPONSE_EVENT_TYPES.has(item.event.type || '')) {
          const text = cleanReplyPreview(assistantReplyText(item.event))
          if (text) preview = text
        }
      } else if (item.kind === 'live' && 'text' in item) {
        const text = cleanReplyPreview(item.text)
        if (text) preview = text
      }
    }
    entry.replyPreview = preview
  }

  return entries
}

/**
 * Returns the 0-based turn indices whose rendered rows (user bubble through
 * assistant reply) overlap the currently visible Virtuoso item range.
 */
export function visibleTurnIndices(
  turns: readonly ChatTurnRailEntry[],
  range: VisibleIndexRange | null,
): Set<number> {
  const visible = new Set<number>()
  if (!range || turns.length === 0) return visible
  const start = Math.min(range.startIndex, range.endIndex)
  const end = Math.max(range.startIndex, range.endIndex)
  for (let i = 0; i < turns.length; i++) {
    const turn = turns[i]
    if (turn.endListIndex >= start && turn.startListIndex <= end) {
      visible.add(i)
    }
  }
  return visible
}

function storageKeyForScope(scopeKey: string): string {
  return `${SAVED_POINTS_STORAGE_PREFIX}${scopeKey}`
}

export function loadSavedTurnPoints(scopeKey: string): Set<string> {
  const trimmed = scopeKey.trim()
  if (!trimmed || typeof window === 'undefined') return new Set()
  try {
    const raw = window.localStorage.getItem(storageKeyForScope(trimmed))
    if (!raw) return new Set()
    const parsed: unknown = JSON.parse(raw)
    if (!Array.isArray(parsed)) return new Set()
    return new Set(parsed.filter((value): value is string => typeof value === 'string' && value.trim() !== ''))
  } catch {
    return new Set()
  }
}

export function persistSavedTurnPoints(scopeKey: string, saved: ReadonlySet<string>): void {
  const trimmed = scopeKey.trim()
  if (!trimmed || typeof window === 'undefined') return
  try {
    const key = storageKeyForScope(trimmed)
    if (saved.size === 0) {
      window.localStorage.removeItem(key)
      return
    }
    const bounded = [...saved].slice(-MAX_SAVED_POINTS_PER_CHAT)
    window.localStorage.setItem(key, JSON.stringify(bounded))
  } catch {
    // Ignore storage quota / private browsing errors cleanly.
  }
}

export function toggleSavedTurnPoint(scopeKey: string, savedKey: string, current: ReadonlySet<string>): Set<string> {
  const next = new Set(current)
  if (next.has(savedKey)) {
    next.delete(savedKey)
  } else {
    next.add(savedKey)
  }
  persistSavedTurnPoints(scopeKey, next)
  return next
}
