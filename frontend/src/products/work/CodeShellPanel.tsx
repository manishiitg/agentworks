import { trackTerminalContext, type TerminalContextSelection } from '../../utils/terminalContextSelection'
import { captureChatContextDestination, isChatContextDestinationCurrent, requestTerminalContext, stageCapturedChatContext, type ChatContextDestination } from '../../utils/chatContextAttachment'
import { WorkspacePanelActions } from '../../components/workspace/WorkspacePanelHeaderSlots'
import { useProjectProduct } from './projectProduct'
import { useCallback, useEffect, useRef, useState, type PointerEvent as ReactPointerEvent, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { Terminal as XTerm } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import { SearchAddon } from '@xterm/addon-search'
import { Unicode11Addon } from '@xterm/addon-unicode11'
import { WebLinksAddon } from '@xterm/addon-web-links'
import { WebglAddon } from '@xterm/addon-webgl'
import '@xterm/xterm/css/xterm.css'
import { ChevronDown, ChevronUp, ClipboardPaste, Columns2, Copy, Eraser, Loader2, Maximize2, Minimize2, Minus, MoreHorizontal, Palette, PanelRight, Plus, Power, RefreshCw, Rows2, Search, Terminal as TerminalIcon, MessageSquarePlus, X } from 'lucide-react'
import { APP_VERSION } from '../../version'
import api, { getAuthToken, projectApiBase } from '../../services/api'
import { useTheme } from '../../hooks/useTheme'
import { isTerminalPasteShortcut } from '../../utils/interactiveXterm'
import { RAW_XTERM_FONT_FAMILY, RAW_XTERM_FONT_SIZE, RAW_XTERM_THEMES, SHELL_THEME_KEY, SHELL_THEME_LABELS, nextShellTheme, readShellTheme, shellTheme, type ShellThemeName } from './codeShellTheme'
import {
  SHELL_FONT_SIZE_KEY,
  SHELL_PANE_MIN_HEIGHT,
  SHELL_PANE_MIN_WIDTH,
  SHELL_RECONNECT_ATTEMPTS,
  SHELL_START_FAILED_CLOSE,
  addShellTab,
  clampShellFontSize,
  closeShellPane,
  closeShellTab,
  readShellTabs,
  resizeShellPanes,
  shellTabIndex,
  splitShellDown,
  shellShortcut,
  shellShortcutLabel,
  writeShellTabs,
  type ShellAction,
  type ShellTabs,
  isOpenableTerminalLink,
  readShellFontSize,
  shellReconnectDelayMs,
  shellStreamUrl,
} from './codeShellPanelHelpers'
import { collectLayoutShells, type SidebarTerminalPage, type TerminalSplitDirection, type TerminalSplitNode } from './sidebarToolTabs'

type ShellState = 'connecting' | 'connected' | 'reconnecting' | 'closed' | 'stopped'

const SEARCH_DECORATIONS = {
  matchBackground: '#facc1540',
  matchBorder: '#facc15aa',
  matchOverviewRuler: '#facc15',
  activeMatchBackground: '#f97316aa',
  activeMatchBorder: '#f97316',
  activeMatchColorOverviewRuler: '#f97316',
}

function storage(): Storage | undefined {
  try { return window.localStorage } catch { return undefined }
}

const IS_MAC = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform || navigator.userAgent)

const toolbarButton = 'inline-flex h-6 w-6 items-center justify-center rounded text-muted-foreground transition-colors hover:bg-muted hover:text-foreground disabled:opacity-40'

