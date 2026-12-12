import { useState } from 'react'
import { crewPairManage, crewPairRequest, teamError, type TeamPairRequest, type TeamTabAgent, type TeamTabPerson, type TeamTarget } from './teamApi'

type Grant = 'view' | 'participate' | 'revoke'
const control = 'min-w-0 rounded-lg border border-border bg-background px-2 py-1.5 text-xs disabled:opacity-50'
const button = 'rounded-lg bg-primary px-2.5 py-1.5 text-xs font-medium text-primary-foreground disabled:opacity-50'
const levels = <><option value="view">Can view</option><option value="participate">Can participate</option></>

// The owner sees individual grants as well as the Team grant, even if they overlap.
export function ChatAccess({ target, agent, people, requests = [], close }: {
 target: TeamTarget; agent: TeamTabAgent; people: TeamTabPerson[]; requests?: TeamPairRequest[]; close: () => void
}) {
 const [person, setPerson] = useState('')
 const [level, setLevel] = useState<Grant>('view')
 const [busy, setBusy] = useState(false)
 const [error, setError] = useState('')
 const grants = agent.chat_access || {}
 const members = people.filter(p => !p.you && p.note !== 'invited' && p.user_id !== agent.owner_id)
 const name = (id: string) => id === '*' ? 'Everyone on the Team' : members.find(p => p.user_id === id)?.name || 'Former teammate'
 const run = async (save: () => Promise<unknown>, done = false) => {
  if (busy) return
  setBusy(true); setError('')
  try { await save(); setPerson(''); setLevel('view'); if (done) close() }
  catch (e) { setError(teamError(e) || 'Could not save. Try again.') }
  finally { setBusy(false) }
 }
 const grant = (id: string, action: Grant | 'stop_chat', done = false) => run(() => crewPairManage(target, {
   agent_id: agent.id || agent.key, action, scope: id === '*' ? 'whole_team' : 'chosen', people: id === '*' ? [] : [id],
 }), done)
 const ids = Object.keys(grants)
 const available = members.filter(p => !grants[p.user_id])
 return <section aria-label="Conversation" className="space-y-3 text-xs">
  <p className="text-muted-foreground">Includes the full chat history and new messages.</p>
  {requests.filter(r => r.agent_id === agent.id && r.status === 'pending').map(r => <div key={r.id} className="space-y-2 rounded-lg bg-muted p-2">
   <p>{r.requester_name || 'A teammate'} wants to participate.</p>
   <div className="flex gap-2">{(['approve','decline'] as const).map(action => <button key={action} type="button" disabled={busy} className={action === 'approve' ? button : control} onClick={() => void run(() => crewPairRequest(target,{action, request_id:r.id}))}>{action === 'approve' ? 'Allow' : 'Decline'}</button>)}</div>
  </div>)}
  {(available.length > 0 || !grants['*']) && <>
   <div className="flex flex-wrap gap-2">
    <select aria-label="Invite to this chat" className={control+' flex-1 basis-44'} disabled={busy} value={person} onChange={e=>{setPerson(e.target.value);setLevel('view')}}>
     <option value="">Choose a teammate…</option>
     {available.map(p=><option key={p.user_id} value={p.user_id}>{p.name}</option>)}
     {!grants['*'] && <optgroup label="Team-wide access"><option value="*">Everyone on the Team</option></optgroup>}
    </select>
    <select aria-label="Chat permission" className={control} disabled={busy} value={level} onChange={e=>setLevel(e.target.value as Grant)}>{levels}</select>
   </div>
   <p className="break-words text-muted-foreground">{person ? name(person) : 'Invitees'} {level === 'view' ? 'can read and ask their own agent privately.' : 'can send messages, answer approvals and stop work in your chat.'}</p>
   <button type="button" disabled={busy || !person} className={button+' w-full'} onClick={()=>void grant(person,level,true)}>{person==='*'?'Share with everyone':'Send invite'}</button>
  </>}
  <h3 className="border-b border-border pb-2 font-semibold">Who has access</h3>
  <div className="flex justify-between"><span>You</span><span className="text-muted-foreground">Owner</span></div>
  {ids.map(id => <div key={id} className="flex items-center gap-2">
   <span className="min-w-0 flex-1 truncate" title={name(id)}>{name(id)}</span>
   <select className={control} aria-label={'Access for '+name(id)} value={grants[id]} disabled={busy} onChange={e => void grant(id,e.target.value as Grant)}>
    {levels}<option value="revoke">{id === '*' ? 'Stop Team access' : 'Remove invite'}</option>
   </select>
  </div>)}
  {grants['*'] && <p className="text-muted-foreground">Team access continues if you remove a personal invite. The higher permission applies.</p>}
  {error && <p role="alert" className="text-destructive">{error}</p>}
  <div className="flex items-center justify-between">
   {!ids.length ? <span className="text-muted-foreground">Only you so far</span> :
    <button type="button" className="text-destructive" disabled={busy} onClick={()=>void grant('*','stop_chat',true)}>Stop sharing</button>}
   <button type="button" className={control} onClick={close}>Done</button>
  </div>
 </section>
}
