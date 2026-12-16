import { useEffect, useRef, useState } from 'react'
import { Check, Lock, Search, Users, X } from 'lucide-react'
import ModalPortal from '../../components/ui/ModalPortal'
import { Avatar } from '../../components/ui/Avatar'
import { changeCrewPerson, teamFailure, type CrewPeopleChange, type CrewPeopleTeam, type CrewPeopleView, type TeamConfirm, type TeamTarget } from './teamApi'
import type { ProjectTeamSelection } from '../../generated/team-subdomains'

type Mode = 'everyone' | 'chosen' | 'remove'
type Review = { request: CrewPeopleChange; preview: TeamConfirm }
type Props = {
  target: TeamTarget; team: CrewPeopleTeam; close: () => void
  saved: (view: CrewPeopleView | undefined, note: string) => void
}

export function ProjectTeamSelectionDialog({ target, team, close, saved }: Props) {
  // Parent keys this editor by project, connection and Team. Never submit a
  // selection to the next project when the active chat changes.
  const [at] = useState(target)
  const [base] = useState<CrewPeopleChange>({ person: '', team: team.team_id, level: 'team_select' })
  const [view, setView] = useState<ProjectTeamSelection>()
  const [mode, setMode] = useState<Mode>('chosen')
  const [picks, setPicks] = useState(new Set<string>())
  const [filter, setFilter] = useState('')
  const [review, setReview] = useState<Review>()
  const [pending, setPending] = useState(false)
  const [error, setError] = useState('')
  const [reload, setReload] = useState(0)
  const [stale, setStale] = useState(false)
  const mounted = useRef(false)
  useEffect(() => {
    let active = true
    mounted.current = true
    setError(''); setView(undefined); setReview(undefined); setStale(false); setFilter('')
    void changeCrewPerson(at, base).then(({ selection }) => {
      if (!active) return
      if (!selection) { setError('Could not open this Team. Try again.'); return }
      setView(selection)
      setMode('chosen')
      setPicks(new Set(selection.members.filter(m => m.selected && !m.other).map(m => m.user_id)))
    }).catch(cause => { if (active) setError(teamFailure(cause).message) })
    return () => { active = false; mounted.current = false }
  }, [at, base, reload])

  const members = view?.members || []
  const visible = members.filter(m => m.name.toLowerCase().includes(filter.trim().toLowerCase()))
  const selectable = visible.filter(m => !m.other)
  const all = selectable.every(m => picks.has(m.user_id))
  const toggle = (ids: string[], include: boolean) => {
    const next = new Set(picks)
    ids.forEach(id => { if (include) next.add(id); else next.delete(id) })
    setPicks(next)
  }
  const after = (m: ProjectTeamSelection['members'][number]) =>
    mode === 'everyone' ? !m.former : picks.has(m.user_id)
  const lost = members.filter(m => !m.other && m.selected && !after(m))
  const gained = members.filter(m => !m.other && !m.selected && after(m))
  const unchanged = view?.mode === mode && !lost.length && !gained.length
  const submit = async (choice: Mode) => {
    if (pending || stale || !view) return
    setPending(true); setError('')
    try {
      if (review) {
        const result = await changeCrewPerson(at, review.request)
        if (!result.changed) throw new Error('Could not confirm the change. Reload People to check access.')
        if (mounted.current) saved(result.view, result.note || 'Project access updated.')
      } else {
        const request = { ...base, team_mode: choice, ...(choice === 'chosen' ? { selected_people: [...picks] } : {}) }
        const result = await changeCrewPerson(at, request)
        if (!result.preview || !result.review_key) throw new Error('Could not review this change. Please try again.')
        if (mounted.current) setReview({ preview: result.preview, request: { ...request, confirm: true, review_key: result.review_key } })
      }
    } catch (cause) {
      if (!mounted.current) return
      const failure = teamFailure(cause)
      setError(failure.message)
      setStale(failure.status === 409 || failure.code === 'selection_changed')
    } finally { if (mounted.current) setPending(false) }
  }
  const primary = 'rounded-lg bg-primary px-3 py-2 text-sm font-medium text-primary-foreground disabled:opacity-50'
  return <ModalPortal>
    <div className="fixed inset-0 z-[10000] flex items-center justify-center bg-overlay/50 p-3" onClick={() => { if (!pending) close() }}>
      <section role="dialog" aria-modal="true" aria-label="Team access" data-theme-surface="dialog"
        onClick={e => e.stopPropagation()} onKeyDown={e => { if (e.key === 'Escape' && !pending) { e.stopPropagation(); close() } }}
        className="flex max-h-[calc(100dvh-2rem)] w-full max-w-lg flex-col overflow-hidden rounded-2xl border border-border bg-surface-panel text-sm text-foreground shadow-xl">
        <header className="flex items-center gap-3 border-b border-border p-4">
          <Users className="h-5 w-5 shrink-0 text-primary"/>
          <div className="min-w-0 flex-1"><h2 className="break-words text-base font-semibold">{review?.preview.title || view?.name || team.name}</h2>
            <p className="text-xs text-muted-foreground">Access to this project only</p></div>
          <button type="button" autoFocus disabled={pending} aria-label="Close" className="p-1" onClick={close}><X size={17}/></button>
        </header>
        <div className="min-h-0 space-y-3 overflow-y-auto p-4">
          {!view && !error && <p role="status">Loading people…</p>}
          {review ? <>
            <h3 className="font-semibold">What changes</h3>
            {review.preview.happens.map(line => <p className="break-words" key={line}>{line}</p>)}
            <h3 className="border-t border-border pt-3 font-semibold">What stays the same</h3>
            {review.preview.stays.map(line => <p className="break-words text-muted-foreground" key={line}>{line}</p>)}
          </> : view && <>
            <div className="flex gap-1 rounded-xl border border-border bg-muted/40 p-1">
              {(['everyone', 'chosen'] as const).map(id => <button type="button" key={id} aria-pressed={mode === id}
                disabled={pending || (id === 'everyone' && !view.available)} onClick={() => { setMode(id); setFilter('') }}
                className="flex flex-1 items-center justify-center gap-1 rounded-lg px-1 py-2 font-medium text-muted-foreground aria-pressed:bg-background aria-pressed:text-primary disabled:opacity-50">
                {mode === id && <Check size={15}/>}{id === 'everyone' ? 'Everyone' : 'Choose people'}</button>)}
            </div>
            <p className="text-xs text-muted-foreground">{mode === 'everyone' ? 'Everyone in the Team, including future members, gets access.' : 'Only your selection gets access here. Later changes to the Team won’t change this list.'}</p>
            <label className="flex items-center gap-2 rounded-lg border border-border px-3 py-2 focus-within:border-primary">
              <Search size={15}/><input type="search" aria-label="Search teammates" placeholder="Search teammates" value={filter} onChange={e => setFilter(e.target.value)} className="min-w-0 flex-1 bg-transparent outline-none"/>
            </label>
            <div className="flex justify-between gap-2 text-xs text-muted-foreground">
              <span>{mode === 'chosen' ? picks.size + ' selected' : 'Whole Team'}</span>
              {mode === 'chosen' && selectable.length > 0 && <button type="button" className="text-primary" disabled={pending} onClick={() => toggle(selectable.map(m => m.user_id), !all)}>{all ? 'Clear' : 'Select'} {filter.trim() ? 'results' : 'all'}</button>}
            </div>
            <div className="divide-y divide-border">
              {!visible.length && <p className="py-3 text-muted-foreground">{members.length ? 'No matching teammates.' : 'No active people in this Team yet.'}</p>}
              {visible.map(m => <label className="flex items-center gap-2 py-2.5" key={m.user_id}>
                <Avatar name={m.name} connection={at.connection} className="h-7 w-7 shrink-0 text-[10px]"/>
                <span className="min-w-0 flex-1 break-words font-medium">{m.name}{m.former && <span className="block text-xs text-muted-foreground">No longer in Team</span>}</span>
                <span className={'max-w-[42%] break-words text-right text-xs ' + (!m.other && m.selected && !after(m) ? 'text-destructive' : 'text-muted-foreground')}>
                  {m.other || (after(m) ? m.selected ? 'Keeps access' : 'Gets access' : m.selected ? 'Loses access' : 'Not added')}</span>
                {m.other ? <Lock size={15} className="shrink-0 text-muted-foreground"/> : <input type="checkbox" aria-label={m.name} checked={after(m)} disabled={mode === 'everyone' || pending}
                  onChange={e => toggle([m.user_id], e.target.checked)} className="h-4 w-4 shrink-0 accent-primary"/>}
              </label>)}
            </div>
            {view.mode !== 'none' && <button type="button" className="text-xs text-destructive" disabled={pending} onClick={() => void submit('remove')}>{view.mode === 'everyone' ? 'Remove Team from project' : 'Remove selection from project'}</button>}
          </>}
          {error && <p role="alert" className="text-destructive">{error}</p>}
        </div>
        <footer className="flex flex-wrap items-center justify-end gap-3 border-t border-border p-4">
          {view && !review && <span aria-live="polite" className="mr-auto text-xs text-muted-foreground">Project: {view.count} → {view.count + gained.length - lost.length} people</span>}
          <button type="button" disabled={pending} onClick={() => { if (!review) close(); else { setReview(undefined); if (!stale) setError('') } }}>{review ? 'Back' : 'Cancel'}</button>
          {stale || (!view && error) ? <button type="button" className={primary} onClick={() => setReload(v => v + 1)}>Reload people</button> :
            view && <button type="button" className={primary} disabled={pending || (!review && (unchanged || (mode === 'chosen' && !picks.size)))}
              onClick={() => void submit(mode)}>{pending ? 'Working…' : review ? review.preview.button : 'Review changes'}</button>}
        </footer>
      </section>
    </div>
  </ModalPortal>
}
