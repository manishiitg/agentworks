import { actOnAgentFork } from './agentForkApi'
import { AGENT_COPIES_MINIMIZED_EVENT, useForkDialogMinimize } from './agentForkMinimize'
import { useCallback, useEffect, useState } from 'react'
import { createPortal } from 'react-dom'
import { teamError, teamRequest, type TeamTabState } from '../../products/work/teamApi'
import { useChatStore } from '../../stores/useChatStore'
import { GitFork, Minimize2 } from 'lucide-react'
import { WorkspaceContextRow } from '../workspace/WorkspaceContextCard'

type ForkOffer = { id: string; sender_id: string; recipient_id: string; ready: boolean; self_fork?: boolean; pair_with_sender?: boolean; note_only?: boolean; note?: string; agent: { name: string } }
type ForkJob = { id: string; fork_id?: string; name: string; stage: string; line: string; percent: number; error?: string }

// Shown in the header and the Team menu at once: a finished accept is announced once, not per place.
const announced = new Set<string>()
// Each new copy pops up once, bottom right, like a Pair request (owner, 14 Dec: the Agent copies row alone was easy to miss).
const toasted = new Set<string>()
const running = (job: ForkJob) => job.stage !== 'done' && job.stage !== 'failed'

/** No surface-owned transfer state: offers are the server's pending records and progress is the Mac's own fork jobs
 * (#3218), so the header and the Team menu show the same thing and a copy keeps going after the dialog closes. */
