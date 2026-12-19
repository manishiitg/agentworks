import { useEffect, useState } from 'react'
import { Sparkles } from 'lucide-react'
import { teamOnboardingApi, type TeamOnboardingStateResponse } from '../../api/teamOnboarding'
import { teamUpdateMatchesProject } from './teamApi'
import type { TeamSetupList } from './TeamSetups'

// How many recommended things still need this person. Steps count once (the bundle repeats pending checklists), and
// skipped, done, automatic and other people's items never count. Undefined: not known yet, or not theirs to set up.
export function recommendedCount(list?: TeamSetupList, bundle?: TeamOnboardingStateResponse) {
  if (!list || (bundle?.enabled && !bundle.setup_allowed)) return
  const steps = (list.setups ?? []).filter(step => step.for_you && step.pending && !step.skipped)
  const items = bundle?.enabled ? (bundle.items ?? []).filter(item =>
    item.for_me !== false && !item.auto_available && !['available', 'done', 'skipped'].includes(item.state) &&
    !item.id.startsWith('checklist:'),
  ) : []
  return steps.length + items.length
}

/** One quiet row, only while something new needs the person (owner, 19 Dec). The full list stays in ⚙ › Recommended. */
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
        // Never show a partial count. ⚙ › Recommended still opens the list.
      }
    }
    void read()
    window.addEventListener('agentworks:team-updated', read)
    return () => { generation++; window.removeEventListener('agentworks:team-updated', read) }
  }, [ready, project, workspacePath])
  const count = workspacePath && !bundle ? undefined : recommendedCount(list, bundle)
  useEffect(() => {
    if (count !== undefined) console.info('[RECOMMENDED]', { event: count ? 'row_shown' : 'row_hidden', project, count })
  }, [count, project])
  if (!count) return null
  return <div className="flex min-w-0 items-center gap-1 whitespace-nowrap rounded-lg border border-border px-2 py-1 text-xs">
    <button type="button" onClick={onOpen} className="flex min-h-6 min-w-0 flex-1 items-center gap-1.5 py-1 font-medium hover:text-primary">
      <Sparkles aria-hidden className="size-3.5 shrink-0 text-primary" />
      Recommended
      <span className="font-normal tabular-nums text-muted-foreground"><span aria-hidden>· {count}</span>
        <span className="sr-only">{count} to set up</span></span>
    </button>
    <button type="button" aria-label="Hide Recommended" onClick={onHide}
      className="rounded px-1 py-1 text-muted-foreground hover:text-foreground">Hide</button>
  </div>
}
