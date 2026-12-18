import { create } from 'zustand'

/** The Company page's own tabs (Vault & MCP endpoint #8752; Bots/Agents #8828/#8903; GitHub-backed Brain #8870). */
export type CompanyTab = 'skills' | 'bots' | 'agents' | 'teams' | 'vault' | 'endpoint' | 'dashboards' | 'costs' | 'signin' | 'brain'

const normalizeCompanyTab = (tab?: CompanyTab): CompanyTab | undefined => (tab === 'agents' ? 'bots' : tab)

/** The Teams tab's two views (owner, 15 Dec, #8127): the company Teams list, and the Overview of who is working where. */
export type CompanyTeamsView = 'teams' | 'overview'

/** The Vault tab's sub-views inside Organization › Vault (owner, 17 Dec, #8752). Regular members see only Keys. */
export type CompanyVaultView = 'keys' | 'mcps'

export interface ShowVaultOptions {
  endpoint?: boolean
  browseCatalog?: boolean
}

export type CompanyTeamFilter = { id: string; name: string }

/**
 * The Company page, over the workspace (the left menu's Company row): what the whole company shares, in tabs. It
 * closes when another place opens.
 */
export const useCompanyPageStore = create<{
  open: boolean; tab: CompanyTab; teamsView: CompanyTeamsView
  vaultView: CompanyVaultView; vaultEndpoint: boolean; vaultBrowseCatalog: boolean
  teamFilter: CompanyTeamFilter | null
  setOpen: (open: boolean) => void; show: (tab?: CompanyTab, teamsView?: CompanyTeamsView) => void
  setTeamsView: (teamsView: CompanyTeamsView) => void
  setVaultView: (vaultView: CompanyVaultView) => void
  setVaultEndpoint: (open: boolean) => void
  setVaultBrowseCatalog: (open: boolean) => void
  setTeamFilter: (team: CompanyTeamFilter | null) => void
  showVault: (view?: CompanyVaultView, opts?: ShowVaultOptions) => void
  showForTeam: (tab: 'skills' | 'vault' | 'brain', team: CompanyTeamFilter, vaultView?: CompanyVaultView) => void
}>(set => ({
  open: false, tab: 'vault', teamsView: 'teams',
  vaultView: 'keys', vaultEndpoint: false, vaultBrowseCatalog: false,
  teamFilter: null,
  setOpen: open => set({ open }),
  show: (tab, teamsView) => set(state => ({ open: true, tab: normalizeCompanyTab(tab) ?? state.tab, teamsView: teamsView ?? state.teamsView })),
  setTeamsView: teamsView => set({ teamsView }),
  setVaultView: vaultView => set({ vaultView, vaultEndpoint: false, vaultBrowseCatalog: false }),
  setVaultEndpoint: vaultEndpoint => set({ vaultEndpoint }),
  setVaultBrowseCatalog: vaultBrowseCatalog => set({ vaultBrowseCatalog }),
  setTeamFilter: teamFilter => set({ teamFilter }),
  showVault: (view, opts) => set(state => ({
    open: true,
    tab: opts?.endpoint ? 'endpoint' : 'vault',
    vaultView: view ?? state.vaultView,
    vaultEndpoint: opts?.endpoint ?? false,
    vaultBrowseCatalog: opts?.browseCatalog ?? false,
  })),
  showForTeam: (tab, team, vaultView) => set(state => ({
    open: true,
    tab,
    teamFilter: team,
    vaultView: vaultView ?? state.vaultView,
    vaultEndpoint: false,
    vaultBrowseCatalog: false,
  })),
}))

/** Map legacy standalone Vault panel IDs into Organization › Vault (#8752). */
export function openOrganizationVaultPanel(panel?: string | null): void {
  const showVault = useCompanyPageStore.getState().showVault
  switch ((panel || '').trim().toLowerCase()) {
    case 'servers':
    case 'mcps':
    case 'access':
    case 'people':
      showVault('mcps', { browseCatalog: false, endpoint: false })
      return
    case 'available-mcps':
      showVault('mcps', { browseCatalog: true, endpoint: false })
      return
    case 'connect':
    case 'endpoint':
      showVault(undefined, { endpoint: true })
      return
    case 'secrets':
    case 'keys':
    case 'audit':
    default:
      showVault('keys', { endpoint: false })
  }
}
