import { memo } from 'react'
import type { ChatMessageLimitView } from '../../services/api-types'
import { useChatContextView } from '../../products/work/useChatContextView'
import { openChatContextPanelEvent } from '../workspace/ChatContextSection'
import { openMessageLimitEvent } from './ChatModeMenu'
import { useMobileViewport } from '../../hooks/useMobileViewport'
import { TID } from '../../testids'

/**
 * How full the chat's context is, as a small ring beside the model (like Claude Code's status line). Neutral, amber
 * past 75%, red past 90%, the same thresholds as ContextMeter. Click opens the Context section in the side pane.
 */
export const ContextRing = memo(function ContextRing({ sessionId, busy = false }: { sessionId: string; busy?: boolean }) {
  const view = useChatContextView(sessionId, busy)
  const phone = useMobileViewport()
  const limitChip = <MessageLimitChip sessionId={sessionId} limit={view?.message_limit} />
  const used = view?.used_tokens ?? 0
  const windowTokens = view?.window_tokens ?? 0
  if (!(used > 0) || !(windowTokens > 0)) return limitChip
  const percent = Math.min(100, Math.round((used / windowTokens) * 100))
  // A phone's message box shows it only when nearly full; the + menu always says it (#6909).
  if (phone && percent <= 75) return limitChip
  const r = 5, c = 2 * Math.PI * r
  const tone = percent > 90 ? 'text-diff-del' : percent > 75 ? 'text-amber-500' : 'text-muted-foreground'
  return (<>
    {limitChip}
    <button type="button" data-testid={TID.COMPOSER_CONTEXT} data-percent={String(percent)} title={`Context ${percent}% full. Click for details.`} aria-label={`Context ${percent}% full`}
      onClick={() => window.dispatchEvent(new CustomEvent(openChatContextPanelEvent, { detail: { sessionId } }))}
      className="inline-flex items-center rounded p-0.5 hover:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
      <svg width="14" height="14" viewBox="0 0 14 14" aria-hidden="true" className={tone}>
        <circle cx="7" cy="7" r={r} fill="none" stroke="currentColor" strokeOpacity="0.25" strokeWidth="2" />
        <circle cx="7" cy="7" r={r} fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round"
          strokeDasharray={`${(Math.max(percent, 3) / 100) * c} ${c}`} transform="rotate(-90 7 7)" />
      </svg>
    </button>
  </>)
})

/**
 * Limit for each message (#4897): nothing until the message reaches 80% of its limit, then "$4.35 of $5.00 this
 * message" in amber; red "Paused at limit" when the server stopped it. Click opens the Context section.
 */
function MessageLimitChip({ sessionId, limit }: { sessionId: string; limit?: ChatMessageLimitView }) {
  const turn = limit?.turn
  if (!limit || !turn) return null
  const usdLimit = !limit.steps_only ? turn.usd_limit : 0
  const usdShare = usdLimit > 0 ? turn.usd / usdLimit : 0
  const stepShare = turn.step_limit > 0 ? turn.steps / turn.step_limit : 0
  if (!turn.paused && Math.max(usdShare, stepShare) < 0.8) return null
  const text = turn.paused ? 'Paused at limit'
    : usdShare >= stepShare ? `$${turn.usd.toFixed(2)} of $${usdLimit.toFixed(2)} this message` : `${turn.steps} of ${turn.step_limit} steps`
  return <button type="button" data-testid="message-limit-chip" title="Limit for this message. Click for details."
    onClick={() => window.dispatchEvent(new CustomEvent(openChatContextPanelEvent, { detail: { sessionId } }))}
    className={`rounded-full border px-2 text-[11px] tabular-nums ${turn.paused ? 'border-diff-del text-diff-del' : 'border-amber-500 text-amber-600 dark:text-amber-400'}`}>
    {text}
  </button>
}

/**
 * Limit for each message (#4897), on the person's latest message beside its time: "12 / 50 steps" (and "$0.40 / $5.00")
 * while it runs and after; red "Paused at 50 steps" when the server stopped it. The limit is the chat's own or the one
 * picked with ⌥↵ for this message. Click opens the chat's limit in the Mode menu.
 */
export function MessageLimitTag({ sessionId }: { sessionId: string }) {
  const limit = useChatContextView(sessionId)?.message_limit
  const turn = limit?.turn
  if (!limit || !turn) return null
  const usdLimit = !limit.steps_only ? turn.usd_limit : 0
  if (!(usdLimit > 0) && !(turn.step_limit > 0)) return null
  const text = turn.paused === 'usd' ? `Paused at $${usdLimit.toFixed(2)}`
    : turn.paused === 'steps' ? `Paused at ${turn.step_limit} steps`
      : [usdLimit > 0 ? `$${turn.usd.toFixed(2)} / $${usdLimit.toFixed(2)}` : '', turn.step_limit > 0 ? `${turn.steps} / ${turn.step_limit} steps` : ''].filter(Boolean).join(' · ')
  return <button type="button" data-testid="message-limit-tag" title={turn.once ? 'Limit for this message only.' : 'Limit for each message in this chat. Click to change it.'}
    onClick={() => window.dispatchEvent(new CustomEvent(openMessageLimitEvent, { detail: { sessionId } }))}
    className={`tabular-nums hover:underline ${turn.paused ? 'text-diff-del' : ''}`}>{text}</button>
}
