/**
 * Coordinates non-critical background refreshes after window focus or
 * visibilitychange so waking from sleep or switching back to the app lets the
 * active chat transcript catch up on Frame 0 instead of firing a synchronous
 * thundering-herd burst (#8306).
 *
 * Structural scheduling only — never caches server responses.
 */

export const WAKE_COALESCE_WINDOW_MS = 500

interface PendingWake {
  timer: ReturnType<typeof setTimeout>
  delayMs: number
}

const pendingWakes = new Map<string, PendingWake>()
const lastFiredAt = new Map<string, number>()

let burstStaggered = 0
let burstCoalesced = 0
let burstMaxDelayMs = 0
let burstSummaryTimer: ReturnType<typeof setTimeout> | null = null

function flushWakeBurstSummary() {
  burstSummaryTimer = null
  const staggered = burstStaggered
  const coalesced = burstCoalesced
  const maxDelayMs = burstMaxDelayMs
  burstStaggered = 0
  burstCoalesced = 0
  burstMaxDelayMs = 0
  if (staggered >= 2 || coalesced >= 1) {
    console.info(
      `[WAKE_PERF] event=wake_burst staggered=${staggered} coalesced=${coalesced} max_delay_ms=${maxDelayMs}`,
    )
  }
}

function armBurstSummary(delayMs: number) {
  if (delayMs > burstMaxDelayMs) burstMaxDelayMs = delayMs
  if (burstSummaryTimer !== null) clearTimeout(burstSummaryTimer)
  burstSummaryTimer = setTimeout(flushWakeBurstSummary, Math.max(100, burstMaxDelayMs + 50))
}

/**
 * Schedule a background refresh `delayMs` after a wake/focus event, coalescing
 * duplicate visibilitychange + focus fires for the same `key` within 500 ms.
 * Skips execution if the document becomes hidden again before the slot runs.
 */
export function scheduleWakeRefresh(key: string, fn: () => void, delayMs: number): () => void {
  const now = Date.now()
  if (pendingWakes.has(key)) {
    burstCoalesced += 1
    armBurstSummary(delayMs)
    return () => cancelWakeRefresh(key)
  }
  const last = lastFiredAt.get(key)
  if (last !== undefined && now - last < WAKE_COALESCE_WINDOW_MS) {
    burstCoalesced += 1
    armBurstSummary(delayMs)
    return () => cancelWakeRefresh(key)
  }

  const effectiveDelay = Math.max(0, delayMs)
  burstStaggered += 1
  armBurstSummary(effectiveDelay)

  const timer = setTimeout(() => {
    pendingWakes.delete(key)
    if (typeof document !== 'undefined' && document.hidden) return
    lastFiredAt.set(key, Date.now())
    fn()
  }, effectiveDelay)

  pendingWakes.set(key, { timer, delayMs: effectiveDelay })
  return () => cancelWakeRefresh(key)
}

export function cancelWakeRefresh(key: string): void {
  const entry = pendingWakes.get(key)
  if (!entry) return
  clearTimeout(entry.timer)
  pendingWakes.delete(key)
}

/** Test-only helper to reset module-level timers and counters between Vitest cases. */
export function resetWakeStaggerForTests(): void {
  for (const entry of pendingWakes.values()) {
    clearTimeout(entry.timer)
  }
  pendingWakes.clear()
  lastFiredAt.clear()
  if (burstSummaryTimer !== null) {
    clearTimeout(burstSummaryTimer)
    burstSummaryTimer = null
  }
  burstStaggered = 0
  burstCoalesced = 0
  burstMaxDelayMs = 0
}
