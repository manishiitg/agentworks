import * as DropdownMenu from '@radix-ui/react-dropdown-menu'
import { useEffect, useState } from 'react'
import { BookOpen, Building2, ChevronRight, ExternalLink, FileText, GitBranch, Hash, Layers, Link2, Lock, MoreHorizontal, PanelsTopLeft, Plus, RefreshCw, Users, Workflow } from 'lucide-react'
import type { BrainRepoItem } from '../../services/knowledgebaseApi'
import { BrainRepoMeta, formatBrainSyncLabel } from '../../components/workflow/BrainRepoMeta'
import { sendToOpenChat } from '../../utils/agentPurposeDraft'
import { openProjectIntegrations } from '../../utils/projectIntegrationNavigation'
import { CATCH_UP_MARKER } from './catchUpDraft'
import { teamFailure, teamRequest, isSteadyTeamRefusal, type TeamTarget } from './teamApi'

export type TeamContextSource = { id: string; kind: string; title: string; purpose?: string; url?: string; path?: string }
export const LEGACY_BRAIN_KINDS = new Set(['Team brain', 'Brain page'])
export type TeamContextCatalog = {
  version: number
  sources: TeamContextSource[]
  available?: TeamContextSource[]
  unavailable?: string[]
  team_brain_repo?: string
  brain_repos?: BrainRepoItem[]
  can_edit?: boolean
}

const field = 'mt-1 block w-full min-w-0 rounded-md border border-border bg-background p-2 text-sm text-foreground'
const link = 'rounded px-1 py-1 text-xs font-medium text-primary hover:underline'
const item = 'flex cursor-pointer items-center gap-2 rounded-md px-3 py-2 outline-none focus:bg-muted data-[disabled]:pointer-events-none data-[disabled]:opacity-50'

