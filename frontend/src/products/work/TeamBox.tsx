import { lazy, Suspense, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { ChevronDown, GitFork, Hash, Plus, Sun, Users } from 'lucide-react'
import { Avatar } from '../../components/ui/Avatar'
import { ForkToTeammate } from '../../components/chat/ForkToTeammate'
import { CHAT_INSERT_QUOTE_EVENT, withInsert, type InsertQuoteDetail } from '../../components/chat/ReplyQuote'
import { useChatStore } from '../../stores/useChatStore'
import { sendAgentSetup } from '../../utils/agentPurposeDraft'
import { CHAT_FOCUS_COMPOSER_EVENT } from '../../utils/workspacePaneChat'
import { CatchUpSheet } from './CatchUpSheet'
import { ChatAccess } from './ChatAccess'
import { teamCanReadChat } from './catchUpDraft'
import { openCrewAccess } from './MacSharedAgents'
import { useChatPresence } from './useChatPresence'
import { crewSharePage, teamChanged, teamFailure, teamRequest, type CrewShareAgent, type TeamTabAgent, type TeamTabState } from './teamApi'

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

/** A Shared agent's card (approved mockup, #8179): the agent fills it from its own chat, so it is read only here; the
 * owner changes it by telling the agent, or Redo asks the agent again. */
function SharedCard({ ask, onMac, busy, redo, continueOnline }: { ask?: CrewShareAgent['ask']; onMac: boolean; busy: boolean; redo: () => void; continueOnline?: () => void }) {
  const field = 'mt-0.5 rounded-lg border border-border bg-background px-2 py-1.5 text-xs'
  // Where it answers from (owner, 15 Dec 00:12): This Mac is ready now; Online starts the existing Continue online move.
  // Agents already online (bots, Always-on) skip the question.
  const [where, setWhere] = useState<'mac' | 'online'>('mac')
  const place = (value: 'mac' | 'online', label: string, line: string) => <button type="button" role="radio" aria-checked={where === value} onClick={() => setWhere(value)}
    className={`flex w-full items-start gap-2.5 rounded-xl border px-2.5 py-2 text-left ${where === value ? 'border-primary bg-primary/5' : 'border-border hover:bg-muted'}`}>
    <span aria-hidden="true" className={`mt-0.5 h-4 w-4 shrink-0 rounded-full ${where === value ? 'border-[5px] border-primary' : 'border-2 border-border'}`} />
    <span className="min-w-0"><span className="block text-sm font-semibold">{label}</span><span className={sub}>{line}</span></span>
  </button>
  return <div className="mt-2 space-y-1.5 text-xs">
    <div className="rounded-lg border border-primary/40 bg-primary/5 p-2.5">
      <p className="font-medium text-foreground">✨ The agent filled this in from its chat</p>
      <p className="mt-0.5 text-muted-foreground">Nothing to type. To change it, tell the agent, e.g. "don't let others open pull requests".</p>
      <p className="mt-2 text-muted-foreground">What people can ask it</p>
      <p className={field}>{ask?.purpose?.trim() || <span className="text-muted-foreground">Filling in…</span>}</p>
      <p className="mt-2 text-muted-foreground">When others ask (goes with every message)</p>
      <p className={field}>{ask?.limits?.trim() || <span className="text-muted-foreground">Filling in…</span>}</p>
      <button type="button" disabled={busy || !ask?.fill_ask} onClick={redo} className="mt-2 rounded-md border border-border bg-background px-2 py-1 hover:bg-muted disabled:opacity-50">Redo</button>
    </div>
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
  const [sheet, setSheet] = useState<'catchup' | 'fork' | null>(null)
  const [card, setCard] = useState<CrewShareAgent>()
  const [cardRead, setCardRead] = useState(false)
  const [setupAsk, setSetupAsk] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const trigger = useRef<HTMLButtonElement>(null)
  const panel = useRef<HTMLDivElement>(null)
  const me = view?.people?.find(person => person.you)
  // The original of a forked chat is askable only while the server still lists it as a teammate's Team agent.
  const parentReachable = Boolean(agent?.forked_from_agent_id && view?.agents?.some(row => row.id === agent.forked_from_agent_id && !row.mine && row.in_team))
  const teammates = (view?.people || []).filter(person => !person.you && person.note !== 'you' && person.note !== 'invited')
  const teamName = view?.team?.name || 'This Team'
  const mine = Boolean(agent?.mine && agent.kind !== 'terminal')
  const inTeam = Boolean(agent?.in_team)
  // Agent sharing (#8179): Team reads it, Shared also takes people's and agents' messages. The server reports both.
  const sharedAgent = Boolean(agent?.shared)
  // Paired state (#7538): active Pair session or persistent Pair grant, shown clearly even when the teammate is offline.
  const grants = agent?.chat_access || {}
  const pairEveryone = Boolean((agent?.pair?.active && agent.pair.scope === 'whole_team') || grants['*'] === 'participate')
  const pairedIDs = new Set<string>([
    ...(agent?.pair?.active ? (agent.pair.people || []).map(person => person.user_id) : []),
    ...Object.entries(grants).filter(([id, level]) => id !== '*' && level === 'participate').map(([id]) => id),
  ])
  const isPaired = Boolean(agent?.pair?.active || pairEveryone || pairedIDs.size > 0)
  const pairedNames = pairEveryone
    ? ['everyone']
    : [
      ...teammates.filter(person => pairedIDs.has(person.user_id)).map(person => person.name),
      ...(agent?.pair?.active ? (agent.pair.people || []).filter(person => !teammates.some(t => t.user_id === person.user_id)).map(person => person.name) : []),
    ]
  // Badge (owner, 14 Dec): a Team agent already takes every teammate's messages (#7998), so it shows just "Team";
  // a paired Private chat names who it is paired with in plain words.
  const pairedCount = Math.max(pairedNames.length, pairedIDs.size)
  const showPaired = isPaired && !inTeam
  const pairedLine = !showPaired ? '' : pairEveryone ? 'Paired with everyone'
    : pairedCount === 1 && pairedNames.length === 1 ? `Paired with ${pairedNames[0]}`
    : `Paired with ${pairedCount || 1} ${pairedCount === 1 ? 'person' : 'people'}`
  // Who is reading this chat now (#4863): live faces come first, then paired teammates, then the rest.
  const chatShared = Boolean(agent && (Object.keys(grants).length > 0 || agent.in_team || agent.pair?.active))
  const live = useChatPresence(chatShared && mine ? target : undefined, agent?.id, sessionId)
  const here = new Set(live.filter(person => person.user_id !== me?.user_id).map(person => person.user_id))
  const faces = [...teammates].sort((a, b) => Number(here.has(b.user_id)) - Number(here.has(a.user_id)) || Number(pairedIDs.has(b.user_id)) - Number(pairedIDs.has(a.user_id)))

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
  }, [open, target, mine, agentKey, inTeam, sharedAgent, agent?.purpose, agent?.when_others_ask])

  useEffect(() => { if (!open) { setPage('menu'); setSetupAsk(''); setError('') } }, [open])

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
  const openSheet = (which: 'catchup' | 'fork') => { setOpen(false); setSheet(which) }

  // Team, Private or Shared is the agent's Share (POST /agent-rule share), the same call as its Share card.
  const current = card?.ask?.share || (!inTeam ? 'only_me' : sharedAgent ? 'shared' : 'team')
  const share = async (value: string) => {
    if (!target || !agent || busy || value === current) return
    const option = card?.ask?.share_options.find(choice => choice.value === value)
    if (option?.setup_ask) { setSetupAsk(option.setup_ask); return }
    setBusy(true); setError('')
    try {
      const where = { project: card?.team || target.project, connection: target.connection, ...(target.sshConnection ? { sshConnection: target.sshConnection } : {}) }
      const saved = await teamRequest<{ fill_ask?: string }>(where, '/agent-rule', 'POST', { agent_key: card?.team_key || card?.key || agent.key, share: value })
      // Shared with no card yet: the agent fills it in this chat by itself (owner, 15 Dec: nothing to type).
      if (saved?.fill_ask) sendAgentSetup(tabId, saved.fill_ask)
      teamChanged()
    } catch (cause) { setError(teamFailure(cause).message) } finally { setBusy(false) }
  }
  const redo = () => {
    if (card?.ask?.fill_ask && sendAgentSetup(tabId, card.ask.fill_ask)) { setOpen(false); return }
    useChatStore.getState().addToast(`Open ${agent?.name || 'this agent'}'s own chat and ask it to fill in its card.`, 'info')
  }
  const setUpInChat = () => {
    if (sendAgentSetup(tabId, setupAsk)) { setOpen(false); return }
    useChatStore.getState().addToast(`Open ${agent?.name || 'this agent'}'s own chat and ask it to set up its purpose and limits.`, 'info')
  }
  const canChange = card?.ask ? card.ask.can_change : Boolean(agent?.can_change)
  const fixedLine = agent?.online_project && inTeam ? 'This chat belongs to the Team project.' : !canChange ? (card?.ask?.fixed || agent?.fixed || '') : ''
  const shareLine = inTeam
    ? 'Teammates can read this chat and ask its agent.'
    : 'Only you see this chat. You can still hand it off to a teammate when needed.'
  // With agent sharing on the server offers three choices (Team / Private / Shared, approved mockup #8179).
  const options = card?.ask?.share_options || []
  const threeWay = options.some(choice => choice.value === 'shared')

  // The pill's word: Shared or Team (a Private chat shows only Private).
  const pillWord = sharedAgent ? 'Shared' : inTeam || !mine ? 'Team' : ''
  const label = `${pillWord || 'Who sees this chat'}${pairedLine ? `, ${pairedLine}` : ''}${mine && !inTeam ? ', this chat is Private' : ''}`
  const segment = (on: boolean) => `rounded-md px-2.5 py-1 text-xs disabled:cursor-not-allowed disabled:opacity-60 ${on ? 'bg-background font-semibold text-primary shadow-sm' : 'text-muted-foreground hover:text-foreground'}`

  const menu = teammates.length === 0 ? <>
    <p className="px-2.5 pb-1.5 pt-1 text-xs text-muted-foreground">{teamName} · only you so far</p>
    <button type="button" className={item} onClick={() => { setOpen(false); openCrewAccess(projectId, '', 'team', 'people') }}>
      <Plus aria-hidden="true" className="mt-0.5 h-4 w-4 shrink-0 text-muted-foreground" />
      <span>Invite someone<span className={sub}>Forking chats, Catch up and # names work once a teammate joins</span></span>
    </button>
  </> : <>
    <div className="flex items-center gap-2 px-2.5 pb-1.5 pt-1 text-xs text-muted-foreground">
      <span className="flex -space-x-1.5">{faces.slice(0, 4).map(person => <span key={person.user_id} className="inline-flex rounded-full ring-2 ring-popover"><Avatar {...person} connection={target?.connection} className="h-4 w-4 text-[8px]" /></span>)}</span>
      <span className="min-w-0 truncate">{teamName} · {teammates.length + 1} people</span>
    </div>
    {showPaired && <p className="flex items-center gap-1.5 px-2.5 pb-1 text-xs font-medium text-success" title={pairedNames.join(', ')}><span aria-hidden="true" className="h-1.5 w-1.5 rounded-full bg-success" />{pairedLine}</p>}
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
    <button type="button" className={item} onClick={() => openSheet('catchup')}>
      <Sun aria-hidden="true" className="mt-0.5 h-4 w-4 shrink-0 text-muted-foreground" />
      <span>Catch up<span className={sub}>What needs you, what others did</span></span>
    </button>
    <button type="button" className={item} onClick={() => { setOpen(false); askTeammate(tabId) }}>
      <Hash aria-hidden="true" className="mt-0.5 h-4 w-4 shrink-0 text-muted-foreground" />
      <span>Ask a teammate<span className={sub}>Type # and their name in your message; their agent answers here</span></span>
    </button>
    {mine && agent && <>
      <div className="mx-1 my-1.5 h-px bg-border" />
      {setupAsk ? <div role="group" aria-label="Set up before sharing" className="mx-1 rounded-lg border border-primary/40 bg-primary/5 p-2.5 text-xs">
        <p className="font-medium text-foreground">First, tell teammates what it's for</p>
        <p className="mt-0.5 leading-snug text-muted-foreground">{agent.name} will suggest its purpose and example requests in this chat. Review them and set limits, then share.</p>
        <div className="mt-2 flex items-center gap-2">
          <button type="button" className="rounded-md bg-primary px-2.5 py-1.5 font-medium text-primary-foreground" onClick={setUpInChat}>Set up in chat</button>
          <button type="button" className="rounded-md px-2.5 py-1.5 text-muted-foreground hover:bg-muted" onClick={() => setSetupAsk('')}>Cancel</button>
        </div>
      </div> : <>
        {/* An online agent has no switch: its project decides, and the server says how (#7878). */}
        {fixedLine ? <p className="px-2.5 pb-1 pt-1 text-xs text-muted-foreground">{fixedLine}</p> : threeWay ? <section aria-label={`Who can use ${agent.name}`} className="px-1 pt-1">
          <p className="px-1.5 text-sm font-semibold">Who can use {agent.name}</p>
          <p className="px-1.5 text-xs text-muted-foreground">Also from chat: "make this agent Shared".</p>
          <div role="radiogroup" aria-label={`Who can use ${agent.name}`} className="mt-1 space-y-1.5">
            {options.map(choice => <button key={choice.value} type="button" role="radio" aria-checked={current === choice.value}
              disabled={!canChange || busy || (choice.value !== 'only_me' && !cardRead)} onClick={() => void share(choice.value)}
              className={`flex w-full items-start gap-2.5 rounded-xl border px-2.5 py-2 text-left disabled:cursor-not-allowed disabled:opacity-60 ${current === choice.value ? 'border-primary bg-primary/5' : 'border-border hover:bg-muted'}`}>
              <span aria-hidden="true" className={`mt-0.5 h-4 w-4 shrink-0 rounded-full ${current === choice.value ? 'border-[5px] border-primary' : 'border-2 border-border'}`} />
              <span className="min-w-0"><span className="block text-sm font-semibold">{choice.label}</span><span className={sub}>{choice.line}</span></span>
            </button>)}
          </div>
          {current === 'shared' && <SharedCard ask={card?.ask} onMac={agent.place === 'mac' && !agent.online_project} busy={busy} redo={redo}
            continueOnline={continueOnline ? () => { setOpen(false); continueOnline() } : undefined} />}
        </section> : <>
          <div className="flex items-center gap-2 px-2.5 pt-1 text-sm">
            <span>This chat</span>
            <div role="radiogroup" aria-label="Who sees this chat" title={!canChange ? card?.ask?.fixed || undefined : undefined} className="ml-auto inline-flex rounded-lg bg-muted p-0.5">
              <button type="button" role="radio" aria-checked={inTeam} disabled={!canChange || busy || (!inTeam && !cardRead)} onClick={() => void share('team')} className={segment(inTeam)}>Team</button>
              <button type="button" role="radio" aria-checked={!inTeam} disabled={!canChange || busy} onClick={() => void share('only_me')} className={segment(!inTeam)}>Private</button>
            </div>
          </div>
          <p className="px-2.5 pb-1 pt-1 text-xs text-muted-foreground">{shareLine}</p>
        </>}
      </>}
      {error && <p role="alert" className="px-2.5 pb-1 text-xs text-destructive">{error}</p>}
      {target && <div className="px-2.5 pb-1.5 pt-1">
        <ChatAccess projectId={projectId} target={target} agent={agent} people={view?.people || []} requests={view?.pair_requests} close={close} embedded />
      </div>}
    </>}
  </>

  return <>
    <button ref={trigger} type="button" data-testid="team-box" aria-haspopup="dialog" aria-expanded={open} aria-label={label} title={label}
      onClick={() => setOpen(value => !value)}
      className={`inline-flex h-7 shrink-0 items-center gap-1.5 rounded-full border px-2 text-xs focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring max-md:h-9 ${showPaired ? 'border-success bg-success/10 text-success hover:border-success hover:bg-success/15' : `text-muted-foreground hover:border-primary hover:text-foreground ${open ? 'border-primary' : 'border-border'}`}`}>
      {faces.length > 0
        ? <span className="flex items-center -space-x-1.5">{faces.slice(0, 3).map(person => <span key={person.user_id} className="relative inline-flex rounded-full ring-2 ring-background">
          <Avatar {...person} connection={target?.connection} className="h-5 w-5 text-[9px]" />
          {here.has(person.user_id) && <span aria-hidden="true" className="absolute -bottom-px -right-px h-1.5 w-1.5 rounded-full bg-success ring-1 ring-background" />}
        </span>)}</span>
        : <Users aria-hidden="true" className="h-3.5 w-3.5" />}
      {pillWord && <span className="max-sm:hidden">{pillWord}</span>}
      {showPaired && <span title={pairedNames.join(', ')} className="inline-flex items-center gap-1 rounded-full bg-success/15 px-1.5 text-[11px] font-medium text-success"><span aria-hidden="true" className="h-1.5 w-1.5 rounded-full bg-success" />{pairedLine}</span>}
      {mine && !inTeam && <span className="rounded-full bg-muted px-1.5 text-[11px] max-sm:hidden">Private</span>}
      <ChevronDown aria-hidden="true" className="h-3 w-3 max-sm:hidden" />
    </button>
    {open && createPortal(
      <div ref={panel} role="dialog" tabIndex={-1} aria-label="Team" data-workspace-collapse-ignore="true"
        className="fixed z-[110] w-[340px] max-w-[calc(100vw-32px)] overflow-y-auto overscroll-contain rounded-2xl border border-border bg-popover p-2 text-popover-foreground shadow-xl outline-none">
        {page === 'nudge' && me ? <div className="p-2"><Suspense fallback={null}><ProfileNudge key={scope} connection={target?.connection} user={me.user_id} close={close} /></Suspense></div>
          : menu}
      </div>, document.body)}
    {sheet === 'fork' && agent?.id && <ForkToTeammate state={state} agentId={agent.id} tab={agent.tab} name={agent.name} close={() => setSheet(null)} />}
    {sheet === 'catchup' && <CatchUpSheet projectId={projectId} here={teamName} initialKind="me" onClose={() => setSheet(null)}
      teams={[{ name: teamName, people: (view?.people || []).filter(person => person.note !== 'invited') }]}
      isShared={tab => teamCanReadChat(state, tab)} sharedWith={view?.team?.name} />}
  </>
}
