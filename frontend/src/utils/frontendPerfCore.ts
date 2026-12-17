/**
 * Local-dev-only frontend rendering performance collector (#7420).
 *
 * Pure core with zero module-level side effects so production builds
 * tree-shake it completely when gated by `import.meta.env.DEV &&
 * import.meta.env.VITE_FRONTEND_PERF_LOG === '1'`.
 *
 * Privacy contract: NEVER logs chat text, prompts, file contents, filenames,
 * query params, fragments, or secrets — only area/component names, scrubbed
 * route pathname, safe target identifiers (`data-perf-id` / `data-testid` /
 * `role` / `id`), counts, and durations (ms).
 */

export type ProfilerPhase = 'mount' | 'update' | 'nested-update'

export interface RenderWindowRecord {
  ts: string
  kind: 'render_window'
  window_ms: number
  route: string
  area: string
  renders: number
  mounts: number
  updates: number
  nested_updates: number
  actual_ms_total: number
  actual_ms_p95: number
  actual_ms_max: number
  base_ms_total: number
}

export interface LongTaskRecord {
  ts: string
  kind: 'longtask'
  route: string
  duration_ms: number
  attribution: string
}

export interface SlowInteractionRecord {
  ts: string
  kind: 'slow_interaction'
  route: string
  event_type: string
  target: string
  duration_ms: number
  processing_ms: number
  presentation_delay_ms: number
}

export interface FrameJankRecord {
  ts: string
  kind: 'frame_jank'
  window_ms: number
  route: string
  frames_total: number
  frames_gt_32ms: number
  frames_gt_100ms: number
  max_gap_ms: number
}

export interface DomHeapRecord {
  ts: string
  kind: 'dom_heap'
  route: string
  visible: boolean
  focused: boolean
  dom_nodes: number
  js_heap_used_mb?: number
  js_heap_total_mb?: number
  js_heap_limit_mb?: number
}

export interface TabSwitchProfileRecord {
  ts: string
  kind: 'tab_switch_profile'
  route: string
  overlay_ms: number
  push_state_ms: number
  activate_ms: number
  notify_ms: number
  handler_ms: number
  post_flush_ms?: number
  click_to_raf_ms: number
  target_events: number
}

export type FrontendPerfRecord =
  | RenderWindowRecord
  | LongTaskRecord
  | SlowInteractionRecord
  | FrameJankRecord
  | DomHeapRecord
  | TabSwitchProfileRecord

export interface FrontendPerfCollectorOptions {
  flushIntervalMs?: number
  longTaskThresholdMs?: number
  interactionThresholdMs?: number
  flush?: (entries: ReadonlyArray<Record<string, unknown>>) => void
  getRoute?: () => string
  nowIso?: () => string
  perfNow?: () => number
}

const DEFAULT_FLUSH_INTERVAL_MS = 30_000
const DEFAULT_LONG_TASK_THRESHOLD_MS = 50
const DEFAULT_INTERACTION_THRESHOLD_MS = 40
const MAX_AREA_DURATION_SAMPLES = 512
const MAX_EVENTS_PER_WINDOW = 100
const SAFE_IDENT_RE = /^[A-Za-z0-9_.:/-]{1,48}$/
const TOKEN_LIKE_SEGMENT_RE = /^(?:eyJ[A-Za-z0-9_-]{12,}|[A-Za-z0-9_-]{36,})$/

// Passive hover and continuous drag-hover events queued behind an unrelated
// long task or static non-repainting DOM are not discrete user interactions
// and otherwise flood slow_interaction logs (#7593, #8513). Discrete drop /
// dragstart / dragend events remain tracked.
export const PASSIVE_HOVER_EVENT_TYPES: ReadonlySet<string> = new Set([
  'pointerenter',
  'pointerleave',
  'pointerover',
  'pointerout',
  'mouseover',
  'mouseout',
  'dragover',
  'dragenter',
  'dragleave',
])

export function isPassiveHoverEvent(eventType: string | null | undefined): boolean {
  if (typeof eventType !== 'string' || !eventType) return false
  return PASSIVE_HOVER_EVENT_TYPES.has(eventType.trim().toLowerCase())
}

function round1(value: number): number {
  if (!Number.isFinite(value)) return 0
  return Math.round(value * 10) / 10
}

function percentile95(samples: number[]): number {
  if (samples.length === 0) return 0
  const sorted = samples.slice().sort((a, b) => a - b)
  const index = Math.min(sorted.length - 1, Math.floor(sorted.length * 0.95))
  return sorted[index]
}

