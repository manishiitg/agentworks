import type { ActiveSessionInfo, RuntimeSnapshot } from '../services/api-types'

/** A chat's live status wherever it runs: this window's server, a machine or online (#7026). */
export function chatSessionInfo(
  state: { activeSessionsCache: ActiveSessionInfo[]; elsewhereSessions?: Record<string, ActiveSessionInfo> },
  sessionId?: string | null,
): ActiveSessionInfo | undefined {
  if (!sessionId) return undefined
  return state.activeSessionsCache?.find(session => session.session_id === sessionId) ?? state.elsewhereSessions?.[sessionId]
}

/** Picks the newer of two runtime snapshots (tolerates server restarts where revision resets). */
export function pickFresherRuntime(a?: RuntimeSnapshot, b?: RuntimeSnapshot): RuntimeSnapshot | undefined {
  if (!a) return b
  if (!b) return a
  const aTime = Date.parse(a.observed_at || '')
  const bTime = Date.parse(b.observed_at || '')
  if (Number.isFinite(aTime) && Number.isFinite(bTime) && aTime !== bTime) {
    return aTime > bTime ? a : b
  }
  if (a.generation === b.generation && a.revision !== b.revision) {
    return a.revision > b.revision ? a : b
  }
  return a
}

/** Authoritative runtime snapshot for a chat, combining live SSE/restore snapshots with active-session polls. */
export function chatSessionRuntime(
  state: {
    activeSessionsCache: ActiveSessionInfo[]
    elsewhereSessions?: Record<string, ActiveSessionInfo>
    sessionRuntimeStates?: Record<string, RuntimeSnapshot>
  },
  sessionId?: string | null,
): RuntimeSnapshot | undefined {
  if (!sessionId) return undefined
  return pickFresherRuntime(state.sessionRuntimeStates?.[sessionId], chatSessionInfo(state, sessionId)?.runtime_state)
}