export function normalizeBrainRepo(repo?: string): string {
  const trimmed = (repo || '').trim()
  if (!trimmed) return ''
  return trimmed
    .replace(/^https?:\/\/github\.com\//i, '')
    .replace(/^git@github\.com:/i, '')
    .replace(/\.git$/i, '')
    .replace(/^\/+|\/+$/g, '')
    .toLowerCase()
}

export function savedTeamLinks(catalog?: Pick<TeamContextCatalog, 'sources'>): TeamContextSource[] {
  return (catalog?.sources ?? []).filter(source => !LEGACY_BRAIN_KINDS.has(source.kind))
}

export function matchesTeamLink(source: TeamContextSource, term: string, teamName?: string): boolean {
  const needle = term.trim().toLowerCase()
  if (!needle) return true
  return [source.title, source.kind, source.purpose, source.url, teamName]
    .filter(Boolean)
    .join(' ')
    .toLowerCase()
    .includes(needle)
}

export function sendTeamBrainPrompt(
  projectId: string,
  prompt: string,
  onAsk?: (message: string) => void,
): boolean {
  if (projectId && sendToOpenChat(projectId, prompt)) return true
  if (onAsk) {
    onAsk(prompt)
    return true
  }
  return false
}

export const askBrainPrompt = (repo?: string) => repo
  ? `Search the Knowledge Base repository ${repo} using brain_search and summarize what I should know for this Team. Cite repo, source (organization/team/project), and path.`
  : 'What should I know about this Team? Call brain_search first (and team_sync action=context for shared links), then summarize key decisions and docs citing repo, source (organization/team/project), and path.'

export const askTeamLinkPrompt = (source: TeamContextSource) =>
  'Use team_sync action=context and explain what this source is for: ' +
  JSON.stringify({ kind: source.kind, id: source.id }) +
  '. Do not run anything, change access, or include private content.'

export const saveDecisionPrompt = (teamRepo?: string, teamName?: string) => {
  const teamLabel = teamName?.trim() ? `Team "${teamName.trim()}"` : 'this Team'
  const repo = teamRepo?.trim()
  if (repo) {
    return `Help me save a Team decision for ${teamLabel}. Ask which decision if unclear, and ask which Team if more than one could own it. Draft a short, non-private markdown decision (for example under decisions/) and show the exact draft and target destination (${teamLabel} · ${repo}) with Save / Skip. Only this approved text goes to ${repo} for review; never include private chats, personal notes, or secret values. Never write without explicit approval or commit straight to main — on Save, open a GitHub pull request for review against ${repo} using my existing GitHub access. Never silently fall back to an inherited Organization or personal repository, and never write on Skip.`
  }
  return `Help me save a Team decision for ${teamLabel}. Ask which decision if unclear, and ask which Team if more than one could own it. Draft a short, non-private markdown decision (for example under decisions/) and show the exact draft and proposed GitHub destination with Save / Skip. No Team Knowledge Base repository is configured yet for ${teamLabel}; never silently fall back to an inherited Organization or personal repository — ask which repository to target (or set team_brain_repo via team_sync action=context_save) before opening a GitHub pull request for review on Save. Never include private chats, personal notes, or secret values, and never write on Skip.`
}

export const setTeamRepoPrompt = (currentRepo?: string, teamName?: string) => {
  const teamLabel = teamName?.trim() ? `Team "${teamName.trim()}"` : 'this Team'
  const repo = currentRepo?.trim()
  return repo
    ? `Update or detach ${teamLabel}'s Knowledge Base repository (currently ${repo}) in this chat using team_sync action=context_save with team_brain_repo. Ask me which owner/repo to use (or whether to clear it). Never modify Organization or personal repositories.`
    : `Set up a GitHub Knowledge Base repository for ${teamLabel} in this chat (no new tab needed). Ask whether to link an existing owner/repo or create a new private repo with the default structure (README.md, decisions/, runbooks/, architecture/), then attach it with team_sync action=context_save team_brain_repo="owner/repo". Never silently fall back to an Organization or personal repository.`
}

/** Agents fill Team context (owner, 14 Dec 20:18: "No one is going to add this manually"). One prepared request to the
 * open chat, shown there as one "Finding team resources…" card; the agent adds what it finds at once and says why. */
export const FIND_SOURCES_PROMPT = `${CATCH_UP_MARKER} Finding team resources…
Find the sources this Team actually uses and add them to Team context now, without asking me first. Read team_sync action=context first: repositories, agents, apps and workflows are already listed there automatically, so use them to find the links around them. Look at the Slack channels, Linear projects, Notion pages, Google Docs and other links in recent Team work (team_sync search), in the project and Team instructions, and in the accounts connected here. Add every useful shared one in one team_sync action=context_save call with sources=[{source_url, source_title, source_purpose}], with a short name and when agents should use it. Skip what is already listed, private DMs and personal files. Then tell me what you added and why, and that I can remove any with its … in Team resources. Do not create a folder to collect links.`

export function useTeamContextCatalog(target?: TeamTarget, enabled = true) {
  const [catalog, setCatalog] = useState<TeamContextCatalog>()
  const [loading, setLoading] = useState(false)
  const [busy, setBusy] = useState(false)
  const [failure, setFailure] = useState('')
  const [refused, setRefused] = useState(false)
  const [refresh, setRefresh] = useState(0)

  const project = target?.project
  const connection = target?.connection
  const sshConnection = target?.sshConnection
  const localProject = target?.localProject
  const folderId = target?.folderId

  useEffect(() => {
    if (!enabled || !project) {
      setCatalog(undefined)
      setLoading(false)
      setFailure('')
      setRefused(false)
      return
    }
    const controller = new AbortController()
    const { signal } = controller
    setCatalog(undefined)
    setLoading(true)
    setFailure('')
    setRefused(false)
    void teamRequest<TeamContextCatalog>(
      { project, connection, sshConnection, localProject, folderId },
      '/checklists',
      'POST',
      { action: 'context' },
      false,
      signal,
    )
      .then(data => {
        if (!signal.aborted) {
          setCatalog(data)
          setLoading(false)
        }
      })
      .catch(err => {
        if (!signal.aborted) {
          setFailure(teamFailure(err).message)
          setRefused(typeof isSteadyTeamRefusal === 'function' && isSteadyTeamRefusal(err))
          setLoading(false)
        }
      })
    return () => controller.abort()
  }, [enabled, project, connection, sshConnection, localProject, folderId, refresh])

  const reload = () => setRefresh(n => n + 1)

  const removeSource = async (source: TeamContextSource) => {
    if (!target || !catalog || busy) return false
    setBusy(true)
    setFailure('')
    try {
      const result = await teamRequest<TeamContextCatalog>(target, '/checklists', 'POST', {
        action: 'context_remove',
        context_version: catalog.version,
        source_id: source.id,
      })
      setCatalog({ ...catalog, version: result.version, sources: result.sources })
      return true
    } catch (err) {
      setFailure(teamFailure(err).message)
      return false
    } finally {
      setBusy(false)
    }
  }

  return { catalog, loading, busy, failure, refused, setFailure, reload, removeSource }
}

export function TeamSourceRow({
  item: source,
  remove,
  ask,
  busy,
  saved,
  compact = false,
  subtitle,
  disabled = false,
}: {
  item: TeamContextSource
  saved: boolean
  remove?: () => void
  ask: () => void
  busy: boolean
  compact?: boolean
  subtitle?: string
  disabled?: boolean
}) {
  const Icon = ({ GitHub: GitBranch, Slack: Hash, App: PanelsTopLeft, Workflow, Linear: Layers, Link: Link2 }[source.kind]) ?? FileText
  const github = source.kind === 'GitHub' && !saved && source.url
  const detail = subtitle ?? `${source.kind}${source.purpose ? ' · ' + source.purpose : ''}`
  return <DropdownMenu.Root>
    <DropdownMenu.Trigger
      disabled={busy}
      aria-label={source.title + ' actions'}
      className={`flex w-full min-w-0 items-center gap-2 rounded-md text-left hover:bg-muted disabled:opacity-50 ${compact ? 'px-1 py-1.5' : 'py-2.5'}`}
    >
      <Icon className="h-4 w-4 shrink-0 text-primary" aria-hidden="true" />
      <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">
        <span className="block font-medium text-foreground">{source.title}</span>
        <span className="block text-[11px] text-muted-foreground">{detail}</span>
      </span>
      <MoreHorizontal aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
    </DropdownMenu.Trigger>
    <DropdownMenu.Portal>
      <DropdownMenu.Content align="end" sideOffset={4} collisionPadding={8} className="z-[9999] min-w-48 rounded-xl border border-border bg-background p-1 text-sm text-foreground shadow-lg">
        {github ? ['Repository', 'Issues', 'Pull requests', 'Commits'].map((label, i) =>
          <DropdownMenu.Item key={label} className={item} onSelect={() => window.open(source.url + ['', '/issues', '/pulls', '/commits'][i], '_blank', 'noreferrer')}>{label} ↗</DropdownMenu.Item>)
          : source.url && <DropdownMenu.Item className={item} onSelect={() => window.open(source.url, '_blank', 'noreferrer')}>Open ↗</DropdownMenu.Item>}
        <DropdownMenu.Item className={item} disabled={disabled || busy} onSelect={ask}>Ask about it in chat</DropdownMenu.Item>
        {remove && <DropdownMenu.Item className={item + ' mt-1 border-t border-border text-destructive'} disabled={disabled || busy} onSelect={remove}>Remove from Team Brain</DropdownMenu.Item>}
      </DropdownMenu.Content>
    </DropdownMenu.Portal>
  </DropdownMenu.Root>
}

export function TeamContext({ target, projectId, onboarding = false }: { target: TeamTarget; projectId: string; onboarding?: boolean }) {
  const { catalog, busy, failure, setFailure: fail, reload, removeSource } = useTeamContextCatalog(target, true)
  const [asked, setAsked] = useState(false)
  const [query, search] = useState('')

  const send = (prompt: string) => {
    fail('')
    if (!sendTeamBrainPrompt(projectId, prompt)) { fail('Open your own chat in this project first.'); return false }
    return true
  }

  const error = failure && <p role="alert" className="text-xs text-destructive">{failure}</p>
  if (!catalog) return failure ? <div>{error}<button type="button" className={link} onClick={reload}>Try again</button></div> : <p role="status">Loading Team Brain…</p>

  const available = onboarding ? (catalog.available ?? []) : []
  const groups = onboarding ? [
    { name: 'GitHub repositories', icon: GitBranch, items: available.filter(source => source.kind === 'GitHub') },
    { name: 'Apps', icon: PanelsTopLeft, items: available.filter(source => source.kind === 'App') },
    { name: 'Workflows', icon: Workflow, items: available.filter(source => source.kind === 'Workflow') },
  ] : []
  const brainRepos = catalog.brain_repos ?? []
  const savedLinks = savedTeamLinks(catalog)
  const count = brainRepos.length + savedLinks.length + groups.reduce((total, group) => total + group.items.length, 0)
  const term = query.trim().toLowerCase()
  const matches = (source: TeamContextSource) => matchesTeamLink(source, term)
  const matchesRepo = (repo: BrainRepoItem) =>
    [repo.repo, repo.description, repo.readme_summary, repo.source, ...(repo.allowed_team_names ?? [])].join(' ').toLowerCase().includes(term)

  const filteredRepos = term ? brainRepos.filter(matchesRepo) : brainRepos
  const sources = savedLinks.filter(matches)
  const shown = groups.map(group => ({ ...group, items: group.items.filter(matches) })).filter(group => group.items.length)
  const askAbout = (source: TeamContextSource) => () => void send(askTeamLinkPrompt(source))
  const rows = (items: TeamContextSource[], saved: boolean) => <div className="divide-y divide-border">{items.map(source =>
    <TeamSourceRow key={source.kind + ':' + source.id} item={source} saved={saved} busy={busy} ask={askAbout(source)} remove={saved && !onboarding ? () => void removeSource(source) : undefined} />
  )}</div>
  const summary = 'flex cursor-pointer list-none items-center gap-2 py-2.5 [&::-webkit-details-marker]:hidden'
  const chevron = <ChevronRight aria-hidden className="ml-auto size-3.5 shrink-0 group-open/resource:rotate-90" />

  return <div className="min-w-0 space-y-3 text-xs">
    {!onboarding && <div className="flex items-center justify-between">
      <h3 className="text-sm font-semibold">Team Brain</h3>
      <button type="button" className="rounded p-1 text-muted-foreground hover:bg-muted" aria-label="Refresh Team Brain"
        onClick={() => { setAsked(false); reload() }}><RefreshCw className="size-3.5" /></button>
    </div>}
    {(count > 8 || query) && <input className={field} type="search" aria-label="Find in Team Brain" placeholder="Find in Team Brain" value={query} onChange={e => search(e.target.value)} />}
    {error}
    {catalog.unavailable?.map(kind => <p key={kind} className="text-muted-foreground">{kind} couldn’t load. Try refreshing.</p>)}

    {(filteredRepos.length > 0 || (!term && !onboarding && catalog.can_edit)) && <section aria-label="Knowledge repositories" className="space-y-2">
      <div className="flex items-center justify-between gap-2">
        <h4 className="flex items-center gap-1.5 font-medium"><BookOpen className="size-3.5 text-muted-foreground" />Knowledge repositories</h4>
        {!onboarding && catalog.can_edit && <button type="button" className={link} onClick={() => void send(setTeamRepoPrompt(catalog.team_brain_repo))}>
          {catalog.team_brain_repo ? 'Manage with AI' : 'Ask AI to set up'}
        </button>}
      </div>

      {filteredRepos.length > 0 && <ul className="space-y-1.5">
        {filteredRepos.map(repo => {
          const desc = repo.description || repo.readme_summary
          const blocked = !repo.access.pull
          const reason = (repo.access.reason || '').toLowerCase()
          const needsConnect = blocked && (reason === 'no_github_token' || reason.includes('no github'))
          return <li
            key={repo.repo}
            className={`space-y-1.5 rounded-lg border px-2.5 py-2 ${
              blocked ? 'border-destructive/30 bg-destructive/5' : 'border-border bg-card'
            }`}
          >
            <div className="flex flex-wrap items-center justify-between gap-1.5">
              <div className="flex min-w-0 flex-wrap items-center gap-1.5">
                <a href={repo.github_url} target="_blank" rel="noreferrer" className="inline-flex items-center gap-1 font-mono text-[11px] font-semibold text-foreground hover:underline [overflow-wrap:anywhere]">
                  {repo.repo}
                  <ExternalLink className="size-3 shrink-0 text-muted-foreground" aria-hidden />
                </a>
                {repo.source === 'team' ? (
                  <span className="inline-flex items-center gap-1 rounded-full border border-border bg-muted/60 px-1.5 py-0.5 text-[10px] text-muted-foreground">
                    <Users className="size-2.5" aria-hidden />Team
                  </span>
                ) : (
                  <span className="inline-flex items-center gap-1 rounded-full border border-border bg-muted/60 px-1.5 py-0.5 text-[10px] text-muted-foreground">
                    <Building2 className="size-2.5" aria-hidden />
                    {repo.audience === 'teams' && repo.allowed_team_names?.length
                      ? `Org · ${repo.allowed_team_names.join(', ')}`
                      : 'Organization'}
                  </span>
                )}
                {blocked ? (
                  <span title={repo.access.reason || undefined} className="inline-flex items-center gap-1 rounded-full bg-destructive/10 px-1.5 py-0.5 text-[10px] font-medium text-destructive">
                    <Lock className="size-2.5" aria-hidden />Needs GitHub access
                  </span>
                ) : (
                  <span
                    title={repo.last_synced_at || undefined}
                    className={repo.synced
                      ? 'rounded-full bg-emerald-500/10 px-1.5 py-0.5 text-[10px] font-medium text-emerald-700 dark:text-emerald-300'
                      : 'rounded-full bg-muted px-1.5 py-0.5 text-[10px] text-muted-foreground'}
                  >
                    {formatBrainSyncLabel(repo)}
                  </span>
                )}
              </div>
              <div className="flex items-center gap-1 shrink-0">
                {blocked ? (
                  needsConnect ? (
                    <button type="button" className={link} onClick={() => openProjectIntegrations('github')}>Connect GitHub</button>
                  ) : (
                    <a href={repo.github_url} target="_blank" rel="noreferrer" className={`${link} inline-flex items-center gap-0.5`}>
                      Request access
                      <ExternalLink className="size-2.5" aria-hidden />
                    </a>
                  )
                ) : (
                  !onboarding && <button type="button" className={link} onClick={() => void send(askBrainPrompt(repo.repo))}>Ask in chat</button>
                )}
              </div>
            </div>
            {blocked ? (
              <p className="text-[11px] text-muted-foreground">
                {needsConnect
                  ? 'Connect GitHub to sync and search this private Knowledge Base repository.'
                  : 'Omitted from search and CLI mirrors until your GitHub account has pull access.'}
              </p>
            ) : (
              <>
                {desc && <p className="text-[11px] text-muted-foreground [overflow-wrap:anywhere]">{desc}</p>}
                <BrainRepoMeta item={repo} />
              </>
            )}
          </li>
        })}
      </ul>}
    </section>}

    {!onboarding && !term && <div className="flex flex-wrap items-center gap-2">
      {brainRepos.length > 0 && <button type="button" className={link} onClick={() => void send(askBrainPrompt())}>Ask my agent</button>}
      <button type="button" className={link} onClick={() => void send(saveDecisionPrompt(catalog.team_brain_repo))}>Save a decision with my agent</button>
    </div>}

    {sources.length > 0 && <section aria-label="Shared links">
      <h4 className="flex items-center gap-2 py-1 font-medium"><Link2 className="size-4 text-muted-foreground" />Shared links</h4>
      {rows(sources, true)}
    </section>}

    {term && !filteredRepos.length && !sources.length && !shown.length && <p>No matches</p>}
    {!term && !brainRepos.length && !sources.length && !shown.length && !catalog.unavailable?.length &&
      <p className="text-muted-foreground">No Knowledge Base repositories or shared links yet.</p>}

    {shown.length > 0 && <div className="divide-y divide-border">
      {shown.map(({ name, icon: Icon, items }) => <details key={name + (term ? '-search' : '')} open={!!term} className="group/resource">
        <summary className={summary}>
          <Icon aria-hidden className="size-4 shrink-0 text-muted-foreground" />
          <span className="font-medium">{name}</span>
          <span className="text-[11px] tabular-nums text-muted-foreground">{items.length}</span>
          {chevron}
        </summary>
        {rows(items, false)}
      </details>)}
    </div>}

    {!onboarding && !term && <div className="space-y-1.5">
      <button type="button" className="flex items-center gap-1.5 rounded-md border border-border px-2.5 py-1.5 font-medium hover:bg-muted"
        disabled={busy || asked} onClick={() => setAsked(send(FIND_SOURCES_PROMPT))}>
        <Plus aria-hidden className="size-3.5" />Add shared links
      </button>
      {asked ? <p role="status">Check your chat for what your agent found, then refresh this list.</p> :
        <p className="text-muted-foreground">Your agent finds Slack, Linear, Notion and doc links your team uses.</p>}
    </div>}
  </div>
}
