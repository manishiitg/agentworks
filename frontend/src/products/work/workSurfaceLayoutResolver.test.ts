import { describe, expect, it } from 'vitest'
import { CONTEXT_PANE_COLUMN, SIDE_PANE_COLUMN } from '../../components/workflow/workspaceLayoutResolver'
import { clampCodeSplitRatio, DEFAULT_CODE_SPLIT_RATIO, DEFAULT_TEAM_HUB_SPLIT_RATIO, isCompactSidePaneView, isFirstChatPending, isWideCodePaneView, resolveWorkSurfaceLayout } from './workSurfaceLayoutResolver'
import { workWorkspacePanels } from './workWorkspacePanels'

describe('resolveWorkSurfaceLayout', () => {
  it('uses wide split for Dashboard, Workflow, and Code pane views (files, shell) and compact side pane for the rest', () => {
    for (const view of ['browser', 'memory', 'database', 'costs', 'schedules', 'history', 'identity', 'mcp']) {
      expect(isCompactSidePaneView(view)).toBe(true)
      expect(isWideCodePaneView(view)).toBe(false)
    }
    for (const view of ['files', 'shell']) {
      expect(isCompactSidePaneView(view)).toBe(false)
      expect(isWideCodePaneView(view)).toBe(true)
    }
    for (const view of ['context', 'dashboard', 'workflow']) {
      expect(isCompactSidePaneView(view)).toBe(false)
    }
  })

  // No vertical line between the chat and the side pane on desktop, compact or wide (owner, 8 Dec).
  it('uses optimal compact width for compact side panes by default and omits the desktop vertical divider', () => {
    const layout = resolveWorkSurfaceLayout({ chatOpen: true, panelOpen: true, splitRatio: 0.5, compactSidePane: true })
    expect((layout.gridStyle as Record<string, string>)['--work-split-columns']).toBe(`minmax(240px, 1fr) ${SIDE_PANE_COLUMN}`)
    expect(layout.chatClassName).not.toContain('md:border-r')

    const wide = resolveWorkSurfaceLayout({ chatOpen: true, panelOpen: true, splitRatio: 0.5, compactSidePane: false })
    expect(wide.chatClassName).not.toContain('md:border-r')
  })

  it('honors a dragged sidePaneWidth px override when compactSidePane is active', () => {
    const layout = resolveWorkSurfaceLayout({ chatOpen: true, panelOpen: true, splitRatio: 0.5, compactSidePane: true, sidePaneWidth: 512 })
    expect((layout.gridStyle as Record<string, string>)['--work-split-columns']).toBe('minmax(240px, 1fr) 512px')
  })

  it('keeps compactContext width for the menu card and splitRatio for dashboards', () => {
    const ctx = resolveWorkSurfaceLayout({ chatOpen: true, panelOpen: true, splitRatio: 0.5, compactContext: true })
    expect((ctx.gridStyle as Record<string, string>)['--work-split-columns']).toBe(`minmax(240px, 1fr) ${CONTEXT_PANE_COLUMN}`)

    const dash = resolveWorkSurfaceLayout({ chatOpen: true, panelOpen: true, splitRatio: 0.4 })
    expect((dash.gridStyle as Record<string, string>)['--work-split-columns']).toBe('minmax(240px, 0.4fr) minmax(240px, 0.6fr)')
  })

  it('caps the Code pane at 50% width max while allowing narrower resizing', () => {
    expect(DEFAULT_CODE_SPLIT_RATIO).toBe(0.5)
    expect(clampCodeSplitRatio(0.2, 1400)).toBe(0.5)
    expect(clampCodeSplitRatio(0.38, 1400)).toBe(0.5)
    expect(clampCodeSplitRatio(0.5, 1400)).toBe(0.5)
    expect(clampCodeSplitRatio(0.65, 1400)).toBe(0.65)
    expect(clampCodeSplitRatio(0.9, 1400)).toBe(0.75)
    // On a narrow split (e.g. 600px), keep at least 240px for the right pane (left <= 0.6).
    expect(clampCodeSplitRatio(0.75, 600)).toBeCloseTo(0.6, 5)
  })

  it('supports full-width Team Hub by default and 40/60 side-by-side split when chat is reopened (#5684)', () => {
    const full = resolveWorkSurfaceLayout({ chatOpen: false, panelOpen: true, splitRatio: DEFAULT_TEAM_HUB_SPLIT_RATIO, compactSidePane: false })
    expect(full.showChat).toBe(false)
    expect(full.showPanel).toBe(true)
    expect(full.panelClassName).toContain('col-start-1')

    expect(DEFAULT_TEAM_HUB_SPLIT_RATIO).toBe(0.4)
    const split = resolveWorkSurfaceLayout({ chatOpen: true, panelOpen: true, splitRatio: DEFAULT_TEAM_HUB_SPLIT_RATIO, compactSidePane: false })
    expect((split.gridStyle as Record<string, string>)['--work-split-columns']).toBe('minmax(240px, 0.4fr) minmax(240px, 0.6fr)')
  })

  it('keeps the right panel available for invited Team members with zero own agents while hiding it on brand-new solo projects (#8602)', () => {
    const base = { hasSelected: true, projectReady: true, hasTab: false, hasTerminalConversation: false, isSharedProject: false, isRunOnly: false, isProjectUser: false }
    expect(isFirstChatPending(base)).toBe(true)
    expect(isFirstChatPending({ ...base, isSharedProject: true })).toBe(false)
    expect(isFirstChatPending({ ...base, isProjectUser: true })).toBe(false)
    expect(isFirstChatPending({ ...base, hasTerminalConversation: true })).toBe(false)
    expect(isFirstChatPending({ ...base, hasTab: true })).toBe(false)
  })

  it('restricts projectUser panels to dashboard without exposing setup, files, automations or shell (#8602)', () => {
    const restricted = workWorkspacePanels({ profileId: 'work', readOnly: false, projectUser: true, showShell: true, enabledPanels: new Set(['context', 'dashboard']) })
    expect(restricted.views.map(item => item.id)).toEqual(['dashboard'])
    expect(restricted.ops).toEqual([])
    expect(restricted.setup).toEqual([])
  })
})
