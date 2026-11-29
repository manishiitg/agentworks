import { lazy, Suspense, useEffect, useMemo, useRef, useState } from 'react'
import { shownFilePath } from '../../utils/replyFileChanges'
import api, { agentApi, workspaceApi } from '../../services/api'
import { captureChatIdentity, assertChatIdentityCurrent } from '../../utils/chatIdentity'
import { isViewableBinaryFile } from '../../utils/openWorkspaceFile'
import DiffRenderer, { type DiffLineAnchor, type DiffLineSelection } from '../ui/DiffRenderer'
import { reviewEndpoint, type ReviewResult } from './chatFileReviewData'
import type { SavedFileSelection } from './chatFileNavigation'
import {
  deliverDiffReviewBatch,
  selectDiffReviewBatch,
  useDiffReviewBatchStore,
} from '../../stores/useDiffReviewBatchStore'
import { diffReviewBatchKey } from '../../utils/diffReviewBatch'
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

  const fileComments = useMemo(
    () => batch.comments.filter((c) => c.filePath === displayPath),
    [batch.comments, displayPath],
  )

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
      scopeLabel: scopeLabel || (diffSource ? 'not committed yet' : 'changes in this chat'),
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

  const renderLineExtras = (anchor: DiffLineAnchor) => {
    const anchored = fileComments.filter((c) => c.side === anchor.side && c.endLine === anchor.line)
    const showDraft = Boolean(
      inlineDraft &&
      inlineDraft.filePath === displayPath &&
      inlineDraft.side === anchor.side &&
      Math.max(inlineDraft.startLine, inlineDraft.endLine) === anchor.line,
    )
    if (anchored.length === 0 && !showDraft) return null
    return <>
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
          onCancel={() => setInlineDraft(null)}
        />
      )}
    </>
  }

  return <section data-review-file={change.key || change.path} className={`flex min-h-0 flex-col ${flow ? 'shrink-0 scroll-mt-2' : 'h-full'}`} aria-label="File versions">
    <header className="flex flex-wrap items-center gap-2 border-b border-border p-3">
      <strong className="min-w-0 flex-1 break-all text-sm">{displayPath}</strong>
      {change.checkout?.branch && <span className="max-w-40 truncate text-xs text-muted-foreground" title={change.checkout.branch}>{change.checkout.branch}</span>}
      <select aria-label="File version" value={version} className="rounded border border-border bg-background p-1 text-xs" onChange={event => setVersion(event.target.value as Version)}>
        <option value="current">Current</option><option value="changes">Changes</option>
      </select>
      {!embedded && <button type="button" className="text-xs underline" onClick={onBack}>Browse files</button>}
    </header>
    {error && <p role="alert" className="p-3 text-sm text-destructive">{error}</p>}
    <div ref={diffContainerRef} className={flow ? version === 'changes' ? 'min-w-0' : 'h-[60vh] min-h-64 overflow-auto' : 'min-h-0 flex-1 overflow-auto'}>
      {!error && (version === 'changes' ? !comparison ? <p className="p-3 text-sm">Loading comparison…</p> : change.binary ? <p className="p-3 text-sm">This file is not text, so there are no line changes to show. Choose Current to see the file.</p> : !comparison.diff?.trim() ? <p className="p-3 text-sm">No line changes to show for this file. Choose Current to see it.</p> : <DiffRenderer
        content={comparison.diff || ''}
        onLineAction={handleLineAction}
        selectedRange={inlineDraft ? { side: inlineDraft.side, startLine: inlineDraft.startLine, endLine: inlineDraft.endLine } : null}
        highlightedLine={highlightedLine}
        renderLineExtras={renderLineExtras}
        showCommentHint
        maxHeightClassName="max-h-none"
      />
        : !content ? <p className="p-3 text-sm">Loading file…</p>
        : <Suspense fallback={<p className="p-3 text-sm">Loading viewer…</p>}>
          <FileViewer editable source={{ selectedFile: { name, path: `${reference.workspacePath}/${change.path}` }, fileContent: content.text, binaryFileData: content.bytes ?? null, loadingFileContent: false, showFileContent: true, setShowFileContent: show => { if (!show) onBack() }, openTabs: [], openFile: () => {}, closeFile: onBack, revealFolder: onBack }} /></Suspense>)}
      {comparison?.truncated && <p className="p-3 text-xs text-muted-foreground">Only the start of this large comparison is shown.</p>}
    </div>
    {!embedded && <DiffReviewBatchTray tabId={tabId} sessionId={reference.sessionId} />}
  </section>
}
