import { KnowledgeReview, REVIEW_SETUP } from './KnowledgeReview'
import * as DropdownMenu from '@radix-ui/react-dropdown-menu'
import { useEffect, useState } from 'react'
import { BookOpen, FileText, GitBranch, Hash, Layers, Link2, MoreHorizontal, PanelsTopLeft, RefreshCw, Sparkles, Workflow } from 'lucide-react'
import { sendToOpenChat } from '../../utils/agentPurposeDraft'
import { openProductWorkspace } from '../../utils/productWorkspaceNavigation'
import { CATCH_UP_MARKER } from './catchUpDraft'
import { teamFailure, teamRequest, type TeamTarget } from './teamApi'

type Source = { id: string; kind: string; title: string; purpose?: string; url?: string; path?: string }
// The Team brain is the Team's own Brain folder; Brain pages are company pages the Team relies on (#7831).
const BRAIN = 'Team brain', PAGE = 'Brain page'
type Catalog = { version: number; sources: Source[]; available?: Source[]; unavailable?: string[]; team_brain_on?: boolean }
const field = 'mt-1 block w-full min-w-0 rounded-md border border-border bg-background p-2 text-sm text-foreground'
const link = 'rounded px-1 py-1 text-xs font-medium text-primary hover:underline'
const item = 'flex cursor-pointer items-center gap-2 rounded-md px-3 py-2 outline-none focus:bg-muted'
const askBrain = 'What should I know about this Team? Use team_sync action=context and follow its team_brain_guide: search Team Knowledge first, then the company Brain, and say where each page came from.'

/** Agents fill Team context (owner, 14 Dec 20:18: "No one is going to add this manually"). One prepared request to the
 * open chat, shown there as one "Finding Team context…" card; the agent adds what it finds at once and says why. */
export const FIND_SOURCES_PROMPT = `${CATCH_UP_MARKER} Finding Team context…
Find the sources this Team actually uses and add them to Team context now, without asking me first. Read team_sync action=context first: repositories, agents, apps and workflows are already listed there automatically, so use them to find the links around them. Look at the Slack channels, Linear projects, Notion pages, Google Docs and other links in recent Team work (team_sync search), in the project and Team instructions, and in the accounts connected here. Add every useful shared one in one team_sync action=context_save call with sources=[{source_url, source_title, source_purpose}], with a short name and when agents should use it. Skip what is already listed, private DMs and personal files. Then tell me what you added and why, and that I can remove any with its … in Team context.`

function SourceRow({ item: source, remove, ask, busy }: { item: Source; remove?: () => void; ask: () => void; busy: boolean }) {
  const Icon = ({ GitHub: GitBranch, Slack: Hash, App: PanelsTopLeft, Workflow, Linear: Layers, Link: Link2, [PAGE]: BookOpen }[source.kind]) ?? FileText
  const github = source.kind === 'GitHub' && !remove && source.url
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
          : source.path ? <DropdownMenu.Item className={item} onSelect={() => openProductWorkspace('knowledgebase')}>Open in Brain ↗</DropdownMenu.Item>
          : source.url && <DropdownMenu.Item className={item} onSelect={() => window.open(source.url, '_blank', 'noreferrer')}>Open ↗</DropdownMenu.Item>}
        <DropdownMenu.Item className={item} onSelect={ask}>Ask about it in chat</DropdownMenu.Item>
        {remove && <DropdownMenu.Item className={item + ' mt-1 border-t border-border text-destructive'} onSelect={remove}>Remove from Knowledge</DropdownMenu.Item>}
      </DropdownMenu.Content>
    </DropdownMenu.Portal>
  </DropdownMenu.Root>
}

