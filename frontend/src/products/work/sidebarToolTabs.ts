import { create } from 'zustand'
import { captureChatIdentity, isChatIdentityCurrent } from '../../utils/chatIdentity'
import { getRawActiveWorkspaceId } from '../../utils/desktopConnection'
import { openAppProduct } from '../../utils/appNavigation'
import { randomUUID } from '../../utils/randomUUID'
import { readShellTabs } from './codeShellPanelHelpers'
import { useProjectDashboardPage } from './projectDashboardOpen'
import { useProjectWorkflowPage } from './projectWorkflowOpen'
import { closeTerminalConversation } from './terminalConversationSelection'

export type SidebarPreviewMode = 'localhost' | 'browser'
export type SidebarPreviewViewport = 'fit' | 'desktop' | 'mobile'
/** 'horizontal' places panes side-by-side (Split right); 'vertical' stacks top-to-bottom (Split down). */
export type TerminalSplitDirection = 'horizontal' | 'vertical'

export type TerminalSplitNode =
  | { type: 'pane'; shell: number }
  | { type: 'split'; id: string; direction: TerminalSplitDirection; children: TerminalSplitNode[]; sizes?: number[] }

export type SidebarTerminalPage = {
  id: string
  title: string
  layout: TerminalSplitNode
}

export type SidebarTerminalTab = {
  id: string
  projectId: string
  kind: 'terminal'
  title: string
  shellTab: number
  /** Internal terminal tabs inside the single left-menu Terminal entry (#6512). */
  pages?: SidebarTerminalPage[]
  activePageId?: string
  /** Legacy/active layout mirrored for backward compatibility. */
  layout?: TerminalSplitNode
  /** Legacy flat stacked panes list kept in sync for backward compatibility. */
  panes?: number[]
  /** Legacy flex weights keyed by shell tab number. */
  splitSizes?: Record<number, number>
  group?: string | null
}

export type SidebarPreviewTab = {
  id: string
  projectId: string
  kind: 'preview'
  title: string
  mode: SidebarPreviewMode
  url: string
  viewport?: SidebarPreviewViewport
  group?: string | null
}

export const SIDEBAR_PAGE_KINDS = ['autopilot', 'team', 'deploys', 'workflows', 'dashboard', 'file'] as const
export type SidebarPageKind = typeof SIDEBAR_PAGE_KINDS[number]

export const SIDEBAR_PAGE_DEFAULT_TITLES: Record<SidebarPageKind, string> = {
  autopilot: 'Autopilot',
  team: 'Team',
  deploys: 'Deploys',
  workflows: 'Workflows',
  dashboard: 'App',
  file: 'File',
}

export type SidebarPagePin = {
  id: string
  projectId: string
  kind: 'page'
  page: SidebarPageKind
  /** Optional target inside the page (workflow ID, dashboard/artifact path, file path, etc.). */
  ref?: string
  title: string
  group?: string | null
}

export type SidebarToolTab = SidebarTerminalTab | SidebarPreviewTab | SidebarPagePin

export type ActiveSidebarToolTab = {
  projectId: string
  tabId: string
  identity: number
  workspace: string
}

const STORAGE_PREFIX = 'agentworks.sidebar.toolTabs.v1:'
const EMPTY_TABS: SidebarToolTab[] = []

function safeStorage(): Storage | undefined {
  try { return window.localStorage } catch { return undefined }
}

function storageKey(scope: string): string {
  return `${STORAGE_PREFIX}${scope || 'local'}`
}

export function collectLayoutShells(node: TerminalSplitNode): number[] {
  if (node.type === 'pane') return [node.shell]
  const out: number[] = []
  for (const child of node.children) out.push(...collectLayoutShells(child))
  return out
}

function normalizeLayoutNode(raw: unknown, seen: Set<number>): TerminalSplitNode | null {
  if (!raw || typeof raw !== 'object') return null
  const r = raw as Record<string, unknown>
  if (r.type === 'pane') {
    const shell = r.shell
    if (typeof shell !== 'number' || !Number.isInteger(shell) || shell < 1 || seen.has(shell)) return null
    seen.add(shell)
    return { type: 'pane', shell }
  }
  if (r.type === 'split') {
    const direction: TerminalSplitDirection = r.direction === 'horizontal' ? 'horizontal' : 'vertical'
    const id = typeof r.id === 'string' && r.id.trim() ? r.id.trim() : `split-${randomUUID().slice(0, 8)}`
    const rawChildren = Array.isArray(r.children) ? r.children : []
    const rawSizes = Array.isArray(r.sizes) ? r.sizes : []
    const children: TerminalSplitNode[] = []
    const sizes: number[] = []
    rawChildren.forEach((child, index) => {
      const normalized = normalizeLayoutNode(child, seen)
      if (!normalized) return
      children.push(normalized)
      const weight = rawSizes[index]
      sizes.push(typeof weight === 'number' && Number.isFinite(weight) && weight > 0 ? weight : 1)
    })
    if (children.length === 0) return null
    if (children.length === 1) return children[0]
    return { type: 'split', id, direction, children, sizes }
  }
  return null
}

export function terminalTabPages(tab: SidebarTerminalTab): SidebarTerminalPage[] {
  if (tab.pages && tab.pages.length > 0) return tab.pages
  const fallbackLayout: TerminalSplitNode = tab.layout
    ? tab.layout
    : tab.panes && tab.panes.length > 1
      ? {
          type: 'split',
          id: `split-${tab.id}`,
          direction: 'vertical',
          children: tab.panes.map(shell => ({ type: 'pane', shell })),
          sizes: tab.panes.map(shell => tab.splitSizes?.[shell] ?? 1),
        }
      : { type: 'pane', shell: tab.shellTab }
  const firstShell = collectLayoutShells(fallbackLayout)[0] ?? tab.shellTab
  return [{ id: `page-${tab.id}`, title: `Terminal ${firstShell}`, layout: fallbackLayout }]
}

