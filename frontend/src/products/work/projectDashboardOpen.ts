import { create } from 'zustand'

/** A project's dashboard opened from the left menu (owner, 29 Nov: "open a full width dashboard… that's why we add
 * this to left menu"): it takes the main area in place of the agent chat, like the Bots page, and closes when
 * another place or agent opens. With the chat below (owner, 3 Dec: "make dashboard smaller and then fit it with the
 * chat below it") the agent chat sits under it, and choosing another agent keeps the dashboard and changes the chat. */
export type ProjectDashboardPage = { projectId: string; workspace: string; path?: string; title: string }
export const useProjectDashboardPage = create<{
  page: ProjectDashboardPage | null
  chatBelow: boolean
  open: (page: ProjectDashboardPage) => void
  close: () => void
  setChatBelow: (chatBelow: boolean) => void
}>(set => ({
  page: null,
  chatBelow: false,
  open: page => set({ page }),
  close: () => set({ page: null }),
  setChatBelow: chatBelow => set({ chatBelow }),
}))
