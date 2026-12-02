import { useEffect, useMemo, useRef, useState } from 'react'
import { ArrowUpRight, Check, ChevronDown, ChevronUp, Copy, Loader2, MessageSquare, Pencil, Trash2, X } from 'lucide-react'
import { useChatStore } from '../../stores/useChatStore'
import {
  deliverDiffReviewBatch,
  selectDiffReviewBatch,
  useDiffReviewBatchStore,
} from '../../stores/useDiffReviewBatchStore'
import {
  diffReviewBatchKey,
  formatDiffLineRangeLabel,
  formatDiffReviewBatchMessage,
  type DiffReviewComment,
  type DiffReviewSide,
} from '../../utils/diffReviewBatch'

export interface InlineDiffDraft {
  filePath: string
  side: DiffReviewSide
  startLine: number
  endLine: number
  snippet: string
}

export function FileCommentCountBadge({ count }: { count: number }) {
  if (count <= 0) return null
  return <span
    title={`${count} pending review ${count === 1 ? 'comment' : 'comments'}`}
    className="inline-flex h-4 shrink-0 items-center gap-0.5 rounded-full border border-primary/35 bg-primary/10 px-1.5 text-[10px] font-semibold tabular-nums text-primary"
  >
    <MessageSquare className="h-2.5 w-2.5" aria-hidden="true" />
    {count}
  </span>
}

export function InlineDiffCommentEditor({
  draft,
  batchCount,
  canSend = true,
  onAdd,
  onSendNow,
  onAsk,
  onCancel,
}: {
  draft: InlineDiffDraft
  batchCount: number
  canSend?: boolean
  onAdd: (body: string) => void
  onSendNow?: (body: string) => Promise<void>
  /** Puts the selected lines (and anything typed) in the message box as a question. */
  onAsk?: (question: string) => Promise<void>
  onCancel: () => void
}) {
  const [text, setText] = useState('')
  const [sending, setSending] = useState(false)
  const [error, setError] = useState('')
  const textareaRef = useRef<HTMLTextAreaElement>(null)

  useEffect(() => {
    textareaRef.current?.focus()
  }, [draft.filePath, draft.side, draft.startLine, draft.endLine])

  const label = formatDiffLineRangeLabel(draft)
  const trimmed = text.trim()

  const handleAdd = () => {
    if (!trimmed || sending) return
    onAdd(trimmed)
  }

  const handleSendNow = async () => {
    if (!trimmed || !onSendNow || sending) return
    setSending(true)
    setError('')
    try {
      await onSendNow(trimmed)
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not send to this chat.')
    } finally {
      setSending(false)
    }
  }

  const handleAsk = async () => {
    if (!onAsk || sending) return
    setSending(true)
    setError('')
    try {
      await onAsk(trimmed)
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not put this in the message box.')
    } finally {
      setSending(false)
    }
  }

  return <div className="border-y border-border bg-card p-2.5 font-sans">
    <div className="space-y-2 rounded-md border border-primary/40 bg-background p-2.5">
      <div className="flex flex-wrap items-center gap-1.5 text-[11px] text-muted-foreground">
        <span className="rounded bg-primary/10 px-1.5 py-0.5 font-mono text-[10.5px] font-medium text-primary">{label}</span>
        <span>Shift+click another line for a range</span>
      </div>
      <textarea
        ref={textareaRef}
        aria-label="Add review comment"
        value={text}
        disabled={sending}
        onChange={(event) => setText(event.target.value)}
        onKeyDown={(event) => {
          if ((event.metaKey || event.ctrlKey) && event.key === 'Enter' && trimmed) {
            event.preventDefault()
            handleAdd()
          } else if (event.key === 'Escape') {
            event.preventDefault()
            onCancel()
          }
        }}
        rows={2}
        placeholder="What should change here?"
        className="block min-h-[56px] w-full resize-y rounded border border-input bg-card px-2 py-1.5 text-xs text-foreground placeholder:text-muted-foreground focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring"
      />
      {error && <p role="alert" className="text-xs text-destructive">{error}</p>}
      <div className="flex flex-wrap items-center gap-1.5">
        <span className="mr-auto text-[10.5px] text-muted-foreground">⌘↵ Add</span>
        <button
          type="button"
          disabled={sending}
          onClick={onCancel}
          className="rounded px-2 py-1 text-xs text-muted-foreground hover:bg-muted hover:text-foreground"
        >
          Cancel
        </button>
        {canSend && onAsk && (
          <button
            type="button"
            disabled={sending}
            onClick={() => void handleAsk()}
            title="Put these lines in the message box to ask the agent about them"
            className="inline-flex items-center gap-1 rounded border border-border px-2.5 py-1 text-xs font-medium text-foreground hover:bg-muted disabled:cursor-not-allowed disabled:opacity-50"
          >
            <ArrowUpRight className="h-3 w-3" aria-hidden="true" />
            Ask agent
          </button>
        )}
        {canSend && batchCount === 0 && onSendNow && (
          <button
            type="button"
            disabled={!trimmed || sending}
            onClick={() => void handleSendNow()}
            className="inline-flex items-center gap-1 rounded border border-border px-2.5 py-1 text-xs font-medium text-foreground hover:bg-muted disabled:cursor-not-allowed disabled:opacity-50"
          >
            {sending && <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />}
            Send now
          </button>
        )}
        <button
          type="button"
          disabled={!trimmed || sending}
          onClick={handleAdd}
          className="rounded bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground hover:bg-primary/90 disabled:cursor-not-allowed disabled:opacity-50"
        >
          Add to review
        </button>
      </div>
    </div>
  </div>
}

