import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { Check, Cloud, Loader2, X } from 'lucide-react'
import { teamFailure, teamRequest } from '../../products/work/teamApi'
import { sendToTab } from '../../utils/agentPurposeDraft'

type Line = { path: string; to?: string; status?: string; dropped?: boolean; reason?: string; by?: string }
type Repo = { name: string; remote: string; branch: string; checkout: string; changed: number; unpushed: number; files: Line[]; dropped?: boolean; reason?: string; fetch: 'ok' | 'needs_key' | 'unknown' | '' }

/** What the Mac says would move (continue_online.go continueOnlinePlan); the popup and the card only show it. */
type ContinueOnlinePlan = {
  server: string; project_name: string; new_project: boolean; chat: string; messages: number
  repos: Repo[]; files: Line[]; setup: Line[]; skipped: string[]; problem?: string; ready: boolean
  can_add_key?: boolean; owner_name?: string
  id?: string; status?: 'proposed' | 'moving' | 'moved' | 'failed'; note?: string
  steps?: { text: string; state: 'running' | 'done' | 'failed' }[]
  done?: { project: string; project_name: string; agent: string; chat_id: string; reply?: string; still_working?: boolean; follow_up?: string }
}

/** The message Review and move sends to this chat: its agent reviews code's plan and proposes the card (#4520 v3). */
export const CONTINUE_ONLINE_ASK = 'Continue this chat online. Call server_project_files action=continue_online_plan to see what would move, and review it: drop what the online agent does not need, keep repository changes a shell command in this chat made, add files it needs that are not listed (inputs you only read, files in hidden folders), each with a reason. Then call action=continue_online_propose once with those changes and a handoff note (the task, where it stands, decisions made, what is next, keys it needs by name). A plan card appears in this chat: tell me in one line to check it and click Move online. Do not move anything yourself.'

const failure = (cause: unknown) => {
  const status = (cause as { status?: number; response?: { status?: number } })?.status ?? (cause as { response?: { status?: number } })?.response?.status
  // 404: the screen reloaded with the new feature but this Mac's AgentWorks still runs the version before it.
  return status === 404 ? 'This Mac\'s AgentWorks is running an older version. Restart AgentWorks, then try again.' : teamFailure(cause).message
}
const count = (n: number, noun: string) => `${n} ${noun}${n === 1 ? '' : 's'}`

function repoSummary(repo: Repo) {
  return [repo.changed ? count(repo.changed, 'changed file') : '', repo.unpushed ? count(repo.unpushed, 'unpushed commit') : ''].filter(Boolean).join(', ') || 'nothing to send'
}

