import { useEffect, useRef, useState } from 'react'
import { ArrowLeft, BookOpen, ChevronRight, ExternalLink, Folder, Lock, RefreshCw, Search, Sparkles, Users, X } from 'lucide-react'
import { BrainMark } from '../../products/knowledgebase/BrainMark'
import { TeamBrainActions } from '../../products/work/TeamBrainActions'
import {
  knowledgebaseApi, type BrainDocumentHit, type BrainRepoItem, type BrainReposResponse,
  type BrainRepoSource, type BrainSearchResponse,
} from '../../services/knowledgebaseApi'
import { sendToOpenChat } from '../../utils/agentPurposeDraft'
import { clearBrainCitation, useBrainCitation, type BrainCitationTarget } from '../../utils/brainCitation'
import { openProjectIntegrations } from '../../utils/projectIntegrationNavigation'
import { WorkspaceViewHeader } from './WorkspaceViewHeader'
import { BrainRepoMeta, formatBrainSyncLabel } from './BrainRepoMeta'

type Props = {
  workspacePath: string
  connection?: string
  projectId?: string
  disabled?: boolean
  onAsk?: (message: string) => void
}

const groups = {
  personal: { label: 'Personal', icon: Lock, tone: 'bg-muted text-foreground' },
  project: { label: 'Project', icon: Folder, tone: 'bg-primary/10 text-primary' },
  team: { label: 'Team', icon: Users, tone: 'bg-success/10 text-success' },
  organization: { label: 'Organization', icon: BookOpen, tone: 'bg-warning/10 text-warning' },
}

const brainRefreshSubscribers = new Set<() => void>()
function onBrainWindowRefresh() {
  for (const notify of brainRefreshSubscribers) notify()
}
function subscribeBrainWindowRefresh(notify: () => void): () => void {
  if (typeof window === 'undefined') return () => {}
  if (brainRefreshSubscribers.size === 0) {
    window.addEventListener('focus', onBrainWindowRefresh)
    window.addEventListener('online', onBrainWindowRefresh)
  }
  brainRefreshSubscribers.add(notify)
  return () => {
    brainRefreshSubscribers.delete(notify)
    if (brainRefreshSubscribers.size === 0) {
      window.removeEventListener('focus', onBrainWindowRefresh)
      window.removeEventListener('online', onBrainWindowRefresh)
    }
  }
}
const order = Object.keys(groups) as BrainRepoSource[]
const action = 'inline-flex items-center gap-1.5 rounded-md py-1 font-medium text-primary hover:underline disabled:opacity-50'
const iconButton = 'rounded-md p-1.5 text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50'
const key = (slug: string) => slug.toLowerCase()
const label = (slug: string) => (slug.split('/')[1] || slug).replace(/[-_]+/g, ' ')
const origins = (item: BrainRepoItem) => order.filter(origin =>
  item.source === origin || item.sources?.includes(origin) || (!item.source && !item.sources?.length && origin === 'project'))
const group = (item: BrainRepoItem) => item.source || origins(item)[0] || 'project'

function collectSources(items: BrainRepoItem[]) {
  const sources = new Map<string, BrainRepoItem>()
  for (const item of items) {
    const id = key(item.repo)
    const original = sources.get(id)
    sources.set(id, original ? {
      ...original,
      sources: [...new Set([...origins(original), ...origins(item)])],
      access: item.access.pull ? original.access : item.access,
    } : item)
  }
  return sources
}

function githubLink(item: BrainRepoItem, path?: string) {
  if (!/^[\w.-]+\/[\w.-]+$/.test(item.repo) || item.repo.split('/').some(part => /^\.+$/.test(part))) return
  const root = 'https://github.com/' + item.repo
  if (!path) return root
  const segments = path.split('/')
  if (segments.some(s => !s || s === '.' || s === '..' || s.includes('\\'))) return
  const ref = item.head_sha && /^[a-f0-9]{7,64}$/i.test(item.head_sha) ? item.head_sha : 'HEAD'
  return root + '/blob/' + ref + '/' + segments.map(encodeURIComponent).join('/')
}

