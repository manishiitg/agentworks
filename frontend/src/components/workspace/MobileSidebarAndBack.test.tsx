// @vitest-environment jsdom
import { act, type ReactNode } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

;(globalThis as unknown as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

let mockIsMobile = true

vi.mock('../../hooks/useMobileViewport', () => ({
  useMobileViewport: () => mockIsMobile,
}))

vi.mock('./WorkspaceChatsSidebar', () => ({
  default: ({ toggle }: { toggle?: ReactNode }) => <div data-testid="mock-sidebar">{toggle}</div>,
}))

vi.mock('./NewProjectMenu', () => ({
  NewProjectMenu: ({ label }: { label: string }) => <button type="button">{label}</button>,
}))

vi.mock('../../stores/useConnectedWorkStore', () => ({
  useConnectedWorkPolling: () => undefined,
}))

vi.mock('../../hooks/useElsewhereChats', () => ({
  useElsewhereChats: () => undefined,
}))

import { AppSidebar } from './AppSidebar'
import { SidebarActions } from './SidebarActions'
import { useMobileChatVisibilityStore } from '../../stores/useMobileChatVisibilityStore'
import { useProductNavigationToolbarStore } from '../../stores/useProductNavigationToolbarStore'
import { useProductSurfaceStore } from '../../stores/useProductSurfaceStore'
import { useAuthStore } from '../../stores/useAuthStore'
import { TID } from '../../testids'

describe('Mobile sidebar drawer and Chat Back clearance (#7442)', () => {
  beforeEach(() => {
    mockIsMobile = true
    useMobileChatVisibilityStore.setState({ mounted: false, tab: null })
    useProductNavigationToolbarStore.setState({ leadingTarget: null, sidebarSettingsTarget: null })
    useProductSurfaceStore.setState({ productSurface: 'work', selectedWorkProjectId: 'proj-1' })
    useAuthStore.setState({ user: { id: 'user-1', username: 'demo', role: 'admin' } as never })
  })

  afterEach(() => {
    useMobileChatVisibilityStore.setState({ mounted: false, tab: null })
  })

  it('suppresses the floating sidebar toggle while mobile full-screen Chat is open so it never covers Back', async () => {
    useMobileChatVisibilityStore.setState({ mounted: true, tab: 'chat' })
    const host = document.createElement('div')
    document.body.append(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(<AppSidebar />)
      })

      expect(host.querySelector('[data-navigation-toggle]')).toBeNull()

      // Returning to Needs you restores the toggle button.
      await act(async () => {
        useMobileChatVisibilityStore.setState({ mounted: true, tab: 'needs' })
      })
      expect(host.querySelector('[data-navigation-toggle]')).toBeTruthy()
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })

  it('hides desktop-only actions in SidebarActions on phones and provides a Needs you shortcut', async () => {
    const host = document.createElement('div')
    document.body.append(host)
    const root = createRoot(host)
    const openedTabs: string[] = []
    let closedSidebar = 0
    const onTab = (event: Event) => {
      const tab = (event as CustomEvent<{ tab?: string }>).detail?.tab
      if (tab) openedTabs.push(tab)
    }
    const onClose = () => { closedSidebar += 1 }
    window.addEventListener('agentworks:open-mobile-tab', onTab)
    window.addEventListener('close-app-sidebar', onClose)
    try {
      await act(async () => {
        root.render(<SidebarActions />)
      })

      const text = host.textContent || ''
      expect(text).toContain('Needs you')
      expect(text).toContain('Search')
      expect(text).not.toContain('New project')
      expect(text).not.toContain('Organization')
      expect(text).not.toContain('Schedules')
      expect(text).not.toContain('⌘K')
      expect(text).not.toContain('Ctrl K')
      expect(host.querySelector(`[data-testid="${TID.SIDEBAR_SCHEDULES}"]`)).toBeNull()

      const needsBtn = host.querySelector('[data-testid="mobile-sidebar-needs-you"]') as HTMLButtonElement | null
      expect(needsBtn).toBeTruthy()
      await act(async () => {
        needsBtn!.click()
      })
      expect(openedTabs).toEqual(['needs'])
      expect(closedSidebar).toBe(1)

      // Desktop viewport keeps the full set of actions intact.
      mockIsMobile = false
      await act(async () => {
        root.render(<SidebarActions />)
      })
      const desktopText = host.textContent || ''
      expect(desktopText).toContain('New')
      expect(desktopText).not.toContain('New project')
      expect(desktopText).toContain('Search')
      expect(desktopText).toContain('Organization')
      expect(desktopText).not.toContain('Needs you')
    } finally {
      window.removeEventListener('agentworks:open-mobile-tab', onTab)
      window.removeEventListener('close-app-sidebar', onClose)
      await act(async () => root.unmount())
      host.remove()
    }
  })
})
