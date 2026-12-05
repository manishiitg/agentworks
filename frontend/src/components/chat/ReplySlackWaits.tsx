import { CalendarCheck, Check, FileText, GitPullRequest, Hourglass, Mail, MessageSquare } from 'lucide-react'
import { useCallback, useEffect, useState } from 'react'
import axios from 'axios'
import { conditionTriggersApi, type ConditionTrigger } from '../../api/conditionTriggers'
import { useChatStore } from '../../stores/useChatStore'
import {
  activeWatchSourceLabel,
  activeWatchSourceOf,
  isReplyWaitTrigger,
  replyWaitDeliveredCount,
  replyWaitSessionId,
  replyWaitWhere,
  slackWaitRemaining,
  slackWaitStatus,
  type ActiveWatchSource,
} from '../../utils/slackWaits'

const WAIT_LIMIT_SECONDS = 3 * 60 * 60

function useChatProject(sessionId: string) {
  const tab = useChatStore(state => Object.values(state.chatTabs).find(item => item.sessionId === sessionId))
  const projectId = tab?.metadata?.agentProfileId === 'work' ? tab.metadata.agentProfileProjectId : undefined
  return projectId || ''
}

function sourceIcon(source: ActiveWatchSource) {
  switch (source) {
    case 'gmail': return <Mail className="h-3.5 w-3.5 text-red-500/90 dark:text-red-400" aria-hidden="true" />
    case 'google_drive': return <FileText className="h-3.5 w-3.5 text-blue-500/90 dark:text-blue-400" aria-hidden="true" />
    case 'google_calendar': return <CalendarCheck className="h-3.5 w-3.5 text-emerald-600 dark:text-emerald-400" aria-hidden="true" />
    case 'github': return <GitPullRequest className="h-3.5 w-3.5 text-foreground/80" aria-hidden="true" />
    default: return <MessageSquare className="h-3.5 w-3.5" aria-hidden="true" />
  }
}

function errorRecoveryHint(source: ActiveWatchSource): string {
  if (source === 'slack') return 'Reconnect Slack as you in Vault; waiting picks up where it stopped.'
  if (source === 'gmail' || source === 'google_drive' || source === 'google_calendar') {
    return 'Reconnect Google in Integrations → Google apps; waiting picks up where it stopped.'
  }
  return 'Reconnect GitHub in Integrations; waiting picks up where it stopped.'
}

function waitingNoun(source: ActiveWatchSource): string {
  if (source === 'google_drive') return 'Waiting for comments'
  if (source === 'google_calendar') return 'Waiting for RSVPs'
  return 'Waiting for replies'
}

/** Reply waits this chat started (Slack, Gmail, Google Docs/Calendar, GitHub issues), refreshed every minute while visible. */
export function useSessionSlackWaits(sessionId: string) {
  const projectId = useChatProject(sessionId)
  const [waits, setWaits] = useState<ConditionTrigger[]>([])
  const load = useCallback(async () => {
    if (!projectId || !sessionId) return []
    const result = await conditionTriggersApi.list(projectId, 'work', true)
    return result.triggers.filter(item => isReplyWaitTrigger(item) && replyWaitSessionId(item) === sessionId)
  }, [projectId, sessionId])
  const refresh = useCallback(() => { void load().then(setWaits).catch(() => undefined) }, [load])
  useEffect(() => {
    setWaits([])
    if (!projectId || !sessionId) return
    let live = true
    const tick = () => { void load().then(items => { if (live) setWaits(items) }).catch(() => undefined) }
    tick()
    const timer = window.setInterval(() => { if (document.visibilityState !== 'hidden') tick() }, 60_000)
    window.addEventListener('focus', tick)
    return () => { live = false; window.clearInterval(timer); window.removeEventListener('focus', tick) }
  }, [load, projectId, sessionId])
  return { waits, refresh }
}

