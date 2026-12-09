import { Suspense, lazy, useCallback, useEffect, useRef, useState, type FormEvent } from 'react'
import { createPortal } from 'react-dom'
import { create } from 'zustand'
import { ArrowLeft, Columns2, ExternalLink, FileText, Globe, LayoutDashboard, ListChecks, Loader2, Maximize2, Monitor, MoreHorizontal, PanelRight, PinOff, Plus, RefreshCw, Rocket, Rows2, Server, Smartphone, Terminal as TerminalIcon, Users, Workflow, X } from 'lucide-react'
import api from '../../services/api'
import { isLocalPreviewWorkspace } from '../../components/workspace/previewEnvironment'
import { forwardSSHPreviewPort, listSSHPreviewPorts, type SSHPreviewPort } from '../../services/desktopConnections'
import { useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import { remoteProjectConnection } from '../../utils/remoteSessions'
import { SSHPreviewPortsBar } from './SSHPreviewPortsBar'
import {
  activeTerminalPage,
  defaultPreviewTitle,
  isLoopbackHost,
  parseSidebarPreviewInput,
  terminalTabLayout,
  terminalTabPages,
  terminalTabPanes,
  useSidebarToolTabsStore,
  type SidebarPageKind,
  type SidebarPagePin,
  type SidebarPreviewMode,
  type SidebarPreviewTab,
  type SidebarPreviewViewport,
  type SidebarToolTab,
} from './sidebarToolTabs'
import {
  sidebarPageUnavailableReason,
  useSidebarPageRegistration,
  type SidebarPageContext,
} from './sidebarPageRegistry'

type PinnedTerminalHeaderSlotsState = {
  statusEl: HTMLSpanElement | null
  actionsEl: HTMLSpanElement | null
  setStatusEl: (el: HTMLSpanElement | null) => void
  setActionsEl: (el: HTMLSpanElement | null) => void
}

const usePinnedTerminalHeaderSlots = create<PinnedTerminalHeaderSlotsState>(set => ({
  statusEl: null,
  actionsEl: null,
  setStatusEl: statusEl => set({ statusEl }),
  setActionsEl: actionsEl => set({ actionsEl }),
}))

const LazyPinnedCodeShellTerminal = lazy(() =>
  import('./CodeShellPanel').then(module => ({ default: module.PinnedCodeShellTerminal })),
)
const LazyWorkflowLiveBrowser = lazy(() => import('../../components/workflow/WorkflowLiveBrowser'))

type WorkspaceBrowserSettings = {
  loading: boolean
  mode: string
  port: number
  error: string
}

function isSameAppOrigin(url: string): boolean {
  if (typeof window === 'undefined' || !window.location?.origin) return false
  try {
    const target = new URL(url)
    const current = new URL(window.location.origin)
    if (target.origin === current.origin) return true
    // Guard localhost vs 127.0.0.1 on the exact same port as the running AgentWorks window.
    return (
      target.protocol === current.protocol &&
      target.port === current.port &&
      isLoopbackHost(target.hostname) &&
      isLoopbackHost(current.hostname)
    )
  } catch {
    return false
  }
}

function liveViewportSize(vp: SidebarPreviewViewport): { width: number; height: number } | undefined {
  if (vp === 'mobile') return { width: 390, height: 844 }
  if (vp === 'desktop') return { width: 1280, height: 800 }
  return undefined
}

function pageHeaderIcon(page: SidebarPageKind) {
  const cls = 'h-4 w-4 shrink-0 text-muted-foreground'
  switch (page) {
    case 'autopilot': return <ListChecks aria-hidden="true" className={cls} />
    case 'team': return <Users aria-hidden="true" className={cls} />
    case 'deploys': return <Rocket aria-hidden="true" className={cls} />
    case 'workflows': return <Workflow aria-hidden="true" className={cls} />
    case 'dashboard': return <LayoutDashboard aria-hidden="true" className={cls} />
    case 'file': return <FileText aria-hidden="true" className={cls} />
  }
}

/** Header shown in the main canvas top bar when a pinned left-menu Terminal, Browser Preview, or Page tab is active (#6512, #6619). */
export function SidebarToolTabHeader({
  tab,
  showShell = true,
  pageContext,
  onMoveToRightPane,
  onUnpin,
  onClose,
}: {
  tab: SidebarToolTab
  showShell?: boolean
  pageContext?: SidebarPageContext
  onMoveToRightPane?: () => void
  onUnpin?: () => void
  onClose: () => void
}) {
  const isTerminal = tab.kind === 'terminal'
  const isPage = tab.kind === 'page'
  const pageRegistration = useSidebarPageRegistration(isPage ? tab.page : undefined)
  const pages = isTerminal ? terminalTabPages(tab) : []
  const currentPage = isTerminal ? activeTerminalPage(tab) : null
  const isSplit = isTerminal && terminalTabPanes(tab).length > 1
  const splitTerminalTab = useSidebarToolTabsStore(state => state.splitTerminalTab)
  const addTerminalPage = useSidebarToolTabsStore(state => state.addTerminalPage)
  const selectTerminalPage = useSidebarToolTabsStore(state => state.selectTerminalPage)
  const closeTerminalPage = useSidebarToolTabsStore(state => state.closeTerminalPage)
  const setStatusEl = usePinnedTerminalHeaderSlots(state => state.setStatusEl)
  const setActionsEl = usePinnedTerminalHeaderSlots(state => state.setActionsEl)
  const [overflowOpen, setOverflowOpen] = useState(false)
  const overflowRef = useRef<HTMLDivElement | null>(null)

  const handleClosePage = (pageId: string) => {
    if (!isTerminal) return
    const closedShells = closeTerminalPage(tab.projectId, tab.id, pageId)
    for (const shell of closedShells) {
      void api.post(`/api/agent-profiles/work/projects/${encodeURIComponent(tab.projectId)}/shell/stop${shell > 1 ? `?tab=${shell}` : ''}`).catch(() => undefined)
    }
  }

  useEffect(() => {
    if (!overflowOpen) return
    const onOutside = (event: MouseEvent) => {
      if (!overflowRef.current?.contains(event.target as Node)) setOverflowOpen(false)
    }
    const onKey = (event: KeyboardEvent) => {
      if (event.key === 'Escape') setOverflowOpen(false)
    }
    document.addEventListener('mousedown', onOutside)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('mousedown', onOutside)
      document.removeEventListener('keydown', onKey)
    }
  }, [overflowOpen])

  if (isPage) {
    if (pageRegistration?.renderHeader && pageContext) {
      return <>{pageRegistration.renderHeader(pageContext)}</>
    }
    return (
      <div
        data-testid="sidebar-tool-tab-header"
        className="flex min-w-0 flex-1 items-center gap-1.5 pr-1"
      >
        <button
          type="button"
          data-testid="sidebar-tool-tab-back"
          onClick={onClose}
          title="Back to chat (Esc)"
          aria-label="Back to chat"
          className="inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-lg text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          <ArrowLeft className="h-4 w-4" aria-hidden="true" />
        </button>
        <span className="inline-flex min-w-0 items-center gap-1.5 text-sm font-semibold text-foreground">
          {pageHeaderIcon(tab.page)}
          <span className="truncate">{tab.title}</span>
        </span>
        <div className="ml-auto flex shrink-0 items-center gap-1">
          {onUnpin && (
            <button
              type="button"
              data-testid="sidebar-tool-tab-unpin"
              onClick={onUnpin}
              title="Unpin from left menu"
              className="inline-flex h-7 items-center gap-1.5 rounded-md border border-border bg-background px-2 text-xs font-medium text-muted-foreground transition-colors hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
            >
              <PinOff className="h-3.5 w-3.5" aria-hidden="true" />
              <span className="hidden sm:inline">Unpin</span>
            </button>
          )}
        </div>
      </div>
    )
  }

  const headerBtn =
    'inline-flex h-7 items-center gap-1.5 rounded-md border border-border bg-background px-2 text-xs font-medium text-muted-foreground transition-colors hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'

  return (
    <div
      data-testid="sidebar-tool-tab-header"
      className="flex min-w-0 flex-1 items-center gap-2 pr-1"
    >
      {isTerminal && showShell && pages.length > 1 ? (
        <div className="flex min-w-0 items-center gap-1 overflow-x-auto" role="tablist" aria-label="Terminals">
          {pages.map(page => {
            const selected = page.id === currentPage?.id
            return (
              <div
                key={page.id}
                className={`inline-flex h-7 shrink-0 items-center rounded-md border text-xs ${selected ? 'border-border bg-muted font-medium text-foreground' : 'border-transparent text-muted-foreground hover:bg-muted/60 hover:text-foreground'}`}
              >
                <button
                  type="button"
                  role="tab"
                  aria-selected={selected}
                  data-testid={`sidebar-terminal-page-${page.id}`}
                  onClick={() => selectTerminalPage(tab.projectId, tab.id, page.id)}
                  className="inline-flex items-center gap-1.5 whitespace-nowrap px-2 py-1"
                >
                  <TerminalIcon className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
                  <span>{page.title}</span>
                </button>
                <button
                  type="button"
                  onClick={() => handleClosePage(page.id)}
                  title={`Close ${page.title}`}
                  aria-label={`Close ${page.title}`}
                  className="mr-1 inline-flex h-4 w-4 items-center justify-center rounded text-muted-foreground hover:bg-background/60 hover:text-foreground"
                >
                  <X className="h-3 w-3" aria-hidden="true" />
                </button>
              </div>
            )
          })}
          <button
            type="button"
            data-testid="sidebar-terminal-new"
            onClick={() => addTerminalPage(tab.projectId, tab.id)}
            title="New terminal tab"
            aria-label="New terminal tab"
            className="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            <Plus className="h-3.5 w-3.5" aria-hidden="true" />
          </button>
        </div>
      ) : (
        <span className="inline-flex min-w-0 items-center gap-1.5 text-sm font-semibold text-foreground">
          {isTerminal ? (
            <TerminalIcon className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
          ) : (
            <Globe className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
          )}
          <span className="truncate">{tab.title}</span>
        </span>
      )}
      {isTerminal && showShell && !isSplit && (
        <span ref={setStatusEl} className="inline-flex shrink-0 items-center" />
      )}
      <div className="ml-auto flex shrink-0 items-center gap-1">
        {isTerminal && showShell ? (
          <>
            <button
              type="button"
              data-testid="sidebar-terminal-split-right"
              onClick={() => splitTerminalTab(tab.projectId, tab.id, 'horizontal')}
              title="Add terminal column side by side"
              className={headerBtn}
            >
              <Columns2 className="h-3.5 w-3.5" aria-hidden="true" />
              <span className="hidden sm:inline">Split right</span>
            </button>
            {!isSplit && (
              <button
                type="button"
                data-testid="sidebar-terminal-split-down"
                onClick={() => splitTerminalTab(tab.projectId, tab.id, 'vertical')}
                title="Stack terminal below"
                className={headerBtn}
              >
                <Rows2 className="h-3.5 w-3.5" aria-hidden="true" />
                <span className="hidden sm:inline">Split down</span>
              </button>
            )}
            {pages.length <= 1 && (
              <button
                type="button"
                data-testid="sidebar-terminal-new"
                onClick={() => addTerminalPage(tab.projectId, tab.id)}
                title="New terminal tab"
                className={headerBtn}
              >
                <Plus className="h-3.5 w-3.5" aria-hidden="true" />
                <span className="hidden md:inline">New</span>
              </button>
            )}
            {!isSplit ? (
              <span ref={setActionsEl} className="inline-flex shrink-0 items-center" />
            ) : onMoveToRightPane ? (
              <div ref={overflowRef} className="relative">
                <button
                  type="button"
                  data-testid="sidebar-tool-tab-overflow"
                  onClick={() => setOverflowOpen(open => !open)}
                  title="More actions"
                  aria-label="More actions"
                  aria-haspopup="menu"
                  aria-expanded={overflowOpen}
                  className="inline-flex h-7 w-7 items-center justify-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                >
                  <MoreHorizontal className="h-4 w-4" aria-hidden="true" />
                </button>
                {overflowOpen && (
                  <div role="menu" className="absolute right-0 top-[calc(100%+4px)] z-50 w-48 rounded-lg border border-border bg-popover p-1 shadow-xl">
                    <button
                      type="button"
                      role="menuitem"
                      data-testid="sidebar-tool-tab-move-right"
                      onClick={() => { setOverflowOpen(false); onMoveToRightPane() }}
                      className="flex w-full items-center gap-2 rounded px-2 py-1.5 text-left text-xs text-foreground hover:bg-muted"
                    >
                      <PanelRight className="h-3.5 w-3.5 text-muted-foreground" aria-hidden="true" />
                      <span>Move to right pane</span>
                    </button>
                  </div>
                )}
              </div>
            ) : null}
          </>
        ) : onMoveToRightPane ? (
          <button
            type="button"
            data-testid="sidebar-tool-tab-move-right"
            onClick={onMoveToRightPane}
            title="Move back to right pane"
            aria-label="Move back to right pane"
            className="inline-flex h-7 w-7 items-center justify-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            <PanelRight className="h-4 w-4" aria-hidden="true" />
          </button>
        ) : null}
        <button
          type="button"
          data-testid="sidebar-tool-tab-close"
          onClick={onClose}
          title="Return to chat (keeps tab in left menu)"
          aria-label="Return to chat"
          className="inline-flex h-7 w-7 items-center justify-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          <X className="h-4 w-4" aria-hidden="true" />
        </button>
      </div>
    </div>
  )
}

