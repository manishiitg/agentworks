import type { SidebarList } from './sidebarData'

// A Team read has its own retry state; it cannot revoke the project's agents.
export function sidebarAgentLists<T extends { conversation_key: string }>(project: SidebarList<T>, team: SidebarList<T>) {
  const lists = project.state === 'revoked' ? [project] : [project, team]
  const seen = new Set<string>()
  const chats = lists.flatMap(list => list.rows).filter(row => {
    if (seen.has(row.conversation_key)) return false
    seen.add(row.conversation_key)
    return true
  })
  return { chats, lists }
}