/**
 * Strips query parameters, fragments, and secret/token-like path segments so
 * logged routes never leak credentials, tokens, or personal query data.
 */
export function scrubRoute(raw: string | null | undefined): string {
  if (typeof raw !== 'string' || !raw.trim()) return '/'
  let path = raw.trim()
  if (/^[a-zA-Z][a-zA-Z0-9+.-]*:/.test(path)) {
    try {
      path = new URL(path).pathname
    } catch {
      return '/'
    }
  }
  path = path.split(/[?#]/, 1)[0] || '/'
  if (!path.startsWith('/')) path = `/${path}`
  const segments = path.split('/').map(seg => {
    if (!seg) return ''
    if (TOKEN_LIKE_SEGMENT_RE.test(seg)) return '{id}'
    return seg.slice(0, 48)
  })
  const joined = segments.join('/') || '/'
  return joined.length > 120 ? joined.slice(0, 120) : joined
}

function sanitizeSafeToken(value: string | null | undefined): string {
  if (typeof value !== 'string') return ''
  const trimmed = value.trim()
  if (!trimmed || !SAFE_IDENT_RE.test(trimmed)) return ''
  return trimmed
}

/**
 * Produces a strictly non-PII description of an event target: lowercase tag name
 * plus at most one safe perf identifier (`data-perf-id`, `data-testid`, `role`,
 * or `id`). Never reads `innerText`, `textContent`, `value`, `aria-label`, or
 * `title`.
 */
export function describeSafeTarget(target: EventTarget | null | undefined): string {
  if (!target || typeof target !== 'object') return 'unknown'
  const el = target as Partial<Element>
  const tag = typeof el.tagName === 'string' && el.tagName.trim()
    ? el.tagName.trim().toLowerCase().slice(0, 24)
    : 'node'
  if (typeof el.getAttribute !== 'function') return tag

  const perfId = sanitizeSafeToken(el.getAttribute('data-perf-id'))
  if (perfId) return `${tag}[data-perf-id=${perfId}]`

  const testId = sanitizeSafeToken(el.getAttribute('data-testid'))
  if (testId) return `${tag}[data-testid=${testId}]`

  const role = sanitizeSafeToken(el.getAttribute('role'))
  if (role) return `${tag}[role=${role}]`

  const id = sanitizeSafeToken(el.getAttribute('id'))
  if (id) return `${tag}#${id}`

  return tag
}

export function scrubAttributionName(raw: string | null | undefined): string {
  if (typeof raw !== 'string' || !raw.trim()) return 'unknown'
  const clean = raw.trim().split(/[?#]/, 1)[0]
  if (clean.includes('://') || clean.includes('/') || clean.includes('\\')) {
    return 'script'
  }
  return sanitizeSafeToken(clean) || 'unknown'
}

interface AreaBucket {
  renders: number
  mounts: number
  updates: number
  nestedUpdates: number
  actualTotal: number
  actualMax: number
  baseTotal: number
  samples: number[]
}

interface PerformanceLongTaskEntry extends PerformanceEntry {
  attribution?: Array<{ name?: string; containerType?: string }>
}

interface PerformanceEventTimingEntry extends PerformanceEntry {
  processingStart?: number
  processingEnd?: number
  target?: EventTarget | null
}

function defaultRoute(): string {
  if (typeof window === 'undefined' || !window.location) return '/'
  return scrubRoute(window.location.pathname)
}

function defaultFlush(entries: ReadonlyArray<Record<string, unknown>>): void {
  if (typeof window === 'undefined') return
  try {
    window.electronAPI?.flushFrontendPerf?.(entries)
  } catch {
    /* best-effort: never disrupt UI */
  }
}

export class FrontendPerfCollector {
  private readonly flushIntervalMs: number
  private readonly longTaskThresholdMs: number
  private readonly interactionThresholdMs: number
  private readonly flushSink: (entries: ReadonlyArray<Record<string, unknown>>) => void
  private readonly getRoute: () => string
  private readonly nowIso: () => string
  private readonly perfNow: () => number

  private readonly areas = new Map<string, AreaBucket>()
  private longTasks: LongTaskRecord[] = []
  private slowInteractions: SlowInteractionRecord[] = []
  private tabSwitchProfiles: TabSwitchProfileRecord[] = []
  private filteredPassiveInteractions = 0
  private framesTotal = 0
  private framesGt32 = 0
  private framesGt100 = 0
  private maxFrameGapMs = 0

  private started = false
  private windowStartedAt = 0
  private flushTimer: ReturnType<typeof setInterval> | null = null
  private rafId: number | null = null
  private lastFrameTs: number | null = null
  private observers: PerformanceObserver[] = []
  private cleanupListeners: Array<() => void> = []

  constructor(options: FrontendPerfCollectorOptions = {}) {
    this.flushIntervalMs = options.flushIntervalMs ?? DEFAULT_FLUSH_INTERVAL_MS
    this.longTaskThresholdMs = options.longTaskThresholdMs ?? DEFAULT_LONG_TASK_THRESHOLD_MS
    this.interactionThresholdMs = options.interactionThresholdMs ?? DEFAULT_INTERACTION_THRESHOLD_MS
    this.flushSink = options.flush ?? defaultFlush
    this.getRoute = options.getRoute ?? defaultRoute
    this.nowIso = options.nowIso ?? (() => new Date().toISOString())
    this.perfNow = options.perfNow ?? (() => (typeof performance !== 'undefined' ? performance.now() : Date.now()))
  }

  recordRender(area: string, phase: ProfilerPhase, actualDuration: number, baseDuration: number): void {
    const safeArea = sanitizeSafeToken(area) || 'unknown'
    const actual = Number.isFinite(actualDuration) && actualDuration >= 0 ? actualDuration : 0
    const base = Number.isFinite(baseDuration) && baseDuration >= 0 ? baseDuration : 0
    let bucket = this.areas.get(safeArea)
    if (!bucket) {
      bucket = {
        renders: 0,
        mounts: 0,
        updates: 0,
        nestedUpdates: 0,
        actualTotal: 0,
        actualMax: 0,
        baseTotal: 0,
        samples: [],
      }
      this.areas.set(safeArea, bucket)
    }
    bucket.renders += 1
    if (phase === 'mount') bucket.mounts += 1
    else if (phase === 'nested-update') bucket.nestedUpdates += 1
    else bucket.updates += 1
    bucket.actualTotal += actual
    if (actual > bucket.actualMax) bucket.actualMax = actual
    bucket.baseTotal += base
    if (bucket.samples.length < MAX_AREA_DURATION_SAMPLES) {
      bucket.samples.push(actual)
    } else {
      // Deterministic stride replacement keeps memory bounded without Math.random().
      bucket.samples[bucket.renders % MAX_AREA_DURATION_SAMPLES] = actual
    }
  }

  recordLongTask(durationMs: number, attribution?: string): void {
    if (!Number.isFinite(durationMs) || durationMs <= this.longTaskThresholdMs) return
    if (this.longTasks.length >= MAX_EVENTS_PER_WINDOW) return
    this.longTasks.push({
      ts: this.nowIso(),
      kind: 'longtask',
      route: scrubRoute(this.getRoute()),
      duration_ms: round1(durationMs),
      attribution: scrubAttributionName(attribution),
    })
  }

  recordSlowInteraction(entry: {
    eventType: string
    target?: EventTarget | null
    durationMs: number
    processingMs?: number
    presentationDelayMs?: number
  }): void {
    if (!Number.isFinite(entry.durationMs) || entry.durationMs < this.interactionThresholdMs) return
    if (isPassiveHoverEvent(entry.eventType)) {
      this.filteredPassiveInteractions += 1
      return
    }
    if (this.slowInteractions.length >= MAX_EVENTS_PER_WINDOW) return
    this.slowInteractions.push({
      ts: this.nowIso(),
      kind: 'slow_interaction',
      route: scrubRoute(this.getRoute()),
      event_type: sanitizeSafeToken(entry.eventType) || 'event',
      target: describeSafeTarget(entry.target),
      duration_ms: round1(entry.durationMs),
      processing_ms: round1(Math.max(0, entry.processingMs ?? 0)),
      presentation_delay_ms: round1(Math.max(0, entry.presentationDelayMs ?? 0)),
    })
  }

  recordTabSwitchProfile(entry: {
    overlayMs: number
    pushStateMs: number
    activateMs: number
    notifyMs: number
    handlerMs: number
    postFlushMs?: number
    clickToRafMs: number
    targetEvents: number
  }): void {
    if (this.tabSwitchProfiles.length >= MAX_EVENTS_PER_WINDOW) return
    this.tabSwitchProfiles.push({
      ts: this.nowIso(),
      kind: 'tab_switch_profile',
      route: scrubRoute(this.getRoute()),
      overlay_ms: round1(Math.max(0, entry.overlayMs)),
      push_state_ms: round1(Math.max(0, entry.pushStateMs)),
      activate_ms: round1(Math.max(0, entry.activateMs)),
      notify_ms: round1(Math.max(0, entry.notifyMs)),
      handler_ms: round1(Math.max(0, entry.handlerMs)),
      ...(entry.postFlushMs !== undefined ? { post_flush_ms: round1(Math.max(0, entry.postFlushMs)) } : {}),
      click_to_raf_ms: round1(Math.max(0, entry.clickToRafMs)),
      target_events: Math.max(0, Math.round(entry.targetEvents)),
    })
  }

  recordFrameGap(gapMs: number): void {
    if (!Number.isFinite(gapMs) || gapMs < 0) return
    this.framesTotal += 1
    if (gapMs > 32) this.framesGt32 += 1
    if (gapMs > 100) this.framesGt100 += 1
    if (gapMs > this.maxFrameGapMs) this.maxFrameGapMs = gapMs
  }

  collectDomHeapSnapshot(): DomHeapRecord {
    const visible = typeof document !== 'undefined' ? document.visibilityState === 'visible' : false
    const focused = typeof document !== 'undefined' && typeof document.hasFocus === 'function' ? document.hasFocus() : false
    const domNodes = typeof document !== 'undefined' ? document.getElementsByTagName('*').length : 0
    const record: DomHeapRecord = {
      ts: this.nowIso(),
      kind: 'dom_heap',
      route: scrubRoute(this.getRoute()),
      visible,
      focused,
      dom_nodes: domNodes,
    }
    const mem = typeof performance !== 'undefined' ? performance.memory : undefined
    if (mem && Number.isFinite(mem.usedJSHeapSize)) {
      const mb = 1024 * 1024
      record.js_heap_used_mb = round1(mem.usedJSHeapSize / mb)
      record.js_heap_total_mb = round1(mem.totalJSHeapSize / mb)
      record.js_heap_limit_mb = round1(mem.jsHeapSizeLimit / mb)
    }
    return record
  }

  drain(includeDomHeap = true): FrontendPerfRecord[] {
    const nowMs = this.perfNow()
    const windowMs = this.windowStartedAt > 0 ? Math.max(0, Math.round(nowMs - this.windowStartedAt)) : this.flushIntervalMs
    this.windowStartedAt = nowMs
    const ts = this.nowIso()
    const route = scrubRoute(this.getRoute())
    const out: FrontendPerfRecord[] = []

    for (const [area, bucket] of this.areas.entries()) {
      if (bucket.renders === 0) continue
      out.push({
        ts,
        kind: 'render_window',
        window_ms: windowMs,
        route,
        area,
        renders: bucket.renders,
        mounts: bucket.mounts,
        updates: bucket.updates,
        nested_updates: bucket.nestedUpdates,
        actual_ms_total: round1(bucket.actualTotal),
        actual_ms_p95: round1(percentile95(bucket.samples)),
        actual_ms_max: round1(bucket.actualMax),
        base_ms_total: round1(bucket.baseTotal),
      })
    }
    this.areas.clear()

    if (this.longTasks.length > 0) {
      out.push(...this.longTasks)
      this.longTasks = []
    }

    if (this.slowInteractions.length > 0) {
      out.push(...this.slowInteractions)
      this.slowInteractions = []
    }

    if (this.tabSwitchProfiles.length > 0) {
      out.push(...this.tabSwitchProfiles)
      this.tabSwitchProfiles = []
    }

    if (this.filteredPassiveInteractions > 0) {
      console.info(
        `[FRONTEND_PERF] event=filtered_passive_interactions count=${this.filteredPassiveInteractions} route=${route}`,
      )
      this.filteredPassiveInteractions = 0
    }

    if (this.framesTotal > 0) {
      out.push({
        ts,
        kind: 'frame_jank',
        window_ms: windowMs,
        route,
        frames_total: this.framesTotal,
        frames_gt_32ms: this.framesGt32,
        frames_gt_100ms: this.framesGt100,
        max_gap_ms: round1(this.maxFrameGapMs),
      })
      this.framesTotal = 0
      this.framesGt32 = 0
      this.framesGt100 = 0
      this.maxFrameGapMs = 0
    }

    if (includeDomHeap) {
      out.push(this.collectDomHeapSnapshot())
    }

    return out
  }

  flush(includeDomHeap = true): FrontendPerfRecord[] {
    const batch = this.drain(includeDomHeap)
    if (batch.length > 0) {
      this.flushSink(batch as unknown as ReadonlyArray<Record<string, unknown>>)
    }
    return batch
  }

  private isWindowActive(): boolean {
    if (typeof document === 'undefined') return false
    const visible = document.visibilityState === 'visible'
    const focused = typeof document.hasFocus === 'function' ? document.hasFocus() : true
    return visible && focused
  }

  private startRafLoop(): void {
    if (this.rafId !== null || typeof window === 'undefined' || typeof window.requestAnimationFrame !== 'function') {
      return
    }
    this.lastFrameTs = null
    const tick = (frameTs: number) => {
      if (!this.started || !this.isWindowActive()) {
        this.rafId = null
        this.lastFrameTs = null
        return
      }
      if (this.lastFrameTs !== null) {
        this.recordFrameGap(frameTs - this.lastFrameTs)
      }
      this.lastFrameTs = frameTs
      this.rafId = window.requestAnimationFrame(tick)
    }
    this.rafId = window.requestAnimationFrame(tick)
  }

  private stopRafLoop(): void {
    if (this.rafId !== null && typeof window !== 'undefined' && typeof window.cancelAnimationFrame === 'function') {
      window.cancelAnimationFrame(this.rafId)
    }
    this.rafId = null
    this.lastFrameTs = null
  }

  private syncRafLoop(): void {
    if (!this.started) return
    if (this.isWindowActive()) this.startRafLoop()
    else this.stopRafLoop()
  }

  private installObservers(): void {
    if (typeof PerformanceObserver === 'undefined') return
    const supported = Array.isArray(PerformanceObserver.supportedEntryTypes)
      ? PerformanceObserver.supportedEntryTypes
      : []

    if (supported.length === 0 || supported.includes('longtask')) {
      try {
        const longTaskObserver = new PerformanceObserver(list => {
          for (const raw of list.getEntries()) {
            const entry = raw as PerformanceLongTaskEntry
            const attrName = entry.attribution?.[0]?.name || entry.name
            this.recordLongTask(entry.duration, attrName)
          }
        })
        longTaskObserver.observe({ type: 'longtask', buffered: false } as PerformanceObserverInit)
        this.observers.push(longTaskObserver)
      } catch {
        /* unsupported in this runtime */
      }
    }

    if (supported.length === 0 || supported.includes('event')) {
      try {
        const eventObserver = new PerformanceObserver(list => {
          for (const raw of list.getEntries()) {
            const entry = raw as PerformanceEventTimingEntry
            const durationMs = entry.duration
            const processingStart = typeof entry.processingStart === 'number' ? entry.processingStart : entry.startTime
            const processingEnd = typeof entry.processingEnd === 'number' ? entry.processingEnd : processingStart
            const processingMs = Math.max(0, processingEnd - processingStart)
            const presentationDelayMs = Math.max(0, (entry.startTime + durationMs) - processingEnd)
            this.recordSlowInteraction({
              eventType: entry.name,
              target: entry.target,
              durationMs,
              processingMs,
              presentationDelayMs,
            })
          }
        })
        eventObserver.observe({
          type: 'event',
          buffered: false,
          durationThreshold: this.interactionThresholdMs,
        } as PerformanceObserverInit & { durationThreshold?: number })
        this.observers.push(eventObserver)
      } catch {
        /* unsupported in this runtime */
      }
    }
  }

  start(): () => void {
    if (this.started) return () => this.stop()
    this.started = true
    this.windowStartedAt = this.perfNow()

    this.installObservers()

    if (typeof window !== 'undefined' && typeof document !== 'undefined') {
      const onVisibilityOrFocus = () => this.syncRafLoop()
      const onBlur = () => this.stopRafLoop()
      const onPageHide = () => {
        this.stopRafLoop()
        this.flush(true)
      }

      document.addEventListener('visibilitychange', onVisibilityOrFocus)
      window.addEventListener('focus', onVisibilityOrFocus)
      window.addEventListener('blur', onBlur)
      window.addEventListener('pagehide', onPageHide)
      this.cleanupListeners.push(
        () => document.removeEventListener('visibilitychange', onVisibilityOrFocus),
        () => window.removeEventListener('focus', onVisibilityOrFocus),
        () => window.removeEventListener('blur', onBlur),
        () => window.removeEventListener('pagehide', onPageHide),
      )

      this.syncRafLoop()
    }

    if (this.flushIntervalMs > 0) {
      this.flushTimer = setInterval(() => {
        this.flush(true)
      }, this.flushIntervalMs)
    }

    return () => this.stop()
  }

  stop(): void {
    if (!this.started) return
    this.started = false
    this.stopRafLoop()
    if (this.flushTimer !== null) {
      clearInterval(this.flushTimer)
      this.flushTimer = null
    }
    for (const observer of this.observers) {
      try {
        observer.disconnect()
      } catch {
        /* best-effort */
      }
    }
    this.observers = []
    for (const cleanup of this.cleanupListeners) {
      cleanup()
    }
    this.cleanupListeners = []
  }
}
