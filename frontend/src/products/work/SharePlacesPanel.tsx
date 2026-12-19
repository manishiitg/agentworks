import { initialSharePlace } from './sharePlaces'
import { useEffect, useState, type ReactNode } from 'react'
import {
  Building2,
  Calendar,
  ChevronRight,
  Code2,
  FileSpreadsheet,
  FileText,
  GitBranch,
  Globe,
  Hash,
  Layers,
  Lock,
  Mail,
  MessageSquare,
  Sparkles,
  Users,
} from 'lucide-react'
import {
  buildPlacePausePrompt,
  buildPlaceSetupPrompt,
  buildShareDestinations,
  isGooglePlaceId,
  shortGoogleLabel,
  type CrewSharePlace,
  type PendingPlaceAction,
  type SharePlaceAction,
} from './sharePlaces'

export type { PendingPlaceAction, SharePlaceAction } from './sharePlaces'

export function PlaceIcon({ id, className = 'h-4 w-4 shrink-0' }: { id: string; className?: string }) {
  switch (id) {
    case 'team':
      return <Users aria-hidden="true" className={className} />
    case 'organization':
      return <Building2 aria-hidden="true" className={className} />
    case 'slack':
      return <Hash aria-hidden="true" className={className} />
    case 'google':
      return <Globe aria-hidden="true" className={className} />
    case 'gmail':
      return <Mail aria-hidden="true" className={className} />
    case 'google_chat':
      return <MessageSquare aria-hidden="true" className={className} />
    case 'google_docs':
      return <FileText aria-hidden="true" className={className} />
    case 'google_sheets':
      return <FileSpreadsheet aria-hidden="true" className={className} />
    case 'google_calendar':
      return <Calendar aria-hidden="true" className={className} />
    case 'linear':
      return <Layers aria-hidden="true" className={className} />
    case 'notion':
      return <FileText aria-hidden="true" className={className} />
    case 'github':
      return <GitBranch aria-hidden="true" className={className} />
    case 'mcp':
      return <Code2 aria-hidden="true" className={className} />
    default:
      return <Globe aria-hidden="true" className={className} />
  }
}

function StatusDot({ className = '' }: { className?: string }) {
  return <span aria-hidden="true" className={`inline-block h-1.5 w-1.5 shrink-0 rounded-full bg-emerald-500 ${className}`} />
}

/**
 * Unified Share menu for Team + connected apps (#8529, Artifact share-agent-places d79eee39):
 * - Left destination list: Team (actual existing Team controls) + server-provided places with Google's five grouped.
 * - Right detail pane: dropdown-free suggestion, reason, example preview, Turn on / Change / Turn off.
 * - No optimistic On: actions queue exact setup/pause instructions to this agent via onRunPrompt and mark setup pending until the server reports enabled=true.
 */
