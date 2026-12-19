import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import {
  Building2,
  Check,
  ChevronDown,
  Clock3,
  Eye,
  Globe,
  MessageSquare,
  Minus,
  Pencil,
  Plus,
  Search,
  Smartphone,
  Users,
  X,
} from 'lucide-react'
import { orgAgentsApi, type OrgAgentTargetsResponse } from '../../api/orgAgents'
import { Avatar } from '../../components/ui/Avatar'
import { PairingAvailability } from './PairAccessControls'
import {
  buildShareAccessState,
  buildShareCandidates,
  buildShareChangesForRecipients,
  SHARE_LEVEL_META,
  type ShareAccessChange,
  type ShareAccessLevel,
  type ShareAccessRow,
  type ShareAccessSource,
  type SharePermissionLevel,
  type ShareRecipient,
} from './shareAccessModel'
import type { TeamTabAgent, TeamTabPerson, TeamTarget } from './teamApi'

export interface SharePeoplePanelProps {
  agentName: string
  agent?: TeamTabAgent
  target?: TeamTarget
  source?: ShareAccessSource
  teamOn: boolean
  teamName: string
  teammates: TeamTabPerson[]
  allPeople?: TeamTabPerson[]
  ownerId?: string
  coOwnerReadIds?: string[]
  meId?: string
  canChange: boolean
  fixedLine?: string
  canOrgShare: boolean
  mirroredViewers?: readonly string[]
  legacyTime?: string
  busy: boolean
  cardRead: boolean
  onApplyChanges: (changes: ShareAccessChange[], addedCollaboratorNames?: string[]) => Promise<boolean>
  onEndLegacySession?: () => Promise<unknown>
  onInvite?: () => void
  loadOrgTargets?: () => Promise<OrgAgentTargetsResponse>
  /** Online Agents v1 (#9057), from the server's Team tab view. */
  outsidersCanPair?: boolean
  /** Connected places where this agent answers people, by name. */
  placeNames?: string[]
  onOpenPlaces?: () => void
}

// What each level means, on every row (owner, 19 Dec: "its not clear where and how this agent is shared").
const LEVEL_LINE: Record<SharePermissionLevel, string> = {
  ask: 'Asks questions, can’t see this chat',
  view: 'Reads this chat, can’t reply',
  collaborate: 'Reads this chat and replies in it',
}
const TARGET_LINE: Partial<Record<ShareAccessRow['target'], string>> = { team: 'Everyone in this Team' }

// View-only grants are made in chat. Existing grants still need an honest status.
type GrantLevel = Exclude<SharePermissionLevel, 'view'>
const LEVELS: readonly GrantLevel[] = ['ask', 'collaborate']

function LevelIcon({ level, className = 'size-4 shrink-0' }: { level: ShareAccessLevel; className?: string }) {
  switch (level) {
    case 'ask':
      return <MessageSquare aria-hidden="true" className={className} />
    case 'view':
      return <Eye aria-hidden="true" className={className} />
    case 'collaborate':
      return <Pencil aria-hidden="true" className={className} />
    case 'none':
      return <Minus aria-hidden="true" className={className} />
  }
}

function RecipientAvatar({
  recipient,
  connection,
}: {
  recipient: Pick<ShareRecipient, 'target' | 'name' | 'avatar_url' | 'avatar_icon' | 'avatar_color'>
  connection?: string
}) {
  if (recipient.target === 'team') {
    return (
      <span aria-hidden="true" className="grid size-8 shrink-0 place-items-center rounded-full bg-primary/10 text-primary">
        <Users className="size-4" />
      </span>
    )
  }
  if (recipient.target === 'org') {
    return (
      <span aria-hidden="true" className="grid size-8 shrink-0 place-items-center rounded-full bg-primary/10 text-primary">
        <Globe className="size-4" />
      </span>
    )
  }
  if (recipient.target === 'org_team') {
    return (
      <span aria-hidden="true" className="grid size-8 shrink-0 place-items-center rounded-full bg-muted text-muted-foreground">
        <Building2 className="size-4" />
      </span>
    )
  }
  return (
    <Avatar
      name={recipient.name}
      avatar_url={recipient.avatar_url}
      avatar_icon={recipient.avatar_icon}
      avatar_color={recipient.avatar_color}
      connection={connection}
      className="size-8 shrink-0 text-xs"
    />
  )
}

