import { create } from 'zustand'

/**
 * The Bots page (#4545), over the workspace. Without `chat` it is the directory of bots shared with you (the left
 * menu's Bots row). With `chat` it is your own private chat with one bot, opened from its card. It closes when
 * another place opens.
 */
export const useBotsPageStore = create<{
  open: boolean; chat: string | null
  setOpen: (open: boolean) => void; show: () => void; openChat: (bot: string) => void
}>(set => ({
  open: false, chat: null,
  setOpen: open => set(open ? { open } : { open, chat: null }),
  show: () => set({ open: true, chat: null }),
  openChat: bot => set({ open: true, chat: bot }),
}))