// A Code workspace's terminal: a real shell in this Code's folder, run as your own account where the server has per-user accounts
// (see the decisions log, 2026-10-03). It looks like the coding-tool terminals (same theme and font) and adds the usual comforts:
// clickable links, search (Ctrl/Cmd+F), copy and paste, font size, fullscreen, and a quiet reconnect. It keeps running while the panel
// is closed and stops after 30 idle minutes, on Stop, or when the Code is deleted.
// Any number of terminals per project, each its own shell (same sandbox, same home). A tab holds one terminal or several stacked
// top to bottom (Split down); the tab strip sits above the shown tab. Terminals in other tabs stay connected while hidden, so
// switching back keeps their output. The open tabs, splits and their heights are remembered per Code in this browser.
export function CodeShellPanel({ projectId, chatContextTabId }: { projectId: string; chatContextTabId?: string }) {
  const { profileId } = useProjectProduct()
  const [state, setState] = useState<ShellTabs>(() => readShellTabs(projectId, storage()))
  useEffect(() => { setState(readShellTabs(projectId, storage())) }, [projectId])
  const stateRef = useRef(state); stateRef.current = state
  const update = useCallback((next: ShellTabs) => {
    setState(next)
    writeShellTabs(projectId, next, storage())
  }, [projectId])
  // Closing a terminal ends its shell (and whatever it started); the others keep running.
  const stopShells = (shells: number[]) => {
    for (const shell of shells) void api.post(`/api/agent-profiles/${profileId}/projects/${encodeURIComponent(projectId)}/shell/stop${shell > 1 ? `?tab=${shell}` : ''}`).catch(() => undefined)
  }
  const shownIndex = Math.max(0, shellTabIndex(state, state.active))
  const shown = state.tabs[shownIndex] ?? [state.active]
  const closeTab = (index: number) => {
    if (state.tabs.length <= 1) return
    stopShells(state.tabs[index] ?? [])
    update(closeShellTab(state, index))
  }
  const closePane = (shell: number) => {
    const next = closeShellPane(state, shell)
    if (next === state) return
    stopShells([shell])
    update(next)
  }
  const focusPane = (shell: number) => { if (stateRef.current.active !== shell) update({ ...stateRef.current, active: shell }) }
  // Tab shortcuts typed in any terminal (new terminal, split down, switch to tab 1..3).
  const onTabAction = (action: ShellAction) => {
    if (action === 'newTab') update(addShellTab(state))
    if (action === 'split') update(splitShellDown(state))
    const wanted = action === 'tab1' ? 0 : action === 'tab2' ? 1 : action === 'tab3' ? 2 : -1
    if (wanted >= 0 && state.tabs[wanted]) update({ ...state, active: state.tabs[wanted][0] })
  }
  // Dragging the line between two stacked terminals moves their heights; saved when the drag ends.
  const paneRefs = useRef(new Map<number, HTMLDivElement>())
  const startResize = (event: ReactPointerEvent<HTMLDivElement>, above: number, below: number) => {
    const top = paneRefs.current.get(above), bottom = paneRefs.current.get(below)
    if (!top || !bottom) return
    event.preventDefault()
    const handle = event.currentTarget
    handle.setPointerCapture(event.pointerId)
    const startY = event.clientY
    const sizes = stateRef.current.sizes ?? {}
    const weights: [number, number] = [sizes[above] ?? 1, sizes[below] ?? 1]
    const heights: [number, number] = [top.getBoundingClientRect().height, bottom.getBoundingClientRect().height]
    const move = (moveEvent: PointerEvent) => {
      const [a, b] = resizeShellPanes(weights, heights, moveEvent.clientY - startY)
      setState(current => ({ ...current, sizes: { ...current.sizes, [above]: a, [below]: b } }))
    }
    const end = () => {
      handle.removeEventListener('pointermove', move)
      handle.removeEventListener('pointerup', end)
      handle.removeEventListener('pointercancel', end)
      writeShellTabs(projectId, stateRef.current, storage())
    }
    handle.addEventListener('pointermove', move)
    handle.addEventListener('pointerup', end)
    handle.addEventListener('pointercancel', end)
  }
  const tabStrip = (
    <div className="flex min-w-0 items-center gap-0.5 overflow-x-auto" role="tablist" aria-label="Terminals">
      {state.tabs.map((group, index) => {
        const selected = index === shownIndex
        const label = `Terminal ${group.join(' | ')}`
        return (
          <div key={group[0]} className={`group flex items-center rounded-md ${selected ? 'bg-muted text-foreground' : 'text-muted-foreground hover:bg-muted/60 hover:text-foreground'}`}>
            <button type="button" role="tab" aria-selected={selected} onClick={() => update({ ...state, active: group[0] })} className="flex items-center gap-1 whitespace-nowrap px-2 py-0.5 font-medium" data-testid={`code-shell-tab-${group[0]}`}>
              <TerminalIcon className="h-3 w-3" /> {label}
            </button>
            {state.tabs.length > 1 && (
              <button type="button" onClick={() => closeTab(index)} className="mr-1 rounded p-0.5 opacity-60 hover:bg-muted hover:opacity-100" title={`Close ${label} (stops ${group.length > 1 ? 'them' : 'it'})`} aria-label={`Close ${label}`}>
                <X className="h-3 w-3" />
              </button>
            )}
          </div>
        )
      })}
      <button type="button" onClick={() => update(addShellTab(state))} className={toolbarButton} title={`New terminal (${shellShortcutLabel('newTab', IS_MAC)})`} aria-label="New terminal" data-testid="code-shell-new-tab">
        <Plus className="h-3.5 w-3.5" />
      </button>
    </div>
  )
  const split = shown.length > 1
  // One flat list keyed by shell, so a terminal is never remounted (and reconnected) when tabs or splits around it change.
  const children: ReactNode[] = []
  state.tabs.forEach((group, index) => {
    const visible = index === shownIndex
    group.forEach((shell, position) => {
      if (visible && position > 0) {
        const above = group[position - 1]
        children.push(
          <div key={`line-${shell}`} role="separator" aria-orientation="horizontal" aria-label="Drag to resize the terminals" title="Drag to resize"
            onPointerDown={event => startResize(event, above, shell)}
            className="h-1 shrink-0 cursor-row-resize bg-border transition-colors hover:bg-primary" />,
        )
      }
      children.push(
        <div key={shell} ref={element => { if (element) paneRefs.current.set(shell, element); else paneRefs.current.delete(shell) }}
          className={visible ? 'flex min-h-0 flex-col' : 'hidden'}
          style={visible ? { flex: `${state.sizes?.[shell] ?? 1} 1 0px`, minHeight: split ? SHELL_PANE_MIN_HEIGHT : undefined } : undefined}
          onFocusCapture={() => focusPane(shell)}>
          <CodeShellTerminal projectId={projectId} chatContextTabId={chatContextTabId} tab={shell} active={visible}
            focused={visible && shell === state.active} split={visible && split}
            header={position === 0 ? tabStrip : <span className="flex min-w-0 items-center gap-1 whitespace-nowrap px-2 py-0.5 font-medium text-foreground"><TerminalIcon className="h-3 w-3" /> Terminal {shell}</span>}
            onClose={visible && split ? () => closePane(shell) : undefined}
            onTabAction={onTabAction} />
        </div>,
      )
    })
  })
  return <div className="flex h-full min-h-0 flex-col">{children}</div>
}

