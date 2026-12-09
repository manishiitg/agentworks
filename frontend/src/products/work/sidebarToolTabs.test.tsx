// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

vi.mock('../../services/api', async importOriginal => ({
  ...(await importOriginal<typeof import('../../services/api')>()),
  default: {
    get: vi.fn(async () => ({ data: { mode: 'none', port: 9222 } })),
    post: vi.fn(async () => ({ data: {} })),
  },
}))

vi.mock('../../components/workspace/previewEnvironment', () => ({
  isLocalPreviewWorkspace: () => true,
}))

vi.mock('../../utils/appNavigation', () => ({
  openAppProduct: vi.fn(),
}))

import api from '../../services/api'
import { shellShortcut } from './codeShellPanelHelpers'
import {
  defaultPreviewTitle,
  isPagePinned,
  parseSidebarPreviewInput,
  shownSidebarToolTab,
  terminalTabLayout,
  terminalTabPages,
  terminalTabPanes,
  togglePagePin,
  useSidebarToolTabsStore,
  type SidebarPagePin,
  type SidebarTerminalTab,
} from './sidebarToolTabs'
import { PagePinMenuItem, registerSidebarPage } from './sidebarPageRegistry'
import { SidebarToolTabCanvas, SidebarToolTabHeader } from './SidebarToolTabCanvas'

beforeEach(() => {
  window.localStorage.clear()
  useSidebarToolTabsStore.setState({
    scope: 'local',
    tabsByProject: {},
    active: null,
    focusedShellByTab: {},
  })
  vi.clearAllMocks()
})

afterEach(() => {
  document.body.innerHTML = ''
})

describe('parseSidebarPreviewInput and defaultPreviewTitle (#6512)', () => {
  it('parses localhost ports, loopback URLs, and external URLs, rejecting unsafe schemes', () => {
    expect(parseSidebarPreviewInput('5173')).toEqual({ url: 'http://localhost:5173/', mode: 'localhost' })
    expect(parseSidebarPreviewInput(':3000/checkout')).toEqual({ url: 'http://localhost:3000/checkout', mode: 'localhost' })
    expect(parseSidebarPreviewInput('localhost:8080/api')).toEqual({ url: 'http://localhost:8080/api', mode: 'localhost' })
    expect(parseSidebarPreviewInput('example.com/docs')).toEqual({ url: 'https://example.com/docs', mode: 'browser' })
    expect(parseSidebarPreviewInput('https://staging.example.com/app')).toEqual({ url: 'https://staging.example.com/app', mode: 'browser' })
    expect('error' in parseSidebarPreviewInput('javascript:alert(1)')).toBe(true)
    expect('error' in parseSidebarPreviewInput('file:///etc/passwd')).toBe(true)
    expect('error' in parseSidebarPreviewInput('')).toBe(true)
  })

  it('derives clean default tab titles for localhost and live browser URLs', () => {
    expect(defaultPreviewTitle('http://localhost:5173/checkout', 'localhost')).toBe('Preview :5173')
    expect(defaultPreviewTitle('https://example.com/docs', 'browser')).toBe('example.com')
  })
})

