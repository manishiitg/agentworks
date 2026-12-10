import type { ConditionTrigger, ReplyWaitConfig, ReplyWaitMode, ReplyWaitSource } from '../api/conditionTriggers'
import type { PollingEvent } from '../services/api-types'
import { normalizeTranscriptChunkEvents } from './transcriptChunkUpdates'

// Wait for replies (#5550, #5723, #5798): Slack threads and GitHub PRs/issues.
// Each wait shows under the reply that sent it, and active watches also appear
// as small app icons on the chat row in the left menu.

export type SlackWaitStatus = 'waiting' | 'error' | 'done' | 'expired' | 'stopped'
export type ActiveWatchSource = 'slack' | 'github'

export interface ActiveWatchMark {
  source: ActiveWatchSource
  error: boolean
  count: number
}

export interface SessionActiveWatches {
  marks: ActiveWatchMark[]
  hasError: boolean
  tooltip: string
  total: number
}

export function replyWaitDeliveredCount(wait: ConditionTrigger): number {
  return wait.reply_wait_replies ?? 0
}

/** Resolve the effective 4-state reply mode, staying backward-compatible with legacy auto_reply (#6961). */
export function effectiveReplyMode(rw?: ReplyWaitConfig | null): ReplyWaitMode {
  if (!rw) return 'draft'
  if (rw.reply_mode) return rw.reply_mode
  return rw.auto_reply ? 'full' : 'draft'
}

export function replyModeLabel(mode: ReplyWaitMode): string {
  switch (mode) {
    case 'observe': return 'Observe'
    case 'draft': return 'Draft & ask'
    case 'safe': return 'Auto (safe)'
    case 'full': return 'Auto (full)'
  }
}

export function replyModeDescription(mode: ReplyWaitMode): string {
  switch (mode) {
    case 'observe': return 'Reads messages and updates notes. Server blocks all outbound sends.'
    case 'draft': return 'Holds outbound replies as a 1-click Send / Edit / Skip card for your approval.'
    case 'safe': return 'Reacts and answers clear factual replies; holds uncertain or sensitive ones as drafts.'
    case 'full': return 'Replies directly as you, following any custom channel rule below.'
  }
}

export function slackWaitStatus(wait: ConditionTrigger): SlackWaitStatus {
  const replies = replyWaitDeliveredCount(wait)
  if (wait.enabled && !wait.completed_at) return wait.last_status === 'error' ? 'error' : 'waiting'
  if (replies > 0) return 'done'
  return wait.completed_at ? 'expired' : 'stopped'
}

export function isReplyWaitTrigger(wait: ConditionTrigger): boolean {
  return Boolean(wait.reply_wait)
}

export function replyWaitSessionId(wait: ConditionTrigger): string {
  return wait.reply_wait?.session_id || wait.github_pr?.session_id || ''
}

export function activeWatchSourceOf(wait: ConditionTrigger): ActiveWatchSource | null {
  if (wait.github_pr) return 'github'
  if (!wait.reply_wait) return null
  const src: ReplyWaitSource = wait.reply_wait.source
  if (src === 'slack') return 'slack'
  if (src === 'github_issue') return 'github'
  return null
}

export function activeWatchSourceLabel(source: ActiveWatchSource): string {
  switch (source) {
    case 'slack': return 'Slack'
    case 'github': return 'GitHub'
  }
}

/** "Message in #launch-plan" for a channel; "Direct message", "Group message" (#5650: not "Message in a direct message"). */
export function slackWaitWhere(label?: string): string {
  if (!label) return 'Slack message'
  if (label.startsWith('#')) return `Message in ${label}`
  const plain = label.replace(/^an? /, '')
  return plain.charAt(0).toUpperCase() + plain.slice(1)
}

export function replyWaitWhere(wait: ConditionTrigger): string {
  if (wait.reply_wait) {
    if (wait.reply_wait.source === 'slack') return slackWaitWhere(wait.reply_wait.label)
    if (wait.reply_wait.label) return wait.reply_wait.label
    const src = activeWatchSourceOf(wait)
    return src ? `${activeWatchSourceLabel(src)} thread` : 'Reply wait'
  }
  if (wait.github_pr) return `${wait.github_pr.repository} #${wait.github_pr.number}`
  return wait.name || 'Watch'
}

