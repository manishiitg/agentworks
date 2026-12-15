import { useMobileViewport } from '../../hooks/useMobileViewport'
import { desktopMachineRequest } from '../../services/desktopConnections'
import { memo, useEffect, useState } from 'react'
import { cancelWakeRefresh, scheduleWakeRefresh } from '../../utils/wakeStagger'
import { authApi, type SharedAccountTokenUsage } from '../../services/api'
import { captureChatIdentity, isChatIdentityCurrent } from '../../utils/chatIdentity'
import { resetLabel, shownTokenFigures, type TokenFigures } from '../../utils/tokenLimits'
import { formatTokens } from '../../utils/formatTokens'
import * as Menu from '@radix-ui/react-dropdown-menu'
import { openChatContextMenuEvent } from '../../products/work/ChatContextItems'

const SHARED_USAGE_DEDUPE_MS = 5_000
const sharedUsageCache = new Map<string, { at: number; data: SharedAccountTokenUsage }>()
const sharedUsageInFlight = new Map<string, Promise<SharedAccountTokenUsage>>()
let sharedUsageCacheIdentity = captureChatIdentity()

function fetchSharedTokenUsageShared(serverConnection?: string, hostConnection?: string): Promise<SharedAccountTokenUsage> {
  const identity = captureChatIdentity()
  if (identity !== sharedUsageCacheIdentity) {
    sharedUsageCacheIdentity = identity
    sharedUsageCache.clear()
    sharedUsageInFlight.clear()
  }
  const key = `${identity}:${hostConnection || ''}:${serverConnection || 'local'}`
  const cached = sharedUsageCache.get(key)
  if (cached && Date.now() - cached.at < SHARED_USAGE_DEDUPE_MS) return Promise.resolve(cached.data)
  const pending = sharedUsageInFlight.get(key)
  if (pending) return pending
  const promise = Promise.resolve().then(() => serverConnection
    ? desktopMachineRequest<SharedAccountTokenUsage>(hostConnection, `/${encodeURIComponent(serverConnection)}/token-usage`)
    : authApi.getMyTokenUsage()
  ).then(data => {
    if (isChatIdentityCurrent(identity)) sharedUsageCache.set(key, { at: Date.now(), data })
    return data
  }).finally(() => {
    if (sharedUsageInFlight.get(key) === promise) sharedUsageInFlight.delete(key)
  })
  sharedUsageInFlight.set(key, promise)
  return promise
}

/**
 * The person's own use of the shared server accounts against the limits an
 * admin set (PLAT-683). Each shared account has its own limit and there may be
 * an overall cap (PLAT-693): a chat shows the account it uses, or the overall
 * cap when that is nearer. Amber from 80%, red at the limit, when new turns on
 * that account are refused.
 */
function useSharedTokenUsage(serverConnection?: string, enabled = true, hostConnection?: string): SharedAccountTokenUsage | null {
  const [usage, setUsage] = useState<SharedAccountTokenUsage | null>(null)
  useEffect(() => {
    if (!enabled) { setUsage(null); return }
    let cancelled = false
    const identity = captureChatIdentity()
    setUsage(null)
    // Through a promise so a missing client (older server, tests) is a quiet rejection. A company account on the
    // Mac or SSH machine counts on its server: that server's figures, fetched over the connection.
    const load = () => {
      if (typeof document !== 'undefined' && document.hidden) return
      void fetchSharedTokenUsageShared(serverConnection, hostConnection)
        .then(next => { if (!cancelled && isChatIdentityCurrent(identity)) setUsage(next) })
        .catch(() => undefined)
    }
    const wakeKey = `shared-token-usage:${hostConnection || ''}:${serverConnection || 'local'}`
    const onVisibility = () => {
      if (document.hidden) {
        cancelWakeRefresh(wakeKey)
        return
      }
      scheduleWakeRefresh(wakeKey, load, 320)
    }
    load()
    const timer = window.setInterval(load, 60_000)
    document.addEventListener('visibilitychange', onVisibility)
    return () => {
      cancelled = true
      cancelWakeRefresh(wakeKey)
      window.clearInterval(timer)
      document.removeEventListener('visibilitychange', onVisibility)
    }
  }, [serverConnection, hostConnection, enabled])
  return usage
}

