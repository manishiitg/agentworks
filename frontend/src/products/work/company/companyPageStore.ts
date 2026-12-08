import { create } from 'zustand'

/** The Company page's own tabs. Brain is a full screen of its own; its Company tab opens it. */
export type CompanyTab = 'bots' | 'skills' | 'teams' | 'vault' | 'dashboards' | 'costs' | 'signin'

/**
 * The Company page, over the workspace (the left menu's Company row): what the whole company shares, in tabs. With
 * `chat` it is your own private chat with one bot, opened from its card on the Bots tab. It closes when another place
 * opens.
 */
export const useCompanyPageStore = create<{
  open: boolean; tab: CompanyTab; chat: string | null
  setOpen: (open: boolean) => void; show: (tab?: CompanyTab) => void; openChat: (bot: string) => void
}>(set => ({
  open: false, tab: 'bots', chat: null,
  setOpen: open => set(open ? { open } : { open, chat: null }),
  show: tab => set(state => ({ open: true, chat: null, tab: tab ?? state.tab })),
  openChat: bot => set({ open: true, tab: 'bots', chat: bot }),
}))
