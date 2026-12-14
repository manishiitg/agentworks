import { useState } from 'react'
import { Plus, Users, X, Lock } from 'lucide-react'
import { HeaderAgentSharing } from './ShareCrew'
import { Avatar } from '../../components/ui/Avatar'
import { crewPairManage, crewPairRequest, teamError, type TeamPairRequest, type TeamTabAgent, type TeamTabPerson, type TeamTarget } from './teamApi'

type Level = 'view' | 'participate'
const control = 'rounded-md px-2 py-1.5 hover:bg-muted disabled:opacity-50'
const button = 'rounded-lg bg-primary px-3 py-2 font-medium text-primary-foreground disabled:opacity-50'
const permission = 'min-w-0 max-w-[46%] cursor-pointer rounded-md bg-popover py-1.5 text-right text-xs text-muted-foreground hover:text-foreground disabled:opacity-50'
const levels = <><option value="view">View</option><option value="participate">Pair</option></>

// Pairing grants the existing participation level to one named teammate.
export function ChatAccess({ projectId, target, agent, people, requests = [], close, embedded = false }: {
  projectId?: string; target: TeamTarget; agent: TeamTabAgent; people: TeamTabPerson[]; requests?: TeamPairRequest[]; close: () => void; embedded?: boolean
}) {
  const [mode, setMode] = useState<'access' | 'manage' | 'invite'>('access')
  const [query, setQuery] = useState('')
  const [person, setPerson] = useState('')
  const [level, setLevel] = useState<Level>('view')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const grants = agent.chat_access || {}
  const ids = Object.keys(grants)
  // Inside TeamBox (embedded), This chat: Team already owns whole-team viewing, so hide the synthetic '*' view entry.
  const visibleIds = embedded && agent.in_team
    ? ids.filter(id => !(id === '*' && grants['*'] === 'view'))
    : ids
  const members = people.filter(p => !p.you && p.note !== 'invited' && p.user_id !== agent.owner_id)
  const choices = members.filter(p => !grants[p.user_id] && grants['*'] !== 'participate').map(p => p.user_id)
  const valid = person === '*' ? !grants['*'] : choices.includes(person)
  const choose = (id: string) => {
    setMode('invite')
    setError('')
    setPerson(id)
    setLevel(embedded && agent.in_team ? 'participate' : 'view')
  }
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
    {(!embedded || mode !== 'access') && <h2 className="pr-7 text-sm font-semibold">{mode === 'access' ? 'Team' : mode === 'manage' ? 'Manage this chat' : person === '*' ? 'Share with team?' : person ? 'Invite to this chat' : 'Invite someone'}</h2>}
    {mode === 'access' ? <>
      {projectId && <HeaderAgentSharing projectId={projectId} agentKey={agent.key} bare hideShareChoice={embedded} onSetup={close} />}
      <div className="flex items-center justify-between gap-2 border-t border-border pt-2.5">
        <h3 className="font-semibold">{embedded ? (agent.in_team ? 'Pairing' : 'Chat access') : 'This chat'}</h3>
        {embedded ? (
          !!choices.length && <button type="button" disabled={busy} className={control + ' inline-flex items-center gap-1 border border-border'} onClick={() => choose('')}>
            <Plus aria-hidden className="h-3.5 w-3.5" />Invite
          </button>
        ) : (
          <button type="button" className={control+' border border-border'} onClick={() => {setError('');setMode('manage')}}>
            {ids.length ? 'Manage access' : agent.in_team ? 'Invite to pair' : 'Share chat'}
          </button>
        )}
      </div>
      {embedded ? <>
        {visibleIds.length > 0 ? <div className="space-y-1.5">
          {visibleIds.map(id => <div key={id}>
            <div className="flex items-center gap-2">
              {identity(id)}
              {id !== '*' && grants['*'] === 'participate' ? <span className="text-muted-foreground">Pair</span> :
                <select className={permission} aria-label={'Access for '+name(id)} value={grants[id]} disabled={busy}
                  onChange={e => void grant(id, e.target.value as Level)}>{levels}</select>}
              {id !== '*' && <button type="button" disabled={busy} className={control} aria-label={'Remove invite for '+name(id)}
                title="Remove personal invite" onClick={() => void grant(id, 'revoke')}><X aria-hidden className="h-4 w-4" /></button>}
            </div>
            {id !== '*' && grants['*'] === 'participate' && <p className="pl-8 text-[11px] text-muted-foreground">Via Team: Pair</p>}
          </div>)}
        </div> : (
          <p className="text-muted-foreground">{agent.in_team ? 'No one is pairing right now.' : <span className="inline-flex items-center gap-1"><Lock aria-hidden className="h-3 w-3" />Only you can read this chat.</span>}</p>
        )}
        {(agent.can_pair_write || (!agent.in_team && (Boolean(grants['*']) || visibleIds.length > 0))) && (
          <div className="flex flex-wrap items-center justify-between gap-2 pt-0.5">
            {!agent.in_team && grants['*'] && <button type="button" className={control} disabled={busy} onClick={() => void grant('*', 'revoke')}>Stop team access</button>}
            {agent.can_pair_write ? <button type="button" disabled={busy} className={control+' text-destructive'}
              onClick={() => void run(() => crewPairManage(target, {agent_id: agent.id, action: 'stop'}), true)}>Stop pairing</button>
              : !agent.in_team && !!visibleIds.length && <button type="button" className="py-1 text-muted-foreground hover:text-destructive disabled:opacity-50" disabled={busy}
                onClick={() => void grant('*', 'stop_chat', true)}>Stop sharing chat</button>}
          </div>
        )}
      </> : <>
        <div className="space-y-1 break-words text-muted-foreground">
          {!ids.length && (agent.in_team
            ? <p>Teammates can read this chat. Pair to let someone send messages here.</p>
            : <p className="flex items-center gap-1"><Lock aria-hidden className="h-3 w-3" />Only you can read this chat.</p>)}
          {grants['*'] && <p>{grants['*'] === 'participate' ? 'Everyone on the team can pair.' : 'Everyone on the team can view.'}</p>}
          {(['view','participate'] as const).map(value => {
            if (grants['*'] === 'participate' || grants['*'] === value) return null
            const list = ids.filter(id => id !== '*' && grants[id] === value)
            return list.length ? <p key={value}>{value === 'view' ? 'Can view' : 'Can pair'}: {list.slice(0,2).map(name).join(', ')}{list.length > 2 && ` +${list.length-2}`}</p> : null
          })}
        </div>
        {agent.can_pair_write && <button type="button" disabled={busy} className={control+' text-destructive'}
          onClick={() => void run(() => crewPairManage(target, {agent_id: agent.id, action: 'stop'}), true)}>Stop pairing</button>}
      </>}
      {requests.filter(r => r.agent_id === agent.id && r.status === 'pending').map(r =>
        <div key={r.id} className="space-y-2 rounded-lg bg-muted p-2">
          <p><b>{r.requester_name || 'A teammate'}</b> asked to pair in this chat</p>
          {/* Approved mockup (#8179): one click for them, or the whole Team (no time limit); Not now declines. */}
          <div className="flex flex-wrap gap-2">{([['approve', 'Approve'], ['approve_everyone', 'Approve whole Team'], ['decline', 'Not now']] as const).map(([action, label]) =>
            <button key={action} type="button" disabled={busy} className={action === 'approve' ? button : control + ' border border-border'}
              onClick={() => void run(() => crewPairRequest(target,{action, request_id:r.id}))}>{label}</button>)}</div>
        </div>)}
    </> : mode === 'manage' ? <>
      <p className="text-muted-foreground">Access includes the full history and new messages.</p>
      {ids.map(id => <div key={id}>
        <div className="flex items-center gap-2">
          {identity(id)}
          {id !== '*' && grants['*'] === 'participate' ? <span>Pair</span> :
            <select className={permission} aria-label={'Access for '+name(id)} value={grants[id]} disabled={busy}
              onChange={e => void grant(id,e.target.value as Level)}>{levels}</select>}
          {id !== '*' && <button type="button" disabled={busy} className={control} aria-label={'Remove invite for '+name(id)}
            title="Remove personal invite" onClick={() => void grant(id,'revoke')}><X aria-hidden className="h-4 w-4" /></button>}
        </div>
        {id !== '*' && grants['*'] && <p className="pl-8 text-[11px] text-muted-foreground">Via Team: {grants['*'] === 'view' ? 'View' : 'Pair'}</p>}
      </div>)}
      {!!choices.length && <button type="button" className={button+' flex w-full items-center justify-center gap-1'} disabled={busy}
        onClick={() => choose('')}><Plus aria-hidden className="h-4 w-4" />Invite someone</button>}
      <div className="flex flex-wrap items-center justify-between gap-2">
        {grants['*'] ? <button type="button" className={control} disabled={busy} onClick={() => void grant('*','revoke')}>Stop team access</button>
          : <button type="button" className="py-2 text-primary" disabled={busy} onClick={() => choose('*')}>Share chat with team</button>}
        {!!ids.length && <button type="button" className="py-2 text-muted-foreground hover:text-destructive" disabled={busy}
          onClick={() => void grant('*','stop_chat',true)}>Stop sharing chat</button>}
      </div>
      <button type="button" className={control} disabled={busy} onClick={() => {setError('');setMode('access')}}>Back</button>
    </> : <>
      {!person ? <>
        <input autoFocus type="search" aria-label="Search teammates" placeholder="Search teammates…" value={query}
          onChange={e => setQuery(e.target.value)} className="w-full rounded-lg border border-border bg-background px-3 py-2 text-base md:text-sm" />
        <div className="max-h-52 overflow-y-auto">
          {matches.map(id => <button key={id} type="button" aria-label={name(id)} className={control+' flex w-full items-center gap-2'}
            onClick={() => choose(id)}>{identity(id)}</button>)}
          {!matches.length && <p className="p-2 text-muted-foreground">No matches</p>}
        </div>
      </> : <>
        <div className="flex items-center gap-2">
          {identity(person)}
        </div>
        <div role="group" aria-label="Chat permission" className="flex rounded-lg bg-muted p-1">
          {(['view','participate'] as const).map(value => <button type="button" key={value} disabled={busy}
            aria-pressed={level === value} onClick={() => setLevel(value)}
            className="flex-1 rounded-md py-2 font-medium aria-pressed:bg-background aria-pressed:shadow-sm">{value === 'view' ? 'View' : 'Pair'}</button>)}
        </div>
        <p className="text-muted-foreground">{level === 'view' ? 'Can read past and future messages.' : 'Can read the full chat, send messages, answer approvals and stop work until you change access.'}</p>
        {!valid && <p role="status">Access has changed. Go back and choose again.</p>}
      </>}
      <div className="flex items-center justify-between gap-2">
        <button type="button" className={control} disabled={busy} onClick={() => {
          setError('')
          if (person && person !== '*') setPerson('')
          else { setPerson(''); setQuery(''); setMode(embedded ? 'access' : 'manage') }
        }}>Back</button>
        {!!person && <button type="button" disabled={busy || !valid} className={button} onClick={() => void grant(person,level,true)}>
          {busy ? 'Saving…' : person === '*' ? 'Share with everyone' : 'Send invite'}
        </button>}
      </div>
    </>}
    {error && <p role="alert" className="text-destructive">{error}</p>}
  </section>
}
