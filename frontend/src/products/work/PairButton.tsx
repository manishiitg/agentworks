import { useChatPresence } from './useChatPresence'
import { TID } from '../../testids'
import { ChatAccess } from './ChatAccess'
import { lazy, Suspense, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Users, X } from 'lucide-react'
import { Avatar } from '../../components/ui/Avatar'
import { useMobileViewport } from '../../hooks/useMobileViewport'
import { useChatStore } from '../../stores/useChatStore'
import { openCrewAccess } from './MacSharedAgents'
import {
  crewPairRequest,
  teamError,
  type TeamTabState,
  type TeamPairRequest,
  type TeamTabAgent,
  type TeamTarget,
} from './teamApi'

const ProfileNudge = lazy(() => import('./ProfileNudge'))

export function ChatShareButton({ state, agent, projectId, sessionId }: {
  sessionId?: string
  state: TeamTabState
  agent: TeamTabAgent
  projectId?: string
}) {
  const phone = useMobileViewport()
  const [open, setOpen] = useState(false)
  const trigger = useRef<HTMLButtonElement>(null)
  const panel = useRef<HTMLDivElement>(null)
  const { target, view } = state
  const me = view?.people?.find(person => person.you)
  const connection = target?.connection
  const scope = JSON.stringify([connection, me?.user_id, agent.id])
  const previous = useRef({scope, shared: agent.in_team})
  const [offer, setOffer] = useState('')
  useEffect(() => {
    const before = previous.current
    previous.current = {scope, shared: agent.in_team}
    if (!agent.mine || !me || me.avatar_url || me.avatar_icon || !agent.in_team || before.scope !== scope || before.shared !== false) return
    let active = true
    void import('./ProfileNudge').then(async ({needsPicture}) => {
      if (await needsPicture(connection, me.user_id) && active) {
        setOffer(scope)
        setOpen(true)
      }
    }).catch(() => {})
    return () => { active = false }
  }, [agent.mine, agent.in_team, scope, me?.avatar_url, me?.avatar_icon, me?.user_id, connection])
  useEffect(() => { if (!open) setOffer('') }, [open])
  useLayoutEffect(() => {
    const anchor = trigger.current
    const box = panel.current
    if (!open || !anchor || !box) return
    const place = () => {
      if (phone) return
      const rect = anchor.getBoundingClientRect()
      const top = rect.bottom + 6
      box.style.left = Math.max(12, Math.min(rect.left - 10, window.innerWidth - box.offsetWidth - 12)) + 'px'
      box.style.top = top + 'px'
      box.style.maxHeight = `min(72dvh, calc(100dvh - ${top + 12}px))`
    }
    const outside = (event: Event) => {
      const node = event.target as Node
      if (!box.contains(node) && !anchor.contains(node)) setOpen(false)
    }
    const escape = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        event.preventDefault()
        event.stopPropagation()
        setOpen(false)
        anchor.focus()
      }
    }
    place()
    box.focus({ preventScroll: true })
    const observer = new ResizeObserver(place)
    observer.observe(anchor)
    window.addEventListener('resize', place)
    document.addEventListener('pointerdown', outside)
    document.addEventListener('focusin', outside)
    document.addEventListener('keydown', escape, true)
    return () => {
      observer.disconnect()
      window.removeEventListener('resize', place)
      document.removeEventListener('pointerdown', outside)
      document.removeEventListener('focusin', outside)
      document.removeEventListener('keydown', escape, true)
    }
  }, [open, phone])
  const shared = Object.keys(agent.chat_access || {}).length > 0 || (agent.in_team && agent.chat_share !== 'agent')
  const live = useChatPresence(shared && agent.mine && agent.kind !== 'terminal' ? target : undefined, agent.id, sessionId)
  if (!target || !agent.mine || agent.kind === 'terminal') return null

  const people = view?.people || []
  const grants = agent.chat_access || {}
  const invited = people.filter(p => !p.you && p.user_id !== agent.owner_id && p.note !== 'invited' && (grants['*'] || grants[p.user_id]))
  const pending = view?.pair_requests?.filter(r => r.agent_id === agent.id && r.status === 'pending').length || 0
  const here = live.filter(p => p.user_id !== agent.owner_id && p.user_id !== me?.user_id)
  const activeIds = new Set(here.map(p => p.user_id))
  const faces = [...here, ...invited.filter(p => !activeIds.has(p.user_id))]
  const limit = 2
  const label = 'Team · ' + (grants['*'] ? 'Chat shared with team' : invited.length ? 'Chat shared with ' + invited.length : 'Private chat') + (here.length ? ' · Here now: ' + here.map(p => p.name).join(', ') : '')
  const close = () => { setOpen(false); trigger.current?.focus() }
  return <>
    <button ref={trigger} type="button" data-testid="chat-share-button" aria-haspopup="dialog" aria-expanded={open}
      aria-label={pending ? label + ', ' + pending + ' pair requests' : label} title={label}
      onClick={() => setOpen(value => !value)} className="inline-flex h-7 border border-border shrink-0 items-center justify-center gap-1 rounded-lg px-2 text-xs text-muted-foreground hover:bg-muted hover:text-foreground max-md:h-8 max-md:rounded-full max-md:px-2.5 max-md:font-semibold max-md:active:scale-95">
      <Users aria-hidden className="h-3.5 w-3.5" />Team
      {faces.length > 0 && <span className="flex items-center -space-x-1.5">
        {faces.slice(0, limit).map(p => <span key={p.user_id} title={activeIds.has(p.user_id) ? p.name + ' is here' : p.name} className="relative inline-flex rounded-full ring-2 ring-background">
          <Avatar {...p} connection={target.connection} className="h-4 w-4 text-[8px]" />
          {activeIds.has(p.user_id) && <span aria-hidden className="absolute -bottom-px -right-px h-1.5 w-1.5 rounded-full bg-emerald-500 ring-1 ring-background" />}
        </span>)}
        {faces.length > limit && <span className="rounded-full bg-muted px-1 py-0.5 text-[10px]">+{faces.length-limit}</span>}
      </span>}
      {pending > 0 && <span className="rounded-full bg-primary px-1.5 text-[10px] text-primary-foreground">{pending}</span>}
    </button>
    {open && createPortal(
      phone ? (
        <div data-mobile-sheet="" className="fixed inset-0 z-[110] flex flex-col justify-end bg-overlay/60 backdrop-blur-[2px]" onClick={close}>
          <div ref={panel} role="dialog" aria-modal="true" tabIndex={-1} aria-label="Team" data-workspace-collapse-ignore="true"
            onClick={event => event.stopPropagation()}
            className="max-h-[82dvh] w-full max-w-none overflow-y-auto overscroll-contain rounded-t-3xl border-t border-border bg-popover text-popover-foreground shadow-2xl outline-none pb-[max(1.25rem,env(safe-area-inset-bottom))]">
            <div aria-hidden="true" className="mx-auto mt-2.5 h-1 w-10 rounded-full bg-border" />
            <div className="flex items-center justify-between border-b border-border px-4 py-2.5">
              <span className="text-base font-bold text-foreground">Team sharing</span>
              <button type="button" className="inline-flex h-10 w-10 items-center justify-center rounded-full text-muted-foreground hover:bg-muted hover:text-foreground active:scale-95" aria-label="Close chat access" onClick={close}><X className="h-5 w-5" /></button>
            </div>
            <div className="p-4">
              {offer === scope && me && agent.in_team ? <Suspense fallback={null}><ProfileNudge key={scope} connection={connection} user={me.user_id} close={close} /></Suspense> : view?.team?.on || view?.shared_in
                ? <>
                  {here.length > 0 && <div data-testid={TID.CHAT_PRESENCE} data-count={here.length} className="mb-2 break-words text-xs text-muted-foreground">Here now · {here.map(p => p.name).join(', ')}</div>}
                  <ChatAccess projectId={projectId} target={target} agent={agent} people={people} requests={view?.pair_requests} close={close} />
                </>
                : <p className="text-sm text-muted-foreground">{view?.team?.change_on_mac ? 'Turn on Team on your Mac to share this chat.' : 'Turn on Team to invite someone.'}
                  {!view?.team?.change_on_mac && projectId && <button type="button" className="ml-2 font-semibold text-primary" onClick={()=>{close();openCrewAccess(projectId,'','team','people')}}>Open Team</button>}</p>}
            </div>
          </div>
        </div>
      ) : (
        <div ref={panel} role="dialog" tabIndex={-1} aria-label="Team" data-workspace-collapse-ignore="true"
          className="fixed z-[110] w-[364px] max-w-[calc(100vw-24px)] overflow-y-auto overscroll-contain rounded-xl border border-border bg-popover p-4 text-popover-foreground shadow-xl outline-none">
          <button type="button" className="absolute right-2 top-2 rounded-md p-2 text-muted-foreground hover:bg-muted" aria-label="Close chat access" onClick={close}><X className="h-4 w-4" /></button>
            {offer === scope && me && agent.in_team ? <Suspense fallback={null}><ProfileNudge key={scope} connection={connection} user={me.user_id} close={close} /></Suspense> : view?.team?.on || view?.shared_in
              ? <>
                {here.length > 0 && <div data-testid={TID.CHAT_PRESENCE} data-count={here.length} className="mb-2 break-words pr-7 text-xs text-muted-foreground">Here now · {here.map(p => p.name).join(', ')}</div>}
                <ChatAccess projectId={projectId} target={target} agent={agent} people={people} requests={view?.pair_requests} close={close} />
              </>
              : <p className="pr-7 text-xs">{view?.team?.change_on_mac ? 'Turn on Team on your Mac to share this chat.' : 'Turn on Team to invite someone.'}
                {!view?.team?.change_on_mac && projectId && <button type="button" className="ml-2 text-primary" onClick={()=>{close();openCrewAccess(projectId,'','team','people')}}>Open Team</button>}</p>}
        </div>
      ), document.body)}
  </>
}

