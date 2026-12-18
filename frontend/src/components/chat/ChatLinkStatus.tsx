import { useEffect, useState } from 'react'
import { useChatStore } from '../../stores/useChatStore'
import { reportClientEvent } from '../../services/clientEvents'
import { useYourComputerSummary } from '../../products/work/YourComputerPanel'
import { useMobileViewport } from '../../hooks/useMobileViewport'

// Phone-friendly connection and delivery line above the message box
// (PLAT-856-509). Everything shown comes from the server's stream: the
// browser keeps no queue and decides nothing about delivery.
const STATE_TEXT = { sent: 'Sent', received: 'Received by your Mac', working: '', failed: 'Not delivered' } as const
const RECEIVED_SETTLE_MS = 15_000

export function ChatLinkStatus({ sessionId, tabId, macProjectId }: { sessionId?: string; tabId?: string; macProjectId?: string }) {
  const link = useChatStore(state => sessionId ? state.sseLink[sessionId] : undefined)
  const message = useChatStore(state => sessionId ? state.messageStates[sessionId] : undefined)
  const pendingId = useChatStore(state => tabId ? state.chatTabs[tabId]?.config?.pendingSubmission?.id : undefined)
  const streaming = useChatStore(state => tabId ? state.chatTabs[tabId]?.isStreaming === true : false)
  const completed = useChatStore(state => tabId ? state.chatTabs[tabId]?.isCompleted === true : false)
  const isMobile = useMobileViewport()
  // A Crew on the owner's Mac says so only when it needs attention: the server reports the Mac is off.
  // Skip when actively streaming (Mac is live) or on mobile where MobileCompanion's header already shows Mac status (#7452).
  const macOff = useYourComputerSummary(Boolean(macProjectId), macProjectId) === 'mac_off'
  const showMacOffBanner = macOff && !streaming && !isMobile
  const [receivedAgedOut, setReceivedAgedOut] = useState(false)
  useEffect(() => { if (showMacOffBanner && sessionId) reportClientEvent('mac_off_notice', { conversation: sessionId, detail: 'shown' }) }, [showMacOffBanner, sessionId])
  // The server's log hears what this device saw: a send stuck at "sent" for a minute, or the Mac-off notice.
  useEffect(() => {
    if (!sessionId || !message?.submission_id) return
    if (message.state === 'failed' && /mac is off/i.test(message.reason || '')) { reportClientEvent('mac_off_notice', { conversation: sessionId, submission: message.submission_id }); return }
    if (message.state !== 'sent') return
    const timer = window.setTimeout(() => reportClientEvent('send_stuck', { conversation: sessionId, submission: message.submission_id, detail: 'sent_60s' }), 60_000)
    return () => window.clearTimeout(timer)
  }, [sessionId, message?.submission_id, message?.state, message?.reason])
  // Re-render once the 15s receipt settle window elapses so "Received by your Mac" never lingers on an idle chat (#8958).
  useEffect(() => {
    if (message?.state !== 'received' || streaming || completed || macOff) {
      setReceivedAgedOut(false)
      return
    }
    const at = Date.parse(message.at || '')
    const remaining = Number.isFinite(at) ? RECEIVED_SETTLE_MS - (Date.now() - at) : 0
    if (remaining <= 0) {
      setReceivedAgedOut(true)
      return
    }
    setReceivedAgedOut(false)
    const timer = window.setTimeout(() => setReceivedAgedOut(true), remaining)
    return () => window.clearTimeout(timer)
  }, [message?.state, message?.at, message?.submission_id, streaming, completed, macOff])
  if (!sessionId) return null
  // A send still waiting for the server's receipt shows as sending only while
  // the stream is down, so normal sends do not flash a status.
  const sending = Boolean(pendingId) && link === 'reconnecting' && message?.submission_id !== pendingId
  // "Received by your Mac" clears once the reply finishes, the Mac disconnects, or the 15s grace window ends (#8958).
  const receivedExpired = message?.state === 'received' && !streaming && (
    completed || macOff || receivedAgedOut || Date.now() - Date.parse(message.at || '') > RECEIVED_SETTLE_MS
  )
  const delivery = sending ? 'Sending…' : message && !receivedExpired ? STATE_TEXT[message.state] : ''
  return <>
    {/* One small line at the composer's top edge (owner, 3 Nov); what a send does while it is off is still his call. */}
    {showMacOffBanner && <p role="status" aria-live="polite" className="flex shrink-0 items-center gap-1.5 px-4 pt-1 text-[11px] text-muted-foreground"><span aria-hidden="true" className="h-1.5 w-1.5 rounded-full bg-muted-foreground" />Your Mac is off</p>}
    {link === 'reconnecting' && <div role="status" aria-live="polite" className="h-6 shrink-0 bg-amber-500/15 px-4 text-[11px] leading-6 text-amber-800 dark:text-amber-200">Reconnecting… your work keeps running.</div>}
    {delivery && <p role="status" aria-live="polite" className="px-4 pt-1 text-right text-[11px] text-muted-foreground">{delivery}{message?.state === 'failed' && message.reason ? `: ${message.reason}` : ''}</p>}
  </>
}
