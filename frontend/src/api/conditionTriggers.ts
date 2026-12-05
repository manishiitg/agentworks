import axios from 'axios'
import { getApiBaseUrl, getAuthToken } from '../services/api'
import { captureChatIdentity, onChatIdentityInvalidate } from '../utils/chatIdentity'

export type ReplyWaitSource = 'slack' | 'gmail' | 'google_drive' | 'google_calendar' | 'github_issue'
export type ReplyWaitConfig = {
  source: ReplyWaitSource
  chat_key?: string
  session_id?: string
  connection_id?: string
  target_id: string
  thread_id?: string
  sent_id?: string
  link?: string
  label?: string
  expires_at: number
  auto_reply?: boolean
}

export interface ConditionTrigger {
  github_pr?: { chat_key?: string; session_id?: string; repository: string; number: number; mode: 'checks' | 'deployment' | 'autofix' | 'ready'; worktree?: string; branch?: string; login?: string }
  /** Waiting for replies to a Slack message this chat sent as its owner (#5550). Times are Slack ts strings; expires_at is Unix seconds. */
  slack_thread?: SlackThreadWait
  /** Shared multi-app reply wait (#5723): Gmail, Google Docs/Sheets/Slides/Drive, Calendar, GitHub issues. */
  reply_wait?: ReplyWaitConfig
  id: string
  name: string
  enabled: boolean
  created_at?: string
  check_mode?: 'schedule' | 'event' | 'both' | 'inbox'
  email_source?: 'crew_inbox' | 'personal_gmail'
  event_auth_mode?: 'bearer' | 'github'
  event_secret_name?: string
  event_path?: string
  once?: boolean
  completed_at?: string
  once_status?: string
  cron_expression: string
  timezone: string
  script: string
  sha256: string
  revision: string
  secrets?: string[]
  target: { kind: 'agent' | 'function' | 'route' | 'trigger' | 'feed'; app?: string; link?: string; name?: string; function?: string; chat_id?: string; message?: string; trigger_id?: string; route_selections?: Record<string, string>; group_names?: string[] }
  last_status?: string
  last_error?: string
  last_run_at?: string
  /** The server's "Made by <name>, <date> · changed by <name>, <date>". */
  changed_by?: string
  /** Who made it, for the reader ("You" or a name); left out when every Watcher in the list is the reader's. */
  made_by?: string
  /** Slack reply waits: how many replies reached the chat so far. */
  slack_replies?: number
  /** Multi-app reply waits: how many replies/comments/RSVPs reached the chat so far. */
  reply_wait_replies?: number
  /** A personal-Gmail Watcher on someone else's mailbox: whose it is (absent when it is the reader's own). */
  gmail_of?: string
}
export type SlackThreadWait = { chat_key?: string; session_id?: string; server: string; tool?: string; channel_id: string; thread_ts: string; sent_ts: string; link?: string; label?: string; expires_at: number; auto_reply?: boolean }
export type WatcherCaller = { owner_id: string; id: string; name: string; target: ConditionTrigger['target']; enabled: boolean; last_status?: string; last_run_at?: string; last_dispatch_at?: string }
export interface ConditionHistory {
  pending: number
  events: { event: { id: string; payload: Record<string, unknown> }; status: string; receipt?: string; error?: string; seen_at: string }[]
  checks: { id: string; status: string; started_at: string; final_response?: string; error?: string }[]
}
function config() {
  const token = getAuthToken()
  return { baseURL: getApiBaseUrl(), headers: token ? { Authorization: `Bearer ${token}` } : {} }
}
type ConditionTriggerListResponse = { triggers: ConditionTrigger[]; callers?: WatcherCaller[]; chats?: { id: string; name: string }[] }
const TRIGGER_LIST_TTL_MS = 15_000
const triggerListCache = new Map<string, { promise: Promise<ConditionTriggerListResponse>; expiresAt: number }>()
onChatIdentityInvalidate(() => { triggerListCache.clear() })

export function invalidateConditionTriggersCache(projectId?: string) {
  if (!projectId) {
    triggerListCache.clear()
    return
  }
  const needle = `\x00${projectId}\x00`
  for (const key of Array.from(triggerListCache.keys())) {
    if (key.includes(needle)) triggerListCache.delete(key)
  }
}

