import { useState } from 'react'
import { Plus, Users } from 'lucide-react'
import { Avatar } from '../../components/ui/Avatar'
import { crewPairManage, crewPairRequest, teamError, type TeamPairRequest, type TeamTabAgent, type TeamTabPerson, type TeamTarget } from './teamApi'

type Level = 'view' | 'participate'
const control = 'rounded-md px-2 py-1.5 hover:bg-muted disabled:opacity-50'
const button = 'rounded-lg bg-primary px-3 py-2 font-medium text-primary-foreground disabled:opacity-50'
const permission = 'min-w-0 max-w-[46%] cursor-pointer rounded-md bg-popover py-1.5 text-right text-xs text-muted-foreground hover:text-foreground disabled:opacity-50'
const levels = <><option value="view">Can view</option><option value="participate">Can participate</option></>

// Pairing grants the existing participation level to one named teammate.
export function ChatAccess({ target, agent, people, requests = [], close }: {
  target: TeamTarget; agent: TeamTabAgent; people: TeamTabPerson[]; requests?: TeamPairRequest[]; close: () => void
}) {
  const [mode, setMode] = useState<'access' | 'invite' | 'pair'>('access')
  const [query, setQuery] = useState('')
  const [person, setPerson] = useState('')
  const [level, setLevel] = useState<Level>('view')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const grants = agent.chat_access || {}
  const ids = Object.keys(grants)
  const members = people.filter(p => !p.you && p.note !== 'invited' && p.user_id !== agent.owner_id)
  const canPair = (id: string) => grants['*'] !== 'participate' && grants[id] !== 'participate'
  const invitees = members.filter(p => !grants[p.user_id]).map(p => p.user_id)
  if (!grants['*']) invitees.push('*')
  const partners = members.filter(p => canPair(p.user_id)).map(p => p.user_id)
  const choices = mode === 'pair' ? partners : invitees
  const byId = new Map(members.map(p => [p.user_id, p]))
  const name = (id: string) => id === '*' ? 'Everyone on the Team' : byId.get(id)?.name || 'Former teammate'
  const matches = choices.filter(id => name(id).toLowerCase().includes(query.trim().toLowerCase()))
  const identity = (id: string) => <>
    {id === '*' ? <Users aria-hidden className="h-6 w-6 shrink-0 rounded-full bg-muted p-1" /> :
      <Avatar {...byId.get(id)} name={name(id)} connection={target.connection} className="h-6 w-6 shrink-0 text-[10px]" />}
    <span className="min-w-0 flex-1 break-words text-left font-medium">{name(id)}</span>
  </>
  const run = async (save: () => Promise<unknown>, done = false) => {
    if (busy) return
    setBusy(true)
    setError('')
    try { await save(); if (done) close() }
    catch (e) { setError(teamError(e) || 'Could not save. Try again.') }
    finally { setBusy(false) }
  }
  const grant = (id: string, action: Level | 'revoke' | 'stop_chat', done = false) => run(() => crewPairManage(target, {
    agent_id: agent.id || agent.key, action, scope: id === '*' ? 'whole_team' : 'chosen', people: id === '*' ? [] : [id],
  }), done)
  return <section className="space-y-2 text-xs">
    <h2 className="pr-7 text-sm font-semibold">{mode === 'access' ? 'Chat access' : mode === 'pair' ? 'Pair with someone' : person ? 'Invite to this chat' : 'Invite someone'}</h2>
    {mode === 'access' ? <>
      <p className="text-muted-foreground">Includes past and future messages.</p>
      {requests.filter(r => r.agent_id === agent.id && r.status === 'pending').map(r =>
        <div key={r.id} className="space-y-2 rounded-lg bg-muted p-2">
          <p>{r.requester_name || 'A teammate'} wants to pair.</p>
          <div className="flex gap-2">{(['approve','decline'] as const).map(action =>
            <button key={action} type="button" disabled={busy} className={action === 'approve' ? button : control}
              onClick={() => void run(() => crewPairRequest(target,{action, request_id:r.id}))}>{action === 'approve' ? 'Allow' : 'Decline'}</button>)}</div>
        </div>)}
      {!ids.length && <p>Only you have access.</p>}
      {ids.map(id => <div key={id}>
        <div className="flex items-center gap-2">
          {identity(id)}
          <select className={permission} aria-label={'Access for '+name(id)} value={grants[id]} disabled={busy}
            onChange={e => void grant(id,e.target.value as Level | 'revoke')}>
            {levels}<option value="revoke">{id === '*' ? 'Stop Team access' : grants['*'] ? 'Use Team access' : 'Remove invite'}</option>
          </select>
        </div>
        {id !== '*' && grants['*'] && <p className="pl-8 text-[11px] text-muted-foreground">Via Team: {grants['*'] === 'view' ? 'Can view' : 'Can participate'}</p>}
      </div>)}
      <div className="flex flex-wrap items-center justify-between gap-2 border-t border-border pt-3">
        {!!invitees.length && <button type="button" className="inline-flex items-center gap-1 py-1 font-medium text-primary" disabled={busy}
          onClick={() => setMode('invite')}><Plus aria-hidden className="h-4 w-4" />Invite someone</button>}
        {!!partners.length && <button type="button" className={button} disabled={busy} onClick={() => setMode('pair')}>Pair with someone</button>}
      </div>
      {!!ids.length && <button type="button" className="py-1 text-[11px] text-muted-foreground hover:text-destructive" disabled={busy}
        onClick={() => void grant('*','stop_chat',true)}>Stop sharing</button>}
    </> : <>
      {!person ? <>
        <input autoFocus type="search" aria-label="Search teammates" placeholder="Search teammates…" value={query}
          onChange={e => setQuery(e.target.value)} className="w-full rounded-lg border border-border bg-background px-3 py-2 text-base md:text-sm" />
        <div className="max-h-52 overflow-y-auto">
          {matches.map(id => <button key={id} type="button" aria-label={name(id)} className={control+' flex w-full items-center gap-2'+(id === '*' ? ' border-t border-border' : '')}
            onClick={() => { setPerson(id); setLevel(mode === 'pair' ? 'participate' : 'view') }}>{identity(id)}</button>)}
          {!matches.length && <p className="p-2 text-muted-foreground">No matches</p>}
        </div>
      </> : <>
        <div className="flex items-center gap-2">
          {identity(person)}
          <select aria-label="Chat permission" className={permission} disabled={busy} value={level} onChange={e => setLevel(e.target.value as Level)}>{levels}</select>
        </div>
        <p className="text-muted-foreground">{level === 'view' ? 'Can read past and future messages.' : 'Can read the full chat, send messages, answer approvals and stop work until you change access.'}</p>
        {!choices.includes(person) && <p role="status">Access has changed. Go back and choose again.</p>}
      </>}
      <div className="flex items-center justify-between gap-2">
        <button type="button" className={control} disabled={busy} onClick={() => {
          setError('')
          if (person) setPerson('')
          else { setQuery(''); setMode('access') }
        }}>Back</button>
        {!!person && <button type="button" disabled={busy || !choices.includes(person)} className={button} onClick={() => void grant(person,level,true)}>
          {busy ? 'Saving…' : person === '*' ? 'Share with everyone' : mode === 'pair' && level === 'participate' ? 'Allow pairing' : 'Send invite'}
        </button>}
      </div>
    </>}
    {error && <p role="alert" className="text-destructive">{error}</p>}
  </section>
}
