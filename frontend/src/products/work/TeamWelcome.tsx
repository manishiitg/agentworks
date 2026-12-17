import { useContext, useEffect, useId, useRef, useState } from 'react'
import { X } from 'lucide-react'
import { companyAppsApi } from '../../api/companyApps'
import { teamOnboardingApi } from '../../api/teamOnboarding'
import { Avatar } from '../../components/ui/Avatar'
import { getWorkspaceScopedStorageKey } from '../../stores/useWorkspaceConnectionStore'
import { captureChatIdentity, isChatIdentityCurrent } from '../../utils/chatIdentity'
import { githubConnectionChanged } from '../../utils/githubConnectionEvents'
import { WelcomeDialog } from './CoOwnerWelcome'
import { openCrewAccess } from './MacSharedAgents'
import { teamKit, teamRequest, teamUpdateMatchesProject, type TeamTabState, type TeamTabView, type TeamTarget } from './teamApi'
import type { OnboardingPlanView } from './TeamOnboardingPlan'
import { TeamWelcomeContent, type WelcomeSetup } from './TeamWelcomeContent'
import { JoiningTeamProject } from './teamWelcomeScope'
import { welcomeSetup } from './teamWelcomeSetup'

type Props = {
  projectId: string
  name: string
  workspacePath?: string
  team: TeamTabState & { retry: () => void }
  // Explicit join has already navigated to this project. Direct additions use the empty chat.
  onClose?: () => void
}

type Loaded = { hidden?: boolean; error?: boolean; setup?: WelcomeSetup }

async function readWelcome(target: TeamTarget, path?: string): Promise<Loaded> {
  const plan = await teamRequest<OnboardingPlanView>(target, '/checklists', 'POST', { action: 'onboarding' })
  if (plan.off || !plan.welcome) return { hidden: true }
  // No workspace, builder or setup probes for project Users.
  if (plan.setup !== true) return {}
  const [kit, bundle, apps] = await Promise.all([
    teamKit(target),
    path ? teamOnboardingApi.state(path, target.project) : undefined,
    path ? companyAppsApi.mine(path).catch(() => undefined) : undefined,
  ])
  if (bundle?.enabled && bundle.project !== target.project) throw new Error('Team changed')
  if (bundle?.enabled && !bundle.setup_allowed) return {}
  const setup = welcomeSetup(kit, bundle, apps)
  // A newly joined project can mount before its workspace. Do not claim completion yet.
  return path || setup.remaining ? { setup } : {}
}

export function TeamWelcome(props: Props) {
  const joining = useContext(JoiningTeamProject)
  const { team, projectId, onClose } = props
  const { view, target } = team
  if (!onClose && joining === projectId) return null
  if (team.error || !view || !target) {
    if (!onClose) return null
    return <WelcomeDialog titleId="join-loading" dismiss={onClose}>
      <h2 id="join-loading" className="text-lg font-semibold">Welcome to {props.name}</h2>
      {team.error ? <button type="button" className="text-primary" onClick={team.retry}>Try again</button>
        : <p role="status">Loading your team…</p>}
      <button type="button" className="block" onClick={onClose}>Open project</button>
    </WelcomeDialog>
  }
  const viewer = view.people?.find(person => person.you)
  if (!onClose && (!view.team.on || viewer?.note === 'co-owner' || viewer?.user_id === view.team.owner_id ||
    view.co_owner_read_ids?.includes(view.team.owner_id))) return null
  const scope = JSON.stringify(['team-welcome', target.connection, target.sshConnection, target.project,
    projectId, view.team.owner_id, viewer?.user_id])
  return <WelcomeForViewer {...props} key={JSON.stringify([captureChatIdentity(), scope, props.workspacePath])}
    target={target} view={view} storageKey={viewer?.user_id ? getWorkspaceScopedStorageKey(scope) : undefined} />
}

