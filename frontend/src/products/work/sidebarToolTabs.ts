import { create } from 'zustand'
import { captureChatIdentity, isChatIdentityCurrent } from '../../utils/chatIdentity'
import { getRawActiveWorkspaceId } from '../../utils/desktopConnection'
import { openAppProduct } from '../../utils/appNavigation'
import { randomUUID } from '../../utils/randomUUID'
import { readShellTabs } from './codeShellPanelHelpers'
import { useProjectDashboardPage } from './projectDashboardOpen'
import { closeTerminalConversation } from './terminalConversationSelection'

export type SidebarPreviewMode = 'localhost' | 'browser'
export type SidebarPreviewViewport = 'fit' | 'desktop' | 'mobile'

export type SidebarTerminalTab = {
  id: string
  projectId: string
  kind: 'terminal'
  title: string
  shellTab: number
  /** Ordered shell tab numbers stacked top-to-bottom when split down (#6512). Defaults to [shellTab]. */
  panes?: number[]
  /** Flex weights keyed by shell tab number for dragged split heights. */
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

export type SidebarToolTab = SidebarTerminalTab | SidebarPreviewTab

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

function normalizeLoadedTab(raw: unknown, projectId: string): SidebarToolTab | null {
  if (!raw || typeof raw !== 'object') return null
  const r = raw as Record<string, unknown>
  const id = typeof r.id === 'string' && r.id.trim() ? r.id.trim() : ''
  const title = typeof r.title === 'string' && r.title.trim() ? r.title.trim() : ''
  const group = typeof r.group === 'string' && r.group.trim() ? r.group.trim() : null
  if (!id || !title) return null
  if (r.kind === 'terminal') {
    const shellTab = typeof r.shellTab === 'number' && Number.isInteger(r.shellTab) && r.shellTab >= 1 ? r.shellTab : 1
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
  return null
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
    for (const [projectId, list] of Object.entries(parsed)) {
      if (!Array.isArray(list)) continue
      const tabs = list.map(item => normalizeLoadedTab(item, projectId)).filter((x): x is SidebarToolTab => Boolean(x))
      if (tabs.length > 0) out[projectId] = tabs
    }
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
      for (const pane of tab.panes ?? []) used.add(pane)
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
  return tab.panes && tab.panes.length > 0 ? tab.panes : [tab.shellTab]
}

type SidebarToolTabsState = {
  scope: string
  tabsByProject: Record<string, SidebarToolTab[]>
  active: ActiveSidebarToolTab | null
  syncScope: (scope?: string) => void
  addTerminalTab: (projectId: string, opts?: { title?: string; shellTab?: number; group?: string | null; open?: boolean }) => SidebarTerminalTab
  addPreviewTab: (projectId: string, opts?: { title?: string; url?: string; mode?: SidebarPreviewMode; viewport?: SidebarPreviewViewport; group?: string | null; open?: boolean }) => SidebarPreviewTab
  openTab: (projectId: string, tabId: string) => void
  closeActive: () => void
  renameTab: (projectId: string, tabId: string, title: string) => void
  splitTerminalTab: (projectId: string, tabId: string) => number | null
  closeTerminalSplitPane: (projectId: string, tabId: string, shellTab: number) => void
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
    // Reuse existing pinned tab if promoting a right-pane shell that is already pinned.
    if (opts?.shellTab !== undefined) {
      const existing = current.find((t): t is SidebarTerminalTab => t.kind === 'terminal' && t.shellTab === opts.shellTab)
      if (existing) {
        if (opts.open !== false) get().openTab(projectId, existing.id)
        return existing
      }
    }
    const shellTab = opts?.shellTab ?? nextFreeShellTab(projectId, current)
    const terminalCount = current.filter(t => t.kind === 'terminal').length
    const title = opts?.title?.trim() || `Terminal ${opts?.shellTab ?? (terminalCount + 1)}`
    const tab: SidebarTerminalTab = {
      id: `term-${randomUUID().slice(0, 8)}`,
      projectId,
      kind: 'terminal',
      title,
      shellTab,
      group: opts?.group ?? null,
    }
    const nextMap = { ...state.tabsByProject, [projectId]: [...current, tab] }
    writePersistedMap(state.scope, nextMap)
    set({ tabsByProject: nextMap })
    if (opts?.open !== false) get().openTab(projectId, tab.id)
    return tab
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

  openTab: (projectId, tabId) => {
    openAppProduct({ surface: 'work', id: projectId })
    closeTerminalConversation()
    useProjectDashboardPage.getState().close()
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

  splitTerminalTab: (projectId, tabId) => {
    get().syncScope()
    const state = get()
    const current = state.tabsByProject[projectId]
    if (!current) return null
    const target = current.find((tab): tab is SidebarTerminalTab => tab.id === tabId && tab.kind === 'terminal')
    if (!target) return null
    const nextShell = nextFreeShellTab(projectId, current)
    const nextPanes = [...terminalTabPanes(target), nextShell]
    const nextList = current.map(tab =>
      tab.id === tabId && tab.kind === 'terminal'
        ? { ...tab, panes: nextPanes }
        : tab,
    )
    const nextMap = { ...state.tabsByProject, [projectId]: nextList }
    writePersistedMap(state.scope, nextMap)
    set({ tabsByProject: nextMap })
    return nextShell
  },

  closeTerminalSplitPane: (projectId, tabId, shellTab) => {
    const state = get()
    const current = state.tabsByProject[projectId]
    if (!current) return
    const nextList = current.map(tab => {
      if (tab.id !== tabId || tab.kind !== 'terminal') return tab
      const panes = terminalTabPanes(tab)
      if (panes.length <= 1 || !panes.includes(shellTab)) return tab
      const remaining = panes.filter(p => p !== shellTab)
      const nextSizes = tab.splitSizes ? { ...tab.splitSizes } : undefined
      if (nextSizes) delete nextSizes[shellTab]
      return {
        ...tab,
        shellTab: remaining[0],
        panes: remaining.length > 1 ? remaining : undefined,
        splitSizes: remaining.length > 1 && nextSizes && Object.keys(nextSizes).length > 0 ? nextSizes : undefined,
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
