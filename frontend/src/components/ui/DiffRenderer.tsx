import { Plus, SquareArrowOutUpRight } from 'lucide-react'
import { Fragment, lazy, Suspense, useMemo, useState, type ReactNode } from 'react'
import { useTheme } from '../../hooks/useTheme'
import { useMobileViewport } from '../../hooks/useMobileViewport'

const DiffCode = lazy(() => import('./DiffCode'))

export type DiffLineAnchor = { side: 'before' | 'after'; line: number }
export type DiffLineSelection = DiffLineAnchor & { text: string }
export type DiffLineRange = { side: 'before' | 'after'; startLine: number; endLine: number }

interface DiffRendererProps {
  onOpenLine?: (line: number) => void
  openLineLabel?: string
  onSelectLine?: (anchor: DiffLineAnchor) => void
  onLineAction?: (selection: DiffLineSelection, event: { shiftKey: boolean }) => void
  selectedRange?: DiffLineRange | null
  highlightedLine?: DiffLineAnchor | null
  renderLineExtras?: (anchor: DiffLineAnchor) => ReactNode
  showCommentHint?: boolean
  headerStart?: ReactNode
  headerControls?: ReactNode
  flat?: boolean
  content: string
  className?: string
  maxHeightClassName?: string
}

type DiffLineKind =
  | 'git-header'
  | 'file-header'
  | 'hunk'
  | 'addition'
  | 'deletion'
  | 'context'
  | 'meta'

interface ParsedDiffLine {
  content: string
  kind: DiffLineKind
  before?: number
  after?: number
  anchor?: DiffLineAnchor
  /** On a hunk line: the unchanged lines skipped before it. */
  openLine?: number
  skipped?: number
}

type SplitRow = { full: ParsedDiffLine } | { left?: ParsedDiffLine; right?: ParsedDiffLine }

const classifyDiffLine = (line: string): DiffLineKind => {
  if (line.startsWith('diff --git ') || line.startsWith('index ')) {
    return 'git-header'
  }
  if (line.startsWith('--- ') || line.startsWith('+++ ')) {
    return 'file-header'
  }
  if (line.startsWith('@@')) {
    return 'hunk'
  }
  if (line.startsWith('+') && !line.startsWith('+++')) {
    return 'addition'
  }
  if (line.startsWith('-') && !line.startsWith('---')) {
    return 'deletion'
  }
  if (line.startsWith(' ')) {
    return 'context'
  }
  return 'meta'
}

