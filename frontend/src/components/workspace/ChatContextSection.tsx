import { useEffect, useRef, useState, type ReactNode } from 'react'
import { ChevronRight } from 'lucide-react'
import { useChatStore } from '../../stores/useChatStore'
import { useChatContextView } from '../../products/work/useChatContextView'
import { changeChatContext, chatHeadlineLimits, chatLimitsResetLabel, chatLimitsText, resetDate, type ChatContextChange } from '../../products/work/ChatContextItems'
import { openSubscriptionLimits } from '../../utils/subscriptionLimitsNavigation'
import { useChatMachinePlace } from '../../products/work/chatMachinePlace'
import { MachineAIAccountsModal } from '../../products/work/MachineAITools'
import { ContextMeter } from '../chat/ContextMeter'
import { formatTokens } from '../../utils/formatTokens'
import { messageLimitKey, messageLimitText, openMessageLimitEvent } from '../chat/ChatModeMenu'
import type { ChatMessageLimitView, ChatContextCost, ChatContextCostPeriod, ChatContextModelCost, ChatContextPart, ChatContextPartItem, ChatContextTokens, ChatContextView } from '../../services/api-types'
import { agentApi } from '../../services/api'
import { TID } from '../../testids'

/** Sent by the chat box chip: open the right pane's Context section for this chat ({ sessionId }). */
export const openChatContextPanelEvent = 'agentworks:open-chat-context-panel'

const usd = (value: number) => `$${value.toFixed(2)}`

const dayLabel = (iso?: string) => {
  const date = iso ? new Date(iso) : null
  return date && !Number.isNaN(date.getTime()) && date.getFullYear() > 2000 ? date.toLocaleDateString(undefined, { day: 'numeric', month: 'short' }) : ''
}

/**
 * The cost heading: what this chat costs on the app it uses now. A chat that moved apps keeps one session, so the
 * server splits its spend at the move (#3480); an estimate (subscription equivalent) is never a plain dollar figure.
 */
export function costHeading(cost: ChatContextCost): { label: string; value: string; note?: string } {
  const amount = cost.current.total_usd
  const day = dayLabel(cost.current.from)
  const since = cost.earlier ? `Cost since ${day || `the switch to ${cost.current.apps?.[0] || 'this app'}`}` : 'Cost so far'
  if (cost.basis === 'actual') return { label: since, value: usd(amount) }
  if (cost.basis === 'estimate') return { label: since, value: `about ${usd(amount)}`, note: 'Not charged: subscription equivalent' }
  return { label: `${since} (partly estimated)`, value: `about ${usd(amount)}`, note: 'Partly subscription equivalent, not charged' }
}

/**
 * The right pane's Context section for one chat (approved mockup, #3480): how full it is, what it has cost, and the
 * plan windows. Everything is the server's view (/api/chat-context); this only shows it. A chat run by a coding agent's
 * own CLI reports its total only, and says so. Opens from the chat box chip.
 */
/** The pane describes the chat the person is in; another open chat's section must not stack under it. */
export function isFocusedChat(sessionId: string, focusedSessionId?: string | null): boolean {
  return Boolean(sessionId) && sessionId === focusedSessionId
}

export function ChatContextSection({ sessionId, busy = false, enabled = true }: { sessionId: string; busy?: boolean; enabled?: boolean }) {
  const focusedSessionId = useChatStore(state => (state.activeTabId ? state.chatTabs[state.activeTabId]?.sessionId : null))
  // Only the focused chat loads its figures: an unfocused one must not poll the server.
  return isFocusedChat(sessionId, focusedSessionId) ? <FocusedChatContext sessionId={sessionId} busy={busy} enabled={enabled} /> : null
}

