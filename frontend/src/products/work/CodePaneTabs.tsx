import { useEffect, useRef, useState } from 'react'
import { ArrowLeft, Check, Maximize2, Minimize2, MoreHorizontal, Pin } from 'lucide-react'
import { TID } from '../../testids'
import type { WorkFilesView } from './useWorkFilesView'
import type { FileSearchMode } from '../../utils/fileSearchRequest'
import type { DevPreviewIndicator } from './useDevPreviewJobs'

export type CodePaneTab = 'changes' | 'files' | 'terminal' | 'preview'

export type CodePaneProjectMode = {
  active: boolean
  onChange?: (mode: 'on' | 'off') => Promise<unknown>
}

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
  projectMode,
  expanded = false,
  canResetActive = false,
  onToggleExpand,
  onPinToLeftMenu,
  onSelect,
  onClose,
}: {
  active: CodePaneTab
  showTerminal: boolean
  showPreview?: boolean
  previewStatus?: DevPreviewIndicator
  projectMode?: CodePaneProjectMode
  expanded?: boolean
  /** Allow clicking the active tab to reset back to its root view (e.g. a scoped subfolder back to All files). */
  canResetActive?: boolean
  onToggleExpand?: () => void
  onPinToLeftMenu?: () => void
  onSelect: (tab: CodePaneTab) => void
  onClose?: () => void
}) {
  const [modeBusy, setModeBusy] = useState<'on' | 'off' | null>(null)
  const switchProjectMode = async (next: 'on' | 'off') => {
    if (!projectMode?.onChange || modeBusy) return
    if ((next === 'on') === projectMode.active) return
    setModeBusy(next)
    try {
      await projectMode.onChange(next)
    } finally {
      setModeBusy(null)
    }
  }
  const standardMode = projectMode !== undefined && !projectMode.active
  const tabs: Array<{ id: CodePaneTab; label: string }> = standardMode
    ? [
        { id: 'files', label: 'Files' },
        { id: 'changes', label: 'History' },
      ]
    : [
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
  return <div className="flex min-h-10 shrink-0 items-center gap-1 bg-background px-2.5">
    {onClose && <button type="button" onClick={onClose} aria-label="Back to the project menu" title="Back to the project menu" className="grid h-8 w-8 shrink-0 place-items-center rounded-lg text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"><ArrowLeft className="h-4 w-4" aria-hidden="true" /></button>}
    <div role="tablist" aria-label="Code pane" className="flex min-w-0 flex-1 items-center gap-0.5 overflow-x-auto">
      {tabs.map(tab => <button key={tab.id} type="button" role="tab" data-testid={TID.CODE_PANE_TAB} data-id={tab.id} aria-selected={active === tab.id}
        onClick={() => { if (active !== tab.id || canResetActive) onSelect(tab.id) }}
        className={`relative inline-flex shrink-0 items-center gap-1.5 px-2.5 py-2.5 text-xs font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring ${active === tab.id ? 'text-foreground after:absolute after:inset-x-2 after:bottom-0 after:h-0.5 after:rounded-full after:bg-foreground' : 'text-muted-foreground hover:text-foreground'}`}>
        {tab.id === 'preview' && dotClass && <span className={`h-1.5 w-1.5 rounded-full ${dotClass}`} aria-hidden="true" />}
        {tab.label}
      </button>)}
    </div>
    {/* The pin button, project mode menu and width toggle sit right of the tabs so the code pane needs no second header bar. */}
    {(onPinToLeftMenu || projectMode?.onChange || onToggleExpand) && (
      <div className="ml-auto flex shrink-0 items-center gap-1">
        {onPinToLeftMenu && (active === 'terminal' || active === 'preview') && (
          <button
            type="button"
            data-testid={`code-pane-pin-${active}`}
            onClick={onPinToLeftMenu}
            aria-label={`Pin ${active} to left menu`}
            title={`Pin ${active} to left menu for full-width switching`}
            className="inline-flex h-7 items-center gap-1 rounded-md px-2 text-[11px] font-medium text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            <Pin className="h-3 w-3 shrink-0" aria-hidden="true" />
            <span className="hidden lg:inline">Pin</span>
          </button>
        )}
        {projectMode?.onChange && <ProjectModeMenu active={projectMode.active} busy={modeBusy !== null} onSwitch={next => void switchProjectMode(next)} />}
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


const MODES: Array<{ value: 'off' | 'on'; label: string; description: string }> = [
  { value: 'off', label: 'Standard', description: 'Simple Backup & history' },
  { value: 'on', label: 'Developer', description: 'Full Git, Terminal and Preview' },
]

/** Project mode behind a quiet ⋯ menu: the mode is decided automatically and
 * rarely changed, so the tab bar shows no switch for it (owner, 3 Dec). */
function ProjectModeMenu({ active, busy, onSwitch }: { active: boolean; busy: boolean; onSwitch: (mode: 'on' | 'off') => void }) {
  const [open, setOpen] = useState(false)
  const ref = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (!open) return
    const close = (event: MouseEvent) => { if (!ref.current?.contains(event.target as Node)) setOpen(false) }
    const escape = (event: KeyboardEvent) => { if (event.key === 'Escape') setOpen(false) }
    document.addEventListener('mousedown', close)
    document.addEventListener('keydown', escape)
    return () => { document.removeEventListener('mousedown', close); document.removeEventListener('keydown', escape) }
  }, [open])
  return <div ref={ref} className="relative">
    <button
      type="button"
      data-testid="code-pane-more"
      aria-label="More options"
      aria-haspopup="menu"
      aria-expanded={open}
      title="More options"
      onClick={() => setOpen(value => !value)}
      className="flex h-7 w-7 items-center justify-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground"
    >
      <MoreHorizontal className="h-4 w-4" aria-hidden="true" />
    </button>
    {open && <div role="menu" aria-label="Project mode" data-testid="code-pane-project-mode" className="absolute right-0 top-full z-50 mt-1 w-56 rounded-md border border-border bg-card py-1 shadow-md">
      <div className="px-3 pb-1 pt-1.5 text-[11px] font-medium text-muted-foreground">Project mode</div>
      {MODES.map(mode => {
        const selected = (mode.value === 'on') === active
        return <button
          key={mode.value}
          type="button"
          role="menuitemradio"
          aria-checked={selected}
          data-testid={mode.value === 'on' ? 'code-pane-mode-developer' : 'code-pane-mode-standard'}
          disabled={busy}
          onClick={() => { setOpen(false); if (!selected) onSwitch(mode.value) }}
          className="flex w-full items-start gap-2 px-3 py-1.5 text-left hover:bg-muted disabled:opacity-50"
        >
          <span className="mt-0.5 h-3.5 w-3.5 shrink-0">{selected && <Check className="h-3.5 w-3.5 text-primary" aria-hidden="true" />}</span>
          <span className="min-w-0">
            <span className="block text-xs font-medium text-foreground">{mode.label}</span>
            <span className="block text-[11px] text-muted-foreground">{mode.description}</span>
          </span>
        </button>
      })}
    </div>}
  </div>
}