function extractLoopbackPortAndPath(rawUrl: string): { port: number; path: string } | null {
  try {
    const parsed = new URL(rawUrl)
    if (!isLoopbackHost(parsed.hostname)) return null
    const port = Number(parsed.port)
    if (!Number.isInteger(port) || port < 1 || port > 65535) return null
    return { port, path: `${parsed.pathname || '/'}${parsed.search}${parsed.hash}` }
  } catch {
    return null
  }
}

function SidebarPreviewCanvas({
  tab,
  workspacePath,
  chatTabId,
  onOpenBrowserSettings,
}: {
  tab: SidebarPreviewTab
  workspacePath: string
  chatTabId?: string
  onOpenBrowserSettings?: () => void
}) {
  const updatePreviewTab = useSidebarToolTabsStore(state => state.updatePreviewTab)
  const isLocal = isLocalPreviewWorkspace(workspacePath)
  const remoteConnId = tab.projectId ? remoteProjectConnection(tab.projectId) : undefined
  const sshMachine = useConnectedWorkStore(state =>
    remoteConnId ? state.connections?.find(entry => entry.id === remoteConnId && entry.kind === 'ssh') : undefined,
  )
  const sshOnline = useConnectedWorkStore(state =>
    !sshMachine ? false : (state.inventory[sshMachine.id]?.status === 'connected' || sshMachine.ssh_state === 'online'),
  )
  const viewport: SidebarPreviewViewport = tab.viewport ?? 'fit'
  const [urlDraft, setUrlDraft] = useState(tab.url)
  const [urlError, setUrlError] = useState('')
  const [reloadNonce, setReloadNonce] = useState(0)
  const [localLiveOverride, setLocalLiveOverride] = useState(false)
  const [sshPorts, setSSHPorts] = useState<SSHPreviewPort[]>([])
  const [sshPortsLoading, setSSHPortsLoading] = useState(false)
  const [sshForwardingPort, setSSHForwardingPort] = useState<number | null>(null)
  const [sshActiveRemotePort, setSSHActiveRemotePort] = useState<number | null>(null)
  const [sshForwardedUrl, setSSHForwardedUrl] = useState('')
  const [browserSettings, setBrowserSettings] = useState<WorkspaceBrowserSettings>({
    loading: false,
    mode: '',
    port: 9222,
    error: '',
  })
  const [enablingBrowser, setEnablingBrowser] = useState(false)

  useEffect(() => {
    setUrlDraft(tab.url)
    setUrlError('')
  }, [tab.id, tab.url])

  const openSSHPort = useCallback(async (port: number, subPath = '/') => {
    if (!sshMachine) return
    setSSHForwardingPort(port)
    setUrlError('')
    try {
      const fwd = await forwardSSHPreviewPort(sshMachine.id, port)
      const normalizedPath = subPath.startsWith('/') ? subPath : `/${subPath}`
      const localUrl = `${fwd.url.replace(/\/$/, '')}${normalizedPath}`
      const displayUrl = `http://localhost:${port}${normalizedPath}`
      setSSHActiveRemotePort(port)
      setSSHForwardedUrl(localUrl)
      setUrlDraft(displayUrl)
      updatePreviewTab(tab.projectId, tab.id, {
        mode: 'localhost',
        url: displayUrl,
        title: `${sshMachine.name}:${port}`,
      })
      setReloadNonce(n => n + 1)
    } catch (cause) {
      setUrlError(cause instanceof Error ? cause.message : `Could not forward port ${port} from ${sshMachine.name}.`)
    } finally {
      setSSHForwardingPort(null)
    }
  }, [sshMachine, tab.id, tab.projectId, updatePreviewTab])

  const scanSSHPorts = useCallback(async (autoSelect = false) => {
    if (!sshMachine || !sshOnline) return
    setSSHPortsLoading(true)
    try {
      const res = await listSSHPreviewPorts(sshMachine.id)
      const detected = res.ports || []
      setSSHPorts(detected)
      if (autoSelect && tab.mode === 'localhost') {
        const fromUrl = extractLoopbackPortAndPath(tab.url)
        if (fromUrl && detected.some(p => p.port === fromUrl.port)) {
          void openSSHPort(fromUrl.port, fromUrl.path)
        } else if (detected.length > 0) {
          void openSSHPort(detected[0].port, '/')
        } else if (fromUrl && fromUrl.port !== 5173) {
          void openSSHPort(fromUrl.port, fromUrl.path)
        }
      }
    } catch {
      setSSHPorts([])
    } finally {
      setSSHPortsLoading(false)
    }
  }, [sshMachine, sshOnline, tab.mode, tab.url, openSSHPort])

  useEffect(() => {
    if (!sshMachine || !sshOnline) {
      setSSHPorts([])
      return
    }
    void scanSSHPorts(!sshForwardedUrl)
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [sshMachine?.id, sshOnline])

  // Localhost uses fast local iframe on Mac/local workspaces and forwarded SSH previews;
  // external URLs and non-SSH remote workspaces stream via Live Browser.
  const sshLocalPreview = Boolean(sshMachine) && tab.mode === 'localhost'
  const useLiveBrowser = tab.mode === 'browser' || (!isLocal && !sshLocalPreview) || localLiveOverride

  const loadBrowserSettings = useCallback(async () => {
    if (!workspacePath) return
    setBrowserSettings(prev => ({ ...prev, loading: true, error: '' }))
    try {
      const { data } = await api.get<{ mode?: string; port?: number }>('/api/browser/workspace', {
        params: { workspace_path: workspacePath, profile_id: 'work' },
      })
      setBrowserSettings({
        loading: false,
        mode: data?.mode || 'none',
        port: data?.port || 9222,
        error: '',
      })
    } catch (err) {
      setBrowserSettings({
        loading: false,
        mode: '',
        port: 9222,
        error: err instanceof Error ? err.message : 'Unable to check project browser settings.',
      })
    }
  }, [workspacePath])

  useEffect(() => {
    if (!useLiveBrowser) return
    void loadBrowserSettings()
  }, [useLiveBrowser, loadBrowserSettings])

  const browserReady = browserSettings.mode !== '' && browserSettings.mode !== 'none'

  const enableLiveBrowser = async () => {
    setEnablingBrowser(true)
    const targetMode = isLocal ? 'cdp' : 'headless'
    try {
      await api.post(
        '/api/browser/workspace',
        { action: 'save', mode: targetMode, port: browserSettings.port || 9222 },
        { params: { workspace_path: workspacePath, profile_id: 'work' } },
      )
      await loadBrowserSettings()
    } catch (err) {
      setBrowserSettings(prev => ({
        ...prev,
        error: err instanceof Error ? err.message : 'Could not enable Live Browser.',
      }))
    } finally {
      setEnablingBrowser(false)
    }
  }

  const handleNavigate = (event: FormEvent) => {
    event.preventDefault()
    const parsed = parseSidebarPreviewInput(urlDraft)
    if ('error' in parsed) {
      setUrlError(parsed.error)
      return
    }
    setUrlError('')
    if (sshMachine && parsed.mode === 'localhost') {
      const target = extractLoopbackPortAndPath(parsed.url)
      if (target) {
        void openSSHPort(target.port, target.path)
        return
      }
    }
    const prevDefault = defaultPreviewTitle(tab.url, tab.mode)
    const nextPatch: Partial<Pick<SidebarPreviewTab, 'url' | 'mode' | 'title'>> = {
      url: parsed.url,
      mode: parsed.mode,
    }
    if (tab.title === prevDefault) {
      nextPatch.title = defaultPreviewTitle(parsed.url, parsed.mode)
    }
    updatePreviewTab(tab.projectId, tab.id, nextPatch)
    setReloadNonce(n => n + 1)
  }

  const switchMode = (nextMode: SidebarPreviewMode) => {
    setUrlError('')
    if (nextMode === 'localhost') {
      setLocalLiveOverride(false)
      if (tab.mode !== 'localhost') {
        const nextUrl = /^https?:\/\/(?:localhost|127\.0\.0\.1|\[::1\])/i.test(tab.url) ? tab.url : 'http://localhost:5173/'
        updatePreviewTab(tab.projectId, tab.id, { mode: 'localhost', url: nextUrl })
      }
      return
    }
    if (tab.mode !== 'browser') {
      updatePreviewTab(tab.projectId, tab.id, { mode: 'browser' })
    }
  }

  const openExternal = () => {
    const targetUrl = sshLocalPreview && sshForwardedUrl ? sshForwardedUrl : tab.url
    if (!targetUrl) return
    window.open(targetUrl, '_blank', 'noopener,noreferrer')
  }

  return (
    <div className="flex h-full min-h-0 flex-col bg-background" data-testid="sidebar-preview-canvas">
      <form
        onSubmit={handleNavigate}
        className="flex flex-wrap items-center gap-1.5 border-b border-border bg-muted/30 px-3 py-1.5"
      >
        <div role="group" aria-label="Preview mode" className="inline-flex h-7 shrink-0 overflow-hidden rounded-md border border-border bg-background p-0.5">
          <button
            type="button"
            aria-pressed={tab.mode === 'localhost'}
            onClick={() => switchMode('localhost')}
            className={`rounded px-2 text-[11px] font-medium ${tab.mode === 'localhost' ? 'bg-muted text-foreground' : 'text-muted-foreground hover:text-foreground'}`}
          >
            Localhost
          </button>
          <button
            type="button"
            aria-pressed={tab.mode === 'browser'}
            onClick={() => switchMode('browser')}
            className={`rounded px-2 text-[11px] font-medium ${tab.mode === 'browser' ? 'bg-muted text-foreground' : 'text-muted-foreground hover:text-foreground'}`}
          >
            Live Browser
          </button>
        </div>

        <input
          type="text"
          value={urlDraft}
          onChange={e => { setUrlDraft(e.target.value); if (urlError) setUrlError('') }}
          aria-label="Preview URL"
          placeholder="5173, localhost:3000, or https://example.com"
          className="h-7 min-w-[160px] flex-1 rounded-md border border-border bg-background px-2.5 font-mono text-xs text-foreground outline-none focus-visible:ring-2 focus-visible:ring-ring"
        />

        <button
          type="submit"
          className="inline-flex h-7 shrink-0 items-center rounded-md border border-border bg-background px-2.5 text-xs font-medium text-foreground hover:bg-muted"
        >
          Go
        </button>

        <button
          type="button"
          onClick={() => setReloadNonce(n => n + 1)}
          title="Reload preview"
          aria-label="Reload preview"
          className="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground"
        >
          <RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />
        </button>

        <div role="group" aria-label="Preview viewport" className="inline-flex h-7 shrink-0 overflow-hidden rounded-md border border-border bg-background">
          <button
            type="button"
            aria-label="Fit"
            aria-pressed={viewport === 'fit'}
            title="Fit width"
            onClick={() => updatePreviewTab(tab.projectId, tab.id, { viewport: 'fit' })}
            className={`inline-flex h-full w-7 items-center justify-center ${viewport === 'fit' ? 'bg-muted text-foreground' : 'text-muted-foreground hover:text-foreground'}`}
          >
            <Maximize2 className="h-3.5 w-3.5" aria-hidden="true" />
          </button>
          <button
            type="button"
            aria-label="Desktop"
            aria-pressed={viewport === 'desktop'}
            title="Desktop width (1280px)"
            onClick={() => updatePreviewTab(tab.projectId, tab.id, { viewport: 'desktop' })}
            className={`inline-flex h-full w-7 items-center justify-center border-l border-border ${viewport === 'desktop' ? 'bg-muted text-foreground' : 'text-muted-foreground hover:text-foreground'}`}
          >
            <Monitor className="h-3.5 w-3.5" aria-hidden="true" />
          </button>
          <button
            type="button"
            aria-label="Mobile"
            aria-pressed={viewport === 'mobile'}
            title="Mobile width (390px)"
            onClick={() => updatePreviewTab(tab.projectId, tab.id, { viewport: 'mobile' })}
            className={`inline-flex h-full w-7 items-center justify-center border-l border-border ${viewport === 'mobile' ? 'bg-muted text-foreground' : 'text-muted-foreground hover:text-foreground'}`}
          >
            <Smartphone className="h-3.5 w-3.5" aria-hidden="true" />
          </button>
        </div>

        {isLocal && tab.mode === 'localhost' && (
          <button
            type="button"
            onClick={() => setLocalLiveOverride(v => !v)}
            title={localLiveOverride ? 'Switch back to fast local iframe' : 'Stream through Live Browser (CDP) for iframe-blocked pages'}
            className={`inline-flex h-7 shrink-0 items-center gap-1 rounded-md border px-2 text-[11px] font-medium ${localLiveOverride ? 'border-primary/40 bg-primary/10 text-primary' : 'border-border bg-background text-muted-foreground hover:text-foreground'}`}
          >
            <Globe className="h-3 w-3" aria-hidden="true" />
            {localLiveOverride ? 'Live' : 'Embed'}
          </button>
        )}

        <button
          type="button"
          onClick={openExternal}
          title="Open in default browser"
          aria-label="Open in default browser"
          className="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground"
        >
          <ExternalLink className="h-3.5 w-3.5" aria-hidden="true" />
        </button>
      </form>

      {sshMachine && tab.mode === 'localhost' && (
        <SSHPreviewPortsBar
          machineName={sshMachine.name}
          online={sshOnline}
          ports={sshPorts}
          activeRemotePort={sshActiveRemotePort}
          loading={sshPortsLoading}
          forwardingPort={sshForwardingPort}
          onSelectPort={port => void openSSHPort(port, '/')}
          onRefresh={() => void scanSSHPorts(false)}
        />
      )}

      {urlError && (
        <p role="alert" className="border-b border-destructive/20 bg-destructive/5 px-3 py-1.5 text-xs text-destructive">
          {urlError}
        </p>
      )}

      <div className="flex min-h-0 flex-1 flex-col overflow-hidden bg-muted/20">
        {useLiveBrowser ? (
          browserSettings.loading ? (
            <div className="flex flex-1 items-center justify-center gap-2 p-6 text-xs text-muted-foreground">
              <Loader2 className="h-4 w-4 animate-spin text-primary" aria-hidden="true" />
              <span>Checking project browser settings…</span>
            </div>
          ) : browserReady ? (
            <Suspense
              fallback={
                <div className="flex flex-1 items-center justify-center gap-2 p-6 text-xs text-muted-foreground">
                  <Loader2 className="h-4 w-4 animate-spin text-primary" aria-hidden="true" />
                  <span>Loading Live Browser…</span>
                </div>
              }
            >
              <LazyWorkflowLiveBrowser
                workspacePath={workspacePath}
                scopeNoun="project"
                profileId="work"
                chatContextTabId={chatTabId}
                minimal
                embedded
                embeddedLabel={browserSettings.mode === 'cdp' ? 'AgentWorks’ own Chrome' : 'Browser on the server'}
                targetUrl={tab.url}
                navigationNonce={reloadNonce}
                viewportSize={liveViewportSize(viewport)}
                autoStart
              />
            </Suspense>
          ) : (
            <div className="flex flex-1 flex-col items-center justify-center gap-3 p-6 text-center" data-testid="sidebar-preview-browser-setup">
              <p className="text-sm font-medium text-foreground">
                {isLocal ? 'AgentWorks’ own Chrome isn’t enabled for this project' : 'Browser on the server isn’t enabled for this project'}
              </p>
              <p className="max-w-sm text-xs text-muted-foreground">
                Live Browser streams interactive web pages and iframe-blocked apps directly inside this tab. Turn it on once to browse {tab.url}.
              </p>
              {browserSettings.error && (
                <p role="alert" className="max-w-sm text-xs text-destructive">{browserSettings.error}</p>
              )}
              <div className="flex flex-wrap items-center justify-center gap-2">
                <button
                  type="button"
                  disabled={enablingBrowser}
                  onClick={() => void enableLiveBrowser()}
                  className="inline-flex items-center gap-1.5 rounded-md bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground hover:bg-primary/90 disabled:opacity-50"
                >
                  {enablingBrowser ? 'Enabling…' : isLocal ? 'Enable Live Browser' : 'Enable Browser on server'}
                </button>
                {onOpenBrowserSettings && (
                  <button
                    type="button"
                    onClick={onOpenBrowserSettings}
                    className="inline-flex items-center gap-1.5 rounded-md border border-border bg-background px-3 py-1.5 text-xs font-medium text-foreground hover:bg-muted"
                  >
                    Browser settings
                  </button>
                )}
              </div>
            </div>
          )
        ) : sshLocalPreview && !sshOnline ? (
          <div className="flex flex-1 flex-col items-center justify-center gap-3 p-6 text-center" data-testid="ssh-preview-offline">
            <Server className="h-6 w-6 text-amber-600 dark:text-amber-400" aria-hidden="true" />
            <p className="text-sm font-medium text-foreground">{sshMachine?.name} is offline</p>
            <p className="max-w-sm text-xs text-muted-foreground">
              Reconnect the SSH tunnel to preview ports running on {sshMachine?.name}. Processes there keep running in the background.
            </p>
          </div>
        ) : sshLocalPreview && sshForwardingPort !== null && !sshForwardedUrl ? (
          <div className="flex flex-1 items-center justify-center gap-2 p-6 text-xs text-muted-foreground">
            <Loader2 className="h-4 w-4 animate-spin text-primary" aria-hidden="true" />
            <span>Connecting preview to {sshMachine?.name}:{sshForwardingPort}…</span>
          </div>
        ) : sshLocalPreview && !sshForwardedUrl ? (
          <div className="flex flex-1 flex-col items-center justify-center gap-3 p-6 text-center" data-testid="ssh-preview-empty">
            <Server className="h-6 w-6 text-muted-foreground" aria-hidden="true" />
            <p className="text-sm font-medium text-foreground">No dev servers listening on {sshMachine?.name} yet</p>
            <p className="max-w-sm text-xs text-muted-foreground">
              Start a dev server in Terminal or ask your agent (for example <code>npm run dev</code>). Listening ports appear above automatically, or enter a port number in the bar.
            </p>
            <button
              type="button"
              disabled={sshPortsLoading}
              onClick={() => void scanSSHPorts(true)}
              className="inline-flex items-center gap-1.5 rounded-md border border-border bg-background px-3 py-1.5 text-xs font-medium text-foreground hover:bg-muted disabled:opacity-50"
            >
              <RefreshCw className={`h-3.5 w-3.5 ${sshPortsLoading ? 'animate-spin' : ''}`} aria-hidden="true" />
              Scan ports
            </button>
          </div>
        ) : isSameAppOrigin(sshLocalPreview ? sshForwardedUrl : tab.url) ? (
          <div className="flex flex-1 flex-col items-center justify-center gap-3 p-6 text-center" data-testid="sidebar-preview-self-origin">
            <p className="text-sm font-medium text-foreground">This URL is the AgentWorks app itself</p>
            <p className="max-w-sm text-xs text-muted-foreground">
              Embedding AgentWorks inside its own preview tab creates a recursive copy that slows down the app. Enter your app’s dev server port instead, or open this URL in a separate browser window.
            </p>
            <button
              type="button"
              onClick={openExternal}
              className="inline-flex items-center gap-1.5 rounded-md border border-border bg-background px-3 py-1.5 text-xs font-medium text-foreground hover:bg-muted"
            >
              <ExternalLink className="h-3.5 w-3.5" aria-hidden="true" />
              Open in browser
            </button>
          </div>
        ) : (
          <div className="flex min-h-0 flex-1 items-stretch justify-center overflow-auto p-2">
            <iframe
              key={`${tab.id}:${sshLocalPreview ? sshForwardedUrl : tab.url}:${reloadNonce}`}
              src={sshLocalPreview ? sshForwardedUrl : tab.url}
              title={tab.title}
              className="h-full rounded-md border border-border bg-background shadow-sm"
              style={{
                width: viewport === 'mobile' ? '390px' : viewport === 'desktop' ? '1280px' : '100%',
                maxWidth: '100%',
              }}
            />
          </div>
        )}
      </div>
    </div>
  )
}

/** Main-canvas host for a pinned left-menu Terminal or Browser Preview tab (#6512). */
function isInteractiveTarget(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false
  if (target.isContentEditable) return true
  const tag = target.tagName
  return tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT'
}

function SidebarPinnedPageCanvas({
  tab,
  workspacePath,
  chatTabId,
  isShared,
  developerToolsActive,
  onBack,
  onUnpin,
}: {
  tab: SidebarPagePin
  workspacePath: string
  chatTabId?: string
  isShared: boolean
  developerToolsActive: boolean
  onBack: () => void
  onUnpin: () => void
}) {
  const registration = useSidebarPageRegistration(tab.page)
  const isLocal = isLocalPreviewWorkspace(workspacePath)

  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (event.key !== 'Escape' || event.defaultPrevented) return
      if (isInteractiveTarget(event.target)) return
      if (document.querySelector('[role="dialog"], [role="menu"]')) return
      event.preventDefault()
      onBack()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [onBack])

  const unavailableReason = sidebarPageUnavailableReason(registration, {
    projectId: tab.projectId,
    workspacePath,
    isLocal,
    isShared,
    developerToolsActive,
    ref: tab.ref,
  })

  if (!registration || unavailableReason) {
    const message = unavailableReason || 'This pinned page is not available in this view right now.'
    return (
      <div className="flex h-full min-h-0 flex-1 items-center justify-center p-6" data-testid="sidebar-page-unavailable">
        <div className="w-full max-w-md rounded-xl border border-border bg-card p-5 text-left shadow-sm">
          <h3 className="text-sm font-semibold text-foreground">{tab.title}</h3>
          <p className="mt-1.5 text-xs leading-relaxed text-muted-foreground">{message}</p>
          <div className="mt-3 flex flex-wrap items-center gap-2">
            <button
              type="button"
              onClick={onBack}
              className="rounded-md border border-border bg-background px-3 py-1.5 text-xs font-medium text-foreground hover:bg-muted"
            >
              Back to chat
            </button>
            <button
              type="button"
              data-testid="sidebar-page-unavailable-unpin"
              onClick={onUnpin}
              className="inline-flex items-center gap-1.5 rounded-md bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground hover:bg-primary/90"
            >
              <PinOff className="h-3.5 w-3.5" aria-hidden="true" />
              <span>Unpin</span>
            </button>
          </div>
        </div>
      </div>
    )
  }

  const ctx: SidebarPageContext = {
    tab,
    projectId: tab.projectId,
    workspacePath,
    tabId: chatTabId,
    isLocal,
    isShared,
    developerToolsActive,
    onBack,
    onUnpin,
  }

  return (
    <div
      className="flex h-full min-h-0 min-w-0 flex-1 flex-col overflow-auto bg-background"
      data-testid={`sidebar-page-canvas-${tab.page}`}
    >
      {registration.render(ctx)}
    </div>
  )
}

