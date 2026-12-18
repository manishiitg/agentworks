import { useCallback, useMemo, useState } from 'react'
import { Building2, Check, Globe, Lock, Search, Users, X } from 'lucide-react'
import { orgAgentsApi, type OrgAgentTargetsResponse } from '../../api/orgAgents'
import type { TeamAudiencePerson, TeamOrgAudienceTeam } from '../../generated/team'

export interface OrgAskAudiencePatch {
  share?: boolean
  org_shared?: boolean
  org_ask_teams?: string[]
  org_ask_people?: string[]
}

export interface OrgAskAudiencePickerProps {
  /** Whether this agent is a verified Online 24/7 server agent. */
  online: boolean
  /** Whether this project has an active Team that can be asked ("This Team"). */
  teamOn: boolean
  /** Whether the current viewer may toggle Team Ask (`share`). */
  canChangeTeam: boolean
  /** Whether the current viewer may change Organization Ask settings (`org_shared`, `org_ask_teams`, `org_ask_people`). */
  canOrgShare: boolean
  /** Current Team Ask state (`Shared`). */
  teamShared: boolean
  /** Current Everyone-in-Organization state (`org_shared`). */
  orgShared: boolean
  /** Current chosen Organization Teams (`org_ask_teams`). */
  orgAskTeams?: TeamOrgAudienceTeam[]
  /** Current chosen Organization People (`org_ask_people`). */
  orgAskPeople?: TeamAudiencePerson[]
  /** Optional remote server connection ID when viewing an online project from Mac. */
  connectionId?: string
  /** Disables controls while a save is in flight. */
  busy?: boolean
  /** Optional inline save error from the caller. */
  error?: string
  /** Optional override for loading Organization Teams and People (defaults to `/api/org-agents/targets`). */
  loadTargets?: () => Promise<OrgAgentTargetsResponse>
  /**
   * Called with a minimal patch preserving orthogonal settings:
   * - Turning Off clears active Ask audiences the viewer can change.
   * - Toggling This Team changes only `share` (preserving Organization audiences).
   * - Saving Chosen Org Teams & People changes only `org_ask_teams`, `org_ask_people` (and `org_shared: false` when narrowing).
   * - Toggling Everyone in Organization changes only `org_shared` (preserving `share`).
   */
  onSave: (patch: OrgAskAudiencePatch) => Promise<void> | void
}

const EMPTY_ORG_TEAMS: TeamOrgAudienceTeam[] = []
const EMPTY_ORG_PEOPLE: TeamAudiencePerson[] = []

/**
 * Isolated Ask audience picker for Unified Share (#8903 · Block A — Ask this agent).
 * Preserves distinct `Shared`, `org_shared`, `org_ask_teams`, and `org_ask_people` states
 * and preexisting combinations without altering Full-chat pairing.
 */
