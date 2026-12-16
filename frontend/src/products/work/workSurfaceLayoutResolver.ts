import type { CSSProperties } from 'react'
import { CONTEXT_PANE_COLUMN, SIDE_PANE_COLUMN } from '../../components/workflow/workspaceLayoutResolver'

export interface WorkSurfaceLayoutInput {
  compactContext?: boolean
  /** Non-Dashboard/Workflow side panes (Browser, Files, Terminal, Settings, etc.) use a comfortable ~340-440px default instead of 50% width. */
  compactSidePane?: boolean
  /** Custom px width for the compact side pane after dragging its edge; absent uses SIDE_PANE_COLUMN. */
  sidePaneWidth?: number | null
  /** The menu card shows Access: up to the old side panel's width, only from the room the chat leaves free. */
  chatOpen: boolean
  panelOpen: boolean
  splitRatio: number
  /** Phone pane switch (Brain): below md only this pane is shown, so the grid
   * must not reserve a row for the hidden one. Absent: panes stack. */
  mobilePane?: 'chat' | 'workspace'
}

export interface WorkSurfaceLayout {
  gridClassName: string
  gridStyle: CSSProperties | undefined
  toolbarClassName: string
  showChat: boolean
  chatClassName: string
  showDivider: boolean
  showPanel: boolean
  panelClassName: string
}

/**
 * The single layout decision point for the Crew split. Every class and mount
 * branch for the chat/panel panes derives here from the same flags, so no
 * call site can combine them inconsistently.
 *
 * Visibility rule (shared with the Builder resolver): a pane hidden below md
 * must restore its own display at md+ (`hidden md:flex` for flex panes).
 * Restoring with `md:block` would override flex, collapse flex-1 scroll
 * regions to content height, and freeze pane scrolling.
 */
export function resolveWorkSurfaceLayout(input: WorkSurfaceLayoutInput): WorkSurfaceLayout {
  const { chatOpen, splitRatio, sidePaneWidth = null, mobilePane } = input
  const panelOpen = input.panelOpen
  const split = chatOpen && panelOpen
  // With a phone pane switch, below md only the chosen pane shows: one
  // content row, no reserved row for the hidden pane (Brain at 390 px left
  // an empty ~400 px pane above the files). Without it, panes stack.
  const singlePhonePane = split && Boolean(mobilePane)

  return {
    // Below md the two panes stack (chat above, workspace below) instead of
    // squeezing side by side into a ~60 px chat column (390 px live check).
    gridClassName: `grid h-full min-h-0 min-w-0 grid-cols-1 ${split ? `${singlePhonePane ? 'grid-rows-[auto_minmax(0,1fr)]' : 'grid-rows-[auto_minmax(0,1fr)_minmax(0,1fr)]'} md:grid-rows-[auto_minmax(0,1fr)] md:[grid-template-columns:var(--work-split-columns)]` : 'grid-rows-[auto_minmax(0,1fr)]'}`,
    gridStyle: split
      ? ({ '--work-split-columns': input.compactContext ? `minmax(240px, 1fr) ${CONTEXT_PANE_COLUMN}`
        : input.compactSidePane ? `minmax(240px, 1fr) ${sidePaneWidth ? `${Math.round(sidePaneWidth)}px` : SIDE_PANE_COLUMN}`
        : `minmax(240px, ${splitRatio}fr) minmax(240px, ${1 - splitRatio}fr)` } as CSSProperties)
      : undefined,
    toolbarClassName: `${split ? 'md:col-span-2' : ''} col-start-1 row-start-1`,
    showChat: chatOpen,
    chatClassName: `flex min-h-0 min-w-0 flex-col overflow-hidden bg-background col-start-1 row-start-2 ${panelOpen && !input.compactContext ? 'border-b border-border md:border-b-0' : ''}`,
    showDivider: split && !input.compactContext,
    showPanel: panelOpen,
    panelClassName: `min-h-0 min-w-0 overflow-hidden bg-background ${chatOpen ? `${singlePhonePane ? 'row-start-2' : 'row-start-3'} md:row-start-2 md:col-start-2` : 'row-start-2 col-start-1'}`,
  }
}

/** Developer code pane views (Changes, Files, Preview, Terminal) that open wide like Dashboard. */
export function isWideCodePaneView(view: string): boolean {
  return view === 'files' || view === 'shell'
}

/** Right-side workspace views that fit best in the compact resizable column rather than a wide split. */
export function isCompactSidePaneView(view: string): boolean {
  return view !== 'context' && view !== 'dashboard' && view !== 'workflow' && !isWideCodePaneView(view)
}

/**
 * A brand-new solo project with no chats yet shows only its first-message page; the right panel arrives
 * with the first chat. Shared/Team projects (including invited members with zero own agents) and open
 * terminal conversations keep the right panel and its toggle available (#8602).
 */
export function isFirstChatPending({
  hasSelected,
  projectReady,
  hasTab,
  hasTerminalConversation,
  isSharedProject,
  isRunOnly,
  isProjectUser,
}: {
  hasSelected: boolean
  projectReady: boolean
  hasTab: boolean
  hasTerminalConversation: boolean
  isSharedProject: boolean
  isRunOnly: boolean
  isProjectUser: boolean
}): boolean {
  return hasSelected && projectReady && !hasTab && !hasTerminalConversation && !isSharedProject && !isRunOnly && !isProjectUser
}

/** Keep both panes usable while honoring the resize rail's 15–85% bounds. */
export function clampWorkSplitRatio(ratio: number, width: number): number {
  const minPaneWidth = 240
  const minRatio = Math.max(0.15, Math.min(0.5, minPaneWidth / Math.max(width, minPaneWidth * 2)))
  return Math.max(minRatio, Math.min(Math.min(0.85, 1 - minRatio), ratio))
}

/** Default chat share when the Code pane (Changes, Files, Terminal, Preview) is open: 50/50 split. */
export const DEFAULT_CODE_SPLIT_RATIO = 0.5
/** Default chat share when the user reopens chat side-by-side next to the full-width Team Hub (#5684). */
export const DEFAULT_TEAM_HUB_SPLIT_RATIO = 0.4
/** Minimum chat share for the Code pane so the right pane never exceeds 50% of the split (#4925). */
export const MIN_CODE_CHAT_RATIO = 0.5
/** Maximum chat share when dragging the Code pane narrower (right pane stays at least 25% / 240px). */
export const MAX_CODE_CHAT_RATIO = 0.75

/** Keep the Code pane at most 50% wide (left chat >= 50%) while still letting the user drag it narrower. */
export function clampCodeSplitRatio(ratio: number, width: number): number {
  const minPaneWidth = 240
  const maxRatio = Math.max(MIN_CODE_CHAT_RATIO, Math.min(MAX_CODE_CHAT_RATIO, 1 - minPaneWidth / Math.max(width, minPaneWidth * 2)))
  return Math.max(MIN_CODE_CHAT_RATIO, Math.min(maxRatio, ratio))
}
