import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react'
import { Check, Cloud, Loader2, X } from 'lucide-react'
import { teamFailure, teamRequest } from '../../products/work/teamApi'
import { sendToTab } from '../../utils/agentPurposeDraft'

type Line = { path: string; to?: string; status?: string; dropped?: boolean; reason?: string; by?: string }
type Repo = { name: string; remote: string; branch: string; checkout: string; changed: number; unpushed: number; files: Line[]; dropped?: boolean; reason?: string; fetch: 'ok' | 'needs_key' | 'unknown' | '' }

/** What the Mac says would move (continue_online.go continueOnlinePlan); the card only shows it. */
type ContinueOnlinePlan = {
  server: string; project_name: string; new_project: boolean; chat: string; messages: number
  repos: Repo[]; files: Line[]; setup: Line[]; skipped: string[]; problem?: string; ready: boolean
  can_add_key?: boolean; owner_name?: string
  id?: string; status?: 'proposed' | 'moving' | 'moved' | 'failed'; note?: string
  steps?: { text: string; state: 'running' | 'done' | 'failed' }[]
  done?: { project: string; project_name: string; agent: string; chat_id: string; reply?: string; still_working?: boolean; follow_up?: string }
}

/** The message Continue online sends right away (#6721 v4): no popup; this chat's agent reviews code's plan and
 * proposes it, and the move starts by itself when the agent changed nothing and no GitHub key is missing. */
export const CONTINUE_ONLINE_ASK = 'Continue this chat online. Call server_project_files action=continue_online_plan to see what would move, and review it: only pass changes if you need to drop something the online agent does not need, keep a repository change a shell command in this chat made, or add a file it needs that is not listed (inputs you only read, files in hidden folders), each with a reason. Then call action=continue_online_propose once with those changes and a handoff note (the task, where it stands, decisions made, what is next, keys it needs by name). If you changed nothing and no GitHub key is missing, the move starts by itself on the card; otherwise the plan card waits for me to click Move online. Tell me in one line what happened. Do not move anything yourself.'

const failure = (cause: unknown) => {
  const status = (cause as { status?: number; response?: { status?: number } })?.status ?? (cause as { response?: { status?: number } })?.response?.status
  // 404: the screen reloaded with the new feature but this Mac's AgentWorks still runs the version before it.
  return status === 404 ? 'This Mac\'s AgentWorks is running an older version. Restart AgentWorks, then try again.' : teamFailure(cause).message
}
const count = (n: number, noun: string) => `${n} ${noun}${n === 1 ? '' : 's'}`

function repoSummary(repo: Repo) {
  return [repo.changed ? count(repo.changed, 'changed file') : '', repo.unpushed ? count(repo.unpushed, 'unpushed commit') : ''].filter(Boolean).join(', ') || 'nothing to send'
}

/** Continue online, the plan card (#4520 v3, #6721 v4): shows the running move when nothing needed a decision (with
 * Stop), or waits for Move online / Edit / Cancel when the agent changed something or a GitHub key is missing. */
// One card per chat on screen: a chat mounted in more than one place shows its card only in the first.
const mountedCards = new Map<string, symbol>()

export function ContinueOnlinePlanCard({ project, chatKey, tabId, streaming }: { project: string; chatKey: string; tabId: string; streaming: boolean }) {
  const [owner] = useState(() => Symbol(chatKey))
  const [shown, setShown] = useState(false)
  useEffect(() => {
    if (mountedCards.has(chatKey)) return
    mountedCards.set(chatKey, owner); setShown(true)
    return () => { if (mountedCards.get(chatKey) === owner) mountedCards.delete(chatKey) }
  }, [chatKey, owner])
  return shown ? <PlanCard project={project} chatKey={chatKey} tabId={tabId} streaming={streaming} /> : null
}

