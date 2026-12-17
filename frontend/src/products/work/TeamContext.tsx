import { KnowledgeReview, REVIEW_SETUP } from './KnowledgeReview'
import * as DropdownMenu from '@radix-ui/react-dropdown-menu'
import { useEffect, useState } from 'react'
import { BookOpen, ChevronRight, FileText, GitBranch, Hash, Layers, Link2, MoreHorizontal, PanelsTopLeft, Plus, RefreshCw, Workflow } from 'lucide-react'
import { sendToOpenChat } from '../../utils/agentPurposeDraft'
import { TeamBrainReader } from './TeamBrainReader'
import { CATCH_UP_MARKER } from './catchUpDraft'
import { teamFailure, teamRequest, type TeamTarget } from './teamApi'

type Source = { id: string; kind: string; title: string; purpose?: string; url?: string; path?: string }
// The Team brain is the Team's own Brain folder; Brain pages are company pages the Team relies on (#7831).
const BRAIN = 'Team brain', PAGE = 'Brain page'
type Catalog = { version: number; sources: Source[]; available?: Source[]; unavailable?: string[]; team_brain_on?: boolean }
const field = 'mt-1 block w-full min-w-0 rounded-md border border-border bg-background p-2 text-sm text-foreground'
const link = 'rounded px-1 py-1 text-xs font-medium text-primary hover:underline'
const item = 'flex cursor-pointer items-center gap-2 rounded-md px-3 py-2 outline-none focus:bg-muted'
const askBrain = 'What should I know about this Team? Use team_sync action=context and follow its team_brain_guide: search Team Brain first, then the company Brain, and say where each page came from.'

const firstNote = 'Help me save a team decision. Ask which decision if unclear. Show a short draft and its destination in this Team with Save / Skip. Only after I approve the exact draft, read team_sync action=context. If team_brain_on and there is no Team brain yet, use team_sync action=context_save team_brain=true for this Team, then read context again. Follow team_brain_guide to save only the approved note and verify it. Never publish private content, change access or write on Skip.'

/** Agents fill Team context (owner, 14 Dec 20:18: "No one is going to add this manually"). One prepared request to the
 * open chat, shown there as one "Finding team resources…" card; the agent adds what it finds at once and says why. */
export const FIND_SOURCES_PROMPT = `${CATCH_UP_MARKER} Finding team resources…
Find the sources this Team actually uses and add them to Team context now, without asking me first. Read team_sync action=context first: repositories, agents, apps and workflows are already listed there automatically, so use them to find the links around them. Look at the Slack channels, Linear projects, Notion pages, Google Docs and other links in recent Team work (team_sync search), in the project and Team instructions, and in the accounts connected here. Add every useful shared one in one team_sync action=context_save call with sources=[{source_url, source_title, source_purpose}], with a short name and when agents should use it. Skip what is already listed, private DMs and personal files. Then tell me what you added and why, and that I can remove any with its … in Team resources. Do not create a folder to collect links.`

function SourceRow({ item: source, remove, ask, busy, saved, openPage }: { item: Source; saved: boolean; openPage: (path: string) => void; remove?: () => void; ask: () => void; busy: boolean }) {
  const Icon = ({ GitHub: GitBranch, Slack: Hash, App: PanelsTopLeft, Workflow, Linear: Layers, Link: Link2, [PAGE]: BookOpen }[source.kind]) ?? FileText
  const github = source.kind === 'GitHub' && !saved && source.url
  return <DropdownMenu.Root>
    <DropdownMenu.Trigger disabled={busy} aria-label={source.title + ' actions'} className="flex w-full items-center gap-2 rounded-md py-2.5 text-left hover:bg-muted disabled:opacity-50">
      <Icon className="h-4 w-4 shrink-0 text-primary" />
      <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">
        <span className="block font-medium">{source.title}</span>
        <span className="block text-xs text-muted-foreground">{source.kind === PAGE ? 'Company Brain' : source.kind}{source.purpose && ' · ' + source.purpose}</span>
      </span>
      <MoreHorizontal aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
    </DropdownMenu.Trigger>
    <DropdownMenu.Portal>
      <DropdownMenu.Content align="end" sideOffset={4} collisionPadding={8} className="z-[9999] min-w-48 rounded-xl border border-border bg-background p-1 text-sm text-foreground shadow-lg">
        {github ? ['Repository', 'Issues', 'Pull requests', 'Commits'].map((label, i) =>
          <DropdownMenu.Item key={label} className={item} onSelect={() => window.open(source.url + ['', '/issues', '/pulls', '/commits'][i], '_blank', 'noreferrer')}>{label} ↗</DropdownMenu.Item>)
          : source.path ? <DropdownMenu.Item className={item} onSelect={() => openPage(source.path!)}>Read here</DropdownMenu.Item>
          : source.url && <DropdownMenu.Item className={item} onSelect={() => window.open(source.url, '_blank', 'noreferrer')}>Open ↗</DropdownMenu.Item>}
        <DropdownMenu.Item className={item} onSelect={ask}>Ask about it in chat</DropdownMenu.Item>
        {remove && <DropdownMenu.Item className={item + ' mt-1 border-t border-border text-destructive'} onSelect={remove}>Remove from Team resources</DropdownMenu.Item>}
      </DropdownMenu.Content>
    </DropdownMenu.Portal>
  </DropdownMenu.Root>
}