function FocusedChatContext({ sessionId, busy, enabled }: { sessionId: string; busy: boolean; enabled: boolean }) {
  const streaming = useChatStore(state => Boolean(state.activeTabId && state.chatTabs[state.activeTabId]?.sessionId === sessionId && state.chatTabs[state.activeTabId]?.isStreaming))
  const view = useChatContextView(sessionId, busy || streaming, enabled)
  const activeMeta = useChatStore(state => (state.activeTabId ? state.chatTabs[state.activeTabId]?.metadata : undefined))
  const { projectId, sshMachine } = useChatMachinePlace(activeMeta)
  const [machineAccountsOpen, setMachineAccountsOpen] = useState(false)
  // Closed by default at the end of the pane: its header carries the short line (size, plan use).
  const [open, setOpen] = useState(false)
  const [working, setWorking] = useState(false)
  const ref = useRef<HTMLDetailsElement>(null)
  useEffect(() => {
    const listener = (event: Event) => {
      if ((event as CustomEvent<{ sessionId?: string }>).detail?.sessionId !== sessionId) return
      setOpen(true)
      ref.current?.scrollIntoView?.({ block: 'nearest' })
    }
    window.addEventListener(openChatContextPanelEvent, listener)
    return () => window.removeEventListener(openChatContextPanelEvent, listener)
  }, [sessionId])

  const used = view?.used_tokens ?? 0
  const windowTokens = view?.window_tokens ?? 0
  if (!view || (!(used > 0) && !view.cost && !(view.limits?.length) && !view.account_spend && !view.idle_compaction)) return null
  const percent = windowTokens > 0 ? Math.min(100, Math.round((used / windowTokens) * 100)) : 0
  const act = async (change: ChatContextChange) => { if (working) return; setWorking(true); try { await changeChatContext(sessionId, change) } finally { setWorking(false) } }

  return <details ref={ref} open={open} onToggle={event => setOpen((event.target as HTMLDetailsElement).open)} data-testid="chat-context-section" data-state={open ? 'open' : 'closed'} className="group/ctx border-t border-border pt-2 first:border-t-0 first:pt-0">
    <summary data-testid={TID.CONTEXT_USAGE} data-state={open ? 'open' : 'closed'} title={collapsedContextTooltip(used, windowTokens, view.limits, view.account_billing, view.account_spend)} className="flex cursor-pointer list-none flex-col gap-0.5 py-1 text-[11px] font-medium text-muted-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring [&::-webkit-details-marker]:hidden">
      <ContextSummary used={used} windowTokens={windowTokens} limits={view.limits} accountBilling={view.account_billing} accountSpend={view.account_spend} />
    </summary>
    {open && <div className="space-y-3 pb-1 pl-1.5 pr-1 text-xs">
      {/* Approved order (owner, 22 Nov): how full, plan use, cost in one line, then the detail folded away. */}
      {used > 0 && <FullnessBlock view={view} used={used} windowTokens={windowTokens} percent={percent} working={working} onAct={act} />}
      <PlanBlock view={view} projectId={projectId} onOpenAccounts={sshMachine ? () => setMachineAccountsOpen(true) : undefined} />
      {view.cost?.current && <CostBlock cost={view.cost} />}
      {view.message_limit && <MessageLimitBlock sessionId={sessionId} limit={view.message_limit} />}
      <DetailsBlock sessionId={sessionId} view={view} used={used} />
      <SettingsBlock view={view} working={working} onAct={act} />
    </div>}
    {machineAccountsOpen && sshMachine && (
      <MachineAIAccountsModal
        server={sshMachine}
        onClose={() => setMachineAccountsOpen(false)}
        onChanged={() => window.dispatchEvent(new Event('provider-connections-changed'))}
      />
    )}
  </details>
}

function collapsedToneClass(percent: number): string {
  if (percent >= 90) return 'font-medium text-diff-del'
  if (percent >= 75) return 'font-medium text-amber-600 dark:text-amber-400'
  return ''
}

function collapsedContextTooltip(used: number, windowTokens: number, limits: ChatContextView['limits'], accountBilling?: ChatContextView['account_billing'], accountSpend?: ChatContextView['account_spend']): string {
  const apiNote = !(limits?.length) && accountBilling === 'api_key' && accountSpend && accountSpend.today_usd > 0
    ? `API key spend today ${usd(accountSpend.today_usd)}`
    : ''
  return [
    used > 0 ? `${formatTokens(used)}${windowTokens > 0 ? ` of ${formatTokens(windowTokens)}` : ''} context used` : '',
    chatLimitsText(limits) || apiNote,
  ].filter(Boolean).join(' · ')
}

/**
 * Two-row collapsed Context header (approved Option A, #7497):
 * Row 1 keeps "Context" + tokens + mini meter; Row 2 shows plan windows on the left and the tightest reset
 * ("resets in 5h" / "resets Tue") right-aligned, or "API key" / "$1.42 today" for API-key accounts.
 * Collapses cleanly to one row when no plan limits or API spend exist.
 */
