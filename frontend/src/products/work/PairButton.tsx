import { ChatAccess } from './ChatAccess'
import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Users, X } from 'lucide-react'
import { actOnAgentFork } from '../../components/chat/agentForkApi'
import { useMobileViewport } from '../../hooks/useMobileViewport'
import { useChatStore } from '../../stores/useChatStore'
import { openCrewAccess } from './MacSharedAgents'
import {
  crewPairRequest,
  teamAgentForTab,
  teamError,
  useTeamTab,
  type TeamPairRequest,
  type TeamTabAgent,
  type TeamTabPerson,
  type TeamTarget,
} from './teamApi'

export function OwnerPairButton({
  target,
  projectId,
  agent,
  people,
  teamOn,
  teamOnMac = false,
  sharedIn,
  requests,
  variant = 'header',
  placement = 'bottom',
}: {
  target?: TeamTarget
  projectId?: string
  agent: TeamTabAgent
  people: TeamTabPerson[]
  teamOn: boolean
  /** The project's Team is changed on the owner's Mac, so it can't be turned on here. */
  teamOnMac?: boolean
  sharedIn?: string
  requests?: TeamPairRequest[]
  variant?: 'header' | 'composer'
  placement?: 'bottom' | 'top'
}) {
  const phone = useMobileViewport()
  const [open, setOpen] = useState(false)
  const [copySendingId, setCopySendingId] = useState<string | null>(null)
  const [copyError, setCopyError] = useState('')
  const [position, setPosition] = useState({ left: 0, top: 0 })
  const btnRef = useRef<HTMLButtonElement>(null)
  const panelRef = useRef<HTMLDivElement>(null)

  const teammates = people.filter(p => !p.you && p.note !== 'invited')
  const pending = requests?.filter(r=>r.agent_id===agent.id && r.status==='pending').length || 0
  const count = Object.keys(agent.chat_access || {}).length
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
    if (!open || phone) return
    const place = () => {
      const trigger = btnRef.current?.getBoundingClientRect()
      const panel = panelRef.current?.getBoundingClientRect()
      if (trigger && panel) {
        const preferTop = placement === 'top' || trigger.bottom + 6 + panel.height > window.innerHeight - 12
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
  }, [open, placement, pending, teammates.length, phone, count])

  const runSendCopyTo = async (person: TeamTabPerson) => {
    if (!target || copySendingId) return
    setCopySendingId(person.user_id)
    setCopyError('')
    try {
      await actOnAgentFork(target, 'send', { agent_id: agent.id, recipient_id: person.user_id })
      useChatStore.getState?.()?.addToast?.(`Copy sent to ${person.name} — they can accept it in their project.`, 'success')
      setOpen(false)
    } catch (cause) {
      setCopyError(teamError(cause) || `Could not send copy to ${person.name}. Try again.`)
    } finally {
      setCopySendingId(null)
    }
  }

  if (!target) return null
  const content = <div ref={panelRef} data-testid={phone ? 'mobile-pair-sheet' : undefined} data-workspace-collapse-ignore="true"
    style={phone ? undefined : position} className={'overflow-y-auto border border-border bg-popover p-4 text-popover-foreground shadow-xl '+(phone ? 'max-h-[85dvh] w-full rounded-t-2xl pb-8' : 'fixed z-[101] max-h-[65vh] w-80 max-w-[calc(100vw-24px)] rounded-xl')}>
    <div className="mb-2 flex items-center justify-between gap-3"><strong className="truncate text-sm">{agent.name}</strong><button type="button" aria-label="Close sharing" onClick={()=>setOpen(false)}><X className="h-4 w-4"/></button></div>
    {teamOn || sharedIn ? <>
      <ChatAccess key={agent.id} target={target} agent={agent} people={people} requests={requests} initialOpen={!count && !pending} />
      <details className="mt-3 border-t border-border pt-2 text-xs"><summary className="cursor-pointer">Send a separate copy</summary>
        {teammates.map(p=><div key={p.user_id} className="mt-2 flex justify-between gap-2"><span className="truncate">{p.name}</span><button type="button" className="shrink-0 text-primary" disabled={!!copySendingId} onClick={()=>void runSendCopyTo(p)}>Send copy</button></div>)}
        {copyError && <p role="alert">{copyError}</p>}
      </details>
    </> : <p className="text-xs">{teamOnMac ? 'Turn on Team on your Mac to share this chat.' : 'Turn on Team to invite someone.'}
      {!teamOnMac && projectId && <button type="button" className="ml-2 text-primary" onClick={()=>{setOpen(false);openCrewAccess(projectId,'','team','people')}}>Open Team</button>}</p>}
  </div>
  return <>
    <button type="button" ref={btnRef} data-testid="chat-pair-button" aria-haspopup="dialog" aria-expanded={open} onClick={()=>setOpen(!open)}
      className={'inline-flex shrink-0 items-center gap-1 rounded-full border border-border px-2 text-xs hover:bg-muted '+(variant==='composer'?'h-6 max-md:h-7':'h-7')}>
      <Users aria-hidden className="h-3 w-3"/>{count?'Shared chat':'Share chat'}{pending>0 && <span className="text-primary">{pending}</span>}
    </button>
    {open && createPortal(<div role="dialog" aria-label="Share chat" data-mobile-sheet={phone?'':undefined}
      className={phone?'fixed inset-0 z-[100] flex items-end bg-overlay/60':''}>{content}</div>,document.body)}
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

/** Composer-mounted owner Pair button: uses the shared Team tab cache and opens upward above ChatInput. */
export function ComposerPairButton({
  projectId,
  conversationKey,
  isDefault,
}: {
  projectId: string
  conversationKey?: string
  isDefault: boolean
}) {
  const teamState = useTeamTab(projectId)
  const ownTeamRow = teamAgentForTab(teamState, conversationKey, isDefault, true)
  if (!ownTeamRow || ownTeamRow.kind === 'terminal') return null
  return (
    <OwnerPairButton
      target={teamState.target}
      projectId={projectId}
      agent={ownTeamRow}
      people={teamState.view?.people || []}
      teamOn={Boolean(teamState.view?.team?.on)}
      teamOnMac={Boolean(teamState.view?.team?.change_on_mac)}
      sharedIn={teamState.view?.shared_in}
      requests={teamState.view?.pair_requests}
      variant="composer"
      placement="top"
    />
  )
}
