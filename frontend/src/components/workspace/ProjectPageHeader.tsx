import { createContext, useContext, useEffect, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { useProductNavigationToolbarStore } from '../../stores/useProductNavigationToolbarStore'
import { WorkspacePanelVisibilityContext } from './WorkspacePanelToggle'
import { ArrowLeft } from 'lucide-react'

// One header for every project page opened from the project menu (owner, 9 Dec:
// "make the heading the same everywhere"): Autopilot, Team, Deploys, Workflows,
// Artifacts and the Access pages. Back on the left, the title (or the page's
// tabs) next to it, the page's own controls on the right; the body under it
// uses the full width with the same padding.

// Borderless, 40px tall, pinned at the top of the scroll pane (#5602).
export const PROJECT_PAGE_HEADER = 'project-page-header sticky top-0 z-20 flex min-h-10 items-center gap-1.5 bg-background px-2.5'
export const PROJECT_PAGE_TITLE = 'min-w-0 truncate text-sm font-semibold text-foreground'
export const PROJECT_PAGE_BODY = 'space-y-3 px-4 pb-6 pt-3'

export function ProjectBackButton({ onClick, label = 'Back to workspace' }: { onClick: () => void; label?: string }) {
  return <button type="button" aria-label={label} title="Back (Esc)" onClick={onClick}
    className="grid h-8 w-8 shrink-0 place-items-center rounded-lg text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring max-md:w-10">
    <ArrowLeft aria-hidden="true" className="h-4 w-4"/>
  </button>
}

// Full-screen pages show their header inside the app's top bar (owner, 9 Dec; ui/ux review): only when the chat
// is hidden (no panel-visibility context), only the outermost header on a route, and the chat tabs step aside.
const TopBarClaimed = createContext(false)

/** One page header row: in the app's top bar on a full-screen page, else its own 40px row at the top of the page. */
export function TopBarHeader({ children }: { children: ReactNode }) {
  const target = useProductNavigationToolbarStore(state => state.pageTarget)
  const split = useContext(WorkspacePanelVisibilityContext) !== null
  const claimed = useContext(TopBarClaimed)
  const portal = Boolean(target) && !split && !claimed
  useEffect(() => {
    if (!portal) return
    useProductNavigationToolbarStore.setState(state => ({ pageHeaders: state.pageHeaders + 1 }))
    return () => useProductNavigationToolbarStore.setState(state => ({ pageHeaders: Math.max(0, state.pageHeaders - 1) }))
  }, [portal])
  if (portal && target) return createPortal(<TopBarClaimed.Provider value={true}>{children}</TopBarClaimed.Provider>, target)
  return <div className={PROJECT_PAGE_HEADER}>{children}</div>
}

/** Nested pages (Team inside the Access page) keep their header local when an outer header already sits in the top bar. */
export function TopBarClaim({ claimed, children }: { claimed: boolean; children: ReactNode }) {
  return <TopBarClaimed.Provider value={claimed}>{children}</TopBarClaimed.Provider>
}

/** Back, the title (or `children`, such as a tab bar, in its place) and `actions` on the right. */
export function ProjectPageHeader({ title, onBack, backLabel, actions, children }: { title?: ReactNode; onBack?: () => void; backLabel?: string; actions?: ReactNode; children?: ReactNode }) {
  return <TopBarHeader>
    {onBack && <ProjectBackButton onClick={onBack} label={backLabel}/>}
    {children ?? <h2 className={`${PROJECT_PAGE_TITLE} flex-1`}>{title}</h2>}
    {actions ? <div className="flex min-w-0 shrink-0 items-center gap-2">{actions}</div> : null}
  </TopBarHeader>
}