type OpenMenuState =
  | { kind: 'draft'; anchor: HTMLButtonElement }
  | { kind: 'row'; row: ShareAccessRow; anchor: HTMLButtonElement }

interface MenuOption {
  level: GrantLevel | 'none'
  label: string
  subtitle?: string
  selected: boolean
  disabled?: boolean
  destructive?: boolean
}

export function SharePeoplePanel({
  agentName,
  agent,
  target,
  source,
  teamOn,
  teamName,
  teammates,
  allPeople,
  ownerId,
  coOwnerReadIds,
  meId,
  canChange,
  fixedLine,
  canOrgShare,
  mirroredViewers,
  legacyTime,
  busy,
  cardRead,
  onApplyChanges,
  onEndLegacySession,
  onInvite,
  loadOrgTargets,
  outsidersCanPair = false,
  placeNames = [],
  onOpenPlaces,
}: SharePeoplePanelProps) {
  const [query, setQuery] = useState('')
  const [pickedKeys, setPickedKeys] = useState<string[]>([])
  const [draftLevel, setDraftLevel] = useState<GrantLevel>('ask')
  const [notice, setNotice] = useState('')
  const [orgTargets, setOrgTargets] = useState<OrgAgentTargetsResponse | null>(null)
  const [orgLoading, setOrgLoading] = useState(false)
  const [orgError, setOrgError] = useState('')
  const [menu, setMenu] = useState<OpenMenuState | null>(null)
  const searchInputRef = useRef<HTMLInputElement>(null)
  const menuRef = useRef<HTMLDivElement>(null)

  const fetchOrgTargets = useCallback(async () => {
    if (!canOrgShare || !canChange) return
    setOrgLoading(true)
    setOrgError('')
    try {
      const data = loadOrgTargets ? await loadOrgTargets() : await orgAgentsApi.targets(target?.connection)
      setOrgTargets(data)
    } catch (cause) {
      setOrgError(cause instanceof Error ? cause.message : 'Could not load organization Teams and people.')
    } finally {
      setOrgLoading(false)
    }
  }, [canOrgShare, canChange, loadOrgTargets, target?.connection])

  useEffect(() => {
    if (!canOrgShare || !canChange) return
    void fetchOrgTargets()
  }, [canOrgShare, canChange, fetchOrgTargets])

  const { directRows, inheritedRows, directKeys, teamLevel } = useMemo(
    () =>
      buildShareAccessState({
        source,
        teamName,
        teammates,
        allPeople,
        ownerId,
        coOwnerReadIds,
        meId,
      }),
    [source, teamName, teammates, allPeople, ownerId, coOwnerReadIds, meId],
  )

  const allCandidates = useMemo(
    () =>
      buildShareCandidates({
        teamOn,
        teamName,
        teammates,
        canOrgShare,
        orgTeams: orgTargets?.teams,
        orgPeople: orgTargets?.people,
        existingKeys: directKeys,
        meId,
        outsidersCanPair,
      }).filter(item => item.target !== 'person' || teamLevel !== 'collaborate'),
    [teamOn, teamName, teammates, canOrgShare, orgTargets, directKeys, meId, teamLevel, outsidersCanPair],
  )

  const candidateByKey = useMemo(() => {
    const map = new Map<string, ShareRecipient>()
    for (const candidate of allCandidates) map.set(candidate.key, candidate)
    return map
  }, [allCandidates])

  const pickedRecipients = useMemo(
    () => pickedKeys.map(key => candidateByKey.get(key)).filter((item): item is ShareRecipient => Boolean(item)),
    [pickedKeys, candidateByKey],
  )

  // Drop stale picked keys if a recipient already gained direct access.
  useEffect(() => {
    setPickedKeys(prev => {
      const next = prev.filter(key => candidateByKey.has(key))
      return next.length === prev.length ? prev : next
    })
  }, [candidateByKey])

  const teamHasFullChat = teamLevel === 'view' || teamLevel === 'collaborate'
  const pickedSupportsFullChat = pickedRecipients.every(item => item.supportsFullChat)
  const pickedHasPerson = pickedRecipients.some(item => item.target === 'person')
  const draftAskBlocked = pickedHasPerson && teamHasFullChat
  const effectiveDraftLevel = pickedSupportsFullChat ? draftLevel : 'ask'
  const needsChoice = draftAskBlocked && effectiveDraftLevel === 'ask'

  const trimmedQuery = query.trim().toLowerCase()
  const visibleCandidates = useMemo(() => {
    const matched = trimmedQuery
      ? allCandidates.filter(item =>
          `${item.name} ${item.subtitle || ''}`.toLowerCase().includes(trimmedQuery),
        )
      : allCandidates
    return trimmedQuery ? matched : matched.slice(0, 5)
  }, [allCandidates, trimmedQuery])

  const mirroredSet = useMemo(() => new Set(mirroredViewers || []), [mirroredViewers])
  const locked = busy || !cardRead

  const togglePick = (key: string) => {
    setNotice('')
    setPickedKeys(prev => (prev.includes(key) ? prev.filter(k => k !== key) : [...prev, key]))
    if (trimmedQuery) {
      setQuery('')
      searchInputRef.current?.focus()
    }
  }

  const closeMenu = useCallback((restoreFocus = false) => {
    setMenu(current => {
      if (restoreFocus && current?.anchor) {
        current.anchor.focus({ preventScroll: true })
      }
      return null
    })
  }, [])

  // Position the portaled permission menu cleanly within the viewport.
  useLayoutEffect(() => {
    if (!menu || !menuRef.current) return
    const box = menuRef.current
    const align = () => {
      const rect = menu.anchor.getBoundingClientRect()
      const width = box.offsetWidth || 280
      const height = box.offsetHeight || 220
      const left = Math.max(10, Math.min(rect.left, window.innerWidth - width - 12))
      const fitsBelow = rect.bottom + height + 12 < window.innerHeight
      const top = Math.max(8, Math.min(window.innerHeight - height - 10, fitsBelow ? rect.bottom + 5 : rect.top - height - 5))
      box.style.left = `${left}px`
      box.style.top = `${top}px`
    }
    align()
    const selectedBtn = box.querySelector<HTMLButtonElement>('[aria-checked="true"]:not(:disabled)') || box.querySelector<HTMLButtonElement>('button:not(:disabled)')
    selectedBtn?.focus({ preventScroll: true })

    const onPointerDown = (event: Event) => {
      const node = event.target as Node
      if (!box.contains(node) && !menu.anchor.contains(node)) {
        closeMenu(false)
      }
    }
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        event.preventDefault()
        event.stopPropagation()
        closeMenu(true)
        return
      }
      if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
        event.preventDefault()
        const items = [...box.querySelectorAll<HTMLButtonElement>('button:not(:disabled)')]
        if (!items.length) return
        const idx = items.indexOf(document.activeElement as HTMLButtonElement)
        const nextIdx = (idx + (event.key === 'ArrowDown' ? 1 : -1) + items.length) % items.length
        items[nextIdx]?.focus()
      }
    }
    window.addEventListener('resize', align)
    window.addEventListener('scroll', align, true)
    document.addEventListener('pointerdown', onPointerDown)
    document.addEventListener('keydown', onKeyDown, true)
    return () => {
      window.removeEventListener('resize', align)
      window.removeEventListener('scroll', align, true)
      document.removeEventListener('pointerdown', onPointerDown)
      document.removeEventListener('keydown', onKeyDown, true)
    }
  }, [menu, closeMenu])

  const handleShare = async () => {
    if (locked || needsChoice || pickedRecipients.length === 0) return
    const changes = buildShareChangesForRecipients(pickedRecipients, effectiveDraftLevel)
    const names = pickedRecipients.map(item => item.name)
    const addedCollaboratorNames =
      effectiveDraftLevel === 'collaborate'
        ? pickedRecipients.filter(item => item.target === 'person').map(item => item.name)
        : undefined
    const ok = await onApplyChanges(changes, addedCollaboratorNames)
    if (!ok) return
    setPickedKeys([])
    setDraftLevel('ask')
    setQuery('')
    setNotice(`Shared with ${names.join(', ')} · ${SHARE_LEVEL_META[effectiveDraftLevel].label}`)
  }

  const handleRowLevelChange = async (row: ShareAccessRow, nextLevel: MenuOption['level']) => {
    closeMenu(true)
    if (locked || nextLevel === row.level) return
    const change: ShareAccessChange = {
      target: row.target,
      ...(row.id ? { id: row.id } : {}),
      level: nextLevel,
    }
    const addedNames =
      row.target === 'person' && nextLevel === 'collaborate' && row.level === 'ask'
        ? [row.name]
        : undefined
    const ok = await onApplyChanges([change], addedNames)
    if (!ok) return
    const teamStillApplies = row.target === 'person' && teamLevel !== null
    const inheritedStillApplies = Boolean(row.inheritedRole)
    if (nextLevel === 'none') {
      const suffix =
        teamStillApplies && inheritedStillApplies
          ? ' · Team and project view access still apply.'
          : teamStillApplies
            ? ' · Team access still applies.'
            : inheritedStillApplies
              ? ' · Project view access still applies.'
              : ''
      setNotice(`${row.name} · Access removed${suffix}`)
    } else {
      setNotice(`${row.name} · ${SHARE_LEVEL_META[nextLevel].label}`)
    }
  }

  const menuOptions: MenuOption[] = useMemo(() => {
    if (!menu) return []
    if (menu.kind === 'draft') {
      return LEVELS.map(level => {
        const blockedByOrg = !pickedSupportsFullChat && level !== 'ask'
        const blockedByTeam = draftAskBlocked && level === 'ask'
        return {
          level,
          label: SHARE_LEVEL_META[level].label,
          subtitle: blockedByOrg
            ? 'External organization recipients can only ask this agent.'
            : blockedByTeam
              ? 'Lower Team access first to limit this person to Ask.'
              : SHARE_LEVEL_META[level].help,
          selected: !blockedByTeam && effectiveDraftLevel === level,
          disabled: blockedByOrg || blockedByTeam,
        }
      })
    }
    const { row } = menu
    const teamStillApplies = row.target === 'person' && teamLevel !== null
    const inheritedStillApplies = Boolean(row.inheritedRole)
    const removeWouldBroaden = row.target === 'person' && teamLevel === 'collaborate' && row.level === 'view'
    const options: MenuOption[] = LEVELS.map(level => {
      const blockedByOrg = !row.supportsFullChat && level !== 'ask'
      const blockedByTeamFullChat = row.target === 'person' && teamHasFullChat && level === 'ask'
      return {
        level,
        label: SHARE_LEVEL_META[level].label,
        subtitle: blockedByOrg
          ? 'External organization recipients can only ask this agent.'
          : blockedByTeamFullChat
            ? 'Lower Team access first to limit this person to Ask.'
            : SHARE_LEVEL_META[level].help,
        selected: row.level === level,
        disabled: blockedByOrg || blockedByTeamFullChat,
      }
    })
    const removeSubtitle = removeWouldBroaden
      ? 'Removing this view-only limit would grant Can collaborate. Change Team access or choose Can collaborate.'
      : teamStillApplies && inheritedStillApplies
        ? 'Team and project view access still apply.'
        : teamStillApplies
          ? 'Team access still applies.'
          : inheritedStillApplies
            ? 'Project view access still applies.'
            : undefined
    options.push({
      level: 'none',
      label: teamStillApplies || inheritedStillApplies ? 'Remove direct access' : 'Remove access',
      subtitle: removeSubtitle,
      selected: false,
      disabled: removeWouldBroaden,
      destructive: true,
    })
    return options
  }, [menu, pickedSupportsFullChat, draftAskBlocked, effectiveDraftLevel, teamLevel, teamHasFullChat])

  return (
    <section aria-label={`Share ${agentName}`} className="flex flex-col text-xs text-foreground">
      <div>
        <h2 className="mb-1.5 truncate text-sm font-semibold">Who can use {agentName}</h2>
        {directRows.length === 0 && inheritedRows.length === 0 && placeNames.length === 0 ? (
          <p className="text-xs text-muted-foreground">Only you.</p>
        ) : (
          <>
          <div className="flex flex-col gap-1">
            {directRows.map(row => (
              <div
                key={row.key}
                data-testid={`share-access-row-${row.key}`}
                className="flex min-h-11 items-center gap-2.5 py-1"
              >
                <RecipientAvatar recipient={row} connection={target?.connection} />
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-1.5">
                    <span className="truncate text-sm font-medium text-foreground">{row.name}</span>
                    {row.target === 'person' && row.id && mirroredSet.has(row.id) && (
                      <span
                        data-testid={`pair-mirrored-badge-${row.id}`}
                        title="Showing this chat on their claude.ai"
                        className="inline-flex shrink-0 items-center gap-1 rounded-full border border-success/40 bg-success/10 px-1.5 py-0.5 text-[10px] font-medium text-success"
                      >
                        <Smartphone className="size-2.5 shrink-0" aria-hidden="true" />
                        On claude.ai
                      </span>
                    )}
                  </div>
                  <span className="block text-[11px] text-muted-foreground">
                    {[TARGET_LINE[row.target] || row.subtitle, row.inheritedRole ? `${row.inheritedRole} · also has project view access` : '', LEVEL_LINE[row.level]]
                      .filter(Boolean)
                      .join(' · ')}
                  </span>
                </div>
                {canChange ? (
                  <button
                    type="button"
                    disabled={locked}
                    aria-haspopup="menu"
                    aria-expanded={menu?.kind === 'row' && menu.row.key === row.key}
                    aria-label={`Change access for ${row.name}`}
                    onClick={event => {
                      const btn = event.currentTarget
                      setMenu(prev =>
                        prev?.kind === 'row' && prev.row.key === row.key ? null : { kind: 'row', row, anchor: btn },
                      )
                    }}
                    className="inline-flex shrink-0 items-center gap-1 rounded-lg px-2 py-1.5 text-xs font-medium text-foreground hover:bg-muted disabled:opacity-50"
                  >
                    <span>{SHARE_LEVEL_META[row.level].label}</span>
                    <ChevronDown aria-hidden="true" className="size-3.5 text-muted-foreground" />
                  </button>
                ) : (
                  <span className="shrink-0 text-xs text-muted-foreground">{SHARE_LEVEL_META[row.level].label}</span>
                )}
              </div>
            ))}

            {inheritedRows.map(row => (
              <div
                key={`inherited:${row.user_id}`}
                data-testid={`share-inherited-row-${row.user_id}`}
                className="flex min-h-11 items-center gap-2.5 py-1"
              >
                <Avatar
                  name={row.name}
                  avatar_url={row.avatar_url}
                  avatar_icon={row.avatar_icon}
                  avatar_color={row.avatar_color}
                  connection={target?.connection}
                  className="size-8 shrink-0 text-xs"
                />
                <div className="min-w-0 flex-1">
                  <span className="block truncate text-sm font-medium text-foreground">{row.name}</span>
                  <span className="block truncate text-[11px] text-muted-foreground">
                    {row.role} · Inherited project access
                  </span>
                </div>
                <span className="shrink-0 text-xs text-muted-foreground">Can view</span>
              </div>
            ))}

            {placeNames.length > 0 && (
              <div data-testid="share-places-row" className="flex min-h-11 items-center gap-2.5 py-1">
                <span aria-hidden="true" className="grid size-8 shrink-0 place-items-center rounded-full bg-muted text-muted-foreground">
                  <MessageSquare className="size-4" />
                </span>
                <div className="min-w-0 flex-1">
                  <span className="block truncate text-sm font-medium text-foreground">{placeNames.join(', ')}</span>
                  <span className="block text-[11px] text-muted-foreground">Connected place · Nobody there can see this chat</span>
                </div>
                {onOpenPlaces && (
                  <button type="button" onClick={onOpenPlaces} className="shrink-0 rounded-lg px-2 py-1.5 text-xs font-medium text-primary hover:bg-muted">
                    Open Places
                  </button>
                )}
              </div>
            )}
          </div>
          {(directRows.length > 0 || inheritedRows.length > 0) && <>
          {/* Owner, 18 Dec: an agent answers people from everything it can read, including its Brain through the
              owner's GitHub access. Expected, not limited per asker; say it plainly. */}
          <p data-testid="share-answers-from-note" className="mt-1 text-[11px] text-muted-foreground">
            People here get answers from this agent's files and Brain, including repositories only you can open on GitHub.
          </p>
          </>}
          </>
        )}
      </div>

      {legacyTime && (
        <div
          data-testid="legacy-share-timer"
          className="mt-3 flex flex-wrap items-center gap-2 rounded-lg border border-border bg-muted/50 px-3 py-2 text-xs"
        >
          <Clock3 aria-hidden="true" className="size-3.5 shrink-0 text-muted-foreground" />
          <span className="font-medium">Full chat · {legacyTime}</span>
          {canChange && onEndLegacySession && (
            <button
              type="button"
              disabled={locked}
              onClick={() => void onEndLegacySession()}
              className="ml-auto font-medium text-destructive hover:underline disabled:opacity-50"
            >
              End session
            </button>
          )}
        </div>
      )}

      {!canChange ? (
        <p className="mt-3 text-xs text-muted-foreground">
          {fixedLine || 'Only the owner can change access. Ask them to add someone.'}
        </p>
      ) : (
        <div className="mt-4 border-t border-border pt-3.5">
          <h3 className="mb-2 text-sm font-semibold">Add people</h3>
          <div className="flex items-center gap-2 rounded-lg border border-border bg-background px-2.5 focus-within:border-primary focus-within:ring-1 focus-within:ring-primary/40">
            <Search aria-hidden="true" className="size-4 shrink-0 text-muted-foreground" />
            <input
              ref={searchInputRef}
              type="text"
              aria-label="Search people or teams"
              placeholder="Search people or teams"
              autoComplete="off"
              disabled={locked}
              value={query}
              onChange={event => setQuery(event.target.value)}
              onKeyDown={event => {
                if (event.key === 'Enter') {
                  event.preventDefault()
                  if (visibleCandidates[0]) togglePick(visibleCandidates[0].key)
                } else if (event.key === 'Escape' && query) {
                  event.preventDefault()
                  event.stopPropagation()
                  setQuery('')
                }
              }}
              className="h-9 min-w-0 flex-1 bg-transparent text-sm text-foreground outline-none placeholder:text-muted-foreground disabled:opacity-50"
            />
            {query && (
              <button
                type="button"
                aria-label="Clear search"
                onClick={() => {
                  setQuery('')
                  searchInputRef.current?.focus()
                }}
                className="rounded p-1 text-muted-foreground hover:bg-muted hover:text-foreground"
              >
                <X aria-hidden="true" className="size-3.5" />
              </button>
            )}
          </div>

          {pickedRecipients.length > 0 && (
            <div className="mt-2.5 flex flex-wrap gap-1.5" aria-label="Selected recipients">
              {pickedRecipients.map(recipient => (
                <button
                  key={recipient.key}
                  type="button"
                  disabled={locked}
                  aria-label={`Remove ${recipient.name}`}
                  onClick={() => togglePick(recipient.key)}
                  className="inline-flex max-w-full items-center gap-1 rounded-lg bg-primary/10 px-2.5 py-1 text-xs font-medium text-primary hover:bg-primary/15 disabled:opacity-50"
                >
                  <span className="truncate">{recipient.name}</span>
                  <X aria-hidden="true" className="size-3 shrink-0" />
                </button>
              ))}
            </div>
          )}

          <div
            data-testid="share-candidate-list"
            className="my-2 -mx-1 max-h-52 overflow-y-auto px-1"
          >
            {visibleCandidates.length > 0 ? (
              visibleCandidates.map(candidate => {
                const selected = pickedKeys.includes(candidate.key)
                return (
                  <button
                    key={candidate.key}
                    type="button"
                    disabled={locked}
                    aria-pressed={selected}
                    onClick={() => togglePick(candidate.key)}
                    className={`flex min-h-12 w-full items-center gap-2.5 rounded-lg px-2 py-2 text-left transition-colors disabled:opacity-50 ${
                      selected ? 'bg-primary/10' : 'hover:bg-muted'
                    }`}
                  >
                    <RecipientAvatar recipient={candidate} connection={target?.connection} />
                    <span className="min-w-0 flex-1">
                      <span className="block truncate text-sm font-medium text-foreground">{candidate.name}</span>
                      {candidate.subtitle && (
                        <span className="block truncate text-xs text-muted-foreground">{candidate.subtitle}</span>
                      )}
                    </span>
                    <span
                      aria-hidden="true"
                      className={`grid size-5 shrink-0 place-items-center rounded-full border transition-colors ${
                        selected
                          ? 'border-primary bg-primary text-primary-foreground'
                          : 'border-muted-foreground/60 text-transparent'
                      }`}
                    >
                      {selected && <Check className="size-3 stroke-[2.5]" />}
                    </span>
                  </button>
                )
              })
            ) : orgLoading ? (
              <p className="px-2 py-3 text-xs text-muted-foreground">Finding people…</p>
            ) : (
              <div className="px-2 py-3 text-xs text-muted-foreground">
                {trimmedQuery
                  ? 'No new matches. They may already be listed above.'
                  : allCandidates.length === 0 && directRows.length === 0 && teammates.length === 0
                    ? 'No teammates here yet.'
                    : 'Everyone in the Team is already covered above.'}
                {teammates.length === 0 && onInvite && (
                  <button
                    type="button"
                    onClick={onInvite}
                    className="ml-2 inline-flex items-center gap-1 font-medium text-primary hover:underline"
                  >
                    <Plus aria-hidden="true" className="size-3" />
                    Invite someone
                  </button>
                )}
              </div>
            )}
          </div>

          {orgError && (
            <div className="mb-2 flex items-center justify-between gap-2 text-[11px] text-muted-foreground">
              <span>{orgError}</span>
              <button type="button" onClick={() => void fetchOrgTargets()} className="font-medium text-primary hover:underline">
                Retry
              </button>
            </div>
          )}

          {/* How they can use it matters once someone is picked. */}
          {pickedRecipients.length > 0 && <>
          <div className="flex items-center justify-between gap-2 border-t border-border pt-3">
            <button
              type="button"
              disabled={locked}
              aria-haspopup="menu"
              aria-expanded={menu?.kind === 'draft'}
              aria-label="Permission for selected recipients"
              onClick={event => {
                const btn = event.currentTarget
                setMenu(prev => (prev?.kind === 'draft' ? null : { kind: 'draft', anchor: btn }))
              }}
              className="inline-flex items-center gap-1.5 rounded-lg border border-border px-2.5 py-2 text-xs font-medium text-foreground hover:bg-muted disabled:opacity-50"
            >
              {!needsChoice && <LevelIcon level={effectiveDraftLevel} className="size-3.5 shrink-0" />}
              <span>{needsChoice ? 'Choose access' : SHARE_LEVEL_META[effectiveDraftLevel].label}</span>
              <ChevronDown aria-hidden="true" className="size-3.5 shrink-0 text-muted-foreground" />
            </button>
            <button
              type="button"
              disabled={locked || needsChoice || pickedRecipients.length === 0}
              onClick={() => void handleShare()}
              className="inline-flex items-center justify-center rounded-lg bg-primary px-4 py-2 text-xs font-semibold text-primary-foreground hover:bg-primary/90 disabled:cursor-not-allowed disabled:opacity-50"
            >
              {busy ? 'Sharing…' : 'Share'}
            </button>
          </div>
          <p data-testid="share-permission-help" className="mt-2 text-xs text-muted-foreground">
            {needsChoice
              ? pickedSupportsFullChat
                ? 'They already have Team access. Choose Can collaborate to let them reply.'
                : 'Share separately with people outside this Team. They can only ask.'
              : SHARE_LEVEL_META[effectiveDraftLevel].help}
            {!needsChoice && !pickedSupportsFullChat && pickedRecipients.length > 0 && ' External organization recipients can only ask this agent.'}
          </p>
          </>}
        </div>
      )}

      <div role="status" aria-live="polite" className={notice ? 'mt-2.5 text-xs font-medium text-success' : 'sr-only'}>
        {notice}
      </div>

      <div className="mt-3 [&>p]:mb-0"><PairingAvailability agent={agent} target={target} /></div>

      {menu &&
        createPortal(
          <div
            ref={menuRef}
            role="menu"
            data-share-menu="true"
            data-workspace-collapse-ignore="true"
            aria-label={menu.kind === 'draft' ? 'Choose access' : `Access options for ${menu.row.name}`}
            className="fixed z-[120] max-h-[80vh] w-[min(320px,calc(100vw-24px))] overflow-y-auto rounded-xl border border-border bg-popover p-1.5 text-popover-foreground shadow-xl"
          >
            {menuOptions.map(opt => (
              <button
                key={opt.level}
                type="button"
                role="menuitemradio"
                aria-checked={opt.selected}
                disabled={opt.disabled || locked}
                onClick={() => {
                  if (menu.kind === 'draft') {
                    if (opt.level !== 'none') setDraftLevel(opt.level)
                    closeMenu(true)
                  } else {
                    void handleRowLevelChange(menu.row, opt.level)
                  }
                }}
                className={`flex w-full items-start gap-2.5 rounded-lg px-2.5 py-2 text-left text-xs transition-colors disabled:cursor-not-allowed disabled:opacity-45 ${
                  opt.destructive
                    ? 'mt-1 border-t border-border pt-2.5 text-destructive hover:bg-muted'
                    : opt.selected
                      ? 'bg-primary/10 text-primary'
                      : 'text-foreground hover:bg-muted'
                }`}
              >
                <LevelIcon level={opt.level} className="mt-0.5 size-4 shrink-0" />
                <span className="min-w-0 flex-1">
                  <span className="block font-medium">{opt.label}</span>
                  {opt.subtitle && (
                    <span className="mt-0.5 block text-[11px] font-normal text-muted-foreground">{opt.subtitle}</span>
                  )}
                </span>
                {opt.selected && <Check aria-hidden="true" className="mt-0.5 size-4 shrink-0" />}
              </button>
            ))}
          </div>,
          document.body,
        )}
    </section>
  )
}
