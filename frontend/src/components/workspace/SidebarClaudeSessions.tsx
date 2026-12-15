import { useCallback, useEffect, useState } from 'react'
import { ExternalLink, FolderPlus, Loader2 } from 'lucide-react'
import api, { agentApi } from '../../services/api'

/** One claude.ai session from the server's Claude Code sessions list (claude_sessions_api.go, #8241). */
export type ClaudeSessionView = { session_id: string; title: string; state: 'working' | 'waiting' | 'idle' | 'offline'; updated_at: string; project_id: string; folder?: string; folder_here: boolean; url: string }
type ClaudeSessionsView = { sessions: ClaudeSessionView[]; archived: number }
type PickProject = { id: string; name: string }

const FROM_CLAUDE_CODE = 'from_claude_code'
const PATH = '/api/agent-profiles/work/claude-sessions'

function baseName(path: string) {
  return path.split('/').filter(Boolean).pop() || path
}

/** "From Claude Code" in the left menu: claude.ai sessions whose folder and repository match no project. The server
 * decides which sessions show (active and the last 14 days, at most 20) and where each one belongs; this lists them
 * and offers Add to project. Nothing shows when the feature is off or no Claude subscription login is on this Mac. */
export function SidebarClaudeSessions({ projects }: { projects: PickProject[] }) {
  const [view, setView] = useState<ClaudeSessionsView | null>(null)
  const [openId, setOpenId] = useState<string | null>(null)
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

  const rows = (view?.sessions || []).filter(s => s.project_id === FROM_CLAUDE_CODE)
  if (!rows.length) return null

  const place = async (session: ClaudeSessionView, projectId: string) => {
    setBusy(true)
    setError(null)
    try {
      const { data } = await api.post<ClaudeSessionsView>(PATH, { session_id: session.session_id, project_id: projectId }, { connection: 'local' })
      setView(data)
      setOpenId(null)
      window.dispatchEvent(new CustomEvent('crew-agents-refresh', { detail: { projectId } }))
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
      await place(session, created.id)
    } catch {
      setError(`Could not add ${baseName(session.folder)} as a project. Try again.`)
      setBusy(false)
    }
  }

  return <section aria-label="From Claude Code" data-testid="sidebar-claude-sessions" className="mb-2.5 shrink-0 space-y-1">
    <div className="flex items-center justify-between px-2 pb-1 pt-2">
      <h2 className="text-xs font-medium text-muted-foreground">From Claude Code</h2>
      {view && view.archived > 0 && <span className="text-[11px] text-muted-foreground" title="Archived sessions stay on claude.ai">{view.archived} archived</span>}
    </div>
    <div className="space-y-0.5">
      {rows.map(session => <div key={session.session_id}>
        <button type="button" onClick={() => { setError(null); setOpenId(openId === session.session_id ? null : session.session_id) }}
          className="flex w-full items-center gap-2 rounded-lg px-2 py-1 text-left text-xs hover:bg-muted/70 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
          <span aria-label={session.state} className={`h-1.5 w-1.5 shrink-0 rounded-full ${session.state === 'working' ? 'bg-info' : session.state === 'waiting' ? 'bg-[hsl(var(--warning))]' : 'bg-muted-foreground/40'}`} />
          <span className="truncate">{session.title}</span>
          <span className="ml-auto shrink-0 rounded border border-border px-1 text-[10px] text-muted-foreground">claude.ai</span>
        </button>
        {openId === session.session_id && <div className="mx-2 mb-1 space-y-1.5 rounded-lg border border-border bg-popover p-2 text-xs">
          <a href={session.url} target="_blank" rel="noreferrer" className="flex items-center gap-1.5 text-foreground hover:underline"><ExternalLink className="h-3 w-3" aria-hidden="true" />Open on claude.ai</a>
          {session.folder_here && session.folder && <button type="button" disabled={busy} onClick={() => void addFolder(session)} className="flex items-center gap-1.5 text-foreground hover:underline disabled:opacity-50">
            {busy ? <Loader2 className="h-3 w-3 animate-spin" /> : <FolderPlus className="h-3 w-3" aria-hidden="true" />}Add {baseName(session.folder)} as a project
          </button>}
          {projects.length > 0 && <label className="flex items-center gap-1.5 text-muted-foreground">
            <span className="shrink-0">Add to</span>
            <select disabled={busy} defaultValue="" onChange={event => { if (event.target.value) void place(session, event.target.value) }}
              className="h-6 min-w-0 flex-1 rounded border border-border bg-background px-1 text-xs text-foreground">
              <option value="" disabled>a project…</option>
              {projects.map(p => <option key={p.id} value={p.id}>{p.name}</option>)}
            </select>
          </label>}
          {error && <p role="alert" className="text-destructive">{error}</p>}
        </div>}
      </div>)}
    </div>
  </section>
}