export function SidebarToolTabCanvas({
  tab,
  workspacePath,
  chatTabId,
  showShell,
  isShared = false,
  developerToolsActive = true,
  onEnableDeveloperTools,
  onOpenBrowserSettings,
  onMoveToRightPane,
  onBack,
  onUnpin,
}: {
  tab: SidebarToolTab
  workspacePath: string
  chatTabId?: string
  showShell: boolean
  isShared?: boolean
  developerToolsActive?: boolean
  onEnableDeveloperTools?: () => Promise<unknown>
  onOpenBrowserSettings?: () => void
  onMoveToRightPane?: () => void
  onBack?: () => void
  onUnpin?: () => void
}) {
  const [enablingDev, setEnablingDev] = useState(false)
  const addTerminalPage = useSidebarToolTabsStore(state => state.addTerminalPage)
  const splitTerminalTab = useSidebarToolTabsStore(state => state.splitTerminalTab)
  const closeTerminalSplitPane = useSidebarToolTabsStore(state => state.closeTerminalSplitPane)
  const resizeTerminalSplit = useSidebarToolTabsStore(state => state.resizeTerminalSplit)
  const setFocusedTerminalPane = useSidebarToolTabsStore(state => state.setFocusedTerminalPane)
  const focusedShell = useSidebarToolTabsStore(state => state.focusedShellByTab[tab.id])
  const statusPortal = usePinnedTerminalHeaderSlots(state => state.statusEl)
  const actionsPortal = usePinnedTerminalHeaderSlots(state => state.actionsEl)

  if (tab.kind === 'terminal') {
    if (!showShell) {
      return (
        <div className="flex h-full min-h-0 flex-1 items-center justify-center p-6" data-testid="sidebar-terminal-refusal">
          <div className="w-full max-w-md rounded-xl border border-border bg-card p-5 text-left shadow-sm">
            <h3 className="text-sm font-semibold text-foreground">Terminal is off in Standard mode</h3>
            <p className="mt-1.5 text-xs leading-relaxed text-muted-foreground">
              This project uses Standard mode (Files and version history only). Turn on Developer tools to open interactive terminals in the left menu.
            </p>
            {onEnableDeveloperTools && (
              <button
                type="button"
                disabled={enablingDev}
                onClick={async () => {
                  setEnablingDev(true)
                  try { await onEnableDeveloperTools() } finally { setEnablingDev(false) }
                }}
                className="mt-3 rounded-md bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground hover:bg-primary/90 disabled:opacity-50"
              >
                {enablingDev ? 'Turning on…' : 'Turn on Developer tools'}
              </button>
            )}
          </div>
        </div>
      )
    }
    const pages = terminalTabPages(tab)
    const activePage = activeTerminalPage(tab)
    return (
      <Suspense fallback={<div className="grid h-full place-items-center text-sm text-muted-foreground">Loading terminal…</div>}>
        <div className="flex h-full min-h-0 min-w-0 flex-1 flex-col overflow-hidden" data-testid="sidebar-terminal-canvas">
          <LazyPinnedCodeShellTerminal
            key={`${tab.projectId}:${tab.id}`}
            projectId={tab.projectId}
            chatContextTabId={chatTabId}
            tab={tab.shellTab}
            pages={pages}
            activePageId={activePage.id}
            layout={terminalTabLayout(tab)}
            focusedShell={focusedShell}
            title={tab.title}
            active
            statusPortal={statusPortal}
            actionsPortal={actionsPortal}
            onFocusPane={shell => setFocusedTerminalPane(tab.id, shell)}
            onNewTerminal={() => addTerminalPage(tab.projectId, tab.id)}
            onSplitPane={(direction, targetShell) => splitTerminalTab(tab.projectId, tab.id, direction, targetShell)}
            onClosePane={shell => closeTerminalSplitPane(tab.projectId, tab.id, shell)}
            onResizeSplit={(splitId, sizes) => resizeTerminalSplit(tab.projectId, tab.id, splitId, sizes)}
            onMoveToRightPane={onMoveToRightPane}
          />
        </div>
      </Suspense>
    )
  }

  if (tab.kind === 'page') {
    return (
      <SidebarPinnedPageCanvas
        tab={tab}
        workspacePath={workspacePath}
        chatTabId={chatTabId}
        isShared={isShared}
        developerToolsActive={developerToolsActive}
        onBack={onBack ?? (() => useSidebarToolTabsStore.getState().closeActive())}
        onUnpin={onUnpin ?? (() => useSidebarToolTabsStore.getState().removeTab(tab.projectId, tab.id))}
      />
    )
  }

  return (
    <SidebarPreviewCanvas
      tab={tab}
      workspacePath={workspacePath}
      chatTabId={chatTabId}
      onOpenBrowserSettings={onOpenBrowserSettings}
    />
  )
}

