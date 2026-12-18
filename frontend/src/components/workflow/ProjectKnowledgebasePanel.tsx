import { useAuthStore } from '../../stores/useAuthStore'
import { useWorkspaceConnectionStore } from '../../stores/useWorkspaceConnectionStore'
import { ProjectBrainReposSection } from './ProjectBrainReposSection'

type Props = {
  workspacePath: string
  projectId?: string
  disabled?: boolean
  onAsk?: (message: string) => void
}

export function ProjectKnowledgebasePanel(props: Props) {
  const actor = useAuthStore(state => state.user?.id)
  const server = useWorkspaceConnectionStore(state => state.activeWorkspaceId)
  return (
    <div key={`${server}:${actor}:${props.workspacePath}`} className="space-y-4 text-xs">
      <ProjectBrainReposSection
        workspacePath={props.workspacePath}
        projectId={props.projectId}
        disabled={props.disabled}
        onAsk={props.onAsk}
      />
    </div>
  )
}
