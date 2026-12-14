// One live stream per tab (GET /api/live) for the header and the right pane, plus one per other connected network
// for the left menu's agent status (connectionLiveFeed).
// The server sends "X changed" notices, never data; panels refetch through
// their normal endpoints. Chat conversations keep their own per-session
// streams and never use this. See docs/design/live_update_feed.md.
import { connectionApiBase, getApiBaseUrl, getAuthToken, onAuthTokenChange, setAuthToken } from './api'
import { remoteProjectConnection } from '../utils/remoteSessions'
import { getRawActiveWorkspaceId } from '../utils/desktopConnection'
import { readEventStream } from '../../shared/session/eventStream'
import { onChatIdentityInvalidate } from '../utils/chatIdentity'
import type { LiveFeedAlertEvent, LiveFeedKind, LiveFeedNotice } from '../generated/livefeed'

export type { LiveFeedAlertEvent, LiveFeedKind, LiveFeedNotice }

export type LiveFeedStatus = 'connecting' | 'live' | 'offline'

type Listener = {
  kinds: ReadonlySet<LiveFeedKind>
  workflow: string | null
  project: string | null
  // notice is undefined on a resync (anything may have changed).
  onChange: (notice?: LiveFeedNotice) => void
}

// After this many consecutive failed connects the feed reports 'offline' so
// panels fall back to their timers, and retries slowly in the background.
const MAX_FAST_RETRIES = 3
const FAST_RETRY_MS = 1_000
const SLOW_RETRY_MS = 60_000
// Server sends `: heartbeat` every 15s; 45s of silence catches half-open TCP/NAT drops.
const SILENCE_WATCHDOG_MS = 45_000
const WATCHDOG_CHECK_MS = 5_000

function tokenSubject(token: string | null | undefined): string | null {
  if (!token) return null
  const parts = token.split('.')
  if (parts.length !== 3 || !parts[1]) return null
  try {
    const base64 = parts[1].replace(/-/g, '+').replace(/_/g, '/')
    const padded = base64 + '='.repeat((4 - (base64.length % 4)) % 4)
    const payload = JSON.parse(atob(padded)) as { sub?: unknown; user_id?: unknown; username?: unknown }
    for (const candidate of [payload.sub, payload.user_id, payload.username]) {
      if (typeof candidate === 'string' && candidate) return candidate
    }
  } catch {
    return null
  }
  return null
}

function jitteredDelayMs(baseMs: number): number {
  return Math.max(100, Math.round(baseMs * (0.75 + Math.random() * 0.5)))
}

// "Workflow/<folder>/anything" -> "Workflow/<folder>" (and "Crew/<id>/…" ->
// "Crew/<id>" for shared crews), matching the server.
export function liveFeedWorkflowRoot(path: string | null | undefined): string | null {
  const parts = (path ?? '').trim().replace(/^\/+|\/+$/g, '').split('/')
  if (parts.length < 2 || (parts[0] !== 'Workflow' && parts[0] !== 'Crew') || !parts[1]) return null
  return `${parts[0]}/${parts[1]}`
}

class LiveFeed {
  private readonly baseUrl: () => string
  private readonly followsRemoteProjects: boolean
  private readonly onDispose?: () => void
  constructor(baseUrl: () => string, followsRemoteProjects = false, onDispose?: () => void) {
    this.baseUrl = baseUrl
    this.followsRemoteProjects = followsRemoteProjects
    this.onDispose = onDispose
  }
  private source: AbortController | null = null
  private connectionKey = ''
  private listeners = new Set<Listener>()
  private statusListeners = new Set<(status: LiveFeedStatus) => void>()
  private status: LiveFeedStatus = 'offline'
  private failures = 0
  private everConnected = false
  private retryTimer: ReturnType<typeof setTimeout> | null = null
  // Set to the rejected token value on HTTP 401/403 so we stop hammering until auth changes.
  private authBlockedToken: string | null | undefined = undefined
  private activeTokenSubject: string | null = null
  private networkListenersBound = false

  private readonly onOnline = () => {
    if (this.listeners.size === 0 || this.authBlockedToken !== undefined) return
    if (this.retryTimer) {
      clearTimeout(this.retryTimer)
      this.retryTimer = null
    }
    if (!this.source) {
      this.failures = 0
      void this.open()
    }
  }

  private readonly onOffline = () => {
    if (this.retryTimer) {
      clearTimeout(this.retryTimer)
      this.retryTimer = null
    }
    if (this.source) {
      this.source.abort()
      this.source = null
    }
    this.setStatus('offline')
  }

  private bindNetworkListeners() {
    if (this.networkListenersBound || typeof window === 'undefined') return
    window.addEventListener('online', this.onOnline)
    window.addEventListener('offline', this.onOffline)
    this.networkListenersBound = true
  }

