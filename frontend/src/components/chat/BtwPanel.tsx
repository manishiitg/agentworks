import React, { useEffect, useRef, useState } from 'react'
import { Loader2, X } from 'lucide-react'
import { MarkdownRenderer } from '../ui/MarkdownRenderer'
import { useChatStore } from '../../stores/useChatStore'
import { askBtw, btwChatNote, btwView, dismissBtw, keepBtwAsTab, openBtwCompose, openBtwItem, syncBtw, useBtwStore, useBtwView, type BtwItem } from '../../utils/btwSideQuestion'

const POLL_MS = 1500
const isMac = () => typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform)

// The /btw side-question panel above the message box (approved mockup, 27 Nov). It follows the hidden copy that
// answers the question; the chat underneath keeps working and never sees it.
export const BtwPanel: React.FC<{ tabId: string; onAddToChat: (text: string) => Promise<boolean> }> = ({ tabId, onAddToChat }) => {
  const view = useBtwView(tabId)
  const sourceKey = useChatStore(state => state.chatTabs[tabId]?.metadata?.agentProfileConversationKey)
  const answering = useBtwStore(state => (state.byTab[tabId]?.items ?? []).some(item => item.status === 'answering'))
  const composeInputRef = useRef<HTMLInputElement | null>(null)

  // After a reload the side questions come back from the server; one still being answered opens again.
  useEffect(() => {
    if (!sourceKey) return
    let cancelled = false
    void syncBtw(tabId).then(() => {
      const tab = useBtwStore.getState().byTab[tabId]
      const open = tab?.items.find(item => item.status === 'answering')
      if (!cancelled && open && !tab?.open) openBtwItem(tabId, open.id)
    }).catch(() => undefined)
    return () => { cancelled = true }
  }, [tabId, sourceKey])

  // The server decides when an answer is ready; poll it while a question is open.
  useEffect(() => {
    if (!answering) return
    let stopped = false
    let timer: ReturnType<typeof setTimeout> | undefined
    const tick = async () => {
      let again = true
      try {
        again = await syncBtw(tabId)
      } catch {
        // A missed read retries on the next tick.
      }
      if (!stopped && again) timer = setTimeout(() => void tick(), POLL_MS)
    }
    timer = setTimeout(() => void tick(), POLL_MS)
    return () => { stopped = true; if (timer) clearTimeout(timer) }
  }, [tabId, answering])

  // Cmd+; / Ctrl+; opens or toggles the quick side-question input without disturbing any main composer draft.
  useEffect(() => {
    const onShortcut = (event: KeyboardEvent) => {
      if (event.defaultPrevented || event.isComposing || event.altKey || event.shiftKey) return
      if (!(event.metaKey || event.ctrlKey) || event.key !== ';') return
      if ((event.target as HTMLElement | null)?.closest?.('[role="dialog"], [role="alertdialog"]')) return
      const active = useChatStore.getState().activeTabId
      if (active && active !== tabId) return
      event.preventDefault()
      event.stopPropagation()
      const current = btwView(useBtwStore.getState().byTab[tabId])
      if (current?.kind === 'compose') {
        const input = composeInputRef.current
        if (input && document.activeElement !== input) {
          input.focus()
          return
        }
        openBtwItem(tabId, null)
        return
      }
      openBtwCompose(tabId)
    }
    window.addEventListener('keydown', onShortcut, true)
    return () => window.removeEventListener('keydown', onShortcut, true)
  }, [tabId])

  useEffect(() => {
    if (!view) return
    // Esc closes this panel first, before the message box sees it: the message box's Esc stops the main chat's turn,
    // so one Esc used to stop the chat and leave the panel open. A second Esc reaches the message box as before.
    // Esc inside a dialog stays with the dialog.
    const onKey = (event: KeyboardEvent) => {
      if (event.key !== 'Escape' || event.defaultPrevented) return
      if ((event.target as HTMLElement | null)?.closest?.('[role="dialog"], [role="alertdialog"]')) return
      event.preventDefault()
      event.stopPropagation()
      if (view.kind === 'item') dismissBtw(tabId, view.item.id)
      else openBtwItem(tabId, null)
    }
    window.addEventListener('keydown', onKey, true)
    return () => window.removeEventListener('keydown', onKey, true)
  }, [tabId, view])

  if (!view) return null
  if (view.kind === 'compose') {
    return <BtwCompose tabId={tabId} items={view.items} inputRef={composeInputRef} />
  }
  if (view.kind === 'history') {
    return (
      <div data-testid="btw-history" className="mb-2 max-h-[45vh] overflow-y-auto rounded-xl border border-blue-200 bg-blue-50/60 text-sm dark:border-blue-900 dark:bg-blue-950/30">
        <div className="flex items-center gap-2 px-3 pb-1 pt-2 text-xs text-blue-700 dark:text-blue-300">
          <span className="font-semibold">Side questions in this chat</span>
          <button type="button" aria-label="Close" className="ml-auto rounded p-0.5 text-muted-foreground hover:bg-muted" onClick={() => openBtwItem(tabId, null)}><X className="h-3.5 w-3.5" /></button>
        </div>
        {view.items.map(item => {
          const isTeammate = Boolean((item.askedByName || item.askedBy || '').trim())
          const requester = (item.askedByName || '').trim() || 'a teammate'
          return (
            <button key={item.id} type="button" onClick={() => openBtwItem(tabId, item.id)} className="flex w-full items-center gap-2 border-t border-blue-100 px-3 py-1.5 text-left text-[13px] hover:bg-blue-100/60 dark:border-blue-900 dark:hover:bg-blue-900/30">
              {isTeammate && <span className="shrink-0 rounded bg-blue-100 px-1.5 py-0.5 text-[11px] font-medium text-blue-700 dark:bg-blue-900/60 dark:text-blue-300">Side thread · {requester}</span>}
              <span className="min-w-0 flex-1 truncate">{item.question}</span>
              <span className="shrink-0 text-[11px] text-muted-foreground">{timeLabel(item.at)}</span>
            </button>
          )
        })}
      </div>
    )
  }
  return <BtwAnswer tabId={tabId} item={view.item} onAddToChat={onAddToChat} />
}

