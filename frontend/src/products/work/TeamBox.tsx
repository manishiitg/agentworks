import { lazy, Suspense, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { ChevronDown, GitFork, Lock, Plus, Users, X } from 'lucide-react'
import { Avatar } from '../../components/ui/Avatar'
import { ForkToTeammate } from '../../components/chat/ForkToTeammate'
import { CHAT_INSERT_QUOTE_EVENT, withInsert, type InsertQuoteDetail } from '../../components/chat/ReplyQuote'
import { useChatStore } from '../../stores/useChatStore'
import { CHAT_FOCUS_COMPOSER_EVENT } from '../../utils/workspacePaneChat'
import { AudiencePeoplePicker } from './AudiencePeoplePicker'
import { openCrewAccess } from './MacSharedAgents'
import { useChatPresence } from './useChatPresence'
import { crewFunctionsApi, type CrewFunction } from '../../api/crewFunctions'
import { agentCard, crewSharePage, teamChanged, teamFailure, teamRequest, type AgentCard, type CrewShareAgent, type TeamTabAgent, type TeamTabState } from './teamApi'

const ProfileNudge = lazy(() => import('./ProfileNudge'))

const item = 'flex w-full items-start gap-2.5 rounded-lg px-2.5 py-2 text-left text-sm hover:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'
const sub = 'block text-xs text-muted-foreground'

/** Puts "#" in this chat's message box so the # picker opens (the open composer, else its saved draft). */
function askTeammate(tabId: string, text = '#') {
  const detail: InsertQuoteDetail = { tabId, text, plain: true }
  window.dispatchEvent(new CustomEvent<InsertQuoteDetail>(CHAT_INSERT_QUOTE_EVENT, { detail }))
  if (detail.handled) return
  const store = useChatStore.getState()
  store.setTabConfig(tabId, { inputText: withInsert(store.getTabConfig(tabId)?.inputText || '', detail) })
  window.setTimeout(() => window.dispatchEvent(new CustomEvent(CHAT_FOCUS_COMPOSER_EVENT)), 30)
}

/** One line of the card, edited in place: saved when it loses focus with a change (owner, 15 Dec 10:18: live at once,
 *  no Save step). */
function CardLine({ label, value, placeholder, onSave, busy }: { label: string; value: string; placeholder: string; onSave: (value: string) => void; busy: boolean }) {
  const [text, setText] = useState(value)
  useEffect(() => setText(value), [value])
  return <label className="mt-2 block">
    <span className="text-muted-foreground">{label}</span>
    <input value={text} disabled={busy} placeholder={placeholder} onChange={event => setText(event.target.value)}
      onBlur={() => { if (text.trim() !== value.trim()) onSave(text.trim()) }}
      onKeyDown={event => { if (event.key === 'Enter') (event.target as HTMLInputElement).blur() }}
      className="mt-0.5 w-full rounded-lg border border-border bg-background px-2 py-1.5 text-xs text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring" />
  </label>
}

/** The card of an agent the Team can ask (approved mockup "Sharing an agent", #8197): the server writes it from the
 *  chat's work in one side call, it is live at once, and every line is edited in place. Redo drafts it again. */
function SharedCard({ lines, drafting, note, busy, redo, edit, questionsOnly, whenAsks, people, rules }: {
  lines: AgentCard; drafting: boolean; note: string; busy: boolean; redo: () => void
  edit: (change: { purpose?: string; questions?: string[]; when_others_ask?: string }) => void
  questionsOnly: boolean; whenAsks: { user_id: string; name: string; line: string }[]; people: { user_id: string; name: string }[]
  rules: (body: { questions_only?: boolean; when_asks?: Record<string, string> }) => void
}) {
  // Per-person lines and Only these questions (owner, 15 Dec 09:53–09:54): saved on the agent's Team record; the server
  // adds a person's line to their asks and refuses others' free text when Only these questions is on.
  const [adding, setAdding] = useState('')
  const unlisted = people.filter(person => !whenAsks.some(line => line.user_id === person.user_id))
  const questions = [...lines.questions, '', '', ''].slice(0, 3)
  const saveQuestion = (index: number, value: string) => {
    const next = [...questions]; next[index] = value
    const kept = next.map(q => q.trim()).filter(Boolean)
    if (kept.length) edit({ questions: kept })
  }
  if (drafting) return <p role="status" className="rounded-lg border border-dashed border-primary bg-primary/5 p-2.5 text-xs text-primary">✨ Writing its card from your work in this chat…</p>
  return <div className="text-xs">
    {note && <p className="text-muted-foreground">{note}</p>}
    <CardLine label="People can ask it about" value={lines.purpose} placeholder="What it helps with" busy={busy} onSave={value => edit({ purpose: value })} />
    <p className="mt-2 text-muted-foreground">Questions people can ask</p>
    {questions.map((question, index) => <input key={`${index}:${question}`} aria-label={`Question ${index + 1}`} defaultValue={question} disabled={busy} placeholder={index === 0 ? 'A question a teammate could ask' : 'Another question (optional)'}
      onBlur={event => { if (event.target.value.trim() !== question.trim()) saveQuestion(index, event.target.value) }}
      onKeyDown={event => { if (event.key === 'Enter') (event.target as HTMLInputElement).blur() }}
      className="mt-0.5 w-full rounded-lg border border-border bg-background px-2 py-1.5 text-xs text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring" />)}
    <button type="button" role="switch" aria-checked={questionsOnly} aria-label="Only these questions" disabled={busy} onClick={() => rules({ questions_only: !questionsOnly })}
      className="mt-1.5 flex w-full items-center gap-2 text-left disabled:opacity-50">
      <span aria-hidden="true" className={`inline-flex h-4 w-7 shrink-0 items-center rounded-full p-0.5 transition-colors ${questionsOnly ? 'bg-primary' : 'bg-muted-foreground/30'}`}>
        <span className={`h-3 w-3 rounded-full bg-background shadow transition-transform ${questionsOnly ? 'translate-x-3' : ''}`} />
      </span>
      <span><span className="font-medium text-foreground">Only these questions</span> <span className="text-muted-foreground">· others can send only these. Use ___ for a value they fill in.</span></span>
    </button>
    <CardLine label="When others ask" value={lines.when_others_ask} placeholder="e.g. Read and draft only; no code changes" busy={busy} onSave={value => edit({ when_others_ask: value })} />
    {whenAsks.map(line => <CardLine key={line.user_id} label={`When ${line.name} asks`} value={line.line} placeholder="Empty removes this line" busy={busy} onSave={value => rules({ when_asks: { [line.user_id]: value } })} />)}
    {adding ? <CardLine label={`When ${people.find(person => person.user_id === adding)?.name || 'they'} ask${people.find(person => person.user_id === adding) ? 's' : ''}`} value="" placeholder="What it may do when they ask" busy={busy}
      onSave={value => { if (value) rules({ when_asks: { [adding]: value } }); setAdding('') }} />
      : unlisted.length > 0 && <label className="mt-1.5 flex items-center gap-1.5 text-muted-foreground">
        <span>+ A line for one person</span>
        <select aria-label="Add a line for one person" value="" disabled={busy} onChange={event => setAdding(event.target.value)} className="rounded-md border border-border bg-background px-1.5 py-0.5 text-xs text-foreground">
          <option value="">Choose…</option>
          {unlisted.map(person => <option key={person.user_id} value={person.user_id}>{person.name}</option>)}
        </select>
      </label>}
    <div className="mt-2 flex items-center justify-between">
      {!note && <span className="text-success">✓ Live now</span>}
      <button type="button" disabled={busy} onClick={redo} className="ml-auto rounded-md border border-border bg-background px-2 py-1 hover:bg-muted disabled:opacity-50">Redo</button>
    </div>
  </div>
}

/** The functions people can call on this agent (only shown when it has some): the project's functions run by it. */
function useAgentFunctions(projectId: string, agentName: string | undefined, isDefault: boolean, active: boolean) {
  const [functions, setFunctions] = useState<CrewFunction[]>([])
  useEffect(() => {
    if (!active || !projectId) return
    let live = true
    const slug = (name: string) => name.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '')
    void crewFunctionsApi.list({ profileId: 'work', projectId }).then(list => {
      if (!live) return
      setFunctions(list.functions.filter(fn => !fn.implicit && (fn.agent ? slug(fn.agent) === slug(agentName || '') : isDefault)))
    }).catch(() => { if (live) setFunctions([]) })
    return () => { live = false }
  }, [active, projectId, agentName, isDefault])
  return functions
}