/** "3 days", "1 day", "5 h", "20 min", or "ongoing" for long-term watches. */
export function slackWaitRemaining(expiresAt?: number, now = Date.now(), ongoing = false): string {
  if (ongoing || !expiresAt) return 'ongoing'
  const minutes = Math.max(0, Math.round((expiresAt * 1000 - now) / 60_000))
  if (minutes >= 36 * 60) return `${Math.round(minutes / (24 * 60))} days`
  if (minutes >= 20 * 60) return '1 day'
  if (minutes >= 60) return `${Math.round(minutes / 60)} h`
  return `${Math.max(1, minutes)} min`
}

/** Short label for the compact header live pill ("Alex Rivera", "#incidents", "Direct message"). */
export function slackWaitShortLabel(wait: ConditionTrigger): string {
  const label = wait.reply_wait?.label?.trim()
  if (label) {
    if (label.startsWith('#')) return label
    const plain = label.replace(/^an? /i, '')
    return plain.charAt(0).toUpperCase() + plain.slice(1)
  }
  return wait.reply_wait?.target_id || 'Slack'
}

export interface ParsedSlackUrl {
  url: string
  channelId: string
  messageTs?: string
  threadTs?: string
  isDirect: boolean
}

const SLACK_CHANNEL_RE = /^[A-Z0-9]{6,20}$/
const SLACK_TS_RE = /^[0-9]{10}\.[0-9]{6}$/
const SLACK_ARCHIVE_URL_RE = /https:\/\/(?:[a-z0-9-]+\.)?slack\.com\/archives\/([A-Z0-9]{6,20})(?:\/p([0-9]{16}))?(?:\?[^\s<>)]*)?/gi

/** Parse a Slack message, thread, or channel/DM archive URL (matches backend slackPickerLinkTarget). */
export function parseSlackArchiveUrl(raw: string): ParsedSlackUrl | null {
  const trimmed = raw.trim()
  let u: URL
  try {
    u = new URL(trimmed)
  } catch {
    return null
  }
  if (u.protocol !== 'https:' || !(u.hostname === 'slack.com' || u.hostname.endsWith('.slack.com'))) return null
  const parts = u.pathname.replace(/^\/+|\/+$/g, '').split('/')
  if (parts[0] !== 'archives' || !SLACK_CHANNEL_RE.test(parts[1] || '')) return null
  const channelId = parts[1]
  const isDirect = channelId.startsWith('D') || channelId.startsWith('G')
  if (parts.length === 2) {
    return { url: trimmed, channelId, isDirect }
  }
  if (parts.length === 3 && /^p[0-9]{16}$/.test(parts[2])) {
    const digits = parts[2].slice(1)
    const messageTs = `${digits.slice(0, 10)}.${digits.slice(10)}`
    const qThread = u.searchParams.get('thread_ts') || ''
    const threadTs = SLACK_TS_RE.test(qThread) ? qThread : (isDirect ? undefined : messageTs)
    return { url: trimmed, channelId, messageTs, threadTs, isDirect }
  }
  return null
}

/** Find the first Slack archive URL in a composer draft (bare or mixed with text). */
export function extractFirstSlackArchiveUrl(text: string): ParsedSlackUrl | null {
  if (!text || !text.includes('slack.com/archives/')) return null
  SLACK_ARCHIVE_URL_RE.lastIndex = 0
  const match = SLACK_ARCHIVE_URL_RE.exec(text)
  if (!match) return null
  return parseSlackArchiveUrl(match[0])
}

export interface ReplySlackReadOffer {
  key: string
  channelId: string
  threadTs?: string
  label: string
}

function slackReadToolBase(name: string): string {
  const idx = name.lastIndexOf('__')
  return idx >= 0 ? name.slice(idx + 2) : name
}

