import { useEffect, useRef, useState } from 'react'
import { teamFailure, teamRequest } from '../../products/work/teamApi'

type Review = {
  name: string; people: string[]; key: string
  items: { id: string; kind: string; name: string; reason?: string }[]
}
const reasons: Record<string, string> = {
  not_project_owner: 'Leave out · Ask an owner to add it',
  personal_sign_in: 'Personal sign-in · stays with you',
  already_available: 'Already in the Team project',
}

export function MoveToTeam({ project, connection, chat, close }: {
  project: string; connection?: string; chat: string; close: () => void
}) {
  const dialog = useRef<HTMLDialogElement>(null)
  const [review, setReview] = useState<Review>()
  const [fresh, setFresh] = useState(false)
  const [add, setAdd] = useState<string[]>([])
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [done, setDone] = useState(false)
  useEffect(() => {
    const node = dialog.current!
    node.showModal()
    const request = new AbortController()
    teamRequest<Review>({ project, connection }, '/move-online-agent', 'POST', { chat }, false, request.signal)
      .then(value => { if (!request.signal.aborted) setReview(value) })
      .catch(e => { if (!request.signal.aborted) setError(teamFailure(e).message) })
    return () => { request.abort(); node.close() }
  }, [project, connection, chat])
  async function move() {
    if (!review || busy) return
    setBusy(true)
    try {
      await teamRequest({ project, connection }, '/move-online-agent', 'POST', { chat, review: review.key, fresh, add })
      setDone(true)
    } catch (e) {
      setError(teamFailure(e).message)
    } finally {
      setBusy(false)
    }
  }
  return <dialog ref={dialog} onCancel={e => busy ? e.preventDefault() : close()} aria-label="Move to Team"
    className="m-auto w-[28rem] max-w-[95vw] rounded-xl border bg-background p-5 text-sm text-foreground shadow-xl backdrop:bg-foreground/20">
    <h2 className="mb-3 text-base font-semibold">{done ? 'Moved to ' + review?.name : 'Move to Team'}</h2>
    {error ? <p role="alert">{error}</p> : !review ? <p>Checking access…</p> : !done && <div className="space-y-3">
      <p>Everyone in <strong>{review.name}</strong> can read and use this agent: {review.people.join(', ')}.</p>
      <p>The agent leaves your space. Its instructions go with it. It will use the Team project’s memory.</p>
      <label className="block"><input type="checkbox" checked={fresh} disabled={busy} onChange={e => setFresh(e.target.checked)} /> Start fresh</label>
      <p className="text-muted-foreground">{fresh ? 'Earlier messages won’t be shared.' : 'Everyone listed above will see the earlier conversation.'}</p>
      {!!review.items.length && <fieldset disabled={busy} className="space-y-2 border-t pt-3">
        <legend>Apps and keys · unchecked items stay out</legend>
        {review.items.map(item => <label key={item.id} className="block break-words">
          <input type="checkbox" disabled={!!item.reason} checked={add.includes(item.id)}
            onChange={e => setAdd(e.target.checked ? [...add, item.id] : add.filter(id => id !== item.id))} /> {item.name}
          <span className="block pl-5 text-xs text-muted-foreground">{item.reason ? reasons[item.reason] ?? 'Leave out' : item.kind === 'mcp' ? 'Add to the Team project' : 'Add a Team copy'}</span>
        </label>)}
      </fieldset>}
    </div>}
    <div className="mt-5 flex justify-end gap-4">
      <button disabled={busy} onClick={close}>{done || error ? 'Close' : 'Cancel'}</button>
      {review && !done && !error && <button className="rounded-md bg-primary px-3 py-2 text-primary-foreground" disabled={busy} onClick={move}>{busy ? 'Moving…' : 'Move to Team'}</button>}
    </div>
  </dialog>
}