export function InlineDiffCommentCard({
  comment,
  onUpdate,
  onRemove,
}: {
  comment: DiffReviewComment
  onUpdate: (body: string) => void
  onRemove: () => void
}) {
  const [editing, setEditing] = useState(false)
  const [draft, setDraft] = useState(comment.body)
  const textareaRef = useRef<HTMLTextAreaElement>(null)

  useEffect(() => {
    if (editing) textareaRef.current?.focus()
  }, [editing])

  const save = () => {
    const trimmed = draft.trim()
    if (!trimmed) return
    onUpdate(trimmed)
    setEditing(false)
  }

  if (editing) {
    return <div className="space-y-2 rounded-md border border-primary/40 bg-background p-2 font-sans">
      <div className="flex items-center gap-1.5 text-[11px] text-muted-foreground">
        <span className="rounded bg-primary/10 px-1.5 py-0.5 font-mono text-[10.5px] font-medium text-primary">{formatDiffLineRangeLabel(comment)}</span>
        <span>Editing pending comment</span>
      </div>
      <textarea
        ref={textareaRef}
        aria-label="Edit review comment"
        value={draft}
        onChange={(event) => setDraft(event.target.value)}
        onKeyDown={(event) => {
          if ((event.metaKey || event.ctrlKey) && event.key === 'Enter' && draft.trim()) {
            event.preventDefault()
            save()
          } else if (event.key === 'Escape') {
            event.preventDefault()
            setDraft(comment.body)
            setEditing(false)
          }
        }}
        rows={2}
        className="block w-full resize-y rounded border border-input bg-card px-2 py-1.5 text-xs text-foreground focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring"
      />
      <div className="flex items-center justify-end gap-1.5">
        <button type="button" onClick={() => { setDraft(comment.body); setEditing(false) }} className="rounded px-2 py-1 text-xs text-muted-foreground hover:bg-muted hover:text-foreground">Cancel</button>
        <button type="button" disabled={!draft.trim()} onClick={save} className="rounded bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground disabled:opacity-50">Save</button>
      </div>
    </div>
  }

  return <div className="space-y-1 rounded-md border border-border border-l-2 border-l-primary bg-background px-2.5 py-2 font-sans">
    <div className="flex items-center gap-1.5 text-[11px] text-muted-foreground">
      <span className="rounded bg-primary/10 px-1.5 py-0.5 text-[10px] font-semibold uppercase tracking-wide text-primary">Pending</span>
      <span className="rounded bg-muted px-1.5 py-0.5 font-mono text-[10.5px] text-foreground">{formatDiffLineRangeLabel(comment)}</span>
      <div className="ml-auto flex items-center gap-0.5">
        <button type="button" onClick={() => { setDraft(comment.body); setEditing(true) }} aria-label="Edit pending comment" className="rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground">Edit</button>
        <button type="button" onClick={onRemove} aria-label="Remove pending comment" className="rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-destructive">Remove</button>
      </div>
    </div>
    <p className="whitespace-pre-wrap break-words text-xs text-foreground">{comment.body}</p>
  </div>
}

