import { requestTeamCard } from '../../utils/agentPurposeDraft'
import { lazy, Suspense, useEffect, useId, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { ArrowLeftRight, ChevronDown, CircleHelp, GitFork, MessageSquare, Pencil, Plus, Share2, Users, X } from 'lucide-react'
import { Avatar } from '../../components/ui/Avatar'
import { HeaderIconHint } from '../../components/chat/HeaderIconHint'
import { ForkToTeammate } from '../../components/chat/ForkToTeammate'
import { CHAT_INSERT_QUOTE_EVENT, withInsert, type InsertQuoteDetail } from '../../components/chat/ReplyQuote'
import { useChatStore } from '../../stores/useChatStore'
import { CHAT_FOCUS_COMPOSER_EVENT } from '../../utils/workspacePaneChat'
import { AgentCardPreview } from './AgentCardPreview'
import { AgentIntroduce, type AgentIntroduction } from './AgentIntroduce'
import { AudiencePeoplePicker } from './AudiencePeoplePicker'
import { useClaudeAIMirroredViewers } from './ClaudeAILinkMenuItem'
import { openCrewAccess } from './MacSharedAgents'
import { SharePeoplePanel } from './SharePeoplePanel'
import { buildShareStatusItems, sharePill, type ShareAccessChange } from './shareAccessModel'
import { AgentFunctionList, SharePermissionsPanel } from './SharePermissionsPanel'
import { ShareAskAgent, WRITE_PERMISSIONS_PROMPT } from './ShareAskAgent'
import { UnifiedShare, placeSummary, useShareTime } from './UnifiedShare'
import { PairAccessControls, PairingAvailability, runsOnMac } from './PairAccessControls'
import { isPairAccessEnabled, type PairAccessInput, type PairAccessPayload } from './pairAccess'
import { AgentRunsList } from './AgentRunsList'
import { EDIT_AGENT_CARD_EVENT } from './AgentRunsSection'
import { useAgentRuns } from './agentRuns'
import { SharePlacesPanel, type PendingPlaceAction, type SharePlaceAction } from './SharePlacesPanel'
import { buildPlaceSetupPrompt, classifyShareQueueState, countEnabledSharePlaces, reconcilePendingPlaces, type PendingPlaceEntry } from './sharePlaces'
import { useChatPresence } from './useChatPresence'
import { ONLINE_AGENTS_CHANGED_EVENT } from '../../api/orgAgents'
import { crewFunctionsApi, type CrewFunction } from '../../api/crewFunctions'
import {
  agentCard,
  crewSharePage,
  saveTeamAgentAccess,
  saveTeamAgentRule,
  teamChanged,
  teamFailure,
  teamRequest,
  type AgentCard,
  type CrewShareAgent,
  type TeamAgentRuleResponse,
  type TeamTabAgent,
  type TeamTabState,
} from './teamApi'
import { useCompanyPageStore } from './company/companyPageStore'

const ProfileNudge = lazy(() => import('./ProfileNudge'))

const item = 'flex w-full items-start gap-2.5 rounded-lg px-2.5 py-2 text-left text-sm hover:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'
const sub = 'block text-xs text-muted-foreground'

/** Whether a queued Share setup/pause prompt is still active in the target chat tab (#8557). */
function isPlacePromptInFlight(tabId: string, prompt: string): boolean {
  const tab = useChatStore.getState().chatTabs[tabId]
  if (!tab || tab.config?.queueError) return false
  if (tab.isStreaming || tab.config?.isQueueProcessing) return true
  if (tab.config?.queuedMessages?.includes(prompt)) return true
  if (tab.config?.queuedSubmission?.messages?.includes(prompt)) return true
  if (tab.config?.pendingSubmission?.message === prompt) return true
  return false
}

/** Puts "#" in this chat's message box so the # picker opens (the open composer, else its saved draft). */
function askTeammate(tabId: string, text = '#') {
  const detail: InsertQuoteDetail = { tabId, text, plain: true }
  window.dispatchEvent(new CustomEvent<InsertQuoteDetail>(CHAT_INSERT_QUOTE_EVENT, { detail }))
  if (detail.handled) return
  const store = useChatStore.getState()
  store.setTabConfig(tabId, { inputText: withInsert(store.getTabConfig(tabId)?.inputText || '', detail) })
  window.setTimeout(() => window.dispatchEvent(new CustomEvent(CHAT_FOCUS_COMPOSER_EVENT)), 30)
}

/** One line of the card as the agent wrote it (owner, 15 Dec 13:33: the agent fills these, the person doesn't type). */
function CardText({ label, value }: { label: string; value: string }) {
  if (!value.trim()) return null
  return <div className="mt-2">
    <p className="text-muted-foreground">{label}</p>
    <p className="mt-0.5 whitespace-pre-wrap">{value.trim()}</p>
  </div>
}

// A sibling of the control, never nested inside a switch or label.
function SettingHelp({ label, children }: { label: string; children: string }) {
  const id = useId()
  const [shown, setShown] = useState(false)
  return <>
    <button type="button" aria-label={`About ${label}`} aria-expanded={shown} aria-controls={id}
      onClick={() => setShown(value => !value)}
      className="inline-flex size-5 shrink-0 items-center justify-center rounded-full text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring">
      <CircleHelp aria-hidden="true" className="size-3.5" />
    </button>
    <span hidden={!shown} id={id} className="order-last basis-full text-xs font-normal leading-relaxed text-muted-foreground">{children}</span>
  </>
}

function PersonInstructions({ people, lines, busy, save, prepare }: {
  prepare: (person: string) => void
  people: { user_id: string; name: string }[]
  lines: NonNullable<TeamTabAgent['when_asks']>
  busy: boolean
  save: (body: { when_asks: Record<string, string> }) => Promise<unknown>
}) {
  const personId = useId()
  const [person, setPerson] = useState('')
  if (!people.length) return null
  const previous = lines.find(item => item.user_id === person)?.line || ''
  return <details className="group/instructions mt-3 space-y-1.5 border-t border-border pt-2 text-xs">
    <summary className="flex cursor-pointer list-none items-center gap-2 py-1 font-medium [&::-webkit-details-marker]:hidden">
      Instructions by person
      {lines.length > 0 && <span className="text-muted-foreground">{lines.length}</span>}
      <ChevronDown aria-hidden className="ml-auto size-3.5 -rotate-90 text-muted-foreground group-open/instructions:rotate-0" />
    </summary>
    {lines.map(line => <CardText key={line.user_id} label={`When ${line.name} asks`} value={line.line} />)}
    <div className="flex flex-wrap items-center gap-1">
      <label htmlFor={personId} className="font-medium">Teammate</label>
      <SettingHelp label="instructions by person">Give the agent guidance for one teammate’s requests. This doesn’t change who can open the chat or which questions they can ask.</SettingHelp>
    </div>
    <select id={personId} className="block w-full rounded border border-border bg-background p-1.5" value={person} disabled={busy}
      onChange={e => setPerson(e.target.value)}>
      <option value="">Choose a teammate</option>
      {people.map(item => <option key={item.user_id} value={item.user_id}>{item.name}</option>)}
    </select>
    {person && <>
      <div className="flex gap-3">
        <button type="button" className="font-medium text-primary" disabled={busy} onClick={() => prepare(person)}>
          {previous ? 'Update with AI' : 'Fill with AI'}
        </button>
        {previous && <button type="button" disabled={busy} className="text-muted-foreground hover:underline"
          onClick={() => void save({ when_asks: { [person]: '' } })}>Remove instructions</button>}
      </div>
    </>}
  </details>
}

function QuestionRules({ lines, busy, questionsOnly, rules, generate }: {
  generate: () => void
  lines: AgentCard; busy: boolean
  questionsOnly: boolean
  rules: (body: { questions_only?: boolean }) => void
}) {
  const questions = lines.questions.map(q => q.trim()).filter(Boolean)
  return <div className="text-xs">
    {/* Only these questions (owner, 15 Dec 09:54): the server refuses others' free text when it is on. */}
    <div className="mt-2 flex flex-wrap items-center gap-1">
      <button type="button" role="switch" aria-checked={questionsOnly} aria-label="Only these questions" disabled={busy || (!questions.length && !questionsOnly)} onClick={() => rules({ questions_only: !questionsOnly })}
        className="flex items-center gap-2 text-left disabled:opacity-50">
        <span aria-hidden="true" className={`inline-flex h-4 w-7 shrink-0 items-center rounded-full p-0.5 transition-colors ${questionsOnly ? 'bg-primary' : 'bg-muted-foreground/30'}`}>
          <span className={`h-3 w-3 rounded-full bg-background shadow transition-transform ${questionsOnly ? 'translate-x-3' : ''}`} />
        </span>
        <span>Only these questions</span>
      </button>
      <SettingHelp label="only these questions">People with Ask access only and their agents can send only the listed questions. If they ask something else, they get the list. You and anyone with Read & reply can still type freely.</SettingHelp>
    </div>
    {!questions.length && <button type="button" className="mt-1 font-medium text-primary" disabled={busy}
      onClick={generate}>Generate questions</button>}
    {questions.length > 0 && <p className="mt-1 text-[11px] text-muted-foreground">
      {questionsOnly ? 'People with Ask access only and their agents must choose a listed question.' : 'People with Ask access only and their agents can also ask their own questions.'}
    </p>}
  </div>
}

/** The functions people can call on this agent (only shown when it has some): the project's functions run by it. */
function useAgentFunctions(projectId: string, agentName: string | undefined, isDefault: boolean, active: boolean) {
  const [functions, setFunctions] = useState<CrewFunction[]>([])
  const [failed, setFailed] = useState(false)
  useEffect(() => {
    if (!active || !projectId) return
    let live = true
    const slug = (name: string) => name.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '')
    void crewFunctionsApi.list({ profileId: 'work', projectId }).then(list => {
      if (!live) return
      setFailed(false)
      setFunctions(list.functions.filter(fn => !fn.implicit && (fn.agent ? slug(fn.agent) === slug(agentName || '') : isDefault)))
    }).catch(() => { if (live) { setFunctions([]); setFailed(true) } })
    return () => { live = false }
  }, [active, projectId, agentName, isDefault])
  return { functions, failed }
}

