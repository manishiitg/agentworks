import { useEffect, useState } from 'react'
import api from '../../services/api'

type Link = { id: string; name: string; email?: string; state: 'linked' | 'waiting' | 'asked' }
type Links = { available?: boolean; links?: Link[] }

const button = 'rounded-md border border-border px-3 py-1.5 text-sm hover:bg-muted disabled:opacity-50'
const primary = 'rounded-md bg-primary px-3 py-1.5 text-sm text-primary-foreground disabled:opacity-50'

/** One person with two accounts: what is on "All my computers" is then used by both (#7107). The server decides what can be linked. */
export default function LinkedAccounts() {
  const [data, setData] = useState<Links>()
  const [account, setAccount] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  useEffect(() => {
    let live = true
    void Promise.resolve(api.get<Links>('/api/account/links', { skipSessionContext: true }))
      .then(response => { if (live) setData(response?.data) })
      .catch(() => { /* No server to link accounts on: nothing to show. */ })
    return () => { live = false }
  }, [])

  const run = async (send: () => Promise<{ data: Links }>) => {
    setBusy(true)
    setError('')
    try {
      setData((await send()).data)
      setAccount('')
    } catch (cause) {
      const body = (cause as { response?: { data?: { error?: string } } }).response?.data
      setError(body?.error || 'That could not be saved. Try again.')
    } finally {
      setBusy(false)
    }
  }
  const path = (link: Link) => `/api/account/links/${encodeURIComponent(link.id)}`
  const remove = (link: Link) => run(() => api.delete<Links>(path(link), { skipSessionContext: true }))

  if (!data?.available) return null
  const links = data.links || []
  return <section aria-label="Your other account" className="max-w-xl space-y-3 rounded-lg border border-border p-4">
    <div>
      <h3 className="text-sm font-semibold">Do you use another account?</h3>
      <p className="mt-1 text-sm text-muted-foreground">Link it to use the same keys, apps and skills: everything set to All my computers, in both accounts. Your chats stay separate.</p>
    </div>
    {links.map(link => <div key={link.id} className="flex flex-wrap items-center gap-2 rounded-md border border-border px-3 py-2 text-sm">
      <div className="min-w-0 flex-1">
        <p className="truncate font-medium">{link.name}{link.email && link.email !== link.name && <span className="ml-2 font-normal text-muted-foreground">{link.email}</span>}</p>
        <p className="text-xs text-muted-foreground">{link.state === 'linked' ? 'Linked' : link.state === 'waiting' ? 'Waiting: sign in with this account and confirm in Settings › Profile' : 'Asks to link with this account. Is it yours too?'}</p>
      </div>
      {link.state === 'asked' && <button type="button" disabled={busy} className={primary} onClick={() => void run(() => api.post<Links>(path(link), {}, { skipSessionContext: true }))}>Yes, link it</button>}
      <button type="button" disabled={busy} className={button} onClick={() => void remove(link)}>{link.state === 'linked' ? 'Unlink' : link.state === 'waiting' ? 'Cancel' : 'Not mine'}</button>
    </div>)}
    <form className="flex flex-wrap gap-2" onSubmit={event => { event.preventDefault(); if (account.trim()) void run(() => api.post<Links>('/api/account/links', { account: account.trim() }, { skipSessionContext: true })) }}>
      <input type="email" aria-label="Your other account’s email" placeholder="Your other account’s email" value={account} disabled={busy} onChange={event => setAccount(event.target.value)} className="h-9 min-w-48 flex-1 rounded-md border border-input bg-background px-3 text-sm" />
      <button type="submit" disabled={busy || !account.trim()} className={primary}>Link my other account</button>
    </form>
    {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
  </section>
}