const BtwCompose: React.FC<{
  tabId: string
  items: BtwItem[]
  inputRef: React.MutableRefObject<HTMLInputElement | null>
}> = ({ tabId, items, inputRef }) => {
  const [draft, setDraft] = useState('')
  const shortcut = isMac() ? '⌘;' : 'Ctrl+;'

  useEffect(() => {
    inputRef.current?.focus()
  }, [inputRef])

  const submit = (event: React.FormEvent) => {
    event.preventDefault()
    const text = draft.trim()
    if (!text) return
    setDraft('')
    void askBtw(tabId, text)
  }

  return (
    <div data-testid="btw-compose" className="mb-2 flex max-h-[45vh] flex-col rounded-xl border border-blue-200 bg-blue-50/60 shadow-sm dark:border-blue-900 dark:bg-blue-950/30">
      <div className="flex shrink-0 items-center gap-2 px-3 pb-1 pt-2 text-xs text-blue-700 dark:text-blue-300">
        <span className="font-semibold">By the way</span>
        <span className="text-muted-foreground">· side question · doesn&apos;t interrupt the chat</span>
        <button type="button" aria-label="Close side question" title="Close (Esc)" className="ml-auto rounded p-0.5 text-muted-foreground hover:bg-muted" onClick={() => openBtwItem(tabId, null)}><X className="h-3.5 w-3.5" /></button>
      </div>
      <form onSubmit={submit} className="flex shrink-0 items-center gap-1.5 px-3 pb-2 pt-1">
        <input
          ref={inputRef}
          data-testid="btw-input"
          type="text"
          value={draft}
          onChange={event => setDraft(event.target.value)}
          placeholder="Ask a quick side question…"
          aria-label="Ask a side question"
          className="min-w-0 flex-1 rounded-md border border-border bg-background px-2.5 py-1 text-[13px] text-foreground placeholder:text-muted-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        />
        <button
          type="submit"
          data-testid="btw-submit"
          disabled={!draft.trim()}
          className="shrink-0 rounded-md border border-blue-200 bg-background px-2.5 py-1 text-xs font-medium text-blue-700 hover:bg-muted disabled:opacity-50 dark:border-blue-900 dark:text-blue-300"
        >
          Ask
        </button>
      </form>
      <div className="flex shrink-0 items-center px-3 pb-2 text-[11px] text-muted-foreground">
        <span>Enter to ask · Esc to close</span>
        <span className="ml-auto font-mono">{shortcut}</span>
      </div>
      {items.length > 0 && (
        <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain border-t border-blue-100 dark:border-blue-900">
          {items.map(item => {
            const isTeammate = Boolean((item.askedByName || item.askedBy || '').trim())
            const requester = (item.askedByName || '').trim() || 'a teammate'
            return (
              <button key={item.id} type="button" onClick={() => openBtwItem(tabId, item.id)} className="flex w-full items-center gap-2 border-b border-blue-100 px-3 py-1.5 text-left text-[13px] last:border-b-0 hover:bg-blue-100/60 dark:border-blue-900 dark:hover:bg-blue-900/30">
                {isTeammate && <span className="shrink-0 rounded bg-blue-100 px-1.5 py-0.5 text-[11px] font-medium text-blue-700 dark:bg-blue-900/60 dark:text-blue-300">Side thread · {requester}</span>}
                <span className="min-w-0 flex-1 truncate">{item.question}</span>
                <span className="shrink-0 text-[11px] text-muted-foreground">{timeLabel(item.at)}</span>
              </button>
            )
          })}
        </div>
      )}
    </div>
  )
}

