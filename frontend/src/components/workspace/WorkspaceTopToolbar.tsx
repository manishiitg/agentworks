import { useCallback, useLayoutEffect, useRef, type CSSProperties, type HTMLAttributes } from 'react'
import { useProductNavigationToolbarStore } from '../../stores/useProductNavigationToolbarStore'
import { useAppStore } from '../../stores/useAppStore'
import { useLLMStore } from '../../stores/useLLMStore'
import { cn } from '../../lib/utils'
import { WorkspacePanelToggle } from './WorkspacePanelToggle'
import { MobileWorkspaceNavigation } from './MobileWorkspaceNavigation'
import { WORKSPACE_PAGE_GUTTER } from './WorkspacePageContent'

const TOOLBAR_VISIBLE_STYLE: CSSProperties = {
  transition: 'transform 180ms ease, margin-bottom 180ms ease',
}

const TOOLBAR_HIDDEN_STYLE: CSSProperties = {
  transform: 'translateY(-100%)',
  transition: 'transform 180ms ease, margin-bottom 180ms ease',
}

/** Shared AgentWorks toolbar row used above chat/workspace split surfaces. */
export function WorkspaceTopToolbar({ className = '', children, navigationKind = 'workspace', navigationActive = true, ...props }: HTMLAttributes<HTMLDivElement> & { navigationKind?: 'workspace' | 'page'; navigationActive?: boolean }) {
  const globalPage = useAppStore(state => state.showSchedulesOverview || state.adminPage !== null)
  const providers = useLLMStore(state => state.showLLMModal)
  const ownSlot = useRef<HTMLDivElement | null>(null)
  const register = useCallback((node: HTMLDivElement | null) => {
    const previous = ownSlot.current
    ownSlot.current = node
    if (node || useProductNavigationToolbarStore.getState().target === previous) {
      useProductNavigationToolbarStore.setState({ target: node, targetKind: node ? navigationKind : null })
    }
  }, [navigationKind])
  const ownLeadingSlot = useRef<HTMLDivElement | null>(null)
  const registerLeading = useCallback((node: HTMLDivElement | null) => {
    const previous = ownLeadingSlot.current
    ownLeadingSlot.current = node
    if (node || useProductNavigationToolbarStore.getState().leadingTarget === previous) {
      useProductNavigationToolbarStore.setState({ leadingTarget: node })
    }
  }, [])
  const ownPageSlot = useRef<HTMLDivElement | null>(null)
  const registerPage = useCallback((node: HTMLDivElement | null) => {
    const previous = ownPageSlot.current
    ownPageSlot.current = node
    if (node || useProductNavigationToolbarStore.getState().pageTarget === previous) {
      useProductNavigationToolbarStore.setState({ pageTarget: node })
    }
  }, [])
  const showNavigation = navigationActive && (navigationKind === 'page' || (!globalPage && !providers))
  // On a phone the header slides up while the chat scrolls toward its latest messages, and back on a small scroll up.
  // A full-screen page's header in the bar replaces the chat tabs (the chat is hidden there) and keeps Back in sight on a phone.
  const pageOpen = useProductNavigationToolbarStore(state => state.pageHeaders > 0)
  const hidden = useProductNavigationToolbarStore(state => state.phoneHeaderHidden) && !pageOpen
  const toolbarRef = useRef<HTMLDivElement | null>(null)
  const headerHeight = useRef(0)
  // Measure offsetHeight only when the mobile header actually hides so desktop
  // renders (where hidden is always false) never trigger synchronous reflows (#9106).
  useLayoutEffect(() => {
    const el = toolbarRef.current
    if (!el) return
    if (hidden) {
      const measured = el.offsetHeight || headerHeight.current
      if (measured > 0) {
        headerHeight.current = measured
        el.style.marginBottom = `-${measured}px`
        if (import.meta.env.DEV) {
          console.info(`[HEADER_PERF] event=toolbar_height_measure hidden=true height=${measured}`)
        }
      }
    } else if (el.style.marginBottom) {
      el.style.marginBottom = ''
    }
  }, [hidden])
  const baseStyle = hidden ? TOOLBAR_HIDDEN_STYLE : TOOLBAR_VISIBLE_STYLE
  const style = props.style ? { ...props.style, ...baseStyle } : baseStyle
  return (
    <div
      {...props}
      ref={toolbarRef}
      style={style}
      data-terminal-focus-chrome="toolbar"
      // Above the canvas and resize rail (z-30), below the chat sidebar (z-40)
      // and dialogs (z-50). Dropdowns must receive clicks over the split rail.
      // Below md the tabs and toolbar controls wrap onto a second row instead
      // of overflowing over the tabs (a 390 px phone hid the project tab and
      // covered "+ New chat" with Dashboard). Desktop keeps one nowrap row.
      className={cn('relative z-[35] flex min-h-10 min-w-0 flex-wrap items-center gap-x-1 gap-y-1.5 overflow-visible md:gap-x-3 bg-background py-1.5 md:flex-nowrap', WORKSPACE_PAGE_GUTTER, className)}
    >
      {/* Display contents prevents a hidden mobile launcher reserving a flex gap on desktop. */}
      {showNavigation && <div ref={registerLeading} data-product-navigation-leading-slot className="contents empty:hidden" />}
      {pageOpen && showNavigation ? null : children}
      {showNavigation && <div ref={registerPage} data-page-header-slot className="-my-1.5 flex h-10 min-w-0 flex-1 items-center gap-1.5 empty:hidden [&_[role=tab]]:h-10" />}
      {showNavigation && <div ref={register} data-product-navigation-slot className="ml-auto flex min-w-0 max-w-full flex-wrap items-center empty:hidden" />}
      {showNavigation && <div data-workspace-panel-control className="order-last ml-auto flex shrink-0 items-center empty:hidden">
        <WorkspacePanelToggle />
        <MobileWorkspaceNavigation />
      </div>}
    </div>
  )
}
