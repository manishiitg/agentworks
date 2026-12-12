import { useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { ListChecks, X } from 'lucide-react'
import { useChatStore } from '../../stores/useChatStore'
import { agentApi } from '../../services/api'
import { currentNextStepsEvent, nextStepsOf, type NextOption, type NextSteps } from '../../utils/nextSteps'
import { recordNextCardDiagnostic } from '../../utils/chatDeliveryTelemetry'
import { TID } from '../../testids'

// Summary and next steps (owner, 26 Nov, like Claude Desktop): the agent's last reply ended with a short summary, one
// question and two or three answers. Shown after that reply in the chat, scrolling with it like Claude Desktop's (owner,
// 26 Nov: not pinned to the message box), until the person sends a message or dismisses it. Dismissals persist per
// session in localStorage so switching chats or reloading never brings a dismissed card back (#7338). While the box is empty the first answer also goes with Cmd+Enter (ChatInput); typing only drops that shortcut.

const DISMISSED_STORAGE_KEY = 'agentworks-dismissed-next-steps-v1'
const DISMISSED_MAX_SESSIONS = 200

type DismissedEntry = { id?: string; sig: string }

let dismissedMap: Record<string, DismissedEntry> | null = null
const dismissedListeners = new Set<() => void>()

function loadDismissedMap(): Record<string, DismissedEntry> {
  if (dismissedMap) return dismissedMap
  dismissedMap = {}
  try {
    const raw = typeof window !== 'undefined' ? window.localStorage.getItem(DISMISSED_STORAGE_KEY) : null
    if (raw) {
      const parsed = JSON.parse(raw) as unknown
      if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
        for (const [session, entry] of Object.entries(parsed as Record<string, unknown>)) {
          if (entry && typeof entry === 'object' && typeof (entry as DismissedEntry).sig === 'string') {
            dismissedMap[session] = {
              id: typeof (entry as DismissedEntry).id === 'string' ? (entry as DismissedEntry).id : undefined,
              sig: (entry as DismissedEntry).sig,
            }
          }
        }
      }
    }
  } catch {
    dismissedMap = {}
  }
  return dismissedMap
}

function saveDismissedMap(next: Record<string, DismissedEntry>): void {
  const keys = Object.keys(next)
  if (keys.length > DISMISSED_MAX_SESSIONS) {
    const trimmed: Record<string, DismissedEntry> = {}
    for (const key of keys.slice(keys.length - DISMISSED_MAX_SESSIONS)) {
      trimmed[key] = next[key]
    }
    dismissedMap = trimmed
  } else {
    dismissedMap = next
  }
  try {
    if (typeof window !== 'undefined') {
      window.localStorage.setItem(DISMISSED_STORAGE_KEY, JSON.stringify(dismissedMap))
    }
  } catch {
    // Storage full or unavailable; in-memory map still prevents reappearing on chat switch.
  }
  dismissedListeners.forEach(listener => listener())
}

function subscribeDismissed(listener: () => void): () => void {
  dismissedListeners.add(listener)
  return () => { dismissedListeners.delete(listener) }
}

function nextStepsSignature(steps: NextSteps): string {
  return `${steps.summary}\0${steps.question}\0${steps.options.map(o => `${o.text}|${o.goal || ''}|${o.plan || ''}`).join('\0')}`
}

/** Test helper to reset persisted next-steps dismissals. */
export function resetDismissedNextStepsForTest(): void {
  dismissedMap = null
  try {
    if (typeof window !== 'undefined') window.localStorage.removeItem(DISMISSED_STORAGE_KEY)
  } catch {
    // Ignore in non-browser environments.
  }
  dismissedListeners.forEach(listener => listener())
}

function clearSessionNextCardWaiting(session: string): void {
  const getState = (useChatStore as unknown as { getState?: () => { activeSessionsCache?: Array<{ session_id: string; runtime_state?: { next_card_waiting?: boolean; waiting_for_user?: boolean; forward_at?: string; forward_parent?: string } }> } }).getState
  const setState = (useChatStore as unknown as { setState?: (partial: Record<string, unknown>) => void }).setState
  if (typeof getState !== 'function' || typeof setState !== 'function') return
  const sessions = getState()?.activeSessionsCache
  if (!Array.isArray(sessions)) return
  const idx = sessions.findIndex(s => s.session_id === session)
  if (idx < 0) return
  const existing = sessions[idx]
  const rt = existing.runtime_state
  if (!rt?.next_card_waiting && (rt?.waiting_for_user || !rt?.forward_at)) return
  const nextSessions = sessions.slice()
  nextSessions[idx] = {
    ...existing,
    runtime_state: {
      ...rt,
      next_card_waiting: false,
      ...(rt?.waiting_for_user ? {} : { forward_at: undefined, forward_parent: undefined }),
    },
  }
  setState({ activeSessionsCache: nextSessions })
}

