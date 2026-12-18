import * as DropdownMenu from '@radix-ui/react-dropdown-menu'
import { useEffect, useState } from 'react'
import { BookOpen, Building2, ChevronRight, ExternalLink, FileText, GitBranch, Hash, Layers, Link2, MoreHorizontal, PanelsTopLeft, Plus, RefreshCw, Trash2, Users, Workflow } from 'lucide-react'
import type { BrainRepoItem } from '../../services/knowledgebaseApi'
import { BrainRepoMeta, formatBrainSyncLabel } from '../../components/workflow/BrainRepoMeta'
import { sendToOpenChat } from '../../utils/agentPurposeDraft'
import { CATCH_UP_MARKER } from './catchUpDraft'
import { teamFailure, teamRequest, type TeamTarget } from './teamApi'

type Source = { id: string; kind: string; title: string; purpose?: string; url?: string; path?: string }
const LEGACY_BRAIN_KINDS = new Set(['Team brain', 'Brain page'])
type Catalog = {
  version: number
  sources: Source[]
  available?: Source[]
  unavailable?: string[]
  team_brain_repo?: string
  brain_repos?: BrainRepoItem[]
  can_edit?: boolean
}

const field = 'mt-1 block w-full min-w-0 rounded-md border border-border bg-background p-2 text-sm text-foreground'
const link = 'rounded px-1 py-1 text-xs font-medium text-primary hover:underline'
const item = 'flex cursor-pointer items-center gap-2 rounded-md px-3 py-2 outline-none focus:bg-muted'

const askBrainPrompt = (repo?: string) => repo
  ? `Search the Knowledge Base repository ${repo} using brain_search and summarize what I should know for this Team. Cite repo, source (organization/team/project), and path.`
  : 'What should I know about this Team? Call brain_search first (and team_sync action=context for shared links), then summarize key decisions and docs citing repo, source (organization/team/project), and path.'

const saveDecisionPrompt = (teamRepo?: string) => teamRepo
  ? `Help me save a team decision. Ask which decision if unclear. Draft a short, non-private markdown decision (for example under decisions/) and show the exact draft and target repository (${teamRepo}) with Save / Skip. Never write without explicit approval. On Save, open a GitHub pull request against ${teamRepo} using my existing GitHub access. Never silently write to an inherited Organization repository or publish private content.`
  : 'Help me save a team decision. Ask which decision if unclear. Draft a short, non-private markdown decision (for example under decisions/) and show the exact draft and proposed GitHub repository with Save / Skip. No Team Knowledge Base repository is configured yet; never silently write to an inherited Organization repository — ask which repository to target (or set team_brain_repo via team_sync action=context_save) before opening a GitHub pull request on Save. Never publish private content or write on Skip.'

/** Agents fill Team context (owner, 14 Dec 20:18: "No one is going to add this manually"). One prepared request to the
 * open chat, shown there as one "Finding team resources…" card; the agent adds what it finds at once and says why. */
export const FIND_SOURCES_PROMPT = `${CATCH_UP_MARKER} Finding team resources…
Find the sources this Team actually uses and add them to Team context now, without asking me first. Read team_sync action=context first: repositories, agents, apps and workflows are already listed there automatically, so use them to find the links around them. Look at the Slack channels, Linear projects, Notion pages, Google Docs and other links in recent Team work (team_sync search), in the project and Team instructions, and in the accounts connected here. Add every useful shared one in one team_sync action=context_save call with sources=[{source_url, source_title, source_purpose}], with a short name and when agents should use it. Skip what is already listed, private DMs and personal files. Then tell me what you added and why, and that I can remove any with its … in Team resources. Do not create a folder to collect links.`

