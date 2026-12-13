import { create } from 'zustand'

/** The Company page's own tabs. Brain is a full screen of its own; its Company tab opens it. */
export type CompanyTab = 'bots' | 'skills' | 'teams' | 'vault' | 'dashboards' | 'costs' | 'signin'

/**
 * The Company page, over the workspace (the left menu's Company row): what the whole company shares, in tabs. It
 * closes when another place opens.
 */
export const useCompanyPageStore = create<{
  open: boolean; tab: CompanyTab
  setOpen: (open: boolean) => void; show: (tab?: CompanyTab) => void
}>(set => ({
  open: false, tab: 'bots',
  setOpen: open => set({ open }),
  show: tab => set(state => ({ open: true, tab: tab ?? state.tab })),
}))
