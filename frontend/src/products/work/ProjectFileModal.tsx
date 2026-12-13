import { useEffect, useMemo, useState } from 'react'
import { Check, Copy, Download, FileText, Image as ImageIcon, RefreshCw, X } from 'lucide-react'
import { agentApi, workspaceApi } from '../../services/api'
import { isViewableBinaryFile } from '../../utils/openWorkspaceFile'
import { DocumentPreview, hasDocumentPreview } from '../../components/files/DocumentPreview'
import { MarkdownRenderer } from '../../components/ui/MarkdownRenderer'
import { HtmlRenderer } from '../../components/ui/HtmlRenderer'

function basename(path: string): string {
  const parts = path.split('/')
  return parts[parts.length - 1] || path
}

/** Strips internal `Workflow/<id>/runs/<run>/` or `Workflow/<id>/` prefixes for a calm header subtitle (#7684). */
export function displayFileSubpath(path: string): string {
  const runMatch = path.match(/^Workflow\/[^/]+\/runs\/[^/]+\/(.+)$/)
  if (runMatch) return runMatch[1]
  const wfMatch = path.match(/^Workflow\/[^/]+\/(.+)$/)
  if (wfMatch) return wfMatch[1]
  return path
}

/**
 * File preview surface for full-width workflow views (#7648, #7684): renders images, Markdown,
 * HTML, CSV/PDF/Office documents, formatted JSON, and text cleanly inside either a docked
 * right-side split pane or a slide-over drawer.
 */