export function SharePlacesPanel({
  agentName,
  sharedWithTeam,
  orgShared = false,
  orgPanel,
  places,
  pending,
  busy,
  teamPanel,
  externalOnly = false,
  preferenceKey,
  onRunPrompt,
}: {
  agentName: string
  sharedWithTeam: boolean
  orgShared?: boolean
  orgPanel?: ReactNode
  places: CrewSharePlace[]
  pending: Record<string, PendingPlaceAction>
  busy: boolean
  externalOnly?: boolean
  teamPanel: ReactNode
  preferenceKey?: string
  onRunPrompt: (placeId: string, kind: SharePlaceAction, prompt: string) => boolean
}) {
  const hasOrg = Boolean(orgPanel)
  const destinations = buildShareDestinations(places, hasOrg).filter(d => !externalOnly || d.kind === 'google' || d.kind === 'place')
  const fallback = externalOnly ? places.find(p => p.id !== 'team' && p.id !== 'organization')?.id || '' : 'team'
  const googleDest = destinations.find(dest => dest.kind === 'google')
  const firstGoogleId = googleDest?.kind === 'google' ? googleDest.services[0]?.id : undefined

  const [selected, setSelected] = useState(() => {
    let previous: string | null = null
    try { if (preferenceKey) previous = localStorage.getItem(preferenceKey) } catch { /* Optional preference */ }
    const id = initialSharePlace(places, previous)
    return externalOnly && (id === 'team' || id === 'organization') ? fallback : id
  })
  const remember = (id: string) => {
    setSelected(id)
    try { if (preferenceKey) localStorage.setItem(preferenceKey, id) } catch { /* Current menu still works */ }
  }
  const [selectedGoogle, setSelectedGoogle] = useState<string>(isGooglePlaceId(selected) ? selected : firstGoogleId || 'gmail')
  const [editing, setEditing] = useState(false)
  const [drafts, setDrafts] = useState<Record<string, string>>({})
  const [editInput, setEditInput] = useState('')
  const [editError, setEditError] = useState('')

  // Keep selected destination and Google sub-service valid when server places refresh.
  useEffect(() => {
    if (selected === 'team' || (selected === 'organization' && hasOrg)) return
    if (isGooglePlaceId(selected)) {
      if (googleDest?.kind === 'google' && googleDest.services.some(s => s.id === selected)) return
      setSelected(firstGoogleId || fallback)
      setEditing(false)
      return
    }
    if (!places.some(p => p.id === selected)) {
      setSelected(fallback)
      setEditing(false)
    }
  }, [selected, places, googleDest, firstGoogleId, hasOrg, fallback])

  useEffect(() => {
    if (firstGoogleId && googleDest?.kind === 'google' && !googleDest.services.some(s => s.id === selectedGoogle)) {
      setSelectedGoogle(firstGoogleId)
    }
  }, [firstGoogleId, googleDest, selectedGoogle])

  const activePlace = selected === 'team' || selected === 'organization' ? undefined : places.find(p => p.id === selected)
  const inGoogle = Boolean(activePlace && isGooglePlaceId(activePlace.id))

  const selectDestination = (destId: string) => {
    setEditing(false)
    setEditError('')
    if (destId === 'google') {
      const target = googleDest?.kind === 'google' && googleDest.services.some(s => s.id === selectedGoogle)
        ? selectedGoogle
        : firstGoogleId || 'team'
      remember(target)
      return
    }
    remember(destId)
  }

  const selectGoogleService = (serviceId: string) => {
    setSelectedGoogle(serviceId)
    remember(serviceId)
    setEditing(false)
    setEditError('')
  }

  const activeDraft = activePlace ? (drafts[activePlace.id] ?? activePlace.suggestion) : ''
  const activePending = activePlace ? pending[activePlace.id] : undefined
  const hasAction = Boolean(activePlace?.action.trim())
  const visiblePending: PendingPlaceAction | undefined =
    !activePlace || activePlace.id === 'mcp'
      ? undefined
      : activePending === 'setup' && !activePlace.enabled && hasAction
        ? 'setup'
        : activePending === 'pause' && activePlace.enabled
          ? 'pause'
          : undefined

  const openEditor = () => {
    if (!activePlace) return
    setEditInput(drafts[activePlace.id] ?? activePlace.suggestion)
    setEditError('')
    setEditing(true)
  }

  const handleTurnOn = () => {
    if (!activePlace || !hasAction || busy) return
    const prompt = buildPlaceSetupPrompt(activePlace, drafts[activePlace.id])
    if (prompt) onRunPrompt(activePlace.id, 'setup', prompt)
  }

  const handleSaveEdit = () => {
    if (!activePlace) return
    const trimmed = editInput.trim()
    if (!trimmed) {
      setEditError('Describe what the agent should do.')
      return
    }
    setDrafts(old => ({ ...old, [activePlace.id]: trimmed }))
    setEditError('')
    // For already-enabled places, Change submits the updated instruction through the same setup route
    // without setting a false "Setup pending" badge; keep the editor open if queuing fails.
    if (activePlace.enabled && hasAction && !busy) {
      const prompt = buildPlaceSetupPrompt(activePlace, trimmed)
      if (!prompt || !onRunPrompt(activePlace.id, 'change', prompt)) return
    }
    setEditing(false)
  }

  const handleTurnOff = () => {
    if (!activePlace || busy) return
    onRunPrompt(activePlace.id, 'pause', buildPlacePausePrompt(activePlace))
  }

  return (
    <section aria-label="Share your agent" className="text-xs [container-type:inline-size] [overflow-wrap:anywhere]">
      <div className="grid grid-cols-1 [@container(min-width:440px)]:grid-cols-[minmax(150px,0.6fr)_minmax(0,1.6fr)]">
        {/* Left destination list (scrollable on narrow screens, stacked list on desktop) */}
        <div className="min-w-0 border-b border-border pb-2 [@container(min-width:440px)]:border-b-0 [@container(min-width:440px)]:border-r [@container(min-width:440px)]:pr-2">
          <div hidden={externalOnly} className="px-1.5 pb-2">
            <p className="text-sm font-semibold text-foreground">Share your agent</p>
            <p className="text-[11px] text-muted-foreground">Chat access stays the same.</p>
          </div>
          <div role="group" aria-label="Share destinations" className="flex gap-1 overflow-x-auto [@container(min-width:440px)]:flex-col">
            {destinations.map(dest => {
              const isSelected = dest.kind === 'google' ? inGoogle : selected === dest.id
              let isOn = false
              let subLabel = 'Off'
              if (dest.kind === 'team') {
                isOn = sharedWithTeam
                subLabel = sharedWithTeam ? 'On' : 'Off'
              } else if (dest.kind === 'org') {
                isOn = orgShared
                subLabel = orgShared ? 'On' : 'Off'
              } else if (dest.kind === 'google') {
                const enabledServices = dest.services.filter(s => s.enabled)
                const pendingGoogle = dest.services.some(s => !s.enabled && Boolean(s.action.trim()) && pending[s.id] === 'setup')
                const anyAction = dest.services.some(s => Boolean(s.action.trim()))
                isOn = enabledServices.length > 0
                subLabel = isOn
                  ? enabledServices.map(shortGoogleLabel).join(', ')
                  : pendingGoogle
                    ? 'Setup pending'
                    : !anyAction
                      ? 'Not connected'
                      : `${dest.services.length} ${dest.services.length === 1 ? 'service' : 'services'}`
              } else {
                const place = dest.place
                const isMcp = place.id === 'mcp'
                isOn = !isMcp && place.enabled
                subLabel = isMcp
                  ? place.enabled
                    ? 'Address ready'
                    : !place.action.trim()
                      ? 'Not connected'
                      : 'Off'
                  : isOn
                    ? 'On'
                    : !place.action.trim()
                      ? 'Not connected'
                      : pending[place.id] === 'setup'
                        ? 'Setup pending'
                        : 'Off'
              }
              return (
                <button
                  key={dest.id}
                  type="button"
                  data-share-dest={dest.id}
                  aria-pressed={isSelected}
                  onClick={() => selectDestination(dest.id)}
                  className={`flex max-w-full shrink-0 items-center gap-2 rounded-lg border px-2 py-1.5 text-left transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring ${
                    isSelected
                      ? 'border-primary/40 bg-primary/10 text-foreground'
                      : 'border-transparent hover:bg-muted'
                  }`}
                >
                  <PlaceIcon id={dest.id} className="h-4 w-4 shrink-0 text-muted-foreground" />
                  <span className="grid min-w-0 flex-1">
                    <span className="truncate text-xs font-semibold text-foreground">{dest.title}</span>
                    <span className={`flex items-center gap-1 truncate text-[11px] ${isOn ? 'text-emerald-600 dark:text-emerald-400' : 'text-muted-foreground'}`}>
                      {isOn && <StatusDot />}
                      <span className="truncate">{subLabel}</span>
                    </span>
                  </span>
                  <ChevronRight aria-hidden="true" className={`hidden h-3.5 w-3.5 shrink-0 [@container(min-width:440px)]:block ${isSelected ? 'text-primary' : 'text-muted-foreground'}`} />
                </button>
              )
            })}
          </div>
        </div>

        {/* Right detail pane */}
        <div className="min-w-0 pt-3 [@container(min-width:440px)]:pl-4 [@container(min-width:440px)]:pt-0" aria-live="polite">
          {selected === 'team' ? (
            teamPanel
          ) : selected === 'organization' && orgPanel ? (
            orgPanel
          ) : activePlace ? (
            <div>
              <div className="flex items-center justify-between gap-2">
                <div className="flex min-w-0 items-center gap-2">
                  <PlaceIcon id={inGoogle ? 'google' : activePlace.id} className="h-4 w-4 shrink-0 text-foreground" />
                  <h3 className="truncate text-sm font-semibold text-foreground">{inGoogle ? 'Google Apps' : activePlace.title}</h3>
                </div>
                {activePlace.id === 'mcp' ? (
                  activePlace.enabled ? (
                    <span className="shrink-0 text-[11px] font-medium text-muted-foreground">Address ready</span>
                  ) : (
                    <span className="shrink-0 text-[11px] text-muted-foreground">Off</span>
                  )
                ) : activePlace.enabled ? (
                  <span className="inline-flex shrink-0 items-center gap-1.5 text-[11px] font-medium text-emerald-600 dark:text-emerald-400">
                    <StatusDot />
                    {inGoogle ? `${shortGoogleLabel(activePlace)} on` : 'On'}
                  </span>
                ) : visiblePending === 'setup' ? (
                  <span className="shrink-0 text-[11px] font-medium text-amber-600 dark:text-amber-400">Setup pending</span>
                ) : (
                  <span className="shrink-0 text-[11px] text-muted-foreground">Off</span>
                )}
              </div>

              {inGoogle && googleDest?.kind === 'google' && (
                <div role="group" aria-label="Google services" className="mt-2.5 flex flex-wrap gap-1 border-b border-border pb-2.5">
                  {googleDest.services.map(service => {
                    const active = service.id === activePlace.id
                    return (
                      <button
                        key={service.id}
                        type="button"
                        data-google-service={service.id}
                        aria-pressed={active}
                        onClick={() => selectGoogleService(service.id)}
                        className={`inline-flex items-center gap-1 rounded-md border px-2 py-1 text-[11px] font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring ${
                          active
                            ? 'border-primary/40 bg-primary/10 text-primary'
                            : 'border-transparent text-muted-foreground hover:bg-muted hover:text-foreground'
                        }`}
                      >
                        <PlaceIcon id={service.id} className="h-3.5 w-3.5 shrink-0" />
                        <span>{shortGoogleLabel(service)}</span>
                        {service.enabled && <StatusDot className="ml-0.5" />}
                      </button>
                    )
                  })}
                </div>
              )}

              {!hasAction ? (
                <div className="mt-3 rounded-lg border border-dashed border-border p-3">
                  <p className="text-xs font-semibold text-foreground">{activePlace.suggestion || activePlace.title}</p>
                  {activePlace.why && <p className="mt-1 text-xs text-muted-foreground">{activePlace.why}</p>}
                  {visiblePending === 'pause' && (
                    <p role="status" className="mt-1.5 text-[11px] font-medium text-amber-600 dark:text-amber-400">
                      Pause requested — finish in this agent’s chat.
                    </p>
                  )}
                  {activePlace.enabled && activePlace.id !== 'mcp' && (
                    <div className="mt-2.5">
                      <button
                        type="button"
                        disabled={busy}
                        onClick={handleTurnOff}
                        className="rounded-lg border border-border bg-background px-3 py-1.5 text-xs font-medium text-foreground hover:bg-muted disabled:opacity-50"
                      >
                        Turn off
                      </button>
                    </div>
                  )}
                </div>
              ) : (
                <div className="mt-3">
                  <div className={`flex items-center gap-1.5 text-xs font-semibold ${activePlace.enabled && activePlace.id !== 'mcp' ? 'text-emerald-600 dark:text-emerald-400' : 'text-primary'}`}>
                    <Sparkles aria-hidden="true" className="h-3.5 w-3.5 shrink-0" />
                    <span>{editing ? 'Change the instruction' : activePlace.id === 'mcp' ? 'Connect Claude, ChatGPT or Grok' : activePlace.enabled ? 'Suggested change' : `Suggested by ${agentName || 'this agent'}`}</span>
                  </div>

                  {editing ? (
                    <div className="mt-2">
                      <textarea
                        aria-label={`Instruction for ${activePlace.title}`}
                        value={editInput}
                        maxLength={500}
                        rows={3}
                        onChange={event => { setEditInput(event.target.value); if (editError) setEditError('') }}
                        className="w-full rounded-lg border border-border bg-background p-2 text-xs text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                      />
                      {editError && <p role="alert" className="mt-1 text-[11px] text-destructive">{editError}</p>}
                      <p className="mt-1 text-[11px] text-muted-foreground">Edit in plain words. Sending asks this agent to apply only this setup.</p>
                      <div className="mt-2.5 flex flex-wrap items-center gap-2">
                        <button
                          type="button"
                          disabled={busy}
                          onClick={handleSaveEdit}
                          className="rounded-lg bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground hover:bg-primary/90 disabled:opacity-50"
                        >
                          {activePlace.enabled ? 'Send change' : 'Use this instruction'}
                        </button>
                        <button
                          type="button"
                          disabled={busy}
                          onClick={() => { setEditing(false); setEditError('') }}
                          className="rounded-lg border border-border bg-background px-3 py-1.5 text-xs font-medium text-foreground hover:bg-muted disabled:opacity-50"
                        >
                          Cancel
                        </button>
                      </div>
                    </div>
                  ) : (
                    <>
                      <p className="mt-1.5 whitespace-pre-wrap text-sm font-medium leading-snug text-foreground">{activeDraft}</p>
                      {activePlace.why && <p className="mt-1 text-xs text-muted-foreground">{activePlace.why}</p>}
                      {visiblePending && (
                        <p role="status" className="mt-1.5 text-[11px] font-medium text-amber-600 dark:text-amber-400">
                          {visiblePending === 'pause'
                            ? 'Pause requested — finish in this agent’s chat.'
                            : 'Setup pending — finish in this agent’s chat.'}
                        </p>
                      )}
                      <div className="mt-3 flex flex-wrap items-center gap-2">
                        {activePlace.id === 'mcp' ? (
                          <button type="button" disabled={busy} onClick={handleTurnOn}
                            className="rounded-lg bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground hover:bg-primary/90 disabled:opacity-50">
                            Show me how
                          </button>
                        ) : activePlace.enabled ? (
                          <>
                            <button
                              type="button"
                              disabled={busy}
                              onClick={openEditor}
                              className="rounded-lg border border-border bg-background px-3 py-1.5 text-xs font-medium text-foreground hover:bg-muted disabled:opacity-50"
                            >
                              Change
                            </button>
                            <button
                              type="button"
                              disabled={busy}
                              onClick={handleTurnOff}
                              className="rounded-lg border border-border bg-background px-3 py-1.5 text-xs font-medium text-foreground hover:bg-muted disabled:opacity-50"
                            >
                              Turn off
                            </button>
                          </>
                        ) : (
                          <>
                            <button
                              type="button"
                              disabled={busy}
                              onClick={handleTurnOn}
                              className="rounded-lg bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground hover:bg-primary/90 disabled:opacity-50"
                            >
                              Turn on
                            </button>
                            <button
                              type="button"
                              disabled={busy}
                              onClick={openEditor}
                              className="rounded-lg border border-border bg-background px-3 py-1.5 text-xs font-medium text-foreground hover:bg-muted disabled:opacity-50"
                            >
                              Change
                            </button>
                          </>
                        )}
                      </div>
                    </>
                  )}

                  {(activePlace.example.trim() || activePlace.reply.trim()) && (
                    <div className="mt-3.5 overflow-hidden rounded-lg border border-border bg-background">
                      <div className="flex items-center justify-between gap-2 border-b border-border px-2.5 py-1.5 text-[11px]">
                        <span className="truncate font-semibold text-foreground">{activePlace.title}</span>
                        <span className="shrink-0 text-muted-foreground">Example</span>
                      </div>
                      <div className="space-y-2 p-2.5 text-xs">
                        {activePlace.example.trim() && (
                          <p className="whitespace-pre-wrap text-foreground">{activePlace.example}</p>
                        )}
                        {activePlace.reply.trim() && (
                          <div className="border-l-2 border-border pl-2.5">
                            <p className="text-[11px] font-semibold text-foreground">{agentName || 'Agent'}</p>
                            <p className="mt-0.5 whitespace-pre-wrap text-muted-foreground">{activePlace.reply}</p>
                          </div>
                        )}
                      </div>
                    </div>
                  )}

                  <p className="mt-3 flex items-start gap-1.5 text-[11px] text-muted-foreground">
                    <Lock aria-hidden="true" className="mt-0.5 h-3.5 w-3.5 shrink-0" />
                    <span>Chat access stays the same. Only the selected setup runs through this agent.</span>
                  </p>
                </div>
              )}
            </div>
          ) : null}
        </div>
      </div>
    </section>
  )
}
