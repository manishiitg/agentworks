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