  private unbindNetworkListeners() {
    if (!this.networkListenersBound || typeof window === 'undefined') return
    window.removeEventListener('online', this.onOnline)
    window.removeEventListener('offline', this.onOffline)
    this.networkListenersBound = false
  }

  forProject(project?: string | null): LiveFeed {
    const remote = this.followsRemoteProjects ? remoteProjectConnection(project) : undefined
    if (remote && remote !== getRawActiveWorkspaceId()) return connectionLiveFeed(connectionApiBase(remote))
    return this
  }

  forConnection(connection?: string | null, project?: string | null): LiveFeed {
    if (this.followsRemoteProjects && connection && connection !== 'local' && connection !== getRawActiveWorkspaceId()) {
      return connectionLiveFeed(connectionApiBase(connection))
    }
    return this.forProject(project)
  }

  getStatus(): LiveFeedStatus {
    return this.status
  }

  onStatus(cb: (status: LiveFeedStatus) => void): () => void {
    this.statusListeners.add(cb)
    return () => {
      this.statusListeners.delete(cb)
      if (this.listeners.size === 0 && this.statusListeners.size === 0 && !this.source && !this.retryTimer) {
        this.onDispose?.()
      }
    }
  }

  subscribe(kinds: readonly LiveFeedKind[], workflow: string | null, onChange: (notice?: LiveFeedNotice) => void, project: string | null = null): () => void {
    // A server project opened in place (#3383) hears about its changes from its own server.
    const target = this.forProject(project)
    if (target !== this) return target.subscribe(kinds, workflow, onChange, project)
    const listener: Listener = { kinds: new Set(kinds), workflow: liveFeedWorkflowRoot(workflow) ?? workflow, project, onChange }
    this.listeners.add(listener)
    this.bindNetworkListeners()
    this.ensureOpen()
    return () => {
      this.listeners.delete(listener)
      if (this.listeners.size === 0) this.close()
    }
  }

  reset(options?: { reopen?: boolean }) {
    this.authBlockedToken = undefined
    this.activeTokenSubject = null
    this.everConnected = false
    this.connectionKey = ''
    if (this.retryTimer) clearTimeout(this.retryTimer)
    this.retryTimer = null
    this.source?.abort()
    this.source = null
    this.failures = 0
    this.setStatus('offline')
    if (this.listeners.size === 0) {
      this.unbindNetworkListeners()
      this.onDispose?.()
      return
    }
    if (options?.reopen !== false) this.ensureOpen()
  }

  handleAuthTokenChange(token: string | null) {
    if (!token) {
      this.reset({ reopen: false })
      return
    }
    const nextSubject = tokenSubject(token)
    if (this.source && this.authBlockedToken === undefined) {
      // Direct account-to-account JWT switch without an intervening logout must reopen under the new user.
      if (this.activeTokenSubject && nextSubject && this.activeTokenSubject !== nextSubject) {
        this.reset({ reopen: true })
        return
      }
      if (nextSubject) this.activeTokenSubject = nextSubject
      // Silent same-user token renewal keeps the existing live stream open.
      return
    }
    if (this.authBlockedToken !== undefined && this.authBlockedToken === token) return
    this.authBlockedToken = undefined
    if (this.listeners.size > 0) {
      if (this.retryTimer) {
        clearTimeout(this.retryTimer)
        this.retryTimer = null
      }
      this.failures = 0
      this.ensureOpen()
    }
  }

  private setStatus(status: LiveFeedStatus) {
    if (this.status === status) return
    this.status = status
    for (const cb of [...this.statusListeners]) {
      try { cb(status) } catch (error) { console.error('[liveFeed] status listener failed:', error) }
    }
  }

  private ensureOpen() {
    const key = this.baseUrl()
    if (this.connectionKey && this.connectionKey !== key) this.close(false)
    this.connectionKey = key
    if (this.source || this.retryTimer || typeof fetch === 'undefined') return
    const token = getAuthToken()
    if (this.authBlockedToken !== undefined && this.authBlockedToken === token) {
      this.setStatus('offline')
      return
    }
    void this.open()
  }