export const conditionTriggersApi = {
  list: (projectId: string, profileId = 'work', includeCompleted = false): Promise<ConditionTriggerListResponse> => {
    const key = `${captureChatIdentity()}\x00${projectId}\x00${profileId}\x00${includeCompleted ? '1' : '0'}`
    const now = Date.now()
    const cached = triggerListCache.get(key)
    if (cached && (cached.expiresAt === 0 || cached.expiresAt > now)) return cached.promise
    const promise = axios.get<ConditionTriggerListResponse>('/api/condition-triggers', { ...config(), params: { project_id: projectId, profile_id: profileId, ...(includeCompleted ? { include_completed: true } : {}) } })
      .then(r => {
        const current = triggerListCache.get(key)
        if (current?.promise === promise) current.expiresAt = Date.now() + TRIGGER_LIST_TTL_MS
        return r.data
      })
      .catch(err => {
        const current = triggerListCache.get(key)
        if (current?.promise === promise) triggerListCache.delete(key)
        throw err
      })
    triggerListCache.set(key, { promise, expiresAt: 0 })
    return promise
  },
  manage: (projectId: string, action: string, id: string, trigger?: Record<string, unknown>, expectedRevision?: string, profileId = 'work') => axios.post('/api/condition-triggers', { project_id: projectId, profile_id: profileId, action, id, ...(trigger ? { trigger } : {}), ...(expectedRevision ? { expected_revision: expectedRevision } : {}) }, config()).then(r => { invalidateConditionTriggersCache(projectId); return r.data }),
  /** Start a PR watch from a chat's PR line; the server binds it to that chat (X-Session-ID) and the saved GitHub account. */
  watchPR: (projectId: string, sessionId: string, pr: { repository: string; number: number; worktree?: string }, mode: 'ready' | 'autofix' = 'ready') => {
    const base = config()
    return axios.post('/api/condition-triggers', { project_id: projectId, profile_id: 'work', action: 'create', request_id: `pr-${mode}-${pr.repository}-${pr.number}-${Date.now()}`, trigger: { name: `${mode === 'ready' ? 'Watch & fix until ready' : 'Watch & fix'} PR #${pr.number}`, github_pr: { repository: pr.repository, number: pr.number, mode, ...(pr.worktree ? { worktree: pr.worktree } : {}) }, target: { kind: 'agent' } } }, { ...base, headers: { ...base.headers, 'X-Session-ID': sessionId } }).then(r => { invalidateConditionTriggersCache(projectId); return r.data })
  },
  /** Wait for replies to a Slack message again, as a new wait bound to this chat (X-Session-ID). */
  waitSlackReplies: (projectId: string, sessionId: string, thread: SlackThreadWait) => {
    const base = config()
    const { server, tool, channel_id, thread_ts, sent_ts, link, label } = thread
    return axios.post('/api/condition-triggers', { project_id: projectId, profile_id: 'work', action: 'create', request_id: `slack-wait-again:${channel_id}:${sent_ts}:${Date.now()}`, trigger: { name: `Slack replies: ${label || 'a Slack message'}`, slack_thread: { server, tool, channel_id, thread_ts, sent_ts, link, label }, target: { kind: 'agent' } } }, { ...base, headers: { ...base.headers, 'X-Session-ID': sessionId } }).then(r => { invalidateConditionTriggersCache(projectId); return r.data })
  },
  /** Wait for replies on a Gmail/Google/GitHub item again, bound to this chat (X-Session-ID). */
  waitReplies: (projectId: string, sessionId: string, wait: ReplyWaitConfig) => {
    const base = config()
    const { source, connection_id, target_id, thread_id, sent_id, link, label } = wait
    return axios.post('/api/condition-triggers', { project_id: projectId, profile_id: 'work', action: 'create', request_id: `reply-wait-again:${source}:${target_id}:${Date.now()}`, trigger: { name: `${label || 'Reply wait'}`, reply_wait: { source, connection_id, target_id, thread_id, sent_id, link, label }, target: { kind: 'agent' } } }, { ...base, headers: { ...base.headers, 'X-Session-ID': sessionId } }).then(r => { invalidateConditionTriggersCache(projectId); return r.data })
  },
  history: (projectId: string, id: string, profileId = 'work') => axios.get<ConditionHistory>(`/api/condition-triggers/${encodeURIComponent(id)}/history`, { ...config(), params: { project_id: projectId, profile_id: profileId } }).then(r => r.data),
}
