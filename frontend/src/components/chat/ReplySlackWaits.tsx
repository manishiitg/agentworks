import { Check, ChevronDown, Eye, GitPullRequest, Hourglass, Loader2, Mail, MessageSquare, SlidersHorizontal, X } from 'lucide-react'
import { useCallback, useEffect, useRef, useState } from 'react'
import { cancelWakeRefresh, scheduleWakeRefresh } from '../../utils/wakeStagger'
import axios from 'axios'
import { CONDITION_TRIGGERS_CHANGED_EVENT, conditionTriggersApi, type ConditionTrigger, type ReplyWaitMode } from '../../api/conditionTriggers'
import { useChatStore } from '../../stores/useChatStore'
import { captureChatIdentity, isChatIdentityCurrent } from '../../utils/chatIdentity'
import { sendWorkspacePaneMessageToChat } from '../../utils/workspacePaneChat'
import { quoteIntoComposer } from './ReplyQuote'
import {
  activeWatchSourceLabel,
  activeWatchSourceOf,
  dismissWatcherNudge,
  effectiveReplyMode,
  isReplyWaitTrigger,
  isWatcherNudgeDismissed,
  replyModeDescription,
  replyModeLabel,
  replyWaitDeliveredCount,
  replyWaitSessionId,
  replyWaitWhere,
  restoreWatcherNudge,
  slackWaitRemaining,
  slackWaitStatus,
  type ActiveWatchSource,
  type ReplyEmailSendOffer,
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

function useChatTabId(sessionId: string) {
  return useChatStore(state => {
    if (!sessionId) return ''
    for (const [key, item] of Object.entries(state.chatTabs)) {
      if (item.sessionId === sessionId) return item.tabId || key
    }
    return ''
  })
}

function useChatAgentId(sessionId: string): string {
  return useChatStore(state => {
    if (!sessionId) return ''
    for (const item of Object.values(state.chatTabs)) {
      if (item.sessionId === sessionId) {
        const key = item.metadata?.agentProfileConversationKey
        if (key && key.includes(':chat:')) return key.slice(key.lastIndexOf(':chat:') + 6)
        return ''
      }
    }
    return ''
  })
}

const REPLY_MODE_OPTIONS: ReplyWaitMode[] = ['observe', 'draft', 'safe', 'full']

/** Reply waits, GitHub PR watches, and agent-targeted Watchers bound to this chat, plus all project triggers (same cached read), refreshed every minute while visible. */
export function useSessionSlackWaits(sessionId: string) {
  const projectId = useChatProject(sessionId)
  const chatAgentId = useChatAgentId(sessionId)
  const [waits, setWaits] = useState<ConditionTrigger[]>([])
  const [sessionWatches, setSessionWatches] = useState<ConditionTrigger[]>([])
  const [projectTriggers, setProjectTriggers] = useState<ConditionTrigger[]>([])
  const sessionIdRef = useRef(sessionId)
  sessionIdRef.current = sessionId
  const load = useCallback(async () => {
    if (!projectId || !sessionId) {
      return {
        sessionWaits: [] as ConditionTrigger[],
        watches: [] as ConditionTrigger[],
        all: [] as ConditionTrigger[],
      }
    }
    const result = await conditionTriggersApi.list(projectId, 'work', true)
    const all = result.triggers || []
    const watches = all.filter(item => {
      if ((isReplyWaitTrigger(item) || Boolean(item.github_pr)) && replyWaitSessionId(item) === sessionId) return true
      if (chatAgentId && item.target?.kind === 'agent' && item.target.chat_id === chatAgentId) return true
      return false
    })
    return {
      sessionWaits: watches.filter(item => isReplyWaitTrigger(item) && replyWaitSessionId(item) === sessionId),
      watches,
      all,
    }
  }, [projectId, sessionId, chatAgentId])
  const refresh = useCallback(() => {
    const targetSession = sessionId
    const identity = captureChatIdentity()
    void load().then(({ sessionWaits, watches, all }) => {
      if (sessionIdRef.current === targetSession && isChatIdentityCurrent(identity)) {
        setWaits(sessionWaits)
        setSessionWatches(watches)
        setProjectTriggers(all)
      }
    }).catch(() => undefined)
  }, [load, sessionId])
  useEffect(() => {
    setWaits(prev => (prev.length === 0 ? prev : []))
    setSessionWatches(prev => (prev.length === 0 ? prev : []))
    setProjectTriggers(prev => (prev.length === 0 ? prev : []))
    if (!projectId || !sessionId) return
    let live = true
    const tick = () => {
      void load().then(({ sessionWaits, watches, all }) => {
        if (live) {
          setWaits(prev => (prev.length === 0 && sessionWaits.length === 0 ? prev : sessionWaits))
          setSessionWatches(prev => (prev.length === 0 && watches.length === 0 ? prev : watches))
          setProjectTriggers(prev => (prev.length === 0 && all.length === 0 ? prev : all))
        }
      }).catch(() => undefined)
    }
    tick()
    const timer = window.setInterval(() => { if (document.visibilityState !== 'hidden') tick() }, 60_000)
    const onChanged = (event: Event) => {
      const detail = (event as CustomEvent<{ projectId?: string }>).detail
      if (!detail?.projectId || detail.projectId === projectId) tick()
    }
    const wakeKey = `slack-waits:${projectId}:${sessionId}`
    const onFocus = () => { scheduleWakeRefresh(wakeKey, tick, 240) }
    window.addEventListener('focus', onFocus)
    window.addEventListener(CONDITION_TRIGGERS_CHANGED_EVENT, onChanged)
    return () => {
      live = false
      cancelWakeRefresh(wakeKey)
      window.clearInterval(timer)
      window.removeEventListener('focus', onFocus)
      window.removeEventListener(CONDITION_TRIGGERS_CHANGED_EVENT, onChanged)
    }
  }, [load, projectId, sessionId])
  return { waits, sessionWatches, projectTriggers, refresh }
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
      const supportsReplyRule = rw?.source === 'slack' || rw?.source === 'github_issue'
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
            title={`Click to manage ${sourceLabel} reply rules`}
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
 * 1-click "Watch for new messages/replies" offer rendered under a reply where the agent
 * read an unwatched Slack channel, DM, or thread (#5963, #6984).
 * Includes Draft-first default, inline Rules popover (4 reply modes + pre-LLM filters),
 * permanent per-channel dismiss with Undo, and streaming suppression.
 */
export function ReplySlackReadOffers({
  offers,
  sessionId,
  streaming = false,
  onStarted,
}: {
  offers: ReplySlackReadOffer[]
  sessionId: string
  streaming?: boolean
  onStarted?: () => void
}) {
  const projectId = useChatProject(sessionId)
  const [busyKey, setBusyKey] = useState('')
  const [startedKeys, setStartedKeys] = useState<Set<string>>(() => new Set())
  const [justDismissed, setJustDismissed] = useState<Map<string, ReplySlackReadOffer>>(() => new Map())
  const [openRulesKey, setOpenRulesKey] = useState('')
  const [replyMode, setReplyMode] = useState<ReplyWaitMode>('draft')
  const [skipBots, setSkipBots] = useState(true)
  const [skipSelf, setSkipSelf] = useState(true)
  const [mentionsOnly, setMentionsOnly] = useState(false)
  const [keepWatching, setKeepWatching] = useState<boolean | null>(null)
  const [error, setError] = useState('')

  if (!projectId || !sessionId || streaming) return null

  const dismissIdFor = (offer: ReplySlackReadOffer) => `slack-read:${offer.channelId}`
  const visible = offers.filter(o => !startedKeys.has(o.key) && !isWatcherNudgeDismissed(projectId, dismissIdFor(o)))
  const undoItems = [...justDismissed.values()].filter(o => !startedKeys.has(o.key))
  if (!visible.length && !undoItems.length) return null

  const start = async (
    offer: ReplySlackReadOffer,
    opts?: { ongoing?: boolean; mode?: ReplyWaitMode; skipBots?: boolean; skipSelf?: boolean; mentionsOnly?: boolean },
  ) => {
    const ongoing = opts?.ongoing ?? !offer.threadTs
    const mode = opts?.mode ?? replyMode
    const effectiveSkipBots = opts?.skipBots ?? skipBots
    const effectiveSkipSelf = opts?.skipSelf ?? skipSelf
    const effectiveMentionsOnly = opts?.mentionsOnly ?? mentionsOnly
    setBusyKey(offer.key)
    setError('')
    try {
      await conditionTriggersApi.watchSlack(projectId, {
        sessionId,
        target: {
          channel_id: offer.channelId,
          ...(offer.threadTs ? { thread_ts: offer.threadTs } : {}),
          ...(offer.label.startsWith('#') ? { label: offer.label } : {}),
        },
        durationSeconds: ongoing ? undefined : WAIT_LIMIT_SECONDS,
        ongoing,
        replyMode: mode,
        autoReply: mode === 'safe' || mode === 'full',
        skipBots: effectiveSkipBots,
        skipSelf: effectiveSkipSelf,
        mentionsOnly: effectiveMentionsOnly,
      })
      setOpenRulesKey('')
      setStartedKeys(prev => new Set(prev).add(offer.key))
      onStarted?.()
    } catch (err) {
      setError(axios.isAxiosError(err) && typeof err.response?.data === 'string' ? err.response.data : err instanceof Error ? err.message : 'Could not start watching Slack.')
    } finally {
      setBusyKey('')
    }
  }

  const dismiss = (offer: ReplySlackReadOffer) => {
    dismissWatcherNudge(projectId, dismissIdFor(offer))
    setOpenRulesKey(prev => (prev === offer.key ? '' : prev))
    setJustDismissed(prev => {
      const next = new Map(prev)
      next.set(offer.key, offer)
      return next
    })
  }

  const undoDismiss = (offer: ReplySlackReadOffer) => {
    restoreWatcherNudge(projectId, dismissIdFor(offer))
    setJustDismissed(prev => {
      const next = new Map(prev)
      next.delete(offer.key)
      return next
    })
  }

  return (
    <div className="mt-1.5 flex flex-col gap-1.5 text-xs" aria-label="Watch Slack conversations read in this turn">
      {visible.slice(0, 1).map(offer => {
        const busy = busyKey === offer.key
        const rulesOpen = openRulesKey === offer.key
        const effectiveOngoing = keepWatching ?? !offer.threadTs
        return (
          <div key={offer.key} className="flex flex-col gap-1.5">
            <div
              data-testid="slack-read-offer-row"
              className="inline-flex w-fit max-w-full flex-wrap items-center gap-x-2 gap-y-1 rounded-lg border border-dashed border-border bg-muted/40 px-2.5 py-1 text-foreground transition-colors hover:border-primary/40 hover:bg-muted/60"
            >
              <Eye className="h-3.5 w-3.5 shrink-0 text-warning" aria-hidden="true" />
              <span className="min-w-0 truncate">
                Watch <span className="font-medium">{offer.label}</span> for new {offer.threadTs ? 'replies' : 'messages'}
              </span>
              <span className="rounded-full bg-warning/15 px-1.5 py-0.5 text-[10.5px] font-medium text-warning">
                {replyModeLabel(replyMode)}
              </span>
              <button
                type="button"
                data-testid="slack-read-offer-watch"
                disabled={busy}
                onClick={() => void start(offer, { ongoing: !offer.threadTs })}
                className="inline-flex items-center gap-1 rounded-md bg-primary px-2 py-0.5 text-[11px] font-medium text-primary-foreground transition-opacity hover:opacity-90 disabled:opacity-50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
              >
                {busy && <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />}
                Turn on
              </button>
              <button
                type="button"
                data-testid="slack-read-offer-rules"
                disabled={busy}
                onClick={() => {
                  setKeepWatching(!offer.threadTs)
                  setOpenRulesKey(prev => (prev === offer.key ? '' : offer.key))
                }}
                className="inline-flex items-center gap-1 rounded-md border border-border bg-card px-2 py-0.5 text-[11px] text-foreground hover:bg-muted disabled:opacity-50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
              >
                <SlidersHorizontal className="h-3 w-3 text-muted-foreground" aria-hidden="true" />
                Rules…
              </button>
              <button
                type="button"
                data-testid="slack-read-offer-dismiss"
                disabled={busy}
                aria-label={`Dismiss watch offer for ${offer.label}`}
                title="Don't suggest watching this conversation again"
                onClick={() => dismiss(offer)}
                className="rounded p-0.5 text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
              >
                <X className="h-3.5 w-3.5" aria-hidden="true" />
              </button>
            </div>

            {rulesOpen && (
              <div
                data-testid="slack-read-offer-rules-popover"
                className="flex w-full max-w-[420px] flex-col gap-2.5 rounded-lg border border-border bg-popover p-3 text-popover-foreground shadow-md"
              >
                <div className="flex items-center justify-between gap-2">
                  <span className="text-xs font-semibold">Watch {offer.label} — Rules</span>
                  <button
                    type="button"
                    onClick={() => setOpenRulesKey('')}
                    className="rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground"
                  >
                    Close
                  </button>
                </div>
                <div className="grid grid-cols-2 gap-1.5">
                  {REPLY_MODE_OPTIONS.map(mode => (
                    <button
                      key={mode}
                      type="button"
                      data-testid={`slack-read-offer-mode-${mode}`}
                      onClick={() => setReplyMode(mode)}
                      className={`flex flex-col gap-0.5 rounded-md border p-2 text-left transition-colors ${
                        replyMode === mode
                          ? 'border-primary bg-primary/10 text-foreground'
                          : 'border-border bg-background text-foreground hover:border-primary/40'
                      }`}
                    >
                      <span className="text-[11.5px] font-medium">{replyModeLabel(mode)}</span>
                      <span className="text-[10.5px] leading-snug text-muted-foreground">{replyModeDescription(mode)}</span>
                    </button>
                  ))}
                </div>
                <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5 text-[11.5px] text-muted-foreground">
                  <label className="inline-flex cursor-pointer items-center gap-1.5">
                    <input type="checkbox" checked={skipBots} onChange={e => setSkipBots(e.target.checked)} />
                    <span>Skip bots</span>
                  </label>
                  <label className="inline-flex cursor-pointer items-center gap-1.5">
                    <input type="checkbox" checked={skipSelf} onChange={e => setSkipSelf(e.target.checked)} />
                    <span>Skip my own</span>
                  </label>
                  <label className="inline-flex cursor-pointer items-center gap-1.5">
                    <input type="checkbox" checked={mentionsOnly} onChange={e => setMentionsOnly(e.target.checked)} />
                    <span>Mentions only</span>
                  </label>
                  <label className="inline-flex cursor-pointer items-center gap-1.5">
                    <input type="checkbox" checked={effectiveOngoing} onChange={e => setKeepWatching(e.target.checked)} />
                    <span>Keep watching</span>
                  </label>
                </div>
                <div className="flex items-center justify-end gap-1.5">
                  <button
                    type="button"
                    onClick={() => setOpenRulesKey('')}
                    className="rounded-md border border-border bg-card px-2 py-1 text-[11px] text-foreground hover:bg-muted"
                  >
                    Cancel
                  </button>
                  <button
                    type="button"
                    data-testid="slack-read-offer-ongoing"
                    disabled={busy}
                    onClick={() => void start(offer, { ongoing: effectiveOngoing })}
                    className="inline-flex items-center gap-1 rounded-md bg-primary px-2.5 py-1 text-[11px] font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
                  >
                    {busy && <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />}
                    Start watching
                  </button>
                </div>
              </div>
            )}
          </div>
        )
      })}
      {undoItems.map(offer => (
        <div key={`undo-${offer.key}`} data-testid="slack-read-offer-dismissed" className="inline-flex items-center gap-2 text-[11.5px] text-muted-foreground">
          <span>Won&apos;t suggest watching {offer.label} again.</span>
          <button
            type="button"
            data-testid="slack-read-offer-undo"
            onClick={() => undoDismiss(offer)}
            className="rounded px-1.5 py-0.5 text-primary hover:bg-muted"
          >
            Undo
          </button>
        </div>
      ))}
      {error && <span role="alert" className="text-destructive">{error}</span>}
    </div>
  )
}

/**
 * 1-click "Watch for a reply" offer rendered under a reply where the agent sent an email (#6984).
 * Suppressed while streaming, if an active inbox/Gmail Watcher already runs, or once dismissed.
 */
export function ReplyEmailWatchOffers({
  offers,
  sessionId,
  streaming = false,
}: {
  offers: ReplyEmailSendOffer[]
  sessionId: string
  streaming?: boolean
}) {
  const projectId = useChatProject(sessionId)
  const tabId = useChatTabId(sessionId)
  const [busyKey, setBusyKey] = useState('')
  const [startedKeys, setStartedKeys] = useState<Set<string>>(() => new Set())
  const [justDismissed, setJustDismissed] = useState<Map<string, ReplyEmailSendOffer>>(() => new Map())
  const [error, setError] = useState('')

  if (!projectId || !sessionId || streaming) return null

  const visible = offers.filter(o => !startedKeys.has(o.key) && !isWatcherNudgeDismissed(projectId, o.key))
  const undoItems = [...justDismissed.values()].filter(o => !startedKeys.has(o.key))
  if (!visible.length && !undoItems.length) return null

  const watchEmail = async (offer: ReplyEmailSendOffer) => {
    setBusyKey(offer.key)
    setError('')
    const details = [
      offer.recipient ? `from ${offer.recipient}` : '',
      offer.subject ? `with subject "${offer.subject}"` : '',
      offer.threadId ? `(thread ${offer.threadId})` : '',
    ].filter(Boolean).join(' ')
    const prompt = `Set up a one-time personal Gmail Watcher (check_mode=inbox, email_source=personal_gmail, once=true) attached to this chat to notify me when a reply arrives ${details || 'on the email you just sent'}. Draft any follow-up reply for my approval first — do not send automatically.`
    try {
      if (tabId) {
        await sendWorkspacePaneMessageToChat({ tabId, message: prompt })
      } else {
        quoteIntoComposer(tabId, prompt)
      }
      setStartedKeys(prev => new Set(prev).add(offer.key))
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Could not start watching this email thread.')
    } finally {
      setBusyKey('')
    }
  }

  const dismiss = (offer: ReplyEmailSendOffer) => {
    dismissWatcherNudge(projectId, offer.key)
    setJustDismissed(prev => {
      const next = new Map(prev)
      next.set(offer.key, offer)
      return next
    })
  }

  const undoDismiss = (offer: ReplyEmailSendOffer) => {
    restoreWatcherNudge(projectId, offer.key)
    setJustDismissed(prev => {
      const next = new Map(prev)
      next.delete(offer.key)
      return next
    })
  }

  return (
    <div className="mt-1.5 flex flex-col gap-1 text-xs" aria-label="Watch email threads sent in this turn">
      {visible.slice(0, 1).map(offer => {
        const busy = busyKey === offer.key
        return (
          <div
            key={offer.key}
            data-testid="email-watch-offer-row"
            className="inline-flex w-fit max-w-full flex-wrap items-center gap-x-2 gap-y-1 rounded-lg border border-dashed border-border bg-muted/40 px-2.5 py-1 text-foreground transition-colors hover:border-primary/40 hover:bg-muted/60"
          >
            <Mail className="h-3.5 w-3.5 shrink-0 text-warning" aria-hidden="true" />
            <span className="min-w-0 truncate">
              Watch email thread{offer.recipient ? <> (<span className="font-medium">{offer.recipient}</span>)</> : ''} for a reply
            </span>
            <span className="rounded-full bg-warning/15 px-1.5 py-0.5 text-[10.5px] font-medium text-warning">
              Draft &amp; ask
            </span>
            <button
              type="button"
              data-testid="email-watch-offer-start"
              disabled={busy}
              onClick={() => void watchEmail(offer)}
              className="inline-flex items-center gap-1 rounded-md bg-primary px-2 py-0.5 text-[11px] font-medium text-primary-foreground transition-opacity hover:opacity-90 disabled:opacity-50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
            >
              {busy && <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />}
              Watch
            </button>
            <button
              type="button"
              data-testid="email-watch-offer-dismiss"
              disabled={busy}
              aria-label={`Dismiss watch offer for ${offer.label}`}
              title="Don't suggest watching this email thread again"
              onClick={() => dismiss(offer)}
              className="rounded p-0.5 text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
            >
              <X className="h-3.5 w-3.5" aria-hidden="true" />
            </button>
          </div>
        )
      })}
      {undoItems.map(offer => (
        <div key={`undo-${offer.key}`} data-testid="email-watch-offer-dismissed" className="inline-flex items-center gap-2 text-[11.5px] text-muted-foreground">
          <span>Dismissed email watch offer.</span>
          <button
            type="button"
            data-testid="email-watch-offer-undo"
            onClick={() => undoDismiss(offer)}
            className="rounded px-1.5 py-0.5 text-primary hover:bg-muted"
          >
            Undo
          </button>
        </div>
      ))}
      {error && <span role="alert" className="text-destructive">{error}</span>}
    </div>
  )
}
