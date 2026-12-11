import type { ActiveSessionInfo } from '../services/api-types'

/** A chat's live status wherever it runs: this window's server, a machine or online (#7026). */
export function chatSessionInfo(state: { activeSessionsCache: ActiveSessionInfo[]; elsewhereSessions?: Record<string, ActiveSessionInfo> }, sessionId?: string | null): ActiveSessionInfo | undefined {
  if (!sessionId) return undefined
  return state.activeSessionsCache.find(session => session.session_id === sessionId) ?? state.elsewhereSessions?.[sessionId]
}
