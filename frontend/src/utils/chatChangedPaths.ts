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
// refused snapshot polling (HTTP 403). Bounded in-memory set so sibling cards
// and event listeners stop re-polling without hardcoding session-ID rules (#6312).
const unsupportedSnapshotSessions = new Set<string>()
const maxUnsupportedSnapshotSessions = 500

function snapshotSupportKey(workspacePath: string, sessionId: string): string {
  return `${workspacePath}\0${sessionId}`
}

export function isSnapshotSessionUnsupported(workspacePath: string, sessionId: string): boolean {
  if (!workspacePath || !sessionId) return false
  return unsupportedSnapshotSessions.has(snapshotSupportKey(workspacePath, sessionId))
}

export function markSnapshotSessionUnsupported(workspacePath: string, sessionId: string): void {
  if (!workspacePath || !sessionId) return
  if (unsupportedSnapshotSessions.size >= maxUnsupportedSnapshotSessions) {
    unsupportedSnapshotSessions.clear()
  }
  unsupportedSnapshotSessions.add(snapshotSupportKey(workspacePath, sessionId))
}

export function resetUnsupportedSnapshotSessionsForTest(): void {
  unsupportedSnapshotSessions.clear()
}

export function isSnapshotPollingForbidden(cause: unknown): boolean {
  if (!cause || typeof cause !== 'object') return false
  const status = (cause as { response?: { status?: unknown }; status?: unknown }).response?.status
    ?? (cause as { status?: unknown }).status
  return status === 403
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
      stopped = true
      markSnapshotSessionUnsupported(workspacePath, sessionId)
      window.removeEventListener('chat-file-review-changed', load)
      if (!controller.signal.aborted) setData(null)
    }
    const load = () => {
      if (stopped || isSnapshotSessionUnsupported(workspacePath, sessionId)) return
      void Promise.resolve()
        .then(() => api.get<ChatCheckouts>('/api/workspace-snapshots', { params: { workspace_path: workspacePath, session_id: sessionId, op: 'chat_checkouts' }, signal: controller.signal }))
        .then(response => {
          if (controller.signal.aborted) return
          if (response?.data?.snapshots_supported === false) {
            stopPolling()
            return
          }
          setData(response?.data?.checkouts ? response.data : null)
        })
        .catch(cause => {
          if (controller.signal.aborted) return
          if (isSnapshotPollingForbidden(cause)) {
            stopPolling()
            return
          }
          setData(null)
        })
    }
    load()
    window.addEventListener('chat-file-review-changed', load)
    return () => { controller.abort(); window.removeEventListener('chat-file-review-changed', load) }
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
