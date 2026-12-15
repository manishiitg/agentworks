import { useEffect, useState } from 'react'
import { X } from 'lucide-react'
import api from '../../services/api'
import { openAppProduct } from '../../utils/appNavigation'
import type { ClaudeSessionView } from '../../components/workspace/SidebarClaudeSessions'

const SEEN_KEY = 'agentworks-claude-sessions-card-seen'

function seen(): boolean {
  try { return localStorage.getItem(SEEN_KEY) === '1' } catch { return false }
}

/** The day-1 card (#8241, owner decision D): a Claude Code user's sessions are already here. Shown once on New, while
 * the server lists recent sessions; the server decides which sessions count and where each one sits. */
export function ClaudeSessionsCard() {
  const [sessions, setSessions] = useState<ClaudeSessionView[] | null>(null)
  const [hidden, setHidden] = useState(seen)
  useEffect(() => {
    if (hidden) return
    const abort = new AbortController()
    void api.get<{ sessions: ClaudeSessionView[] }>('/api/agent-profiles/work/claude-sessions', { connection: 'local', signal: abort.signal })
      .then(({ data }) => { if (!abort.signal.aborted) setSessions(data.sessions || []) })
      .catch(() => { if (!abort.signal.aborted) setSessions([]) })
    return () => abort.abort()
  }, [hidden])
  if (hidden || !sessions?.length) return null
  const done = () => {
    try { localStorage.setItem(SEEN_KEY, '1') } catch { /* shown again next time */ }
    setHidden(true)
  }
  const inProjects = sessions.filter(s => s.tab).length
  const latest = sessions[0]
  const open = () => {
    if (latest.tab) openAppProduct({ surface: 'work', id: latest.project_id, agent: latest.tab })
    else window.open(latest.url, '_blank', 'noreferrer')
    done()
  }
  return <div data-testid="claude-sessions-card" className="w-full max-w-2xl rounded-xl border border-border bg-card p-4 shadow-sm">
    <div className="flex items-start gap-3">
      <div className="min-w-0 flex-1">
        <p className="text-sm font-medium text-foreground">Your Claude Code sessions are here</p>
        <p className="mt-0.5 text-xs text-muted-foreground">
          Keep using Claude Code and the Claude app; everything stays in sync.{' '}
          {inProjects > 0 ? `${inProjects} recent ${inProjects === 1 ? 'session is' : 'sessions are'} in your projects` : `${sessions.length} recent ${sessions.length === 1 ? 'session' : 'sessions'}`}
          {sessions.length > inProjects && inProjects > 0 ? `, ${sessions.length - inProjects} under From Claude Code.` : '.'}
        </p>
        <button type="button" onClick={open} className="mt-2.5 rounded-md bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground hover:bg-primary/90">Open the latest</button>
      </div>
      <button type="button" aria-label="Close" onClick={done} className="rounded p-1 text-muted-foreground hover:bg-muted hover:text-foreground"><X className="h-3.5 w-3.5" /></button>
    </div>
  </div>
}
