import { useEffect, useLayoutEffect, useRef, useState, type RefObject } from 'react'
import { createPortal } from 'react-dom'
import { Check, ChevronDown, GitFork, Lock, Users, X } from 'lucide-react'
import { actOnAgentFork } from '../../components/chat/agentForkApi'
import { Avatar } from '../../components/ui/Avatar'
import { useChatStore } from '../../stores/useChatStore'
import { TID } from '../../testids'
import { openCrewAccess } from './MacSharedAgents'
import {
  crewPairManage,
  crewPairRequest,
  teamAgentForTab,
  teamError,
  useTeamTab,
  type TeamPairRequest,
  type TeamTabAgent,
  type TeamTabPerson,
  type TeamTarget,
} from './teamApi'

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

function pairPillLabel(agent: TeamTabAgent): string {
  const pair = agent.pair
  if (!pair?.active) return 'Pair'
  if (pair.scope === 'whole_team') return 'Pairing · Everyone'
  const names = (pair.people || []).map(p => p.name).filter(Boolean)
  if (!names.length) return 'Pairing'
  if (names.length === 1) return `Pairing · ${names[0]}`
  return `Pairing · ${names[0]} +${names.length - 1}`
}

function pairComposerLabel(agent: TeamTabAgent): string {
  const pair = agent.pair
  if (!pair?.active) return 'Pair'
  if (pair.scope === 'whole_team') return 'Pairing · All'
  const count = (pair.people || []).filter(p => Boolean(p.name || p.user_id)).length
  return count > 1 ? `Pairing · ${count}` : 'Pairing'
}

/** Pair live (#5108): start, change or stop pairing on your own chat, Private or Team; who it is shared with does not
 * change. The message box's Pair button and the sharing menu show the same one (owner, 10 Dec). */
