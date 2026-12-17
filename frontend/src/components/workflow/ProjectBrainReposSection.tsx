import { useCallback, useEffect, useState } from 'react'
import { ExternalLink, GitBranch, Plus, RefreshCw, Trash2 } from 'lucide-react'
import { Button } from '../ui/Button'
import { knowledgebaseApi, knowledgebaseError, type BrainRepoItem } from '../../services/knowledgebaseApi'

type Props = {
  workspacePath: string
  disabled?: boolean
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
        Attach GitHub repositories as Knowledge Bases. AgentWorks keeps a local mirror synced with FTS5 and optional embedding search; GitHub repo permissions govern access.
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

      {loading ? (
        <p role="status" className="text-muted-foreground">Loading repositories…</p>
      ) : repos.length === 0 ? (
        <p className="text-muted-foreground">No GitHub Knowledge Base repositories attached yet.</p>
      ) : (
        <ul className="space-y-2">
          {repos.map(item => {
            const isBusy = busyRepo === item.repo
            return (
              <li key={item.repo} className="rounded-md border border-border px-3 py-2 space-y-1">
                <div className="flex items-center justify-between gap-2">
                  <div className="flex items-center gap-2 min-w-0">
                    <a
                      href={item.github_url}
                      target="_blank"
                      rel="noreferrer"
                      className="font-medium text-foreground hover:underline inline-flex items-center gap-1 truncate"
                    >
                      {item.repo}
                      <ExternalLink className="h-3 w-3 shrink-0 text-muted-foreground" />
                    </a>
                    {!item.access.pull ? (
                      <span className="rounded bg-destructive/10 px-1.5 py-0.5 text-[11px] text-destructive">
                        Needs GitHub access
                      </span>
                    ) : item.synced ? (
                      <span className="rounded bg-muted px-1.5 py-0.5 text-[11px] text-muted-foreground">
                        Synced
                      </span>
                    ) : (
                      <span className="rounded bg-muted px-1.5 py-0.5 text-[11px] text-muted-foreground">
                        Pending sync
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
                    {canManage && !disabled && (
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
                {item.readme_summary && (
                  <p className="text-muted-foreground">{item.readme_summary}</p>
                )}
              </li>
            )
          })}
        </ul>
      )}
    </section>
  )
}
