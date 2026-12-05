import { CalendarCheck, Check, ChevronDown, FileText, GitPullRequest, Hourglass, Mail, MessageSquare } from 'lucide-react'
import { useCallback, useEffect, useRef, useState } from 'react'
import axios from 'axios'
import { conditionTriggersApi, type ConditionTrigger } from '../../api/conditionTriggers'
import { useChatStore } from '../../stores/useChatStore'
import { captureChatIdentity, isChatIdentityCurrent } from '../../utils/chatIdentity'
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
const WAIT_DURATION_PRESETS = [
  { id: '3h', label: '3 hours', seconds: 3 * 3600 },
  { id: '1d', label: '1 day', seconds: 24 * 3600 },
  { id: '2d', label: '2 days', seconds: 2 * 24 * 3600 },
  { id: '7d', label: '7 days', seconds: 7 * 24 * 3600 },
  { id: '14d', label: '14 days', seconds: 14 * 24 * 3600 - 60 },
] as const

function formatPresetEnd(secondsFromNow: number): string {
  const end = new Date(Date.now() + secondsFromNow * 1000)
  if (secondsFromNow < 24 * 3600) {
    return end.toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' })
  }
  return end.toLocaleDateString([], { weekday: 'short', month: 'short', day: 'numeric' })
}