function PairLive({ target, agent, people, requests, onDone }: { target: TeamTarget; agent: TeamTabAgent; people: TeamTabPerson[]; requests?: TeamPairRequest[]; onDone?: () => void }) {
  const [busy, setBusy] = useState(false)
  const pair = agent.pair?.active ? agent.pair : undefined
  const [scope, setScope] = useState<'chosen' | 'whole_team'>(pair?.scope || 'chosen')
  const [selected, setSelected] = useState<string[]>(() => (pair?.people || []).map(p => p.user_id))
  const [keepOpen, setKeepOpen] = useState(Boolean(pair?.keep_open))
  const teammates = people.filter(p => !p.you && p.note !== 'invited')
  const asking = (requests || []).filter(r => r.agent_id === agent.id && r.status === 'pending')

  useEffect(() => {
    setScope(pair?.scope || 'chosen')
    setSelected((pair?.people || []).map(p => p.user_id))
    setKeepOpen(Boolean(pair?.keep_open))
  }, [pair?.scope, pair?.keep_open, pair?.people?.map(p => p.user_id).join(',')]) // eslint-disable-line react-hooks/exhaustive-deps

  const togglePerson = (userId: string) => {
    if (scope === 'whole_team') {
      setScope('chosen')
      setSelected([userId])
      return
    }
    setSelected(curr => (curr.includes(userId) ? curr.filter(id => id !== userId) : [...curr, userId]))
  }

  const runManage = async (body: { action: 'start' | 'stop'; scope?: 'chosen' | 'whole_team'; people?: string[]; keep_open?: boolean }) => {
    if (busy) return
    setBusy(true)
    try {
      await crewPairManage(target, { agent_id: agent.id, ...body })
      onDone?.()
    } catch (cause) {
      useChatStore.getState?.()?.addToast?.(teamError(cause), 'error')
    } finally {
      setBusy(false)
    }
  }

  const answerRequest = async (req: TeamPairRequest, action: 'approve' | 'approve_everyone' | 'decline') => {
    if (busy) return
    setBusy(true)
    try {
      await crewPairRequest(target, { request_id: req.id, agent_id: req.agent_id, requester_id: req.requester_id, action })
      if (action !== 'decline') onDone?.()
    } catch (cause) {
      useChatStore.getState?.()?.addToast?.(teamError(cause), 'error')
    } finally {
      setBusy(false)
    }
  }

  const currentIds = (pair?.people || []).map(p => p.user_id).sort().join(',')
  const nextIds = [...selected].sort().join(',')
  const dirty = !pair || scope !== pair.scope || keepOpen !== Boolean(pair.keep_open) || (scope === 'chosen' && currentIds !== nextIds)
  const canSubmit = scope === 'whole_team' || selected.length > 0

  return (
    <>
      {asking.length > 0 && (
        <div className="mt-2.5 space-y-1.5">
          {asking.map(req => (
            <div key={req.id} className="rounded-lg border border-amber-500/40 bg-amber-500/10 p-2">
              <p className="text-[11px] font-semibold text-foreground">
                {req.requester_name || 'A teammate'} asked to pair
              </p>
              {req.note && <p className="mt-0.5 text-[11px] text-muted-foreground">“{req.note}”</p>}
              <div className="mt-2 flex flex-wrap items-center gap-1.5">
                <button
                  type="button"
                  disabled={busy}
                  onClick={() => void answerRequest(req, 'approve')}
                  className="rounded-md border border-emerald-500/40 bg-emerald-500/15 px-2 py-1 text-[11px] font-semibold text-emerald-700 hover:bg-emerald-500/20 disabled:opacity-50 dark:text-emerald-300"
                >
                  Pair with {req.requester_name || 'them'}
                </button>
                <button
                  type="button"
                  disabled={busy}
                  onClick={() => void answerRequest(req, 'approve_everyone')}
                  className="rounded-md border border-border bg-background px-2 py-1 text-[11px] font-medium text-foreground hover:bg-muted disabled:opacity-50"
                >
                  Everyone
                </button>
                <button
                  type="button"
                  disabled={busy}
                  onClick={() => void answerRequest(req, 'decline')}
                  className="rounded-md px-2 py-1 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"
                >
                  Not now
                </button>
              </div>
            </div>
          ))}
        </div>
      )}

      <div className="mt-2.5 space-y-1">
        <button
          type="button"
          role="checkbox"
          aria-checked={scope === 'whole_team'}
          onClick={() => setScope(curr => (curr === 'whole_team' ? 'chosen' : 'whole_team'))}
          className={`flex w-full items-center gap-2 rounded-lg border px-2 py-1.5 text-left transition-colors ${
            scope === 'whole_team' ? 'border-emerald-500/45 bg-emerald-500/10' : 'border-transparent hover:bg-muted/60'
          }`}
        >
          <span className="grid h-5 w-5 shrink-0 place-items-center rounded-full bg-muted text-muted-foreground">
            <Users aria-hidden="true" className="h-3 w-3" />
          </span>
          <span className="min-w-0 flex-1 truncate font-medium text-foreground">Everyone on Team</span>
          <span className={`inline-flex h-4 w-4 shrink-0 items-center justify-center rounded border ${scope === 'whole_team' ? 'border-emerald-500 bg-emerald-500 text-background' : 'border-border bg-background'}`}>
            {scope === 'whole_team' && <Check className="h-3 w-3" />}
          </span>
        </button>

        <div className="border-t border-border/60 pt-1">
          <div className="max-h-40 space-y-0.5 overflow-y-auto">
            {teammates.length === 0 ? (
              <p className="px-2 py-2 text-[11px] text-muted-foreground">
                No other teammates have joined this Team yet.
              </p>
            ) : (
              teammates.map(person => {
                const checked = scope === 'chosen' && selected.includes(person.user_id)
                return (
                  <button
                    key={person.user_id}
                    type="button"
                    role="checkbox"
                    aria-checked={checked}
                    onClick={() => togglePerson(person.user_id)}
                    className={`flex w-full items-center gap-2 rounded-lg border px-2 py-1.5 text-left transition-colors ${
                      checked ? 'border-emerald-500/45 bg-emerald-500/10' : 'border-transparent hover:bg-muted/60'
                    }`}
                  >
                    <span className="relative inline-flex shrink-0">
                      <Avatar
                        name={person.name}
                        avatar_url={person.avatar_url}
                        avatar_icon={person.avatar_icon}
                        avatar_color={person.avatar_color}
                        connection={target.connection}
                        className="h-5 w-5 text-[9px] font-semibold"
                      />
                      {person.active && <span className="absolute -bottom-px -right-px h-1.5 w-1.5 rounded-full border border-popover bg-emerald-500" />}
                    </span>
                    <span className="min-w-0 flex-1 truncate font-medium text-foreground">{person.name}</span>
                    <span className={`inline-flex h-4 w-4 shrink-0 items-center justify-center rounded border ${checked ? 'border-emerald-500 bg-emerald-500 text-background' : 'border-border bg-background'}`}>
                      {checked && <Check className="h-3 w-3" />}
                    </span>
                  </button>
                )
              })
            )}
          </div>
        </div>
      </div>

      <div className="mt-2.5 border-t border-border/60 pt-2">
        <button
          type="button"
          role="checkbox"
          aria-checked={keepOpen}
          onClick={() => setKeepOpen(v => !v)}
          className={`flex w-full items-center gap-2 rounded-lg border px-2 py-1.5 text-left transition-colors ${
            keepOpen ? 'border-emerald-500/45 bg-emerald-500/10' : 'border-transparent hover:bg-muted/60'
          }`}
        >
          <span className="min-w-0 flex-1">
            <span className="block font-medium text-foreground">Keep open always</span>
            <span className="block text-[10px] leading-snug text-muted-foreground">No 2 h idle auto-stop — stays open until stopped</span>
          </span>
          <span className={`inline-flex h-4 w-4 shrink-0 items-center justify-center rounded border ${keepOpen ? 'border-emerald-500 bg-emerald-500 text-background' : 'border-border bg-background'}`}>
            {keepOpen && <Check className="h-3 w-3" />}
          </span>
        </button>
      </div>

      <p className="mt-2 flex items-center gap-1.5 text-[10.5px] text-muted-foreground">
        <Lock aria-hidden="true" className="h-3 w-3 shrink-0" />
        <span className="min-w-0 flex-1">
          {agent.in_team ? 'Share setting unchanged' : 'Share stays private'} · {keepOpen ? 'Stays open until stopped' : pair ? formatIdleRemaining(pair.expires_at) : 'Auto-stops after 2 h idle'}
        </span>
      </p>

      <div className="mt-3 flex items-center justify-between gap-2 border-t border-border pt-2.5">
        {pair ? (
          <>
            <button
              type="button"
              disabled={busy}
              onClick={() => void runManage({ action: 'stop' })}
              className="rounded-md border border-destructive/40 bg-destructive/10 px-2.5 py-1.5 text-[11px] font-semibold text-destructive hover:bg-destructive/15 disabled:opacity-50"
            >
              {busy ? 'Stopping…' : 'Stop pairing'}
            </button>
            {dirty && (
              <button
                type="button"
                disabled={busy || !canSubmit}
                onClick={() => void runManage({ action: 'start', scope, people: scope === 'chosen' ? selected : undefined, keep_open: keepOpen })}
                className="rounded-md bg-primary px-2.5 py-1.5 text-[11px] font-semibold text-primary-foreground hover:bg-primary/90 disabled:opacity-50"
              >
                {busy ? 'Saving…' : 'Update'}
              </button>
            )}
          </>
        ) : (
          <button
            type="button"
            disabled={busy || !canSubmit}
            onClick={() => void runManage({ action: 'start', scope, people: scope === 'chosen' ? selected : undefined, keep_open: keepOpen })}
            className="w-full rounded-md bg-primary px-3 py-1.5 text-xs font-semibold text-primary-foreground hover:bg-primary/90 disabled:opacity-50"
          >
            {busy ? 'Starting…' : scope === 'whole_team' ? 'Start pairing with Everyone' : selected.length === 1 ? `Start pairing with ${teammates.find(p => p.user_id === selected[0])?.name || '1 person'}` : selected.length > 1 ? `Start pairing with ${selected.length} people` : 'Start pairing'}
          </button>
        )}
      </div>
    </>
  )
}

