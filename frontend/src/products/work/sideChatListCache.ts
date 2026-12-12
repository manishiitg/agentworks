import { agentApi } from '../../services/api'
import type { AgentProfileSideChat } from '../../services/api-types'
import { captureChatIdentity, isChatIdentityCurrent } from '../../utils/chatIdentity'

const FRESH_MS = 3_000
type Entry = { at: number; rows: AgentProfileSideChat[] }

let cacheIdentity = -1
const entries = new Map<string, Entry>()
const inFlight = new Map<string, Promise<AgentProfileSideChat[]>>()

function ensureIdentity(identity: number) {
  if (cacheIdentity === identity) return
  cacheIdentity = identity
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
  const key = `${profileId}:${projectId}:${withMain ? 1 : 0}`
  if (!force) {
    const cached = entries.get(key)
    if (cached && Date.now() - cached.at < FRESH_MS) return [...cached.rows]
    const pending = inFlight.get(key)
    if (pending) return [...await pending]
  }
  const request: Promise<AgentProfileSideChat[]> = agentApi.listAgentProfileSideChats(profileId, projectId, withMain).then(rows => {
    const list = Array.isArray(rows) ? rows : []
    if (isChatIdentityCurrent(identity) && cacheIdentity === identity && inFlight.get(key) === request) {
      entries.set(key, { at: Date.now(), rows: list })
    }
    return list
  }).finally(() => {
    if (inFlight.get(key) === request) inFlight.delete(key)
  })
  inFlight.set(key, request)
  return [...await request]
}

export function peekProjectSideChats(
  profileId: string,
  projectId: string,
  withMain = false,
): AgentProfileSideChat[] | null {
  const identity = captureChatIdentity()
  if (cacheIdentity !== identity) return null
  const cached = entries.get(`${profileId}:${projectId}:${withMain ? 1 : 0}`)
  return cached ? [...cached.rows] : null
}

export function clearSideChatListCache() {
  cacheIdentity = -1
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
      const key = `work:${detail.projectId}:${flag}`
      entries.delete(key)
      inFlight.delete(key)
    }
  }
  window.dispatchEvent(new CustomEvent(projectChatCreated, { detail }))
}
