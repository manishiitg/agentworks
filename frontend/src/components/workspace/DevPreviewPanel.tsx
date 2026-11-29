import { Suspense, lazy, useCallback, useEffect, useMemo, useState, type FormEvent } from 'react'
import { ChevronDown, ChevronRight, ExternalLink, Globe, Loader2, Maximize2, Monitor, Play, RefreshCw, Send, Settings, Smartphone, Square } from 'lucide-react'
import api from '../../services/api'
import { gitActionError, workspaceGitApi, type ProjectWorktreeJob } from '../../services/workspaceGit'
import { useChatStore } from '../../stores/useChatStore'
import { sendWorkspacePaneMessageToChat } from '../../utils/workspacePaneChat'
import { WorktreeLogDrawer, jobStatusDotClass, latestJobsByName, stripAnsi } from './WorktreeLogDrawer'
import { isLocalPreviewWorkspace } from './previewEnvironment'

const LazyWorkflowLiveBrowser = lazy(() => import('../workflow/WorkflowLiveBrowser'))

type ViewportMode = 'fit' | 'desktop' | 'mobile'
type PreviewMode = 'embed' | 'live'

type WorkspaceBrowserSettings = {
  loading: boolean
  mode: string
  port: number
  error: string
}

function normalizePath(input: string): string {
  const trimmed = input.trim()
  if (!trimmed) return '/'
  return trimmed.startsWith('/') ? trimmed : `/${trimmed}`
}

function serverLabel(job: ProjectWorktreeJob): string {
  const where = job.worktree_name || job.repo || 'main'
  const port = job.port ? ` · :${job.port}` : ''
  return `${where}${job.is_main ? ' (main)' : ''} · ${job.name}${port}`
}

function liveViewportSize(viewport: ViewportMode): { width: number; height: number } | null {
  if (viewport === 'mobile') return { width: 390, height: 844 }
  if (viewport === 'desktop') return { width: 1280, height: 720 }
  return null
}

