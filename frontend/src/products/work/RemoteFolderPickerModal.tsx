import { useEffect, useState } from 'react'
import { ArrowUp, ChevronRight, Folder, GitBranch, Home, Loader2, Sparkles, Terminal, X } from 'lucide-react'
import ModalPortal from '../../components/ui/ModalPortal'
import api from '../../services/api'

type RemoteFolderEntry = {
  name: string
  path: string
  is_git?: boolean
  has_setup?: boolean
}

type RemoteFoldersResponse = {
  path: string
  parent?: string
  home: string
  entries: RemoteFolderEntry[]
  truncated?: boolean
}

export function RemoteFolderPickerModal({ connectionId, machineName, initialPath = '~', onSelect, onClose }: {
  connectionId: string
  machineName: string
  initialPath?: string
  onSelect: (path: string) => void
  onClose: () => void
}) {
  const [path, setPath] = useState(initialPath)
  const [draftPath, setDraftPath] = useState(initialPath)
  const [showHidden, setShowHidden] = useState(false)
  const [data, setData] = useState<RemoteFoldersResponse | null>(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')

  useEffect(() => {
    const abort = new AbortController()
    setLoading(true)
    setError('')
    void api.get<RemoteFoldersResponse>('/api/agent-profiles/work/local-folders', {
      params: { path, show_hidden: showHidden ? 'true' : undefined },
      connection: connectionId,
      signal: abort.signal,
    }).then(({ data: res }) => {
      if (abort.signal.aborted) return
      setData(res)
      setDraftPath(res.path)
    }).catch((cause: { response?: { data?: { error?: string | { message?: string } } } }) => {
      if (abort.signal.aborted) return
      const err = cause?.response?.data?.error
      const message = typeof err === 'string' ? err : err?.message
      setError(message || `Could not browse folders on ${machineName}.`)
    }).finally(() => {
      if (!abort.signal.aborted) setLoading(false)
    })
    return () => abort.abort()
  }, [connectionId, machineName, path, showHidden])

  const currentPath = data?.path || path

  return (
    <ModalPortal>
      <div
        role="dialog"
        aria-modal="true"
        aria-labelledby="remote-folder-picker-title"
        className="fixed inset-0 z-[100] flex items-center justify-center bg-background/70 p-4 backdrop-blur-sm"
        onMouseDown={event => { if (event.target === event.currentTarget) onClose() }}
        onKeyDown={event => { if (event.key === 'Escape') { event.stopPropagation(); onClose() } }}
      >
        <div className="flex max-h-[85vh] w-full max-w-xl flex-col overflow-hidden rounded-xl border border-border bg-popover text-popover-foreground shadow-xl">
          <header className="flex items-center justify-between gap-3 border-b border-border px-4 py-3">
            <div className="flex min-w-0 items-center gap-2">
              <Terminal className="h-4 w-4 shrink-0 text-muted-foreground" />
              <div className="min-w-0">
                <h2 id="remote-folder-picker-title" className="truncate text-sm font-semibold">Choose a folder on {machineName}</h2>
                <p className="truncate text-xs text-muted-foreground">Browse folders over SSH</p>
              </div>
            </div>
            <button type="button" aria-label="Close" onClick={onClose} className="rounded-md p-1.5 text-muted-foreground hover:bg-muted hover:text-foreground">
              <X className="h-4 w-4" />
            </button>
          </header>

          <form
            className="flex items-center gap-1.5 border-b border-border bg-muted/30 px-3 py-2"
            onSubmit={event => { event.preventDefault(); if (draftPath.trim()) setPath(draftPath.trim()) }}
          >
            <button
              type="button"
              title="Home folder"
              disabled={!data?.home || loading}
              onClick={() => data?.home && setPath(data.home)}
              className="rounded-md border border-border bg-background p-1.5 text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-40"
            >
              <Home className="h-3.5 w-3.5" />
            </button>
            <button
              type="button"
              title="Parent folder"
              disabled={!data?.parent || loading}
              onClick={() => data?.parent && setPath(data.parent)}
              className="rounded-md border border-border bg-background p-1.5 text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-40"
            >
              <ArrowUp className="h-3.5 w-3.5" />
            </button>
            <input
              value={draftPath}
              onChange={event => setDraftPath(event.target.value)}
              aria-label="Remote folder path"
              className="min-w-0 flex-1 rounded-md border border-border bg-background px-2.5 py-1 font-mono text-xs text-foreground outline-none focus:ring-2 focus:ring-ring"
            />
            <button type="submit" className="rounded-md border border-border bg-background px-2.5 py-1 text-xs hover:bg-muted">Go</button>
          </form>

          <div className="min-h-[240px] flex-1 overflow-y-auto p-2">
            {loading ? (
              <div className="flex items-center justify-center gap-2 py-12 text-sm text-muted-foreground">
                <Loader2 className="h-4 w-4 animate-spin" />Reading folders…
              </div>
            ) : error ? (
              <div role="alert" className="rounded-lg border border-destructive/30 bg-destructive/5 p-3 text-sm text-destructive">{error}</div>
            ) : !data?.entries?.length ? (
              <p className="py-10 text-center text-sm text-muted-foreground">No subfolders here. You can still select this folder below.</p>
            ) : (
              <div className="space-y-0.5">
                {data.entries.map(entry => (
                  <div key={entry.path} className="group flex items-center gap-1 rounded-lg pr-1 hover:bg-muted/70">
                    <button
                      type="button"
                      onClick={() => setPath(entry.path)}
                      onDoubleClick={() => onSelect(entry.path)}
                      className="flex min-w-0 flex-1 items-center gap-2.5 px-2.5 py-2 text-left text-sm"
                    >
                      <Folder className="h-4 w-4 shrink-0 text-muted-foreground" />
                      <span className="min-w-0 flex-1 truncate">{entry.name}</span>
                      {entry.is_git && (
                        <span title="Git repository" className="inline-flex shrink-0 items-center gap-1 rounded-full border border-border px-1.5 py-0.5 text-[10px] text-muted-foreground">
                          <GitBranch className="h-2.5 w-2.5" />git
                        </span>
                      )}
                      {entry.has_setup && (
                        <span title="Has Claude/Codex/Cursor setup" className="inline-flex shrink-0 items-center gap-1 rounded-full border border-border px-1.5 py-0.5 text-[10px] text-muted-foreground">
                          <Sparkles className="h-2.5 w-2.5" />setup
                        </span>
                      )}
                      <ChevronRight className="h-3.5 w-3.5 shrink-0 text-muted-foreground/60" />
                    </button>
                    <button
                      type="button"
                      onClick={() => onSelect(entry.path)}
                      className="shrink-0 rounded-md px-2 py-1 text-xs text-primary opacity-0 hover:bg-primary/10 focus:opacity-100 group-hover:opacity-100"
                    >
                      Use
                    </button>
                  </div>
                ))}
              </div>
            )}
          </div>

          <footer className="flex flex-wrap items-center justify-between gap-2 border-t border-border px-4 py-3">
            <label className="inline-flex cursor-pointer items-center gap-2 text-xs text-muted-foreground">
              <input type="checkbox" checked={showHidden} onChange={event => setShowHidden(event.target.checked)} className="h-3.5 w-3.5 accent-primary" />
              Show hidden folders
            </label>
            <div className="flex items-center gap-2">
              <button type="button" onClick={onClose} className="rounded-lg border border-border px-3 py-1.5 text-xs hover:bg-muted">Cancel</button>
              <button
                type="button"
                disabled={!data?.path || loading}
                onClick={() => onSelect(currentPath)}
                className="rounded-lg bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground disabled:opacity-50"
              >
                Use this folder
              </button>
            </div>
          </footer>
        </div>
      </div>
    </ModalPortal>
  )
}
