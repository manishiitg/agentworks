import { useEffect, useMemo, useState } from 'react'
import { Check, Copy, FileText, RefreshCw, X } from 'lucide-react'
import { agentApi } from '../../services/api'

function basename(path: string): string {
  const parts = path.split('/')
  return parts[parts.length - 1] || path
}

/**
 * File preview surface for full-width workflow views (#7648): renders either as a docked
 * right-side split pane (beside the agent stream on wide screens) or as a slide-over drawer
 * on narrow screens / Setup tab.
 */
export function ProjectFilePreviewPane({
  path,
  onClose,
  mode = 'split',
}: {
  path: string
  onClose: () => void
  /** 'split' docks on the right on lg+ screens (overlay drawer below lg); 'drawer' always overlays. */
  mode?: 'split' | 'drawer'
}) {
  const [content, setContent] = useState('')
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [rawMode, setRawMode] = useState(false)
  const [copied, setCopied] = useState(false)
  const [reloadTick, setReloadTick] = useState(0)

  useEffect(() => {
    let active = true
    setLoading(true)
    setError('')
    agentApi.getPlannerFileContent(path).then(response => {
      if (!active) return
      if (response.success && typeof response.data?.content === 'string') {
        setContent(response.data.content)
      } else {
        setError("Couldn't read this file.")
      }
      setLoading(false)
    }).catch(() => {
      if (!active) return
      setError("Couldn't read this file.")
      setLoading(false)
    })
    return () => { active = false }
  }, [path, reloadTick])

  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') onClose()
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [onClose])

  const prettyJson = useMemo(() => {
    if (!content || !path.toLowerCase().endsWith('.json')) return null
    try {
      return JSON.stringify(JSON.parse(content), null, 2)
    } catch {
      return null
    }
  }, [content, path])

  const displayed = prettyJson && !rawMode ? prettyJson : content

  const handleCopy = () => {
    if (!displayed) return
    void navigator.clipboard?.writeText(displayed).then(() => {
      setCopied(true)
      setTimeout(() => setCopied(false), 1500)
    }).catch(() => undefined)
  }

  const panel = (
    <aside
      aria-label={`File preview ${basename(path)}`}
      data-testid="project-file-preview"
      className="flex h-full max-h-[calc(100vh-140px)] min-h-[320px] flex-col overflow-hidden rounded-xl border border-border bg-card shadow-sm"
    >
      <div className="flex items-center justify-between gap-2 border-b border-border px-3.5 py-2.5">
        <div className="flex min-w-0 items-center gap-2">
          <FileText aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
          <div className="min-w-0">
            <h3 className="truncate text-xs font-semibold text-foreground" title={path}>{basename(path)}</h3>
            <p className="truncate font-mono text-[10.5px] text-muted-foreground" title={path}>{path}</p>
          </div>
        </div>
        <div className="flex shrink-0 items-center gap-1">
          {prettyJson && (
            <div className="inline-flex rounded-md border border-border bg-muted/50 p-0.5 text-[11px]">
              <button
                type="button"
                onClick={() => setRawMode(false)}
                className={`rounded px-1.5 py-0.5 font-medium ${!rawMode ? 'bg-card text-foreground shadow-sm' : 'text-muted-foreground hover:text-foreground'}`}
              >
                JSON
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
          <button
            type="button"
            aria-label="Copy file content"
            title={copied ? 'Copied' : 'Copy'}
            onClick={handleCopy}
            disabled={!displayed}
            className="inline-flex h-7 items-center gap-1 rounded-md border border-border bg-background px-2 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"
          >
            {copied ? <Check aria-hidden="true" className="h-3 w-3 text-emerald-500" /> : <Copy aria-hidden="true" className="h-3 w-3" />}
            {copied ? 'Copied' : 'Copy'}
          </button>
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
        {loading && !content && (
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
        {!loading && !error && !content && (
          <p className="py-2 text-xs text-muted-foreground">This file is empty.</p>
        )}
        {!error && displayed && (
          <pre className="whitespace-pre-wrap break-words rounded-lg border border-border bg-muted/30 p-3 font-mono text-[11.5px] leading-relaxed text-foreground">
            {displayed}
          </pre>
        )}
      </div>
    </aside>
  )

  if (mode === 'drawer') {
    return (
      <div
        role="dialog"
        aria-modal="true"
        aria-label={`File ${basename(path)}`}
        className="fixed inset-0 z-50 flex justify-end bg-background/60 p-3 backdrop-blur-sm"
        onMouseDown={event => { if (event.target === event.currentTarget) onClose() }}
      >
        <div className="h-full w-full max-w-2xl">{panel}</div>
      </div>
    )
  }

  return panel
}
