import { useEffect, useState } from 'react'
import { ownerShortName } from '../../components/chat/chatTabName'
import type { TeamPanelReachableAgent } from '../../generated/team'
import type { TeamTabAgent, TeamTabView } from './teamApi'
import type { DirectAskAgent } from './terminalConversationSelection'

/** StageTest flag check provided by Team Module Manager on TeamTabView (`view.unified_share`). */
export function isUnifiedShareEnabled(view?: TeamTabView | null): boolean {
  return (view as { unified_share?: boolean } | null | undefined)?.unified_share === true
}

/** Optional server-enforced pair expiry timestamp (UTC RFC3339) from Shared agents build's contract. */
export function pairExpiresAtOf(agent?: TeamTabAgent | null): string | undefined {
  if (!agent) return undefined
  const direct = (agent as { pair_expires_at?: string }).pair_expires_at
  if (typeof direct === 'string' && direct.trim()) return direct.trim()
  const nested = (agent.pair as { expires_at?: string } | undefined)?.expires_at
  if (typeof nested === 'string' && nested.trim()) return nested.trim()
  return undefined
}

export interface PairCountdownState {
  expired: boolean
  label: string
}

/** Formats remaining time for a timed full-chat share (`28m left`, `1h 5m left`). */
export function formatRemainingCountdown(expiresAt?: string, nowMs = Date.now()): PairCountdownState | null {
  if (!expiresAt) return null
  const targetMs = Date.parse(expiresAt)
  if (!Number.isFinite(targetMs)) return null
  const diffMs = targetMs - nowMs
  if (diffMs <= 0) return { expired: true, label: '' }
  const totalMinutes = Math.max(1, Math.ceil(diffMs / 60_000))
  if (totalMinutes < 60) return { expired: false, label: `${totalMinutes}m left` }
  const hours = Math.floor(totalMinutes / 60)
  const mins = totalMinutes % 60
  return { expired: false, label: mins > 0 ? `${hours}h ${mins}m left` : `${hours}h left` }
}

/** Live countdown for a timed full-chat share; flips to `expired: true` at the exact expiry boundary. */
export function usePairCountdown(expiresAt?: string): PairCountdownState | null {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    if (!expiresAt) return
    const targetMs = Date.parse(expiresAt)
    if (!Number.isFinite(targetMs)) return
    setNow(Date.now())
    const remaining = targetMs - Date.now()
    if (remaining <= 0) return
    const exactTimeout = window.setTimeout(() => setNow(Date.now()), Math.min(remaining + 25, 2_147_483_647))
    const interval = window.setInterval(() => setNow(Date.now()), 15_000)
    return () => {
      window.clearTimeout(exactTimeout)
      window.clearInterval(interval)
    }
  }, [expiresAt])
  return formatRemainingCountdown(expiresAt, now)
}

/** Server error codes indicating a full-chat share ended, expired, or was downgraded. */
export const PAIR_SESSION_ENDED_CODES = new Set([
  'pair_expired',
  'not_shared',
  'chat_not_writable',
  'chat_not_shared',
  'chat_private',
  'agent_not_found',
  'agent_unavailable',
  'view_only',
  'pair_view_only',
])

export function isPairExpiredCode(code?: string): boolean {
  return code === 'pair_expired'
}

export function isPairDowngradedToViewCode(code?: string): boolean {
  return code === 'chat_not_writable' || code === 'view_only' || code === 'pair_view_only'
}

export function isPairRevokedCode(code?: string): boolean {
  return (
    code === 'pair_expired' ||
    code === 'not_shared' ||
    code === 'chat_private' ||
    code === 'chat_not_shared' ||
    code === 'agent_not_found' ||
    code === 'agent_unavailable'
  )
}

/** Ask permission stays strictly independent of Full chat; requires explicit Ask grant + reachable address. */
export function canAskSeparatelyFromAgent(agent?: TeamTabAgent | null, reach?: TeamPanelReachableAgent | null): boolean {
  const address = reach?.address || agent?.address
  if (!address) return false
  return Boolean(agent?.shared || agent?.org_shared || agent?.can_message)
}

export function directAskAgentFromTeamRow(
  projectId: string,
  projectName: string | undefined,
  connection: string | undefined,
  agent?: TeamTabAgent | null,
  reach?: TeamPanelReachableAgent | null,
  fallbackOwner?: string,
): DirectAskAgent | null {
  const address = reach?.address || agent?.address
  const id = agent?.id || reach?.agent_id
  if (!address || !id) return null
  const ownerName = ownerShortName(agent?.owner_name || reach?.person || fallbackOwner || '') || undefined
  return {
    id,
    name: agent?.name || reach?.name || 'Agent',
    address,
    ownerId: agent?.owner_id || reach?.person_id || undefined,
    ownerName,
    avatarUrl: agent?.avatar_url || reach?.avatar_url,
    avatarColor: agent?.avatar_color || reach?.avatar_color,
    avatarIcon: agent?.avatar_icon || reach?.avatar_icon,
    purpose: agent?.purpose || reach?.purpose || undefined,
    examples: agent?.examples || reach?.examples,
    questionsOnly: Boolean(agent?.questions_only),
    online: reach?.online ?? agent?.online,
    working: agent?.activity === 'running' || reach?.activity === 'running',
    place: agent?.place || reach?.place || undefined,
    projectId,
    projectName,
    connection,
    source: 'team',
  }
}
