import { useState } from 'react'
import { teamRequest, type TeamTarget } from './teamApi'

type Review = { id: string; name: string; space: 'mine' | 'team'; owner?: string; key?: string; people: string[]; replaces?: string[] }

export function OnlineProjectRow({ target, current }: { target: TeamTarget; current: string }) {
  const [rows, setRows] = useState<Review[]>()
  const [picked, setPicked] = useState<Review>()
  const [busy, setBusy] = useState(false)
  const [notice, setNotice] = useState('')
  async function link(row?: Review) {
    setBusy(true)
    setNotice('')
    try {
      if (row) {
        await teamRequest(target, '/space-link', 'POST', { id: row.id, key: row.key })
        setNotice(row.space === 'team' ? 'Linked to Team.' : 'Linked for you only.')
        setRows(undefined)
      } else {
        setRows(await teamRequest<Review[]>(target, '/space-link', 'POST', {}))
      }
    } catch (err) {
      setRows(undefined)
      setNotice(err instanceof Error ? err.message : 'Could not reach the server. Try again.')
    } finally {
      setPicked(undefined)
      setBusy(false)
    }
  }
  return <section className="my-2 space-y-1 border-t border-border/60 pt-2 text-sm" aria-label="Online project">
    <div className="font-medium">Online project</div>
    {current && <div>Online: {current} (Team project)</div>}
    {!rows && <button type="button" disabled={busy} className="text-primary" onClick={() => void link()}>Link online project…</button>}
    {rows && !picked && (rows.length ? rows.map(row => <div key={row.id}>
      {row.owner ? <span>{row.name} · Ask {row.owner} to link it.</span> :
        <button type="button" className="text-primary" onClick={() => setPicked(row)}>{row.name} · {row.space === 'mine' ? 'Just me' : 'Team'}</button>}
    </div>) : <p>No other eligible online projects.</p>)}
    {picked && <>
      <p>{picked.name} · {picked.space === 'mine' ? 'Only you' : 'Team'}</p>
      {picked.space === 'team' && <p>People who will have access: {picked.people.join(', ')}.</p>}
      {picked.replaces?.length ? <p>Replaces {picked.replaces.join(', ')}. Neither project is deleted.</p> : null}
      <button type="button" disabled={busy} className="mr-3 text-primary" onClick={() => void link(picked)}>Confirm link</button>
    </>}
    {rows && <button type="button" disabled={busy} onClick={() => { setPicked(undefined); setRows(undefined) }}>Cancel</button>}
    {notice && <p role="status">{notice}</p>}
  </section>
}
