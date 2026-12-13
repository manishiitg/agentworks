import { useShownTerminalConversation } from './terminalConversationSelection'
import { useEffect, useMemo, useState, type ReactNode } from 'react'
import { Bot, Check, ChevronDown, MessageSquare, Plus, Repeat, Sun, Users, X } from 'lucide-react'
import api from '../../services/api'
import { useChatStore, type ChatTab } from '../../stores/useChatStore'
import { fillOwnTabDraft, ownWritableTabs, sendToOwnTab } from '../../utils/agentPurposeDraft'
import { CATCH_UP_BUILT_IN, CATCH_UP_SINCE, catchUpPrompt, catchUpSchedulePrompt, saveCatchUpChoice, savedCatchUpChoice, type CatchUpButton, type CatchUpKind } from './catchUpDraft'

type ActivityTeam = { id: string; name: string }
export type CatchUpTeam = { name: string; people: { user_id: string; name: string; you?: boolean }[] }

const NEW_CHAT = 'new'
const ALL = '*'
const field = 'w-full rounded-lg border border-border bg-background px-3 text-sm'
type Option = { value: string; label: ReactNode; hint?: string }

/** A tappable word in the Catch up (and Hand to a teammate) sentence; it opens a small menu of choices. */
export function Word({ id, open, setOpen, label, options, value, onPick, footer }: {
  id: string; open: string; setOpen: (id: string) => void; label: string; options: Option[]; value: string; onPick: (value: string) => void; footer?: ReactNode
}) {
  return <span className="relative inline-block">
    <button type="button" aria-haspopup="menu" aria-expanded={open === id} onClick={event => { event.stopPropagation(); setOpen(open === id ? '' : id) }}
      className="inline-flex items-center gap-0.5 rounded-full whitespace-nowrap border border-dashed border-primary/50 bg-primary/10 px-2.5 font-semibold leading-relaxed text-primary hover:bg-primary/15">
      {label}<ChevronDown className="h-3.5 w-3.5 opacity-70" aria-hidden="true" />
    </button>
    {open === id && <span role="menu" onClick={event => event.stopPropagation()} className="absolute left-0 z-10 mt-1.5 block min-w-56 rounded-xl border border-border bg-popover p-1.5 text-sm font-normal leading-snug shadow-xl">
      {options.map(option => <button key={option.value} type="button" role="menuitemradio" aria-checked={option.value === value} onClick={() => { onPick(option.value); setOpen('') }}
        className={`flex w-full items-center gap-2 rounded-lg px-2.5 py-2 text-left hover:bg-muted ${option.value === value ? 'font-semibold text-primary' : ''}`}>
        <Check className={`h-3.5 w-3.5 shrink-0 ${option.value === value ? '' : 'invisible'}`} aria-hidden="true" />
        <span className="min-w-0 flex-1">{option.label}</span>{option.hint && <span className="text-[11px] text-muted-foreground">{option.hint}</span>}
      </button>)}
      {footer}
    </span>}
  </span>
}

/** Catch up (owner, 12 Dec, #7405): two kinds, For me and What others did, asked as one sentence with tappable words.
 * It sends one request to the person's own agent, once or on a schedule the agent sets up, and the agent answers in
 * its chat. The person's own shortcuts (a name and the prompt for what they want back) are saved on the server. */