export function activeTerminalPage(tab: SidebarTerminalTab): SidebarTerminalPage {
  const pages = terminalTabPages(tab)
  return (tab.activePageId ? pages.find(p => p.id === tab.activePageId) : undefined) ?? pages[0]
}

export function terminalTabLayout(tab: SidebarTerminalTab): TerminalSplitNode {
  return activeTerminalPage(tab).layout
}

export function terminalTabAllShells(tab: SidebarTerminalTab): number[] {
  const seen = new Set<number>()
  for (const page of terminalTabPages(tab)) {
    for (const shell of collectLayoutShells(page.layout)) seen.add(shell)
  }
  return [...seen]
}

export function addColumnToLayout(
  node: TerminalSplitNode,
  newShell: number,
  splitId: string,
): TerminalSplitNode {
  if (node.type === 'split' && node.direction === 'horizontal') {
    const baseSizes = node.sizes && node.sizes.length === node.children.length
      ? [...node.sizes]
      : node.children.map(() => 1)
    const avgWeight = baseSizes.reduce((sum, w) => sum + w, 0) / Math.max(1, baseSizes.length)
    return {
      ...node,
      children: [...node.children, { type: 'pane', shell: newShell }],
      sizes: [...baseSizes, avgWeight],
    }
  }
  return {
    type: 'split',
    id: splitId,
    direction: 'horizontal',
    children: [node, { type: 'pane', shell: newShell }],
    sizes: [1, 1],
  }
}

export function splitLayoutNode(
  node: TerminalSplitNode,
  targetShell: number,
  newShell: number,
  direction: TerminalSplitDirection,
  splitId: string,
): TerminalSplitNode {
  if (node.type === 'pane') {
    if (node.shell !== targetShell) return node
    return {
      type: 'split',
      id: splitId,
      direction,
      children: [node, { type: 'pane', shell: newShell }],
      sizes: [1, 1],
    }
  }
  const directIndex = node.direction === direction
    ? node.children.findIndex(child => child.type === 'pane' && child.shell === targetShell)
    : -1
  if (directIndex >= 0) {
    const baseSizes = node.sizes && node.sizes.length === node.children.length
      ? [...node.sizes]
      : node.children.map(() => 1)
    const half = baseSizes[directIndex] / 2
    baseSizes.splice(directIndex, 1, half, half)
    const children = [...node.children]
    children.splice(directIndex + 1, 0, { type: 'pane', shell: newShell })
    return { ...node, children, sizes: baseSizes }
  }
  let changed = false
  const children = node.children.map(child => {
    const next = splitLayoutNode(child, targetShell, newShell, direction, splitId)
    if (next !== child) changed = true
    return next
  })
  return changed ? { ...node, children } : node
}

export function removeLayoutShell(node: TerminalSplitNode, targetShell: number): TerminalSplitNode | null {
  if (node.type === 'pane') {
    return node.shell === targetShell ? null : node
  }
  const nextChildren: TerminalSplitNode[] = []
  const nextSizes: number[] = []
  let changed = false
  node.children.forEach((child, index) => {
    const updated = removeLayoutShell(child, targetShell)
    if (updated !== child) changed = true
    if (updated) {
      nextChildren.push(updated)
      nextSizes.push(node.sizes?.[index] ?? 1)
    }
  })
  if (!changed) return node
  if (nextChildren.length === 0) return null
  if (nextChildren.length === 1) return nextChildren[0]
  return { ...node, children: nextChildren, sizes: nextSizes }
}

export function resizeLayoutSplit(node: TerminalSplitNode, splitId: string, sizes: number[]): TerminalSplitNode {
  if (node.type === 'pane') return node
  if (node.id === splitId && sizes.length === node.children.length) {
    return { ...node, sizes: [...sizes] }
  }
  let changed = false
  const children = node.children.map(child => {
    const next = resizeLayoutSplit(child, splitId, sizes)
    if (next !== child) changed = true
    return next
  })
  return changed ? { ...node, children } : node
}

function normalizePageRef(ref?: string): string | undefined {
  if (typeof ref !== 'string') return undefined
  const trimmed = ref.trim()
  return trimmed ? trimmed : undefined
}

function isSidebarPageKind(value: unknown): value is SidebarPageKind {
  return typeof value === 'string' && (SIDEBAR_PAGE_KINDS as readonly string[]).includes(value)
}

export function matchesPagePin(tab: SidebarToolTab, page: SidebarPageKind, ref?: string): tab is SidebarPagePin {
  if (tab.kind !== 'page' || tab.page !== page) return false
  return (tab.ref ?? '') === (normalizePageRef(ref) ?? '')
}