function AccessAction({ item, connected }: { item: BrainRepoItem; connected: boolean }) {
  const reason = item.access.reason?.toLowerCase()
  const signIn = !connected || reason === 'no_github_token' || reason?.includes('no github')
  return <div className="flex flex-wrap items-center justify-between gap-x-2 text-muted-foreground">
    {signIn ? 'Needs GitHub access' : 'No GitHub access'}
    {signIn
      ? <button type="button" className={action} onClick={() => openProjectIntegrations('github')}>Connect GitHub</button>
      : <a className={action} href={githubLink(item)} target="_blank" rel="noreferrer">Request access <ExternalLink size={12} /></a>}
  </div>
}

function SourceRow({ item, open }: { item: BrainRepoItem; open?: () => void }) {
  const { icon: Icon, tone } = groups[group(item)]
  const body = <>
    <span className={'shrink-0 rounded-lg p-2 ' + tone}><Icon size={16} /></span>
    <span className="min-w-0 flex-1">
      <span className="block truncate text-sm font-medium capitalize">{label(item.repo)}</span>
      <span className="block truncate text-muted-foreground">{item.repo}</span>
      {open && item.description && <span className="mt-1 line-clamp-2 break-words text-muted-foreground">{item.description}</span>}
    </span>
    {open && <ChevronRight size={15} className="shrink-0 text-muted-foreground" />}
  </>
  const style = 'flex w-full items-center gap-2.5 rounded-lg px-2 py-2 text-left'
  return open
    ? <button type="button" className={style + ' hover:bg-muted'} onClick={open}>{body}</button>
    : <div className={style}>{body}</div>
}

type Selection = BrainCitationTarget & { hit?: BrainDocumentHit }

