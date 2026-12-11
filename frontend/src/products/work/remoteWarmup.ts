import { useChatStore } from '../../stores/useChatStore'
import { getRawActiveWorkspaceId } from '../../utils/desktopConnection'
import { registerRemoteSession } from '../../utils/remoteSessions'
import { hydrateTabEvents } from '../../utils/sessionRestore'

const CHAT_PREFETCH_COOLDOWN_MS = 30_000
const inFlightChatPrefetches = new Set<string>()
const prefetchedChatAt = new Map<string, number>()

export function clearRemoteChatPrefetchCache() {
  inFlightChatPrefetches.clear()
  prefetchedChatAt.clear()
}

/** Pre-hydrate a remote chat's compact durable transcript on hover / pointer-down (#7114) so opening it renders
 * immediately from tabEvents. Deduplicates in-flight calls, skips already-hydrated sessions, and never throws. */
export async function prefetchRemoteChatHistory(
  sessionId: string | null | undefined,
  connectionId: string | null | undefined,
  workspacePath?: string,
): Promise<void> {
  if (!sessionId || !connectionId || connectionId === getRawActiveWorkspaceId()) return
  const chatStore = useChatStore.getState()
  if (chatStore.tabHistoryLoaded[sessionId] || chatStore.getTabEvents(sessionId).length > 0) return
  if (inFlightChatPrefetches.has(sessionId)) return
  const lastAt = prefetchedChatAt.get(sessionId)
  if (lastAt !== undefined && Date.now() - lastAt < CHAT_PREFETCH_COOLDOWN_MS) return

  registerRemoteSession(sessionId, connectionId)
  inFlightChatPrefetches.add(sessionId)
  const startedAt = Date.now()
  try {
    await hydrateTabEvents(sessionId, { workspacePath, compact: true })
    prefetchedChatAt.set(sessionId, Date.now())
    console.info('[CREW_PLACE]', {
      event: 'remote_chat_prefetch',
      session: sessionId,
      connection: connectionId,
      ms: Date.now() - startedAt,
    })
  } catch {
    // Best-effort prefetch; opening the chat still runs normal hydration.
    prefetchedChatAt.set(sessionId, Date.now())
  } finally {
    inFlightChatPrefetches.delete(sessionId)
  }
}