describe('useSidebarToolTabsStore (#6512)', () => {
  it('keeps one Terminal row per project, reuses promoted shells, renames, groups, persists, and closes on agent switch event', () => {
    const store = useSidebarToolTabsStore.getState()
    const t1 = store.addTerminalTab('proj-1', { shellTab: 2, title: 'Terminal' })
    expect(t1.shellTab).toBe(2)
    expect(useSidebarToolTabsStore.getState().active?.tabId).toBe(t1.id)

    // Calling addTerminalTab again reuses the single Terminal row in the left menu.
    const same = useSidebarToolTabsStore.getState().addTerminalTab('proj-1')
    expect(same.id).toBe(t1.id)
    expect(useSidebarToolTabsStore.getState().tabsByProject['proj-1']).toHaveLength(1)

    // Promoting another right-pane shell adds an internal page inside the same single Terminal row.
    const promoted = useSidebarToolTabsStore.getState().addTerminalTab('proj-1', { shellTab: 4 })
    expect(promoted.id).toBe(t1.id)
    expect(terminalTabPages(promoted)).toHaveLength(2)
    expect(useSidebarToolTabsStore.getState().tabsByProject['proj-1']).toHaveLength(1)

    const p1 = useSidebarToolTabsStore.getState().addPreviewTab('proj-1', { url: '5173' })
    expect(p1.mode).toBe('localhost')
    expect(p1.title).toBe('Preview :5173')

    useSidebarToolTabsStore.getState().renameTab('proj-1', p1.id, 'Checkout Preview')
    useSidebarToolTabsStore.getState().moveTabToGroup('proj-1', p1.id, 'frontend')
    const shown = shownSidebarToolTab(
      useSidebarToolTabsStore.getState().active,
      useSidebarToolTabsStore.getState().tabsByProject,
      'proj-1',
    )
    expect(shown?.title).toBe('Checkout Preview')
    expect(shown?.group).toBe('frontend')

    // Switching to another view dispatches close event and clears active tab while keeping tabs pinned.
    window.dispatchEvent(new Event('agentworks:close-sidebar-tool-tab'))
    expect(useSidebarToolTabsStore.getState().active).toBeNull()
    expect(useSidebarToolTabsStore.getState().tabsByProject['proj-1']).toHaveLength(2)

    // Persisted in localStorage.
    const persisted = JSON.parse(window.localStorage.getItem('agentworks.sidebar.toolTabs.v1:local') || '{}')
    expect(persisted['proj-1']).toHaveLength(2)

    // Removing deletes the tab.
    useSidebarToolTabsStore.getState().removeTab('proj-1', p1.id)
    expect(useSidebarToolTabsStore.getState().tabsByProject['proj-1']).toHaveLength(1)
  })

  it('consolidates legacy multiple terminal rows per project into one Terminal entry on load', () => {
    window.localStorage.setItem('agentworks.sidebar.toolTabs.v1:migrated', JSON.stringify({
      'proj-1': [
        { id: 'term-a', projectId: 'proj-1', kind: 'terminal', title: 'Terminal 1', shellTab: 1 },
        { id: 'term-b', projectId: 'proj-1', kind: 'terminal', title: 'Terminal 2', shellTab: 2 },
        { id: 'prev-a', projectId: 'proj-1', kind: 'preview', title: 'Preview :5173', mode: 'localhost', url: 'http://localhost:5173/' },
      ],
    }))
    useSidebarToolTabsStore.getState().syncScope('migrated')
    const tabs = useSidebarToolTabsStore.getState().tabsByProject['proj-1']!
    expect(tabs).toHaveLength(2)
    const term = tabs[0] as SidebarTerminalTab
    expect(term.kind).toBe('terminal')
    expect(term.title).toBe('Terminal')
    expect(terminalTabPages(term)).toHaveLength(2)
  })

  it('adds page-level side-by-side columns and stacks vertically inside each column, resizing and unwrapping on close', () => {
    const t1 = useSidebarToolTabsStore.getState().addTerminalTab('proj-1', { shellTab: 2, title: 'Terminal' })

    // Stack vertically first -> single vertical column [2 / bottomShell].
    const bottomShell = useSidebarToolTabsStore.getState().splitTerminalTab('proj-1', t1.id, 'vertical', 2)
    expect(bottomShell).toBeTypeOf('number')
    expect(bottomShell).not.toBe(2)

    // Page-level Split right wraps the whole column -> [(2 / bottomShell) | rightShell].
    const rightShell = useSidebarToolTabsStore.getState().splitTerminalTab('proj-1', t1.id, 'horizontal', bottomShell!)
    expect(rightShell).toBeTypeOf('number')
    const afterCol = useSidebarToolTabsStore.getState().tabsByProject['proj-1']!.find(t => t.id === t1.id) as SidebarTerminalTab
    expect(terminalTabPanes(afterCol)).toEqual([2, bottomShell, rightShell])
    const layout1 = terminalTabLayout(afterCol)
    expect(layout1.type).toBe('split')
    if (layout1.type === 'split') {
      expect(layout1.direction).toBe('horizontal')
      expect(layout1.children).toHaveLength(2)
      expect(layout1.children[0].type).toBe('split')
      expect(layout1.children[1]).toEqual({ type: 'pane', shell: rightShell })
      useSidebarToolTabsStore.getState().resizeTerminalSplit('proj-1', t1.id, layout1.id, [1.4, 0.6])
    }
    const afterResize = useSidebarToolTabsStore.getState().tabsByProject['proj-1']!.find(t => t.id === t1.id) as SidebarTerminalTab
    const resizedLayout = terminalTabLayout(afterResize)
    expect(resizedLayout.type === 'split' ? resizedLayout.sizes : undefined).toEqual([1.4, 0.6])

    // Another page-level Split right adds a 3rd top-level column.
    const thirdCol = useSidebarToolTabsStore.getState().splitTerminalTab('proj-1', t1.id, 'horizontal', 2)
    const afterThird = useSidebarToolTabsStore.getState().tabsByProject['proj-1']!.find(t => t.id === t1.id) as SidebarTerminalTab
    const layoutThird = terminalTabLayout(afterThird)
    expect(layoutThird.type === 'split' && layoutThird.direction === 'horizontal' && layoutThird.children.length === 3).toBe(true)

    // Closing the 3rd column and bottomShell leaves a clean 2-column horizontal split [2 | rightShell].
    useSidebarToolTabsStore.getState().closeTerminalSplitPane('proj-1', t1.id, thirdCol!)
    useSidebarToolTabsStore.getState().closeTerminalSplitPane('proj-1', t1.id, bottomShell!)
    const afterCloses = useSidebarToolTabsStore.getState().tabsByProject['proj-1']!.find(t => t.id === t1.id) as SidebarTerminalTab
    expect(terminalTabPanes(afterCloses)).toEqual([2, rightShell])
    const layout2 = terminalTabLayout(afterCloses)
    expect(layout2.type === 'split' && layout2.children[0].type === 'pane' && layout2.children[1].type === 'pane').toBe(true)

    // Closing the original pane unwraps the root split back to a single pane.
    useSidebarToolTabsStore.getState().closeTerminalSplitPane('proj-1', t1.id, 2)
    const afterFinalClose = useSidebarToolTabsStore.getState().tabsByProject['proj-1']!.find(t => t.id === t1.id) as SidebarTerminalTab
    expect(terminalTabPanes(afterFinalClose)).toEqual([rightShell])
    expect(afterFinalClose.layout).toBeUndefined()
    expect(afterFinalClose.shellTab).toBe(rightShell)
  })

  it('maps Cmd+D (Mac) and Alt+Shift+D (non-Mac) to splitRight', () => {
    expect(shellShortcut({ key: 'd', code: 'KeyD', metaKey: true, ctrlKey: false, shiftKey: false, altKey: false }, true)).toBe('splitRight')
    expect(shellShortcut({ key: 'd', code: 'KeyD', metaKey: true, ctrlKey: false, shiftKey: true, altKey: false }, true)).toBe('split')
    expect(shellShortcut({ key: 'D', code: 'KeyD', metaKey: false, ctrlKey: false, shiftKey: true, altKey: true }, false)).toBe('splitRight')
  })
})

