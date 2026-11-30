import { useCallback, useEffect, useMemo, useState } from 'react'
import { ChevronRight, GitBranch, Play, RefreshCw, Square, TriangleAlert, X } from 'lucide-react'
import { usePersistentTab } from '../../hooks/usePersistentTab'
import { WorkspaceContextRow } from './WorkspaceContextCard'
import { draftInActiveChat } from './WorktreeScripts'
import { WorktreeLogDrawer, jobStatusDotClass, latestJobsByName } from './WorktreeLogDrawer'
import {
  WORKTREE_JOBS_CHANGED_EVENT,
  gitActionError,
  requestOpenDevPreview,
  workspaceGitApi,
  worktreeAddPrompt,
  type ProjectWorktreeJob,
  type WorktreeRepo,
} from '../../services/workspaceGit'

const states = ['open', 'closed'] as const

export interface ParsedRepoAction {
  name: string
  background: boolean
  command: string
}

/**
 * Parses the "Actions:" block from worktreeConfig.text() returned in WorktreeRepo.commands:
 *   Actions:
 *     build: npm run build
 *     dev (keeps running): npm run dev
 */
export function parseWorktreeRepoActions(commands?: string): ParsedRepoAction[] {
  if (!commands) return []
  const out: ParsedRepoAction[] = []
  let inActions = false
  for (const rawLine of commands.split('\n')) {
    const trimmed = rawLine.trim()
    if (!trimmed) continue
    if (!rawLine.startsWith('  ')) {
      inActions = trimmed === 'Actions:'
      continue
    }
    if (!inActions) continue
    const sep = trimmed.indexOf(': ')
    if (sep <= 0) continue
    const rawName = trimmed.slice(0, sep).trim()
    const command = trimmed.slice(sep + 2).trim()
    if (!rawName || !command) continue
    const bgSuffix = ' (keeps running)'
    const background = rawName.endsWith(bgSuffix)
    const name = background ? rawName.slice(0, -bgSuffix.length).trim() : rawName
    if (name) out.push({ name, background, command })
  }
  return out
}

function isLocalFolderOnlyError(err: unknown): boolean {
  const status = (err as { response?: { status?: number } })?.response?.status
  const msg = gitActionError(err)
  return status === 403 && /folder on this computer/i.test(msg)
}