/** Pinned left-menu Terminal host (#6512): internal tabs + recursive horizontal/vertical splits with single-bar mode when unsplit. */
export function PinnedCodeShellTerminal({
  projectId,
  chatContextTabId,
  tab,
  pages,
  activePageId,
  layout,
  focusedShell,
  title,
  active = true,
  statusPortal,
  actionsPortal,
  onFocusPane,
  onNewTerminal,
  onSplitPane,
  onClosePane,
  onResizeSplit,
  onMoveToRightPane,
}: {
  projectId: string
  chatContextTabId?: string
  tab: number
  pages?: SidebarTerminalPage[]
  activePageId?: string
  layout?: TerminalSplitNode
  focusedShell?: number
  title: string
  active?: boolean
  statusPortal?: HTMLElement | null
  actionsPortal?: HTMLElement | null
  onFocusPane?: (shell: number) => void
  onNewTerminal?: () => void
  onSplitPane?: (direction: TerminalSplitDirection, targetShell: number) => number | null
  onClosePane?: (shell: number) => void
  onResizeSplit?: (splitId: string, sizes: number[]) => void
  onMoveToRightPane?: () => void
}) {
  const { profileId } = useProjectProduct()
  const resolvedPages: SidebarTerminalPage[] = pages && pages.length > 0
    ? pages
    : [{ id: 'default', title, layout: layout ?? { type: 'pane', shell: tab } }]
  const shownPage = (activePageId ? resolvedPages.find(p => p.id === activePageId) : undefined) ?? resolvedPages[0]
  const [liveSplitSizes, setLiveSplitSizes] = useState<Record<string, number[]>>({})
  const liveSplitSizesRef = useRef(liveSplitSizes)
  liveSplitSizesRef.current = liveSplitSizes
  const branchRefs = useRef(new Map<string, HTMLDivElement>())

  const stopShell = useCallback((shell: number) => {
    void api.post(`/api/agent-profiles/${profileId}/projects/${encodeURIComponent(projectId)}/shell/stop${shell > 1 ? `?tab=${shell}` : ''}`).catch(() => undefined)
  }, [profileId, projectId])

  const handleTabActionForPane = useCallback((paneShell: number, action: ShellAction) => {
    if (action === 'newTab') onNewTerminal?.()
    if (action === 'split') {
      const created = onSplitPane?.('vertical', paneShell)
      if (typeof created === 'number') onFocusPane?.(created)
    }
    if (action === 'splitRight') {
      const created = onSplitPane?.('horizontal', paneShell)
      if (typeof created === 'number') onFocusPane?.(created)
    }
  }, [onNewTerminal, onSplitPane, onFocusPane])

  const startResize = (
    event: ReactPointerEvent<HTMLDivElement>,
    node: Extract<TerminalSplitNode, { type: 'split' }>,
    indexA: number,
    indexB: number,
  ) => {
    const keyA = `${node.id}:${indexA}`
    const keyB = `${node.id}:${indexB}`
    const elA = branchRefs.current.get(keyA)
    const elB = branchRefs.current.get(keyB)
    if (!elA || !elB) return
    event.preventDefault()
    const handle = event.currentTarget
    handle.setPointerCapture(event.pointerId)
    const horizontal = node.direction === 'horizontal'
    const startPos = horizontal ? event.clientX : event.clientY
    const currentSizes = liveSplitSizesRef.current[node.id] ?? (node.sizes && node.sizes.length === node.children.length ? node.sizes : node.children.map(() => 1))
    const baseSizes = [...currentSizes]
    const weights: [number, number] = [baseSizes[indexA] ?? 1, baseSizes[indexB] ?? 1]
    const rectA = elA.getBoundingClientRect()
    const rectB = elB.getBoundingClientRect()
    const spans: [number, number] = horizontal ? [rectA.width, rectB.width] : [rectA.height, rectB.height]
    const minSpan = horizontal ? SHELL_PANE_MIN_WIDTH : SHELL_PANE_MIN_HEIGHT
    const move = (moveEvent: PointerEvent) => {
      const delta = (horizontal ? moveEvent.clientX : moveEvent.clientY) - startPos
      const [a, b] = resizeShellPanes(weights, spans, delta, minSpan)
      const next = [...baseSizes]
      next[indexA] = a
      next[indexB] = b
      setLiveSplitSizes(prev => ({ ...prev, [node.id]: next }))
    }
    const end = () => {
      handle.removeEventListener('pointermove', move)
      handle.removeEventListener('pointerup', end)
      handle.removeEventListener('pointercancel', end)
      const finalSizes = liveSplitSizesRef.current[node.id]
      if (finalSizes) {
        onResizeSplit?.(node.id, finalSizes)
        setLiveSplitSizes(prev => {
          const rest = { ...prev }
          delete rest[node.id]
          return rest
        })
      }
    }
    handle.addEventListener('pointermove', move)
    handle.addEventListener('pointerup', end)
    handle.addEventListener('pointercancel', end)
  }

  const renderPage = (page: SidebarTerminalPage) => {
    const isPageVisible = active && page.id === shownPage.id
    const pageShells = collectLayoutShells(page.layout)
    const pageSplit = page.layout.type === 'split'
    const firstShell = pageShells[0] ?? tab
    const activeFocused = focusedShell && pageShells.includes(focusedShell) ? focusedShell : firstShell
    const handleClosePane = (shell: number) => {
      if (pageShells.length <= 1) return
      stopShell(shell)
      onClosePane?.(shell)
    }

    const renderNode = (node: TerminalSplitNode): ReactNode => {
      if (node.type === 'pane') {
        const shell = node.shell
        return (
          <div
            key={`pane-${shell}`}
            className="flex h-full min-h-0 min-w-0 flex-1 flex-col overflow-hidden"
            onFocusCapture={() => onFocusPane?.(shell)}
          >
            <CodeShellTerminal
              projectId={projectId}
              chatContextTabId={chatContextTabId}
              tab={shell}
              active={isPageVisible}
              focused={isPageVisible && shell === activeFocused}
              split={pageSplit}
              allowSplitRight={!pageSplit}
              hideBar={!pageSplit}
              compactPaneBar={pageSplit}
              statusPortal={isPageVisible && !pageSplit ? statusPortal : null}
              actionsPortal={isPageVisible && !pageSplit ? actionsPortal : null}
              onMoveToRightPane={isPageVisible && !pageSplit ? onMoveToRightPane : undefined}
              header={
                <span className="flex min-w-0 items-center gap-1.5 whitespace-nowrap px-1 py-0.5 font-medium text-foreground">
                  <span className="truncate">{shell === firstShell && resolvedPages.length === 1 ? title : `Terminal ${shell}`}</span>
                </span>
              }
              onClose={pageSplit ? () => handleClosePane(shell) : undefined}
              onTabAction={action => handleTabActionForPane(shell, action)}
            />
          </div>
        )
      }

      const horizontal = node.direction === 'horizontal'
      const weights = liveSplitSizes[node.id] ?? (node.sizes && node.sizes.length === node.children.length ? node.sizes : node.children.map(() => 1))
      const items: ReactNode[] = []
      node.children.forEach((child, index) => {
        if (index > 0) {
          items.push(
            <div
              key={`sep-${node.id}-${index}`}
              role="separator"
              aria-orientation={horizontal ? 'vertical' : 'horizontal'}
              aria-label="Drag to resize the terminals"
              title="Drag to resize"
              onPointerDown={event => startResize(event, node, index - 1, index)}
              className={
                horizontal
                  ? 'w-1 shrink-0 cursor-col-resize bg-border transition-colors hover:bg-primary'
                  : 'h-1 shrink-0 cursor-row-resize bg-border transition-colors hover:bg-primary'
              }
            />,
          )
        }
        const branchKey = `${node.id}:${index}`
        const childKey = child.type === 'pane' ? `shell-${child.shell}` : `split-${child.id}`
        items.push(
          <div
            key={childKey}
            ref={element => {
              if (element) branchRefs.current.set(branchKey, element)
              else branchRefs.current.delete(branchKey)
            }}
            className="flex min-h-0 min-w-0 flex-col overflow-hidden"
            style={{
              flex: `${weights[index] ?? 1} 1 0px`,
              minWidth: horizontal ? SHELL_PANE_MIN_WIDTH : undefined,
              minHeight: !horizontal ? SHELL_PANE_MIN_HEIGHT : undefined,
            }}
          >
            {renderNode(child)}
          </div>,
        )
      })

      return (
        <div
          key={`group-${node.id}`}
          data-testid={`pinned-terminal-split-${node.direction}`}
          className={`flex h-full min-h-0 min-w-0 flex-1 overflow-hidden ${horizontal ? 'flex-row' : 'flex-col'}`}
        >
          {items}
        </div>
      )
    }

    return (
      <div
        key={page.id}
        className={isPageVisible ? 'flex h-full min-h-0 min-w-0 flex-1 flex-col overflow-hidden' : 'hidden'}
      >
        {renderNode(page.layout)}
      </div>
    )
  }

  return <div className="flex h-full min-h-0 min-w-0 flex-col overflow-hidden">{resolvedPages.map(renderPage)}</div>
}

