import { useMemo, type HTMLAttributes, type PointerEvent, type ReactNode, type Ref } from 'react'
import { PanelLeftOpen } from 'lucide-react'
import { resolveWorkSurfaceLayout } from '../../products/work/workSurfaceLayoutResolver'
import { MobileWorkspaceNavigationContext, type MobileWorkspacePane } from './MobileWorkspaceNavigation'
import { WorkspaceTopToolbar } from './WorkspaceTopToolbar'
import { WorkspacePanelVisibilityContext } from './WorkspacePanelToggle'
import { PerfProfiler } from '../../utils/frontendPerf'

/** Complete split workspace used by Crew, Code, Vault and Brain. Product surfaces
 * supply content; pane geometry, tabs row and reopen controls have one owner. */
export function ProductWorkspaceShell({
  chatOpen, panelOpen, splitRatio, sidePaneWidth, mobilePane, onMobilePaneChange, splitRef,
  onOpenChat, onOpenWorkspace, onCloseWorkspace, onSidePaneResizeStart, onSidePaneResizeReset, tabs, toolbar, chat, workspace, divider,
  chatProps, workspaceProps, testId, compactContext = false, compactSidePane = false, toolbarWhenPanelClosed = false, showToolbar = true, navigationActive = true, retainChat = false, retainWorkspace = false, showChatReopenControl = true,
}: {
  chatOpen: boolean; panelOpen: boolean; splitRatio: number; sidePaneWidth?: number | null
  /** Products with a phone pane switch keep both panes mounted while hiding the inactive one. */
  mobilePane?: MobileWorkspacePane
  onMobilePaneChange?: (pane: MobileWorkspacePane) => void
  splitRef?: Ref<HTMLDivElement>
  onOpenChat: () => void; onOpenWorkspace: () => void
  onCloseWorkspace?: () => void
  onSidePaneResizeStart?: (event: PointerEvent<HTMLDivElement>) => void
  onSidePaneResizeReset?: () => void
  tabs: ReactNode; toolbar: ReactNode; chat: ReactNode; workspace: ReactNode; divider: ReactNode
  chatProps?: HTMLAttributes<HTMLElement>; workspaceProps?: HTMLAttributes<HTMLElement>
  compactContext?: boolean; compactSidePane?: boolean; toolbarWhenPanelClosed?: boolean
  /** Shared dashboards supply their own header, without the Builder chat tabs. */
  showToolbar?: boolean
  /** Retained hidden workspaces release shared header controls to the visible page. */
  navigationActive?: boolean
  testId?: string
  /** Secondary assistants keep an unsent draft when closed. */
  retainChat?: boolean
  /** Secondary panels keep their draft and mounted content while closed. */
  retainWorkspace?: boolean
  /** Products with an explicit Assistant action do not need the edge tab. */
  showChatReopenControl?: boolean
}) {
  const layout = resolveWorkSurfaceLayout({ chatOpen, panelOpen, splitRatio, sidePaneWidth, mobilePane, compactContext, compactSidePane })
  const chatClassName = mobilePane === 'workspace' && panelOpen
    ? `hidden md:flex ${layout.chatClassName.replace(/^flex /, '')}` : layout.chatClassName
  const workspaceClassName = mobilePane === 'chat' && chatOpen
    ? `hidden md:block ${layout.panelClassName}` : layout.panelClassName
  const panelVisibility = useMemo(
    () => (onCloseWorkspace && chatOpen ? { open: layout.showPanel, onToggle: layout.showPanel ? onCloseWorkspace : onOpenWorkspace } : null),
    [onCloseWorkspace, chatOpen, layout.showPanel, onOpenWorkspace],
  )
  const mobileNavigation = useMemo(
    () => (mobilePane && onMobilePaneChange && showChatReopenControl ? { pane: mobilePane, onChange: onMobilePaneChange } : null),
    [mobilePane, onMobilePaneChange, showChatReopenControl],
  )
  return <PerfProfiler id="workspace_shell"><WorkspacePanelVisibilityContext.Provider value={panelVisibility}><MobileWorkspaceNavigationContext.Provider value={mobileNavigation}><div className="relative h-full min-h-0 min-w-0" data-testid={testId}>
    {!chatOpen && showChatReopenControl && <button type="button" onClick={onOpenChat} title="Show chat panel" aria-label="Show chat panel"
      className="absolute left-0 top-1/2 z-30 hidden -translate-y-1/2 flex-col items-center gap-1.5 rounded-r-lg border border-l-0 border-border bg-background/95 py-3 pl-1 pr-1.5 text-muted-foreground shadow-md backdrop-blur-sm transition-colors hover:bg-muted hover:text-foreground md:flex">
      <PanelLeftOpen className="h-4 w-4" /><span className="[writing-mode:vertical-rl] text-[10px] font-semibold uppercase tracking-wider">Chat</span>
    </button>}
    <div ref={splitRef} className={layout.gridClassName} style={layout.gridStyle}>
      {showToolbar && <PerfProfiler id="header"><WorkspaceTopToolbar className={layout.toolbarClassName} navigationActive={navigationActive}>
        {tabs}{layout.showPanel || toolbarWhenPanelClosed ? toolbar : null}
      </WorkspaceTopToolbar></PerfProfiler>}
      {(layout.showChat || retainChat) && <main {...chatProps} hidden={!layout.showChat} style={{ ...chatProps?.style, ...(!layout.showChat ? { display: 'none' } : {}) }} className={chatClassName}>{chat}</main>}
      {layout.showDivider && divider}
      {(layout.showPanel || retainWorkspace) && <aside {...workspaceProps} hidden={!layout.showPanel} style={{ ...workspaceProps?.style, ...(!layout.showPanel ? { display: 'none' } : {}) }} className={`relative ${workspaceClassName}`}>
        {layout.showPanel && chatOpen && onSidePaneResizeStart && <div role="separator" aria-orientation="vertical" aria-label="Resize right panel" title="Drag to resize · double-click to reset"
          onPointerDown={onSidePaneResizeStart} onDoubleClick={onSidePaneResizeReset}
          className="absolute inset-y-0 left-0 z-20 hidden w-1.5 cursor-col-resize transition-colors hover:bg-primary/25 active:bg-primary/40 md:block" />}
        <div className="flex h-full min-h-0 min-w-0 flex-col"><PerfProfiler id="right_panel">{workspace}</PerfProfiler></div>
      </aside>}
    </div>
  </div></MobileWorkspaceNavigationContext.Provider></WorkspacePanelVisibilityContext.Provider></PerfProfiler>
}
