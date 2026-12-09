import { useEffect, useRef, useState } from 'react'
import { Avatar } from '../../components/ui/Avatar'
import { crewChatPresence, crewPairManage, teamFailure, type ChatPresencePerson, type TeamTarget } from './teamApi'
import { TID } from '../../testids'

const ROLE_LABELS: Record<ChatPresencePerson['role'], string> = {
  owner: 'Owner',
  can_message: 'Can message',
  watching: 'Watching',
}

/** Overlapping avatar stack in the chat header showing teammates currently in this live chat (#4863).
 * Hidden when nobody else is here. Listens for instant SSE presence updates and refreshes lightly for local Mac owners. */
export function ChatPresencePills({
  target,
  agentId,
  sessionId,
  isOwner = false,
  chatTogether = false,
}: {
  target?: TeamTarget
  agentId?: string
  sessionId?: string
  isOwner?: boolean
  chatTogether?: boolean
}) {
  const [people, setPeople] = useState<ChatPresencePerson[]>([])
  const [open, setOpen] = useState(false)
  const [switching, setSwitching] = useState(false)
  const boxRef = useRef<HTMLDivElement>(null)

  useEffect(() => {
    setPeople([])
    setOpen(false)
    if (!target || !agentId) return
    let active = true
    let stopped = false
    let timer: number | undefined
    const stopPolling = () => {
      stopped = true
      if (timer !== undefined) {
        window.clearInterval(timer)
        timer = undefined
      }
    }
    const load = () => {
      if (!active || stopped || document.visibilityState === 'hidden') return
      void crewChatPresence(target, agentId)
        .then(res => { if (active) setPeople(res.people || []) })
        .catch((cause) => {
          const status = teamFailure(cause).status
          if (status === 401 || status === 403 || status === 404) {
            stopPolling()
          }
          /* quiet: presence is advisory */
        })
    }
    load()
    const onPresence = (event: Event) => {
      const detail = (event as CustomEvent<{ sessionId?: string; people?: ChatPresencePerson[] }>).detail
      if (!active || !detail) return
      if (sessionId && detail.sessionId === sessionId && Array.isArray(detail.people)) {
        setPeople(detail.people)
      }
    }
    window.addEventListener('agentworks:chat-presence', onPresence)
    if (!stopped) {
      timer = window.setInterval(load, 20_000)
    }
    return () => {
      active = false
      window.removeEventListener('agentworks:chat-presence', onPresence)
      stopPolling()
    }
  }, [target?.project, target?.connection, agentId, sessionId])

  useEffect(() => {
    if (!open) return
    const onDown = (event: MouseEvent) => {
      if (boxRef.current && !boxRef.current.contains(event.target as Node)) setOpen(false)
    }
    const onKey = (event: KeyboardEvent) => { if (event.key === 'Escape') setOpen(false) }
    document.addEventListener('mousedown', onDown)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('mousedown', onDown)
      document.removeEventListener('keydown', onKey)
    }
  }, [open])

  if (!people.length) return null
  const shown = people.slice(0, 3)
  const extra = people.length - shown.length
  const label = people.length === 1 ? `${people[0].name} here` : `${people.length} here`

  const stopChatTogether = async () => {
    if (!target || !agentId || switching) return
    setSwitching(true)
    try {
      await crewPairManage(target, { agent_id: agentId, action: 'stop' })
      setOpen(false)
    } catch {
      // Keep the popover open on failure so the person can retry.
    } finally {
      setSwitching(false)
    }
  }

  return (
    <div ref={boxRef} className="relative ml-auto inline-flex shrink-0 items-center">
      <button
        type="button"
        data-testid={TID.CHAT_PRESENCE}
        data-count={people.length}
        aria-expanded={open}
        aria-haspopup="dialog"
        aria-label={`Here now: ${people.map(p => p.name).join(', ')}`}
        onClick={() => setOpen(v => !v)}
        className="inline-flex items-center gap-1.5 rounded-full border border-border bg-muted/50 py-0.5 pl-1 pr-2 text-[11px] text-muted-foreground transition-colors hover:border-primary/50 hover:text-foreground"
      >
        <span className="inline-flex items-center -space-x-1.5">
          {shown.map(person => (
            <span key={person.user_id} className="rounded-full ring-2 ring-background">
              <Avatar
                name={person.name}
                avatar_url={person.avatar_url}
                avatar_icon={person.avatar_icon}
                avatar_color={person.avatar_color}
                connection={target?.connection}
                className="h-4 w-4 text-[9px] font-semibold"
              />
            </span>
          ))}
          {extra > 0 && (
            <span className="inline-grid h-4 min-w-4 place-items-center rounded-full bg-muted px-1 text-[9px] font-semibold text-foreground ring-2 ring-background">
              +{extra}
            </span>
          )}
        </span>
        <span className="whitespace-nowrap">{label}</span>
      </button>
      {open && (
        <div
          role="dialog"
          aria-label="People in this chat now"
          className="absolute right-0 top-full z-40 mt-1.5 w-60 rounded-xl border border-border bg-popover p-2.5 text-xs text-popover-foreground shadow-lg"
        >
          <div className="mb-1.5 flex items-center justify-between text-[11px] font-medium text-muted-foreground">
            <span>Here now</span>
            <span>{people.length} {people.length === 1 ? 'person' : 'people'}</span>
          </div>
          <div className="space-y-1.5">
            {people.map(person => (
              <div key={person.user_id} className="flex items-center gap-2">
                <span aria-hidden="true" className="h-1.5 w-1.5 shrink-0 rounded-full bg-emerald-500" />
                <Avatar
                  name={person.name}
                  avatar_url={person.avatar_url}
                  avatar_icon={person.avatar_icon}
                  avatar_color={person.avatar_color}
                  connection={target?.connection}
                  className="h-5 w-5 shrink-0 text-[10px] font-semibold"
                />
                <span className="min-w-0 flex-1 truncate font-medium">{person.name}</span>
                <span className="shrink-0 text-[10px] text-muted-foreground">{ROLE_LABELS[person.role] || 'Watching'}</span>
              </div>
            ))}
          </div>
          {isOwner && chatTogether && (
            <div className="mt-2 flex items-center justify-between gap-2 border-t border-border pt-2">
              <span className="text-[11px] text-muted-foreground">Pairing live</span>
              <button
                type="button"
                disabled={switching}
                onClick={() => void stopChatTogether()}
                className="shrink-0 text-[11px] font-medium text-destructive hover:underline disabled:opacity-50"
              >
                {switching ? 'Stopping…' : 'Stop pairing'}
              </button>
            </div>
          )}
        </div>
      )}
    </div>
  )
}
