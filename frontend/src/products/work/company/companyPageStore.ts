import { create } from 'zustand'

/** The Company page's own tabs. Brain is a full screen of its own; its Company tab opens it. */
export type CompanyTab = 'skills' | 'teams' | 'vault' | 'dashboards' | 'costs' | 'signin'

/** The Teams tab's two views (owner, 15 Dec, #8127): the company Teams list, and the Overview of who is working where. */
export type CompanyTeamsView = 'teams' | 'overview'

/** The Vault tab's sub-views inside Organization › Vault (owner, 17 Dec, #8752). Regular members see only Keys. */
export type CompanyVaultView = 'keys' | 'mcps' | 'access' | 'audit'

export type CompanyVaultAccessTab = 'groups' | 'users'

export interface ShowVaultOptions {
  endpoint?: boolean
  browseCatalog?: boolean
  accessTab?: CompanyVaultAccessTab
}

/**
 * The Company page, over the workspace (the left menu's Company row): what the whole company shares, in tabs. It
 * closes when another place opens.
 */
export const useCompanyPageStore = create<{
  open: boolean; tab: CompanyTab; teamsView: CompanyTeamsView
  vaultView: CompanyVaultView; vaultEndpoint: boolean; vaultBrowseCatalog: boolean; vaultAccessTab: CompanyVaultAccessTab
  setOpen: (open: boolean) => void; show: (tab?: CompanyTab, teamsView?: CompanyTeamsView) => void
  setTeamsView: (teamsView: CompanyTeamsView) => void
  setVaultView: (vaultView: CompanyVaultView) => void
  setVaultEndpoint: (open: boolean) => void
  setVaultBrowseCatalog: (open: boolean) => void
  setVaultAccessTab: (tab: CompanyVaultAccessTab) => void
  showVault: (view?: CompanyVaultView, opts?: ShowVaultOptions) => void
}>(set => ({
  open: false, tab: 'teams', teamsView: 'teams',
  vaultView: 'keys', vaultEndpoint: false, vaultBrowseCatalog: false, vaultAccessTab: 'groups',
  setOpen: open => set({ open }),
  show: (tab, teamsView) => set(state => ({ open: true, tab: tab ?? state.tab, teamsView: teamsView ?? state.teamsView })),
  setTeamsView: teamsView => set({ teamsView }),
  setVaultView: vaultView => set({ vaultView, vaultEndpoint: false, vaultBrowseCatalog: false }),
  setVaultEndpoint: vaultEndpoint => set({ vaultEndpoint }),
  setVaultBrowseCatalog: vaultBrowseCatalog => set({ vaultBrowseCatalog }),
  setVaultAccessTab: vaultAccessTab => set({ vaultAccessTab }),
  showVault: (view, opts) => set(state => ({
    open: true,
    tab: 'vault',
    vaultView: view ?? state.vaultView,
    vaultEndpoint: opts?.endpoint ?? false,
    vaultBrowseCatalog: opts?.browseCatalog ?? false,
    vaultAccessTab: opts?.accessTab ?? state.vaultAccessTab,
  })),
}))

/** Map legacy standalone Vault panel IDs into Organization › Vault (#8752). */
export function openOrganizationVaultPanel(panel?: string | null): void {
  const showVault = useCompanyPageStore.getState().showVault
  switch ((panel || '').trim().toLowerCase()) {
    case 'servers':
    case 'mcps':
      showVault('mcps', { browseCatalog: false, endpoint: false })
      return
    case 'available-mcps':
      showVault('mcps', { browseCatalog: true, endpoint: false })
      return
    case 'access':
      showVault('access', { accessTab: 'groups', endpoint: false })
      return
    case 'people':
      showVault('access', { accessTab: 'users', endpoint: false })
      return
    case 'audit':
      showVault('audit', { endpoint: false })
      return
    case 'connect':
    case 'endpoint':
      showVault(undefined, { endpoint: true })
      return
    case 'secrets':
    case 'keys':
    default:
      showVault('keys', { endpoint: false })
  }
}
