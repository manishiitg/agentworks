import { GitHubVaultCard } from './GitHubVault'
import { useEffect, useState, type ReactNode } from 'react'
import { useAuthStore } from '../../stores/useAuthStore'
import { useWorkspaceConnectionStore } from '../../stores/useWorkspaceConnectionStore'
import { Button } from '../ui/Button'
import WorkflowEmailPanel from '../workflow/WorkflowEmailPanel'
import { ProjectMcpPanel, type ProjectMcpVaultMode } from './ProjectMcpPanel'
import { ProjectSecretsPanel } from './ProjectSecretsPanel'
import { ProductSlackPanel } from './ProductSlackPanel'
import { CompanySignInSetup } from './CompanySignInSetup'
import { WorkspacePanelActions } from '../workspace/WorkspacePanelHeaderSlots'
import type { ProjectVaultInventory } from '../../api/projectVault'
import type { VaultItemKind } from '../../api/projectVault'
import { ProjectVaultPanel } from './ProjectVaultPanel'
import { isLocalDeployment } from '../../products/productSurfaceConfig'

export type IntegrationSection = 'connected' | 'available' | 'secrets' | 'gmail' | 'slack-account' | 'laptop' | 'github'
export const INTEGRATION_LABELS: Record<IntegrationSection, string> = {
  github: 'GitHub', connected: 'MCPs', available: 'Available MCPs', secrets: 'Secrets', gmail: 'Google apps', 'slack-account': 'Slack', laptop: 'Local laptop',
}
export type ProjectSecretControls = {
  onSecretSelectionSaved?: (inventory: ProjectVaultInventory) => void
}

type Props = ProjectSecretControls & {
  workspacePath: string; placeNoun: string; section?: IntegrationSection; canEdit: boolean; tabId?: string
  onAsk: (message: string) => Promise<void>; laptop?: ReactNode; onAppsSaved?: (servers: string[]) => void
  /** Crews offer Connect GitHub beside their secrets (PLAT-746-158 B8). */
  github?: boolean
}
/** Familiar menu entries open the same native editors directly. */
export function ProjectIntegrationPanel(props: Props) {
  const actor = useAuthStore(state => state.user?.id)
  const server = useWorkspaceConnectionStore(state => state.activeWorkspaceId)
  return <ProjectIntegrationContents key={`${server}:${actor}:${props.workspacePath}`} {...props} />
}
function ProjectIntegrationContents({ workspacePath, tabId, placeNoun, section = 'connected', canEdit, onAsk, laptop, onAppsSaved, github = false, ...secrets }: Props) {
  const [apps, setApps] = useState<'connected' | 'available'>(section === 'available' ? 'available' : 'connected')
  const [vaultMode, setVaultMode] = useState<ProjectMcpVaultMode>()
  useEffect(() => { if (section === 'connected' || section === 'available') setApps(section) }, [section])
  const kinds: Record<IntegrationSection, VaultItemKind[]> = {github:[],connected:['mcp'],available:['mcp'],secrets:['shared_secret'],gmail:['google'],'slack-account':['slack'],laptop:['computer']}
  if (section === 'github' && (!canEdit || !github)) return <p className="text-sm text-muted-foreground">Open your own project to manage your GitHub connection.</p>
  if (!canEdit) return <ProjectVaultPanel workspacePath={workspacePath} tabId={tabId} disabled title={INTEGRATION_LABELS[section]} itemKinds={kinds[section]} />
  const canAddApp = !vaultMode?.projectVaultMode || vaultMode.canEditProjectVault
  return <div className="space-y-5" aria-label={INTEGRATION_LABELS[section]}>
    {(section === 'connected' || section === 'available') && <>
      {canAddApp && <WorkspacePanelActions><Button size="sm" variant="outline" onClick={() => setApps(apps === 'connected' ? 'available' : 'connected')}>{apps === 'connected' ? 'Add an app' : 'Back to connected apps'}</Button></WorkspacePanelActions>}
      <ProjectMcpPanel view={apps} workspacePath={workspacePath} tabId={tabId} placeNoun={placeNoun} canEdit={canEdit} onAsk={onAsk} onSelectionSaved={onAppsSaved} onVaultModeChange={setVaultMode} />

    </>}
    {section === 'github' && github && <GitHubVaultCard workspacePath={workspacePath} changeConnectionOpen />}
    {section === 'secrets' && <><ProjectSecretsPanel workspacePath={workspacePath} tabId={tabId} onSelectionSaved={secrets.onSecretSelectionSaved} /></>}
    {section === 'gmail' && <WorkflowEmailPanel workspacePath={workspacePath} tabId={tabId} signInSetup={<CompanySignInSetup provider="Google" tabId={tabId} embedded />} />}
    {section === 'slack-account' && <><ProductSlackPanel workspacePath={workspacePath} noun={placeNoun} section="account" allowBots={placeNoun !== 'Flow' && !isLocalDeployment()} tabId={tabId}/></>}
    {section === 'laptop' && laptop}
  </div>
}
