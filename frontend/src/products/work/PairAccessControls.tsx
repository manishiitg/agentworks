import { useEffect, useState } from 'react'
import { Plus, Smartphone, X } from 'lucide-react'
import { Avatar } from '../../components/ui/Avatar'
import type { AudienceMember } from './AudiencePeoplePicker'
import {
  chosenAccessMap,
  chosenPairPayload,
  offPairPayload,
  readPairAccess,
  wholeTeamExceptions,
  wholeTeamPairPayload,
  type PairAccessInput,
  type PairAccessLevel,
  type PairAccessPayload,
} from './pairAccess'
import type { CrewShareChatOption, TeamTabAgent, TeamTarget } from './teamApi'

export function PairingAvailability({ agent, target }: { agent?: TeamTabAgent; target?: TeamTarget }) {
  const onMac = agent?.place ? agent.place === 'mac' : Boolean(target?.localProject)
  if (!onMac || target?.sshConnection || agent?.online_project) return null
  return <p className="mb-3 rounded-lg bg-muted px-3 py-2 text-xs text-muted-foreground">
    This agent runs on your Mac. It can’t reply when your Mac is asleep, off or offline.
  </p>
}

function AccessSegment({ label, value, disabled, onChange }: {
  label: string
  value: PairAccessLevel
  disabled: boolean
  onChange: (next: PairAccessLevel) => void
}) {
  return (
    <div role="group" aria-label={`Access for ${label}`} className="flex w-full items-stretch gap-0.5 rounded-lg border border-border bg-background p-0.5 sm:w-auto">
      <button
        type="button"
        disabled={disabled}
        aria-pressed={value === 'view'}
        onClick={() => { if (value !== 'view') onChange('view') }}
        className={`flex-1 whitespace-nowrap rounded-md border px-2.5 py-1 text-xs font-medium transition-colors disabled:cursor-not-allowed disabled:opacity-50 sm:flex-none ${
          value === 'view'
            ? 'border-primary bg-primary/10 text-primary'
            : 'border-transparent text-muted-foreground hover:text-foreground'
        }`}
      >
        View only
      </button>
      <button
        type="button"
        disabled={disabled}
        aria-pressed={value === 'type'}
        onClick={() => { if (value !== 'type') onChange('type') }}
        className={`flex-1 whitespace-nowrap rounded-md border px-2.5 py-1 text-xs font-medium transition-colors disabled:cursor-not-allowed disabled:opacity-50 sm:flex-none ${
          value === 'type'
            ? 'border-emerald-500/60 bg-emerald-500/10 text-emerald-700 dark:text-emerald-400'
            : 'border-transparent text-muted-foreground hover:text-foreground'
        }`}
      >
        Read and reply
      </button>
    </div>
  )
}

/**
 * Per-person and Whole Team pairing access controls (#8510, approved mockup mockups/pair-view-only/index.html):
 * - Off / Chosen people / Whole Team
 * - Chosen people: choose View only or Read and reply before adding (no temporary typing grant); toggle or remove each person independently.
 * - Whole Team: new invitation starts at Read and reply; Everyone toggle sets the Team default; individual exceptions differ in either direction and return to default when set to the Team setting.
 */
