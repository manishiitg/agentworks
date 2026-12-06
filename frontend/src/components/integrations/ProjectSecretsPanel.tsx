import { useState } from 'react'
import { SecretSelectionSection } from '../secrets/SecretSelectionSection'
import { useCanWriteWorkflow } from '../../hooks/useCanWriteWorkflow'
import { ProjectVaultPanel } from './ProjectVaultPanel'
import type { ProjectVaultInventory } from '../../api/projectVault'

/** The Vault secrets this project uses. Online server Crews show their shared Project vault; Mac projects tick from Vault. */
export function ProjectSecretsPanel({ workspacePath, onSelectionSaved, tabId }: {
 workspacePath:string;tabId?:string
 onSelectionSaved?:(inventory:ProjectVaultInventory)=>void
}) {
 const canWrite=useCanWriteWorkflow(workspacePath)
 const [projectVaultMode, setProjectVaultMode] = useState(false)
 return <SecretSelectionSection workflowPath={workspacePath} workspaceSecretHeading="Secrets" hideAddAction={projectVaultMode}
  inventory={<ProjectVaultPanel workspacePath={workspacePath} tabId={tabId} disabled={!canWrite} title="Secrets" flat itemKinds={['shared_secret']} initialTab="keys" onSelectionSaved={onSelectionSaved} onInventoryLoaded={inv => setProjectVaultMode(Boolean(inv.project_vault_mode))} />} />
}