function SourceRow({ item: source, remove, ask, busy, saved }: { item: Source; saved: boolean; remove?: () => void; ask: () => void; busy: boolean }) {
  const Icon = ({ GitHub: GitBranch, Slack: Hash, App: PanelsTopLeft, Workflow, Linear: Layers, Link: Link2 }[source.kind]) ?? FileText
  const github = source.kind === 'GitHub' && !saved && source.url
  return <DropdownMenu.Root>
    <DropdownMenu.Trigger disabled={busy} aria-label={source.title + ' actions'} className="flex w-full items-center gap-2 rounded-md py-2.5 text-left hover:bg-muted disabled:opacity-50">
      <Icon className="h-4 w-4 shrink-0 text-primary" />
      <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">
        <span className="block font-medium">{source.title}</span>
        <span className="block text-xs text-muted-foreground">{source.kind}{source.purpose && ' · ' + source.purpose}</span>
      </span>
      <MoreHorizontal aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
    </DropdownMenu.Trigger>
    <DropdownMenu.Portal>
      <DropdownMenu.Content align="end" sideOffset={4} collisionPadding={8} className="z-[9999] min-w-48 rounded-xl border border-border bg-background p-1 text-sm text-foreground shadow-lg">
        {github ? ['Repository', 'Issues', 'Pull requests', 'Commits'].map((label, i) =>
          <DropdownMenu.Item key={label} className={item} onSelect={() => window.open(source.url + ['', '/issues', '/pulls', '/commits'][i], '_blank', 'noreferrer')}>{label} ↗</DropdownMenu.Item>)
          : source.url && <DropdownMenu.Item className={item} onSelect={() => window.open(source.url, '_blank', 'noreferrer')}>Open ↗</DropdownMenu.Item>}
        <DropdownMenu.Item className={item} onSelect={ask}>Ask about it in chat</DropdownMenu.Item>
        {remove && <DropdownMenu.Item className={item + ' mt-1 border-t border-border text-destructive'} onSelect={remove}>Remove from Team Brain</DropdownMenu.Item>}
      </DropdownMenu.Content>
    </DropdownMenu.Portal>
  </DropdownMenu.Root>
}

