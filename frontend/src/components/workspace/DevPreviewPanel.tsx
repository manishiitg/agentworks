import { Suspense, lazy, useCallback, useEffect, useMemo, useRef, useState, type FormEvent } from 'react'
import { Check, ChevronDown, ChevronRight, ExternalLink, Globe, Loader2, Maximize2, Monitor, MoreHorizontal, Play, RefreshCw, Send, Settings, Smartphone, Square, Wrench } from 'lucide-react'
import api from '../../services/api'
import { gitActionError, workspaceGitApi, worktreeAddPrompt, type ProjectWorktreeJob, type WorktreeRepo } from '../../services/workspaceGit'
import { useChatStore } from '../../stores/useChatStore'
import { sendWorkspacePaneMessageToChat } from '../../utils/workspacePaneChat'
import { WorktreeLogDrawer, jobStatusDotClass, latestJobsByName, stripAnsi } from './WorktreeLogDrawer'
import { WorktreeScripts, WORKTREE_SAMPLE_CONFIG, draftInActiveChat } from './WorktreeScripts'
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

type ManualPreviewTarget = {
  origin: string
  path: string
}

const QUICK_PORTS = [
  { port: 5173, label: ':5173 (Vite)' },
  { port: 3000, label: ':3000 (Next/React)' },
  { port: 8080, label: ':8080 (API/App)' },
]

function normalizePath(input: string): string {
  const trimmed = input.trim()
  if (!trimmed) return '/'
  return trimmed.startsWith('/') ? trimmed : `/${trimmed}`
}

/**
 * Parses a manual localhost URL or plain port (e.g. "5173", "localhost:3000/app",
 * "http://127.0.0.1:8080"). Rejects non-loopback hosts so Preview stays scoped to
 * dev servers while external sites continue to use the Browser panel (#4926).
 */
