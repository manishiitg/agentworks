import { useEffect, useState } from 'react'
import api from '../services/api'
import type {
  ChatCheckout,
  ChatCheckoutFile,
  ChatCheckoutsOutside,
  ChatCheckoutsResult,
  CheckoutBaseState,
  OtherCheckout,
} from '../generated/workspace-git'

export type {
  ChatCheckout,
  ChatCheckoutFile,
  ChatCheckoutsOutside,
  CheckoutBaseState,
  OtherCheckout,
}
export type ChatCheckouts = ChatCheckoutsResult & { snapshots_supported?: boolean; reason?: string }

// Sessions where the backend explicitly signaled snapshots_supported=false or
// refused snapshot polling (HTTP 403). Keyed by sessionId (not workspacePath)
// because a paired-Mac chat viewed from a server renders chat_checkouts with
// the server's workspacePath while reply_card uses the Mac's saved workspacePath
// (#6312, #7364). Bounded in-memory sets so sibling cards and event listeners
// stop re-polling without hardcoding session-ID rules.
const unsupportedSnapshotSessions = new Set<string>()
const supportedSnapshotSessions = new Set<string>()
const inFlightSnapshotProbes = new Map<string, Promise<void>>()
const unsupportedSnapshotListeners = new Map<string, Set<() => void>>()
const maxTrackedSnapshotSessions = 500

export function isSnapshotSessionUnsupported(workspacePath: string, sessionId: string): boolean {
  if (!workspacePath || !sessionId) return false
  return unsupportedSnapshotSessions.has(sessionId)
}

export function markSnapshotSessionUnsupported(workspacePath: string, sessionId: string): void {
  if (!workspacePath || !sessionId) return
  if (unsupportedSnapshotSessions.size >= maxTrackedSnapshotSessions) {
    unsupportedSnapshotSessions.clear()
  }
  unsupportedSnapshotSessions.add(sessionId)
  supportedSnapshotSessions.delete(sessionId)
  const listeners = unsupportedSnapshotListeners.get(sessionId)
  if (listeners) {
    for (const cb of [...listeners]) {
      try { cb() } catch { /* ignore listener errors */ }
    }
  }
}

export function markSnapshotSessionSupported(sessionId: string): void {
  if (!sessionId || unsupportedSnapshotSessions.has(sessionId)) return
  if (supportedSnapshotSessions.size >= maxTrackedSnapshotSessions) {
    supportedSnapshotSessions.clear()
  }
  supportedSnapshotSessions.add(sessionId)
}

export function subscribeUnsupportedSnapshotSession(sessionId: string, onUnsupported: () => void): () => void {
  if (!sessionId) return () => {}
  if (unsupportedSnapshotSessions.has(sessionId)) {
    onUnsupported()
    return () => {}
  }
  let listeners = unsupportedSnapshotListeners.get(sessionId)
  if (!listeners) {
    listeners = new Set()
    unsupportedSnapshotListeners.set(sessionId, listeners)
  }
  listeners.add(onUnsupported)
  return () => {
    const current = unsupportedSnapshotListeners.get(sessionId)
    if (!current) return
    current.delete(onUnsupported)
    if (current.size === 0) unsupportedSnapshotListeners.delete(sessionId)
  }
}

export function clearUnsupportedSnapshotSessions(): void {
  unsupportedSnapshotSessions.clear()
  supportedSnapshotSessions.clear()
  inFlightSnapshotProbes.clear()
}

export function resetUnsupportedSnapshotSessionsForTest(): void {
  clearUnsupportedSnapshotSessions()
  unsupportedSnapshotListeners.clear()
}

export function isSnapshotPollingForbidden(cause: unknown): boolean {
  if (!cause || typeof cause !== 'object') return false
  const status = (cause as { response?: { status?: unknown }; status?: unknown }).response?.status
    ?? (cause as { status?: unknown }).status
  return status === 403
}

function waitForProbe(probe: Promise<void>, signal?: AbortSignal): Promise<void> {
  if (!signal) return probe
  if (signal.aborted) return Promise.resolve()
  return new Promise<void>(resolve => {
    const done = () => {
      signal.removeEventListener('abort', done)
      resolve()
    }
    signal.addEventListener('abort', done, { once: true })
    void probe.then(done, done)
  })
}

/** Runs a snapshot GET for a session while gating unverified sibling bursts:
 * the first request probes the session; sibling cards mounted in the same frame
 * wait for that probe so a 403 or snapshots_supported=false turns an N-card
 * storm into a single request (#7364). Verified sessions run fully in parallel. */
