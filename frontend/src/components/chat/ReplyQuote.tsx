import { useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Quote } from 'lucide-react'
import { useChatStore } from '../../stores/useChatStore'
import { CHAT_FOCUS_COMPOSER_EVENT } from '../../utils/workspacePaneChat'

const MAX_QUOTE = 2000
/** Asks the tab's mounted composer to add a quote to what is typed now. */
export const CHAT_INSERT_QUOTE_EVENT = 'chat-insert-quote'
export type InsertQuoteDetail = { tabId: string; text: string; handled?: boolean; /** Add as typed text, not a quote. */ plain?: boolean }

/** The selected reply text as a Markdown quote block. */
export function quoteBlock(text: string): string {
  let body = text.replace(/\r\n/g, '\n').replace(/\n{3,}/g, '\n\n').trim()
  if (body.length > MAX_QUOTE) body = `${body.slice(0, MAX_QUOTE - 1).trimEnd()}…`
  return body.split('\n').map(line => line.trim() ? `> ${line}` : '>').join('\n')
}

/** Adds a quote below any draft, leaving the caret on a new line after it. */
export function withQuote(draft: string, text: string): string {
  const existing = draft.trimEnd()
  return `${existing ? `${existing}\n\n` : ''}${quoteBlock(text)}\n\n`
}

/** What the composer holds after an insert: a quote, or plain text to finish typing. */
export function withInsert(draft: string, detail: Pick<InsertQuoteDetail, 'text' | 'plain'>): string {
  if (!detail.plain) return withQuote(draft, detail.text)
  const existing = draft.trimEnd()
  return `${existing ? `${existing}\n\n` : ''}${detail.text}`
}

/** Inserts text as a Markdown quote into the tab's composer (live if mounted, else saved draft). */
export function quoteIntoComposer(tabId: string, text: string): void {
  if (!tabId || !text.trim()) return
  const detail: InsertQuoteDetail = { tabId, text }
  window.dispatchEvent(new CustomEvent<InsertQuoteDetail>(CHAT_INSERT_QUOTE_EVENT, { detail }))
  if (!detail.handled) {
    const store = useChatStore.getState()
    store.setTabConfig(tabId, { inputText: withQuote(store.getTabConfig(tabId)?.inputText || '', text) })
    window.setTimeout(() => window.dispatchEvent(new CustomEvent(CHAT_FOCUS_COMPOSER_EVENT)), 30)
  }
}

/** Selecting text in one of this chat's replies shows a Quote button; it puts
 *  the text in the message box as a quote. Front-end only: the agent gets the
 *  quote as part of the message. Mounted beside the chat's transcript. */
export function ReplyQuote({ tabId, disabled }: { tabId: string; disabled?: boolean }) {
  const marker = useRef<HTMLSpanElement>(null)
  const [shown, setShown] = useState<{ text: string; top: number; left: number } | null>(null)

  useEffect(() => {
    if (disabled) { setShown(null); return }
    let frame = 0
    const read = () => {
      cancelAnimationFrame(frame)
      frame = requestAnimationFrame(() => {
        const selection = window.getSelection()
        const scope = marker.current?.parentElement
        if (!selection || selection.isCollapsed || selection.rangeCount === 0 || !scope) { setShown(null); return }
        const reply = (node: Node | null) => (node instanceof Element ? node : node?.parentElement)?.closest('[data-theme-message-role="assistant"]')
        const start = reply(selection.anchorNode), end = reply(selection.focusNode)
        const text = selection.toString()
        if (!start || start !== end || !scope.contains(start) || !text.trim()) { setShown(null); return }
        const rect = selection.getRangeAt(0).getBoundingClientRect()
        if (!rect.width && !rect.height) { setShown(null); return }
        setShown({ text, top: Math.max(8, rect.top - 34), left: Math.min(window.innerWidth - 90, Math.max(8, rect.left + rect.width / 2 - 36)) })
      })
    }
    const hide = () => setShown(null)
    document.addEventListener('selectionchange', read)
    window.addEventListener('resize', hide)
    document.addEventListener('scroll', hide, true)
    return () => {
      cancelAnimationFrame(frame)
      document.removeEventListener('selectionchange', read)
      window.removeEventListener('resize', hide)
      document.removeEventListener('scroll', hide, true)
    }
  }, [disabled])

  const quote = () => {
    if (!shown) return
    quoteIntoComposer(tabId, shown.text)
    window.getSelection()?.removeAllRanges()
    setShown(null)
  }

  return <>
    <span ref={marker} hidden />
    {shown && createPortal(<button type="button" aria-label="Quote in message"
      className="fixed z-50 inline-flex items-center gap-1 rounded-md border border-border bg-popover px-2 py-1 text-xs text-popover-foreground shadow-md hover:bg-muted"
      style={{ top: shown.top, left: shown.left }}
      onMouseDown={event => event.preventDefault()} onClick={quote}>
      <Quote className="h-3 w-3" aria-hidden="true" />Quote
    </button>, document.body)}
  </>
}