function normalizeLoadedTab(raw: unknown, projectId: string): SidebarToolTab | null {
  if (!raw || typeof raw !== 'object') return null
  const r = raw as Record<string, unknown>
  const id = typeof r.id === 'string' && r.id.trim() ? r.id.trim() : ''
  const title = typeof r.title === 'string' && r.title.trim() ? r.title.trim() : ''
  const group = typeof r.group === 'string' && r.group.trim() ? r.group.trim() : null
  if (!id || !title) return null
  if (r.kind === 'terminal') {
    const shellTab = typeof r.shellTab === 'number' && Number.isInteger(r.shellTab) && r.shellTab >= 1 ? r.shellTab : 1
    if (Array.isArray(r.pages) && r.pages.length > 0) {
      const seen = new Set<number>()
      const pages: SidebarTerminalPage[] = []
      for (const rawPage of r.pages) {
        if (!rawPage || typeof rawPage !== 'object') continue
        const p = rawPage as Record<string, unknown>
        const pageLayout = normalizeLayoutNode(p.layout, seen)
        if (!pageLayout) continue
        const firstShell = collectLayoutShells(pageLayout)[0] ?? shellTab
        const pageId = typeof p.id === 'string' && p.id.trim() ? p.id.trim() : `page-${randomUUID().slice(0, 8)}`
        const pageTitle = typeof p.title === 'string' && p.title.trim() ? p.title.trim() : `Terminal ${firstShell}`
        pages.push({ id: pageId, title: pageTitle, layout: pageLayout })
      }
      if (pages.length > 0) {
        const activePageId = typeof r.activePageId === 'string' && pages.some(p => p.id === r.activePageId) ? r.activePageId : pages[0].id
        const activeLayout = (pages.find(p => p.id === activePageId) ?? pages[0]).layout
        const shells = collectLayoutShells(activeLayout)
        return {
          id,
          projectId,
          kind: 'terminal',
          title,
          shellTab: shells[0] ?? shellTab,
          pages,
          activePageId,
          ...(activeLayout.type === 'split' ? { layout: activeLayout, panes: shells } : {}),
          group,
        }
      }
    }
    const layout = r.layout ? normalizeLayoutNode(r.layout, new Set<number>()) : null
    if (layout) {
      const shells = collectLayoutShells(layout)
      return {
        id,
        projectId,
        kind: 'terminal',
        title,
        shellTab: shells[0] ?? shellTab,
        ...(layout.type === 'split' ? { layout, panes: shells } : {}),
        group,
      }
    }
    const rawPanes = Array.isArray(r.panes)
      ? r.panes.filter((n): n is number => typeof n === 'number' && Number.isInteger(n) && n >= 1)
      : []
    const uniquePanes = [...new Set(rawPanes.length > 0 ? rawPanes : [shellTab])]
    const rawSizes = r.splitSizes && typeof r.splitSizes === 'object' ? r.splitSizes as Record<string, unknown> : undefined
    let splitSizes: Record<number, number> | undefined
    if (rawSizes) {
      const cleaned: Record<number, number> = {}
      for (const [k, v] of Object.entries(rawSizes)) {
        const keyNum = Number(k)
        if (Number.isInteger(keyNum) && keyNum >= 1 && typeof v === 'number' && Number.isFinite(v) && v > 0) {
          cleaned[keyNum] = v
        }
      }
      if (Object.keys(cleaned).length > 0) splitSizes = cleaned
    }
    return {
      id,
      projectId,
      kind: 'terminal',
      title,
      shellTab: uniquePanes[0] ?? shellTab,
      ...(uniquePanes.length > 1 ? { panes: uniquePanes } : {}),
      ...(splitSizes ? { splitSizes } : {}),
      group,
    }
  }
  if (r.kind === 'preview') {
    const mode: SidebarPreviewMode = r.mode === 'browser' ? 'browser' : 'localhost'
    const url = typeof r.url === 'string' && r.url.trim() ? r.url.trim() : 'http://localhost:5173/'
    const viewport: SidebarPreviewViewport = r.viewport === 'desktop' || r.viewport === 'mobile' ? r.viewport : 'fit'
    return { id, projectId, kind: 'preview', title, mode, url, viewport, group }
  }
  if (r.kind === 'page' && isSidebarPageKind(r.page)) {
    const ref = normalizePageRef(typeof r.ref === 'string' ? r.ref : undefined)
    return {
      id,
      projectId,
      kind: 'page',
      page: r.page,
      ...(ref ? { ref } : {}),
      title,
      group,
    }
  }
  return null
}

function consolidateProjectTabs(tabs: SidebarToolTab[]): SidebarToolTab[] {
  // Dedupe page pins by (page, ref) while preserving first occurrence.
  const seenPages = new Set<string>()
  const dedupedPages: SidebarToolTab[] = []
  for (const tab of tabs) {
    if (tab.kind === 'page') {
      const key = `${tab.page}:${tab.ref ?? ''}`
      if (seenPages.has(key)) continue
      seenPages.add(key)
    }
    dedupedPages.push(tab)
  }

  const terminals = dedupedPages.filter((tab): tab is SidebarTerminalTab => tab.kind === 'terminal')
  if (terminals.length <= 1) return dedupedPages
  const first = terminals[0]
  const seenShells = new Set<number>()
  const mergedPages: SidebarTerminalPage[] = []
  for (const term of terminals) {
    for (const page of terminalTabPages(term)) {
      const cleaned = normalizeLayoutNode(page.layout, seenShells)
      if (!cleaned) continue
      const firstShell = collectLayoutShells(cleaned)[0] ?? term.shellTab
      mergedPages.push({
        id: page.id,
        title: page.title || `Terminal ${firstShell}`,
        layout: cleaned,
      })
    }
  }
  const primary: SidebarTerminalTab = {
    ...first,
    title: /^Terminal \d+$/.test(first.title) ? 'Terminal' : first.title,
    shellTab: mergedPages[0] ? (collectLayoutShells(mergedPages[0].layout)[0] ?? first.shellTab) : first.shellTab,
    pages: mergedPages.length > 0 ? mergedPages : undefined,
    activePageId: mergedPages[0]?.id,
    layout: mergedPages[0]?.layout.type === 'split' ? mergedPages[0].layout : undefined,
    panes: mergedPages[0] ? collectLayoutShells(mergedPages[0].layout) : undefined,
    splitSizes: undefined,
  }
  let inserted = false
  const out: SidebarToolTab[] = []
  for (const tab of dedupedPages) {
    if (tab.kind !== 'terminal') {
      out.push(tab)
    } else if (!inserted) {
      out.push(primary)
      inserted = true
    }
  }
  return out
}