// One terminal. `active` means its tab is shown; `focused` means it has the keyboard (one of a split). In a split each terminal keeps
// its actions on its own bar, with ✕ to close just that one.
function CodeShellTerminal({
  projectId,
  chatContextTabId,
  tab,
  active,
  focused,
  split,
  header,
  onClose,
  onTabAction,
  allowSplitRight = false,
  hideBar = false,
  compactPaneBar = false,
  statusPortal = null,
  actionsPortal = null,
  onMoveToRightPane,
}: {
  projectId: string
  chatContextTabId?: string
  tab: number
  active: boolean
  focused: boolean
  split: boolean
  header: ReactNode
  onClose?: () => void
  onTabAction: (action: ShellAction) => void
  allowSplitRight?: boolean
  hideBar?: boolean
  compactPaneBar?: boolean
  statusPortal?: HTMLElement | null
  actionsPortal?: HTMLElement | null
  onMoveToRightPane?: () => void
}) {
  const { profileId } = useProjectProduct()
  const { theme } = useTheme()
  const [menuOpen, setMenuOpen] = useState(false)
  const contextRef = useRef<ReturnType<typeof trackTerminalContext> | null>(null)
  const contextRequest = useRef<AbortController | null>(null)
  const [selectedContext, setSelectedContext] = useState<TerminalContextSelection>()
  const [contextPreview, setContextPreview] = useState<{ destination: ChatContextDestination; selection: TerminalContextSelection }>()
  const [contextError, setContextError] = useState('')
  const [addingContext, setAddingContext] = useState(false)
  const destinationRef = useRef(chatContextTabId)
  destinationRef.current = chatContextTabId
  const activeRef = useRef(active); activeRef.current = active
  const focusedRef = useRef(focused); focusedRef.current = focused
  useEffect(() => { contextRequest.current?.abort(); setContextPreview(undefined); setContextError('') }, [chatContextTabId, active, projectId])
  useEffect(() => () => contextRequest.current?.abort(), [])
  const previewContext = () => {
    const destination = destinationRef.current && captureChatContextDestination(destinationRef.current)
    const selection = contextRef.current?.take()
    if (!destination || destination.projectId !== projectId || !selection) return
    setContextPreview({ destination, selection }); setMenuOpen(false); setContextError('')
  }
  const addContext = async () => {
    const preview = contextPreview, controller = new AbortController()
    if (!preview || !activeRef.current || !isChatContextDestinationCurrent(preview.destination)) { setContextPreview(undefined); return }
    contextRequest.current?.abort(); contextRequest.current = controller; setAddingContext(true)
    try {
      const captured = await requestTerminalContext(preview.destination, tab, preview.selection, controller.signal)
      if (controller.signal.aborted || !activeRef.current || contextRequest.current !== controller) return
      if (!stageCapturedChatContext(preview.destination, captured)) throw new Error('changed')
      setContextPreview(undefined)
    } catch { if (!controller.signal.aborted) setContextError('This selection could not be added. Select the output again in the intended chat.') }
    finally { if (contextRequest.current === controller) setAddingContext(false) }
  }
  const menuRef = useRef<HTMLDivElement>(null)
  // The key handler is installed once per terminal; it calls the latest actions through this ref.
  const actionRef = useRef<(action: ShellAction) => void>(() => undefined)
  const hostRef = useRef<HTMLDivElement>(null)
  const termRef = useRef<XTerm | null>(null)
  const searchRef = useRef<SearchAddon | null>(null)
  const fitRef = useRef<FitAddon | null>(null)
  const socketRef = useRef<WebSocket | null>(null)
  const attemptRef = useRef(0)
  const [failure, setFailure] = useState('')
  const themeRef = useRef(theme)
  const fontSizeRef = useRef(readShellFontSize(RAW_XTERM_FONT_SIZE, storage()))
  const [colourScheme, setColourScheme] = useState<ShellThemeName>(() => readShellTheme(storage()))
  const schemeRef = useRef(colourScheme)
  schemeRef.current = colourScheme
  const [state, setState] = useState<ShellState>('connecting')
  const [generation, setGeneration] = useState(0)
  const [fontSize, setFontSize] = useState(fontSizeRef.current)
  const [expanded, setExpanded] = useState(false)
  useEffect(() => { if (state !== 'connected') { contextRequest.current?.abort(); setContextPreview(undefined); setAddingContext(false) } }, [state, generation])
  const [searchOpen, setSearchOpen] = useState(false)
  const [query, setQuery] = useState('')
  const searchInputRef = useRef<HTMLInputElement>(null)
  themeRef.current = theme

  useEffect(() => {
    const host = hostRef.current
    if (!host) return
    let disposed = false
    let reconnectTimer: ReturnType<typeof setTimeout> | undefined
    const term = new XTerm({
      allowProposedApi: true,
      cursorBlink: true,
      fontFamily: RAW_XTERM_FONT_FAMILY,
      fontSize: fontSizeRef.current,
      fontWeight: 400,
      fontWeightBold: 600,
      scrollback: 10000,
      macOptionIsMeta: true,
      theme: shellTheme(schemeRef.current, RAW_XTERM_THEMES[themeRef.current]),
    })
    const fit = new FitAddon()
    fitRef.current = fit
    const search = new SearchAddon()
    term.loadAddon(fit)
    term.loadAddon(search)
    term.loadAddon(new Unicode11Addon())
    term.loadAddon(new WebLinksAddon((event, uri) => {
      event.preventDefault()
      if (isOpenableTerminalLink(uri)) window.open(uri, '_blank', 'noopener,noreferrer')
    }))
    term.open(host)
    term.unicode.activeVersion = '11'
    try {
      // Drawn by the GPU when it can; xterm falls back to its own renderer if the context is lost or WebGL is unavailable.
      const webgl = new WebglAddon()
      webgl.onContextLoss(() => webgl.dispose())
      term.loadAddon(webgl)
    } catch { /* no WebGL: the default renderer is fine */ }
    try { fit.fit() } catch { /* hidden pane */ }
    const context = trackTerminalContext(term)
    contextRef.current = context
    const clearContext = () => { context.clear(); setSelectedContext(undefined) }
    const contextSelection = term.onSelectionChange(() => setSelectedContext(context.take()))
    const contextBuffer = term.buffer.onBufferChange(() => clearContext())
    termRef.current = term
    searchRef.current = search

    term.attachCustomKeyEventHandler(event => {
      if (event.type !== 'keydown') return true
      if (isTerminalPasteShortcut(event)) return false
      const action = shellShortcut(event, IS_MAC)
      if (!action) return true
      event.preventDefault()
      actionRef.current(action)
      return false
    })

    const encoder = new TextEncoder()
    const connect = async () => {
      if (disposed) return
      const desktop = window.electronAPI
      const version = await desktop?.getAppVersion?.().catch(() => APP_VERSION) ?? APP_VERSION
      if (disposed) return
      const kind = desktop ? (IS_MAC ? 'mac_app' : 'desktop_app') : 'browser'
      const socket = new WebSocket(shellStreamUrl(projectId, term.cols || 80, term.rows || 24, projectApiBase(projectId) || window.location.origin, getAuthToken(), tab, profileId, { kind, version }))
      socket.binaryType = 'arraybuffer'
      socketRef.current = socket
      const attempts = attemptRef.current
      socket.onopen = () => {
        clearContext()
        attemptRef.current = 0
        setState('connected')
        // Only the terminal that has the keyboard takes it; the others in a split connect quietly.
        if (focusedRef.current) term.focus()
        // The size may have changed while connecting.
        try { fit.fit() } catch { /* hidden pane */ }
      }
      socket.onmessage = event => {
        setFailure('')
        term.write(event.data instanceof ArrayBuffer ? new Uint8Array(event.data) : String(event.data))
      }
      socket.onclose = event => {
        clearContext()
        if (disposed) return
        // The server accepts and closes a terminal it could not start, to say why.
        if (event.code === SHELL_START_FAILED_CLOSE) {
          attemptRef.current = attempts
          setFailure(event.reason || 'The terminal could not start.')
        }
        setState(current => {
          if (current === 'stopped') return current
          if (attemptRef.current < SHELL_RECONNECT_ATTEMPTS) {
            reconnectTimer = setTimeout(connect, shellReconnectDelayMs(attemptRef.current))
            attemptRef.current += 1
            return 'reconnecting'
          }
          return 'closed'
        })
      }
    }
    setState('connecting')
    setFailure('')
    attemptRef.current = 0
    connect()

    // The wheel scrolls tmux's history on the server (tmux repaints its screen, so the browser keeps no history of its own; its
    // mouse is off so a drag is the browser's selection). Wheel movement adds up and is sent at most once per frame, so a trackpad
    // makes a few messages, not dozens; the first keystroke after scrolling back returns to the prompt.
    let wheelPixels = 0
    let pendingLines = 0
    let frame = 0
    let scrolledBack = false
    const flushScroll = () => {
      frame = 0
      const socket = socketRef.current
      if (pendingLines !== 0 && socket && socket.readyState === WebSocket.OPEN) {
        socket.send(JSON.stringify({ type: 'scroll', lines: pendingLines }))
      }
      pendingLines = 0
    }
    term.attachCustomWheelEventHandler(event => {
      clearContext()
      wheelPixels += event.deltaMode === 1 ? event.deltaY * 16 : event.deltaY
      const lines = Math.trunc(wheelPixels / 16)
      if (lines !== 0) {
        wheelPixels -= lines * 16
        if (lines < 0) scrolledBack = true
        pendingLines -= lines
        if (!frame) frame = requestAnimationFrame(flushScroll)
      }
      return false
    })
    const input = term.onData(data => {
      clearContext()
      const socket = socketRef.current
      if (!socket || socket.readyState !== WebSocket.OPEN) return
      if (scrolledBack) {
        scrolledBack = false
        socket.send(JSON.stringify({ type: 'scroll', cancel: true }))
      }
      socket.send(encoder.encode(data))
    })
    const resize = term.onResize(({ cols, rows }) => {
      clearContext()
      const socket = socketRef.current
      if (socket && socket.readyState === WebSocket.OPEN) socket.send(JSON.stringify({ type: 'resize', cols, rows }))
    })
    const observer = new ResizeObserver(() => { try { fit.fit() } catch { /* hidden pane */ } })
    observer.observe(host)
    return () => {
      disposed = true
      if (reconnectTimer) clearTimeout(reconnectTimer)
      observer.disconnect()
      context.dispose(); contextSelection.dispose(); contextBuffer.dispose(); contextRef.current = null
      input.dispose()
      resize.dispose()
      socketRef.current?.close()
      socketRef.current = null
      termRef.current = null
      searchRef.current = null
      term.dispose()
    }
  }, [projectId, tab, generation, profileId])

  // A tab shown again is fitted to the space it now has (a hidden one has none); the terminal with the keyboard takes it.
  useEffect(() => {
    if (!active) return
    const frame = requestAnimationFrame(() => {
      try { fitRef.current?.fit() } catch { /* hidden pane */ }
      if (focused && !termRef.current?.textarea?.matches(':focus')) termRef.current?.focus()
    })
    return () => cancelAnimationFrame(frame)
  }, [active, focused])

  // The colour scheme (and, for Classic, the app's light/dark switch) recolors the terminal in place.
  useEffect(() => {
    if (termRef.current) termRef.current.options.theme = shellTheme(colourScheme, RAW_XTERM_THEMES[theme])
  }, [theme, colourScheme])

  const switchColourScheme = () => {
    const next = nextShellTheme(colourScheme)
    setColourScheme(next)
    try { storage()?.setItem(SHELL_THEME_KEY, next) } catch { /* private window */ }
  }

  const changeFontSize = useCallback((delta: number) => {
    const next = clampShellFontSize(fontSizeRef.current + delta, RAW_XTERM_FONT_SIZE)
    fontSizeRef.current = next
    setFontSize(next)
    if (termRef.current) termRef.current.options.fontSize = next
    try { storage()?.setItem(SHELL_FONT_SIZE_KEY, String(next)) } catch { /* private window */ }
  }, [])

  const runSearch = useCallback((direction: 'next' | 'previous', text = query) => {
    const addon = searchRef.current
    if (!addon || !text) return
    const options = { decorations: SEARCH_DECORATIONS }
    if (direction === 'next') addon.findNext(text, options)
    else addon.findPrevious(text, options)
  }, [query])

  const closeSearch = () => {
    setSearchOpen(false)
    searchRef.current?.clearDecorations()
    termRef.current?.focus()
  }

  const copySelection = async () => {
    const text = termRef.current?.getSelection()
    if (text) {
      try { await navigator.clipboard.writeText(text) } catch { /* clipboard blocked */ }
    }
    termRef.current?.focus()
  }

  const pasteClipboard = async () => {
    try {
      const text = await navigator.clipboard.readText()
      if (text) termRef.current?.paste(text)
    } catch { /* clipboard blocked: Ctrl/Cmd+V in the terminal still works */ }
    termRef.current?.focus()
  }

  const stop = async () => {
    setState('stopped')
    socketRef.current?.close()
    try {
      await api.post(`/api/agent-profiles/${profileId}/projects/${encodeURIComponent(projectId)}/shell/stop${tab > 1 ? `?tab=${tab}` : ''}`)
    } catch {
      // The shell also stops on its own after 30 idle minutes.
    }
  }

  const runAction = (action: ShellAction) => {
    setMenuOpen(false)
    switch (action) {
      case 'search': setSearchOpen(true); requestAnimationFrame(() => searchInputRef.current?.focus()); return
      case 'copy': void copySelection(); return
      case 'paste': void pasteClipboard(); return
      case 'clear': contextRef.current?.clear(); setSelectedContext(undefined); termRef.current?.clear(); termRef.current?.focus(); return
      case 'larger': changeFontSize(1); return
      case 'smaller': changeFontSize(-1); return
      case 'fullscreen': setExpanded(value => !value); return
      default: onTabAction(action)
    }
  }
  actionRef.current = runAction

  useEffect(() => {
    if (!menuOpen) return
    const closeOnOutsideClick = (event: MouseEvent) => { if (!menuRef.current?.contains(event.target as Node)) setMenuOpen(false) }
    const closeOnEscape = (event: KeyboardEvent) => { if (event.key === 'Escape') { setMenuOpen(false); termRef.current?.focus() } }
    document.addEventListener('mousedown', closeOnOutsideClick)
    document.addEventListener('keydown', closeOnEscape)
    return () => {
      document.removeEventListener('mousedown', closeOnOutsideClick)
      document.removeEventListener('keydown', closeOnEscape)
    }
  }, [menuOpen])

  const menuItem = (label: string, action: ShellAction, icon: ReactNode, disabled = false) => (
    <button type="button" role="menuitem" disabled={disabled} onClick={() => runAction(action)}
      className="flex w-full items-center gap-2 rounded px-2 py-1.5 text-left text-xs text-foreground hover:bg-muted disabled:opacity-40">
      <span className="text-muted-foreground">{icon}</span>
      <span className="flex-1">{label}</span>
      <span className="font-mono text-[10px] text-muted-foreground">{shellShortcutLabel(action, IS_MAC)}</span>
    </button>
  )

  const statusLabel = state === 'connecting' ? 'Connecting…'
    : state === 'reconnecting' ? 'Reconnecting…'
      : state === 'closed' ? 'Disconnected'
        : state === 'stopped' ? 'Stopped'
          : 'Connected'
  const dot = state === 'connected' ? 'bg-emerald-500' : state === 'connecting' || state === 'reconnecting' ? 'bg-amber-500' : 'bg-muted-foreground/60'
  const themeBackground = shellTheme(colourScheme, RAW_XTERM_THEMES[theme]).background

  const failureLine = failure && (
    <p role="alert" data-testid="code-shell-failure" className="border-b border-border px-3 py-2 text-xs text-destructive">The terminal could not start: {failure}</p>
  )

  const statusIndicator = (
    <span className="flex shrink-0 items-center gap-1.5 text-xs text-muted-foreground" aria-live="polite" title={`${statusLabel} · runs in this project’s folder`}>
      <span className={`h-1.5 w-1.5 rounded-full ${dot}`} aria-hidden />
      {state === 'connecting' || state === 'reconnecting' ? <Loader2 className="h-3 w-3 animate-spin" aria-hidden /> : null}
      {/* Connected is the dot alone; anything else is said in words. */}
      <span className={state === 'connected' ? 'sr-only' : ''}>{statusLabel}</span>
      {(state === 'closed' || state === 'stopped') && hideBar && (
        <button type="button" onClick={() => setGeneration(value => value + 1)} className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-xs text-foreground hover:bg-muted">
          <RefreshCw className="h-3 w-3" /> {state === 'stopped' ? 'Start' : 'Reconnect'}
        </button>
      )}
    </span>
  )

  const menuDropdown = (
    <div ref={menuRef} className="relative">
      <button type="button" className={toolbarButton} title="Terminal menu" aria-label="Terminal menu" aria-haspopup="menu" aria-expanded={menuOpen} onClick={() => setMenuOpen(open => !open)} data-testid="code-shell-menu">
        <MoreHorizontal className="h-3.5 w-3.5" />
      </button>
      {menuOpen && (
        <div role="menu" aria-label="Terminal" className="absolute right-0 top-[calc(100%+4px)] z-50 w-64 rounded-lg border border-border bg-popover p-1 shadow-xl">
          {chatContextTabId && <button type="button" role="menuitem" disabled={!selectedContext || !active || state !== 'connected'} onClick={previewContext} title="Select output from the most recent completed command. Repainted history has no reliable command label." className="flex w-full items-center gap-2 rounded px-2 py-1.5 text-left text-xs text-foreground hover:bg-muted disabled:opacity-40"><MessageSquarePlus className="h-3.5 w-3.5" /> Add to chat</button>}
          {menuItem('Copy selection', 'copy', <Copy className="h-3.5 w-3.5" />)}
          {menuItem('Paste', 'paste', <ClipboardPaste className="h-3.5 w-3.5" />)}
          {menuItem('Clear screen', 'clear', <Eraser className="h-3.5 w-3.5" />)}
          {menuItem('Search', 'search', <Search className="h-3.5 w-3.5" />)}
          <div className="my-1 h-px bg-border" />
          {menuItem('Larger text', 'larger', <Plus className="h-3.5 w-3.5" />, fontSize >= 22)}
          {menuItem('Smaller text', 'smaller', <Minus className="h-3.5 w-3.5" />, fontSize <= 10)}
          <button type="button" role="menuitem" onClick={() => { switchColourScheme(); setMenuOpen(false) }}
            className="flex w-full items-center gap-2 rounded px-2 py-1.5 text-left text-xs text-foreground hover:bg-muted">
            <span className="text-muted-foreground"><Palette className="h-3.5 w-3.5" /></span>
            <span className="flex-1">Colours: {SHELL_THEME_LABELS[colourScheme]}</span>
            <span className="text-[10px] text-muted-foreground">→ {SHELL_THEME_LABELS[nextShellTheme(colourScheme)]}</span>
          </button>
          {menuItem(expanded ? 'Exit full screen' : 'Full screen', 'fullscreen', expanded ? <Minimize2 className="h-3.5 w-3.5" /> : <Maximize2 className="h-3.5 w-3.5" />)}
          <div className="my-1 h-px bg-border" />
          {allowSplitRight && menuItem('Split right', 'splitRight', <Columns2 className="h-3.5 w-3.5" />)}
          {menuItem('Split down', 'split', <Rows2 className="h-3.5 w-3.5" />)}
          {menuItem('New terminal', 'newTab', <TerminalIcon className="h-3.5 w-3.5" />)}
          {(hideBar || compactPaneBar) && (
            <>
              <div className="my-1 h-px bg-border" />
              {state === 'closed' || state === 'stopped' ? (
                <button type="button" role="menuitem" onClick={() => { setMenuOpen(false); setGeneration(value => value + 1) }}
                  className="flex w-full items-center gap-2 rounded px-2 py-1.5 text-left text-xs text-foreground hover:bg-muted">
                  <RefreshCw className="h-3.5 w-3.5 text-muted-foreground" />
                  <span className="flex-1">{state === 'stopped' ? 'Start terminal' : 'Reconnect'}</span>
                </button>
              ) : (
                <button type="button" role="menuitem" onClick={() => { setMenuOpen(false); void stop() }}
                  className="flex w-full items-center gap-2 rounded px-2 py-1.5 text-left text-xs text-foreground hover:bg-muted">
                  <Power className="h-3.5 w-3.5 text-muted-foreground" />
                  <span className="flex-1">Stop terminal</span>
                </button>
              )}
              {onMoveToRightPane && (
                <button type="button" role="menuitem" onClick={() => { setMenuOpen(false); onMoveToRightPane() }}
                  className="flex w-full items-center gap-2 rounded px-2 py-1.5 text-left text-xs text-foreground hover:bg-muted">
                  <PanelRight className="h-3.5 w-3.5 text-muted-foreground" />
                  <span className="flex-1">Move to right pane</span>
                </button>
              )}
            </>
          )}
          <p className="px-2 pb-1 pt-0.5 text-[10px] text-muted-foreground">Text size {fontSize}</p>
        </div>
      )}
    </div>
  )

  return (
    <div className={`${active ? 'flex' : 'hidden'} min-h-0 min-w-0 flex-col overflow-hidden bg-background ${expanded ? 'fixed inset-0 z-50' : 'h-full'}`} data-testid="code-shell-panel" data-tab={tab}>
      {hideBar && statusPortal && createPortal(statusIndicator, statusPortal)}
      {hideBar && actionsPortal && createPortal(
        <div className="inline-flex items-center gap-0.5">
          <button type="button" className={toolbarButton} title={`Search (${shellShortcutLabel('search', IS_MAC)})`} aria-label="Search the terminal" onClick={() => runAction('search')}><Search className="h-3.5 w-3.5" /></button>
          {menuDropdown}
        </div>,
        actionsPortal,
      )}
      {contextPreview && <div role="dialog" aria-label="Add terminal selection to chat" onKeyDown={event => { if (event.key === 'Escape') { event.stopPropagation(); contextRequest.current?.abort(); setContextPreview(undefined) } }} className="absolute inset-x-4 top-12 z-50 mx-auto max-w-lg rounded-xl border border-border bg-background p-4 text-foreground shadow-xl">
        <h3 className="text-sm font-medium">Terminal selection</h3>
        <p className="my-2 break-all font-mono text-xs text-muted-foreground">{contextPreview.selection.command}</p>
        <pre className="max-h-48 overflow-auto whitespace-pre-wrap break-words rounded bg-muted p-3 text-xs">{contextPreview.selection.text}</pre>
        {contextError && <p role="alert" className="mt-2 text-xs text-destructive">{contextError}</p>}
        <div className="mt-3 flex justify-end gap-2"><button type="button" onClick={() => { contextRequest.current?.abort(); setContextPreview(undefined); setAddingContext(false) }} className="rounded px-3 py-1.5 text-xs hover:bg-muted">Cancel</button><button type="button" disabled={addingContext} onClick={() => void addContext()} className="rounded bg-primary px-3 py-1.5 text-xs text-primary-foreground disabled:opacity-40">{addingContext ? 'Adding…' : 'Add to chat'}</button></div>
      </div>}
      {!hideBar && (
        /* One header: the terminals' tabs (or, in a split, this terminal's name), this one's state, then its actions. */
        <div className={`flex min-w-0 items-center gap-1.5 border-b border-border px-2 py-1 text-xs text-muted-foreground ${split && focused ? 'shadow-[inset_0_2px_0_hsl(var(--primary))]' : ''}`}>
          {compactPaneBar ? (
            <>
              {statusIndicator}
              {header}
            </>
          ) : (
            <>
              {header}
              <span className="ml-1">{statusIndicator}</span>
            </>
          )}
          <span className="flex-1" />
          {/* In a split every terminal keeps its actions on its own bar, so they never jump between bars as the keyboard moves. */}
          <WorkspacePanelActions local={expanded || !active || split}>
            {allowSplitRight && (
              <button type="button" className={toolbarButton} title={`Split right (${shellShortcutLabel('splitRight', IS_MAC)})`} aria-label="Split right" onClick={() => runAction('splitRight')} data-testid="code-shell-split-right"><Columns2 className="h-3.5 w-3.5" /></button>
            )}
            <button type="button" className={toolbarButton} title={`Split down (${shellShortcutLabel('split', IS_MAC)})`} aria-label="Split down" onClick={() => runAction('split')} data-testid="code-shell-split"><Rows2 className="h-3.5 w-3.5" /></button>
            {!compactPaneBar && (
              <button type="button" className={toolbarButton} title={`Search (${shellShortcutLabel('search', IS_MAC)})`} aria-label="Search the terminal" onClick={() => runAction('search')}><Search className="h-3.5 w-3.5" /></button>
            )}
            {menuDropdown}
            {!compactPaneBar ? (
              <>
                <span className="mx-0.5 h-4 w-px bg-border" aria-hidden />
                {state === 'closed' || state === 'stopped' ? (
                  <button type="button" onClick={() => setGeneration(value => value + 1)} className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 hover:bg-muted hover:text-foreground">
                    <RefreshCw className="h-3 w-3" /> {state === 'stopped' ? 'Start' : 'Reconnect'}
                  </button>
                ) : (
                  <button type="button" onClick={() => { void stop() }} title="Stop the terminal and everything it started" className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 hover:bg-muted hover:text-foreground">
                    <Power className="h-3 w-3" /> Stop
                  </button>
                )}
              </>
            ) : (state === 'closed' || state === 'stopped') ? (
              <button type="button" onClick={() => setGeneration(value => value + 1)} className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 hover:bg-muted hover:text-foreground">
                <RefreshCw className="h-3 w-3" /> {state === 'stopped' ? 'Start' : 'Reconnect'}
              </button>
            ) : null}
            {onClose && (
              <button type="button" className={toolbarButton} onClick={onClose} title={`Close Terminal ${tab} (stops it)`} aria-label={`Close Terminal ${tab}`} data-testid={`code-shell-close-${tab}`}><X className="h-3.5 w-3.5" /></button>
            )}
          </WorkspacePanelActions>
        </div>
      )}
      {failureLine}
      {searchOpen && (
        <div className="flex items-center gap-1.5 border-b border-border bg-muted/40 px-3 py-1" role="search">
          <Search className="h-3.5 w-3.5 text-muted-foreground" aria-hidden />
          <input
            ref={searchInputRef}
            value={query}
            onChange={event => { setQuery(event.target.value); runSearch('next', event.target.value) }}
            onKeyDown={event => {
              if (event.key === 'Enter') { event.preventDefault(); runSearch(event.shiftKey ? 'previous' : 'next') }
              if (event.key === 'Escape') { event.preventDefault(); closeSearch() }
            }}
            placeholder="Find in the terminal"
            aria-label="Find in the terminal"
            className="h-6 min-w-0 flex-1 bg-transparent text-xs text-foreground outline-none placeholder:text-muted-foreground"
          />
          <button type="button" className={toolbarButton} title="Previous match (Shift+Enter)" aria-label="Previous match" onClick={() => runSearch('previous')}><ChevronUp className="h-3.5 w-3.5" /></button>
          <button type="button" className={toolbarButton} title="Next match (Enter)" aria-label="Next match" onClick={() => runSearch('next')}><ChevronDown className="h-3.5 w-3.5" /></button>
          <button type="button" className={toolbarButton} title="Close (Esc)" aria-label="Close search" onClick={closeSearch}><X className="h-3.5 w-3.5" /></button>
        </div>
      )}
      <div data-theme-surface="terminal" ref={hostRef} className="min-h-0 min-w-0 flex-1 p-1.5" style={{ backgroundColor: themeBackground }} data-testid="code-shell" />
    </div>
  )
}
