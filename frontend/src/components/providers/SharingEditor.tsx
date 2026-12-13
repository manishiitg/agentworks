import { useEffect, useMemo, useState } from 'react'
import { AlertTriangle, Check, Search, Shield, X } from 'lucide-react'
import { Chip, Segmented } from './ChoiceChips'
import {
  llmConfigService,
  type ProviderAccountSharing,
  type ProviderAvailableTo,
  type ProviderShareTargets,
} from '../../services/llm-config-api'

const EMPTY_TARGETS: ProviderShareTargets = { workflows: [], crews: [], users: [] }

// Share targets are the same for every account row on the page; load them
// once per page view and share the promise.
let targetsPromise: Promise<ProviderShareTargets> | null = null
export function loadShareTargets(): Promise<ProviderShareTargets> {
  if (!targetsPromise) {
    targetsPromise = llmConfigService.getProviderShareTargets().catch(error => {
      targetsPromise = null
      throw error
    })
  }
  return targetsPromise
}
/** Test hook: forget the cached share targets. */
export function resetShareTargetsCache() { targetsPromise = null }

export function useShareTargets(enabled = true, load: () => Promise<ProviderShareTargets> = loadShareTargets) {
  const [targets, setTargets] = useState<ProviderShareTargets>(EMPTY_TARGETS)
  const [error, setError] = useState<string | null>(null)
  useEffect(() => {
    if (!enabled) return
    let cancelled = false
    load()
      .then(value => { if (!cancelled) setTargets(value) })
      .catch(() => { if (!cancelled) setError('Could not load workflows, projects and people to share with.') })
    return () => { cancelled = true }
  }, [enabled, load])
  return { targets, error }
}

const plural = (count: number, one: string, many: string) => `${count} ${count === 1 ? one : many}`

export function sharingSummary(sharing?: ProviderAccountSharing): string {
  if (!sharing || sharing.mode !== 'shared') return 'Private'
  return `Shared with ${plural(sharing.workflows?.length ?? 0, 'workflow', 'workflows')}, ${plural(sharing.crews?.length ?? 0, 'Project', 'Projects')}, ${plural(sharing.users?.length ?? 0, 'person', 'people')}`
}

export const SHARING_WARNING = 'Runs by others act as your account and are billed to it. Nobody else sees the key or the login files.'

type PickOption = { id: string; label: string; detail?: string; searchText?: string }

export function PickList({ label, options, selected, onChange, disabled, emptyText, searchable = false, selectedFirst = false }: {
  label: string
  options: PickOption[]
  selected: string[]
  onChange: (ids: string[]) => void
  disabled?: boolean
  emptyText: string
  searchable?: boolean
  selectedFirst?: boolean
}) {
  const [filter, setFilter] = useState('')
  // Keep chosen IDs the caller can no longer see (another admin's pick, a
  // deleted workflow) so saving does not silently drop them.
  const all = useMemo(() => {
    const known = new Set(options.map(option => option.id))
    return [...options, ...selected.filter(id => !known.has(id)).map(id => ({ id, label: id, detail: 'Not visible to you' }))]
  }, [options, selected])
  const needle = filter.trim().toLowerCase()
  const filtered = needle ? all.filter(option => `${option.label} ${option.detail ?? ''} ${'searchText' in option ? option.searchText ?? '' : ''}`.toLowerCase().includes(needle)) : all
  const shown = selectedFirst ? [...filtered].sort((a, b) => Number(selected.includes(b.id)) - Number(selected.includes(a.id)) || a.label.localeCompare(b.label)) : filtered
  const toggle = (id: string) => onChange(selected.includes(id) ? selected.filter(value => value !== id) : [...selected, id])
  return (
    <fieldset className="min-w-0" disabled={disabled}>
      <legend className="text-xs font-medium text-gray-700 dark:text-gray-300">{label}{selected.length > 0 ? ` (${selected.length})` : ''}</legend>
      {(searchable || all.length > 6) && <input aria-label={`Filter ${label.toLowerCase()}`} placeholder={searchable ? 'Search people' : 'Filter'} value={filter} onChange={event => setFilter(event.target.value)} className="mt-1.5 block w-full rounded-lg border border-gray-300 bg-white px-3 py-1.5 text-xs text-gray-900 outline-none focus:border-violet-500 dark:border-gray-600 dark:bg-gray-800 dark:text-gray-100" />}
      <div className="mt-2 flex max-h-40 flex-wrap gap-1.5 overflow-y-auto">
        {shown.length === 0 && <p className="text-xs text-gray-500 dark:text-gray-400">{all.length === 0 ? emptyText : 'No matches.'}</p>}
        {shown.map(option => (
          <Chip key={option.id} on={selected.includes(option.id)} onClick={() => toggle(option.id)} disabled={disabled} title={option.detail}>
            {option.label}{option.detail && <span className="opacity-70"> · {option.detail}</span>}
          </Chip>
        ))}
      </div>
    </fieldset>
  )
}