export function OrgAskAudiencePicker({
  online,
  teamOn,
  canChangeTeam,
  canOrgShare,
  teamShared,
  orgShared,
  orgAskTeams = EMPTY_ORG_TEAMS,
  orgAskPeople = EMPTY_ORG_PEOPLE,
  connectionId,
  busy = false,
  error,
  loadTargets,
  onSave,
}: OrgAskAudiencePickerProps) {
  const orgEligible = online && canOrgShare
  const hasScopedOrg = orgAskTeams.length > 0 || orgAskPeople.length > 0
  const isOff = !teamShared && !orgShared && !hasScopedOrg

  const [scopedOpen, setScopedOpen] = useState(false)
  const [targets, setTargets] = useState<OrgAgentTargetsResponse | null>(null)
  const [targetsLoading, setTargetsLoading] = useState(false)
  const [targetsError, setTargetsError] = useState('')
  const [query, setQuery] = useState('')
  const [draftTeamIds, setDraftTeamIds] = useState<string[]>([])
  const [draftPeopleIds, setDraftPeopleIds] = useState<string[]>([])

  const syncDraftFromProps = useCallback(() => {
    setDraftTeamIds(orgAskTeams.map(t => t.team_id))
    setDraftPeopleIds(orgAskPeople.map(p => p.user_id))
  }, [orgAskTeams, orgAskPeople])

  const fetchTargets = useCallback(async () => {
    if (!orgEligible) return
    setTargetsLoading(true)
    setTargetsError('')
    try {
      const data = loadTargets ? await loadTargets() : await orgAgentsApi.targets(connectionId)
      setTargets(data)
    } catch (cause) {
      setTargetsError(cause instanceof Error ? cause.message : 'Could not load organization Teams and people.')
    } finally {
      setTargetsLoading(false)
    }
  }, [connectionId, loadTargets, orgEligible])

  const openScopedPicker = () => {
    if (!orgEligible || busy) return
    syncDraftFromProps()
    setScopedOpen(prev => {
      const next = !prev
      if (next && !targets && !targetsLoading) {
        void fetchTargets()
      }
      return next
    })
  }

  const toggleDraftTeam = (teamId: string) => {
    setDraftTeamIds(prev => (prev.includes(teamId) ? prev.filter(id => id !== teamId) : [...prev, teamId]))
  }

  const toggleDraftPerson = (userId: string) => {
    setDraftPeopleIds(prev => (prev.includes(userId) ? prev.filter(id => id !== userId) : [...prev, userId]))
  }

  const handleTurnOff = () => {
    if (busy || isOff) return
    const patch: OrgAskAudiencePatch = {}
    if (teamOn && canChangeTeam && teamShared) patch.share = false
    if (orgEligible) {
      if (orgShared) patch.org_shared = false
      if (orgAskTeams.length > 0) patch.org_ask_teams = []
      if (orgAskPeople.length > 0) patch.org_ask_people = []
    }
    if (Object.keys(patch).length === 0) return
    setScopedOpen(false)
    void onSave(patch)
  }

  const handleToggleTeam = () => {
    if (busy || !teamOn || !canChangeTeam) return
    void onSave({ share: !teamShared })
  }

  const handleToggleEveryoneOrg = () => {
    if (busy || !orgEligible) return
    setScopedOpen(false)
    void onSave({ org_shared: !orgShared })
  }

  const handleSaveScoped = () => {
    if (busy || !orgEligible) return
    const patch: OrgAskAudiencePatch = {
      org_ask_teams: draftTeamIds,
      org_ask_people: draftPeopleIds,
    }
    if (orgShared) patch.org_shared = false
    setScopedOpen(false)
    void onSave(patch)
  }

  const filteredTeams = useMemo(() => {
    const q = query.trim().toLowerCase()
    const list = targets?.teams || []
    if (!q) return list
    return list.filter(t => t.name.toLowerCase().includes(q))
  }, [targets, query])

  const filteredPeople = useMemo(() => {
    const q = query.trim().toLowerCase()
    const list = targets?.people || []
    if (!q) return list
    return list.filter(p => `${p.name} ${p.username || ''}`.toLowerCase().includes(q))
  }, [targets, query])

  const pillClass = (active: boolean, disabled = false) =>
    `inline-flex items-center gap-1.5 rounded-md border px-2.5 py-1.5 text-left text-xs font-medium transition-colors ${
      active
        ? 'border-primary bg-primary/10 text-primary'
        : 'border-border bg-background text-foreground hover:bg-muted/60'
    } ${disabled ? 'cursor-not-allowed opacity-50' : ''}`

  return (
    <div className="flex flex-col gap-2.5" data-testid="org-ask-audience-picker">
      <div role="group" aria-label="Who can ask this agent" className="grid grid-cols-1 gap-1.5 sm:grid-cols-2">
        <button
          type="button"
          aria-pressed={isOff}
          disabled={busy || isOff || (!canChangeTeam && !orgEligible)}
          onClick={handleTurnOff}
          className={pillClass(isOff, busy || (!canChangeTeam && !orgEligible))}
        >
          <Lock aria-hidden="true" className="h-3.5 w-3.5 shrink-0" />
          <span className="truncate">Off (private)</span>
        </button>

        <button
          type="button"
          aria-pressed={teamShared}
          disabled={busy || !teamOn || !canChangeTeam}
          onClick={handleToggleTeam}
          className={pillClass(teamShared, busy || !teamOn || !canChangeTeam)}
        >
          <Users aria-hidden="true" className="h-3.5 w-3.5 shrink-0" />
          <span className="truncate">This Team</span>
          {teamShared && <Check aria-hidden="true" className="ml-auto h-3 w-3 shrink-0" />}
        </button>

        <button
          type="button"
          aria-pressed={hasScopedOrg || scopedOpen}
          aria-expanded={scopedOpen}
          disabled={busy || !orgEligible}
          onClick={openScopedPicker}
          className={pillClass(hasScopedOrg || scopedOpen, busy || !orgEligible)}
        >
          <Building2 aria-hidden="true" className="h-3.5 w-3.5 shrink-0" />
          <span className="truncate">
            Org Teams &amp; People
            {hasScopedOrg ? ` (${orgAskTeams.length + orgAskPeople.length})` : ''}
          </span>
          {hasScopedOrg && <Check aria-hidden="true" className="ml-auto h-3 w-3 shrink-0" />}
        </button>

        <button
          type="button"
          aria-pressed={orgShared}
          disabled={busy || !orgEligible}
          onClick={handleToggleEveryoneOrg}
          className={pillClass(orgShared, busy || !orgEligible)}
        >
          <Globe aria-hidden="true" className="h-3.5 w-3.5 shrink-0" />
          <span className="truncate">Everyone in Organization</span>
          {orgShared && <Check aria-hidden="true" className="ml-auto h-3 w-3 shrink-0" />}
        </button>
      </div>

      {!orgEligible && (
        <p className="text-[11px] text-muted-foreground">
          Run online 24/7 to share with other Teams or the whole company.
        </p>
      )}

      {orgEligible && hasScopedOrg && !scopedOpen && (
        <div className="flex flex-wrap items-center gap-1" aria-label="Selected organization Ask audience">
          {orgAskTeams.map(team => (
            <span
              key={`team:${team.team_id}`}
              className="inline-flex items-center gap-1 rounded-full border border-border bg-muted/50 px-2 py-0.5 text-[11px] text-foreground"
            >
              <Building2 aria-hidden="true" className="h-2.5 w-2.5 text-muted-foreground" />
              {team.name}
            </span>
          ))}
          {orgAskPeople.map(person => (
            <span
              key={`person:${person.user_id}`}
              className="inline-flex items-center gap-1 rounded-full border border-border bg-muted/50 px-2 py-0.5 text-[11px] text-foreground"
            >
              {person.name}
            </span>
          ))}
        </div>
      )}

      {orgEligible && scopedOpen && (
        <div className="flex flex-col gap-2 rounded-lg border border-border bg-muted/30 p-2.5">
          <div className="relative">
            <Search aria-hidden="true" className="pointer-events-none absolute left-2 top-1/2 h-3 w-3 -translate-y-1/2 text-muted-foreground" />
            <input
              type="search"
              aria-label="Search organization Teams and people"
              value={query}
              onChange={e => setQuery(e.target.value)}
              placeholder="Search organization Teams or people…"
              className="h-7 w-full rounded-md border border-border bg-background pl-7 pr-2.5 text-xs text-foreground placeholder:text-muted-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
            />
          </div>

          {targetsError && (
            <div role="alert" className="flex items-center justify-between gap-2 text-[11px] text-destructive">
              <span>{targetsError}</span>
              <button type="button" onClick={() => void fetchTargets()} className="underline">
                Retry
              </button>
            </div>
          )}

          {targetsLoading ? (
            <p className="py-2 text-center text-[11px] text-muted-foreground">Loading organization Teams and people…</p>
          ) : (
            <div className="flex max-h-48 flex-col gap-2 overflow-y-auto pr-0.5">
              <div>
                <div className="mb-1 text-[10.5px] font-semibold uppercase tracking-wide text-muted-foreground">
                  Organization Teams
                </div>
                {filteredTeams.length === 0 ? (
                  <p className="text-[11px] text-muted-foreground">No matching Teams</p>
                ) : (
                  <div className="flex flex-col gap-0.5">
                    {filteredTeams.map(team => {
                      const selected = draftTeamIds.includes(team.team_id)
                      return (
                        <button
                          key={team.team_id}
                          type="button"
                          role="checkbox"
                          aria-checked={selected}
                          onClick={() => toggleDraftTeam(team.team_id)}
                          className={`flex items-center justify-between rounded-md px-2 py-1 text-left text-xs transition-colors ${
                            selected ? 'bg-primary/10 text-primary' : 'hover:bg-muted text-foreground'
                          }`}
                        >
                          <span className="truncate font-medium">{team.name}</span>
                          <span className="ml-2 shrink-0 text-[10.5px] text-muted-foreground">
                            {team.members_count} {team.members_count === 1 ? 'person' : 'people'}
                          </span>
                        </button>
                      )
                    })}
                  </div>
                )}
              </div>

              <div>
                <div className="mb-1 text-[10.5px] font-semibold uppercase tracking-wide text-muted-foreground">
                  People
                </div>
                {filteredPeople.length === 0 ? (
                  <p className="text-[11px] text-muted-foreground">No matching people</p>
                ) : (
                  <div className="flex flex-col gap-0.5">
                    {filteredPeople.map(person => {
                      const selected = draftPeopleIds.includes(person.user_id)
                      return (
                        <button
                          key={person.user_id}
                          type="button"
                          role="checkbox"
                          aria-checked={selected}
                          onClick={() => toggleDraftPerson(person.user_id)}
                          className={`flex items-center justify-between rounded-md px-2 py-1 text-left text-xs transition-colors ${
                            selected ? 'bg-primary/10 text-primary' : 'hover:bg-muted text-foreground'
                          }`}
                        >
                          <span className="truncate font-medium">{person.name}</span>
                          {selected && <Check aria-hidden="true" className="h-3 w-3 shrink-0" />}
                        </button>
                      )
                    })}
                  </div>
                )}
              </div>
            </div>
          )}

          <div className="flex items-center justify-between gap-2 border-t border-border pt-2">
            <span className="text-[11px] text-muted-foreground">
              {draftTeamIds.length} {draftTeamIds.length === 1 ? 'Team' : 'Teams'} · {draftPeopleIds.length}{' '}
              {draftPeopleIds.length === 1 ? 'person' : 'people'}
            </span>
            <div className="flex items-center gap-1.5">
              <button
                type="button"
                onClick={() => setScopedOpen(false)}
                className="inline-flex items-center gap-1 rounded-md border border-border bg-background px-2 py-1 text-[11px] font-medium text-foreground hover:bg-muted"
              >
                <X aria-hidden="true" className="h-3 w-3" />
                Cancel
              </button>
              <button
                type="button"
                disabled={busy}
                onClick={handleSaveScoped}
                className="rounded-md bg-primary px-2.5 py-1 text-[11px] font-semibold text-primary-foreground hover:brightness-105 disabled:opacity-50"
              >
                Save audience
              </button>
            </div>
          </div>
        </div>
      )}

      {error && (
        <p role="alert" className="text-[11px] text-destructive">
          {error}
        </p>
      )}

      <p className="text-[11px] text-muted-foreground">
        Teammates and their agents can ask questions and get replies without reading your chat history.
      </p>
    </div>
  )
}