function shortHostPort(url?: string): string {
  if (!url) return ''
  try {
    const parsed = new URL(url)
    return parsed.port ? `:${parsed.port}` : parsed.host
  } catch {
    return url.replace(/^https?:\/\//, '')
  }
}

/**
 * Collapsible "Actions" row on the right panel's first page (directly under Git, GitHub #5090).
 * Surfaces .agentworks/worktree.json repo actions with one-click Run / Stop / Preview / Logs / Approve,
 * staying quiet ("Off", collapsed) when no repo has worktree.json yet.
 */
export function ProjectActionsRow({
  workspacePath,
  storageKey,
  enabled = true,
  nested = false,
  tabId,
  onOpenRepositories,
}: {
  workspacePath: string
  storageKey: string
  enabled?: boolean
  nested?: boolean
  tabId?: string
  onOpenRepositories?: () => void
}) {
  const [openState, setOpenState] = usePersistentTab(storageKey, 'open', states)
  const [emptyOpenState, setEmptyOpenState] = usePersistentTab(`${storageKey}:empty`, 'closed', states)
  const [repos, setRepos] = useState<WorktreeRepo[] | null>(null)
  const [jobs, setJobs] = useState<ProjectWorktreeJob[]>([])
  const [unsupported, setUnsupported] = useState(false)
  const [error, setError] = useState('')
  const [actionError, setActionError] = useState('')
  const [busyKey, setBusyKey] = useState('')
  const [reviewRepo, setReviewRepo] = useState<string | null>(null)
  const [expandedLog, setExpandedLog] = useState<{ repo: string; name: string } | null>(null)

  const load = useCallback(async () => {
    if (!enabled || !workspacePath) return
    try {
      const [nextRepos, nextJobs] = await Promise.all([
        workspaceGitApi.worktreeRepos(workspacePath),
        workspaceGitApi.worktreeJobs(workspacePath).catch(() => [] as ProjectWorktreeJob[]),
      ])
      setRepos(nextRepos)
      setJobs(nextJobs)
      setUnsupported(false)
      setError('')
    } catch (err) {
      if (isLocalFolderOnlyError(err)) {
        setUnsupported(true)
        setRepos([])
        setJobs([])
        setError('')
        return
      }
      setError(gitActionError(err))
    }
  }, [enabled, workspacePath])

  const loadJobsOnly = useCallback(async () => {
    if (!enabled || !workspacePath || unsupported) return
    try {
      setJobs(await workspaceGitApi.worktreeJobs(workspacePath))
    } catch {
      // Keep last known jobs on transient poll failure.
    }
  }, [enabled, workspacePath, unsupported])

  useEffect(() => {
    void load()
  }, [load])

  useEffect(() => {
    if (!enabled || !workspacePath || unsupported) return
    const onChanged = () => { void load() }
    window.addEventListener(WORKTREE_JOBS_CHANGED_EVENT, onChanged)
    window.addEventListener('focus', onChanged)
    return () => {
      window.removeEventListener(WORKTREE_JOBS_CHANGED_EVENT, onChanged)
      window.removeEventListener('focus', onChanged)
    }
  }, [enabled, workspacePath, unsupported, load])

  const hasRunningJob = useMemo(() => jobs.some(j => j.state === 'running'), [jobs])
  const hasBootingJob = useMemo(() => jobs.some(j => j.state === 'running' && j.ready === false), [jobs])

  useEffect(() => {
    if (!enabled || !workspacePath || unsupported || !hasRunningJob) return
    const intervalMs = hasBootingJob ? 3000 : 8000
    const timer = window.setInterval(() => {
      if (document.visibilityState !== 'hidden') void loadJobsOnly()
    }, intervalMs)
    return () => window.clearInterval(timer)
  }, [enabled, workspacePath, unsupported, hasRunningJob, hasBootingJob, loadJobsOnly])

  const parsedRepos = useMemo(
    () => (repos ?? []).map(repo => ({
      repo,
      actions: parseWorktreeRepoActions(repo.commands),
    })),
    [repos],
  )
  const configuredRepos = useMemo(
    () => parsedRepos.filter(item => item.repo.has_file),
    [parsedRepos],
  )
  const repoRoots = useMemo(() => new Set((repos ?? []).map(r => r.root)), [repos])
  const extraWorktreeJobs = useMemo(
    () => jobs.filter(j => !repoRoots.has(j.repo) && (j.state === 'running' || j.state === 'failed')),
    [jobs, repoRoots],
  )

  if (!enabled || unsupported) return null
  if (repos === null && !error) return null
  if (repos && repos.length === 0 && extraWorktreeJobs.length === 0 && !error) return null

  const totalActions = configuredRepos.reduce((sum, item) => sum + item.actions.length, 0)
  const unapprovedCount = configuredRepos.filter(item => item.repo.approval !== 'approved').length
  const runningJobs = jobs.filter(j => j.state === 'running')
  const isEmpty = configuredRepos.length === 0 && extraWorktreeJobs.length === 0
  const open = isEmpty ? emptyOpenState === 'open' : openState === 'open'
  const toggleOpen = () => {
    if (isEmpty) setEmptyOpenState(open ? 'closed' : 'open')
    else setOpenState(open ? 'closed' : 'open')
  }

  const jobsForRepo = (root: string) => latestJobsByName(jobs.filter(j => j.repo === root))

  const runAction = async (repoRoot: string, actionName: string, op: 'worktree_run' | 'worktree_stop') => {
    const key = `${repoRoot}:${actionName}`
    setBusyKey(key)
    setActionError('')
    try {
      const result = await workspaceGitApi.worktree(workspacePath, repoRoot, op, { name: actionName })
      if (result.status === 'needs_approval') {
        setReviewRepo(repoRoot)
        return
      }
      if (result.state === 'failed') {
        setExpandedLog({ repo: repoRoot, name: actionName })
      } else if (op === 'worktree_stop' && expandedLog?.repo === repoRoot && expandedLog?.name === actionName) {
        setExpandedLog(null)
      }
      if (result.message && result.state !== 'running') {
        setActionError(result.message)
      }
      await load()
    } catch (err) {
      setActionError(gitActionError(err))
    } finally {
      setBusyKey('')
    }
  }

  const approveRepo = async (repo: WorktreeRepo) => {
    if (!repo.hash) return
    setBusyKey(`approve:${repo.root}`)
    setActionError('')
    try {
      await workspaceGitApi.worktreeRepoAction(workspacePath, repo.root, 'worktree_approve', repo.hash)
      setReviewRepo(null)
      await load()
    } catch (err) {
      setActionError(gitActionError(err))
      await load()
    } finally {
      setBusyKey('')
    }
  }

  const detail = runningJobs.length > 0 ? (
    <span className="inline-flex items-center gap-1.5 font-medium text-emerald-600 dark:text-emerald-400">
      <span aria-hidden="true" className={`h-1.5 w-1.5 rounded-full ${hasBootingJob ? 'animate-pulse bg-amber-500' : 'bg-emerald-500'}`} />
      {runningJobs.length} running
    </span>
  ) : unapprovedCount > 0 ? (
    <span className="inline-flex items-center gap-1.5 font-medium text-amber-600 dark:text-amber-400">
      <span aria-hidden="true" className="h-1.5 w-1.5 rounded-full bg-amber-500" />
      Needs approval
    </span>
  ) : totalActions > 0 ? (
    <span>{totalActions} {totalActions === 1 ? 'action' : 'actions'}</span>
  ) : (
    <span>Off</span>
  )

  const singleRepo = (repos?.length ?? 0) === 1
  const unconfiguredCount = (repos?.length ?? 0) - configuredRepos.length

  return (
    <div data-testid="rm-project-actions" className={nested ? 'ml-3 mt-1' : undefined}>
      {nested ? (
        <button
          type="button"
          aria-expanded={open}
          title="Run approved repo actions (.agentworks/worktree.json) such as dev servers, builds, and checks."
          onClick={toggleOpen}
          className="flex w-full items-center justify-between gap-2 rounded-md border border-border bg-muted/40 px-2 py-1 text-[11px] text-muted-foreground hover:bg-muted/70 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          <span className="inline-flex items-center gap-1.5 font-medium text-foreground">
            <Play className="h-3 w-3 shrink-0 text-muted-foreground" aria-hidden="true" />
            Actions
          </span>
          <span className="inline-flex max-w-full items-center justify-end gap-1.5">
            {detail}
            <ChevronRight className={`h-3 w-3 shrink-0 transition-transform ${open ? 'rotate-90' : ''}`} aria-label={open ? 'Hide actions' : 'Show actions'} />
          </span>
        </button>
      ) : (
        <WorkspaceContextRow
          icon={Play}
          hint="Run approved repo actions (.agentworks/worktree.json) such as dev servers, builds, and checks."
          onClick={toggleOpen}
          detail={
            <span className="inline-flex max-w-full items-center justify-end gap-1.5">
              {detail}
              <ChevronRight className={`h-3 w-3 shrink-0 transition-transform ${open ? 'rotate-90' : ''}`} aria-label={open ? 'Hide actions' : 'Show actions'} />
            </span>
          }
        >
          Actions
        </WorkspaceContextRow>
      )}

      {open && (
        <div className={nested ? 'mt-1.5 space-y-1.5' : 'ml-3 mt-1 space-y-1.5'}>
          {error && (
            <div role="alert" className="rounded-md border border-destructive/30 bg-destructive/5 px-2.5 py-2 text-[11px] text-destructive">
              <p>{error}</p>
              <button
                type="button"
                onClick={() => void load()}
                className="mt-1 inline-flex items-center gap-1 font-medium text-foreground hover:underline"
              >
                <RefreshCw className="h-3 w-3" aria-hidden="true" />
                Retry
              </button>
            </div>
          )}

          {!error && isEmpty && (
            <div data-testid="rm-actions-empty" className="space-y-1.5 rounded-md border border-dashed border-border bg-muted/20 px-2.5 py-2 text-[11px] text-muted-foreground">
              <p>
                No <code className="rounded bg-muted px-1 font-mono text-[10px]">.agentworks/worktree.json</code> yet. Add reusable commands like <strong className="font-medium text-foreground">dev</strong>, <strong className="font-medium text-foreground">test</strong>, or <strong className="font-medium text-foreground">build</strong> to run them in one click.
              </p>
              <div className="flex flex-wrap items-center gap-1.5">
                <button
                  type="button"
                  data-testid="rm-actions-setup"
                  onClick={() => void draftInActiveChat(worktreeAddPrompt(repos?.[0]?.name || 'this repository'))}
                  className="rounded-md bg-primary px-2 py-0.5 text-[11px] font-medium text-primary-foreground hover:bg-primary/90 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                >
                  Ask agent to set up
                </button>
                {onOpenRepositories && (
                  <button
                    type="button"
                    onClick={onOpenRepositories}
                    className="rounded-md px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                  >
                    Settings
                  </button>
                )}
              </div>
            </div>
          )}

          {!error && !isEmpty && (
            <>
              {configuredRepos.map(({ repo, actions }) => {
                const repoJobs = jobsForRepo(repo.root)
                const approved = repo.approval === 'approved'
                const isReviewing = reviewRepo === repo.root
                const activeLog = expandedLog?.repo === repo.root ? expandedLog : null

                return (
                  <div
                    key={repo.root || 'root'}
                    data-testid={`rm-actions-repo-${repo.name}`}
                    className="space-y-1.5 rounded-md border border-border bg-muted/30 px-2 py-1.5 text-[11px]"
                  >
                    {!singleRepo && (
                      <div className="flex items-center justify-between gap-2">
                        <span className="inline-flex min-w-0 items-center gap-1 truncate font-medium text-foreground">
                          <GitBranch className="h-3 w-3 shrink-0 text-muted-foreground" aria-hidden="true" />
                          <span className="truncate">{repo.name}</span>
                        </span>
                        {!approved && (
                          <span className="shrink-0 text-[10px] font-medium text-amber-600 dark:text-amber-400">
                            {repo.approval === 'changed' ? 'Changed' : 'Not approved'}
                          </span>
                        )}
                      </div>
                    )}

                    {repo.error && <p className="text-[11px] text-destructive">{repo.error}</p>}

                    {!approved ? (
                      <div className="flex flex-wrap items-center gap-1">
                        <button
                          type="button"
                          data-testid={`rm-actions-approve-${repo.name}`}
                          onClick={() => setReviewRepo(current => current === repo.root ? null : repo.root)}
                          className="inline-flex items-center gap-1 rounded-md border border-amber-500/40 bg-amber-500/10 px-2 py-0.5 text-[11px] font-medium text-amber-700 hover:bg-amber-500/20 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring dark:text-amber-400"
                        >
                          <TriangleAlert className="h-3 w-3 shrink-0" aria-hidden="true" />
                          {repo.approval === 'changed'
                            ? 'Approve change'
                            : `Approve ${actions.length > 0 ? `${actions.length} ${actions.length === 1 ? 'action' : 'actions'}` : 'commands'}`}
                        </button>
                      </div>
                    ) : actions.length === 0 ? (
                      <p className="text-[11px] text-muted-foreground">Worktree setup only (no main actions)</p>
                    ) : (
                      <div className="flex flex-wrap items-center gap-1">
                        {actions.map(action => {
                          const key = `${repo.root}:${action.name}`
                          const job = repoJobs.find(j => j.name === action.name)
                          const isRunning = job?.state === 'running'
                          const isFailed = job?.state === 'failed'
                          const isBusy = busyKey === key
                          return (
                            <span key={action.name} className="inline-flex flex-wrap items-center gap-1">
                              {isRunning ? (
                                <button
                                  type="button"
                                  data-testid={`rm-action-stop-${repo.name}-${action.name}`}
                                  disabled={Boolean(busyKey)}
                                  onClick={() => void runAction(repo.root, action.name, 'worktree_stop')}
                                  title={`Stop ${action.name} (${action.command})`}
                                  className="inline-flex items-center gap-1 rounded-md border border-emerald-500/40 bg-emerald-500/10 px-2 py-0.5 text-[11px] font-medium text-emerald-700 hover:bg-emerald-500/20 disabled:opacity-50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring dark:text-emerald-400"
                                >
                                  <Square className="h-2.5 w-2.5 fill-current" aria-hidden="true" />
                                  {isBusy ? 'Stopping…' : action.name}
                                </button>
                              ) : isFailed ? (
                                <button
                                  type="button"
                                  data-testid={`rm-action-run-${repo.name}-${action.name}`}
                                  disabled={Boolean(busyKey)}
                                  onClick={() => void runAction(repo.root, action.name, 'worktree_run')}
                                  title={`Re-run ${action.name} (${action.command})`}
                                  className="inline-flex items-center gap-1 rounded-md border border-destructive/40 bg-destructive/10 px-2 py-0.5 text-[11px] font-medium text-destructive hover:bg-destructive/15 disabled:opacity-50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                                >
                                  <X className="h-3 w-3" aria-hidden="true" />
                                  {isBusy ? `${action.name}…` : action.name}
                                </button>
                              ) : (
                                <button
                                  type="button"
                                  data-testid={`rm-action-run-${repo.name}-${action.name}`}
                                  disabled={Boolean(busyKey)}
                                  onClick={() => void runAction(repo.root, action.name, 'worktree_run')}
                                  title={`Run ${action.command}`}
                                  className="inline-flex items-center gap-1 rounded-md border border-border bg-background px-2 py-0.5 text-[11px] font-medium text-foreground hover:bg-muted disabled:opacity-50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                                >
                                  <Play className="h-2.5 w-2.5 fill-current" aria-hidden="true" />
                                  {isBusy ? `${action.name}…` : action.name}
                                </button>
                              )}

                              {isRunning && job?.url && (
                                <button
                                  type="button"
                                  data-testid={`rm-action-preview-${repo.name}-${action.name}`}
                                  onClick={() => requestOpenDevPreview({ repo: repo.root, jobId: job.id })}
                                  title={`Open ${job.url} in Preview tab`}
                                  className="inline-flex items-center gap-1 rounded-md border border-primary/30 bg-primary/10 px-1.5 py-0.5 font-mono text-[10.5px] font-medium text-primary hover:bg-primary/15 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                                >
                                  <span className={`h-1.5 w-1.5 rounded-full ${jobStatusDotClass(job)}`} aria-hidden="true" />
                                  {shortHostPort(job.url)} · Preview
                                </button>
                              )}

                              {(isRunning || isFailed) && (
                                <button
                                  type="button"
                                  data-testid={`rm-action-logs-${repo.name}-${action.name}`}
                                  aria-expanded={activeLog?.name === action.name}
                                  onClick={() => setExpandedLog(current =>
                                    current?.repo === repo.root && current.name === action.name
                                      ? null
                                      : { repo: repo.root, name: action.name },
                                  )}
                                  className="rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                                >
                                  Logs
                                </button>
                              )}
                            </span>
                          )
                        })}
                      </div>
                    )}

                    {isReviewing && !approved && (
                      <div data-testid={`rm-actions-approval-card-${repo.name}`} className="space-y-1.5 rounded-md border border-amber-500/40 bg-amber-500/10 p-2">
                        <p className="font-medium text-foreground">
                          {repo.approval === 'changed'
                            ? `Commands changed since you approved. Approve ${repo.name} on this computer?`
                            : `Approve ${repo.name} commands on this computer?`}
                        </p>
                        {repo.commands && (
                          <pre className="max-h-36 overflow-auto whitespace-pre-wrap rounded border border-border bg-background p-1.5 font-mono text-[10.5px] text-foreground">
                            {repo.commands}
                          </pre>
                        )}
                        <div className="flex items-center gap-1.5">
                          <button
                            type="button"
                            data-testid={`rm-actions-confirm-approve-${repo.name}`}
                            disabled={Boolean(busyKey) || !repo.hash}
                            onClick={() => void approveRepo(repo)}
                            className="rounded-md bg-primary px-2 py-0.5 text-[11px] font-medium text-primary-foreground hover:bg-primary/90 disabled:opacity-50"
                          >
                            {busyKey === `approve:${repo.root}` ? 'Approving…' : 'Approve & enable'}
                          </button>
                          <button
                            type="button"
                            onClick={() => setReviewRepo(null)}
                            className="rounded-md px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground"
                          >
                            Cancel
                          </button>
                        </div>
                      </div>
                    )}

                    {activeLog && repoJobs.length > 0 && (
                      <div className="overflow-hidden rounded-md border border-border bg-background">
                        <WorktreeLogDrawer
                          workspacePath={workspacePath}
                          repo={repo.root}
                          repoLabel={repo.name}
                          jobs={repoJobs}
                          selectedJobName={activeLog.name}
                          onSelectJobName={name => setExpandedLog({ repo: repo.root, name })}
                          tabId={tabId}
                          previewUrl={repoJobs.find(j => j.name === activeLog.name)?.url}
                          compact
                          onClose={() => setExpandedLog(null)}
                        />
                      </div>
                    )}
                  </div>
                )
              })}

              {extraWorktreeJobs.length > 0 && (
                <div className="space-y-1.5 rounded-md border border-border bg-muted/30 px-2 py-1.5 text-[11px]">
                  <span className="block font-medium text-muted-foreground">Running in worktrees</span>
                  <div className="flex flex-wrap items-center gap-1">
                    {extraWorktreeJobs.map(job => (
                      <span key={job.id} className="inline-flex flex-wrap items-center gap-1">
                        {job.state === 'running' && (
                          <button
                            type="button"
                            disabled={Boolean(busyKey)}
                            onClick={() => void runAction(job.repo, job.name, 'worktree_stop')}
                            className="inline-flex items-center gap-1 rounded-md border border-emerald-500/40 bg-emerald-500/10 px-2 py-0.5 text-[11px] font-medium text-emerald-700 hover:bg-emerald-500/20 disabled:opacity-50 dark:text-emerald-400"
                          >
                            <Square className="h-2.5 w-2.5 fill-current" aria-hidden="true" />
                            {job.worktree_name}: {job.name}
                          </button>
                        )}
                        {job.state === 'running' && job.url && (
                          <button
                            type="button"
                            onClick={() => requestOpenDevPreview({ repo: job.repo, jobId: job.id })}
                            className="inline-flex items-center gap-1 rounded-md border border-primary/30 bg-primary/10 px-1.5 py-0.5 font-mono text-[10.5px] font-medium text-primary hover:bg-primary/15"
                          >
                            <span className={`h-1.5 w-1.5 rounded-full ${jobStatusDotClass(job)}`} aria-hidden="true" />
                            {shortHostPort(job.url)} · Preview
                          </button>
                        )}
                      </span>
                    ))}
                  </div>
                </div>
              )}

              {actionError && <p role="alert" className="px-1 text-[11px] text-destructive">{actionError}</p>}

              <div className="flex items-center justify-between gap-2 px-1 text-[11px] text-muted-foreground">
                <span className="truncate">
                  {unconfiguredCount > 0
                    ? `${unconfiguredCount} ${unconfiguredCount === 1 ? 'repo' : 'repos'} without actions`
                    : 'From .agentworks/worktree.json'}
                </span>
                {onOpenRepositories && (
                  <button
                    type="button"
                    data-testid="rm-actions-manage"
                    onClick={onOpenRepositories}
                    className="shrink-0 rounded px-1 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                  >
                    Manage
                  </button>
                )}
              </div>
            </>
          )}
        </div>
      )}
    </div>
  )
}