export function TeamContext({ target, projectId, onboarding = false, onOnboarding }: { target: TeamTarget; projectId: string; onboarding?: boolean; onOnboarding?: () => void }) {
  const [reading, setReading] = useState<{ page?: string }>()
  const [catalog, setCatalog] = useState<Catalog>()
  const [busy, setBusy] = useState(false)
  const [failure, fail] = useState('')
  const [asked, setAsked] = useState(false)
  const [query, search] = useState('')
  const [refresh, reload] = useState(0)
  const { project, connection, sshConnection, localProject, folderId } = target
  useEffect(() => {
    const controller = new AbortController()
    const { signal } = controller
    setCatalog(undefined)
    setReading(undefined)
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
  if (!catalog) return failure ? <div>{error}<button type="button" className={link} onClick={() => reload(n => n + 1)}>Try again</button></div> : <p role="status">Loading team resources…</p>
  const available = catalog.available ?? []
  const groups = [
    { name: 'GitHub repositories', icon: GitBranch, items: available.filter(source => source.kind === 'GitHub') },
    { name: 'Apps', icon: PanelsTopLeft, items: available.filter(source => source.kind === 'App') },
    { name: 'Workflows', icon: Workflow, items: available.filter(source => source.kind === 'Workflow') },
  ]
  const count = catalog.sources.length + groups.reduce((total, group) => total + group.items.length, 0)
  const term = query.trim().toLowerCase()
  const matches = (source: Source) => [source.title, source.kind, source.purpose].join(' ').toLowerCase().includes(term)
  const teamBrain = catalog.sources.find(source => source.kind === BRAIN)
  const pages = catalog.sources.filter(source => source.kind === PAGE && matches(source))
  const sources = catalog.sources.filter(source => source.kind !== BRAIN && source.kind !== PAGE && matches(source))
  const shown = groups.map(group => ({ ...group, items: group.items.filter(matches) })).filter(group => group.items.length)
  const askAbout = (source: Source) => () => void send('Use team_sync action=context and explain what this source is for: ' + JSON.stringify({ kind: source.kind, id: source.id }) + '. Do not run anything or change access.')
  const rows = (items: Source[], saved: boolean) => <div className="divide-y divide-border">{items.map(source =>
    <SourceRow key={source.kind + ':' + source.id} item={source} saved={saved} openPage={page => setReading({ page })} busy={busy} ask={askAbout(source)} remove={saved && !onboarding ? () => void removeSource(source) : undefined} />
  )}</div>
  const summary = 'flex cursor-pointer list-none items-center gap-2 py-2.5 [&::-webkit-details-marker]:hidden'
  const chevron = <ChevronRight aria-hidden className="ml-auto size-3.5 shrink-0 group-open/resource:rotate-90" />
  const showBrain = catalog.team_brain_on && teamBrain?.path && (!term || matches(teamBrain) || 'team brain documents decisions'.includes(term))
  if (reading && (reading.page || teamBrain?.path)) return <div className="space-y-2 text-xs">
    <button type="button" className={link} onClick={() => setReading(undefined)}>‹ Team resources</button>
    <TeamBrainReader target={target} folder={teamBrain?.path} page={reading.page} />
    {!onboarding && !reading.page && <button type="button" className={link} onClick={() => void send(firstNote)}>Save a decision with my agent</button>}
    {error}
  </div>
  return <div className="min-w-0 space-y-3 text-xs">
    {!onboarding && <div className="flex items-center justify-between">
      <h3 className="text-sm font-semibold">Team resources</h3>
      <button type="button" className="rounded p-1 text-muted-foreground hover:bg-muted" aria-label="Refresh team resources"
        onClick={() => { setAsked(false); reload(n => n + 1) }}><RefreshCw className="size-3.5" /></button>
    </div>}
    {onOnboarding && <button type="button" onClick={onOnboarding} className="flex w-full items-center gap-2 rounded-lg border border-border px-3 py-2 text-left hover:bg-muted">
      <span className="flex-1"><span className="block font-medium">Onboarding</span>
        <span className="block text-muted-foreground">First task, agents to meet and setup</span></span>
      <ChevronRight className="size-4 text-muted-foreground" aria-hidden />
    </button>}
    {(count > 8 || query) && <input className={field} type="search" aria-label="Find a resource" placeholder="Find a resource" value={query} onChange={e => search(e.target.value)} />}
    {error}
    {catalog.unavailable?.map(kind => <p key={kind} className="text-muted-foreground">{kind} couldn’t load. Try refreshing.</p>)}
    {showBrain && <div className="flex flex-wrap items-center justify-between gap-1">
      <button type="button" className="flex flex-1 items-center gap-2 rounded-md py-2 text-left font-medium hover:bg-muted" onClick={() => {
        console.info('[TEAM_CONTEXT]', { event: 'brain_open', project, target: 'panel' })
        setReading({})
      }}>
        <BookOpen aria-hidden className="size-4 shrink-0 text-muted-foreground" />Team Brain
        <ChevronRight aria-hidden className="size-3.5 shrink-0 text-muted-foreground" />
      </button>
      {!onboarding && <button type="button" className={link} onClick={() => void send(askBrain)}>Ask my agent</button>}
    </div>}
    {catalog.team_brain_on && !teamBrain && !term && !onboarding &&
      <button type="button" className={link} onClick={() => void send(firstNote)}>Save a decision with my agent</button>}
    {catalog.team_brain_on && !!pages.length && rows(pages, true)}
    {sources.length > 0 && <section aria-label="Shared links">
      <h4 className="flex items-center gap-2 py-1 font-medium"><Link2 className="size-4 text-muted-foreground" />Shared links</h4>
      {rows(sources, true)}
    </section>}
    {term && !showBrain && !sources.length && !pages.length && !shown.length && <p>No matches</p>}
    {!term && !teamBrain && !pages.length && !sources.length && !shown.length && !catalog.unavailable?.length &&
      <p className="text-muted-foreground">No shared resources yet.</p>}
    <div className="divide-y divide-border">
      {shown.map(({name, icon: Icon, items}) => <details key={name + (term ? '-search' : '')} open={!!term} className="group/resource">
        <summary className={summary}>
          <Icon aria-hidden className="size-4 shrink-0 text-muted-foreground" />
          <span className="font-medium">{name}</span>
          <span className="text-[11px] tabular-nums text-muted-foreground">{items.length}</span>
          {chevron}
        </summary>
        {rows(items, false)}
      </details>)}
    </div>
    {!onboarding && !term && <div className="space-y-1.5">
      <button type="button" className="flex items-center gap-1.5 rounded-md border border-border px-2.5 py-1.5 font-medium hover:bg-muted"
        disabled={busy || asked} onClick={() => setAsked(send(FIND_SOURCES_PROMPT))}>
        <Plus aria-hidden className="size-3.5" />Add resources
      </button>
      {asked ? <p role="status">Check your chat for what your agent found, then refresh this list.</p> :
        <p className="text-muted-foreground">Your agent finds and adds links your team uses.</p>}
    </div>}
    {!onboarding && catalog.team_brain_on && teamBrain && !term &&
      <KnowledgeReview key={JSON.stringify([teamBrain.path, refresh])} target={target} requestSetup={() => send(REVIEW_SETUP)} />}
  </div>
}
