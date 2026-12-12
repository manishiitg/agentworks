import { lazy, Suspense, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { ArrowLeft, ArrowUpRight, ChevronDown, Hash, Plus, Sun, Users } from 'lucide-react'
import { Avatar } from '../../components/ui/Avatar'
import { CHAT_INSERT_QUOTE_EVENT, withInsert, type InsertQuoteDetail } from '../../components/chat/ReplyQuote'
import { useChatStore } from '../../stores/useChatStore'
import { sendAgentSetup } from '../../utils/agentPurposeDraft'
import { CHAT_FOCUS_COMPOSER_EVENT } from '../../utils/workspacePaneChat'
import { CatchUpSheet } from './CatchUpSheet'
import { ChatAccess } from './ChatAccess'
import { HandoverSheet } from './HandoverSheet'
import { teamCanReadChat } from './catchUpDraft'
import { handoverPeople, revealHandover } from './handoverDraft'
import { openCrewAccess } from './MacSharedAgents'
import { useChatPresence } from './useChatPresence'
import { crewSharePage, teamChanged, teamFailure, teamRequest, type CrewShareAgent, type TeamHandover, type TeamTabAgent, type TeamTabState } from './teamApi'

const ProfileNudge = lazy(() => import('./ProfileNudge'))

const STATUS: Record<TeamHandover['status'], [string, string]> = {
  waiting: ['Waiting', 'bg-muted-foreground'],
  working: ['Working', 'bg-primary'],
  blocked: ['Blocked', 'bg-warning'],
  not_now: ['Not now', 'bg-destructive'],
  done: ['Done, check it', 'bg-success'],
  closed: ['Closed', 'bg-muted-foreground'],
}
const item = 'flex w-full items-start gap-2.5 rounded-lg px-2.5 py-2 text-left text-sm hover:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'
const sub = 'block text-xs text-muted-foreground'

/** Puts "#" in this chat's message box so the # picker opens (the open composer, else its saved draft). */
function askTeammate(tabId: string) {
  const detail: InsertQuoteDetail = { tabId, text: '#', plain: true }
  window.dispatchEvent(new CustomEvent<InsertQuoteDetail>(CHAT_INSERT_QUOTE_EVENT, { detail }))
  if (detail.handled) return
  const store = useChatStore.getState()
  store.setTabConfig(tabId, { inputText: withInsert(store.getTabConfig(tabId)?.inputText || '', detail) })
  window.setTimeout(() => window.dispatchEvent(new CustomEvent(CHAT_FOCUS_COMPOSER_EVENT)), 30)
}

/**
 * The Team box (owner, 12 Dec, #7449): one button in an own chat's top bar for everything done with the Team from this
 * chat: hand off its work, catch up, ask a teammate, follow your handoffs and choose whether this chat is Team or
 * Private. It replaces the separate Hand off button and the Team sharing pill. The number is the server's count of
 * handoffs that need you; nothing else adds to it.
 */
export function TeamBox({ state, agent, projectId, tabId, sessionId }: {
  state: TeamTabState
  /** This chat's own Team row; without one the box has no Team/Private choice. */
  agent?: TeamTabAgent
  projectId: string
  tabId: string
  sessionId?: string
}) {
  const { view, target } = state
  const [open, setOpen] = useState(false)
  const [page, setPage] = useState<'menu' | 'access' | 'nudge'>('menu')
  const [sheet, setSheet] = useState<'handover' | 'catchup' | null>(null)
  const [card, setCard] = useState<CrewShareAgent>()
  const [cardRead, setCardRead] = useState(false)
  const [setupAsk, setSetupAsk] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const trigger = useRef<HTMLButtonElement>(null)
  const panel = useRef<HTMLDivElement>(null)
  const me = view?.people?.find(person => person.you)
  const teammates = (view?.people || []).filter(person => !person.you && person.note !== 'you' && person.note !== 'invited')
  const handovers = view?.handovers || []
  const needMe = view?.handovers_need_me || 0
  const teamName = view?.team?.name || view?.shared_in || 'This Team'
  const mine = Boolean(agent?.mine && agent.kind !== 'terminal')
  const inTeam = Boolean(agent?.in_team)
  const pending = mine ? view?.pair_requests?.filter(request => request.agent_id === agent?.id && request.status === 'pending').length || 0 : 0
  // Who is reading this chat now (#4863): their faces come first, with a dot.
  const chatShared = Boolean(agent && (Object.keys(agent.chat_access || {}).length > 0 || (agent.in_team && agent.chat_share !== 'agent')))
  const live = useChatPresence(chatShared && mine ? target : undefined, agent?.id, sessionId)
  const here = new Set(live.filter(person => person.user_id !== me?.user_id).map(person => person.user_id))
  const faces = [...teammates.filter(person => here.has(person.user_id)), ...teammates.filter(person => !here.has(person.user_id))]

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
  }, [open, target, mine, agentKey, inTeam])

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
  const openSheet = (which: 'handover' | 'catchup') => { setOpen(false); setSheet(which) }

  // Team or Private is the agent's Share (POST /agent-rule share), the same call as its Share card.
  const share = async (value: 'team' | 'only_me') => {
    if (!target || !agent || busy || (value === 'team') === inTeam) return
    const option = card?.ask?.share_options.find(choice => choice.value === value)
    if (option?.setup_ask) { setSetupAsk(option.setup_ask); return }
    setBusy(true); setError('')
    try {
      const where = { project: card?.team || target.project, connection: target.connection, ...(target.sshConnection ? { sshConnection: target.sshConnection } : {}) }
      await teamRequest(where, '/agent-rule', 'POST', { agent_key: card?.team_key || card?.key || agent.key, share: value })
      teamChanged()
    } catch (cause) { setError(teamFailure(cause).message) } finally { setBusy(false) }
  }
  const setUpInChat = () => {
    if (sendAgentSetup(tabId, setupAsk)) { setOpen(false); return }
    useChatStore.getState().addToast(`Open ${agent?.name || 'this agent'}'s own chat and ask it to set up its purpose and limits.`, 'info')
  }
  const canChange = card?.ask ? card.ask.can_change : Boolean(agent?.can_change)
  const summaries = agent?.chat_share === 'summaries' || agent?.chat_share === 'summaries_only'
  const shareLine = inTeam
    ? summaries ? 'Teammates can ask its agent and see summaries, not the whole chat.' : 'Teammates can read this chat and ask its agent.'
    : 'Only you see this chat. A handoff still shares what you write in it.'

  const label = `Team${needMe ? `, ${needMe} ${needMe === 1 ? 'handoff needs' : 'handoffs need'} you` : ''}${mine && !inTeam ? ', this chat is Private' : ''}`
  const segment = (on: boolean) => `rounded-md px-2.5 py-1 text-xs disabled:cursor-not-allowed disabled:opacity-60 ${on ? 'bg-background font-semibold text-primary shadow-sm' : 'text-muted-foreground hover:text-foreground'}`

  const menu = teammates.length === 0 ? <>
    <p className="px-2.5 pb-1.5 pt-1 text-xs text-muted-foreground">{teamName} · only you so far</p>
    <button type="button" className={item} onClick={() => { setOpen(false); openCrewAccess(projectId, '', 'team', 'people') }}>
      <Plus aria-hidden="true" className="mt-0.5 h-4 w-4 shrink-0 text-muted-foreground" />
      <span>Invite someone<span className={sub}>Hand off, Catch up and # names work once a teammate joins</span></span>
    </button>
  </> : <>
    <div className="flex items-center gap-2 px-2.5 pb-1.5 pt-1 text-xs text-muted-foreground">
      <span className="flex -space-x-1.5">{faces.slice(0, 4).map(person => <span key={person.user_id} className="inline-flex rounded-full ring-2 ring-popover"><Avatar {...person} connection={target?.connection} className="h-4 w-4 text-[8px]" /></span>)}</span>
      <span className="min-w-0 truncate">{teamName} · {teammates.length + 1} people</span>
    </div>
    {here.size > 0 && <p className="px-2.5 pb-1 text-xs text-muted-foreground">Here now · {faces.filter(person => here.has(person.user_id)).map(person => person.name).join(', ')}</p>}
    <button type="button" className={item} onClick={() => openSheet('handover')}>
      <ArrowUpRight aria-hidden="true" className="mt-0.5 h-4 w-4 shrink-0 text-muted-foreground" />
      <span>Hand off this chat's work<span className={sub}>Give it to a teammate and follow it here</span></span>
    </button>
    <button type="button" className={item} onClick={() => openSheet('catchup')}>
      <Sun aria-hidden="true" className="mt-0.5 h-4 w-4 shrink-0 text-muted-foreground" />
      <span>Catch up<span className={sub}>What needs you, what others did</span></span>
    </button>
    <button type="button" className={item} onClick={() => { setOpen(false); askTeammate(tabId) }}>
      <Hash aria-hidden="true" className="mt-0.5 h-4 w-4 shrink-0 text-muted-foreground" />
      <span>Ask a teammate<span className={sub}>Type # and their name in your message; their agent answers here</span></span>
    </button>
    {handovers.length > 0 && <>
      <div className="mx-1 my-1.5 h-px bg-border" />
      <p className="px-2.5 pb-0.5 pt-1 text-xs text-muted-foreground">Your handoffs</p>
      {handovers.map(handover => {
        const [word, dot] = STATUS[handover.status] || [handover.status, 'bg-muted-foreground']
        const person = teammates.find(entry => entry.user_id === handover.person_id)
        return <button type="button" key={handover.id} onClick={() => {
          const missing = !revealHandover(handover.id)
          console.info('[TEAM_HANDOVER]', { event: 'open_card', project: target?.project, handover: handover.id, reason: missing ? 'not_in_view' : 'card_found' })
          if (missing) {
            useChatStore.getState().addToast('Open the original chat and load the handoff to see its card.', 'info')
          }
          close()
        }} title={`${handover.direction === 'sent' ? 'To' : 'From'} ${handover.person_name}${handover.status_note ? ` · ${handover.status_note}` : ''}`}
          className="flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-sm hover:bg-muted">
          <Avatar {...person} name={person?.name || handover.person_name} connection={target?.connection} className="h-5 w-5 shrink-0 text-[9px]" />
          <span className="min-w-0 flex-1 truncate">{handover.title}</span>
          <span className="inline-flex shrink-0 items-center gap-1 rounded-full bg-muted px-2 py-0.5 text-[11px]"><span aria-hidden="true" className={`h-1.5 w-1.5 rounded-full ${dot}`} />{word}</span>
        </button>
      })}
    </>}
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
        <div className="flex items-center gap-2 px-2.5 pt-1 text-sm">
          <span>This chat</span>
          <div role="radiogroup" aria-label="Who sees this chat" title={!canChange ? card?.ask?.fixed || undefined : undefined} className="ml-auto inline-flex rounded-lg bg-muted p-0.5">
            <button type="button" role="radio" aria-checked={inTeam} disabled={!canChange || busy || (!inTeam && !cardRead)} onClick={() => void share('team')} className={segment(inTeam)}>Team</button>
            <button type="button" role="radio" aria-checked={!inTeam} disabled={!canChange || busy} onClick={() => void share('only_me')} className={segment(!inTeam)}>Private</button>
          </div>
        </div>
        <p className="px-2.5 pb-1 pt-1 text-xs text-muted-foreground">{shareLine}</p>
      </>}
      {error && <p role="alert" className="px-2.5 pb-1 text-xs text-destructive">{error}</p>}
      <button type="button" className={`${item} py-1.5 text-xs text-muted-foreground`} onClick={() => setPage('access')}>
        <span className="flex-1">More sharing options</span>
        {pending > 0 && <span className="rounded-full bg-primary px-1.5 text-[10px] text-primary-foreground">{pending} asking to pair</span>}
      </button>
    </>}
  </>

  return <>
    <button ref={trigger} type="button" data-testid="team-box" aria-haspopup="dialog" aria-expanded={open} aria-label={label} title={label}
      onClick={() => setOpen(value => !value)}
      className={`inline-flex h-7 shrink-0 items-center gap-1.5 rounded-full border px-2 text-xs text-muted-foreground hover:border-primary hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring max-md:h-9 ${open ? 'border-primary' : 'border-border'}`}>
      {faces.length > 0
        ? <span className="flex items-center -space-x-1.5">{faces.slice(0, 3).map(person => <span key={person.user_id} className="relative inline-flex rounded-full ring-2 ring-background">
          <Avatar {...person} connection={target?.connection} className="h-5 w-5 text-[9px]" />
          {here.has(person.user_id) && <span aria-hidden="true" className="absolute -bottom-px -right-px h-1.5 w-1.5 rounded-full bg-success ring-1 ring-background" />}
        </span>)}</span>
        : <Users aria-hidden="true" className="h-3.5 w-3.5" />}
      <span className="max-sm:hidden">Team</span>
      {needMe > 0 && <span className="rounded-full bg-primary px-1.5 text-[11px] font-bold leading-[17px] text-primary-foreground">{needMe}</span>}
      {mine && !inTeam && <span className="rounded-full bg-muted px-1.5 text-[11px] max-sm:hidden">Private</span>}
      <ChevronDown aria-hidden="true" className="h-3 w-3 max-sm:hidden" />
    </button>
    {open && createPortal(
      <div ref={panel} role="dialog" tabIndex={-1} aria-label="Team" data-workspace-collapse-ignore="true"
        className="fixed z-[110] w-[340px] max-w-[calc(100vw-32px)] overflow-y-auto overscroll-contain rounded-2xl border border-border bg-popover p-2 text-popover-foreground shadow-xl outline-none">
        {page === 'nudge' && me ? <div className="p-2"><Suspense fallback={null}><ProfileNudge key={scope} connection={target?.connection} user={me.user_id} close={close} /></Suspense></div>
          : page === 'access' && target && agent ? <div className="p-2">
            <button type="button" className="mb-2 inline-flex items-center gap-1 rounded-md px-1.5 py-1 text-xs text-muted-foreground hover:bg-muted" onClick={() => setPage('menu')}><ArrowLeft aria-hidden="true" className="h-3.5 w-3.5" />Back</button>
            <ChatAccess projectId={projectId} target={target} agent={agent} people={view?.people || []} requests={view?.pair_requests} close={close} />
          </div>
          : menu}
      </div>, document.body)}
    {sheet === 'handover' && <HandoverSheet projectId={projectId} people={handoverPeople(view)} tracker={view?.trackers?.[0]?.name} onClose={() => setSheet(null)} />}
    {sheet === 'catchup' && <CatchUpSheet projectId={projectId} here={teamName} initialKind="me" onClose={() => setSheet(null)}
      teams={[{ name: teamName, people: (view?.people || []).filter(person => person.note !== 'invited') }]}
      isShared={tab => teamCanReadChat(state, tab)} sharedWith={view?.team?.name} />}
  </>
}
