// The agent server's session event stream, for any app.
//
// Fetch streaming keeps sign-in tokens in the Authorization header, never
// in request URLs. Browser and other app clients parse the same named
// frames: "event" (a batch of events plus the session's runtime state) and
// "status" (state only). The SSE id of each frame is the store index to
// resume from.
import type { SSEEventMessage, SSEStatusMessage } from './types'
import { readEventStream } from './eventStream'

export interface SSECallbacks {
  onMessage: (msg: SSEEventMessage) => void
  onStatusUpdate: (msg: SSEStatusMessage) => void
  onError?: (error: Event) => void
  /** Terminal refusal: no reconnect, wake retry or polling fallback. */
  onForbidden?: () => void
  onOpen?: () => void
  /** 'live' once frames flow; 'reconnecting' while a dropped stream is retried. */
  onConnection?: (state: 'live' | 'reconnecting') => void
  /** A sent message's server-side state (Mac Crews, PLAT-856-509). */
  onMessageState?: (msg: SSEMessageState) => void
  /** The cursor fell behind the server cache: replace the view, never append. */
  onSnapshot?: (msg: SSESnapshot) => void
  /** Live viewers currently in this shared chat (#4863). */
  onPresence?: (msg: { people: unknown[] }) => void
  /** What this device saw on the connection, for the server's log only (PLAT-856-509). Codes, never content. */
  onDiagnostic?: (kind: 'network_offline' | 'network_online' | 'page_hidden' | 'page_visible' | 'reconnect_attempt' | 'reconnect_gave_up', detail?: string) => void
}

export type SSEMessageState = { submission_id: string; conversation?: string; state: 'sent' | 'received' | 'working' | 'failed'; at?: string; reason?: string }
export type SSESnapshot = {
  conversation?: string
  state?: { state: 'working' | 'idle' | 'waiting'; last_line?: string; at?: string }
  last_seq: number
  events: unknown[]
  session_status?: SSEStatusMessage['session_status']
  display_status?: SSEStatusMessage['display_status']
  runtime_state?: SSEStatusMessage['runtime_state']
}

// A stream with no frame (the server ticks every few seconds) for this long is
// treated as dropped, as phones often lose the socket without an error.
const SILENCE_MS = 45_000
const MAX_BACKOFF_MS = 30_000

export interface SSELogger {
  debug(scope: string, ...args: unknown[]): void
  warn(scope: string, ...args: unknown[]): void
  error(scope: string, ...args: unknown[]): void
}

export interface SSEOptions {
  sessionId: string
  /** Store index to resume from; negative means "from the start". */
  sinceIndex: number
  callbacks: SSECallbacks
  baseUrl: string
  /** Bearer token sent only in the Authorization header. */
  token?: string | null | (() => string | null)
  workingSet?: 'session' | 'all'
  /** Resume chat from the durable SQLite sequence log, not the live window. */
  durableChat?: boolean
  maxConsecutiveErrors?: number
  log?: SSELogger
}

const silent: SSELogger = { debug: () => {}, warn: () => {}, error: () => {} }

export class SSEConnection {
  private abort: AbortController | null = null
  private sinceIndex: number
  private consecutiveErrors = 0
  private readonly maxConsecutiveErrors: number
  private closed = false
  private open = false
  private activityAt = Date.now()
  private wake: (() => void) | null = null
  private readonly onOffline = () => this.opts.callbacks.onDiagnostic?.('network_offline')
  private readonly onWake = (event?: Event) => {
    if (event?.type === 'online') this.opts.callbacks.onDiagnostic?.('network_online')
    if (event?.type === 'visibilitychange') this.opts.callbacks.onDiagnostic?.(document.visibilityState === 'hidden' ? 'page_hidden' : 'page_visible')
    if (typeof document !== 'undefined' && document.visibilityState === 'hidden') return
    this.consecutiveErrors = 0
    if (!this.open) { this.wake?.(); return }
    // A visible tab after sleep may hold a dead socket: drop it if silent.
    if (Date.now() - this.activityAt > SILENCE_MS) this.abort?.abort()
  }
  private readonly opts: SSEOptions
  private readonly log: SSELogger

  constructor(opts: SSEOptions) {
    this.opts = opts
    this.sinceIndex = opts.sinceIndex
    this.maxConsecutiveErrors = opts.maxConsecutiveErrors ?? 5
    this.log = opts.log ?? silent
    if (typeof window !== 'undefined') { window.addEventListener('online', this.onWake); window.addEventListener('offline', this.onOffline) }
    if (typeof document !== 'undefined') document.addEventListener('visibilitychange', this.onWake)
    this.connect()
  }

  private url(): string {
    const params = new URLSearchParams()
    // Detailed child transcripts are fetched only for the selected terminal.
    params.set('working_set', this.opts.workingSet ?? 'session')
    if (this.opts.durableChat) params.set('durable_chat', '1')
    if (this.sinceIndex >= 0) params.set('since', String(this.sinceIndex))
    return `${this.opts.baseUrl.replace(/\/+$/, '')}/api/sessions/${encodeURIComponent(this.opts.sessionId)}/events/stream?${params}`
  }

  private connect() {
    if (this.closed) return
    void this.connectFetch()
  }

  private handleEventFrame(data: string, lastEventId: string | number | undefined) {
    try {
      const msg: SSEEventMessage = JSON.parse(data)
      if (lastEventId !== undefined && lastEventId !== '') {
        const n = typeof lastEventId === 'number' ? lastEventId : parseInt(lastEventId, 10)
        if (!Number.isNaN(n)) this.sinceIndex = n
      }
      this.opts.callbacks.onMessage(msg)
    } catch (err) {
      this.log.error('SSE', 'Failed to parse event message:', err)
    }
  }

