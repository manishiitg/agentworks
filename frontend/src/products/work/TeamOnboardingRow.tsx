import { useEffect, useState } from 'react'
import { Sparkles } from 'lucide-react'
import { teamOnboardingApi, type TeamOnboardingStateResponse } from '../../api/teamOnboarding'
import { teamUpdateMatchesProject } from './teamApi'
import type { TeamSetupList } from './TeamSetups'

// Count assigned steps, not checklist subtasks or other people's progress.
// The bundle also lists pending checklists, but drops them once complete.
export function onboardingProgress(list?: TeamSetupList, bundle?: TeamOnboardingStateResponse) {
  if (!list || (bundle?.enabled && !bundle.setup_allowed)) return
  const assigned = (list.setups ?? []).filter(step => step.for_you)
  const items = bundle?.enabled ? (bundle.items ?? []).filter(item =>
    item.for_me !== false && !item.auto_available && item.state !== 'available' && !item.id.startsWith('checklist:'),
  ) : []
  const total = assigned.length + items.length
  if (!total) return
  const done = assigned.filter(step => !step.pending && !step.skipped && step.total > 0 && step.done >= step.total).length +
    items.filter(item => item.state === 'done').length
  return { done, total }
}

export function TeamOnboardingRow({ list, project, workspacePath, onOpen, onHide }: {
  list?: TeamSetupList
  project: string
  workspacePath?: string
  onOpen: () => void
  onHide: () => void
}) {
  const [bundle, setBundle] = useState<TeamOnboardingStateResponse>()
  const ready = Boolean(list && workspacePath)
  // Like the onboarding banner, refresh on changes, never on a timer. The parent
  // keys this row to the signed-in viewer, server, project and workspace.
  useEffect(() => {
    if (!ready || !workspacePath) return
    let generation = 0
    const read = async (event?: Event) => {
      if (event && !teamUpdateMatchesProject(event, project)) return
      const seq = ++generation
      setBundle(undefined)
      try {
        const next = await teamOnboardingApi.state(workspacePath, project)
        if (seq === generation && (!next.enabled || next.project === project)) setBundle(next)
      } catch {
        // Never claim completion with a partial count. Opening the sheet is still available.
      }
    }
    void read()
    window.addEventListener('agentworks:team-updated', read)
    return () => { generation++; window.removeEventListener('agentworks:team-updated', read) }
  }, [ready, project, workspacePath])
  const progress = workspacePath && !bundle ? undefined : onboardingProgress(list, bundle)
  return <div className="flex min-w-0 items-center gap-1 whitespace-nowrap rounded-lg border border-border px-2 py-1 text-xs">
    <button type="button" onClick={onOpen} className="flex min-h-6 min-w-0 flex-1 items-center gap-1.5 py-1 font-medium hover:text-primary">
      <Sparkles aria-hidden className="size-3.5 shrink-0 text-primary" />
      Onboarding
      {progress && <span className="font-normal tabular-nums text-muted-foreground">
        <span aria-hidden>{progress.done}/{progress.total}</span>
        <span className="sr-only">{progress.done} of {progress.total} steps complete</span>
      </span>}
    </button>
    <button type="button" aria-label="Hide Onboarding" onClick={onHide}
      className="rounded px-1 py-1 text-muted-foreground hover:text-foreground">Hide</button>
  </div>
}