export function PairAccessControls({
  unified,
  options,
  audience,
  chosenPeople,
  pairAccess,
  teammates,
  connection,
  canChange,
  busy,
  cardRead,
  mirroredViewers,
  onSave,
}: {
  unified?: boolean
  options: CrewShareChatOption[]
  audience: string
  chosenPeople: AudienceMember[]
  pairAccess?: PairAccessInput
  teammates: AudienceMember[]
  connection?: string
  canChange: boolean
  busy: boolean
  cardRead: boolean
  mirroredViewers?: readonly string[]
  onSave: (payload: PairAccessPayload, addedNames?: string[]) => Promise<unknown>
}) {
  const [draftChosen, setDraftChosen] = useState(false)
  const [adding, setAdding] = useState(false)
  const [selected, setSelected] = useState('')

  useEffect(() => {
    if (audience === 'chosen') setDraftChosen(false)
  }, [audience])

  const shownAudience = draftChosen ? 'chosen' : audience
  const normalized = readPairAccess(pairAccess)
  const locked = !canChange || busy || !cardRead

  const personById = (id: string): AudienceMember =>
    teammates.find(t => t.user_id === id)
    || chosenPeople.find(p => p.user_id === id)
    || { user_id: id, name: id }

  const mirroredSet = new Set(mirroredViewers || [])
  const renderMirroredBadge = (id: string) => mirroredSet.has(id) && (
    <span
      data-testid={`pair-mirrored-badge-${id}`}
      title="Showing this chat on their claude.ai"
      className="inline-flex shrink-0 items-center gap-1 rounded-full border border-emerald-500/35 bg-emerald-500/10 px-1.5 py-0.5 text-[10px] font-medium text-emerald-700 dark:text-emerald-300"
    >
      <Smartphone className="h-2.5 w-2.5 shrink-0" aria-hidden="true" />
      On claude.ai
    </span>
  )

  const chosenIds = draftChosen ? [] : chosenPeople.map(p => p.user_id)
  const chosenLevels = chosenAccessMap(chosenIds, pairAccess)
  const teamExceptions = wholeTeamExceptions(pairAccess)
  const exceptionIds = Object.keys(teamExceptions)

  const optionCard = (isSelected: boolean) =>
    `flex w-full items-start gap-2.5 rounded-xl border px-3 py-2.5 text-left transition-colors disabled:cursor-not-allowed disabled:opacity-60 ${
      isSelected ? 'border-primary bg-primary/5' : 'border-border hover:bg-muted'
    }`

  const selectAudience = (value: string) => {
    if (locked) return
    if (value === 'chosen') {
      if (shownAudience === 'chosen') return
      setDraftChosen(true)
      setAdding(true)
      setSelected('')
      return
    }
    setDraftChosen(false)
    setAdding(false)
    setSelected('')
    if (value === audience) return
    if (value === 'only_me') {
      void onSave(offPairPayload())
      return
    }
    if (value === 'whole_team') {
      // A larger audience should not upgrade an existing View only invitation.
      const existing = audience === 'chosen' ? chosenAccessMap(chosenPeople.map(person => person.user_id), pairAccess) : {}
      void onSave(wholeTeamPairPayload('type', existing))
    }
  }

  const updateChosenPerson = (userId: string, level: PairAccessLevel) => {
    if (locked) return
    const next = { ...chosenLevels, [userId]: level }
    void onSave(chosenPairPayload(next, chosenIds))
  }

  const removeChosenPerson = (userId: string) => {
    if (locked) return
    const restIds = chosenIds.filter(id => id !== userId)
    const next: Record<string, PairAccessLevel> = {}
    for (const id of restIds) next[id] = chosenLevels[id]
    void onSave(chosenPairPayload(next, restIds))
  }

  const addChosenPerson = async (level: PairAccessLevel) => {
    if (locked || !selected) return
    const nextIds = chosenIds.includes(selected) ? chosenIds : [...chosenIds, selected]
    const nextLevels = { ...chosenLevels, [selected]: level }
    const addedName = personById(selected).name
    const saved = await onSave(chosenPairPayload(nextLevels, nextIds), [addedName])
    if (saved) {
      setDraftChosen(false)
      setAdding(false)
      setSelected('')
    }
  }

  const updateWholeTeamDefault = (level: PairAccessLevel) => {
    if (locked) return
    // Changing Everyone drops individual exceptions that now match the new Team default.
    void onSave(wholeTeamPairPayload(level, teamExceptions))
  }

  const updateWholeTeamPerson = (userId: string, level: PairAccessLevel) => {
    if (locked) return
    const next = { ...teamExceptions }
    if (level === normalized.default) delete next[userId]
    else next[userId] = level
    void onSave(wholeTeamPairPayload(normalized.default, next))
  }

  const addWholeTeamException = async () => {
    if (locked || !selected) return
    const exceptionLevel: PairAccessLevel = normalized.default === 'view' ? 'type' : 'view'
    const next = { ...teamExceptions, [selected]: exceptionLevel }
    const saved = await onSave(wholeTeamPairPayload(normalized.default, next))
    if (saved) {
      setAdding(false)
      setSelected('')
    }
  }

  const cancelAdding = () => {
    setAdding(false)
    setSelected('')
    if (draftChosen) setDraftChosen(false)
  }

  const availableForAdd = shownAudience === 'whole_team'
    ? teammates.filter(person => !exceptionIds.includes(person.user_id))
    : teammates.filter(person => !chosenIds.includes(person.user_id))

  return (
    <>
      <div role="radiogroup" aria-label={unified ? 'Full chat' : 'Pairing'} className="grid gap-2" style={{ gridTemplateColumns: 'repeat(auto-fit,minmax(min(100%, 165px),1fr))' }}>
        {options.map(choice => (
          <button
            key={choice.value}
            type="button"
            role="radio"
            aria-checked={shownAudience === choice.value}
            disabled={!canChange || busy || (choice.value !== 'only_me' && !cardRead) || (choice.value !== 'only_me' && teammates.length === 0)}
            onClick={() => selectAudience(choice.value)}
            className={optionCard(shownAudience === choice.value)}
          >
            <span className="min-w-0">
              <span className="block text-sm font-semibold">{choice.label}</span>
              <span className="block text-xs text-muted-foreground">{
                choice.value === 'chosen' ? 'Choose who can read this chat and who can also reply.'
                  : choice.value !== 'whole_team' ? choice.line
                    : audience === 'whole_team' ? 'Everyone can read. You choose who can reply.'
                      : 'New teammates can read and reply by default.'
              }</span>
            </span>
          </button>
        ))}
      </div>

      {shownAudience === 'whole_team' && (
        <div className="mt-3">
          <div className="flex flex-col items-start gap-1.5 border-y border-border py-2.5 sm:flex-row sm:items-center sm:justify-between">
            <span className="text-xs font-semibold text-foreground">Everyone</span>
            <AccessSegment label="Whole Team" value={normalized.default} disabled={locked} onChange={updateWholeTeamDefault} />
          </div>
          {mirroredSet.size > 0 && (
            <div data-testid="pair-mirrored-team-summary" className="mt-2 flex flex-wrap items-center gap-1.5 text-[11px] text-muted-foreground">
              <Smartphone className="h-3 w-3 shrink-0 text-emerald-600 dark:text-emerald-400" aria-hidden="true" />
              <span>On claude.ai: {Array.from(mirroredSet).map(id => personById(id).name).join(', ')}</span>
            </div>
          )}
          {exceptionIds.length > 0 && (
            <>
              <p className="mt-2.5 text-xs text-muted-foreground">Different access</p>
              <div className="mt-1 max-h-72 overflow-y-auto">
                {exceptionIds.map(id => {
                  const face = personById(id)
                  const level = teamExceptions[id]
                  return (
                    <div key={id} className="flex flex-col items-start gap-1.5 border-t border-border py-2.5 last:border-b sm:flex-row sm:items-center sm:justify-between">
                      <div className="flex min-w-0 flex-1 items-center gap-2">
                        <Avatar {...face} connection={connection} className="h-6 w-6 shrink-0 text-[10px]" />
                        <span className="min-w-0 break-words text-xs font-medium text-foreground">{face.name}</span>
                        {renderMirroredBadge(id)}
                      </div>
                      <AccessSegment label={face.name} value={level} disabled={locked} onChange={next => updateWholeTeamPerson(id, next)} />
                    </div>
                  )
                })}
              </div>
            </>
          )}
          {availableForAdd.length > 0 && (
            adding ? (
              <div className="mt-2.5 flex flex-wrap items-center gap-1.5">
                <select
                  aria-label="Choose a teammate"
                  value={selected}
                  disabled={locked}
                  onChange={event => setSelected(event.target.value)}
                  className="w-full rounded-lg border border-border bg-background px-2 py-1.5 text-xs text-foreground sm:w-auto sm:min-w-44 sm:flex-1"
                >
                  <option value="">Choose a teammate</option>
                  {availableForAdd.map(person => (
                    <option key={person.user_id} value={person.user_id}>{person.name}</option>
                  ))}
                </select>
                {selected && (
                  <button
                    type="button"
                    disabled={locked}
                    onClick={() => void addWholeTeamException()}
                    className="rounded-lg bg-primary px-2.5 py-1.5 text-xs font-semibold text-primary-foreground hover:bg-primary/90 disabled:opacity-50"
                  >
                    {normalized.default === 'view' ? 'Allow replies' : 'Set view only'}
                  </button>
                )}
                <button type="button" disabled={busy} onClick={cancelAdding} className="rounded-lg border border-border px-2.5 py-1.5 text-xs text-muted-foreground hover:bg-muted hover:text-foreground">
                  Cancel
                </button>
              </div>
            ) : (
              <button
                type="button"
                disabled={locked}
                onClick={() => { setAdding(true); setSelected('') }}
                className="mt-2.5 inline-flex items-center gap-1 rounded-lg border border-dashed border-primary/60 px-2.5 py-1.5 text-xs font-medium text-primary hover:bg-primary/5 disabled:opacity-50"
              >
                <Plus aria-hidden="true" className="h-3 w-3" />
                {normalized.default === 'view' ? 'Let someone reply' : 'Make someone view only'}
              </button>
            )
          )}
        </div>
      )}

      {shownAudience === 'chosen' && (
        <div className="mt-3">
          {chosenIds.length > 0 && (
            <div className="max-h-72 overflow-y-auto">
              {chosenIds.map(id => {
                const face = personById(id)
                const level = chosenLevels[id]
                return (
                  <div key={id} className="relative flex flex-col items-start gap-1.5 border-t border-border py-2.5 last:border-b sm:flex-row sm:items-center sm:justify-between">
                    <div className="flex min-w-0 flex-1 items-center gap-2 pr-7 sm:pr-0">
                      <Avatar {...face} connection={connection} className="h-6 w-6 shrink-0 text-[10px]" />
                      <span className="min-w-0 break-words text-xs font-medium text-foreground">{face.name}</span>
                      {renderMirroredBadge(id)}
                    </div>
                    <div className="flex w-full items-center gap-1.5 sm:w-auto">
                      <AccessSegment label={face.name} value={level} disabled={locked} onChange={next => updateChosenPerson(id, next)} />
                      <button
                        type="button"
                        aria-label={`Remove ${face.name}`}
                        title="Remove from chat"
                        disabled={locked}
                        onClick={() => removeChosenPerson(id)}
                        className="absolute right-0 top-2 rounded-md p-1 text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50 sm:static"
                      >
                        <X aria-hidden="true" className="h-3.5 w-3.5" />
                      </button>
                    </div>
                  </div>
                )
              })}
            </div>
          )}
          {availableForAdd.length > 0 && (
            adding ? (
              <div className="mt-2.5 flex flex-wrap items-center gap-1.5">
                <select
                  aria-label="Choose a teammate"
                  value={selected}
                  disabled={locked}
                  onChange={event => setSelected(event.target.value)}
                  className="w-full rounded-lg border border-border bg-background px-2 py-1.5 text-xs text-foreground sm:w-auto sm:min-w-44 sm:flex-1"
                >
                  <option value="">Choose a teammate</option>
                  {availableForAdd.map(person => (
                    <option key={person.user_id} value={person.user_id}>{person.name}</option>
                  ))}
                </select>
                {selected && (
                  <>
                    <button
                      type="button"
                      disabled={locked}
                      onClick={() => void addChosenPerson('type')}
                      className="rounded-lg bg-primary px-2.5 py-1.5 text-xs font-semibold text-primary-foreground hover:bg-primary/90 disabled:opacity-50"
                    >
                      Read and reply
                    </button>
                    <button
                      type="button"
                      disabled={locked}
                      onClick={() => void addChosenPerson('view')}
                      className="rounded-lg border border-border px-2.5 py-1.5 text-xs font-medium text-foreground hover:bg-muted disabled:opacity-50"
                    >
                      View only
                    </button>
                  </>
                )}
                <button type="button" disabled={busy} onClick={cancelAdding} className="rounded-lg border border-border px-2.5 py-1.5 text-xs text-muted-foreground hover:bg-muted hover:text-foreground">
                  Cancel
                </button>
              </div>
            ) : (
              <button
                type="button"
                disabled={locked}
                onClick={() => { setAdding(true); setSelected('') }}
                className="mt-2.5 inline-flex items-center gap-1 rounded-lg border border-dashed border-primary/60 px-2.5 py-1.5 text-xs font-medium text-primary hover:bg-primary/5 disabled:opacity-50"
              >
                <Plus aria-hidden="true" className="h-3 w-3" />
                Add a person
              </button>
            )
          )}
        </div>
      )}

      {shownAudience !== 'only_me' ? (
        <div className="mt-3 grid gap-1 text-xs text-muted-foreground">
          <span><strong className="font-medium text-foreground">View only</strong> · Follow the chat without posting in it.</span>
          <span><strong className="font-medium text-foreground">Read and reply</strong> · Read the conversation and send messages here.</span>
        </div>
      ) : teammates.length > 0 ? (
        <p className="mt-2.5 text-xs text-muted-foreground">Choose people to give each one their own access.</p>
      ) : (
        <p className="mt-2.5 text-xs text-muted-foreground">Add a person or Team in the Team panel to share this chat.</p>
      )}
    </>
  )
}
