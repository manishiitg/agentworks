import { lazy, Suspense, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { ArrowLeftRight, ChevronDown, GitFork, Lock, Plus, Users } from 'lucide-react'
import { Avatar } from '../../components/ui/Avatar'
import { ForkToTeammate } from '../../components/chat/ForkToTeammate'
import { CHAT_INSERT_QUOTE_EVENT, withInsert, type InsertQuoteDetail } from '../../components/chat/ReplyQuote'
import { useChatStore } from '../../stores/useChatStore'
import { CHAT_FOCUS_COMPOSER_EVENT } from '../../utils/workspacePaneChat'
import { AudiencePeoplePicker } from './AudiencePeoplePicker'
import { openCrewAccess } from './MacSharedAgents'
import { useChatPresence } from './useChatPresence'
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
function SharedCard({ lines, drafting, note, onMac, busy, redo, edit, continueOnline, questionsOnly, whenAsks, people, rules }: {
  lines: AgentCard; drafting: boolean; note: string; onMac: boolean; busy: boolean; redo: () => void
  edit: (change: { purpose?: string; questions?: string[]; when_others_ask?: string }) => void; continueOnline?: () => void
  questionsOnly: boolean; whenAsks: { user_id: string; name: string; line: string }[]; people: { user_id: string; name: string }[]
  rules: (body: { questions_only?: boolean; when_asks?: Record<string, string> }) => void
}) {
  // Per-person lines and Only these questions (owner, 15 Dec 09:53–09:54): saved on the agent's Team record; the server
  // adds a person's line to their asks and refuses others' free text when Only these questions is on.
  const [adding, setAdding] = useState('')
  const unlisted = people.filter(person => !whenAsks.some(line => line.user_id === person.user_id))
  // Where it answers from (owner, 15 Dec 00:12): This Mac is ready now; Online starts the existing Continue online move.
  // Agents already online (bots, Always-on) skip the question.
  const [where, setWhere] = useState<'mac' | 'online'>('mac')
  const place = (value: 'mac' | 'online', label: string, line: string) => <button type="button" role="radio" aria-checked={where === value} onClick={() => setWhere(value)}
    className={`flex w-full items-start gap-2.5 rounded-xl border px-2.5 py-2 text-left ${where === value ? 'border-primary bg-primary/5' : 'border-border hover:bg-muted'}`}>
    <span aria-hidden="true" className={`mt-0.5 h-4 w-4 shrink-0 rounded-full ${where === value ? 'border-[5px] border-primary' : 'border-2 border-border'}`} />
    <span className="min-w-0"><span className="block text-sm font-semibold">{label}</span><span className={sub}>{line}</span></span>
  </button>
  const questions = [...lines.questions, '', '', ''].slice(0, 3)
  const saveQuestion = (index: number, value: string) => {
    const next = [...questions]; next[index] = value
    const kept = next.map(q => q.trim()).filter(Boolean)
    if (kept.length) edit({ questions: kept })
  }
  return <div className="mt-2 space-y-1.5 text-xs">
    {drafting ? <p role="status" className="rounded-lg border border-dashed border-primary bg-primary/5 p-2.5 text-primary">✨ Writing its card from your work in this chat…</p>
      : <div className="rounded-lg border border-border bg-background/60 p-2.5">
        {note && <p className="text-muted-foreground">{note}</p>}
        <CardLine label="People can ask it about" value={lines.purpose} placeholder="What it helps with" busy={busy} onSave={value => edit({ purpose: value })} />
        <p className="mt-2 text-muted-foreground">Questions you can ask</p>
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
      </div>}
    <p className="px-1 text-muted-foreground">🔒 Always locked: secret values, your private chats, access and approvals.</p>
    {onMac && continueOnline ? <>
      <p className="px-1 pt-1 text-[11px] uppercase tracking-wide text-muted-foreground">Where should it answer from?</p>
      <div role="radiogroup" aria-label="Where should it answer from?" className="space-y-1.5">
        {place('mac', 'This Mac', 'Ready now. Answers while your Mac is on.')}
        {place('online', 'Online', 'Always answers, even when your Mac is off.')}
      </div>
      {where === 'online' ? <div className="rounded-lg border border-primary/40 bg-primary/5 p-2.5">
        <p className="font-medium text-foreground">Move it online</p>
        <p className="mt-0.5 text-muted-foreground">Its chat, files and logins go with it. Review what goes, then Move.</p>
        <button type="button" disabled={busy} onClick={continueOnline} className="mt-2 rounded-md bg-primary px-2.5 py-1 font-medium text-primary-foreground disabled:opacity-50">Review and move</button>
      </div> : <p className="px-1 text-muted-foreground">Runs on your Mac with your logins. Cost is recorded to whoever asks.</p>}
    </> : <p className="px-1 text-muted-foreground">{onMac ? 'Runs on your Mac with your logins. Cost is recorded to whoever asks.' : 'Cost is recorded to whoever asks.'}</p>}
  </div>
}

/**
 * The Team box (owner, 12 Dec, #7449 / #7533): one button in an own chat's top bar for everything done with the Team
 * from this chat: fork/hand off this chat to a teammate, catch up, ask a teammate, and choose whether this chat is
 * Team or Private.
 */
export function TeamBox({ state, agent, projectId, tabId, sessionId, continueOnline }: {
  state: TeamTabState
  /** This chat's own Team row; without one the box has no Team/Private choice. */
  agent?: TeamTabAgent
  projectId: string
  tabId: string
  sessionId?: string
  /** Continue online for this Mac chat (the chat name menu's own action), offered when a Shared agent should answer
   *  from online. Absent for agents already online. */
  continueOnline?: () => void
}) {
  const { view, target } = state
  const [open, setOpen] = useState(false)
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
  const trigger = useRef<HTMLButtonElement>(null)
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
  const inTeam = paired
  const chosen = (mine ? agent?.people : agent?.pair?.people) || []
  const chosenIDs = new Set(chosen.map(person => person.user_id))
  const audienceLine = audience === 'whole_team' ? 'Paired with the whole Team'
    : audience === 'chosen' ? (chosen.length === 1 ? `Paired with ${chosen[0].name}` : `Paired with ${chosen.length || 1} people`)
    : ''
  // Who is reading this chat now (#4863): live faces come first, then chosen people, then the rest.
  const live = useChatPresence(inTeam && mine ? target : undefined, agent?.id, sessionId)
  const here = new Set(live.filter(person => person.user_id !== me?.user_id).map(person => person.user_id))
  const faces = [...teammates].sort((a, b) => Number(here.has(b.user_id)) - Number(here.has(a.user_id)) || Number(chosenIDs.has(b.user_id)) - Number(chosenIDs.has(a.user_id)))
  const [picking, setPicking] = useState(false)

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
      if (active && await needsPicture(target?.connection, meId)) { setPage('nudge'); setOpen(true) }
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

  useLayoutEffect(() => {
    const anchor = trigger.current
    const box = panel.current
    if (!open || !anchor || !box) return
    const place = () => {
      const rect = anchor.getBoundingClientRect()
      const top = rect.bottom + 6
      const width = box.offsetWidth
      box.style.left = Math.max(16, Math.min(rect.right - width, window.innerWidth - width - 16)) + 'px'
      box.style.top = top + 'px'
      box.style.maxHeight = `calc(100dvh - ${top + 16}px)`
    }
    const outside = (event: Event) => {
      const node = event.target as Node
      if (!box.contains(node) && !anchor.contains(node)) setOpen(false)
    }
    const escape = (event: KeyboardEvent) => {
      if (event.key !== 'Escape') return
      event.preventDefault()
      event.stopPropagation()
      setOpen(false)
      anchor.focus()
    }
    place()
    box.focus({ preventScroll: true })
    const observer = new ResizeObserver(place)
    observer.observe(anchor)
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
  }, [open])

  const close = () => { setOpen(false); trigger.current?.focus() }
  const openSheet = (which: 'fork') => { setOpen(false); setSheet(which) }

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

  // The chips show only the truth (owner, 15 Dec 10:03): neither on is a lock and Private; paired shows the chosen
  // people's faces (a team icon for Whole Team) and Paired; shared shows a team icon and Team can ask. Both when both.
  const isPrivate = mine && !paired && !sharedNow
  const chipFaces = mine && audience === 'chosen'
    ? chosen.slice(0, 3).map(person => ({ ...(teammates.find(t => t.user_id === person.user_id) || {}), ...person }))
    : []
  const label = !mine ? 'Shared with you'
    : isPrivate ? 'Pair or share this chat. Only you see it now.'
    : [audienceLine, sharedNow ? 'The Team can ask it' : ''].filter(Boolean).join(' · ')

  const menu = teammates.length === 0 ? <>
    <p className="px-2.5 pb-1.5 pt-1 text-xs text-muted-foreground">{teamName} · only you so far</p>
    <button type="button" className={item} onClick={() => { setOpen(false); openCrewAccess(projectId, '', 'team', 'people') }}>
      <Plus aria-hidden="true" className="mt-0.5 h-4 w-4 shrink-0 text-muted-foreground" />
      <span>Invite someone<span className={sub}>Hand off and # names work once a teammate joins</span></span>
    </button>
  </> : <>
    <div className="flex items-center gap-2 px-2.5 pb-1.5 pt-1 text-xs text-muted-foreground">
      <span className="flex -space-x-1.5">{faces.slice(0, 4).map(person => <span key={person.user_id} className="inline-flex rounded-full ring-2 ring-popover"><Avatar {...person} connection={target?.connection} className="h-4 w-4 text-[8px]" /></span>)}</span>
      <span className="min-w-0 truncate">{teamName} · {teammates.length + 1} people</span>
    </div>
    {here.size > 0 && <p className="px-2.5 pb-1 text-xs text-muted-foreground">Here now · {faces.filter(person => here.has(person.user_id)).map(person => person.name).join(', ')}</p>}
    {mine && agent?.id && <button type="button" className={item} onClick={() => openSheet('fork')}>
      <GitFork aria-hidden="true" className="mt-0.5 h-4 w-4 shrink-0 text-muted-foreground" />
      <span>Hand off to a teammate<span className={sub}>They get a copy with its history to continue</span></span>
    </button>}
    {/* Where a forked chat came from (#7525): one line here instead of a bar above the composer that never went away.
        Ask only while the original is still a Team agent you can reach; otherwise the line just says where it came from. */}
    {mine && agent?.forked_from_agent_id && (parentReachable
      ? <button type="button" className={item} onClick={() => { setOpen(false); askTeammate(tabId, `#${agent.forked_from_name || 'parent chat'} `) }}>
        <GitFork aria-hidden="true" className="mt-0.5 h-4 w-4 shrink-0 text-muted-foreground" />
        <span>Forked from {agent.forked_from_owner_name || 'a teammate'}'s {agent.forked_from_name || 'chat'}<span className={sub}>Ask that chat's agent</span></span>
      </button>
      : <p className="flex items-start gap-2 px-2.5 py-1.5 text-xs text-muted-foreground"><GitFork aria-hidden="true" className="mt-0.5 h-3.5 w-3.5 shrink-0" />Forked from {agent.forked_from_owner_name || 'a teammate'}'s {agent.forked_from_name || 'chat'}</p>)}
    {/* Catch up and Ask a teammate live in the Team panel and the composer's #, not in every agent's box (owner, 09:06, 09:51). */}
    {mine && agent && <>
      <div className="mx-1 my-1.5 h-px bg-border" />
      <>
        {fixedLine ? <p className="px-2.5 pb-1 pt-1 text-xs text-muted-foreground">{fixedLine}</p> : <>
          <section aria-label="Work together in this chat" className="px-1 pt-1">
            <p className="px-1.5 text-sm font-semibold">Work together in this chat</p>
            <p className="px-1.5 text-xs text-muted-foreground">They read it and type in it with you. Works on Private chats too.</p>
            <div role="radiogroup" aria-label="Work together in this chat" className="mt-1 space-y-1.5">
              {options.map(choice => <button key={choice.value} type="button" role="radio" aria-checked={current === choice.value}
                disabled={!canChange || busy || (choice.value !== 'only_me' && !cardRead)} onClick={() => void pair(choice.value)}
                className={`flex w-full items-start gap-2.5 rounded-xl border px-2.5 py-2 text-left disabled:cursor-not-allowed disabled:opacity-60 ${current === choice.value ? 'border-primary bg-primary/5' : 'border-border hover:bg-muted'}`}>
                <span aria-hidden="true" className={`mt-0.5 h-4 w-4 shrink-0 rounded-full ${current === choice.value ? 'border-[5px] border-primary' : 'border-2 border-border'}`} />
                <span className="min-w-0"><span className="block text-sm font-semibold">{choice.label}</span><span className={sub}>{choice.value === 'chosen' && current === 'chosen' && card?.ask?.line ? card.ask.line : choice.line}</span></span>
              </button>)}
            </div>
            {picking && <div className="mt-1.5"><AudiencePeoplePicker members={teammates} chosen={(card?.ask?.people || chosen).map(person => person.user_id)} connection={target?.connection} busy={busy}
              onSave={people => void pair('chosen', people)} onCancel={() => setPicking(false)} /></div>}
          </section>
          <div className="mx-1 my-2 h-px bg-border" />
          <section aria-label="Let the Team ask it" className="px-1">
            <button type="button" role="switch" aria-checked={sharedNow} disabled={!canChange || busy || !cardRead} onClick={() => void share(!sharedNow)}
              className="flex w-full items-start gap-2.5 rounded-xl px-1.5 py-1 text-left hover:bg-muted disabled:cursor-not-allowed disabled:opacity-60">
              <span className="min-w-0 flex-1"><span className="block text-sm font-semibold">Let the Team ask it</span>
                <span className={sub}>The whole Team and their agents can ask it. It shows in their Team panel with Ask.</span></span>
              <span aria-hidden="true" className={`mt-0.5 inline-flex h-5 w-9 shrink-0 items-center rounded-full p-0.5 transition-colors ${sharedNow ? 'bg-primary' : 'bg-muted-foreground/30'}`}>
                <span className={`h-4 w-4 rounded-full bg-background shadow transition-transform ${sharedNow ? 'translate-x-4' : ''}`} />
              </span>
            </button>
            {(sharedNow || drafting) && <SharedCard lines={shownLines} drafting={drafting} note={cardNote} onMac={agent.place === 'mac' && !agent.online_project} busy={busy} redo={() => void draft()} edit={change => void edit(change)}
              questionsOnly={Boolean(agent.questions_only)} whenAsks={agent.when_asks || []} people={teammates.map(person => ({ user_id: person.user_id, name: person.name }))} rules={body => void save(body)}
              continueOnline={continueOnline ? () => { setOpen(false); continueOnline() } : undefined} />}
          </section>
        </>}
      </>
      {error && <p role="alert" className="px-2.5 pb-1 text-xs text-destructive">{error}</p>}
    </>}
  </>

  return <>
    <button ref={trigger} type="button" data-testid="team-box" aria-haspopup="dialog" aria-expanded={open} aria-label={label} title={label}
      onClick={() => setOpen(value => !value)}
      className={`inline-flex h-7 shrink-0 items-center gap-1.5 rounded-full border px-2 text-xs focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring max-md:h-9 text-muted-foreground hover:border-primary hover:text-foreground ${open ? 'border-primary' : 'border-border'}`}>
      {!mine ? <><Users aria-hidden="true" className="h-3.5 w-3.5" /><span className="max-sm:hidden">Shared with you</span></>
        : isPrivate ? <><Lock aria-hidden="true" className="h-3.5 w-3.5" /><span>Private</span></>
        : <>
          {paired && <span data-chip="paired" className="inline-flex items-center gap-1">
            {chipFaces.length > 0
              ? <span className="flex items-center -space-x-1.5">{chipFaces.map(person => <span key={person.user_id} className="relative inline-flex rounded-full ring-2 ring-background">
                <Avatar {...person} connection={target?.connection} className="h-5 w-5 text-[9px]" />
                {here.has(person.user_id) && <span aria-hidden="true" className="absolute -bottom-px -right-px h-1.5 w-1.5 rounded-full bg-success ring-1 ring-background" />}
              </span>)}</span>
              : audience === 'whole_team' ? <Users aria-hidden="true" className="h-3.5 w-3.5" /> : <ArrowLeftRight aria-hidden="true" className="h-3.5 w-3.5" />}
            <span className="max-sm:hidden">Paired</span>
          </span>}
          {paired && sharedNow && <span aria-hidden="true" className="h-3 w-px bg-border max-sm:hidden" />}
          {sharedNow && <span data-chip="shared" className="inline-flex items-center gap-1 text-success">
            <Users aria-hidden="true" className="h-3.5 w-3.5" /><span className="max-sm:hidden">Team can ask</span>
          </span>}
        </>}
      <ChevronDown aria-hidden="true" className="h-3 w-3 max-sm:hidden" />
    </button>
    {open && createPortal(
      <div ref={panel} role="dialog" tabIndex={-1} aria-label="Team" data-workspace-collapse-ignore="true"
        className="fixed z-[110] w-[340px] max-w-[calc(100vw-32px)] overflow-y-auto overscroll-contain rounded-2xl border border-border bg-popover p-2 text-popover-foreground shadow-xl outline-none">
        {page === 'nudge' && me ? <div className="p-2"><Suspense fallback={null}><ProfileNudge key={scope} connection={target?.connection} user={me.user_id} close={close} /></Suspense></div>
          : menu}
      </div>, document.body)}
    {sheet === 'fork' && agent?.id && <ForkToTeammate state={state} agentId={agent.id} tab={agent.tab} name={agent.name} close={() => setSheet(null)} />}
  </>
}
