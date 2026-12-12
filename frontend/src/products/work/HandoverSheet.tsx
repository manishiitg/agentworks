import { useMemo, useState } from 'react'
import { Bot, MessageSquare, X } from 'lucide-react'
import { useChatStore } from '../../stores/useChatStore'
import { fillOwnTabDraft, ownWritableTabs, sendToOwnTab } from '../../utils/agentPurposeDraft'
import { Word } from './CatchUpSheet'
import { openCrewAccess } from './MacSharedAgents'
import { HANDOVER_ASK, HANDOVER_WHAT, HANDOVER_WHEN, handoverPrompt, type HandoverAsk, type HandoverPerson, type HandoverWhat, type HandoverWhen } from './handoverDraft'

const NEW_CHAT = 'new'

/** Hand to a teammate (#7449): one sentence with tappable words. It sends one plain request to the person's own agent,
 * which writes the handover from its chat, sends it to the teammate (Start with my agent / Not now) and follows it. */
export function HandoverSheet({ people, initialPerson, initialNote = '', projectId, tracker, onSent, onClose }: {
  /** Teammates in this Team (not you), from handoverPeople. */
  people: HandoverPerson[]
  /** A teammate (user ID) picked at first, from their row in the Team panel. */
  initialPerson?: string
  projectId: string
  /** The Team's tracker name, when the server knows one. */
  tracker?: string
  /** What they should know at first: a handover handed on from its card says who couldn't take it (#7449). */
  initialNote?: string
  /** Sent (not just drafted): a handover handed on is then taken back from the person who couldn't take it. */
  onSent?: () => void
  onClose: () => void
}) {
  const [open, setOpen] = useState('')
  const [what, setWhat] = useState<HandoverWhat>('chat')
  const [who, setWho] = useState(people.some(p => p.user_id === initialPerson) ? initialPerson || '' : '')
  const [ask, setAsk] = useState<HandoverAsk>('fix')
  const [when, setWhen] = useState<HandoverWhen>('today')
  const [note, setNote] = useState(initialNote)
  const [issue, setIssue] = useState(true)
  const agents = useMemo(() => ownWritableTabs(projectId), [projectId])
  const active = useChatStore(state => state.activeTabId)
  const [picked, setTo] = useState(() => agents.find(tab => tab.tabId === active)?.tabId || agents[0]?.tabId || '')
  // A new private chat has no work to hand over, so it is offered only for a new request.
  const to = what === 'chat' ? (picked === NEW_CHAT ? agents[0]?.tabId || '' : picked) : picked || NEW_CHAT
  const person = people.find(p => p.user_id === who)
  const prompt = person ? handoverPrompt({ what, person, ask, when, note, tracker: issue }) : ''
  const ready = Boolean(person && to)

  const go = (send: boolean) => {
    if (!person) return
    console.info('[TEAM_HANDOVER] event=' + (send ? 'send' : 'draft'), { project: projectId, person: person.user_id, what, ask, when, tracker: issue, note: Boolean(note.trim()), to: to === NEW_CHAT ? 'new_chat' : to === active ? 'open_chat' : 'other_chat' })
    const toast = useChatStore.getState().addToast
    const deliver = (tabId: string) => (send ? sendToOwnTab(tabId, prompt) : fillOwnTabDraft(tabId, prompt)) || toast('Could not reach that chat. Open it and try again.', 'error')
    if (to === NEW_CHAT) {
      let done = false
      window.setTimeout(() => { if (!done) toast('Could not open a new chat here. Pick one of your agents instead.', 'error') }, 8000)
      window.dispatchEvent(new CustomEvent('crew-new-agent', { detail: { projectId, then: () => { done = true; const tab = useChatStore.getState().activeTabId; if (tab) deliver(tab) } } }))
    } else deliver(to)
    if (send) onSent?.()
    onClose()
  }

  const word = (id: string, label: string, value: string, options: readonly (readonly string[])[], pick: (value: string) => void) =>
    <Word id={id} open={open} setOpen={setOpen} label={label} value={value} onPick={pick} options={options.map(([v, l, hint]) => ({ value: v, label: l, hint: hint || undefined }))} />

  return <div role="dialog" aria-modal="true" aria-label="Hand to a teammate" className="fixed inset-0 z-50 grid place-items-end bg-background/70 backdrop-blur-sm sm:place-items-center sm:p-4"
    onMouseDown={event => { if (event.target === event.currentTarget) onClose() }} onClick={() => setOpen('')} onKeyDown={event => { if (event.key === 'Escape') { if (open) setOpen(''); else onClose() } }}>
    <div className="max-h-[92vh] w-full overflow-y-auto rounded-t-2xl border border-border bg-popover text-popover-foreground shadow-2xl sm:max-w-2xl sm:rounded-2xl">
      <div className="flex items-start gap-3 px-5 pb-1 pt-5 sm:px-6">
        <div className="flex-1"><h2 className="text-xl font-semibold tracking-tight">Hand to a teammate</h2><p className="text-sm text-muted-foreground">Your agent writes the handover from this chat and sends it.</p></div>
        <button type="button" aria-label="Close" onClick={onClose} className="rounded-lg p-1.5 text-muted-foreground hover:bg-muted"><X className="h-4 w-4" /></button>
      </div>

      {people.length === 0 ? <div className="mx-5 mb-5 mt-4 rounded-2xl bg-muted/50 px-4 py-3.5 text-sm sm:mx-6">
        <p>Nobody else is in this Team yet. Invite someone first.</p>
        <button type="button" onClick={() => { openCrewAccess(projectId, '', 'team'); onClose() }} className="mt-2 font-medium text-primary hover:underline">Invite to the Team</button>
      </div> : <>
        <div className="mx-5 mt-4 rounded-2xl bg-muted/50 px-4 py-3.5 text-base leading-[2.1] tracking-tight sm:mx-6 sm:text-[17px]">
          Hand {word('what', HANDOVER_WHAT.find(([v]) => v === what)?.[1] || '', what, HANDOVER_WHAT, value => setWhat(value as HandoverWhat))} to{' '}
          <Word id="who" open={open} setOpen={setOpen} value={who} onPick={setWho} label={person?.name || 'pick someone'}
            options={people.map(p => ({ value: p.user_id, label: <span className="block"><span className="block">{p.name}</span>{p.line && <span className="block text-xs text-muted-foreground">{p.line}</span>}</span> }))} />{' '}
          to {word('ask', HANDOVER_ASK.find(([v]) => v === ask)?.[1] || '', ask, HANDOVER_ASK, value => setAsk(value as HandoverAsk))}{' '}
          {word('when', HANDOVER_WHEN.find(([v]) => v === when)?.[1] || '', when, HANDOVER_WHEN, value => setWhen(value as HandoverWhen))}
        </div>

        <label className="mx-5 mt-3.5 flex items-center gap-2.5 rounded-xl bg-muted/50 px-3.5 sm:mx-6"><MessageSquare className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
          <input aria-label="Anything they should know" value={note} onChange={event => setNote(event.target.value)} placeholder="Anything they should know?" className="h-11 flex-1 bg-transparent text-sm outline-none" /></label>
        <label className="mx-5 mt-2.5 flex items-center gap-2 text-sm sm:mx-6">
          <input type="checkbox" checked={issue} onChange={event => setIssue(event.target.checked)} className="h-4 w-4 accent-primary" />
          <span>Also open an issue in the Team’s tracker{tracker ? <span className="text-muted-foreground"> · {tracker}</span> : null}</span>
        </label>
        {!to && <p role="alert" className="px-6 pt-2.5 text-xs text-destructive">Open one of your agents first, then hand the work over.</p>}
        {prompt && <details className="mx-5 mt-2.5 text-xs sm:mx-6"><summary className="cursor-pointer text-primary">See exactly what your agent gets</summary>
          <p className="mt-1.5 whitespace-pre-wrap rounded-lg bg-muted px-3 py-2">{prompt}</p></details>}

        <div className="flex flex-wrap items-center gap-2 px-5 pb-5 pt-4 sm:px-6">
          <label className="inline-flex max-w-full items-center gap-1.5 rounded-full border border-border bg-background py-1 pl-3 pr-1 text-sm"><Bot className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
            <select aria-label="Your agent" value={to} onChange={event => setTo(event.target.value)} className="max-w-[14rem] truncate bg-transparent py-1 pr-1 text-sm outline-none">
              {agents.map(tab => <option key={tab.tabId} value={tab.tabId}>{tab.name}{tab.tabId === active ? ' (open now)' : ''}</option>)}
              {what === 'new' && <option value={NEW_CHAT}>a new private chat</option>}
            </select></label>
          <button type="button" disabled={!ready} onClick={() => go(false)} className="px-2 py-1.5 text-sm text-muted-foreground hover:text-foreground disabled:opacity-50">Edit first</button>
          <button type="button" disabled={!ready} onClick={() => go(true)} className="ml-auto rounded-xl bg-primary px-5 py-2.5 text-[15px] font-semibold text-primary-foreground shadow-sm hover:bg-primary/90 disabled:opacity-50">{person ? `Hand to ${person.name} →` : 'Hand it over →'}</button>
        </div>
      </>}
    </div>
  </div>
}