export function ContextSummary({ used, windowTokens, limits, accountBilling, accountSpend, now }: { used: number; windowTokens: number; limits: ChatContextView['limits']; accountBilling?: ChatContextView['account_billing']; accountSpend?: ChatContextView['account_spend']; now?: number }) {
  const headline = chatHeadlineLimits(limits)
  const reset = chatLimitsResetLabel(limits, now)
  const showApiSpend = headline.length === 0 && accountBilling === 'api_key' && Boolean(accountSpend && accountSpend.today_usd > 0)
  const hasRow2 = headline.length > 0 || showApiSpend
  const contextPercent = windowTokens > 0 ? Math.min(100, Math.round((used / windowTokens) * 100)) : 0
  return <>
    <span className="flex w-full min-w-0 items-center gap-1.5">
      <ChevronRight aria-hidden="true" className="h-3 w-3 shrink-0 transition-transform group-open/ctx:rotate-90" />
      <span>Context</span>
      {used > 0 && <span data-testid={hasRow2 ? undefined : 'chat-context-summary'} className="ml-auto group-open/ctx:hidden flex shrink-0 items-center gap-1.5 font-normal tabular-nums">
        <span className={windowTokens > 0 ? collapsedToneClass(contextPercent) : undefined}>{formatTokens(used)}</span>
        {windowTokens > 0 && <ContextMeter decorative className="w-8 shrink-0" used={used} windowTokens={windowTokens} />}
      </span>}
    </span>
    {hasRow2 && <span data-testid="chat-context-summary" className="group-open/ctx:hidden flex w-full min-w-0 items-center justify-between gap-2 pl-[18px] text-[10.5px] font-normal tabular-nums text-muted-foreground">
      {headline.length > 0 ? <>
        <span className="flex min-w-0 items-center gap-1">
          {headline.map((limit, index) => <span key={limit.label} className="inline-flex items-center gap-1">
            {index > 0 && <span aria-hidden="true" className="opacity-55">·</span>}
            <span className={collapsedToneClass(Math.round(limit.used_percent))}>{limit.label} {Math.round(limit.used_percent)}%</span>
          </span>)}
        </span>
        {reset && <span className="shrink-0 text-[10px] text-muted-foreground">{reset}</span>}
      </> : <>
        <span>API key</span>
        <span className="shrink-0 text-[10px] text-muted-foreground">{usd(accountSpend!.today_usd)} today</span>
      </>}
    </span>}
  </>
}

const quietLink = 'text-muted-foreground underline-offset-2 hover:text-foreground hover:underline disabled:opacity-50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'

function FullnessBlock({ view, used, windowTokens, percent, working, onAct }: { view: ChatContextView; used: number; windowTokens: number; percent: number; working: boolean; onAct: (change: ChatContextChange) => void }) {
  const full = windowTokens > 0 && percent > 90
  return <div>
    <div className="flex items-baseline gap-2">
      {windowTokens > 0 && <span className="text-lg font-semibold tabular-nums">{percent}%</span>}
      <span className="text-[11px] tabular-nums text-muted-foreground">{formatTokens(used)}{windowTokens > 0 ? ` of ${formatTokens(windowTokens)} used` : ' used'}</span>
    </div>
    {windowTokens > 0 && <ContextMeter className="mt-1.5 h-2" used={used} windowTokens={windowTokens} autoCompactAt={view.auto_compact_at} />}
    {full && <p className="mt-1.5 text-[11px] text-diff-del">Almost full. This chat will compact soon so it can keep going.</p>}
    {!full && view.auto_compact_note && <p className="mt-1.5 text-[11px] text-muted-foreground">{view.auto_compact_note}</p>}
    {!full && !view.auto_compact_note && percent > 50 && view.can_compact && <p className="mt-1.5 text-[11px] text-muted-foreground">Over half full. Compact when you reach a good stopping point.</p>}
    {/* Buttons only once the chat is getting full; before that, quiet links so nothing urges an action. */}
    {view.can_compact && (percent > 50 ? <div className="mt-2 flex flex-wrap gap-1.5">
      {view.can_compact && <button type="button" disabled={working} title="Summarise this chat now, so each next step reads less." onClick={() => onAct({ action: 'compact' })} className={`rounded-md border px-2 py-1 text-xs disabled:opacity-50 ${full ? 'border-primary bg-primary text-primary-foreground' : 'border-border hover:bg-muted'}`}>Compact now</button>}
    </div> : <div className="mt-1.5 flex flex-wrap gap-x-3 text-[11px]">
      {view.can_compact && <button type="button" disabled={working} title="Summarise this chat now, so each next step reads less." onClick={() => onAct({ action: 'compact' })} className={quietLink}>Compact now</button>}
    </div>)}
  </div>
}

