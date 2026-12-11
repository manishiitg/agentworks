import type { ConditionGitHubPRMode, ConditionTrigger, ReplyWaitConfig, ReplyWaitMode, ReplyWaitSource } from '../api/conditionTriggers'
import type { CrewPanel } from '../generated/crew-panel'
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

export function githubPRModeLabel(mode?: ConditionGitHubPRMode | string): string {
  switch (mode) {
    case 'checks': return 'Checks'
    case 'deployment': return 'Deploy'
    case 'autofix': return 'Auto-fix'
    case 'ready':
    default:
      return 'Merge-ready'
  }
}

export function githubPRModeDescription(mode?: ConditionGitHubPRMode | string): string {
  switch (mode) {
    case 'checks': return 'Watches CI checks for this commit and reports once they finish.'
    case 'deployment': return 'Watches deployment checks for this commit and reports once done.'
    case 'autofix': return 'Fixes failing checks, conflicts, and review comments as commits land. Never merges.'
    case 'ready':
    default:
      return 'Fixes checks, conflicts, out-of-date branch, and review comments until ready. Never merges.'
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

/** True for active or resumable (paused, non-expired, non-completed) Slack watches (#7010). */
export function isManageableSlackWait(wait: ConditionTrigger, now = Date.now()): boolean {
  const rw = wait.reply_wait
  if (rw?.source !== 'slack' || wait.completed_at) return false
  if (wait.enabled) return true
  return Boolean(rw.ongoing) || !rw.expires_at || rw.expires_at * 1000 > now
}

/** True for active or resumable (paused, non-expired, non-completed) Slack, GitHub, or agent-targeted app watches bound to a chat (#7035, #7046). */
export function isManageableSessionWatch(wait: ConditionTrigger, now = Date.now()): boolean {
  if (wait.completed_at) return false
  if (wait.github_pr) return true
  const rw = wait.reply_wait
  if (rw) {
    if (rw.source !== 'slack' && rw.source !== 'github_issue') return false
    if (wait.enabled) return true
    return Boolean(rw.ongoing) || !rw.expires_at || rw.expires_at * 1000 > now
  }
  return wait.target?.kind === 'agent' && Boolean(wait.target.chat_id) && wait.target.chat_id !== 'new'
}

export type AppWatchKind = 'gmail' | 'inbox' | 'google' | 'linear' | 'notion' | 'watcher'

/** Classify non-Slack / non-GitHub Watchers (Gmail, Google apps, Linear, Notion, custom) for icons and badges (#7046). */
export function appWatchBadge(wait: ConditionTrigger): { kind: AppWatchKind; label: string } {
  if (wait.check_mode === 'inbox') {
    if (wait.email_source === 'personal_gmail') return { kind: 'gmail', label: 'Gmail' }
    return { kind: 'inbox', label: 'Inbox' }
  }
  const haystack = `${wait.name || ''} ${wait.target?.message || ''}`.toLowerCase()
  if (haystack.includes('linear')) return { kind: 'linear', label: 'Linear' }
  if (haystack.includes('notion')) return { kind: 'notion', label: 'Notion' }
  if (haystack.includes('gmail') || haystack.includes('google') || haystack.includes('docs') || haystack.includes('sheets') || haystack.includes('slides') || haystack.includes('drive')) {
    return { kind: 'google', label: 'Google' }
  }
  return { kind: 'watcher', label: 'Watcher' }
}

/** Compact pill label for any chat-bound Slack, GitHub, or app watch (#7035, #7046). */
export function sessionWatchShortLabel(wait: ConditionTrigger): string {
  if (wait.github_pr) return `PR #${wait.github_pr.number}`
  if (wait.reply_wait?.source === 'github_issue') {
    const raw = (wait.reply_wait.label || wait.reply_wait.target_id || '').trim()
    const match = raw.match(/#(\d+)$/)
    if (match) return `Issue #${match[1]}`
    return raw || 'GitHub issue'
  }
  if (wait.reply_wait?.source === 'slack') return slackWaitShortLabel(wait)
  if (wait.check_mode === 'inbox') return wait.email_source === 'personal_gmail' ? 'Gmail' : 'Inbox'
  return (wait.name || '').trim() || appWatchBadge(wait).label
}

/** Build an agentic repair prompt so the LLM can inspect, fix, and resume a failing Watcher (#7061). */
export function buildFixWatcherPrompt(watch: ConditionTrigger): string {
  const parts = [
    `Fix the failing Watcher "${watch.name || watch.id}" (id: ${watch.id}${watch.revision ? `, expected_revision: ${watch.revision}` : ''}${watch.script ? `, script: ${watch.script}` : ''}).`,
    watch.last_error ? `Last error: ${watch.last_error}` : '',
    'Inspect its saved config, script (read_script), and recent history using the automations tool (scope=watcher).',
    'Fix the root cause (for example: cap emitted events to at most 20 per check with cursor pagination, use connected-app MCP/integration reads instead of missing secrets, or update broken filters), run action=check to confirm it succeeds, make sure it is enabled, and tell me in one short line what you fixed.',
  ].filter(Boolean)
  return parts.join('\n')
}

/** Build a prompt to edit/tune a Watcher with the chat agent (#7061). */
export function buildEditWatcherPrompt(watch: ConditionTrigger): string {
  return `Edit Watcher "${watch.name || watch.id}" (id: ${watch.id}${watch.revision ? `, expected_revision: ${watch.revision}` : ''}). Inspect its saved config and script (read_script) with the automations tool (scope=watcher), briefly summarize what it watches right now, and ask me what I want to improve or change.`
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

const SLACK_READ_TOOL_NAMES = new Set([
  'slack_read_channel',
  'slack_read_thread',
  'slack_read_messages',
  'slack_get_channel_history',
  'slack_get_thread_replies',
])

const SLACK_THREAD_READ_TOOL_NAMES = new Set([
  'slack_read_thread',
  'slack_get_thread_replies',
])

const EMAIL_SEND_TOOL_NAMES = new Set([
  'send_email',
  'gmail_send',
  'gmail_send_message',
  'gmail_reply',
  'reply_email',
  'send_gmail',
])

function extractToolStartCall(event: PollingEvent): { base: string; argsObj: Record<string, unknown> } | null {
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
  if (!argsObj) return null
  return { base: slackReadToolBase(toolName), argsObj }
}

function parseSlackReadFromToolEvent(event: PollingEvent): ReplySlackReadOffer | null {
  const call = extractToolStartCall(event)
  if (!call || !SLACK_READ_TOOL_NAMES.has(call.base)) return null
  const { base, argsObj } = call
  const channelId = typeof argsObj.channel_id === 'string'
    ? argsObj.channel_id.trim()
    : typeof argsObj.channel === 'string'
      ? argsObj.channel.trim()
      : ''
  if (!SLACK_CHANNEL_RE.test(channelId)) return null
  const rawTs = typeof argsObj.message_ts === 'string'
    ? argsObj.message_ts.trim()
    : typeof argsObj.thread_ts === 'string'
      ? argsObj.thread_ts.trim()
      : ''
  const threadTs = SLACK_THREAD_READ_TOOL_NAMES.has(base) && SLACK_TS_RE.test(rawTs) ? rawTs : undefined
  const rawChannelName = typeof argsObj.channel_name === 'string' ? argsObj.channel_name.trim().replace(/^#/, '') : ''
  const label = rawChannelName
    ? `#${rawChannelName}`
    : channelId.startsWith('D')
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

export interface ReplyEmailSendOffer {
  key: string
  recipient: string
  subject?: string
  threadId?: string
  label: string
}

function firstEmailRecipient(raw: unknown): string {
  if (typeof raw === 'string') {
    const first = raw.split(',')[0]?.trim() || ''
    return first.slice(0, 120)
  }
  if (Array.isArray(raw)) {
    for (const entry of raw) {
      if (typeof entry === 'string' && entry.trim()) return entry.trim().slice(0, 120)
    }
  }
  return ''
}

function parseEmailSendFromToolEvent(event: PollingEvent): ReplyEmailSendOffer | null {
  const call = extractToolStartCall(event)
  if (!call) return null
  const { base, argsObj } = call
  if (!EMAIL_SEND_TOOL_NAMES.has(base)) return null
  const recipient = firstEmailRecipient(argsObj.to ?? argsObj.recipient ?? argsObj.recipients)
  const subject = typeof argsObj.subject === 'string' ? argsObj.subject.trim().slice(0, 120) : ''
  const threadId = typeof argsObj.thread_id === 'string'
    ? argsObj.thread_id.trim()
    : typeof argsObj.threadId === 'string'
      ? argsObj.threadId.trim()
      : ''
  if (!recipient && !subject && !threadId) return null
  const key = `email:${(threadId || `${recipient.toLowerCase()}|${subject.toLowerCase()}`).slice(0, 160)}`
  const label = recipient || subject || 'this email thread'
  return {
    key,
    recipient,
    ...(subject ? { subject } : {}),
    ...(threadId ? { threadId } : {}),
    label,
  }
}

/**
 * Find Slack DMs/threads/channels the agent read during each reply turn so the chat can offer
 * a 1-click Watch chip under that reply (#5963, #6984). Skips targets already watched by
 * this session or by an active project-wide Slack Watcher.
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
    const sameSession = !sessionId || replyWaitSessionId(w) === sessionId
    const activeProjectWatch = Boolean(w.enabled && !w.completed_at)
    if (!sameSession && !activeProjectWatch) continue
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
      result.set(event.id, [...pending.values()].slice(0, 1))
      pending = new Map()
    }
  }
  return result
}

/**
 * Find emails sent during each reply turn so the chat can offer a 1-click
 * "Watch for a reply" chip under that reply (#6984). Suppressed when an active
 * personal Gmail / inbox Watcher already runs in the project.
 */
export function emailSendTargetsByReply(
  events: PollingEvent[],
  replyIds: ReadonlySet<string>,
  projectTriggers: ConditionTrigger[],
  sessionId: string,
): Map<string, ReplyEmailSendOffer[]> {
  const result = new Map<string, ReplyEmailSendOffer[]>()
  if (!events.length || !replyIds.size) return result
  const hasActiveGmailWatcher = projectTriggers.some(
    t => t.enabled && !t.completed_at && (t.check_mode === 'inbox' || t.email_source === 'personal_gmail'),
  )
  if (hasActiveGmailWatcher) return result
  const normalized = normalizeTranscriptChunkEvents(events)
  let pending = new Map<string, ReplyEmailSendOffer>()
  for (const event of normalized) {
    if (sessionId && event.session_id && event.session_id !== sessionId) continue
    if (event.type === 'user_message') {
      pending = new Map()
      continue
    }
    const sent = parseEmailSendFromToolEvent(event)
    if (sent) {
      pending.set(sent.key, sent)
      continue
    }
    if (event.id && replyIds.has(event.id) && pending.size > 0) {
      result.set(event.id, [...pending.values()].slice(0, 1))
      pending = new Map()
    }
  }
  return result
}

const WATCHER_NUDGE_DISMISS_PREFIX = 'agentworks.watcher-nudges-dismissed:'
const MAX_DISMISSED_NUDGES = 100

function readDismissedNudgeSet(projectId: string): string[] {
  if (!projectId || typeof window === 'undefined') return []
  try {
    const raw = window.localStorage.getItem(`${WATCHER_NUDGE_DISMISS_PREFIX}${projectId}`)
    if (!raw) return []
    const parsed = JSON.parse(raw)
    return Array.isArray(parsed) ? parsed.filter((v): v is string => typeof v === 'string') : []
  } catch {
    return []
  }
}

export function isWatcherNudgeDismissed(projectId: string, key: string): boolean {
  if (!projectId || !key) return false
  return readDismissedNudgeSet(projectId).includes(key)
}

export function dismissWatcherNudge(projectId: string, key: string): void {
  if (!projectId || !key || typeof window === 'undefined') return
  try {
    const existing = readDismissedNudgeSet(projectId).filter(item => item !== key)
    existing.push(key)
    const trimmed = existing.length > MAX_DISMISSED_NUDGES ? existing.slice(existing.length - MAX_DISMISSED_NUDGES) : existing
    window.localStorage.setItem(`${WATCHER_NUDGE_DISMISS_PREFIX}${projectId}`, JSON.stringify(trimmed))
  } catch {
    // Storage unavailable; keep session-only dismissal.
  }
}

export function restoreWatcherNudge(projectId: string, key: string): void {
  if (!projectId || !key || typeof window === 'undefined') return
  try {
    const remaining = readDismissedNudgeSet(projectId).filter(item => item !== key)
    window.localStorage.setItem(`${WATCHER_NUDGE_DISMISS_PREFIX}${projectId}`, JSON.stringify(remaining))
  } catch {
    // Storage unavailable.
  }
}

export type ConnectedWatchSourceKind = 'slack' | 'github' | 'gmail'

export interface ProjectWatcherNudgeSummary {
  panelLoaded: boolean
  connectedSources: ConnectedWatchSourceKind[]
  totalWatcherCount: number
  activeWatcherCount: number
  ongoingWatcherCount: number
  autopilotExists: boolean
  autopilotOn: boolean
}

/**
 * Derive project-level Watcher nudge eligibility from cached CrewPanel + triggers (#6984):
 * - First connect: 0 Watchers ever created (including disabled/completed) + >=1 connected source.
 * - Optional Autopilot bridge: >=2 ongoing Watchers + Autopilot off.
 */
export function summarizeProjectWatcherNudgeState(
  triggers: ConditionTrigger[],
  panel?: CrewPanel,
): ProjectWatcherNudgeSummary {
  const connected = new Set<ConnectedWatchSourceKind>()
  if (panel) {
    const githubRow = panel.sections.find(s => s.id === 'github')?.rows[0]
    if (githubRow?.connected === true) connected.add('github')
    for (const sec of panel.sections) {
      for (const row of sec.rows) {
        if (!row.connected) continue
        const dest = (row.destination || '').toLowerCase()
        const id = (row.id || '').toLowerCase()
        const label = (row.label || '').toLowerCase()
        if (dest.startsWith('mcp:slack') || id.includes('slack') || label.includes('slack')) {
          connected.add('slack')
        } else if (dest === 'mcp:github' || id.includes('github') || label.includes('github')) {
          connected.add('github')
        } else if (dest === 'mcp:google' || dest === 'mcp:gmail' || id.includes('gmail') || label.includes('gmail') || label.includes('google')) {
          connected.add('gmail')
        }
      }
    }
  }
  const active = triggers.filter(t => t.enabled && !t.completed_at)
  const ongoing = active.filter(t => !t.github_pr && (!t.reply_wait || Boolean(t.reply_wait.ongoing)))
  const autopilotRow = panel?.sections.find(s => s.id === 'activity')?.rows.find(r => r.group === 'project-tasks')
  const autopilotExists = Boolean(autopilotRow)
  const autopilotOn = Boolean(autopilotRow && (autopilotRow.tasks_mode || 'auto') !== 'off')
  return {
    panelLoaded: Boolean(panel),
    connectedSources: (['slack', 'github', 'gmail'] as ConnectedWatchSourceKind[]).filter(k => connected.has(k)),
    totalWatcherCount: triggers.length,
    activeWatcherCount: active.length,
    ongoingWatcherCount: ongoing.length,
    autopilotExists,
    autopilotOn,
  }
}

export type WatchableLinkKind = 'slack' | 'github_pr' | 'github_issue' | 'google_doc' | 'linear' | 'notion'

export interface ReplyLinkWatchOffer {
  kind: WatchableLinkKind
  key: string
  url: string
  badge: string
  title: string
  native: boolean
  // Structured fields for native 1-click Watchers
  slackChannelId?: string
  slackThreadTs?: string
  slackIsDirect?: boolean
  githubRepo?: string
  githubNumber?: number
  // Action labels
  primaryLabel: string
  secondaryLabel?: string
}

const GENERIC_HTTPS_URL_RE = /https:\/\/[^\s<>)\]"']+/gi

/**
 * Parse one Slack, GitHub PR/Issue, Google Doc/Sheet/Slides, Linear ticket, or Notion page URL (#6993).
 * Pure client-side parse — zero network calls.
 */
export function parseWatchableLinkUrl(rawInput: string): ReplyLinkWatchOffer | null {
  const raw = rawInput.trim().replace(/[.,!?;:]+$/, '')
  if (!raw.startsWith('https://')) return null

  const slack = parseSlackArchiveUrl(raw)
  if (slack) {
    const isThread = Boolean(slack.threadTs)
    const title = slack.isDirect ? 'Slack DM' : isThread ? 'Slack thread' : 'Slack channel'
    return {
      kind: 'slack',
      key: `link:slack:${slack.channelId}:${slack.threadTs || 'all'}`,
      url: slack.url,
      badge: 'Slack',
      title,
      native: true,
      slackChannelId: slack.channelId,
      slackThreadTs: slack.threadTs,
      slackIsDirect: slack.isDirect,
      primaryLabel: isThread ? 'Watch (3h)' : 'Keep watching',
      secondaryLabel: isThread ? 'Keep watching' : 'Watch (3h)',
    }
  }

  let u: URL
  try {
    u = new URL(raw)
  } catch {
    return null
  }
  const host = u.hostname.toLowerCase()
  const parts = u.pathname.replace(/^\/+|\/+$/g, '').split('/').filter(Boolean)

  // GitHub PR or Issue
  if (host === 'github.com' && parts.length >= 4 && (parts[2] === 'pull' || parts[2] === 'issues') && /^[0-9]+$/.test(parts[3])) {
    const repo = `${parts[0]}/${parts[1]}`
    const num = Number(parts[3])
    const isPR = parts[2] === 'pull'
    const canonical = `https://github.com/${repo}/${isPR ? 'pull' : 'issues'}/${num}`
    return {
      kind: isPR ? 'github_pr' : 'github_issue',
      key: `link:github:${repo}#${num}`,
      url: canonical,
      badge: isPR ? 'GitHub PR' : 'GitHub Issue',
      title: `${repo}#${num}`,
      native: isPR,
      githubRepo: repo,
      githubNumber: num,
      primaryLabel: isPR ? 'Watch & fix' : 'Watch replies',
      secondaryLabel: isPR ? 'Checks only' : undefined,
    }
  }

  // Google Docs / Sheets / Slides
  if (
    host === 'docs.google.com' &&
    (parts[0] === 'document' || parts[0] === 'spreadsheets' || parts[0] === 'presentation') &&
    parts[1] === 'd' &&
    parts[2] &&
    /^[A-Za-z0-9_-]{10,}$/.test(parts[2])
  ) {
    const docType = parts[0] === 'spreadsheets' ? 'Google Sheet' : parts[0] === 'presentation' ? 'Google Slides' : 'Google Doc'
    return {
      kind: 'google_doc',
      key: `link:gdoc:${parts[2]}`,
      url: raw,
      badge: docType,
      title: docType,
      native: false,
      primaryLabel: 'Watch comments & edits',
      secondaryLabel: 'Comments only',
    }
  }

  // Linear ticket
  if (host === 'linear.app' && parts.length >= 3 && parts[1] === 'issue' && /^[A-Za-z]+-[0-9]+$/.test(parts[2])) {
    const ticket = parts[2].toUpperCase()
    return {
      kind: 'linear',
      key: `link:linear:${ticket}`,
      url: raw,
      badge: 'Linear',
      title: `Linear ${ticket}`,
      native: false,
      primaryLabel: 'Watch status & comments',
      secondaryLabel: 'Comments only',
    }
  }

  // Notion page / database item
  if ((host === 'notion.so' || host === 'www.notion.so' || host.endsWith('.notion.site')) && parts.length >= 1) {
    const slug = parts[parts.length - 1]
    const hex = slug.match(/[0-9a-f]{32}$/i)
    if (hex) {
      const readable = slug.replace(/-?[0-9a-f]{32}$/i, '').replace(/-/g, ' ').trim()
      const name = readable ? `"${readable.slice(0, 60)}"` : 'Notion page'
      return {
        kind: 'notion',
        key: `link:notion:${hex[0].toLowerCase()}`,
        url: raw,
        badge: 'Notion',
        title: name,
        native: false,
        primaryLabel: 'Watch comments & edits',
        secondaryLabel: 'Edits only',
      }
    }
  }

  return null
}

/** Extract unique watchable links from a text block in order of appearance. */
export function extractWatchableLinks(text: string): ReplyLinkWatchOffer[] {
  if (!text || !text.includes('https://')) return []
  GENERIC_HTTPS_URL_RE.lastIndex = 0
  const seen = new Set<string>()
  const out: ReplyLinkWatchOffer[] = []
  let match: RegExpExecArray | null
  while ((match = GENERIC_HTTPS_URL_RE.exec(text)) !== null) {
    const parsed = parseWatchableLinkUrl(match[0])
    if (parsed && !seen.has(parsed.key)) {
      seen.add(parsed.key)
      out.push(parsed)
    }
  }
  return out
}

function extractMessageEventText(event: PollingEvent): string {
  const outer = event.data as Record<string, unknown> | undefined
  const payload = outer?.data && typeof outer.data === 'object' ? (outer.data as Record<string, unknown>) : outer || {}
  const metadata = payload.metadata as Record<string, unknown> | undefined
  if (typeof metadata?.display_content === 'string') return metadata.display_content
  return ['content', 'final_result', 'result', 'message', 'text']
    .map(key => (typeof payload[key] === 'string' ? payload[key] : ''))
    .filter(Boolean)
    .join('\n')
}

function isWatcherSetupOrDeliveryText(text: string): boolean {
  const trimmed = text.trim()
  if (!trimmed) return false
  return (
    trimmed.startsWith('Set up a ') ||
    trimmed.startsWith('Help me set up ') ||
    trimmed.includes('manage_condition_triggers') ||
    trimmed.includes('[Condition event ')
  )
}

function isLinkAlreadyWatched(offer: ReplyLinkWatchOffer, triggers: ConditionTrigger[]): boolean {
  for (const t of triggers) {
    if (!t.enabled || t.completed_at) continue
    if (offer.kind === 'slack' && t.reply_wait?.source === 'slack' && offer.slackChannelId) {
      if (t.reply_wait.target_id === offer.slackChannelId && (!t.reply_wait.thread_id || t.reply_wait.thread_id === offer.slackThreadTs)) {
        return true
      }
    }
    if (offer.kind === 'github_pr' && t.github_pr && offer.githubRepo && offer.githubNumber) {
      if (t.github_pr.repository.toLowerCase() === offer.githubRepo.toLowerCase() && t.github_pr.number === offer.githubNumber) {
        return true
      }
    }
    if (offer.kind === 'github_issue' && t.reply_wait?.source === 'github_issue' && offer.githubRepo && offer.githubNumber) {
      if (
        t.reply_wait.target_id.toLowerCase() === offer.githubRepo.toLowerCase() &&
        String(t.reply_wait.thread_id || '') === String(offer.githubNumber)
      ) {
        return true
      }
    }
    // Check name/message/target URL match for scripted MCP/Google Watchers
    const hay = `${t.name || ''} ${t.target?.message || ''}`.toLowerCase()
    if (offer.kind === 'linear' && hay.includes(offer.title.toLowerCase())) return true
    if (offer.kind === 'google_doc' && hay.includes(offer.key.replace(/^link:gdoc:/, '').toLowerCase())) return true
    if (offer.kind === 'notion' && hay.includes(offer.key.replace(/^link:notion:/, '').toLowerCase())) return true
  }
  return false
}

/**
 * Find watchable URLs (Slack, GitHub PR/Issue, Google Docs/Sheets, Linear, Notion) mentioned
 * in each turn's user message or assistant reply so ChatArea can show one quiet inline Watch
 * chip right below that reply (#6993).
 *
 * Anti-noise rules:
 * - Skips watcher-setup prompts and incoming watcher deliveries (no recursive nudges).
 * - Skips links already covered by an active project Watcher.
 * - Caps at 1 offer per reply turn.
 */
export function linkWatchOffersByReply(
  events: PollingEvent[],
  replyIds: ReadonlySet<string>,
  projectTriggers: ConditionTrigger[],
  sessionId: string,
): Map<string, ReplyLinkWatchOffer[]> {
  const result = new Map<string, ReplyLinkWatchOffer[]>()
  if (!events.length || !replyIds.size) return result
  const normalized = normalizeTranscriptChunkEvents(events)
  let pending = new Map<string, ReplyLinkWatchOffer>()
  let skipTurn = false

  const collect = (text: string) => {
    for (const offer of extractWatchableLinks(text)) {
      if (!isLinkAlreadyWatched(offer, projectTriggers)) {
        pending.set(offer.key, offer)
      }
    }
  }

  for (const event of normalized) {
    if (sessionId && event.session_id && event.session_id !== sessionId) continue
    if (event.type === 'user_message') {
      pending = new Map()
      const text = extractMessageEventText(event)
      skipTurn = isWatcherSetupOrDeliveryText(text)
      if (!skipTurn) collect(text)
      continue
    }
    if (skipTurn) continue
    if (event.id && replyIds.has(event.id)) {
      collect(extractMessageEventText(event))
      if (pending.size > 0) {
        result.set(event.id, [...pending.values()].slice(0, 1))
        pending = new Map()
      }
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
