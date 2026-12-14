import { actOnAgentFork } from './agentForkApi'
import { useEffect, useState } from 'react'
import { createPortal } from 'react-dom'
import { teamChanged, teamError, type TeamTabState } from '../../products/work/teamApi'

/**
 * Hand off a chat to a teammate (#7525; approved mockup #8179): one click on a teammate sends them a copy of this chat,
 * with its history, as their own chat; it stays nested under this one. One optional "What should they do?" line goes
 * with it. No Pair is started (Pair is its own action) and no history switch (owner, 14 Dec: "why do we have so many
 * options?").
 */
export function ForkToTeammate({ state, agentId, tab, name, close }: { state: TeamTabState; agentId: string; tab?: string; name: string; close: () => void }) {
  const people = state.view?.people.filter(person => !person.you && person.note !== 'invited') || []
  const [busy, setBusy] = useState('')
  const [sent, setSent] = useState('')
  const [error, setError] = useState('')
  // The server's line when the copy may be missing the latest messages (#8147).
  const [note, setNote] = useState('')
  const [ask, setAsk] = useState('')
  useEffect(() => {
    const escape = (event: KeyboardEvent) => { if (event.key === 'Escape' && !busy) { event.stopPropagation(); close() } }
    document.addEventListener('keydown', escape)
    return () => document.removeEventListener('keydown', escape)
  }, [busy, close])
  async function send(recipient: string, recipientName: string) {
    if (!state.target || busy) return
    setBusy(recipient); setError('')
    try {
      const result = await actOnAgentFork<{ note?: string }>(state.target, 'send', { agent_id: agentId, tab, recipient_id: recipient, ...(ask.trim() ? { note: ask.trim() } : {}) })
      teamChanged()
      setNote(result?.note || '')
      setSent(recipientName)
    } catch (cause) { setError(teamError(cause)) }
    finally { setBusy('') }
  }
  return createPortal(<div className="fixed inset-0 z-[100] flex items-center justify-center bg-background/70 p-4" onClick={() => { if (!busy) close() }}>
    <section role="dialog" aria-modal="true" aria-labelledby="fork-to-title" className="w-full max-w-sm max-h-[calc(100dvh-2rem)] overflow-y-auto space-y-3 rounded-xl border border-border bg-background p-5 shadow-xl" onClick={event => event.stopPropagation()}>
      <h2 id="fork-to-title" className="font-semibold">{sent ? `Sent to ${sent}` : `Hand off ${name}`}</h2>
      {sent ? <>
        <p className="text-sm">They get a copy of this chat, with its history, to continue. Yours stays as it is.</p>
        {note && <p role="alert" className="text-sm text-amber-600 dark:text-amber-400">{note}</p>}
      </> : people.length === 0 ? (
        <p className="text-sm text-muted-foreground">Nobody else is in this project yet. Add a person in the Team panel first.</p>
      ) : <>
        <p className="text-sm text-muted-foreground">They get a copy of this chat, with its history, to continue.</p>
        <label className="block text-xs text-muted-foreground">What should they do? (optional)
          <input value={ask} maxLength={500} disabled={Boolean(busy)} onChange={event => setAsk(event.target.value)} placeholder="e.g. Finish sorting today's reports"
            className="mt-1 w-full rounded-md border border-border bg-background px-2.5 py-1.5 text-base text-foreground md:text-sm" />
        </label>
        <p className="text-[11px] uppercase tracking-wide text-muted-foreground">Click a teammate to send</p>
        <div className="divide-y divide-border rounded-md border border-border">
          {people.map(item => <button key={item.user_id} type="button" disabled={Boolean(busy)} onClick={() => { void send(item.user_id, item.name) }}
            className="flex w-full items-center justify-between px-3 py-2 text-left text-sm hover:bg-muted disabled:opacity-50">
            <span>{item.name}</span><span className="text-xs text-muted-foreground">{busy === item.user_id ? 'Sending…' : 'Send'}</span>
          </button>)}
        </div>
        {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
      </>}
      <div className="flex justify-end"><button type="button" disabled={Boolean(busy)} className="rounded-md px-3 py-2 text-sm hover:bg-muted" onClick={close}>{sent ? 'Done' : 'Cancel'}</button></div>
    </section>
  </div>, document.body)
}
