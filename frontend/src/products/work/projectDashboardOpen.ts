import { create } from 'zustand'

/** A project's dashboard opened from the left menu (owner, 29 Nov: "open a full width dashboard… that's why we add
 * this to left menu"): it takes the main area in place of the agent chat, like the Bots page, and closes when
 * another place or agent opens. With the chat beside it (owner, 3 Dec: chat on the left, the dashboard on the right)
 * the agent chat sits to its left, and choosing another agent keeps the dashboard and changes the chat. */
export type ProjectDashboardPage = { projectId: string; workspace: string; path?: string; title: string }
export const useProjectDashboardPage = create<{
  page: ProjectDashboardPage | null
  chatBeside: boolean
  open: (page: ProjectDashboardPage) => void
  close: () => void
  setChatBeside: (chatBeside: boolean) => void
}>(set => ({
  page: null,
  chatBeside: false,
  open: page => set({ page }),
  close: () => set({ page: null }),
  setChatBeside: chatBeside => set({ chatBeside }),
}))