/**
 * The chat header's Team chips (owner, 15 Dec 12:39, #8285; before: one Team box, #7449 / #7533). An own chat has two
 * labelled chips, one choice each: Pairing (who works in this chat) and Team (whether the Team can ask it). Each opens
 * a panel as wide as the chat. A teammate's chat keeps one "Shared with you" chip in the same style.
 */
export function TeamBox({ state, agent, identity, projectId, tabId, sessionId }: {
  state: TeamTabState
  /** This chat's own Team row; without one there is no Pairing or Team choice. */
  agent?: TeamTabAgent
  identity?: { purpose?: string; examples?: string[] }
  projectId: string
  tabId: string
  sessionId?: string
}) {
  const { view, target } = state
  const [open, setOpenPanel] = useState<'pair' | 'team' | null>(null)
  const [page, setPage] = useState<'menu' | 'nudge'>('menu')
  const [sheet, setSheet] = useState<'fork' | null>(null)
  const [card, setCard] = useState<CrewShareAgent>()
  const [cardRead, setCardRead] = useState(false)
  const cardLoadedKey = useRef('')
  const [savedPair, setSavedPair] = useState<{ pair: string; people: { user_id: string; name: string }[]; pair_access?: PairAccessInput }>()
  const [pendingPlaces, setPendingPlaces] = useState<Record<string, PendingPlaceEntry>>({})
  const shareFetchFailed = useRef(false)
  const [savedRules, setSavedRules] = useState<TeamTabAgent['when_asks']>()
  const [editPurpose, setEditPurpose] = useState<string>()
  const [savedCard, setSavedCard] = useState<AgentCard>()
  // An online agent's card, open in Share: before its first share (with who gets access) or to edit it (#9057).
  const [introducing, setIntroducing] = useState<{ name?: string; changes?: ShareAccessChange[]; addedNames?: string[] }>()
  const [sharing, setSharing] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const pairChip = useRef<HTMLButtonElement>(null)
  const teamChip = useRef<HTMLButtonElement>(null)
  const panel = useRef<HTMLDivElement>(null)
  const me = view?.people?.find(person => person.you)
  // The original of a forked chat is askable only while the server still lists it as shared with you.
  const parentReachable = Boolean(agent?.forked_from_agent_id && view?.agents?.some(row => row.id === agent.forked_from_agent_id && !row.mine && row.can_message))
  const teammates = (view?.people || []).filter(person => !person.you && person.note !== 'you' && person.note !== 'invited')
  const teamName = view?.team?.name || 'This Team'
  const mine = Boolean(agent?.mine && agent.kind !== 'terminal')
  // Two separate choices (owner, 15 Dec 10:03, #8197): Pair (who works in this chat: Only me / Chosen people / Whole
  // Team) and Share (Share with Team: one switch, the whole Team and their agents).
  const audience = agent?.audience || 'only_me'
  const unified = Boolean(mine && view?.unified_share)
  const paired = audience !== 'only_me'
  const chosen = (mine ? agent?.people : agent?.pair?.people) || []
  const chosenIDs = new Set(chosen.map(person => person.user_id))
  // Who is reading this chat now (#4863): live faces come first, then chosen people, then the rest.
  const live = useChatPresence(paired && mine ? target : undefined, agent?.id, sessionId)
  const mirroredViewers = useClaudeAIMirroredViewers(sessionId, target?.connection, Boolean(mine && (open === 'pair' || (unified && open === 'team'))))
  const here = new Set(live.filter(person => person.user_id !== me?.user_id).map(person => person.user_id))
  const faces = [...teammates].sort((a, b) => Number(here.has(b.user_id)) - Number(here.has(a.user_id)) || Number(chosenIDs.has(b.user_id)) - Number(chosenIDs.has(a.user_id)))
  const [picking, setPicking] = useState(false)
  const setOpen = (value: 'pair' | 'team' | null) => setOpenPanel(value)
  const anchor = open === 'team' ? teamChip : pairChip

  // Sharing your agent with the Team for the first time without a profile picture offers one (as the old Team pill did).
  const meId = me?.user_id
  const hasPicture = Boolean(me?.avatar_url || me?.avatar_icon)
  const scope = JSON.stringify([target?.connection, target?.sshConnection, projectId, meId, agent?.id])
  const agentShared = Boolean(agent?.shared)
  const previous = useRef({ scope, shared: agentShared })
  useEffect(() => {
    const before = previous.current
    previous.current = { scope, shared: agentShared }
    if (unified || !mine || !meId || hasPicture || !agentShared || before.scope !== scope || before.shared !== false) return
    let active = true
    void import('./ProfileNudge').then(async ({ needsPicture }) => {
      if (active && await needsPicture(target?.connection, meId)) { setPage('nudge'); setOpenPanel('team') }
    }).catch(() => {})
    return () => { active = false }
  }, [unified, mine, agentShared, scope, hasPicture, meId, target?.connection])

  // The Share card for this agent says where its sharing is saved and whether Team needs its card set up first.
  const agentKey = agent?.key
  const sharePlacesEnabled = Boolean(mine && view?.share_places_enabled)
  const [placeNames, setPlaceNames] = useState<string[]>()
  useEffect(() => { setCard(undefined); setPendingPlaces({}) }, [agentKey, projectId, tabId])
  useEffect(() => { setSavedRules(undefined); setSavedPair(undefined) }, [agentKey, open])
  useEffect(() => {
    if (!open || !target || !mine || !agentKey) {
      cardLoadedKey.current = ''
      setCardRead(false)
      return
    }
    const placesFor = open === 'team' && sharePlacesEnabled ? agentKey : undefined
    const fetchKey = `${target.connection || ''}:${target.project}:${agentKey}:${placesFor || ''}`
    if (cardLoadedKey.current !== fetchKey) setCardRead(false)
    let active = true
    const req = placesFor ? crewSharePage(target, placesFor) : crewSharePage(target)
    void req.then(value => {
      if (!active) return
      const cards = value.agents.filter(entry => entry.key === agentKey)
      const matched = cards.find(entry => !entry.team || entry.team === target.project) || cards[0]
      setCard(previous => {
        if (!matched) return matched
        if (sharePlacesEnabled && !placesFor && previous && previous.key === matched.key && previous.ask?.places && matched.ask && !matched.ask.places) {
          return { ...matched, ask: { ...matched.ask, places: previous.ask.places } }
        }
        return matched
      })
      cardLoadedKey.current = fetchKey
      setSavedPair(undefined)
      if (placesFor && shareFetchFailed.current) {
        shareFetchFailed.current = false
        setError('')
      }
      const latestPlaces = matched?.ask?.places
      if (unified && placesFor) setPlaceNames(placeSummary(latestPlaces))
      if (latestPlaces) {
        setPendingPlaces(old => reconcilePendingPlaces(old, latestPlaces, prompt => isPlacePromptInFlight(tabId, prompt)))
      }
    }).catch(cause => {
      if (active && (unified || placesFor)) {
        shareFetchFailed.current = true
        setCard(undefined)
        setError(teamFailure(cause).message)
      }
    }).finally(() => { if (active) setCardRead(true) })
    return () => { active = false }
  }, [open, target, mine, agentKey, tabId, unified, sharePlacesEnabled, view, audience, agent?.shared, agent?.people?.length, agent?.ask_people?.length, agent?.purpose, agent?.when_others_ask])

  useEffect(() => { if (!open) { setIntroducing(undefined); setPage('menu'); setError(''); shareFetchFailed.current = false; setPicking(false) } }, [open])

  useEffect(() => {
    setSavedCard(undefined)
    setEditPurpose(undefined)
    if (!sessionId || !mine || open !== 'team' || page !== 'menu') return
    let current = true
    void agentCard(sessionId, {}).then(value => {
      if (current && value.ok) setSavedCard(value)
    }).catch(() => { /* The listed identity remains available. */ })
    return () => { current = false }
  }, [sessionId, mine, open, page, agentKey])
  // A Places-only share needs a closed-state label before opening the menu.
  // Resolve once per active chat/connection, never on the Team polling cycle.
  const preload = unified && sharePlacesEnabled && !open && !placeNames
  const connection = target?.connection
  const project = target?.project
  const sshConnection = target?.sshConnection
  useEffect(() => {
    if (!preload || !project || !agentKey) return
    let active = true
    void crewSharePage({ project, connection, sshConnection, localProject: target?.localProject }, agentKey)
      .then(page => {
        if (!active) return
        const rows = page.agents.filter(a => a.key === agentKey)
        const match = rows.find(a => !a.team || a.team === project) || rows[0]
        setPlaceNames(placeSummary(match?.ask?.places))
      }).catch(() => { /* the interactive read reports errors */ })
    return () => { active = false }
  }, [preload, project, agentKey, connection, sshConnection, target?.localProject, meId])
  useEffect(() => { setPlaceNames(undefined) }, [scope, project, agentKey])
  const sharePlaces = card?.key === agentKey ? card?.ask?.places : undefined
  const hasPlaces = Boolean(sharePlaces && sharePlaces.length > 0)
  const mcpPlace = sharePlaces?.find(place => place.id === 'mcp')
  const { list: runs } = useAgentRuns(sessionId, projectId, unified && open === 'team')
  const showShareChip = unified || sharePlacesEnabled || hasPlaces
  const compact = mine && open === 'team'
  const teamPanelMaxWidth = unified ? 520 : hasPlaces ? 760 : 400
  // Anchor the Share/Team menu to its chip, keeping it within the chat.
  useLayoutEffect(() => {
    const chip = anchor.current
    const box = panel.current
    if (!open || !chip || !box) return
    const row = chip.closest('[data-chat-header]') || chip.parentElement || chip
    const column = chip.closest('[data-ui-workspace]')?.querySelector('[data-work-chat-column]')
    const place = () => {
      const area = row.getBoundingClientRect()
      const body = column?.getBoundingClientRect()
      const rect = chip.getBoundingClientRect()
      const top = Math.max(area.bottom, rect.bottom) + 4
      const bounds = body?.width ? body : area
      const start = Math.max(8, bounds.left)
      const end = Math.min(window.innerWidth - 8, bounds.right)
      const width = Math.min(compact ? teamPanelMaxWidth : Infinity, Math.max(0, end - start))
      const left = compact ? Math.max(start, Math.min(rect.left, end - width)) : start
      box.style.left = left + 'px'
      box.style.width = width + 'px'
      box.style.top = top + 'px'
      box.style.maxHeight = `calc(100dvh - ${top + 16}px)`
    }
    const outside = (event: Event) => {
      const node = event.target as Node
      if (node instanceof Element && node.closest('[data-share-menu="true"]')) return
      if (!box.contains(node) && !pairChip.current?.contains(node) && !teamChip.current?.contains(node)) setOpenPanel(null)
    }
    const escape = (event: KeyboardEvent) => {
      if (event.key !== 'Escape') return
      if (document.querySelector('[data-share-menu="true"]')) return
      const active = document.activeElement
      if (active instanceof HTMLInputElement && box.contains(active) && active.value) return
      if (active instanceof HTMLTextAreaElement && box.contains(active) && active.dataset.unsaved) return
      event.preventDefault()
      event.stopPropagation()
      setOpenPanel(null)
      chip.focus()
    }
    place()
    box.focus({ preventScroll: true })
    const observer = new ResizeObserver(place)
    observer.observe(row)
    if (column) observer.observe(column)
    observer.observe(chip)
    observer.observe(box)
    window.addEventListener('resize', place)
    document.addEventListener('pointerdown', outside)
    document.addEventListener('focusin', outside)
    document.addEventListener('keydown', escape, true)
    return () => {
      observer.disconnect()
      window.removeEventListener('resize', place)
      document.removeEventListener('pointerdown', outside)
      document.removeEventListener('focusin', outside)
      document.removeEventListener('keydown', escape, true)
    }
  }, [open, anchor, compact, teamPanelMaxWidth])

  const close = () => { const chip = anchor.current; setOpenPanel(null); chip?.focus() }
  const openSheet = (which: 'fork') => { setOpenPanel(null); setSheet(which) }

  // Pair (POST /agent-rule pair, people, pair_access) and Share (POST /agent-rule share), the same calls as its Share card.
  const pairAccessEnabled = isPairAccessEnabled(card?.ask)
  const current = unified && !open ? audience : savedPair?.pair || card?.ask?.pair || audience
  const currentPeople = unified && !open ? chosen : savedPair?.people || card?.ask?.people || chosen
  const currentPairAccess = savedPair ? savedPair.pair_access : card?.ask?.pair_access
  const sharedNow = card?.ask ? card.ask.shared : Boolean(agent?.shared)
  const orgSharedNow = card?.ask ? Boolean(card.ask.org_shared) : Boolean(agent?.org_shared)
  const canOrgShare = Boolean(card?.ask?.can_org_share ?? agent?.can_org_share)
  const cardCall = async (body: Parameters<typeof agentCard>[1]) => {
    if (!sessionId) return undefined
    try { return await agentCard(sessionId, body) } catch (cause) { setError(teamFailure(cause).message); return undefined }
  }
  const applyUnifiedRuleResponse = (saved: TeamAgentRuleResponse, opts: { fullAccessReply?: boolean; endedTimer?: boolean }) => {
    const responsePeople = Array.isArray(saved.people?.people) ? saved.people.people : []
    const fullAccessReply = Boolean(opts.fullAccessReply)
    const endedTimer = Boolean(opts.endedTimer)
    setCard(old => old?.ask && old.key === agentKey ? {
      ...old,
      ask: {
        ...old.ask,
        shared: saved.share ?? (fullAccessReply ? false : old.ask.shared),
        org_shared: saved.org_shared ?? (fullAccessReply ? false : old.ask.org_shared),
        org_ask_people: fullAccessReply || 'org_ask_people' in saved ? saved.org_ask_people || [] : old.ask.org_ask_people,
        org_ask_teams: fullAccessReply || 'org_ask_teams' in saved ? saved.org_ask_teams || [] : old.ask.org_ask_teams,
        ...(fullAccessReply || 'ask_people' in saved ? { ask_people: saved.ask_people || [] } : {}),
        ...(fullAccessReply || endedTimer || saved.pair
          ? {
              pair: saved.pair || 'only_me',
              pair_expires_at: saved.pair_expires_at,
              people: responsePeople,
              pair_access: saved.pair_access,
            }
          : {}),
      },
    } : old)
    if (endedTimer || fullAccessReply) setSavedPair(undefined)
  }
  const ruleTarget = () => {
    if (!target || !agent) return undefined
    return {
      where: { project: card?.team || target.project, connection: target.connection, ...(target.sshConnection ? { sshConnection: target.sshConnection } : {}) },
      key: card?.team_key || card?.key || agent.key,
    }
  }
  const save = async (body: Record<string, unknown>) => {
    const dest = ruleTarget()
    if (!dest) return undefined
    setBusy(true); setError('')
    try {
      const saved = await teamRequest<Pick<TeamTabAgent, 'when_asks'>>(dest.where, '/agent-rule', 'POST', { agent_key: dest.key, ...body })
      if (body.when_asks && saved) setSavedRules(saved.when_asks || [])
      setPicking(false)
      teamChanged()
      return saved || {}
    } catch (cause) { setError(teamFailure(cause).message); return undefined } finally { setBusy(false) }
  }
  const time = useShareTime(unified && current !== 'only_me' ? (open && card?.ask ? card.ask.pair_expires_at : agent?.pair_expires_at) : undefined)
  const endLegacySession = async () => {
    const dest = ruleTarget()
    if (busy || !time || !dest) return
    setBusy(true); setError('')
    try {
      const saved = await saveTeamAgentRule(dest.where, { agent_key: dest.key, pair_timer: 'end' })
      if (saved) applyUnifiedRuleResponse(saved, { endedTimer: true })
      setPicking(false)
      teamChanged()
    } catch (cause) { setError(teamFailure(cause).message) } finally { setBusy(false) }
  }
  const applyShareAccess = async (changes: ShareAccessChange[], addedCollaboratorNames?: string[], introduced = false): Promise<boolean> => {
    const dest = ruleTarget()
    if (busy || !cardRead || !card?.ask || changes.length === 0 || !dest) return false
    setBusy(true); setError('')
    let saved: TeamAgentRuleResponse | undefined
    try {
      saved = await saveTeamAgentAccess(dest.where, dest.key, changes)
      if (saved) applyUnifiedRuleResponse(saved, { fullAccessReply: true })
      setPicking(false)
      teamChanged()
    } catch (cause) { setError(teamFailure(cause).message); return false } finally { setBusy(false) }
    if (!saved) return false
    if (sessionId && saved.draft_card && !introduced) {
      const drafted = await cardCall({ draft: true })
      if (drafted?.ok) { setSavedCard(drafted); teamChanged() }
    }
    if (addedCollaboratorNames?.length && saved.pair && saved.pair !== 'only_me') {
      void cardCall({ notice: 'paired', names: addedCollaboratorNames })
    }
    return true
  }
  // Online agents are shared with people who never saw this chat, so the first share says what the agent is.
  const onlineCard = Boolean(unified && view?.online_agents_v1 && sessionId && agent && !runsOnMac(agent, target))
  const needsIntroduction = onlineCard && !agent?.icon && !savedCard?.icon && current === 'only_me' && !sharedNow && !orgSharedNow &&
    ![card?.ask?.ask_people, card?.ask?.org_ask_people, card?.ask?.org_ask_teams].some(list => list?.length)
  // Edit in the right panel's "What others see" opens the card here.
  useEffect(() => {
    if (!onlineCard) return
    const edit = (event: Event) => {
      if ((event as CustomEvent<{ session?: string }>).detail?.session !== sessionId) return
      setOpenPanel('team')
      setIntroducing({})
    }
    window.addEventListener(EDIT_AGENT_CARD_EVENT, edit)
    return () => window.removeEventListener(EDIT_AGENT_CARD_EVENT, edit)
  }, [onlineCard, sessionId])
  const introduce = (name: string, changes: ShareAccessChange[], addedNames?: string[]) => {
    if (onlineCard) console.info('[SHARE_CARD] event=first_share', { agent: agent?.id, introduce: needsIntroduction, has_icon: Boolean(agent?.icon) })
    if (!needsIntroduction) return false
    setIntroducing({ name, changes, addedNames })
    return true
  }
  const saveIntroduction = async (next: AgentIntroduction) => {
    if (busy || !introducing) return
    setBusy(true); setError('')
    const result = await cardCall({ name: next.name, icon: next.icon, purpose: next.purpose, when_others_ask: next.when_others_ask, ...(next.questions?.length ? { questions: next.questions } : {}) })
    setBusy(false)
    if (!result?.ok) return
    setSavedCard(result)
    setCard(old => old?.ask && old.key === agentKey ? { ...old, ask: { ...old.ask, limits: result.when_others_ask } } : old)
    teamChanged()
    window.dispatchEvent(new CustomEvent(ONLINE_AGENTS_CHANGED_EVENT))
    if (introducing.changes) await applyShareAccess(introducing.changes, introducing.addedNames, true)
    setIntroducing(undefined)
  }
  const pair = async (value: string, people?: string[]) => {
    if (busy) return
    if (value === 'chosen' && !people) { setPicking(true); return }
    if (value === current && value !== 'chosen') return
    const saved = await save({ pair: value, ...(people ? { people } : {}) })
    if (saved && value !== 'only_me') {
      const names = value === 'chosen' ? (people || []).map(id => teammates.find(person => person.user_id === id)?.name || '').filter(Boolean) : []
      void cardCall({ notice: 'paired', names })
    }
  }
  const savePairAccess = async (payload: PairAccessPayload, addedNames?: string[]) => {
    if (busy) return undefined
    const saved = await save({ ...payload })
    if (!saved) return undefined
    const response = saved as {
      pair?: string
      people?: { user_id: string; name: string }[] | { people?: { user_id: string; name: string }[] } | null
      pair_access?: PairAccessInput
    }
    const responsePeople = Array.isArray(response.people)
      ? response.people
      : Array.isArray(response.people?.people)
        ? response.people.people
        : undefined
    const nextPeople = responsePeople ?? payload.people.map(id => {
      const existing = currentPeople.find(p => p.user_id === id)
      const member = teammates.find(t => t.user_id === id)
      return { user_id: id, name: member?.name || existing?.name || id }
    })
    setSavedPair({
      pair: response.pair || payload.pair,
      people: nextPeople,
      pair_access: response.pair_access ?? payload.pair_access,
    })
    if (payload.pair !== 'only_me') {
      void cardCall({ notice: 'paired', names: addedNames || [] })
    }
    return saved
  }
  const unpick = (userId: string) => {
    const rest = (card?.ask?.people || chosen).map(person => person.user_id).filter(id => id !== userId)
    void (rest.length ? pair('chosen', rest) : pair('only_me'))
  }
  const share = async (on: boolean) => {
    if (busy) return
    setSharing(on)
    const saved = await save({ share: on })
    setSharing(false)
    if (!saved) return
    setCard(prev => prev?.ask && prev.key === agentKey ? { ...prev, ask: { ...prev.ask, shared: on } } : prev)
    if (!on || hasPlaces) return
    if (requestTeamCard(tabId)) setOpenPanel(null)
    else setError('Shared with Team. Reopen this chat to prepare the card.')
  }
  const toggleOrgShare = async (on: boolean) => {
    if (busy) return
    setSharing(on)
    const saved = await save({ org_shared: on })
    setSharing(false)
    if (!saved) return
    setCard(prev => prev?.ask && prev.key === agentKey ? { ...prev, ask: { ...prev.ask, org_shared: on } } : prev)
    if ((saved as { draft_card?: boolean }).draft_card && sessionId) {
      const drafted = await cardCall({ draft: true })
      if (drafted?.ok) { setSavedCard(drafted); teamChanged() }
    }
  }
  const prepareCard = (request?: string) => {
    if (requestTeamCard(tabId, request)) setOpenPanel(null)
    else setError('Reopen this chat to prepare the card.')
  }
  const runPlacePrompt = (placeId: string, kind: SharePlaceAction, prompt: string): boolean => {
    if (!prompt.trim()) return false
    const store = useChatStore.getState()
    const tab = store.chatTabs[tabId]
    const queueState = tab && !tab.metadata?.isViewOnly && tab.metadata?.agentProfileTabCanWrite !== false
      ? classifyShareQueueState(
          {
            sessionId: tab.sessionId,
            queuedMessages: tab.config?.queuedMessages,
            queueError: tab.config?.queueError,
            isQueueProcessing: tab.config?.isQueueProcessing,
            queuedSubmission: tab.config?.queuedSubmission,
          },
          prompt,
        )
      : 'ready'
    if (queueState === 'blocked') {
      shareFetchFailed.current = false
      setError('This chat has a failed queued message. Use Retry queue in the chat first, then try again.')
      return false
    }
    if (requestTeamCard(tabId, prompt)) {
      if (queueState === 'retry_sole') {
        // Retry only this exact sole failed prompt in place, preserving its queuedSubmission id without duplicates.
        store.setTabConfig(tabId, { queueError: undefined })
      }
      const updatedTab = useChatStore.getState().chatTabs[tabId]
      const trackedInStore = Boolean(updatedTab)
      const queueBlocked = Boolean(updatedTab?.config?.queueError)
      if (placeId === 'mcp' || kind === 'change' || queueBlocked) {
        setPendingPlaces(old => {
          if (!(placeId in old)) return old
          const next = { ...old }
          delete next[placeId]
          return next
        })
      } else {
        setPendingPlaces(old => ({ ...old, [placeId]: { kind, prompt, trackedInStore } }))
      }
      setOpenPanel(null)
      return true
    }
    shareFetchFailed.current = false
    setError('Reopen this chat to update this sharing setup.')
    return false
  }
  const currentTabQueueError = Boolean(useChatStore.getState().chatTabs[tabId]?.config?.queueError)
  const visiblePendingPlaces: Record<string, PendingPlaceAction> = {}
  if (!currentTabQueueError) {
    for (const [id, entry] of Object.entries(pendingPlaces)) {
      visiblePendingPlaces[id] = entry.kind
    }
  }
  const shownLines: AgentCard = { purpose: savedCard?.purpose || identity?.purpose || card?.ask?.purpose || agent?.purpose || '', questions: savedCard?.questions?.length ? savedCard.questions : identity?.examples?.length ? identity.examples : agent?.examples || [], when_others_ask: card?.ask?.limits || agent?.when_others_ask || '', ok: true }
  const canChange = card?.ask ? card.ask.can_change : Boolean(agent?.can_change)
  const fixedLine = !canChange ? (card?.ask?.fixed || agent?.fixed || '') : ''
  const options = card?.ask?.share_options || []
  const { functions, failed: functionsFailed } = useAgentFunctions(projectId, agent?.name, agent?.tab === 'main', open === 'team' && mine)

  // The chips show only the truth: Pairing · Off (owner, 15 Dec 13:31: "pairing off by default, not only me") / the chosen people / Whole Team; Team · Shared or Off.
  const chipAudience = savedPair?.pair || audience
  const chipChosen = savedPair?.people || chosen
  const chipPaired = chipAudience !== 'only_me'
  const pairLabel = chipAudience === 'whole_team' ? 'Whole Team' : chipAudience === 'chosen' ? (chipChosen.length > 2 ? `${chipChosen.length} people` : chipChosen.map(person => person.name).join(', ') || 'Chosen people') : 'Off'
  const teamLabel = sharedNow || orgSharedNow ? 'Shared' : 'Off'
  const shareEnabledCount = hasPlaces ? countEnabledSharePlaces(sharedNow, sharePlaces!, orgSharedNow) : 0
  const shareChipLabel = shareEnabledCount > 0 ? String(shareEnabledCount) : 'Off'
  const shareChipAria = hasPlaces ? `Share · ${shareChipLabel}` : 'Share'
  const peopleSource = open && cardRead && card?.ask ? card.ask : agent
  const inherited = view?.co_owner_read_ids || []
  const fullLabel = current === 'whole_team' ? 'Whole Team in chat'
    : current === 'chosen' ? (currentPeople.length === 1 ? currentPeople[0].name : currentPeople.length + '') + ' in chat' : ''
  const status = buildShareStatusItems({
    source: peopleSource,
    fullLabel,
    time,
    inheritedCount: inherited.length,
    placeNames,
  })
  const summaryLabel = status.length ? status.join(' · ') : sharePlacesEnabled && !placeNames ? 'Check access' : 'Private'
  const preferenceKey = meId ? JSON.stringify([target?.connection, target?.sshConnection, target?.project, meId]) : undefined
  // Going online shares nothing (owner, 19 Dec), so an online agent nobody else can use says so on its Share button.
  const onlyYouOnline = (Boolean(agent?.online_project) || agent?.place === 'server') && summaryLabel === 'Private'
  const pill = sharePill(peopleSource, current, currentPeople.length)
  const chipSize = unified && (pill.ask || pill.collaborate || onlyYouOnline) ? 'h-6 min-w-6 shrink-0 gap-1.5 px-1.5 text-[11px] max-md:h-8' : mine ? 'size-6 shrink-0 justify-center max-md:size-8' : 'h-6 min-w-0 shrink gap-1 px-2 text-[11px] max-md:h-8'
  const chip = (on: boolean, tone: 'pair' | 'team', which: 'pair' | 'team') => `inline-flex ${chipSize} items-center rounded-full border leading-none focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring ${open === which ? 'ring-2 ring-primary/60' : ''} ${on
    ? tone === 'team' ? 'border-success/60 bg-success/10 text-success' : 'border-primary/60 bg-primary/10 text-primary'
    : 'border-border text-muted-foreground hover:border-primary hover:text-foreground'}`
  const option = (selected: boolean) => `flex w-full items-start gap-2.5 rounded-xl border px-3 py-2.5 text-left disabled:cursor-not-allowed disabled:opacity-60 ${selected ? 'border-primary bg-primary/5' : 'border-border hover:bg-muted'}`

  const forkedLine = mine && agent?.forked_from_agent_id && (parentReachable
    ? <button type="button" className={item} onClick={() => { setOpenPanel(null); askTeammate(tabId, `#${agent.forked_from_name || 'parent chat'} `) }}>
      <GitFork aria-hidden="true" className="mt-0.5 h-4 w-4 shrink-0 text-muted-foreground" />
      <span>Forked from {agent.forked_from_owner_name || 'a teammate'}'s {agent.forked_from_name || 'chat'}<span className={sub}>Ask that chat's agent</span></span>
    </button>
    : <p className="flex items-start gap-2 px-2.5 py-1.5 text-xs text-muted-foreground"><GitFork aria-hidden="true" className="mt-0.5 h-3.5 w-3.5 shrink-0" />Forked from {agent.forked_from_owner_name || 'a teammate'}'s {agent.forked_from_name || 'chat'}</p>)
  const invite = <button type="button" className={item} onClick={() => { setOpenPanel(null); openCrewAccess(projectId, '', 'team', 'people') }}>
    <Plus aria-hidden="true" className="mt-0.5 h-4 w-4 shrink-0 text-muted-foreground" />
    <span>Invite someone<span className={sub}>{unified ? 'Share this chat or hand off a copy once a teammate joins' : 'Pairing, Hand off and # names work once a teammate joins'}</span></span>
  </button>

  // Pairing: work together in this chat (non-unified_share layout).
  const pairPanel = <section aria-label="Pairing: work together in this chat">
    <div className="mb-3 flex flex-wrap items-center gap-1 text-sm font-semibold">Pairing: work together in this chat
      <SettingHelp label="pairing">{pairAccessEnabled
        ? 'Invite people to read and reply in this chat, even when Team sharing is off.'
        : 'People you pair with can read the conversation and reply here, even when Team sharing is off.'}</SettingHelp>
    </div>
    <PairingAvailability agent={agent} target={target} />
    {fixedLine ? <p className="text-xs text-muted-foreground">{fixedLine}</p>
      : !cardRead && !card ? <p className="py-2 text-xs text-muted-foreground">Loading chat access…</p>
      : pairAccessEnabled ? <PairAccessControls options={options} audience={current} chosenPeople={currentPeople} pairAccess={currentPairAccess} teammates={teammates} connection={target?.connection} canChange={canChange} busy={busy} cardRead={cardRead} mirroredViewers={mirroredViewers} onSave={savePairAccess} />
      : <>
      <div role="radiogroup" aria-label="Pairing" className="grid gap-2" style={{ gridTemplateColumns: 'repeat(auto-fit,minmax(min(100%, 165px),1fr))' }}>
        {options.map(choice => <button key={choice.value} type="button" role="radio" aria-checked={current === choice.value}
          disabled={!canChange || busy || (choice.value !== 'only_me' && !cardRead) || (choice.value !== 'only_me' && teammates.length === 0)} onClick={() => void pair(choice.value)}
          className={option(current === choice.value)}>
          <span className="min-w-0"><span className="block text-sm font-semibold">{choice.label}</span><span className={sub}>{choice.line}</span></span>
        </button>)}
      </div>
      {current === 'chosen' && !picking && <div className="mt-2.5 flex flex-wrap items-center gap-1.5">
        {(card?.ask?.people || chosen).map(person => {
          const face = { ...(teammates.find(t => t.user_id === person.user_id) || {}), ...person }
          return <span key={person.user_id} className="inline-flex items-center gap-1.5 rounded-full border border-border py-0.5 pl-0.5 pr-2 text-xs">
            <Avatar {...face} connection={target?.connection} className="h-5 w-5 text-[9px]" />{person.name}
            <button type="button" aria-label={`Remove ${person.name}`} disabled={busy} onClick={() => unpick(person.user_id)} className="rounded-full p-0.5 text-muted-foreground hover:text-foreground disabled:opacity-50"><X aria-hidden="true" className="h-3 w-3" /></button>
          </span>
        })}
        <button type="button" disabled={busy || !canChange} onClick={() => setPicking(true)} className="inline-flex items-center gap-1 rounded-full border border-dashed border-primary/60 px-2.5 py-1 text-xs text-primary hover:bg-primary/5 disabled:opacity-50"><Plus aria-hidden="true" className="h-3 w-3" />Add a person</button>
      </div>}
      {picking && <div className="mt-2.5 max-w-md"><AudiencePeoplePicker members={teammates} chosen={(card?.ask?.people || chosen).map(person => person.user_id)} connection={target?.connection} busy={busy}
        onSave={people => void pair('chosen', people)} onCancel={() => setPicking(false)} /></div>}
    </>}
    {here.size > 0 && <p className="mt-2 text-xs text-muted-foreground">Here now · {faces.filter(person => here.has(person.user_id)).map(person => person.name).join(', ')}</p>}
    <div className="my-3 h-px bg-border" />
    {teammates.length === 0 ? invite : agent?.id && <button type="button" className={item} onClick={() => openSheet('fork')}>
      <GitFork aria-hidden="true" className="mt-0.5 h-4 w-4 shrink-0 text-muted-foreground" />
      <span>Hand off to a teammate<span className={sub}>They get a copy with its history to continue</span></span>
    </button>}
    {forkedLine}
  </section>

  // Team: whether the Team can ask it, and everything about being asked (non-unified_share layout).
  const questionsOnly = Boolean(agent?.questions_only)
  const generateQuestions = () => prepareCard('Generate 2–3 example questions for this agent from its purpose and work. Use sessions action=identity to save only examples. Omit private details. Keep all rules, sharing and pairing unchanged. Show the questions once saved or report the error.')
  const teamPanel = <section aria-label="Share with Team" className="text-xs [overflow-wrap:anywhere]">
    <h3 className="font-semibold">Team</h3>
    <p className="mt-3 font-medium text-primary">Suggestion</p>
    <p className="my-1">Let teammates ask {agent?.name || 'this agent'} questions without showing them your chat.</p>
    {editPurpose === undefined ? shownLines.purpose && <p className="text-muted-foreground">{shownLines.purpose}</p> :
      <label className="block">What can teammates ask?
        <input className="mt-1 w-full rounded-md border border-border bg-background p-2" value={editPurpose} disabled={busy} onChange={e => setEditPurpose(e.target.value)} />
      </label>}
    <div className="my-3 rounded-lg bg-muted p-3">
      <p className="mb-1 font-medium text-muted-foreground">Example</p>
      <p>{shownLines.questions[0] || 'What should I know before I start working on this project?'}</p>
    </div>
    <div className="flex items-center gap-3">
      {editPurpose === undefined ? <>
        <button type="button" role="switch" aria-checked={sharedNow} aria-label="Share with Team" disabled={Boolean(fixedLine) || !canChange || busy || !cardRead} onClick={() => void share(!sharedNow)}
          className="rounded-md bg-primary px-3 py-2 font-medium text-primary-foreground disabled:opacity-50">
          {sharing ? 'Sharing…' : sharedNow ? 'Turn off' : 'Turn on'}
        </button>
        {canChange && <button type="button" disabled={busy || !cardRead} className="font-medium text-primary" onClick={() => sessionId ? setEditPurpose(shownLines.purpose) : prepareCard()}>Change</button>}
      </> : <>
        <button type="button" className="font-medium text-primary" disabled={busy || !editPurpose.trim()} onClick={async () => {
          setBusy(true)
          try {
            const result = await cardCall({ purpose: editPurpose.trim() })
            if (result?.ok) { setSavedCard(result); setEditPurpose(undefined); teamChanged() }
            else if (result) setError('Could not update the agent description.')
          } finally { setBusy(false) }
        }}>Save changes</button>
        <button type="button" disabled={busy} onClick={() => setEditPurpose(undefined)}>Cancel</button>
      </>}
    </div>
    {fixedLine && <p className="mt-2 text-muted-foreground">{fixedLine}</p>}
    {sharedNow && <details key={agentKey} open className="mt-3 border-t border-border pt-3">
      <summary className="mb-2 cursor-pointer font-medium">Advanced</summary>
      <AgentCardPreview teammate profileActions={<>
        <SettingHelp label="agent card">This shows teammates what the agent does, what they can ask and any limits. Update in chat asks the agent to refresh its purpose and examples.</SettingHelp>
        {sharedNow && <button type="button" disabled={busy} onClick={() => prepareCard()}
          className="ml-auto shrink-0 font-medium text-primary hover:underline disabled:opacity-60">
          {shownLines.purpose.trim() ? 'Update in chat' : 'Prepare in chat'}
        </button>}
      </>} card={{
        name: agent?.name || 'Agent', purpose: shownLines.purpose, examples: shownLines.questions,
        limits: shownLines.when_others_ask, features: agent?.features,
        responsibilities: agent?.responsibilities, workContext: agent?.work_context, watching: agent?.watching,
      }} />
      {sharedNow && <>
        <QuestionRules lines={shownLines} busy={busy} questionsOnly={questionsOnly}
          generate={generateQuestions}
          rules={body => void save(body)} />
        {canChange && <PersonInstructions people={teammates} lines={savedRules || agent?.when_asks || []} busy={busy} save={save}
          prepare={person => prepareCard(`Prepare one short instruction for this teammate from this agent’s purpose and existing limits. Do not infer roles or grant permissions. Use sessions action=identity to save only when_asks with the single user ID key ${JSON.stringify(person)}. Preserve all other instructions, sharing and pairing. Omit private details. Tell me what you saved or report the error.`)} />}
        {functions.length > 0 && <div>
          <p className="mb-1 mt-2 text-muted-foreground">Functions</p>
          <AgentFunctionList functions={functions} />
        </div>}
      </>}
    </details>}
  </section>

  // Organization › Bots (#8828): everyone in the organization can ask this verified Online 24/7 agent.
  const orgPanel = <section aria-label="Share with Organization" className="text-xs [overflow-wrap:anywhere]">
    <div className="flex flex-wrap items-center justify-between gap-2">
      <h3 className="font-semibold">Organization › Bots</h3>
      {canOrgShare && <span className="inline-flex items-center gap-1 rounded-full bg-emerald-500/10 px-2 py-0.5 text-[10.5px] font-semibold text-emerald-700 dark:text-emerald-400">Online 24/7</span>}
    </div>
    {!cardRead && !card ? <p className="mt-2 text-muted-foreground">Loading organization sharing…</p>
      : !canOrgShare ? <div className="mt-3 rounded-lg border border-amber-500/40 bg-amber-500/10 p-3 text-xs">
        <p className="font-semibold text-foreground">Available for Online 24/7 agents only</p>
        <p className="mt-1 text-muted-foreground">Move this agent online first so everyone in the organization can ask it reliably even when your computer is asleep.</p>
      </div>
      : <>
        <p className="mt-3 font-medium text-primary">Everyone in this organization can ask</p>
        <p className="my-1">Let anyone in the organization and their agents ask {agent?.name || 'this agent'} questions without seeing your chat or project files. Appears in <strong>Organization › Bots</strong> and agent search.</p>
        {editPurpose === undefined ? shownLines.purpose && <p className="text-muted-foreground">{shownLines.purpose}</p> :
          <label className="block">What can people ask?
            <input className="mt-1 w-full rounded-md border border-border bg-background p-2" value={editPurpose} disabled={busy} onChange={e => setEditPurpose(e.target.value)} />
          </label>}
        <div className="my-3 rounded-lg bg-muted p-3">
          <p className="mb-1 font-medium text-muted-foreground">Example</p>
          <p>{shownLines.questions[0] || 'What should I know before I start working on this topic?'}</p>
        </div>
        <div className="flex flex-wrap items-center gap-3">
          {editPurpose === undefined ? <>
            <button type="button" role="switch" aria-checked={orgSharedNow} aria-label="Share with Organization" disabled={busy || !cardRead} onClick={() => void toggleOrgShare(!orgSharedNow)}
              className="rounded-md bg-primary px-3 py-2 font-medium text-primary-foreground disabled:opacity-50">
              {sharing ? 'Saving…' : orgSharedNow ? 'Turn off' : 'Turn on'}
            </button>
            <button type="button" disabled={busy || !cardRead} className="font-medium text-primary" onClick={() => sessionId ? setEditPurpose(shownLines.purpose) : prepareCard()}>Change</button>
            {orgSharedNow && <button type="button" className="ml-auto font-medium text-primary hover:underline" onClick={() => { setOpenPanel(null); useCompanyPageStore.getState().show('bots') }}>View in Organization › Bots</button>}
          </> : <>
            <button type="button" className="font-medium text-primary" disabled={busy || !editPurpose.trim()} onClick={async () => {
              setBusy(true)
              try {
                const result = await cardCall({ purpose: editPurpose.trim() })
                if (result?.ok) { setSavedCard(result); setEditPurpose(undefined); teamChanged() }
                else if (result) setError('Could not update the agent description.')
              } finally { setBusy(false) }
            }}>Save changes</button>
            <button type="button" disabled={busy} onClick={() => setEditPurpose(undefined)}>Cancel</button>
          </>}
        </div>
        {orgSharedNow && <details key={`${agentKey}-org`} className="mt-3 border-t border-border pt-3">
          <summary className="mb-2 cursor-pointer font-medium">Advanced</summary>
          <AgentCardPreview teammate profileActions={<>
            <SettingHelp label="bot card">This shows people in your organization what the bot does, what they can ask and any limits.</SettingHelp>
            <button type="button" disabled={busy} onClick={() => prepareCard()}
              className="ml-auto shrink-0 font-medium text-primary hover:underline disabled:opacity-60">
              {shownLines.purpose.trim() ? 'Update in chat' : 'Prepare in chat'}
            </button>
          </>} card={{
            name: agent?.name || 'Agent', purpose: shownLines.purpose, examples: shownLines.questions,
            limits: shownLines.when_others_ask, features: agent?.features,
            responsibilities: agent?.responsibilities, workContext: agent?.work_context, watching: agent?.watching,
          }} />
          <QuestionRules lines={shownLines} busy={busy} questionsOnly={questionsOnly}
            generate={generateQuestions}
            rules={body => void save(body)} />
          {functions.length > 0 && <div>
            <p className="mb-1 mt-2 text-muted-foreground">Functions</p>
            <AgentFunctionList functions={functions} />
          </div>}
        </details>}
      </>}
  </section>

  // A teammate's chat: the one "Shared with you" chip, with who is in the Team and where the chat came from.
  const sharedWithYou = <section aria-label="Shared with you">
    {teammates.length === 0 ? <>
      <p className="pb-1.5 text-xs text-muted-foreground">{teamName} · only you so far</p>
      {invite}
    </> : <>
      <div className="flex items-center gap-2 pb-1.5 text-xs text-muted-foreground">
        <span className="flex -space-x-1.5">{faces.slice(0, 4).map(person => <span key={person.user_id} className="inline-flex rounded-full ring-2 ring-popover"><Avatar {...person} connection={target?.connection} className="h-4 w-4 text-[8px]" /></span>)}</span>
        <span className="min-w-0 truncate">{teamName} · {teammates.length + 1} people</span>
      </div>
      {here.size > 0 && <p className="pb-1 text-xs text-muted-foreground">Here now · {faces.filter(person => here.has(person.user_id)).map(person => person.name).join(', ')}</p>}
      <p className="text-xs text-muted-foreground">{agent?.can_pair_write
        ? (audience === 'whole_team' ? 'Paired with the whole Team: you can read and reply.' : 'Paired with you: you can read and reply.')
        : agent?.chat_invited
          ? 'View only: you can read this chat and ask through your own agent.'
          : 'Shared with you.'}</p>
    </>}
  </section>

  const shareTeammates = card?.members?.length
    ? card.members.filter(person => !person.you && person.note !== 'you' && person.note !== 'invited')
    : teammates
  // A person can have a line of their own once this agent reaches them (crewAgentReachesPerson).
  const rulePeople = [...new Map([...shareTeammates, ...(card?.ask?.people || []), ...(card?.ask?.ask_people || []), ...(card?.ask?.org_ask_people || [])]
    .filter(person => person.user_id !== meId)
    .map(person => [person.user_id, { user_id: person.user_id, name: person.name }] as const)).values()]
  const people = unified && open === 'team' && cardRead && card?.ask && (introducing ? (
    <AgentIntroduce
      shareWith={introducing.name}
      saved={{ name: agent?.name || '', icon: savedCard?.icon || agent?.icon || '', purpose: shownLines.purpose, when_others_ask: shownLines.when_others_ask }}
      loadDraft={introducing.changes ? () => agentCard(sessionId!, { draft: true, preview: true }).catch(() => undefined) : undefined}
      busy={busy}
      onSave={next => void saveIntroduction(next)}
      onCancel={() => { setIntroducing(undefined); setError('') }}
    />
  ) : (
    <UnifiedShare
      key={scope}
      close={close}
      preference={preferenceKey && 'unified-share:' + preferenceKey}
      people={openTab => (
        <SharePeoplePanel
          agentName={agent?.name || 'Agent'}
          agent={agent}
          target={target}
          source={card.ask}
          teamOn={Boolean(view?.team.on || view?.panel_kind === 'online_team')}
          teamName={card.team_name || teamName}
          teammates={shareTeammates}
          allPeople={card.members?.length ? card.members : view?.people}
          ownerId={view?.team.owner_id}
          coOwnerReadIds={inherited}
          meId={meId}
          canChange={canChange}
          fixedLine={fixedLine}
          canOrgShare={canOrgShare}
          outsidersCanPair={view?.online_agents_v1 === true}
          mirroredViewers={mirroredViewers}
          legacyTime={time}
          busy={busy}
          cardRead={cardRead}
          onApplyChanges={applyShareAccess}
          onEndLegacySession={endLegacySession}
          onInvite={() => { setOpenPanel(null); openCrewAccess(projectId, '', 'team', 'people') }}
          placeNames={placeSummary(sharePlaces)}
          onOpenApps={() => openTab('Slack & apps')}
          onIntroduce={introduce}
          shownCard={{ icon: savedCard?.icon || agent?.icon, purpose: shownLines.purpose }}
          onEditCard={onlineCard ? () => setIntroducing({}) : undefined}
        />
      )}
      apps={sessionId && runs?.on ? <section aria-label="Slack and apps">
        <p className="mb-1 text-muted-foreground">Where other people can reach it. The same rows as in What it runs.</p>
        <AgentRunsList session={sessionId} projectId={projectId} placesOnly onAsk={prepareCard} onLeave={() => setOpenPanel(null)} />
        {mcpPlace?.action.trim() && <button type="button" disabled={busy || !cardRead} onClick={() => runPlacePrompt('mcp', 'setup', buildPlaceSetupPrompt(mcpPlace))}
          className="mt-2 rounded font-medium text-primary hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-60 max-md:min-h-10">Use it from Claude, ChatGPT or another AI app</button>}
      </section> : hasPlaces && (
        <SharePlacesPanel
          externalOnly
          preferenceKey={preferenceKey && 'team-share-place:' + preferenceKey}
          agentName={agent?.name || 'Agent'}
          sharedWithTeam={sharedNow}
          places={sharePlaces!}
          pending={visiblePendingPlaces}
          busy={busy || !cardRead}
          teamPanel={null}
          onRunPrompt={runPlacePrompt}
        />
      )}
      permissions={
        <SharePermissionsPanel
          agentName={agent?.name || 'Agent'}
          people={rulePeople}
          general={shownLines.when_others_ask}
          personLines={savedRules || agent?.when_asks || []}
          questions={shownLines.questions}
          questionRules={<QuestionRules lines={shownLines} busy={busy} questionsOnly={questionsOnly} generate={generateQuestions} rules={body => void save(body)} />}
          functions={functions}
          functionsFailed={functionsFailed}
          online={canOrgShare}
          canChange={canChange}
          fixedLine={fixedLine}
          busy={busy}
          onSave={async body => Boolean(await save(body))}
          onChangeQuestions={() => prepareCard('Show me the questions people can ask you and help me change them. Use sessions action=identity to save only examples. Keep all rules, sharing and pairing unchanged.')}
          onWrite={() => prepareCard(WRITE_PERMISSIONS_PROMPT)}
        />
      }
      ask={tab => canChange && <ShareAskAgent agentName={agent?.name || 'this agent'} tab={tab} busy={busy} onSend={prepareCard} />}
    />
  ))

  return <>
    {!mine
      ? <button ref={pairChip} type="button" data-testid="team-box" aria-haspopup="dialog" aria-expanded={open === 'pair'} aria-label="Shared with you" title="Shared with you"
        onClick={() => setOpen(open === 'pair' ? null : 'pair')} className={chip(false, 'pair', 'pair')}>
        <Users aria-hidden="true" className="h-3 w-3" /><span className="max-sm:hidden">Shared with you</span><ChevronDown aria-hidden="true" className="h-3 w-3 max-sm:hidden" />
      </button>
      : unified ? <HeaderIconHint label={'Share · ' + summaryLabel} description="Choose who can ask, who can read and reply here, and where this agent can respond.">
        <button ref={teamChip} type="button" data-testid="team-chip" data-chip="share" data-full-chat={current} aria-haspopup="dialog" aria-expanded={open === 'team'}
          onClick={() => setOpen(open === 'team' ? null : 'team')} className={chip(status.length > 0, 'team', 'team')}>
          {pill.ask && <span data-testid="share-pill-ask" className="inline-flex items-center gap-1"><MessageSquare aria-hidden="true" className="size-3 shrink-0" />{pill.ask}</span>}
          {pill.collaborate && <span data-testid="share-pill-collaborate" className="inline-flex items-center gap-1"><Pencil aria-hidden="true" className="size-3 shrink-0" />{pill.collaborate}</span>}
          {!pill.ask && !pill.collaborate && <>
            <Share2 aria-hidden="true" className="size-3.5 shrink-0" />
            {onlyYouOnline && <span data-testid="share-only-you" className="whitespace-nowrap max-sm:hidden">Only you · Share</span>}
          </>}
        </button>
      </HeaderIconHint> : <>
        <HeaderIconHint label={`Pairing · ${pairLabel}`}
          description="Invite people to read and reply in this chat.">
          <button ref={pairChip} type="button" data-testid="team-box" data-chip="pairing" aria-haspopup="dialog" aria-expanded={open === 'pair'}
            onClick={() => setOpen(open === 'pair' ? null : 'pair')} className={chip(chipPaired, 'pair', 'pair')}>
            <ArrowLeftRight aria-hidden="true" className="size-3.5" />
          </button>
        </HeaderIconHint>
        <HeaderIconHint label={showShareChip ? shareChipAria : `Team · ${teamLabel}`}
          heading={hasPlaces && shareEnabledCount ? `Share · ${shareEnabledCount} active ${shareEnabledCount === 1 ? 'place' : 'places'}` : undefined}
          description={showShareChip
            ? 'Let your Team or connected apps ask this agent questions without giving them access to this chat.'
            : 'Let your Team ask this agent questions without giving them access to this chat.'}>
          <button ref={teamChip} type="button" data-testid="team-chip" data-chip="team" aria-haspopup="dialog" aria-expanded={open === 'team'}
            onClick={() => setOpen(open === 'team' ? null : 'team')} className={`ms-1.5 ${chip(hasPlaces ? shareEnabledCount > 0 : (sharedNow || orgSharedNow), 'team', 'team')}`}>
            <Share2 aria-hidden="true" className="size-3.5" />
          </button>
        </HeaderIconHint>
      </>}
    {open && createPortal(
      <div ref={panel} role="dialog" tabIndex={-1} aria-label={!mine ? 'Shared with you' : open === 'pair' ? 'Pairing' : showShareChip ? 'Share' : 'Team'} data-workspace-collapse-ignore="true"
        className={`fixed z-[110] ${unified ? 'flex flex-col' : ''} overflow-y-auto overscroll-contain border border-border bg-popover text-popover-foreground shadow-xl outline-none ${compact ? 'rounded-xl p-3' : 'rounded-b-2xl p-4'}`}>
        {page === 'nudge' && me ? <Suspense fallback={null}><ProfileNudge key={scope} connection={target?.connection} user={me.user_id} close={close} /></Suspense>
          : !mine ? sharedWithYou : unified ? people || <p className="p-2 text-xs text-muted-foreground">{cardRead ? 'Sharing settings are unavailable. Reopen Share to try again.' : 'Loading sharing settings…'}</p>
          : open === 'pair' ? pairPanel : sharePlacesEnabled && !hasPlaces && !cardRead ? <p className="py-2 text-xs text-muted-foreground">Loading share options…</p> : hasPlaces ? <SharePlacesPanel key={scope} preferenceKey={meId ? 'team-share-place:' + JSON.stringify([target?.connection, target?.sshConnection, target?.project, meId]) : undefined} agentName={agent?.name || 'Agent'} sharedWithTeam={sharedNow} orgShared={orgSharedNow} orgPanel={orgPanel} places={sharePlaces!} pending={visiblePendingPlaces} busy={busy || !cardRead} teamPanel={teamPanel} onRunPrompt={runPlacePrompt} /> : <>{teamPanel}{canOrgShare && <div className="mt-4 border-t border-border pt-3">{orgPanel}</div>}</>}
        {error && <p role="alert" className="pt-2 text-xs text-destructive">{error}</p>}
      </div>, document.body)}
    {sheet === 'fork' && agent?.id && <ForkToTeammate state={state} agentId={agent.id} tab={agent.tab} name={agent.name} close={() => setSheet(null)} />}
  </>
}