function WelcomeForViewer({ projectId, name, workspacePath, onClose, target, view, storageKey }: Props & {
  target: TeamTarget; view: TeamTabView; storageKey?: string
}) {
  const titleId = useId()
  const [closed, setClosed] = useState(() => {
    try { return !onClose && !!storageKey && localStorage.getItem(storageKey) === 'seen' } catch { return false }
  })
  const [result, setResult] = useState<Loaded>()
  const [attempt, setAttempt] = useState(0)
  const lastShown = useRef('')
  useEffect(() => {
    if (closed || !result || result.error || (!onClose && result.hidden)) return
    const remaining = result.setup?.remaining
    const state = remaining === undefined ? 'people_only' : remaining ? 'pending' : 'ready'
    const key = state + ':' + remaining
    if (lastShown.current === key) return
    lastShown.current = key
    console.info('[TEAM_ONBOARDING]', { event: 'welcome_shown', project: projectId, state, remaining })
  }, [closed, result, onClose, projectId])
  const acknowledged = () => {
    // A display preference only. Never mark a checklist done, dismiss updates or alter access.
    try { if (storageKey) localStorage.setItem(storageKey, 'seen') } catch { /* Storage unavailable. */ }
    setClosed(true)
    onClose?.()
  }
  useEffect(() => {
    if (closed) return
    const identity = captureChatIdentity()
    let generation = 0
    const load = () => {
      const seq = ++generation
      const current = () => seq === generation && isChatIdentityCurrent(identity)
      void readWelcome(target, workspacePath).then(value => {
        if (current()) setResult(value)
      }, () => {
        if (!current()) return
        setResult({ error: true })
        console.warn('[TEAM_ONBOARDING]', { event: 'welcome_failed', project: projectId, reason: 'setup_read_failed' })
      })
    }
    const refresh = (event: Event) => {
      if (teamUpdateMatchesProject(event, projectId, target.project)) load()
    }
    load()
    window.addEventListener('agentworks:team-updated', refresh)
    window.addEventListener('agentworks:company-apps-changed', load)
    window.addEventListener(githubConnectionChanged, load)
    return () => {
      generation++
      window.removeEventListener('agentworks:team-updated', refresh)
      window.removeEventListener('agentworks:company-apps-changed', load)
      window.removeEventListener(githubConnectionChanged, load)
    }
    // Viewer, target and workspace changes remount this component. Presence updates must not fetch setup.
  }, [closed, attempt, projectId, workspacePath, target.project, target.connection, target.sshConnection, target.folderId])

  if (closed || (!onClose && (!result || result.hidden))) return null
  const members = (view.people ?? []).filter(p => p.note !== 'invited').map(p => ({
    id: p.user_id, name: p.you ? 'You' : p.name, online: p.presence?.online ?? p.active,
    avatar: <Avatar {...p} name={p.name} connection={target.connection} className="h-8 w-8 text-xs" />,
  }))
  const proceed = () => {
    const setup = !!result?.setup?.remaining
    console.info('[TEAM_ONBOARDING]', { event: 'welcome_action', project: projectId, action: setup ? 'continue_setup' : 'open_project' })
    acknowledged()
    if (setup) openCrewAccess(projectId, '', 'team', 'onboarding')
  }
  const content = <>
    <div className="flex items-center justify-between gap-2">
      <h2 id={titleId} className="text-lg font-semibold">Welcome to {name || view.team.name}</h2>
      <button type="button" className="rounded p-1 hover:bg-muted" aria-label="Close welcome" onClick={acknowledged}><X className="size-4" /></button>
    </div>
    {!result ? <p role="status">Checking your setup…</p> : <TeamWelcomeContent members={members}
      setup={result.setup} proceed={proceed} retry={result.error ? () => { setResult(undefined); setAttempt(n => n + 1) } : undefined} />}
  </>
  return onClose ? <WelcomeDialog titleId={titleId} dismiss={acknowledged}>{content}</WelcomeDialog>
    : <section aria-labelledby={titleId} className="w-full max-w-3xl space-y-4 rounded-xl border border-border bg-background p-4 text-left text-sm">{content}</section>
}
