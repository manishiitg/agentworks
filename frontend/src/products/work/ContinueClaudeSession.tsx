import { useEffect, useState } from 'react'
import { ExternalLink, Loader2, X } from 'lucide-react'
import api, { agentApi } from '../../services/api'
import { openAppProduct } from '../../utils/appNavigation'
import { ClaudeSessionOriginBadge, describeClaudeSessionOrigin, type ClaudeSessionView } from '../../components/workspace/SidebarClaudeSessions'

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

export type ContinueClaudeProject = { id: string; name: string; connectionId?: string; machineName?: string }

function choiceKey(project: { id: string; connectionId?: string }) {
  return project.connectionId ? `${project.connectionId}::${project.id}` : project.id
}

/** "Continue a Claude Code session…" (owner, 15 Dec; SSH machine projects added #8767): pick a session, then the
 * project it continues in (on this Mac or a connected SSH machine); or its own folder as a new project. */
export function ContinueClaudeSessionSheet({ sessions, project, projects = [], onClose }: { sessions: ClaudeSessionView[]; project?: ContinueClaudeProject; projects?: ContinueClaudeProject[]; onClose: () => void }) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [chosen, setChosen] = useState<string | null>(null)
  const [into, setInto] = useState('')
  const projectKey = project ? choiceKey(project) : ''
  const choices = [
    ...(project ? [project] : []),
    ...projects.filter(p => choiceKey(p) !== projectKey),
  ]
  const hasSSHChoices = choices.some(p => Boolean(p.connectionId))
  const labelOf = (p: ContinueClaudeProject) => (hasSSHChoices ? `${p.name} (${p.machineName || 'This Mac'})` : p.name)
  const nameOf = (id: string, connId?: string) => {
    const match = choices.find(p => p.id === id && (!connId || p.connectionId === connId)) || choices.find(p => p.id === id)
    return match ? labelOf(match) : undefined
  }
  const open = (projectId: string, tab?: string) => {
    openAppProduct({ surface: 'work', id: projectId, ...(tab ? { agent: tab } : {}) })
    onClose()
  }
  const choose = (session: ClaudeSessionView) => {
    setError(null)
    setChosen(chosen === session.session_id ? null : session.session_id)
    setInto(session.tab ? choiceKey({ id: session.project_id, connectionId: session.connection_id }) : projectKey)
  }
  const continueIn = async (session: ClaudeSessionView, target: 'folder' | string) => {
    const currentKey = choiceKey({ id: session.project_id, connectionId: session.connection_id })
    if (target === currentKey && session.tab) { open(session.project_id, session.tab); return }
    setBusy(true)
    setError(null)
    try {
      let projectId = target
      let connectionId: string | undefined
      if (target === 'folder' && session.folder) {
        projectId = (await agentApi.createProductProject('work', { name: '', purpose: '', root_path: session.folder }, 'local')).id
      } else {
        const picked = choices.find(p => choiceKey(p) === target)
        if (picked) {
          projectId = picked.id
          connectionId = picked.connectionId
        } else if (target.includes('::')) {
          const [conn, pid] = target.split('::')
          connectionId = conn || undefined
          projectId = pid || target
        }
      }
      const { data } = await api.post<{ sessions: ClaudeSessionView[] }>(
        PATH,
        {
          session_id: session.session_id,
          project_id: projectId,
          ...(connectionId ? { connection_id: connectionId } : {}),
        },
        { connection: 'local' },
      )
      window.dispatchEvent(new CustomEvent('crew-agents-refresh', { detail: { projectId } }))
      open(projectId, data.sessions?.find(s => s.session_id === session.session_id)?.tab)
    } catch (cause) {
      setError(errorText(cause, 'Could not continue this session there. Try again.'))
    } finally {
      setBusy(false)
    }
  }
  return <div role="dialog" aria-modal="true" aria-label="Continue a Claude Code session" className="fixed inset-0 z-50 grid place-items-center bg-background/70 p-4 backdrop-blur-sm" onMouseDown={event => { if (event.target === event.currentTarget && !busy) onClose() }}>
    <div className="flex max-h-[80vh] w-full max-w-md flex-col overflow-hidden rounded-xl border border-border bg-popover text-popover-foreground shadow-xl">
      <div className="flex items-start gap-2 px-4 pb-2.5 pt-4">
        <div className="min-w-0 flex-1">
          <b>Continue a Claude Code session</b>
          <p className="mt-0.5 text-xs text-muted-foreground">Pick a session, then the project it continues in (on this Mac or an SSH machine). It stays in sync with Claude Code and the Claude app.</p>
        </div>
        <button type="button" aria-label="Close" onClick={onClose} className="rounded p-1 text-muted-foreground hover:bg-muted hover:text-foreground"><X className="h-3.5 w-3.5" /></button>
      </div>
      <div className="min-h-0 flex-1 overflow-y-auto border-t border-border p-1">
        {sessions.map(session => {
          const originInfo = describeClaudeSessionOrigin(session)
          return <div key={session.session_id} className={`rounded-lg ${chosen === session.session_id ? 'bg-muted/60' : ''}`}>
          <div className="flex items-center gap-2 rounded-lg px-3 py-2 hover:bg-muted">
            <button type="button" disabled={busy} onClick={() => choose(session)} className="min-w-0 flex-1 text-left text-sm disabled:opacity-60">
              <span className="flex items-center gap-1.5">
                <span className={`h-1.5 w-1.5 shrink-0 rounded-full ${session.state === 'working' ? 'bg-info' : session.state === 'waiting' ? 'bg-[hsl(var(--warning))]' : 'bg-muted-foreground/40'}`} />
                <span className="truncate">{session.title}</span>
                <ClaudeSessionOriginBadge session={session} />
              </span>
              <span className="block truncate text-xs text-muted-foreground">
                {session.tab
                  ? `In ${nameOf(session.project_id, session.connection_id) || (session.machine_name ? `project (${session.machine_name})` : 'a project')}`
                  : session.host_name
                    ? `On ${session.host_name}${originInfo.surfaceLabel ? ` · ${originInfo.surfaceLabel}` : ''} · Not in a project yet`
                    : originInfo.kind !== 'claude'
                      ? `${originInfo.label} · Not in a project yet`
                      : 'Not in a project yet'}
              </span>
            </button>
            <a href={session.url} target="_blank" rel="noreferrer" aria-label="Open on claude.ai" title="Open on claude.ai" className="shrink-0 rounded p-1 text-muted-foreground hover:text-foreground"><ExternalLink className="h-3.5 w-3.5" /></a>
          </div>
          {chosen === session.session_id && <div className="space-y-2 px-3 pb-3 pt-1 text-xs">
            <label className="flex items-center gap-2 text-muted-foreground">
              <span className="shrink-0">Continue in</span>
              <select value={into} disabled={busy} onChange={event => setInto(event.target.value)} className="h-7 min-w-0 flex-1 rounded-md border border-border bg-background px-1.5 text-xs text-foreground">
                <option value="" disabled>Choose a project…</option>
                {session.tab && !nameOf(session.project_id, session.connection_id) && (
                  <option value={choiceKey({ id: session.project_id, connectionId: session.connection_id })}>Its current project</option>
                )}
                {choices.map(p => {
                  const key = choiceKey(p)
                  const isCurrent = p.id === session.project_id && (p.connectionId || '') === (session.connection_id || '') && Boolean(session.tab)
                  return <option key={key} value={key}>{labelOf(p)}{isCurrent ? ' (where it is now)' : ''}</option>
                })}
                {session.folder_here && session.folder && <option value="folder">{session.folder.split('/').pop()} as a new project</option>}
              </select>
              <button type="button" disabled={busy || !into} onClick={() => void continueIn(session, into)} className="inline-flex shrink-0 items-center gap-1.5 rounded-md bg-primary px-2.5 py-1 font-medium text-primary-foreground disabled:opacity-50">{busy && <Loader2 className="h-3 w-3 animate-spin" />}Open</button>
            </label>
          </div>}
        </div>
        })}
      </div>
      {error && <p role="alert" className="border-t border-border px-4 py-2 text-xs text-destructive">{error}</p>}
    </div>
  </div>
}