type PersonOption = { id: string; name: string; email?: string; alwaysIncluded?: boolean }

function initialsFor(name: string, email?: string): string {
  const source = (name || email || '?').trim()
  const parts = source.split(/[\s@._-]+/).filter(Boolean)
  if (parts.length >= 2) return `${parts[0][0]}${parts[1][0]}`.toUpperCase()
  return source.slice(0, 2).toUpperCase()
}

export function PeopleChecklist({ label = 'People', options, selected, onChange, disabled, emptyText = 'No people available.', adminsAlwaysIncluded = false }: {
  label?: string
  options: PersonOption[]
  selected: string[]
  onChange: (ids: string[]) => void
  disabled?: boolean
  emptyText?: string
  adminsAlwaysIncluded?: boolean
}) {
  const [filter, setFilter] = useState('')
  const all = useMemo(() => {
    const byId = new Map<string, PersonOption>()
    for (const option of options) byId.set(option.id, option)
    for (const id of selected) {
      if (!byId.has(id)) byId.set(id, { id, name: id, email: 'Not visible to you' })
    }
    // Stable alphabetical order so toggling a person never jumps rows out from under the pointer.
    return [...byId.values()].sort((a, b) => (a.name || a.email || a.id).localeCompare(b.name || b.email || b.id))
  }, [options, selected])

  const selectedSet = useMemo(() => new Set(selected), [selected])
  const selectedItems = useMemo(() => all.filter(item => selectedSet.has(item.id)), [all, selectedSet])
  const needle = filter.trim().toLowerCase()
  const filtered = useMemo(
    () => (needle
      ? all.filter(person => `${person.name} ${person.email ?? ''} ${person.id}`.toLowerCase().includes(needle))
      : all),
    [all, needle],
  )

  const toggle = (id: string) => {
    if (disabled) return
    onChange(selectedSet.has(id) ? selected.filter(value => value !== id) : [...selected, id])
  }

  return (
    <fieldset className="min-w-0 space-y-2.5" disabled={disabled}>
      <div className="flex items-center justify-between gap-2">
        <legend className="text-xs font-medium text-foreground">
          {label}{selected.length > 0 ? ` (${selected.length} selected)` : ''}
        </legend>
        {selected.length > 0 && !disabled && (
          <button
            type="button"
            onClick={() => onChange([])}
            className="text-xs text-muted-foreground hover:text-foreground"
          >
            Clear all
          </button>
        )}
      </div>

      {/* Selected people summary strip */}
      <div
        data-testid="people-picker-selected"
        className="flex flex-wrap items-center gap-1.5 rounded-lg border border-border bg-muted/25 p-2"
      >
        {adminsAlwaysIncluded && (
          <span className="inline-flex items-center gap-1 rounded-full border border-border bg-card px-2.5 py-0.5 text-xs font-medium text-muted-foreground">
            <Shield className="h-3 w-3" aria-hidden="true" />
            Admins (always)
          </span>
        )}
        {selectedItems.map(person => (
          <span
            key={person.id}
            className="inline-flex items-center gap-1 rounded-full bg-primary/15 px-2.5 py-0.5 text-xs font-medium text-primary"
          >
            <span className="max-w-[160px] truncate">{person.name || person.email || person.id}</span>
            {!disabled && (
              <button
                type="button"
                aria-label={`Remove ${person.name || person.email || person.id}`}
                onClick={() => toggle(person.id)}
                className="rounded-full p-0.5 hover:bg-primary/20"
              >
                <X className="h-3 w-3" />
              </button>
            )}
          </span>
        ))}
        {selectedItems.length === 0 && (
          <span className="text-xs text-muted-foreground">
            {adminsAlwaysIncluded ? 'No other people chosen yet.' : 'No people chosen yet.'}
          </span>
        )}
      </div>

      {/* Search box */}
      <div className="relative">
        <Search className="pointer-events-none absolute top-1/2 left-2.5 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" aria-hidden="true" />
        <input
          type="search"
          aria-label={`Search ${label.toLowerCase()}`}
          placeholder="Search by name or email…"
          value={filter}
          onChange={event => setFilter(event.target.value)}
          className="block w-full rounded-lg border border-border bg-background py-1.5 pr-3 pl-8 text-xs text-foreground placeholder:text-muted-foreground focus:border-primary focus:outline-none"
        />
      </div>

      {/* Full-width scrollable directory checklist */}
      <div
        role="group"
        aria-label={`${label} directory`}
        className="max-h-56 divide-y divide-border overflow-y-auto rounded-lg border border-border bg-card"
      >
        {filtered.length === 0 ? (
          <p className="px-3 py-4 text-center text-xs text-muted-foreground">
            {all.length === 0 ? emptyText : `No matches for “${filter.trim()}”.`}
          </p>
        ) : (
          filtered.map(person => {
            const isSelected = selectedSet.has(person.id)
            const displayName = person.name || person.email || person.id
            const subtitle = person.email && person.email !== displayName ? person.email : ''
            return (
              <label
                key={person.id}
                className={`flex cursor-pointer items-center gap-2.5 px-3 py-2 text-xs transition-colors ${
                  isSelected ? 'bg-primary/5' : 'hover:bg-muted/40'
                } ${disabled ? 'cursor-not-allowed opacity-60' : ''}`}
              >
                <input
                  type="checkbox"
                  checked={isSelected}
                  disabled={disabled}
                  onChange={() => toggle(person.id)}
                  className="sr-only"
                />
                <span
                  aria-hidden="true"
                  className={`flex h-4 w-4 shrink-0 items-center justify-center rounded border transition-colors ${
                    isSelected
                      ? 'border-primary bg-primary text-primary-foreground'
                      : 'border-border bg-background'
                  }`}
                >
                  {isSelected && <Check className="h-3 w-3" />}
                </span>
                <span
                  aria-hidden="true"
                  className="flex h-7 w-7 shrink-0 items-center justify-center rounded-full bg-primary/10 text-[11px] font-semibold text-primary"
                >
                  {initialsFor(person.name, person.email)}
                </span>
                <span className="min-w-0 flex-1">
                  <span className="block truncate font-medium text-foreground">{displayName}</span>
                  {subtitle && <span className="block truncate text-[11px] text-muted-foreground">{subtitle}</span>}
                </span>
                {isSelected && (
                  <span className="shrink-0 rounded-full bg-primary/10 px-2 py-0.5 text-[10px] font-medium text-primary">
                    Allowed
                  </span>
                )}
              </label>
            )
          })
        )}
      </div>
    </fieldset>
  )
}

