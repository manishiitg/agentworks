import axios from 'axios'
import { getApiBaseUrl, getAuthToken } from '../services/api'
import { captureChatIdentity, onChatIdentityInvalidate } from '../utils/chatIdentity'
import { isProjectRefusal } from '../hooks/useProjectRefusalStop'
import { liveFeed } from '../services/liveFeed'
import type {
  ConditionCheckMode,
  ConditionEmailSource,
  ConditionEvent,
  ConditionEventAuthMode,
  ConditionGitHubPR,
  ConditionGitHubPRMode,
  ConditionHistory,
  ConditionHistoryCheck,
  ConditionHistoryEvent,
  ConditionTarget,
  ConditionTargetKind,
  ConditionTrigger,
  ConditionTriggerChat,
  ConditionTriggerCheckResponse,
  ConditionTriggerDeleteResponse,
  ConditionTriggerListResponse,
  HeldReplyDraft,
  HeldReplyDraftListResponse,
  HeldReplyDraftStatus,
  ReplyWaitConfig,
  ReplyWaitMode,
  ReplyWaitSource,
  WatcherCaller,
} from '../generated/condition-triggers'

export type {
  ConditionCheckMode,
  ConditionEmailSource,
  ConditionEvent,
  ConditionEventAuthMode,
  ConditionGitHubPR,
  ConditionGitHubPRMode,
  ConditionHistory,
  ConditionHistoryCheck,
  ConditionHistoryEvent,
  ConditionTarget,
  ConditionTargetKind,
  ConditionTrigger,
  ConditionTriggerChat,
  ConditionTriggerCheckResponse,
  ConditionTriggerDeleteResponse,
  ConditionTriggerListResponse,
  HeldReplyDraft,
  HeldReplyDraftListResponse,
  HeldReplyDraftStatus,
  ReplyWaitConfig,
  ReplyWaitMode,
  ReplyWaitSource,
  WatcherCaller,
}

export const CONDITION_TRIGGERS_CHANGED_EVENT = 'agentworks:condition-triggers-changed'

function config() {
  const token = getAuthToken()
  return { baseURL: getApiBaseUrl(), headers: token ? { Authorization: `Bearer ${token}` } : {} }
}
const TRIGGER_LIST_TTL_MS = 15_000
const triggerListCache = new Map<string, { promise: Promise<ConditionTriggerListResponse>; expiresAt: number }>()

/**
 * Projects whose Watcher list the server refused (403 project_unavailable): the person can no longer open them. Every
 * caller (left menu, PR watch controls, Autopilot, the Watchers view) gets the same refusal from here without asking
 * the server again, until that project's access changes (a crew_panel notice or team-updated for it), the signed-in
 * person changes, or the list is invalidated. Team health 18 Dec: one teammate's app asked 2,479 times in two hours,
 * up to 3 a second, because a failed read was dropped from the shared cache and each caller asked again.
 */
const refusedLists = new Map<string, { error: unknown; stopFeed: () => void }>()
const refusalKey = (identity: number, projectId: string, profileId: string) => `${identity}\x00${projectId}\x00${profileId}`

function clearRefusals(projectId?: string, reason = 'invalidated') {
  for (const [key, refusal] of Array.from(refusedLists.entries())) {
    if (projectId && !key.includes(`\x00${projectId}\x00`)) continue
    refusal.stopFeed()
    refusedLists.delete(key)
    console.info('[PROJECT_POLL] event=resumed', { project: key.split('\x00')[1], poller: 'condition_triggers', reason })
  }
}

function noteListRefusal(key: string, projectId: string, error: unknown) {
  if (refusedLists.has(key)) return
  const feed = liveFeed.forProject?.(projectId) ?? liveFeed
  const stopFeed = feed.subscribe(['crew_panel'], null, () => clearRefusals(projectId, 'crew_panel'), projectId)
  refusedLists.set(key, { error, stopFeed })
  console.info('[PROJECT_POLL] event=stopped_on_refusal', { project: projectId, poller: 'condition_triggers', status: 403 })
}

onChatIdentityInvalidate(() => { triggerListCache.clear(); clearRefusals(undefined, 'identity_changed') })
if (typeof window !== 'undefined') {
  window.addEventListener('agentworks:team-updated', (event: Event) => {
    clearRefusals((event as CustomEvent<{ project?: string } | undefined>).detail?.project, 'team_updated')
  })
}

