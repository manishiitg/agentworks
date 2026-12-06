import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { MessageSquare, Send, Users, X } from 'lucide-react'
import { useChatStore } from '../../stores/useChatStore'
import { captureChatIdentity, isChatIdentityCurrent } from '../../utils/chatIdentity'
import { randomUUID } from '../../utils/randomUUID'
import { ForkTeammateAgent } from './ForkTeammateAgent'
import { AskToPairButton } from './PairButton'
import { TeamAgentMailError, teamAgentMail } from './TeamAgentAsk'
import type { TeamPairRequest, TeamTarget } from './teamApi'

export type SidebarActionRow = {
  id: string
  name: string
  person: string
  address?: string
  in_team?: boolean
  terminal?: boolean
  can_pair_write?: boolean
  in_chat?: boolean
  can_fork?: boolean
  pair_request?: TeamPairRequest
}

function QuickAskPopoverButton({
  target,
  row,
  onOpenChat,
}: {
  target: TeamTarget
  row: SidebarActionRow
  onOpenChat: () => void
}) {
  const [open, setOpen] = useState(false)
  const [draft, setDraft] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [offlineLine, setOfflineLine] = useState('')
  const [position, setPosition] = useState({ left: 0, top: 0 })
  const btnRef = useRef<HTMLButtonElement>(null)
  const panelRef = useRef<HTMLDivElement>(null)
  const inputRef = useRef<HTMLTextAreaElement>(null)

  useEffect(() => {
    if (!open) return
    setError('')
    setOfflineLine('')
    const onDown = (event: PointerEvent) => {
      const node = event.target as Node
      if (!btnRef.current?.contains(node) && !panelRef.current?.contains(node)) setOpen(false)
    }
    const onKey = (event: KeyboardEvent) => {
      if (event.key === 'Escape') setOpen(false)
    }
    document.addEventListener('pointerdown', onDown)
    document.addEventListener('keydown', onKey)
    window.setTimeout(() => inputRef.current?.focus(), 0)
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
          left: Math.max(12, Math.min(trigger.left, window.innerWidth - panel.width - 12)),
          top,
        })
      }
    }
    place()
    window.addEventListener('resize', place)
    return () => window.removeEventListener('resize', place)
  }, [open, error, offlineLine])

  const send = async (wait = false) => {
    const text = draft.trim()
    if (!text || !row.address || busy) return
    const identity = captureChatIdentity()
    setBusy(true)
    setError('')
    setOfflineLine('')
    try {
      const res = await teamAgentMail(target, {
        action: 'ask',
        target: row.address,
        message: text,
        submission_id: randomUUID(),
        ...(wait ? { offline: 'wait' } : {}),
      })
      if (!isChatIdentityCurrent(identity)) return
      setDraft('')
      setOpen(false)
      useChatStore.getState?.()?.addToast?.(
        wait
          ? `Sent to ${row.name} — it will answer when back online.`
          : res.delivery === 'delivered'
            ? `Asked ${row.name}.`
            : `Sent to ${row.name}.`,
        'success',
      )
    } catch (cause) {
      if (!isChatIdentityCurrent(identity)) return
      if (cause instanceof TeamAgentMailError && cause.refusal.code === 'offline_choice') {
        setOfflineLine(cause.refusal.line || `${row.name} is offline right now.`)
      } else {
        setError(cause instanceof Error ? cause.message : `Could not reach ${row.name}.`)
      }
    } finally {
      if (isChatIdentityCurrent(identity)) setBusy(false)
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
        aria-label={`Ask ${row.name}`}
        title={`Ask ${row.person}'s ${row.name}`}
        className="inline-flex shrink-0 items-center gap-1 rounded px-1.5 py-0.5 text-[10.5px] font-medium text-muted-foreground transition-colors hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
      >
        <MessageSquare aria-hidden="true" className="h-3 w-3 shrink-0" />
        <span>Ask</span>
      </button>

      {open && createPortal(
        <div
          ref={panelRef}
          role="dialog"
          data-workspace-collapse-ignore="true"
          aria-label={`Ask ${row.name}`}
          style={position}
          className="fixed z-50 w-72 max-w-[calc(100vw-1.5rem)] rounded-xl border border-border bg-popover p-3 text-xs text-popover-foreground shadow-xl"
        >
          <div className="flex items-start justify-between gap-2">
            <div className="min-w-0">
              <p className="truncate text-xs font-semibold text-foreground">Ask {row.name}</p>
              <p className="truncate text-[11px] text-muted-foreground">{row.person}</p>
            </div>
            <button
              type="button"
              aria-label="Close Ask"
              onClick={() => setOpen(false)}
              className="rounded p-0.5 text-muted-foreground hover:bg-muted hover:text-foreground"
            >
              <X className="h-3.5 w-3.5" />
            </button>
          </div>

          <form
            className="mt-2 space-y-2"
            onSubmit={event => {
              event.preventDefault()
              void send(false)
            }}
          >
            <textarea
              ref={inputRef}
              rows={2}
              value={draft}
              onChange={event => setDraft(event.target.value)}
              onKeyDown={event => {
                if (event.key === 'Enter' && !event.shiftKey) {
                  event.preventDefault()
                  void send(false)
                }
              }}
              placeholder={`Ask ${row.name}…`}
              className="w-full resize-none rounded-md border border-border bg-background px-2.5 py-1.5 text-xs text-foreground placeholder:text-muted-foreground focus:border-primary focus:outline-none"
            />
            {error && <p role="alert" className="text-[11px] text-destructive">{error}</p>}
            {offlineLine && (
              <div role="status" className="space-y-1.5 rounded-md border border-border bg-muted/40 p-2 text-[11px] text-muted-foreground">
                <p>{offlineLine}</p>
                <button
                  type="button"
                  disabled={busy}
                  onClick={() => void send(true)}
                  className="rounded-md bg-primary px-2 py-1 text-[11px] font-medium text-primary-foreground hover:bg-primary/90 disabled:opacity-50"
                >
                  {busy ? 'Sending…' : 'Send and wait'}
                </button>
              </div>
            )}
            <div className="flex items-center justify-between gap-2 pt-0.5">
              <button
                type="button"
                onClick={() => {
                  setOpen(false)
                  onOpenChat()
                }}
                className="text-[11px] text-muted-foreground hover:text-foreground hover:underline"
              >
                Open chat
              </button>
              <div className="flex items-center gap-1.5">
                <button
                  type="button"
                  onClick={() => setOpen(false)}
                  className="rounded-md px-2 py-1 text-[11px] text-muted-foreground hover:bg-muted"
                >
                  Cancel
                </button>
                <button
                  type="submit"
                  disabled={busy || !draft.trim()}
                  className="inline-flex items-center gap-1 rounded-md bg-primary px-2.5 py-1 text-[11px] font-semibold text-primary-foreground hover:bg-primary/90 disabled:opacity-50"
                >
                  <Send aria-hidden="true" className="h-3 w-3" />
                  <span>{busy ? 'Sending…' : 'Send'}</span>
                </button>
              </div>
            </div>
          </form>
        </div>,
        document.body,
      )}
    </>
  )
}