function parseSlackReadFromToolEvent(event: PollingEvent): ReplySlackReadOffer | null {
  if (event.type !== 'tool_call_start') return null
  const inner = (event.data?.data ?? event.data) as Record<string, unknown> | undefined
  if (!inner) return null
  let toolName = typeof inner.tool_name === 'string' ? inner.tool_name : ''
  const rawParams = inner.tool_params as Record<string, unknown> | undefined
  let argsObj: Record<string, unknown> | null = null
  const rawArgs = rawParams?.arguments
  if (typeof rawArgs === 'string') {
    try {
      const parsed = JSON.parse(rawArgs)
      if (parsed && typeof parsed === 'object') argsObj = parsed as Record<string, unknown>
    } catch {
      argsObj = null
    }
  } else if (rawArgs && typeof rawArgs === 'object') {
    argsObj = rawArgs as Record<string, unknown>
  }
  if (toolName === 'call_tool' && argsObj) {
    if (typeof argsObj.tool_name === 'string') toolName = argsObj.tool_name
    if (argsObj.arguments && typeof argsObj.arguments === 'object') {
      argsObj = argsObj.arguments as Record<string, unknown>
    }
  }
  const base = slackReadToolBase(toolName)
  if (base !== 'slack_read_channel' && base !== 'slack_read_thread') return null
  if (!argsObj) return null
  const channelId = typeof argsObj.channel_id === 'string' ? argsObj.channel_id.trim() : ''
  if (!SLACK_CHANNEL_RE.test(channelId)) return null
  const rawTs = typeof argsObj.message_ts === 'string'
    ? argsObj.message_ts.trim()
    : typeof argsObj.thread_ts === 'string'
      ? argsObj.thread_ts.trim()
      : ''
  const threadTs = base === 'slack_read_thread' && SLACK_TS_RE.test(rawTs) ? rawTs : undefined
  const label = channelId.startsWith('D')
    ? 'Slack DM'
    : channelId.startsWith('G')
      ? 'Slack group DM'
      : threadTs
        ? 'Slack thread'
        : 'Slack channel'
  return {
    key: `${channelId}:${threadTs || ''}`,
    channelId,
    threadTs,
    label,
  }
}

/**
 * Find Slack DMs/threads the agent read during each reply turn so the chat can offer
 * a 1-click "Watch for new replies" button under that reply (#5963). Skips targets
 * already watched by this session.
 */
export function slackReadTargetsByReply(
  events: PollingEvent[],
  replyIds: ReadonlySet<string>,
  existingWaits: ConditionTrigger[],
  sessionId: string,
): Map<string, ReplySlackReadOffer[]> {
  const result = new Map<string, ReplySlackReadOffer[]>()
  if (!events.length || !replyIds.size) return result
  const watchedKeys = new Set<string>()
  for (const w of existingWaits) {
    if (w.reply_wait?.source !== 'slack') continue
    if (sessionId && replyWaitSessionId(w) !== sessionId) continue
    watchedKeys.add(`${w.reply_wait.target_id}:${w.reply_wait.thread_id || ''}`)
    if (!w.reply_wait.thread_id) watchedKeys.add(`${w.reply_wait.target_id}:`)
  }
  const normalized = normalizeTranscriptChunkEvents(events)
  let pending = new Map<string, ReplySlackReadOffer>()
  for (const event of normalized) {
    if (sessionId && event.session_id && event.session_id !== sessionId) continue
    if (event.type === 'user_message') {
      pending = new Map()
      continue
    }
    const read = parseSlackReadFromToolEvent(event)
    if (read && !watchedKeys.has(read.key) && !watchedKeys.has(`${read.channelId}:`)) {
      pending.set(read.key, read)
      continue
    }
    if (event.id && replyIds.has(event.id) && pending.size > 0) {
      result.set(event.id, [...pending.values()].slice(0, 3))
      pending = new Map()
    }
  }
  return result
}

type ReplyRow = { id: string; timestamp?: string; session_id?: string }

