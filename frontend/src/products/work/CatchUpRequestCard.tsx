import { useEffect, useState } from 'react'
import { Loader2 } from 'lucide-react'
import { useChatStore } from '../../stores/useChatStore'
import { chatRuntimeActivity } from '../../utils/chatRuntimeActivity'

// How long after sending the card may still say Preparing; a catch-up usually takes 20–40 seconds.
const PREPARING_MS = 2 * 60 * 1000

/** A Catch me up request in the chat (approved mockup, #8102): the short label instead of the whole request, and
 * "Preparing…" while the agent is still working on it. The agent's live steps show below it as for any turn. */
export function CatchUpRequestCard({ label, detail, sessionId, sentAt }: { label: string; detail: string; sessionId?: string; sentAt?: string }) {
  const [open, setOpen] = useState(false)
  const running = useChatStore(state => {
    if (!sessionId) return false
    const tab = Object.values(state.chatTabs).find(item => item.sessionId === sessionId)
    const session = state.activeSessionsCache.find(item => item.session_id === sessionId)
    return chatRuntimeActivity(tab || {}, session).state === 'running'
  })
  const sent = sentAt ? Date.parse(sentAt) : NaN
  const [now, setNow] = useState(() => Date.now())
  const fresh = Number.isFinite(sent) && now - sent < PREPARING_MS
  useEffect(() => {
    if (!fresh) return
    const timer = window.setTimeout(() => setNow(Date.now()), Math.max(1000, PREPARING_MS - (Date.now() - sent)))
    return () => window.clearTimeout(timer)
  }, [fresh, sent])
  return <div data-testid="catch-up-request" className="space-y-1.5">
    <div className="ml-auto w-fit max-w-[85%] rounded-xl bg-muted px-3 py-2 text-sm">
      <p className="font-medium">{label}</p>
      {detail && <button type="button" onClick={() => setOpen(!open)} className="text-xs text-muted-foreground hover:text-foreground">{open ? 'Hide what your agent got' : 'See what your agent got'}</button>}
      {open && <pre className="mt-1.5 max-h-80 overflow-auto whitespace-pre-wrap break-words text-xs text-muted-foreground">{detail}</pre>}
    </div>
    {running && fresh && <p role="status" className="flex items-center gap-2 text-xs text-muted-foreground">
      <Loader2 aria-hidden="true" className="h-3.5 w-3.5 animate-spin text-primary" /><span className="font-medium text-foreground">Preparing…</span> usually 20–40 seconds
    </p>}
  </div>
}
