import { useCallback, useEffect, useState } from 'react'
import { Building2, CheckCircle2, Copy, ExternalLink, GitBranch, MessageSquare, RefreshCw, Sparkles, Users, X } from 'lucide-react'
import { Button } from '../ui/Button'
import { BrainRepoMeta, formatBrainSyncLabel } from './BrainRepoMeta'
import { knowledgebaseApi, knowledgebaseError, type BrainRepoItem } from '../../services/knowledgebaseApi'
import { sendToOpenChat } from '../../utils/agentPurposeDraft'

type Props = {
  workspacePath: string
  projectId?: string
  disabled?: boolean
  onAsk?: (message: string) => void
}

const SETUP_PROMPT = 'Set up a GitHub Knowledge Base (Brain) for this project in this chat (no new tab needed). Ask whether to attach an existing GitHub repo or create a new private repo with the default structure (README.md, decisions/, runbooks/, architecture/), attach it with brain_repos action=add, and add a short note in PROJECT_INSTRUCTIONS.md so every agent in this project knows how to search and contribute to it.'

const QUICK_PROMPTS = [
  {
    label: 'Attach an existing GitHub repo',
    prompt: 'Attach an existing GitHub repository as a Knowledge Base (Brain) for this project using brain_repos action=add. Ask me which owner/repo to attach.',
  },
  {
    label: 'Create & attach a new Knowledge Base',
    prompt: SETUP_PROMPT,
  },
  {
    label: 'Detach a project repo',
    prompt: 'List this project’s Knowledge Base repositories with brain_repos action=list, ask which project-level repo I want to detach, and remove it with brain_repos action=remove.',
  },
]

function isInheritedRepo(item: BrainRepoItem): boolean {
  return item.source === 'organization' || item.source === 'team'
}

function isProjectAttachedRepo(item: BrainRepoItem): boolean {
  if (item.sources && item.sources.length > 0) {
    return item.sources.includes('project')
  }
  return !item.source || item.source === 'project'
}

