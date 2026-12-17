import { useCallback, useEffect, useMemo, useState } from 'react'
import { ChevronDown, ChevronRight, Cloud, Code2, Download, ExternalLink, FolderPlus, Laptop, Loader2, Search, Server, Terminal, X } from 'lucide-react'
import api, { agentApi } from '../../services/api'
import { useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import { MachineChatsImportPanel } from '../../products/work/MachineChatsImportPanel'
import ModalPortal from '../ui/ModalPortal'

/** One claude.ai session from the server's Claude Code sessions list (claude_sessions_api.go, #8241, #8767, #8825). */
export type ClaudeSessionView = {
  session_id: string
  title: string
  state: 'working' | 'waiting' | 'idle' | 'offline'
  updated_at: string
  project_id: string
  connection_id?: string
  machine_name?: string
  host_name?: string
  host_connection_id?: string
  environment_kind?: string
  origin?: string
  surface?: 'cloud' | 'terminal' | 'vscode' | 'desktop' | 'web' | ''
  folder?: string
  folder_here: boolean
  url: string
  tab?: string
}

export type ClaudeSessionBadgeKind = 'cloud' | 'ssh' | 'vscode' | 'terminal' | 'desktop' | 'claude'

export function describeClaudeSessionOrigin(session: ClaudeSessionView): {
  kind: ClaudeSessionBadgeKind
  label: string
  surfaceLabel?: string
} {
  const surface = session.surface || (session.environment_kind === 'anthropic_cloud' ? 'cloud' : '')
  const surfaceLabel = surface === 'vscode' ? 'VS Code' : surface === 'terminal' ? 'Terminal' : surface === 'desktop' ? 'Desktop' : undefined
  if (surface === 'cloud') {
    return { kind: 'cloud', label: 'Cloud' }
  }
  if (session.host_name) {
    return { kind: 'ssh', label: `SSH · ${session.host_name}`, surfaceLabel }
  }
  if (surface === 'vscode') {
    return { kind: 'vscode', label: 'VS Code' }
  }
  if (surface === 'terminal') {
    return { kind: 'terminal', label: 'Terminal' }
  }
  if (surface === 'desktop') {
    return { kind: 'desktop', label: 'Desktop' }
  }
  return { kind: 'claude', label: 'claude.ai' }
}

export function ClaudeSessionOriginBadge({ session }: { session: ClaudeSessionView }) {
  const info = describeClaudeSessionOrigin(session)
  const tone =
    info.kind === 'cloud'
      ? 'border-sky-500/35 bg-sky-500/10 text-sky-700 dark:text-sky-300'
      : info.kind === 'ssh'
        ? 'border-violet-500/35 bg-violet-500/10 text-violet-700 dark:text-violet-300'
        : info.kind === 'vscode'
          ? 'border-blue-500/35 bg-blue-500/10 text-blue-700 dark:text-blue-300'
          : 'border-border text-muted-foreground'
  const Icon =
    info.kind === 'cloud'
      ? Cloud
      : info.kind === 'ssh'
        ? Server
        : info.kind === 'vscode'
          ? Code2
          : info.kind === 'terminal'
            ? Terminal
            : info.kind === 'desktop'
              ? Laptop
              : null
  return (
    <span
      data-testid={`claude-session-badge-${session.session_id}`}
      data-origin-kind={info.kind}
      title={info.surfaceLabel ? `${info.label} (${info.surfaceLabel})` : info.label}
      className={`ml-auto inline-flex max-w-28 shrink-0 items-center gap-1 truncate rounded border px-1 py-0.5 text-[10px] leading-none ${tone}`}
    >
      {Icon && <Icon className="h-2.5 w-2.5 shrink-0" aria-hidden="true" />}
      <span className="truncate">{info.label}</span>
    </span>
  )
}
type ClaudeSessionsView = { sessions: ClaudeSessionView[]; archived: number }
export type ClaudeSessionPickProject = {
  id: string
  name: string
  group?: 'pinned' | 'recent' | 'all'
  connectionId?: string
  machineName?: string
  isSSH?: boolean
}

const FROM_CLAUDE_CODE = 'from_claude_code'
const PATH = '/api/agent-profiles/work/claude-sessions'
const COLLAPSED_KEY = 'aw.sidebar.fromClaudeCode.collapsed'
const DEFAULT_SHOWN_PROJECTS = 8

function baseName(path: string) {
  return path.split('/').filter(Boolean).pop() || path
}

function readCollapsed(): boolean {
  try { return window.localStorage.getItem(COLLAPSED_KEY) === '1' } catch { return false }
}

function writeCollapsed(collapsed: boolean) {
  try { window.localStorage.setItem(COLLAPSED_KEY, collapsed ? '1' : '0') } catch {}
}

/** "From Claude Code" in the left menu: collapsible section listing claude.ai sessions whose folder and repository
 * match no project, with a searchable pinned/recent-first Add to project picker and a 1-click Import button (#8767). */
export function SidebarClaudeSessions({ projects }: { projects: ClaudeSessionPickProject[] }) {
  const [view, setView] = useState<ClaudeSessionsView | null>(null)
  const [collapsed, setCollapsed] = useState<boolean>(readCollapsed)
  const [openId, setOpenId] = useState<string | null>(null)
  const [query, setQuery] = useState('')
  const [showAllProjects, setShowAllProjects] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [importOpen, setImportOpen] = useState(false)
  const [selectedMachineId, setSelectedMachineId] = useState<string>('')
  const [importingLive, setImportingLive] = useState(false)
  const [liveImportNote, setLiveImportNote] = useState<string | null>(null)

  const connections = useConnectedWorkStore(state => state.connections)
  const sshMachines = useMemo(
    () => (connections || []).filter(c => c.kind === 'ssh'),
    [connections],
  )

  const load = useCallback(async (signal?: AbortSignal) => {
    try {
      const { data } = await api.get<ClaudeSessionsView>(PATH, { connection: 'local', signal })
      setView(data)
    } catch {
      if (!signal?.aborted) setView(null)
    }
  }, [])
  useEffect(() => {
    const abort = new AbortController()
    void load(abort.signal)
    const timer = window.setInterval(() => { void load(abort.signal) }, 15000)
    return () => { abort.abort(); window.clearInterval(timer) }
  }, [load])

  const toggleCollapsed = () => {
    setCollapsed(prev => {
      const next = !prev
      writeCollapsed(next)
      return next
    })
  }

  const toggleRow = (sessionId: string) => {
    setError(null)
    setQuery('')
    setShowAllProjects(false)
    setOpenId(prev => (prev === sessionId ? null : sessionId))
  }

  const hasMultipleMachines = useMemo(() => projects.some(p => p.isSSH) || sshMachines.length > 0, [projects, sshMachines.length])

  const { visibleProjects, hiddenCount } = useMemo(() => {
    const q = query.trim().toLowerCase()
    if (q) {
      const matched = projects.filter(p =>
        p.name.toLowerCase().includes(q) || (p.machineName || '').toLowerCase().includes(q),
      )
      return { visibleProjects: matched, hiddenCount: 0 }
    }
    if (showAllProjects) {
      return { visibleProjects: projects, hiddenCount: 0 }
    }
    const prioritized = projects.filter(p => p.group === 'pinned' || p.group === 'recent')
    const base = prioritized.length > 0 ? prioritized : projects.slice(0, DEFAULT_SHOWN_PROJECTS)
    const capped = base.slice(0, Math.max(DEFAULT_SHOWN_PROJECTS, prioritized.length))
    return { visibleProjects: capped, hiddenCount: Math.max(0, projects.length - capped.length) }
  }, [projects, query, showAllProjects])

  const rows = (view?.sessions || []).filter(s => s.project_id === FROM_CLAUDE_CODE)
  const importableLiveRows = rows.filter(s => s.surface !== 'cloud' && Boolean(s.folder && (s.folder_here || s.host_connection_id)))
  if (!rows.length && sshMachines.length === 0) return null

  const machineTabs = [
    ...sshMachines.map(m => ({
      id: m.id,
      name: m.name || m.id,
      online: m.ssh_state !== 'offline' && m.ssh_state !== 'error',
      isSSH: true,
    })),
    { id: 'local', name: 'This Mac', online: true, isSSH: false },
  ]
  const activeMachine = machineTabs.find(m => m.id === selectedMachineId)
    || machineTabs.find(m => m.isSSH && m.online)
    || machineTabs[0]

  const place = async (session: ClaudeSessionView, target: Pick<ClaudeSessionPickProject, 'id' | 'connectionId'>) => {
    setBusy(true)
    setError(null)
    try {
      const { data } = await api.post<ClaudeSessionsView>(
        PATH,
        {
          session_id: session.session_id,
          project_id: target.id,
          ...(target.connectionId ? { connection_id: target.connectionId } : {}),
        },
        { connection: 'local' },
      )
      setView(data)
      setOpenId(null)
      setQuery('')
      window.dispatchEvent(new CustomEvent('crew-agents-refresh', { detail: { projectId: target.id } }))
    } catch (cause) {
      const data = (cause as { response?: { data?: { error?: { message?: string } } } })?.response?.data
      setError(data?.error?.message || 'Could not add it to the project. Try again.')
    } finally {
      setBusy(false)
    }
  }
  // A session whose folder is on this Mac or a connected SSH machine becomes that folder's project (an existing one opens as it is).
  const addFolder = async (session: ClaudeSessionView) => {
    if (!session.folder) return
    const targetConn = session.folder_here ? 'local' : (session.host_connection_id || '')
    if (!targetConn) return
    setBusy(true)
    setError(null)
    try {
      const created = await agentApi.createProductProject('work', { name: '', purpose: '', root_path: session.folder }, targetConn)
      await place(session, { id: created.id, connectionId: targetConn === 'local' ? undefined : targetConn })
      if (targetConn !== 'local') void useConnectedWorkStore.getState().refresh(true)
    } catch {
      setError(`Could not add ${baseName(session.folder)} as a project. Try again.`)
      setBusy(false)
    }
  }

  // 1-click import for all unplaced live Claude Code sessions whose folder is on this Mac or a connected SSH machine.
  const importAllLive = async () => {
    if (importableLiveRows.length === 0) return
    setImportingLive(true)
    setLiveImportNote(null)
    const folderProjectCache = new Map<string, string>()
    let placedCount = 0
    let failedCount = 0
    let latestView: ClaudeSessionsView | null = null
    for (const session of importableLiveRows) {
      if (!session.folder) continue
      const targetConn = session.folder_here ? 'local' : (session.host_connection_id || '')
      if (!targetConn) continue
      const cacheKey = `${targetConn}:${session.folder}`
      try {
        let projectId = folderProjectCache.get(cacheKey)
        if (!projectId) {
          const created = await agentApi.createProductProject('work', { name: '', purpose: '', root_path: session.folder }, targetConn)
          projectId = created.id
          folderProjectCache.set(cacheKey, projectId)
        }
        const { data } = await api.post<ClaudeSessionsView>(
          PATH,
          {
            session_id: session.session_id,
            project_id: projectId,
            ...(targetConn === 'local' ? {} : { connection_id: targetConn }),
          },
          { connection: 'local' },
        )
        latestView = data
        placedCount++
        window.dispatchEvent(new CustomEvent('crew-agents-refresh', { detail: { projectId } }))
      } catch {
        failedCount++
      }
    }
    if (latestView) setView(latestView)
    if (placedCount > 0) void useConnectedWorkStore.getState().refresh(true)
    setLiveImportNote(
      failedCount > 0
        ? `Added ${placedCount} live ${placedCount === 1 ? 'session' : 'sessions'} (${failedCount} could not be added).`
        : `Added ${placedCount} live ${placedCount === 1 ? 'session' : 'sessions'} to AgentWorks.`,
    )
    setImportingLive(false)
  }

  return <section aria-label="From Claude Code" data-testid="sidebar-claude-sessions" className="mb-2 shrink-0 space-y-1">
    <div className="flex items-center gap-1">
      <button
        type="button"
        onClick={toggleCollapsed}
        aria-expanded={!collapsed}
        data-testid="sidebar-claude-sessions-toggle"
        className="flex min-w-0 flex-1 items-center gap-1.5 rounded-md px-2 py-1 text-left text-xs font-medium text-muted-foreground hover:bg-muted/70 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
      >
        {collapsed
          ? <ChevronRight className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
          : <ChevronDown className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />}
        <span className="min-w-0 flex-1 truncate">From Claude Code</span>
        {rows.length > 0 && (
          <span className="shrink-0 tabular-nums text-[11px] text-muted-foreground" title={view && view.archived > 0 ? `${rows.length} shown · ${view.archived} archived on claude.ai` : undefined}>
            {rows.length}
          </span>
        )}
      </button>
      <button
        type="button"
        data-testid="sidebar-claude-import-btn"
        title="1-click import chats from this Mac or connected SSH machines"
        onClick={() => { setLiveImportNote(null); setImportOpen(true) }}
        className="inline-flex shrink-0 items-center gap-1 rounded-md border border-border/80 bg-background px-1.5 py-0.5 text-[11px] font-medium text-foreground hover:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
      >
        <Download className="h-3 w-3 text-muted-foreground" aria-hidden="true" />
        <span>Import</span>
      </button>
    </div>
    {!collapsed && rows.length > 0 && <div className="space-y-0.5">
      {rows.map(session => {
        const originInfo = describeClaudeSessionOrigin(session)
        return <div key={session.session_id}>
        <button type="button" onClick={() => toggleRow(session.session_id)}
          className="flex w-full items-center gap-2 rounded-lg px-2 py-1 text-left text-xs hover:bg-muted/70 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
          <span aria-label={session.state} className={`h-1.5 w-1.5 shrink-0 rounded-full ${session.state === 'working' ? 'bg-info' : session.state === 'waiting' ? 'bg-[hsl(var(--warning))]' : 'bg-muted-foreground/40'}`} />
          <span className="min-w-0 flex-1">
            <span className="block truncate">{session.title}</span>
            {session.host_name && (
              <span className="block truncate text-[10px] text-muted-foreground">
                On {session.host_name}{originInfo.surfaceLabel ? ` · ${originInfo.surfaceLabel}` : ''}
              </span>
            )}
          </span>
          <ClaudeSessionOriginBadge session={session} />
        </button>
        {openId === session.session_id && <div className="mx-2 mb-1 space-y-1.5 rounded-lg border border-border bg-popover p-2 text-xs">
          <a href={session.url} target="_blank" rel="noreferrer" className="flex items-center gap-1.5 text-foreground hover:underline"><ExternalLink className="h-3 w-3" aria-hidden="true" />Open on claude.ai</a>
          {session.surface !== 'cloud' && session.folder && (session.folder_here || session.host_connection_id) && <button type="button" disabled={busy} onClick={() => void addFolder(session)} className="flex items-center gap-1.5 text-foreground hover:underline disabled:opacity-50">
            {busy ? <Loader2 className="h-3 w-3 animate-spin" /> : <FolderPlus className="h-3 w-3" aria-hidden="true" />}
            Add {baseName(session.folder)}{!session.folder_here && session.host_name ? ` on ${session.host_name}` : ''} as a project
          </button>}
          {projects.length > 0 && <div className="space-y-1 border-t border-border pt-1.5">
            <div className="relative">
              <Search className="pointer-events-none absolute left-2 top-1/2 h-3 w-3 -translate-y-1/2 text-muted-foreground" aria-hidden="true" />
              <input
                type="text"
                value={query}
                disabled={busy}
                onChange={event => setQuery(event.target.value)}
                placeholder={hasMultipleMachines ? 'Search projects or machine…' : 'Add to project…'}
                aria-label="Search projects"
                className="h-6 w-full rounded border border-border bg-background pl-6 pr-2 text-xs text-foreground placeholder:text-muted-foreground focus:outline-none focus:ring-1 focus:ring-ring"
              />
            </div>
            <div className="max-h-40 space-y-0.5 overflow-y-auto">
              {visibleProjects.map(p => (
                <button
                  key={`${p.connectionId || 'local'}:${p.id}`}
                  type="button"
                  disabled={busy}
                  onClick={() => void place(session, p)}
                  className="flex w-full items-center gap-1.5 rounded px-1.5 py-1 text-left text-xs text-foreground hover:bg-muted disabled:opacity-50"
                >
                  <span className="min-w-0 flex-1 truncate">{p.name}</span>
                  {hasMultipleMachines && p.machineName && (
                    <span className={`shrink-0 rounded-full px-1.5 py-0.5 text-[10px] ${p.isSSH ? 'bg-violet-500/15 text-violet-600 dark:text-violet-300' : 'bg-muted text-muted-foreground'}`}>
                      {p.machineName}
                    </span>
                  )}
                  {!hasMultipleMachines && p.group === 'pinned' && <span className="shrink-0 text-[10px] text-muted-foreground">Pinned</span>}
                  {!hasMultipleMachines && p.group === 'recent' && <span className="shrink-0 text-[10px] text-muted-foreground">Recent</span>}
                </button>
              ))}
              {visibleProjects.length === 0 && <p className="px-1.5 py-1 text-[11px] text-muted-foreground">No matching projects</p>}
              {hiddenCount > 0 && (
                <button
                  type="button"
                  onClick={() => setShowAllProjects(true)}
                  className="w-full rounded px-1.5 py-1 text-left text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground"
                >
                  Show all projects ({projects.length})
                </button>
              )}
            </div>
          </div>}
          {error && <p role="alert" className="text-destructive">{error}</p>}
        </div>}
      </div>
      })}
    </div>}
    {importOpen && (
      <ModalPortal>
        <div
          role="dialog"
          aria-modal="true"
          aria-label="Import Claude chats"
          data-testid="sidebar-claude-import-modal"
          className="fixed inset-0 z-50 grid place-items-center bg-background/70 p-4 backdrop-blur-sm"
          onMouseDown={event => { if (event.target === event.currentTarget && !importingLive) setImportOpen(false) }}
        >
          <div className="flex max-h-[82vh] w-full max-w-lg flex-col overflow-hidden rounded-xl border border-border bg-popover text-popover-foreground shadow-xl">
            <div className="flex items-start gap-2 border-b border-border px-4 py-3.5">
              <div className="min-w-0 flex-1">
                <h2 className="text-sm font-semibold text-foreground">Import Claude chats</h2>
                <p className="mt-0.5 text-xs text-muted-foreground">
                  Bring live Claude Code sessions and saved CLI chats from your Mac or connected SSH machines into AgentWorks in one click.
                </p>
              </div>
              <button
                type="button"
                aria-label="Close"
                onClick={() => setImportOpen(false)}
                className="rounded p-1 text-muted-foreground hover:bg-muted hover:text-foreground"
              >
                <X className="h-4 w-4" aria-hidden="true" />
              </button>
            </div>
            <div className="min-h-0 flex-1 space-y-3 overflow-y-auto p-4">
              {(importableLiveRows.length > 0 || liveImportNote) && (
                <div data-testid="sidebar-live-import-banner" className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-primary/35 bg-primary/5 px-3 py-2.5 text-xs">
                  <div className="min-w-0 flex-1">
                    {liveImportNote ? (
                      <p className="font-medium text-foreground">{liveImportNote}</p>
                    ) : (
                      <>
                        <p className="font-medium text-foreground">
                          {importableLiveRows.length} live Claude Code {importableLiveRows.length === 1 ? 'session' : 'sessions'} ready
                        </p>
                        <p className="mt-0.5 text-muted-foreground">
                          Adds each session to its folder&apos;s project and keeps it live with Claude Code.
                        </p>
                      </>
                    )}
                  </div>
                  {importableLiveRows.length > 0 && (
                    <button
                      type="button"
                      disabled={importingLive}
                      onClick={() => void importAllLive()}
                      className="inline-flex shrink-0 items-center gap-1.5 rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
                    >
                      {importingLive && <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />}
                      {importingLive ? 'Adding…' : `Import ${importableLiveRows.length} live`}
                    </button>
                  )}
                </div>
              )}
              {machineTabs.length > 1 && (
                <div className="flex flex-wrap gap-1.5" role="tablist" aria-label="Machines">
                  {machineTabs.map(machine => {
                    const selected = activeMachine?.id === machine.id
                    return (
                      <button
                        key={machine.id}
                        type="button"
                        role="tab"
                        aria-selected={selected}
                        onClick={() => setSelectedMachineId(machine.id)}
                        className={`inline-flex items-center gap-1.5 rounded-lg border px-2.5 py-1 text-xs font-medium transition-colors ${
                          selected
                            ? 'border-primary bg-primary text-primary-foreground'
                            : 'border-border bg-background text-foreground hover:bg-muted'
                        }`}
                      >
                        <span
                          className={`h-1.5 w-1.5 rounded-full ${
                            machine.online
                              ? (selected ? 'bg-primary-foreground' : 'bg-emerald-500')
                              : 'bg-amber-500'
                          }`}
                          aria-hidden="true"
                        />
                        <span>{machine.name}</span>
                      </button>
                    )
                  })}
                </div>
              )}
              {activeMachine && (
                <MachineChatsImportPanel
                  key={activeMachine.id}
                  connectionId={activeMachine.id}
                  machineName={activeMachine.name}
                  online={activeMachine.online}
                  onReconnect={() => { void useConnectedWorkStore.getState().refresh(true) }}
                />
              )}
            </div>
          </div>
        </div>
      </ModalPortal>
    )}
  </section>
}
