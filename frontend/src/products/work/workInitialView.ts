import type { WorkWorkspaceView } from './WorkWorkspacePane'

export type WorkRouteLinkView = {
  view: WorkWorkspaceView
  target?: string
}

/** Reports whether the current page load is a browser/app refresh (Cmd+R / reload). */
export function isBrowserReload(): boolean {
  if (typeof performance === 'undefined') return false
  const nav = performance.getEntriesByType?.('navigation')?.[0] as PerformanceNavigationTiming | undefined
  if (nav?.type) return nav.type === 'reload'
  return (performance as { navigation?: { type?: number } }).navigation?.type === 1
}

/**
 * Resolve the initial right-pane view for a Crew project (#5892):
 * - Run-mode projects always land on 'dashboard'.
 * - On page refresh (Cmd+R / reload), always land on defaultView ('context', the Project Menu).
 * - Explicit deep links (non-reload) open their requested view, except bare 'mcp' with no sub-target
 *   (which otherwise falls back to MCPs instead of Project Menu).
 */
export function resolveWorkInitialView({
  routeLink,
  defaultView,
  isRunMode,
  reload,
}: {
  routeLink: WorkRouteLinkView | null
  defaultView: WorkWorkspaceView
  isRunMode: boolean
  reload: boolean
}): WorkWorkspaceView {
  if (isRunMode) return 'dashboard'
  if (reload) return defaultView
  if (!routeLink) return defaultView
  if (routeLink.view === 'mcp' && !routeLink.target) return defaultView
  return routeLink.view
}
