import { create } from 'zustand'
import { onChatIdentityInvalidate } from '../../utils/chatIdentity'

// A list read (even a warm one) doesn't mean the project has installed its
// tabs. Remember only successful reconciliations, not rows or tab contents.
export const useRestoredSidebarTabs = create<ReadonlyMap<string, ReadonlySet<string>>>(() => new Map())
onChatIdentityInvalidate(() => useRestoredSidebarTabs.setState(new Map(), true))

export function sidebarTabScope(connection: string, user: string, profile: string, project: string) {
  return JSON.stringify([connection, user, profile, project])
}

export function markSidebarTabsRestored(scope: string, keys: string[]) {
  const restored = useRestoredSidebarTabs.getState()
  const previous = restored.get(scope)
  const next = new Set(keys)
  if (previous && previous.size === next.size && keys.every(key => previous.has(key))) return
  useRestoredSidebarTabs.setState(new Map(restored).set(scope, next), true)
}

export function sidebarAgentSource(selected: boolean, here: boolean, matchingProject: boolean, restoring: boolean, hasSnapshot: boolean, restored = false) {
  if (selected && matchingProject && (!restoring || !hasSnapshot)) return 'live'
  return !selected && here && restored ? 'by-tab' : 'listed'
}

export function sidebarRows<T extends { conversation_key: string; pinned?: boolean }>(
  orderedOwn: T[], openPins: Record<string, boolean | undefined>,
  source: ReturnType<typeof sidebarAgentSource>, failed: boolean, restored: ReadonlySet<string> | undefined,
) {
  const shown: T[] = [], hidden: T[] = [], closedAgents: T[] = []
  for (const chat of orderedOwn) {
    const key = chat.conversation_key
    if (chat.pinned === false || openPins[key] === false) hidden.push(chat)
    else if (source === 'by-tab' && restored?.has(key) && !Object.prototype.hasOwnProperty.call(openPins, key)) closedAgents.push(chat)
    else shown.push(chat)
  }
  return { shown, hidden, closedAgents, error: failed && orderedOwn.length === 0 }
}
