import { sidebarTransient } from './sidebarRead'
import { remoteProjectConnection } from '../../utils/remoteSessions'
import type { AgentProfileSideChat } from '../../services/api-types'
import { getRawActiveWorkspaceId } from '../../stores/useWorkspaceConnectionStore'
import { captureChatIdentity } from '../../utils/chatIdentity'
import { onlinePlaceSideChats } from './onlinePlaces'
import { sshAgentSideChats } from './sshChatPlaces'
import { onlineAgentSideChats } from './teamApi'

// A project's agents that run somewhere else: online, on an SSH machine, or on this Mac for an online project. The open
// project and the left menu share this one list, so switching projects doesn't drop these rows and bring them back
// (owner, 10 Dec). A place that could not be read keeps what it listed last.
const kept = new Map<string, { at: number; places: AgentProfileSideChat[][] }>()
const currentReads = new Map<string, symbol>()
const MAX_KEPT = 64
const keyOf = (profileId: string, projectId: string) => JSON.stringify([captureChatIdentity(), remoteProjectConnection(projectId) ?? getRawActiveWorkspaceId(), profileId, projectId])

/** The agents elsewhere as last read, at once; empty until the first read. */
export function lastAgentsElsewhere(profileId: string, projectId: string): AgentProfileSideChat[] {
  return kept.get(keyOf(profileId, projectId))?.places.flat() ?? []
}

/** Reads the agents elsewhere; maxAgeMs reuses a read at most that old. */
export async function agentsElsewhere(profileId: string, projectId: string, maxAgeMs = 0): Promise<AgentProfileSideChat[]> {
  const key = keyOf(profileId, projectId)
  const saved = kept.get(key)
  if (saved && Date.now() - saved.at < maxAgeMs) return saved.places.flat()
  const request = Symbol()
  currentReads.set(key, request)
  const read = await Promise.allSettled([
    onlineAgentSideChats(profileId, projectId, undefined, saved?.places[0]),
    sshAgentSideChats(profileId, projectId),
    onlinePlaceSideChats(profileId, projectId),
  ])
  if (currentReads.get(key) !== request) return kept.get(key)?.places.flat() ?? []
  currentReads.delete(key)
  if (key !== keyOf(profileId, projectId)) return []
  const before = kept.get(key)?.places
  const places = read.map((result, index) => result.status === 'fulfilled' ? result.value : sidebarTransient(result.reason) ? before?.[index] ?? [] : [])
  kept.delete(key)
  if (kept.size >= MAX_KEPT) kept.delete(kept.keys().next().value!)
  kept.set(key, { at: Date.now(), places })
  return places.flat()
}