/**
 * The chat header's Team chips (owner, 15 Dec 12:39, #8285; before: one Team box, #7449 / #7533). An own chat has two
 * labelled chips, one choice each: Pairing (who works in this chat) and Team (whether the Team can ask it). Each opens
 * a panel as wide as the chat. A teammate's chat keeps one "Shared with you" chip in the same style.
 */
export function TeamBox({ state, agent, projectId, tabId, sessionId, continueOnline }: {
  state: TeamTabState
  /** This chat's own Team row; without one there is no Pairing or Team choice. */
  agent?: TeamTabAgent
  projectId: string
  tabId: string
  sessionId?: string
  /** Continue online for this Mac chat: Answers from › Online 24/7 starts it (its only place, #8285). Absent for agents
   *  already online. */
  continueOnline?: () => void
}) {
  const { view, target } = state
  const [open, setOpenPanel] = useState<'pair' | 'team' | null>(null)
  const [page, setPage] = useState<'menu' | 'nudge'>('menu')
  const [sheet, setSheet] = useState<'fork' | null>(null)
  const [card, setCard] = useState<CrewShareAgent>()
  const [cardRead, setCardRead] = useState(false)
  // The card as last drafted or edited here; until then the server's saved one (#8197).
  const [lines, setLines] = useState<AgentCard>()
  const [drafting, setDrafting] = useState(false)
  const [cardNote, setCardNote] = useState('')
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
  // Team) and Share (Let the Team ask it: one switch, the whole Team and their agents).
  const audience = agent?.audience || 'only_me'
  const paired = audience !== 'only_me'
  const chosen = (mine ? agent?.people : agent?.pair?.people) || []
  const chosenIDs = new Set(chosen.map(person => person.user_id))
  // Who is reading this chat now (#4863): live faces come first, then chosen people, then the rest.
  const live = useChatPresence(paired && mine ? target : undefined, agent?.id, sessionId)
  const here = new Set(live.filter(person => person.user_id !== me?.user_id).map(person => person.user_id))
  const faces = [...teammates].sort((a, b) => Number(here.has(b.user_id)) - Number(here.has(a.user_id)) || Number(chosenIDs.has(b.user_id)) - Number(chosenIDs.has(a.user_id)))
  const [picking, setPicking] = useState(false)
  const setOpen = (value: 'pair' | 'team' | null) => setOpenPanel(value)
  const anchor = open === 'team' ? teamChip : pairChip

  // Sharing your agent with the Team for the first time without a profile picture offers one (as the old Team pill did).
  const meId = me?.user_id
  const hasPicture = Boolean(me?.avatar_url || me?.avatar_icon)
  const scope = JSON.stringify([target?.connection, meId, agent?.id])
  const previous = useRef({ scope, shared: agent?.in_team })
  useEffect(() => {
    const before = previous.current
    previous.current = { scope, shared: agent?.in_team }
    if (!mine || !meId || hasPicture || !agent?.in_team || before.scope !== scope || before.shared !== false) return
    let active = true
    void import('./ProfileNudge').then(async ({ needsPicture }) => {
      if (active && await needsPicture(target?.connection, meId)) { setPage('nudge'); setOpenPanel('team') }
    }).catch(() => {})
    return () => { active = false }
  }, [mine, agent?.in_team, scope, hasPicture, meId, target?.connection])

  // The Share card for this agent says where its sharing is saved and whether Team needs its card set up first.
  const agentKey = agent?.key
  useEffect(() => { setLines(undefined); setCardNote('') }, [agentKey])
  useEffect(() => {
    setCardRead(false)
    if (!open || !target || !mine || !agentKey) return
    let active = true
    void crewSharePage(target).then(value => {
      if (!active) return
      const cards = value.agents.filter(entry => entry.key === agentKey)
      setCard(cards.find(entry => !entry.team || entry.team === target.project) || cards[0])
    }).catch(() => {}).finally(() => { if (active) setCardRead(true) })
    return () => { active = false }
  }, [open, target, mine, agentKey, audience, agent?.shared, agent?.people?.length, agent?.purpose, agent?.when_others_ask])

  useEffect(() => { if (!open) { setPage('menu'); setError(''); setPicking(false) } }, [open])

  // The panel opens across the full width of the chat area (#8285), under the header row the chips sit in.
  useLayoutEffect(() => {
    const chip = anchor.current
    const box = panel.current
    if (!open || !chip || !box) return
    const place = () => {
      const row = (chip.closest('[data-chat-header]') || chip.parentElement || chip) as HTMLElement
      const area = row.getBoundingClientRect()
      const top = Math.max(area.bottom, chip.getBoundingClientRect().bottom) + 4
      const left = Math.max(8, area.left)
      box.style.left = left + 'px'
      box.style.width = Math.max(280, Math.min(area.right, window.innerWidth - 8) - left) + 'px'
      box.style.top = top + 'px'
      box.style.maxHeight = `calc(100dvh - ${top + 16}px)`
    }
    const outside = (event: Event) => {
      const node = event.target as Node
      if (!box.contains(node) && !pairChip.current?.contains(node) && !teamChip.current?.contains(node)) setOpenPanel(null)
    }
    const escape = (event: KeyboardEvent) => {
      if (event.key !== 'Escape') return
      event.preventDefault()
      event.stopPropagation()
      setOpenPanel(null)
      chip.focus()
    }
    place()
    box.focus({ preventScroll: true })
    const observer = new ResizeObserver(place)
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
  }, [open, anchor])

  const close = () => { const chip = anchor.current; setOpenPanel(null); chip?.focus() }
  const openSheet = (which: 'fork') => { setOpenPanel(null); setSheet(which) }

  // Pair (POST /agent-rule pair, people) and Share (POST /agent-rule share), the same calls as its Share card.
  const current = card?.ask?.pair || audience
  const sharedNow = card?.ask ? card.ask.shared : Boolean(agent?.shared)
  // The chat's own backend writes the card and the chat's grey line (#8197, owner 15 Dec 10:18): nothing is posted in
  // the chat and no turn starts.
  const cardCall = async (body: Parameters<typeof agentCard>[1]) => {
    if (!sessionId) return undefined
    try { return await agentCard(sessionId, body) } catch (cause) { setError(teamFailure(cause).message); return undefined }
  }
  const draft = async (notice?: 'shared') => {
    setDrafting(true); setCardNote('')
    const drafted = await cardCall({ draft: true, ...(notice ? { notice } : {}) })
    setDrafting(false)
    if (drafted) { setLines(drafted); setCardNote(drafted.ok ? '' : drafted.note || '') }
    else if (!sessionId) setCardNote('Open this agent\'s own chat to write its card.')
    teamChanged()
  }
  const save = async (body: Record<string, unknown>) => {
    if (!target || !agent) return undefined
    setBusy(true); setError('')
    try {
      const where = { project: card?.team || target.project, connection: target.connection, ...(target.sshConnection ? { sshConnection: target.sshConnection } : {}) }
      const saved = await teamRequest<{ draft_card?: boolean }>(where, '/agent-rule', 'POST', { agent_key: card?.team_key || card?.key || agent.key, ...body })
      setPicking(false)
      teamChanged()
      return saved || {}
    } catch (cause) { setError(teamFailure(cause).message); return undefined } finally { setBusy(false) }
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
  const unpick = (userId: string) => {
    const rest = (card?.ask?.people || chosen).map(person => person.user_id).filter(id => id !== userId)
    void (rest.length ? pair('chosen', rest) : pair('only_me'))
  }
  const share = async (on: boolean) => {
    if (busy) return
    const saved = await save({ share: on })
    if (!saved || !on) return
    if (saved.draft_card) void draft('shared')
    else void cardCall({ notice: 'shared' })
  }
  const shownLines: AgentCard = lines || { purpose: card?.ask?.purpose || agent?.purpose || '', questions: agent?.examples || [], when_others_ask: card?.ask?.limits || agent?.when_others_ask || '', ok: true }
  const edit = async (change: { purpose?: string; questions?: string[]; when_others_ask?: string }) => {
    setBusy(true)
    const next = await cardCall(change)
    setBusy(false)
    if (next) { setLines(current => ({ ...(current || shownLines), ...next, when_others_ask: change.when_others_ask ?? next.when_others_ask ?? current?.when_others_ask ?? shownLines.when_others_ask })); setCardNote('') }
    teamChanged()
  }
  const canChange = card?.ask ? card.ask.can_change : Boolean(agent?.can_change)
  const fixedLine = !canChange ? (card?.ask?.fixed || agent?.fixed || '') : ''
  const options = card?.ask?.share_options || []
  // Answers from (#8285): an agent already online answers 24/7; a Mac agent answers while the Mac is on, and Online
  // 24/7 starts the existing Continue online move.
  const online = Boolean(agent?.online_project) || agent?.place === 'server'
  const functions = useAgentFunctions(projectId, agent?.name, agent?.tab === 'main', open === 'team' && mine)

  // The chips show only the truth: Pairing · Only me / the chosen people / Whole Team; Team · Can ask (and Online) or
  // Can't ask.
  const chipFaces = chosen.slice(0, 3).map(person => ({ ...(teammates.find(t => t.user_id === person.user_id) || {}), ...person }))
  const pairLabel = audience === 'whole_team' ? 'Whole Team' : audience === 'chosen' ? (chosen.map(person => person.name).join(', ') || 'Chosen people') : 'Only me'
  const teamLabel = sharedNow ? 'Can ask' + (online ? ' · Online' : '') : 'Can\'t ask'
  const chip = (on: boolean, tone: 'pair' | 'team', which: 'pair' | 'team') => `inline-flex h-7 min-w-0 shrink items-center gap-1.5 rounded-full border px-2.5 text-xs focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring max-md:h-9 ${open === which ? 'ring-2 ring-primary/60' : ''} ${on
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
    <span>Invite someone<span className={sub}>Pairing, Hand off and # names work once a teammate joins</span></span>
  </button>

  // Pairing: work together in this chat.
  const pairPanel = <section aria-label="Pairing: work together in this chat">
    <p className="text-sm font-semibold">Pairing: work together in this chat</p>
    <p className="mb-3 text-xs text-muted-foreground">Who reads this chat and types in it with you. Works on Private chats too.</p>
    {fixedLine ? <p className="text-xs text-muted-foreground">{fixedLine}</p> : <>
      <div role="radiogroup" aria-label="Pairing" className="grid gap-2 sm:grid-cols-3">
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

  // Team: whether the Team can ask it, and everything about being asked.
  const answersFrom = <div>
    <p className="mb-1 mt-2 text-xs text-muted-foreground">Answers from</p>
    <div role="radiogroup" aria-label="Answers from" className="inline-flex overflow-hidden rounded-lg border border-border text-xs">
      <button type="button" role="radio" aria-checked={!online} disabled={online || busy} className={`px-3 py-1.5 ${!online ? 'bg-success/10 font-semibold text-success' : 'text-muted-foreground'}`}>This Mac</button>
      <button type="button" role="radio" aria-checked={online} disabled={online || busy || !continueOnline} onClick={() => { if (!continueOnline) return; setOpenPanel(null); continueOnline() }}
        className={`border-l border-border px-3 py-1.5 disabled:cursor-default ${online ? 'bg-success/10 font-semibold text-success' : 'hover:bg-muted disabled:opacity-60'}`}>Online 24/7</button>
    </div>
    <p className="mt-1.5 text-xs text-muted-foreground">{online ? 'Answers 24/7 from the server, even when Macs are off. Cost is recorded to whoever asks.'
      : continueOnline ? 'Answers while your Mac is on, with your logins. Online 24/7 moves its chat, files and logins to the server; you review what goes first.'
      : 'Answers while your Mac is on, with your logins. Cost is recorded to whoever asks.'}</p>
  </div>
  const askable = sharedNow || drafting
  const teamPanel = <section aria-label="Let the Team ask it">
    <div className="flex items-start gap-3">
      <div className="min-w-0 flex-1"><p className="text-sm font-semibold">Let the Team ask it</p>
        <p className="text-xs text-muted-foreground">The whole Team and their agents can ask it. It shows in their Team panel with Ask.</p></div>
      <button type="button" role="switch" aria-checked={sharedNow} aria-label="Let the Team ask it" disabled={Boolean(fixedLine) || !canChange || busy || !cardRead} onClick={() => void share(!sharedNow)}
        className="mt-0.5 shrink-0 disabled:cursor-not-allowed disabled:opacity-60">
        <span aria-hidden="true" className={`inline-flex h-5 w-9 items-center rounded-full p-0.5 transition-colors ${sharedNow ? 'bg-success' : 'bg-muted-foreground/30'}`}>
          <span className={`h-4 w-4 rounded-full bg-background shadow transition-transform ${sharedNow ? 'translate-x-4' : ''}`} />
        </span>
      </button>
    </div>
    {fixedLine && <p className="mt-2 text-xs text-muted-foreground">{fixedLine}</p>}
    {/* Only the ask fields wait for Let the Team ask it; Answers from stays active, since moving a private chat online
        needs no Share (#8285, rule 0: no new gates). */}
    <div className="mt-3 grid gap-4 md:grid-cols-[1.2fr_1fr]">
      <div className={askable ? '' : 'pointer-events-none opacity-45'} aria-disabled={!askable}>
        <SharedCard lines={shownLines} drafting={drafting} note={cardNote} busy={busy || !sharedNow} redo={() => void draft()} edit={change => void edit(change)}
          questionsOnly={Boolean(agent?.questions_only)} whenAsks={agent?.when_asks || []} people={teammates.map(person => ({ user_id: person.user_id, name: person.name }))} rules={body => void save(body)} />
      </div>
      <div className="text-xs">
        {functions.length > 0 && <div className={askable ? '' : 'pointer-events-none opacity-45'} aria-disabled={!askable}>
          <p className="mb-1 mt-2 text-muted-foreground">Functions others can call</p>
          {functions.map(fn => <div key={fn.name} className="mb-1.5 flex justify-between gap-2 rounded-lg border border-border px-2.5 py-1.5">
            <span className="truncate font-medium">{fn.name}</span>
            {Object.keys(fn.input_schema?.properties || {}).length > 0 && <span className="truncate text-muted-foreground">input: {Object.keys(fn.input_schema?.properties || {}).join(', ')}</span>}
          </div>)}
        </div>}
        {answersFrom}
        <p className="mt-3 text-muted-foreground">🔒 Always locked: secret values, your private chats, access and approvals.</p>
      </div>
    </div>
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
      <p className="text-xs text-muted-foreground">{audience === 'whole_team' ? 'Paired with the whole Team: you read it and type in it.' : audience === 'chosen' ? 'Paired with you: you read it and type in it.' : 'Shared with you.'}</p>
    </>}
  </section>

  return <>
    {!mine
      ? <button ref={pairChip} type="button" data-testid="team-box" aria-haspopup="dialog" aria-expanded={open === 'pair'} aria-label="Shared with you" title="Shared with you"
        onClick={() => setOpen(open === 'pair' ? null : 'pair')} className={chip(false, 'pair', 'pair')}>
        <Users aria-hidden="true" className="h-3.5 w-3.5" /><span className="max-sm:hidden">Shared with you</span><ChevronDown aria-hidden="true" className="h-3 w-3 max-sm:hidden" />
      </button>
      : <>
        <button ref={pairChip} type="button" data-testid="team-box" data-chip="pairing" aria-haspopup="dialog" aria-expanded={open === 'pair'} aria-label={`Pairing · ${pairLabel}`} title={`Pairing · ${pairLabel}`}
          onClick={() => setOpen(open === 'pair' ? null : 'pair')} className={chip(paired, 'pair', 'pair')}>
          <span className="font-semibold max-sm:hidden">Pairing</span><span aria-hidden="true" className="max-sm:hidden">·</span>
          {audience === 'chosen' && chipFaces.length > 0
            ? <span className="flex shrink-0 items-center -space-x-1.5">{chipFaces.map(person => <span key={person.user_id} className="relative inline-flex rounded-full ring-2 ring-background">
              <Avatar {...person} connection={target?.connection} className="h-4 w-4 text-[8px]" />
              {here.has(person.user_id) && <span aria-hidden="true" className="absolute -bottom-px -right-px h-1.5 w-1.5 rounded-full bg-success ring-1 ring-background" />}
            </span>)}</span>
            : audience === 'whole_team' ? <Users aria-hidden="true" className="h-3.5 w-3.5 shrink-0" /> : <Lock aria-hidden="true" className="h-3.5 w-3.5 shrink-0" />}
          <span className="min-w-0 max-w-40 truncate">{pairLabel}</span>
          <ChevronDown aria-hidden="true" className="h-3 w-3 shrink-0 max-sm:hidden" />
        </button>
        <button ref={teamChip} type="button" data-testid="team-chip" data-chip="team" aria-haspopup="dialog" aria-expanded={open === 'team'} aria-label={`Team · ${teamLabel}`} title={`Team · ${teamLabel}`}
          onClick={() => setOpen(open === 'team' ? null : 'team')} className={chip(sharedNow, 'team', 'team')}>
          <span className="font-semibold max-sm:hidden">Team</span><span aria-hidden="true" className="max-sm:hidden">·</span>
          {sharedNow && <Users aria-hidden="true" className="h-3.5 w-3.5 shrink-0" />}
          <span className="min-w-0 truncate">{teamLabel}</span>
          <ChevronDown aria-hidden="true" className="h-3 w-3 shrink-0 max-sm:hidden" />
        </button>
      </>}
    {open && createPortal(
      <div ref={panel} role="dialog" tabIndex={-1} aria-label={!mine ? 'Shared with you' : open === 'pair' ? 'Pairing' : 'Team'} data-workspace-collapse-ignore="true"
        className="fixed z-[110] overflow-y-auto overscroll-contain rounded-b-2xl border border-border bg-popover p-4 text-popover-foreground shadow-xl outline-none">
        {page === 'nudge' && me ? <Suspense fallback={null}><ProfileNudge key={scope} connection={target?.connection} user={me.user_id} close={close} /></Suspense>
          : !mine ? sharedWithYou : open === 'pair' ? pairPanel : teamPanel}
        {error && <p role="alert" className="pt-2 text-xs text-destructive">{error}</p>}
      </div>, document.body)}
    {sheet === 'fork' && agent?.id && <ForkToTeammate state={state} agentId={agent.id} tab={agent.tab} name={agent.name} close={() => setSheet(null)} />}
  </>
}
