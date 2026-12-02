export type DiffReviewSide = 'before' | 'after'

export interface DiffReviewComment {
  id: string
  filePath: string
  repoRoot?: string
  scopeLabel: string
  /** Which diff the comment was written on (scope, repo, turn); it shows only there. */
  viewKey?: string
  side: DiffReviewSide
  startLine: number
  endLine: number
  snippet?: string
  body: string
  /** Optional server-verified snapshot query params (for saved chat comparisons). */
  snapshotParams?: Record<string, string>
  createdAt: number
}

export function diffReviewBatchKey(tabId: string, sessionId: string): string {
  return `${tabId}:${sessionId}`
}

export function formatDiffLineRangeLabel(
  comment: Pick<DiffReviewComment, 'side' | 'startLine' | 'endLine'>,
): string {
  const min = Math.min(comment.startLine, comment.endLine)
  const max = Math.max(comment.startLine, comment.endLine)
  const lines = min === max ? `L${min}` : `L${min}–L${max}`
  return comment.side === 'before' ? `before ${lines}` : lines
}

function cleanSnippet(snippet?: string): string {
  if (!snippet) return ''
  const trimmed = snippet.trim().replace(/\s+/g, ' ')
  if (!trimmed) return ''
  return trimmed.replace(/`/g, "'").slice(0, 140)
}

/**
 * Formats one or more diff review comments into a single structured message for
 * the coding agent, preserving file path, line/range, side, 1-line code snippet,
 * and any server-validated saved comparison context.
 */
export function formatDiffReviewBatchMessage(
  comments: DiffReviewComment[],
  overallNote?: string,
  resolvedContexts?: Record<string, string>,
): string {
  if (comments.length === 0) return ''
  const scopes = Array.from(new Set(comments.map(c => c.scopeLabel.trim()).filter(Boolean)))
  const singleScope = scopes.length === 1 ? scopes[0] : ''
  const mixedScopes = scopes.length > 1
  const count = comments.length
  const header = singleScope
    ? `Please address ${count === 1 ? 'this review comment' : `these ${count} review comments`} (${singleScope}):`
    : `Please address ${count === 1 ? 'this review comment' : `these ${count} review comments`}:`

  const parts: string[] = [header]
  const note = overallNote?.trim()
  if (note) {
    parts.push(`Overall note: ${note}`)
  }

  comments.forEach((comment, index) => {
    const serverContext = resolvedContexts?.[comment.id]?.trim()
    const body = comment.body.trim()
    if (serverContext) {
      const indentedContext = serverContext.split('\n').join('\n   ')
      parts.push(`${index + 1}. ${indentedContext}\n   ${body}`)
      return
    }
    const min = Math.min(comment.startLine, comment.endLine)
    const max = Math.max(comment.startLine, comment.endLine)
    const loc = min === max ? `${comment.filePath}:${min}` : `${comment.filePath}:${min}-${max}`
    const sideTag = comment.side === 'before' ? ' (before)' : ''
    const scopeTag = mixedScopes && comment.scopeLabel.trim() ? ` · ${comment.scopeLabel.trim()}` : ''
    const snippet = cleanSnippet(comment.snippet)
    const snippetLine = snippet ? `\n   > \`${snippet}\`` : ''
    parts.push(`${index + 1}. \`${loc}\`${sideTag}${scopeTag}${snippetLine}\n   ${body}`)
  })

  return parts.join('\n\n')
}

const MAX_ASK_LINES = 40

/** The code on one side of a unified diff between two line numbers (inclusive). */
export function diffLinesInRange(diff: string, side: DiffReviewSide, startLine: number, endLine: number): string[] {
  const lo = Math.min(startLine, endLine)
  const hi = Math.max(startLine, endLine)
  let before = 0
  let after = 0
  const lines: string[] = []
  for (const raw of diff.split('\n')) {
    if (raw.startsWith('diff --git ')) { before = 0; after = 0; continue }
    const hunk = raw.match(/^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/)
    if (hunk) { before = Number(hunk[1]); after = Number(hunk[2]); continue }
    if (!before && !after) continue
    const mark = raw[0]
    if (mark === '+') {
      if (side === 'after' && after >= lo && after <= hi) lines.push(raw.slice(1))
      after++
    } else if (mark === '-') {
      if (side === 'before' && before >= lo && before <= hi) lines.push(raw.slice(1))
      before++
    } else if (mark === ' ') {
      const line = side === 'after' ? after : before
      if (line >= lo && line <= hi) lines.push(raw.slice(1))
      before++
      after++
    }
  }
  return lines
}

/** A question about some diff lines for the message box: where they are, the
 * code itself, then whatever the person already typed. */
export function formatDiffLinesQuestion(
  location: Pick<DiffReviewComment, 'filePath' | 'side' | 'startLine' | 'endLine'>,
  code: string[],
  question = '',
): string {
  const min = Math.min(location.startLine, location.endLine)
  const max = Math.max(location.startLine, location.endLine)
  const where = `${location.filePath}:${min === max ? min : `${min}-${max}`}${location.side === 'before' ? ' (before this change)' : ''}`
  const shown = code.slice(0, MAX_ASK_LINES)
  const more = code.length > shown.length ? `\n… ${code.length - shown.length} more lines` : ''
  const block = shown.length ? `\n\`\`\`\n${shown.join('\n').replace(/```/g, "'''")}\n\`\`\`${more}` : ''
  const asked = question.trim()
  return `About \`${where}\`:${block}\n\n${asked}`
}