/** Each reply wait (Slack or GitHub issue) goes under the first reply of this chat at or after it was sent. */
export function slackWaitsByReply(replies: ReplyRow[], waits: ConditionTrigger[], sessionId: string): Map<string, ConditionTrigger[]> {
  const result = new Map<string, ConditionTrigger[]>()
  const ordered = replies
    .filter(reply => (!reply.session_id || reply.session_id === sessionId) && reply.timestamp && !Number.isNaN(Date.parse(reply.timestamp)))
    .sort((a, b) => Date.parse(a.timestamp!) - Date.parse(b.timestamp!))
  // "Wait again" after the limit starts a new wait on the same item: show only the newest one.
  const latest = new Map<string, ConditionTrigger>()
  for (const wait of waits) {
    if (!wait.reply_wait) continue
    if (replyWaitSessionId(wait) !== sessionId) continue
    const key = `${wait.reply_wait.source}:${wait.reply_wait.target_id}:${wait.reply_wait.sent_id || ''}`
    const prior = latest.get(key)
    if (!prior || (prior.completed_at && !wait.completed_at) || (!!prior.completed_at === !!wait.completed_at && !prior.enabled && wait.enabled)) latest.set(key, wait)
  }
  for (const wait of latest.values()) {
    const rw = wait.reply_wait!
    let sentMs = Number.NaN
    if (rw.source === 'slack' && rw.sent_id) {
      sentMs = Number(rw.sent_id) * 1000
    } else if (wait.created_at) {
      // Async post-send hooks create the watch shortly after the tool finishes; allow a 10s window back.
      const parsed = Date.parse(wait.created_at)
      if (!Number.isNaN(parsed)) sentMs = parsed - 10_000
    }
    let reply = Number.isFinite(sentMs) ? ordered.find(row => Date.parse(row.timestamp!) >= sentMs) : undefined
    if (!reply && rw.source !== 'slack' && ordered.length > 0) {
      reply = ordered[ordered.length - 1]
    }
    if (!reply) continue
    result.set(reply.id, [...(result.get(reply.id) ?? []), wait])
  }
  return result
}

function summarizeWatches(list: ConditionTrigger[]): SessionActiveWatches {
  const bySource = new Map<ActiveWatchSource, ActiveWatchMark>()
  const lines: string[] = []
  let hasError = false
  for (const wait of list) {
    const source = activeWatchSourceOf(wait)
    if (!source) continue
    const err = wait.last_status === 'error'
    if (err) hasError = true
    const cur = bySource.get(source)
    if (!cur) bySource.set(source, { source, error: err, count: 1 })
    else { cur.count += 1; if (err) cur.error = true }
    const where = replyWaitWhere(wait)
    const preview = wait.reply_wait?.preview?.trim()
    lines.push(`${activeWatchSourceLabel(source)} · ${where}${preview ? ` — ${preview}` : ''}${err ? ' (can’t read)' : ''}`)
  }
  return {
    marks: [...bySource.values()],
    hasError,
    tooltip: lines.length ? `Watching: ${lines.join(', ')}` : '',
    total: list.length,
  }
}

/** Group active native watches (Slack and GitHub PRs/issues) by chat session ID, chat key, and chat ID. */
export function indexActiveWatches(triggers: ConditionTrigger[]): {
  bySession: Map<string, SessionActiveWatches>
  byChatKey: Map<string, SessionActiveWatches>
  byChatId: Map<string, SessionActiveWatches>
} {
  const sessionLists = new Map<string, ConditionTrigger[]>()
  const keyLists = new Map<string, ConditionTrigger[]>()
  const chatIdLists = new Map<string, ConditionTrigger[]>()
  const push = (map: Map<string, ConditionTrigger[]>, k: string | undefined, item: ConditionTrigger) => {
    if (!k) return
    const list = map.get(k)
    if (list) list.push(item)
    else map.set(k, [item])
  }
  for (const wait of triggers) {
    if (!wait.enabled || wait.completed_at) continue
    if (!activeWatchSourceOf(wait)) continue
    push(sessionLists, replyWaitSessionId(wait), wait)
    push(keyLists, wait.reply_wait?.chat_key || wait.github_pr?.chat_key, wait)
    if (wait.target?.kind === 'agent' && wait.target.chat_id && wait.target.chat_id !== 'new') {
      push(chatIdLists, wait.target.chat_id, wait)
    }
  }
  const toSummary = (src: Map<string, ConditionTrigger[]>) => {
    const out = new Map<string, SessionActiveWatches>()
    for (const [k, list] of src) {
      const summary = summarizeWatches(list)
      if (summary.marks.length > 0) out.set(k, summary)
    }
    return out
  }
  return {
    bySession: toSummary(sessionLists),
    byChatKey: toSummary(keyLists),
    byChatId: toSummary(chatIdLists),
  }
}