function PlanCard({ project, chatKey, tabId, streaming }: { project: string; chatKey: string; tabId: string; streaming: boolean }) {
  const [plan, setPlan] = useState<ContinueOnlinePlan | null>(null)
  const [editing, setEditing] = useState(false)
  const [send, setSend] = useState<Record<string, boolean>>({})
  const [busy, setBusy] = useState('')
  const [error, setError] = useState('')
  const [open, setOpen] = useState<Record<string, boolean>>({})
  const startedHere = useRef('')
  const followed = useRef('')
  const loadSeqRef = useRef(0)
  const loadInFlightRef = useRef(false)
  const load = useCallback(() => {
    if (loadInFlightRef.current) return Promise.resolve()
    loadInFlightRef.current = true
    const seq = ++loadSeqRef.current
    return teamRequest<ContinueOnlinePlan>({ project }, `/continue-online/card?key=${encodeURIComponent(chatKey)}`)
      .then(result => {
        if (loadSeqRef.current !== seq) return
        if (result?.status === 'moving' && result.id) startedHere.current = result.id
        setPlan(result?.status ? result : null)
      })
      .catch(() => undefined)
      .finally(() => { loadInFlightRef.current = false })
  }, [project, chatKey])
  useEffect(() => () => { loadSeqRef.current += 1 }, [project, chatKey])
  // A new card appears when the agent's turn ends (it proposed); a move is followed until it finishes.
  useEffect(() => { if (!streaming) void load() }, [streaming, load])
  useEffect(() => {
    if (plan?.status !== 'moving') return
    const timer = window.setInterval(() => { if (!document.hidden) void load() }, 1500)
    return () => window.clearInterval(timer)
  }, [plan?.status, load])
  useEffect(() => { setEditing(false); setSend({}) }, [plan?.id])
  // The online agent asked for something: this chat's agent answers it, once, when the move started from this card.
  useEffect(() => {
    const followUp = plan?.done?.follow_up
    const id = plan?.id || ''
    if (!followUp || !id || startedHere.current !== id || followed.current === id) return
    followed.current = id
    sendToTab(tabId, followUp)
  }, [plan?.done?.follow_up, plan?.id, tabId])
  if (!plan) return null
  const act = async (action: 'move' | 'stop' | 'cancel' | 'add_key') => {
    setBusy(action); setError('')
    try {
      if (action === 'move') startedHere.current = plan.id || ''
      const result = await teamRequest<ContinueOnlinePlan>({ project }, '/continue-online/card', 'POST', { key: chatKey, id: plan.id, action, send })
      if (result?.status === 'moving' && result.id) startedHere.current = result.id
      setPlan(result?.status ? result : null)
    } catch (cause) { setError(failure(cause)) } finally { setBusy('') }
  }
  const ticked = (key: string, line: { dropped?: boolean }) => send[key] ?? !line.dropped
  const tick = (key: string, line: { dropped?: boolean }) => setSend(current => ({ ...current, [key]: !ticked(key, line) }))
  const lineRow = (key: string, label: ReactNode, line: Line) => {
    const on = ticked(key, line)
    return <li key={key} className="flex items-start gap-2 py-0.5">
      {editing
        ? <input type="checkbox" className="mt-0.5" checked={on} onChange={() => tick(key, line)} aria-label={`Send ${key}`} />
        : <span aria-hidden className={`w-3 shrink-0 ${on ? 'text-emerald-600' : 'text-muted-foreground'}`}>{on ? (line.by === 'agent' && !line.status ? '+' : '✓') : '–'}</span>}
      <span className="min-w-0 flex-1">
        <span className={`break-all font-mono text-[11px] ${on ? '' : 'text-muted-foreground line-through'}`}>{label}</span>
        {line.reason && (line.by || !on) && <span className={`block text-[11px] ${line.by === 'agent' ? 'text-primary' : 'text-muted-foreground'}`}>{line.by === 'agent' ? 'Agent: ' : ''}{line.reason}</span>}
      </span>
      {line.by === 'agent' && <span className="shrink-0 rounded-full bg-primary/10 px-1.5 text-[10px] text-primary">agent</span>}
    </li>
  }
  const section = 'mt-2 text-[10px] font-semibold uppercase tracking-wide text-muted-foreground'
  const moving = plan.status === 'moving'
  const title = plan.status === 'moved' ? `Working online in ${plan.project_name}` : moving ? `Moving to ${plan.project_name}…` : plan.status === 'failed' ? `Move to ${plan.project_name} stopped` : `Move to ${plan.project_name}${plan.new_project ? ' (new)' : ''}`
  const showPlan = plan.status === 'proposed' || plan.status === 'failed'
  const setupKept = plan.setup.filter(line => !line.dropped).length
  const movedFiles = [
    ...plan.repos.filter(r => !r.dropped).flatMap(r => r.files.filter(f => !f.dropped).map(f => f.path)),
    ...plan.files.filter(f => !f.dropped).map(f => f.path),
  ]
  const stayedChanges = plan.repos.reduce((n, r) => n + r.files.filter(f => f.dropped).length, 0)
  return <section className="mb-2 w-full px-3" data-testid="continue-online-card" aria-live="polite">
    <div className="max-h-[45vh] overflow-y-auto rounded-xl border border-border bg-card p-3 text-xs text-card-foreground shadow-sm">
      <div className="flex items-center gap-2 text-sm font-semibold">
        <Cloud aria-hidden className="h-4 w-4 shrink-0 text-primary" /><span className="min-w-0 flex-1 truncate">{title}</span>
        {plan.status === 'moved' && <button type="button" aria-label="Close" className="rounded p-0.5 text-muted-foreground hover:bg-muted" onClick={() => void act('cancel')}><X className="h-3.5 w-3.5" /></button>}
      </div>
      {showPlan && <>
        {plan.repos.length > 0 && <p className={section}>Code</p>}
        {plan.repos.map(repo => {
          const shown = open[repo.name] || editing ? repo.files : repo.files.filter(line => !line.dropped || line.by)
          const hidden = repo.files.length - shown.length
          return <div key={repo.name} className="mt-1">
            <p><span className="font-mono">{repo.name}</span> → branch <span className="font-mono">{repo.branch}</span> <span className="text-muted-foreground">· {repoSummary(repo)} · checked out online at <span className="font-mono">{repo.checkout}</span></span></p>
            {repo.dropped && <p className="text-muted-foreground">Stays here: {repo.reason}</p>}
            {repo.fetch === 'needs_key' && <p className="mt-1 rounded-md bg-warning/10 p-1.5 text-warning">The online project has no GITHUB_TOKEN, so its agent can't fetch this private repository.{' '}
              {plan.can_add_key
                ? <button type="button" disabled={!!busy} className="underline disabled:opacity-50" onClick={() => void act('add_key')}>{busy === 'add_key' ? 'Adding…' : 'Add GITHUB_TOKEN from your Vault'}</button>
                : `Ask ${plan.owner_name || 'the project\'s owner'} to add it to ${plan.project_name}'s vault.`}</p>}
            {repo.fetch === 'unknown' && <p className="mt-1 text-muted-foreground">If it's private, add GITHUB_TOKEN to the new online project's vault after the move.</p>}
            <ul className="mt-0.5 pl-1">{shown.map(line => lineRow(`${repo.name}/${line.path}`, line.path, line))}</ul>
            {hidden > 0 && <button type="button" className="pl-1 text-[11px] text-primary" onClick={() => setOpen(current => ({ ...current, [repo.name]: true }))}>{count(hidden, 'other change')} stay here (not written by this chat) · show</button>}
          </div>
        })}
        {(plan.files.length > 0 || plan.setup.length > 0) && <p className={section}>Files</p>}
        <ul className="pl-1">
          {plan.files.map(line => lineRow(line.path, <>{line.path} → {line.to}</>, line))}
          {editing ? plan.setup.map(line => lineRow(line.path, <>{line.path} → {line.to}</>, line)) : setupKept > 0 && <li className="flex gap-2 py-0.5"><span aria-hidden className="w-3 text-emerald-600">✓</span>Instructions, memory and {count(setupKept, 'setup file')} → from-mac/setup/</li>}
        </ul>
        <p className={section}>Conversation</p>
        <details className="pl-1"><summary className="cursor-pointer">{count(plan.messages, 'message')} and the agent's handoff note</summary><p className="mt-1 whitespace-pre-wrap rounded-md bg-muted/60 p-2">{plan.note}</p></details>
        {plan.skipped.length > 0 && <><p className={section}>Stays here</p><ul className="pl-1 text-muted-foreground">{plan.skipped.map(item => <li key={item}>{item}</li>)}</ul></>}
      </>}
      {plan.steps && plan.steps.length > 0 && <ul className="mt-2 space-y-0.5">
        {plan.steps.map((step, index) => <li key={index} className={`flex items-start gap-2 ${step.state === 'failed' ? 'text-destructive' : ''}`}>
          {step.state === 'running' ? <Loader2 aria-hidden className="mt-0.5 h-3 w-3 shrink-0 animate-spin" /> : step.state === 'done' ? <Check aria-hidden className="mt-0.5 h-3 w-3 shrink-0 text-emerald-600" /> : <X aria-hidden className="mt-0.5 h-3 w-3 shrink-0" />}
          <span>{step.text}</span>
        </li>)}
      </ul>}
      {moving && (movedFiles.length > 0 || stayedChanges > 0) && <details className="mt-2 pl-1">
        <summary className="cursor-pointer text-[11px] text-muted-foreground">What moved</summary>
        <ul className="mt-1 space-y-0.5">
          {movedFiles.map(path => <li key={path} className="flex items-start gap-2"><span aria-hidden className="w-3 shrink-0 text-emerald-600">✓</span><span className="break-all font-mono text-[11px]">{path}</span></li>)}
          {stayedChanges > 0 && <li className="flex items-start gap-2 text-muted-foreground"><span aria-hidden className="w-3 shrink-0">–</span><span>{count(stayedChanges, 'other change')} stay here (not written by this chat)</span></li>}
        </ul>
      </details>}
      {moving && <div className="mt-3 flex flex-wrap gap-2">
        <button type="button" disabled={!!busy} className="rounded-md border border-border px-3 py-1.5 hover:bg-muted disabled:opacity-50" onClick={() => void act('stop')}>{busy === 'stop' ? 'Stopping…' : 'Stop'}</button>
      </div>}
      {plan.status === 'moved' && plan.done && <p className="mt-2 text-muted-foreground">
        {plan.done.agent || 'The online agent'} works in {plan.done.project_name} with your Mac closed; it's under this chat in the left menu. Only you can see it until you share it. Anything you type here now is separate.
        {plan.done.follow_up && startedHere.current !== plan.id && <>{' '}<button type="button" className="text-primary underline" onClick={() => { followed.current = plan.id || ''; sendToTab(tabId, plan.done!.follow_up!) }}>Ask this chat's agent to answer its question</button></>}
      </p>}
      {error && <p role="alert" className="mt-2 text-destructive">{error}</p>}
      {showPlan && <div className="mt-3 flex flex-wrap gap-2">
        <button type="button" disabled={!!busy} className="rounded-md bg-primary px-3 py-1.5 text-primary-foreground disabled:opacity-50" onClick={() => void act('move')}>{busy === 'move' ? 'Starting…' : plan.status === 'failed' ? 'Try again' : 'Move online'}</button>
        <button type="button" disabled={!!busy} className="rounded-md border border-border px-3 py-1.5 hover:bg-muted disabled:opacity-50" onClick={() => setEditing(value => !value)}>{editing ? 'Done editing' : 'Edit'}</button>
        <button type="button" disabled={!!busy} className="rounded-md px-3 py-1.5 hover:bg-muted disabled:opacity-50" onClick={() => void act('cancel')}>Cancel</button>
        {editing && <span className="self-center text-[11px] text-muted-foreground">Untick what stays here. To add a file, tell the agent.</span>}
      </div>}
    </div>
  </section>
}

type ContinueToMacBranch = {
  name: string; remote?: string; branch: string; commits_ahead?: number
  local_checkout?: string; dirty_count?: number; worktree_needed?: boolean
  worktree_path?: string; worktree_name?: string; applied_to?: string
}

type ContinueToMacPayload = {
  online_project: string; online_project_name: string; chat_id: string; agent_name: string
  mac_project?: string; source_key?: string; mac_chat_name?: string
  message_count: number; note?: string; branches: ContinueToMacBranch[]
  files: { rel: string; size: number }[]; stopped?: boolean
  worktree_needed?: boolean; written_files?: string[]; warnings?: string[]
}

function onlineChatIdFromKey(chatKey: string): string {
  const idx = chatKey.indexOf(':chat:')
  return idx >= 0 ? chatKey.slice(idx + 6) : ''
}

/** Continue on this Mac (#6721 v4, part 2): docked card in an online agent's chat that brings its branch, messages
 * since the move, and non-repo files (to from-online/) back to this Mac, stopping the online agent. */
export function ContinueOnMacCard({ project, onlineProject, chatKey }: { project: string; onlineProject: string; chatKey: string }) {
  const [open, setOpen] = useState(false)
  const [preview, setPreview] = useState<ContinueToMacPayload | null>(null)
  const [done, setDone] = useState<ContinueToMacPayload | null>(null)
  const [loading, setLoading] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const chatId = onlineChatIdFromKey(chatKey)

  const loadPreview = useCallback(() => {
    if (!chatId) {
      setError('This online agent does not have a side-chat ID to bring back.')
      return
    }
    setLoading(true); setError(''); setDone(null)
    teamRequest<ContinueToMacPayload>({ project }, `/continue-on-mac?online_project=${encodeURIComponent(onlineProject)}&chat_id=${encodeURIComponent(chatId)}`)
      .then(result => setPreview(result))
      .catch(cause => setError(failure(cause)))
      .finally(() => setLoading(false))
  }, [project, onlineProject, chatId])

  useEffect(() => {
    const onTrigger = (event: Event) => {
      const detail = (event as CustomEvent<{ project?: string; onlineProject?: string; chatKey?: string }>).detail
      if (!detail || detail.project !== project || detail.onlineProject !== onlineProject || detail.chatKey !== chatKey) return
      setOpen(true)
      loadPreview()
    }
    window.addEventListener('agentworks:continue-on-mac', onTrigger)
    return () => window.removeEventListener('agentworks:continue-on-mac', onTrigger)
  }, [project, onlineProject, chatKey, loadPreview])

  if (!open) return null

  const apply = async () => {
    if (!chatId) return
    setBusy(true); setError('')
    try {
      const result = await teamRequest<ContinueToMacPayload>({ project }, '/continue-on-mac', 'POST', { online_project: onlineProject, chat_id: chatId })
      setDone(result)
    } catch (cause) {
      setError(failure(cause))
    } finally {
      setBusy(false)
    }
  }

  const close = () => { setOpen(false); setPreview(null); setDone(null); setError('') }
  const section = 'mt-2 text-[10px] font-semibold uppercase tracking-wide text-muted-foreground'
  const dirtyBranches = (preview?.branches || []).filter(b => b.worktree_needed)

  return <section className="mb-2 w-full px-3" data-testid="continue-on-mac-card" aria-live="polite">
    <div className="max-h-[45vh] overflow-y-auto rounded-xl border border-border bg-card p-3 text-xs text-card-foreground shadow-sm">
      <div className="flex items-center gap-2 text-sm font-semibold">
        {done ? <Check aria-hidden className="h-4 w-4 shrink-0 text-emerald-600" /> : <Cloud aria-hidden className="h-4 w-4 shrink-0 text-primary" />}
        <span className="min-w-0 flex-1 truncate">{done ? 'Back on this Mac' : 'Continue on this Mac'}</span>
        <button type="button" aria-label="Close" className="rounded p-0.5 text-muted-foreground hover:bg-muted" onClick={close}><X className="h-3.5 w-3.5" /></button>
      </div>
      {loading && <p className="mt-2 flex items-center gap-2 text-muted-foreground"><Loader2 aria-hidden className="h-3.5 w-3.5 animate-spin" />Checking online branch and Mac checkout…</p>}
      {!loading && !done && preview && <>
        {dirtyBranches.length > 0 ? dirtyBranches.map(b => (
          <p key={b.name} className="mt-1.5 rounded-md bg-warning/10 p-2 text-warning">
            Your <span className="font-mono">{b.name}</span> checkout has {count(b.dirty_count || 1, 'change')} that aren't saved in git. Nothing on it changes: the branch goes into a new worktree, <span className="font-mono">{b.worktree_name}</span>, next to it.
          </p>
        )) : (
          <p className="mt-1 text-muted-foreground">Brings this work back to <b>{preview.mac_chat_name || 'your Mac chat'}</b> on this Mac. The online agent stops; its chat stays readable.</p>
        )}
        {preview.branches.length > 0 && !preview.worktree_needed && <>
          <p className={section}>Code</p>
          <ul className="mt-0.5 space-y-0.5 pl-1">
            {preview.branches.map(b => <li key={b.name} className="flex items-start gap-2">
              <span aria-hidden className="w-3 shrink-0 text-emerald-600">✓</span>
              <span>Your <span className="font-mono">{b.name}</span> checkout switches to <span className="font-mono">{b.branch}</span>{b.commits_ahead ? ` (${count(b.commits_ahead, 'new commit')})` : ''}</span>
            </li>)}
          </ul>
        </>}
        <p className={section}>Conversation</p>
        <p className="mt-0.5 flex items-start gap-2 pl-1">
          <span aria-hidden className="w-3 shrink-0 text-emerald-600">✓</span>
          <span>{count(preview.message_count, 'message')} since the move added to {preview.mac_chat_name || 'the Mac chat'}{preview.worktree_needed ? '; the chat works in the new worktree' : ', with the online agent\'s note on where it stands'}</span>
        </p>
        {preview.files.length > 0 && <>
          <p className={section}>Files</p>
          <p className="mt-0.5 flex items-start gap-2 pl-1">
            <span aria-hidden className="w-3 shrink-0 text-emerald-600">✓</span>
            <span>{count(preview.files.length, 'file')} it wrote outside the code → <span className="font-mono">from-online/</span></span>
          </p>
        </>}
        <div className="mt-3 flex flex-wrap gap-2">
          <button type="button" disabled={busy} className="rounded-md bg-primary px-3 py-1.5 text-primary-foreground disabled:opacity-50" onClick={() => void apply()}>
            {busy ? 'Bringing back…' : preview.worktree_needed ? 'Continue in a new worktree' : 'Continue on this Mac'}
          </button>
          <button type="button" disabled={busy} className="rounded-md px-3 py-1.5 hover:bg-muted disabled:opacity-50" onClick={close}>Cancel</button>
        </div>
      </>}
      {done && <div className="mt-2 space-y-1">
        {done.branches.filter(b => b.applied_to).map(b => <p key={b.name} className="flex items-start gap-2">
          <span aria-hidden className="w-3 shrink-0 text-emerald-600">✓</span>
          <span>{b.worktree_needed ? <><span className="font-mono">{b.name}</span> branch <span className="font-mono">{b.branch}</span> is in new worktree <span className="font-mono">{b.worktree_name}</span></> : <><span className="font-mono">{b.name}</span> is on <span className="font-mono">{b.branch}</span></>}</span>
        </p>)}
        {(done.written_files?.length || 0) > 0 && <p className="flex items-start gap-2">
          <span aria-hidden className="w-3 shrink-0 text-emerald-600">✓</span>
          <span>{count(done.written_files!.length, 'file')} in <span className="font-mono">from-online/</span></span>
        </p>}
        <p className="text-muted-foreground">Added {count(done.message_count, 'message')} to {done.mac_chat_name || 'the Mac chat'}. The online agent is stopped; its chat stays readable.</p>
        {done.warnings && done.warnings.length > 0 && <ul className="mt-1 space-y-0.5 text-warning">{done.warnings.map(w => <li key={w}>{w}</li>)}</ul>}
      </div>}
      {error && <p role="alert" className="mt-2 text-destructive">{error}</p>}
    </div>
  </section>
}
