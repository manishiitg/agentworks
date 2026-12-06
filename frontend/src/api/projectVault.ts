import { agentApi } from '../services/api'

export type VaultItemKind = 'mcp' | 'shared_secret' | 'google' | 'slack' | 'computer'
export type VaultItemLocation = 'mac' | 'server'
export type ProjectVaultRole = 'owner' | 'co_owner' | 'user' | 'reader' | ''

export interface ProjectVaultItem {
  id: string; name: string; kind: VaultItemKind; provider?: string; owner?: string
  /** Whose it is, in plain words: "you", a Company group's name or "the project's owner". */
  source?: string
  /** Where the item lives: "mac" ("On this Mac") or "server" ("On the server"). */
  location?: VaultItemLocation
  account_email?: string
  app?: string
  /** An app each person signs in to themselves (never copied to a Team). */
  sign_in?: boolean
  status: 'connected' | 'needs_attention' | 'stored' | 'online' | 'offline'
  selected: boolean; can_select: boolean; can_reveal?: boolean
  /** Server-decided: true for Project vault items when the caller is an owner or co-owner. */
  can_remove?: boolean
  /** Server-decided: true for personal server keys an owner/co-owner can copy into the Project vault. */
  can_copy_to_project?: boolean
  /** True when the online project's own Project vault has a key or app that takes priority. */
  overridden_by_project?: boolean
  /** Names of the person's own projects that use this item (Yours only). */
  used_in?: string[]
}
export interface ProjectVaultGroup {
  id: string; name: string; sharing: string; project: boolean
  /** Server-decided initial collapsed state (true for Your personal vault on online projects). */
  collapsed?: boolean
  items: ProjectVaultItem[]
}
export interface ProjectVaultInventory {
  vaults: ProjectVaultGroup[]; notices: string[]
  selected_servers: string[]; selected_global_secret_names: string[]
  /** "Use all my apps automatically": on = every permitted Vault app, off = only the chosen ones. */
  use_all_vault_apps: boolean
  /** Where this project runs: "server" or "mac". */
  project_place?: VaultItemLocation
  /** Online server Crew ID when project_vault_mode is true. */
  crew_id?: string
  /** True for an online server Crew using its shared Project vault instead of personal selections. */
  project_vault_mode?: boolean
  /** Server-decided: true only for the server Crew's main owner and active co-owners. */
  can_edit_project_vault?: boolean
  /** Server-decided caller role on this project. */
  role?: ProjectVaultRole
}

export function vaultLocationLabel(location?: VaultItemLocation): string | null {
  if (location === 'mac') return 'On this Mac'
  if (location === 'server') return 'On the server'
  return null
}

export async function loadProjectVault(workspacePath: string): Promise<ProjectVaultInventory> {
  return JSON.parse(await agentApi.myVaultsOp({ operation: 'project', workspace_path: workspacePath })) as ProjectVaultInventory
}

/** Turns "Use all my apps automatically" on or off for the project; the server decides and saves it. */
export async function setUseAllVaultApps(workspacePath: string, on: boolean): Promise<ProjectVaultInventory> {
  return JSON.parse(await agentApi.myVaultsOp({ operation: 'project_select', workspace_path: workspacePath,
    kind: 'all_vault_apps', item_id: '', selected: on })) as ProjectVaultInventory
}

/** The server edits one item through the existing native settings services. */
export async function selectProjectVaultItem(workspacePath: string, item: ProjectVaultItem): Promise<ProjectVaultInventory> {
  return JSON.parse(await agentApi.myVaultsOp({ operation: 'project_select', workspace_path: workspacePath,
    kind: item.kind, item_id: item.id, selected: !item.selected })) as ProjectVaultInventory
}

/** Copies a personal server secret into this online project's Project vault server-to-server (owner/co-owners only). */
export async function copyPersonalSecretToProjectVault(workspacePath: string, name: string): Promise<ProjectVaultInventory> {
  return JSON.parse(await agentApi.myVaultsOp({ operation: 'project_copy_secret', workspace_path: workspacePath, name })) as ProjectVaultInventory
}

/** Removes a secret from an online project's Project vault (owner/co-owners only). */
export async function removeProjectVaultSecret(crewId: string, name: string): Promise<string> {
  return agentApi.myVaultsOp({ operation: 'remove_secret', crew_id: crewId, name })
}

/** Removes an app connection from an online project's Project vault (owner/co-owners only). */
export async function removeProjectVaultConnection(crewId: string, connectionId: string): Promise<string> {
  return agentApi.myVaultsOp({ operation: 'remove_connection', crew_id: crewId, connection_id: connectionId })
}

/** Starts OAuth sign-in for an app connection in an online project's Project vault (owner/co-owners only). */
export async function signInProjectVaultConnection(crewId: string, connectionId: string): Promise<{ auth_url?: string; message?: string }> {
  const raw = await agentApi.myVaultsOp({ operation: 'sign_in', crew_id: crewId, connection_id: connectionId })
  try { return JSON.parse(raw) as { auth_url?: string; message?: string } }
  catch { return { message: raw } }
}