/** Compact per-row Ask / Pair / Fork actions shown under teammate agents in the Team sidebar (#5930). */
export function TeamSidebarRowActions({
  target,
  row,
  onAsk,
}: {
  target: TeamTarget
  row: SidebarActionRow
  onAsk: () => void
}) {
  const showAsk = Boolean(row.address)
  const showPair = Boolean(row.in_team && !row.terminal)
  const showFork = Boolean(row.can_fork)
  if (!showAsk && !showPair && !showFork) return null

  return (
    <div
      className="flex flex-wrap items-center gap-0.5 pl-3 pt-0.5"
      aria-label={`Actions for ${row.name}`}
    >
      {showAsk && <QuickAskPopoverButton target={target} row={row} onOpenChat={onAsk} />}
      {showPair && (
        row.can_pair_write ? (
          row.in_chat ? (
            <span
              aria-label={`In chat with ${row.name}`}
              title={`You are already pairing in ${row.name}`}
              className="inline-flex shrink-0 items-center gap-1 rounded px-1.5 py-0.5 text-[10.5px] font-medium text-primary"
            >
              <Users aria-hidden="true" className="h-3 w-3 shrink-0" />
              <span>In chat</span>
            </span>
          ) : (
            <button
              type="button"
              onClick={onAsk}
              aria-label={`Join pair in ${row.name}`}
              title={`Join live Pair session in ${row.name}`}
              className="inline-flex shrink-0 items-center gap-1 rounded px-1.5 py-0.5 text-[10.5px] font-medium text-emerald-700 transition-colors hover:bg-emerald-500/15 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring dark:text-emerald-400"
            >
              <Users aria-hidden="true" className="h-3 w-3 shrink-0" />
              <span>Join pair</span>
            </button>
          )
        ) : (
          <AskToPairButton
            compact
            target={target}
            agentId={row.id}
            ownerName={row.person}
            request={row.pair_request}
          />
        )
      )}
      {showFork && (
        <ForkTeammateAgent
          size="xs"
          target={target}
          agent={row.id}
          name={row.name}
          label="Fork"
        />
      )}
    </div>
  )
}
