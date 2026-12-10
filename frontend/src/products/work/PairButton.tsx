import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Users } from 'lucide-react'
import { pairingLabel } from '../../components/chat/AgentInTeamMark'
import { useChatStore } from '../../stores/useChatStore'
import {
  crewPairManage,
  crewPairRequest,
  teamError,
  type TeamPairRequest,
  type TeamTabAgent,
  type TeamTabPerson,
  type TeamTarget,
} from './teamApi'

const EVERYONE = 'everyone'

function formatIdleRemaining(expiresAt?: string): string {
  if (!expiresAt) return 'Auto-stops after 2 h idle'
  const ms = Date.parse(expiresAt) - Date.now()
  if (!Number.isFinite(ms) || ms <= 0) return 'Auto-stops soon'
  const mins = Math.max(1, Math.round(ms / 60_000))
  if (mins >= 60) {
    const h = Math.floor(mins / 60)
    const m = mins % 60
    return m > 0 ? `Auto-stops in ${h}h ${m}m if idle` : `Auto-stops in ${h}h if idle`
  }
  return `Auto-stops in ${mins}m if idle`
}

/** Work together now (owner, 10 Dec, #6870): start or stop pairing on your own chat, in its sharing menu. It works on a
 * Private agent too and never changes who it is shared with. */
export function PairControls({ target, agent, people, requests }: { target: TeamTarget; agent: TeamTabAgent; people: TeamTabPerson[]; requests?: TeamPairRequest[] }) {
  const [busy, setBusy] = useState(false)
  const [choice, setChoice] = useState('')
  const [keepOpen, setKeepOpen] = useState(false)
  const pair = agent.pair?.active ? agent.pair : undefined
  const teammates = people.filter(person => !person.you && person.note !== 'invited')
  const others = teammates.filter(person => !pair?.people?.some(paired => paired.user_id === person.user_id))
  const asking = (requests || []).filter(request => request.agent_id === agent.id && request.status === 'pending')
  const person = choice || teammates[0]?.user_id || ''
  const run = async (change: () => Promise<unknown>) => {
    if (busy) return
    setBusy(true)
    try { await change() } catch (cause) { useChatStore.getState?.()?.addToast?.(teamError(cause), 'error') } finally { setBusy(false) }
  }
  const answer = (request: TeamPairRequest, action: 'approve' | 'approve_everyone' | 'decline') =>
    run(() => crewPairRequest(target, { request_id: request.id, agent_id: request.agent_id, requester_id: request.requester_id, action }))
  const start = () => run(() => crewPairManage(target, { agent_id: agent.id, action: 'start', keep_open: keepOpen,
    ...(person === EVERYONE ? { scope: 'whole_team' as const } : { scope: 'chosen' as const, people: [person] }) }))
  const small = 'rounded-md border border-border bg-background px-2 py-1 text-xs font-medium text-foreground hover:bg-muted disabled:opacity-50'
  const select = 'min-w-0 flex-1 rounded-md border border-border bg-background px-2 py-1 text-xs text-foreground'
  return <section aria-label="Work together now" className="mt-3 space-y-1.5 border-t border-border pt-2.5 text-xs">
    <p className="font-medium text-foreground">Work together now</p>
    {asking.map(request => <div key={request.id} className="rounded-lg border border-amber-500/40 bg-amber-500/10 p-2">
      <p className="font-medium text-foreground">{request.requester_name || 'A teammate'} asked to pair</p>
      {request.note && <p className="mt-0.5 text-muted-foreground">“{request.note}”</p>}
      <div className="mt-1.5 flex flex-wrap items-center gap-1.5">
        <button type="button" disabled={busy} className={small} onClick={() => void answer(request, 'approve')}>Pair with {request.requester_name || 'them'}</button>
        <button type="button" disabled={busy} className={small} onClick={() => void answer(request, 'approve_everyone')}>Everyone</button>
        <button type="button" disabled={busy} className="px-2 py-1 text-muted-foreground hover:text-foreground" onClick={() => void answer(request, 'decline')}>Not now</button>
      </div>
    </div>)}
    {pair ? <>
      <div className="flex items-center gap-2">
        <span className="min-w-0 flex-1 text-success">● {pair.scope !== 'whole_team' && pair.people?.length ? `Pairing with ${pair.people.map(paired => paired.name).join(', ')}` : pairingLabel(pair)}</span>
        {pair.scope !== 'whole_team' && others.length > 0 && <select name="pair-add-person" aria-label="Pair with one more" value="" disabled={busy} className="rounded-md border border-border bg-background px-2 py-1 text-xs text-foreground"
          onChange={event => { const add = event.target.value; if (add) void run(() => crewPairManage(target, { agent_id: agent.id, action: 'add', people: [add] })) }}>
          <option value="">+ Add</option>
          {others.map(other => <option key={other.user_id} value={other.user_id}>{other.name}</option>)}
        </select>}
        <button type="button" disabled={busy} className={small} onClick={() => void run(() => crewPairManage(target, { agent_id: agent.id, action: 'stop' }))}>Stop</button>
      </div>
      <p className="text-[11px] text-muted-foreground">{pair.keep_open ? 'Stays open until you stop it.' : `${formatIdleRemaining(pair.expires_at)}.`}</p>
    </> : teammates.length === 0 ? <p className="text-muted-foreground">Nobody else is on the Team yet.</p> : <>
      <div className="flex items-center gap-2">
        <select name="pair-person" aria-label="Teammate" value={person} disabled={busy} className={select} onChange={event => setChoice(event.target.value)}>
          {teammates.map(teammate => <option key={teammate.user_id} value={teammate.user_id}>{teammate.name}</option>)}
          <option value={EVERYONE}>Everyone</option>
        </select>
        <button type="button" disabled={busy} className="shrink-0 rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground hover:bg-primary/90 disabled:opacity-50" onClick={() => void start()}>{busy ? 'Starting…' : 'Start pairing'}</button>
      </div>
      <label className="flex items-center gap-1.5 text-[11px] text-muted-foreground"><input type="checkbox" name="pair-keep-open" checked={keepOpen} onChange={event => setKeepOpen(event.target.checked)} />Keep open until I stop it (otherwise it stops after 2 hours idle)</label>
    </>}
    <p className="text-[11px] leading-snug text-muted-foreground">They type in this chat with you, using your accounts and files. It works on a Private agent too.</p>
  </section>
}