export function PendingAgentForks({ state, place = 'header' }: { state: TeamTabState; place?: 'header' | 'menu' }) {
  const [offers, setOffers] = useState<ForkOffer[]>([])
  const [jobs, setJobs] = useState<ForkJob[]>([])
  const [open, setOpen] = useState(false)
  const [error, setError] = useState('')
  const [highlighted, setHighlighted] = useState(false)
  const [toast, setToast] = useState<ForkOffer | null>(null)
  const { dialogRef, minimizing, minimizeStyle, minimize, reset: resetMinimize } = useForkDialogMinimize(() => setOpen(false))
  const target = state.target
  const local = target?.localProject
  const me = state.view?.people?.find(person => person.you)?.user_id
  const reload = useCallback(async () => {
    if (!target || !state.view?.team.on || !me) { setOffers([]); return }
    try {
      const data = await teamRequest<{ forks: ForkOffer[] }>(target, '/agent-forks')
      setOffers((data.forks ?? []).filter(offer => offer.ready && offer.recipient_id === me))
    } catch { setOffers([]) }
  }, [target?.project, target?.connection, state.view, me])
  const readJobs = useCallback(async () => {
    if (!local) { setJobs([]); return [] }
    try {
      const data = await teamRequest<{ jobs: ForkJob[] }>({ project: local }, '/agent-fork-local/jobs')
      setJobs(data.jobs ?? [])
      return data.jobs ?? []
    } catch { return [] }
  }, [local])
  // Team's existing crew_panel notice refreshes state.view. No new polling while nothing is being copied.
  useEffect(() => { void reload(); void readJobs() }, [reload, readJobs])
  // A fork started from a teammate's agent shows its progress here too.
  useEffect(() => {
    const started = () => { void readJobs() }
    window.addEventListener('agentworks:fork-started', started)
    return () => window.removeEventListener('agentworks:fork-started', started)
  }, [readJobs])
  useEffect(() => {
    let timer: number | null = null
    const onMinimized = () => {
      void readJobs()
      setHighlighted(true)
      if (timer !== null) window.clearTimeout(timer)
      timer = window.setTimeout(() => { setHighlighted(false); timer = null }, 1400)
    }
    window.addEventListener(AGENT_COPIES_MINIMIZED_EVENT, onMinimized)
    return () => {
      window.removeEventListener(AGENT_COPIES_MINIMIZED_EVENT, onMinimized)
      if (timer !== null) window.clearTimeout(timer)
    }
  }, [readJobs])
  useEffect(() => {
    const fresh = offers.find(offer => !toasted.has(offer.id))
    for (const offer of offers) toasted.add(offer.id)
    setToast(current => fresh || (current && offers.some(offer => offer.id === current.id) ? current : null))
  }, [offers])
  const busy = jobs.some(running)
  const dismiss = useCallback(() => {
    if (busy) minimize()
    else { resetMinimize(); setOpen(false) }
  }, [busy, minimize, resetMinimize])
  useEffect(() => {
    if (!open) return
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') dismiss() }
    document.addEventListener('keydown', onKey)
    return () => document.removeEventListener('keydown', onKey)
  }, [open, dismiss])
  useEffect(() => {
    if (!busy) return
    const timer = window.setInterval(() => {
      void readJobs().then(next => {
        let finished = false
        const completedForks = new Set<string>()
        for (const job of next) {
          if (running(job) || !job.fork_id || announced.has(job.id)) continue
          announced.add(job.id); finished = true
          if (job.stage === 'done') {
            completedForks.add(job.fork_id)
            useChatStore.getState().addToast(`${job.name || 'The agent'} was copied to your Mac. Open it in your project's agent list.`, 'success')
          } else {
            useChatStore.getState().addToast(`${job.name || 'The agent'} wasn't copied: ${job.error || 'try again.'}`, 'error')
          }
        }
        if (completedForks.size) setOffers(current => current.filter(offer => !completedForks.has(offer.id)))
        if (finished) { void reload(); window.dispatchEvent(new Event('agentworks:team-updated')) }
      })
    }, 1000)
    return () => window.clearInterval(timer)
  }, [busy, readJobs, reload])
  useEffect(() => {
    if (open && !offers.length && !jobs.some(running)) setOpen(false)
  }, [open, offers.length, jobs])
  async function accept(offer: ForkOffer) {
    if (!target) return
    setError('')
    try {
      const result = await actOnAgentFork<ForkJob & { accepted?: boolean; paired?: boolean }>(target, 'accept', { fork_id: offer.id, name: offer.agent.name }, true)
      if (!local && result?.accepted) {
        setOffers(current => current.filter(item => item.id !== offer.id))
        useChatStore.getState().addToast(
          offer.pair_with_sender
            ? `${offer.agent.name} opened as your chat (paired with ${state.view?.people.find(person => person.user_id === offer.sender_id)?.name || 'the sender'}).`
            : `${offer.agent.name} was added to your project's agent list.`,
          'success',
        )
        void reload()
        window.dispatchEvent(new Event('agentworks:team-updated'))
        return
      }
      setJobs(current => [...current.filter(item => item.id !== result.id), result])
    } catch (cause) {
      setError(teamError(cause))
      void reload()
    }
  }
  async function decline(offer: ForkOffer) {
    if (!target) return
    setError('')
    try { await actOnAgentFork(target, 'cancel', { fork_id: offer.id }); await reload() } catch (cause) { setError(teamError(cause)) }
  }
  const active = jobs.filter(running)
  const jobFor = (offer: ForkOffer) => jobs.filter(job => job.fork_id === offer.id).at(-1)
  if (!offers.length && !active.length) return null
  const percent = active.length ? Math.round(active.reduce((sum, job) => sum + job.percent, 0) / active.length) : 0
  const detail = active.length ? `Copying · ${percent}%` : `${offers.length} ready`
  const toastSender = toast ? state.view?.people.find(person => person.user_id === toast.sender_id)?.name || 'A teammate' : ''
  const forkToast = toast && place === 'menu' && createPortal(<div role="status" aria-label="Chat copy" className="fixed bottom-4 right-4 z-50 flex w-80 max-w-[calc(100vw-2rem)] items-start gap-2.5 rounded-xl border border-primary/40 bg-popover p-3 shadow-xl">
    <GitFork aria-hidden="true" className="mt-0.5 h-4 w-4 shrink-0 text-primary" />
    <div className="min-w-0 flex-1">
      <p className="truncate text-xs font-semibold text-foreground">{toast.self_fork ? `Your copy of ${toast.agent.name} is ready` : `${toastSender} sent you ${toast.agent.name}`}</p>
      <p className="mt-0.5 text-[11px] text-muted-foreground">A copy of their chat, with its history, for you to continue.</p>
      <div className="mt-2 flex items-center gap-1.5">
        <button type="button" onClick={() => { const offer = toast; setToast(null); void accept(offer) }} className="rounded-md border border-primary/40 bg-primary/15 px-2.5 py-1 text-[11px] font-semibold text-primary hover:bg-primary/20">Open it</button>
        <button type="button" onClick={() => setToast(null)} className="rounded-md border border-border bg-muted px-2.5 py-1 text-[11px] font-medium text-foreground hover:bg-muted/80">Not now</button>
      </div>
    </div>
  </div>, document.body)
  return <>
    {forkToast}
    {place === 'menu'
      ? <div data-agent-copies-anchor="menu" className={`rounded-md transition-all duration-300 ${highlighted ? 'bg-primary/15 ring-2 ring-primary/60' : ''}`}>
        <WorkspaceContextRow icon={GitFork} detail={<span className={active.length ? 'text-primary' : ''}>{detail}</span>} onClick={() => setOpen(true)}>Agent copies</WorkspaceContextRow>
      </div>
      // Header: the same pill as Team · N working (owner, 20 Nov: the plain link looked out of place).
      : <button type="button" data-agent-copies-anchor="header" onClick={() => setOpen(true)} aria-label={`Agent copies: ${detail}`} className={`flex h-8 shrink-0 items-center gap-1.5 rounded-full border px-2.5 text-xs text-muted-foreground transition-all duration-300 hover:bg-muted ${highlighted ? 'border-primary bg-primary/15 ring-2 ring-primary/60' : 'border-border'}`}>
        <GitFork className={`h-3.5 w-3.5 ${active.length ? 'animate-pulse text-primary' : ''}`} />
        {active.length ? <span className="text-primary">Copying · {percent}%</span> : <span>{offers.length === 1 ? '1 copy ready' : `${offers.length} copies ready`}</span>}
      </button>}
    {open && createPortal(<div className={`fixed inset-0 z-[100] flex items-center justify-center bg-background/70 p-4 transition-opacity duration-200 ${minimizing ? 'pointer-events-none opacity-0' : 'opacity-100'}`} onClick={dismiss}>
      <section ref={dialogRef} style={minimizeStyle} role="dialog" aria-modal="true" aria-labelledby="pending-forks-title" className="w-full max-w-md space-y-4 rounded-xl border border-border bg-background p-5 shadow-xl" onClick={event => event.stopPropagation()}>
        <div className="flex items-center justify-between gap-2">
          <h2 id="pending-forks-title" className="font-semibold">Agent copies ready for you</h2>
          {busy && <button type="button" onClick={minimize} title="Minimize to Agent copies" aria-label="Minimize to Agent copies" className="rounded-md p-1 text-muted-foreground hover:bg-muted hover:text-foreground"><Minimize2 className="h-4 w-4" /></button>}
        </div>
        {offers.map(offer => {
          const job = jobFor(offer)
          const sender = state.view?.people.find(person => person.user_id === offer.sender_id)?.name || 'A teammate'
          return <div key={offer.id} className="space-y-2">
            <p className="text-sm">{offer.self_fork ? `Your copy of ${offer.agent.name} is ready.` : offer.pair_with_sender ? `${sender} forked ${offer.agent.name} to you.` : `${sender} shared a copy of ${offer.agent.name} with you.`}</p>
            {offer.note && <p className="rounded-md bg-muted px-2.5 py-1.5 text-xs text-foreground">“{offer.note}”</p>}
            <p className="text-xs text-muted-foreground">{offer.pair_with_sender ? `${offer.note_only ? 'Starts fresh with their note only (earlier chat history skipped). ' : ''}Opens as your own chat using your login; ${sender} stays paired so they can read and help (you can stop pairing anytime).` : 'The whole conversation is included. Your new agent starts Not shared, using your own login. The original stays unchanged.'}</p>
            {job && running(job)
              ? <div role="status" className="space-y-1.5"><div className="h-1.5 overflow-hidden rounded-full bg-muted"><div className="h-full rounded-full bg-primary transition-all duration-500" style={{ width: `${job.percent}%` }} /></div><p className="text-sm">{job.line}</p></div>
              : <>
                {job?.stage === 'failed' && <p role="alert" className="text-sm text-destructive">{job.error}</p>}
                <div className="flex justify-end gap-2"><button type="button" className="rounded-md px-3 py-2 text-sm hover:bg-muted" onClick={() => { void decline(offer) }}>{offer.pair_with_sender ? 'Not now' : 'Decline'}</button><button type="button" className="rounded-md bg-primary px-3 py-2 text-sm text-primary-foreground" onClick={() => { void accept(offer) }}>{job?.stage === 'failed' ? 'Try again' : offer.pair_with_sender ? (local ? 'Open on my Mac' : 'Open chat') : 'Accept copy'}</button></div>
              </>}
          </div>
        })}
        {active.filter(job => !job.fork_id).map(job => <div key={job.id} role="status" className="space-y-1.5">
          <p className="text-sm">Copying {job.name || 'an agent'} to your Mac</p>
          <div className="h-1.5 overflow-hidden rounded-full bg-muted"><div className="h-full rounded-full bg-primary transition-all duration-500" style={{ width: `${job.percent}%` }} /></div>
          <p className="text-xs text-muted-foreground">{job.line}</p>
        </div>)}
        {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
        <div className="flex items-center justify-between gap-2">
          {busy ? <p className="text-xs text-muted-foreground">Minimize to keep working — copying keeps going in Agent copies and you'll get a notice when it's done.</p> : <span />}
          <button type="button" className="inline-flex shrink-0 items-center gap-1.5 rounded-md px-3 py-2 text-sm hover:bg-muted" onClick={dismiss}>{busy && <Minimize2 className="h-3.5 w-3.5" />}{busy ? 'Minimize' : 'Close'}</button>
        </div>
      </section>
    </div>, document.body)}
  </>
}
