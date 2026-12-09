import { create } from 'zustand'

/** Ephemeral shell slots; never persisted or sent to the server. */
export const useProductNavigationToolbarStore = create<{
  target: HTMLDivElement | null
  targetKind: 'workspace' | 'page' | null
  leadingTarget: HTMLDivElement | null
  /** A full-screen project page's own header (title, filters, controls) shown inside the top bar (owner, 9 Dec). */
  pageTarget: HTMLDivElement | null
  /** How many page headers are shown in the top bar; while any is, the chat tabs step aside (ui/ux review, 9 Dec). */
  pageHeaders: number
  workspaceTrigger: HTMLButtonElement | null
  settingsTarget: HTMLDivElement | null
  sidebarSettingsTarget: HTMLDivElement | null
  compactSettingsTarget: HTMLDivElement | null
  sidebarWidth: number
  pickerOpen: boolean
  /** Phone only: the chat scrolled toward its latest messages, so the header slides away (owner, 3 Nov). */
  phoneHeaderHidden: boolean
}>(() => ({ target: null, targetKind: null, leadingTarget: null, pageTarget: null, pageHeaders: 0, workspaceTrigger: null, settingsTarget: null, sidebarSettingsTarget: null, compactSettingsTarget: null, sidebarWidth: 0, pickerOpen: false, phoneHeaderHidden: false }))

// Holds live DOM portal targets shared across AppShell, AppSidebar, ProductTopBar, and
// ProductSettingsMenu; a partial HMR reset drops mounted portal containers mid-tree.
if (import.meta.hot) {
  import.meta.hot.accept(() => {
    if (typeof window !== 'undefined') window.location.reload()
  })
}
