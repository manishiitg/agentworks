import { ChatAccess } from './ChatAccess'
import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Users, UserPlus, X } from 'lucide-react'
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

export function ChatShareButton({ state, agent, projectId }: {
  state: TeamTabState
  agent: TeamTabAgent
  projectId?: string
}) {
  const phone = useMobileViewport()
  const [open, setOpen] = useState(false)
  const dialog = useRef<HTMLDialogElement>(null)
  const { target, view } = state
  useEffect(() => {
    if (open) dialog.current?.showModal()
  }, [open])
  if (!target || !agent.mine || agent.kind === 'terminal') return null

  const people = view?.people || []
  const grants = agent.chat_access || {}
  const invited = people.filter(p => !p.you && p.user_id !== agent.owner_id && p.note !== 'invited' && (grants['*'] || grants[p.user_id]))
  const pending = view?.pair_requests?.filter(r => r.agent_id === agent.id && r.status === 'pending').length || 0
  const limit = 2
  const label = invited.length ? 'Manage chat access' : 'Share this chat'
  const close = () => setOpen(false)
  return <>
    <button type="button" data-testid="chat-share-button" aria-haspopup="dialog" aria-expanded={open}
      aria-label={pending ? label + ', ' + pending + ' participation requests' : label} title={label}
      onClick={() => setOpen(true)} className="inline-flex h-8 min-w-8 shrink-0 items-center justify-center gap-1 rounded-lg px-1 text-xs text-muted-foreground hover:bg-muted hover:text-foreground max-md:h-10 max-md:min-w-10">
      {invited.length > 0 ? <span className="flex items-center -space-x-1.5">
        {invited.slice(0, limit).map(p => <span key={p.user_id} title={p.name} className="rounded-full ring-2 ring-background">
          <Avatar {...p} connection={target.connection} className="h-[22px] w-[22px] text-[10px]" />
        </span>)}
        {invited.length > limit && <span className="rounded-full bg-muted px-1 py-0.5 text-[10px]">+{invited.length-limit}</span>}
      </span> : <UserPlus aria-hidden className="h-4 w-4" />}
      {pending > 0 && <span className="rounded-full bg-primary px-1.5 text-[10px] text-primary-foreground">{pending}</span>}
    </button>
    {open && createPortal(
      <dialog ref={dialog} aria-label="Share chat" data-mobile-sheet={phone ? '' : undefined}
        data-workspace-collapse-ignore="true" onClose={close} onClick={e => { if (e.target === e.currentTarget) close() }}
        className={'fixed max-h-[85dvh] overflow-y-auto border border-border bg-popover text-popover-foreground shadow-xl backdrop:bg-overlay/60 '+
          (phone ? 'inset-x-0 bottom-0 top-auto m-0 w-full max-w-full rounded-t-2xl' : 'inset-0 m-auto w-[26rem] max-w-[calc(100vw-24px)] rounded-xl')}>
        <div className="p-5" data-testid={phone ? 'mobile-share-sheet' : undefined}>
          <div className="mb-3 flex items-center justify-between gap-3">
            <strong className="truncate text-sm">Share “{agent.name}”</strong>
            <button type="button" aria-label="Close sharing" onClick={close}><X className="h-4 w-4"/></button>
          </div>
          {view?.team?.on || view?.shared_in
            ? <ChatAccess target={target} agent={agent} people={people} requests={view?.pair_requests} close={close} />
            : <p className="text-xs">{view?.team?.change_on_mac ? 'Turn on Team on your Mac to share this chat.' : 'Turn on Team to invite someone.'}
              {!view?.team?.change_on_mac && projectId && <button type="button" className="ml-2 text-primary" onClick={()=>{close();openCrewAccess(projectId,'','team','people')}}>Open Team</button>}</p>}
        </div>
      </dialog>, document.body)}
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
      useChatStore.getState?.()?.addToast?.(`Asked ${ownerName} to participate in this chat.`, 'info')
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
        aria-label={isPending ? `Participation requested with ${ownerName}` : `Ask ${ownerName} to pair`}
        title={isPending ? `Waiting for ${ownerName} to approve your request` : `Request to participate in this chat`}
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
        <span>{isPending ? 'Participation requested' : isDeclined && !compact ? 'Ask again' : 'Request to participate'}</span>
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
                Your participation request was sent. Once {ownerName} approves, you can message directly in this chat.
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