export function invalidateConditionTriggersCache(projectId?: string) {
  clearRefusals(projectId)
  if (!projectId) {
    triggerListCache.clear()
  } else {
    const needle = `\x00${projectId}\x00`
    for (const key of Array.from(triggerListCache.keys())) {
      if (key.includes(needle)) triggerListCache.delete(key)
    }
  }
  if (typeof window !== 'undefined') {
    window.dispatchEvent(new CustomEvent(CONDITION_TRIGGERS_CHANGED_EVENT, { detail: { projectId } }))
  }
}

export const conditionTriggersApi = {
  list: (projectId: string, profileId = 'work', includeCompleted = false): Promise<ConditionTriggerListResponse> => {
    const identity = captureChatIdentity()
    const refused = refusedLists.get(refusalKey(identity, projectId, profileId))
    if (refused) return Promise.reject(refused.error)
    const key = `${identity}\x00${projectId}\x00${profileId}\x00${includeCompleted ? '1' : '0'}`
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
        if (isProjectRefusal(err)) noteListRefusal(refusalKey(identity, projectId, profileId), projectId, err)
        throw err
      })
    triggerListCache.set(key, { promise, expiresAt: 0 })
    return promise
  },
  manage: (projectId: string, action: string, id: string, trigger?: Record<string, unknown>, expectedRevision?: string, profileId = 'work') => axios.post('/api/condition-triggers', { project_id: projectId, profile_id: profileId, action, id, ...(trigger ? { trigger } : {}), ...(expectedRevision ? { expected_revision: expectedRevision } : {}) }, config()).then(r => { invalidateConditionTriggersCache(projectId); return r.data }),
  /** Start a PR watch from a chat's PR line; the server binds it to that chat (X-Session-ID) and the saved GitHub account. */
  watchPR: (projectId: string, sessionId: string, pr: { repository: string; number: number; worktree?: string }, mode: ConditionGitHubPRMode = 'ready') => {
    const base = config()
    const prefix = mode === 'checks' ? 'Watch checks' : mode === 'ready' ? 'Watch & fix until ready' : 'Watch & fix'
    return axios.post('/api/condition-triggers', { project_id: projectId, profile_id: 'work', action: 'create', request_id: `pr-${mode}-${pr.repository}-${pr.number}-${Date.now()}`, trigger: { name: `${prefix} PR #${pr.number}`, github_pr: { repository: pr.repository, number: pr.number, mode, ...(pr.worktree ? { worktree: pr.worktree } : {}) }, target: { kind: 'agent' } } }, { ...base, headers: { ...base.headers, 'X-Session-ID': sessionId } }).then(r => { invalidateConditionTriggersCache(projectId); return r.data })
  },
  /** Wait for replies on a Slack thread or GitHub issue again, bound to this chat (X-Session-ID). */
  waitReplies: (projectId: string, sessionId: string, wait: ReplyWaitConfig) => {
    const base = config()
    const { source, connection_id, target_id, thread_id, sent_id, link, label, preview, ongoing } = wait
    const name = source === 'slack' ? `Slack replies: ${label || 'a Slack message'}` : `${label || 'Reply wait'}`
    return axios.post('/api/condition-triggers', { project_id: projectId, profile_id: 'work', action: 'create', request_id: `reply-wait-again:${source}:${target_id}:${sent_id || thread_id || ''}:${Date.now()}`, trigger: { name, reply_wait: { source, connection_id, target_id, ...(thread_id ? { thread_id } : {}), ...(sent_id ? { sent_id } : {}), link, label, ...(preview ? { preview } : {}), ...(ongoing ? { ongoing: true } : {}) }, target: { kind: 'agent' } } }, { ...base, headers: { ...base.headers, 'X-Session-ID': sessionId } }).then(r => { invalidateConditionTriggersCache(projectId); return r.data })
  },
  /** Assign an agent chat to watch a Slack DM, group DM, channel, or thread (#5963). */
  watchSlack: (
    projectId: string,
    opts: {
      sessionId?: string
      chatId?: string
      target: { channel_id: string; thread_ts?: string; label?: string; link?: string; preview?: string }
      connectionId?: string
      durationSeconds?: number
      ongoing?: boolean
      autoReply?: boolean
      replyMode?: ReplyWaitMode
      skipBots?: boolean
      skipSelf?: boolean
      mentionsOnly?: boolean
      reactionsAllowed?: boolean
      customRule?: string
    },
  ) => {
    const base = config()
    const headers = opts.sessionId ? { ...base.headers, 'X-Session-ID': opts.sessionId } : base.headers
    const replyWait: Record<string, unknown> = {
      source: 'slack',
      target_id: opts.target.channel_id,
      ...(opts.connectionId ? { connection_id: opts.connectionId } : {}),
      ...(opts.target.thread_ts ? { thread_ts: undefined, thread_id: opts.target.thread_ts } : {}),
      ...(opts.target.label ? { label: opts.target.label } : {}),
      ...(opts.target.link ? { link: opts.target.link } : {}),
      ...(opts.target.preview ? { preview: opts.target.preview } : {}),
      ...(opts.ongoing
        ? { ongoing: true }
        : opts.durationSeconds && opts.durationSeconds > 0
          ? { expires_at: Math.floor(Date.now() / 1000) + opts.durationSeconds }
          : {}),
      ...(opts.autoReply ? { auto_reply: true } : {}),
      ...(opts.replyMode ? { reply_mode: opts.replyMode } : {}),
      ...(opts.skipBots ? { skip_bots: true } : {}),
      ...(opts.skipSelf ? { skip_self: true } : {}),
      ...(opts.mentionsOnly ? { mentions_only: true } : {}),
      ...(opts.reactionsAllowed !== undefined ? { reactions_allowed: opts.reactionsAllowed } : {}),
      ...(opts.customRule ? { custom_rule: opts.customRule } : {}),
    }
    delete replyWait.thread_ts
    const target: Record<string, unknown> = { kind: 'agent' }
    if (!opts.sessionId && opts.chatId) target.chat_id = opts.chatId
    const label = opts.target.label || opts.target.channel_id
    return axios.post(
      '/api/condition-triggers',
      {
        project_id: projectId,
        profile_id: 'work',
        action: 'create',
        request_id: `slack-watch:${opts.target.channel_id}:${opts.target.thread_ts || 'all'}:${Date.now()}`,
        trigger: { name: `Watch Slack: ${label}`, reply_wait: replyWait, target },
      },
      { ...base, headers },
    ).then(r => { invalidateConditionTriggersCache(projectId); return r.data })
  },
  history: (projectId: string, id: string, profileId = 'work') => axios.get<ConditionHistory>(`/api/condition-triggers/${encodeURIComponent(id)}/history`, { ...config(), params: { project_id: projectId, profile_id: profileId } }).then(r => r.data),
  /** List outbound communication replies held by the send gate (#6961). */
  listDrafts: (projectId: string, sessionId?: string, status: HeldReplyDraftStatus | '' = 'pending'): Promise<HeldReplyDraftListResponse> =>
    axios.post<HeldReplyDraftListResponse>(
      '/api/condition-triggers',
      { project_id: projectId, profile_id: 'work', action: 'list_drafts', ...(sessionId ? { session_id: sessionId } : {}), ...(status ? { status } : {}) },
      config(),
    ).then(r => r.data),
  /** Approve and deterministically execute a held outbound reply draft once (#6961). */
  approveDraft: (projectId: string, draftId: string, text?: string): Promise<HeldReplyDraft> =>
    axios.post<HeldReplyDraft>(
      '/api/condition-triggers',
      { project_id: projectId, profile_id: 'work', action: 'approve_draft', draft_id: draftId, ...(text !== undefined ? { text } : {}) },
      config(),
    ).then(r => { invalidateConditionTriggersCache(projectId); return r.data }),
  /** Dismiss a held outbound reply draft without sending (#6961). */
  dismissDraft: (projectId: string, draftId: string): Promise<HeldReplyDraft> =>
    axios.post<HeldReplyDraft>(
      '/api/condition-triggers',
      { project_id: projectId, profile_id: 'work', action: 'dismiss_draft', draft_id: draftId },
      config(),
    ).then(r => { invalidateConditionTriggersCache(projectId); return r.data }),
}