export function ProjectBrainReposSection({ workspacePath, connection, projectId, disabled, onAsk }: Props) {
  const citation = useBrainCitation(projectId)
  const [selected, select] = useState<Selection>()
  const [query, setQuery] = useState('')
  const [revision, refresh] = useState(0)
  const [catalog, setCatalog] = useState<BrainReposResponse>()
  const [failed, setFailed] = useState(false)
  const [search, setSearch] = useState<{ term: string; result?: BrainSearchResponse }>()
  const [syncing, setSyncing] = useState(false)
  const [notice, setNotice] = useState('')
  const loadedScopeRef = useRef<string>('')
  const hasCatalogRef = useRef(false)
  const term = query.trim()

  useEffect(() => {
    if (citation && projectId) {
      clearBrainCitation(projectId)
      setQuery('')
      select(citation)
    }
  }, [citation, projectId])

  // Refresh grants after returning from GitHub or reconnecting, using one module-level listener pair.
  useEffect(() => subscribeBrainWindowRefresh(() => {
    select(previous => previous && { repo: previous.repo, path: previous.path })
    refresh(n => n + 1)
  }), [])

  // Recheck a citation against this viewer's current catalog, including on repeat clicks.
  // Preserve the loaded catalog on background reloads so the panel and TeamBrainActions do not flicker or remount.
  useEffect(() => {
    const controller = new AbortController()
    const { signal } = controller
    const scopeKey = `${workspacePath}\0${connection || ''}`
    const scopeChanged = loadedScopeRef.current !== scopeKey
    setFailed(false)
    if (scopeChanged) {
      loadedScopeRef.current = scopeKey
      hasCatalogRef.current = false
      setCatalog(undefined)
      setSearch(undefined)
      setNotice('')
    }
    void knowledgebaseApi.brainRepos(workspacePath, signal, connection).then(data => {
      if (!signal.aborted) {
        hasCatalogRef.current = true
        setCatalog(data)
      }
    }, () => {
      if (!signal.aborted && !hasCatalogRef.current) setFailed(true)
    })
    return () => controller.abort()
  }, [workspacePath, connection, revision, citation])

  useEffect(() => {
    if (!term || !catalog?.repos?.length) return
    const controller = new AbortController()
    const { signal } = controller
    const timeout = window.setTimeout(() => {
      void knowledgebaseApi.searchBrainRepos(workspacePath, term, signal, connection).then(result => {
        if (signal.aborted) return
        setSearch({ term, result })
        // A live denial supersedes previously displayed metadata until the next load.
        if (result.skipped_repos?.length) {
          const denied = new Map(result.skipped_repos.map(r => [key(r.repo), r.reason]))
          setCatalog(current => current && {
            ...current,
            repos: current.repos.map(r => denied.has(key(r.repo))
              ? { ...r, access: { ...r.access, pull: false, push: false, reason: denied.get(key(r.repo)) } }
              : r),
          })
        }
      }, () => {
        if (!signal.aborted) setSearch({ term })
      })
    }, 250)
    return () => { window.clearTimeout(timeout); controller.abort() }
  }, [term, workspacePath, connection, catalog?.repos?.length, revision, citation])

  const sources = collectSources(catalog?.repos || [])
  const repos = Array.from(sources.values())
  const current = selected && sources.get(key(selected.repo))
  const active = search?.term === term ? search : undefined
  const hits = (active?.result?.hits || []).filter(hit => sources.get(key(hit.repo))?.access.pull)
  const matches = !term ? [] : repos.filter(item => item.access.pull &&
    [item.repo, label(item.repo), item.description || '', ...origins(item).map(origin => groups[origin].label)]
      .some(value => key(value).includes(key(term))))
  const retry = () => { select(undefined); refresh(n => n + 1) }
  const back = () => { select(undefined); setNotice('') }
  const ask = (prompt: string) => {
    if (disabled) return
    if (projectId && sendToOpenChat(projectId, prompt)) setNotice('Sent to your open chat.')
    else if (onAsk) { onAsk(prompt); setNotice('Drafted in your chat.') }
    else setNotice('Open a chat in this project first.')
  }
  const sync = async (repo: string) => {
    setSyncing(true)
    setNotice('')
    try {
      await knowledgebaseApi.syncBrainRepo(workspacePath, repo, connection)
      select({ repo })
      refresh(n => n + 1)
    } catch {
      setNotice('Could not sync this source. Check your connection and try again.')
    } finally { setSyncing(false) }
  }
  const manage = () => ask('Help me manage Brain sources here. Check brain_repos list for the available scopes. Ask what to connect or change before editing. Only handle personal sources in a private chat.')
  const readable = repos.filter(r => r.access.pull)
  const showTeamActions = Boolean(
    projectId && catalog && !failed && (
      !selected || Boolean(current && current.access.pull && origins(current).includes('team'))
    ),
  )
  const teamActionsRepo = selected && current ? current.repo : undefined
  const teamActionsQuery = selected ? undefined : term
  const manageable = !disabled && (catalog?.can_manage || catalog?.can_manage_personal)
  const manageButton = manageable && (
    <button type="button" className={action} onClick={manage}>
      <Sparkles size={14} />{repos.length ? 'Manage with AI' : 'Set up with AI'}
    </button>
  )

  const detail = (item: BrainRepoItem) => {
    const path = selected?.path
    const url = githubLink(item, path)
    const hit = selected?.hit
    const personal = group(item) === 'personal'
    return <div className="space-y-3">
      <p className="text-muted-foreground">{origins(item).map(s => groups[s].label).join(' · ')}{personal && ' · Only you'}</p>
      <h3 className="break-words text-base font-semibold">{item.repo}</h3>
      {!item.access.pull ? <AccessAction item={item} connected={Boolean(catalog?.github_connected)} /> : <>
        {path && <article className="space-y-1 rounded-lg border p-3">
          {hit?.title && <h4 className="break-words text-sm font-medium">{hit.title}</h4>}
          <p className="break-all text-muted-foreground">{path}</p>
          {hit?.snippet && <p className="whitespace-pre-wrap break-words leading-relaxed">{hit.snippet}</p>}
        </article>}
        {!path && (item.readme_summary || item.description) &&
          <p className="whitespace-pre-wrap break-words leading-relaxed">{item.readme_summary || item.description}</p>}
        <div className="flex flex-wrap items-center justify-between gap-2">
          {url && <a href={url} className={action} target="_blank" rel="noreferrer">Open on GitHub <ExternalLink size={12} /></a>}
          {!disabled && !personal && (
            <button type="button" className={action} onClick={() => ask(
              'Help me explore the Brain source ' + item.repo + '. Use brain_search and cite documents as [Title](#brain/owner/repo/relative/path).'
            )}>Ask in chat</button>
          )}
        </div>
        {personal && <p className="text-muted-foreground">Ask about personal sources in a private chat.</p>}
        <div className="rounded-lg border px-3 py-2">
          <div className="flex items-center justify-between gap-2">
            <span className={item.synced ? 'text-success' : 'text-muted-foreground'}>{formatBrainSyncLabel(item)}</span>
            {!disabled && <button type="button" className={action} disabled={syncing} onClick={() => void sync(item.repo)}>
              <RefreshCw className={syncing ? 'animate-spin' : undefined} size={12} /> {syncing ? 'Syncing…' : 'Sync'}
            </button>}
          </div>
          <BrainRepoMeta item={item} />
        </div>
      </>}
    </div>
  }

  const results = term && <>
    {matches.map(item => <SourceRow key={item.repo} item={item} open={() => select({ repo: item.repo })} />)}
    {hits.map((hit, index) => (
      <button type="button" key={hit.repo + '/' + hit.path + index} className="block w-full space-y-1 rounded-lg px-2 py-2 text-left hover:bg-muted"
        onClick={() => select({ repo: hit.repo, path: hit.path, hit })}>
        <span className="block truncate font-semibold">{hit.title || hit.path}</span>
        <span className="block truncate text-muted-foreground">{hit.repo} · {hit.path}</span>
        <span className="line-clamp-2 break-words">{hit.snippet}</span>
      </button>
    ))}
    {!!repos.length && !active && <p role="status" className="text-muted-foreground">Searching…</p>}
    {active && !active.result && <p role="alert">Couldn’t search documents. <button type="button" className={action} onClick={retry}>Try again</button></p>}
    {(!repos.length || active?.result) && !matches.length && !hits.length &&
      <p className="text-muted-foreground">No matching repositories or documents.</p>}
  </>

  return <section aria-label="Brain" className="min-w-0 space-y-4" onKeyDown={event => {
    if (event.key !== 'Escape' || (!selected && !query)) return
    event.stopPropagation()
    if (selected) back()
    else setQuery('')
  }}>
    <WorkspaceViewHeader bare icon={<BrainMark title="" />} title={selected
      ? <button type="button" onClick={back} className={action}><ArrowLeft size={15} /> Brain</button>
      : 'Brain'} context={!selected && catalog && <span className="text-sm text-muted-foreground">{readable.length}</span>} />
    {failed ? <div role="alert">Couldn’t load your Brains. <button type="button" className={action} onClick={retry}>Try again</button></div>
      : !catalog ? <p role="status">Finding your Brains…</p>
      : selected ? current ? detail(current) : <p role="status">This source isn’t available in this project.</p>
      : <>
        <div className="flex items-center gap-2 rounded-lg border px-2.5 text-muted-foreground focus-within:border-primary">
          <Search size={15} className="shrink-0" />
          <input type="text" placeholder="Search all Brains" aria-label="Search all Brains" autoComplete="off"
            className="min-w-0 flex-1 bg-transparent py-2.5 text-sm text-foreground outline-none"
            value={query} onChange={e => { if (term !== e.target.value.trim()) setSearch(undefined); setQuery(e.target.value) }} />
          {query && <button type="button" className={iconButton} aria-label="Clear search" onClick={() => setQuery('')}><X size={13} /></button>}
        </div>
        {term ? results : <>
          {!repos.length && <div className="rounded-xl border px-3 py-6 text-center">
            <h3 className="mb-2 text-sm font-medium">{manageable ? 'Connect your first Brain' : 'No sources connected yet'}</h3>
            {manageButton}
          </div>}
          {order.map(scope => {
            const items = repos.filter(item => group(item) === scope)
            if (!items.length) return null
            return <section key={scope} aria-label={groups[scope].label}>
              <h3 className="mb-1 flex items-center gap-1 px-2 text-xs font-semibold text-muted-foreground">
                {groups[scope].label}
                {scope === 'personal' && <span className="ml-auto inline-flex items-center gap-1 font-normal"><Lock size={11} /> Only you</span>}
              </h3>
              {items.map(item => item.access.pull
                ? <SourceRow key={item.repo} item={item} open={() => select({ repo: item.repo })} />
                : <div key={item.repo} className="rounded-lg border px-2 pb-2">
                    <SourceRow item={item} />
                    <AccessAction item={item} connected={catalog.github_connected} />
                  </div>)}
            </section>
          })}
        </>}
      </>}
    {showTeamActions && projectId && (
      <TeamBrainActions projectId={projectId} disabled={disabled} repo={teamActionsRepo} query={teamActionsQuery} onAsk={onAsk} />
    )}
    {!failed && catalog && !selected && !!repos.length && <footer className="flex flex-wrap items-center justify-between gap-2 border-t pt-3">
      {!!readable.length && <span className="text-muted-foreground">
        {readable.filter(r => r.synced).length} of {readable.length} synced
      </span>}
      {manageButton}
    </footer>}
    {notice && <p role="status" className="text-muted-foreground">{notice}</p>}
  </section>
}
