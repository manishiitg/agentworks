import { useEffect, useState } from 'react'
import { createPortal } from 'react-dom'
import { AlertCircle, ClipboardList, CloudUpload, History, Loader2 } from 'lucide-react'
import { useChatStore } from '../../stores/useChatStore'
import { desktopLabels } from '../../utils/desktopPlatform'
import { ContinueDestinationDialog } from './ContinueDestinationDialog'
import { HeaderIconHint } from './HeaderIconHint'
import { useContinueOnlineStatus } from './useContinueOnlineStatus'

const labels = {
  preparing: 'Preparing…', proposed: 'Review transfer', moving: 'Transferring…',
  failed: 'Transfer stopped', moved: 'View transfer',
}

const transferHints = {
  preparing: 'See what the agent is getting ready to transfer.',
  proposed: 'Review what will be copied before the transfer starts.',
  moving: 'See what has transferred and what is still in progress.',
  failed: 'See what stopped the transfer and how to try again.',
  moved: 'Check the transfer details. This is still the original chat.',
}

// The source is still local after a fork. Only the destination gets an Online badge.
export function RunOnlineChip({ project, chatKey, tabId, sessionId, started }: {
  project: string; chatKey: string; tabId: string; sessionId: string | null; started: boolean
}) {
  const phase = useContinueOnlineStatus(tabId)
  // The directory can lag behind the first turn. Empty chats already have a Runs on chooser.
  const hasTurn = useChatStore(state => !started && !!sessionId &&
    !!state.tabEvents[sessionId]?.some(event => event.type === 'user_message'))
  const [open, setOpen] = useState(false)
  const here = desktopLabels()
  const label = phase ? labels[phase] : 'Run online'
  const busy = phase === 'preparing' || phase === 'moving'
  const Icon = busy ? Loader2 : phase === 'failed' ? AlertCircle
    : phase === 'proposed' ? ClipboardList : phase === 'moved' ? History : CloudUpload
  const tone = phase === 'failed' ? 'border-destructive/50 text-destructive'
    : busy || phase === 'proposed' ? 'border-primary/40 bg-primary/5 text-primary hover:bg-primary/10'
    : 'border-border text-muted-foreground hover:border-primary hover:text-foreground'
  const eligible = started || hasTurn || !!phase

  useEffect(() => {
    if (phase || !eligible) setOpen(false)
  }, [phase, eligible])
  if (!eligible) return null
  const show = () => {
    console.info(`[CONTINUE_ONLINE] event=header_open phase=${phase || 'local'}`)
    if (!phase) { setOpen(true); return }
    const card = document.getElementById('online-plan-' + tabId)
    if (!card) return
    card.querySelector<HTMLButtonElement>('button[aria-expanded="false"]')?.click()
    card.focus({ preventScroll: true })
    card.scrollIntoView({ block: 'nearest' })
  }
  return <>
    <HeaderIconHint label={label} description={phase ? transferHints[phase]
      : `Start a separate chat that can keep working when ${here.yourComputer} is off. Pairing and sharing stay here.`}>
      <button type="button" data-testid="run-online" onClick={show}
        aria-haspopup={phase ? undefined : 'dialog'} aria-expanded={phase ? undefined : open}
        className={`inline-flex size-6 shrink-0 items-center justify-center rounded-full border focus-visible:ring-2 focus-visible:ring-ring max-md:size-8 ${tone}`}>
        <Icon aria-hidden className={`size-3.5 ${busy ? 'animate-spin' : ''}`} />
      </button>
    </HeaderIconHint>
    {open && !phase && createPortal(
      <ContinueDestinationDialog key={JSON.stringify([project, chatKey, tabId])}
        project={project} chatKey={chatKey} tabId={tabId} close={() => setOpen(false)} />, document.body)}
  </>
}
