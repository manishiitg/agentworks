import { useCallback, useEffect, useState } from 'react'
import { Play, Square, Trash2, Wrench } from 'lucide-react'
import { gitActionError, workspaceGitApi, type WorktreeOp, type WorktreeScripts as Scripts } from '../../services/workspaceGit'

type Pending = { op: WorktreeOp; name?: string; label: string }

const button = 'inline-flex items-center gap-1 rounded-md border border-border bg-background px-2 py-0.5 text-[11px] hover:bg-muted disabled:opacity-50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'

/**
 * Run, Stop and Finish for an agent's copy (git worktree) whose repository lists setup commands in
 * .agentworks/worktree.json (GitHub #4749). Nothing runs until the person approves the exact commands shown here
 * or in chat; a change to them asks again.
 */
export function WorktreeScripts({ workspacePath, repo, onChanged }: { workspacePath: string; repo: string; onChanged?: () => void }) {
  const [scripts, setScripts] = useState<Scripts | null>(null)
  const [busy, setBusy] = useState('')
  const [error, setError] = useState('')
  const [output, setOutput] = useState('')
  const [review, setReview] = useState<Pending | null>(null)
  const [confirmFinish, setConfirmFinish] = useState(false)

  const load = useCallback(async () => {
    try {
      setScripts(await workspaceGitApi.worktreeStatus(workspacePath, repo))
    } catch {
      setScripts(null) // No access or not a local project: the strip stays hidden.
    }
  }, [workspacePath, repo])
  useEffect(() => { void load() }, [load])
  const running = (scripts?.jobs ?? []).filter(job => job.state === 'running')
  useEffect(() => {
    if (!running.length) return
    const timer = window.setInterval(() => { void load() }, 5000)
    return () => window.clearInterval(timer)
  }, [running.length, load])

  if (!scripts || scripts.file === 'none') return null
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
      if (result.message && result.status !== 'removed') setError(result.message)
      if (result.status === 'removed') onChanged?.()
      await load()
    } catch (err) {
      setError(gitActionError(err))
    } finally {
      setBusy('')
    }
  }
  const start = (pending: Pending) => approved ? void act(pending) : setReview(pending)
  const runningJob = (name: string) => running.find(job => job.name === name)

  return <div className="mx-2 mb-2 space-y-1.5 rounded-md border border-border bg-muted/30 px-2 py-1.5 text-[11px]" data-testid="worktree-scripts">
    <div className="flex items-center gap-1.5">
      <Wrench className="h-3 w-3 shrink-0 text-muted-foreground" aria-hidden="true" />
      <span className="font-medium">Repo setup</span>
      <span className={approved ? 'text-emerald-600 dark:text-emerald-400' : 'text-amber-600 dark:text-amber-400'}>
        {approved ? 'Approved on this computer' : scripts.approval === 'changed since approved' ? 'Changed since you approved' : 'Not approved'}
      </span>
    </div>
    <div className="flex flex-wrap items-center gap-1">
      {scripts.has_setup && <button type="button" className={button} disabled={Boolean(busy) || Boolean(runningJob('setup'))} onClick={() => start({ op: 'worktree_setup', label: 'Set up' })}><Play className="h-3 w-3" aria-hidden="true" />{runningJob('setup') ? 'Setting up…' : 'Set up'}</button>}
      {(scripts.action_list ?? []).map(action => {
        const job = runningJob(action.name)
        return <span key={action.name} className="inline-flex items-center gap-1">
          {job
            ? <button type="button" className={button} disabled={Boolean(busy)} onClick={() => void act({ op: 'worktree_stop', name: action.name, label: `Stop ${action.name}` })}><Square className="h-3 w-3" aria-hidden="true" />Stop {action.name}</button>
            : <button type="button" className={button} disabled={Boolean(busy)} onClick={() => start({ op: 'worktree_run', name: action.name, label: action.name })}><Play className="h-3 w-3" aria-hidden="true" />{busy === action.name ? `${action.name}…` : action.name}</button>}
          {job?.url && <a href={job.url} target="_blank" rel="noreferrer" className="text-primary underline-offset-2 hover:underline">{job.url.replace('http://', '')}</a>}
        </span>
      })}
      <button type="button" className={`${button} ml-auto`} disabled={Boolean(busy)} onClick={() => setConfirmFinish(true)}><Trash2 className="h-3 w-3" aria-hidden="true" />Finish</button>
    </div>
    {confirmFinish && <div role="dialog" aria-label="Remove copy" className="space-y-1 rounded border border-border bg-background p-1.5">
      <p>Stop what runs, {scripts.has_teardown ? 'run the teardown commands, ' : ''}then remove this copy. A copy with uncommitted work is kept.</p>
      <div className="flex gap-1">
        <button type="button" className={button} onClick={() => { setConfirmFinish(false); start({ op: 'worktree_finish', label: 'Finish' }) }}>Remove copy</button>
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
    {output && <pre className="max-h-32 overflow-auto whitespace-pre-wrap rounded bg-muted/60 p-1.5 font-mono">{output}</pre>}
  </div>
}