/** Teammate's header Ask to pair control (#5108): lets a teammate viewing a shared agent request
 * a Pair session with an optional short note, or cancel a pending request. */
export function AskToPairButton({
  target,
  agentId,
  ownerName,
  request,
  compact = false,
}: {
  target: TeamTarget
  agentId: string
  ownerName: string
  request?: TeamPairRequest
  compact?: boolean
}) {
  const [open, setOpen] = useState(false)
  const [note, setNote] = useState('')
  const [busy, setBusy] = useState(false)
  const [localReq, setLocalReq] = useState<TeamPairRequest | null | undefined>(undefined)
  const [position, setPosition] = useState({ left: 0, top: 0 })
  const btnRef = useRef<HTMLButtonElement>(null)
  const panelRef = useRef<HTMLDivElement>(null)

  const effectiveReq = localReq === undefined ? request : localReq ?? undefined
  const isPending = effectiveReq?.status === 'pending'
  const isDeclined = effectiveReq?.status === 'declined'

  useEffect(() => {
    setLocalReq(undefined)
  }, [agentId, request?.id, request?.status])

  useEffect(() => {
    if (!open) return
    const onDown = (event: PointerEvent) => {
      const node = event.target as Node
      if (!btnRef.current?.contains(node) && !panelRef.current?.contains(node)) setOpen(false)
    }
    const onKey = (event: KeyboardEvent) => { if (event.key === 'Escape') setOpen(false) }
    document.addEventListener('pointerdown', onDown)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('pointerdown', onDown)
      document.removeEventListener('keydown', onKey)
    }
  }, [open])

  useLayoutEffect(() => {
    if (!open) return
    const place = () => {
      const trigger = btnRef.current?.getBoundingClientRect()
      const panel = panelRef.current?.getBoundingClientRect()
      if (trigger && panel) {
        const preferTop = trigger.bottom + 6 + panel.height > window.innerHeight - 12
        const top = preferTop
          ? Math.max(12, trigger.top - panel.height - 6)
          : Math.min(trigger.bottom + 6, Math.max(12, window.innerHeight - panel.height - 12))
        setPosition({
          left: Math.max(12, Math.min(trigger.right - panel.width, window.innerWidth - panel.width - 12)),
          top,
        })
      }
    }
    place()
    window.addEventListener('resize', place)
    return () => window.removeEventListener('resize', place)
  }, [open, isPending])

  const sendRequest = async () => {
    if (busy) return
    setBusy(true)
    try {
      const res = await crewPairRequest(target, { agent_id: agentId, action: 'request', note: note.trim() || undefined })
      setLocalReq(res.request ?? { id: 'pending', agent_id: agentId, owner_id: '', requester_id: '', note: note.trim() || undefined, status: 'pending' })
      setNote('')
      setOpen(false)
    } catch (cause) {
      useChatStore.getState?.()?.addToast?.(teamError(cause), 'error')
    } finally {
      setBusy(false)
    }
  }

  const cancelRequest = async () => {
    if (busy) return
    setBusy(true)
    try {
      await crewPairRequest(target, { agent_id: agentId, request_id: effectiveReq?.id, action: 'cancel' })
      setLocalReq(null)
      setOpen(false)
    } catch (cause) {
      useChatStore.getState?.()?.addToast?.(teamError(cause), 'error')
    } finally {
      setBusy(false)
    }
  }

  return (
    <>
      <button
        ref={btnRef}
        type="button"
        onClick={() => setOpen(v => !v)}
        aria-expanded={open}
        aria-haspopup="dialog"
        aria-label={isPending ? `Pair requested with ${ownerName}` : `Ask ${ownerName} to pair`}
        title={isPending ? `Waiting for ${ownerName} to approve Pair` : `Ask ${ownerName} to pair in this chat`}
        className={compact
          ? `inline-flex shrink-0 items-center gap-1 rounded px-1.5 py-0.5 text-[10.5px] font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring ${
              isPending
                ? 'bg-amber-500/10 text-amber-700 hover:bg-amber-500/15 dark:text-amber-300'
                : 'text-muted-foreground hover:bg-muted hover:text-foreground'
            }`
          : `inline-flex shrink-0 items-center gap-1 rounded-md border px-2 py-1 text-xs font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring ${
              isPending
                ? 'border-amber-500/40 bg-amber-500/10 text-amber-700 hover:bg-amber-500/15 dark:text-amber-300'
                : 'border-border bg-background text-foreground hover:bg-muted'
            }`}
      >
        <Users aria-hidden="true" className="h-3 w-3 shrink-0" />
        <span>{isPending ? 'Pair requested' : isDeclined && !compact ? 'Ask again' : 'Pair'}</span>
      </button>

      {open && createPortal(
        <div
          ref={panelRef}
          role="dialog"
          data-workspace-collapse-ignore="true"
          aria-label={`Ask ${ownerName} to pair`}
          style={position}
          className="fixed z-50 w-72 max-w-[calc(100vw-1.5rem)] rounded-xl border border-border bg-popover p-3 text-xs text-popover-foreground shadow-xl"
        >
          {isPending ? (
            <>
              <p className="font-semibold text-foreground">Waiting for {ownerName}</p>
              <p className="mt-1 text-[11px] leading-snug text-muted-foreground">
                Your Pair request was sent. Once {ownerName} approves, you can message directly in this chat.
              </p>
              {effectiveReq?.note && <p className="mt-1.5 rounded bg-muted/60 px-2 py-1 text-[11px] text-foreground">“{effectiveReq.note}”</p>}
              <div className="mt-3 flex items-center justify-end gap-2">
                <button type="button" onClick={() => setOpen(false)} className="rounded-md px-2 py-1 text-[11px] text-muted-foreground hover:bg-muted">Close</button>
                <button type="button" disabled={busy} onClick={() => void cancelRequest()} className="rounded-md border border-border bg-background px-2.5 py-1 text-[11px] font-medium text-foreground hover:bg-muted disabled:opacity-50">
                  {busy ? 'Cancelling…' : 'Cancel request'}
                </button>
              </div>
            </>
          ) : (
            <form onSubmit={event => { event.preventDefault(); void sendRequest() }}>
              <p className="font-semibold text-foreground">Ask {ownerName} to pair</p>
              <p className="mt-0.5 text-[11px] leading-snug text-muted-foreground">
                {isDeclined ? `${ownerName} chose not now earlier. You can send a new request anytime.` : `${ownerName} can start Pair for you with one click.`}
              </p>
              <input
                type="text"
                maxLength={240}
                value={note}
                onChange={event => setNote(event.target.value)}
                placeholder="Optional note (e.g. help debug checkout)"
                className="mt-2.5 w-full rounded-md border border-border bg-background px-2.5 py-1.5 text-xs text-foreground placeholder:text-muted-foreground focus:border-primary focus:outline-none"
              />
              <div className="mt-2.5 flex items-center justify-end gap-2">
                <button type="button" onClick={() => setOpen(false)} className="rounded-md px-2 py-1 text-[11px] text-muted-foreground hover:bg-muted">Cancel</button>
                <button type="submit" disabled={busy} className="rounded-md bg-primary px-2.5 py-1 text-[11px] font-semibold text-primary-foreground hover:bg-primary/90 disabled:opacity-50">
                  {busy ? 'Sending…' : 'Send request'}
                </button>
              </div>
            </form>
          )}
        </div>,
        document.body,
      )}
    </>
  )
}