describe('SidebarToolTabCanvas and SidebarToolTabHeader (#6512)', () => {
  it('exposes Split right, Split down, and + New actions directly in the simplified terminal header', async () => {
    const tab = useSidebarToolTabsStore.getState().addTerminalTab('proj-1', { shellTab: 2, title: 'Terminal 2' })
    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    const renderHeader = async () => {
      const latest = useSidebarToolTabsStore.getState().tabsByProject['proj-1']!.find(x => x.id === tab.id)!
      await act(async () => {
        root.render(<SidebarToolTabHeader tab={latest} showShell onClose={vi.fn()} />)
      })
    }
    await renderHeader()
    expect(host.querySelector('[data-testid="sidebar-terminal-split-right"]')).toBeTruthy()
    expect(host.querySelector('[data-testid="sidebar-terminal-split-down"]')).toBeTruthy()

    await act(async () => (host.querySelector('[data-testid="sidebar-terminal-split-right"]') as HTMLButtonElement).click())
    const afterRight = useSidebarToolTabsStore.getState().tabsByProject['proj-1']!.find(x => x.id === tab.id) as SidebarTerminalTab
    const layout = terminalTabLayout(afterRight)
    expect(layout.type === 'split' ? layout.direction : null).toBe('horizontal')
    expect(terminalTabPanes(afterRight)).toHaveLength(2)

    // Once split, Split down lives inside each pane bar rather than duplicating in the top bar.
    await renderHeader()
    expect(host.querySelector('[data-testid="sidebar-terminal-split-right"]')).toBeTruthy()
    expect(host.querySelector('[data-testid="sidebar-terminal-split-down"]')).toBeNull()

    await act(async () => (host.querySelector('[data-testid="sidebar-terminal-new"]') as HTMLButtonElement).click())
    const afterNew = useSidebarToolTabsStore.getState().tabsByProject['proj-1']!.find(x => x.id === tab.id) as SidebarTerminalTab
    expect(useSidebarToolTabsStore.getState().tabsByProject['proj-1']).toHaveLength(1)
    expect(terminalTabPages(afterNew)).toHaveLength(2)

    act(() => root.unmount())
  })
  it('shows Standard-mode refusal card for Terminal and calls onEnableDeveloperTools', async () => {
    const onEnable = vi.fn(async () => {})
    const tab = useSidebarToolTabsStore.getState().addTerminalTab('proj-1', { title: 'Terminal 1' })
    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    await act(async () => {
      root.render(
        <SidebarToolTabCanvas
          tab={tab}
          workspacePath="Crew/example"
          showShell={false}
          onEnableDeveloperTools={onEnable}
        />,
      )
    })
    expect(host.querySelector('[data-testid="sidebar-terminal-refusal"]')?.textContent).toContain('Terminal is off in Standard mode')
    const btn = host.querySelector('button') as HTMLButtonElement
    await act(async () => btn.click())
    expect(onEnable).toHaveBeenCalledTimes(1)
    act(() => root.unmount())
  })

  it('renders localhost iframe preview, supports viewport toggle, and switches to Live Browser setup', async () => {
    const tab = useSidebarToolTabsStore.getState().addPreviewTab('proj-1', { url: 'http://localhost:5173/checkout' })
    const onMoveRight = vi.fn()
    const onClose = vi.fn()
    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    const renderBoth = async () => {
      const latest = useSidebarToolTabsStore.getState().tabsByProject['proj-1']!.find(x => x.id === tab.id)!
      await act(async () => {
        root.render(
          <>
            <SidebarToolTabHeader tab={latest} onMoveToRightPane={onMoveRight} onClose={onClose} />
            <SidebarToolTabCanvas tab={latest} workspacePath="Crew/example" showShell />
          </>,
        )
      })
    }
    await renderBoth()

    const iframe = host.querySelector('iframe') as HTMLIFrameElement
    expect(iframe).toBeTruthy()
    expect(iframe.getAttribute('src')).toBe('http://localhost:5173/checkout')

    // Mobile viewport sets 390px width.
    const mobileBtn = host.querySelector('button[aria-label="Mobile"]') as HTMLButtonElement
    await act(async () => mobileBtn.click())
    await renderBoth()
    expect((host.querySelector('iframe') as HTMLIFrameElement).style.width).toBe('390px')

    // Switching to Live Browser checks browser settings and shows Enable prompt when mode is none.
    const liveBtn = [...host.querySelectorAll('button')].find(b => b.textContent === 'Live Browser') as HTMLButtonElement
    await act(async () => liveBtn.click())
    await renderBoth()
    expect(vi.mocked(api.get)).toHaveBeenCalledWith('/api/browser/workspace', expect.any(Object))
    expect(host.querySelector('[data-testid="sidebar-preview-browser-setup"]')).toBeTruthy()

    // Header actions work.
    await act(async () => (host.querySelector('[data-testid="sidebar-tool-tab-move-right"]') as HTMLButtonElement).click())
    expect(onMoveRight).toHaveBeenCalledTimes(1)
    await act(async () => (host.querySelector('[data-testid="sidebar-tool-tab-close"]') as HTMLButtonElement).click())
    expect(onClose).toHaveBeenCalledTimes(1)

    act(() => root.unmount())
  })
})