/** Send copy: one teammate gets their own private copy of the chat. */
function PairCopy({ target, agent, people, onDone }: { target: TeamTarget; agent: TeamTabAgent; people: TeamTabPerson[]; onDone: () => void }) {
  const [copySendingId, setCopySendingId] = useState<string | null>(null)
  const [copyError, setCopyError] = useState('')
  const teammates = people.filter(p => !p.you && p.note !== 'invited')

  const runSendCopyTo = async (person: TeamTabPerson) => {
    if (copySendingId) return
    setCopySendingId(person.user_id)
    setCopyError('')
    try {
      await actOnAgentFork(target, 'send', { agent_id: agent.id, recipient_id: person.user_id })
      useChatStore.getState?.()?.addToast?.(`Copy sent to ${person.name} — they can accept it in their project.`, 'success')
      onDone()
    } catch (cause) {
      setCopyError(teamError(cause) || `Could not send copy to ${person.name}. Try again.`)
    } finally {
      setCopySendingId(null)
    }
  }

  return (
    <>
      <div className="mt-2.5 max-h-52 space-y-1 overflow-y-auto">
        {teammates.length === 0 ? (
          <p className="rounded-lg border border-dashed border-border px-2.5 py-2 text-[11px] text-muted-foreground">
            No other teammates have joined this Team yet.
          </p>
        ) : (
          teammates.map(person => {
            const sendingThis = copySendingId === person.user_id
            return (
              <div
                key={person.user_id}
                className="flex items-center gap-2 rounded-lg px-2 py-1.5 hover:bg-muted/50"
              >
                <span className="relative inline-flex shrink-0">
                  <Avatar
                    name={person.name}
                    avatar_url={person.avatar_url}
                    avatar_icon={person.avatar_icon}
                    avatar_color={person.avatar_color}
                    connection={target.connection}
                    className="h-5 w-5 text-[9px] font-semibold"
                  />
                  {person.active && <span className="absolute -bottom-px -right-px h-1.5 w-1.5 rounded-full border border-popover bg-emerald-500" />}
                </span>
                <span className="min-w-0 flex-1 truncate font-medium text-foreground">{person.name}</span>
                <button
                  type="button"
                  disabled={Boolean(copySendingId)}
                  onClick={() => void runSendCopyTo(person)}
                  className="shrink-0 rounded-md border border-border bg-background px-2.5 py-1 text-[11px] font-medium text-foreground hover:bg-muted disabled:opacity-50"
                >
                  {sendingThis ? 'Sending…' : 'Send'}
                </button>
              </div>
            )
          })
        )}
      </div>

      {copyError && (
        <p role="alert" className="mt-2 rounded-md border border-destructive/40 bg-destructive/10 px-2 py-1.5 text-[11px] text-destructive">
          {copyError}
        </p>
      )}

      <p className="mt-2.5 flex items-center gap-1.5 border-t border-border pt-2 text-[10.5px] text-muted-foreground">
        <Lock aria-hidden="true" className="h-3 w-3 shrink-0" />
        <span>Works on private chats too · Share stays unchanged · Expires in 7 d</span>
      </p>
    </>
  )
}

