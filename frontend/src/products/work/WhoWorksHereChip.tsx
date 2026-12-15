import { useEffect, useRef, useState } from 'react'
import { Check, ChevronDown, Lock, Users } from 'lucide-react'
import api from '../../services/api'

/** The New screen's optional "Who works here" (#8127; owner, 14 Dec: a new project starts private, and the maker may
 * pick Teams and people in the form). Sent with the create request as who_works_here; the server adds them to the new
 * project's People after making it. */
export type WhoWorksHere = { teams: string[]; people: string[]; /** A project made on this Mac: the server it is shared through. */ server?: string }

type TeamPerson = { user_id: string; name: string; you?: boolean }
type CompanyTeam = { id: string; name: string; people: TeamPerson[] }
type DirectoryPerson = { id: string; username: string; email?: string }

export const whoWorksHereEmpty = (value?: WhoWorksHere) => !value || value.teams.length + value.people.length === 0

/** Shown only when the server says company Teams are on; it lists what the server sends and sends the picks. */
export function WhoWorksHereChip({ connection, value, onChange, disabled = false }: {
  /** The server the project is made on, when this Mac makes it there. */
  connection?: string
  value: WhoWorksHere
  onChange: (next: WhoWorksHere) => void
  disabled?: boolean
}) {
  const [teams, setTeams] = useState<CompanyTeam[] | null>(null)
  const [directory, setDirectory] = useState<DirectoryPerson[]>()
  const [open, setOpen] = useState(false)
  const [search, setSearch] = useState('')
  const box = useRef<HTMLDivElement>(null)
  useEffect(() => {
    let active = true
    setTeams(null)
    setDirectory(undefined)
    Promise.resolve().then(() => api.get<{ on?: boolean; teams?: CompanyTeam[] }>('/api/company-teams', { connection, skipSessionContext: true }))
      .then(r => { if (active) setTeams(r?.data?.on ? r.data.teams || [] : null) })
      .catch(() => undefined)
    return () => { active = false }
  }, [connection])
  useEffect(() => {
    if (!open || !search.trim() || directory) return
    Promise.resolve().then(() => api.get<{ users?: DirectoryPerson[] }>('/api/users/directory', { connection, skipSessionContext: true }))
      .then(r => setDirectory(r?.data?.users || []))
      .catch(() => setDirectory([]))
  }, [open, search, directory, connection])
  useEffect(() => {
    if (!open) return
    const close = (event: MouseEvent) => { if (!box.current?.contains(event.target as Node)) setOpen(false) }
    const escape = (event: KeyboardEvent) => { if (event.key === 'Escape') setOpen(false) }
    document.addEventListener('mousedown', close)
    document.addEventListener('keydown', escape)
    return () => { document.removeEventListener('mousedown', close); document.removeEventListener('keydown', escape) }
  }, [open])
  if (!teams) return null

  const me = teams.flatMap(t => t.people).find(p => p.you)?.user_id
  const mine = teams.filter(t => t.people.some(p => p.you))
  const names = new Map<string, string>()
  for (const t of teams) for (const p of t.people) names.set(p.user_id, p.name)
  for (const p of directory || []) if (!names.has(p.id)) names.set(p.id, p.username)
  const teammates = [...new Map(mine.flatMap(t => t.people).filter(p => !p.you).map(p => [p.user_id, p] as const)).values()]
  const query = search.trim().toLowerCase()
  const found = query ? {
    teams: teams.filter(t => t.name.toLowerCase().includes(query)),
    people: (directory || []).filter(p => p.id !== me && `${p.username} ${p.email || ''}`.toLowerCase().includes(query)).map(p => ({ user_id: p.id, name: p.username })),
  } : undefined
  const toggle = (kind: 'teams' | 'people', id: string) => {
    const list = value[kind]
    onChange({ ...value, [kind]: list.includes(id) ? list.filter(x => x !== id) : [...list, id] })
  }
  const picked = [...value.teams.map(id => teams.find(t => t.id === id)?.name || 'a Team'), ...value.people.map(id => names.get(id) || 'someone')]
  const label = picked.length === 0 ? 'Just me' : picked.length === 1 ? picked[0] : `${picked[0]} +${picked.length - 1}`
  const item = 'flex w-full items-center gap-2.5 rounded-lg px-3 py-2 text-left text-sm text-foreground hover:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'
  const sub = 'block text-xs text-muted-foreground'
  const heading = 'px-3 pb-1 pt-2 text-xs text-muted-foreground'
  const teamRow = (t: CompanyTeam) => <button key={`team-${t.id}`} type="button" role="menuitemcheckbox" aria-checked={value.teams.includes(t.id)} className={item} onClick={() => toggle('teams', t.id)}>
    <Users className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
    <span className="min-w-0 flex-1 truncate">Everyone in {t.name}<span className={sub}>{t.people.length} {t.people.length === 1 ? 'person' : 'people'}</span></span>
    {value.teams.includes(t.id) && <Check className="h-4 w-4 shrink-0 text-primary" aria-hidden="true" />}
  </button>
  const personRow = (p: TeamPerson) => <button key={`person-${p.user_id}`} type="button" role="menuitemcheckbox" aria-checked={value.people.includes(p.user_id)} className={item} onClick={() => toggle('people', p.user_id)}>
    <span className="min-w-0 flex-1 truncate">{p.name}</span>
    {value.people.includes(p.user_id) && <Check className="h-4 w-4 shrink-0 text-primary" aria-hidden="true" />}
  </button>
  return <div ref={box} className="relative min-w-0 max-w-full">
    <button type="button" disabled={disabled} aria-expanded={open} aria-label={`Who works here: ${label}`} onClick={() => { setSearch(''); setOpen(!open) }}
      title={picked.length ? picked.join(', ') : 'Only you, until you add people'}
      className="inline-flex max-w-full items-center gap-1.5 rounded-md px-2 py-1 text-sm text-muted-foreground enabled:hover:bg-muted enabled:hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-50">
      {picked.length ? <Users className="h-3.5 w-3.5 shrink-0" aria-hidden="true" /> : <Lock className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />}
      <span className="min-w-0 max-w-[12rem] truncate">{label}</span><ChevronDown className="h-3 w-3 shrink-0" aria-hidden="true" />
    </button>
    {open && <div role="menu" aria-label="Who works here" className="absolute bottom-full left-0 z-30 mb-1.5 max-h-[min(48vh,26rem)] w-[min(22rem,80vw)] overflow-y-auto rounded-xl border border-border bg-popover p-1.5 text-popover-foreground shadow-xl">
      <p className="px-3 pb-1 pt-1 text-xs font-medium text-foreground">Who works here</p>
      <input type="search" autoFocus aria-label="Find a Team or person" placeholder="Find a Team or person" value={search} onChange={event => setSearch(event.target.value)}
        className="mb-1 w-full rounded-lg border border-border bg-background px-3 py-2 text-sm outline-none focus:border-primary" />
      {found ? <>
        {found.teams.map(teamRow)}
        {found.people.map(personRow)}
        {!directory && <p className="px-3 py-2 text-xs text-muted-foreground">Looking…</p>}
        {directory && !found.teams.length && !found.people.length && <p className="px-3 py-2 text-xs text-muted-foreground">No matching Teams or people</p>}
      </> : <>
        <button type="button" role="menuitemradio" aria-checked={whoWorksHereEmpty(value)} className={item} onClick={() => { onChange({ teams: [], people: [] }); setOpen(false) }}>
          <Lock className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
          <span className="min-w-0 flex-1">Just me<span className={sub}>Private. Add people any time from the project.</span></span>
          {whoWorksHereEmpty(value) && <Check className="h-4 w-4 shrink-0 text-primary" aria-hidden="true" />}
        </button>
        {mine.length > 0 && <p className={heading}>Your {mine.length === 1 ? 'Team' : 'Teams'}</p>}
        {mine.map(teamRow)}
        {teammates.length > 0 && <p className={heading}>People in your {mine.length === 1 ? 'Team' : 'Teams'}</p>}
        {teammates.map(personRow)}
        {!mine.length && <p className="px-3 py-2 text-xs text-muted-foreground">Search to add any Team or person.</p>}
      </>}
    </div>}
  </div>
}
