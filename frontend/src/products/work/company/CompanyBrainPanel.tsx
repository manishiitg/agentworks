import { useCallback, useEffect, useMemo, useState } from 'react'
import { CheckCircle2, Copy, ExternalLink, GitBranch, Lock, MessageSquare, RefreshCw, Search, Users, X } from 'lucide-react'
import { Button } from '../../../components/ui/Button'
import { Input } from '../../../components/ui/Input'
import { BrainRepoMeta, formatBrainSyncLabel } from '../../../components/workflow/BrainRepoMeta'
import { knowledgebaseApi, knowledgebaseError, type CompanyBrainReposResponse } from '../../../services/knowledgebaseApi'
import { openProjectIntegrations } from '../../../utils/projectIntegrationNavigation'
import { useCompanyPageStore } from './companyPageStore'

const BRAIN_AGENT_PROMPTS = [
  {
    label: 'Add a repo for Everyone',
    prompt: 'Add acme/handbook to Organization Brain for Everyone with description "Company handbook and policies"',
  },
  {
    label: 'Add a repo for a Team',
    prompt: 'Add acme/engineering-docs to Organization Brain for the Engineering team',
  },
  {
    label: 'Change Team scope',
    prompt: 'Scope acme/engineering-docs in Organization Brain to Engineering and Platform',
  },
  {
    label: 'Remove a repo',
    prompt: 'Remove acme/handbook from Organization Brain',
  },
]

/**
 * Organization › Brain (#8870, part of #8859):
 * Clean view-only list of GitHub-backed Knowledge Base repositories offered by the organization.
 * GitHub enforces actual repo permissions per person; Organization/Team scoping governs automatic
 * inheritance into Teams and Projects. Admins add, scope, or remove repositories via any chat agent
 * (`company_brain`) — zero forms or delete controls in the UI.
 */