/** Pairing in your own chat's sharing menu (owner, 10 Dec, #6870). */
export function PairControls(props: { target: TeamTarget; agent: TeamTabAgent; people: TeamTabPerson[]; requests?: TeamPairRequest[] }) {
  return <section aria-label="Work together now" className="mt-3 border-t border-border pt-2.5 text-xs">
    <p className="font-medium text-foreground">Work together now</p>
    <PairLive {...props} />
  </section>
}

/** A popover on its button: above it when there is no room below, closed by a click elsewhere or Escape. `content`
 * places it again when what it shows changes size. */
function usePopover(open: boolean, setOpen: (open: boolean) => void, btnRef: RefObject<HTMLButtonElement | null>, panelRef: RefObject<HTMLDivElement | null>, content?: unknown) {
  const [position, setPosition] = useState({ left: 0, top: 0 })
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
  }, [open, setOpen, btnRef, panelRef])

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
  }, [open, btnRef, panelRef, content])
  return position
}

/** Pair in the message box of your own chat (owner, 10 Dec: "can we have same pair ui like before"). */
export function ComposerPairButton({ projectId, conversationKey, isDefault }: { projectId: string; conversationKey?: string; isDefault: boolean }) {
  const team = useTeamTab(projectId)
  const { target, view } = team
  const agent = teamAgentForTab(team, conversationKey, isDefault, true)
  const [open, setOpen] = useState(false)
  const [mode, setMode] = useState<'pair' | 'copy'>('pair')
  const btnRef = useRef<HTMLButtonElement>(null)
  const panelRef = useRef<HTMLDivElement>(null)
  const people = view?.people || []
  const asking = (view?.pair_requests || []).filter(request => request.agent_id === agent?.id && request.status === 'pending').length
  const position = usePopover(open, setOpen, btnRef, panelRef, `${mode} ${asking} ${people.length}`)
  if (!agent || agent.kind === 'terminal') return null
  const pair = agent.pair?.active ? agent.pair : undefined
  const fullLabel = pairPillLabel(agent)
  const close = () => setOpen(false)
  const tab = (id: 'pair' | 'copy', Icon: typeof Users, label: string) => (
    <button type="button" role="tab" aria-selected={mode === id} onClick={() => setMode(id)}
      className={`inline-flex items-center gap-1.5 border-b-2 py-2 text-xs font-medium transition-colors ${mode === id ? 'border-primary text-foreground' : 'border-transparent text-muted-foreground hover:text-foreground'}`}>
      <Icon aria-hidden="true" className="h-3.5 w-3.5" />
      {label}
    </button>
  )
  const closeButton = <button type="button" aria-label="Close Pair menu" onClick={close} className="rounded p-1 text-muted-foreground hover:bg-muted hover:text-foreground"><X className="h-3.5 w-3.5" /></button>
  return <>
    <button ref={btnRef} type="button" data-testid={TID.CHAT_PAIR_BUTTON} aria-expanded={open} aria-haspopup="dialog"
      aria-label={pair ? `${fullLabel} — manage Pair session` : 'Pair with teammates in this chat'}
      title={pair ? `${fullLabel} — click to manage or stop` : 'Pair with teammates in this chat (works even when private)'}
      onClick={() => { setMode('pair'); setOpen(value => !value) }}
      className={pair
        ? 'relative inline-flex h-5 shrink-0 items-center gap-1.5 rounded-md border border-border/80 bg-muted/50 px-1.5 text-[10.5px] font-medium leading-none text-foreground/85 transition-colors hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'
        : 'relative inline-flex h-5 shrink-0 items-center gap-1 rounded-md px-1.5 text-[11px] font-medium leading-none text-muted-foreground transition-colors hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'}>
      {pair ? <span aria-hidden="true" className="h-1.5 w-1.5 shrink-0 rounded-full bg-success" /> : <Users aria-hidden="true" className="h-3 w-3 shrink-0" />}
      <span className="max-w-24 truncate">{pairComposerLabel(agent)}</span>
      <ChevronDown aria-hidden="true" className="h-2.5 w-2.5 shrink-0 opacity-60" />
      {asking > 0 && <span aria-label={`${asking} pair request${asking > 1 ? 's' : ''}`} className="absolute -right-1 -top-1 inline-flex h-3.5 min-w-3.5 items-center justify-center rounded-full bg-warning px-1 text-[9px] font-bold text-warning-foreground">{asking}</span>}
    </button>
    {open && createPortal(<div ref={panelRef} role="dialog" data-workspace-collapse-ignore="true" aria-label="Pair in this chat" style={position}
      className="fixed z-50 max-h-[calc(100vh-24px)] w-80 max-w-[calc(100vw-1.5rem)] overflow-y-auto rounded-xl border border-border bg-popover text-xs text-popover-foreground shadow-xl">
      {!target || !(view?.team?.on || view?.shared_in) ? <div className="p-3">
        <div className="flex items-start justify-between gap-2"><p className="font-semibold text-foreground">Turn on Team first</p>{closeButton}</div>
        <p className="mt-1 text-[11px] leading-snug text-muted-foreground">Pair connects teammates in your project Team. Turn on Team to invite someone to this chat.</p>
        <button type="button" onClick={() => { close(); openCrewAccess(projectId, '', 'team', 'people') }} className="mt-2.5 inline-flex rounded-md border border-border bg-background px-2.5 py-1 text-[11px] font-medium text-foreground hover:bg-muted">Open Team settings</button>
      </div> : <>
        <div className="flex items-center justify-between gap-2 border-b border-border px-3 pt-1">
          <div role="tablist" aria-label="Collaboration mode" className="flex items-center gap-3">{tab('pair', Users, 'Pair live')}{tab('copy', GitFork, 'Send copy')}</div>
          {closeButton}
        </div>
        <div className="p-3">
          <p className="text-[11px] leading-snug text-muted-foreground">{mode === 'copy' ? 'Send one teammate their own private copy of this chat.' : pair ? 'Pairing live — stop anytime.' : 'Work in this chat together live. Stop anytime.'}</p>
          {mode === 'pair' ? <PairLive target={target} agent={agent} people={people} requests={view.pair_requests} onDone={close} /> : <PairCopy target={target} agent={agent} people={people} onDone={close} />}
        </div>
      </>}
    </div>, document.body)}
  </>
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
  const btnRef = useRef<HTMLButtonElement>(null)
  const panelRef = useRef<HTMLDivElement>(null)

  const effectiveReq = localReq === undefined ? request : localReq ?? undefined
  const isPending = effectiveReq?.status === 'pending'
  const isDeclined = effectiveReq?.status === 'declined'

  useEffect(() => {
    setLocalReq(undefined)
  }, [agentId, request?.id, request?.status])

  const position = usePopover(open, setOpen, btnRef, panelRef, isPending)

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
