import type { ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { useProductNavigationToolbarStore } from '../../stores/useProductNavigationToolbarStore'
import { ArrowLeft } from 'lucide-react'

// One header for every project page opened from the project menu (owner, 9 Dec:
// "make the heading the same everywhere"): Autopilot, Team, Deploys, Workflows,
// Artifacts and the Access pages. Back on the left, the title (or the page's
// tabs) next to it, the page's own controls on the right; the body under it
// uses the full width with the same padding.

// Borderless, 40px tall, pinned at the top of the scroll pane (#5602).
export const PROJECT_PAGE_HEADER = 'sticky top-0 z-20 flex min-h-10 items-center gap-1.5 bg-background px-2.5'
export const PROJECT_PAGE_TITLE = 'min-w-0 truncate text-sm font-semibold text-foreground'
export const PROJECT_PAGE_BODY = 'space-y-3 px-4 pb-6 pt-3'

export function ProjectBackButton({ onClick, label = 'Back to workspace' }: { onClick: () => void; label?: string }) {
  return <button type="button" aria-label={label} title="Back (Esc)" onClick={onClick}
    className="grid h-8 w-8 shrink-0 place-items-center rounded-lg text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring max-md:w-10">
    <ArrowLeft aria-hidden="true" className="h-4 w-4"/>
  </button>
}

/** Back, the title (or `children`, such as a tab bar, in its place) and `actions` on the right.
 *  `topBar` puts the whole row inside the app's top bar, so the page has one header (owner, 9 Dec: Autopilot). */
export function ProjectPageHeader({ title, onBack, backLabel, actions, children, topBar = false }: { title?: ReactNode; onBack?: () => void; backLabel?: string; actions?: ReactNode; children?: ReactNode; topBar?: boolean }) {
  const target = useProductNavigationToolbarStore(state => state.pageTarget)
  const row = <>
    {onBack && <ProjectBackButton onClick={onBack} label={backLabel}/>}
    {children ?? <h2 className={`${PROJECT_PAGE_TITLE} flex-1`}>{title}</h2>}
    {actions ? <div className="flex min-w-0 shrink-0 items-center gap-2">{actions}</div> : null}
  </>
  if (topBar && target) return createPortal(row, target)
  return <div className={PROJECT_PAGE_HEADER}>{row}</div>
}
