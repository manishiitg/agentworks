import { useEffect, useMemo, useState } from 'react'
import { Pencil, Plus, X } from 'lucide-react'
import api from '../../services/api'
import { useChatStore, type ChatTab } from '../../stores/useChatStore'
import { fillOwnTabDraft, ownWritableTabs, sendToOwnTab } from '../../utils/agentPurposeDraft'
import { CATCH_UP_BUILT_IN, CATCH_UP_SINCE, catchUpPrompt, catchUpSchedulePrompt, saveCatchUpChoice, savedCatchUpChoice, type CatchUpButton, type CatchUpKind } from './catchUpDraft'

export type CatchUpTeam = { name: string; people: { user_id: string; name: string; you?: boolean }[] }

const NEW_CHAT = 'new'
const ALL = '*'
const chip = 'rounded-full border px-3 py-1 text-xs transition-colors'
const chipOn = 'border-transparent bg-primary text-primary-foreground'
const chipOff = 'border-border bg-background hover:bg-muted'
const field = 'w-full rounded-md border border-border bg-background px-2.5 text-sm'

function Chip({ on, onClick, children }: { on: boolean; onClick: () => void; children: React.ReactNode }) {
  return <button type="button" aria-pressed={on} onClick={onClick} className={`${chip} ${on ? chipOn : chipOff}`}>{children}</button>
}
function Question({ label, children }: { label: string; children: React.ReactNode }) {
  return <fieldset className="mt-3.5"><legend className="mb-1.5 text-xs font-medium text-muted-foreground">{label}</legend><div className="flex flex-wrap gap-1.5">{children}</div></fieldset>
}

/** Catch up (owner, 12 Dec, #7405): one window with two kinds, For me and What others did. A few questions, then one
 * request to the person's own agent, sent or left in its chat box; the agent writes the report in that chat. The
 * person's own buttons (a name and the prompt for what they want back) are saved on the server and editable here. */
