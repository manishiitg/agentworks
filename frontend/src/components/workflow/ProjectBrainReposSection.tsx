import { useCallback, useEffect, useState } from 'react'
import { Building2, ExternalLink, GitBranch, Plus, RefreshCw, Trash2, Users } from 'lucide-react'
import { Button } from '../ui/Button'
import { BrainRepoMeta, formatBrainSyncLabel } from './BrainRepoMeta'
import { knowledgebaseApi, knowledgebaseError, type BrainRepoItem } from '../../services/knowledgebaseApi'

type Props = {
  workspacePath: string
  disabled?: boolean
}

function isInheritedRepo(item: BrainRepoItem): boolean {
  return item.source === 'organization' || item.source === 'team'
}

function isProjectAttachedRepo(item: BrainRepoItem): boolean {
  if (item.sources && item.sources.length > 0) {
    return item.sources.includes('project')
  }
  return !item.source || item.source === 'project'
}

export function ProjectBrainReposSection({ workspacePath, disabled = false }: Props) {
  const [repos, setRepos] = useState<BrainRepoItem[]>([])
  const [canManage, setCanManage] = useState(false)
  const [githubConnected, setGithubConnected] = useState(true)
  const [loading, setLoading] = useState(true)
  const [busyRepo, setBusyRepo] = useState('')
  const [input, setInput] = useState('')
  const [error, setError] = useState('')

  const load = useCallback(async () => {
    setLoading(true)
    setError('')
    try {
      const data = await knowledgebaseApi.brainRepos(workspacePath)
      setRepos(data.repos || [])
      setCanManage(Boolean(data.can_manage))
      setGithubConnected(Boolean(data.github_connected))
    } catch (cause) {
      setError(knowledgebaseError(cause))
    } finally {
      setLoading(false)
    }
  }, [workspacePath])

  useEffect(() => {
    void load()
  }, [load])

  const handleAdd = async (e: React.FormEvent) => {
    e.preventDefault()
    const trimmed = input.trim()
    if (!trimmed || busyRepo || disabled) return
    setBusyRepo(trimmed)
    setError('')
    try {
      await knowledgebaseApi.addBrainRepo(workspacePath, trimmed)
      setInput('')
      await load()
    } catch (cause) {
      setError(knowledgebaseError(cause))
    } finally {
      setBusyRepo('')
    }
  }

  const handleRemove = async (repo: string) => {
    if (busyRepo || disabled) return
    setBusyRepo(repo)
    setError('')
    try {
      await knowledgebaseApi.removeBrainRepo(workspacePath, repo)
      await load()
    } catch (cause) {
      setError(knowledgebaseError(cause))
    } finally {
      setBusyRepo('')
    }
  }

  const handleSync = async (repo: string) => {
    if (busyRepo || disabled) return
    setBusyRepo(repo)
    setError('')
    try {
      await knowledgebaseApi.syncBrainRepo(workspacePath, repo)
      await load()
    } catch (cause) {
      setError(knowledgebaseError(cause))
    } finally {
      setBusyRepo('')
    }
  }

  const inheritedRepos = repos.filter(isInheritedRepo)
  const projectRepos = repos.filter(isProjectAttachedRepo)

  const renderRepoRow = (item: BrainRepoItem, removable: boolean) => {
    const isBusy = busyRepo === item.repo
    const summary = item.description || item.readme_summary
    return (
      <li key={`${removable ? 'proj' : 'inh'}-${item.repo}`} className="rounded-md border border-border px-3 py-2 space-y-1">
        <div className="flex items-center justify-between gap-2">
          <div className="flex items-center gap-2 min-w-0 flex-wrap">
            <a
              href={item.github_url}
              target="_blank"
              rel="noreferrer"
              className="font-medium text-foreground hover:underline inline-flex items-center gap-1 truncate"
            >
              {item.repo}
              <ExternalLink className="h-3 w-3 shrink-0 text-muted-foreground" />
            </a>
            {!removable && item.source === 'organization' && (
              <span className="inline-flex items-center gap-1 rounded bg-muted px-1.5 py-0.5 text-[11px] text-muted-foreground">
                <Building2 className="h-3 w-3" />
                {item.audience === 'teams' && item.allowed_team_names?.length
                  ? `Org · ${item.allowed_team_names.join(', ')}`
                  : 'Organization'}
              </span>
            )}
            {!removable && item.source === 'team' && (
              <span className="inline-flex items-center gap-1 rounded bg-muted px-1.5 py-0.5 text-[11px] text-muted-foreground">
                <Users className="h-3 w-3" />
                Team
              </span>
            )}
            {!item.access.pull ? (
              <span className="rounded bg-destructive/10 px-1.5 py-0.5 text-[11px] text-destructive">
                Needs GitHub access
              </span>
            ) : (
              <span
                title={item.last_synced_at || undefined}
                className="rounded bg-muted px-1.5 py-0.5 text-[11px] text-muted-foreground"
              >
                {formatBrainSyncLabel(item)}
              </span>
            )}
          </div>
          <div className="flex items-center gap-1 shrink-0">
            {item.access.pull && (
              <Button
                variant="ghost"
                size="icon"
                className="h-7 w-7"
                title="Sync now"
                aria-label={`Sync ${item.repo}`}
                disabled={Boolean(busyRepo) || disabled}
                onClick={() => void handleSync(item.repo)}
              >
                <RefreshCw className={`h-3.5 w-3.5 ${isBusy ? 'animate-spin' : ''}`} />
              </Button>
            )}
            {removable && canManage && !disabled && (
              <Button
                variant="ghost"
                size="icon"
                className="h-7 w-7 text-muted-foreground hover:text-destructive"
                title="Remove repo"
                aria-label={`Remove ${item.repo}`}
                disabled={Boolean(busyRepo)}
                onClick={() => void handleRemove(item.repo)}
              >
                <Trash2 className="h-3.5 w-3.5" />
              </Button>
            )}
          </div>
        </div>
        {summary && (
          <p className="text-muted-foreground">{summary}</p>
        )}
        <BrainRepoMeta item={item} />
      </li>
    )
  }

  return (
    <section aria-label="GitHub Knowledge Bases" className="space-y-3 rounded-lg border border-border p-4">
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <GitBranch className="h-4 w-4 text-muted-foreground" />
          <h3 className="text-sm font-semibold">Knowledge Base repositories</h3>
        </div>
        <Button
          variant="ghost"
          size="icon"
          className="h-7 w-7"
          aria-label="Refresh Knowledge Base repositories"
          disabled={loading || Boolean(busyRepo)}
          onClick={() => void load()}
        >
          <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
        </Button>
      </div>

      <p className="text-muted-foreground">
        GitHub repositories mirrored locally with FTS5 and optional embedding search. Organization and Team repos are inherited automatically; GitHub permissions govern access.
      </p>

      {!githubConnected && (
        <p className="rounded-md border border-border bg-muted/40 px-3 py-2 text-muted-foreground">
          Connect your GitHub account in Apps to search private Knowledge Base repositories.
        </p>
      )}

      {error && (
        <p role="alert" className="text-destructive">
          {error}
        </p>
      )}

      {loading ? (
        <p role="status" className="text-muted-foreground">Loading repositories…</p>
      ) : (
        <div className="space-y-4">
          {inheritedRepos.length > 0 && (
            <div className="space-y-2">
              <p className="text-[11px] font-semibold uppercase tracking-wide text-muted-foreground">
                Inherited (Organization &amp; Team)
              </p>
              <ul className="space-y-2">
                {inheritedRepos.map(item => renderRepoRow(item, false))}
              </ul>
            </div>
          )}

          <div className="space-y-2">
            {inheritedRepos.length > 0 && (
              <p className="text-[11px] font-semibold uppercase tracking-wide text-muted-foreground">
                Project repositories
              </p>
            )}

            {canManage && !disabled && (
              <form onSubmit={e => void handleAdd(e)} className="flex items-center gap-2">
                <input
                  type="text"
                  value={input}
                  onChange={e => setInput(e.target.value)}
                  placeholder="owner/repo or https://github.com/owner/repo"
                  disabled={Boolean(busyRepo)}
                  className="h-8 flex-1 rounded-md border border-border bg-background px-2.5 text-xs focus:outline-none focus:ring-1 focus:ring-primary"
                />
                <Button type="submit" size="sm" disabled={!input.trim() || Boolean(busyRepo)}>
                  <Plus className="mr-1 h-3.5 w-3.5" />
                  Add repo
                </Button>
              </form>
            )}

            {projectRepos.length === 0 ? (
              <p className="text-muted-foreground">
                {inheritedRepos.length > 0
                  ? 'No extra project-specific repositories attached.'
                  : 'No GitHub Knowledge Base repositories attached yet.'}
              </p>
            ) : (
              <ul className="space-y-2">
                {projectRepos.map(item => renderRepoRow(item, true))}
              </ul>
            )}
          </div>
        </div>
      )}
    </section>
  )
}