export function TeamContext({ target, projectId, onAgents }: { target: TeamTarget; projectId: string; onAgents: () => void }) {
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
  async function save(remove: boolean, source: Source) {
    if (!catalog || busy) return
    setBusy(true)
    fail('')
    try {
      const result = await teamRequest<Catalog>(target, '/checklists', 'POST', remove
        ? { action: 'context_remove', context_version: catalog.version, source_id: source.id }
        : { action: 'context_save', context_version: catalog.version, source_path: source.path, team_brain: true })
      setCatalog({ ...catalog, version: result.version, sources: result.sources })
    } catch (err) { fail(teamFailure(err).message) }
    finally { setBusy(false) }
  }
  const error = failure && <p role="alert" className="text-xs text-destructive">{failure}</p>
  if (!catalog) return failure ? <div>{error}<button type="button" className={link} onClick={() => reload(n => n + 1)}>Try again</button></div> : <p role="status">Finding sources…</p>
  const available = catalog.available ?? []
  const groups = [
    { name: 'GitHub repositories', items: available.filter(source => source.kind === 'GitHub') },
    { name: 'Apps', items: available.filter(source => source.kind === 'App') },
    { name: 'Workflows', items: available.filter(source => source.kind === 'Workflow') },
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
    <SourceRow key={source.kind + ':' + source.id} item={source} busy={busy} ask={askAbout(source)} remove={saved ? () => void save(true, source) : undefined} />
  )}</div>
  return <div className="space-y-2 text-sm">
    <div className="flex flex-wrap items-center gap-1">
      <h3 className="font-semibold">Knowledge</h3>
      <button type="button" className="rounded p-1 text-muted-foreground hover:bg-muted" aria-label="Refresh Knowledge" onClick={() => reload(n => n + 1)}><RefreshCw className="h-3.5 w-3.5" /></button>
    </div>
    <p className="text-xs text-muted-foreground">Decisions and references for your Team. Personal memory and Team instructions stay separate. Your agent finds what this Team uses and adds it; to add one link, tell it “add &lt;link&gt; to Team context”.</p>
    <button type="button" className="flex w-full items-center justify-center gap-1.5 rounded-md bg-primary px-2 py-2 text-sm font-medium text-primary-foreground hover:opacity-90"
      onClick={() => setAsked(send(FIND_SOURCES_PROMPT))}><Sparkles aria-hidden="true" className="h-3.5 w-3.5" />Let the agent find sources</button>
    {asked && <p role="status" className="text-xs text-muted-foreground">Asked your agent in the chat. It adds what it finds and tells you why; refresh to see them here.</p>}
    {error}
    {catalog.unavailable?.map(kind => <p key={kind} className="text-xs text-muted-foreground">{kind} couldn’t load. Try refreshing.</p>)}
    {/* Behind the team_brain feature flag (#8043): the server says whether the Team brain is on here. */}
    {catalog.team_brain_on && !term && <div className="rounded-lg border border-primary/40 bg-primary/5 p-2.5">
      <div className="flex items-center gap-2">
        <BookOpen className="h-4 w-4 shrink-0 text-primary" />
        <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">
          <span className="block font-medium">{teamBrain ? 'Team Knowledge' : 'No Team Knowledge yet'}</span>
          <span className="block text-xs text-muted-foreground">{teamBrain ? 'Brain folder · ' + teamBrain.path : 'One place for what this Team knows. Agents answer from it; new teammates start there.'}</span>
        </span>
      </div>
      <div className="mt-2 flex flex-wrap gap-1">{teamBrain ? <>
        <button type="button" className={link} onClick={() => openProductWorkspace('knowledgebase')}>Open ↗</button>
        <button type="button" className={link} onClick={() => void send(askBrain)}>Ask</button>
      </> : <button type="button" disabled={busy} className="rounded-md bg-primary px-2 py-1 text-xs font-medium text-primary-foreground disabled:opacity-50" onClick={() => void save(false, { id: '', kind: BRAIN, title: '', path: '' })}>{busy ? 'Setting up…' : 'Start Team Knowledge'}</button>}</div>
    </div>}
    {catalog.team_brain_on && teamBrain && !term && <KnowledgeReview key={JSON.stringify([teamBrain.path, refresh])} target={target} requestSetup={() => send(REVIEW_SETUP)} />}
    {catalog.team_brain_on && pages.length > 0 && <div>
      <span className="text-xs font-medium text-muted-foreground">Company pages this Team relies on</span>
      {rows(pages, true)}
    </div>}
    {(count > 8 || query) && <input className={field} type="search" aria-label="Find a source" placeholder="Find a source" value={query} onChange={e => search(e.target.value)} />}
    {rows(sources, true)}
    {term && !sources.length && !pages.length && !shown.length && <p className="text-xs">No matches</p>}
    {shown.map(group => <details key={group.name + (term ? '-search' : '')} open={!!term || (group.name === 'GitHub repositories' && group.items.length === 1)} className="border-t border-border">
      <summary className="cursor-pointer py-2 text-sm font-medium">{group.name} · {group.items.length}</summary>
      {rows(group.items, false)}
    </details>)}
    {!term && <button type="button" className={link} onClick={onAgents}>Always-on agents →</button>}
  </div>
}
