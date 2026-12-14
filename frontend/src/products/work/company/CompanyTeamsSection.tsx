import { useEffect, useState } from 'react'
import { Users, X } from 'lucide-react'
import api from '../../../services/api'
import { teamFailure } from '../teamApi'

// Company Teams (#8127): groups of people made once here and added whole to projects' People. The server says whether
// the feature is on, who may rename or delete each Team, and writes every line; this section only shows and sends.
type TeamPerson = { user_id: string; name: string; email?: string; you?: boolean }
type CompanyTeam = { id: string; name: string; people: TeamPerson[]; created_by: string; can_manage?: boolean }
type CompanyTeamsView = { on: boolean; intro?: string; can_create?: boolean; teams: CompanyTeam[]; note?: string }
type DirectoryPerson = { id: string; username: string; email?: string }

export function CompanyTeamsSection() {
  const [view, setView] = useState<CompanyTeamsView>()
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [naming, setNaming] = useState(false)
  const [name, setName] = useState('')
  const [adding, setAdding] = useState('')
  const [directory, setDirectory] = useState<DirectoryPerson[]>([])
  const [search, setSearch] = useState('')

  useEffect(() => {
    let active = true
    api.get<CompanyTeamsView>('/api/company-teams', { skipSessionContext: true }).then(r => { if (active) setView(r.data) }).catch(() => undefined)
    return () => { active = false }
  }, [])
  useEffect(() => {
    if (!adding || directory.length) return
    api.get<{ users: DirectoryPerson[] }>('/api/users/directory', { skipSessionContext: true }).then(r => setDirectory(r.data.users || [])).catch(e => setError(teamFailure(e).message))
  }, [adding, directory.length])

  const send = async (method: 'post' | 'put' | 'delete', path: string, body?: object) => {
    setBusy(true)
    setError('')
    try {
      const r = await api.request<CompanyTeamsView>({ method, url: `/api/company-teams${path}`, data: body, skipSessionContext: true })
      setView(r.data)
      return true
    } catch (e) {
      setError(teamFailure(e).message)
      return false
    } finally {
      setBusy(false)
    }
  }

  if (!view?.on) return null
  const team = view.teams.find(t => t.id === adding)
  const inTeam = new Set(team?.people.map(p => p.user_id) || [])
  return <section aria-label="Company Teams" className="mx-auto w-full max-w-6xl px-4 pt-4 sm:px-6">
    <div className="flex flex-wrap items-center gap-2">
      <h2 className="flex-1 text-sm font-semibold">Company Teams</h2>
      {view.can_create && <button type="button" disabled={busy} onClick={() => setNaming(!naming)} className="rounded-md border border-border bg-background px-2.5 py-1 text-xs font-medium hover:bg-muted">+ New Team</button>}
    </div>
    {view.intro && <p className="mt-1 text-xs text-muted-foreground">{view.intro}</p>}
    {naming && <form className="mt-2 flex items-center gap-2" onSubmit={async e => { e.preventDefault(); if (await send('post', '', { name })) { setName(''); setNaming(false) } }}>
      <input aria-label="Team name" autoFocus placeholder="Engineering" value={name} onChange={e => setName(e.target.value)} className="rounded-md border border-border bg-background px-2 py-1 text-xs" />
      <button type="submit" disabled={busy || !name.trim()} className="rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground">Create</button>
    </form>}
    {view.note && <p className="mt-2 text-xs text-muted-foreground">{view.note}</p>}
    {error && <p role="alert" className="mt-2 text-xs text-destructive">{error}</p>}
    {!view.teams.length && <p className="mt-2 text-xs text-muted-foreground">No Teams yet.</p>}
    <div className="mt-3 grid items-start gap-3 [grid-template-columns:repeat(auto-fill,minmax(18rem,1fr))]">
      {view.teams.map(t => <div key={t.id} className="min-w-0 rounded-xl border border-border bg-card p-3">
        <div className="flex min-w-0 items-center gap-2">
          <Users aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
          <span className="min-w-0 flex-1 truncate text-sm font-semibold">{t.name}</span>
          <span className="shrink-0 text-[11px] text-muted-foreground">{t.people.length} {t.people.length === 1 ? 'person' : 'people'}</span>
          {t.can_manage && <button type="button" aria-label={`Delete the ${t.name} Team`} disabled={busy} onClick={() => { if (window.confirm(`Delete the ${t.name} Team? Its people lose the projects they had only through it.`)) void send('delete', `/${encodeURIComponent(t.id)}`) }} className="rounded p-1 text-muted-foreground hover:bg-muted hover:text-foreground"><X aria-hidden="true" className="h-3.5 w-3.5" /></button>}
        </div>
        <ul className="mt-2 space-y-1">
          {t.people.map(p => <li key={p.user_id} className="flex min-w-0 items-center gap-2 text-xs">
            <span className="min-w-0 flex-1 truncate">{p.name}{p.you ? <span className="text-muted-foreground"> · you</span> : null}</span>
            <button type="button" aria-label={`Remove ${p.name} from ${t.name}`} disabled={busy} onClick={() => void send('delete', `/${encodeURIComponent(t.id)}/people/${encodeURIComponent(p.user_id)}`)} className="rounded p-0.5 text-muted-foreground hover:bg-muted hover:text-foreground"><X aria-hidden="true" className="h-3 w-3" /></button>
          </li>)}
        </ul>
        <button type="button" disabled={busy} onClick={() => { setAdding(adding === t.id ? '' : t.id); setSearch('') }} className="mt-2 rounded-full border border-dashed border-border px-3 py-1 text-xs hover:bg-muted">+ Add person</button>
        {adding === t.id && <div className="mt-2 rounded-xl border border-border bg-popover">
          <input aria-label="Find a person" placeholder="Find a person…" className="w-full border-b border-border bg-transparent px-3 py-2 text-xs" value={search} onChange={e => setSearch(e.target.value)} />
          <div className="max-h-48 overflow-auto">{directory.filter(p => !inTeam.has(p.id) && `${p.username} ${p.email || ''}`.toLowerCase().includes(search.toLowerCase())).map(p =>
            <button key={p.id} type="button" disabled={busy} onClick={() => void send('post', `/${encodeURIComponent(t.id)}/people`, { person: p.id })} className="block w-full px-3 py-2 text-left text-xs hover:bg-muted">{p.username}</button>)}</div>
        </div>}
      </div>)}
    </div>
  </section>
}