export function DevPreviewPanel({
  workspacePath,
  tabId,
  jobs,
  initialRepo,
  initialJobId,
  isLocalWorkspace,
  onRefreshJobs,
  onStoppedAll,
  onOpenBrowser,
}: {
  workspacePath: string
  tabId?: string
  jobs: ProjectWorktreeJob[]
  initialRepo?: string
  initialJobId?: string
  isLocalWorkspace?: boolean
  onRefreshJobs: () => Promise<void> | void
  onStoppedAll?: () => void
  onOpenBrowser?: () => void
}) {
  const isLocal = isLocalWorkspace ?? isLocalPreviewWorkspace(workspacePath)

  // Show background/previewable server jobs (running, starting, or recently failed/stopped with a port).
  const servers = useMemo(() => {
    const candidates = jobs.filter(job => job.background || Boolean(job.port))
    const byKey = new Map<string, ProjectWorktreeJob>()
    for (const job of candidates) {
      const key = `${job.repo}:${job.name}`
      const prev = byKey.get(key)
      if (!prev) {
        byKey.set(key, job)
        continue
      }
      if (job.state === 'running' && prev.state !== 'running') {
        byKey.set(key, job)
      }
    }
    return [...byKey.values()].sort((a, b) => {
      const aRun = a.state === 'running' ? 0 : 1
      const bRun = b.state === 'running' ? 0 : 1
      if (aRun !== bRun) return aRun - bRun
      return (a.worktree_name || a.repo).localeCompare(b.worktree_name || b.repo)
    })
  }, [jobs])

  const [selectedKey, setSelectedKey] = useState('')
  useEffect(() => {
    if (initialJobId) {
      const match = servers.find(s => s.id === initialJobId)
      if (match) {
        setSelectedKey(`${match.repo}:${match.name}`)
        return
      }
    }
    if (initialRepo !== undefined) {
      const match = servers.find(s => s.repo === initialRepo)
      if (match) {
        setSelectedKey(`${match.repo}:${match.name}`)
      }
    }
  }, [initialRepo, initialJobId, servers])

  const activeServer = servers.find(s => `${s.repo}:${s.name}` === selectedKey) ?? servers[0] ?? null
  const activeKey = activeServer ? `${activeServer.repo}:${activeServer.name}` : ''

  const [mode, setMode] = useState<PreviewMode>(() => (isLocal ? 'embed' : 'live'))
  useEffect(() => {
    if (!isLocal) setMode('live')
  }, [isLocal])
  const effectiveMode: PreviewMode = isLocal ? mode : 'live'

  const [pathsByServer, setPathsByServer] = useState<Record<string, string>>({})
  const currentPath = activeKey ? (pathsByServer[activeKey] ?? '/') : '/'
  const [pathDraft, setPathDraft] = useState(currentPath)
  useEffect(() => { setPathDraft(currentPath) }, [currentPath, activeKey])

  const [viewport, setViewport] = useState<ViewportMode>('fit')
  const [reloadNonce, setReloadNonce] = useState(0)
  const [logsOpen, setLogsOpen] = useState(true)
  const [activeLogJobName, setActiveLogJobName] = useState<string | undefined>(undefined)
  const [busy, setBusy] = useState('')
  const [actionError, setActionError] = useState('')
  const [sendOpen, setSendOpen] = useState(false)
  const [sendNote, setSendNote] = useState('')
  const [sendIncludeLogs, setSendIncludeLogs] = useState(true)
  const [sendingNote, setSendingNote] = useState(false)

  const [browserSettings, setBrowserSettings] = useState<WorkspaceBrowserSettings>({
    loading: false,
    mode: '',
    port: 9222,
    error: '',
  })
  const [enablingBrowser, setEnablingBrowser] = useState(false)

  const loadBrowserSettings = useCallback(async () => {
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
    if (effectiveMode !== 'live') return
    void loadBrowserSettings()
  }, [effectiveMode, loadBrowserSettings])

  useEffect(() => {
    if (activeServer) setActiveLogJobName(activeServer.name)
  }, [activeServer?.repo, activeServer?.name])

  const checkoutJobs = useMemo(
    () => activeServer ? jobs.filter(j => j.repo === activeServer.repo) : [],
    [jobs, activeServer?.repo],
  )
  const dedupedCheckoutJobs = useMemo(() => latestJobsByName(checkoutJobs), [checkoutJobs])

  if (!activeServer) {
    return (
      <section className="flex h-full min-h-0 flex-col items-center justify-center gap-2 bg-background p-6 text-center" data-testid="dev-preview-empty">
        <p className="text-sm font-medium text-foreground">No dev server running</p>
        <p className="max-w-xs text-xs text-muted-foreground">
          Start a background action (such as <code className="rounded bg-muted px-1">dev</code>) from the Changes pane to preview it here alongside chat.
        </p>
      </section>
    )
  }

  const origin = activeServer.url || (activeServer.port ? `http://localhost:${activeServer.port}` : '')
  const fullUrl = origin ? `${origin}${currentPath}` : ''
  const isBooting = activeServer.state === 'running' && activeServer.ready === false
  const isFailed = activeServer.state === 'failed'
  const isStopped = activeServer.state === 'stopped' || activeServer.state === 'done'
  const repoLabel = activeServer.worktree_name || activeServer.repo || 'main'
  const browserReady = browserSettings.mode === 'headless' || browserSettings.mode === 'cdp'

  const submitPath = (event: FormEvent) => {
    event.preventDefault()
    const next = normalizePath(pathDraft)
    setPathsByServer(prev => ({ ...prev, [activeKey]: next }))
    setPathDraft(next)
    setReloadNonce(n => n + 1)
  }

  const openExternal = () => {
    if (!fullUrl || !isLocal) return
    if (window.electronAPI?.openExternal) {
      void window.electronAPI.openExternal(fullUrl)
    } else {
      window.open(fullUrl, '_blank', 'noopener,noreferrer')
    }
  }

  const enableLiveBrowser = async () => {
    const targetMode = isLocal ? 'cdp' : 'headless'
    setEnablingBrowser(true)
    setBrowserSettings(prev => ({ ...prev, error: '' }))
    try {
      await api.post(
        '/api/browser/workspace',
        { action: 'save', mode: targetMode, port: browserSettings.port || 9222 },
        { params: { workspace_path: workspacePath, profile_id: 'work' } },
      )
      setBrowserSettings({
        loading: false,
        mode: targetMode,
        port: browserSettings.port || 9222,
        error: '',
      })
    } catch (err) {
      setBrowserSettings(prev => ({
        ...prev,
        error: err instanceof Error ? err.message : 'Unable to enable project browser.',
      }))
    } finally {
      setEnablingBrowser(false)
    }
  }

  const stopServer = async () => {
    setBusy('stop')
    setActionError('')
    try {
      await workspaceGitApi.worktree(workspacePath, activeServer.repo, 'worktree_stop', { name: activeServer.name })
      await onRefreshJobs()
      const stillRunning = servers.some(s => `${s.repo}:${s.name}` !== activeKey && s.state === 'running')
      if (!stillRunning) onStoppedAll?.()
    } catch (err) {
      setActionError(gitActionError(err))
    } finally {
      setBusy('')
    }
  }

  const restartServer = async () => {
    setBusy('restart')
    setActionError('')
    try {
      if (activeServer.state === 'running') {
        await workspaceGitApi.worktree(workspacePath, activeServer.repo, 'worktree_stop', { name: activeServer.name })
      }
      await workspaceGitApi.worktree(workspacePath, activeServer.repo, 'worktree_run', { name: activeServer.name })
      await onRefreshJobs()
      setReloadNonce(n => n + 1)
    } catch (err) {
      setActionError(gitActionError(err))
    } finally {
      setBusy('')
    }
  }

  const sendPreviewContextToChat = async (kind: 'note' | 'error') => {
    const targetTabId = tabId || useChatStore.getState().activeTabId
    if (!targetTabId) {
      setActionError('Open a chat to send preview feedback.')
      return
    }
    setSendingNote(true)
    setActionError('')
    try {
      let logTail = ''
      if (kind === 'error' || sendIncludeLogs) {
        try {
          const logRes = await workspaceGitApi.worktreeLogs(workspacePath, activeServer.repo, {
            jobId: activeServer.id,
            name: activeServer.name,
            lines: kind === 'error' ? 35 : 15,
          })
          logTail = stripAnsi(logRes.output || '').trim()
        } catch {
          // Send URL + note even if log fetch fails.
        }
      }
      const modeTag = !isLocal ? 'server · Live Browser' : effectiveMode === 'live' ? 'Live Browser' : 'iframe'
      const header = kind === 'error'
        ? `The "${activeServer.name}" server in ${repoLabel}${fullUrl ? ` (${fullUrl})` : ''} exited with code ${activeServer.exit_code ?? 1}. Please fix this error:`
        : `Preview (${repoLabel}${fullUrl ? ` · ${fullUrl}` : ''} · ${modeTag} · ${viewport} viewport):\n${sendNote.trim() || `Inspect ${currentPath} in ${repoLabel}.`}`
      const message = logTail ? `${header}\n\n\`\`\`\n${logTail}\n\`\`\`` : header
      await sendWorkspacePaneMessageToChat({ tabId: targetTabId, message })
      setSendNote('')
      setSendOpen(false)
    } catch (err) {
      setActionError(err instanceof Error ? err.message : 'Could not send to chat.')
    } finally {
      setSendingNote(false)
    }
  }

  const toolbarBtn = 'inline-flex items-center gap-1 rounded-md border border-border bg-background px-2 py-1 text-[11px] hover:bg-muted disabled:opacity-50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'
  const footerModeText = !isLocal
    ? `${repoLabel} · server · Live Browser`
    : effectiveMode === 'live'
      ? `${repoLabel} · local · Live Browser`
      : `${repoLabel} · local iframe`

  return (
    <section className="flex h-full min-h-0 flex-col bg-background" aria-label="Dev server preview" data-testid="dev-preview-panel">
      {/* Top browser toolbar */}
      <div className="flex flex-wrap items-center gap-1.5 border-b border-border bg-card px-2.5 py-1.5 text-xs">
        <label className="inline-flex max-w-[190px] items-center gap-1.5 rounded-md border border-border bg-background px-2 py-1 text-[11px]">
          <span className={`h-2 w-2 shrink-0 rounded-full ${jobStatusDotClass(activeServer)}`} aria-hidden="true" />
          <select
            aria-label="Running dev server"
            value={activeKey}
            onChange={e => setSelectedKey(e.target.value)}
            className="min-w-0 truncate bg-transparent text-[11px] font-medium text-foreground outline-none"
          >
            {servers.map(s => (
              <option key={`${s.repo}:${s.name}`} value={`${s.repo}:${s.name}`}>{serverLabel(s)}</option>
            ))}
          </select>
        </label>

        <button
          type="button"
          aria-label="Reload preview"
          title="Reload preview"
          disabled={activeServer.state !== 'running'}
          onClick={() => setReloadNonce(n => n + 1)}
          className="inline-flex h-6 w-6 items-center justify-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-40"
        >
          <RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />
        </button>

        <form onSubmit={submitPath} className="flex h-7 min-w-[140px] flex-1 items-center rounded-md border border-input bg-background px-2 font-mono text-[11px] focus-within:ring-1 focus-within:ring-ring">
          <span className="shrink-0 select-none text-muted-foreground">{origin.replace(/^https?:\/\//, '')}</span>
          <input
            aria-label="Preview URL path"
            value={pathDraft}
            onChange={e => setPathDraft(e.target.value)}
            className="min-w-0 flex-1 bg-transparent font-mono text-[11px] text-foreground outline-none"
          />
        </form>

        {isLocal ? (
          <div role="group" aria-label="Preview mode" className="inline-flex overflow-hidden rounded-md border border-border text-[11px]">
            <button
              type="button"
              aria-pressed={effectiveMode === 'embed'}
              title="Fast local iframe preview"
              onClick={() => setMode('embed')}
              className={`px-2 py-1 ${effectiveMode === 'embed' ? 'bg-muted font-medium text-foreground' : 'text-muted-foreground hover:text-foreground'}`}
            >
              Embed
            </button>
            <button
              type="button"
              aria-pressed={effectiveMode === 'live'}
              title="Stream through Live Browser (CDP) for iframe-blocked pages, OAuth, or element picking"
              onClick={() => setMode('live')}
              className={`border-l border-border px-2 py-1 ${effectiveMode === 'live' ? 'bg-muted font-medium text-foreground' : 'text-muted-foreground hover:text-foreground'}`}
            >
              Live Browser
            </button>
          </div>
        ) : (
          <span
            data-testid="dev-preview-server-badge"
            title="Remote dev servers stream through Browser on the server"
            className="inline-flex items-center gap-1.5 rounded-full border border-primary/40 bg-primary/10 px-2 py-0.5 text-[11px] font-medium text-primary"
          >
            <Globe className="h-3 w-3" aria-hidden="true" />
            Server · Live Browser
          </span>
        )}

        <div role="group" aria-label="Preview viewport" className="inline-flex overflow-hidden rounded-md border border-border text-[11px]">
          <button type="button" aria-pressed={viewport === 'fit'} title="Fit pane" onClick={() => setViewport('fit')} className={`inline-flex items-center gap-1 px-2 py-1 ${viewport === 'fit' ? 'bg-muted font-medium text-foreground' : 'text-muted-foreground hover:text-foreground'}`}>
            <Maximize2 className="h-3 w-3" aria-hidden="true" />Fit
          </button>
          <button type="button" aria-pressed={viewport === 'desktop'} title="Desktop width" onClick={() => setViewport('desktop')} className={`inline-flex items-center gap-1 border-l border-border px-2 py-1 ${viewport === 'desktop' ? 'bg-muted font-medium text-foreground' : 'text-muted-foreground hover:text-foreground'}`}>
            <Monitor className="h-3 w-3" aria-hidden="true" />Desktop
          </button>
          <button type="button" aria-pressed={viewport === 'mobile'} title="Mobile width (390px)" onClick={() => setViewport('mobile')} className={`inline-flex items-center gap-1 border-l border-border px-2 py-1 ${viewport === 'mobile' ? 'bg-muted font-medium text-foreground' : 'text-muted-foreground hover:text-foreground'}`}>
            <Smartphone className="h-3 w-3" aria-hidden="true" />Mobile
          </button>
        </div>

        {isLocal && (
          <button type="button" className={toolbarBtn} onClick={openExternal} disabled={!fullUrl} title="Open in default browser">
            <ExternalLink className="h-3 w-3" aria-hidden="true" />Browser
          </button>
        )}

        {onOpenBrowser && (!isLocal || effectiveMode === 'live') && (
          <button type="button" className={toolbarBtn} onClick={onOpenBrowser} title="Open full Browser panel (tabs, recordings, settings)">
            <Globe className="h-3 w-3" aria-hidden="true" />Full Browser
          </button>
        )}

        {activeServer.state === 'running' ? (
          <button type="button" className={`${toolbarBtn} text-destructive hover:bg-destructive/10`} disabled={Boolean(busy)} onClick={() => void stopServer()}>
            <Square className="h-3 w-3" aria-hidden="true" />{busy === 'stop' ? 'Stopping…' : 'Stop'}
          </button>
        ) : (
          <button type="button" className={toolbarBtn} disabled={Boolean(busy)} onClick={() => void restartServer()}>
            <Play className="h-3 w-3" aria-hidden="true" />{busy === 'restart' ? 'Starting…' : `Restart ${activeServer.name}`}
          </button>
        )}
      </div>

      {actionError && <p role="alert" className="border-b border-border bg-destructive/10 px-3 py-1.5 text-xs text-destructive">{actionError}</p>}

      {/* Center live preview canvas */}
      <div className="flex min-h-0 flex-1 justify-center overflow-auto bg-muted/30 p-2.5">
        <div
          className={`flex h-full min-h-[240px] flex-col overflow-hidden rounded-lg border bg-card shadow-sm transition-[max-width] ${
            effectiveMode === 'live' && browserReady ? 'border-primary/40' : 'border-border'
          } ${
            viewport === 'mobile' ? 'w-full max-w-[390px]' : viewport === 'desktop' && effectiveMode === 'embed' ? 'w-full min-w-[960px] max-w-[1280px]' : 'w-full'
          }`}
        >
          {isBooting ? (
            <div className="flex flex-1 flex-col items-center justify-center gap-2 p-6 text-center" data-testid="dev-preview-booting">
              <Loader2 className="h-5 w-5 animate-spin text-primary" aria-hidden="true" />
              <p className="text-sm font-medium text-foreground">Starting {activeServer.name} on {origin.replace(/^https?:\/\//, '')}…</p>
              <p className="max-w-sm text-xs text-muted-foreground">Waiting for port {activeServer.port} to accept connections. Startup logs are streaming below.</p>
            </div>
          ) : isFailed || isStopped ? (
            <div className="flex flex-1 flex-col items-center justify-center gap-2.5 p-6 text-center" data-testid="dev-preview-stopped">
              {isFailed && <span className="rounded-full bg-destructive/15 px-2.5 py-0.5 text-[11px] font-medium text-destructive">{activeServer.name} exited with code {activeServer.exit_code ?? 1}</span>}
              <p className="text-sm font-medium text-foreground">{isFailed ? 'Dev server stopped with an error' : 'Dev server is stopped'}</p>
              <p className="max-w-sm text-xs text-muted-foreground">
                {isFailed ? 'Inspect the log drawer below, send the error to your agent, or restart once fixed.' : `Restart ${activeServer.name} to preview ${repoLabel} again.`}
              </p>
              <div className="flex items-center gap-2">
                {isFailed && (
                  <button
                    type="button"
                    disabled={sendingNote}
                    onClick={() => void sendPreviewContextToChat('error')}
                    className="inline-flex items-center gap-1.5 rounded-md bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground hover:bg-primary/90 disabled:opacity-50"
                  >
                    <Send className="h-3 w-3" aria-hidden="true" />{sendingNote ? 'Sending…' : 'Send error to chat'}
                  </button>
                )}
                <button type="button" disabled={Boolean(busy)} onClick={() => void restartServer()} className={toolbarBtn}>
                  <Play className="h-3 w-3" aria-hidden="true" />Restart {activeServer.name}
                </button>
              </div>
            </div>
          ) : !fullUrl ? (
            <div className="flex flex-1 items-center justify-center p-6 text-xs text-muted-foreground">
              Waiting for server URL…
            </div>
          ) : effectiveMode === 'live' ? (
            browserSettings.loading ? (
              <div className="flex flex-1 flex-col items-center justify-center gap-2 p-6 text-center text-xs text-muted-foreground" data-testid="dev-preview-browser-loading">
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
                  chatContextTabId={tabId}
                  minimal
                  embedded
                  embeddedLabel={browserSettings.mode === 'cdp' ? 'AgentWorks’ own Chrome' : 'Browser on the server'}
                  targetUrl={fullUrl}
                  navigationNonce={reloadNonce}
                  viewportSize={liveViewportSize(viewport)}
                  autoStart
                />
              </Suspense>
            ) : (
              <div className="flex flex-1 flex-col items-center justify-center gap-3 p-6 text-center" data-testid="dev-preview-browser-setup">
                <span className="rounded-full border border-border bg-muted px-2.5 py-0.5 text-[10px] font-semibold text-muted-foreground">
                  {isLocal ? 'Local Mac · Live Browser setup' : 'Hosted server · Browser setup'}
                </span>
                <p className="text-sm font-medium text-foreground">
                  {isLocal ? 'AgentWorks’ own Chrome isn’t enabled for this project' : 'Browser on the server isn’t enabled for this project'}
                </p>
                <p className="max-w-sm text-xs text-muted-foreground">
                  {isLocal
                    ? 'Live Browser streams through AgentWorks’ own Chrome (CDP) so you can inspect iframe-blocked apps, OAuth logins, and pick elements for chat.'
                    : `This dev server runs on the remote host (${origin.replace(/^https?:\/\//, '')}), so Preview streams it through Browser on the server. Turn it on once to preview live.`}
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
                    {enablingBrowser && <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />}
                    {isLocal
                      ? (enablingBrowser ? 'Enabling…' : 'Use AgentWorks’ own Chrome')
                      : (enablingBrowser ? 'Enabling…' : 'Enable & open Browser on the server')}
                  </button>
                  {isLocal && (
                    <button type="button" onClick={() => setMode('embed')} className={toolbarBtn}>
                      Back to Embed
                    </button>
                  )}
                  {onOpenBrowser && (
                    <button type="button" onClick={onOpenBrowser} className={toolbarBtn}>
                      <Settings className="h-3 w-3" aria-hidden="true" />Browser settings
                    </button>
                  )}
                </div>
              </div>
            )
          ) : (
            <iframe
              key={`${activeKey}:${fullUrl}:${reloadNonce}`}
              src={fullUrl}
              title={`Preview of ${repoLabel} (${fullUrl})`}
              className="h-full w-full flex-1 border-0 bg-background"
              data-testid="dev-preview-iframe"
            />
          )}
        </div>
      </div>

      {/* Bottom quick-send + collapsible live logs */}
      <div className="shrink-0 border-t border-border bg-card">
        {sendOpen && (
          <div className="space-y-1.5 border-b border-border bg-muted/40 px-3 py-2 text-xs">
            <div className="flex items-center gap-1.5">
              <input
                type="text"
                value={sendNote}
                onChange={e => setSendNote(e.target.value)}
                onKeyDown={e => { if (e.key === 'Enter' && !e.shiftKey) { e.preventDefault(); void sendPreviewContextToChat('note') } }}
                placeholder={`Describe what to change on ${currentPath}…`}
                aria-label="Preview feedback for chat"
                className="min-w-0 flex-1 rounded-md border border-input bg-background px-2 py-1 text-xs text-foreground outline-none focus-visible:ring-1 focus-visible:ring-ring"
              />
              <button
                type="button"
                disabled={sendingNote}
                onClick={() => void sendPreviewContextToChat('note')}
                className="inline-flex items-center gap-1 rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground hover:bg-primary/90 disabled:opacity-50"
              >
                <Send className="h-3 w-3" aria-hidden="true" />{sendingNote ? 'Sending…' : 'Send to chat'}
              </button>
              <button type="button" onClick={() => setSendOpen(false)} className={toolbarBtn}>Cancel</button>
            </div>
            <label className="flex items-center gap-1.5 text-[11px] text-muted-foreground">
              <input type="checkbox" checked={sendIncludeLogs} onChange={e => setSendIncludeLogs(e.target.checked)} />
              Include URL ({fullUrl || origin}) and recent <code className="rounded bg-muted px-1">{activeServer.name}</code> logs
            </label>
          </div>
        )}

        <div className="flex flex-wrap items-center gap-2 px-2.5 py-1.5 text-[11px]">
          <button
            type="button"
            aria-expanded={logsOpen}
            onClick={() => setLogsOpen(v => !v)}
            className="inline-flex items-center gap-1.5 rounded-md border border-border bg-background px-2 py-0.5 font-medium text-foreground hover:bg-muted"
          >
            <span className={`h-1.5 w-1.5 rounded-full ${jobStatusDotClass(activeServer)}`} aria-hidden="true" />
            <span>Logs · {activeLogJobName || activeServer.name}</span>
            {isFailed && <span className="rounded-full bg-destructive/15 px-1.5 text-[10px] font-semibold text-destructive">failed</span>}
            {logsOpen ? <ChevronDown className="h-3 w-3 text-muted-foreground" aria-hidden="true" /> : <ChevronRight className="h-3 w-3 text-muted-foreground" aria-hidden="true" />}
          </button>
          <span className="min-w-0 truncate text-muted-foreground">{footerModeText}</span>
          {isLocal && effectiveMode === 'embed' && (
            <button
              type="button"
              onClick={() => setMode('live')}
              className="text-[11px] font-medium text-primary underline-offset-2 hover:underline"
            >
              Blocked or login needed? Switch to Live Browser
            </button>
          )}
          <button type="button" onClick={() => setSendOpen(v => !v)} className={`${toolbarBtn} ml-auto`}>
            <Send className="h-3 w-3" aria-hidden="true" />Send to chat…
          </button>
        </div>

        {logsOpen && (
          <WorktreeLogDrawer
            workspacePath={workspacePath}
            repo={activeServer.repo}
            repoLabel={repoLabel}
            jobs={dedupedCheckoutJobs}
            selectedJobName={activeLogJobName}
            onSelectJobName={setActiveLogJobName}
            tabId={tabId}
            previewUrl={fullUrl}
          />
        )}
      </div>
    </section>
  )
}