const workflowOptions = (targets: ProviderShareTargets) => targets.workflows.map(item => ({ id: item.id, label: item.name }))
const crewOptions = (targets: ProviderShareTargets) => targets.crews.map(item => ({ id: item.id, label: item.name, detail: item.owner }))
// Sharing your own account never lists you: you always have it.
const personOptions = (targets: ProviderShareTargets): PersonOption[] =>
  targets.users.filter(item => !item.self).map(item => ({ id: item.id, name: item.name || item.email || item.id, email: item.email }))

/** "Who can use it" for a user account: private, or shared with workflows, Crews and people. */
/** A member may share their own account with this many named colleagues (PLAT-715). */
export const MEMBER_SHARE_USER_LIMIT = 10

export function SharingFields({ value, onChange, disabled, peopleOnly = false, loadTargets, place }: {
  value: ProviderAccountSharing
  onChange: (value: ProviderAccountSharing) => void
  disabled?: boolean
  /** A member's account: named colleagues only, at most 10; workflows and Crews are for admins. */
  peopleOnly?: boolean
  /** Another place's people, workflows and projects (an account on a connected server, from the Mac app). */
  loadTargets?: () => Promise<ProviderShareTargets>
  /** That place's name, said in the label. */
  place?: string
}) {
  const shared = value.mode === 'shared'
  const overLimit = peopleOnly && (value.users?.length ?? 0) > MEMBER_SHARE_USER_LIMIT
  const { targets, error } = useShareTargets(shared, loadTargets)
  return (
    <fieldset className="space-y-3" disabled={disabled}>
      <legend className="mb-2 text-xs font-medium text-foreground">{place ? `Who can use it on ${place}` : 'Who can use it'}</legend>
      <Segmented label="Who can use it" value={shared ? 'shared' : 'private'} disabled={disabled}
        options={[{ value: 'private', label: 'Only me' }, { value: 'shared', label: peopleOnly ? 'Chosen colleagues' : 'Chosen workflows, projects and people' }]}
        onChange={next => onChange(next === 'private' ? { mode: 'private' } : peopleOnly ? { mode: 'shared', users: value.users ?? [] } : { mode: 'shared', workflows: value.workflows ?? [], crews: value.crews ?? [], users: value.users ?? [] })} />
      {!shared && <p className="text-xs text-muted-foreground">Only your own runs use this account.</p>}
      {shared && <>
        <p role="note" className="flex items-start gap-2 rounded-lg border border-amber-500/25 bg-amber-500/10 px-3 py-2 text-xs leading-5 text-amber-800 dark:text-amber-200">
          <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0" />{SHARING_WARNING}
        </p>
        {error && <p className="text-xs text-destructive">{error}</p>}
        {peopleOnly ? <>
          <PeopleChecklist label="People" options={personOptions(targets)} selected={value.users ?? []} onChange={users => onChange({ mode: 'shared', users })} disabled={disabled} emptyText="No other people." />
          <p className={`text-xs ${overLimit ? 'text-destructive' : 'text-muted-foreground'}`}>
            {overLimit ? `Pick at most ${MEMBER_SHARE_USER_LIMIT} people.` : `Up to ${MEMBER_SHARE_USER_LIMIT} people. Only an admin can share an account with workflows or projects.`}
          </p>
        </> : <div className="space-y-4">
          <PeopleChecklist label="People" options={personOptions(targets)} selected={value.users ?? []} onChange={users => onChange({ ...value, users })} disabled={disabled} emptyText="No other people." />
          <div className="grid gap-3 sm:grid-cols-2">
            <PickList label="Workflows" options={workflowOptions(targets)} selected={value.workflows ?? []} onChange={workflows => onChange({ ...value, workflows })} disabled={disabled} emptyText="No workflows." />
            <PickList label="Projects" options={crewOptions(targets)} selected={value.crews ?? []} onChange={crews => onChange({ ...value, crews })} disabled={disabled} emptyText="No projects." />
          </div>
        </div>}
      </>}
    </fieldset>
  )
}

