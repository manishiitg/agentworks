// The active connection can change before any of this project's tabs exist.
// Never interpret that transition as closing the project's visible chats.
export function sidebarAgentSource(selected: boolean, here: boolean, matchingProject: boolean, restoring: boolean, hasSnapshot: boolean) {
  if (selected && matchingProject && (!restoring || !hasSnapshot)) return 'live'
  if (selected || !here) return 'listed'
  return 'by-tab'
}