const tokenKinds: { key: keyof ChatContextTokens; label: string; color: string }[] = [
  { key: 'new_input', label: 'New input', color: 'bg-primary' },
  { key: 'cache_read', label: 'Read from cache', color: 'bg-emerald-500' },
  { key: 'cache_write', label: 'Written to cache', color: 'bg-amber-500' },
  { key: 'output', label: 'Output', color: 'bg-sky-500' },
  { key: 'thinking', label: 'Thinking', color: 'bg-violet-500' },
]

/** Share of all tokens; a real but tiny share reads "under 1%", never 0%. */
export function tokenShare(value: number, total: number): string {
  if (!(total > 0) || !(value > 0)) return ''
  const percent = (value / total) * 100
  return percent < 1 ? 'under 1%' : `${Math.round(percent)}%`
}

export function TokensBlock({ tokens }: { tokens: ChatContextTokens }) {
  const kinds = tokenKinds.filter(kind => tokens[kind.key] > 0)
  const total = kinds.reduce((sum, kind) => sum + tokens[kind.key], 0)
  if (!(total > 0)) return null
  return <div>
    <div className="my-1 flex h-1.5 overflow-hidden rounded-full bg-muted">{kinds.map(kind => <div key={kind.key} className={kind.color} style={{ width: `${Math.max(1, (tokens[kind.key] / total) * 100)}%` }} />)}</div>
    <ul className="space-y-0.5">{kinds.map(kind => <li key={kind.key} className="flex items-center gap-2 text-[11px] tabular-nums">
      <span aria-hidden="true" className={`h-2 w-2 shrink-0 rounded-sm ${kind.color}`} />
      <span className="min-w-0 flex-1 truncate">{kind.label}</span>
      <span className="text-muted-foreground">{formatTokens(tokens[kind.key])}</span>
      <span className="w-14 text-right text-muted-foreground">{tokenShare(tokens[kind.key], total)}</span>
    </li>)}</ul>
  </div>
}

function ModelRow({ model, showApp }: { model: ChatContextModelCost; showApp: boolean }) {
  return <details className="group/model">
    <summary className="flex cursor-pointer list-none items-center gap-2 py-0.5 text-[11px] tabular-nums [&::-webkit-details-marker]:hidden">
      <ChevronRight aria-hidden="true" className="h-3 w-3 shrink-0 text-muted-foreground transition-transform group-open/model:rotate-90" />
      <span className="min-w-0 flex-1 break-words" title={model.model}>{model.name || model.model}{showApp && model.app && <span className="text-muted-foreground"> · {model.app}</span>}</span>
      <span className="shrink-0 text-muted-foreground">{model.calls.toLocaleString()} {model.calls === 1 ? 'call' : 'calls'}</span>
      <span className="shrink-0">{usd(model.usd)}</span>
    </summary>
    <div className="pb-1 pl-5"><TokensBlock tokens={model.tokens} /></div>
  </details>
}

/** Only Claude Code counts its thinking inside output, so the pane says so rather than show no thinking at all. */
function thinkingNote(period: ChatContextCostPeriod): string {
  return period.tokens.thinking > 0 || !(period.tokens.output > 0) || !period.providers?.includes('claude-code') ? '' : 'Claude counts its thinking in output.'
}

/** "98% of input came from cache. Without it this would have cost about $857; the cache saved about $786." */
export function cacheText(period: ChatContextCostPeriod): string {
  if (!(period.cache_percent > 0)) return ''
  const saved = period.cache_saved_usd ?? 0
  const head = `${period.cache_percent}% of input came from cache`
  return saved > 0 ? `${head}. Without it this would have cost about ${usd(period.total_usd + saved)} at list prices; the cache saved about ${usd(saved)}.` : `${head}.`
}

const unpricedText = (calls: number) => calls > 0 ? `${calls.toLocaleString()} ${calls === 1 ? 'call has' : 'calls have'} no price yet and ${calls === 1 ? 'is' : 'are'} not counted.` : ''

