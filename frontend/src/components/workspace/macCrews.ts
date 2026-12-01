// Crews that live on the owner's Mac and are reached through the server's
// relay twin (PLAT-856-509, Phase 1 contract section 5). The server decides
// every field; the list only formats them.
import type { SidebarMacCrewState, SidebarMacInfo, WorkspaceNavigationItem } from '../../generated/sidebar'

export type MacInfo = SidebarMacInfo
export type MacCrewState = SidebarMacCrewState
export type CrewLocationFields = Partial<Pick<WorkspaceNavigationItem, 'location' | 'mac' | 'state' | 'where' | 'owned_by_caller'>>

function clock(at: string | undefined, now: Date): string {
  if (!at) return ''
  const when = new Date(at)
  if (Number.isNaN(when.getTime())) return ''
  const sameDay = when.toDateString() === now.toDateString()
  return sameDay
    ? when.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
    : when.toLocaleDateString([], { day: 'numeric', month: 'short' })
}

/** One short line under a Mac Crew's name. */
export function macCrewStateText(state: MacCrewState | undefined, now = new Date()): string {
  if (!state) return ''
  if (state.state === 'working') return state.last_line ? `Working · ${state.last_line}` : 'Working…'
  if (state.state === 'waiting') return state.last_line ? `Waiting for you · ${state.last_line}` : 'Waiting for you'
  const at = clock(state.at, now)
  return at ? `Idle · last reply ${at}` : 'Idle'
}
