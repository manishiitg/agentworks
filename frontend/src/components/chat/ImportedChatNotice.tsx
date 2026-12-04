import { useEffect, useState } from 'react'
import { X } from 'lucide-react'

const storageKey = (conversationKey: string) => `agentworks_import_notice_hidden:${conversationKey}`

const isHidden = (conversationKey: string) => {
  try { return localStorage.getItem(storageKey(conversationKey)) === '1' } catch { return false }
}

const hide = (conversationKey: string) => {
  try { localStorage.setItem(storageKey(conversationKey), '1') } catch { /* hidden for this page only */ }
}

/** A tab made by "import recent messages" says older context stays in the original chat. */
export function isRecentImportChat(conversationKey?: string): conversationKey is string {
  return !!conversationKey && conversationKey.includes(':chat:import-') && conversationKey.endsWith('-recent')
}

/**
 * The import notice matters only before the chat moves on (#5590): it hides for good on this device once the person
 * sends a message in the tab (`sent`) or closes it with ✕.
 */
export function ImportedChatNotice({ conversationKey, sent }: { conversationKey: string; sent: boolean }) {
  const [hidden, setHidden] = useState(() => isHidden(conversationKey))

  useEffect(() => { setHidden(isHidden(conversationKey)) }, [conversationKey])

  useEffect(() => {
    if (!sent || hidden) return
    hide(conversationKey)
    setHidden(true)
  }, [sent, hidden, conversationKey])

  if (hidden) return null
  return (
    <div className="flex items-center gap-2 px-4 py-2 text-xs text-muted-foreground" data-testid="imported-chat-notice">
      <p className="min-w-0 flex-1">Recent messages imported into a new chat. Older context remains in the original chat.</p>
      <button
        type="button"
        aria-label="Hide this notice"
        className="shrink-0 rounded p-0.5 hover:bg-muted hover:text-foreground"
        onClick={() => { hide(conversationKey); setHidden(true) }}
      >
        <X className="h-3.5 w-3.5" />
      </button>
    </div>
  )
}
