import { useEffect, useState } from 'react'
import { BookOpen, ChevronRight, FileText, GitBranch, Hash, Layers, PanelsTopLeft, Plus, RefreshCw, Workflow } from 'lucide-react'
import { sendToOpenChat } from '../../utils/agentPurposeDraft'
import { openProductWorkspace } from '../../utils/productWorkspaceNavigation'
import { teamFailure, teamRequest, type TeamTarget } from './teamApi'

type Source = { id: string; kind: string; title: string; purpose?: string; url?: string; path?: string }
// The Team brain is the Team's own Brain folder; Brain pages are company pages the Team relies on (#7831).
const BRAIN = 'Team brain', PAGE = 'Brain page'
type Catalog = { version: number; sources: Source[]; available?: Source[]; unavailable?: string[]; team_brain_on?: boolean }
const field = 'mt-1 block w-full min-w-0 rounded-md border border-border bg-background p-2 text-sm text-foreground'
const link = 'rounded px-1 py-1 text-xs font-medium text-primary hover:underline'
const empty = { id: '', title: '', kind: '', url: '', purpose: '' }
const emptyPage = { ...empty, kind: PAGE, path: '' }
const askBrain = 'What should I know about this Team? Use team_sync action=context and follow its team_brain_guide: search the Team brain first, then the company Brain, and say where each page came from.'

function SourceRow({ item, open }: { item: Source; open: () => void }) {
  const Icon = ({ GitHub: GitBranch, Slack: Hash, App: PanelsTopLeft, Workflow, Linear: Layers, [PAGE]: BookOpen }[item.kind]) ?? FileText
  return <button type="button" onClick={open} className="flex w-full items-center gap-2 rounded-md py-2.5 text-left hover:bg-muted">
    <Icon className="h-4 w-4 shrink-0 text-primary" />
    <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">
      <span className="block font-medium">{item.title}</span>
      <span className="block text-xs text-muted-foreground">{item.kind === PAGE ? 'Company Brain' : item.kind}{item.purpose && ' · ' + item.purpose}</span>
    </span>
    <ChevronRight className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
  </button>
}

