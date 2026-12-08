// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

vi.mock('../../services/api', () => ({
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
import {
  defaultPreviewTitle,
  parseSidebarPreviewInput,
  shownSidebarToolTab,
  terminalTabPanes,
  useSidebarToolTabsStore,
  type SidebarTerminalTab,
} from './sidebarToolTabs'
import { SidebarToolTabCanvas, SidebarToolTabHeader } from './SidebarToolTabCanvas'

beforeEach(() => {
  window.localStorage.clear()
  useSidebarToolTabsStore.setState({
    scope: 'local',
    tabsByProject: {},
    active: null,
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
  it('adds, reuses promoted shells, renames, groups, persists, and closes on agent switch event', () => {
    const store = useSidebarToolTabsStore.getState()
    const t1 = store.addTerminalTab('proj-1', { shellTab: 2, title: 'Terminal: api' })
    expect(t1.shellTab).toBe(2)
    expect(useSidebarToolTabsStore.getState().active?.tabId).toBe(t1.id)

    // Promoting the same right-pane shell reuses the existing pinned tab.
    const same = useSidebarToolTabsStore.getState().addTerminalTab('proj-1', { shellTab: 2 })
    expect(same.id).toBe(t1.id)

    // Adding a fresh terminal allocates a distinct shell tab number.
    const t2 = useSidebarToolTabsStore.getState().addTerminalTab('proj-1')
    expect(t2.shellTab).not.toBe(2)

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

    // Switching to another view dispatches close event and clears active tab while keeping it pinned.
    window.dispatchEvent(new Event('agentworks:close-sidebar-tool-tab'))
    expect(useSidebarToolTabsStore.getState().active).toBeNull()
    expect(useSidebarToolTabsStore.getState().tabsByProject['proj-1']).toHaveLength(3)

    // Persisted in localStorage.
    const persisted = JSON.parse(window.localStorage.getItem('agentworks.sidebar.toolTabs.v1:local') || '{}')
    expect(persisted['proj-1']).toHaveLength(3)

    // Removing deletes the tab.
    useSidebarToolTabsStore.getState().removeTab('proj-1', p1.id)
    expect(useSidebarToolTabsStore.getState().tabsByProject['proj-1']).toHaveLength(2)
  })

  it('splits a pinned terminal tab, persists split sizes, and closes a split pane cleanly', () => {
    const t1 = useSidebarToolTabsStore.getState().addTerminalTab('proj-1', { shellTab: 2, title: 'Terminal: api' })
    const splitShell = useSidebarToolTabsStore.getState().splitTerminalTab('proj-1', t1.id)
    expect(splitShell).toBeTypeOf('number')
    expect(splitShell).not.toBe(2)

    const afterSplit = useSidebarToolTabsStore.getState().tabsByProject['proj-1']!.find(t => t.id === t1.id) as SidebarTerminalTab
    expect(terminalTabPanes(afterSplit)).toEqual([2, splitShell])

    useSidebarToolTabsStore.getState().resizeTerminalSplitPanes('proj-1', t1.id, { 2: 1.4, [splitShell!]: 0.6 })
    const afterResize = useSidebarToolTabsStore.getState().tabsByProject['proj-1']!.find(t => t.id === t1.id) as SidebarTerminalTab
    expect(afterResize.splitSizes).toEqual({ 2: 1.4, [splitShell!]: 0.6 })

    // Closing the original pane promotes the surviving split shell cleanly.
    useSidebarToolTabsStore.getState().closeTerminalSplitPane('proj-1', t1.id, 2)
    const afterClose = useSidebarToolTabsStore.getState().tabsByProject['proj-1']!.find(t => t.id === t1.id) as SidebarTerminalTab
    expect(terminalTabPanes(afterClose)).toEqual([splitShell])
    expect(afterClose.shellTab).toBe(splitShell)
  })
})

describe('SidebarToolTabCanvas and SidebarToolTabHeader (#6512)', () => {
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
