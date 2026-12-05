import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { ExternalLink, Loader2, Play, RefreshCw, Settings2, Square, Terminal, Trash2, Wrench, X } from 'lucide-react'
import {
  WORKTREE_JOBS_CHANGED_EVENT,
  gitActionError,
  requestOpenDevPreview,
  workspaceGitApi,
  worktreeAddPrompt,
  type WorktreeJob,
  type WorktreeOp,
  type WorktreeScripts as Scripts,
} from '../../services/workspaceGit'
import { useChatStore } from '../../stores/useChatStore'
import { WorktreeLogDrawer, jobStatusDotClass, latestJobsByName } from './WorktreeLogDrawer'
import { isLocalPreviewWorkspace } from './previewEnvironment'

type Pending = { op: WorktreeOp; name?: string; label: string }

const hintKey = (repository: string) => `agentworks:worktree-hint-hidden:${repository}`

export const WORKTREE_SAMPLE_CONFIG = `{
  "setup": ["npm install"],
  "actions": {
    "dev": { "command": "npm run dev -- --port $PORT", "background": true },
    "test": "npm test"
  },
  "teardown": ["rm -rf .vite"]
}`

function statusErrorMessage(err: unknown): string {
  const gitMsg = gitActionError(err)
  if (gitMsg && gitMsg !== 'Git could not do that.') return gitMsg
  if (err instanceof Error && err.message) return err.message
  return 'Could not load repo setup commands.'
}

/** Puts a message in the chat on screen for the person to edit and send. */
export async function draftInActiveChat(message: string): Promise<unknown> {
  const tabId = useChatStore.getState().activeTabId
  if (!tabId) return
  const { openWorkspacePaneChatWithDraft } = await import('../../utils/workspacePaneChat')
  return openWorkspacePaneChatWithDraft({ tabId, message })
}

/** On a copy whose repository lists no setup commands: what the feature is, and Add asks the agent to write them. */
function WorktreeHint({ repository, className = 'mx-2 mb-2' }: { repository: string; className?: string }) {
  const [hidden, setHidden] = useState(() => {
    try { return window.localStorage.getItem(hintKey(repository)) === '1' } catch { return false }
  })
  const [explain, setExplain] = useState(false)
  if (hidden) return null
  const link = 'text-primary underline-offset-2 hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'
  return <div className={`${className} text-[11px] text-muted-foreground`} data-testid="worktree-hint">
    <div className="flex items-center gap-1.5">
      <Settings2 className="h-3 w-3 shrink-0" aria-hidden="true" />
      <span>No setup commands for copies.</span>
      <button type="button" className={link} onClick={() => void draftInActiveChat(worktreeAddPrompt(repository))}>Add</button>
      <span aria-hidden="true">·</span>
      <button type="button" className={link} aria-expanded={explain} onClick={() => setExplain(open => !open)}>What's this?</button>
      <button type="button" className="ml-auto rounded p-0.5 hover:bg-muted hover:text-foreground" aria-label={`Don't show for ${repository}`} title="Don't show for this repository"
        onClick={() => { setHidden(true); try { window.localStorage.setItem(hintKey(repository), '1') } catch { /* Optional viewer preference. */ } }}><X className="h-3 w-3" /></button>
    </div>
    {explain && <p className="mt-1 pl-4">A repository can list the commands that set up an agent's copy (its own worktree), run its app and checks, and remove it. They run only after you approve them. Add asks the agent to write them from the repository's instructions.</p>}
  </div>
}

const button = 'inline-flex items-center gap-1 rounded-md border border-border bg-background px-2 py-0.5 text-[11px] hover:bg-muted disabled:opacity-50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'

/**
 * Set up, Run, Stop, live logs, in-app Preview link, and Finish for a repository checkout whose main branch
 * lists commands in .agentworks/worktree.json (#4749, #4869, #4926). On the main checkout, only actions run
 * (Set up and Finish stay worktree-only). When `showWhenEmpty` is true (e.g. opened via "Setup & actions" or
 * Preview), explicitly distinguishes loading, API errors (with Retry), and missing .agentworks/worktree.json.
 */