// Under the reply that sent a message/email/comment: where it went, whether the chat is waiting,
// auto-reply toggle (Slack/Gmail), and Stop or Wait again.
export function ReplySlackWaits({ waits, sessionId, onChange }: { waits: ConditionTrigger[]; sessionId: string; onChange?: () => void }) {
  const projectId = useChatProject(sessionId)
  const [busy, setBusy] = useState('')
  const [error, setError] = useState('')
  if (!projectId || !waits.length) return null
  const showError = (e: unknown) => setError(axios.isAxiosError(e) && typeof e.response?.data === 'string' ? e.response.data : e instanceof Error ? e.message : 'Could not update this wait. Try again.')
  const run = async (id: string, action: () => Promise<unknown>) => {
    setBusy(id); setError('')
    try { await action(); onChange?.() } catch (e) { showError(e) } finally { setBusy('') }
  }
  const stop = (wait: ConditionTrigger) => run(wait.id, () => conditionTriggersApi.manage(projectId, 'update', wait.id, { enabled: false }, wait.revision, 'work'))
  const again = (wait: ConditionTrigger) => run(wait.id, () => {
    if (wait.slack_thread) {
      const thread = wait.slack_thread
      if (wait.completed_at) return conditionTriggersApi.waitSlackReplies(projectId, sessionId, thread)
      return conditionTriggersApi.manage(projectId, 'update', wait.id, { enabled: true, slack_thread: { ...thread, expires_at: Math.floor(Date.now() / 1000) + WAIT_LIMIT_SECONDS } }, wait.revision, 'work')
    }
    const rw = wait.reply_wait!
    if (wait.completed_at) return conditionTriggersApi.waitReplies(projectId, sessionId, rw)
    return conditionTriggersApi.manage(projectId, 'update', wait.id, { enabled: true, reply_wait: { ...rw, expires_at: Math.floor(Date.now() / 1000) + WAIT_LIMIT_SECONDS } }, wait.revision, 'work')
  })
  const setAutoReply = (wait: ConditionTrigger, on: boolean) => run(wait.id, () => {
    if (wait.slack_thread) {
      return conditionTriggersApi.manage(projectId, 'update', wait.id, { slack_thread: { ...wait.slack_thread, auto_reply: on } }, wait.revision, 'work')
    }
    return conditionTriggersApi.manage(projectId, 'update', wait.id, { reply_wait: { ...wait.reply_wait!, auto_reply: on } }, wait.revision, 'work')
  })
  const btn = 'shrink-0 whitespace-nowrap rounded px-1.5 text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'
  return <div className="mt-1 flex flex-col gap-1 text-xs" aria-label="Reply waits from this turn">
    {waits.map(wait => {
      const source = activeWatchSourceOf(wait) ?? 'slack'
      const sourceLabel = activeWatchSourceLabel(source)
      const link = wait.slack_thread?.link ?? wait.reply_wait?.link
      const expiresAt = wait.slack_thread?.expires_at ?? wait.reply_wait?.expires_at ?? 0
      const autoReply = Boolean(wait.slack_thread?.auto_reply ?? wait.reply_wait?.auto_reply)
      const supportsAutoReply = source === 'slack' || source === 'gmail'
      const status = slackWaitStatus(wait)
      const replies = replyWaitDeliveredCount(wait)
      const where = replyWaitWhere(wait)
      return <div key={wait.id} data-testid="slack-wait-row" data-watch-source={source} className="flex flex-wrap items-center gap-x-3 gap-y-1 text-muted-foreground">
        {link
          ? <a className="inline-flex items-center gap-1 underline hover:text-foreground" href={link} target="_blank" rel="noreferrer" title={`Open in ${sourceLabel}`}>{sourceIcon(source)}{where}</a>
          : <span className="inline-flex items-center gap-1">{sourceIcon(source)}{where}</span>}
        {status === 'waiting' && <span className="inline-flex shrink-0 flex-wrap items-center gap-2 whitespace-nowrap">
          <span data-testid="slack-wait-status" className="inline-flex shrink-0 items-center gap-1.5 whitespace-nowrap rounded-full bg-primary/10 px-2 py-0.5 text-primary"><span className="h-1.5 w-1.5 animate-pulse rounded-full bg-current" aria-hidden="true" />{replies > 0 ? `${waitingNoun(source)} · ${replies} so far` : `${waitingNoun(source)} · up to ${slackWaitRemaining(expiresAt)}`}</span>
          {supportsAutoReply && <label className="inline-flex shrink-0 cursor-pointer items-center gap-1.5 whitespace-nowrap hover:text-foreground" title={`When on, the agent answers replies on ${sourceLabel} as you, without asking first`}>
            <input type="checkbox" data-testid="slack-wait-auto-reply" className="h-3 w-3 accent-primary" checked={autoReply} disabled={busy === wait.id} onChange={event => void setAutoReply(wait, event.target.checked)} />
            {`Reply on ${sourceLabel} by itself`}
          </label>}
          <button type="button" disabled={busy === wait.id} className={btn} onClick={() => void stop(wait)}>Stop</button>
        </span>}
        {status === 'error' && <span className="inline-flex shrink-0 flex-wrap items-center gap-1.5 whitespace-nowrap">
          <span data-testid="slack-wait-status" className="rounded-full bg-destructive/10 px-2 py-0.5 text-destructive" title={wait.last_error}>{`Paused · can't read ${sourceLabel}`}</span>
          <span>{errorRecoveryHint(source)}</span>
          <button type="button" disabled={busy === wait.id} className={btn} onClick={() => void stop(wait)}>Stop</button>
        </span>}
        {status !== 'waiting' && status !== 'error' && <span className="inline-flex shrink-0 items-center gap-1 whitespace-nowrap">
          <span data-testid="slack-wait-status" className="inline-flex items-center gap-1">{status === 'done' ? <><Check className="h-3.5 w-3.5" aria-hidden="true" />Done · {replies} {replies === 1 ? 'reply' : 'replies'}</> : status === 'expired' ? 'Stopped · no replies in time' : 'Stopped waiting'}</span>
          <button type="button" disabled={busy === wait.id} className={`${btn} inline-flex items-center gap-1`} onClick={() => void again(wait)}><Hourglass className="h-3 w-3" aria-hidden="true" />Wait again</button>
        </span>}
        {error && busy === '' && <span role="alert" className="text-destructive">{error}</span>}
      </div>
    })}
  </div>
}
