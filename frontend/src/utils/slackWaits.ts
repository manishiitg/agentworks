import type { ConditionTrigger } from '../api/conditionTriggers'

// Wait for Slack replies (#5550): the server starts a wait when a chat sends a Slack message as its owner.
// Each wait shows under the reply that followed the send in the same chat.

export type SlackWaitStatus = 'waiting' | 'error' | 'done' | 'expired' | 'stopped'

export function slackWaitStatus(wait: ConditionTrigger): SlackWaitStatus {
  const replies = wait.slack_replies ?? 0
  if (wait.enabled && !wait.completed_at) return wait.last_status === 'error' ? 'error' : 'waiting'
  if (replies > 0) return 'done'
  return wait.completed_at ? 'expired' : 'stopped'
}

/** "Message in #launch-plan" for a channel; "Direct message", "Group message" (#5650: not "Message in a direct message"). */
export function slackWaitWhere(label?: string): string {
  if (!label) return 'Slack message'
  if (label.startsWith('#')) return `Message in ${label}`
  const plain = label.replace(/^an? /, '')
  return plain.charAt(0).toUpperCase() + plain.slice(1)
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

/** Each wait goes under the first reply of this chat at or after the message was sent. */
export function slackWaitsByReply(replies: ReplyRow[], waits: ConditionTrigger[], sessionId: string): Map<string, ConditionTrigger[]> {
  const result = new Map<string, ConditionTrigger[]>()
  const ordered = replies
    .filter(reply => (!reply.session_id || reply.session_id === sessionId) && reply.timestamp && !Number.isNaN(Date.parse(reply.timestamp)))
    .sort((a, b) => Date.parse(a.timestamp!) - Date.parse(b.timestamp!))
  // "Wait again" after the limit starts a new wait on the same message: show only the newest one.
  const latest = new Map<string, ConditionTrigger>()
  for (const wait of waits) {
    const thread = wait.slack_thread
    if (!thread || thread.session_id !== sessionId) continue
    const key = `${thread.channel_id}:${thread.sent_ts}`
    const prior = latest.get(key)
    if (!prior || (prior.completed_at && !wait.completed_at) || (!!prior.completed_at === !!wait.completed_at && !prior.enabled && wait.enabled)) latest.set(key, wait)
  }
  for (const wait of latest.values()) {
    const thread = wait.slack_thread!
    const sentMs = Number(thread.sent_ts) * 1000
    if (!Number.isFinite(sentMs)) continue
    const reply = ordered.find(row => Date.parse(row.timestamp!) >= sentMs)
    if (!reply) continue
    result.set(reply.id, [...(result.get(reply.id) ?? []), wait])
  }
  return result
}
