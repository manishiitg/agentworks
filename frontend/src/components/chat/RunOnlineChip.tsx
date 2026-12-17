import { useEffect, useId, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { AlertCircle, ArrowRight, ClipboardList, Cloud, CloudUpload, History, Laptop, Loader2, X } from 'lucide-react'
import { useChatStore } from '../../stores/useChatStore'
import { desktopLabels } from '../../utils/desktopPlatform'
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
export function RunOnlineChip({ tabId, sessionId, started, onContinue }: {
  tabId: string; sessionId: string | null; started: boolean; onContinue: () => void
}) {
  const phase = useContinueOnlineStatus(tabId)
  // The directory can lag behind the first turn. Empty chats already have a Runs on chooser.
  const hasTurn = useChatStore(state => !started && !!sessionId &&
    !!state.tabEvents[sessionId]?.some(event => event.type === 'user_message'))
  const [open, setOpen] = useState(false)
  const dialog = useRef<HTMLDialogElement>(null)
  const chip = useRef<HTMLButtonElement>(null)
  const heading = useId()
  const here = desktopLabels()
  const label = phase ? labels[phase] : 'Run online'
  const busy = phase === 'preparing' || phase === 'moving'
  const Icon = busy ? Loader2 : phase === 'failed' ? AlertCircle
    : phase === 'proposed' ? ClipboardList : phase === 'moved' ? History : CloudUpload
  const eligible = started || hasTurn || !!phase

  useEffect(() => {
    if (phase || !eligible) setOpen(false)
  }, [phase, eligible])
  useEffect(() => {
    const node = dialog.current
    if (!open || !node) return
    node.showModal()
    const position = () => {
      const rect = chip.current?.getBoundingClientRect()
      if (!rect) return
      node.style.left = Math.max(8, Math.min(rect.left, window.innerWidth - node.offsetWidth - 8)) + 'px'
      node.style.top = Math.max(8, Math.min(rect.bottom + 8, window.innerHeight - node.offsetHeight - 8)) + 'px'
    }
    position()
    window.addEventListener('resize', position)
    return () => { window.removeEventListener('resize', position); node.close() }
  }, [open])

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
      <button ref={chip} type="button" data-testid="run-online" onClick={show}
        aria-haspopup={phase ? undefined : 'dialog'} aria-expanded={phase ? undefined : open}
        className={`inline-flex size-6 shrink-0 items-center justify-center rounded-full border focus-visible:ring-2 focus-visible:ring-ring max-md:size-8 ${phase === 'failed' ? 'border-destructive/50 text-destructive' : 'border-primary/40 bg-primary/5 text-primary hover:bg-primary/10'}`}>
        <Icon aria-hidden className={`size-3.5 ${busy ? 'animate-spin' : ''}`} />
      </button>
    </HeaderIconHint>
    {open && !phase && createPortal(
      <dialog ref={dialog} aria-labelledby={heading} onCancel={() => setOpen(false)}
        onClick={event => { if (event.target === event.currentTarget) setOpen(false) }}
        className="fixed m-0 max-h-[calc(100dvh-1rem)] w-[min(26rem,calc(100vw-1rem))] max-w-none overflow-auto rounded-xl border border-border bg-popover p-0 text-popover-foreground shadow-xl backdrop:bg-background/40">
        <div className="p-4 text-sm">
          <div className="flex items-center gap-2 font-semibold">
            <Cloud aria-hidden className="h-4 w-4 text-primary" />Run online
            <button type="button" className="ml-auto rounded p-1 text-muted-foreground hover:bg-muted" aria-label="Close" onClick={() => setOpen(false)}><X size={16} /></button>
          </div>
          <div aria-hidden className="my-3 flex items-center justify-center gap-4 rounded-lg bg-primary/5 py-4 text-muted-foreground">
            <Laptop size={24} /><ArrowRight size={17} /><Cloud size={24} className="text-primary" />
          </div>
          <h2 id={heading} className="font-semibold">Keep working when {here.yourComputer} is off</h2>
          <p className="mt-1.5 leading-relaxed text-muted-foreground">Start a separate chat online. This chat, its pairing and sharing stay on {here.yourComputer}. The online project’s access rules apply to the new chat.</p>
          <div className="mt-4 flex items-center justify-between gap-2 border-t border-border pt-3">
            <button type="button" className="rounded-md px-2 py-1.5 text-muted-foreground hover:bg-muted" onClick={() => setOpen(false)}>Not now</button>
            <button type="button" className="inline-flex items-center gap-1.5 rounded-lg bg-primary px-3 py-2 font-medium text-primary-foreground hover:bg-primary/90"
              onClick={() => { setOpen(false); onContinue() }}><Cloud aria-hidden size={15} />Run online</button>
          </div>
        </div>
      </dialog>, document.body)}
  </>
}
