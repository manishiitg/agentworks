import { useMemo, useState } from 'react'
import { X } from 'lucide-react'
import { useChatStore, type ChatTab } from '../../stores/useChatStore'
import { fillOwnTabDraft, ownWritableTabs, sendToOwnTab } from '../../utils/agentPurposeDraft'
import { CATCH_UP_FOCUS, CATCH_UP_SINCE, catchUpPrompt, saveCatchUpChoice, savedCatchUpChoice, type CatchUpChoice } from './catchUpDraft'

export type CatchUpTeam = { name: string; people: { user_id: string; name: string; you?: boolean }[] }

const NEW_CHAT = 'new'
const chip = 'rounded-full border px-3 py-1 text-xs transition-colors'
const chipOn = 'border-transparent bg-primary text-primary-foreground'
const chipOff = 'border-border bg-background hover:bg-muted'

function Chips<T extends string>({ label, options, on, toggle }: { label: string; options: readonly (readonly [T, string])[]; on: (v: T) => boolean; toggle: (v: T) => void }) {
  return <fieldset className="mt-3.5"><legend className="mb-1.5 text-xs font-medium text-muted-foreground">{label}</legend>
    <div className="flex flex-wrap gap-1.5">{options.map(([value, text]) => <button key={value} type="button" aria-pressed={on(value)} onClick={() => toggle(value)} className={`${chip} ${on(value) ? chipOn : chipOff}`}>{text}</button>)}</div>
  </fieldset>
}

/** Catch up (owner, 12 Dec, #7405): a few questions, then one request to the person's own agent, sent or left in its
 * chat box to edit. The agent writes the report in that chat from the Team's search. */
