import { useEffect, useRef, useState, type ReactNode } from 'react'
import { Check, ChevronRight, MoreHorizontal } from 'lucide-react'
import api from '../../../services/api'
import { Avatar, type AvatarFields } from '../../../components/ui/Avatar'
import { openSidebarProject } from '../../../components/workspace/SidebarServerGroup'
import { teamOnboardingApi, type CompanyTeamDefaultsSummary } from '../../../api/teamOnboarding'
import { teamFailure } from '../teamApi'
import { useCompanyPageStore } from './companyPageStore'

// Company Teams (#8127): groups of people made once here and added whole to projects' People. One row per Team, closed
// by default; opened, it shows its people next to the projects it works on. The server says whether the feature is on,
// who may rename or delete each Team, which projects each works on and whether the viewer may open them, and (for
// admins) who is in no Team; this section only shows and sends.
type TeamPerson = AvatarFields & { user_id: string; name: string; email?: string; you?: boolean }
type TeamProject = { id: string; name: string; can_open?: boolean }
type CompanyTeam = { id: string; name: string; people: TeamPerson[]; projects?: TeamProject[]; created_by: string; can_manage?: boolean }
type CompanyTeamsView = { on: boolean; intro?: string; can_create?: boolean; teams: CompanyTeam[]; note?: string; team?: CompanyTeam; unassigned_people?: number; unassigned?: TeamPerson[] }
type DirectoryPerson = AvatarFields & { id: string; username: string; email?: string }
type Send = (method: 'post' | 'put' | 'delete', path: string, body?: object) => Promise<CompanyTeamsView | undefined>

const PEOPLE_SHOWN = 5
const SEARCH_FROM = 8
const people = (n: number) => `${n} ${n === 1 ? 'person' : 'people'}`
const linkClass = 'text-xs font-medium text-primary hover:underline disabled:opacity-50'

export function CompanyTeamsSection() {
  const [view, setView] = useState<CompanyTeamsView>()
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [naming, setNaming] = useState(false)
  const [name, setName] = useState('')
  const [opened, setOpened] = useState<string[]>([])
  const [adding, setAdding] = useState('')

  useEffect(() => {
    let active = true
    api.get<CompanyTeamsView>('/api/company-teams', { skipSessionContext: true }).then(r => { if (active) setView(r.data) }).catch(() => undefined)
    return () => { active = false }
  }, [])

  const send: Send = async (method, path, body) => {
    setBusy(true)
    setError('')
    try {
      const r = await api.request<CompanyTeamsView>({ method, url: `/api/company-teams${path}`, data: body, skipSessionContext: true })
      setView(r.data)
      return r.data
    } catch (e) {
      setError(teamFailure(e).message)
      return undefined
    } finally {
      setBusy(false)
    }
  }
  const openTeam = (id: string) => setOpened(list => list.includes(id) ? list : [...list, id])

  if (!view?.on) return null
  const teamsOf = new Map<string, string[]>()
  for (const t of view.teams) for (const p of t.people) teamsOf.set(p.user_id, [...(teamsOf.get(p.user_id) || []), t.name])
  // Only admins get the people in no Team (unassigned_people is their count); for everyone else the row doesn't show.
  const admin = typeof view.unassigned_people === 'number'
  const unassigned = view.unassigned || []
  return <section aria-label="Company Teams" className="mx-auto w-full max-w-5xl px-4 pt-4 sm:px-6">
    <div className="flex flex-wrap items-end justify-between gap-3">
      <div className="min-w-0">
        <h2 className="text-sm font-semibold">Teams</h2>
        {view.intro && <p className="mt-0.5 text-xs text-muted-foreground">{view.intro}</p>}
      </div>
      {view.can_create && <button type="button" disabled={busy} onClick={() => setNaming(!naming)} className="shrink-0 rounded-md bg-primary px-3 py-1.5 text-xs font-semibold text-primary-foreground hover:opacity-90 disabled:opacity-50">+ New Team</button>}
    </div>
    {naming && <form className="mt-3 flex flex-wrap items-center gap-2" onSubmit={async e => {
      e.preventDefault()
      const next = await send('post', '', { name })
      if (next) { setName(''); setNaming(false); if (next.team) openTeam(next.team.id) }
    }}>
      <input aria-label="Team name" autoFocus placeholder="Engineering" value={name} onChange={e => setName(e.target.value)} className="min-w-0 rounded-md border border-border bg-background px-2 py-1 text-xs" />
      <button type="submit" disabled={busy || !name.trim()} className="rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground disabled:opacity-50">Create</button>
      <button type="button" onClick={() => { setNaming(false); setName('') }} className="rounded-md border border-border px-2.5 py-1 text-xs hover:bg-muted">Cancel</button>
    </form>}
    {view.note && <p className="mt-2 text-xs text-muted-foreground">{view.note}</p>}
    {error && <p role="alert" className="mt-2 text-xs text-destructive">{error}</p>}
    {view.teams.length === 0 && <p className="mt-3 rounded-xl border border-dashed border-border px-4 py-3 text-xs text-muted-foreground">No Teams yet.</p>}
    {(view.teams.length > 0 || admin) && <ul className="mt-3 divide-y divide-border rounded-xl border border-border [&>li:first-child>*:first-child]:rounded-t-xl [&>li:last-child>*:last-child]:rounded-b-xl">
      {view.teams.map(t => <TeamRow key={t.id} team={t} open={opened.includes(t.id)} busy={busy} send={send} teamsOf={teamsOf}
        adding={adding === t.id} setAdding={on => setAdding(on ? t.id : '')}
        onToggle={() => setOpened(list => list.includes(t.id) ? list.filter(id => id !== t.id) : [...list, t.id])}
        onOpen={() => openTeam(t.id)} />)}
      {admin && <NotInATeam people={unassigned} teams={view.teams} busy={busy} send={send} newTeam={() => setNaming(true)} />}
    </ul>}
  </section>
}

