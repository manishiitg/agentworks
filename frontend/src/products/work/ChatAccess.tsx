import { useState } from 'react'
import { crewPairManage, crewPairRequest, teamError, type TeamPairRequest, type TeamTabAgent, type TeamTabPerson, type TeamTarget } from './teamApi'

type Grant = 'view' | 'participate' | 'revoke'
const control = 'min-w-0 rounded-lg border border-border bg-background px-2 py-1.5 text-xs disabled:opacity-50'
const button = 'rounded-lg bg-primary px-2.5 py-1.5 text-xs font-medium text-primary-foreground disabled:opacity-50'
const levels = <><option value="view">Can view</option><option value="participate">Can participate</option></>

// The owner sees individual grants as well as the Team grant, even if they overlap.
export function ChatAccess({ target, agent, people, requests = [], initialOpen = false }: {
 target: TeamTarget; agent: TeamTabAgent; people: TeamTabPerson[]; requests?: TeamPairRequest[]; initialOpen?: boolean
}) {
 const [adding, setAdding] = useState(initialOpen)
 const [person, setPerson] = useState('')
 const [level, setLevel] = useState<Grant>('view')
 const [busy, setBusy] = useState(false)
 const [error, setError] = useState('')
 const grants = agent.chat_access || {}
 const members = people.filter(p => !p.you && p.note !== 'invited' && p.user_id !== agent.owner_id)
 const name = (id: string) => id === '*' ? 'Everyone on the Team' : members.find(p => p.user_id === id)?.name || 'Former teammate'
 const run = async (save: () => Promise<unknown>) => {
  if (busy) return
  setBusy(true); setError('')
  try { await save(); setPerson(''); setLevel('view'); setAdding(false) }
  catch (e) { setError(teamError(e) || 'Could not save. Try again.') }
  finally { setBusy(false) }
 }
 const grant = (id: string, action: Grant | 'stop_chat') => run(() => crewPairManage(target, {
   agent_id: agent.id || agent.key, action, scope: id === '*' ? 'whole_team' : 'chosen', people: id === '*' ? [] : [id],
 }))
 const ids = Object.keys(grants)
 return <section aria-label="Conversation" className="space-y-2 border-t border-border pt-3 text-xs">
  <div className="flex items-center justify-between gap-2"><strong>Conversation</strong>
   {!adding && <button type="button" className="text-primary" onClick={() => setAdding(true)}>{ids.length ? 'Invite people' : 'Share chat'}</button>}
  </div>
  <p className="text-muted-foreground">{grants['*'] ? 'Team access continues if you remove a personal invite.' : ids.length ? 'Only invited people have access.' : 'Only you can see this conversation.'}</p>
  {requests.filter(r => r.agent_id === agent.id && r.status === 'pending').map(r => <div key={r.id} className="space-y-2 rounded-lg bg-muted p-2">
   <p>{r.requester_name || 'A teammate'} wants to participate.</p>
   <div className="flex gap-2">{(['approve','decline'] as const).map(action => <button key={action} type="button" disabled={busy} className={action === 'approve' ? button : control} onClick={() => void run(() => crewPairRequest(target,{action, request_id:r.id}))}>{action === 'approve' ? 'Allow' : 'Decline'}</button>)}</div>
  </div>)}
  {ids.map(id => <div key={id} className="flex items-center gap-2">
   <span className="min-w-0 flex-1 truncate" title={name(id)}>{name(id)}</span>
   <select className={control} aria-label={'Access for '+name(id)} value={grants[id]} disabled={busy} onChange={e => void grant(id,e.target.value as Grant)}>
    {levels}<option value="revoke">{id === '*' ? 'Stop Team access' : 'Remove invite'}</option>
   </select>
  </div>)}
  {(adding || ids.length > 0 || requests.some(r=>r.agent_id===agent.id)) && <p className="text-muted-foreground">Includes past and future messages. Teammates can ask their own agent about this chat. Participants can direct your agent, answer approvals and stop work in this chat.</p>}
  {adding && <div className="space-y-2">
   <select aria-label="Invite to this chat" className={control+' w-full'} disabled={busy} value={person} onChange={e=>{setPerson(e.target.value);setLevel('view')}}>
    <option value="">Choose a teammate</option>
    {members.filter(p=>!grants[p.user_id]).map(p=><option key={p.user_id} value={p.user_id}>{p.name}</option>)}
    {!grants['*'] && <optgroup label="Team-wide access"><option value="*">Everyone on the Team</option></optgroup>}
   </select>
   <select aria-label="Chat permission" className={control+' w-full'} disabled={busy} value={level} onChange={e=>setLevel(e.target.value as Grant)}>{levels}</select>
   <div className="flex flex-wrap gap-2"><button type="button" disabled={busy || !person} className={button} onClick={()=>void grant(person,level)}>{person==='*'?'Share with everyone':'Invite'}</button>
   <button type="button" disabled={busy} onClick={()=>{setPerson('');setLevel('view');setAdding(false)}}>Cancel</button></div>
  </div>}
  {!!ids.length && <button type="button" className="text-destructive" disabled={busy} onClick={()=>void grant('*','stop_chat')}>Stop sharing this chat</button>}
  {error && <p role="alert" className="text-destructive">{error}</p>}
 </section>
}
