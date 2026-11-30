import type { ActiveSessionInfo } from '../services/api-types'

/** A running session with no progress for 10+ minutes is flagged as stuck. */
export const STUCK_IDLE_MS = 10 * 60_000

/** Show finished/failed/stopped sessions from the last 30 minutes (up to 5 rows). */
export const RECENTLY_FINISHED_WINDOW_MS = 30 * 60_000
export const RECENTLY_FINISHED_LIMIT = 5

/** Strips noisy MCP server prefixes (e.g. mcp__api-bridge__wait_for_bg -> wait_for_bg). */
export function formatLiveStepLabel(step?: string | null): string {
  const trimmed = (step || '').trim()
  if (!trimmed) return ''
  return trimmed.replace(/\bmcp__[a-z0-9-]+__/gi, '')
}

export function finishedAtMs(session: Pick<ActiveSessionInfo, 'runtime_state' | 'last_activity'>): number {
  const iso = session.runtime_state?.completed_at || session.last_activity
  const ms = Date.parse(iso || '')
  return Number.isFinite(ms) && ms > 0 ? ms : 0
}

export function finishedStatusKind(session: Pick<ActiveSessionInfo, 'status' | 'runtime_state'>): 'completed' | 'failed' | 'stopped' {
  const phase = (session.runtime_state?.phase || '').toLowerCase().trim()
  const status = (session.status || '').toLowerCase().trim()
  if (phase === 'failed' || status === 'failed' || status === 'error') return 'failed'
  if (phase === 'canceled' || status === 'stopped' || status === 'canceled' || status === 'cancelled') return 'stopped'
  return 'completed'
}

export function formatElapsed(iso?: string, now = Date.now()): string {
  if (!iso) return ''
  const started = Date.parse(iso)
  if (!Number.isFinite(started) || started <= 0) return ''
  const sec = Math.max(0, Math.floor((now - started) / 1000))
  if (sec < 60) return `${sec}s`
  const min = Math.floor(sec / 60)
  if (min < 60) return `${min}m`
  const hours = Math.floor(min / 60)
  const remMin = min % 60
  return remMin > 0 ? `${hours}h ${remMin}m` : `${hours}h`
}

export function formatTokensShort(tokens: number): string {
  if (tokens >= 1_000_000) return `${(tokens / 1_000_000).toFixed(1)}M tok`
  if (tokens >= 1_000) return `${Math.round(tokens / 1_000)}k tok`
  return `${Math.round(tokens)} tok`
}

/** Shows dollar cost when priced (> 0), otherwise falls back to token count for subscription CLIs. */
export function formatBurn(costUsd?: number, totalTokens?: number): { label: string; isCost: boolean; title: string } | null {
  const hasCost = typeof costUsd === 'number' && Number.isFinite(costUsd) && costUsd > 0
  const hasTokens = typeof totalTokens === 'number' && Number.isFinite(totalTokens) && totalTokens > 0
  if (hasCost) {
    const costLabel = costUsd < 0.01 ? '<$0.01' : `$${costUsd.toFixed(2)}`
    const title = hasTokens ? `${costLabel} (${formatTokensShort(totalTokens)})` : costLabel
    return { label: costLabel, isCost: true, title }
  }
  if (hasTokens) {
    const tokLabel = formatTokensShort(totalTokens)
    return { label: tokLabel, isCost: false, title: `Subscription / unpriced (${tokLabel})` }
  }
  return null
}

/** Uses the server's stuck_reason when present; otherwise flags running sessions idle past STUCK_IDLE_MS.
 * Sessions intentionally waiting on a background agent/watcher are not flagged as idle-stuck (#5067). */
export function deriveStuckReason(session: ActiveSessionInfo, tone: string, now = Date.now()): string | null {
  if (session.stuck_reason?.trim()) return session.stuck_reason.trim()
  if (tone !== 'running' || session.has_running_background_agents) return null
  const progressIso = session.runtime_state?.last_progress_at || session.last_activity
  const lastMs = Date.parse(progressIso || '')
  if (!Number.isFinite(lastMs) || lastMs <= 0) return null
  if (now - lastMs >= STUCK_IDLE_MS) {
    const mins = Math.floor((now - lastMs) / 60_000)
    return `Stuck · idle ${mins}m`
  }
  return null
}