function TeamRow({ team, open, busy, send, teamsOf, adding, setAdding, onToggle, onOpen }: {
  team: CompanyTeam; open: boolean; busy: boolean; send: Send; teamsOf: Map<string, string[]>
  adding: boolean; setAdding: (on: boolean) => void; onToggle: () => void; onOpen: () => void
}) {
  const [renaming, setRenaming] = useState(false)
  const [defaults, setDefaults] = useState<CompanyTeamDefaultsSummary | null>(null)
  const showForTeam = useCompanyPageStore(state => state.showForTeam)
  const projects = team.projects || []
  const youIn = team.people.some(p => p.you)
  useEffect(() => {
    if (!open) return
    let active = true
    teamOnboardingApi.companyTeamDefaultsSummary(team.id).then(res => { if (active) setDefaults(res) }).catch(() => undefined)
    return () => { active = false }
  }, [open, team.id])
  const startAdding = () => { onOpen(); setAdding(true) }
  const startRenaming = () => { onOpen(); setRenaming(true) }
  const remove = () => { if (window.confirm(`Delete the ${team.name} Team? People keep their own projects. Anyone who worked in a project only through this Team leaves it.`)) void send('delete', `/${encodeURIComponent(team.id)}`) }
  const panelId = `company-team-${team.id}`
  return <li>
    <div className="flex items-center gap-3 bg-card px-3.5 py-3 hover:bg-muted/50">
      <button type="button" aria-expanded={open} aria-controls={panelId} onClick={onToggle} className="flex min-w-0 flex-1 items-center gap-3 text-left">
        <ChevronRight aria-hidden="true" className={`h-4 w-4 shrink-0 text-muted-foreground transition-transform ${open ? 'rotate-90' : ''}`} />
        <Faces people={team.people} />
        <span className="min-w-0 flex-1">
          <span className="block truncate text-sm font-semibold">{team.name}</span>
          <span className="block truncate text-xs text-muted-foreground">{people(team.people.length)} · {projects.length ? `${projects.length} ${projects.length === 1 ? 'project' : 'projects'}` : 'no projects yet'}</span>
        </span>
        {youIn && <span className="shrink-0 whitespace-nowrap rounded-full border border-green-600/40 px-2 py-px text-[11px] text-green-700 dark:text-green-400">You're in it</span>}
      </button>
      <Menu label={`More for the ${team.name} Team`} items={[{ label: 'Add people', run: startAdding },
        ...(team.can_manage ? [{ label: 'Rename', run: startRenaming }, { label: 'Delete Team', run: remove, danger: true }] : [])]} />
    </div>
    {open && <div id={panelId} className="bg-background px-3.5 pb-4 pt-1 sm:pl-[3.25rem]">
      <div className="grid gap-5 md:grid-cols-[1.3fr_1fr]">
        <TeamPeople team={team} busy={busy} send={send} teamsOf={teamsOf} adding={adding} setAdding={setAdding} />
        <div className="min-w-0">
          <Label>Works on{projects.length ? ` · ${projects.length}` : ''}</Label>
          {projects.length
            ? <ul>{projects.map(p => <li key={p.id} className="border-b border-dashed border-border py-1.5 text-xs last:border-b-0">
              {p.can_open
                ? <button type="button" onClick={() => { useCompanyPageStore.getState().setOpen(false); openSidebarProject('crew', p.id) }} className="max-w-full truncate text-left hover:underline">{p.name}</button>
                : <span className="block truncate">{p.name}</span>}
            </li>)}</ul>
            : <p className="py-1.5 text-xs text-muted-foreground">No project uses this Team yet. When you start an online project, pick <b className="font-semibold text-foreground">Everyone in {team.name}</b> under "Just me ▾", or add the Team in a project's People.</p>}
          {defaults && (
            <div className="mt-3">
              <Label>Team defaults</Label>
              <div className="mt-1 flex flex-wrap gap-1.5">
                <button
                  type="button"
                  onClick={() => showForTeam('skills', { id: team.id, name: team.name })}
                  className="rounded-md border border-border bg-card px-2 py-1 text-[11px] font-medium text-foreground hover:bg-muted"
                >
                  {defaults.skills_count + defaults.plugins_count} Skills &amp; Plugins →
                </button>
                <button
                  type="button"
                  onClick={() => showForTeam('vault', { id: team.id, name: team.name }, 'keys')}
                  className="rounded-md border border-border bg-card px-2 py-1 text-[11px] font-medium text-foreground hover:bg-muted"
                >
                  {defaults.vault_keys_count} Vault Keys →
                </button>
                <button
                  type="button"
                  onClick={() => showForTeam('vault', { id: team.id, name: team.name }, 'mcps')}
                  className="rounded-md border border-border bg-card px-2 py-1 text-[11px] font-medium text-foreground hover:bg-muted"
                >
                  {defaults.mcps_count} Vault MCPs →
                </button>
              </div>
            </div>
          )}
          {team.can_manage
            ? <>
              <Label>Team</Label>
              {renaming
                ? <RenameForm team={team} busy={busy} send={send} done={() => setRenaming(false)} />
                : <button type="button" disabled={busy} onClick={() => setRenaming(true)} className="flex w-full items-center justify-between border-b border-dashed border-border py-1.5 text-left text-xs hover:text-foreground">Rename<span aria-hidden="true" className="text-muted-foreground">›</span></button>}
              <button type="button" disabled={busy} onClick={remove} className="flex w-full flex-wrap items-center justify-between gap-2 py-1.5 text-left text-xs text-destructive">Delete Team<span className="text-muted-foreground">people keep their projects</span></button>
            </>
            : <p className="mt-4 text-xs text-muted-foreground">Made by {team.created_by}. Its maker or an admin can rename or delete it.</p>}
        </div>
      </div>
    </div>}
  </li>
}

function TeamPeople({ team, busy, send, teamsOf, adding, setAdding }: { team: CompanyTeam; busy: boolean; send: Send; teamsOf: Map<string, string[]>; adding: boolean; setAdding: (on: boolean) => void }) {
  const [search, setSearch] = useState('')
  const [all, setAll] = useState(false)
  const query = search.trim().toLowerCase()
  const found = query ? team.people.filter(p => `${p.name} ${p.email || ''}`.toLowerCase().includes(query)) : team.people
  const shown = all || query ? found : found.slice(0, PEOPLE_SHOWN)
  return <div className="min-w-0">
    <Label action={<button type="button" disabled={busy} onClick={() => setAdding(!adding)} className={linkClass}>+ Add people</button>}>People · {team.people.length}</Label>
    {adding && <AddPeople team={team} busy={busy} send={send} teamsOf={teamsOf} close={() => setAdding(false)} />}
    {team.people.length > SEARCH_FROM && <input aria-label={`Search people in ${team.name}`} placeholder={`Search ${people(team.people.length)}`} value={search} onChange={e => setSearch(e.target.value)} className="mb-1 w-full rounded-md border border-border bg-background px-2.5 py-1.5 text-xs" />}
    {!team.people.length && <p className="py-1.5 text-xs text-muted-foreground">Nobody is in this Team yet.</p>}
    {query && !found.length && <p className="py-1.5 text-xs text-muted-foreground">Nobody here matches "{search.trim()}".</p>}
    <ul>{shown.map(p => <li key={p.user_id} className="flex min-w-0 items-center gap-2.5 rounded-md px-1 py-1 hover:bg-muted/50">
      <Avatar name={p.name} avatar_url={p.avatar_url} avatar_icon={p.avatar_icon} avatar_color={p.avatar_color} className="h-6 w-6 text-[10px]" />
      <span className="min-w-0 flex-1 truncate text-xs">{p.name}{p.you ? <span className="text-muted-foreground"> · you</span> : p.email && p.email !== p.name ? <span className="text-muted-foreground"> {p.email}</span> : null}</span>
      <Menu label={`More for ${p.name}`} items={[{ label: `Remove from ${team.name}`, danger: true, run: () => void send('delete', `/${encodeURIComponent(team.id)}/people/${encodeURIComponent(p.user_id)}`) }]} />
    </li>)}</ul>
    {!all && !query && team.people.length > PEOPLE_SHOWN && <button type="button" onClick={() => setAll(true)} className="mt-1 px-1 text-xs text-muted-foreground hover:text-foreground">Show all {team.people.length} ›</button>}
  </div>
}

// "+ Add people": tick several people at the company, then add them with the existing one-person route, one call each.
function AddPeople({ team, busy, send, teamsOf, close }: { team: CompanyTeam; busy: boolean; send: Send; teamsOf: Map<string, string[]>; close: () => void }) {
  const [directory, setDirectory] = useState<DirectoryPerson[]>()
  const [failed, setFailed] = useState('')
  const [search, setSearch] = useState('')
  const [picked, setPicked] = useState<string[]>([])
  useEffect(() => {
    let active = true
    api.get<{ users: DirectoryPerson[] }>('/api/users/directory', { skipSessionContext: true }).then(r => { if (active) setDirectory(r.data.users || []) }).catch(e => { if (active) setFailed(teamFailure(e).message) })
    return () => { active = false }
  }, [])
  const inTeam = new Set(team.people.map(p => p.user_id))
  const query = search.trim().toLowerCase()
  const rows = (directory || []).filter(p => `${p.username} ${p.email || ''}`.toLowerCase().includes(query))
    .sort((a, b) => Number(inTeam.has(a.id)) - Number(inTeam.has(b.id)) || Number(teamsOf.has(a.id)) - Number(teamsOf.has(b.id)))
  const toAdd = picked.filter(id => !inTeam.has(id))
  // Stops at the first refusal and stays open; whoever was added already shows as already in the Team.
  const add = async () => {
    for (const id of toAdd) if (!await send('post', `/${encodeURIComponent(team.id)}/people`, { person: id })) return
    close()
  }
  return <div className="mb-2 rounded-xl border border-border bg-popover p-2 shadow-lg">
    <input aria-label="Search people at the company" autoFocus placeholder="Search people at the company" value={search} onChange={e => setSearch(e.target.value)} className="w-full rounded-md border border-border bg-background px-2.5 py-1.5 text-xs" />
    {failed && <p role="alert" className="px-1.5 pt-2 text-xs text-destructive">{failed}</p>}
    {!directory && !failed && <p role="status" className="px-1.5 pt-2 text-xs text-muted-foreground">Loading people…</p>}
    {directory && !rows.length && <p className="px-1.5 pt-2 text-xs text-muted-foreground">Nobody matches "{search.trim()}".</p>}
    <div className="mt-1 max-h-56 overflow-auto">{rows.map(p => {
      const already = inTeam.has(p.id)
      const other = (teamsOf.get(p.id) || []).filter(n => n !== team.name)
      return <label key={p.id} className={`flex min-w-0 items-center gap-2 rounded-md px-1.5 py-1.5 text-xs ${already ? 'text-muted-foreground' : 'cursor-pointer hover:bg-muted'}`}>
        <input type="checkbox" disabled={already || busy} checked={already || picked.includes(p.id)} onChange={e => setPicked(list => e.target.checked ? [...list, p.id] : list.filter(id => id !== p.id))} className="h-3.5 w-3.5 shrink-0 accent-primary" />
        <span className="min-w-0 truncate">{p.username}<span className="text-muted-foreground">{already ? ` · already in ${team.name}` : other.length ? ` · ${other.join(', ')}` : ''}</span></span>
      </label>
    })}</div>
    <div className="mt-2 flex justify-end gap-2">
      <button type="button" onClick={close} className="rounded-md border border-border px-2.5 py-1 text-xs hover:bg-muted">Cancel</button>
      <button type="button" disabled={busy || !toAdd.length} onClick={() => void add()} className="rounded-md bg-primary px-2.5 py-1 text-xs font-semibold text-primary-foreground disabled:opacity-50">{toAdd.length ? `Add ${people(toAdd.length)}` : 'Add people'}</button>
    </div>
  </div>
}

// "Not in a Team" (admins only): the people at the company in no Team, closed by default, at the bottom of the list. Each
// has "Add to a Team", which uses the same one-person route as a Team's "+ Add people".
function NotInATeam({ people: list, teams, busy, send, newTeam }: { people: TeamPerson[]; teams: CompanyTeam[]; busy: boolean; send: Send; newTeam: () => void }) {
  const [open, setOpen] = useState(false)
  const [search, setSearch] = useState('')
  if (!list.length) return <li><div className="flex items-center gap-3 bg-card px-3.5 py-3 text-xs text-muted-foreground">
    <Check aria-hidden="true" className="h-4 w-4 shrink-0 text-green-600 dark:text-green-400" />Everyone is in a Team
  </div></li>
  const query = search.trim().toLowerCase()
  const shown = query ? list.filter(p => `${p.name} ${p.email || ''}`.toLowerCase().includes(query)) : list
  const addTo = (person: TeamPerson) => teams.length
    ? teams.map(t => ({ label: t.name, run: () => void send('post', `/${encodeURIComponent(t.id)}/people`, { person: person.user_id }) }))
    : [{ label: '+ New Team', run: newTeam }]
  return <li>
    <button type="button" aria-expanded={open} aria-controls="company-teams-not-in-a-team" onClick={() => setOpen(!open)} className="flex w-full min-w-0 items-center gap-3 bg-muted/30 px-3.5 py-3 text-left hover:bg-muted/50">
      <ChevronRight aria-hidden="true" className={`h-4 w-4 shrink-0 text-muted-foreground transition-transform ${open ? 'rotate-90' : ''}`} />
      <span className="opacity-70"><Faces people={list} /></span>
      <span className="min-w-0 flex-1">
        <span className="block truncate text-sm font-semibold text-muted-foreground">Not in a Team</span>
        <span className="block truncate text-xs text-muted-foreground">{people(list.length)}</span>
      </span>
    </button>
    {open && <div id="company-teams-not-in-a-team" className="bg-background px-3.5 pb-4 pt-2 sm:pl-[3.25rem]">
      {list.length > SEARCH_FROM && <input aria-label="Search people not in a Team" placeholder={`Search ${people(list.length)}`} value={search} onChange={e => setSearch(e.target.value)} className="mb-1 w-full rounded-md border border-border bg-background px-2.5 py-1.5 text-xs" />}
      {query && !shown.length && <p className="py-1.5 text-xs text-muted-foreground">Nobody here matches "{search.trim()}".</p>}
      <ul>{shown.map(p => <li key={p.user_id} className="flex min-w-0 items-center gap-2.5 rounded-md px-1 py-1 hover:bg-muted/50">
        <Avatar name={p.name} avatar_url={p.avatar_url} avatar_icon={p.avatar_icon} avatar_color={p.avatar_color} className="h-6 w-6 text-[10px]" />
        <span className="min-w-0 flex-1 truncate text-xs">{p.name}{p.you ? <span className="text-muted-foreground"> · you</span> : p.email && p.email !== p.name ? <span className="text-muted-foreground"> {p.email}</span> : null}</span>
        <Menu label={`Add to a Team, ${p.name}`} text="Add to a Team" disabled={busy} items={addTo(p)} />
      </li>)}</ul>
    </div>}
  </li>
}

function RenameForm({ team, busy, send, done }: { team: CompanyTeam; busy: boolean; send: Send; done: () => void }) {
  const [name, setName] = useState(team.name)
  return <form className="flex flex-wrap items-center gap-2 border-b border-dashed border-border py-1.5" onSubmit={async e => { e.preventDefault(); if (await send('put', `/${encodeURIComponent(team.id)}`, { name })) done() }}>
    <input aria-label="New Team name" autoFocus value={name} onChange={e => setName(e.target.value)} className="min-w-0 flex-1 rounded-md border border-border bg-background px-2 py-1 text-xs" />
    <button type="submit" disabled={busy || !name.trim() || name.trim() === team.name} className="rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground disabled:opacity-50">Save</button>
    <button type="button" onClick={done} className="rounded-md border border-border px-2.5 py-1 text-xs hover:bg-muted">Cancel</button>
  </form>
}

function Faces({ people: list }: { people: TeamPerson[] }) {
  const rest = list.length - 3
  return <span aria-hidden="true" className="flex shrink-0">
    {list.slice(0, 3).map((p, i) => <Avatar key={p.user_id} name={p.name} avatar_url={p.avatar_url} avatar_icon={p.avatar_icon} avatar_color={p.avatar_color} className={`h-6 w-6 text-[10px] ring-2 ring-card ${i ? '-ml-1.5' : ''}`} />)}
    {rest > 0 && <span className="-ml-1.5 inline-flex h-6 min-w-6 items-center justify-center rounded-full bg-muted px-1 text-[10px] font-semibold text-muted-foreground ring-2 ring-card">+{rest}</span>}
  </span>
}

function Label({ children, action }: { children: ReactNode; action?: ReactNode }) {
  return <div className="mb-1.5 mt-3 flex items-center justify-between gap-2">
    <span className="text-[11px] font-medium uppercase tracking-wide text-muted-foreground">{children}</span>
    {action}
  </div>
}

type MenuEntry = { label: string; run: () => void; danger?: boolean }

function Menu({ label, items, text, disabled }: { label: string; items: MenuEntry[]; text?: string; disabled?: boolean }) {
  const [open, setOpen] = useState(false)
  const ref = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (!open) return
    const away = (e: MouseEvent) => { if (!ref.current?.contains(e.target as Node)) setOpen(false) }
    const esc = (e: KeyboardEvent) => { if (e.key === 'Escape') setOpen(false) }
    document.addEventListener('mousedown', away)
    document.addEventListener('keydown', esc)
    return () => { document.removeEventListener('mousedown', away); document.removeEventListener('keydown', esc) }
  }, [open])
  return <div ref={ref} className="relative shrink-0">
    {text
      ? <button type="button" aria-label={label} aria-haspopup="menu" aria-expanded={open} disabled={disabled} onClick={() => setOpen(!open)} className="rounded-md border border-border px-2 py-0.5 text-xs text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50">{text} ▾</button>
      : <button type="button" aria-label={label} aria-haspopup="menu" aria-expanded={open} onClick={() => setOpen(!open)} className="grid h-6 w-7 place-items-center rounded-md border border-border text-muted-foreground hover:bg-muted hover:text-foreground">
        <MoreHorizontal aria-hidden="true" className="h-3.5 w-3.5" />
      </button>}
    {open && <div role="menu" className="absolute right-0 top-7 z-20 w-52 rounded-lg border border-border bg-popover p-1 shadow-lg">
      {items.map((item, i) => <button key={`${i}:${item.label}`} type="button" role="menuitem" onClick={() => { setOpen(false); item.run() }} className={`block w-full truncate rounded-md px-2.5 py-1.5 text-left text-xs hover:bg-muted ${item.danger ? 'text-destructive' : ''}`}>{item.label}</button>)}
    </div>}
  </div>
}