export function ProjectFilePreviewPane({
  path,
  onClose,
  mode = 'split',
}: {
  path: string
  onClose: () => void
  /** 'split' docks on the right on xl+ screens (overlay drawer below xl); 'drawer' always overlays. */
  mode?: 'split' | 'drawer'
}) {
  const [content, setContent] = useState('')
  const [binaryData, setBinaryData] = useState<ArrayBuffer | null>(null)
  const [isImage, setIsImage] = useState(false)
  const [isOpaqueBinary, setIsOpaqueBinary] = useState(false)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [rawMode, setRawMode] = useState(false)
  const [copied, setCopied] = useState(false)
  const [reloadTick, setReloadTick] = useState(0)

  const name = basename(path)
  const lower = name.toLowerCase()
  const subpath = displayFileSubpath(path)

  useEffect(() => {
    let active = true
    setLoading(true)
    setError('')
    setContent('')
    setBinaryData(null)
    setIsImage(false)
    setIsOpaqueBinary(false)
    setRawMode(false)

    const load = async () => {
      if (isViewableBinaryFile(name)) {
        const { data } = await workspaceApi.get<ArrayBuffer>(`/api/documents/${encodeURIComponent(path)}`, {
          params: { download: 'true' },
          responseType: 'arraybuffer',
        })
        if (!active) return
        setBinaryData(data)
        setLoading(false)
        return
      }
      const response = await agentApi.getPlannerFileContent(path)
      if (!active) return
      if (response.success && response.data) {
        const raw = typeof response.data.content === 'string' ? response.data.content : ''
        const img = Boolean(response.data.is_image) || raw.startsWith('data:image/')
        if (response.data.is_binary && !img) {
          setIsOpaqueBinary(true)
        } else {
          setIsImage(img)
          setContent(raw)
        }
      } else {
        setError("Couldn't read this file.")
      }
      setLoading(false)
    }

    void load().catch(() => {
      if (!active) return
      setError("Couldn't read this file.")
      setLoading(false)
    })

    return () => { active = false }
  }, [path, name, reloadTick])

  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') onClose()
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [onClose])

  const prettyJson = useMemo(() => {
    if (!content || isImage || !lower.endsWith('.json')) return null
    try {
      return JSON.stringify(JSON.parse(content), null, 2)
    } catch {
      return null
    }
  }, [content, isImage, lower])

  const isMarkdown = !isImage && (lower.endsWith('.md') || lower.endsWith('.markdown'))
  const isHtml = !isImage && (lower.endsWith('.html') || lower.endsWith('.htm'))
  const isTextDocument = !isImage && !binaryData && hasDocumentPreview(name)
  const hasRichView = Boolean(prettyJson || isMarkdown || isHtml || isTextDocument)
  const richLabel = prettyJson ? 'JSON' : 'Preview'
  const displayedText = prettyJson && !rawMode ? prettyJson : content

  const handleCopy = () => {
    if (!displayedText || isImage) return
    void navigator.clipboard?.writeText(displayedText).then(() => {
      setCopied(true)
      setTimeout(() => setCopied(false), 1500)
    }).catch(() => undefined)
  }

  const handleDownload = () => {
    if (isImage && content.startsWith('data:')) {
      const a = document.createElement('a')
      a.href = content
      a.download = name
      a.click()
      return
    }
    if (binaryData) {
      const url = URL.createObjectURL(new Blob([binaryData]))
      const a = document.createElement('a')
      a.href = url
      a.download = name
      a.click()
      setTimeout(() => URL.revokeObjectURL(url), 10_000)
    }
  }

  const panel = (
    <aside
      aria-label={`File preview ${name}`}
      data-testid="project-file-preview"
      className="flex h-full max-h-[calc(100vh-140px)] min-h-[320px] flex-col overflow-hidden rounded-xl border border-border bg-card shadow-sm"
    >
      <div className="flex items-center justify-between gap-2 border-b border-border px-3.5 py-2.5">
        <div className="flex min-w-0 items-center gap-2">
          {isImage
            ? <ImageIcon aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
            : <FileText aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />}
          <div className="min-w-0">
            <h3 className="truncate text-xs font-semibold text-foreground" title={path}>{name}</h3>
            {subpath !== name && (
              <p className="truncate font-mono text-[10.5px] text-muted-foreground" title={path}>{subpath}</p>
            )}
          </div>
        </div>
        <div className="flex shrink-0 items-center gap-1">
          {hasRichView && (
            <div className="inline-flex rounded-md border border-border bg-muted/50 p-0.5 text-[11px]">
              <button
                type="button"
                onClick={() => setRawMode(false)}
                className={`rounded px-1.5 py-0.5 font-medium ${!rawMode ? 'bg-card text-foreground shadow-sm' : 'text-muted-foreground hover:text-foreground'}`}
              >
                {richLabel}
              </button>
              <button
                type="button"
                onClick={() => setRawMode(true)}
                className={`rounded px-1.5 py-0.5 font-medium ${rawMode ? 'bg-card text-foreground shadow-sm' : 'text-muted-foreground hover:text-foreground'}`}
              >
                Raw
              </button>
            </div>
          )}
          <button
            type="button"
            aria-label="Reload file"
            title="Reload"
            onClick={() => setReloadTick(v => v + 1)}
            className="inline-flex h-7 w-7 items-center justify-center rounded-md border border-border bg-background text-muted-foreground hover:bg-muted hover:text-foreground"
          >
            <RefreshCw aria-hidden="true" className={`h-3 w-3 ${loading ? 'animate-spin' : ''}`} />
          </button>
          {(isImage || binaryData) ? (
            <button
              type="button"
              aria-label="Download file"
              title="Download"
              onClick={handleDownload}
              className="inline-flex h-7 items-center gap-1 rounded-md border border-border bg-background px-2 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground"
            >
              <Download aria-hidden="true" className="h-3 w-3" />
              Download
            </button>
          ) : (
            <button
              type="button"
              aria-label="Copy file content"
              title={copied ? 'Copied' : 'Copy'}
              onClick={handleCopy}
              disabled={!displayedText}
              className="inline-flex h-7 items-center gap-1 rounded-md border border-border bg-background px-2 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"
            >
              {copied ? <Check aria-hidden="true" className="h-3 w-3 text-emerald-500" /> : <Copy aria-hidden="true" className="h-3 w-3" />}
              {copied ? 'Copied' : 'Copy'}
            </button>
          )}
          <button
            type="button"
            aria-label="Close file preview"
            title="Close (Esc)"
            onClick={onClose}
            className="inline-flex h-7 w-7 items-center justify-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground"
          >
            <X aria-hidden="true" className="h-3.5 w-3.5" />
          </button>
        </div>
      </div>

      <div className="min-h-0 flex-1 overflow-auto p-3.5">
        {loading && !content && !binaryData && (
          <div className="space-y-2 py-2">
            <div className="h-4 w-1/3 animate-pulse rounded bg-muted" />
            <div className="h-24 animate-pulse rounded bg-muted" />
          </div>
        )}
        {error && (
          <div role="alert" className="rounded-lg border border-destructive/40 bg-destructive/5 px-3 py-2 text-xs text-destructive">
            {error}
          </div>
        )}
        {!loading && !error && isOpaqueBinary && (
          <p className="py-2 text-xs text-muted-foreground">Preview is unavailable for this binary file.</p>
        )}
        {!loading && !error && !isOpaqueBinary && !content && !binaryData && (
          <p className="py-2 text-xs text-muted-foreground">This file is empty.</p>
        )}
        {!error && isImage && content && (
          <div className="flex items-center justify-center rounded-lg border border-border bg-muted/25 p-3">
            <img
              src={content}
              alt={name}
              data-testid="project-file-preview-image"
              className="max-h-[70vh] max-w-full rounded object-contain"
            />
          </div>
        )}
        {!error && binaryData && (
          <DocumentPreview name={name} data={binaryData} />
        )}
        {!error && !isImage && !binaryData && content && (
          isMarkdown && !rawMode ? (
            <div data-testid="project-file-preview-markdown" className="prose prose-sm max-w-none dark:prose-invert">
              <MarkdownRenderer content={content} />
            </div>
          ) : isHtml && !rawMode ? (
            <div data-testid="project-file-preview-html" className="min-h-[360px]">
              <HtmlRenderer content={content} />
            </div>
          ) : isTextDocument && !rawMode ? (
            <DocumentPreview name={name} text={content} />
          ) : (
            <pre className="whitespace-pre-wrap break-words rounded-lg border border-border bg-muted/30 p-3 font-mono text-[11.5px] leading-relaxed text-foreground">
              {displayedText}
            </pre>
          )
        )}
      </div>
    </aside>
  )

  if (mode === 'drawer') {
    return (
      <div
        role="dialog"
        aria-modal="true"
        aria-label={`File ${name}`}
        className="fixed inset-0 z-50 flex justify-end bg-background/60 p-3 backdrop-blur-sm"
        onMouseDown={event => { if (event.target === event.currentTarget) onClose() }}
      >
        <div className="h-full w-full max-w-2xl">{panel}</div>
      </div>
    )
  }

  return panel
}
