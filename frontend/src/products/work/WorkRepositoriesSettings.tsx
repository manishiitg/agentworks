import { useCallback, useEffect, useState } from 'react'
import { GitBranch } from 'lucide-react'
import { Button } from '../../components/ui/Button'
import { gitActionError, workspaceGitApi, worktreeAddPrompt, type WorktreeRepo } from '../../services/workspaceGit'
import { draftInActiveChat } from '../../components/workspace/WorktreeScripts'

const stateLabel: Record<WorktreeRepo['approval'], string> = {
  approved: 'Approved',
  changed: 'Changed since you approved',
  not_approved: 'Not approved',
  none: 'No commands',
}
const stateClass: Record<WorktreeRepo['approval'], string> = {
  approved: 'bg-emerald-500/10 text-emerald-700 dark:text-emerald-400',
  changed: 'bg-amber-500/10 text-amber-700 dark:text-amber-400',
  not_approved: 'bg-amber-500/10 text-amber-700 dark:text-amber-400',
  none: 'bg-muted text-muted-foreground',
}

const day = (iso?: string) => iso ? new Date(iso).toLocaleDateString(undefined, { day: 'numeric', month: 'short' }) : ''

/** A plain line diff: lines only in before, then lines only in after. */
function changedLines(before: string, after: string) {
  const old = new Set(before.split('\n')), now = new Set(after.split('\n'))
  return [...before.split('\n').filter(line => !now.has(line)).map(line => ({ line, added: false })), ...after.split('\n').filter(line => !old.has(line)).map(line => ({ line, added: true }))]
}

/**
 * Project settings › Repositories (GitHub #4749): each repository's commands for an agent's copy (git worktree), and
 * whether this person approved them on this computer, with Approve, Revoke and Add with the agent.
 */
export function WorkRepositoriesSettings({ workspacePath }: { workspacePath: string }) {
  const [repos, setRepos] = useState<WorktreeRepo[] | null>(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState('')
  const load = useCallback(async () => {
    try {
      setRepos(await workspaceGitApi.worktreeRepos(workspacePath))
      setError('')
    } catch (err) {
      setRepos([])
      setError(gitActionError(err))
    }
  }, [workspacePath])
  useEffect(() => { void load() }, [load])
  const act = async (repo: WorktreeRepo, op: 'worktree_approve' | 'worktree_revoke') => {
    setBusy(repo.root)
    setError('')
    try {
      const next = await workspaceGitApi.worktreeRepoAction(workspacePath, repo.root, op, repo.hash)
      setRepos(list => (list ?? []).map(item => item.root === repo.root ? next : item))
    } catch (err) {
      setError(gitActionError(err))
      await load()
    } finally {
      setBusy('')
    }
  }

  return <div className="space-y-3" data-testid="repositories-settings">
    <div>
      <h3 className="text-sm font-semibold">Repositories</h3>
      <p className="text-xs text-muted-foreground">Commands that set up an agent's copy of a repository, run its app and checks, and remove it, listed in <code>.agentworks/worktree.json</code> on its main branch. They run only after you approve them, on this computer only; teammates approve on their own.</p>
    </div>
    {error && <p role="alert" className="text-xs text-destructive">{error}</p>}
    {repos === null && <p className="text-xs text-muted-foreground">Loading…</p>}
    {repos?.length === 0 && !error && <p className="text-xs text-muted-foreground">This project's folder has no git repositories.</p>}
    {repos?.map(repo => <details key={repo.root} open={repo.approval === 'changed' || repo.approval === 'not_approved'} className="rounded-lg border border-border bg-card">
      <summary className="flex cursor-pointer list-none items-center gap-2 px-3 py-2 text-sm">
        <GitBranch className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
        <span className="min-w-0 flex-1 truncate font-medium">{repo.name}</span>
        <span className={`shrink-0 rounded px-1.5 py-0.5 text-[11px] ${stateClass[repo.approval]}`}>{stateLabel[repo.approval]}{repo.approval === 'approved' && repo.approved_at ? ` ${day(repo.approved_at)}` : ''}</span>
      </summary>
      <div className="space-y-2 px-3 pb-3 text-xs">
        {repo.error && <p className="text-destructive">{repo.error}</p>}
        {repo.has_file && repo.approval === 'changed' && repo.approved_commands && repo.commands && <pre className="overflow-auto rounded bg-muted/60 p-2 font-mono text-[11px]">
          {changedLines(repo.approved_commands, repo.commands).map(({ line, added }, i) => <span key={i} className={`block ${added ? 'text-emerald-700 dark:text-emerald-400' : 'text-destructive line-through'}`}>{added ? '+ ' : '- '}{line.trim()}</span>)}
        </pre>}
        {repo.has_file && <pre className="max-h-56 overflow-auto whitespace-pre-wrap rounded bg-muted/60 p-2 font-mono text-[11px]">{repo.commands}</pre>}
        <div className="flex flex-wrap items-center gap-2">
          <span className="text-muted-foreground">{repo.has_file ? `Read from ${repo.read_from}` : 'This repository lists no setup commands.'}{repo.copies > 0 ? ` · ${repo.copies} ${repo.copies === 1 ? 'copy' : 'copies'}` : ''}</span>
          <span className="flex-1" />
          {!repo.has_file && !repo.error && <Button size="sm" onClick={() => void draftInActiveChat(worktreeAddPrompt(repo.name))}>Add with the agent</Button>}
          {repo.has_file && repo.approval !== 'approved' && <Button size="sm" disabled={busy === repo.root || !repo.hash} onClick={() => void act(repo, 'worktree_approve')}>{repo.approval === 'changed' ? 'Approve change' : 'Approve'}</Button>}
          {repo.has_file && (repo.approval === 'approved' || repo.approval === 'changed') && <Button size="sm" variant="outline" disabled={busy === repo.root} onClick={() => void act(repo, 'worktree_revoke')}>Revoke</Button>}
        </div>
      </div>
    </details>)}
  </div>
}