const BtwAnswer: React.FC<{ tabId: string; item: BtwItem; onAddToChat: (text: string) => Promise<boolean> }> = ({ tabId, item, onAddToChat }) => {
  const [keeping, setKeeping] = useState(false)
  const done = item.status === 'done'
  const isTeammate = Boolean((item.askedByName || item.askedBy || '').trim())
  const requesterName = (item.askedByName || '').trim()
  const requesterLabel = requesterName || 'a teammate'
  return (
    <div data-testid="btw-panel" data-status={item.status} className="mb-2 flex max-h-[45vh] flex-col rounded-xl border border-blue-200 bg-blue-50/60 shadow-sm dark:border-blue-900 dark:bg-blue-950/30">
      <div className="flex shrink-0 items-center gap-2 px-3 pb-1 pt-2 text-xs text-blue-700 dark:text-blue-300">
        <span className="font-semibold">{isTeammate ? `Side thread · ${requesterLabel}` : 'By the way'}</span>
        <span className="text-muted-foreground">· side question · doesn&apos;t interrupt the chat</span>
        <button type="button" aria-label="Dismiss side question" title="Dismiss (Esc)" className="ml-auto rounded p-0.5 text-muted-foreground hover:bg-muted" onClick={() => dismissBtw(tabId, item.id)}><X className="h-3.5 w-3.5" /></button>
      </div>
      {isTeammate && (
        <div data-testid="btw-teammate-privacy-note" className="shrink-0 px-3 pb-1 text-[11px] text-muted-foreground">
          Only this exchange is visible here, not {requesterName ? `${requesterName}'s` : 'their'} private chat.
        </div>
      )}
      <div className="shrink-0 px-3 text-[12.5px] text-muted-foreground">{item.question}</div>
      <div data-testid="btw-answer" className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-3 pb-2 pt-1.5 text-[13.5px]">
        {item.status === 'failed'
          ? <span className="text-red-600 dark:text-red-400">{item.error || 'The side question did not get an answer.'}</span>
          : item.answer
            ? <MarkdownRenderer content={item.answer} />
            : <span className="inline-flex items-center gap-1.5 text-muted-foreground"><Loader2 className="h-3 w-3 animate-spin" />{item.status === 'starting' ? 'Copying this chat…' : 'Answering from this chat’s context…'}</span>}
      </div>
      {(done || item.status === 'failed') && (
        <div className="flex shrink-0 flex-wrap items-center gap-1.5 border-t border-blue-100 px-3 pb-2.5 pt-2 dark:border-blue-900">
          <button type="button" className="rounded-md border border-border bg-background px-2.5 py-0.5 text-xs hover:bg-muted" onClick={() => dismissBtw(tabId, item.id)}>Dismiss</button>
          {done && item.conversationKey && <button type="button" disabled={keeping} aria-busy={keeping} className="rounded-md border border-blue-200 bg-background px-2.5 py-0.5 text-xs text-blue-700 hover:bg-muted disabled:opacity-60 dark:border-blue-900 dark:text-blue-300"
            onClick={async () => { setKeeping(true); try { await keepBtwAsTab(tabId, item.id) } finally { setKeeping(false) } }}>{keeping ? 'Opening…' : 'Open as tab'}</button>}
          {done && <button type="button" className="rounded-md border border-border bg-background px-2.5 py-0.5 text-xs hover:bg-muted" onClick={async () => { if (await onAddToChat(btwChatNote(item))) dismissBtw(tabId, item.id) }}>Add to chat</button>}
          <button type="button" className="rounded-md border border-border bg-background px-2.5 py-0.5 text-xs hover:bg-muted" onClick={() => openBtwCompose(tabId)}>Ask another</button>
          <span className="ml-auto text-[11px] text-muted-foreground">Esc to dismiss</span>
        </div>
      )}
    </div>
  )
}

function timeLabel(at: number): string {
  const seconds = Math.round((Date.now() - at) / 1000)
  if (seconds < 60) return 'just now'
  return new Date(at).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
}
