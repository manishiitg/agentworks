import { create } from 'zustand'
import { getRawActiveWorkspaceId } from '../../utils/desktopConnection'
import { setRemoteDashboardFolder } from '../../utils/remoteSessions'

/** A project's dashboard opened from the left menu (owner, 29 Nov: "open a full width dashboard… that's why we add
 * this to left menu"): it takes the main area in place of the agent chat, like the Company page, and closes when
 * another place or agent opens. Side by side with the chat was tried and dropped (owner, 3 Dec: too cramped; "just
 * keeping open in new tab"). A project on another connection (an online project seen from the Mac) opens the same way
 * (owner, 4 Dec): its connection routes the page's requests to that server while it is open. */
/** appId: this project's own saved app, whose links say what it uses (#8041). */
export type ProjectDashboardPage = { removableId?: string; appId?: string; projectId: string; workspace: string; path?: string; title: string; connection?: string }
/** Selection, navigation and the mounted report must agree even when two servers use the same path. */
export function projectDashboardKey(page: ProjectDashboardPage) {
  return JSON.stringify([page.connection ?? getRawActiveWorkspaceId(), page.projectId, page.workspace, page.path || ''])
}

export const useProjectDashboardPage = create<{ page: ProjectDashboardPage | null; open: (page: ProjectDashboardPage) => void; close: () => void }>(set => ({
  page: null,
  // Set before the page renders, so its first reads already go to the right server.
  open: page => {
    if (typeof window !== 'undefined') window.dispatchEvent(new Event('agentworks:close-sidebar-tool-tab'))
    setRemoteDashboardFolder(page.workspace, page.connection)
    set({ page })
  },
  close: () => {
    set(state => {
      if (!state.page) return state
      setRemoteDashboardFolder()
      return { page: null }
    })
  },
}))