function readPersistedMap(scope: string): Record<string, SidebarToolTab[]> {
  const store = safeStorage()
  if (!store) return {}
  try {
    const raw = store.getItem(storageKey(scope))
    if (!raw) return {}
    const parsed = JSON.parse(raw) as Record<string, unknown>
    if (!parsed || typeof parsed !== 'object') return {}
    const out: Record<string, SidebarToolTab[]> = {}
    let migrated = false
    for (const [projectId, list] of Object.entries(parsed)) {
      if (!Array.isArray(list)) continue
      const tabs = list.map(item => normalizeLoadedTab(item, projectId)).filter((x): x is SidebarToolTab => Boolean(x))
      const consolidated = consolidateProjectTabs(tabs)
      if (consolidated.length !== tabs.length) migrated = true
      if (consolidated.length > 0) out[projectId] = consolidated
    }
    if (migrated) writePersistedMap(scope, out)
    return out
  } catch {
    return {}
  }
}

function writePersistedMap(scope: string, map: Record<string, SidebarToolTab[]>) {
  const store = safeStorage()
  if (!store) return
  try {
    const cleaned: Record<string, SidebarToolTab[]> = {}
    for (const [projectId, tabs] of Object.entries(map)) {
      if (tabs.length > 0) cleaned[projectId] = tabs
    }
    if (Object.keys(cleaned).length === 0) store.removeItem(storageKey(scope))
    else store.setItem(storageKey(scope), JSON.stringify(cleaned))
  } catch {
    // Ignore storage quota / private mode errors.
  }
}

export function isLoopbackHost(hostname: string): boolean {
  const host = hostname.toLowerCase()
  return host === 'localhost' || host === '127.0.0.1' || host === '::1' || host === '[::1]'
}

/**
 * Parses a localhost port/URL or external http(s) URL for a left-menu Browser Preview tab.
 * Rejects non-http(s) schemes (javascript:, file:, data:).
 */