export async function runSnapshotSessionRequest<T>(
  workspacePath: string,
  sessionId: string,
  signal: AbortSignal | undefined,
  request: () => Promise<{ data?: T }>,
): Promise<{ skipped: true } | { skipped: false; response: { data?: T } }> {
  if (!workspacePath || !sessionId || signal?.aborted || isSnapshotSessionUnsupported(workspacePath, sessionId)) {
    return { skipped: true }
  }
  while (!supportedSnapshotSessions.has(sessionId)) {
    const existing = inFlightSnapshotProbes.get(sessionId)
    if (!existing) break
    await waitForProbe(existing, signal)
    if (signal?.aborted || isSnapshotSessionUnsupported(workspacePath, sessionId)) {
      return { skipped: true }
    }
  }
  if (signal?.aborted || isSnapshotSessionUnsupported(workspacePath, sessionId)) {
    return { skipped: true }
  }
  const shouldProbe = !supportedSnapshotSessions.has(sessionId)
  let finishProbe: () => void = () => {}
  let probePromise: Promise<void> | null = null
  if (shouldProbe) {
    probePromise = new Promise<void>(resolve => { finishProbe = resolve })
    inFlightSnapshotProbes.set(sessionId, probePromise)
  }
  try {
    const response = await request()
    if ((response?.data as { snapshots_supported?: unknown } | undefined)?.snapshots_supported === false) {
      markSnapshotSessionUnsupported(workspacePath, sessionId)
      return { skipped: true }
    }
    markSnapshotSessionSupported(sessionId)
    return { skipped: false, response }
  } catch (cause) {
    if (isSnapshotPollingForbidden(cause)) {
      markSnapshotSessionUnsupported(workspacePath, sessionId)
      return { skipped: true }
    }
    throw cause
  } finally {
    if (probePromise && inFlightSnapshotProbes.get(sessionId) === probePromise) {
      inFlightSnapshotProbes.delete(sessionId)
    }
    finishProbe()
  }
}

/** "made by <chat>" / "made in this chat" for another checkout's row; '' when unknown. */
export function checkoutMaker(data: ChatCheckouts | null, root: string): string {
  const other = data?.others?.find(item => item.root === root)
  if (!other) return ''
  return other.this_chat ? 'made in this chat' : other.chat ? `made by ${other.chat}` : ''
}

/** The checkouts this chat edited in. null until loaded or when unavailable;
 * reloads when Changes or a revert says files changed. */
export function useChatCheckouts(workspacePath: string, sessionId: string, revision = 0, enabled = true): ChatCheckouts | null {
  const [data, setData] = useState<ChatCheckouts | null>(null)
  useEffect(() => {
    if (!sessionId || !workspacePath || !enabled || isSnapshotSessionUnsupported(workspacePath, sessionId)) {
      setData(null)
      return
    }
    const controller = new AbortController()
    let stopped = false
    const stopPolling = () => {
      if (stopped) return
      stopped = true
      window.removeEventListener('chat-file-review-changed', load)
      if (!controller.signal.aborted) setData(null)
    }
    const unsubscribe = subscribeUnsupportedSnapshotSession(sessionId, stopPolling)
    const load = () => {
      if (stopped || isSnapshotSessionUnsupported(workspacePath, sessionId)) return
      void runSnapshotSessionRequest(workspacePath, sessionId, controller.signal, () =>
        api.get<ChatCheckouts>('/api/workspace-snapshots', { params: { workspace_path: workspacePath, session_id: sessionId, op: 'chat_checkouts' }, signal: controller.signal }),
      )
        .then(outcome => {
          if (controller.signal.aborted) return
          if (outcome.skipped) {
            stopPolling()
            return
          }
          setData(outcome.response?.data?.checkouts ? outcome.response.data : null)
        })
        .catch(() => {
          if (controller.signal.aborted) return
          setData(null)
        })
    }
    load()
    window.addEventListener('chat-file-review-changed', load)
    return () => {
      unsubscribe()
      controller.abort()
      window.removeEventListener('chat-file-review-changed', load)
    }
  }, [workspacePath, sessionId, revision, enabled])
  return data
}

/** Every file this chat changed inside a checkout, by its path in the project,
 * so Not committed and Branch can tag this chat's files and Commit can take
 * only those (#5364). null until loaded or when unavailable. */
export function chatChangedPaths(data: ChatCheckouts | null): Set<string> | null {
  if (!data) return null
  const out = new Set<string>()
  for (const checkout of data.checkouts) for (const file of checkout.files) out.add(checkout.root ? `${checkout.root}/${file}` : file)
  return out
}

/** The chat's files inside one checkout, relative to it ('' is the project folder). */
export function chatPathsInRepo(paths: Set<string> | null, repoRoot: string): Set<string> | null {
  if (!paths) return null
  if (!repoRoot) return paths
  const prefix = `${repoRoot.replace(/\/+$/, '')}/`
  const out = new Set<string>()
  for (const path of paths) if (path.startsWith(prefix)) out.add(path.slice(prefix.length))
  return out
}

/** Whether a Git status entry is one of the chat's files (a new-folder entry
 * ending in "/" holds the chat's files inside it). */
export function isChatPath(paths: Set<string>, path: string): boolean {
  if (!path.endsWith('/')) return paths.has(path)
  for (const item of paths) if (item.startsWith(path)) return true
  return false
}

/** Repo-relative files to commit for the chat: its files Git still lists. */
export function chatCommitFiles(paths: Set<string>, statusPaths: string[]): string[] {
  const out: string[] = []
  for (const path of statusPaths) {
    if (!path.endsWith('/')) { if (paths.has(path)) out.push(path); continue }
    for (const item of paths) if (item.startsWith(path)) out.push(item)
  }
  return [...new Set(out)]
}
