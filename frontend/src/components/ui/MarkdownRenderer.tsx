import { openWorkspaceFile } from '../../utils/openWorkspaceFile'
import { stripNextSteps } from '../../utils/nextSteps'
import { PlanLine } from '../chat/PlanModeControls'
import { ChatImage, ChatVideo } from './ChatImage'
import { ConversationImageRoot } from './ConversationImageRoot'
import { sharedLink, repairLocalAppLink, isSharedAppRoute } from '../../utils/sharedLinks'
import { BookOpen, PanelsTopLeft } from 'lucide-react'
import { dashboardWorkspaceLink, macRelayedDashboardLink, teammateArtifactLink } from '../../services/dashboardDirectory'
import { ArtifactTeamShare } from './ArtifactTeamShare'
import { useChatStore } from '../../stores/useChatStore'
import React, { lazy, Suspense, useEffect, useMemo, useRef, useState, useCallback } from 'react'
import ReactMarkdown from 'react-markdown'
import remarkGfm from 'remark-gfm'
import { remarkImageGallery } from './remarkImageGallery'
import { ChatFilePaths, ChatFilePathSpan, remarkChatFilePaths } from './chatFilePathLinks'
import { useWorkspaceStore } from '../../stores/useWorkspaceStore'
import { useAppStore } from '../../stores/useAppStore'
import { useModeStore } from '../../stores/useModeStore'
import { useWorkflowStore } from '../../stores/useWorkflowStore'
import { useProductSurfaceStore } from '../../stores/useProductSurfaceStore'
import { useGlobalPresetStore } from '../../stores/useGlobalPresetStore'
import { workspaceApi, agentApi } from '../../services/api'
import { parseCodeRef, projectFileLinksEnabled, requestOpenProjectFile } from '../../utils/projectFileLinks'
import {
  BrainCitationProjectContext,
  formatBrainCitationHref,
  parseBrainCitationHref,
  requestOpenBrainCitation,
  useHasBrainCitationOpener,
} from '../../utils/brainCitation'
import { CodeCopyButton, codeBlockText } from './CodeCopyButton'
import { MarkdownTable } from './MarkdownTable'
import { ChatElementBlock, type ChatElementStream } from './ChatElement'
import { isVideoPath } from '../../utils/fileTypes'

const SyntaxHighlightedCode = lazy(() => import('./SyntaxHighlightedCode'))

let mermaidModule: Promise<typeof import('mermaid').default> | null = null
const loadMermaid = () => {
  mermaidModule ??= import('mermaid').then(module => module.default)
  return mermaidModule
}

interface MarkdownRendererProps {
  /** Block remote media and workspace navigation for shared untrusted content. */
  untrustedContent?: boolean
  content: string
  className?: string
  maxHeight?: string
  showScrollbar?: boolean
  disablePathLinking?: boolean
  // Conversation messages can contain large generated reference images. Keep
  // those messages scannable while leaving the original asset one click away.
  compactImages?: boolean
  // Chat replies: a Copy button on each fenced code block (commands the agent suggests to run by hand).
  copyableCode?: boolean
  // Native conversation presentation; ordinary file/tool Markdown stays code.
  chatElements?: boolean
  chatElementStream?: ChatElementStream
  basePath?: string
  onLinkClick?: (filepath: string) => void
  workspaceLinkHref?: (filepath: string) => string
  onWorkspaceLinkResolve?: (filepath: string, displayPath: string) => { filepath: string; displayPath: string } | null | undefined
  onWorkspaceLinkClick?: (filepath: string, displayPath: string) => boolean | void
  // When provided, a ```report-widget fenced block whose body is a widget JSON
  // spec is replaced by a live, db-bound report widget. Supplied by the report
  // viewer (MarkdownWidget / FileWidget) so a generated .md document can embed
  // live widgets inline. Absent everywhere else, so the fence renders as code.
  renderEmbeddedWidget?: (spec: unknown) => React.ReactNode
}

const workspacePrefixes = ['Chats/', 'Downloads/', 'skills/', 'Workflow/', 'knowledgebase/', '_users/', 'learnings/']
const workspaceStandardPrefixes = ['Chats/', 'Downloads/', 'skills/', 'Workflow/', 'learnings/']
const linkableWorkspaceFileExtensions = [
  'md', 'markdown', 'txt', 'json', 'jsonl', 'csv', 'tsv', 'yaml', 'yml', 'xml',
  'ipynb', 'html', 'htm', 'pdf', 'doc', 'docx', 'xls', 'xlsx', 'png', 'jpg', 'jpeg',
  'gif', 'webp', 'svg', 'bmp', 'ico', 'log', 'diff', 'patch', 'mp4', 'webm', 'mov', 'm4v'
]

const linkableWorkspaceFileExtensionPattern = linkableWorkspaceFileExtensions.join('|')

const safeDecodeURIComponent = (value: string): string => {
  try {
    return decodeURIComponent(value)
  } catch {
    return value
  }
}