export function parseSidebarPreviewInput(raw: string): { url: string; mode: SidebarPreviewMode } | { error: string } {
  const trimmed = raw.trim()
  if (!trimmed) {
    return { error: 'Enter a port (for example 5173) or an http(s) URL.' }
  }
  let candidate = trimmed
  const hasHttpScheme = /^https?:\/\//i.test(trimmed)
  const isHostPort = /^(?:localhost|127\.0\.0\.1|\[::1\]|[a-zA-Z0-9-]+(?:\.[a-zA-Z0-9-]+)+):\d{1,5}(?:[/?#]|$)/i.test(trimmed)
  if (/^\d{2,5}$/.test(trimmed)) {
    const port = Number(trimmed)
    if (port < 1 || port > 65535) return { error: 'Port must be between 1 and 65535.' }
    candidate = `http://localhost:${port}/`
  } else if (/^:\d{2,5}(?:[/?#].*)?$/.test(trimmed)) {
    candidate = `http://localhost${trimmed}`
  } else if (!hasHttpScheme && (isHostPort || !/^[a-zA-Z][a-zA-Z0-9+.-]*:/.test(trimmed))) {
    const firstSegment = trimmed.split(/[/?#]/, 1)[0] || ''
    const isLocalCandidate = /^(?:localhost|127\.0\.0\.1|\[::1\])(?::\d{1,5})?$/i.test(firstSegment)
    candidate = `${isLocalCandidate ? 'http' : 'https'}://${trimmed}`
  }
  try {
    const parsed = new URL(candidate)
    if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
      return { error: 'Only http:// and https:// URLs are supported.' }
    }
    const mode: SidebarPreviewMode = isLoopbackHost(parsed.hostname) ? 'localhost' : 'browser'
    return { url: parsed.toString(), mode }
  } catch {
    return { error: 'Enter a valid port or http(s) URL (for example 5173 or https://example.com).' }
  }
}

export function defaultPreviewTitle(url: string, mode: SidebarPreviewMode): string {
  try {
    const parsed = new URL(url)
    if (mode === 'localhost') {
      return parsed.port ? `Preview :${parsed.port}` : 'Preview'
    }
    return parsed.hostname || 'Live Browser'
  } catch {
    return mode === 'localhost' ? 'Preview' : 'Live Browser'
  }
}

function nextFreeShellTab(projectId: string, existingTabs: SidebarToolTab[]): number {
  const used = new Set<number>()
  for (const tab of existingTabs) {
    if (tab.kind === 'terminal') {
      used.add(tab.shellTab)
      for (const pane of terminalTabAllShells(tab)) used.add(pane)
    }
  }
  const panelTabs = readShellTabs(projectId, safeStorage())
  for (const group of panelTabs.tabs) {
    for (const shell of group) used.add(shell)
  }
  let candidate = 1
  while (used.has(candidate)) candidate += 1
  return candidate
}

export function terminalTabPanes(tab: SidebarTerminalTab): number[] {
  return collectLayoutShells(terminalTabLayout(tab))
}

type SidebarToolTabsState = {
  scope: string
  tabsByProject: Record<string, SidebarToolTab[]>
  active: ActiveSidebarToolTab | null
  focusedShellByTab: Record<string, number>
  syncScope: (scope?: string) => void
  addTerminalTab: (projectId: string, opts?: { title?: string; shellTab?: number; group?: string | null; open?: boolean }) => SidebarTerminalTab
  addTerminalPage: (projectId: string, tabId: string) => SidebarTerminalPage | null
  selectTerminalPage: (projectId: string, tabId: string, pageId: string) => void
  closeTerminalPage: (projectId: string, tabId: string, pageId: string) => number[]
  addPreviewTab: (projectId: string, opts?: { title?: string; url?: string; mode?: SidebarPreviewMode; viewport?: SidebarPreviewViewport; group?: string | null; open?: boolean }) => SidebarPreviewTab
  addPagePin: (projectId: string, opts: { page: SidebarPageKind; ref?: string; title?: string; group?: string | null; open?: boolean }) => SidebarPagePin
  unpinPage: (projectId: string, page: SidebarPageKind, ref?: string) => void
  isPagePinned: (projectId: string, page: SidebarPageKind, ref?: string) => boolean
  togglePagePin: (projectId: string, opts: { page: SidebarPageKind; ref?: string; title?: string; group?: string | null; open?: boolean }) => boolean
  openTab: (projectId: string, tabId: string) => void
  closeActive: () => void
  renameTab: (projectId: string, tabId: string, title: string) => void
  setFocusedTerminalPane: (tabId: string, shellTab: number) => void
  splitTerminalTab: (projectId: string, tabId: string, direction?: TerminalSplitDirection, targetShell?: number) => number | null
  closeTerminalSplitPane: (projectId: string, tabId: string, shellTab: number) => void
  resizeTerminalSplit: (projectId: string, tabId: string, splitId: string, sizes: number[]) => void
  resizeTerminalSplitPanes: (projectId: string, tabId: string, sizes: Record<number, number>) => void
  updatePreviewTab: (projectId: string, tabId: string, patch: Partial<Pick<SidebarPreviewTab, 'url' | 'mode' | 'viewport' | 'title'>>) => void
  moveTabToGroup: (projectId: string, tabId: string, group: string | null) => void
  removeTab: (projectId: string, tabId: string) => void
}

const initialScope = getRawActiveWorkspaceId()

export const useSidebarToolTabsStore = create<SidebarToolTabsState>((set, get) => ({
  scope: initialScope,
  tabsByProject: readPersistedMap(initialScope),
  active: null,
  focusedShellByTab: {},

  syncScope: (explicitScope?: string) => {
    const nextScope = explicitScope ?? getRawActiveWorkspaceId()
    if (get().scope === nextScope) return
    set({
      scope: nextScope,
      tabsByProject: readPersistedMap(nextScope),
      active: null,
    })
  },

  addTerminalTab: (projectId, opts) => {
    get().syncScope()
    const state = get()
    const current = state.tabsByProject[projectId] ?? []
    // One Terminal row per project in the left menu (#6512): reuse the existing entry, adding an internal page if
    // promoting a distinct shell from the right pane.
    const existing = current.find((t): t is SidebarTerminalTab => t.kind === 'terminal')
    if (existing) {
      if (opts?.shellTab !== undefined) {
        const existingPages = terminalTabPages(existing)
        const matchingPage = existingPages.find(page => collectLayoutShells(page.layout).includes(opts.shellTab!))
        if (matchingPage) {
          if (existing.activePageId !== matchingPage.id) {
            get().selectTerminalPage(projectId, existing.id, matchingPage.id)
          }
          if (opts.open !== false) get().openTab(projectId, existing.id)
          return existing
        }
        const addedPage: SidebarTerminalPage = {
          id: `page-${randomUUID().slice(0, 8)}`,
          title: `Terminal ${opts.shellTab}`,
          layout: { type: 'pane', shell: opts.shellTab },
        }
        const nextPages = [...existingPages, addedPage]
        const updated: SidebarTerminalTab = {
          ...existing,
          shellTab: opts.shellTab,
          pages: nextPages,
          activePageId: addedPage.id,
          layout: undefined,
          panes: undefined,
          splitSizes: undefined,
        }
        const nextList = current.map(t => t.id === existing.id ? updated : t)
        const nextMap = { ...state.tabsByProject, [projectId]: nextList }
        writePersistedMap(state.scope, nextMap)
        set({
          tabsByProject: nextMap,
          focusedShellByTab: { ...state.focusedShellByTab, [existing.id]: opts.shellTab },
        })
        if (opts.open !== false) get().openTab(projectId, existing.id)
        return updated
      }
      if (opts?.open !== false) get().openTab(projectId, existing.id)
      return existing
    }
    const shellTab = opts?.shellTab ?? nextFreeShellTab(projectId, current)
    const title = opts?.title?.trim() || 'Terminal'
    const initialPage: SidebarTerminalPage = {
      id: `page-${randomUUID().slice(0, 8)}`,
      title: `Terminal ${shellTab}`,
      layout: { type: 'pane', shell: shellTab },
    }
    const tab: SidebarTerminalTab = {
      id: `term-${randomUUID().slice(0, 8)}`,
      projectId,
      kind: 'terminal',
      title,
      shellTab,
      pages: [initialPage],
      activePageId: initialPage.id,
      group: opts?.group ?? null,
    }
    const nextMap = { ...state.tabsByProject, [projectId]: [...current, tab] }
    writePersistedMap(state.scope, nextMap)
    set({
      tabsByProject: nextMap,
      focusedShellByTab: { ...state.focusedShellByTab, [tab.id]: shellTab },
    })
    if (opts?.open !== false) get().openTab(projectId, tab.id)
    return tab
  },

  addTerminalPage: (projectId, tabId) => {
    get().syncScope()
    const state = get()
    const current = state.tabsByProject[projectId]
    if (!current) return null
    const target = current.find((tab): tab is SidebarTerminalTab => tab.id === tabId && tab.kind === 'terminal')
    if (!target) return null
    const nextShell = nextFreeShellTab(projectId, current)
    const nextPage: SidebarTerminalPage = {
      id: `page-${randomUUID().slice(0, 8)}`,
      title: `Terminal ${nextShell}`,
      layout: { type: 'pane', shell: nextShell },
    }
    const nextPages = [...terminalTabPages(target), nextPage]
    const nextList = current.map(tab =>
      tab.id === tabId && tab.kind === 'terminal'
        ? {
            ...tab,
            shellTab: nextShell,
            pages: nextPages,
            activePageId: nextPage.id,
            layout: undefined,
            panes: undefined,
            splitSizes: undefined,
          }
        : tab,
    )
    const nextMap = { ...state.tabsByProject, [projectId]: nextList }
    writePersistedMap(state.scope, nextMap)
    set({
      tabsByProject: nextMap,
      focusedShellByTab: { ...state.focusedShellByTab, [tabId]: nextShell },
    })
    return nextPage
  },

  selectTerminalPage: (projectId, tabId, pageId) => {
    const state = get()
    const current = state.tabsByProject[projectId]
    if (!current) return
    let focusedShell: number | undefined
    const nextList = current.map(tab => {
      if (tab.id !== tabId || tab.kind !== 'terminal') return tab
      const pages = terminalTabPages(tab)
      const chosen = pages.find(p => p.id === pageId)
      if (!chosen) return tab
      const shells = collectLayoutShells(chosen.layout)
      focusedShell = shells[0] ?? tab.shellTab
      return {
        ...tab,
        shellTab: shells[0] ?? tab.shellTab,
        pages,
        activePageId: chosen.id,
        layout: chosen.layout.type === 'split' ? chosen.layout : undefined,
        panes: shells.length > 1 ? shells : undefined,
      }
    })
    const nextMap = { ...state.tabsByProject, [projectId]: nextList }
    writePersistedMap(state.scope, nextMap)
    set({
      tabsByProject: nextMap,
      ...(focusedShell !== undefined ? { focusedShellByTab: { ...state.focusedShellByTab, [tabId]: focusedShell } } : {}),
    })
  },

  closeTerminalPage: (projectId, tabId, pageId) => {
    const state = get()
    const current = state.tabsByProject[projectId]
    if (!current) return []
    let closedShells: number[] = []
    let nextFocused: number | undefined
    const nextList = current.map(tab => {
      if (tab.id !== tabId || tab.kind !== 'terminal') return tab
      const pages = terminalTabPages(tab)
      if (pages.length <= 1) return tab
      const index = pages.findIndex(p => p.id === pageId)
      if (index < 0) return tab
      closedShells = collectLayoutShells(pages[index].layout)
      const remaining = pages.filter(p => p.id !== pageId)
      const nextActive = tab.activePageId === pageId ? remaining[Math.max(0, index - 1)] : (remaining.find(p => p.id === tab.activePageId) ?? remaining[0])
      const activeShells = collectLayoutShells(nextActive.layout)
      nextFocused = activeShells[0]
      return {
        ...tab,
        shellTab: activeShells[0] ?? tab.shellTab,
        pages: remaining,
        activePageId: nextActive.id,
        layout: nextActive.layout.type === 'split' ? nextActive.layout : undefined,
        panes: activeShells.length > 1 ? activeShells : undefined,
      }
    })
    if (closedShells.length === 0) return []
    const nextMap = { ...state.tabsByProject, [projectId]: nextList }
    writePersistedMap(state.scope, nextMap)
    set({
      tabsByProject: nextMap,
      ...(nextFocused !== undefined ? { focusedShellByTab: { ...state.focusedShellByTab, [tabId]: nextFocused } } : {}),
    })
    return closedShells
  },

  addPreviewTab: (projectId, opts) => {
    get().syncScope()
    const state = get()
    const current = state.tabsByProject[projectId] ?? []
    const parsed = opts?.url ? parseSidebarPreviewInput(opts.url) : { url: 'http://localhost:5173/', mode: 'localhost' as const }
    const url = 'error' in parsed ? 'http://localhost:5173/' : parsed.url
    const mode: SidebarPreviewMode = opts?.mode ?? ('error' in parsed ? 'localhost' : parsed.mode)
    const title = opts?.title?.trim() || defaultPreviewTitle(url, mode)
    const tab: SidebarPreviewTab = {
      id: `prev-${randomUUID().slice(0, 8)}`,
      projectId,
      kind: 'preview',
      title,
      mode,
      url,
      viewport: opts?.viewport ?? 'fit',
      group: opts?.group ?? null,
    }
    const nextMap = { ...state.tabsByProject, [projectId]: [...current, tab] }
    writePersistedMap(state.scope, nextMap)
    set({ tabsByProject: nextMap })
    if (opts?.open !== false) get().openTab(projectId, tab.id)
    return tab
  },

  addPagePin: (projectId, opts) => {
    get().syncScope()
    const state = get()
    const current = state.tabsByProject[projectId] ?? []
    const ref = normalizePageRef(opts.ref)
    const existing = current.find(tab => matchesPagePin(tab, opts.page, ref))
    if (existing) {
      if (opts.open) get().openTab(projectId, existing.id)
      return existing
    }
    const title = opts.title?.trim() || SIDEBAR_PAGE_DEFAULT_TITLES[opts.page]
    const tab: SidebarPagePin = {
      id: `page-${opts.page}-${randomUUID().slice(0, 8)}`,
      projectId,
      kind: 'page',
      page: opts.page,
      ...(ref ? { ref } : {}),
      title,
      group: opts.group ?? null,
    }
    const nextMap = { ...state.tabsByProject, [projectId]: [...current, tab] }
    writePersistedMap(state.scope, nextMap)
    set({ tabsByProject: nextMap })
    if (opts.open) get().openTab(projectId, tab.id)
    return tab
  },

  unpinPage: (projectId, page, ref) => {
    get().syncScope()
    const state = get()
    const current = state.tabsByProject[projectId]
    if (!current) return
    const existing = current.find(tab => matchesPagePin(tab, page, ref))
    if (!existing) return
    get().removeTab(projectId, existing.id)
  },

  isPagePinned: (projectId, page, ref) => {
    const current = get().tabsByProject[projectId] ?? EMPTY_TABS
    return current.some(tab => matchesPagePin(tab, page, ref))
  },

  togglePagePin: (projectId, opts) => {
    get().syncScope()
    if (get().isPagePinned(projectId, opts.page, opts.ref)) {
      get().unpinPage(projectId, opts.page, opts.ref)
      return false
    }
    get().addPagePin(projectId, opts)
    return true
  },

  openTab: (projectId, tabId) => {
    openAppProduct({ surface: 'work', id: projectId })
    closeTerminalConversation()
    useProjectDashboardPage.getState().close()
    useProjectWorkflowPage.getState().close()
    set({
      active: {
        projectId,
        tabId,
        identity: captureChatIdentity(),
        workspace: getRawActiveWorkspaceId(),
      },
    })
    if (typeof window !== 'undefined') window.dispatchEvent(new Event('close-app-sidebar'))
  },

  closeActive: () => {
    if (get().active !== null) set({ active: null })
  },

  renameTab: (projectId, tabId, title) => {
    const trimmed = title.trim()
    if (!trimmed) return
    const state = get()
    const current = state.tabsByProject[projectId]
    if (!current) return
    const nextList = current.map(tab => tab.id === tabId ? { ...tab, title: trimmed } : tab)
    const nextMap = { ...state.tabsByProject, [projectId]: nextList }
    writePersistedMap(state.scope, nextMap)
    set({ tabsByProject: nextMap })
  },

  setFocusedTerminalPane: (tabId, shellTab) => {
    if (get().focusedShellByTab[tabId] === shellTab) return
    set(state => ({ focusedShellByTab: { ...state.focusedShellByTab, [tabId]: shellTab } }))
  },

  splitTerminalTab: (projectId, tabId, direction = 'vertical', targetShell) => {
    get().syncScope()
    const state = get()
    const current = state.tabsByProject[projectId]
    if (!current) return null
    const target = current.find((tab): tab is SidebarTerminalTab => tab.id === tabId && tab.kind === 'terminal')
    if (!target) return null
    const nextShell = nextFreeShellTab(projectId, current)
    const pages = terminalTabPages(target)
    const currentPage = activeTerminalPage(target)
    const existingPanes = collectLayoutShells(currentPage.layout)
    const focused = targetShell ?? state.focusedShellByTab[tabId]
    const anchor = focused && existingPanes.includes(focused) ? focused : existingPanes[existingPanes.length - 1] ?? target.shellTab
    const splitId = `split-${randomUUID().slice(0, 8)}`
    // Side-by-side columns live at the page root; stacking (Split down) lives inside each column (#6512).
    const nextLayout = direction === 'horizontal'
      ? addColumnToLayout(currentPage.layout, nextShell, splitId)
      : splitLayoutNode(currentPage.layout, anchor, nextShell, 'vertical', splitId)
    const nextPanes = collectLayoutShells(nextLayout)
    const nextPages = pages.map(page => page.id === currentPage.id ? { ...page, layout: nextLayout } : page)
    const nextList = current.map(tab =>
      tab.id === tabId && tab.kind === 'terminal'
        ? {
            ...tab,
            shellTab: nextPanes[0] ?? tab.shellTab,
            pages: nextPages,
            activePageId: currentPage.id,
            layout: nextLayout,
            panes: nextPanes,
            splitSizes: undefined,
          }
        : tab,
    )
    const nextMap = { ...state.tabsByProject, [projectId]: nextList }
    writePersistedMap(state.scope, nextMap)
    set({
      tabsByProject: nextMap,
      focusedShellByTab: { ...state.focusedShellByTab, [tabId]: nextShell },
    })
    return nextShell
  },

  closeTerminalSplitPane: (projectId, tabId, shellTab) => {
    const state = get()
    const current = state.tabsByProject[projectId]
    if (!current) return
    let nextFocused = state.focusedShellByTab[tabId]
    const nextList = current.map(tab => {
      if (tab.id !== tabId || tab.kind !== 'terminal') return tab
      const pages = terminalTabPages(tab)
      const currentPage = activeTerminalPage(tab)
      const panes = collectLayoutShells(currentPage.layout)
      if (panes.length <= 1 || !panes.includes(shellTab)) return tab
      const updated = removeLayoutShell(currentPage.layout, shellTab)
      if (!updated) return tab
      const remaining = collectLayoutShells(updated)
      if (nextFocused === shellTab) nextFocused = remaining[0]
      const nextPages = pages.map(page => page.id === currentPage.id ? { ...page, layout: updated } : page)
      return {
        ...tab,
        shellTab: remaining[0],
        pages: nextPages,
        activePageId: currentPage.id,
        layout: updated.type === 'split' ? updated : undefined,
        panes: remaining.length > 1 ? remaining : undefined,
        splitSizes: undefined,
      }
    })
    const nextMap = { ...state.tabsByProject, [projectId]: nextList }
    writePersistedMap(state.scope, nextMap)
    set({
      tabsByProject: nextMap,
      ...(nextFocused !== undefined ? { focusedShellByTab: { ...state.focusedShellByTab, [tabId]: nextFocused } } : {}),
    })
  },

  resizeTerminalSplit: (projectId, tabId, splitId, sizes) => {
    const state = get()
    const current = state.tabsByProject[projectId]
    if (!current) return
    const nextList = current.map(tab => {
      if (tab.id !== tabId || tab.kind !== 'terminal') return tab
      const pages = terminalTabPages(tab)
      const currentPage = activeTerminalPage(tab)
      const nextLayout = resizeLayoutSplit(currentPage.layout, splitId, sizes)
      if (nextLayout === currentPage.layout) return tab
      const nextPages = pages.map(page => page.id === currentPage.id ? { ...page, layout: nextLayout } : page)
      return {
        ...tab,
        pages: nextPages,
        activePageId: currentPage.id,
        layout: nextLayout,
      }
    })
    const nextMap = { ...state.tabsByProject, [projectId]: nextList }
    writePersistedMap(state.scope, nextMap)
    set({ tabsByProject: nextMap })
  },

  resizeTerminalSplitPanes: (projectId, tabId, sizes) => {
    const state = get()
    const current = state.tabsByProject[projectId]
    if (!current) return
    const nextList = current.map(tab =>
      tab.id === tabId && tab.kind === 'terminal'
        ? { ...tab, splitSizes: { ...(tab.splitSizes ?? {}), ...sizes } }
        : tab,
    )
    const nextMap = { ...state.tabsByProject, [projectId]: nextList }
    writePersistedMap(state.scope, nextMap)
    set({ tabsByProject: nextMap })
  },

  updatePreviewTab: (projectId, tabId, patch) => {
    const state = get()
    const current = state.tabsByProject[projectId]
    if (!current) return
    const nextList = current.map(tab => {
      if (tab.id !== tabId || tab.kind !== 'preview') return tab
      return {
        ...tab,
        ...(patch.url !== undefined ? { url: patch.url } : {}),
        ...(patch.mode !== undefined ? { mode: patch.mode } : {}),
        ...(patch.viewport !== undefined ? { viewport: patch.viewport } : {}),
        ...(patch.title !== undefined && patch.title.trim() ? { title: patch.title.trim() } : {}),
      }
    })
    const nextMap = { ...state.tabsByProject, [projectId]: nextList }
    writePersistedMap(state.scope, nextMap)
    set({ tabsByProject: nextMap })
  },

  moveTabToGroup: (projectId, tabId, group) => {
    const state = get()
    const current = state.tabsByProject[projectId]
    if (!current) return
    const normalized = group && group.trim() ? group.trim() : null
    const nextList = current.map(tab => tab.id === tabId ? { ...tab, group: normalized } : tab)
    const nextMap = { ...state.tabsByProject, [projectId]: nextList }
    writePersistedMap(state.scope, nextMap)
    set({ tabsByProject: nextMap })
  },

  removeTab: (projectId, tabId) => {
    const state = get()
    const current = state.tabsByProject[projectId]
    if (!current) return
    const nextList = current.filter(tab => tab.id !== tabId)
    const nextMap = { ...state.tabsByProject }
    if (nextList.length > 0) nextMap[projectId] = nextList
    else delete nextMap[projectId]
    writePersistedMap(state.scope, nextMap)
    const nextActive = state.active?.projectId === projectId && state.active?.tabId === tabId ? null : state.active
    set({ tabsByProject: nextMap, active: nextActive })
  },
}))

export function closeSidebarToolTab() {
  useSidebarToolTabsStore.getState().closeActive()
}

if (typeof window !== 'undefined') {
  window.addEventListener('agentworks:close-sidebar-tool-tab', () => {
    useSidebarToolTabsStore.getState().closeActive()
  })
}

export function useProjectSidebarToolTabs(projectId: string | undefined): SidebarToolTab[] {
  return useSidebarToolTabsStore(state => (projectId ? state.tabsByProject[projectId] ?? EMPTY_TABS : EMPTY_TABS))
}

export function isPagePinned(projectId: string, page: SidebarPageKind, ref?: string): boolean {
  return useSidebarToolTabsStore.getState().isPagePinned(projectId, page, ref)
}

export function togglePagePin(
  projectId: string,
  opts: { page: SidebarPageKind; ref?: string; title?: string; group?: string | null; open?: boolean },
): boolean {
  return useSidebarToolTabsStore.getState().togglePagePin(projectId, opts)
}

export function useIsPagePinned(projectId: string | undefined, page: SidebarPageKind, ref?: string): boolean {
  return useSidebarToolTabsStore(state => {
    if (!projectId) return false
    const tabs = state.tabsByProject[projectId]
    if (!tabs) return false
    return tabs.some(tab => matchesPagePin(tab, page, ref))
  })
}

export function shownSidebarToolTab(
  active: ActiveSidebarToolTab | null,
  tabsByProject: Record<string, SidebarToolTab[]>,
  projectId: string | undefined,
  connection = getRawActiveWorkspaceId(),
): SidebarToolTab | undefined {
  if (!active || !projectId || active.projectId !== projectId) return undefined
  if (!isChatIdentityCurrent(active.identity) || active.workspace !== connection) return undefined
  return (tabsByProject[projectId] ?? []).find(tab => tab.id === active.tabId)
}

export function useShownSidebarToolTab(projectId: string | undefined, connection?: string): SidebarToolTab | undefined {
  return useSidebarToolTabsStore(state => shownSidebarToolTab(state.active, state.tabsByProject, projectId, connection))
}