export function CatchUpSheet({ teams, here, initialKind = 'me', initialTeams, initialPeople, projectId, isShared, sharedWith, onClose }: {
  teams: CatchUpTeam[]
  /** The Team Catch up opened from; without one (Teams overview), For me starts on all Teams. */
  here?: string
  initialKind?: CatchUpKind
  /** What others did: Teams picked at first. */
  initialTeams?: string[]
  /** What others did: people (user IDs) picked at first. */
  initialPeople?: string[]
  /** The project whose agents can receive it; without one, the person's own agents anywhere. */
  projectId?: string
  /** Whether teammates can read one of the person's agent chats. */
  isShared?: (tab: ChatTab) => boolean
  sharedWith?: string
  onClose: () => void
}) {
  const [kind, setKind] = useState<CatchUpKind>(initialKind)
  const [mine, setMine] = useState<CatchUpButton[]>([])
  const [failure, setFailure] = useState('')
  const kept = useMemo(() => ({ me: savedCatchUpChoice('me'), others: savedCatchUpChoice('others') }), [])
  const [since, setSince] = useState(kept[initialKind].since)
  const [button, setButton] = useState(kept[initialKind].button || '')
  const [scope, setScope] = useState(here || ALL) // For me: a Team name or all
  const [teamsPicked, setTeamsPicked] = useState<string[]>(initialTeams || [])
  const [people, setPeople] = useState<string[]>(initialPeople || [])
  const [extra, setExtra] = useState('')
  const [repeat, setRepeat] = useState<string | null>(null) // null: once now; text: when, in the person's words
  const [editing, setEditing] = useState<{ id?: string; name: string; prompt: string } | null>(null)
  const agents = useMemo(() => ownWritableTabs(projectId), [projectId])
  const active = useChatStore(state => state.activeTabId)
  const [to, setTo] = useState(() => agents.find(tab => tab.tabId === active)?.tabId || agents[0]?.tabId || (projectId ? NEW_CHAT : ''))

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

  const buttons = [...CATCH_UP_BUILT_IN, ...mine].filter(b => b.kind === kind)
  const picked = buttons.find(b => b.id === button) || buttons[0]
  const everyone = useMemo(() => {
    const seen = new Map<string, string>()
    for (const t of teams) for (const p of t.people) if (!p.you && !seen.has(p.user_id)) seen.set(p.user_id, p.name)
    return [...seen]
  }, [teams])
  const toggle = (list: string[], value: string) => list.includes(value) ? list.filter(x => x !== value) : [...list, value]
  const switchKind = (next: CatchUpKind) => { setKind(next); setSince(kept[next].since); setButton(kept[next].button || ''); setEditing(null) }

  const allTeams = kind === 'me' && scope === ALL && teams.length > 1
  const prompt = picked ? catchUpPrompt({
    kind, since, button: picked, extra, allTeams,
    teams: kind === 'me' ? (scope === ALL ? teams.map(t => t.name) : [scope]) : teamsPicked,
    people: everyone.filter(([id]) => people.includes(id)).map(([, name]) => name),
  }) : ''
  const message = prompt && repeat !== null ? catchUpSchedulePrompt(repeat, prompt) : prompt
  const ready = Boolean(to && picked && (kind === 'me' || teamsPicked.length || people.length))
  const target = agents.find(tab => tab.tabId === to)
  const shared = Boolean(target && isShared?.(target))
  const toName = to === NEW_CHAT ? 'a new private chat' : target?.name || 'your agent'

  const go = (send: boolean) => {
    saveCatchUpChoice(kind, since, picked.id)
    console.info('[TEAM_CATCH_UP] event=' + (send ? 'send' : 'draft'), { project: projectId || 'all', kind, schedule: repeat !== null, button: picked.custom ? 'own' : picked.id, teams: kind === 'me' ? (allTeams ? 'all' : 1) : teamsPicked.length, people: people.length, since, to: to === NEW_CHAT ? 'new_chat' : to === active ? 'open_chat' : 'other_chat', shared_chat: shared })
    const toast = useChatStore.getState().addToast
    const deliver = (tabId: string) => (send ? sendToOwnTab(tabId, message) : fillOwnTabDraft(tabId, message)) || toast('Could not reach that chat. Open it and try Catch up again.', 'error')
    if (to === NEW_CHAT && projectId) {
      let done = false
      window.setTimeout(() => { if (!done) toast('Could not open a new chat here. Pick one of your agents instead.', 'error') }, 8000)
      window.dispatchEvent(new CustomEvent('crew-new-agent', { detail: { projectId, then: () => { done = true; const tab = useChatStore.getState().activeTabId; if (tab) deliver(tab) } } }))
    } else deliver(to)
    onClose()
  }
  const saveEdit = async () => {
    if (!editing) return
    const list = await save({ op: editing.id ? 'change' : 'add', id: editing.id || '', kind, name: editing.name, prompt: editing.prompt })
    if (!list) return
    if (!editing.id) setButton(list.filter(b => b.kind === kind).at(-1)?.id || '')
    setEditing(null)
  }
  const remove = async (id: string) => { if (await save({ op: 'remove', id })) { setButton(''); setEditing(null) } }

  return <div role="dialog" aria-modal="true" aria-label="Catch up" className="fixed inset-0 z-50 grid place-items-end bg-background/70 backdrop-blur-sm sm:place-items-center sm:p-4" onMouseDown={event => { if (event.target === event.currentTarget) onClose() }} onKeyDown={event => { if (event.key === 'Escape') onClose() }}>
    <div className="max-h-[92vh] w-full overflow-y-auto rounded-t-xl border border-border bg-popover p-4 text-sm text-popover-foreground shadow-xl sm:max-w-2xl sm:rounded-xl sm:p-5">
      <div className="flex items-center gap-2"><h2 className="flex-1 text-base font-semibold">Catch up</h2>
        <button type="button" aria-label="Close" onClick={onClose} className="rounded p-1 text-muted-foreground hover:bg-muted"><X className="h-4 w-4" /></button></div>
      <div role="radiogroup" aria-label="Catch up on" className="mt-2 flex rounded-lg bg-muted p-0.5">
        {([['me', 'For me'], ['others', 'What others did']] as const).map(([value, text]) => <button key={value} type="button" role="radio" aria-checked={kind === value} onClick={() => switchKind(value)}
          className={`flex-1 rounded-md px-2 py-1.5 text-sm ${kind === value ? 'bg-background font-medium shadow-sm' : 'text-muted-foreground hover:text-foreground'}`}>{text}</button>)}
      </div>
      <p className="mt-2 text-xs text-muted-foreground">{kind === 'me' ? 'What needs you, what blocks you and updates on your work.' : 'What a person or a Team did, across your Teams.'}</p>

      {kind === 'me' ? teams.length > 0 && <Question label="Which Teams">
        {(here ? [here] : teams.map(t => t.name)).map(name => <Chip key={name} on={scope === name} onClick={() => setScope(name)}>{here ? `This Team (${name})` : name}</Chip>)}
        {(teams.length > 1 || !here) && <Chip on={scope === ALL} onClick={() => setScope(ALL)}>All my Teams</Chip>}
      </Question> : <>
        {everyone.length > 0 && <Question label="People">{everyone.map(([id, name]) => <Chip key={id} on={people.includes(id)} onClick={() => setPeople(toggle(people, id))}>{name}</Chip>)}</Question>}
        <Question label="Or Teams">{teams.map(t => <Chip key={t.name} on={teamsPicked.includes(t.name)} onClick={() => setTeamsPicked(toggle(teamsPicked, t.name))}>{t.name}</Chip>)}</Question>
      </>}

      <Question label="Since">{CATCH_UP_SINCE.map(([value, text]) => <Chip key={value} on={since === value} onClick={() => setSince(value)}>{text}</Chip>)}</Question>
      <Question label="What do you want back">
        {buttons.map(b => <Chip key={b.id} on={picked?.id === b.id} onClick={() => { setButton(b.id); setEditing(null) }}>{b.name}</Chip>)}
        <button type="button" onClick={() => setEditing(editing && !editing.id ? null : { name: '', prompt: '' })} className={`${chip} inline-flex items-center gap-1 border-dashed border-border hover:bg-muted`}><Plus className="h-3 w-3" />Add</button>
      </Question>
      {picked?.custom && !editing && <div className="mt-1.5 flex gap-3 text-xs">
        <button type="button" onClick={() => setEditing({ id: picked.id, name: picked.name, prompt: picked.prompt })} className="inline-flex items-center gap-1 text-primary hover:underline"><Pencil className="h-3 w-3" />Edit “{picked.name}”</button>
        <button type="button" onClick={() => void remove(picked.id)} className="text-muted-foreground hover:text-destructive">Remove</button>
      </div>}
      {editing && <div className="mt-2.5 space-y-2 rounded-md bg-muted p-3">
        <input aria-label="Button name" value={editing.name} maxLength={40} onChange={event => setEditing({ ...editing, name: event.target.value })} placeholder="Button name, for example: Customer promises" className={`${field} h-8`} />
        <textarea aria-label="What should your agent look for" value={editing.prompt} maxLength={600} rows={3} onChange={event => setEditing({ ...editing, prompt: event.target.value })}
          placeholder={kind === 'me' ? 'What should your agent look for? For example: anything we promised customers, to whom and by when' : 'What should your agent tell you? For example: what they shipped and anything left half done'} className={`${field} py-1.5`} />
        <div className="flex items-center gap-2"><span className="flex-1 text-[11px] text-muted-foreground">Yours, in every Team. Your agent can also change these.</span>
          <button type="button" onClick={() => setEditing(null)} className="rounded-md px-2.5 py-1 text-xs hover:bg-background">Cancel</button>
          <button type="button" disabled={!editing.name.trim() || !editing.prompt.trim()} onClick={() => void saveEdit()} className="rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground disabled:opacity-50">Save</button></div>
      </div>}
      {failure && <p role="alert" className="mt-2 text-xs text-destructive">{failure}</p>}

      <label className="mt-3.5 block"><span className="mb-1.5 block text-xs font-medium text-muted-foreground">Anything else? (optional)</span>
        <input value={extra} onChange={event => setExtra(event.target.value)} placeholder="For example: only the release" className={`${field} h-8`} /></label>
      <label className="mt-3.5 flex items-center gap-2 text-sm"><input type="checkbox" checked={repeat !== null} onChange={event => setRepeat(event.target.checked ? '' : null)} />Repeat on a schedule</label>
      {repeat !== null && <div className="mt-1.5 pl-6">
        <input aria-label="When should it repeat" value={repeat} onChange={event => setRepeat(event.target.value)} placeholder="Say it your way: every weekday at 9, three times a day, every other day…" className={`${field} h-8`} />
        <p className="mt-1 text-[11px] text-muted-foreground">Your agent sets up the schedule and sends you this catch up each time. Leave it blank and it asks you. Change or stop it any time by asking your agent.</p>
      </div>}
      <label className="mt-3.5 block"><span className="mb-1.5 block text-xs font-medium text-muted-foreground">Send to</span>
        <select value={to} onChange={event => setTo(event.target.value)} className={`${field} h-8 px-2`}>
          {agents.map(tab => <option key={tab.tabId} value={tab.tabId}>{tab.name}{tab.tabId === active ? ' (open now)' : ''}{isShared?.(tab) ? ' · chat shared' : ''}</option>)}
          {projectId && <option value={NEW_CHAT}>New private chat</option>}
        </select></label>
      {!to && <p role="alert" className="mt-2 text-xs text-destructive">Open one of your agents first, then Catch up.</p>}
      {shared && <p className="mt-3 rounded-md bg-warning/10 px-3 py-2 text-xs text-warning">This chat is shared{sharedWith ? ` with ${sharedWith}` : ' with the Team'}, so teammates may see your request and the report.
        {projectId && <button type="button" onClick={() => setTo(NEW_CHAT)} className="ml-1 font-medium underline">Use a new private chat</button>}</p>}
      {prompt && <details className="mt-3"><summary className="cursor-pointer text-xs text-primary">See the message your agent will get</summary>
        <p className="mt-1.5 whitespace-pre-wrap rounded-md bg-muted px-3 py-2 text-xs">{message}</p></details>}
      <div className="mt-4 flex flex-wrap justify-end gap-2">
        <button type="button" disabled={!ready} onClick={() => go(false)} className="rounded-md border border-border px-3 py-1.5 text-sm hover:bg-muted disabled:opacity-50">Edit in chat first</button>
        <button type="button" disabled={!ready} onClick={() => go(true)} className="rounded-md bg-primary px-3 py-1.5 text-sm font-medium text-primary-foreground hover:bg-primary/90 disabled:opacity-50">{repeat !== null ? `Schedule with ${toName}` : `Send to ${toName}`}</button>
      </div>
    </div>
  </div>
}
