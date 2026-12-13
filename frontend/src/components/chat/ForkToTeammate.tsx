import { actOnAgentFork } from './agentForkApi'
import { useEffect, useState } from 'react'
import { createPortal } from 'react-dom'
import { teamChanged, teamError, type TeamTabState } from '../../products/work/teamApi'

/**
 * Fork a chat to a teammate (#7525): sends the conversation snapshot, makes the recipient the owner of the new chat,
 * auto-pairs the sender on accept (recipient can stop pairing anytime), and keeps a quiet parent link under this chat.
 */
export function ForkToTeammate({ state, agentId, name, close }: { state: TeamTabState; agentId: string; name: string; close: () => void }) {
  const people = state.view?.people.filter(person => !person.you && person.note !== 'invited') || []
  const [recipient, setRecipient] = useState('')
  const [note, setNote] = useState('')
  const [noteOnly, setNoteOnly] = useState(false)
  const [busy, setBusy] = useState(false)
  const [sent, setSent] = useState(false)
  const [error, setError] = useState('')
  useEffect(() => {
    const escape = (event: KeyboardEvent) => { if (event.key === 'Escape' && !busy) { event.stopPropagation(); close() } }
    document.addEventListener('keydown', escape)
    return () => document.removeEventListener('keydown', escape)
  }, [busy, close])
  const person = people.find(item => item.user_id === recipient)
  const trimmedNote = note.trim()
  const canSend = Boolean(person && !busy && (!noteOnly || trimmedNote))
  async function send() {
    if (!state.target || !person || !canSend) return
    setBusy(true); setError('')
    try {
      await actOnAgentFork(state.target, 'send', {
        agent_id: agentId,
        recipient_id: person.user_id,
        pair_with_sender: true,
        ...(noteOnly ? { note_only: true } : {}),
        note: trimmedNote || undefined,
      })
      teamChanged()
      setSent(true)
    } catch (cause) { setError(teamError(cause)) }
    finally { setBusy(false) }
  }
  return createPortal(<div className="fixed inset-0 z-[100] flex items-center justify-center bg-background/70 p-4" onClick={() => { if (!busy) close() }}>
    <section role="dialog" aria-modal="true" aria-labelledby="fork-to-title" className="w-full max-w-md max-h-[calc(100dvh-2rem)] overflow-y-auto space-y-4 rounded-xl border border-border bg-background p-5 shadow-xl" onClick={event => event.stopPropagation()}>
      <h2 id="fork-to-title" className="font-semibold">{sent ? 'Fork sent' : `Fork ${name} to a teammate`}</h2>
      {sent ? <p className="text-sm">{person?.name} can open this fork as their own chat. You'll be paired automatically once they open it, and it will stay nested under {name}.</p> : people.length === 0 ? (
        <p className="text-sm text-muted-foreground">No teammates have joined this project's Team yet. Invite someone first, then you can fork chats to them.</p>
      ) : <>
        <label className="block space-y-1 text-sm"><span>Teammate in this project</span><select aria-label="Teammate in this project" className="w-full rounded-md border border-border bg-background p-2" value={recipient} onChange={event => setRecipient(event.target.value)} disabled={busy}>
          <option value="">Choose a teammate</option>
          {people.map(item => <option key={item.user_id} value={item.user_id}>{item.name}</option>)}
        </select></label>
        <label className="block space-y-1 text-sm"><span>{noteOnly ? 'Note' : 'First note'} <span className="text-xs text-muted-foreground">{noteOnly ? '(required)' : '(optional)'}</span></span>
          <textarea rows={noteOnly ? 3 : 2} maxLength={280} placeholder={noteOnly ? 'What should they pick up or work on…' : 'Anything they should start from…'} className="w-full resize-none rounded-md border border-border bg-background p-2 text-sm" value={note} onChange={event => setNote(event.target.value)} disabled={busy} />
        </label>
        <label className="flex items-center gap-2 text-xs text-muted-foreground">
          <input type="checkbox" checked={noteOnly} onChange={event => setNoteOnly(event.target.checked)} disabled={busy} className="h-3.5 w-3.5 rounded border-border accent-primary" />
          <span>Skip chat history (start fresh with note only)</span>
        </label>
        {person && <p className="text-xs text-muted-foreground">{noteOnly ? `Starts a fresh chat for ${person.name} with only your note — no earlier chat history. ` : ''}{person.name} owns the forked chat and can stop pairing anytime. You stay paired so you can read and help, and it stays nested under this chat. Files, memory and logins stay yours.</p>}
        {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
      </>}
      <div className="flex justify-end gap-2"><button type="button" disabled={busy} className="rounded-md px-3 py-2 text-sm hover:bg-muted" onClick={close}>{sent ? 'Done' : 'Cancel'}</button>
        {!sent && people.length > 0 && <button type="button" disabled={!canSend} className="rounded-md bg-primary px-3 py-2 text-sm text-primary-foreground disabled:opacity-50" onClick={() => { void send() }}>{busy ? 'Sending fork…' : 'Send fork'}</button>}
      </div>
    </section>
  </div>, document.body)
}
