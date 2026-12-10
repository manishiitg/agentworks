import { Check, ChevronDown, GitPullRequest, Hourglass, Loader2, MessageSquare } from 'lucide-react'
import { useCallback, useEffect, useRef, useState } from 'react'
import axios from 'axios'
import { CONDITION_TRIGGERS_CHANGED_EVENT, conditionTriggersApi, type ConditionTrigger } from '../../api/conditionTriggers'
import { useChatStore } from '../../stores/useChatStore'
import { captureChatIdentity, isChatIdentityCurrent } from '../../utils/chatIdentity'
import {
  activeWatchSourceLabel,
  activeWatchSourceOf,
  effectiveReplyMode,
  isReplyWaitTrigger,
  replyModeLabel,
  replyWaitDeliveredCount,
  replyWaitSessionId,
  replyWaitWhere,
  slackWaitRemaining,
  slackWaitStatus,
  type ActiveWatchSource,
  type ReplySlackReadOffer,
} from '../../utils/slackWaits'

export const OPEN_SLACK_WATCHES_EVENT = 'agentworks:open-slack-watches'

const WAIT_LIMIT_SECONDS = 3 * 60 * 60
const WAIT_DURATION_PRESETS = [
  { id: '3h', label: '3 hours', seconds: 3 * 3600, ongoing: false },
  { id: '1d', label: '1 day', seconds: 24 * 3600, ongoing: false },
  { id: '2d', label: '2 days', seconds: 2 * 24 * 3600, ongoing: false },
  { id: '7d', label: '7 days', seconds: 7 * 24 * 3600, ongoing: false },
  { id: '14d', label: '14 days', seconds: 14 * 24 * 3600 - 60, ongoing: false },
  { id: 'ongoing', label: 'Keep watching', seconds: 0, ongoing: true },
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
  if (source === 'github') return <GitPullRequest className="h-3.5 w-3.5 text-foreground/80" aria-hidden="true" />
  return <MessageSquare className="h-3.5 w-3.5" aria-hidden="true" />
}

function errorRecoveryHint(source: ActiveWatchSource): string {
  if (source === 'slack') return 'Reconnect Slack as you in Vault; waiting picks up where it stopped.'
  return 'Reconnect GitHub in Integrations; waiting picks up where it stopped.'
}