export function CompanyBrainPanel() {
  const [data, setData] = useState<CompanyBrainReposResponse | null>(null)
  const [loadError, setLoadError] = useState('')
  const [notice, setNotice] = useState('')
  const [loading, setLoading] = useState(false)
  const [query, setQuery] = useState('')
  const [showGuide, setShowGuide] = useState(false)

  const teamFilter = useCompanyPageStore(state => state.teamFilter)
  const setTeamFilter = useCompanyPageStore(state => state.setTeamFilter)

  const load = useCallback(async () => {
    setLoading(true)
    try {
      setData(await knowledgebaseApi.companyBrainRepos())
      setLoadError('')
    } catch (cause) {
      setLoadError(knowledgebaseError(cause))
    } finally {
      setLoading(false)
    }
  }, [])

  useEffect(() => {
    void load()
  }, [load])

  const copyPrompt = (prompt: string, label: string) => {
    if (navigator.clipboard?.writeText) {
      void navigator.clipboard.writeText(prompt).catch(() => undefined)
    }
    setNotice(`Copied prompt for “${label}”. Paste it into any chat.`)
  }

  const repos = useMemo(() => {
    const raw = data?.repos ?? []
    return raw
      .filter(item => {
        if (!teamFilter) return true
        return item.audience !== 'teams' || (item.allowed_teams ?? []).includes(teamFilter.id)
      })
      .sort((a, b) => a.repo.localeCompare(b.repo))
  }, [data, teamFilter])

  const q = query.trim().toLowerCase()
  const filteredRepos = useMemo(() => {
    if (!q) return repos
    return repos.filter(item =>
      `${item.repo} ${item.description || ''} ${item.readme_summary || ''} ${(item.allowed_team_names ?? []).join(' ')}`
        .toLowerCase()
        .includes(q),
    )
  }, [repos, q])

  const isAdmin = data?.admin === true
  const githubConnected = data?.github_connected ?? true

  return (
    <div className="min-h-0 flex-1 overflow-y-auto px-4 py-5 sm:px-7">
      <section className="mx-auto max-w-5xl space-y-4" aria-label="Organization Brain" data-testid="organization-brain-panel">
        {teamFilter && (
          <div className="flex items-center gap-2 text-xs">
            <span className="inline-flex items-center gap-1.5 rounded-full border border-primary/30 bg-primary/10 px-2.5 py-0.5 font-medium text-primary">
              Filtered: {teamFilter.name}
              <button
                type="button"
                aria-label="Clear team filter"
                onClick={() => setTeamFilter(null)}
                className="hover:opacity-75"
              >
                ×
              </button>
            </span>
            <span className="text-muted-foreground">
              Showing Organization Brain repositories inherited by {teamFilter.name}.
            </span>
          </div>
        )}

        {notice && (
          <div
            role="status"
            className="flex items-center justify-between gap-2 rounded-md border border-emerald-500/30 bg-emerald-500/10 px-3 py-2 text-xs text-emerald-700 dark:text-emerald-300"
          >
            <span className="flex items-center gap-2">
              <CheckCircle2 aria-hidden="true" className="h-3.5 w-3.5 shrink-0" />
              {notice}
            </span>
            <button
              type="button"
              aria-label="Dismiss notice"
              onClick={() => setNotice('')}
              className="rounded p-0.5 hover:bg-emerald-500/15"
            >
              <X aria-hidden="true" className="h-3.5 w-3.5" />
            </button>
          </div>
        )}

        <div className="flex flex-wrap items-start justify-between gap-3">
          <div>
            <h2 className="text-base font-semibold text-foreground">Brain</h2>
            <p className="mt-0.5 text-xs text-muted-foreground">
              GitHub Knowledge Base repositories inherited by your teams and projects. GitHub permissions control who can read each repository.
            </p>
          </div>
          <div className="flex items-center gap-2">
            {isAdmin && (
              <Button
                type="button"
                variant={showGuide ? 'secondary' : 'outline'}
                size="sm"
                className="h-8 gap-1.5 text-xs"
                onClick={() => setShowGuide(v => !v)}
              >
                <MessageSquare aria-hidden="true" className="h-3.5 w-3.5" />
                Manage via chat
              </Button>
            )}
            <Button
              type="button"
              variant="ghost"
              size="icon"
              className="h-8 w-8"
              aria-label="Refresh Organization Brain repositories"
              disabled={loading}
              onClick={() => void load()}
            >
              <RefreshCw aria-hidden="true" className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
            </Button>
          </div>
        </div>

        {isAdmin && showGuide && (
          <div
            data-testid="company-brain-chat-guide"
            className="space-y-2.5 rounded-xl border border-border bg-muted/25 p-4 text-xs"
          >
            <div className="flex items-start justify-between gap-2">
              <div>
                <p className="font-semibold text-foreground">Manage Organization Brain from any chat (admins only)</p>
                <p className="mt-0.5 text-muted-foreground">
                  Ask your agent in any AgentWorks project chat or Claude Code — it uses <code className="rounded bg-muted px-1 py-0.5 font-mono text-[11px]">brain</code> (<code className="rounded bg-muted px-1 py-0.5 font-mono text-[11px]">action=company_brain_add</code>, etc.) to add, scope, or remove GitHub repositories.
                </p>
              </div>
              <button
                type="button"
                aria-label="Close chat guide"
                onClick={() => setShowGuide(false)}
                className="rounded p-1 text-muted-foreground hover:bg-muted hover:text-foreground"
              >
                <X aria-hidden="true" className="h-3.5 w-3.5" />
              </button>
            </div>
            <div className="grid gap-1.5 sm:grid-cols-2">
              {BRAIN_AGENT_PROMPTS.map(item => (
                <button
                  key={item.label}
                  type="button"
                  onClick={() => copyPrompt(item.prompt, item.label)}
                  className="group flex items-start justify-between gap-2 rounded-lg border border-border bg-background px-3 py-2 text-left transition-colors hover:border-primary/40 hover:bg-muted/30"
                >
                  <span className="min-w-0">
                    <span className="block font-medium text-foreground">{item.label}</span>
                    <span className="mt-0.5 block truncate text-[11px] text-muted-foreground">{item.prompt}</span>
                  </span>
                  <Copy aria-hidden="true" className="mt-0.5 h-3.5 w-3.5 shrink-0 text-muted-foreground group-hover:text-foreground" />
                </button>
              ))}
            </div>
          </div>
        )}

        {!githubConnected && (
          <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-border bg-muted/30 px-3 py-2 text-xs text-muted-foreground">
            <span>Connect your GitHub account to sync and search private Organization Brain repositories.</span>
            <Button
              type="button"
              variant="outline"
              size="sm"
              className="h-7 shrink-0 px-2.5 text-xs"
              onClick={() => {
                useCompanyPageStore.getState().setOpen(false)
                openProjectIntegrations('github')
              }}
            >
              Connect GitHub
            </Button>
          </div>
        )}

        {loadError && (
          <p role="alert" className="rounded-lg border border-destructive/30 bg-destructive/5 px-3 py-2 text-xs text-destructive">
            {loadError}
          </p>
        )}

        {(repos.length > 3 || query) && (
          <div className="relative max-w-sm">
            <Search aria-hidden="true" className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" />
            <Input
              type="search"
              value={query}
              onChange={event => setQuery(event.target.value)}
              placeholder="Filter repositories…"
              aria-label="Filter Organization Brain repositories"
              className="h-8 pl-8 text-xs"
            />
          </div>
        )}

        {loading && !data ? (
          <p role="status" className="py-6 text-xs text-muted-foreground">
            Loading Organization Brain repositories…
          </p>
        ) : filteredRepos.length === 0 ? (
          <div className="rounded-xl border border-dashed border-border px-5 py-8 text-center text-xs text-muted-foreground">
            {repos.length === 0 ? (
              <>
                <p className="font-medium text-foreground">No Organization Brain repositories yet</p>
                <p className="mt-1">
                  {isAdmin
                    ? 'Ask your agent in chat to add a GitHub repository (e.g. “Add acme/handbook to Organization Brain for Everyone”).'
                    : 'When an administrator adds GitHub Knowledge Base repositories, they appear here and are inherited by your projects.'}
                </p>
              </>
            ) : (
              <p>No repositories match “{query}”.</p>
            )}
          </div>
        ) : (
          <ul className="divide-y divide-border overflow-hidden rounded-xl border border-border bg-card">
            {filteredRepos.map(item => {
              const summary = item.description || item.readme_summary
              const blocked = Boolean(item.access && !item.access.pull)
              const reason = (item.access?.reason || '').toLowerCase()
              const needsConnect = blocked && (!githubConnected || reason === 'no_github_token' || reason.includes('no github'))
              const teamNames = item.allowed_team_names ?? []
              const audienceText = item.audience === 'teams' && teamNames.length > 0
                ? teamNames.join(', ')
                : 'Everyone'
              return (
                <li
                  key={item.repo}
                  className={`flex flex-wrap items-start justify-between gap-3 px-4 py-3 ${blocked ? 'bg-amber-500/5' : ''}`}
                >
                  <div className="min-w-0 flex-1 space-y-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <GitBranch aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-primary" />
                      <span className="font-mono text-xs font-semibold text-foreground">{item.repo}</span>
                      <span className="inline-flex items-center gap-1 rounded-full border border-border bg-muted/50 px-2 py-0.5 text-[11px] text-muted-foreground">
                        <Users aria-hidden="true" className="h-3 w-3" />
                        {audienceText}
                      </span>
                      {!blocked && (
                        <span
                          title={item.last_synced_at || undefined}
                          className={item.synced
                            ? 'rounded-full bg-emerald-500/10 px-2 py-0.5 text-[11px] font-medium text-emerald-700 dark:text-emerald-300'
                            : 'rounded-full bg-muted px-2 py-0.5 text-[11px] text-muted-foreground'}
                        >
                          {formatBrainSyncLabel(item)}
                        </span>
                      )}
                      {blocked && (
                        <span
                          title={item.access?.reason || 'Your GitHub account cannot read this repository.'}
                          className="inline-flex items-center gap-1 rounded-full bg-amber-500/10 px-2 py-0.5 text-[11px] font-medium text-amber-700 dark:text-amber-300"
                        >
                          <Lock aria-hidden="true" className="h-3 w-3" />
                          No GitHub access
                        </span>
                      )}
                    </div>
                    {summary && (
                      <p className="text-xs text-muted-foreground line-clamp-2">{summary}</p>
                    )}
                    {!blocked ? (
                      <BrainRepoMeta item={item} />
                    ) : (
                      <p className="text-[11px] text-muted-foreground">
                        {needsConnect
                          ? 'Connect GitHub to sync and search this private Organization Brain repository.'
                          : 'Visible in org directory for relevance, but omitted from search and CLI mirrors until GitHub grants pull access.'}
                      </p>
                    )}
                  </div>
                  <div className="flex items-center gap-1.5 shrink-0">
                    {blocked && needsConnect && (
                      <Button
                        type="button"
                        variant="outline"
                        size="sm"
                        className="h-7 px-2.5 text-xs"
                        onClick={() => {
                          useCompanyPageStore.getState().setOpen(false)
                          openProjectIntegrations('github')
                        }}
                      >
                        Connect GitHub
                      </Button>
                    )}
                    <a
                      href={item.github_url}
                      target="_blank"
                      rel="noreferrer"
                      className="inline-flex h-7 shrink-0 items-center gap-1 rounded-md border border-border px-2.5 text-xs font-medium text-muted-foreground hover:bg-muted hover:text-foreground"
                    >
                      {blocked && !needsConnect ? 'Request access' : 'Open on GitHub'}
                      <ExternalLink aria-hidden="true" className="h-3 w-3" />
                    </a>
                  </div>
                </li>
              )
            })}
          </ul>
        )}
      </section>
    </div>
  )
}
