import { useAuthStore } from '../../stores/useAuthStore'
import { useWorkspaceConnectionStore } from '../../stores/useWorkspaceConnectionStore'
import { ProjectBrainReposSection } from './ProjectBrainReposSection'

type Props = { workspacePath: string; disabled?: boolean }

export function ProjectKnowledgebasePanel(props: Props) {
  const actor = useAuthStore(state => state.user?.id)
  const server = useWorkspaceConnectionStore(state => state.activeWorkspaceId)
  return (
    <div key={`${server}:${actor}:${props.workspacePath}`} className="space-y-4 text-xs">
      <ProjectBrainReposSection workspacePath={props.workspacePath} disabled={props.disabled} />
    </div>
  )
}
