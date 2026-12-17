import { useCallback, useEffect, useMemo, useState } from 'react'
import { ChevronDown, ChevronRight, ExternalLink, FolderPlus, Loader2, Search } from 'lucide-react'
import api, { agentApi } from '../../services/api'

/** One claude.ai session from the server's Claude Code sessions list (claude_sessions_api.go, #8241, #8767). */
export type ClaudeSessionView = {
  session_id: string
  title: string
  state: 'working' | 'waiting' | 'idle' | 'offline'
  updated_at: string
  project_id: string
  connection_id?: string
  machine_name?: string
  host_name?: string
  folder?: string
  folder_here: boolean
  url: string
  tab?: string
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
 * match no project, with a searchable pinned/recent-first Add to project picker. */
export function SidebarClaudeSessions({ projects }: { projects: ClaudeSessionPickProject[] }) {
  const [view, setView] = useState<ClaudeSessionsView | null>(null)
  const [collapsed, setCollapsed] = useState<boolean>(readCollapsed)
  const [openId, setOpenId] = useState<string | null>(null)
  const [query, setQuery] = useState('')
  const [showAllProjects, setShowAllProjects] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)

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

  const hasMultipleMachines = useMemo(() => projects.some(p => p.isSSH), [projects])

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
  if (!rows.length) return null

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
  // A session whose folder is on this Mac becomes that folder's project (an existing one opens as it is).
  const addFolder = async (session: ClaudeSessionView) => {
    if (!session.folder) return
    setBusy(true)
    setError(null)
    try {
      const created = await agentApi.createProductProject('work', { name: '', purpose: '', root_path: session.folder }, 'local')
      await place(session, { id: created.id })
    } catch {
      setError(`Could not add ${baseName(session.folder)} as a project. Try again.`)
      setBusy(false)
    }
  }

  return <section aria-label="From Claude Code" data-testid="sidebar-claude-sessions" className="mb-2 shrink-0 space-y-1">
    <button
      type="button"
      onClick={toggleCollapsed}
      aria-expanded={!collapsed}
      data-testid="sidebar-claude-sessions-toggle"
      className="flex w-full items-center gap-1.5 rounded-md px-2 py-1 text-left text-xs font-medium text-muted-foreground hover:bg-muted/70 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
    >
      {collapsed
        ? <ChevronRight className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
        : <ChevronDown className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />}
      <span className="min-w-0 flex-1 truncate">From Claude Code</span>
      <span className="shrink-0 tabular-nums text-[11px] text-muted-foreground" title={view && view.archived > 0 ? `${rows.length} shown · ${view.archived} archived on claude.ai` : undefined}>
        {rows.length}
      </span>
    </button>
    {!collapsed && <div className="space-y-0.5">
      {rows.map(session => <div key={session.session_id}>
        <button type="button" onClick={() => toggleRow(session.session_id)}
          className="flex w-full items-center gap-2 rounded-lg px-2 py-1 text-left text-xs hover:bg-muted/70 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
          <span aria-label={session.state} className={`h-1.5 w-1.5 shrink-0 rounded-full ${session.state === 'working' ? 'bg-info' : session.state === 'waiting' ? 'bg-[hsl(var(--warning))]' : 'bg-muted-foreground/40'}`} />
          <span className="min-w-0 flex-1">
            <span className="block truncate">{session.title}</span>
            {session.host_name && <span className="block truncate text-[10px] text-muted-foreground">On {session.host_name}</span>}
          </span>
          <span className="ml-auto shrink-0 rounded border border-border px-1 text-[10px] text-muted-foreground">claude.ai</span>
        </button>
        {openId === session.session_id && <div className="mx-2 mb-1 space-y-1.5 rounded-lg border border-border bg-popover p-2 text-xs">
          <a href={session.url} target="_blank" rel="noreferrer" className="flex items-center gap-1.5 text-foreground hover:underline"><ExternalLink className="h-3 w-3" aria-hidden="true" />Open on claude.ai</a>
          {session.folder_here && session.folder && <button type="button" disabled={busy} onClick={() => void addFolder(session)} className="flex items-center gap-1.5 text-foreground hover:underline disabled:opacity-50">
            {busy ? <Loader2 className="h-3 w-3 animate-spin" /> : <FolderPlus className="h-3 w-3" aria-hidden="true" />}Add {baseName(session.folder)} as a project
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
      </div>)}
    </div>}
  </section>
}
