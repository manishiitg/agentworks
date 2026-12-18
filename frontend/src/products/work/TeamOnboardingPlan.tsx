import { useEffect, useState, type ReactNode } from 'react'
import { START_PROJECT_CHAT_EVENT } from './startProjectChat'
import { teamFailure, teamRequest, type TeamTarget } from './teamApi'

export type OnboardingAgent = { id: string; name: string; owner_id: string; owner_name: string; purpose?: string }
export type OnboardingPlanView = { off?: boolean; first_task: string; featured: string[]; agents: OnboardingAgent[]; candidates?: OnboardingAgent[]; saved: boolean; can_edit: boolean; setup?: boolean; welcome?: boolean; updated_by?: string; updated_at?: string }

const onboardingPlan = (target: TeamTarget) => teamRequest<OnboardingPlanView>(target, '/checklists', 'POST', { action: 'onboarding' })
const saveOnboardingPlan = (target: TeamTarget, plan: { first_task: string; featured: string[] }) =>
  teamRequest<OnboardingPlanView>(target, '/checklists', 'POST', { action: 'onboarding_save', ...plan })

function usePlan(target: TeamTarget | undefined) {
  const [state, setState] = useState<{ view?: OnboardingPlanView; error?: string }>({})
  useEffect(() => {
    if (!target) return
    let live = true
    const load = () => { void onboardingPlan(target).then(view => { if (live) setState({ view }) }, e => { if (live) setState(old => ({ ...old, error: teamFailure(e).message })) }) }
    load()
    window.addEventListener('agentworks:team-updated', load)
    return () => { live = false; window.removeEventListener('agentworks:team-updated', load) }
  }, [target?.project, target?.connection]) // eslint-disable-line react-hooks/exhaustive-deps -- reload per Team
  return [state, (view: OnboardingPlanView) => setState({ view })] as const
}

/** Start the first task in a new chat of the person's own here (WorkSurface opens it, as New does), so it works with no
 * chats yet. */
export function startFirstTask(projectId: string, task: string) {
  console.info('[TEAM_ONBOARDING]', { event: 'first_task_start', project: projectId })
  window.dispatchEvent(new CustomEvent(START_PROJECT_CHAT_EVENT, { detail: { projectId, text: task } }))
}

function PlanEditor({ target, plan, onSaved, onCancel }: { target: TeamTarget; plan: OnboardingPlanView; onSaved: (view: OnboardingPlanView) => void; onCancel: () => void }) {
  const [task, setTask] = useState(plan.first_task)
  const [busy, setBusy] = useState(false), [error, setError] = useState('')
  const save = async () => {
    setBusy(true); setError('')
    try { onSaved(await saveOnboardingPlan(target, { first_task: task, featured: plan.featured })) }
    catch (e) { setError(teamFailure(e).message) } finally { setBusy(false) }
  }
  return <div className="space-y-2 rounded-lg border border-border p-3">
    <label className="block text-xs font-medium" htmlFor="onboarding-first-task">First task</label>
    <textarea id="onboarding-first-task" rows={3} maxLength={240} value={task} onChange={e => setTask(e.target.value)} className="w-full rounded-md border border-border bg-background px-2 py-1.5 text-sm" />
    {error && <p role="alert" className="text-xs text-destructive">{error}</p>}
    <div className="flex justify-end gap-2">
      <button type="button" onClick={onCancel} className="rounded-md border border-border px-3 py-1 text-xs">Cancel</button>
      <button type="button" disabled={busy || !task.trim()} onClick={() => void save()} className="rounded-md bg-primary px-3 py-1 text-xs font-medium text-primary-foreground disabled:opacity-50">Save</button>
    </div>
  </div>
}

// Team Agents and Brain already have their own destinations. Keep the first task
// here without fetching either directory or changing previously featured agents.
export function TeamOnboardingPlan({ target, projectId, children }: { target: TeamTarget; projectId: string; children?: ReactNode }) {
  const [{ view, error }, setView] = usePlan(target)
  const [editing, setEditing] = useState(false)
  if (view?.off) return <>{children}</>
  if (!view) return <>{error && <p role="alert" className="text-xs text-destructive">{error}</p>}{children}</>

  const task = (view.first_task || view.can_edit) && <section aria-label="First task" className="space-y-2 text-sm">
    {editing ? <PlanEditor target={target} plan={view} onCancel={() => setEditing(false)}
      onSaved={next => { setView(next); setEditing(false) }} /> : <>
      <div className="flex items-center justify-between gap-2">
        <h4 className="font-semibold">First task</h4>
        {view.can_edit && <button type="button" aria-label="Edit first task" onClick={() => setEditing(true)}
          className="text-xs text-primary hover:underline">Edit</button>}
      </div>
      {view.first_task && <>
        <p className="[overflow-wrap:anywhere]">{view.first_task}</p>
        <button type="button" onClick={() => startFirstTask(projectId, view.first_task)}
          className="rounded-md bg-primary px-3 py-1 text-xs font-medium text-primary-foreground">Start task</button>
      </>}
    </>}
  </section>
  if (view.setup === false) return <>{task}</>
  // People arriving through Continue setup should see their steps first.
  const stepsFirst = view.welcome && view.setup === true
  return <div className="space-y-3">
    {!stepsFirst && task}
    {children}
    {stepsFirst && task}
  </div>
}
