import { useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { ListChecks, X } from 'lucide-react'
import { useChatStore } from '../../stores/useChatStore'
import { agentApi } from '../../services/api'
import { chatSessionRuntime } from '../../utils/chatSessionInfo'
import { canFallbackParseNextSteps, currentNextStepsEvent, nextStepsOf, type NextOption, type NextSteps } from '../../utils/nextSteps'
import { recordNextCardDiagnostic } from '../../utils/chatDeliveryTelemetry'
import { TID } from '../../testids'

// Summary and next steps (owner, 26 Nov, like Claude Desktop): the agent's last reply ended with a short summary, one
// question and two or three answers. The backend is the single source of truth for parsing, active state and
// dismissals (runtime_state.next_card, #7443) so the left-menu "Pick" badge and this card can never disagree.
// Shown after that reply in the chat, scrolling with it (not pinned to the message box), until the person sends a
// message or dismisses it. While the box is empty the first answer also goes with Cmd+Enter (ChatInput).

const OPTIMISTIC_DISMISS_TTL_MS = 10_000
type OptimisticDismiss = { eventId?: string; until: number }

const optimisticallyDismissed = new Map<string, OptimisticDismiss>()
// Fallback-only dismissals (for unupgraded Macs / offline relay caches where backend dismissal cannot persist yet).
const fallbackDismissed = new Map<string, string>()
const dismissListeners = new Set<() => void>()
const notifyDismissListeners = () => dismissListeners.forEach(listener => listener())
const subscribeDismissListeners = (listener: () => void) => {
  dismissListeners.add(listener)
  return () => { dismissListeners.delete(listener) }
}

function isOptimisticallyDismissed(session: string | null, eventId?: string): boolean {
  if (!session) return false
  const entry = optimisticallyDismissed.get(session)
  if (!entry) return false
  if (Date.now() > entry.until) {
    optimisticallyDismissed.delete(session)
    return false
  }
  return !eventId || !entry.eventId || entry.eventId === eventId
}

/** Test helper to clear any in-flight optimistic next-card dismissals. */
export function resetDismissedNextStepsForTest(): void {
  optimisticallyDismissed.clear()
  fallbackDismissed.clear()
  notifyDismissListeners()
}

/** Optimistically clears the session's next card across store caches while the backend dismiss request is in flight. */
export function clearSessionNextCard(session: string, eventId?: string): void {
  optimisticallyDismissed.set(session, { eventId, until: Date.now() + OPTIMISTIC_DISMISS_TTL_MS })
  if (eventId) fallbackDismissed.set(session, eventId)
  notifyDismissListeners()
  const getState = (useChatStore as unknown as {
    getState?: () => {
      activeSessionsCache?: Array<{ session_id: string; runtime_state?: { next_card?: unknown; next_card_waiting?: boolean; waiting_for_user?: boolean; forward_at?: string; forward_parent?: string; observed_at?: string } }>
      elsewhereSessions?: Record<string, { session_id: string; runtime_state?: { next_card?: unknown; next_card_waiting?: boolean; waiting_for_user?: boolean; forward_at?: string; forward_parent?: string; observed_at?: string } }>
      sessionRuntimeStates?: Record<string, { next_card?: unknown; next_card_waiting?: boolean; waiting_for_user?: boolean; forward_at?: string; forward_parent?: string; observed_at?: string }>
    }
  }).getState
  const setState = (useChatStore as unknown as { setState?: (partial: Record<string, unknown>) => void }).setState
  if (typeof getState !== 'function' || typeof setState !== 'function') return
  const state = getState()
  if (!state) return
  const nowIso = new Date().toISOString()
  const clearRt = <T extends { next_card?: unknown; next_card_waiting?: boolean; waiting_for_user?: boolean; forward_at?: string; forward_parent?: string; observed_at?: string }>(rt: T): T => ({
    ...rt,
    next_card: undefined,
    next_card_waiting: false,
    observed_at: nowIso,
    ...(rt.waiting_for_user ? {} : { forward_at: undefined, forward_parent: undefined }),
  })
  const patch: Record<string, unknown> = {}
  if (Array.isArray(state.activeSessionsCache)) {
    const idx = state.activeSessionsCache.findIndex(s => s.session_id === session)
    if (idx >= 0 && state.activeSessionsCache[idx].runtime_state) {
      const nextSessions = state.activeSessionsCache.slice()
      nextSessions[idx] = { ...nextSessions[idx], runtime_state: clearRt(nextSessions[idx].runtime_state!) }
      patch.activeSessionsCache = nextSessions
    }
  }
  if (state.elsewhereSessions?.[session]?.runtime_state) {
    patch.elsewhereSessions = {
      ...state.elsewhereSessions,
      [session]: { ...state.elsewhereSessions[session], runtime_state: clearRt(state.elsewhereSessions[session].runtime_state!) },
    }
  }
  if (state.sessionRuntimeStates?.[session]) {
    patch.sessionRuntimeStates = {
      ...state.sessionRuntimeStates,
      [session]: clearRt(state.sessionRuntimeStates[session]),
    }
  }
  if (Object.keys(patch).length > 0) setState(patch)
}

export function useNextSteps(session: string | null, available: boolean) {
  const runtimeState = useChatStore(state => (session ? chatSessionRuntime(state, session) : undefined))
  const backendCard = runtimeState?.next_card
  const allowFallback = canFallbackParseNextSteps(session, runtimeState)
  const fallbackEvent = useChatStore(state => (session && allowFallback ? currentNextStepsEvent(state.tabEvents?.[session]) : undefined))
  const fallbackSteps = useMemo(() => (allowFallback ? nextStepsOf(fallbackEvent) : undefined), [allowFallback, fallbackEvent])
  const eventId = backendCard?.event_id || fallbackEvent?.id
  const optimisticKey = useSyncExternalStore(
    subscribeDismissListeners,
    () => (session ? `${optimisticallyDismissed.get(session)?.eventId ?? (optimisticallyDismissed.has(session) ? '*' : '')}|${fallbackDismissed.get(session) ?? ''}` : ''),
    () => '',
  )
  const dismissed = Boolean(optimisticKey) && (
    isOptimisticallyDismissed(session, eventId)
    || Boolean(!backendCard && session && eventId && fallbackDismissed.get(session) === eventId)
  )
  const steps = useMemo<NextSteps | undefined>(() => {
    if (!available || dismissed) return undefined
    if (backendCard && backendCard.question && backendCard.options?.length) {
      return {
        summary: backendCard.summary || '',
        question: backendCard.question,
        options: backendCard.options,
        ...(backendCard.for ? { for: backendCard.for } : {}),
      }
    }
    return fallbackSteps
  }, [available, dismissed, backendCard, fallbackSteps])
  const clear = useCallback(() => {
    if (!session) return
    clearSessionNextCard(session, eventId)
  }, [session, eventId])
  const dismiss = useCallback(() => {
    if (!session) return
    clearSessionNextCard(session, eventId)
    void agentApi.forwardWorkerQuestion(session, 'next-card', 'dismiss').catch(() => {})
  }, [session, eventId])
  return { steps, dismiss, clear }
}

// Where each chat's card goes: the transcript's footer, inside the scroller, after the last reply.
const slots = new Map<string, HTMLElement>()
const slotListeners = new Set<() => void>()
const notifySlots = () => slotListeners.forEach(listener => listener())
const subscribeSlots = (listener: () => void) => { slotListeners.add(listener); return () => { slotListeners.delete(listener) } }

/** The place in the transcript (its footer, inside the scroller) where this chat's card is shown. */
export function NextStepsSlotHost({ slotId }: { slotId: string }) {
  const mine = useRef<HTMLElement | null>(null)
  const register = useCallback((el: HTMLDivElement | null) => {
    if (el) { mine.current = el; slots.set(slotId, el) }
    else if (mine.current && slots.get(slotId) === mine.current) { slots.delete(slotId); mine.current = null }
    notifySlots()
  }, [slotId])
  return <div ref={register} data-next-steps-slot={slotId} className="px-3 empty:hidden" />
}

/** Shows the card after the last reply (the transcript's slot for this chat); with no connected slot on screen, above the message box. */
export function NextStepsSlot({ tabId, sessionId, children }: { tabId: string; sessionId?: string | null; children: ReactNode }) {
  const host = useSyncExternalStore(subscribeSlots, () => {
    const el = slots.get(tabId) ?? null
    return el && el.isConnected ? el : null
  })
  useEffect(() => {
    const raw = slots.get(tabId) ?? null
    if (raw && !raw.isConnected) {
      slots.delete(tabId)
      notifySlots()
      if (sessionId) recordNextCardDiagnostic(sessionId, tabId, 'slot_issue', 'detached_slot', 'fallback=inline')
      return
    }
    if (!sessionId || !host || typeof window === 'undefined') return
    const raf = window.requestAnimationFrame(() => {
      if (!host.isConnected) {
        recordNextCardDiagnostic(sessionId, tabId, 'slot_issue', 'detached_after_mount', 'connected=false')
        return
      }
      const rect = host.getBoundingClientRect()
      if (rect.height <= 0) {
        recordNextCardDiagnostic(sessionId, tabId, 'slot_issue', 'zero_height', `w=${Math.round(rect.width)} h=${Math.round(rect.height)} top=${Math.round(rect.top)}`)
      } else if (rect.top >= window.innerHeight) {
        recordNextCardDiagnostic(sessionId, tabId, 'slot_issue', 'below_fold', `top=${Math.round(rect.top)} vh=${Math.round(window.innerHeight)} h=${Math.round(rect.height)}`)
      }
    })
    return () => window.cancelAnimationFrame(raf)
  }, [tabId, sessionId, host])
  return host && host.isConnected ? createPortal(children, host) : <>{children}</>
}

const isMac = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform || navigator.userAgent || '')