/** Reply waits this chat started (Slack and GitHub issues), refreshed every minute while visible. */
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
    const onChanged = (event: Event) => {
      const detail = (event as CustomEvent<{ projectId?: string }>).detail
      if (!detail?.projectId || detail.projectId === projectId) tick()
    }
    window.addEventListener('focus', tick)
    window.addEventListener(CONDITION_TRIGGERS_CHANGED_EVENT, onChanged)
    return () => {
      live = false
      window.clearInterval(timer)
      window.removeEventListener('focus', tick)
      window.removeEventListener(CONDITION_TRIGGERS_CHANGED_EVENT, onChanged)
    }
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
  const extend = (wait: ConditionTrigger, secondsFromNow: number, ongoing = false) => {
    setOpenMenu(null)
    if (ongoing) {
      return run(wait.id, () => conditionTriggersApi.manage(projectId, 'update', wait.id, { reply_wait: { ...wait.reply_wait!, ongoing: true, expires_at: 0 } }, wait.revision, 'work'))
    }
    const expiresAt = Math.floor(Date.now() / 1000) + secondsFromNow
    return run(wait.id, () => conditionTriggersApi.manage(projectId, 'update', wait.id, { reply_wait: { ...wait.reply_wait!, ongoing: false, expires_at: expiresAt } }, wait.revision, 'work'))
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
    const rw = wait.reply_wait!
    if (wait.completed_at) return conditionTriggersApi.waitReplies(projectId, sessionId, rw)
    return conditionTriggersApi.manage(projectId, 'update', wait.id, { enabled: true, reply_wait: { ...rw, expires_at: Math.floor(Date.now() / 1000) + WAIT_LIMIT_SECONDS } }, wait.revision, 'work')
  })
  const openWatchRules = () => {
    if (typeof window !== 'undefined') {
      window.dispatchEvent(new CustomEvent(OPEN_SLACK_WATCHES_EVENT, { detail: { sessionId } }))
    }
  }
  const btn = 'shrink-0 whitespace-nowrap rounded px-1.5 text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'
  return <div className="mt-1 flex flex-col gap-1 text-xs" aria-label="Reply waits from this turn">
    {waits.map(wait => {
      const rw = wait.reply_wait
      const source = activeWatchSourceOf(wait) ?? 'slack'
      const sourceLabel = activeWatchSourceLabel(source)
      const link = rw?.link
      const expiresAt = rw?.expires_at ?? 0
      const ongoing = Boolean(rw?.ongoing)
      const replyMode = effectiveReplyMode(rw)
      const supportsReplyRule = source === 'slack'
      const status = slackWaitStatus(wait)
      const replies = replyWaitDeliveredCount(wait)
      const where = replyWaitWhere(wait)
      const preview = rw?.preview?.trim()
      const isMenuOpen = openMenu?.id === wait.id
      return <div key={wait.id} data-testid="slack-wait-row" data-watch-source={source} className="flex flex-wrap items-center gap-x-3 gap-y-1 text-muted-foreground">
        <span className="inline-flex min-w-0 items-center gap-1.5">
          {link
            ? <a className="inline-flex shrink-0 items-center gap-1 underline hover:text-foreground" href={link} target="_blank" rel="noreferrer" title={`Open in ${sourceLabel}`}>{sourceIcon(source)}{where}</a>
            : <span className="inline-flex shrink-0 items-center gap-1">{sourceIcon(source)}{where}</span>}
          {preview && <span data-testid="slack-wait-preview" title={preview} className="max-w-[260px] truncate text-muted-foreground/80">· {preview}</span>}
        </span>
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
              {ongoing
                ? (replies > 0 ? `Watching · ${replies} so far` : 'Watching · ongoing')
                : (replies > 0 ? `Waiting for replies · ${replies} so far` : `Waiting for replies · up to ${slackWaitRemaining(expiresAt)}`)}
              <ChevronDown className="h-3 w-3 opacity-70" aria-hidden="true" />
            </button>
            {isMenuOpen && <span
              role="menu"
              data-testid="slack-wait-duration-menu"
              className={`absolute left-0 z-50 flex w-52 flex-col rounded-lg border border-border bg-background p-1 text-left text-xs shadow-lg ${openMenu?.openUp ? 'bottom-full mb-1' : 'top-full mt-1'}`}
            >
              <span className="px-2 py-1 text-[11px] text-muted-foreground">
                {ongoing ? 'Ongoing · change duration' : expiresAt > 0 ? `Ends in ${slackWaitRemaining(expiresAt)} · wait from now` : 'Wait from now'}
              </span>
              {WAIT_DURATION_PRESETS.filter(preset => !preset.ongoing || source === 'slack').map(preset => (
                <button
                  key={preset.id}
                  type="button"
                  role="menuitem"
                  data-testid={`slack-wait-extend-${preset.id}`}
                  className="flex items-center justify-between gap-2 rounded-md px-2 py-1.5 text-left text-foreground hover:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                  onClick={() => void extend(wait, preset.seconds, preset.ongoing)}
                >
                  <span>{preset.label}</span>
                  <span className="text-[11px] text-muted-foreground">
                    {preset.ongoing ? '1m → 5m after 24h' : formatPresetEnd(preset.seconds)}
                  </span>
                </button>
              ))}
            </span>}
          </span>
          {supportsReplyRule && <button
            type="button"
            data-testid="slack-wait-reply-mode"
            title="Click to manage Slack reply rules for this channel"
            onClick={openWatchRules}
            className="inline-flex shrink-0 items-center gap-1 whitespace-nowrap rounded-full border border-border bg-muted/60 px-2 py-0.5 text-[11px] text-muted-foreground transition-colors hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            {replyModeLabel(replyMode)}
          </button>}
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

/**
 * 1-click "Watch for new replies" offer rendered under a reply where the agent read a Slack DM/thread (#5963).
 */
export function ReplySlackReadOffers({
  offers,
  sessionId,
  onStarted,
}: {
  offers: ReplySlackReadOffer[]
  sessionId: string
  onStarted?: () => void
}) {
  const projectId = useChatProject(sessionId)
  const [busyKey, setBusyKey] = useState('')
  const [dismissed, setDismissed] = useState<Set<string>>(() => new Set())
  const [error, setError] = useState('')

  const visible = offers.filter(o => !dismissed.has(o.key))
  if (!projectId || !sessionId || !visible.length) return null

  const start = async (offer: ReplySlackReadOffer, ongoing: boolean) => {
    setBusyKey(offer.key)
    setError('')
    try {
      await conditionTriggersApi.watchSlack(projectId, {
        sessionId,
        target: {
          channel_id: offer.channelId,
          thread_ts: offer.threadTs,
        },
        durationSeconds: ongoing ? undefined : WAIT_LIMIT_SECONDS,
        ongoing,
      })
      setDismissed(prev => new Set(prev).add(offer.key))
      onStarted?.()
    } catch (err) {
      setError(axios.isAxiosError(err) && typeof err.response?.data === 'string' ? err.response.data : err instanceof Error ? err.message : 'Could not start watching Slack.')
    } finally {
      setBusyKey('')
    }
  }

  return (
    <div className="mt-1 flex flex-col gap-1 text-xs" aria-label="Watch Slack conversations read in this turn">
      {visible.map(offer => {
        const busy = busyKey === offer.key
        return (
          <div
            key={offer.key}
            data-testid="slack-read-offer-row"
            className="flex flex-wrap items-center gap-x-2.5 gap-y-1 text-muted-foreground"
          >
            <span className="inline-flex items-center gap-1.5">
              <MessageSquare className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
              <span>Read {offer.label}</span>
            </span>
            <button
              type="button"
              data-testid="slack-read-offer-watch"
              disabled={busy}
              onClick={() => void start(offer, false)}
              className="inline-flex items-center gap-1 rounded-full border border-primary/35 bg-primary/10 px-2 py-0.5 text-[11.5px] font-medium text-primary transition-colors hover:bg-primary/15 disabled:opacity-50"
            >
              {busy && <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />}
              Watch for new replies
            </button>
            <button
              type="button"
              data-testid="slack-read-offer-ongoing"
              disabled={busy}
              onClick={() => void start(offer, true)}
              className="rounded px-1.5 py-0.5 text-[11.5px] text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"
            >
              Keep watching
            </button>
          </div>
        )
      })}
      {error && <span role="alert" className="text-destructive">{error}</span>}
    </div>
  )
}