/** Continue online, step 1 (#4520 v3): what code found, then one message to this chat's agent, which reviews it. */
export function ContinueOnlineDialog({ project, chatKey, tabId, name, close }: { project: string; chatKey: string; tabId: string; name: string; close: () => void }) {
  const [plan, setPlan] = useState<ContinueOnlinePlan | null>(null)
  const [error, setError] = useState('')
  useEffect(() => {
    let live = true
    teamRequest<ContinueOnlinePlan>({ project }, `/continue-online?key=${encodeURIComponent(chatKey)}`)
      .then(result => { if (live) setPlan(result) })
      .catch(cause => { if (live) setError(failure(cause)) })
    return () => { live = false }
  }, [project, chatKey])
  useEffect(() => {
    const escape = (event: KeyboardEvent) => { if (event.key === 'Escape') { event.stopPropagation(); close() } }
    document.addEventListener('keydown', escape)
    return () => document.removeEventListener('keydown', escape)
  }, [close])
  const go = () => { sendToTab(tabId, CONTINUE_ONLINE_ASK); close() }
  const row = 'flex items-start justify-between gap-3 border-t border-border py-1.5'
  const files = plan ? plan.files.filter(file => !file.dropped).length : 0
  return createPortal(<div className="fixed inset-0 z-[100] flex items-center justify-center bg-background/70 p-4" onClick={close}>
    <section role="dialog" aria-modal="true" aria-labelledby="continue-online-title" className="w-full max-w-md max-h-[calc(100dvh-2rem)] overflow-y-auto space-y-3 rounded-xl border border-border bg-background p-5 shadow-xl" onClick={event => event.stopPropagation()}>
      <h2 id="continue-online-title" className="flex items-center gap-2 font-semibold"><Cloud aria-hidden className="h-4 w-4 shrink-0 text-primary" />Continue this chat online?</h2>
      <p className="-mt-1 text-xs text-muted-foreground">A new agent picks up {name} in your Team's online project and keeps working with your Mac closed. This chat stays here.</p>
      {!plan && !error && <p className="flex items-center gap-2 text-sm text-muted-foreground"><Loader2 aria-hidden className="h-3.5 w-3.5 animate-spin" />Checking what would move…</p>}
      {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
      {plan && <>
        <div className="text-xs">
          <div className={row}><span>Goes to</span><span className="text-right"><b>{plan.project_name}</b>{plan.new_project ? ' (new)' : ''}</span></div>
          <div className={row}><span>Conversation</span><span className="text-muted-foreground">{count(plan.messages, 'message')}</span></div>
          {plan.repos.map(repo => <div key={repo.name} className={row}><span className="font-mono">{repo.name}</span><span className="min-w-0 text-right text-muted-foreground">{repoSummary(repo)}{repo.fetch === 'ok' ? ' · online can fetch it' : repo.fetch === 'needs_key' ? ' · online needs GITHUB_TOKEN' : ''}</span></div>)}
          {(files > 0 || plan.setup.length > 0) && <div className={row}><span>Files</span><span className="text-muted-foreground">{[files ? `${files} this chat changed` : '', plan.setup.length ? 'instructions, memory and skills' : ''].filter(Boolean).join(', ')}</span></div>}
          {plan.skipped.map(item => <p key={item} className="border-t border-border py-1.5 text-muted-foreground">Stays here: {item}</p>)}
        </div>
        <p className={`text-sm ${plan.ready ? 'text-muted-foreground' : 'rounded-md bg-warning/10 p-2 text-warning'}`}>
          {plan.ready ? 'This chat\'s agent reviews it next and shows you the plan here. Nothing moves until you click Move online.' : plan.problem}
        </p>
      </>}
      <div className="flex justify-end gap-2">
        <button type="button" className="rounded-md px-3 py-2 text-sm hover:bg-muted" onClick={close}>Cancel</button>
        <button type="button" disabled={!plan?.ready} className="rounded-md bg-primary px-3 py-2 text-sm text-primary-foreground disabled:opacity-50" onClick={go}>Review and move</button>
      </div>
    </section>
  </div>, document.body)
}

/** Continue online, the plan card (#4520 v3): the Mac agent's checked plan above this chat's message box. Move online
 * runs the move on the Mac, in code; the card shows its steps. Everything shown comes from the Mac's backend. */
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
      .then(result => { if (loadSeqRef.current === seq) setPlan(result?.status ? result : null) })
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
  const act = async (action: 'move' | 'cancel' | 'add_key') => {
    setBusy(action); setError('')
    try {
      if (action === 'move') startedHere.current = plan.id || ''
      const result = await teamRequest<ContinueOnlinePlan>({ project }, '/continue-online/card', 'POST', { key: chatKey, id: plan.id, action, send })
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
  const title = plan.status === 'moved' ? `Moved to ${plan.project_name}` : moving ? `Moving to ${plan.project_name}…` : plan.status === 'failed' ? `Move to ${plan.project_name} stopped` : `Move to ${plan.project_name}${plan.new_project ? ' (new)' : ''}`
  const showPlan = plan.status === 'proposed' || plan.status === 'failed'
  const setupKept = plan.setup.filter(line => !line.dropped).length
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