  private handleJSON(data: string, use: (msg: unknown) => void) {
    try { use(JSON.parse(data)) } catch (err) { this.log.error('SSE', 'Failed to parse frame:', err) }
  }

  private handleStatusFrame(data: string) {
    try {
      this.opts.callbacks.onStatusUpdate(JSON.parse(data) as SSEStatusMessage)
    } catch (err) {
      this.log.error('SSE', 'Failed to parse status message:', err)
    }
  }

  private failure(e: Event) {
    this.consecutiveErrors++
    this.log.warn('SSE', `Connection error for session ${this.opts.sessionId} (${this.consecutiveErrors}/${this.maxConsecutiveErrors})`)
    if (this.consecutiveErrors >= this.maxConsecutiveErrors) {
      this.log.error('SSE', `Too many consecutive errors for session ${this.opts.sessionId}, triggering fallback`)
      this.opts.callbacks.onDiagnostic?.('reconnect_gave_up', `n=${this.consecutiveErrors}`)
      this.close()
      this.opts.callbacks.onError?.(e)
      return false
    }
    return true
  }

  private async connectFetch() {
    while (!this.closed) {
      const controller = new AbortController()
      this.abort = controller
      try {
        const token = typeof this.opts.token === 'function' ? this.opts.token() : this.opts.token
        const res = await fetch(this.url(), {
          headers: { Accept: 'text/event-stream', ...(token ? { Authorization: `Bearer ${token}` } : {}) },
          signal: controller.signal,
          credentials: 'include',
          cache: 'no-store',
        })
        if (res.status === 403) {
          this.close()
          this.opts.callbacks.onForbidden?.()
          return
        }
        if (!res.ok || !res.body) throw new Error(`event stream HTTP ${res.status}`)
        this.consecutiveErrors = 0
        this.open = true
        this.activityAt = Date.now()
        this.log.debug('SSE', `Connected to session ${this.opts.sessionId}`)
        this.opts.callbacks.onOpen?.()
        this.opts.callbacks.onConnection?.('live')
        const watchdog = setInterval(() => { if (Date.now() - this.activityAt > SILENCE_MS) controller.abort() }, 5_000)
        try {
        await readEventStream(res.body, controller.signal, ({ event, data, id }) => {
          this.activityAt = Date.now()
          if (event === 'event' || event === '') this.handleEventFrame(data, id)
          else if (event === 'status') this.handleStatusFrame(data)
          else if (event === 'message_state') this.handleJSON(data, msg => this.opts.callbacks.onMessageState?.(msg as SSEMessageState))
          else if (event === 'snapshot') this.handleJSON(data, msg => {
            const snapshot = msg as SSESnapshot
            if (Number.isFinite(snapshot.last_seq)) this.sinceIndex = snapshot.last_seq
            this.opts.callbacks.onSnapshot?.(snapshot)
          })
          else if (event === 'presence') this.handleJSON(data, msg => this.opts.callbacks.onPresence?.(msg as { people: unknown[] }))
          else if (event === 'cursor' && id !== undefined) {
            const cursor = Number.parseInt(id, 10)
            if (!Number.isNaN(cursor)) this.sinceIndex = cursor
          }
        }, () => { this.activityAt = Date.now() })
        } finally { clearInterval(watchdog) }
        this.open = false
        if (this.closed) return
        this.opts.callbacks.onConnection?.('reconnecting')
        // The server ended the stream; resume from the last id like EventSource would.
      } catch (err) {
        this.open = false
        if (this.closed) return
        this.opts.callbacks.onConnection?.('reconnecting')
        if (!this.failure(new Event('error'))) return
        this.log.debug('SSE', `retrying after: ${err instanceof Error ? err.message : String(err)}`)
      }
      // Back off 1 s, 2 s, 4 s … up to 30 s; coming online or back into view retries at once.
      const delay = Math.min(1000 * 2 ** this.consecutiveErrors, MAX_BACKOFF_MS)
      this.opts.callbacks.onDiagnostic?.('reconnect_attempt', `n=${this.consecutiveErrors},delay=${delay}`)
      await new Promise<void>((resolve) => {
        const timer = setTimeout(done, delay)
        function done() { clearTimeout(timer); resolve() }
        this.wake = done
      })
      this.wake = null
    }
  }

  /** Close the connection permanently. */
  close() {
    this.closed = true
    if (typeof window !== 'undefined') { window.removeEventListener('online', this.onWake); window.removeEventListener('offline', this.onOffline) }
    if (typeof document !== 'undefined') document.removeEventListener('visibilitychange', this.onWake)
    this.wake?.()
    this.open = false
    if (this.abort) {
      this.abort.abort()
      this.abort = null
    }
    this.log.debug('SSE', `Closed connection for session ${this.opts.sessionId}`)
  }

  /** The store index of the last frame received (what a reconnect resumes from). */
  get lastIndex(): number {
    return this.sinceIndex
  }

  /** Whether the connection is currently open. */
  get isConnected(): boolean {
    return this.open
  }

  /** Last open/frame time, including the server's two-second status ticks. */
  get lastActivityAt(): number {
    return this.activityAt
  }

  /** Whether the connection has been permanently closed. */
  get isClosed(): boolean {
    return this.closed
  }
}