/** Compact dialog for adding a Browser Preview tab (localhost port or any http(s) URL) to the left menu (#6512). */
export function AddPreviewTabDialog({
  projectId,
  defaultGroup,
  onClose,
}: {
  projectId: string
  defaultGroup?: string | null
  onClose: () => void
}) {
  const addPreviewTab = useSidebarToolTabsStore(state => state.addPreviewTab)
  const [urlInput, setUrlInput] = useState('http://localhost:5173')
  const [titleInput, setTitleInput] = useState('')
  const [error, setError] = useState('')

  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (event.key === 'Escape') { event.preventDefault(); onClose() }
    }
    document.addEventListener('keydown', onKey)
    return () => document.removeEventListener('keydown', onKey)
  }, [onClose])

  const submit = (event: FormEvent) => {
    event.preventDefault()
    const parsed = parseSidebarPreviewInput(urlInput)
    if ('error' in parsed) {
      setError(parsed.error)
      return
    }
    addPreviewTab(projectId, {
      url: parsed.url,
      mode: parsed.mode,
      title: titleInput.trim() || defaultPreviewTitle(parsed.url, parsed.mode),
      group: defaultGroup ?? null,
    })
    onClose()
  }

  return createPortal(
    <div
      className="fixed inset-0 z-[110] flex items-center justify-center bg-background/70 p-4 backdrop-blur-[1px]"
      onMouseDown={event => { if (event.target === event.currentTarget) onClose() }}
    >
      <form
        role="dialog"
        aria-modal="true"
        aria-label="Add browser preview tab"
        onSubmit={submit}
        className="w-full max-w-sm rounded-xl border border-border bg-popover p-4 text-xs text-popover-foreground shadow-xl"
      >
        <div className="flex items-start justify-between gap-2">
          <div>
            <h3 className="text-sm font-semibold text-foreground">Add browser preview tab</h3>
            <p className="mt-0.5 text-xs text-muted-foreground">
              Pin a localhost dev server or live Browser URL in the left menu.
            </p>
          </div>
          <button
            type="button"
            aria-label="Close"
            onClick={onClose}
            className="grid h-6 w-6 shrink-0 place-items-center rounded text-muted-foreground hover:bg-muted hover:text-foreground"
          >
            <X className="h-3.5 w-3.5" aria-hidden="true" />
          </button>
        </div>

        <div className="mt-3 space-y-2.5">
          <div>
            <label htmlFor="aw-preview-url" className="mb-1 block text-[11px] font-medium text-muted-foreground">
              URL or localhost port
            </label>
            <input
              id="aw-preview-url"
              autoFocus
              type="text"
              value={urlInput}
              onChange={e => { setUrlInput(e.target.value); if (error) setError('') }}
              placeholder="5173 or https://example.com"
              className="w-full rounded-md border border-border bg-background px-2.5 py-1.5 font-mono text-xs text-foreground outline-none focus-visible:ring-2 focus-visible:ring-ring"
            />
            <div className="mt-1.5 flex flex-wrap gap-1">
              {['5173', '3000', '8080'].map(port => (
                <button
                  key={port}
                  type="button"
                  onClick={() => { setUrlInput(`http://localhost:${port}`); setError('') }}
                  className="rounded border border-border bg-muted/40 px-1.5 py-0.5 font-mono text-[10.5px] text-muted-foreground hover:bg-muted hover:text-foreground"
                >
                  :{port}
                </button>
              ))}
            </div>
          </div>

          <div>
            <label htmlFor="aw-preview-title" className="mb-1 block text-[11px] font-medium text-muted-foreground">
              Tab name (optional)
            </label>
            <input
              id="aw-preview-title"
              type="text"
              value={titleInput}
              onChange={e => setTitleInput(e.target.value)}
              placeholder="Auto-named from port or host"
              className="w-full rounded-md border border-border bg-background px-2.5 py-1.5 text-xs text-foreground outline-none focus-visible:ring-2 focus-visible:ring-ring"
            />
          </div>

          {error && <p role="alert" className="text-[11px] text-destructive">{error}</p>}
        </div>

        <div className="mt-4 flex items-center justify-end gap-2">
          <button
            type="button"
            onClick={onClose}
            className="rounded-md border border-border px-3 py-1.5 text-xs font-medium text-foreground hover:bg-muted"
          >
            Cancel
          </button>
          <button
            type="submit"
            className="rounded-md bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground hover:bg-primary/90"
          >
            Add to left menu
          </button>
        </div>
      </form>
    </div>,
    document.body,
  )
}