export function CatchUpSheet({ teams, initialTeams, initialPeople, projectId, isShared, sharedWith, onClose }: {
  teams: CatchUpTeam[]
  /** Team names picked at first; all of them when not given. */
  initialTeams?: string[]
  /** People (user IDs) picked at first, for a person's Catch up. */
  initialPeople?: string[]
  /** The project whose agents can receive it; without one, the person's own agents anywhere. */
  projectId?: string
  /** Whether one of the person's agents has a chat teammates can see. */
  isShared?: (tab: ChatTab) => boolean
  sharedWith?: string
  onClose: () => void
}) {
  const saved = useMemo(() => savedCatchUpChoice(), [])
  const [picked, setPicked] = useState<string[]>(() => initialTeams?.length ? initialTeams : teams.map(t => t.name))
  const [people, setPeople] = useState<string[]>(initialPeople || [])
  const [since, setSince] = useState(saved.since)
  const [focus, setFocus] = useState(saved.focus)
  const [extra, setExtra] = useState('')
  const agents = useMemo(() => ownWritableTabs(projectId), [projectId])
  const active = useChatStore(state => state.activeTabId)
  const [to, setTo] = useState(() => agents.find(tab => tab.tabId === active)?.tabId || agents[0]?.tabId || (projectId ? NEW_CHAT : ''))

  const everyone = useMemo(() => {
    const seen = new Map<string, string>()
    for (const t of teams) if (picked.includes(t.name)) for (const p of t.people) if (!p.you && !seen.has(p.user_id)) seen.set(p.user_id, p.name)
    return [...seen]
  }, [teams, picked])
  const chosenPeople = people.filter(id => everyone.some(([u]) => u === id))
  const choice: CatchUpChoice = {
    teams: picked, allTeams: teams.length > 1 && picked.length === teams.length,
    people: everyone.filter(([u]) => chosenPeople.includes(u)).map(([, name]) => name), since, focus, extra,
  }
  const prompt = catchUpPrompt(choice)
  const target = agents.find(tab => tab.tabId === to)
  const shared = Boolean(target && isShared?.(target))
  const toName = to === NEW_CHAT ? 'a new private chat' : target?.name || 'your agent'

  const go = (send: boolean) => {
    saveCatchUpChoice({ since, focus })
    console.info('[TEAM_CATCH_UP] event=' + (send ? 'send' : 'draft'), { project: projectId || 'all', teams: picked.length, people: chosenPeople.length, since, focus, to: to === NEW_CHAT ? 'new_chat' : to === active ? 'open_chat' : 'other_chat', shared_chat: shared })
    const toast = useChatStore.getState().addToast
    const deliver = (tabId: string) => (send ? sendToOwnTab(tabId, prompt) : fillOwnTabDraft(tabId, prompt)) || toast('Could not reach that chat. Open it and try Catch up again.', 'error')
    if (to === NEW_CHAT && projectId) {
      let done = false
      window.setTimeout(() => { if (!done) toast('Could not open a new chat here. Pick one of your agents instead.', 'error') }, 8000)
      window.dispatchEvent(new CustomEvent('crew-new-agent', { detail: { projectId, then: () => { done = true; const tab = useChatStore.getState().activeTabId; if (tab) deliver(tab) } } }))
    } else if (to) deliver(to)
    onClose()
  }

  return <div role="dialog" aria-modal="true" aria-label="Catch up" className="fixed inset-0 z-50 grid place-items-end bg-background/70 backdrop-blur-sm sm:place-items-center sm:p-4" onMouseDown={event => { if (event.target === event.currentTarget) onClose() }} onKeyDown={event => { if (event.key === 'Escape') onClose() }}>
    <div className="max-h-[92vh] w-full overflow-y-auto rounded-t-xl border border-border bg-popover p-4 text-sm text-popover-foreground shadow-xl sm:max-w-md sm:rounded-xl">
      <div className="flex items-center gap-2"><h2 className="flex-1 text-base font-semibold">Catch up</h2>
        <button type="button" aria-label="Close" onClick={onClose} className="rounded p-1 text-muted-foreground hover:bg-muted"><X className="h-4 w-4" /></button></div>
      <p className="text-xs text-muted-foreground">Your agent reads the Team’s shared work and replies in its chat.</p>
      {teams.length > 1 && <Chips label="Which Teams" options={teams.map(t => [t.name, t.name] as const)} on={v => picked.includes(v)} toggle={v => setPicked(picked.includes(v) ? picked.filter(x => x !== v) : [...picked, v])} />}
      {everyone.length > 0 && <Chips label="Who" options={[['', 'Everyone'] as const, ...everyone.map(([id, name]) => [id, name] as const)]}
        on={v => v ? chosenPeople.includes(v) : !chosenPeople.length} toggle={v => setPeople(!v ? [] : chosenPeople.includes(v) ? chosenPeople.filter(x => x !== v) : [...chosenPeople, v])} />}
      <Chips label="Since" options={CATCH_UP_SINCE} on={v => since === v} toggle={setSince} />
      <Chips label="Focus on" options={CATCH_UP_FOCUS} on={v => focus === v} toggle={setFocus} />
      <label className="mt-3.5 block"><span className="mb-1.5 block text-xs font-medium text-muted-foreground">Anything else? (optional)</span>
        <input value={extra} onChange={event => setExtra(event.target.value)} placeholder="For example: only the release" className="h-8 w-full rounded-md border border-border bg-background px-2.5 text-sm" /></label>
      <label className="mt-3.5 block"><span className="mb-1.5 block text-xs font-medium text-muted-foreground">Send to</span>
        <select value={to} onChange={event => setTo(event.target.value)} className="h-8 w-full rounded-md border border-border bg-background px-2 text-sm">
          {agents.map(tab => <option key={tab.tabId} value={tab.tabId}>{tab.name}{tab.tabId === active ? ' (open now)' : ''}{isShared?.(tab) ? ' · chat shared' : ''}</option>)}
          {projectId && <option value={NEW_CHAT}>New private chat</option>}
        </select></label>
      {!to && <p role="alert" className="mt-2 text-xs text-destructive">Open one of your agents first, then Catch up.</p>}
      {shared && <p className="mt-3 rounded-md bg-warning/10 px-3 py-2 text-xs text-warning">This chat is shared{sharedWith ? ` with ${sharedWith}` : ' with the Team'}, so teammates may see your request and the report.
        {projectId && <button type="button" onClick={() => setTo(NEW_CHAT)} className="ml-1 font-medium underline">Use a new private chat</button>}</p>}
      <details className="mt-3"><summary className="cursor-pointer text-xs text-primary">See the message your agent will get</summary>
        <p className="mt-1.5 whitespace-pre-wrap rounded-md bg-muted px-3 py-2 text-xs">{prompt}</p></details>
      <div className="mt-4 flex flex-wrap justify-end gap-2">
        <button type="button" disabled={!to || !picked.length} onClick={() => go(false)} className="rounded-md border border-border px-3 py-1.5 text-sm hover:bg-muted disabled:opacity-50">Edit in chat first</button>
        <button type="button" disabled={!to || !picked.length} onClick={() => go(true)} className="rounded-md bg-primary px-3 py-1.5 text-sm font-medium text-primary-foreground hover:bg-primary/90 disabled:opacity-50">Send to {toName}</button>
      </div>
      <p className="mt-2 text-[11px] text-muted-foreground">Since and Focus are kept for next time.</p>
    </div>
  </div>
}
