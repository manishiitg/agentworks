import { useEffect, useRef, useState, type ReactNode } from 'react'
import { FileText } from 'lucide-react'
import { LONG_FILE_NOTICES_CHANGED, longFileNotices, type LongFileNotice } from '../../api/longFileNotices'

/**
 * Long project files in the chat's notice slot (#8483): when a rules file, MEMORY.md or a skill is past the
 * recommended size, offer one click that asks this chat's agent to tidy it. One notice at a time, like the plugin
 * and organization-app notices; with nothing to show, the next notice (children) shows. The server decides what is
 * over, who sees it (the project owner), and the holds every chat follows (#8526): "Not now" until the file grows
 * another 20%, Tidy up while one chat's agent works on it.
 */
export function LongFileChatNotice({ workspacePath, chatId, busy, onSendPrompt, children }: {
  workspacePath?: string
  /** The open chat; switching chats rechecks. */
  chatId?: string
  /** A turn is running; the files are rechecked when it ends. */
  busy: boolean
  onSendPrompt: (message: string) => void
  children: ReactNode
}) {
  const [rows, setRows] = useState<LongFileNotice[]>([])
  const [working, setWorking] = useState(false)
  const generation = useRef(0)

  const load = (hold?: { dismiss?: string; asked?: string }) => {
    if (!workspacePath) {
      setRows([])
      return Promise.resolve()
    }
    const seq = ++generation.current
    return longFileNotices(workspacePath, hold)
      .then(next => { if (generation.current === seq) setRows(next) })
      .catch(() => { if (generation.current === seq) setRows([]) })
  }

  // Check when a chat opens, after each turn (the agent may have tidied a file), and when another chat holds one.
  useEffect(() => {
    if (busy) return
    void load()
    const recheck = (event: Event) => {
      if ((event as CustomEvent<{ workspace?: string }>).detail?.workspace === workspacePath) void load()
    }
    window.addEventListener(LONG_FILE_NOTICES_CHANGED, recheck)
    return () => {
      ++generation.current
      window.removeEventListener(LONG_FILE_NOTICES_CHANGED, recheck)
    }
  }, [workspacePath, chatId, busy]) // eslint-disable-line react-hooks/exhaustive-deps

  const current = rows[0]
  if (!current) return <>{children}</>

  const hold = async (which: { dismiss?: string; asked?: string }) => {
    setWorking(true)
    try {
      await load(which)
      window.dispatchEvent(new CustomEvent(LONG_FILE_NOTICES_CHANGED, { detail: { workspace: workspacePath } }))
    } finally {
      setWorking(false)
    }
  }
  const tidy = () => {
    console.info('[FILE_SIZE]', { event: 'chat_notice_tidy', notice: current.id })
    setRows(prev => prev.filter(row => row.id !== current.id))
    onSendPrompt(current.request)
    void hold({ asked: current.id })
  }

  return <div role="region" aria-label="Long project file" data-testid="long-file-chat-notice"
    className="mx-3 mb-1.5 flex flex-wrap items-center gap-2 rounded-lg border border-border bg-card px-3 py-2 text-xs">
    <FileText className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden />
    <div className="min-w-[min(100%,140px)] flex-1 [overflow-wrap:anywhere]">
      <span className="font-medium text-foreground">{current.title}</span>
      {rows.length > 1 && <span className="text-muted-foreground"> (+{rows.length - 1} more)</span>}
      <p className="text-[11px] text-muted-foreground">{current.detail}</p>
    </div>
    <div className="flex items-center gap-2">
      <button type="button" disabled={working} onClick={tidy}
        className="rounded-md border border-border px-2.5 py-1 font-medium text-foreground hover:bg-muted disabled:opacity-50">
        Tidy up
      </button>
      <button type="button" disabled={working} onClick={() => void hold({ dismiss: current.id })}
        className="rounded-md px-2 py-1 text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50">
        Not now
      </button>
    </div>
  </div>
}