export function TeamContext({ target, projectId, onAgents }: { target: TeamTarget; projectId: string; onAgents: () => void }) {
  const [catalog, setCatalog] = useState<Catalog>()
  const [selected, select] = useState<Source>()
  const [editing, edit] = useState(false)
  const [busy, setBusy] = useState(false)
  const [failure, fail] = useState('')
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

  function show(item?: Source, form = false) {
    fail('')
    edit(form)
    select(item)
  }
  async function change(remove: boolean, item: Source | undefined = selected) {
    if (!catalog || !item || busy) return
    setBusy(true)
    fail('')
    try {
      const brain = item.kind === BRAIN || item.kind === PAGE
      const result = await teamRequest<Catalog>(target, '/checklists', 'POST', {
        action: remove ? 'context_remove' : 'context_save', context_version: catalog.version,
        source_id: item.id, source_title: item.title, source_purpose: item.purpose,
        ...(brain ? { source_path: item.path, team_brain: item.kind === BRAIN } : { source_url: item.url }),
      })
      setCatalog({ ...catalog, version: result.version, sources: result.sources })
      search('')
      show()
    } catch (err) { fail(teamFailure(err).message) }
    finally { setBusy(false) }
  }
  const error = failure && <p role="alert" className="text-xs text-destructive">{failure}</p>
  if (!catalog) return failure ? <div>{error}<button type="button" className={link} onClick={() => reload(n => n + 1)}>Try again</button></div> : <p role="status">Finding sources…</p>
  if (selected) return <div className="min-w-0 space-y-3 text-sm [overflow-wrap:anywhere]">
    <button type="button" disabled={busy} className={link} onClick={() => show()}>‹ Context</button>
    {editing ? <form className="space-y-3" onSubmit={e => { e.preventDefault(); void change(false) }}>
      <h3 className="font-semibold">{selected.kind === BRAIN ? 'Use a Brain folder as the Team brain' : selected.kind === PAGE ? (selected.id ? 'Edit company page' : 'Add a company page') : selected.id ? 'Edit source' : 'Add a source'}</h3>
      <p className="text-xs text-muted-foreground">Everyone in this Team will see the name, {selected.kind === BRAIN || selected.kind === PAGE ? 'Brain path' : 'link'} and purpose. This doesn’t grant access.</p>
      {selected.kind === BRAIN || selected.kind === PAGE ? <label className="block text-xs">{selected.kind === BRAIN ? 'Brain folder' : 'Brain page'}
        <input className={field} required placeholder={selected.kind === BRAIN ? 'Shared/Teams/…' : 'Shared/Company/pricing.md'} maxLength={500} value={selected.path} onChange={e => select({ ...selected, path: e.target.value })} />
      </label> : <label className="block text-xs">Slack channel, Linear project, Notion page or Google Doc
        <input className={field} required type="url" placeholder="https://…" maxLength={1200} value={selected.url} onChange={e => select({ ...selected, url: e.target.value })} />
      </label>}
      <label className="block text-xs">Name<input required={selected.kind !== BRAIN && selected.kind !== PAGE} className={field} maxLength={90} value={selected.title} onChange={e => select({ ...selected, title: e.target.value })} /></label>
      <label className="block text-xs">When should agents use it?
        <textarea required={selected.kind !== BRAIN && selected.kind !== PAGE} className={field} maxLength={200} rows={3} placeholder="Check here for launch decisions" value={selected.purpose} onChange={e => select({ ...selected, purpose: e.target.value })} />
      </label>
      <button className="w-full rounded-md bg-primary px-2 py-2 text-sm font-medium text-primary-foreground disabled:opacity-50" disabled={busy}>{busy ? 'Saving…' : selected.id ? 'Save changes' : 'Add to Team context'}</button>
    </form> : <>
      <h3 className="font-semibold">{selected.title}</h3>
      <p className="text-xs text-muted-foreground">{selected.kind === PAGE ? 'Company Brain' : selected.kind} · {selected.kind === 'GitHub' ? 'Discovered from Team repositories and trackers' : selected.path ? selected.path : selected.url ? 'Added by the Team' : 'Available in this project'}</p>
      {selected.purpose && <p>{selected.purpose}</p>}
      {selected.kind === 'GitHub' && selected.url ? <div className="flex flex-wrap gap-1">
        {['Repository', 'Issues', 'Pull requests', 'Commits'].map((label, i) =>
          <a key={label} className={link} href={selected.url + ['', '/issues', '/pulls', '/commits'][i]} target="_blank" rel="noreferrer">{label} ↗</a>)}
      </div> : selected.path ? <button type="button" className={link} onClick={() => openProductWorkspace('knowledgebase')}>Open Brain ↗</button> : selected.url && <a className={link} href={selected.url} target="_blank" rel="noreferrer">Open source ↗</a>}
      <button type="button" className={link} onClick={() => {
        const prompt = 'Use team_sync action=context and explain what this source is for: ' + JSON.stringify({ kind: selected.kind, id: selected.id }) + '. Do not run anything or change access.'
        if (!sendToOpenChat(projectId, prompt)) fail('Open your own chat in this project first.')
      }}>Ask in this chat →</button>
      {selected.kind !== 'GitHub' && (selected.url || selected.path) && <div className="flex flex-wrap justify-between gap-1 border-t border-border pt-2">
        <button type="button" disabled={busy} className={link} onClick={() => show(selected, true)}>Edit</button>
        <button type="button" disabled={busy} className="text-xs text-destructive" onClick={() => void change(true)}>Remove from context</button>
      </div>}
    </>}
    {error}
  </div>
  const available = catalog.available ?? []
  const groups = [
    { name: 'GitHub repositories', items: available.filter(item => item.kind === 'GitHub') },
    { name: 'Apps', items: available.filter(item => item.kind === 'App') },
    { name: 'Workflows', items: available.filter(item => item.kind === 'Workflow') },
  ]
  const count = catalog.sources.length + groups.reduce((total, group) => total + group.items.length, 0)
  const term = query.trim().toLowerCase()
  const matches = (item: Source) => [item.title, item.kind, item.purpose].join(' ').toLowerCase().includes(term)
  const teamBrain = catalog.sources.find(item => item.kind === BRAIN)
  const pages = catalog.sources.filter(item => item.kind === PAGE && matches(item))
  const sources = catalog.sources.filter(item => item.kind !== BRAIN && item.kind !== PAGE && matches(item))
  const ask = () => { if (!sendToOpenChat(projectId, askBrain)) fail('Open your own chat in this project first.') }
  const shown = groups.map(group => ({ ...group, items: group.items.filter(matches) })).filter(group => group.items.length)
  const rows = (items: Source[]) => <div className="divide-y divide-border">{items.map(item =>
    <SourceRow key={item.kind + ':' + item.id} item={item} open={() => show(item)} />
  )}</div>
  return <div className="space-y-2 text-sm">
    <div className="flex flex-wrap items-center gap-1">
      <h3 className="font-semibold">Context</h3>
      <button type="button" className="rounded p-1 text-muted-foreground hover:bg-muted" aria-label="Refresh context" onClick={() => reload(n => n + 1)}><RefreshCw className="h-3.5 w-3.5" /></button>
      <button type="button" className={link + ' ml-auto inline-flex items-center'} onClick={() => show(empty, true)}><Plus className="h-3.5 w-3.5" /> Add source</button>
    </div>
    <p className="text-xs text-muted-foreground">Tell agents where to look. Adding a source doesn’t change who can open it.</p>
    {catalog.unavailable?.map(kind => <p key={kind} className="text-xs text-muted-foreground">{kind} couldn’t load. Try refreshing.</p>)}
    {/* Behind the team_brain feature flag (#8043): the server says whether the Team brain is on here. */}
    {catalog.team_brain_on && !term && <div className="rounded-lg border border-primary/40 bg-primary/5 p-2.5">
      <div className="flex items-center gap-2">
        <BookOpen className="h-4 w-4 shrink-0 text-primary" />
        <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">
          <span className="block font-medium">{teamBrain ? 'Team brain' : 'No Team brain yet'}</span>
          <span className="block text-xs text-muted-foreground">{teamBrain ? 'Brain folder · ' + teamBrain.path : 'One place for what this Team knows. Agents answer from it; new teammates start there.'}</span>
        </span>
      </div>
      <div className="mt-2 flex flex-wrap gap-1">{teamBrain ? <>
        <button type="button" className={link} onClick={() => openProductWorkspace('knowledgebase')}>Open ↗</button>
        <button type="button" className={link} onClick={ask}>Ask</button>
        <button type="button" className={link + ' ml-auto'} onClick={() => show(teamBrain)}>Details</button>
      </> : <>
        <button type="button" disabled={busy} className="rounded-md bg-primary px-2 py-1 text-xs font-medium text-primary-foreground disabled:opacity-50" onClick={() => void change(false, { ...empty, kind: BRAIN, path: '' })}>{busy ? 'Setting up…' : 'Set up Team brain'}</button>
        <button type="button" disabled={busy} className={link} onClick={() => show({ ...empty, kind: BRAIN, path: '' }, true)}>Use a Brain folder</button>
      </>}</div>
      {error}
    </div>}
    {catalog.team_brain_on && (pages.length > 0 || !term) && <div>
      <div className="flex items-center gap-1 pt-1"><span className="text-xs font-medium text-muted-foreground">Company pages this Team relies on</span>
        {!term && <button type="button" className={link + ' ml-auto'} onClick={() => show(emptyPage, true)}>+ Add</button>}</div>
      {rows(pages)}
    </div>}
    {(count > 8 || query) && <input className={field} type="search" aria-label="Find a source" placeholder="Find a source" value={query} onChange={e => search(e.target.value)} />}
    {sources.length > 0 ? rows(sources) : !term ? !count && <p className="text-xs">Start with a channel, project or document.</p> : !shown.length && <p className="text-xs">No matches</p>}
    {shown.map(group => <details key={group.name + (term ? '-search' : '')} open={!!term || (group.name === 'GitHub repositories' && group.items.length === 1)} className="border-t border-border">
      <summary className="cursor-pointer py-2 text-sm font-medium">{group.name} · {group.items.length}</summary>
      {rows(group.items)}
    </details>)}
    {!term && <button type="button" className={link} onClick={onAgents}>Always-on agents →</button>}
  </div>
}