export function ProjectBrainReposSection({ workspacePath, projectId, disabled = false, onAsk }: Props) {
  const [repos, setRepos] = useState<BrainRepoItem[]>([])
  const [canManage, setCanManage] = useState(false)
  const [githubConnected, setGithubConnected] = useState(true)
  const [loading, setLoading] = useState(true)
  const [busyRepo, setBusyRepo] = useState('')
  const [showGuide, setShowGuide] = useState(false)
  const [notice, setNotice] = useState('')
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

  const sendPrompt = (prompt: string, label?: string) => {
    setError('')
    if (projectId && sendToOpenChat(projectId, prompt)) {
      setNotice('Sent to your open chat.')
      return
    }
    if (onAsk) {
      onAsk(prompt)
      setNotice('Drafted in your chat.')
      return
    }
    if (navigator.clipboard?.writeText) {
      void navigator.clipboard.writeText(prompt).catch(() => undefined)
      setNotice(`Copied${label ? ` “${label}”` : ''} prompt. Paste it into any chat.`)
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

  const renderRepoRow = (item: BrainRepoItem, inherited: boolean) => {
    const isBusy = busyRepo === item.repo
    const summary = item.description || item.readme_summary
    return (
      <li key={`${inherited ? 'inh' : 'proj'}-${item.repo}`} className="rounded-md border border-border px-3 py-2 space-y-1">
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
            {inherited && item.source === 'organization' && (
              <span className="inline-flex items-center gap-1 rounded bg-muted px-1.5 py-0.5 text-[11px] text-muted-foreground">
                <Building2 className="h-3 w-3" />
                {item.audience === 'teams' && item.allowed_team_names?.length
                  ? `Org · ${item.allowed_team_names.join(', ')}`
                  : 'Organization'}
              </span>
            )}
            {inherited && item.source === 'team' && (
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
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <GitBranch className="h-4 w-4 text-muted-foreground" />
          <h3 className="text-sm font-semibold">Knowledge Base repositories</h3>
        </div>
        <div className="flex items-center gap-1.5">
          {canManage && !disabled && !loading && projectRepos.length > 0 && (
            <Button
              type="button"
              variant={showGuide ? 'secondary' : 'outline'}
              size="sm"
              className="h-7 gap-1.5 text-xs"
              onClick={() => setShowGuide(v => !v)}
            >
              <MessageSquare className="h-3.5 w-3.5" aria-hidden="true" />
              Manage with AI
            </Button>
          )}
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
      </div>

      <p className="text-muted-foreground">
        GitHub repositories mirrored locally with FTS5 and optional embedding search. Organization and Team repos are inherited automatically; every agent in this project shares them.
      </p>

      {notice && (
        <div
          role="status"
          className="flex items-center justify-between gap-2 rounded-md border border-emerald-500/30 bg-emerald-500/10 px-3 py-2 text-xs text-emerald-700 dark:text-emerald-300"
        >
          <span className="flex items-center gap-1.5">
            <CheckCircle2 className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
            {notice}
          </span>
          <button type="button" aria-label="Dismiss notice" onClick={() => setNotice('')} className="rounded p-0.5 hover:bg-emerald-500/15">
            <X className="h-3.5 w-3.5" aria-hidden="true" />
          </button>
        </div>
      )}

      {canManage && !disabled && showGuide && (
        <div className="space-y-2 rounded-lg border border-border bg-muted/25 p-3">
          <div className="flex items-start justify-between gap-2">
            <p className="text-muted-foreground">
              Ask your agent in chat to attach, create, or detach Knowledge Base repositories using <code className="rounded bg-muted px-1 py-0.5 font-mono text-[11px]">brain_repos</code>.
            </p>
            <button type="button" aria-label="Close AI guide" onClick={() => setShowGuide(false)} className="rounded p-0.5 text-muted-foreground hover:bg-muted">
              <X className="h-3.5 w-3.5" aria-hidden="true" />
            </button>
          </div>
          <div className="space-y-1.5">
            {QUICK_PROMPTS.map(item => (
              <button
                key={item.label}
                type="button"
                onClick={() => sendPrompt(item.prompt, item.label)}
                className="group flex w-full items-center justify-between gap-2 rounded-md border border-border bg-background px-2.5 py-2 text-left transition-colors hover:border-primary/40 hover:bg-muted/30"
              >
                <span className="font-medium text-foreground">{item.label}</span>
                <Copy className="h-3 w-3 shrink-0 text-muted-foreground group-hover:text-foreground" aria-hidden="true" />
              </button>
            ))}
          </div>
        </div>
      )}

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
                {inheritedRepos.map(item => renderRepoRow(item, true))}
              </ul>
            </div>
          )}

          <div className="space-y-2">
            {inheritedRepos.length > 0 && (
              <p className="text-[11px] font-semibold uppercase tracking-wide text-muted-foreground">
                Project repositories
              </p>
            )}

            {projectRepos.length === 0 ? (
              <div className="space-y-2 rounded-md border border-dashed border-border px-3 py-3">
                <p className="text-muted-foreground">
                  {inheritedRepos.length > 0
                    ? 'No extra project-specific repositories attached.'
                    : 'No GitHub Knowledge Base repositories attached yet.'}
                </p>
                {canManage && !disabled && (
                  <Button
                    type="button"
                    size="sm"
                    className="h-7 gap-1.5 text-xs"
                    onClick={() => sendPrompt(SETUP_PROMPT, 'Set up Knowledge Base')}
                  >
                    <Sparkles className="h-3.5 w-3.5" aria-hidden="true" />
                    Ask AI to set up
                  </Button>
                )}
              </div>
            ) : (
              <ul className="space-y-2">
                {projectRepos.map(item => renderRepoRow(item, false))}
              </ul>
            )}
          </div>
        </div>
      )}
    </section>
  )
}
