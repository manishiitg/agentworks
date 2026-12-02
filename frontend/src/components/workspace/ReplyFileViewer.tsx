import { lazy, Suspense, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { shownFilePath } from '../../utils/replyFileChanges'
import api, { agentApi, workspaceApi } from '../../services/api'
import { captureChatIdentity, assertChatIdentityCurrent } from '../../utils/chatIdentity'
import { isViewableBinaryFile } from '../../utils/openWorkspaceFile'
import DiffRenderer, { type DiffLineAnchor, type DiffLineSelection } from '../ui/DiffRenderer'
import { reviewEndpoint, type ReviewResult } from './chatFileReviewData'
import type { SavedFileSelection } from './chatFileNavigation'
import {
  deliverDiffReviewBatch,
  loadReviewThreads,
  selectDiffReviewBatch,
  selectReviewThreads,
  useDiffReviewBatchStore,
} from '../../stores/useDiffReviewBatchStore'
import { ReviewThreadCard } from './ReviewThreadCard'
import { diffLinesInRange, diffReviewBatchKey, formatDiffLinesQuestion } from '../../utils/diffReviewBatch'
import { openWorkspacePaneChatWithDraft } from '../../utils/workspacePaneChat'
import {
  DiffReviewBatchTray,
  InlineDiffCommentCard,
  InlineDiffCommentEditor,
  type InlineDiffDraft,
} from './DiffReviewBatch'

const FileViewer = lazy(() => import('../FileContentViewer').then(module => ({ default: module.FileContentViewerBody })))

type Version = 'current' | 'changes'
const missingFile = 'This file no longer exists in the project.'
const isMissing = (cause: unknown) => (cause as { response?: { status?: number } })?.response?.status === 404

/** Where Changes comes from when it is not the chat's saved comparison (Git
 * review): the diff loader and the words that name a clicked line in the
 * message sent to this chat. The parent keys the viewer on what these read. */
export type DiffSource = {
  load: () => Promise<{ diff: string; truncated: boolean }>
  lineContext: (anchor: DiffLineAnchor) => string
}

/** Two views: Current is the live project file in the normal file viewer (never a
 * saved copy), Changes is the saved comparison diff, or diffSource's diff. */
export function ReplyFileViewer({
  selection,
  tabId,
  onBack,
  embedded = false,
  flow = false,
  diffSource,
  scopeLabel,
  repoRoot,
  highlightedLine,
  headerStart,
}: {
  selection: SavedFileSelection
  tabId: string
  onBack: () => void
  embedded?: boolean
  flow?: boolean
  diffSource?: DiffSource
  scopeLabel?: string
  repoRoot?: string
  highlightedLine?: DiffLineAnchor | null
  headerStart?: ReactNode
}) {
  const { reference, change, query } = selection
  const [version, setVersion] = useState<Version>('changes')
  const [content, setContent] = useState<{ text: string; bytes?: ArrayBuffer } | null>(null)
  const [comparison, setComparison] = useState<{ diff?: string; truncated?: boolean }>()
  const [error, setError] = useState('')
  const [inlineDraft, setInlineDraft] = useState<InlineDiffDraft | null>(null)
  const diffContainerRef = useRef<HTMLDivElement>(null)

  const name = change.path.split('/').pop() || change.path
  const displayPath = shownFilePath(change.path)
  const batchKey = diffReviewBatchKey(tabId, reference.sessionId)
  const batch = useDiffReviewBatchStore(selectDiffReviewBatch(batchKey))
  const addComment = useDiffReviewBatchStore((s) => s.addComment)
  const updateComment = useDiffReviewBatchStore((s) => s.updateComment)
  const removeComment = useDiffReviewBatchStore((s) => s.removeComment)
  const threads = useDiffReviewBatchStore(selectReviewThreads(reference.sessionId))
  const canReview = useDiffReviewBatchStore((s) => Boolean(s.sessions[reference.sessionId]?.canReview))

  useEffect(() => {
    if (reference.sessionId && reference.workspacePath) void loadReviewThreads(tabId, reference.sessionId, reference.workspacePath)
  }, [tabId, reference.sessionId, reference.workspacePath])

  const params = useMemo(
    () => ({
      workspace_path: reference.workspacePath,
      session_id: reference.sessionId,
      snapshot_id: reference.snapshotId,
      ...query,
      file: change.path,
      ...(change.key ? { change_key: change.key } : {}),
    }),
    [reference.workspacePath, reference.sessionId, reference.snapshotId, query, change.path, change.key],
  )
  const effectiveScope = scopeLabel || (diffSource ? 'not committed yet' : 'changes in this chat')
  // A comment belongs to the diff it was written on: same scope and repo, and
  // for saved chat comparisons the same turn. Otherwise a Branch comment showed
  // up in Not committed (or on another turn) at the same line number.
  const viewKey = diffSource
    ? `${repoRoot ?? ''}|${effectiveScope}`
    : `${effectiveScope}|${reference.snapshotId ?? ''}|${query?.baseline_snapshot_id ?? ''}|${query?.through_snapshot_id ?? ''}|${query?.history_scope ?? ''}|${query?.checkout_id ?? ''}`

  const fileComments = useMemo(
    () => batch.comments.filter((c) => c.filePath === displayPath && (!c.viewKey || c.viewKey === viewKey)),
    [batch.comments, displayPath, viewKey],
  )
  // Sent comments stay on the diff they were written on (same view key).
  const fileThreads = useMemo(
    () => threads.filter((t) => t.file === displayPath && (!t.view_key || t.view_key === viewKey)),
    [threads, displayPath, viewKey],
  )

  useEffect(() => {
    const controller = new AbortController()
    const identity = captureChatIdentity()
    setContent(null); setComparison(undefined); setError(''); setInlineDraft(null)
    const load = async () => {
      if (version === 'current') {
        // The live file at its workspace path; a missing file is said plainly and
        // never replaced by a saved copy.
        const path = `${reference.workspacePath}/${change.path}`
        try {
          if (isViewableBinaryFile(name)) {
            const { data } = await workspaceApi.get<ArrayBuffer>(`/api/documents/${encodeURIComponent(path)}`, { params: { download: 'true' }, responseType: 'arraybuffer', signal: controller.signal })
            assertChatIdentityCurrent(identity)
            if (!controller.signal.aborted) setContent({ text: '', bytes: data })
          } else {
            const response = await agentApi.getPlannerFileContent(path)
            assertChatIdentityCurrent(identity)
            if (!response.success || !response.data) throw new Error(response.message || 'The current file could not be opened. Refresh and try again.')
            if (response.data.is_binary && !response.data.is_image) throw new Error('Preview is unavailable for this file type.')
            if (!controller.signal.aborted) setContent({ text: String(response.data.content ?? '') })
          }
        } catch (cause) { throw isMissing(cause) ? new Error(missingFile) : cause }
        return
      }
      if (diffSource) {
        const data = await diffSource.load()
        if (!controller.signal.aborted) setComparison(data)
        return
      }
      const { data } = await api.get<ReviewResult>(reviewEndpoint, { params: { ...params, op: 'snapshot_compare' }, signal: controller.signal })
      if (!data.comparison) throw new Error(data.history.note || 'This saved comparison is no longer available.')
      if (!controller.signal.aborted) setComparison(data.comparison)
    }
    void load().catch(cause => { if (!controller.signal.aborted) setError(cause instanceof Error ? cause.message : 'This file could not be opened. Refresh and try again.') })
    return () => controller.abort()
  }, [reference.workspacePath, reference.sessionId, reference.snapshotId, change.path, change.key, version, name, query?.baseline_snapshot_id, query?.through_snapshot_id, query?.history_scope, query?.checkout_id])

  useEffect(() => {
    if (!highlightedLine || version !== 'changes' || !comparison?.diff) return
    const selector = `[data-diff-line="${highlightedLine.side}:${highlightedLine.line}"]`
    const target = diffContainerRef.current?.querySelector(selector)
    if (target instanceof HTMLElement) {
      target.scrollIntoView({ behavior: 'smooth', block: 'center' })
    }
  }, [highlightedLine, version, comparison?.diff])

  const handleLineAction = (sel: DiffLineSelection, event: { shiftKey: boolean }) => {
    setInlineDraft((current) => {
      if (event.shiftKey && current && current.filePath === displayPath && current.side === sel.side) {
        return { ...current, endLine: sel.line }
      }
      return {
        filePath: displayPath,
        side: sel.side,
        startLine: sel.line,
        endLine: sel.line,
        snippet: sel.text,
      }
    })
  }

  const buildCommentInput = (body: string) => {
    if (!inlineDraft) return null
    const snapshotParams = !diffSource
      ? Object.fromEntries(
        Object.entries(params)
          .filter(([, value]) => value !== undefined && value !== '')
          .map(([key, value]) => [key, String(value)]),
      )
      : undefined
    return {
      filePath: displayPath,
      repoRoot,
      scopeLabel: effectiveScope,
      viewKey,
      side: inlineDraft.side,
      startLine: inlineDraft.startLine,
      endLine: inlineDraft.endLine,
      snippet: inlineDraft.snippet,
      body,
      snapshotParams,
    }
  }

  const handleAddComment = (body: string) => {
    const input = buildCommentInput(body)
    if (!input) return
    addComment(batchKey, input)
    setInlineDraft(null)
  }

  const handleSendNow = async (body: string) => {
    const input = buildCommentInput(body)
    if (!input) return
    await deliverDiffReviewBatch({
      tabId,
      sessionId: reference.sessionId,
      comments: [{ ...input, id: `now-${Date.now()}`, createdAt: Date.now() }],
      mode: 'send',
      clearAfter: false,
    })
    setInlineDraft(null)
  }

  // Ask agent: the selected code and any typed question go into this chat's
  // message box, to finish and send there; nothing is sent from here.
  const handleAsk = async (question: string) => {
    if (!inlineDraft) return
    const code = diffLinesInRange(comparison?.diff || '', inlineDraft.side, inlineDraft.startLine, inlineDraft.endLine)
    await openWorkspacePaneChatWithDraft({ tabId, message: formatDiffLinesQuestion(inlineDraft, code, question) })
    setInlineDraft(null)
  }

  const renderLineExtras = (anchor: DiffLineAnchor) => {
    const anchored = fileComments.filter((c) => c.side === anchor.side && c.endLine === anchor.line)
    const anchoredThreads = fileThreads.filter((t) => t.side === anchor.side && t.end_line === anchor.line)
    const showDraft = Boolean(
      inlineDraft &&
      inlineDraft.filePath === displayPath &&
      inlineDraft.side === anchor.side &&
      Math.max(inlineDraft.startLine, inlineDraft.endLine) === anchor.line,
    )
    if (anchored.length === 0 && anchoredThreads.length === 0 && !showDraft) return null
    return <>
      {anchoredThreads.length > 0 && (
        <div className="space-y-1.5 border-y border-border bg-card p-2">
          {anchoredThreads.map((thread) => (
            <ReviewThreadCard key={thread.id} thread={thread} sessionId={reference.sessionId} tabId={tabId} canReview={canReview} />
          ))}
        </div>
      )}
      {anchored.length > 0 && (
        <div className="space-y-1.5 border-y border-border bg-card p-2">
          {anchored.map((item) => (
            <InlineDiffCommentCard
              key={item.id}
              comment={item}
              onUpdate={(nextBody) => updateComment(batchKey, item.id, nextBody)}
              onRemove={() => removeComment(batchKey, item.id)}
            />
          ))}
        </div>
      )}
      {showDraft && inlineDraft && (
        <InlineDiffCommentEditor
          draft={inlineDraft}
          batchCount={batch.comments.length}
          onAdd={handleAddComment}
          onSendNow={handleSendNow}
          onAsk={handleAsk}
          onCancel={() => setInlineDraft(null)}
        />
      )}
    </>
  }

  const versionSwitch = (
    <span role="group" aria-label="File version" className="inline-flex overflow-hidden rounded border border-border bg-background text-[11px]">
      <button type="button" aria-pressed={version === 'changes'} onClick={() => setVersion('changes')} className={`px-2 py-0.5 ${version === 'changes' ? 'bg-muted font-medium text-foreground' : 'text-muted-foreground hover:text-foreground'}`}>Diff</button>
      <button type="button" aria-pressed={version === 'current'} onClick={() => setVersion('current')} className={`border-l border-border px-2 py-0.5 ${version === 'current' ? 'bg-muted font-medium text-foreground' : 'text-muted-foreground hover:text-foreground'}`}>File</button>
    </span>
  )
  const fileIdentity = <>
    {headerStart}
    <strong className="min-w-0 truncate font-mono text-xs font-medium text-foreground" title={displayPath}>{displayPath}</strong>
    {change.checkout?.branch && <span className="max-w-36 truncate text-[11px] text-muted-foreground" title={change.checkout.branch}>{change.checkout.branch}</span>}
  </>
  const canRenderDiff = !error && version === 'changes' && !change.binary && Boolean(comparison?.diff?.trim())
  const mergeDiffHeader = embedded && !flow && canRenderDiff

  return <section data-review-file={change.key || change.path} className={`flex min-h-0 flex-col ${flow ? 'shrink-0 scroll-mt-2' : 'h-full'}`} aria-label="File versions">
    {!mergeDiffHeader && (
      <header className="flex flex-wrap items-center gap-2 border-b border-border bg-card px-2.5 py-1.5 text-xs">
        {fileIdentity}
        <span className="ml-auto flex shrink-0 items-center gap-2">
          {versionSwitch}
          {!embedded && <button type="button" className="text-xs underline" onClick={onBack}>Browse files</button>}
        </span>
      </header>
    )}
    {error && <p role="alert" className="p-3 text-sm text-destructive">{error}</p>}
    <div ref={diffContainerRef} className={flow ? version === 'changes' ? 'min-w-0' : 'h-[60vh] min-h-64 overflow-auto' : 'min-h-0 flex-1 overflow-hidden'}>
      {!error && (version === 'changes' ? !comparison ? <p className="p-3 text-sm text-muted-foreground">Loading comparison…</p> : change.binary ? <p className="p-3 text-sm text-muted-foreground">This file is not text, so there are no line changes to show. Switch to File to view it.</p> : !comparison.diff?.trim() ? <p className="p-3 text-sm text-muted-foreground">No line changes to show for this file. Switch to File to view it.</p> : <DiffRenderer
        content={comparison.diff || ''}
        onLineAction={handleLineAction}
        selectedRange={inlineDraft ? { side: inlineDraft.side, startLine: inlineDraft.startLine, endLine: inlineDraft.endLine } : null}
        highlightedLine={highlightedLine}
        renderLineExtras={renderLineExtras}
        headerStart={mergeDiffHeader ? fileIdentity : undefined}
        headerControls={mergeDiffHeader ? versionSwitch : undefined}
        flat={mergeDiffHeader}
        showCommentHint={!mergeDiffHeader}
        maxHeightClassName="max-h-none"
      />
        : !content ? <p className="p-3 text-sm text-muted-foreground">Loading file…</p>
        : <div className="h-full overflow-auto"><Suspense fallback={<p className="p-3 text-sm text-muted-foreground">Loading viewer…</p>}>
          <FileViewer editable source={{ selectedFile: { name, path: `${reference.workspacePath}/${change.path}` }, fileContent: content.text, binaryFileData: content.bytes ?? null, loadingFileContent: false, showFileContent: true, setShowFileContent: show => { if (!show) onBack() }, openTabs: [], openFile: () => {}, closeFile: onBack, revealFolder: onBack }} /></Suspense></div>)}
      {comparison?.truncated && <p className="p-3 text-xs text-muted-foreground">Only the start of this large comparison is shown.</p>}
    </div>
    {!embedded && <DiffReviewBatchTray tabId={tabId} sessionId={reference.sessionId} />}
  </section>
}
