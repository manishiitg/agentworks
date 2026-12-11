import { agentApi } from '../services/api'
import type {
  ProjectVaultGroup,
  ProjectVaultInventory,
  ProjectVaultItem,
  ProjectVaultRole,
  VaultItemKind,
  VaultItemLocation,
  VaultItemStatus,
} from '../generated/project-vault'

export type {
  ProjectVaultGroup,
  ProjectVaultInventory,
  ProjectVaultItem,
  ProjectVaultRole,
  VaultItemKind,
  VaultItemLocation,
  VaultItemStatus,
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

/** Moves one of the person's own keys or apps between this Mac and all their computers. `needs_replace` means a different value already has that name there: ask, then call again with replace. */
export async function setVaultItemPlace(item: ProjectVaultItem, place: 'mac' | 'all', replace = false): Promise<{ moved: boolean; needs_replace?: boolean; message: string }> {
  return JSON.parse(await agentApi.myVaultsOp({ operation: 'set_place', kind: item.kind, item_id: item.id, place, replace })) as { moved: boolean; needs_replace?: boolean; message: string }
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