describe('Generic left-menu page pins (#6619)', () => {
  it('dedupes page pins by (project, page, ref), persists them, and supports isPagePinned / togglePagePin', () => {
    expect(isPagePinned('proj-1', 'autopilot')).toBe(false)

    // Toggle on -> creates pin without stealing active view by default.
    expect(togglePagePin('proj-1', { page: 'autopilot', title: 'Autopilot' })).toBe(true)
    expect(isPagePinned('proj-1', 'autopilot')).toBe(true)
    expect(useSidebarToolTabsStore.getState().active).toBeNull()

    // Adding the same singleton page again reuses the existing pin instead of duplicating.
    const dup = useSidebarToolTabsStore.getState().addPagePin('proj-1', { page: 'autopilot', title: 'Autopilot' })
    expect(useSidebarToolTabsStore.getState().tabsByProject['proj-1']).toHaveLength(1)

    // Distinct refs on the same page kind get distinct pins (e.g. two dashboards).
    const dashA = useSidebarToolTabsStore.getState().addPagePin('proj-1', { page: 'dashboard', ref: 'sales', title: 'Sales' })
    const dashB = useSidebarToolTabsStore.getState().addPagePin('proj-1', { page: 'dashboard', ref: 'ops', title: 'Ops' })
    expect(dashA.id).not.toBe(dashB.id)
    expect(isPagePinned('proj-1', 'dashboard', 'sales')).toBe(true)
    expect(isPagePinned('proj-1', 'dashboard', 'ops')).toBe(true)
    expect(isPagePinned('proj-1', 'dashboard', 'other')).toBe(false)

    // Reload from localStorage preserves page pins and dedupes duplicates.
    const raw = JSON.parse(window.localStorage.getItem('agentworks.sidebar.toolTabs.v1:local') || '{}')
    raw['proj-1'].push({ ...dup, id: 'page-autopilot-duplicate' })
    window.localStorage.setItem('agentworks.sidebar.toolTabs.v1:reloaded', JSON.stringify(raw))
    useSidebarToolTabsStore.getState().syncScope('reloaded')
    expect(useSidebarToolTabsStore.getState().tabsByProject['proj-1']).toHaveLength(3)

    // Toggle off unpins cleanly.
    expect(togglePagePin('proj-1', { page: 'autopilot' })).toBe(false)
    expect(isPagePinned('proj-1', 'autopilot')).toBe(false)
    expect(useSidebarToolTabsStore.getState().tabsByProject['proj-1']).toHaveLength(2)
  })

  it('renders PagePinMenuItem and toggles Pin / Unpin', async () => {
    const onDone = vi.fn()
    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)

    await act(async () => {
      root.render(<PagePinMenuItem projectId="proj-1" page="workflows" pageRef="nightly" title="Nightly" onDone={onDone} />)
    })
    const btn = host.querySelector('[data-testid="page-pin-menu-item-workflows"]') as HTMLButtonElement
    expect(btn.textContent).toContain('Pin to left menu')
    expect(btn.getAttribute('data-pinned')).toBe('false')

    await act(async () => btn.click())
    expect(isPagePinned('proj-1', 'workflows', 'nightly')).toBe(true)
    expect(onDone).toHaveBeenCalledTimes(1)
    expect(btn.textContent).toContain('Unpin from left menu')
    expect(btn.getAttribute('data-pinned')).toBe('true')

    await act(async () => btn.click())
    expect(isPagePinned('proj-1', 'workflows', 'nightly')).toBe(false)
    expect(btn.textContent).toContain('Pin to left menu')

    act(() => root.unmount())
  })

  it('renders registered full-width pages, returns to chat on Esc, and shows quiet fallback with Unpin when unavailable', async () => {
    let available: boolean | string = true
    const unregister = registerSidebarPage({
      page: 'autopilot',
      defaultTitle: 'Autopilot',
      isAvailable: () => available,
      render: ctx => (
        <div data-testid="mock-autopilot-page">
          <span>Autopilot for {ctx.projectId}</span>
          <button type="button" onClick={ctx.onBack}>Back</button>
        </div>
      ),
    })

    const pin = useSidebarToolTabsStore.getState().addPagePin('proj-1', { page: 'autopilot', title: 'Autopilot', open: true }) as SidebarPagePin
    const onBack = vi.fn()
    const onUnpin = vi.fn()
    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)

    try {
      await act(async () => {
        root.render(
          <>
            <SidebarToolTabHeader tab={pin} onClose={onBack} onUnpin={onUnpin} />
            <SidebarToolTabCanvas tab={pin} workspacePath="Crew/example" showShell onBack={onBack} onUnpin={onUnpin} />
          </>,
        )
      })
      expect(host.querySelector('[data-testid="mock-autopilot-page"]')?.textContent).toContain('Autopilot for proj-1')

      // Esc returns to the last chat without unpinning.
      await act(async () => {
        window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }))
      })
      expect(onBack).toHaveBeenCalledTimes(1)
      expect(onUnpin).not.toHaveBeenCalled()

      // Back arrow button also returns to chat.
      await act(async () => (host.querySelector('[data-testid="sidebar-tool-tab-back"]') as HTMLButtonElement).click())
      expect(onBack).toHaveBeenCalledTimes(2)

      // When unavailable (deleted or not allowed), shows quiet fallback with Unpin.
      available = 'This page was removed.'
      await act(async () => {
        root.render(
          <SidebarToolTabCanvas tab={pin} workspacePath="Crew/example" showShell onBack={onBack} onUnpin={onUnpin} />,
        )
      })
      expect(host.querySelector('[data-testid="sidebar-page-unavailable"]')?.textContent).toContain('This page was removed.')
      await act(async () => (host.querySelector('[data-testid="sidebar-page-unavailable-unpin"]') as HTMLButtonElement).click())
      expect(onUnpin).toHaveBeenCalledTimes(1)
    } finally {
      unregister()
      act(() => root.unmount())
    }
  })
})
