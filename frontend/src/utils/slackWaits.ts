import type { ConditionTrigger, ReplyWaitSource } from '../api/conditionTriggers'

// Wait for replies (#5550, #5723): Slack threads, Gmail threads, Google Docs/Sheets/Slides/Drive comments,
// Google Calendar RSVPs, and GitHub PRs/issues. Each wait shows under the reply that sent it, and active
// watches also appear as small app icons on the chat row in the left menu.

export type SlackWaitStatus = 'waiting' | 'error' | 'done' | 'expired' | 'stopped'
export type ActiveWatchSource = 'slack' | 'gmail' | 'google_drive' | 'google_calendar' | 'github'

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
  return wait.reply_wait_replies ?? wait.slack_replies ?? 0
}

export function slackWaitStatus(wait: ConditionTrigger): SlackWaitStatus {
  const replies = replyWaitDeliveredCount(wait)
  if (wait.enabled && !wait.completed_at) return wait.last_status === 'error' ? 'error' : 'waiting'
  if (replies > 0) return 'done'
  return wait.completed_at ? 'expired' : 'stopped'
}

export function isReplyWaitTrigger(wait: ConditionTrigger): boolean {
  return Boolean(wait.slack_thread || wait.reply_wait)
}

export function replyWaitSessionId(wait: ConditionTrigger): string {
  return wait.slack_thread?.session_id || wait.reply_wait?.session_id || wait.github_pr?.session_id || ''
}

export function activeWatchSourceOf(wait: ConditionTrigger): ActiveWatchSource | null {
  if (wait.slack_thread) return 'slack'
  if (wait.github_pr) return 'github'
  if (!wait.reply_wait) return null
  const src: ReplyWaitSource = wait.reply_wait.source
  if (src === 'github_issue') return 'github'
  return src
}

export function activeWatchSourceLabel(source: ActiveWatchSource): string {
  switch (source) {
    case 'slack': return 'Slack'
    case 'gmail': return 'Gmail'
    case 'google_drive': return 'Google Docs'
    case 'google_calendar': return 'Calendar'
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
  if (wait.slack_thread) return slackWaitWhere(wait.slack_thread.label)
  if (wait.reply_wait) {
    if (wait.reply_wait.source === 'slack') return slackWaitWhere(wait.reply_wait.label)
    if (wait.reply_wait.label) return wait.reply_wait.label
    const src = activeWatchSourceOf(wait)
    return src ? `${activeWatchSourceLabel(src)} thread` : 'Reply wait'
  }
  if (wait.github_pr) return `${wait.github_pr.repository} #${wait.github_pr.number}`
  return wait.name || 'Watch'
}

/** "3 days", "1 day", "5 h", "20 min": how long the wait still lasts. */
export function slackWaitRemaining(expiresAt: number, now = Date.now()): string {
  const minutes = Math.max(0, Math.round((expiresAt * 1000 - now) / 60_000))
  if (minutes >= 36 * 60) return `${Math.round(minutes / (24 * 60))} days`
  if (minutes >= 20 * 60) return '1 day'
  if (minutes >= 60) return `${Math.round(minutes / 60)} h`
  return `${Math.max(1, minutes)} min`
}

type ReplyRow = { id: string; timestamp?: string; session_id?: string }

/** Each reply wait (Slack or Gmail/Google/GitHub) goes under the first reply of this chat at or after it was sent. */
export function slackWaitsByReply(replies: ReplyRow[], waits: ConditionTrigger[], sessionId: string): Map<string, ConditionTrigger[]> {
  const result = new Map<string, ConditionTrigger[]>()
  const ordered = replies
    .filter(reply => (!reply.session_id || reply.session_id === sessionId) && reply.timestamp && !Number.isNaN(Date.parse(reply.timestamp)))
    .sort((a, b) => Date.parse(a.timestamp!) - Date.parse(b.timestamp!))
  // "Wait again" after the limit starts a new wait on the same item: show only the newest one.
  const latest = new Map<string, ConditionTrigger>()
  for (const wait of waits) {
    if (!isReplyWaitTrigger(wait)) continue
    if (replyWaitSessionId(wait) !== sessionId) continue
    const key = wait.slack_thread
      ? `slack:${wait.slack_thread.channel_id}:${wait.slack_thread.sent_ts}`
      : `rw:${wait.reply_wait!.source}:${wait.reply_wait!.target_id}:${wait.reply_wait!.sent_id || ''}`
    const prior = latest.get(key)
    if (!prior || (prior.completed_at && !wait.completed_at) || (!!prior.completed_at === !!wait.completed_at && !prior.enabled && wait.enabled)) latest.set(key, wait)
  }
  for (const wait of latest.values()) {
    let sentMs = Number.NaN
    if (wait.slack_thread) {
      sentMs = Number(wait.slack_thread.sent_ts) * 1000
    } else if (wait.created_at) {
      // Async post-send hooks create the watch shortly after the tool finishes; allow a 10s window back.
      const parsed = Date.parse(wait.created_at)
      if (!Number.isNaN(parsed)) sentMs = parsed - 10_000
    }
    let reply = Number.isFinite(sentMs) ? ordered.find(row => Date.parse(row.timestamp!) >= sentMs) : undefined
    if (!reply && wait.reply_wait && ordered.length > 0) {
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
    lines.push(`${activeWatchSourceLabel(source)} · ${where}${err ? ' (can’t read)' : ''}`)
  }
  return {
    marks: [...bySource.values()],
    hasError,
    tooltip: lines.length ? `Watching: ${lines.join(', ')}` : '',
    total: list.length,
  }
}

/** Group active native watches (Slack, Gmail, Google Docs/Calendar, GitHub PRs/issues) by chat session ID, chat key, and chat ID. */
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
    push(keyLists, wait.slack_thread?.chat_key || wait.reply_wait?.chat_key || wait.github_pr?.chat_key, wait)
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