/** The usage on the account a chat runs on, or null when nothing is limited there (own account, no limit set). */
function chatTokenLimits(usage: SharedAccountTokenUsage | null, accountProvider: string | null | undefined) {
  // A chat on the person's own account neither counts nor is limited, so it shows nothing (owner, 2026-10-07).
  if (!usage || accountProvider === null) return null
  const shown = shownTokenFigures(usage, accountProvider)
  // Only with a limit set on this account or the overall cap (owner, 2026-10-07).
  if (!shown.daily_limit && !shown.weekly_limit) return null
  const pct = (used: number, limit: number) => Math.min(999, Math.round((used / limit) * 100))
  const rows = [
    shown.daily_limit ? { label: 'Today', percent: pct(shown.daily_used, shown.daily_limit), used: shown.daily_used, limit: shown.daily_limit, resets: resetLabel(usage.day_resets_at, false) } : null,
    shown.weekly_limit ? { label: 'This week', percent: pct(shown.weekly_used, shown.weekly_limit), used: shown.weekly_used, limit: shown.weekly_limit, resets: resetLabel(usage.week_resets_at, true) } : null,
  ].filter(row => row !== null)
  const detail: string[] = [`Tokens on ${shown.scope}.`]
  if (usage.counting_note) detail.push(usage.counting_note)
  if (shown.daily_cache_read_tokens || shown.weekly_cache_read_tokens) detail.push(`Raw cache reads: ${formatTokens(shown.daily_cache_read_tokens)} today; ${formatTokens(shown.weekly_cache_read_tokens)} this week.`)
  for (const row of rows) detail.push(`${row.label}: ${formatTokens(row.used)} of ${formatTokens(row.limit)} (resets ${row.resets})`)
  detail.push(shown.state === 'over' ? `New messages on ${shown.scope} are paused; switch to another account in the model menu in the message box.` : 'Your own accounts are not limited.')
  return { shown, rows, detail, tighter: Math.max(...rows.map(row => row.percent)) }
}

// Green while there is room, amber from 80%, red at the limit (the server's state).
const stateColor = (state: string | undefined) => state === 'over' ? 'text-red-500' : state === 'warning' ? 'text-amber-500' : 'text-emerald-500'

/**
 * The chat box's sign of the shared-account limits: a small ring filled to the tighter of the day and week
 * limits and coloured by how near it is (owner, 2026-10-30: the numbers live in the model menu). Hover shows
 * the figures; a click opens this chat's model menu. accountProvider is the shared account the chat runs on
 * (null: the person's own account, which shows nothing; undefined: unknown, the overall figures).
 */
export const SharedTokenUsageChip = memo(function SharedTokenUsageChip({ accountProvider, sessionId }: { accountProvider?: string | null; sessionId?: string }) {
  const limits = chatTokenLimits(useSharedTokenUsage(undefined, accountProvider !== null), accountProvider)
  const phone = useMobileViewport()
  if (!limits || (phone && limits.tighter < 80)) return null
  const fill = Math.min(100, Math.max(limits.tighter, 4))
  return (
    <button type="button" data-testid="shared-token-usage-chip" title={limits.detail.join('\n')} aria-label={`Shared-account tokens: ${limits.detail.join(' ')}`}
      disabled={!sessionId} onClick={() => window.dispatchEvent(new CustomEvent(openChatContextMenuEvent, { detail: { sessionId } }))}
      className={`inline-flex h-7 w-7 items-center justify-center rounded-md hover:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:hover:bg-transparent ${stateColor(limits.shown.state)}`}>
      <svg viewBox="0 0 16 16" className="h-3.5 w-3.5 -rotate-90" aria-hidden="true">
        <circle cx="8" cy="8" r="6" fill="none" stroke="currentColor" strokeOpacity="0.25" strokeWidth="2.5" />
        <circle cx="8" cy="8" r="6" fill="none" stroke="currentColor" strokeWidth="2.5" pathLength="100" strokeDasharray={`${fill} 100`} strokeLinecap="round" />
      </svg>
    </button>
  )
})