  private async open() {
    this.retryTimer = null
    if (this.listeners.size === 0) return
    const token = getAuthToken()
    if (this.authBlockedToken !== undefined && this.authBlockedToken === token) {
      this.setStatus('offline')
      return
    }
    const url = `${this.baseUrl().replace(/\/+$/, '')}/api/live`
    if (this.status !== 'offline' || !this.everConnected) this.setStatus('connecting')
    const source = new AbortController()
    this.source = source
    this.activeTokenSubject = tokenSubject(token)
    let watchdogAborted = false
    let authRejected = false
    let watchdog: ReturnType<typeof setInterval> | null = null
    try {
      const response = await fetch(url, {
        headers: { Accept: 'text/event-stream', ...(token ? { Authorization: `Bearer ${token}` } : {}) },
        credentials: 'include',
        cache: 'no-store',
        signal: source.signal,
      })
      const renewed = response.headers?.get?.('x-renewed-token')
      // Only the primary feed may renew this window's auth token; proxied remote servers never overwrite it.
      if (this.followsRemoteProjects && renewed && token && token === getAuthToken()) {
        setAuthToken(renewed)
      }
      if (response.status === 401 || response.status === 403) {
        authRejected = true
        this.authBlockedToken = token
        this.setStatus('offline')
        return
      }
      if (!response.ok || !response.body) throw new Error(`live stream HTTP ${response.status}`)
      this.authBlockedToken = undefined
      let lastActivityAt = Date.now()
      const markActivity = () => { lastActivityAt = Date.now() }
      // Reset silence timer on tab wake and pause watchdog while hidden so browser timer throttling
      // never false-aborts a healthy SSE stream (#5776).
      const onVisibilityChange = () => {
        if (typeof document !== 'undefined' && !document.hidden) markActivity()
      }
      if (typeof document !== 'undefined') document.addEventListener('visibilitychange', onVisibilityChange)
      try {
        watchdog = setInterval(() => {
          if (typeof document !== 'undefined' && document.hidden) return
          if (Date.now() - lastActivityAt > SILENCE_WATCHDOG_MS) {
            watchdogAborted = true
            source.abort()
          }
        }, WATCHDOG_CHECK_MS)
        await readEventStream(response.body, source.signal, ({ event, data }) => {
          markActivity()
          if (event === 'resync') {
            this.failures = 0
            this.setStatus('live')
            // Even the first connection may follow failed initial reads while the
            // backend was starting. Every server resync invalidates panel snapshots.
            this.notifyAll()
            this.everConnected = true
          } else if (event === 'change') {
            let notice: LiveFeedNotice
            try { notice = JSON.parse(data) } catch { return }
            for (const listener of [...this.listeners]) {
              if (!listener.kinds.has(notice.kind)) continue
              if (notice.workflow && listener.workflow && listener.workflow !== notice.workflow) continue
              if (notice.project && listener.project && listener.project !== notice.project) continue
              try { listener.onChange(notice) } catch (error) { console.error('[liveFeed] listener failed:', error) }
            }
          }
        }, markActivity)
      } finally {
        if (typeof document !== 'undefined') document.removeEventListener('visibilitychange', onVisibilityChange)
      }
    } catch {
      // The existing panels poll while offline; retry the stream below.
    } finally {
      if (watchdog) clearInterval(watchdog)
      if (this.source === source) {
        const shouldRetry = !authRejected && this.listeners.size > 0 && (!source.signal.aborted || watchdogAborted)
        if (!source.signal.aborted) source.abort()
        this.source = null
        if (shouldRetry) {
          this.failures += 1
          const offline = this.failures >= MAX_FAST_RETRIES
          this.setStatus(offline ? 'offline' : 'connecting')
          const delay = jitteredDelayMs(offline ? SLOW_RETRY_MS : FAST_RETRY_MS)
          this.retryTimer = setTimeout(() => { void this.open() }, delay)
        }
      }
    }
  }

  private notifyAll() {
    for (const listener of [...this.listeners]) {
      try { listener.onChange() } catch (error) { console.error('[liveFeed] resync listener failed:', error) }
    }
  }

  private close(dispose = true) {
    if (this.retryTimer) clearTimeout(this.retryTimer)
    this.retryTimer = null
    this.source?.abort()
    this.source = null
    this.failures = 0
    this.setStatus('offline')
    if (dispose) {
      this.unbindNetworkListeners()
      this.onDispose?.()
    }
  }
}

export const liveFeed = new LiveFeed(() => getApiBaseUrl(), true)

const connectionFeeds = new Map<string, LiveFeed>()
/** The live stream of another network, read through this Mac's saved sign-in (base: /api/connections/<id>). The
 * server sends the same "changed" notices as on its own site; the stream closes when nothing listens. */
export function connectionLiveFeed(base: string): LiveFeed {
  let feed = connectionFeeds.get(base)
  if (!feed) {
    const created: LiveFeed = new LiveFeed(() => base, false, () => {
      if (connectionFeeds.get(base) === created) connectionFeeds.delete(base)
    })
    connectionFeeds.set(base, created)
    feed = created
  }
  return feed
}

export function liveFeedForProject(project?: string | null): LiveFeed {
  return liveFeed.forProject(project)
}

export function resetLiveFeeds(options?: { reopen?: boolean }): void {
  liveFeed.reset(options)
  for (const feed of [...connectionFeeds.values()]) {
    feed.reset(options)
  }
}

onAuthTokenChange(token => {
  liveFeed.handleAuthTokenChange(token)
  for (const feed of [...connectionFeeds.values()]) {
    feed.handleAuthTokenChange(token)
  }
})

onChatIdentityInvalidate(() => {
  resetLiveFeeds({ reopen: false })
})