/** How an answer goes from this chat: as a goal or a plan where the chat's app has one, else as its plain text. */
export function nextOptionMode(option: NextOption, modes: { goal?: boolean; plan?: boolean }): 'goal' | 'plan' | undefined {
  if (option.goal && modes.goal) return 'goal'
  if (option.plan && modes.plan) return 'plan'
}

export function NextStepsCard({ steps, onPick, onDismiss, onTurnOff, onTurnOn, shortcut = true, modes = {}, footer }: { steps: NextSteps; shortcut?: boolean; modes?: { goal?: boolean; plan?: boolean }; footer?: ReactNode; onPick: (option: NextOption) => void; onDismiss?: () => void; onTurnOff?: () => void; onTurnOn?: () => void }) {
  const [off, setOff] = useState(false)
  // Do not call scrollIntoView({ behavior: 'smooth' }) on mount: the card lives
  // inside Virtuoso's footer (where useTranscriptScroll already tracks footer
  // height changes) or pinned above the composer. Smooth-scrolling on mount
  // fights Virtuoso's initialTopMostItemIndex when opening a large chat.
  // Owner, 26 Nov: after Turn off, say briefly where it turns back on (with Undo), then hide.
  const dismissRef = useRef(onDismiss)
  dismissRef.current = onDismiss
  useEffect(() => {
    if (!off) return
    const timer = window.setTimeout(() => dismissRef.current?.(), 6000)
    return () => window.clearTimeout(timer)
  }, [off])
  if (off) return <p role="status" data-testid="next-steps-off-note" className="my-3 flex flex-wrap items-center gap-x-2 px-1 text-xs text-muted-foreground">
    <span>Next steps are off for this chat. Turn them back on in the mode menu › Replies.</span>
    {onTurnOn && <button type="button" onClick={() => { setOff(false); onTurnOn() }} data-testid="next-steps-undo-off"
      className="rounded px-1 text-foreground underline-offset-2 hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">Undo</button>}
  </p>
  return <section aria-label="Summary and next steps" data-testid={TID.NEXT_STEPS_CARD} data-theme-surface="next-card"
    className="my-3 rounded-xl border border-border bg-background px-3.5 py-3 text-sm shadow-sm">
    <div className="flex items-start gap-2">
      <div className="min-w-0 flex-1 space-y-2">
        {steps.summary && <p className="text-[13px] leading-5 text-muted-foreground" data-testid="next-steps-summary">{steps.summary}</p>}
        <p className="font-medium text-foreground">{steps.question}</p>
        {steps.for && <p className="text-[12px] text-muted-foreground" data-testid="next-steps-for">Asked {steps.for}, waiting for their answer.</p>}
      </div>
      {onDismiss && <button type="button" onClick={onDismiss} aria-label="Dismiss" title="Dismiss"
        className="shrink-0 rounded p-0.5 text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
        <X className="h-4 w-4" aria-hidden="true" />
      </button>}
    </div>
    <div className="mt-2.5 flex flex-wrap gap-2">
      {steps.options.map((option, index) => {
        const first = index === 0 && shortcut
        const mode = nextOptionMode(option, modes)
        const key = first && <kbd aria-hidden="true" className={`rounded border px-1 text-[10px] leading-4 ${mode === 'plan' ? 'border-border' : mode === 'goal' ? 'border-current/30' : 'border-background/30'}`}>{isMac ? '⌘↵' : 'Ctrl↵'}</kbd>
        const focus = 'focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'
        // A goal or a plan (owner, 28 Nov): the button names the mode and shows the objective under it.
        if (mode) {
          const objective = mode === 'goal' ? option.goal! : option.plan!
          const look = mode === 'goal'
            ? (first ? 'border-success bg-success text-success-foreground hover:bg-success/90' : 'border-success/40 bg-success/10 text-success hover:bg-success/15')
            : 'border-border bg-background text-foreground hover:bg-muted'
          return <button key={`${mode}:${objective}`} type="button" onClick={() => onPick(option)} data-testid={TID.NEXT_STEPS_OPTION} data-index={String(index)} data-mode={mode}
            title={`${mode === 'goal' ? 'Start as a goal' : 'Plan first'}: ${objective}${first ? ` (${isMac ? '⌘' : 'Ctrl'}+Enter)` : ''}`}
            className={`inline-flex min-w-0 max-w-[22rem] flex-col items-start gap-px rounded-lg border px-3 py-1.5 text-left text-[13px] ${look} ${focus}`}>
            <span className="inline-flex items-center gap-1.5 font-semibold">
              {mode === 'goal' ? <span aria-hidden="true">🎯</span> : <ListChecks className="h-3.5 w-3.5" aria-hidden="true" />}
              {mode === 'goal' ? 'Start as goal' : 'Plan first'}{key}
            </span>
            <span className="max-w-full truncate text-[11.5px] opacity-80">{objective}</span>
          </button>
        }
        return <button key={option.text} type="button" onClick={() => onPick(option)} data-testid={TID.NEXT_STEPS_OPTION} data-index={String(index)}
          title={first ? `Send "${option.text}" (${isMac ? '⌘' : 'Ctrl'}+Enter)` : `Send "${option.text}"`}
          className={`inline-flex max-w-full items-center gap-1.5 rounded-lg px-3 py-1.5 text-[13px] ${focus} ${first ? 'bg-foreground text-background hover:bg-foreground/90' : 'bg-muted text-foreground hover:bg-muted/70'}`}>
          <span className="truncate">{option.text}</span>
          {key}
        </button>
      })}
      {/* Owner, 26 Nov: a quiet "Turn off" on the answers' row; where it turns back on is in its tooltip. */}
      {onTurnOff && <button type="button" onClick={() => { setOff(true); onTurnOff() }} data-testid="next-steps-turn-off"
        title="Stop these cards in this chat. Turn them back on in the mode menu › Replies."
        className="ml-auto self-end rounded px-1 text-[11px] text-muted-foreground/70 hover:text-foreground hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">Turn off</button>}
    </div>
    {footer}
  </section>
}