// Like VS Code: rows are tinted, code keeps its syntax colours, headers are hidden.
const rowTint: Partial<Record<DiffLineKind, string>> = { addition: 'bg-diff-add/10', deletion: 'bg-diff-del/10' }
const gutterTint: Partial<Record<DiffLineKind, string>> = { addition: 'bg-diff-add/20 text-diff-add', deletion: 'bg-diff-del/20 text-diff-del' }
const LANGUAGES: Record<string, string> = {
  ts: 'typescript', tsx: 'tsx', js: 'javascript', jsx: 'jsx', mjs: 'javascript', cjs: 'javascript', go: 'go', py: 'python',
  json: 'json', md: 'markdown', css: 'css', scss: 'scss', html: 'markup', xml: 'markup', svg: 'markup', yml: 'yaml', yaml: 'yaml',
  sh: 'bash', bash: 'bash', zsh: 'bash', rs: 'rust', java: 'java', kt: 'kotlin', rb: 'ruby', sql: 'sql', swift: 'swift',
  c: 'c', h: 'c', cpp: 'cpp', cs: 'csharp', php: 'php', toml: 'toml', dockerfile: 'docker',
}
const languageOf = (lines: ParsedDiffLine[]) => {
  const header = lines.find(line => line.content.startsWith('+++ ') && !line.content.endsWith('/dev/null')) ?? lines.find(line => line.content.startsWith('--- '))
  const name = header?.content.slice(4).trim().replace(/^[ab]\//, '').split('/').pop()?.toLowerCase() ?? ''
  return LANGUAGES[name === 'dockerfile' ? name : name.split('.').pop() ?? ''] ?? ''
}
const MAX_HIGHLIGHTED_LINES = 3000

const parseDiff = (content: string): ParsedDiffLine[] => {
  let before = 0, after = 0
  return content.split('\n').map(content => {
    const kind = classifyDiffLine(content)
    const hunk = content.match(/^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/)
    if (hunk) {
      const skipped = Number(hunk[2]) - Math.max(after, 1)
      before = Number(hunk[1]); after = Number(hunk[2])
      return { content, kind, skipped }
    }
    if (kind === 'deletion' && before > 0) { const line = before++; return { content, kind, before: line, openLine: Math.max(after, 1), anchor: { side: 'before', line } } }
    if (kind === 'addition' && after > 0) { const line = after++; return { content, kind, after: line, openLine: line, anchor: { side: 'after', line } } }
    if (kind === 'context' && after > 0) { const line = after++; return { content, kind, before: before++, after: line, openLine: line, anchor: { side: 'after', line } } }
    return { content, kind }
  })
}

const withoutWhitespace = (line: ParsedDiffLine) => line.content.slice(1).replace(/\s+/g, '')

/** Like `git diff -w`: a block of removed lines replaced by the same lines with
 * only whitespace changed is shown as unchanged (new side text and numbers). */
const hideWhitespaceChanges = (lines: ParsedDiffLine[]): ParsedDiffLine[] => {
  const result: ParsedDiffLine[] = []
  for (let i = 0; i < lines.length;) {
    if (lines[i].kind !== 'deletion') { result.push(lines[i++]); continue }
    let mid = i
    while (mid < lines.length && lines[mid].kind === 'deletion') mid++
    let end = mid
    while (end < lines.length && lines[end].kind === 'addition') end++
    const removed = lines.slice(i, mid), added = lines.slice(mid, end)
    if (removed.length === added.length && removed.every((line, n) => withoutWhitespace(line) === withoutWhitespace(added[n]))) {
      added.forEach((line, n) => result.push({ ...line, content: ` ${line.content.slice(1)}`, kind: 'context', before: removed[n].before }))
    } else result.push(...removed, ...added)
    i = end
  }
  return result
}

/** Drops what says nothing to a reader: "new file mode" lines (the file row already says added or deleted) and the
 * "⋯" divider before a file's first hunk when no lines are skipped. */
const withoutNoise = (lines: ParsedDiffLine[]): ParsedDiffLine[] => {
  let seenContent = false
  return lines.filter(line => {
    if (line.kind === 'meta' && /^(new|deleted) file mode /.test(line.content)) return false
    if (line.kind === 'hunk' && !seenContent && !line.skipped) return false
    if (line.kind === 'addition' || line.kind === 'deletion' || line.kind === 'context') seenContent = true
    return true
  })
}

/** A whole file added or removed has nothing to put beside it. */
const isOneSided = (lines: ParsedDiffLine[]) => !lines.some(line => line.kind === 'context')
  && (!lines.some(line => line.kind === 'addition') || !lines.some(line => line.kind === 'deletion'))

/** Side by side: removed lines pair with the added lines that follow them. */
const toSplitRows = (lines: ParsedDiffLine[]): SplitRow[] => {
  const rows: SplitRow[] = []
  for (let i = 0; i < lines.length;) {
    const line = lines[i]
    if (line.kind === 'context') { rows.push({ left: line, right: line }); i++; continue }
    if (line.kind !== 'deletion' && line.kind !== 'addition') { rows.push({ full: line }); i++; continue }
    const removed: ParsedDiffLine[] = [], added: ParsedDiffLine[] = []
    while (i < lines.length && lines[i].kind === 'deletion') removed.push(lines[i++])
    while (i < lines.length && lines[i].kind === 'addition') added.push(lines[i++])
    for (let n = 0; n < Math.max(removed.length, added.length); n++) rows.push({ left: removed[n], right: added[n] })
  }
  return rows
}

const readChoice = (key: string) => { try { return localStorage.getItem(key) === '1' } catch { return false } }
const saveChoice = (key: string, value: boolean) => { try { localStorage.setItem(key, value ? '1' : '0') } catch { /* per-browser convenience only */ } }
const SPLIT_KEY = 'diff-view:split'
const WHITESPACE_KEY = 'diff-view:hide-whitespace'

const isInRange = (anchor: DiffLineAnchor | undefined, range: DiffLineRange | null | undefined) => {
  if (!anchor || !range || anchor.side !== range.side) return false
  const min = Math.min(range.startLine, range.endLine)
  const max = Math.max(range.startLine, range.endLine)
  return anchor.line >= min && anchor.line <= max
}

export function DiffRenderer({
  content,
  onSelectLine,
  onLineAction,
  selectedRange,
  highlightedLine,
  renderLineExtras,
  showCommentHint = false,
  headerStart,
  headerControls,
  flat = false,
  onOpenLine,
  openLineLabel,
  className = '',
  maxHeightClassName = 'max-h-[70vh]',
}: DiffRendererProps) {
  const { theme } = useTheme()
  const phone = useMobileViewport()
  const [splitChoice, setSplitChoice] = useState(() => readChoice(SPLIT_KEY))
  const [hideWhitespace, setHideWhitespace] = useState(() => readChoice(WHITESPACE_KEY))
  const parsed = useMemo(() => parseDiff(content), [content])
  const language = useMemo(() => parsed.length <= MAX_HIGHLIGHTED_LINES ? languageOf(parsed) : '', [parsed])
  const lines = useMemo(() => withoutNoise((hideWhitespace ? hideWhitespaceChanges(parsed) : parsed).filter(line => line.kind !== 'git-header' && line.kind !== 'file-header' && !(line.kind === 'meta' && !line.content.trim()))), [parsed, hideWhitespace])
  // A new or deleted file shows in one column; side by side would leave half the width empty.
  const oneSided = useMemo(() => isOneSided(lines), [lines])
  const split = splitChoice && !phone && !oneSided
  const splitRows = useMemo(() => split ? toSplitRows(lines) : [], [lines, split])
  const isDark = theme === 'dark'

  const stats = useMemo(() => {
    return lines.reduce((acc, line) => {
      if (line.kind === 'addition') acc.additions += 1
      if (line.kind === 'deletion') acc.deletions += 1
      return acc
    }, { additions: 0, deletions: 0 })
  }, [lines])

  const toggle = (key: string, value: boolean, set: (value: boolean) => void) => { set(value); saveChoice(key, value) }
  const toggleClass = (on: boolean) => `rounded px-2 py-0.5 ${on ? 'bg-muted font-medium text-foreground' : 'text-muted-foreground hover:text-foreground'}`
  const plain = (text: string) => <span>{text}</span>
  const code = (text: string): ReactNode => language && text.trim()
    ? <Suspense fallback={plain(text)}><DiffCode text={text} language={language} isDark={isDark} /></Suspense>
    : plain(text)

  const triggerLine = (line: ParsedDiffLine, shiftKey: boolean) => {
    if (!line.anchor) return
    if (onLineAction) {
      onLineAction({ ...line.anchor, text: line.content.slice(1) }, { shiftKey })
    } else if (onSelectLine) {
      onSelectLine(line.anchor)
    }
  }

  const canComment = Boolean(onLineAction || onSelectLine)
  const gutterColClass = onOpenLine && onLineAction
    ? 'grid-cols-[5.25rem_1fr]'
    : onOpenLine
      ? 'grid-cols-[4.75rem_1fr]'
      : onLineAction
        ? 'grid-cols-[3.75rem_1fr]'
        : 'grid-cols-[3.25rem_1fr]'

  const lineNumber = (line: ParsedDiffLine, side: 'before' | 'after') => canComment && line.anchor?.side === side
    ? <button type="button" aria-label={`Comment on ${side} line ${line.anchor.line}`} className="hover:underline" onClick={event => triggerLine(line, event.shiftKey)}>{line.anchor.line}</button>
    : line[side]

  const gutter = (line: ParsedDiffLine, number: ReactNode, allowPlus: boolean, inSel: boolean) =>
    <div className={`group flex items-start justify-end gap-1 select-none px-1.5 text-right tabular-nums ${gutterTint[line.kind] ?? 'text-muted-foreground/60'}`}>
      {onOpenLine && line.openLine && <button type="button" className="mr-auto rounded text-muted-foreground opacity-0 hover:text-foreground group-hover:opacity-100 focus-visible:opacity-100" aria-label={`${openLineLabel || 'Open current file'} at line ${line.openLine}`} title={`${openLineLabel || 'Open current file'} at line ${line.openLine}`} onClick={() => onOpenLine(line.openLine!)}><SquareArrowOutUpRight className="h-3 w-3" /></button>}
      {onLineAction && allowPlus && line.anchor && <button
        type="button"
        aria-label={`Add comment on ${line.anchor.side} line ${line.anchor.line}`}
        title="Add review comment (Shift+click for range)"
        onClick={event => triggerLine(line, event.shiftKey)}
        className={`mt-0.5 flex h-4 w-4 shrink-0 items-center justify-center rounded bg-primary text-primary-foreground transition-opacity hover:brightness-110 focus-visible:opacity-100 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring ${inSel || phone ? 'opacity-100' : 'opacity-0 group-hover/line:opacity-100 group-focus-within/line:opacity-100'}`}
      ><Plus className="h-3 w-3" aria-hidden="true" /></button>}
      <span className="min-w-[1.5rem] text-right">{number}</span>
    </div>

  const text = (line: ParsedDiffLine) =>
    <pre className="min-w-0 whitespace-pre-wrap break-words px-3 text-foreground/90">{code(line.content.slice(1))}</pre>
  // A hunk header becomes a quiet "N unmodified lines" divider, as in VS Code.
  const divider = (line: ParsedDiffLine, key: number) =>
    <div key={key} className="select-none border-y border-border/50 bg-muted/40 py-0.5 text-center text-[11px] text-muted-foreground">
      {line.kind === 'hunk' ? (line.skipped ? `${line.skipped} unmodified ${line.skipped === 1 ? 'line' : 'lines'}` : '⋯') : line.content}
    </div>

  const lineHighlightClass = (line: ParsedDiffLine, matchSide?: 'before' | 'after') => {
    const anchorMatches = !matchSide || line.anchor?.side === matchSide
    const selected = anchorMatches && isInRange(line.anchor, selectedRange)
    const jumped = anchorMatches && highlightedLine && line.anchor && highlightedLine.side === line.anchor.side && highlightedLine.line === line.anchor.line
    if (selected) return 'bg-primary/15 shadow-[inset_3px_0_0_hsl(var(--primary))]'
    if (jumped) return 'bg-primary/20 shadow-[inset_3px_0_0_hsl(var(--primary))]'
    return rowTint[line.kind] ?? ''
  }

  const cell = (line: ParsedDiffLine | undefined, side: 'before' | 'after') => {
    if (!line) return <div className="bg-muted/30" />
    const allowPlus = line.anchor?.side === side
    const inSel = allowPlus && isInRange(line.anchor, selectedRange)
    return <div
      data-diff-line={allowPlus && line.anchor ? `${line.anchor.side}:${line.anchor.line}` : undefined}
      className={`group/line grid min-w-0 ${gutterColClass} ${lineHighlightClass(line, side)}`}
    >
      {gutter(line, lineNumber(line, side), allowPlus, inSel)}
      {text(line)}
    </div>
  }

  const mergedHeader = Boolean(headerStart || headerControls)

  return (
    <div className={`flex flex-col overflow-hidden bg-background ${flat ? 'h-full min-h-0' : 'rounded-md border border-border'} ${className}`}>
      <div className={`flex flex-wrap items-center gap-2 border-b border-border text-xs ${mergedHeader ? 'bg-card px-2.5 py-1.5' : 'px-3 py-1.5'}`}>
        {headerStart}
        <span className="shrink-0 font-mono text-[11px] font-medium text-diff-add">+{stats.additions}</span>
        <span className="shrink-0 font-mono text-[11px] font-medium text-diff-del">-{stats.deletions}</span>
        {showCommentHint && onLineAction && <span className="hidden truncate text-[11px] text-muted-foreground sm:inline">Click + on any line to comment</span>}
        <span className="ml-auto flex shrink-0 items-center gap-1.5">
          {headerControls}
          {!phone && !oneSided && (mergedHeader ? (
            <span role="group" aria-label="Diff layout" className="inline-flex overflow-hidden rounded border border-border bg-background text-[11px]">
              <button type="button" aria-pressed={!splitChoice} className={`px-2 py-0.5 ${!splitChoice ? 'bg-muted font-medium text-foreground' : 'text-muted-foreground hover:text-foreground'}`} onClick={() => toggle(SPLIT_KEY, false, setSplitChoice)}>Unified</button>
              <button type="button" aria-pressed={splitChoice} className={`border-l border-border px-2 py-0.5 ${splitChoice ? 'bg-muted font-medium text-foreground' : 'text-muted-foreground hover:text-foreground'}`} onClick={() => toggle(SPLIT_KEY, true, setSplitChoice)}>Split</button>
            </span>
          ) : (
            <button type="button" aria-pressed={splitChoice} className={toggleClass(splitChoice)} onClick={() => toggle(SPLIT_KEY, !splitChoice, setSplitChoice)}>Side by side</button>
          ))}
          <button type="button" aria-pressed={hideWhitespace} className={mergedHeader ? `rounded border border-border px-2 py-0.5 text-[11px] ${hideWhitespace ? 'bg-muted font-medium text-foreground' : 'text-muted-foreground hover:text-foreground'}` : toggleClass(hideWhitespace)} onClick={() => toggle(WHITESPACE_KEY, !hideWhitespace, setHideWhitespace)}>{mergedHeader ? 'Ignore ws' : 'Hide whitespace'}</button>
        </span>
      </div>

      <div className={`min-h-0 flex-1 overflow-auto ${maxHeightClassName}`}>
        <div className="min-w-full font-mono text-xs leading-5">
          {split ? splitRows.map((row, index) => {
            if ('full' in row) return divider(row.full, index)
            const leftExtras = renderLineExtras && row.left?.anchor?.side === 'before' ? renderLineExtras(row.left.anchor) : null
            const rightExtras = renderLineExtras && row.right?.anchor?.side === 'after' ? renderLineExtras(row.right.anchor) : null
            return <Fragment key={index}>
              <div data-split-row className="grid grid-cols-2">
                <div className="min-w-0 border-r border-border/60">{cell(row.left, 'before')}</div>
                {cell(row.right, 'after')}
              </div>
              {leftExtras}
              {rightExtras}
            </Fragment>
          })
          : lines.map((line, index) => {
            if (line.kind === 'hunk' || line.kind === 'meta') return divider(line, index)
            const inSel = isInRange(line.anchor, selectedRange)
            const extras = renderLineExtras && line.anchor ? renderLineExtras(line.anchor) : null
            return <Fragment key={`${index}-${line.content}`}>
              <div
                data-diff-line={line.anchor ? `${line.anchor.side}:${line.anchor.line}` : undefined}
                className={`group/line grid ${gutterColClass} items-start ${lineHighlightClass(line)}`}
              >
                {gutter(
                  line,
                  canComment && line.anchor
                    ? <button type="button" aria-label={`Comment on ${line.anchor.side} line ${line.anchor.line}`} className="hover:underline" onClick={event => triggerLine(line, event.shiftKey)}>{line.anchor.line}</button>
                    : line.after ?? line.before,
                  true,
                  inSel,
                )}
                {text(line)}
              </div>
              {extras}
            </Fragment>
          })}
        </div>
      </div>
    </div>
  )
}

export default DiffRenderer
