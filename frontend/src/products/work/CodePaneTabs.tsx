import { Maximize2, Minimize2, X } from 'lucide-react'
import type { WorkFilesView } from './useWorkFilesView'
import type { FileSearchMode } from '../../utils/fileSearchRequest'
import type { DevPreviewIndicator } from './useDevPreviewJobs'

export type CodePaneTab = 'changes' | 'files' | 'terminal' | 'preview'

/** Which tab a pane state belongs to: review views are Changes, browsing is Files, local servers are Preview. */
export function codePaneTab(view: string, filesView: WorkFilesView): CodePaneTab | null {
  if (view === 'shell') return 'terminal'
  if (view !== 'files') return null
  if (filesView.kind === 'dev_preview') return 'preview'
  return filesView.kind === 'browse' || filesView.kind === 'folder' || filesView.kind === 'preview' ? 'files' : 'changes'
}

/** Changes · Files · Terminal (and on-demand Preview when a local dev server runs) in one pane. */
export function CodePaneTabs({
  active,
  showTerminal,
  showPreview = false,
  previewStatus = null,
  expanded = false,
  onToggleExpand,
  onSelect,
  onClose,
}: {
  active: CodePaneTab
  showTerminal: boolean
  showPreview?: boolean
  previewStatus?: DevPreviewIndicator
  expanded?: boolean
  onToggleExpand?: () => void
  onSelect: (tab: CodePaneTab) => void
  onClose?: () => void
}) {
  const tabs: Array<{ id: CodePaneTab; label: string }> = [
    { id: 'changes', label: 'Changes' },
    { id: 'files', label: 'Files' },
    ...(showTerminal ? [{ id: 'terminal' as const, label: 'Terminal' }] : []),
    ...(showPreview ? [{ id: 'preview' as const, label: 'Preview' }] : []),
  ]
  const dotClass = previewStatus === 'booting'
    ? 'animate-pulse bg-amber-500'
    : previewStatus === 'failed'
      ? 'bg-destructive'
      : previewStatus === 'running'
        ? 'bg-emerald-500'
        : ''
  return <div role="tablist" aria-label="Code pane" className="flex shrink-0 items-stretch gap-1 border-b border-border bg-background px-2">
    {tabs.map(tab => <button key={tab.id} type="button" role="tab" aria-selected={active === tab.id}
      onClick={() => { if (active !== tab.id) onSelect(tab.id) }}
      className={`inline-flex items-center gap-1.5 border-b-2 px-2.5 py-2 text-sm font-medium transition-colors ${active === tab.id ? 'border-foreground text-foreground' : 'border-transparent text-muted-foreground hover:text-foreground'}`}>
      {tab.id === 'preview' && dotClass && <span className={`h-1.5 w-1.5 rounded-full ${dotClass}`} aria-hidden="true" />}
      {tab.label}
    </button>)}
    {/* The pane's width toggle and close control sit with its tabs so Changes needs no second header bar. */}
    {(onToggleExpand || onClose) && (
      <div className="my-auto ml-auto flex items-center gap-0.5">
        {onToggleExpand && (
          <button
            type="button"
            onClick={onToggleExpand}
            aria-pressed={expanded}
            aria-label={expanded ? 'Restore code pane width' : 'Expand code pane'}
            title={expanded ? 'Restore split width' : 'Expand code pane'}
            className="hidden h-7 w-7 items-center justify-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground md:flex"
          >
            {expanded ? <Minimize2 className="h-3.5 w-3.5" aria-hidden="true" /> : <Maximize2 className="h-3.5 w-3.5" aria-hidden="true" />}
          </button>
        )}
        {onClose && <button type="button" onClick={onClose} aria-label="Close" title="Back to the project menu" className="flex h-7 w-7 items-center justify-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground"><X className="h-4 w-4" /></button>}
      </div>
    )}
  </div>
}

/** Ctrl+` (the key left of 1), the code-editor shortcut for the terminal. */
export function isTerminalShortcut(event: Pick<KeyboardEvent, 'ctrlKey' | 'metaKey' | 'altKey' | 'shiftKey' | 'code'>): boolean {
  return event.ctrlKey && !event.metaKey && !event.altKey && !event.shiftKey && event.code === 'Backquote'
}

type Keys = Pick<KeyboardEvent, 'ctrlKey' | 'metaKey' | 'altKey' | 'shiftKey' | 'code'>
const commandKey = (event: Keys) => (event.metaKey || event.ctrlKey) && !(event.metaKey && event.ctrlKey) && !event.altKey

/** ⌘P / Ctrl+P finds a file by name; ⌘⇧F / Ctrl+Shift+F searches the text in files (owner, 20 Nov: as in code editors).
 * Both open the Files tab's existing search box rather than a second search. */
export function fileSearchShortcut(event: Keys): FileSearchMode | null {
  if (!commandKey(event)) return null
  if (event.code === 'KeyP' && !event.shiftKey) return 'name'
  if (event.code === 'KeyF' && event.shiftKey) return 'text'
  return null
}

