import type { ReactNode } from 'react'
import { create } from 'zustand'
import { Pin, PinOff } from 'lucide-react'
import {
  SIDEBAR_PAGE_DEFAULT_TITLES,
  useIsPagePinned,
  useSidebarToolTabsStore,
  type SidebarPageKind,
  type SidebarPagePin,
} from './sidebarToolTabs'

export type SidebarPageAvailabilityContext = {
  projectId: string
  workspacePath?: string
  isLocal: boolean
  isShared: boolean
  developerToolsActive: boolean
  ref?: string
}

export type SidebarPageContext = {
  tab: SidebarPagePin
  projectId: string
  workspacePath: string
  tabId?: string
  isLocal: boolean
  isShared: boolean
  developerToolsActive: boolean
  onBack: () => void
  onUnpin: () => void
}

export type SidebarPageRegistration = {
  page: SidebarPageKind
  /** Default display title when no explicit title is supplied on pin. */
  defaultTitle?: string
  /**
   * Optional availability check for both the left-menu row and the full-width canvas.
   * Return `false` or a short reason string when the target was deleted or is no longer allowed.
   */
  isAvailable?: (ctx: SidebarPageAvailabilityContext) => boolean | string
  /**
   * Renders the full-width page body. Pages that render `<ProjectPageHeader>` / `<TopBarHeader>`
   * automatically populate the app top bar (#6618).
   */
  render: (ctx: SidebarPageContext) => ReactNode
  /** Optional explicit top-bar header override when the page does not mount `<TopBarHeader>`. */
  renderHeader?: (ctx: SidebarPageContext) => ReactNode
}

type SidebarPageRegistryState = {
  registrations: Partial<Record<SidebarPageKind, SidebarPageRegistration>>
  register: (registration: SidebarPageRegistration) => () => void
}

const useSidebarPageRegistryStore = create<SidebarPageRegistryState>(set => ({
  registrations: {},
  register: registration => {
    set(state => ({
      registrations: { ...state.registrations, [registration.page]: registration },
    }))
    return () => {
      set(state => {
        if (state.registrations[registration.page] !== registration) return state
        const next = { ...state.registrations }
        delete next[registration.page]
        return { registrations: next }
      })
    }
  },
}))

/** Register a full-width page handler for pinned left-menu rows (#6619). Returns an unregister callback. */
export function registerSidebarPage(registration: SidebarPageRegistration): () => void {
  return useSidebarPageRegistryStore.getState().register(registration)
}

export function getSidebarPageRegistration(page: SidebarPageKind): SidebarPageRegistration | undefined {
  return useSidebarPageRegistryStore.getState().registrations[page]
}

export function useSidebarPageRegistration(page: SidebarPageKind | undefined): SidebarPageRegistration | undefined {
  return useSidebarPageRegistryStore(state => (page ? state.registrations[page] : undefined))
}

export function useSidebarPageRegistrations(): Partial<Record<SidebarPageKind, SidebarPageRegistration>> {
  return useSidebarPageRegistryStore(state => state.registrations)
}

/** Resolves a page registration's availability result to an optional unavailable reason string. */
export function sidebarPageUnavailableReason(
  registration: SidebarPageRegistration | undefined,
  ctx: SidebarPageAvailabilityContext,
): string | null {
  if (!registration?.isAvailable) return null
  const result = registration.isAvailable(ctx)
  if (result === true) return null
  if (typeof result === 'string' && result.trim()) return result.trim()
  return 'This page is no longer available.'
}

/** Reactive hook for wiring Pin / Unpin into any full-screen page header (#6619). */
export function usePagePin({
  projectId,
  page,
  pageRef,
  title,
}: {
  projectId: string | undefined
  page: SidebarPageKind
  pageRef?: string
  title?: string
}) {
  const pinned = useIsPagePinned(projectId, page, pageRef)
  const resolvedTitle = title?.trim() || getSidebarPageRegistration(page)?.defaultTitle || SIDEBAR_PAGE_DEFAULT_TITLES[page]
  const toggle = () => {
    if (!projectId) return false
    return useSidebarToolTabsStore.getState().togglePagePin(projectId, {
      page,
      ref: pageRef,
      title: resolvedTitle,
    })
  }
  const pin = () => {
    if (!projectId) return null
    return useSidebarToolTabsStore.getState().addPagePin(projectId, {
      page,
      ref: pageRef,
      title: resolvedTitle,
    })
  }
  const unpin = () => {
    if (!projectId) return
    useSidebarToolTabsStore.getState().unpinPage(projectId, page, pageRef)
  }
  return { pinned, toggle, pin, unpin }
}

/**
 * Shared menu item for page header `⋯` menus (#6619): toggles "Pin to left menu" / "Unpin from left menu".
 * Uses `pageRef` (not `ref`, which React reserves) for optional sub-targets like a workflow ID, dashboard path, or file path.
 */
export function PagePinMenuItem({
  projectId,
  page,
  pageRef,
  title,
  onDone,
  className,
}: {
  projectId: string
  page: SidebarPageKind
  pageRef?: string
  title?: string
  onDone?: () => void
  className?: string
}) {
  const { pinned, toggle } = usePagePin({ projectId, page, pageRef, title })
  const label = pinned ? 'Unpin from left menu' : 'Pin to left menu'
  return (
    <button
      type="button"
      role="menuitem"
      data-testid={`page-pin-menu-item-${page}`}
      data-pinned={pinned ? 'true' : 'false'}
      onClick={() => {
        toggle()
        onDone?.()
      }}
      className={
        className ??
        'flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-xs text-foreground hover:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'
      }
    >
      {pinned ? (
        <PinOff aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
      ) : (
        <Pin aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
      )}
      <span>{label}</span>
    </button>
  )
}
