import { useEffect, useState } from 'react'
import { ExternalLink, Loader2, X } from 'lucide-react'
import api, { agentApi } from '../../services/api'
import { openAppProduct } from '../../utils/appNavigation'
import type { ClaudeSessionView } from '../../components/workspace/SidebarClaudeSessions'

const PATH = '/api/agent-profiles/work/claude-sessions'

/** Recent Claude Code / claude.ai sessions as the server lists them (active and the last 14 days, #8241). */
export function useClaudeSessions(enabled: boolean): ClaudeSessionView[] {
  const [sessions, setSessions] = useState<ClaudeSessionView[]>([])
  useEffect(() => {
    if (!enabled) return
    const abort = new AbortController()
    void api.get<{ sessions: ClaudeSessionView[] }>(PATH, { connection: 'local', signal: abort.signal })
      .then(({ data }) => { if (!abort.signal.aborted) setSessions(data.sessions || []) })
      .catch(() => { if (!abort.signal.aborted) setSessions([]) })
    return () => abort.abort()
  }, [enabled])
  return sessions
}

function errorText(cause: unknown, fallback: string) {
  const data = (cause as { response?: { data?: { error?: { message?: string } } } })?.response?.data
  return data?.error?.message || fallback
}

/** "Continue a Claude Code session…" on New (owner, 15 Dec): a session already in a project opens its chat there; one
 * that isn't goes into the project picked on New (or its own folder's project) and then opens. */
export function ContinueClaudeSessionSheet({ sessions, project, onClose }: { sessions: ClaudeSessionView[]; project?: { id: string; name: string }; onClose: () => void }) {
  const [busy, setBusy] = useState<string | null>(null)
  const [error, setError] = useState<string | null>(null)
  const open = (projectId: string, tab?: string) => {
    openAppProduct({ surface: 'work', id: projectId, ...(tab ? { agent: tab } : {}) })
    onClose()
  }
  const continueIn = async (session: ClaudeSessionView) => {
    if (session.tab) { open(session.project_id, session.tab); return }
    setBusy(session.session_id)
    setError(null)
    try {
      let projectId = project?.id
      if (!projectId && session.folder_here && session.folder) {
        projectId = (await agentApi.createProductProject('work', { name: '', purpose: '', root_path: session.folder }, 'local')).id
      }
      if (!projectId) {
        setError('Pick a project in the Folder menu first, then choose this session again.')
        return
      }
      const { data } = await api.post<{ sessions: ClaudeSessionView[] }>(PATH, { session_id: session.session_id, project_id: projectId }, { connection: 'local' })
      open(projectId, data.sessions?.find(s => s.session_id === session.session_id)?.tab)
    } catch (cause) {
      setError(errorText(cause, 'Could not continue this session here. Try again.'))
    } finally {
      setBusy(null)
    }
  }
  return <div role="dialog" aria-modal="true" aria-label="Continue a Claude Code session" className="fixed inset-0 z-50 grid place-items-center bg-background/70 p-4 backdrop-blur-sm" onMouseDown={event => { if (event.target === event.currentTarget && !busy) onClose() }}>
    <div className="flex max-h-[80vh] w-full max-w-md flex-col overflow-hidden rounded-xl border border-border bg-popover text-popover-foreground shadow-xl">
      <div className="flex items-start gap-2 px-4 pb-2.5 pt-4">
        <div className="min-w-0 flex-1">
          <b>Continue a Claude Code session</b>
          <p className="mt-0.5 text-xs text-muted-foreground">{project ? `A session that isn’t in a project yet goes into ${project.name}.` : 'Sessions already in a project open there.'} It stays in sync with Claude Code and the Claude app.</p>
        </div>
        <button type="button" aria-label="Close" onClick={onClose} className="rounded p-1 text-muted-foreground hover:bg-muted hover:text-foreground"><X className="h-3.5 w-3.5" /></button>
      </div>
      <div className="min-h-0 flex-1 overflow-y-auto border-t border-border p-1">
        {sessions.map(session => <div key={session.session_id} className="flex items-center gap-2 rounded-lg px-3 py-2 hover:bg-muted">
          <button type="button" disabled={Boolean(busy)} onClick={() => void continueIn(session)} className="min-w-0 flex-1 text-left text-sm disabled:opacity-60">
            <span className="flex items-center gap-1.5"><span className={`h-1.5 w-1.5 shrink-0 rounded-full ${session.state === 'working' ? 'bg-info' : session.state === 'waiting' ? 'bg-[hsl(var(--warning))]' : 'bg-muted-foreground/40'}`} /><span className="truncate">{session.title}</span>{busy === session.session_id && <Loader2 className="h-3 w-3 animate-spin" />}</span>
            <span className="block truncate text-xs text-muted-foreground">{session.tab ? 'In a project · opens there' : session.folder_here && !project ? `Adds ${session.folder?.split('/').pop()} as a project` : project ? `Goes into ${project.name}` : 'Not in a project yet'}</span>
          </button>
          <a href={session.url} target="_blank" rel="noreferrer" aria-label="Open on claude.ai" title="Open on claude.ai" className="shrink-0 rounded p-1 text-muted-foreground hover:text-foreground"><ExternalLink className="h-3.5 w-3.5" /></a>
        </div>)}
      </div>
      {error && <p role="alert" className="border-t border-border px-4 py-2 text-xs text-destructive">{error}</p>}
    </div>
  </div>
}
