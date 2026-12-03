import { create } from 'zustand'

/** A project's dashboard opened from the left menu (owner, 29 Nov: "open a full width dashboard… that's why we add
 * this to left menu"): it takes the main area in place of the agent chat, like the Bots page, and closes when
 * another place or agent opens. Side by side with the chat was tried and dropped (owner, 3 Dec: too cramped; "just
 * keeping open in new tab"). */
export type ProjectDashboardPage = { projectId: string; workspace: string; path?: string; title: string }
export const useProjectDashboardPage = create<{ page: ProjectDashboardPage | null; open: (page: ProjectDashboardPage) => void; close: () => void }>(set => ({
  page: null,
  open: page => set({ page }),
  close: () => set({ page: null }),
}))