/** The same limits as rows in a chat's model menu: "Today 3M of 50M" and "This week 13M of 200M"; resets in the tooltip. */
export function SharedTokenUsageItems({ accountProvider, serverConnection, hostConnection }: { accountProvider?: string | null; serverConnection?: string; hostConnection?: string }) {
  const limits = chatTokenLimits(useSharedTokenUsage(serverConnection, accountProvider !== null, hostConnection), accountProvider)
  if (!limits) return null
  return <>
    <Menu.Separator className="my-1 h-px bg-border" />
    <Menu.Label className="px-2.5 pb-1 pt-1.5 text-[11px] font-medium text-muted-foreground">{serverConnection ? 'Organization account limits' : 'Shared account limits'}</Menu.Label>
    {limits.rows.map(row => <div key={row.label} title={limits.detail.join('\n')} className="px-2.5 py-1 text-xs">
      <div className="flex items-center gap-2 tabular-nums">
        <span className="flex-1">{row.label}</span>
        <span className={stateColor(row.percent >= 100 ? 'over' : row.percent >= 80 ? 'warning' : 'ok')}>{formatTokens(row.used)} of {formatTokens(row.limit)}</span>
      </div>
    </div>)}
    {limits.shown.state === 'over' && <p className="px-2.5 pb-1 text-xs text-destructive">New messages on {limits.shown.scope} are paused; switch to another account.</p>}
  </>
}

/**
 * The Models panel line next to the selected account: which kind of account the chat runs on and its
 * limits (owner, 2026-10-07). "Your own account · not limited", or "Shared account · limits: Day 32% ·
 * Week 70% (resets …)" with only the limits that exist, "no limit" when none. accountProvider is the
 * shared account's provider (null: the person's own account; undefined: not known yet, nothing shown).
 */