export function WorktreeScripts({
  workspacePath,
  repo,
  tabId,
  onChanged,
  onOpenPreview,
  onOpenPreviewTab,
  worktreeLabel,
  repoPicker,
  showWhenEmpty = false,
  className = 'mx-2 mb-2',
}: {
  workspacePath: string
  repo: string
  tabId?: string
  onChanged?: () => void
  onOpenPreview?: (job: WorktreeJob) => void
  onOpenPreviewTab?: () => void
  worktreeLabel?: string
  repoPicker?: ReactNode
  showWhenEmpty?: boolean
  className?: string
}) {
  const [scripts, setScripts] = useState<Scripts | null>(null)
  const [loadState, setLoadState] = useState<'loading' | 'ready' | 'error'>('loading')
  const [loadError, setLoadError] = useState('')
  const [busy, setBusy] = useState('')
  const [error, setError] = useState('')
  const [output, setOutput] = useState('')
  const [review, setReview] = useState<Pending | null>(null)
  const [confirmFinish, setConfirmFinish] = useState(false)
  const [logsOpen, setLogsOpen] = useState(false)
  const [selectedLogJob, setSelectedLogJob] = useState<string | undefined>(undefined)
  const [showExample, setShowExample] = useState(false)

  const loadSeqRef = useRef(0)
  const loadInFlightRef = useRef(false)
  const load = useCallback(async (showSpinner = false) => {
    if (!showSpinner && loadInFlightRef.current) return
    const seq = ++loadSeqRef.current
    loadInFlightRef.current = true
    if (showSpinner) setLoadState('loading')
    try {
      const next = await workspaceGitApi.worktreeStatus(workspacePath, repo)
      if (loadSeqRef.current !== seq) return
      setScripts(next)
      setLoadError('')
      setLoadState('ready')
    } catch (err) {
      if (loadSeqRef.current !== seq) return
      setScripts(null)
      setLoadError(statusErrorMessage(err))
      setLoadState('error')
    } finally {
      if (loadSeqRef.current === seq) loadInFlightRef.current = false
    }
  }, [workspacePath, repo])

  useEffect(() => {
    void load(true)
    return () => { loadSeqRef.current += 1; loadInFlightRef.current = false }
  }, [load])
  useEffect(() => {
    const onJobsChanged = () => { void load(false) }
    window.addEventListener(WORKTREE_JOBS_CHANGED_EVENT, onJobsChanged)
    return () => window.removeEventListener(WORKTREE_JOBS_CHANGED_EVENT, onJobsChanged)
  }, [load])

  const allJobs = scripts?.jobs ?? []
  const dedupedJobs = useMemo(() => latestJobsByName(allJobs), [allJobs])
  const running = useMemo(() => allJobs.filter(job => job.state === 'running'), [allJobs])

  useEffect(() => {
    if (!running.length) return
    const timer = window.setInterval(() => { if (!document.hidden) void load(false) }, 3000)
    return () => window.clearInterval(timer)
  }, [running.length, load])

  if (loadState === 'loading') {
    if (!showWhenEmpty) return null
    return (
      <div className={`${className} flex items-center gap-2 rounded-md border border-border bg-muted/30 px-2.5 py-2 text-[11px] text-muted-foreground`} data-testid="worktree-scripts-loading">
        <Loader2 className="h-3 w-3 animate-spin text-primary" aria-hidden="true" />
        <span>Checking repo actions and worktree setup…</span>
      </div>
    )
  }

  if (loadState === 'error') {
    if (!showWhenEmpty) return null
    return (
      <div className={`${className} space-y-1.5 rounded-md border border-destructive/40 bg-destructive/10 px-2.5 py-2 text-[11px]`} role="alert" data-testid="worktree-scripts-error">
        <div className="flex flex-wrap items-center gap-1.5">
          <span className="font-semibold text-foreground">Could not load repo actions</span>
          <span className="rounded-full bg-destructive/15 px-1.5 text-[10px] font-semibold text-destructive">API error</span>
          {repoPicker}
        </div>
        <p className="text-foreground/90">{loadError}</p>
        <div className="flex items-center gap-1.5">
          <button type="button" onClick={() => void load(true)} className="inline-flex items-center gap-1 rounded-md bg-primary px-2 py-0.5 text-[11px] font-medium text-primary-foreground hover:bg-primary/90">
            <RefreshCw className="h-3 w-3" aria-hidden="true" />Retry
          </button>
        </div>
      </div>
    )
  }

  if (!scripts) return null

  const isMain = Boolean(scripts.is_main)
  const actions = scripts.action_list ?? []
  const missingConfig = scripts.file === 'none' || (isMain && actions.length === 0)

  if (missingConfig) {
    if (!showWhenEmpty) {
      if (scripts.file === 'none' && !isMain && scripts.repository) {
        return <WorktreeHint repository={scripts.repository} className={className} />
      }
      return null
    }
    const repoPromptTarget = scripts.repository || repo || 'this repository'
    return (
      <div className={`${className} space-y-1.5 rounded-md border border-border bg-muted/30 px-2.5 py-2 text-[11px]`} data-testid="worktree-setup-empty">
        <div className="flex flex-wrap items-center gap-1.5">
          <Wrench className="h-3 w-3 shrink-0 text-muted-foreground" aria-hidden="true" />
          <span className="font-medium text-foreground">Repo actions &amp; worktree setup</span>
          {repoPicker ?? (repoPromptTarget && <span className="rounded-full bg-muted px-1.5 py-0.5 text-[10px] text-muted-foreground">{repoPromptTarget}</span>)}
          <span className="rounded-full bg-muted px-1.5 py-0.5 text-[10px] text-muted-foreground">
            {scripts.file === 'none' ? 'No .agentworks/worktree.json yet' : 'No main-checkout actions'}
          </span>
        </div>
        <p className="text-muted-foreground">
          Define reusable commands (like <code className="rounded bg-muted px-1">dev</code>, <code className="rounded bg-muted px-1">test</code>, and worktree <code className="rounded bg-muted px-1">setup</code>/<code className="rounded bg-muted px-1">teardown</code>) in <code className="rounded bg-muted px-1">.agentworks/worktree.json</code> so you can start dev servers and prepare agent worktrees in one click. Nothing runs until you approve the commands.
        </p>
        <div className="flex flex-wrap items-center gap-1.5">
          <button
            type="button"
            onClick={() => void draftInActiveChat(worktreeAddPrompt(repoPromptTarget))}
            className="inline-flex items-center gap-1 rounded-md bg-primary px-2 py-0.5 text-[11px] font-medium text-primary-foreground hover:bg-primary/90 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            Ask agent to set up
          </button>
          <button type="button" aria-expanded={showExample} onClick={() => setShowExample(open => !open)} className={button}>
            {showExample ? 'Hide example' : 'View example'}
          </button>
          {onOpenPreviewTab && (
            <button type="button" onClick={onOpenPreviewTab} className={button}>
              Open Preview tab
            </button>
          )}
        </div>
        {showExample && (
          <pre className="overflow-x-auto rounded border border-border bg-background p-2 font-mono text-[11px] text-foreground">{WORKTREE_SAMPLE_CONFIG}</pre>
        )}
      </div>
    )
  }

  const approved = scripts.approval?.startsWith('approved')
  const act = async (pending: Pending, approveHash?: string) => {
    setBusy(pending.label)
    setError('')
    try {
      const result = await workspaceGitApi.worktree(workspacePath, repo, pending.op, { name: pending.name, approveHash })
      if (result.status === 'needs_approval') {
        setReview(pending)
        return
      }
      setReview(null)
      setOutput(result.state === 'failed' ? result.output || '' : '')
      if (result.state === 'failed') {
        setSelectedLogJob(pending.name || (pending.op === 'worktree_setup' ? 'setup' : undefined))
        setLogsOpen(true)
      }
      if (result.message && result.status !== 'removed') setError(result.message)
      if (result.status === 'removed') onChanged?.()
      await load(false)
    } catch (err) {
      setError(gitActionError(err))
    } finally {
      setBusy('')
    }
  }
  const start = (pending: Pending) => approved ? void act(pending) : setReview(pending)
  const runningJob = (name: string) => running.find(job => job.name === name)
  const failedJob = dedupedJobs.find(job => job.state === 'failed')

  const openPreviewFor = (job: WorktreeJob) => {
    if (onOpenPreview) {
      onOpenPreview(job)
      return
    }
    requestOpenDevPreview({ repo, jobId: job.id })
  }

  const repoDisplayLabel = worktreeLabel || repo || scripts.repository || 'main'
  const isLocal = isLocalPreviewWorkspace(workspacePath)

  return <div className={`${className} overflow-hidden rounded-md border border-border bg-muted/30 text-[11px]`} data-testid="worktree-scripts">
    <div className="space-y-1.5 px-2 py-1.5">
      <div className="flex min-w-0 flex-wrap items-center gap-1.5">
        <Wrench className="h-3 w-3 shrink-0 text-muted-foreground" aria-hidden="true" />
        <span className="shrink-0 font-medium">{isMain ? 'Repo actions' : 'Repo setup'}</span>
        {repoPicker}
        {worktreeLabel && !repoPicker && <span className="min-w-0 truncate text-muted-foreground" title={worktreeLabel}>· {worktreeLabel}</span>}
        <span className={`shrink-0 ${approved ? 'text-emerald-600 dark:text-emerald-400' : 'text-amber-600 dark:text-amber-400'}`}>
          {approved ? 'Approved on this computer' : scripts.approval === 'changed since approved' ? 'Changed since you approved' : 'Not approved'}
        </span>
      </div>
      <div className="flex flex-wrap items-center gap-1">
        {!isMain && scripts.has_setup && <button type="button" className={button} disabled={Boolean(busy) || Boolean(runningJob('setup'))} onClick={() => start({ op: 'worktree_setup', label: 'Set up' })}><Play className="h-3 w-3" aria-hidden="true" />{runningJob('setup') ? 'Setting up…' : 'Set up'}</button>}
        {actions.map(action => {
          const job = runningJob(action.name)
          return <span key={action.name} className="inline-flex items-center gap-1">
            {job
              ? <button type="button" className={button} disabled={Boolean(busy)} onClick={() => void act({ op: 'worktree_stop', name: action.name, label: `Stop ${action.name}` })}><Square className="h-3 w-3" aria-hidden="true" />Stop {action.name}</button>
              : <button type="button" className={button} disabled={Boolean(busy)} onClick={() => start({ op: 'worktree_run', name: action.name, label: action.name })}><Play className="h-3 w-3" aria-hidden="true" />{busy === action.name ? `${action.name}…` : action.name}</button>}
            {job?.url && <>
              <button
                type="button"
                onClick={() => openPreviewFor(job)}
                title={`Open ${job.url} in Preview tab`}
                className="inline-flex items-center gap-1 rounded-md border border-emerald-500/30 bg-emerald-500/10 px-1.5 py-0.5 font-mono text-[11px] font-medium text-emerald-700 hover:bg-emerald-500/20 dark:text-emerald-400"
              >
                <span className={`h-1.5 w-1.5 rounded-full ${jobStatusDotClass(job)}`} aria-hidden="true" />
                {job.url.replace(/^https?:\/\//, '')} · Preview
              </button>
              {isLocal && (
                <a
                  href={job.url}
                  target="_blank"
                  rel="noreferrer"
                  aria-label={`Open ${job.url} in browser`}
                  title={`Open ${job.url} in browser`}
                  className="inline-flex h-5 w-5 items-center justify-center rounded text-muted-foreground hover:bg-muted hover:text-foreground"
                >
                  <ExternalLink className="h-3 w-3" aria-hidden="true" />
                </a>
              )}
            </>}
          </span>
        })}
        {dedupedJobs.length > 0 && (
          <button
            type="button"
            aria-expanded={logsOpen}
            onClick={() => setLogsOpen(open => !open)}
            className={button}
          >
            <Terminal className="h-3 w-3" aria-hidden="true" />
            Logs
            {failedJob && <span className="rounded-full bg-destructive/15 px-1 text-[10px] font-semibold text-destructive">failed</span>}
          </button>
        )}
        {!isMain && <button type="button" className={`${button} ml-auto`} disabled={Boolean(busy)} onClick={() => setConfirmFinish(true)}><Trash2 className="h-3 w-3" aria-hidden="true" />Finish</button>}
      </div>
      {confirmFinish && !isMain && <div role="dialog" aria-label="Remove copy" className="space-y-1 rounded border border-border bg-background p-1.5">
        <p>Stop what runs, {scripts.has_teardown ? 'run the teardown commands, ' : ''}then remove this copy. A copy with uncommitted work is kept.</p>
        <div className="flex gap-1">
          <button type="button" className={button} onClick={() => { setConfirmFinish(false); scripts.has_teardown ? start({ op: 'worktree_finish', label: 'Finish' }) : void act({ op: 'worktree_finish', label: 'Finish' }) }}>Remove copy</button>
          <button type="button" className={button} onClick={() => setConfirmFinish(false)}>Cancel</button>
        </div>
      </div>}
      {review && <div role="dialog" aria-label="Approve repo setup commands" className="space-y-1 rounded border border-amber-500/40 bg-background p-1.5">
        <p>These commands run as you, on this computer{scripts.read_from ? ` (read from ${scripts.read_from})` : ''}. Approve them to {review.label.toLowerCase()}:</p>
        <pre className="max-h-48 overflow-auto whitespace-pre-wrap rounded bg-muted/60 p-1.5 font-mono text-[11px]">{scripts.commands}</pre>
        <div className="flex gap-1">
          <button type="button" className={button} disabled={Boolean(busy) || !scripts.hash} onClick={() => void act(review, scripts.hash)}>Approve and run</button>
          <button type="button" className={button} onClick={() => setReview(null)}>Cancel</button>
        </div>
      </div>}
      {error && <p role="alert" className="text-destructive">{error}</p>}
      {output && !logsOpen && dedupedJobs.length === 0 && <pre className="max-h-32 overflow-auto whitespace-pre-wrap rounded bg-muted/60 p-1.5 font-mono">{output}</pre>}
    </div>
    {logsOpen && dedupedJobs.length > 0 && (
      <WorktreeLogDrawer
        workspacePath={workspacePath}
        repo={repo}
        repoLabel={repoDisplayLabel}
        jobs={dedupedJobs}
        selectedJobName={selectedLogJob}
        onSelectJobName={setSelectedLogJob}
        tabId={tabId}
      />
    )}
  </div>
}