/** True when this session's currently loaded next-steps reply has already been dismissed by the user (#7344). */
export function useIsNextStepsDismissed(session: string | null): boolean {
  const event = useChatStore(state => (session ? currentNextStepsEvent(state.tabEvents?.[session]) : undefined))
  const dismissed = useSyncExternalStore(
    subscribeDismissed,
    () => (session ? loadDismissedMap()[session] : undefined),
    () => undefined,
  )
  return useMemo(() => {
    if (!dismissed || !session || !event) return false
    const steps = nextStepsOf(event)
    if (!steps) return false
    return dismissed.id === event.id || dismissed.sig === nextStepsSignature(steps)
  }, [dismissed, session, event])
}

export function useNextSteps(session: string | null, available: boolean) {
  const event = useChatStore(state => (session ? currentNextStepsEvent(state.tabEvents?.[session]) : undefined))
  const steps = useMemo(() => nextStepsOf(event), [event])
  const dismissed = useSyncExternalStore(
    subscribeDismissed,
    () => (session ? loadDismissedMap()[session] : undefined),
    () => undefined,
  )
  const sig = useMemo(() => (steps ? nextStepsSignature(steps) : ''), [steps])
  const isDismissed = Boolean(dismissed && event && steps && (dismissed.id === event.id || dismissed.sig === sig))
  const shown = available && event && steps && !isDismissed ? steps : undefined
  const dismiss = useCallback(() => {
    if (!session || !event || !steps) return
    const current = loadDismissedMap()
    saveDismissedMap({ ...current, [session]: { id: event.id, sig: nextStepsSignature(steps) } })
    clearSessionNextCardWaiting(session)
    void agentApi.forwardWorkerQuestion(session, 'next-card', 'dismiss').catch(() => {})
  }, [session, event, steps])
  return { steps: shown, dismiss, dismissed: isDismissed }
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
    if (!sessionId || typeof window === 'undefined') return
    if (!host) {
      recordNextCardDiagnostic(sessionId, tabId, 'slot_issue', 'no_slot_host', 'fallback=inline')
      return
    }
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

export function NextStepsCard({ steps, onPick, onDismiss, onTurnOff, onTurnOn, shortcut = true, modes = {}, footer }: { steps: NextSteps; shortcut?: boolean; modes?: { goal?: boolean; plan?: boolean }; footer?: ReactNode; onPick: (option: NextOption) => void; onDismiss: () => void; onTurnOff?: () => void; onTurnOn?: () => void }) {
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
    const timer = window.setTimeout(() => dismissRef.current(), 6000)
    return () => window.clearTimeout(timer)
  }, [off])
  if (off) return <p role="status" data-testid="next-steps-off-note" className="my-3 flex flex-wrap items-center gap-x-2 px-1 text-xs text-muted-foreground">
    <span>Next steps are off for this chat. Turn them back on in the mode menu › Replies.</span>
    {onTurnOn && <button type="button" onClick={() => { setOff(false); onTurnOn() }} data-testid="next-steps-undo-off"
      className="rounded px-1 text-foreground underline-offset-2 hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">Undo</button>}
  </p>
  return <section aria-label="Summary and next steps" data-testid={TID.NEXT_STEPS_CARD}
    className="my-3 rounded-xl border border-border bg-background px-3.5 py-3 text-sm shadow-sm">
    <div className="flex items-start gap-2">
      <div className="min-w-0 flex-1 space-y-2">
        {steps.summary && <p className="text-[13px] leading-5 text-muted-foreground" data-testid="next-steps-summary">{steps.summary}</p>}
        <p className="font-medium text-foreground">{steps.question}</p>
      </div>
      <button type="button" onClick={onDismiss} aria-label="Dismiss" title="Dismiss"
        className="shrink-0 rounded p-0.5 text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
        <X className="h-4 w-4" aria-hidden="true" />
      </button>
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