export function SharedTokenUsageNotice({ className = '', accountProvider, inline = false, serverConnection, hostConnection }: { className?: string; accountProvider?: string | null; inline?: boolean; serverConnection?: string; hostConnection?: string }) {
  const usage = useSharedTokenUsage(serverConnection, accountProvider !== null && accountProvider !== undefined, hostConnection)
  if (accountProvider === undefined) return null
  const base = inline ? 'text-xs' : 'rounded-lg border px-3 py-2 text-xs'
  if (accountProvider === null) {
    return <p data-testid="account-limits" className={`${base} ${inline ? '' : 'border-border bg-muted/40'} text-muted-foreground ${className}`}>Your own account · not limited</p>
  }
  const shown = usage ? shownTokenFigures(usage, accountProvider) : null
  const limits: string[] = []
  const resets: string[] = []
  // Tokens used of the limit, today and this week (owner: limits are tokens, no percentages or reset times here;
  // the reset times stay in the tooltip).
  if (shown?.daily_limit) {
    limits.push(`today ${formatTokens(shown.daily_used)} of ${formatTokens(shown.daily_limit)}`)
    if (usage?.day_resets_at) resets.push(`day ${resetLabel(usage.day_resets_at, false)}`)
  }
  if (shown?.weekly_limit) {
    limits.push(`this week ${formatTokens(shown.weekly_used)} of ${formatTokens(shown.weekly_limit)}`)
    if (usage?.week_resets_at) resets.push(`week ${resetLabel(usage.week_resets_at, true)}`)
  }
  const text = limits.length
    ? `${serverConnection ? 'Organization account' : 'Shared account'} · ${limits.join(' · ')}`
    : `${serverConnection ? 'Organization account' : 'Shared account'}${usage ? ' · no limit' : ''}`
  const state = limits.length ? shown?.state : 'ok'
  const tone = state === 'over'
    ? 'border-red-300 bg-red-50 text-red-700 dark:border-red-900 dark:bg-red-950/25 dark:text-red-300'
    : state === 'warning'
      ? 'border-amber-500/40 bg-amber-500/10 text-amber-700 dark:text-amber-300'
      : 'border-border bg-muted/40 text-muted-foreground'
  const detail: string[] = []
  if (resets.length) detail.push(`Resets ${resets.join(', ')}`)
  if (usage?.counting_note) detail.push(usage.counting_note)
  if (shown?.daily_cache_read_tokens || shown?.weekly_cache_read_tokens) detail.push(`Raw cache reads: ${formatTokens(shown.daily_cache_read_tokens)} today; ${formatTokens(shown.weekly_cache_read_tokens)} this week`)
  if (shown?.daily_limit) detail.push(`Today: ${formatTokens(shown.daily_used)} of ${formatTokens(shown.daily_limit)}`)
  if (shown?.weekly_limit) detail.push(`This week: ${formatTokens(shown.weekly_used)} of ${formatTokens(shown.weekly_limit)}`)
  const inlineTone = state === 'over' ? 'text-destructive' : state === 'warning' ? 'text-amber-600 dark:text-amber-400' : 'text-muted-foreground'
  return (
    <div data-testid="account-limits" role={state === 'ok' ? undefined : 'status'} title={detail.length ? `Tokens on ${shown?.scope}. ${detail.join('. ')}.` : undefined}
      className={`${base} ${inline ? inlineTone : tone} ${className}`}>
      <p>{text}</p>
      {state === 'over' && <p className="mt-1">New messages on {shown?.scope} are paused. Switch to another account here or ask an admin to raise your limit.</p>}
      {state === 'warning' && <p className="mt-1">You have used over 80% of a limit. Your own accounts are not limited.</p>}
    </div>
  )
}

/**
 * An AI account card's usage line (#3125): the person's own tokens on this shared account today and this week,
 * "of" their limit where one is set. The server computes the figures and the state; this only shows them. On the Mac,
 * serverConnection is the company server whose account it is, and whose figures count.
 */
export function SharedAccountUsageLine({ provider, serverConnection, hostConnection }: { provider: string; serverConnection?: string; hostConnection?: string }) {
  const usage = useSharedTokenUsage(serverConnection, true, hostConnection)
  if (!usage) return null
  const account = usage.accounts?.[provider]
  const figure = (used: number, limit: number | undefined, when: string) => `${formatTokens(used)}${limit ? ` of ${formatTokens(limit)}` : ''} ${when}`
  const used: TokenFigures = account ?? { daily_used: 0, weekly_used: 0, state: 'ok' }
  const tone = used.state === 'over' ? 'text-destructive' : used.state === 'warning' ? 'text-warning' : 'text-muted-foreground'
  const title = [
    'Tokens you used on this account (UTC; weeks start Monday). Each person counts separately.',
    usage.counting_note,
    used.daily_limit || used.weekly_limit ? `Resets: day ${resetLabel(usage.day_resets_at, false)}, week ${resetLabel(usage.week_resets_at, true)}.` : 'No limit set for you on this account.',
  ].filter(Boolean).join(' ')
  return (
    <p data-testid="account-card-usage" className={`mt-0.5 text-xs ${tone}`} title={title}>
      Your use: {figure(used.daily_used, used.daily_limit, 'today')} · {figure(used.weekly_used, used.weekly_limit, 'this week')}
      {used.state === 'over' && <> · limit reached, new messages here are paused</>}
    </p>
  )
}