const stripLinkFragmentAndQuery = (href: string): string => href.split(/[?#]/, 1)[0]

const hasWorkspacePrefix = (path: string): boolean => workspacePrefixes.some(prefix => path.startsWith(prefix))

const hasExplicitUrlProtocol = (href: string): boolean => /^[a-z][a-z0-9+.-]*:/i.test(href)

const resolveSafeExternalHref = (href?: string | null): string | null => {
  const trimmed = (href || '').trim()
  try {
    if (trimmed.startsWith('/') && !trimmed.startsWith('//')) {
      const url = new URL(trimmed, window.location.origin)
      return url.origin === window.location.origin && isSharedAppRoute(url) ? url.href : null
    }
    if (!/^(https?:|mailto:)/i.test(trimmed)) return null
    const url = new URL(trimmed)
    if (url.protocol === 'http:' || url.protocol === 'https:') {
      return typeof window === 'undefined' ? url.toString() : repairLocalAppLink(url.toString(), window.location.origin)
    }
    if (url.protocol === 'mailto:') {
      return url.toString()
    }
  } catch {
    return null
  }
  return null
}

const openExternalHref = (href?: string | null): boolean => {
  const externalHref = resolveSafeExternalHref(href)
  if (!externalHref) return false
  const electronAPI = (window as unknown as { electronAPI?: { openExternal?: (url: string) => void } }).electronAPI
  if (electronAPI?.openExternal) {
    electronAPI.openExternal(externalHref)
    return true
  }
  window.open(externalHref, '_blank', 'noopener,noreferrer')
  return true
}

const splitPipeTableCells = (line: string): string[] => {
  const trimmed = line.trim()
  if (!trimmed.startsWith('|')) return []
  return trimmed.replace(/^\|/, '').replace(/\|$/, '').split('|').map(cell => cell.trim())
}

const isPipeTableSeparator = (line: string): boolean => {
  const cells = splitPipeTableCells(line)
  return cells.length >= 2 && cells.every(cell => /^:?-{3,}:?$/.test(cell))
}

const isPipeTableRow = (line: string): boolean => {
  const cells = splitPipeTableCells(line)
  return cells.length >= 2 && cells.some(cell => cell.length > 0) && !isPipeTableSeparator(line)
}

// Rewritten lines keep the row's indent: a table inside a list item is indented,
// and an unindented separator ends the list item, so the table showed as raw pipes.
const leadingIndent = (line: string): string => /^[ \t]*/.exec(line)?.[0] ?? ''

const pipeTableSeparatorFor = (line: string): string => {
  const cells = splitPipeTableCells(line)
  return `${leadingIndent(line)}| ${cells.map(() => '---').join(' | ')} |`
}

const pipeTableLineForCells = (cells: string[], indent = ''): string => `${indent}| ${cells.join(' | ')} |`

const isBlankPipeTableCell = (cell: string): boolean => cell.trim() === ''

const isLikelyContinuationPipeRow = (cells: string[]): boolean => {
  if (cells.length < 2) return false
  const nonEmptyCells = cells.filter(cell => cell.trim() !== '')
  if (nonEmptyCells.length !== 1) return false
  const nonEmptyIndex = cells.findIndex(cell => cell.trim() !== '')
  return nonEmptyIndex > 0 && cells.slice(0, nonEmptyIndex).every(isBlankPipeTableCell)
}

const mergeContinuationPipeRow = (previous: string[], continuation: string[]): string[] => {
  const nonEmptyIndex = continuation.findIndex(cell => cell.trim() !== '')
  if (nonEmptyIndex < 0 || nonEmptyIndex >= previous.length) return previous

  const merged = [...previous]
  const prior = merged[nonEmptyIndex].trim()
  const suffix = continuation[nonEmptyIndex].trim()
  merged[nonEmptyIndex] = prior ? `${prior} ${suffix}` : suffix
  return merged
}

const normalizePipeTableBlock = (rows: string[]): string[] => {
  if (rows.length < 2) return rows

  const output: string[] = []
  let sawHeaderSeparator = false

  for (const row of rows) {
    const cells = splitPipeTableCells(row)
    if (cells.length < 2) {
      output.push(row)
      continue
    }

    if (isPipeTableSeparator(row)) {
      if (!sawHeaderSeparator && output.length > 0) {
        output.push(pipeTableSeparatorFor(output[0]))
        sawHeaderSeparator = true
      }
      continue
    }

    if (sawHeaderSeparator && isLikelyContinuationPipeRow(cells) && output.length > 2) {
      const previousCells = splitPipeTableCells(output[output.length - 1])
      if (previousCells.length === cells.length) {
        output[output.length - 1] = pipeTableLineForCells(mergeContinuationPipeRow(previousCells, cells), leadingIndent(output[output.length - 1]))
        continue
      }
    }

    output.push(row)
  }

  return output
}

const isBoxTableBorderLine = (line: string): boolean => {
  const trimmed = line.trim()
  return /^[┌┬┐├┼┤└┴┘─]+$/.test(trimmed)
}

const splitBoxTableCells = (line: string): string[] => {
  const trimmed = line.trim()
  if (!trimmed.startsWith('│') || !trimmed.includes('│')) return []
  return trimmed
    .replace(/^│/, '')
    .replace(/│$/, '')
    .split('│')
    .map(cell => cell.trim())
}

const flushBoxTable = (output: string[], boxRows: string[][]) => {
  if (boxRows.length < 2 || boxRows[0].length < 1) {
    for (const row of boxRows) output.push(`│ ${row.join(' │ ')} │`)
    return
  }

  const header = boxRows[0]
  output.push(`| ${header.join(' | ')} |`)
  output.push(`| ${header.map(() => '---').join(' | ')} |`)
  for (const row of boxRows.slice(1)) {
    output.push(`| ${row.join(' | ')} |`)
  }
}

const normalizeBoxDrawingTables = (value: string): string => {
  const lines = value.split('\n')
  const output: string[] = []
  let inFence = false
  let boxRows: string[][] = []
  let sawBoxBorder = false

  const flush = () => {
    if (boxRows.length >= 2 || (boxRows.length > 0 && sawBoxBorder)) {
      flushBoxTable(output, boxRows)
    } else {
      for (const row of boxRows) output.push(`│ ${row.join(' │ ')} │`)
    }
    boxRows = []
    sawBoxBorder = false
  }

  for (const line of lines) {
    const trimmed = line.trim()
    const isFence = trimmed.startsWith('```') || trimmed.startsWith('~~~')

    if (isFence) {
      flush()
      inFence = !inFence
      output.push(line)
      continue
    }
    if (inFence) {
      output.push(line)
      continue
    }

    if (isBoxTableBorderLine(line)) {
      sawBoxBorder = true
      continue
    }

    const cells = splitBoxTableCells(line)
    if (cells.length >= 1) {
      boxRows.push(cells)
      continue
    }

    flush()
    output.push(line)
  }

  flush()
  return output.join('\n')
}

const normalizeLooseMarkdownTables = (value: string): string => {
  const lines = value.split('\n')
  const output: string[] = []
  let inFence = false
  let tableRows: string[] = []

  const flushTableRows = () => {
    if (tableRows.length > 0) {
      output.push(...normalizePipeTableBlock(tableRows))
      tableRows = []
    }
  }

  for (let i = 0; i < lines.length; i++) {
    const line = lines[i]
    const trimmed = line.trim()
    const isFence = trimmed.startsWith('```') || trimmed.startsWith('~~~')

    if (isFence) {
      flushTableRows()
      output.push(line)
      inFence = !inFence
      continue
    }
    if (inFence) {
      output.push(line)
      continue
    }

    if (!isPipeTableRow(line) && !isPipeTableSeparator(line)) {
      flushTableRows()
      output.push(line)
      continue
    }

    tableRows.push(line)

    const nextLine = lines[i + 1] || ''
    const previousOutputLine = tableRows[tableRows.length - 2] || ''
    if (
      isPipeTableRow(nextLine) &&
      !isPipeTableSeparator(nextLine) &&
      !isPipeTableSeparator(previousOutputLine)
    ) {
      tableRows.push(pipeTableSeparatorFor(line))
    }
  }

  flushTableRows()
  return output.join('\n')
}

export const normalizeMarkdownContent = (value: string): string => {
  if (!value) return ""

  let processed = value.replace(/(^|\n)---\n([a-zA-Z0-9_-]+:[\s\S]+?)\n---(\n|$)/g, '$1\n```tool-definition\n$2\n```\n$3')
  processed = normalizeBoxDrawingTables(processed)
  processed = normalizeLooseMarkdownTables(processed)
  processed = normalizeLooseNestedLists(processed)
  processed = normalizeSectionedFlatLists(processed)
  return processed
}

const normalizeLooseNestedLists = (value: string): string => {
  const lines = value.split('\n')
  const output: string[] = []
  let changed = false
  let inFence = false
  let pendingOrderedIndent: string | null = null

  for (const line of lines) {
    const trimmed = line.trim()
    const isFence = trimmed.startsWith('```') || trimmed.startsWith('~~~')

    if (isFence) {
      output.push(line)
      inFence = !inFence
      pendingOrderedIndent = null
      continue
    }
    if (inFence) {
      output.push(line)
      continue
    }

    const orderedMatch = /^(\s*)\d+[.)]\s+\S/.exec(line)
    if (orderedMatch) {
      output.push(line)
      pendingOrderedIndent = orderedMatch[1]
      continue
    }

    if (pendingOrderedIndent !== null && trimmed === '') {
      output.push(line)
      continue
    }

    const unorderedMatch = /^(\s*)[-*+]\s+\S/.exec(line)
    if (pendingOrderedIndent !== null && unorderedMatch && unorderedMatch[1].length <= pendingOrderedIndent.length) {
      output.push(`${pendingOrderedIndent}   ${line.trimStart()}`)
      changed = true
      continue
    }

    pendingOrderedIndent = null
    output.push(line)
  }

  return changed ? output.join('\n') : value
}

const sectionedFlatListLabels = new Set([
  'files',
  'folders',
  'directories',
  'root files',
  'root folders'
])

const normalizeSectionedFlatLists = (value: string): string => {
  const lines = value.split('\n')
  const output: string[] = []
  let changed = false
  let inFence = false

  for (let i = 0; i < lines.length; i++) {
    const line = lines[i]
    const trimmed = line.trim()
    if (trimmed.startsWith('```') || trimmed.startsWith('~~~')) {
      output.push(line)
      inFence = !inFence
      continue
    }
    if (inFence) {
      output.push(line)
      continue
    }

    const match = /^[-*]\s+(.+?)\s*$/.exec(line)
    if (!match) {
      output.push(line)
      continue
    }

    const label = match[1].replace(/:$/, '').trim()
    if (!sectionedFlatListLabels.has(label.toLowerCase())) {
      output.push(line)
      continue
    }

    let hasFollowingItem = false
    for (let j = i + 1; j < lines.length; j++) {
      if (!lines[j].trim()) break
      const nextMatch = /^[-*]\s+(.+?)\s*$/.exec(lines[j])
      if (!nextMatch) break
      const nextLabel = nextMatch[1].replace(/:$/, '').trim()
      if (!sectionedFlatListLabels.has(nextLabel.toLowerCase())) {
        hasFollowingItem = true
      }
      break
    }

    if (!hasFollowingItem) {
      output.push(line)
      continue
    }

    if (output.length > 0 && output[output.length - 1].trim() !== '') {
      output.push('')
    }
    output.push(`**${label}**`)
    output.push('')
    changed = true
  }

  return changed ? output.join('\n').replace(/\n{3,}/g, '\n\n') : value
}

const isLikelyRelativeWorkspaceFile = (href: string): boolean => {
  if (!href || href.startsWith('#') || href.startsWith('//') || hasExplicitUrlProtocol(href)) return false
  const path = stripLinkFragmentAndQuery(href).replace(/^\/+/, '')
  return new RegExp(`(?:^|/)\\.?[^/]+\\.(${linkableWorkspaceFileExtensionPattern})$`, 'i').test(path)
}

const normalizeWorkspacePathSegments = (path: string): string => {
  const output: string[] = []
  for (const segment of path.split('/')) {
    if (!segment || segment === '.') continue
    if (segment === '..') {
      output.pop()
      continue
    }
    output.push(segment)
  }
  return output.join('/')
}

const getParentPath = (path: string): string => {
  const normalized = path.replace(/\/+$/, '')
  const slashIndex = normalized.lastIndexOf('/')
  return slashIndex === -1 ? '' : normalized.slice(0, slashIndex)
}

const cleanToWorkspaceRelativePath = (path: string): string => {
  const normalizedPath = path.replace(/\\/g, '/')
  const prefixes = ['Workflow/', 'skills/', 'Chats/', 'Downloads/', 'knowledgebase/', '_users/', 'learnings/']
  // Slice from the EARLIEST-occurring prefix, not the first one in the list.
  // A list-order match would truncate "_users/bob/Chats/x.md" to "Chats/x.md"
  // (dropping the user scope) because "Chats/" is checked before "_users/".
  // Picking the smallest index keeps the outermost workspace root intact.
  let earliestIndex = -1
  for (const prefix of prefixes) {
    const index = normalizedPath.indexOf(prefix)
    if (index !== -1 && (earliestIndex === -1 || index < earliestIndex)) {
      earliestIndex = index
    }
  }
  return earliestIndex === -1 ? normalizedPath : normalizedPath.slice(earliestIndex)
}

const resolveRelativeWorkspacePath = (href: string, basePath: string): string => {
  const cleanedHref = safeDecodeURIComponent(stripLinkFragmentAndQuery(href)).replace(/^\/+/, '')
  const baseDir = getParentPath(basePath)
  const resolved = normalizeWorkspacePathSegments(baseDir ? `${baseDir}/${cleanedHref}` : cleanedHref)
  return cleanToWorkspaceRelativePath(resolved)
}

const ToolDefinition: React.FC<{ content: string }> = ({ content }) => {
  const lines = content.split('\n').filter(line => line.trim() !== '')
  const data: Record<string, string> = {}
  
  lines.forEach(line => {
    const colonIndex = line.indexOf(':')
    if (colonIndex !== -1) {
      const key = line.slice(0, colonIndex).trim()
      let value = line.slice(colonIndex + 1).trim()
      // Remove quotes if present
      if (value.startsWith('"') && value.endsWith('"')) {
        value = value.slice(1, -1)
      }
      data[key] = value
    }
  })

  return (
    <div className="bg-gray-50 dark:bg-gray-800 border border-gray-200 dark:border-gray-700 rounded-lg p-4 my-4 shadow-sm">
      <div className="font-semibold text-gray-900 dark:text-gray-100 mb-2 border-b border-gray-200 dark:border-gray-700 pb-2 flex items-center gap-2">
        <svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" className="text-blue-500">
          <path d="M14.7 6.3a1 1 0 0 0 0 1.4l1.6 1.6a1 1 0 0 0 1.4 0l3.77-3.77a6 6 0 0 1-7.94 7.94l-6.91 6.91a2.12 2.12 0 0 1-3-3l6.91-6.91a6 6 0 0 1 7.94-7.94l-3.76 3.76z"></path>
        </svg>
        Tool Definition
      </div>
      <div className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-2 text-sm">
        {Object.entries(data).map(([key, value]) => (
          <React.Fragment key={key}>
            <div className="font-medium text-gray-700 dark:text-gray-300 capitalize text-right self-start whitespace-nowrap">
              {key.replace(/-/g, ' ')}:
            </div>
            <div className="text-gray-900 dark:text-gray-100 font-mono text-xs bg-white dark:bg-gray-900 px-2 py-0.5 rounded border border-gray-200 dark:border-gray-700 break-all">
              {value || <span className="text-gray-400 italic">None</span>}
            </div>
          </React.Fragment>
        ))}
      </div>
    </div>
  )
}

const UNSAFE_SVG_TAGS = new Set([
  'script', 'iframe', 'object', 'embed', 'applet', 'base', 'meta', 'link',
  'form', 'input', 'button', 'textarea', 'select', 'audio', 'video', 'source',
])
const SVG_URL_ATTRS = new Set(['href', 'xlink:href', 'src', 'action', 'formaction', 'poster'])

function isUnsafeSvgUrl(value: string): boolean {
  // Strip ASCII whitespace and control characters before scheme check.
  const normalized = value.replace(/[\u0000-\u0020]+/g, '').toLowerCase()
  if (!normalized || normalized.startsWith('#')) return false
  return normalized.startsWith('javascript:')
    || normalized.startsWith('vbscript:')
    || normalized.startsWith('data:')
}

function isUnsafeSvgStyle(value: string): boolean {
  const normalized = value.replace(/\/\*[\s\S]*?\*\//g, '').toLowerCase()
  if (normalized.includes('expression(') || normalized.includes('javascript:') || normalized.includes('vbscript:')) {
    return true
  }
  // Allow only in-document fragment url(#...) references inside inline SVG styles.
  const urlMatches = normalized.match(/url\s*\(([^)]*)\)/g)
  if (urlMatches) {
    for (const match of urlMatches) {
      const inner = match.slice(match.indexOf('(') + 1, -1).trim().replace(/^['"]|['"]$/g, '')
      if (!inner.startsWith('#')) return true
    }
  }
  return false
}

/** Defense-in-depth sanitizer for rendered Mermaid SVGs before dangerouslySetInnerHTML. */
export function sanitizeMermaidSvg(rawSvg: string): string {
  if (!rawSvg || typeof DOMParser === 'undefined') return ''
  try {
    const parser = new DOMParser()
    const doc = parser.parseFromString(rawSvg, 'image/svg+xml')
    if (doc.querySelector('parsererror')) return ''
    const root = doc.documentElement
    if (!root || root.tagName.toLowerCase() !== 'svg') return ''

    const stack: Element[] = [root]
    while (stack.length > 0) {
      const el = stack.pop()!
      if (UNSAFE_SVG_TAGS.has(el.tagName.toLowerCase())) {
        el.remove()
        continue
      }
      for (const attr of Array.from(el.attributes)) {
        const name = attr.name.toLowerCase()
        if (name.startsWith('on')) {
          el.removeAttribute(attr.name)
          continue
        }
        if (SVG_URL_ATTRS.has(name) && isUnsafeSvgUrl(attr.value)) {
          el.removeAttribute(attr.name)
          continue
        }
        if (name === 'style' && isUnsafeSvgStyle(attr.value)) {
          el.removeAttribute(attr.name)
        }
      }
      for (let i = el.children.length - 1; i >= 0; i--) {
        stack.push(el.children[i])
      }
    }
    return new XMLSerializer().serializeToString(root)
  } catch {
    return ''
  }
}

let mermaidCounter = 0

export const MermaidDiagram: React.FC<{ content: string }> = ({ content }) => {
  const containerRef = useRef<HTMLDivElement>(null)
  const [svg, setSvg] = useState<string>('')
  const [error, setError] = useState<string>('')
  const idRef = useRef(`mermaid-${Date.now()}-${mermaidCounter++}`)

  useEffect(() => {
    let cancelled = false
    const renderDiagram = async () => {
      try {
        const mermaid = await loadMermaid()
        if (cancelled) return
        // Re-init theme on each render to pick up dark mode changes
        const isDark = document.documentElement.classList.contains('dark') ||
                       document.documentElement.classList.contains('dark-plus')
        mermaid.initialize({
          startOnLoad: false,
          // PLAT-746: keep parse/draw failures in our inline fallback, not document.body.
          suppressErrorRendering: true,
          theme: isDark ? 'dark' : 'default',
          securityLevel: 'strict',
        })
        const { svg: renderedSvg } = await mermaid.render(idRef.current, content)
        if (cancelled) return
        const cleanSvg = sanitizeMermaidSvg(renderedSvg)
        if (!cleanSvg) {
          setError('Mermaid diagram output was rejected by the SVG sanitizer')
          setSvg('')
          return
        }
        setSvg(cleanSvg)
        setError('')
      } catch (err) {
        if (cancelled) return
        setError(err instanceof Error ? err.message : 'Failed to render mermaid diagram')
        setSvg('')
      }
    }
    void renderDiagram()
    return () => { cancelled = true }
  }, [content])

  if (error) {
    return (
      <div className="my-4 p-4 border border-red-300 dark:border-red-700 rounded-lg bg-red-50 dark:bg-red-900/20">
        <div className="text-xs text-red-600 dark:text-red-400 mb-2 font-medium">Mermaid diagram error</div>
        <pre className="text-xs text-red-500 dark:text-red-400 whitespace-pre-wrap">{error}</pre>
        <details className="mt-2">
          <summary className="text-xs text-gray-500 cursor-pointer">Show source</summary>
          <pre className="mt-1 text-xs text-gray-600 dark:text-gray-400 whitespace-pre-wrap">{content}</pre>
        </details>
      </div>
    )
  }

  if (!svg) {
    return (
      <div className="my-4 p-4 border border-gray-200 dark:border-gray-700 rounded-lg bg-gray-50 dark:bg-gray-800 text-center text-sm text-gray-500">
        Rendering diagram...
      </div>
    )
  }

  return (
    <div
      ref={containerRef}
      className="my-4 p-4 border border-gray-200 dark:border-gray-700 rounded-lg bg-white dark:bg-gray-900 overflow-x-auto"
      dangerouslySetInnerHTML={{ __html: svg }}
    />
  )
}

const MarkdownRendererImpl: React.FC<MarkdownRendererProps> = ({
  content,
  className = "",
  maxHeight = "none",
  showScrollbar = false,
  disablePathLinking = false,
  untrustedContent = false,
  compactImages = false,
  copyableCode = false,
  chatElements = false,
  chatElementStream,
  basePath,
  onLinkClick,
  workspaceLinkHref,
  onWorkspaceLinkResolve,
  onWorkspaceLinkClick,
  renderEmbeddedWidget
}) => {
  const conversationImageRoot = React.useContext(ConversationImageRoot)
  const chatFileScope = React.useContext(ChatFilePaths)
  const brainProjectId = React.useContext(BrainCitationProjectContext)
  const brainCitationsEnabled = useHasBrainCitationOpener(!untrustedContent ? brainProjectId : undefined)
  const scopedChatFiles = !!chatFileScope && chatElements && !disablePathLinking && !untrustedContent
  const containerClasses = `prose prose-sm max-w-none dark:prose-invert ${className}`
  const scrollClasses = showScrollbar ? 'overflow-y-auto overflow-x-auto min-w-0' : ""
  const containerStyle = showScrollbar && maxHeight !== 'none'
    ? { maxHeight }
    : undefined

  const highlightFile = useWorkspaceStore(state => state.highlightFile)
  const expandFoldersForFile = useWorkspaceStore(state => state.expandFoldersForFile)
  const setSelectedFile = useWorkspaceStore(state => state.setSelectedFile)
  const setShowFileContent = useWorkspaceStore(state => state.setShowFileContent)
  const setFileContent = useWorkspaceStore(state => state.setFileContent)
  const setLoadingFileContent = useWorkspaceStore(state => state.setLoadingFileContent)
  const setBinaryFileData = useWorkspaceStore(state => state.setBinaryFileData)
  const setWorkspaceMinimized = useAppStore(state => state.setWorkspaceMinimized)

  const getActiveWorkflowFolderPath = useCallback((): string | null => {
    const modeCategory = useModeStore.getState().selectedModeCategory
    if (modeCategory !== 'workflow') return null

    const activePreset = useGlobalPresetStore.getState().getActivePreset('workflow')
    const folderFilepath = activePreset?.selectedFolder?.filepath
    if (!folderFilepath) return null

    const parts = folderFilepath.split('/').filter(Boolean)
    const lastPart = parts[parts.length - 1]
    const isFile = lastPart?.includes('.')
    const folderPath = isFile && parts.length > 1 ? parts.slice(0, -1).join('/') : parts.join('/')
    return cleanToWorkspaceRelativePath(folderPath)
  }, [])

  const getWorkspaceDisplayPath = useCallback((filepath: string): string => {
    const workflowFolderPath = getActiveWorkflowFolderPath()
    if (!workflowFolderPath) return filepath

    const normalizedFilepath = filepath.replace(/^\/+|\/+$/g, '')
    const normalizedWorkflowFolderPath = workflowFolderPath.replace(/^\/+|\/+$/g, '')

    if (normalizedFilepath === normalizedWorkflowFolderPath) {
      const parts = normalizedWorkflowFolderPath.split('/').filter(Boolean)
      return parts[parts.length - 1] || filepath
    }

    if (normalizedFilepath.startsWith(`${normalizedWorkflowFolderPath}/`)) {
      return normalizedFilepath.slice(normalizedWorkflowFolderPath.length + 1)
    }

    return filepath
  }, [getActiveWorkflowFolderPath])

  const resolveWorkspaceHref = useCallback((href?: string | null): { filepath: string; displayPath: string } | null => {
    if (!href) return null

    const sameOriginUrl = (() => {
      if (typeof window === 'undefined') return null
      try {
        const url = new URL(href, window.location.href)
        return url.origin === window.location.origin ? url : null
      } catch {
        return null
      }
    })()

    if (href.startsWith('#workspace/')) {
      const filepath = safeDecodeURIComponent(href.replace('#workspace/', ''))
      return { filepath, displayPath: getWorkspaceDisplayPath(filepath) }
    }

    if (sameOriginUrl?.hash.startsWith('#workspace/')) {
      const filepath = safeDecodeURIComponent(sameOriginUrl.hash.replace('#workspace/', ''))
      return { filepath, displayPath: getWorkspaceDisplayPath(filepath) }
    }

    // Agents often print the absolute disk path of a workspace file
    // (/Users/me/.../workspace-docs/Workflow/example/runs/iteration-1/run_metadata.json). Open it as the
    // workspace file it is instead of showing dead text; access is still decided
    // by the workspace API when the file is opened.
    const absoluteDocsPath = /^\/(?:[^?#]*\/)?workspace-docs\/([^?#]+)/.exec(safeDecodeURIComponent(href.trim()))
    if (absoluteDocsPath) {
      const filepath = absoluteDocsPath[1]
      return { filepath, displayPath: getWorkspaceDisplayPath(filepath) }
    }

    const strippedHref = safeDecodeURIComponent(stripLinkFragmentAndQuery(href).trim()).replace(/^\/+/, '')
    if (!strippedHref || strippedHref.startsWith('#') || strippedHref.startsWith('//') || hasExplicitUrlProtocol(strippedHref)) {
      const sameOriginPath = sameOriginUrl
        ? safeDecodeURIComponent(sameOriginUrl.pathname.replace(/^\/+/, ''))
        : ''

      if (!basePath || !sameOriginPath || !isLikelyRelativeWorkspaceFile(sameOriginPath)) {
        return null
      }

      const filepath = resolveRelativeWorkspacePath(sameOriginPath, basePath)
      return { filepath, displayPath: getWorkspaceDisplayPath(filepath) }
    }

    if (hasWorkspacePrefix(strippedHref)) {
      return { filepath: strippedHref, displayPath: getWorkspaceDisplayPath(strippedHref) }
    }

    if (basePath && isLikelyRelativeWorkspaceFile(strippedHref)) {
      const filepath = resolveRelativeWorkspacePath(strippedHref, basePath)
      return { filepath, displayPath: getWorkspaceDisplayPath(filepath) }
    }

    return null
  }, [basePath, getWorkspaceDisplayPath])

  // Standard file opening logic — mirrors Workspace.tsx handleFileClick
  const handleWorkspaceLink = useCallback(async (filepath: string, displayPathOverride?: string) => {
    try {
      // In workflow mode, paths like "knowledgebase/..." are adjusted (prefix stripped).
      // We need to prepend the workflow folder path for the API call.
      const isStandardPath = workspaceStandardPrefixes.some(p => filepath.startsWith(p))
      let resolvedPath = filepath

      if (!isStandardPath) {
        const workflowFolderPath = getActiveWorkflowFolderPath()
        if (workflowFolderPath) {
          resolvedPath = `${workflowFolderPath}/${filepath}`
        }
      }

      // displayPath is what the workspace tree uses (adjusted path without workflow prefix)
      // resolvedPath is the full path for API calls
      const displayPath = displayPathOverride || getWorkspaceDisplayPath(resolvedPath)

      // 1. Ensure workspace is visible. On the main surface the viewer lives
      //    in the workspace pane's Files view, so bring that view up (this
      //    also un-minimizes the workspace). Other surfaces (Video Studio)
      //    mount the full-viewport overlay and only need the workspace open.
      setWorkspaceMinimized(false)
      if (useProductSurfaceStore.getState().productSurface === 'agentworks') {
        // Close the Schedules page so the file opens where the user can see it.
        useAppStore.getState().setShowSchedulesOverview(false)
        useWorkflowStore.getState().openWorkspaceView('files')
      }

      // 2. Expand folders and highlight in explorer (use display path for tree navigation)
      expandFoldersForFile(displayPath)
      highlightFile(displayPath)

      // Use the same authorized loader as Files (including media and paged text).
      await openWorkspaceFile(resolvedPath)
      onLinkClick?.(resolvedPath)

    } catch (error) {
      console.error('[MarkdownRenderer] Failed to open workspace link:', error)
    } finally {
      setLoadingFileContent(false)
    }
  }, [
    expandFoldersForFile,
    getActiveWorkflowFolderPath,
    getWorkspaceDisplayPath,
    highlightFile,
    setBinaryFileData,
    setFileContent,
    setLoadingFileContent,
    setSelectedFile,
    setShowFileContent,
    setWorkspaceMinimized,
    onLinkClick,
  ])

  const resolveWorkspaceTargetForView = useCallback((href?: string | null): { filepath: string; displayPath: string } | null => {
    const workspaceTarget = resolveWorkspaceHref(href)
    if (!workspaceTarget) return null
    return onWorkspaceLinkResolve?.(workspaceTarget.filepath, workspaceTarget.displayPath) || workspaceTarget
  }, [onWorkspaceLinkResolve, resolveWorkspaceHref])

  const openResolvedWorkspaceTarget = useCallback((workspaceTarget: { filepath: string; displayPath: string }) => {
    const handled = onWorkspaceLinkClick?.(workspaceTarget.filepath, workspaceTarget.displayPath)
    if (handled === true) return
    handleWorkspaceLink(workspaceTarget.filepath, workspaceTarget.displayPath)
  }, [handleWorkspaceLink, onWorkspaceLinkClick])

  const activeMacProjectId = useChatStore(state => {
    const activeTab = state.activeTabId ? state.chatTabs[state.activeTabId] : undefined
    return activeTab?.metadata?.agentProfileChatLocation === 'mac' ? activeTab.metadata.agentProfileProjectId : undefined
  })
  // Whose chat this is, when it is a teammate's: their Artifact links open the Team's copies.
  const teammateName = useChatStore(state => {
    const metadata = state.activeTabId ? state.chatTabs[state.activeTabId]?.metadata : undefined
    return metadata?.agentProfileTabCanWrite === false ? metadata.agentProfileTabOwnerName || 'the person who made it' : undefined
  })
  const handleMarkdownClickCapture = useCallback((event: React.MouseEvent<HTMLDivElement>) => {
    const target = event.target
    if (!(target instanceof Element)) return

    const anchor = target.closest('a')
    if (!anchor) return

    const href = anchor.getAttribute('href') || anchor.href
    const workspaceTarget = resolveWorkspaceTargetForView(href)
    if (!workspaceTarget) return

    event.preventDefault()
    event.stopPropagation()
    openResolvedWorkspaceTarget(workspaceTarget)
  }, [openResolvedWorkspaceTarget, resolveWorkspaceTargetForView])

  const processedContent = React.useMemo(() => {
    if (!content) return ""
    // The summary and next-steps block shows as a card above the message box, never as text (nextSteps.ts).
    let processed = normalizeMarkdownContent(stripNextSteps(content))

    // 2. Auto-link workspace paths (skip when disablePathLinking is true)
    if (disablePathLinking || scopedChatFiles) return processed
    // Regex matches paths starting with specific prefixes: Chats/, Downloads/, Workflow/, skills/
    // Optionally matches surrounding backticks to unwrap them
    // CRITICAL FIX: We must handle paths wrapped in backticks (e.g., `Chats/foo.md`) because LLMs often format them as code.
    // The regex captures:
    // Group 1: Optional opening backtick
    // Group 2: The actual path (starting with allowed prefixes)
    // \1: Matches the closing backtick if Group 1 matched (ensuring balanced quotes)
    const pathRegex = /(`?)\b((?:_users\/[\w.-]+\/(?:Chats|memories)|Chats|Downloads|Workflow|skills|knowledgebase|learnings)\/(?:[\w\-./]+(?:[ ]+[\w\-./]+)*\.\w+|[\w\-./]+))\1/g
    
    // Replace with custom link protocol "#workspace/" to avoid sanitization issues
    // CHALLENGE 1: ReactMarkdown sanitizes unknown protocols like "workspace://", stripping the href.
    // SOLUTION: Use "#workspace/" (hash-based) which is always allowed, then intercept it in the <a> tag renderer.
    // CHALLENGE 2: `replace` callback arguments in arrow functions vs `arguments` object.
    // SOLUTION: Use explicit `...args` rest parameter to reliably capture `offset` and `string` regardless of capture groups.
    processed = processed.replace(pathRegex, (match, backtick, path, ...args) => {
      try {
        // args contains [offset, string] because we have 2 capture groups
        let str = args[args.length - 1] as string
        let offset = args[args.length - 2] as number
        
        // Fallback for weird argument passing
        if (typeof str !== 'string') {
           const foundStr = args.find(a => typeof a === 'string')
           if (foundStr) str = foundStr
        }
        if (typeof offset !== 'number') {
           const foundOffset = args.find(a => typeof a === 'number')
           if (foundOffset !== undefined) offset = foundOffset
        }

        if (typeof str !== 'string' || typeof offset !== 'number') {
           console.error('[MarkdownWorkspace] Invalid args in replace callback:', args)
           return match
        }
        
        const before = str.substring(Math.max(0, offset - 1), offset)
        const after = str.substring(offset + match.length, offset + match.length + 1)
        
        // If capture group 1 (backtick) is present, we are unwrapping a `path` span, so proceed.
        // If capture group 1 is empty, check if we are inside a code span or other formatting.
        if (!backtick) {
           // Skip if path is inside an inline code span: count backticks before this offset.
           // An odd count means the path is inside an open backtick span (e.g. `cat skills/foo.md`).
           // Fenced blocks (``` ... ```) contribute 3 backticks each — this heuristic handles both.
           const backticksBefore = (str.substring(0, offset).match(/`/g) || []).length
           if (backticksBefore % 2 === 1) {
             return match
           }
           if (before === '`' || before === '[' || before === '(' || before === '*' || before === '/' || after === ']' || after === '`' || after === '*') {
             return match
           }
        }
        
        // Handle trailing punctuation and spaces from the PATH (capture group 2)
        let cleanPath = path
        let suffix = ''
        
        // Trim trailing spaces, dots, commas, semi-colons
        const trimmed = cleanPath.replace(/[.,; ]+$/, '')
        if (trimmed !== cleanPath) {
           suffix = cleanPath.substring(trimmed.length)
           cleanPath = trimmed
        }
        
        // Use hash-based link to avoid protocol sanitization issues
        const result = `[${cleanPath}](#workspace/${encodeURIComponent(cleanPath)})${suffix}`
        return result
      } catch (err) {
        console.error('[MarkdownWorkspace] Error in regex replace:', err)
        return match
      }
    })

    if (basePath) {
      const relativeFileRegex = new RegExp(
        `(\`?)\\b((?:\\.{1,2}/)?(?:[\\w.-]+/)*[\\w.-]+\\.(${linkableWorkspaceFileExtensionPattern}))\\1`,
        'gi'
      )

      processed = processed.replace(relativeFileRegex, (match, backtick, path, _extension, ...args) => {
        try {
          let str = args[args.length - 1] as string
          let offset = args[args.length - 2] as number

          if (typeof str !== 'string') {
            const foundStr = args.find(a => typeof a === 'string')
            if (foundStr) str = foundStr
          }
          if (typeof offset !== 'number') {
            const foundOffset = args.find(a => typeof a === 'number')
            if (foundOffset !== undefined) offset = foundOffset
          }
          if (typeof str !== 'string' || typeof offset !== 'number') return match

          const before = str.substring(Math.max(0, offset - 1), offset)
          const after = str.substring(offset + match.length, offset + match.length + 1)
          const linePrefix = str.substring(str.lastIndexOf('\n', offset - 1) + 1, offset)
          const lastOpenParen = linePrefix.lastIndexOf('(')
          const lastCloseParen = linePrefix.lastIndexOf(')')
          const insideMarkdownLinkDestination =
            lastOpenParen > lastCloseParen && linePrefix.slice(0, lastOpenParen).endsWith(']')

          if (!backtick) {
            const backticksBefore = (str.substring(0, offset).match(/`/g) || []).length
            if (backticksBefore % 2 === 1) return match
            if (
              insideMarkdownLinkDestination ||
              linePrefix.includes('#workspace/') ||
              before === '[' ||
              before === '(' ||
              before === '/' ||
              before === '#' ||
              before === ':' ||
              before === '@' ||
              before === '%' ||
              after === ']' ||
              after === ')'
            ) {
              return match
            }
          }

          if (hasWorkspacePrefix(path) || hasExplicitUrlProtocol(path)) return match

          let cleanPath = path
          let suffix = ''
          const trimmed = cleanPath.replace(/[.,; ]+$/, '')
          if (trimmed !== cleanPath) {
            suffix = cleanPath.substring(trimmed.length)
            cleanPath = trimmed
          }

          return `[${cleanPath}](#workspace/${encodeURIComponent(resolveRelativeWorkspacePath(cleanPath, basePath))})${suffix}`
        } catch (err) {
          console.error('[MarkdownWorkspace] Error in relative path replace:', err)
          return match
        }
      })
    }
    
    return processed
  }, [basePath, content, disablePathLinking, scopedChatFiles])

  const renderPre = useCallback(({ children, node }: { children?: React.ReactNode; node?: { position?: { start?: { offset?: number } } } }) => {
    const codeClass = React.isValidElement<{ className?: string }>(children) ? children.props.className ?? '' : ''
    const text = codeBlockText(children).replace(/\n$/, '')
    // A coding program's plan, marked by the server (#3711): one folded line; the whole plan opens in the pane.
    if (codeClass.split(/\s+/).includes('language-agentworks-plan')) return <PlanLine plan={text} />
    if (chatElements && codeClass.split(/\s+/).includes('language-chat-ui')) {
      return <ChatElementBlock source={text} disclosureKey={node?.position?.start?.offset} stream={chatElementStream} renderMarkdown={body => (
        <MarkdownRenderer content={body} className={className} untrustedContent={untrustedContent}
          disablePathLinking={disablePathLinking} compactImages={compactImages} copyableCode={copyableCode}
          basePath={basePath} onLinkClick={onLinkClick} workspaceLinkHref={workspaceLinkHref}
          onWorkspaceLinkResolve={onWorkspaceLinkResolve} onWorkspaceLinkClick={onWorkspaceLinkClick} />
      )} />
    }
    // Pre tag is handled by the code component above
    // This is a fallback for any pre tags that don't contain code
    const block = (
      <pre className="bg-gray-100 dark:bg-gray-800 p-2 rounded text-xs font-mono overflow-x-auto break-all min-w-0">
        {children}
      </pre>
    )
    if (!copyableCode) return block
    // Diagrams, widgets and tool definitions are not commands to copy.
    if (!text.trim() || /language-(mermaid|report-widget|tool-definition)/.test(codeClass)) return block
    return <div className="relative min-w-0">{block}<CodeCopyButton text={text} /></div>
  }, [chatElements, chatElementStream, className, untrustedContent, disablePathLinking, compactImages, copyableCode, basePath, onLinkClick, workspaceLinkHref, onWorkspaceLinkResolve, onWorkspaceLinkClick])

  const remarkPlugins = scopedChatFiles && !chatElementStream ? MARKDOWN_REMARK_WITH_FILES : MARKDOWN_REMARK_BASE

  const markdownComponents = useMemo(() => ({
    ...MARKDOWN_STATIC_COMPONENTS,
    pre: renderPre,
    ...(scopedChatFiles ? { span: ChatFilePathSpan } : {}),
    p: ({ node, children }: { node?: { children: Array<{ type: string; tagName?: string; value?: string }> }; children?: React.ReactNode }) => {
      const imageCount = node?.children.filter(child => child.type === 'element' && child.tagName === 'img').length ?? 0
      const gallery = !untrustedContent && imageCount > 1 && node?.children.every(child =>
        child.type === 'element' && child.tagName === 'img' || child.type === 'text' && !(child.value ?? '').trim())
      return gallery
        ? <p role="group" aria-label={`Image gallery · ${imageCount} images`} data-image-gallery className={`not-prose my-3 grid max-w-3xl grid-cols-2 items-start gap-3 [&_img]:!my-0 [&_img]:max-h-48 ${imageCount > 2 ? 'sm:grid-cols-3' : ''}`}>{children}</p>
        : <p className="mb-2 last:mb-0 text-sm leading-6 text-foreground/85 break-words overflow-wrap-anywhere">{children}</p>
    },
    code: ({ className, children, inline, ...props }: React.HTMLAttributes<HTMLElement> & { inline?: boolean }) => {
      const match = /language-(\w+)/.exec(className || '')
      const isInline = typeof inline === 'boolean' ? inline : false

      // ```report-widget — embed a live report widget from a JSON spec.
      // Only active when the report viewer passes renderEmbeddedWidget;
      // otherwise it falls through to normal code rendering.
      if (!isInline && match && match[1] === 'report-widget' && renderEmbeddedWidget) {
        const raw = String(children).replace(/\n$/, '')
        try {
          const spec = JSON.parse(raw)
          return <div className="my-3">{renderEmbeddedWidget(spec)}</div>
        } catch {
          return (
            <pre className="my-3 rounded-lg border border-amber-300/50 bg-amber-50 px-3 py-2 text-xs text-amber-700 dark:border-amber-500/30 dark:bg-amber-950/30 dark:text-amber-400">
              Invalid report-widget JSON:{'\n'}{raw}
            </pre>
          )
        }
      }

      if (!isInline && match && match[1] === 'tool-definition') {
        return <ToolDefinition content={String(children).replace(/\n$/, '')} />
      }

      if (!isInline && match && match[1] === 'mermaid' && !untrustedContent) {
        return <MermaidDiagram content={String(children).replace(/\n$/, '')} />
      }

      // A code path in a reply (`src/app/main.go:42`) opens that file at the line in Files, where a
      // screen can open project files (the Crew surface registers one); elsewhere it stays plain code.
      const inlineText = typeof children === 'string' ? children : Array.isArray(children) && children.length === 1 && typeof children[0] === 'string' ? children[0] : null
      const codeRef = !match && !scopedChatFiles && !disablePathLinking && !untrustedContent && inlineText && !inlineText.includes('\n') && projectFileLinksEnabled() ? parseCodeRef(inlineText) : null
      if (codeRef) {
        return (
          <a href="#" title={`Open ${codeRef.path}${codeRef.line ? ` at line ${codeRef.line}` : ''}`} className="no-underline hover:underline" onClick={event => { event.preventDefault(); event.stopPropagation(); requestOpenProjectFile(codeRef) }}>
            <code className="bg-muted/70 px-1 py-0.5 rounded text-xs font-mono break-words text-primary cursor-pointer" {...props}>{children}</code>
          </a>
        )
      }

      // For inline code, use simple styling (break-words keeps short IDs/SHAs intact instead of splitting mid-word, #5805).
      // Keep text-foreground/80 (not text-primary, which carries !important in index.css) so inline code stays quiet and themeable (#7201).
      if (isInline || !match) {
        return (
          <code className="bg-muted/70 px-1 py-0.5 rounded text-xs font-mono break-words text-foreground/80" {...props}>
            {children}
          </code>
        )
      }

      // For code blocks, use SyntaxHighlighter
      const language = match[1]
      const codeString = String(children).replace(/\n$/, '')

      if (['text', 'txt', 'plain', 'plaintext', 'terminal'].includes(language.toLowerCase())) {
        return (
          <pre className="my-3 max-w-full overflow-x-auto whitespace-pre-wrap break-words text-xs leading-5 text-gray-700 dark:text-gray-300">
            {codeString}
          </pre>
        )
      }

      // Detect dark mode
      const isDark = document.documentElement.classList.contains('dark') ||
                    document.documentElement.classList.contains('dark-plus')

      return (
        <div className="my-4 min-w-0 max-w-full overflow-x-auto rounded-lg border [border-color:var(--aw-code-block-border,hsl(var(--border)))] shadow-sm">
          <Suspense
            fallback={(
              <pre className="m-0 overflow-x-auto p-4 text-xs leading-6 text-gray-700 dark:text-gray-300">
                {codeString}
              </pre>
            )}
          >
            <SyntaxHighlightedCode code={codeString} language={language} isDark={isDark} />
          </Suspense>
        </div>
      )
    },
    a: ({ href, children }: { href?: string; children?: React.ReactNode }) => {
      const brainCitation = !untrustedContent && brainProjectId && brainCitationsEnabled
        ? parseBrainCitationHref(href)
        : null
      if (brainCitation && brainProjectId) {
        const citationHref = formatBrainCitationHref(brainCitation) || '#'
        const citationTitle = brainCitation.path
          ? `Open ${brainCitation.repo} · ${brainCitation.path} in Brain`
          : `Open ${brainCitation.repo} in Brain`
        return (
          <a
            href={citationHref}
            data-testid="brain-citation-link"
            data-brain-repo={brainCitation.repo}
            data-brain-path={brainCitation.path || undefined}
            title={citationTitle}
            onClick={(e) => {
              e.preventDefault()
              e.stopPropagation()
              requestOpenBrainCitation(brainProjectId, brainCitation)
            }}
            className="inline-flex max-w-full items-center gap-1 rounded-md border border-border bg-muted/40 px-1.5 py-0.5 align-baseline text-[0.9em] font-medium text-foreground no-underline hover:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            <BookOpen aria-hidden="true" className="h-3 w-3 shrink-0 text-muted-foreground" />
            <span className="truncate">{children}</span>
          </a>
        )
      }
      const workspaceTarget = untrustedContent ? null : resolveWorkspaceTargetForView(href)
      const externalHref = resolveSafeExternalHref(href)

      if (workspaceTarget) {
        if (workspaceLinkHref) return <a href={workspaceLinkHref(workspaceTarget.filepath)} className="text-blue-600 dark:text-blue-400 underline">{children}</a>
        return (
          <a
            href={`#workspace/${encodeURIComponent(workspaceTarget.displayPath)}`}
            onClick={(e) => {
              e.preventDefault()
              e.stopPropagation()
              openResolvedWorkspaceTarget(workspaceTarget)
            }}
            style={{ pointerEvents: 'auto', cursor: 'pointer' }}
            className="text-purple-600 dark:text-purple-400 hover:text-purple-800 dark:hover:text-purple-300 underline cursor-pointer break-words overflow-wrap-anywhere font-medium transition-colors"
            title={`Open ${workspaceTarget.filepath} in workspace`}
          >
            {children}
          </a>
        )
      }
      if (!externalHref) {
        return (
          <span
            className="text-gray-600 dark:text-gray-300 break-words overflow-wrap-anywhere"
            title={href ? `Unsupported link: ${href}` : undefined}
          >
            {children}
          </span>
        )
      }
      const macDashTarget = !untrustedContent && !teammateName ? macRelayedDashboardLink(externalHref, activeMacProjectId) : null
      const teamLink = macDashTarget ? null : teammateArtifactLink(externalHref, teammateName)
      const ownLink = !untrustedContent && !macDashTarget ? dashboardWorkspaceLink(externalHref) : null
      const isDashboardLink = Boolean(ownLink || macDashTarget || teamLink)
      const shareCode = ownLink && !teamLink && 'code' in ownLink ? ownLink.code : ''
      const resolvedHref = macDashTarget && typeof window !== 'undefined' ? `${window.location.origin}${macDashTarget.path}` : teamLink ?? externalHref
      return (<>
        <a
          href={resolvedHref}
          target="_blank"
          rel="noopener noreferrer"
          onClick={(e) => {
            if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return
            // On phones (especially iOS Home Screen PWAs), window.open('_blank') kicks out to an unauthenticated
            // Safari view; open same-origin or Mac-relayed dashboard/artifact links in-app instead so auth and Back work.
            if (isDashboardLink && typeof window !== 'undefined' && typeof window.matchMedia === 'function' && window.matchMedia('(max-width: 767px)').matches) {
              try {
                const dest = new URL(resolvedHref, window.location.href)
                if (dest.origin === window.location.origin) {
                  e.preventDefault()
                  e.stopPropagation()
                  const nextPath = `${dest.pathname}${dest.search}${dest.hash}`
                  if (`${window.location.pathname}${window.location.search}${window.location.hash}` !== nextPath) {
                    window.history.pushState({}, '', nextPath)
                  }
                  window.dispatchEvent(new PopStateEvent('popstate'))
                  return
                }
              } catch { /* fall through to external open */ }
            }
            if (openExternalHref(resolvedHref)) {
              e.preventDefault()
              e.stopPropagation()
            }
          }}
          // A dashboard or artifact link reads as something to open, not a raw URL (PLAT-750).
          className={isDashboardLink
            ? 'inline-flex max-w-full items-center gap-1.5 rounded-md border border-border bg-muted/40 px-2 py-0.5 align-middle font-medium text-foreground no-underline hover:bg-muted'
            : 'text-blue-600 dark:text-blue-400 hover:text-blue-800 dark:hover:text-blue-300 underline break-words overflow-wrap-anywhere'}
        >
          {isDashboardLink
            ? <><PanelsTopLeft aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-muted-foreground" /><span className="truncate">{children}</span></>
            : children}
        </a>
        {shareCode && <ArtifactTeamShare code={shareCode} />}
      </>)
    },
    img: ({ src, alt }: { src?: string; alt?: string }) => {
      if (untrustedContent) return <span className="text-muted-foreground">[Image{alt ? `: ${alt}` : ''}]</span>
      const workspacePrefixes = ['Crew/', 'Chats/', 'Downloads/', 'skills/', 'Workflow/', 'knowledgebase/', '_users/', 'learnings/']
      // In a project chat, db/assets/… and assets/… are the project's own folders, not workspace top-level ones
      // ("This workspace folder is not shareable" for a reply's own contact sheet).
      const workspaceFilepath = (src?.startsWith('/') && !src.startsWith('//') ? src : null) || resolveWorkspaceHref(src)?.filepath || (src && workspacePrefixes.some(p => src.startsWith(p)) ? src : null) || (src && conversationImageRoot && isLikelyRelativeWorkspaceFile(src) && !src.startsWith('/') ? resolveRelativeWorkspacePath(src, `${conversationImageRoot}/__chat__.md`) : null) || (src && ['db/assets/', 'assets/'].some(p => src.startsWith(p)) ? src : null)
      if (!src) return <span className="text-muted-foreground">Image not found</span>
      if (isVideoPath(src.split(/[?#]/)[0])) return <ChatVideo src={workspaceFilepath || src} alt={alt} workspace={!!workspaceFilepath} />
      return <ChatImage src={workspaceFilepath || src} alt={alt} workspace={!!workspaceFilepath} className={compactImages
        ? 'my-3 max-h-80 max-w-full rounded-lg object-contain'
        : 'my-3 max-h-[75vh] max-w-full rounded-lg object-contain'} />
    },
  }), [renderPre, scopedChatFiles, untrustedContent, renderEmbeddedWidget, disablePathLinking, resolveWorkspaceTargetForView, workspaceLinkHref, openResolvedWorkspaceTarget, resolveWorkspaceHref, conversationImageRoot, compactImages, activeMacProjectId, teammateName, brainProjectId, brainCitationsEnabled])

  return (
    <div
      className={`${containerClasses} ${scrollClasses} markdown-content`}
      style={containerStyle}
      onClickCapture={handleMarkdownClickCapture}
    >
      <ReactMarkdown
        // Single-tilde strikethrough off: chat/model text uses ~ for
        // "approximately" (~2.37L), and pairing those into <del> spans
        // strikes whole paragraphs. ~~ still strikethroughs, like GitHub.
        remarkPlugins={remarkPlugins as unknown as Parameters<typeof ReactMarkdown>[0]['remarkPlugins']}
        components={markdownComponents as Parameters<typeof ReactMarkdown>[0]['components']}
      >
        {processedContent}
      </ReactMarkdown>
    </div>
  )
}

const MARKDOWN_REMARK_BASE = [[remarkGfm, { singleTilde: false }], remarkImageGallery] as const
const MARKDOWN_REMARK_WITH_FILES = [[remarkGfm, { singleTilde: false }], remarkImageGallery, remarkChatFilePaths] as const

const MARKDOWN_STATIC_COMPONENTS = {
  h1: ({ children }: { children?: React.ReactNode }) => <h1 className="text-2xl font-bold mb-2 mt-4 first:mt-0 text-foreground break-words overflow-wrap-anywhere border-b border-border pb-2">{children}</h1>,
  h2: ({ children }: { children?: React.ReactNode }) => <h2 className="text-xl font-semibold mb-2 mt-3 first:mt-0 text-foreground break-words overflow-wrap-anywhere">{children}</h2>,
  h3: ({ children }: { children?: React.ReactNode }) => <h3 className="text-lg font-semibold mb-1.5 mt-2 first:mt-0 text-foreground break-words overflow-wrap-anywhere">{children}</h3>,
  h4: ({ children }: { children?: React.ReactNode }) => <h4 className="text-base font-semibold mb-1.5 mt-2 first:mt-0 text-foreground break-words overflow-wrap-anywhere">{children}</h4>,
  ul: ({ children }: { children?: React.ReactNode }) => <ul className="list-disc list-outside mb-2 space-y-1 pl-6 min-w-0">{children}</ul>,
  ol: ({ children }: { children?: React.ReactNode }) => <ol className="list-decimal list-outside mb-2 space-y-1 pl-6 min-w-0">{children}</ol>,
  li: ({ children }: { children?: React.ReactNode }) => <li className="pl-1 text-sm break-words overflow-wrap-anywhere leading-6 text-foreground/85">{children}</li>,
  blockquote: ({ children }: { children?: React.ReactNode }) => (
    <blockquote className="border-l-4 [border-left-color:var(--aw-blockquote-border,#3b82f6)] dark:[border-left-color:var(--aw-blockquote-border,#60a5fa)] pl-4 py-1.5 my-2 bg-blue-50 dark:bg-blue-900/20 rounded-r text-sm break-words overflow-wrap-anywhere text-gray-700 dark:text-gray-300 italic">
      {children}
    </blockquote>
  ),
  strong: ({ children }: { children?: React.ReactNode }) => <strong className="font-semibold break-words overflow-wrap-anywhere text-foreground">{children}</strong>,
  em: ({ children }: { children?: React.ReactNode }) => <em className="italic break-words overflow-wrap-anywhere">{children}</em>,
  hr: () => <hr className="my-6 border-gray-300 dark:border-gray-600" />,
  table: ({ children }: { children?: React.ReactNode }) => <MarkdownTable>{children}</MarkdownTable>,
  thead: ({ children }: { children?: React.ReactNode }) => (
    <thead className="bg-gray-50 dark:bg-gray-800 border-b border-gray-200 dark:border-gray-700">
      {children}
    </thead>
  ),
  tbody: ({ children }: { children?: React.ReactNode }) => (
    <tbody className="bg-white dark:bg-gray-900 divide-y divide-gray-200 dark:divide-gray-700">
      {children}
    </tbody>
  ),
  tr: ({ children }: { children?: React.ReactNode }) => (
    <tr className="transition-colors [tbody_&:hover]:bg-gray-50 dark:[tbody_&:hover]:bg-gray-800 [tbody_&:focus]:bg-gray-50 dark:[tbody_&:focus]:bg-gray-800 [tbody_&:active]:bg-gray-100 dark:[tbody_&:active]:bg-gray-700">
      {children}
    </tr>
  ),
  th: ({ children }: { children?: React.ReactNode }) => (
    <th className="px-4 py-3 text-left text-xs font-semibold text-gray-700 dark:text-gray-300 uppercase tracking-wider break-words overflow-wrap-anywhere">
      {children}
    </th>
  ),
  td: ({ children }: { children?: React.ReactNode }) => (
    <td className="px-4 py-3 text-sm text-gray-900 dark:text-gray-100 break-words overflow-wrap-anywhere [tr:hover_&]:text-gray-900 [tr:hover_&]:dark:text-gray-100 [tr:focus_&]:text-gray-900 [tr:focus_&]:dark:text-gray-100 [tr:active_&]:text-gray-900 [tr:active_&]:dark:text-gray-100">
      {children}
    </td>
  ),
}

// Memoized because this component avoids re-parsing unchanged messages. Static tag
// renderers are hoisted and dynamic ones are memoized below so live streaming text
// updates in place instead of unmounting/remounting every paragraph and code block.
// node and therefore unmounts the old subtree and mounts a fresh one instead of
// reconciling it. In a polling chat surface that repeats several times a second
// for every message on screen: measured 120 DOM mutations in 6s on an idle
// conversation, visible as tool cards flashing and re-opening on their own.
//
// Memo fixes it at the boundary that matters — identical props now skip the
// render entirely, so the map is never rebuilt. Callers passing inline
// onLinkClick/renderEmbeddedWidget closures still re-render (their props really
// do change each time); the conversation surfaces pass only primitives.
export const MarkdownRenderer = React.memo(MarkdownRendererImpl)

export const ToolMarkdownRenderer: React.FC<{ content: string; maxHeight?: string }> = ({ content, maxHeight = "400px" }) => (
  <div className={`border border-gray-200 dark:border-gray-700 rounded-md bg-white dark:bg-gray-800 overflow-y-auto overflow-x-hidden min-w-0`} style={{ maxHeight }}>
    <div className="p-3 min-w-0">
      <MarkdownRenderer content={content} />
    </div>
  </div>
)

// Memoized for the same reason as MarkdownRenderer above — this is the wrapper
// every chat surface renders per message, so it is the one that multiplies.
export const ConversationMarkdownRenderer: React.FC<{ content: string; maxHeight?: string; disablePathLinking?: boolean; framed?: boolean; copyableCode?: boolean; chatElementStream?: ChatElementStream }> = React.memo(({ content, maxHeight = "384px", disablePathLinking, framed = true, copyableCode, chatElementStream }) => (
  <div
    data-theme-message-body=""
    className={`${framed ? 'border border-gray-200 dark:border-gray-700 rounded-md bg-white dark:bg-gray-800' : ''} overflow-y-auto overflow-x-hidden min-w-0`}
    style={{ maxHeight }}
  >
    <div className={`${framed ? 'p-3' : 'p-0'} min-w-0`}>
      <MarkdownRenderer content={content} className="conversation-markdown" disablePathLinking={disablePathLinking} compactImages copyableCode={copyableCode} chatElements chatElementStream={chatElementStream} />
    </div>
  </div>
))