function useChatProject(sessionId: string) {
  return useChatStore(state => {
    if (!sessionId) return ''
    for (const item of Object.values(state.chatTabs)) {
      if (item.sessionId === sessionId) {
        return item.metadata?.agentProfileId === 'work' ? item.metadata.agentProfileProjectId || '' : ''
      }
    }
    return ''
  })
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
  const sessionIdRef = useRef(sessionId)
  sessionIdRef.current = sessionId
  const load = useCallback(async () => {
    if (!projectId || !sessionId) return []
    const result = await conditionTriggersApi.list(projectId, 'work', true)
    return result.triggers.filter(item => isReplyWaitTrigger(item) && replyWaitSessionId(item) === sessionId)
  }, [projectId, sessionId])
  const refresh = useCallback(() => {
    const targetSession = sessionId
    const identity = captureChatIdentity()
    void load().then(items => {
      if (sessionIdRef.current === targetSession && isChatIdentityCurrent(identity)) setWaits(items)
    }).catch(() => undefined)
  }, [load, sessionId])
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

// Under the reply that sent a message/email/comment: where it went, whether the chat is waiting
// (with a clickable pill to extend the wait up to 14 days), auto-reply toggle (Slack/Gmail), and Stop or Wait again.
export function ReplySlackWaits({ waits, sessionId, onChange }: { waits: ConditionTrigger[]; sessionId: string; onChange?: () => void }) {
  const projectId = useChatProject(sessionId)
  const [busy, setBusy] = useState('')
  const [error, setError] = useState('')
  const [openMenu, setOpenMenu] = useState<{ id: string; openUp: boolean } | null>(null)
  const menuContainerRef = useRef<HTMLSpanElement | null>(null)

  useEffect(() => {
    if (!openMenu) return
    const onPointerDown = (event: Event) => {
      if (menuContainerRef.current && !menuContainerRef.current.contains(event.target as Node)) {
        setOpenMenu(null)
      }
    }
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') setOpenMenu(null)
    }
    document.addEventListener('pointerdown', onPointerDown)
    document.addEventListener('keydown', onKeyDown)
    return () => {
      document.removeEventListener('pointerdown', onPointerDown)
      document.removeEventListener('keydown', onKeyDown)
    }
  }, [openMenu])

  if (!projectId || !waits.length) return null
  const showError = (e: unknown) => setError(axios.isAxiosError(e) && typeof e.response?.data === 'string' ? e.response.data : e instanceof Error ? e.message : 'Could not update this wait. Try again.')
  const run = async (id: string, action: () => Promise<unknown>) => {
    setBusy(id); setError('')
    try { await action(); onChange?.() } catch (e) { showError(e) } finally { setBusy('') }
  }
  const stop = (wait: ConditionTrigger) => {
    setOpenMenu(null)
    return run(wait.id, () => conditionTriggersApi.manage(projectId, 'update', wait.id, { enabled: false }, wait.revision, 'work'))
  }
  const extend = (wait: ConditionTrigger, secondsFromNow: number) => {
    setOpenMenu(null)
    const expiresAt = Math.floor(Date.now() / 1000) + secondsFromNow
    return run(wait.id, () => {
      if (wait.slack_thread) {
        return conditionTriggersApi.manage(projectId, 'update', wait.id, { slack_thread: { ...wait.slack_thread, expires_at: expiresAt } }, wait.revision, 'work')
      }
      return conditionTriggersApi.manage(projectId, 'update', wait.id, { reply_wait: { ...wait.reply_wait!, expires_at: expiresAt } }, wait.revision, 'work')
    })
  }
  const toggleMenu = (waitId: string, buttonEl: HTMLButtonElement) => {
    setOpenMenu(prev => {
      if (prev?.id === waitId) return null
      const rect = buttonEl.getBoundingClientRect()
      const openUp = typeof window !== 'undefined' && window.innerHeight > 0 && (window.innerHeight - rect.bottom) < 220
      return { id: waitId, openUp }
    })
  }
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
      const isMenuOpen = openMenu?.id === wait.id
      return <div key={wait.id} data-testid="slack-wait-row" data-watch-source={source} className="flex flex-wrap items-center gap-x-3 gap-y-1 text-muted-foreground">
        {link
          ? <a className="inline-flex items-center gap-1 underline hover:text-foreground" href={link} target="_blank" rel="noreferrer" title={`Open in ${sourceLabel}`}>{sourceIcon(source)}{where}</a>
          : <span className="inline-flex items-center gap-1">{sourceIcon(source)}{where}</span>}
        {status === 'waiting' && <span className="inline-flex shrink-0 flex-wrap items-center gap-2 whitespace-nowrap">
          <span className="relative inline-flex" ref={isMenuOpen ? menuContainerRef : null}>
            <button
              type="button"
              data-testid="slack-wait-status"
              aria-haspopup="menu"
              aria-expanded={isMenuOpen}
              disabled={busy === wait.id}
              title="Click to change how long to wait"
              onClick={event => toggleMenu(wait.id, event.currentTarget)}
              className="inline-flex shrink-0 cursor-pointer items-center gap-1.5 whitespace-nowrap rounded-full bg-primary/10 px-2 py-0.5 text-primary transition-colors hover:bg-primary/15 disabled:opacity-50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
            >
              <span className="h-1.5 w-1.5 animate-pulse rounded-full bg-current" aria-hidden="true" />
              {replies > 0 ? `${waitingNoun(source)} · ${replies} so far` : `${waitingNoun(source)} · up to ${slackWaitRemaining(expiresAt)}`}
              <ChevronDown className="h-3 w-3 opacity-70" aria-hidden="true" />
            </button>
            {isMenuOpen && <span
              role="menu"
              data-testid="slack-wait-duration-menu"
              className={`absolute left-0 z-50 flex w-48 flex-col rounded-lg border border-border bg-background p-1 text-left text-xs shadow-lg ${openMenu?.openUp ? 'bottom-full mb-1' : 'top-full mt-1'}`}
            >
              <span className="px-2 py-1 text-[11px] text-muted-foreground">
                {expiresAt > 0 ? `Ends in ${slackWaitRemaining(expiresAt)} · wait from now` : 'Wait from now'}
              </span>
              {WAIT_DURATION_PRESETS.map(preset => (
                <button
                  key={preset.id}
                  type="button"
                  role="menuitem"
                  data-testid={`slack-wait-extend-${preset.id}`}
                  className="flex items-center justify-between gap-2 rounded-md px-2 py-1.5 text-left text-foreground hover:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                  onClick={() => void extend(wait, preset.seconds)}
                >
                  <span>{preset.label}</span>
                  <span className="text-[11px] text-muted-foreground">{formatPresetEnd(preset.seconds)}</span>
                </button>
              ))}
            </span>}
          </span>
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