type AvailabilityChoice = 'all' | 'admins' | 'chosen'

/** Admin editor for who may use a server account. */
export function AvailabilityFields({ value, onChange, disabled, loadTargets }: {
  value: ProviderAvailableTo
  onChange: (value: ProviderAvailableTo) => void
  disabled?: boolean
  /** Another place's people (a company account on a connected server, managed from the Mac app). */
  loadTargets?: () => Promise<ProviderShareTargets>
}) {
  const choice: AvailabilityChoice = value === 'all' ? 'all' : value === 'admins' ? 'admins' : 'chosen'
  const object = typeof value === 'object' ? value : { users: [] }
  const { targets, error } = useShareTargets(choice === 'chosen', loadTargets)
  const people = [...new Map(targets.users.map(person => [person.id, person])).values()]
  const selected = object.users.map(id => people.find(person => [person.id, person.email, person.name].some(identity => identity?.toLowerCase() === id.toLowerCase()))?.id || id)
  return (
    <fieldset className="space-y-3" disabled={disabled}>
      <legend className="mb-2 text-sm font-medium text-foreground">Who can use this account?</legend>
      <Segmented label="Who can use this account" value={choice} disabled={disabled}
        options={[{ value: 'all', label: 'Everyone' }, { value: 'admins', label: 'Only admins' }, { value: 'chosen', label: 'Chosen people' }]}
        onChange={next => onChange(next === 'chosen' ? { users: object.users } : next)} />
      {choice === 'all' && <p className="text-xs text-muted-foreground">Every team member on this server can run chats on this organization account.</p>}
      {choice === 'admins' && <p className="text-xs text-muted-foreground">Only administrators can run chats on this organization account.</p>}
      {choice === 'chosen' && <>
        {error && <p className="text-xs text-destructive">{error}</p>}
        <PeopleChecklist
          label="People"
          options={people.map(person => ({ id: person.id, name: person.name || person.email || person.id, email: person.email }))}
          selected={selected}
          onChange={users => onChange({ users })}
          disabled={disabled}
          emptyText="No people available."
          adminsAlwaysIncluded
        />
      </>}
    </fieldset>
  )
}