function PeriodDetail({ period }: { period: ChatContextCostPeriod }) {
  const showApp = (period.apps ?? []).length > 1
  const notes = [cacheText(period), thinkingNote(period), unpricedText(period.unpriced_calls ?? 0)].filter(Boolean).join(' ')
  return <>
    <div>
      <h4 className="text-[11px] font-medium text-muted-foreground">Tokens</h4>
      <TokensBlock tokens={period.tokens} />
      {notes && <p className="mt-1 text-[11px] text-muted-foreground">{notes}</p>}
    </div>
    {period.models.length > 0 && <div>
      <h4 className="text-[11px] font-medium text-muted-foreground">By model</h4>
      {period.models.map(model => <ModelRow key={`${model.provider}:${model.model}`} model={model} showApp={showApp} />)}
    </div>}
  </>
}

/** The cost in one line (owner, 22 Nov: it is not charged money on a subscription, so it must not dominate). */
export function CostBlock({ cost }: { cost: ChatContextCost }) {
  const heading = costHeading(cost)
  const now = cost.current
  const about = cost.basis === 'actual' ? '' : 'about '
  const basisNote = cost.basis === 'actual' ? 'Billed' : cost.basis === 'estimate' ? 'Plan equiv.' : 'Partly plan equiv.'
  const line = [
    basisNote,
    (cost.today_usd ?? 0) > 0 ? `today ${cost.basis === 'actual' ? '' : '~'}${usd(cost.today_usd ?? 0)}` : '',
    `${now.calls.toLocaleString()} ${now.calls === 1 ? 'call' : 'calls'}`,
    now.cache_percent > 0 ? `${now.cache_percent}% cached` : '',
    now.helper_usd > 0 ? `helpers ${usd(now.helper_usd)}` : '',
  ].filter(Boolean).join(' · ')
  const lowCache = now.calls >= 4 && now.cache_percent > 0 && now.cache_percent < 55
  return <div>
    <div className="flex items-baseline gap-2 text-[11px]"><span className="min-w-0 flex-1 text-muted-foreground">{heading.label}</span><span className="shrink-0 text-xs font-medium tabular-nums">{heading.value}</span></div>
    <p className="text-[11px] tabular-nums text-muted-foreground" title={heading.note}>{line}</p>
    {lowCache && <p className="mt-0.5 text-[11px] text-amber-600 dark:text-amber-400">Low cache hit ({now.cache_percent}%) — prompt changed mid-chat.</p>}
    {cost.earlier && <p className="flex gap-2 text-[11px] tabular-nums"><span className="flex-1 text-muted-foreground">Whole chat{dayLabel(cost.earlier.from) ? ` since ${dayLabel(cost.earlier.from)}` : ''}</span><span>{about}{usd(cost.total_usd)}</span></p>}
  </div>
}

