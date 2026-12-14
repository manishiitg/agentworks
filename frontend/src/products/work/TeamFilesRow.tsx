import { FolderSync, ListChecks } from 'lucide-react'
import { useLocalSync } from './teamLocalSync'
import { openCrewAccess, openCrewFilesFolder } from './MacSharedAgents'
import type { TeamTabSync, TeamTarget } from './teamApi'

/** Compact Team utility row inside the right panel's Team section (#5712): combines Team files and Team kit on one
 * inline row so both collapse with Team and stay compact regardless of team size. */
export function TeamFilesRow({ projectId, target, sync, enabled, folder, setupsToDo }: { projectId: string; target?: TeamTarget; sync?: TeamTabSync; enabled: boolean; folder?: string; setupsToDo?: number }) {
  const onMac = !!target?.connection
  const local = useLocalSync(target, enabled && onMac)
  const state = enabled
    ? (onMac
      ? local && { line: local.line || '', word: local.state, stale: local.stale, problem: !!local.problem, attention: !!local.attention, progress: local.progress || undefined }
      : sync && { line: sync.line, word: sync.state, stale: sync.stale, problem: !!sync.problem, attention: !!sync.attention, progress: sync.progress })
    : undefined
  const hasFiles = enabled && (onMac || Boolean(state))
  const hasKit = (setupsToDo ?? 0) > 0
  if (!hasFiles && !hasKit) return null

  const tone = !state ? 'text-muted-foreground' : state.problem ? 'text-destructive' : state.attention ? 'text-amber-600 dark:text-amber-400' : state.progress ? 'text-primary' : 'text-emerald-600 dark:text-emerald-400'
  const word = !state ? 'Checking…' : state.stale || state.word || (state.problem ? 'Stopped' : state.attention ? 'Needs a look' : state.progress ? 'Syncing' : 'Synced')
  const changed = sync?.changed_by ? `Changed by ${sync.changed_by}${sync.changed_ago ? ` · ${sync.changed_ago}` : ''}` : ''
  const statusLine = [sync?.size, word].filter(Boolean).join(' · ')
  const hint = [statusLine, state?.line, changed].filter(Boolean).join('\n') || 'Checking…'
  const warn = !!state && (state.problem || state.attention || !!state.stale)
  const openSync = () => openCrewAccess(projectId, '', 'team', 'sync')
  const openFiles = () => (folder && !warn ? openCrewFilesFolder(projectId, folder) : openSync())
  const openKit = () => {
    console.info('[TEAM_SETUP]', { event: 'open', project: projectId })
    openCrewAccess(projectId, '', 'team', 'onboarding')
  }

  const pillClass = 'flex min-h-7 items-center gap-1.5 rounded-md border border-border/60 bg-card/60 px-2 py-1 text-[11px] text-foreground/85 hover:bg-muted/60 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'

  if (hasFiles && hasKit) {
    const compactDetail = warn || state?.progress ? word : (sync?.size || word)
    const detailTone = warn ? (state?.problem ? 'text-destructive' : 'text-amber-600 dark:text-amber-400') : state?.progress ? 'text-primary' : 'text-muted-foreground'
    return <section aria-label="Team files and kit" className="flex w-full min-w-0 items-center gap-1.5">
      <button type="button" onClick={openFiles} aria-label="Team files" title={folder && !warn ? `Open ${folder}/ in Files\n${hint}` : hint} className={`${pillClass} min-w-0 flex-1 text-left`}>
        <span aria-hidden="true" className="relative inline-flex h-3.5 w-3.5 shrink-0">
          <FolderSync className="h-3.5 w-3.5 text-muted-foreground" />
          <span className={`absolute -bottom-0.5 -right-0.5 text-[7px] leading-none ${tone}`}>{state?.progress ? (state.progress.direction === 'upload' ? '↑' : '↓') : '●'}</span>
        </span>
        <span className="shrink-0 font-medium">Files</span>
        <span role="status" className={`min-w-0 truncate text-[10px] ${detailTone}`}>{compactDetail}</span>
      </button>
      <button type="button" onClick={openKit} aria-label={`Team kit · ${setupsToDo} to do`} title={`Open Team kit (${setupsToDo} to do)`} className={`${pillClass} shrink-0 text-left`}>
        <ListChecks aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
        <span className="font-medium">Kit</span>
        <span className="rounded-full bg-amber-500/15 px-1.5 py-px text-[10px] font-medium leading-none text-amber-700 dark:text-amber-300">{setupsToDo} to do</span>
      </button>
    </section>
  }

  if (hasKit) {
    return <section aria-label="Team kit">
      <button type="button" onClick={openKit} title={`Open Team kit (${setupsToDo} to do)`} className={`${pillClass} w-full min-w-0 text-left`}>
        <ListChecks aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
        <span className="min-w-0 flex-1 truncate font-medium">Team kit</span>
        <span className="shrink-0 rounded-full bg-amber-500/15 px-1.5 py-px text-[10px] font-medium leading-none text-amber-700 dark:text-amber-300">{setupsToDo} to do</span>
      </button>
    </section>
  }

  return <section aria-label="Team files">
    <div className="flex min-h-7 w-full min-w-0 items-center gap-1 rounded-md border border-border/60 bg-card/60 text-[11px] text-foreground/85">
      <button type="button" onClick={openFiles} title={folder && !warn ? `Open ${folder}/ in Files` : hint} className="flex min-h-7 min-w-0 flex-1 items-center gap-1.5 rounded-l-md px-2 py-1 text-left hover:bg-muted/60 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
        <span aria-hidden="true" className="relative inline-flex h-3.5 w-3.5 shrink-0">
          <FolderSync className="h-3.5 w-3.5 text-muted-foreground" />
          <span className={`absolute -bottom-0.5 -right-0.5 text-[7px] leading-none ${tone}`}>{state?.progress ? (state.progress.direction === 'upload' ? '↑' : '↓') : '●'}</span>
        </span>
        <span className="truncate font-medium">Team files</span>
      </button>
      <button type="button" role="status" onClick={openSync} title={hint} className="max-w-[55%] shrink-0 truncate rounded-r-md px-2 py-1 text-right text-[10px] text-muted-foreground hover:bg-muted/60 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
        {sync?.size && <>{sync.size} · </>}<span className={warn ? (state?.problem ? 'text-destructive' : 'text-amber-600 dark:text-amber-400') : state?.progress ? 'text-primary' : undefined}>{word}</span>
      </button>
    </div>
  </section>
}