/** Teammate's Ask to pair control (#5108): one click sends the request (owner, 12 Dec: no note); while it waits, a
 * click shows it with Cancel request. */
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
  const phone = useMobileViewport()
  const [open, setOpen] = useState(false)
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
      const res = await crewPairRequest(target, { agent_id: agentId, action: 'request' })
      setLocalReq(res.request ?? { id: 'pending', agent_id: agentId, owner_id: '', requester_id: '', status: 'pending' })
      useChatStore.getState?.()?.addToast?.(`Asked ${ownerName} to pair in this chat.`, 'info')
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
        onClick={() => isPending ? setOpen(v => !v) : void sendRequest()}
        disabled={busy}
        aria-expanded={isPending ? open : undefined}
        aria-haspopup={isPending ? 'dialog' : undefined}
        aria-label={isPending ? `Pairing requested with ${ownerName}` : `Ask ${ownerName} to pair`}
        title={isPending ? `Waiting for ${ownerName} to approve your request` : `Ask to pair in this chat`}
        className={compact
          ? `inline-flex shrink-0 items-center gap-1 rounded-md px-2 py-1 text-xs font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring ${
              isPending
                ? 'bg-amber-500/10 text-amber-700 hover:bg-amber-500/15 dark:text-amber-300'
                : 'bg-primary/10 text-primary hover:bg-primary/15'
            }`
          : `inline-flex shrink-0 items-center gap-1 rounded-md border px-2 py-1 text-xs font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring ${
              isPending
                ? 'border-amber-500/40 bg-amber-500/10 text-amber-700 hover:bg-amber-500/15 dark:text-amber-300'
                : 'border-border bg-background text-foreground hover:bg-muted'
            }`}
      >
        <Users aria-hidden="true" className="h-3 w-3 shrink-0" />
        <span>{isPending ? 'Pairing requested' : isDeclined && !compact ? 'Ask again' : 'Ask to pair'}</span>
      </button>

      {open && isPending && createPortal(
        <div
          ref={panelRef}
          role="dialog"
          data-workspace-collapse-ignore="true"
          aria-label={`Ask ${ownerName} to pair`}
          style={position}
          className="fixed z-50 w-72 max-w-[calc(100vw-1.5rem)] rounded-xl border border-border bg-popover p-3 text-xs text-popover-foreground shadow-xl"
        >
            <>
              <p className="font-semibold text-foreground">Waiting for {ownerName}</p>
              <p className="mt-1 text-[11px] leading-snug text-muted-foreground">
                Your pairing request was sent. Once {ownerName} approves, you can message directly in this chat.
              </p>
              {effectiveReq?.note && <p className="mt-1.5 rounded bg-muted/60 px-2 py-1 text-[11px] text-foreground">“{effectiveReq.note}”</p>}
              <div className="mt-3 flex items-center justify-end gap-2">
                <button type="button" onClick={() => setOpen(false)} className="rounded-md px-2 py-1 text-[11px] text-muted-foreground hover:bg-muted">Close</button>
                <button type="button" disabled={busy} onClick={() => void cancelRequest()} className="rounded-md border border-border bg-background px-2.5 py-1 text-[11px] font-medium text-foreground hover:bg-muted disabled:opacity-50">
                  {busy ? 'Cancelling…' : 'Cancel request'}
                </button>
              </div>
            </>
        </div>,
        document.body,
      )}
    </>
  )
}