/** What fills the context and where the tokens went, folded away: most people never need it. */
function DetailsBlock({ sessionId, view, used }: { sessionId: string; view: ChatContextView; used: number }) {
  const [open, setOpen] = useState(false)
  const cost = view.cost
  const earlier = cost?.earlier
  const parts = view.parts ?? []
  const totalOnly = view.total_only && used > 0 && !parts.length
  if (!parts.length && !cost?.current && !totalOnly) return null
  return <details className="group/details" onToggle={event => setOpen((event.target as HTMLDetailsElement).open)}>
    <summary className="flex cursor-pointer list-none items-center gap-1.5 text-[11px] font-medium text-muted-foreground hover:text-foreground [&::-webkit-details-marker]:hidden">
      <ChevronRight aria-hidden="true" className="h-3 w-3 transition-transform group-open/details:rotate-90" />Details
    </summary>
    {open && <div className="space-y-3 pt-2 pl-4">
      {parts.length > 0 && <PartsBlock sessionId={sessionId} parts={parts} />}
      {totalOnly && <p className="text-[11px] text-muted-foreground">This chat runs in a coding agent's own app, which reports its total but not what fills it.</p>}
      {cost?.current && <PeriodDetail period={cost.current} />}
      {earlier && <details className="group/earlier border-t border-border pt-2">
        <summary className="flex cursor-pointer list-none items-start gap-1.5 text-[11px] text-muted-foreground [&::-webkit-details-marker]:hidden">
          <ChevronRight aria-hidden="true" className="mt-0.5 h-3 w-3 shrink-0 transition-transform group-open/earlier:rotate-90" />
          <span className="min-w-0 flex-1 break-words">Before the switch: {(earlier.apps ?? []).join(', ')}{dayLabel(earlier.from) && `, ${dayLabel(earlier.from)} – ${dayLabel(earlier.to)}`}</span>
          <span className="shrink-0 tabular-nums">{usd(earlier.total_usd)}</span>
        </summary>
        <div className="space-y-3 pt-2 pl-4"><PeriodDetail period={earlier} /></div>
      </details>}
    </div>}
  </details>
}

/** Limit for each message (#4897): what this message used against it; the chat's own is in the Mode menu, ⌥↵ sets one for a single message. */
export function MessageLimitBlock({ sessionId, limit }: { sessionId: string; limit: ChatMessageLimitView }) {
  const turn = limit.turn
  const meter = (label: string, used: number, max: number, text: string) => {
    const percent = Math.min(100, Math.round((used / max) * 100))
    const tone = percent >= 100 ? 'bg-diff-del' : percent >= 80 ? 'bg-amber-500' : 'bg-primary'
    return <div>
      <div className="flex gap-2 text-[11px]"><span className="flex-1 text-muted-foreground">{label}</span><span className="tabular-nums">{text}</span></div>
      <div className="mt-1 h-1.5 overflow-hidden rounded-full bg-muted"><div className={`h-full ${tone}`} style={{ width: `${percent}%` }} /></div>
    </div>
  }
  const none = messageLimitText(limit) === 'None'
  const usdLimit = turn && !limit.steps_only ? turn.usd_limit : 0
  const turnLimited = Boolean(turn && (usdLimit > 0 || turn.step_limit > 0))
  const openEditor = () => window.dispatchEvent(new CustomEvent(openMessageLimitEvent, { detail: { sessionId } }))
  if (none && !turnLimited) {
    return <div className="flex items-baseline gap-2 text-[11px]" data-testid="chat-message-limit-block" title={`Each reply runs until it finishes or you stop it. ${messageLimitKey} sends one message with a limit.`}>
      <span className="min-w-0 flex-1 text-muted-foreground">Limit per message: <span className="text-foreground">None</span></span>
      <button type="button" className="shrink-0 text-[11px] text-primary hover:underline" onClick={openEditor}>Set</button>
    </div>
  }
  return <div className="space-y-1.5" data-testid="chat-message-limit-block">
    <div className="flex items-baseline gap-2 text-[11px]">
      <span className="min-w-0 flex-1 text-muted-foreground">Limit per message</span>
      <button type="button" className="shrink-0 text-[11px] text-primary hover:underline" onClick={openEditor}>{none ? 'Set' : `${messageLimitText(limit)} · Change`}</button>
    </div>
    {turn?.once && <p className="text-[11px] text-muted-foreground">This message has its own limit ({messageLimitKey}).</p>}
    {turn && usdLimit > 0 && meter('This message', turn.usd, usdLimit, `$${turn.usd.toFixed(2)} of $${usdLimit.toFixed(2)}`)}
    {turn && turn.step_limit > 0 && meter('Steps this message', turn.steps, turn.step_limit, `${turn.steps} of ${turn.step_limit}`)}
    {turn?.paused && <p className="text-[11px] text-diff-del">Paused at the {turn.paused === 'usd' ? 'spending' : 'step'} limit. Send a message to continue; the count starts again.</p>}
  </div>
}

/** Concise inline status for the folded Compacting disclosure ("Idle on · 400K on", "Idle on", "Idle off"). */
export function compactingSummary(view: Pick<ChatContextView, 'idle_compaction' | 'compact_early'>): string {
  return [
    view.idle_compaction ? (view.idle_compaction.on ? 'Idle on' : 'Idle off') : '',
    view.compact_early ? (view.compact_early.on ? '400K on' : '400K off') : '',
  ].filter(Boolean).join(' · ')
}

/** The chat's compact switches, folded at the bottom of the panel so nothing clips on shorter screens (#7100). */
export function SettingsBlock({ view, working, onAct }: { view: ChatContextView; working: boolean; onAct: (change: ChatContextChange) => void }) {
  if (!view.idle_compaction && !view.compact_early) return null
  const summary = compactingSummary(view)
  const row = (label: string, on: boolean, hint: string | undefined, change: ChatContextChange) => <label className="flex cursor-pointer items-start gap-2 text-[11px]" title={hint}>
    <input type="checkbox" className="mt-0.5 accent-primary" checked={on} disabled={working} onChange={() => onAct(change)} />
    <span className="min-w-0 flex-1"><span>{label}</span>{hint && <span className="block text-muted-foreground">{hint}</span>}</span>
  </label>
  return <details className="group/compact" data-testid="chat-compacting-section">
    <summary className="flex cursor-pointer list-none items-center gap-1.5 text-[11px] font-medium text-muted-foreground hover:text-foreground [&::-webkit-details-marker]:hidden">
      <ChevronRight aria-hidden="true" className="h-3 w-3 transition-transform group-open/compact:rotate-90" />
      <span>Compacting</span>
      {summary && <span className="ml-auto font-normal text-[10.5px] text-muted-foreground">{summary}</span>}
    </summary>
    <div className="space-y-2 pt-2 pl-4">
      {view.idle_compaction && row('Auto-compact when idle', view.idle_compaction.on, view.idle_compaction_hint, { idle_compaction: !view.idle_compaction.on })}
      {view.compact_early && row('Compact at 400K', view.compact_early.on, view.compact_early_hint, { compact_early: !view.compact_early.on })}
    </div>
  </details>
}

/** The account's plan windows (or API key spend for BYOK/API-key accounts), plus links to accounts and usage history. */
export function PlanBlock({ view, projectId, onOpenAccounts }: { view: ChatContextView; projectId: string; onOpenAccounts?: () => void }) {
  const limits = view.limits ?? []
  const link = 'text-[11px] text-primary hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'
  const isApiKey = view.account_billing === 'api_key' && !limits.length
  return <div>
    <div className="mb-1 flex items-baseline justify-between gap-2 text-[11px]">
      <h4 className="shrink-0 font-medium text-muted-foreground">{isApiKey ? 'API key spend' : 'Your plan'}</h4>
      {view.account_label && <span className="min-w-0 truncate text-[10.5px] text-muted-foreground" title={view.account_label}>{view.account_label}</span>}
    </div>
    {isApiKey ? (
      view.account_spend
        ? <p className="text-[11px] tabular-nums text-muted-foreground">Today {usd(view.account_spend.today_usd)} · This week {usd(view.account_spend.week_usd)}{view.account_spend.own_share ? ' (your share)' : ''}</p>
        : <p className="text-[11px] text-muted-foreground">{view.limits_note || 'Billed per token on this API key.'}</p>
    ) : <>
      {limits.map(limit => {
        const value = Math.round(limit.used_percent)
        const resets = resetDate(limit.resets_at)
        const barTone = value >= 90 || limit.pace_tone === 'hot' ? 'bg-diff-del' : value >= 75 || limit.pace_tone === 'fast' ? 'bg-amber-500' : 'bg-muted-foreground/60'
        const paceClass = limit.pace_tone === 'hot'
          ? 'bg-diff-del/15 text-diff-del'
          : 'bg-amber-500/15 text-amber-700 dark:text-amber-400'
        return <div key={limit.label} className="mb-1.5 last-of-type:mb-0 text-[11px] tabular-nums">
          <div className="flex items-baseline gap-2">
            <span className="min-w-8 shrink-0 font-medium">{limit.label}</span>
            <span className="min-w-0 flex-1 text-muted-foreground">
              {value}%{resets ? ` · resets ${resets}` : ' used'}
              {limit.pace_label && <span className={`ml-1 inline-block rounded-full px-1.5 text-[10px] font-medium leading-[1.35] ${paceClass}`}>{limit.pace_label}</span>}
            </span>
          </div>
          <div className="mt-0.5 h-1 overflow-hidden rounded-full bg-muted"><div className={`h-1 rounded-full ${barTone}`} style={{ width: `${Math.min(100, Math.max(0, value))}%` }} /></div>
        </div>
      })}
      {!limits.length && <p className="text-[11px] text-muted-foreground">{view.limits_note || 'This account has not reported its plan use yet.'}</p>}
    </>}
    <div className="mt-1.5 flex flex-wrap gap-x-3">
      <button type="button" className={link} onClick={onOpenAccounts ?? openSubscriptionLimits}>All accounts and usage</button>
      {projectId && <button type="button" className={link} onClick={() => window.dispatchEvent(new CustomEvent('agentworks:open-chat-usage', { detail: { projectId } }))}>Usage history</button>}
    </div>
  </div>
}

/** What fills the context, as an estimate: the model reports one total, so each part is sized from the prompt. */
export function PartsBlock({ parts, sessionId }: { parts: ChatContextPart[]; sessionId?: string }) {
  const total = parts.reduce((sum, part) => sum + part.tokens, 0)
  return <div>
    <h4 className="mb-0.5 text-[11px] font-medium text-muted-foreground">What fills it (estimate)</h4>
    <ul className="space-y-1">{parts.map(part => {
      const row = <>
        <div className="flex gap-2"><span className="min-w-0 flex-1 break-words">{part.label}</span><span className="text-muted-foreground">about {formatTokens(part.tokens)}</span></div>
        <div className="mt-0.5 h-1 rounded-full bg-muted"><div className={`h-1 rounded-full ${part.note ? 'bg-amber-500' : 'bg-primary/60'}`} style={{ width: `${total > 0 ? Math.max(2, Math.round((part.tokens / total) * 100)) : 0}%` }} /></div>
      </>
      return <li key={part.key} className="text-[11px] tabular-nums">
        {part.openable && sessionId
          ? <OpenablePartRow sessionId={sessionId} partKey={part.key} row={row} />
          : row}
        {part.note && <p className="mt-0.5 text-amber-600 dark:text-amber-400">{part.note}</p>}
      </li>
    })}</ul>
  </div>
}

/** Keeps PartItems unmounted until the person opens the part, so closed rows never fetch transcripts. */
function OpenablePartRow({ sessionId, partKey, row }: { sessionId: string; partKey: string; row: ReactNode }) {
  const [open, setOpen] = useState(false)
  return <details className="group/part" onToggle={event => setOpen((event.target as HTMLDetailsElement).open)}>
    <summary className="cursor-pointer list-none rounded hover:bg-muted/60 [&::-webkit-details-marker]:hidden" title="Show what this is made of">{row}</summary>
    {open && <PartItems sessionId={sessionId} partKey={partKey} />}
  </details>
}

/** The items behind one part, read when the part is opened: each with its size, and its text one click further. */
function PartItems({ sessionId, partKey }: { sessionId: string; partKey: string }) {
  const [state, setState] = useState<{ items?: ChatContextPartItem[]; note?: string; error?: string }>({})
  useEffect(() => {
    let cancelled = false
    agentApi.getChatContextPart(sessionId, partKey)
      .then(result => { if (!cancelled) setState({ items: result.items, note: result.note }) })
      .catch((error: { response?: { data?: { error?: string } } }) => { if (!cancelled) setState({ error: error?.response?.data?.error || 'Could not read this part. Try again in a moment.' }) })
    return () => { cancelled = true }
  }, [sessionId, partKey])
  if (state.error) return <p className="mt-1 pl-2 text-muted-foreground">{state.error}</p>
  if (!state.items) return <p role="status" className="mt-1 pl-2 text-muted-foreground">Reading…</p>
  if (!state.items.length) return <p className="mt-1 pl-2 text-muted-foreground">{state.note || 'Nothing saved for this part.'}</p>
  return <ul className="mt-1 space-y-0.5 border-l border-border pl-2">{state.items.map((item, index) => <li key={`${item.label}:${index}`}>
    <details className="group/item">
      <summary className="flex cursor-pointer list-none gap-2 rounded hover:bg-muted/60 [&::-webkit-details-marker]:hidden">
        <ChevronRight aria-hidden="true" className="mt-0.5 h-3 w-3 shrink-0 text-muted-foreground transition-transform group-open/item:rotate-90" />
        <span className="min-w-0 flex-1 break-words">{item.label}{(item.count ?? 0) > 1 && <span className="text-muted-foreground"> ×{item.count}</span>}</span>
        <span className="text-muted-foreground">about {formatTokens(item.tokens)}</span>
      </summary>
      <pre className="mt-1 max-h-64 overflow-auto whitespace-pre-wrap break-words rounded bg-muted/50 p-2 font-mono text-[10px] leading-snug text-foreground">{item.text}</pre>
    </details>
  </li>)}</ul>
}