export function DiffReviewBatchTray({
  tabId,
  sessionId,
  canSend = true,
  cannotSendReason,
  onJumpToComment,
}: {
  tabId: string
  sessionId: string
  canSend?: boolean
  cannotSendReason?: string
  onJumpToComment?: (comment: DiffReviewComment) => void
}) {
  const batchKey = diffReviewBatchKey(tabId, sessionId)
  const batch = useDiffReviewBatchStore(selectDiffReviewBatch(batchKey))
  const updateComment = useDiffReviewBatchStore((s) => s.updateComment)
  const removeComment = useDiffReviewBatchStore((s) => s.removeComment)
  const setOverallNote = useDiffReviewBatchStore((s) => s.setOverallNote)
  const clearBatch = useDiffReviewBatchStore((s) => s.clearBatch)
  const isStreaming = useChatStore((s) => Boolean(s.chatTabs[tabId]?.isStreaming))

  const [drawerOpen, setDrawerOpen] = useState(false)
  const [editingId, setEditingId] = useState<string | null>(null)
  const [editDraft, setEditDraft] = useState('')
  const [busy, setBusy] = useState<'send' | 'composer' | null>(null)
  const [error, setError] = useState('')
  const [copied, setCopied] = useState(false)

  const count = batch.comments.length

  useEffect(() => {
    if (count === 0) {
      setDrawerOpen(false)
      setEditingId(null)
      setError('')
    }
  }, [count])

  const grouped = useMemo(() => {
    const map = new Map<string, DiffReviewComment[]>()
    for (const item of batch.comments) {
      const list = map.get(item.filePath) ?? []
      list.push(item)
      map.set(item.filePath, list)
    }
    return Array.from(map.entries())
  }, [batch.comments])

  if (count === 0) return null

  const fileCount = grouped.length

  const copyFormatted = async () => {
    const text = formatDiffReviewBatchMessage(batch.comments, batch.overallNote)
    try {
      await navigator.clipboard.writeText(text)
      setCopied(true)
      window.setTimeout(() => setCopied(false), 2000)
    } catch {
      setError('Could not copy to clipboard.')
    }
  }

  const deliver = async (mode: 'send' | 'composer') => {
    if (!canSend || busy) return
    setBusy(mode)
    setError('')
    try {
      const result = await deliverDiffReviewBatch({
        tabId,
        sessionId,
        comments: batch.comments,
        overallNote: batch.overallNote,
        mode,
        clearAfter: true,
      })
      setDrawerOpen(false)
      if (mode === 'send' && result.queuedBehindRunningTurn) {
        useChatStore.getState().addToast(`Queued ${count} review ${count === 1 ? 'comment' : 'comments'} for the next turn`, 'info')
      }
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not send review comments to this chat.')
    } finally {
      setBusy(null)
    }
  }

  const primaryLabel = busy === 'send'
    ? 'Sending…'
    : isStreaming
      ? `Queue (${count})`
      : `Send to chat (${count})`

  return <div className="relative shrink-0 border-t border-border bg-card">
    {drawerOpen && (
      <div
        role="dialog"
        aria-label="Pending review comments"
        className="absolute inset-x-0 bottom-full z-20 flex max-h-[60vh] flex-col border-t border-border bg-card shadow-lg"
      >
        <div className="flex items-center gap-2 border-b border-border px-3 py-2 text-xs font-semibold">
          <span className="min-w-0 flex-1 truncate">
            Pending review · {count} {count === 1 ? 'comment' : 'comments'} across {fileCount} {fileCount === 1 ? 'file' : 'files'}
          </span>
          <button
            type="button"
            aria-label="Close review drawer"
            onClick={() => setDrawerOpen(false)}
            className="rounded p-1 text-muted-foreground hover:bg-muted hover:text-foreground"
          >
            <X className="h-3.5 w-3.5" aria-hidden="true" />
          </button>
        </div>

        <div className="min-h-0 flex-1 space-y-3 overflow-y-auto p-2.5">
          {!canSend && (
            <p role="status" className="rounded-md border border-border bg-muted/50 px-2.5 py-2 text-xs text-muted-foreground">
              {cannotSendReason || 'You cannot send messages to this chat. Copy your comments to paste in your own chat.'}
            </p>
          )}
          {grouped.map(([filePath, items]) => (
            <div key={filePath} className="space-y-1.5">
              <p className="truncate font-mono text-[11px] font-medium text-muted-foreground" title={filePath}>{filePath}</p>
              {items.map((item) => {
                const isEditing = editingId === item.id
                return <div key={item.id} className="space-y-1.5 rounded-md border border-border bg-background p-2 text-xs">
                  <div className="flex items-center gap-1.5">
                    {onJumpToComment ? (
                      <button
                        type="button"
                        onClick={() => { onJumpToComment(item); setDrawerOpen(false) }}
                        title="Jump to line in diff"
                        className="inline-flex items-center gap-0.5 rounded bg-primary/10 px-1.5 py-0.5 font-mono text-[10.5px] font-medium text-primary hover:bg-primary/20"
                      >
                        {formatDiffLineRangeLabel(item)}
                        <ArrowUpRight className="h-2.5 w-2.5" aria-hidden="true" />
                      </button>
                    ) : (
                      <span className="rounded bg-primary/10 px-1.5 py-0.5 font-mono text-[10.5px] font-medium text-primary">
                        {formatDiffLineRangeLabel(item)}
                      </span>
                    )}
                    <div className="ml-auto flex items-center gap-0.5">
                      <button
                        type="button"
                        aria-label="Edit comment"
                        onClick={() => { setEditingId(item.id); setEditDraft(item.body) }}
                        className="rounded p-1 text-muted-foreground hover:bg-muted hover:text-foreground"
                      >
                        <Pencil className="h-3 w-3" aria-hidden="true" />
                      </button>
                      <button
                        type="button"
                        aria-label="Remove comment"
                        onClick={() => removeComment(batchKey, item.id)}
                        className="rounded p-1 text-muted-foreground hover:bg-muted hover:text-destructive"
                      >
                        <Trash2 className="h-3 w-3" aria-hidden="true" />
                      </button>
                    </div>
                  </div>
                  {item.snippet?.trim() && (
                    <div className="truncate rounded bg-muted px-1.5 py-0.5 font-mono text-[10.5px] text-muted-foreground">
                      {item.snippet.trim()}
                    </div>
                  )}
                  {isEditing ? (
                    <div className="space-y-1.5">
                      <textarea
                        aria-label="Edit pending comment"
                        value={editDraft}
                        rows={2}
                        onChange={(event) => setEditDraft(event.target.value)}
                        onKeyDown={(event) => {
                          if ((event.metaKey || event.ctrlKey) && event.key === 'Enter' && editDraft.trim()) {
                            event.preventDefault()
                            updateComment(batchKey, item.id, editDraft)
                            setEditingId(null)
                          } else if (event.key === 'Escape') {
                            event.preventDefault()
                            setEditingId(null)
                          }
                        }}
                        className="block w-full resize-y rounded border border-input bg-card px-2 py-1 text-xs focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring"
                      />
                      <div className="flex justify-end gap-1.5">
                        <button type="button" onClick={() => setEditingId(null)} className="rounded px-2 py-0.5 text-xs text-muted-foreground hover:bg-muted">Cancel</button>
                        <button
                          type="button"
                          disabled={!editDraft.trim()}
                          onClick={() => { updateComment(batchKey, item.id, editDraft); setEditingId(null) }}
                          className="rounded bg-primary px-2 py-0.5 text-xs font-medium text-primary-foreground disabled:opacity-50"
                        >
                          Save
                        </button>
                      </div>
                    </div>
                  ) : (
                    <p className="whitespace-pre-wrap break-words text-foreground">{item.body}</p>
                  )}
                </div>
              })}
            </div>
          ))}
        </div>

        <div className="space-y-2 border-t border-border bg-background p-2.5">
          {canSend && (
            <input
              type="text"
              aria-label="Overall review note"
              value={batch.overallNote}
              disabled={Boolean(busy)}
              onChange={(event) => setOverallNote(batchKey, event.target.value)}
              placeholder="Overall note (optional) — e.g. Keep changes minimal"
              className="w-full rounded border border-input bg-card px-2 py-1 text-xs text-foreground placeholder:text-muted-foreground focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring"
            />
          )}
          <div className="flex flex-wrap items-center gap-1.5">
            <button
              type="button"
              disabled={Boolean(busy)}
              onClick={() => clearBatch(batchKey)}
              className="rounded px-2 py-1 text-xs text-destructive hover:bg-destructive/10 disabled:opacity-50"
            >
              Clear all
            </button>
            <div className="ml-auto flex items-center gap-1.5">
              {canSend ? <>
                <button
                  type="button"
                  disabled={Boolean(busy)}
                  onClick={() => void deliver('composer')}
                  className="inline-flex items-center gap-1 rounded border border-border px-2.5 py-1 text-xs font-medium text-foreground hover:bg-muted disabled:opacity-50"
                >
                  {busy === 'composer' && <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />}
                  Put in composer
                </button>
                <button
                  type="button"
                  disabled={Boolean(busy)}
                  onClick={() => void deliver('send')}
                  className="inline-flex items-center gap-1 rounded bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground hover:bg-primary/90 disabled:opacity-50"
                >
                  {busy === 'send' && <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />}
                  {primaryLabel}
                </button>
              </> : (
                <button
                  type="button"
                  onClick={() => void copyFormatted()}
                  className="inline-flex items-center gap-1 rounded bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground hover:bg-primary/90"
                >
                  {copied ? <Check className="h-3 w-3" aria-hidden="true" /> : <Copy className="h-3 w-3" aria-hidden="true" />}
                  {copied ? 'Copied' : 'Copy comments'}
                </button>
              )}
            </div>
          </div>
        </div>
      </div>
    )}

    {error && (
      <div role="alert" className="flex flex-wrap items-center gap-2 border-b border-destructive/30 bg-destructive/10 px-3 py-1.5 text-xs text-destructive">
        <span className="min-w-0 flex-1">{error}</span>
        {canSend && (
          <button type="button" onClick={() => void deliver('send')} className="rounded border border-destructive/40 px-2 py-0.5 font-medium hover:bg-destructive/15">Try again</button>
        )}
        <button type="button" onClick={() => void copyFormatted()} className="rounded border border-border bg-background px-2 py-0.5 text-foreground hover:bg-muted">
          {copied ? 'Copied' : 'Copy comments'}
        </button>
      </div>
    )}

    <div className="flex h-11 items-center gap-2 px-2.5">
      <button
        type="button"
        aria-expanded={drawerOpen}
        onClick={() => setDrawerOpen((open) => !open)}
        className="flex min-w-0 flex-1 items-center gap-2 rounded-md px-1.5 py-1 text-left text-xs font-medium text-foreground hover:bg-muted"
      >
        <span className="inline-flex h-5 min-w-5 shrink-0 items-center justify-center rounded-full bg-primary px-1.5 text-[11px] font-semibold tabular-nums text-primary-foreground">
          {count}
        </span>
        <span className="min-w-0 truncate">
          {count} {count === 1 ? 'comment' : 'comments'} · {fileCount} {fileCount === 1 ? 'file' : 'files'}
        </span>
        {drawerOpen
          ? <ChevronDown className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
          : <ChevronUp className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />}
      </button>

      {canSend ? (
        <button
          type="button"
          disabled={Boolean(busy)}
          onClick={() => void deliver('send')}
          className="inline-flex shrink-0 items-center gap-1 rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground hover:bg-primary/90 disabled:opacity-50"
        >
          {busy === 'send' && <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />}
          {primaryLabel}
        </button>
      ) : (
        <button
          type="button"
          onClick={() => void copyFormatted()}
          className="inline-flex shrink-0 items-center gap-1 rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground hover:bg-primary/90"
        >
          {copied ? <Check className="h-3 w-3" aria-hidden="true" /> : <Copy className="h-3 w-3" aria-hidden="true" />}
          {copied ? 'Copied' : `Copy (${count})`}
        </button>
      )}
    </div>
  </div>
}