export function parseManualPreviewUrl(raw: string): { origin: string; path: string } | { error: string } {
  const trimmed = raw.trim()
  if (!trimmed) {
    return { error: 'Enter a localhost URL or port (for example 5173 or localhost:3000).' }
  }
  let candidate = trimmed
  if (/^\d{2,5}$/.test(trimmed)) {
    const port = Number(trimmed)
    if (port < 1 || port > 65535) {
      return { error: 'Port must be between 1 and 65535.' }
    }
    candidate = `http://localhost:${port}`
  } else if (/^:\d{2,5}(?:[/?#].*)?$/.test(trimmed)) {
    candidate = `http://localhost${trimmed}`
  } else if (!/^https?:\/\//i.test(trimmed)) {
    candidate = `http://${trimmed}`
  }
  try {
    const parsed = new URL(candidate)
    if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
      return { error: 'Use http:// or https:// for a localhost dev server.' }
    }
    const host = parsed.hostname.toLowerCase()
    const isLoopback = host === 'localhost' || host === '127.0.0.1' || host === '::1' || host === '[::1]'
    if (!isLoopback) {
      return { error: 'Preview only opens loopback dev servers (localhost, 127.0.0.1, or ::1). Use the Browser panel for external sites.' }
    }
    return {
      origin: parsed.origin,
      path: `${parsed.pathname || '/'}${parsed.search}${parsed.hash}`,
    }
  } catch {
    return { error: 'Enter a valid localhost URL or port (for example 5173 or http://localhost:3000).' }
  }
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

function requestErrorMessage(err: unknown, fallback: string): string {
  const gitMsg = gitActionError(err)
  if (gitMsg && gitMsg !== 'Git could not do that.') return gitMsg
  if (err instanceof Error && err.message) return err.message
  return fallback
}

function isLocalFolderOnlyError(err: unknown): boolean {
  const status = (err as { response?: { status?: number } })?.response?.status
  const msg = requestErrorMessage(err, '')
  return status === 403 && /folder on this computer/i.test(msg)
}

export function DevPreviewPanel({
  workspacePath,
  tabId,
  jobs,
  jobsLoading = false,
  jobsError = '',
  initialRepo,
  initialJobId,
  isLocalWorkspace,
  managedReposSupported = true,
  onRefreshJobs,
  onStoppedAll,
  onOpenBrowser,
}: {
  workspacePath: string
  tabId?: string
  jobs: ProjectWorktreeJob[]
  jobsLoading?: boolean
  jobsError?: string
  initialRepo?: string
  initialJobId?: string
  isLocalWorkspace?: boolean
  managedReposSupported?: boolean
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
  const [customTarget, setCustomTarget] = useState<ManualPreviewTarget | null>(null)
  const [manualInput, setManualInput] = useState('http://localhost:5173')
  const [manualError, setManualError] = useState('')

  useEffect(() => {
    if (initialJobId) {
      const match = servers.find(s => s.id === initialJobId)
      if (match) {
        setSelectedKey(`${match.repo}:${match.name}`)
        setCustomTarget(null)
        return
      }
    }
    if (initialRepo !== undefined) {
      const match = servers.find(s => s.repo === initialRepo)
      if (match) {
        setSelectedKey(`${match.repo}:${match.name}`)
        setCustomTarget(null)
      }
    }
  }, [initialRepo, initialJobId, servers])

  const activeServer = customTarget ? null : (servers.find(s => `${s.repo}:${s.name}` === selectedKey) ?? servers[0] ?? null)
  const activeKey = customTarget
    ? `custom:${customTarget.origin}`
    : activeServer
      ? `${activeServer.repo}:${activeServer.name}`
      : ''

  const [mode, setMode] = useState<PreviewMode>(() => (isLocal ? 'embed' : 'live'))
  useEffect(() => {
    if (!isLocal) setMode('live')
  }, [isLocal])
  const effectiveMode: PreviewMode = isLocal ? mode : 'live'

  const [pathsByServer, setPathsByServer] = useState<Record<string, string>>({})
  const currentPath = customTarget
    ? (pathsByServer[activeKey] ?? customTarget.path)
    : activeKey
      ? (pathsByServer[activeKey] ?? '/')
      : '/'
  const activeOrigin = customTarget
    ? customTarget.origin
    : (activeServer?.url || (activeServer?.port ? `http://localhost:${activeServer.port}` : ''))
  const displayedUrl = activeOrigin ? `${activeOrigin.replace(/^https?:\/\//, '')}${currentPath}` : ''
  const [urlDraft, setUrlDraft] = useState(displayedUrl)
  useEffect(() => { setUrlDraft(displayedUrl) }, [displayedUrl, activeKey])

  const [viewport, setViewport] = useState<ViewportMode>('fit')
  const [menuOpen, setMenuOpen] = useState(false)
  const menuRef = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (!menuOpen) return
    const onDown = (event: MouseEvent) => {
      if (menuRef.current && !menuRef.current.contains(event.target as Node)) setMenuOpen(false)
    }
    const onKey = (event: KeyboardEvent) => {
      if (event.key === 'Escape') setMenuOpen(false)
    }
    document.addEventListener('mousedown', onDown)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('mousedown', onDown)
      document.removeEventListener('keydown', onKey)
    }
  }, [menuOpen])
  const [reloadNonce, setReloadNonce] = useState(0)
  const [logsOpen, setLogsOpen] = useState(true)
  const [activeLogJobName, setActiveLogJobName] = useState<string | undefined>(undefined)
  const [busy, setBusy] = useState('')
  const [actionError, setActionError] = useState('')
  const [sendOpen, setSendOpen] = useState(false)
  const [sendNote, setSendNote] = useState('')
  const [sendIncludeLogs, setSendIncludeLogs] = useState(true)
  const [sendingNote, setSendingNote] = useState(false)

  // Repo discovery for the Preview start screen (only loaded when neither a managed server nor a manual URL is active).
  const [repos, setRepos] = useState<WorktreeRepo[]>([])
  const [reposLoading, setReposLoading] = useState(false)
  const [reposError, setReposError] = useState('')
  const [managedReposUnavailable, setManagedReposUnavailable] = useState(!managedReposSupported)
  const [selectedSetupRepo, setSelectedSetupRepo] = useState('')
  const [showSample, setShowSample] = useState(false)

  const loadRepos = useCallback(async () => {
    if (!managedReposSupported) {
      setRepos([])
      setReposError('')
      setManagedReposUnavailable(true)
      setReposLoading(false)
      return
    }
    setReposLoading(true)
    setReposError('')
    setManagedReposUnavailable(false)
    try {
      const list = await workspaceGitApi.worktreeRepos(workspacePath)
      setRepos(list)
    } catch (err) {
      setRepos([])
      if (isLocalFolderOnlyError(err)) {
        setManagedReposUnavailable(true)
        setReposError('')
      } else {
        setReposError(requestErrorMessage(err, 'Could not load project repositories.'))
      }
    } finally {
      setReposLoading(false)
    }
  }, [workspacePath, managedReposSupported])

  const showStartScreen = !activeServer && !customTarget
  useEffect(() => {
    if (!showStartScreen) return
    void loadRepos()
  }, [showStartScreen, loadRepos])

  const configuredRepos = useMemo(() => repos.filter(r => r.has_file), [repos])
  const setupRepoOptions = configuredRepos.length > 0 ? configuredRepos : repos
  const chosenRepo = setupRepoOptions.find(r => r.root === selectedSetupRepo) ?? setupRepoOptions[0] ?? null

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
    if (showStartScreen || effectiveMode !== 'live') return
    void loadBrowserSettings()
  }, [showStartScreen, effectiveMode, loadBrowserSettings])

  useEffect(() => {
    if (activeServer) setActiveLogJobName(activeServer.name)
  }, [activeServer?.repo, activeServer?.name])

  const checkoutJobs = useMemo(
    () => activeServer ? jobs.filter(j => j.repo === activeServer.repo) : [],
    [jobs, activeServer?.repo],
  )
  const dedupedCheckoutJobs = useMemo(() => latestJobsByName(checkoutJobs), [checkoutJobs])

  const openManualPreview = (raw: string) => {
    const parsed = parseManualPreviewUrl(raw)
    if ('error' in parsed) {
      setManualError(parsed.error)
      return
    }
    setManualError('')
    setActionError('')
    setCustomTarget(parsed)
    setPathsByServer(prev => ({ ...prev, [`custom:${parsed.origin}`]: parsed.path }))
    setUrlDraft(`${parsed.origin.replace(/^https?:\/\//, '')}${parsed.path}`)
    setReloadNonce(n => n + 1)
  }

  const submitManualUrl = (event: FormEvent) => {
    event.preventDefault()
    openManualPreview(manualInput)
  }

  const retryManagedStatus = () => {
    void onRefreshJobs()
    void loadRepos()
  }

  const toolbarBtn = 'inline-flex items-center gap-1 rounded-md border border-border bg-background px-2 py-1 text-[11px] hover:bg-muted disabled:opacity-50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'

  if (showStartScreen) {
    const apiError = jobsError || reposError
    const checking = jobsLoading || reposLoading
    const repoPromptTarget = chosenRepo ? (chosenRepo.name || chosenRepo.root || 'this repository') : 'this repository'

    return (
      <section className="flex h-full min-h-0 flex-col overflow-auto bg-background p-4" aria-label="Dev server preview start" data-testid="dev-preview-empty">
        <div className="mx-auto flex w-full max-w-xl flex-col gap-3">
          {/* Card 1: Direct loopback URL preview (zero config) */}
          <div className="rounded-lg border border-border bg-card p-3.5 shadow-sm" data-testid="dev-preview-manual-card">
            <div className="flex flex-wrap items-center gap-2">
              <h3 className="text-xs font-semibold text-foreground">
                Open any running {isLocal ? 'local' : 'server'} dev server
              </h3>
              <span
                className={`rounded-full px-2 py-0.5 text-[10px] font-medium ${
                  isLocal
                    ? 'bg-muted text-muted-foreground'
                    : 'border border-primary/40 bg-primary/10 text-primary'
                }`}
                data-testid="dev-preview-routing-hint"
              >
                {isLocal ? 'Embed + Live Browser fallback' : 'Routes via Server · Live Browser'}
              </span>
            </div>
            <p className="mt-1 text-xs text-muted-foreground">
              {isLocal
                ? 'Already running a dev server in your terminal? Paste its localhost URL or port to preview it beside chat — no config file needed.'
                : 'This project runs on a remote server. Enter a localhost URL or port running on that server to stream it through Browser on the server.'}
            </p>
            <form onSubmit={submitManualUrl} className="mt-2.5 flex items-center gap-1.5">
              <input
                type="text"
                aria-label="Localhost URL or port"
                value={manualInput}
                onChange={e => { setManualInput(e.target.value); if (manualError) setManualError('') }}
                placeholder="localhost:5173 or 3000"
                className="h-8 min-w-0 flex-1 rounded-md border border-input bg-background px-2.5 font-mono text-xs text-foreground outline-none focus-visible:ring-1 focus-visible:ring-ring"
              />
              <button
                type="submit"
                className="inline-flex h-8 shrink-0 items-center gap-1.5 rounded-md bg-primary px-3 text-xs font-medium text-primary-foreground hover:bg-primary/90 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
              >
                {isLocal ? 'Open preview' : 'Open in Live Browser'}
              </button>
            </form>
            {manualError && (
              <p role="alert" className="mt-1.5 text-xs text-destructive" data-testid="dev-preview-manual-error">{manualError}</p>
            )}
            <div className="mt-2 flex flex-wrap items-center gap-1.5 text-[11px] text-muted-foreground">
              <span>Quick ports:</span>
              {QUICK_PORTS.map(item => (
                <button
                  key={item.port}
                  type="button"
                  onClick={() => {
                    const nextUrl = `http://localhost:${item.port}`
                    setManualInput(nextUrl)
                    openManualPreview(nextUrl)
                  }}
                  className="rounded-full border border-border bg-muted/40 px-2 py-0.5 font-mono text-[11px] text-foreground hover:border-primary/50 hover:text-primary"
                >
                  {item.label}
                </button>
              ))}
            </div>
          </div>

          {/* Card 2: Managed repo actions & dev servers (.agentworks/worktree.json) */}
          {checking ? (
            <div className="flex items-center gap-2 rounded-lg border border-border bg-card p-3.5 text-xs text-muted-foreground" data-testid="dev-preview-jobs-loading">
              <Loader2 className="h-3.5 w-3.5 animate-spin text-primary" aria-hidden="true" />
              <span>Checking running dev servers and repo actions…</span>
            </div>
          ) : apiError ? (
            <div className="rounded-lg border border-destructive/40 bg-destructive/10 p-3.5 text-xs" role="alert" data-testid="dev-preview-api-error">
              <div className="flex flex-wrap items-center gap-2">
                <span className="font-semibold text-foreground">Could not check managed dev servers</span>
                <span className="rounded-full bg-destructive/15 px-2 py-0.5 text-[10px] font-semibold text-destructive">API error</span>
              </div>
              <p className="mt-1 text-xs text-foreground/90">{apiError}</p>
              <div className="mt-2.5 flex items-center gap-2">
                <button
                  type="button"
                  onClick={retryManagedStatus}
                  className="inline-flex items-center gap-1.5 rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground hover:bg-primary/90"
                >
                  <RefreshCw className="h-3 w-3" aria-hidden="true" />Retry
                </button>
              </div>
            </div>
          ) : managedReposUnavailable ? (
            <div className="rounded-lg border border-border bg-card p-3.5 text-xs shadow-sm" data-testid="dev-preview-local-folder-only">
              <div className="flex flex-wrap items-center gap-2">
                <Wrench className="h-3.5 w-3.5 text-muted-foreground" aria-hidden="true" />
                <h3 className="text-xs font-semibold text-foreground">Repo actions &amp; dev servers</h3>
                <span className="rounded-full bg-muted px-2 py-0.5 text-[10px] font-medium text-muted-foreground">Linked folder only</span>
              </div>
              <p className="mt-1 text-xs text-muted-foreground">
                Managed repo setup commands (<code className="rounded bg-muted px-1">.agentworks/worktree.json</code>) run in projects linked to a folder on your computer. You can still preview any running localhost URL above.
              </p>
            </div>
          ) : configuredRepos.length > 0 && chosenRepo ? (
            <div className="rounded-lg border border-border bg-card p-3.5 shadow-sm" data-testid="dev-preview-configured-card">
              <div className="mb-2 flex flex-wrap items-center gap-2">
                <Wrench className="h-3.5 w-3.5 text-muted-foreground" aria-hidden="true" />
                <h3 className="text-xs font-semibold text-foreground">Repo actions &amp; dev servers</h3>
                <code className="rounded bg-muted px-1.5 py-0.5 text-[10px] text-muted-foreground">.agentworks/worktree.json</code>
                {configuredRepos.length > 1 && (
                  <select
                    aria-label="Repository actions"
                    value={chosenRepo.root}
                    onChange={e => setSelectedSetupRepo(e.target.value)}
                    className="ml-auto rounded border border-border bg-background px-1.5 py-0.5 text-[11px] text-foreground"
                  >
                    {configuredRepos.map(r => (
                      <option key={r.root} value={r.root}>{r.name || r.root || 'main'}</option>
                    ))}
                  </select>
                )}
              </div>
              <WorktreeScripts
                key={chosenRepo.root}
                workspacePath={workspacePath}
                repo={chosenRepo.root}
                tabId={tabId}
                showWhenEmpty
                className="m-0"
                onChanged={() => { void onRefreshJobs() }}
              />
            </div>
          ) : (
            <div className="rounded-lg border border-border bg-card p-3.5 shadow-sm" data-testid="dev-preview-no-config-card">
              <div className="flex flex-wrap items-center gap-2">
                <Wrench className="h-3.5 w-3.5 text-muted-foreground" aria-hidden="true" />
                <h3 className="text-xs font-semibold text-foreground">Repo actions &amp; dev servers</h3>
                <code className="rounded bg-muted px-1.5 py-0.5 text-[10px] text-muted-foreground">.agentworks/worktree.json</code>
              </div>
              <p className="mt-1 text-xs text-muted-foreground">
                No <code className="rounded bg-muted px-1">.agentworks/worktree.json</code> found yet. Add one to start dev servers with live logs and set up or clean up agent worktrees in one click. Nothing runs until you approve the commands.
              </p>
              <div className="mt-2.5 flex flex-wrap items-center gap-2">
                {repos.length > 1 && (
                  <select
                    aria-label="Repository for setup"
                    value={chosenRepo?.root ?? ''}
                    onChange={e => setSelectedSetupRepo(e.target.value)}
                    className="rounded-md border border-border bg-background px-2 py-1 text-xs text-foreground"
                  >
                    {repos.map(r => (
                      <option key={r.root} value={r.root}>{r.name || r.root || 'main'}</option>
                    ))}
                  </select>
                )}
                <button
                  type="button"
                  onClick={() => void draftInActiveChat(worktreeAddPrompt(repoPromptTarget))}
                  className="inline-flex items-center gap-1.5 rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground hover:bg-primary/90"
                >
                  Ask agent to set up
                </button>
                <button
                  type="button"
                  aria-expanded={showSample}
                  onClick={() => setShowSample(v => !v)}
                  className={toolbarBtn}
                >
                  {showSample ? 'Hide example' : 'View example'}
                </button>
              </div>
              {showSample && (
                <pre className="mt-2.5 overflow-x-auto rounded-md border border-border bg-muted/40 p-2 font-mono text-[11px] text-foreground">{WORKTREE_SAMPLE_CONFIG}</pre>
              )}
            </div>
          )}
        </div>
      </section>
    )
  }

  const isCustom = Boolean(customTarget)
  const origin = activeOrigin
  const fullUrl = origin ? `${origin}${currentPath}` : ''
  const isBooting = !isCustom && activeServer?.state === 'running' && activeServer.ready === false
  const isFailed = !isCustom && activeServer?.state === 'failed'
  const isStopped = !isCustom && (activeServer?.state === 'stopped' || activeServer?.state === 'done')
  const isRunning = isCustom || activeServer?.state === 'running'
  const repoLabel = customTarget
    ? origin.replace(/^https?:\/\//, '')
    : (activeServer?.worktree_name || activeServer?.repo || 'main')
  const browserReady = browserSettings.mode === 'headless' || browserSettings.mode === 'cdp'

  const submitUrl = (event: FormEvent) => {
    event.preventDefault()
    const raw = urlDraft.trim()
    setActionError('')
    if (!raw || raw.startsWith('/')) {
      const nextPath = normalizePath(raw)
      setPathsByServer(prev => ({ ...prev, [activeKey]: nextPath }))
      setUrlDraft(origin ? `${origin.replace(/^https?:\/\//, '')}${nextPath}` : nextPath)
      setReloadNonce(n => n + 1)
      return
    }
    const parsed = parseManualPreviewUrl(raw)
    if ('error' in parsed) {
      setActionError(parsed.error)
      return
    }
    if (!isCustom && activeServer && parsed.origin === origin) {
      setPathsByServer(prev => ({ ...prev, [activeKey]: parsed.path }))
      setUrlDraft(`${parsed.origin.replace(/^https?:\/\//, '')}${parsed.path}`)
      setReloadNonce(n => n + 1)
      return
    }
    setCustomTarget(parsed)
    setPathsByServer(prev => ({ ...prev, [`custom:${parsed.origin}`]: parsed.path }))
    setUrlDraft(`${parsed.origin.replace(/^https?:\/\//, '')}${parsed.path}`)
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
    if (!activeServer) return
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
    if (!activeServer) return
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
      if (activeServer && (kind === 'error' || sendIncludeLogs)) {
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
      const header = kind === 'error' && activeServer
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

  const footerModeText = !isLocal
    ? `${repoLabel} · server · Live Browser`
    : effectiveMode === 'live'
      ? `${repoLabel} · local · Live Browser`
      : `${repoLabel} · local iframe`

  const showServerPicker = servers.length > 1 || (isCustom && servers.length > 0)
  const menuItemBtn = 'flex w-full items-center justify-between gap-2 rounded px-2 py-1.5 text-left text-xs text-foreground hover:bg-muted disabled:opacity-50'

  return (
    <section className="flex h-full min-h-0 flex-col bg-background" aria-label="Dev server preview" data-testid="dev-preview-panel">
      {/* Compact browser toolbar; wraps cleanly in narrow right-panel widths (#5777). */}
      <div className="flex flex-wrap items-center gap-1.5 border-b border-border bg-card px-2 py-1.5 text-xs">
        {showServerPicker && (
          <label className="inline-flex max-w-[160px] shrink-0 items-center gap-1.5 rounded-md border border-border bg-background px-2 py-1 text-[11px]">
            <span className={`h-1.5 w-1.5 shrink-0 rounded-full ${activeServer ? jobStatusDotClass(activeServer) : 'bg-emerald-500'}`} aria-hidden="true" />
            <select
              aria-label="Running dev server"
              value={isCustom ? '__custom__' : activeKey}
              onChange={e => {
                if (e.target.value === '__custom__') return
                setCustomTarget(null)
                setSelectedKey(e.target.value)
              }}
              className="min-w-0 truncate bg-transparent text-[11px] font-medium text-foreground outline-none"
            >
              {isCustom && <option value="__custom__">Custom URL</option>}
              {servers.map(s => (
                <option key={`${s.repo}:${s.name}`} value={`${s.repo}:${s.name}`}>{serverLabel(s)}</option>
              ))}
            </select>
          </label>
        )}

        <button
          type="button"
          aria-label="Reload preview"
          title="Reload preview"
          disabled={!isRunning}
          onClick={() => setReloadNonce(n => n + 1)}
          className="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-40"
        >
          <RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />
        </button>

        <form onSubmit={submitUrl} className="flex h-7 min-w-[120px] flex-1 items-center gap-1.5 rounded-md border border-input bg-background px-2 font-mono text-[11px] focus-within:ring-1 focus-within:ring-ring">
          <span
            aria-hidden="true"
            className={`h-1.5 w-1.5 shrink-0 rounded-full ${activeServer ? jobStatusDotClass(activeServer) : 'bg-emerald-500'}`}
          />
          <input
            aria-label="Preview URL"
            value={urlDraft}
            onChange={e => setUrlDraft(e.target.value)}
            placeholder="localhost:5173/"
            className="min-w-0 flex-1 bg-transparent font-mono text-[11px] text-foreground outline-none"
          />
        </form>

        {!isLocal ? (
          <span
            data-testid="dev-preview-server-badge"
            title="Remote dev servers stream through Browser on the server"
            className="inline-flex shrink-0 items-center gap-1 rounded-full border border-primary/40 bg-primary/10 px-2 py-0.5 text-[10.5px] font-medium text-primary"
          >
            <Globe className="h-3 w-3" aria-hidden="true" />
            Server · Live Browser
          </span>
        ) : effectiveMode === 'live' ? (
          <button
            type="button"
            data-testid="dev-preview-live-badge"
            onClick={() => setMode('embed')}
            title="Using Live Browser (CDP). Click to switch back to fast local Embed."
            className="inline-flex shrink-0 items-center gap-1 rounded-full border border-primary/40 bg-primary/10 px-2 py-0.5 text-[10.5px] font-medium text-primary hover:bg-primary/15"
          >
            <Globe className="h-3 w-3" aria-hidden="true" />
            Live
          </button>
        ) : null}

        <div role="group" aria-label="Preview viewport" className="inline-flex h-7 shrink-0 overflow-hidden rounded-md border border-border">
          <button type="button" aria-label="Fit" aria-pressed={viewport === 'fit'} title="Fit pane" onClick={() => setViewport('fit')} className={`inline-flex h-full w-7 items-center justify-center ${viewport === 'fit' ? 'bg-muted text-foreground' : 'text-muted-foreground hover:text-foreground'}`}>
            <Maximize2 className="h-3.5 w-3.5" aria-hidden="true" />
          </button>
          <button type="button" aria-label="Desktop" aria-pressed={viewport === 'desktop'} title="Desktop width" onClick={() => setViewport('desktop')} className={`inline-flex h-full w-7 items-center justify-center border-l border-border ${viewport === 'desktop' ? 'bg-muted text-foreground' : 'text-muted-foreground hover:text-foreground'}`}>
            <Monitor className="h-3.5 w-3.5" aria-hidden="true" />
          </button>
          <button type="button" aria-label="Mobile" aria-pressed={viewport === 'mobile'} title="Mobile width (390px)" onClick={() => setViewport('mobile')} className={`inline-flex h-full w-7 items-center justify-center border-l border-border ${viewport === 'mobile' ? 'bg-muted text-foreground' : 'text-muted-foreground hover:text-foreground'}`}>
            <Smartphone className="h-3.5 w-3.5" aria-hidden="true" />
          </button>
        </div>

        {isLocal && (
          <button type="button" aria-label="Open in default browser" className="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-40" onClick={openExternal} disabled={!fullUrl} title="Open in default browser">
            <ExternalLink className="h-3.5 w-3.5" aria-hidden="true" />
          </button>
        )}

        <div ref={menuRef} className="relative shrink-0">
          <button
            type="button"
            data-testid="dev-preview-more-menu"
            aria-label="Preview options"
            aria-haspopup="menu"
            aria-expanded={menuOpen}
            title="Preview options"
            onClick={() => setMenuOpen(v => !v)}
            className={`inline-flex h-7 w-7 items-center justify-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground ${menuOpen ? 'bg-muted text-foreground' : ''}`}
          >
            <MoreHorizontal className="h-3.5 w-3.5" aria-hidden="true" />
          </button>
          {menuOpen && (
            <div role="menu" aria-label="Preview options" className="absolute right-0 top-8 z-30 w-52 rounded-md border border-border bg-popover p-1 text-popover-foreground shadow-lg">
              {isLocal && (
                <div role="group" aria-label="Preview mode" className="border-b border-border pb-1 mb-1">
                  <button
                    type="button"
                    role="menuitemradio"
                    aria-checked={effectiveMode === 'embed'}
                    onClick={() => { setMode('embed'); setMenuOpen(false) }}
                    className={menuItemBtn}
                  >
                    <span>Embed (fast iframe)</span>
                    {effectiveMode === 'embed' && <Check className="h-3.5 w-3.5 text-primary" aria-hidden="true" />}
                  </button>
                  <button
                    type="button"
                    role="menuitemradio"
                    aria-checked={effectiveMode === 'live'}
                    onClick={() => { setMode('live'); setMenuOpen(false) }}
                    className={menuItemBtn}
                  >
                    <span>Live Browser (CDP)</span>
                    {effectiveMode === 'live' && <Check className="h-3.5 w-3.5 text-primary" aria-hidden="true" />}
                  </button>
                </div>
              )}

              {activeServer?.state === 'running' && (
                <button
                  type="button"
                  role="menuitem"
                  disabled={Boolean(busy)}
                  onClick={() => { setMenuOpen(false); void stopServer() }}
                  className={`${menuItemBtn} text-destructive hover:bg-destructive/10`}
                >
                  <span className="inline-flex items-center gap-1.5"><Square className="h-3 w-3" aria-hidden="true" />{busy === 'stop' ? 'Stopping…' : `Stop ${activeServer.name}`}</span>
                </button>
              )}
              {activeServer && activeServer.state !== 'running' && (
                <button
                  type="button"
                  role="menuitem"
                  disabled={Boolean(busy)}
                  onClick={() => { setMenuOpen(false); void restartServer() }}
                  className={menuItemBtn}
                >
                  <span className="inline-flex items-center gap-1.5"><Play className="h-3 w-3" aria-hidden="true" />{busy === 'restart' ? 'Starting…' : `Restart ${activeServer.name}`}</span>
                </button>
              )}

              {onOpenBrowser && (
                <button
                  type="button"
                  role="menuitem"
                  onClick={() => { setMenuOpen(false); onOpenBrowser() }}
                  className={menuItemBtn}
                >
                  <span className="inline-flex items-center gap-1.5"><Globe className="h-3.5 w-3.5" aria-hidden="true" />Full Browser</span>
                </button>
              )}

              {isCustom && (
                <button
                  type="button"
                  role="menuitem"
                  onClick={() => { setMenuOpen(false); setCustomTarget(null) }}
                  className={menuItemBtn}
                >
                  <span className="inline-flex items-center gap-1.5"><Wrench className="h-3.5 w-3.5" aria-hidden="true" />Servers &amp; setup</span>
                </button>
              )}
            </div>
          )}
        </div>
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
          {isBooting && activeServer ? (
            <div className="flex flex-1 flex-col items-center justify-center gap-2 p-6 text-center" data-testid="dev-preview-booting">
              <Loader2 className="h-5 w-5 animate-spin text-primary" aria-hidden="true" />
              <p className="text-sm font-medium text-foreground">Starting {activeServer.name} on {origin.replace(/^https?:\/\//, '')}…</p>
              <p className="max-w-sm text-xs text-muted-foreground">Waiting for port {activeServer.port} to accept connections. Startup logs are streaming below.</p>
            </div>
          ) : (isFailed || isStopped) && activeServer ? (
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
            {activeServer && (
              <label className="flex items-center gap-1.5 text-[11px] text-muted-foreground">
                <input type="checkbox" checked={sendIncludeLogs} onChange={e => setSendIncludeLogs(e.target.checked)} />
                Include URL ({fullUrl || origin}) and recent <code className="rounded bg-muted px-1">{activeServer.name}</code> logs
              </label>
            )}
          </div>
        )}

        <div className="flex flex-wrap items-center gap-2 px-2.5 py-1.5 text-[11px]">
          {activeServer && (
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
          )}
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

        {activeServer && logsOpen && (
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