export function CatchUpSheet({ inline = false, currentTeam, teamPicker, teams, here, initialKind = 'me', initialTeams, initialPeople, projectId, isShared, sharedWith, onTeamSent, onClose }: {
  inline?: boolean
  currentTeam?: ActivityTeam
  teamPicker?: (selected: ActivityTeam[], change: (rows: ActivityTeam[]) => void) => ReactNode
  teams: CatchUpTeam[]
  /** The Team Catch up opened from; without one (Teams overview), For me starts on all Teams. */
  here?: string
  initialKind?: CatchUpKind
  /** What others did: a Team picked at first. */
  initialTeams?: string[]
  /** What others did: a person (user ID) picked at first. */
  initialPeople?: string[]
  /** The project whose agents can receive it; without one, the person's own agents anywhere. */
  projectId?: string
  /** Whether teammates can read one of the person's agent chats. */
  isShared?: (tab: ChatTab) => boolean
  sharedWith?: string
  onTeamSent?: () => void
  onClose?: () => void
}) {
  const [kind, setKind] = useState<CatchUpKind>(initialKind)
  const [mine, setMine] = useState<CatchUpButton[]>([])
  const [failure, setFailure] = useState('')
  const [open, setOpen] = useState('')
  const kept = useMemo(() => ({ me: savedCatchUpChoice('me'), others: savedCatchUpChoice('others') }), [])
  const [since, setSince] = useState(kept[initialKind].since)
  const [button, setButton] = useState(kept[initialKind].button || '')
  const [scope, setScope] = useState(here || ALL) // For me: a Team name or all
  // What others did: one person ("p:<id>") or one Team ("t:<name>").
  const [who, setWho] = useState(initialPeople?.[0] ? `p:${initialPeople[0]}` : initialTeams?.[0] ? `t:${initialTeams[0]}` : inline && here ? `t:${here}` : '')
  const [selectedTeams, setSelectedTeams] = useState<ActivityTeam[]>(currentTeam ? [currentTeam] : [])
  const [extra, setExtra] = useState('')
  const [repeat, setRepeat] = useState<string | null>(null) // null: once now; text: when, in the person's words
  const [editing, setEditing] = useState<{ id?: string; name: string; prompt: string } | null>(null)
  const agents = ownWritableTabs(projectId)
  const shown = useShownTerminalConversation(projectId)
  const active = useChatStore(state => shown ? undefined : state.activeTabId)
  // Follow the visible personal chat until the person explicitly selects another destination.
  // A project agent has no personal credentials: do not target a hidden tab by recency.
  const [choice, setTo] = useState<string>()
  const to = choice ?? (projectId ? agents.find(tab => tab.tabId === active)?.tabId || '' : '')

  useEffect(() => {
    void api.get<{ buttons?: CatchUpButton[] }>('/api/catch-up-buttons').then(({ data }) => setMine((data.buttons || []).map(b => ({ ...b, custom: true })))).catch(() => {})
  }, [])
  const save = async (body: Record<string, string>) => {
    setFailure('')
    try {
      const { data } = await api.post<{ buttons?: CatchUpButton[] }>('/api/catch-up-buttons', body)
      const list = (data.buttons || []).map(b => ({ ...b, custom: true }))
      setMine(list)
      return list
    } catch (cause) {
      const text = (cause as { response?: { data?: unknown } })?.response?.data
      setFailure(typeof text === 'string' && text.trim() ? text.trim() : 'It was not saved. Try again.')
      return null
    }
  }

  const me = kind === 'me'
  const buttons = [...CATCH_UP_BUILT_IN, ...mine].filter(b => b.kind === kind)
  const picked = buttons.find(b => b.id === button) || buttons[0]
  const people = useMemo(() => {
    const seen = new Map<string, string>()
    for (const t of teams) for (const p of t.people) if (!p.you && !seen.has(p.user_id)) seen.set(p.user_id, p.name)
    return [...seen]
  }, [teams])
  const whoName = who.startsWith('p:') ? people.find(([id]) => id === who.slice(2))?.[1] || '' : who.startsWith('t:') ? `the ${who.slice(2)} Team` : ''
  const allTeams = me && scope === ALL && teams.length > 1
  const teamMode = inline && !me && !!teamPicker && !who.startsWith('p:')
  const otherTeams = teamMode && selectedTeams.some(t => t.id !== currentTeam?.id)
  const prompt = picked ? catchUpPrompt({
    kind, since, button: picked, extra, allTeams,
    teams: me ? (scope === ALL ? teams.map(t => t.name) : [scope]) : teamMode ? selectedTeams.map(t => t.name) : who.startsWith('t:') ? [who.slice(2)] : [],
    teamProjects: otherTeams ? selectedTeams.map(t => t.id) : undefined,
    people: !me && who.startsWith('p:') && whoName ? [whoName] : [],
  }) : ''
  const message = prompt && repeat !== null ? catchUpSchedulePrompt(repeat, prompt) : prompt
  const target = agents.find(tab => tab.tabId === to)
  const ready = Boolean((target || to === NEW_CHAT) && picked && (teamMode ? selectedTeams.length > 0 : me || whoName) && (!inline || repeat === null || repeat.trim()))
  const shared = Boolean(target && isShared?.(target))

  const switchKind = (next: CatchUpKind) => { setKind(next); setSince(kept[next].since); setButton(kept[next].button || ''); setEditing(null); setOpen('') }
  const go = (send: boolean) => {
    saveCatchUpChoice(kind, since, picked.id)
    console.info('[TEAM_CATCH_UP] event=' + (send ? 'send' : 'draft'), { project: projectId || 'all', kind, schedule: repeat !== null, button: picked.custom ? 'own' : picked.id, scope: me ? (allTeams ? 'all' : 'team') : who.slice(0, 1) === 'p' ? 'person' : 'team', since, to: to === NEW_CHAT ? 'new_chat' : to === active ? 'open_chat' : 'other_chat', team_count: teamMode ? selectedTeams.length : undefined, shared_chat: shared })
    const toast = useChatStore.getState().addToast
    const teamRequest = repeat === null && (me || (teamMode ? selectedTeams.some(t => t.id === currentTeam?.id) : who.startsWith('t:')))
    const deliver = (tabId: string) => (send ? sendToOwnTab(tabId, message, teamRequest ? onTeamSent : undefined) : fillOwnTabDraft(tabId, message)) || toast('Could not reach that chat. Open it and try Catch up again.', 'error')
    if (to === NEW_CHAT && projectId) {
      let done = false
      window.setTimeout(() => { if (!done) toast('Could not open a new chat here. Pick one of your agents instead.', 'error') }, 8000)
      window.dispatchEvent(new CustomEvent('crew-new-agent', { detail: { projectId, then: () => { done = true; const tab = useChatStore.getState().activeTabId; if (tab) deliver(tab) } } }))
    } else deliver(to)
    if (!inline) onClose?.()
  }
  const saveEdit = async () => {
    if (!editing) return
    const list = await save({ op: editing.id ? 'change' : 'add', id: editing.id || '', kind, name: editing.name, prompt: editing.prompt })
    if (!list) return
    if (!editing.id) setButton(list.filter(b => b.kind === kind).at(-1)?.id || '')
    setEditing(null)
  }
  const remove = async (id: string) => { if (await save({ op: 'remove', id })) { setButton(''); setEditing(null) } }

  const sinceWord = <Word id="since" open={open} setOpen={setOpen} label={CATCH_UP_SINCE.find(([v]) => v === since)?.[1] || ''} value={since}
    options={CATCH_UP_SINCE.map(([value, label]) => ({ value, label }))} onPick={value => setSince(value as typeof since)} />
  const askWord = <Word id="ask" open={open} setOpen={setOpen} label={picked?.name || ''} value={picked?.id || ''} onPick={setButton}
    options={buttons.map(b => ({ value: b.id, label: b.name, hint: b.custom ? 'yours' : undefined }))}
    footer={<button type="button" onClick={() => { setEditing({ name: '', prompt: '' }); setOpen('') }} className="mt-1 flex w-full items-center gap-2 rounded-lg border-t border-border px-2.5 py-2 text-left text-primary hover:bg-muted"><Plus className="h-3.5 w-3.5" />Make your own…</button>} />

  const selectClass = 'mt-1 block w-full min-w-0 rounded-lg border border-border bg-background px-2 py-2 text-xs text-foreground'
  const shortcuts = <>
      <div className={inline ? 'flex flex-wrap items-center gap-2' : 'flex flex-wrap items-center gap-1.5 px-5 pt-2.5 text-xs sm:px-6'}>
        {!inline && <span className="text-muted-foreground">Your shortcuts:</span>}
        {!inline && mine.filter(b => b.kind === kind).map(b => <button key={b.id} type="button" onClick={() => { setButton(b.id); setEditing(null) }}
          className={`rounded-full border px-2.5 py-1 ${picked?.id === b.id ? 'border-primary text-primary' : 'border-border bg-background hover:border-primary'}`}>{b.name}</button>)}
        <button type="button" onClick={() => setEditing(editing && !editing.id ? null : { name: '', prompt: '' })} className="inline-flex items-center gap-1 rounded-full border border-dashed border-primary/60 px-2.5 py-1 text-primary hover:bg-primary/10"><Plus className="h-3 w-3" />{inline ? 'New shortcut' : 'New'}</button>
        {picked?.custom && !editing && <>
          <button type="button" onClick={() => setEditing({ id: picked.id, name: picked.name, prompt: picked.prompt })} className="ml-1 text-primary hover:underline">Edit</button>
          <button type="button" onClick={() => void remove(picked.id)} className="text-muted-foreground hover:text-destructive">Remove</button>
        </>}
      </div>
      {editing && <div className={inline ? "space-y-2" : "mx-5 mt-2.5 space-y-2 rounded-xl bg-muted/60 p-3.5 sm:mx-6"}>
        <p className="text-sm font-semibold">{editing.id ? 'Edit shortcut' : 'New shortcut'}<span className="ml-1 font-normal text-muted-foreground">· name it and say what you want back. It shows in every Team.</span></p>
        <input aria-label="Shortcut name" value={editing.name} maxLength={40} onChange={event => setEditing({ ...editing, name: event.target.value })} placeholder="Name, for example: Customer promises" className={`${field} h-9`} />
        <textarea aria-label="What should your agent look for" value={editing.prompt} maxLength={600} rows={3} onChange={event => setEditing({ ...editing, prompt: event.target.value })}
          placeholder={me ? 'What should your agent look for? For example: anything we promised customers, to whom and by when' : 'What should your agent tell you? For example: what they shipped and anything left half done'} className={`${field} py-2`} />
        <div className="flex justify-end gap-2">
          <button type="button" onClick={() => setEditing(null)} className="rounded-lg px-3 py-1.5 text-sm text-muted-foreground hover:bg-background">Cancel</button>
          <button type="button" disabled={!editing.name.trim() || !editing.prompt.trim()} onClick={() => void saveEdit()} className="rounded-lg border border-primary px-3 py-1.5 text-sm font-medium text-primary disabled:opacity-50">Save shortcut</button>
        </div>
      </div>}
      {failure && <p role="alert" className="px-6 pt-2 text-xs text-destructive">{failure}</p>}

  </>
  const destination = (
        <label className={inline ? 'block w-full' : 'inline-flex max-w-full items-center gap-1.5 rounded-full border border-border bg-background py-1 pl-3 pr-1 text-sm'}>{inline ? 'Send to' : <Bot className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />}
          <select aria-label="Send to" value={to} onChange={event => setTo(event.target.value)} className={inline ? selectClass : "max-w-[14rem] truncate bg-transparent py-1 pr-1 text-sm outline-none"}>
            {!target && to !== NEW_CHAT && <option value="" disabled>Pick an agent</option>}
            {agents.map(tab => <option key={tab.tabId} value={tab.tabId}>{tab.name}{tab.tabId === active ? ' (open now)' : ''}{isShared?.(tab) ? ' · chat shared' : ''}</option>)}
            {projectId && <option value={NEW_CHAT}>a new private chat</option>}
          </select></label>
  )
  const sendButton = (
    <button type="button" disabled={!ready} onClick={() => go(true)}
      className={inline
        ? "flex min-h-9 w-full items-center justify-center gap-2 rounded-lg border border-border bg-muted/60 px-3 py-2 text-sm font-medium text-foreground hover:bg-muted disabled:opacity-50"
        : "ml-auto rounded-xl bg-primary px-5 py-2.5 text-[15px] font-semibold text-primary-foreground shadow-sm hover:bg-primary/90 disabled:opacity-50"}>
      {inline && (repeat !== null ? <Repeat size={14} aria-hidden /> : <MessageSquare size={14} aria-hidden />)}
      {repeat !== null ? 'Schedule it' : 'Catch me up'}{!inline && ' →'}
    </button>
  )
  const options = <>
      {repeat !== null && <div className={inline ? "space-y-1" : "mx-5 mt-2.5 rounded-xl border border-primary/30 bg-primary/5 p-3.5 sm:mx-6"}>
        <p className="text-sm"><span className="font-semibold">Repeat this</span><span className="text-muted-foreground"> · say when, any way you like. Your agent sets it up and you can change it by asking.</span></p>
        <input aria-label="When should it repeat" value={repeat} onChange={event => setRepeat(event.target.value)} placeholder={inline ? "Every weekday at 9" : "every weekday at 9 · three times a day · every other day"} className={`${field} mt-2 h-9`} />
      </div>}
      {!inline && !to && <p role="alert" className="px-6 pt-2.5 text-xs text-destructive">{agents.length ? 'Pick which of your agents gets it (below).' : 'Open one of your agents first, then Catch up.'}</p>}
      {!inline && shared && <p className="mx-5 mt-2.5 text-xs text-warning sm:mx-6">This chat is shared{sharedWith ? ` with ${sharedWith}` : ' with the Team'}, so teammates may see this.
        {projectId && <button type="button" onClick={() => setTo(NEW_CHAT)} className="ml-1 font-medium text-primary hover:underline">Use a private chat</button>}</p>}
      {message && <details className={inline ? "text-xs" : "mx-5 mt-2.5 text-xs sm:mx-6"}><summary className="cursor-pointer text-primary">See exactly what your agent gets</summary>
        <p className="mt-1.5 whitespace-pre-wrap rounded-lg bg-muted px-3 py-2">{message}</p></details>}

      <div className={inline ? 'flex flex-wrap items-center gap-2' : 'flex flex-wrap items-center gap-2 px-5 pb-5 pt-4 sm:px-6'}>
        {(!inline || target || to === NEW_CHAT) && destination}
        <button type="button" aria-pressed={repeat !== null} onClick={() => setRepeat(repeat === null ? '' : null)}
          className={`${inline ? "w-full justify-center rounded-lg text-xs" : "rounded-full text-sm"} inline-flex items-center gap-1.5 border px-3 py-1.5 ${repeat !== null ? 'border-primary font-medium text-primary' : 'border-border bg-background hover:bg-muted'}`}><Repeat className="h-4 w-4" aria-hidden="true" />Repeat</button>
        <button type="button" disabled={!ready} onClick={() => go(false)} className="px-2 py-1.5 text-sm text-muted-foreground hover:text-foreground disabled:opacity-50">Edit first</button>
        {!inline && sendButton}
      </div>
  </>
  if (inline) return <div className="team-catch-inline min-w-0 space-y-2 text-xs text-muted-foreground">
      <select aria-label="Since" className="max-w-full cursor-pointer bg-transparent text-foreground" value={since} onChange={e => setSince(e.target.value as typeof since)}>
        {CATCH_UP_SINCE.map(([value,label]) => <option key={value} value={value}>{value === 'since_last' ? 'Since my last catch up' : label.charAt(0).toUpperCase() + label.slice(1)}</option>)}
      </select>
      <div role="radiogroup" aria-label="Catch up on" className="grid grid-cols-[2fr_3fr] gap-1">
        {(['me','others'] as const).map(value => <button key={value} type="button" role="radio" aria-checked={kind === value}
          onClick={() => switchKind(value)} className="rounded-lg border border-border px-1 py-1.5 text-xs font-medium aria-checked:border-primary aria-checked:bg-primary/10 aria-checked:text-primary">
          {value === 'me' ? 'For me' : 'Team activity'}
        </button>)}
      </div>
      {!me && <details className="rounded-lg border border-border px-2 py-1.5">
        <summary className="cursor-pointer text-foreground [overflow-wrap:anywhere]">
          {teamMode ? selectedTeams.map(t => t.name).join(', ') || 'Choose Teams' : whoName}
        </summary>
        <div className="max-h-52 overflow-y-auto">
          <p className="mt-2 font-medium">Teams</p>
          {teamPicker?.(teamMode ? selectedTeams : [], rows => { setWho(''); setSelectedTeams(rows) })}
          {people.length > 0 && <p className="mt-2 border-t border-border pt-2 font-medium">Or choose a teammate</p>}
          {people.map(([id,name]) => <label key={id} className="flex items-center gap-2 py-1.5">
            <input type="radio" name="catch-up-person" checked={who === 'p:'+id} onChange={() => setWho('p:'+id)} />
            {name}
          </label>)}
        </div>
      </details>}
      {otherTeams && shared && <p className="text-warning">This shared chat will see updates from other Teams. <button type="button" className="text-primary" onClick={() => setTo(NEW_CHAT)}>Use private chat</button></p>}
      <div className="space-y-1.5">
        {!target && to !== NEW_CHAT ? destination : sendButton}
        <p className="flex min-w-0 flex-wrap items-center justify-center gap-x-1 text-center">
          {to === NEW_CHAT ? 'New private chat' : !target ? null :
            <span className="max-w-full truncate" title={target.name}>To: {target.name}</span>}
          {shared && !otherTeams && <>
            <span className="text-warning">Shared{sharedWith ? ' with ' + sharedWith : ' chat'}</span>
            <button type="button" className="text-primary hover:underline" onClick={() => setTo(NEW_CHAT)}>Use private chat</button>
          </>}
        </p>
      </div>
      <details className="space-y-2 border-t border-border pt-2">
        <summary className="cursor-pointer font-medium text-foreground">Customize{picked && picked.id !== buttons[0]?.id ? ' · ' + picked.name : ''}{repeat !== null ? ' · Repeat' : ''}</summary>
        <label className="block">Show me
          <select className={selectClass} value={picked?.id || ''} onChange={e => { setButton(e.target.value); setEditing(null) }}>
            {buttons.map(b => <option key={b.id} value={b.id}>{b.name}</option>)}
          </select>
        </label>
        {shortcuts}
        {options}
      </details>
  </div>
  const content = <>

      <div className="flex items-start gap-3 px-5 pb-1 pt-5 sm:px-6">
        <div className="flex-1"><h2 className="text-xl font-semibold tracking-tight">Catch up</h2><p className="text-sm text-muted-foreground">Your agent reads the Team’s work and answers in your chat.</p></div>
        <button type="button" aria-label="Close" onClick={onClose} className="rounded-lg p-1.5 text-muted-foreground hover:bg-muted"><X className="h-4 w-4" /></button>
      </div>

      <div role="radiogroup" aria-label="Catch up on" className="grid gap-2.5 px-5 pt-3 sm:grid-cols-2 sm:px-6">
        {([['me', Sun, 'For me', 'What needs me, what’s blocking me, updates on my work'], ['others', Users, 'What others did', 'A teammate or a whole Team']] as const).map(([value, Icon, title, line]) =>
          <button key={value} type="button" role="radio" aria-checked={kind === value} onClick={() => switchKind(value)}
            className={`flex items-start gap-3 rounded-xl border-[1.5px] p-3.5 text-left transition-colors ${kind === value ? 'border-primary bg-primary/10' : 'border-border bg-muted/40 hover:bg-muted'}`}>
            <span className="grid h-9 w-9 shrink-0 place-items-center rounded-xl bg-primary text-primary-foreground"><Icon className="h-[18px] w-[18px]" aria-hidden="true" /></span>
            <span><span className="block text-[15px] font-semibold">{title}</span><span className="block text-xs text-muted-foreground">{line}</span></span>
          </button>)}
      </div>

      <div className="mx-5 mt-4 rounded-2xl bg-muted/50 px-4 py-3.5 text-base leading-[2.1] tracking-tight sm:mx-6 sm:text-[17px]">
        {me ? <>Show me {askWord} in <Word id="scope" open={open} setOpen={setOpen} value={scope} onPick={setScope}
          label={scope === ALL ? 'all my Teams' : here && scope === here ? 'this Team' : scope}
          options={[...(here ? [{ value: here, label: `this Team (${here})` }] : teams.map(t => ({ value: t.name, label: t.name }))), ...(teams.length > 1 || !here ? [{ value: ALL, label: 'all my Teams' }] : [])]} /> <span className="whitespace-nowrap">since {sinceWord}</span></>
          : <>What did <Word id="who" open={open} setOpen={setOpen} value={who} onPick={setWho} label={whoName || 'pick someone'}
            options={[...people.map(([id, name]) => ({ value: `p:${id}`, label: name.startsWith('Project: ') ? `${name.slice(9)} (online project)` : name })), ...teams.map(t => ({ value: `t:${t.name}`, label: `the ${t.name} Team` }))]} /> do <span className="whitespace-nowrap">since {sinceWord}?</span> Show me {askWord}</>}
      </div>

    {shortcuts}
      <label className="mx-5 mt-3.5 flex items-center gap-2.5 rounded-xl bg-muted/50 px-3.5 sm:mx-6"><MessageSquare className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
        <input aria-label="Anything else" value={extra} onChange={event => setExtra(event.target.value)} placeholder={"Anything else? For example: only the release work"} className="h-10 min-w-0 flex-1 bg-transparent text-sm outline-none" /></label>
      {options}
  </>
  return <div role="dialog" aria-modal="true" aria-label="Catch up" className="fixed inset-0 z-50 grid place-items-end bg-background/70 backdrop-blur-sm sm:place-items-center sm:p-4"
    onMouseDown={event => { if (event.target === event.currentTarget) onClose?.() }} onClick={() => setOpen('')} onKeyDown={event => { if (event.key === 'Escape') { if (open) setOpen(''); else onClose?.() } }}>
    <div className="max-h-[92vh] w-full overflow-y-auto rounded-t-2xl border border-border bg-popover text-popover-foreground shadow-2xl sm:max-w-2xl sm:rounded-2xl">
      {content}
    </div>
  </div>
}
