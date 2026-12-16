import { useEffect, useRef, useState, type ReactNode } from 'react'
import { FileText } from 'lucide-react'
import { longFileNotices, type LongFileNotice } from '../../api/longFileNotices'

/**
 * Long project files in the chat's notice slot (#8483): when a rules file, MEMORY.md or a skill is past the
 * recommended size, offer one click that asks this chat's agent to tidy it. One notice at a time, like the plugin
 * and organization-app notices; with nothing to show, the next notice (children) shows. The server decides what is
 * over, who sees it (the project owner) and when "Not now" expires (the file grows another 20%).
 */
export function LongFileChatNotice({ workspacePath, busy, onSendPrompt, children }: {
  workspacePath?: string
  /** A turn is running; the files are rechecked when it ends. */
  busy: boolean
  onSendPrompt: (message: string) => void
  children: ReactNode
}) {
  const [rows, setRows] = useState<LongFileNotice[]>([])
  const [asked, setAsked] = useState<string[]>([])
  const [working, setWorking] = useState(false)
  const generation = useRef(0)

  const load = (dismiss?: string) => {
    if (!workspacePath) {
      setRows([])
      return Promise.resolve()
    }
    const seq = ++generation.current
    return longFileNotices(workspacePath, dismiss)
      .then(next => { if (generation.current === seq) setRows(next) })
      .catch(() => { if (generation.current === seq) setRows([]) })
  }

  // Check when the project opens and again after each turn, when the agent may have tidied a file.
  useEffect(() => {
    if (busy) return
    setAsked([])
    void load()
    return () => { ++generation.current }
  }, [workspacePath, busy]) // eslint-disable-line react-hooks/exhaustive-deps

  const visible = rows.filter(row => !asked.includes(row.id))
  const current = visible[0]
  if (!current) return <>{children}</>

  const tidy = () => {
    setAsked(prev => [...prev, current.id])
    onSendPrompt(current.request)
    console.info('[FILE_SIZE]', { event: 'chat_notice_tidy', notice: current.id })
  }
  const notNow = async () => {
    setWorking(true)
    try {
      await load(current.id)
    } finally {
      setWorking(false)
    }
  }

  return <div role="region" aria-label="Long project file" data-testid="long-file-chat-notice"
    className="mx-3 mb-1.5 flex flex-wrap items-center gap-2 rounded-lg border border-border bg-card px-3 py-2 text-xs">
    <FileText className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden />
    <div className="min-w-[min(100%,140px)] flex-1 [overflow-wrap:anywhere]">
      <span className="font-medium text-foreground">{current.title}</span>
      {visible.length > 1 && <span className="text-muted-foreground"> (+{visible.length - 1} more)</span>}
      <p className="text-[11px] text-muted-foreground">{current.detail}</p>
    </div>
    <div className="flex items-center gap-2">
      <button type="button" disabled={working} onClick={tidy}
        className="rounded-md border border-border px-2.5 py-1 font-medium text-foreground hover:bg-muted disabled:opacity-50">
        Tidy up
      </button>
      <button type="button" disabled={working} onClick={() => void notNow()}
        className="rounded-md px-2 py-1 text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50">
        Not now
      </button>
    </div>
  </div>
}
