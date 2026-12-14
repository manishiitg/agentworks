import { remoteProjectConnection } from '../../utils/remoteSessions'
import { getRawActiveWorkspaceId } from '../../utils/desktopConnection'
import { sidebarRefused } from './sidebarRead'
import { agentApi } from '../../services/api'
import type { AgentProfileSideChat } from '../../services/api-types'
import { captureChatIdentity, isChatIdentityCurrent } from '../../utils/chatIdentity'

const listKey = (profile: string, project: string, main: boolean, connection = remoteProjectConnection(project) ?? getRawActiveWorkspaceId()) =>
  JSON.stringify([profile, project, main, connection])

const FRESH_MS = 3_000
type Entry = { at: number; rows: AgentProfileSideChat[] }

// Forced refreshes replace inFlight entries, but older callers still await
// their own promises. A refusal applies to all overlapping reads in this scope.
type ReadScope = { pending: number; refusal?: unknown }
const scopes = new Map<string, ReadScope>()

let cacheIdentity = -1
const entries = new Map<string, Entry>()
const inFlight = new Map<string, Promise<AgentProfileSideChat[]>>()

function ensureIdentity(identity: number) {
  if (cacheIdentity === identity) return
  cacheIdentity = identity
  scopes.clear()
  entries.clear()
  inFlight.clear()
}

/**
 * Deduplicates concurrent and back-to-back side-chat list reads across the
 * sidebar and WorkSurface within the current chat identity. Always returns a
 * shallow copy so callers cannot mutate cached rows.
 */
export async function listProjectSideChats(
  profileId: string,
  projectId: string,
  withMain = false,
  force = false,
): Promise<AgentProfileSideChat[]> {
  const identity = captureChatIdentity()
  ensureIdentity(identity)
  const connection = remoteProjectConnection(projectId) ?? getRawActiveWorkspaceId()
  const key = listKey(profileId, projectId, withMain, connection)
  if (!force) {
    const cached = entries.get(key)
    if (cached && Date.now() - cached.at < FRESH_MS) return [...cached.rows]
  }
  const pending = !force && inFlight.get(key)
  const request = pending || agentApi.listAgentProfileSideChats(profileId, projectId, withMain)
  if (!pending) inFlight.set(key, request)
  const scopeKey = listKey(profileId, projectId, false, connection)
  const scope: ReadScope = scopes.get(scopeKey) ?? { pending: 0 }
  scopes.set(scopeKey, scope)
  scope.pending++
  try {
    const rows = await request
    if (scope.refusal) throw scope.refusal
    const list = Array.isArray(rows) ? rows : []
    if (isChatIdentityCurrent(identity) && cacheIdentity === identity && inFlight.get(key) === request) {
      entries.set(key, { at: Date.now(), rows: list })
    }
    return [...list]
  } catch (error) {
    if (sidebarRefused(error) && isChatIdentityCurrent(identity) && scopes.get(scopeKey) === scope) {
      scope.refusal = error
      scopes.delete(scopeKey)
      for (const flag of [false, true]) {
        const related = listKey(profileId, projectId, flag, connection)
        entries.delete(related)
        inFlight.delete(related)
      }
    }
    throw scope.refusal ?? error
  } finally {
    if (--scope.pending === 0 && scopes.get(scopeKey) === scope) scopes.delete(scopeKey)
    if (inFlight.get(key) === request) inFlight.delete(key)
  }
}

export function peekProjectSideChats(
  profileId: string,
  projectId: string,
  withMain = false,
): AgentProfileSideChat[] | null {
  const identity = captureChatIdentity()
  if (cacheIdentity !== identity) return null
  const cached = entries.get(listKey(profileId, projectId, withMain))
  return cached ? [...cached.rows] : null
}

export function clearSideChatListCache() {
  cacheIdentity = -1
  scopes.clear()
  entries.clear()
  inFlight.clear()
}

// The inactive sidebar keeps its own snapshot, especially on SSH. Forward a
// confirmed creation immediately rather than polling or waiting for its timer.
export const projectChatCreated = 'agentworks:project-chat-created'
export type ProjectChatCreated = { projectId: string; connectionId: string; identity: number; chat: AgentProfileSideChat }

export function withCreatedChats(rows: AgentProfileSideChat[], additions: AgentProfileSideChat[]) {
  if (!additions.length) return rows
  const keys = new Set(rows.map(row => row.conversation_key))
  return [...additions.filter(row => !keys.has(row.conversation_key)), ...rows]
}

export function publishProjectChatCreated(detail: ProjectChatCreated) {
  if (!isChatIdentityCurrent(detail.identity)) return
  if (cacheIdentity === detail.identity) {
    for (const flag of [0, 1]) {
      const key = listKey('work', detail.projectId, !!flag, detail.connectionId)
      entries.delete(key)
      inFlight.delete(key)
    }
  }
  window.dispatchEvent(new CustomEvent(projectChatCreated, { detail }))
}
