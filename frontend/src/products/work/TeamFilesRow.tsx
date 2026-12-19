import { FolderSync } from 'lucide-react'
import { useLocalSync } from './teamLocalSync'
import { openCrewAccess } from './MacSharedAgents'
import type { TeamTabSync, TeamTarget } from './teamApi'

/** The Team panel's files row, only while the shared folder's sync needs someone (owner, 19 Dec: a row that always said
 * "Synced" had no use). The files themselves are in ⚙ › Files. */
export function TeamFilesRow({ projectId, target, sync }: { projectId: string; target?: TeamTarget; sync?: TeamTabSync }) {
  const onMac = !!target?.connection
  const local = useLocalSync(target, onMac)
  const state = onMac
    ? local && { line: local.line, word: local.state, stale: local.stale, problem: !!local.problem, attention: !!local.attention }
    : sync && { line: sync.line, word: sync.state, stale: sync.stale, problem: !!sync.problem, attention: !!sync.attention }
  if (!state || !(state.problem || state.attention || state.stale)) return null
  const word = state.stale || state.word || (state.problem ? 'Stopped' : 'Needs a look')
  return <section aria-label="Team files">
    <button type="button" onClick={() => openCrewAccess(projectId, '', 'team', 'sync')} title={state.line || word}
      className="flex min-h-7 w-full min-w-0 items-center gap-1.5 rounded-md border border-border/60 bg-card/60 px-2 py-1 text-left text-[11px] hover:bg-muted/60 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
      <FolderSync aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
      <span className="shrink-0 font-medium">Team files</span>
      <span role="status" className={`ml-auto min-w-0 truncate ${state.problem ? 'text-destructive' : 'text-warning'}`}>{word}</span>
    </button>
  </section>
}