export function TeamContext({ target, projectId, onboarding = false }: { target: TeamTarget; projectId: string; onboarding?: boolean }) {
  const [catalog, setCatalog] = useState<Catalog>()
  const [busy, setBusy] = useState(false)
  const [failure, fail] = useState('')
  const [asked, setAsked] = useState(false)
  const [query, search] = useState('')
  const [refresh, reload] = useState(0)
  const [editingRepo, setEditingRepo] = useState(false)
  const [repoInput, setRepoInput] = useState('')
  const { project, connection, sshConnection, localProject, folderId } = target

  useEffect(() => {
    const controller = new AbortController()
    const { signal } = controller
    setCatalog(undefined)
    setEditingRepo(false)
    fail('')
    void teamRequest<Catalog>({ project, connection, sshConnection, localProject, folderId }, '/checklists', 'POST', { action: 'context' }, false, signal)
      .then(data => { if (!signal.aborted) setCatalog(data) })
      .catch(err => { if (!signal.aborted) fail(teamFailure(err).message) })
    return () => controller.abort()
  }, [project, connection, sshConnection, localProject, folderId, refresh])

  const send = (prompt: string) => {
    fail('')
    if (!sendToOpenChat(projectId, prompt)) { fail('Open your own chat in this project first.'); return false }
    return true
  }

  async function saveTeamBrainRepo(nextRepo: string) {
    if (!catalog || busy) return
    setBusy(true)
    fail('')
    try {
      const result = await teamRequest<Catalog>(target, '/checklists', 'POST', {
        action: 'context_save',
        context_version: catalog.version,
        team_brain_repo: nextRepo.trim(),
      })
      setCatalog({
        ...catalog,
        version: result.version,
        sources: result.sources,
        team_brain_repo: result.team_brain_repo,
        brain_repos: result.brain_repos,
        can_edit: result.can_edit ?? catalog.can_edit,
      })
      setEditingRepo(false)
      setRepoInput('')
    } catch (err) { fail(teamFailure(err).message) }
    finally { setBusy(false) }
  }

  async function removeSource(source: Source) {
    if (!catalog || busy) return
    setBusy(true)
    fail('')
    try {
      const result = await teamRequest<Catalog>(target, '/checklists', 'POST',
        { action: 'context_remove', context_version: catalog.version, source_id: source.id })
      setCatalog({ ...catalog, version: result.version, sources: result.sources })
    } catch (err) { fail(teamFailure(err).message) }
    finally { setBusy(false) }
  }

  const error = failure && <p role="alert" className="text-xs text-destructive">{failure}</p>
  if (!catalog) return failure ? <div>{error}<button type="button" className={link} onClick={() => reload(n => n + 1)}>Try again</button></div> : <p role="status">Loading Team Brain…</p>

  const available = onboarding ? (catalog.available ?? []) : []
  const groups = onboarding ? [
    { name: 'GitHub repositories', icon: GitBranch, items: available.filter(source => source.kind === 'GitHub') },
    { name: 'Apps', icon: PanelsTopLeft, items: available.filter(source => source.kind === 'App') },
    { name: 'Workflows', icon: Workflow, items: available.filter(source => source.kind === 'Workflow') },
  ] : []
  const brainRepos = catalog.brain_repos ?? []
  const savedLinks = catalog.sources.filter(source => !LEGACY_BRAIN_KINDS.has(source.kind))
  const count = brainRepos.length + savedLinks.length + groups.reduce((total, group) => total + group.items.length, 0)
  const term = query.trim().toLowerCase()
  const matches = (source: Source) => [source.title, source.kind, source.purpose].join(' ').toLowerCase().includes(term)
  const matchesRepo = (repo: BrainRepoItem) =>
    [repo.repo, repo.description, repo.readme_summary, repo.source, ...(repo.allowed_team_names ?? [])].join(' ').toLowerCase().includes(term)

  const filteredRepos = term ? brainRepos.filter(matchesRepo) : brainRepos
  const sources = savedLinks.filter(matches)
  const shown = groups.map(group => ({ ...group, items: group.items.filter(matches) })).filter(group => group.items.length)
  const askAbout = (source: Source) => () => void send('Use team_sync action=context and explain what this source is for: ' + JSON.stringify({ kind: source.kind, id: source.id }) + '. Do not run anything or change access.')
  const rows = (items: Source[], saved: boolean) => <div className="divide-y divide-border">{items.map(source =>
    <SourceRow key={source.kind + ':' + source.id} item={source} saved={saved} busy={busy} ask={askAbout(source)} remove={saved && !onboarding ? () => void removeSource(source) : undefined} />
  )}</div>
  const summary = 'flex cursor-pointer list-none items-center gap-2 py-2.5 [&::-webkit-details-marker]:hidden'
  const chevron = <ChevronRight aria-hidden className="ml-auto size-3.5 shrink-0 group-open/resource:rotate-90" />

  return <div className="min-w-0 space-y-3 text-xs">
    {!onboarding && <div className="flex items-center justify-between">
      <h3 className="text-sm font-semibold">Team Brain</h3>
      <button type="button" className="rounded p-1 text-muted-foreground hover:bg-muted" aria-label="Refresh Team Brain"
        onClick={() => { setAsked(false); reload(n => n + 1) }}><RefreshCw className="size-3.5" /></button>
    </div>}
    {(count > 8 || query) && <input className={field} type="search" aria-label="Find in Team Brain" placeholder="Find in Team Brain" value={query} onChange={e => search(e.target.value)} />}
    {error}
    {catalog.unavailable?.map(kind => <p key={kind} className="text-muted-foreground">{kind} couldn’t load. Try refreshing.</p>)}

    {(filteredRepos.length > 0 || (!term && !onboarding && catalog.can_edit)) && <section aria-label="Knowledge repositories" className="space-y-2">
      <div className="flex items-center justify-between gap-2">
        <h4 className="flex items-center gap-1.5 font-medium"><BookOpen className="size-3.5 text-muted-foreground" />Knowledge repositories</h4>
        {!onboarding && catalog.can_edit && !editingRepo && <button type="button" className={link} onClick={() => { setRepoInput(catalog.team_brain_repo || ''); setEditingRepo(true) }}>
          {catalog.team_brain_repo ? 'Change Team repo' : 'Add Team repo'}
        </button>}
      </div>

      {editingRepo && <form className="flex items-center gap-1.5" onSubmit={e => { e.preventDefault(); void saveTeamBrainRepo(repoInput) }}>
        <input
          type="text"
          aria-label="Team Knowledge Base repository"
          placeholder="owner/repo"
          value={repoInput}
          disabled={busy}
          onChange={e => setRepoInput(e.target.value)}
          className="h-7 min-w-0 flex-1 rounded-md border border-border bg-background px-2 text-xs text-foreground outline-none focus:border-primary"
        />
        <button type="submit" disabled={busy || !repoInput.trim()} className="rounded-md bg-primary px-2 py-1 text-[11px] font-medium text-primary-foreground disabled:opacity-50">Save</button>
        <button type="button" disabled={busy} onClick={() => { setEditingRepo(false); setRepoInput('') }} className="rounded-md border border-border px-2 py-1 text-[11px] hover:bg-muted">Cancel</button>
      </form>}

      {filteredRepos.length > 0 && <ul className="space-y-1.5">
        {filteredRepos.map(repo => {
          const isTeamRepo = repo.source === 'team' || repo.sources?.includes('team')
          const desc = repo.description || repo.readme_summary
          return <li key={repo.repo} className="space-y-1 rounded-lg border border-border px-2.5 py-2">
            <div className="flex flex-wrap items-center justify-between gap-1.5">
              <div className="flex min-w-0 flex-wrap items-center gap-1.5">
                <a href={repo.github_url} target="_blank" rel="noreferrer" className="inline-flex items-center gap-1 font-medium text-foreground hover:underline [overflow-wrap:anywhere]">
                  {repo.repo}
                  <ExternalLink className="size-3 shrink-0 text-muted-foreground" aria-hidden />
                </a>
                {repo.source === 'team' ? (
                  <span className="inline-flex items-center gap-1 rounded bg-muted px-1.5 py-0.5 text-[10px] text-muted-foreground">
                    <Users className="size-2.5" aria-hidden />Team
                  </span>
                ) : (
                  <span className="inline-flex items-center gap-1 rounded bg-muted px-1.5 py-0.5 text-[10px] text-muted-foreground">
                    <Building2 className="size-2.5" aria-hidden />
                    {repo.audience === 'teams' && repo.allowed_team_names?.length
                      ? `Org · ${repo.allowed_team_names.join(', ')}`
                      : 'Organization'}
                  </span>
                )}
                {!repo.access.pull ? (
                  <span className="rounded bg-destructive/10 px-1.5 py-0.5 text-[10px] text-destructive">Needs GitHub access</span>
                ) : (
                  <span title={repo.last_synced_at || undefined} className="rounded bg-muted px-1.5 py-0.5 text-[10px] text-muted-foreground">
                    {formatBrainSyncLabel(repo)}
                  </span>
                )}
              </div>
              <div className="flex items-center gap-1 shrink-0">
                {!onboarding && <button type="button" className={link} onClick={() => void send(askBrainPrompt(repo.repo))}>Ask in chat</button>}
                {!onboarding && catalog.can_edit && isTeamRepo && catalog.team_brain_repo?.toLowerCase() === repo.repo.toLowerCase() && (
                  <button type="button" disabled={busy} aria-label={`Remove ${repo.repo} from Team Brain`} title="Remove Team repository"
                    onClick={() => void saveTeamBrainRepo('')}
                    className="rounded p-1 text-muted-foreground hover:bg-muted hover:text-destructive disabled:opacity-50">
                    <Trash2 className="size-3" />
                  </button>
                )}
              </div>
            </div>
            {desc && <p className="text-[11px] text-muted-foreground [overflow-wrap:anywhere]">{desc}</p>}
            <BrainRepoMeta item={repo} />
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
