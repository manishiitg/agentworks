import { useCallback, useEffect, useRef, useState } from 'react'
import { ChevronDown, ChevronRight, GitCommitHorizontal, X } from 'lucide-react'
import api from '../../services/api'
import { workspaceGitApi } from '../../services/workspaceGit'
import { useChatStore } from '../../stores/useChatStore'
import { reviewEndpoint, useReviewRevision, type ReviewResult } from '../workspace/chatFileReviewData'
import { ChatFileReview } from '../workspace/ChatFileReview'
import { chatChangesOpenEvent, uncommittedChatFiles, type ChatChangesScope } from '../../utils/chatChanges'
import { sendWorkspacePaneMessageToChat } from '../../utils/workspacePaneChat'

const plural = (n: number, word: string) => `${n} ${word}${n === 1 ? '' : 's'}`

type Summary = { files: number; added: number; removed: number; replies: number; uncommitted: number }

/** Above the message box: everything this chat changed across its replies
 * (#5364). Click it for the chat's changes in the chat itself: This chat, This
 * branch (what the pull request shows) and Not committed, with diffs, comments
 * and Commit. The server decides every list; the bar only counts what it got. */
export function ChatChangesBar({ tabId, sessionId, workspacePath, canSend }: { tabId: string; sessionId: string; workspacePath: string; canSend: boolean }) {
  const [summary, setSummary] = useState<Summary | null>(null)
  const [open, setOpen] = useState(false)
  const [scope, setScope] = useState<ChatChangesScope>('chat')
  const [sheetKey, setSheetKey] = useState(0)
  const [revision] = useReviewRevision()
  const isStreaming = useChatStore(state => Boolean(state.chatTabs[tabId]?.isStreaming))
  const wasStreaming = useRef(isStreaming)
  const [turnsDone, setTurnsDone] = useState(0)

  // Count again when a reply finishes (its card is saved then) or a review/revert changes the files.
  useEffect(() => {
    if (wasStreaming.current && !isStreaming) setTurnsDone(value => value + 1)
    wasStreaming.current = isStreaming
  }, [isStreaming])

  useEffect(() => {
    if (!workspacePath) return
    const controller = new AbortController()
    void api.get<ReviewResult>(reviewEndpoint, { params: { workspace_path: workspacePath, session_id: sessionId, op: 'snapshot_compare', baseline_snapshot_id: 'start' }, signal: controller.signal })
      .then(async ({ data }) => {
        const changes = data.comparison?.changes ?? []
        const files = data.total_changes ?? changes.length
        if (!files) { if (!controller.signal.aborted) setSummary(null); return }
        const repos = await workspaceGitApi.status(workspacePath).catch(() => [])
        if (controller.signal.aborted) return
        setSummary({
          files,
          added: data.summary?.added ?? 0,
          removed: data.summary?.removed ?? 0,
          replies: data.history.replies?.length ?? 0,
          uncommitted: uncommittedChatFiles(changes.map(change => change.path), repos),
        })
      })
      .catch(() => { /* No bar when the chat's saved changes cannot be read; the cards still show. */ })
    return () => controller.abort()
  }, [workspacePath, sessionId, revision, turnsDone])

  const show = useCallback((next: ChatChangesScope) => { setScope(next); setSheetKey(value => value + 1); setOpen(true) }, [])

  // A reply card's "All changes in this chat" opens this sheet.
  useEffect(() => {
    const onOpen = (event: Event) => {
      const detail = (event as CustomEvent<{ sessionId: string; scope?: ChatChangesScope }>).detail
      if (detail?.sessionId === sessionId) { event.preventDefault(); show(detail.scope ?? 'chat') }
    }
    window.addEventListener(chatChangesOpenEvent, onOpen)
    return () => window.removeEventListener(chatChangesOpenEvent, onOpen)
  }, [sessionId, show])

  useEffect(() => {
    if (!open) return
    const onKey = (event: KeyboardEvent) => { if (event.key === 'Escape' && !event.defaultPrevented) setOpen(false) }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [open])

  if (!summary && !open) return null

  return <div className="relative mx-3 mb-1.5" data-testid="chat-changes-bar">
    {open && <div role="dialog" aria-label="Changes in this chat" className="absolute inset-x-0 bottom-full z-30 mb-1.5 flex h-[min(70vh,640px)] flex-col overflow-hidden rounded-xl border border-border bg-background shadow-xl">
      <div className="flex shrink-0 items-center gap-2 border-b border-border px-3 py-1.5 text-xs">
        <span className="font-medium text-foreground">Changes in this chat</span>
        <span className="min-w-0 flex-1 truncate text-muted-foreground">This chat · This branch (what the pull request shows) · Not committed</span>
        <button type="button" aria-label="Close changes" title="Close (Esc)" onClick={() => setOpen(false)} className="rounded p-1 text-muted-foreground hover:bg-muted hover:text-foreground"><X className="h-3.5 w-3.5" /></button>
      </div>
      <div className="min-h-0 flex-1">
        <ChatFileReview key={`${sessionId}:${sheetKey}`} workspacePath={workspacePath} sessionId={sessionId} tabId={tabId} initialScope={scope} allChat
          onBrowse={() => setOpen(false)}
          onAsk={canSend ? async message => { await sendWorkspacePaneMessageToChat({ tabId, message }) } : undefined} />
      </div>
    </div>}
    {summary && <div className="flex items-center gap-2 rounded-full border border-border bg-muted/50 py-0.5 pl-3 pr-1 text-xs">
      <button type="button" aria-expanded={open} onClick={() => open ? setOpen(false) : show('chat')} title="Every file this chat changed, across all its replies"
        className="flex min-w-0 flex-1 items-center gap-1.5 overflow-hidden whitespace-nowrap py-0.5 text-left">
        {open ? <ChevronDown className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" /> : <ChevronRight className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />}
        <span className="font-medium text-foreground">All changes in this chat</span>
        <span className="text-muted-foreground">· {plural(summary.files, 'file')}</span>
        {summary.replies > 1 && <span className="hidden text-muted-foreground sm:inline">from {summary.replies} replies</span>}
        <span className="font-mono text-[11px] text-diff-add">+{summary.added}</span>
        <span className="font-mono text-[11px] text-diff-del">−{summary.removed}</span>
        {summary.uncommitted > 0
          ? <span className="rounded-full bg-warning/10 px-1.5 text-[11px] text-warning">{summary.uncommitted} not committed</span>
          : <span className="rounded-full bg-success/10 px-1.5 text-[11px] text-success">all committed</span>}
      </button>
      {canSend && summary.uncommitted > 0 && <button type="button" onClick={() => show('uncommitted')} title="Review what is not committed and commit it"
        className="inline-flex shrink-0 items-center gap-1 rounded-full bg-primary px-2.5 py-0.5 font-medium text-primary-foreground hover:bg-primary/90">
        <GitCommitHorizontal className="h-3.5 w-3.5" aria-hidden="true" />Commit…
      </button>}
    </div>}
  </div>
}
