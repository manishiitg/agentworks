import { create } from 'zustand'

/** The Company page's own tabs. Brain is a full screen of its own; its Company tab opens it. */
export type CompanyTab = 'bots' | 'skills' | 'teams' | 'vault' | 'dashboards' | 'costs' | 'signin'

/** The Teams tab's two views (owner, 15 Dec, #8127): the company Teams list, and the Overview of who is working where. */
export type CompanyTeamsView = 'teams' | 'overview'

/**
 * The Company page, over the workspace (the left menu's Company row): what the whole company shares, in tabs. It
 * closes when another place opens.
 */
export const useCompanyPageStore = create<{
  open: boolean; tab: CompanyTab; teamsView: CompanyTeamsView
  setOpen: (open: boolean) => void; show: (tab?: CompanyTab, teamsView?: CompanyTeamsView) => void
  setTeamsView: (teamsView: CompanyTeamsView) => void
}>(set => ({
  open: false, tab: 'bots', teamsView: 'teams',
  setOpen: open => set({ open }),
  show: (tab, teamsView) => set(state => ({ open: true, tab: tab ?? state.tab, teamsView: teamsView ?? state.teamsView })),
  setTeamsView: teamsView => set({ teamsView }),
}))
