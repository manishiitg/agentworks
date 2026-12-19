import { useState, type ReactNode } from 'react'
import { ListChecks, X } from 'lucide-react'
import { useAuthStore } from '../../stores/useAuthStore'
import { useWorkspaceConnectionStore } from '../../stores/useWorkspaceConnectionStore'
import { openCrewAccess } from './MacSharedAgents'
import { useTeamTab } from './teamApi'
import { useTeamSetupsList } from './useTeamSetupsList'

// A reminder belongs to the person and project, never to the current chat.
// Acknowledging the pending revisions does not change anyone's checklist.
export function TeamOnboardingReminder({ project, children }: { project?: string; children: ReactNode }) {
  const person = useAuthStore(s => s.user?.id)
  const workspace = useWorkspaceConnectionStore(s => s.activeWorkspaceId)
  const team = useTeamTab(project, undefined, 'sidebar')
  const enabled = !!(person && project && team.view?.team.on && !team.view.new_team && !team.error)
  const { data } = useTeamSetupsList(team.target, project || '', enabled)
  const [memory, setMemory] = useState<{ key: string; ids: string[] }>()
  if (!enabled || !project || !data?.to_do || !team.target) return <>{children}</>

  const key = JSON.stringify(['team-setup-reminder', person, workspace, project, team.target.connection, team.target.sshConnection, team.target.project])
  const pending = data.setups.filter(step => step.pending).map(step =>
    JSON.stringify([step.id, step.revision, step.instruction_revision]))
  let dismissed = memory?.key === key ? memory.ids : []
  try {
    const stored = JSON.parse(localStorage.getItem(key) || 'null')
    if (Array.isArray(stored)) dismissed = stored
  } catch { /* Storage may be disabled. */ }
  if (!pending.some(id => !dismissed.includes(id))) return <>{children}</>

  const dismiss = () => {
    setMemory({ key, ids: pending })
    try { localStorage.setItem(key, JSON.stringify(pending)) } catch { /* In-memory only. */ }
    console.info('[TEAM_SETUP]', { event: 'reminder_dismissed', project, count: data.to_do })
  }
  return <div role="region" aria-label="Recommended for you" className="mx-3 mb-1.5 flex flex-wrap items-center gap-2 rounded-lg border border-border bg-card px-3 py-2 text-xs">
    <ListChecks className="h-4 w-4 shrink-0 text-primary" aria-hidden />
    <div className="min-w-[min(100%,140px)] flex-1">
      <span className="font-medium">{data.to_do} recommended {data.to_do === 1 ? 'step' : 'steps'} left</span>
      <p className="text-[11px] text-muted-foreground">Your Team recommends these for this project.</p>
    </div>
    <div className="flex items-center gap-2">
      <button type="button" className="rounded-md bg-primary px-2.5 py-1 font-medium text-primary-foreground" onClick={() => openCrewAccess(project, '', 'team', 'onboarding')}>Open Recommended</button>
      <button type="button" aria-label="Dismiss recommended reminder" className="p-1 text-muted-foreground hover:text-foreground" onClick={dismiss}><X className="h-4 w-4" /></button>
    </div>
  </div>
}
