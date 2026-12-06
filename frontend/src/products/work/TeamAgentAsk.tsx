import { randomUUID } from '../../utils/randomUUID'
import { useCallback, useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { ArrowUp, Copy, Loader2, Lock, Square, WifiOff } from 'lucide-react'
import { openAppProduct } from '../../utils/appNavigation'
import { Button } from '../../components/ui/Button'
import { ChatComposerArea, ChatComposerAttachmentTiles, ChatComposerBand, ChatComposerControls, ChatComposerForm, ChatComposerTextarea, resizeChatComposerTextarea } from '../../components/chat/ChatComposer'
import { ComposerAttachButton } from '../../components/chat/ComposerActionsMenu'
import { getClipboardImageFiles } from '../../components/clipboardImages'
import { CodingCliIcon } from '../../components/chat/CodingCliIcon'
import { TodoBar } from '../../components/chat/TodoBar'
import { MarkdownRenderer } from '../../components/ui/MarkdownRenderer'
import { cn } from '../../lib/utils'
import { copyToClipboard } from '../../utils/textUtils'
import axios from 'axios'
import api, { getAuthToken, getDesktopApiBaseUrl } from '../../services/api'
import type { PollingEvent } from '../../services/api-types'
import { useAuthStore } from '../../stores/useAuthStore'
import { useChatStore } from '../../stores/useChatStore'
import { captureChatIdentity, isChatIdentityCurrent } from '../../utils/chatIdentity'
import { createUserMessageEvent, withoutOptimisticUserMessage } from '../../utils/chatSubmitHelpers'
import { clientMessageEventId } from '../../utils/clientMessageIdentity'
import { crewPairCancelQueued, crewPairManage, crewPairQueue, crewPairSend, teamFailure, type PairQueuedMessage, type TeamTarget, type WorkContext } from './teamApi'
import { CATCH_ME_UP_EVENT, TeammateBoxActions, TeammateComposerActions, useTeammateChatIdentity } from './TeammateChatIdentity'
import { formatWorkContextSummary } from './WorkContextChip'
import { QuickAnswerHistory, QuickAnswerPanel, keepQuickAnswerOpen, openQuickAnswer, quickAnswers, saveQuickAnswer, type QuickAnswerItem } from './QuickAnswerPanel'
import { TID } from '../../testids'

type Reply = { message_id:string; message:string; sender?:string; files?:string[] }
/** What the teammate's agent runs, as its Team row says; shown, never changeable (it is their agent). */
export type AskAgentRuntime = { cli?:string; engine?:string; model_id?:string; reasoning_effort?:string }
type StopResult = { stopped?:boolean; line?:string }
type Mail = { message_id?:string; inbox_id?:string; delivery?:string; messages?:Reply[]; next_cursor?:number } & StopResult
/** The server's refusal as it sent it: code offline_choice carries line and readable for the Ask box (#3194). */
type MailRefusal = { code?:string; message?:string; line?:string; readable?:boolean }
export class TeamAgentMailError extends Error {
  readonly refusal:MailRefusal
  constructor(refusal:MailRefusal) { super(refusal.message||'Could not reach this agent.'); this.refusal=refusal }
}
/** The same AgentBridge calls as an external person, never a turn in the watched native session. */
export async function teamAgentMail(target: TeamTarget, args: Record<string,unknown>): Promise<Mail> {
  const body={name:'messages',arguments:args}
  if (!target.connection) {
    try { return (await api.post<Mail>('/api/external/v1/call',body,{skipSessionContext:true})).data }
    catch(cause){ const refusal=axios.isAxiosError(cause)?cause.response?.data?.error:undefined; if(refusal)throw new TeamAgentMailError(refusal); throw cause }
  }
  const response=await fetch(`${getDesktopApiBaseUrl()}/api/connections/${encodeURIComponent(target.connection)}/api/external/v1/call`,{method:'POST',headers:{Authorization:`Bearer ${getAuthToken()||''}`,'Content-Type':'application/json'},body:JSON.stringify(body)})
  const data=await response.json()
  if(!response.ok) throw new TeamAgentMailError(data?.error||{})
  return data as Mail
}

const fileBase64=(file:File)=>new Promise<string>((resolve,reject)=>{const reader=new FileReader();reader.onload=()=>resolve(String(reader.result).split(',')[1]||'');reader.onerror=()=>reject(new Error(`${file.name} could not be read.`));reader.readAsDataURL(file)})

/** One AgentBridge ask thread to an admitted address over the Team's saved connection; never a navigation or a turn in someone's own chat. */
// answersAbove: the agent's live chat is shown above this box and already has the answer, so the box lists nothing twice.
// thread: which conversation the box is in (who is asked); changing it starts a new one but keeps what you typed.
// wrap: the words actually sent (Quick answer sends your question inside an instruction to your own agent).
// copy: nothing is sent; the button copies copy(text) for the person to paste into an agent of their own.
// onSent: every send starts its own conversation and its answer is shown by the caller (Quick answer's panel, in above).
// prefill: words put in the box (Quick answer's "Ask <agent> this"); n changes each time.
export function AgentAskThread({target,address,label,scope,thread='',enabled,sender,agent,children,answersAbove=false,top,chip,beforeSend,placeholder,wrap,onQuick,note,copy,onSent,above,prefill}:{target?:TeamTarget;address?:string;label:string;scope:string;thread?:string;enabled:boolean;sender?:string;agent?:AskAgentRuntime;children?:ReactNode;answersAbove?:boolean;top?:ReactNode;chip?:ReactNode;beforeSend?:ReactNode;placeholder?:string;wrap?:(text:string)=>string;onQuick?:()=>void;note?:string;copy?:(text:string)=>string;onSent?:(inbox:string,text:string,message?:string)=>void;above?:ReactNode;prefill?:{text:string;n:number}}) {
 const [threadScope,setThreadScope]=useState(scope)
 const [draft,setDraft]=useState(''),[error,setError]=useState(''),[status,setStatus]=useState(''),[busy,setBusy]=useState(false)
 const [replies,setReplies]=useState<Reply[]>([]),[inbox,setInbox]=useState('')
 // The server's offline choice for this draft (#3194): nothing was sent; Wait sends it again for the real agent.
 const [offline,setOffline]=useState<MailRefusal|null>(null)
 // Files in the box, sent with the ask; the ask still running (its Stop), cleared when the agent answers or it stops.
 const [files,setFiles]=useState<File[]>([]),[dragging,setDragging]=useState(false),[running,setRunning]=useState<{inbox:string;message:string}|null>(null),[stopping,setStopping]=useState(false)
 const picker=useRef<HTMLInputElement>(null)
 const cursor=useRef(0)
 const currentScope=useRef(scope);currentScope.current=scope
 useEffect(()=>{setThreadScope(scope);setDraft('');setInbox('');setReplies([]);setError('');setStatus('');setBusy(false);setOffline(null);setFiles([]);setRunning(null);cursor.current=0},[scope])
 const firstThread=useRef(true)
 useEffect(()=>{if(firstThread.current){firstThread.current=false;return}setInbox('');setReplies([]);setError('');setStatus('');setOffline(null);setRunning(null);cursor.current=0},[thread])
 useEffect(()=>{
  if(!enabled||!inbox||!address||!target) return
  const identity=captureChatIdentity()
  let active=true,reading=false
  const read=async()=>{
   if(reading) return
   reading=true
   try {
    const data=await teamAgentMail(target,{action:'read',inbox_id:inbox,after:cursor.current,limit:30})
    if(!active||!isChatIdentityCurrent(identity))return
    cursor.current=data.next_cursor||cursor.current
    const fresh=(data.messages||[])
    if(fresh.length){setRunning(null);setStatus(answersAbove?'Answered in its chat above.':'')}
    setReplies(old=>[...old,...fresh.filter(row=>!old.some(item=>item.message_id===row.message_id))]);setError('')
   }catch(cause){if(active&&isChatIdentityCurrent(identity)){setError(cause instanceof Error?cause.message:'Could not read replies.')}}
   finally{reading=false}
  }
  void read(); const timer=window.setInterval(()=>{if(!document.hidden)void read()},5000)
  return()=>{active=false;window.clearInterval(timer)}
 },[scope,inbox,enabled]) // eslint-disable-line react-hooks/exhaustive-deps
 const admitted=enabled&&!!address&&!!target
 const box=useRef<HTMLTextAreaElement>(null),list=useRef<HTMLDivElement>(null)
 const value=threadScope===scope?draft:''
 useLayoutEffect(()=>{if(box.current)resizeChatComposerTextarea(box.current,true)},[value])
 useEffect(()=>{if(prefill?.text){setThreadScope(scope);setDraft(prefill.text);box.current?.focus()}},[prefill?.n]) // eslint-disable-line react-hooks/exhaustive-deps
 useEffect(()=>{list.current?.scrollTo({top:list.current.scrollHeight})},[replies.length])
 const copyOut=async()=>{
  if(!copy)return
  setError('');setOffline(null)
  if(await copyToClipboard(copy(draft.trim()))){setDraft('');setStatus('Copied. Paste it into your agent\'s chat (Claude Code, Codex or another agent connected to AgentWorks). The answers come back there.')}
  else setError('Could not copy. Try again.')
 }
 const send=async(wait=false)=>{
  if(!admitted||busy||running||(!draft.trim()&&!files.length)||!target||!address)return
  const identity=captureChatIdentity(),sendScope=scope,text=draft.trim(),sending=files
  setBusy(true);setError('');setOffline(null)
  try{
   const attachments=await Promise.all(sending.map(async file=>({file_name:file.name,file_base64:await fileBase64(file)})))
   const data=await teamAgentMail(target,{action:'ask',...(inbox?{inbox_id:inbox}:{target:address}),message:wrap?wrap(text):text,submission_id:randomUUID(),...(attachments.length?{attachments}:{}),...(wait?{offline:'wait'}:{})})
   if(!isChatIdentityCurrent(identity)||currentScope.current!==sendScope)return
   if(!data.inbox_id)throw new Error('No conversation receipt was returned. Check delivery before sending again.')
   if(onSent){onSent(data.inbox_id,text,data.message_id);setDraft('');setFiles([]);setStatus('');return}
   const id=data.message_id||randomUUID()
   setInbox(data.inbox_id);setReplies(old=>[...old,{message_id:id,sender:'You',message:text,files:sending.map(file=>file.name)}]);setDraft('');setFiles([]);if(data.message_id)setRunning({inbox:data.inbox_id,message:data.message_id})
   setStatus(wait?'Sent. It answers here when it is back online.':data.delivery==='delivered'?'Delivered.':`Sent; waiting for delivery. ${answersAbove?'Its answer shows in its chat above.':'Replies appear here.'}`)
  }catch(cause){if(isChatIdentityCurrent(identity)&&currentScope.current===sendScope){
   if(cause instanceof TeamAgentMailError&&cause.refusal.code==='offline_choice')setOffline(cause.refusal)
   else setError(cause instanceof Error?cause.message:'Could not send this message.')
  }}
  finally{if(isChatIdentityCurrent(identity)&&currentScope.current===sendScope){setBusy(false);box.current?.focus()}}
 }
 const stop=async()=>{
  if(!running||!target||stopping)return
  const identity=captureChatIdentity(),sendScope=scope
  setStopping(true);setError('')
  try{
   const out=await teamAgentMail(target,{action:'stop',inbox_id:running.inbox,message_id:running.message})
   if(!isChatIdentityCurrent(identity)||currentScope.current!==sendScope)return
   setRunning(null);setStatus(out.line||'You stopped your ask.')
  }catch(cause){if(isChatIdentityCurrent(identity)&&currentScope.current===sendScope)setError(cause instanceof Error?cause.message:'Could not stop your ask. Try again.')}
  finally{if(isChatIdentityCurrent(identity)&&currentScope.current===sendScope)setStopping(false)}
 }
 const addFiles=(more:File[])=>{if(more.length){setFiles(old=>[...old,...more]);setError('')}}
 const runtime=[agent?.cli||agent?.engine,agent?.model_id,agent?.reasoning_effort].filter(Boolean).join(' · ')
 const canSend=copy?!!address:admitted&&!busy&&(!!draft.trim()||files.length>0)
 const shown=!answersAbove&&admitted&&threadScope===scope&&replies.length>0
 return <section aria-label="Ask this agent" className={note?'relative flex min-h-0 flex-1 flex-col':'relative shrink-0'}
  onDragOver={event=>{if(admitted&&!running&&event.dataTransfer?.types?.includes('Files')){event.preventDefault();setDragging(true)}}}
  onDragLeave={event=>{if(!event.currentTarget.contains(event.relatedTarget as Node))setDragging(false)}}
  onDrop={event=>{if(!event.dataTransfer?.files?.length)return;event.preventDefault();setDragging(false);if(admitted&&!running)addFiles(Array.from(event.dataTransfer.files))}}>
  {dragging&&<div aria-hidden="true" className="pointer-events-none absolute inset-0 z-10 grid place-items-center rounded-xl border-2 border-dashed border-primary bg-primary/10 text-sm font-medium text-primary">Drop files to add them to your ask</div>}
  {note?<div ref={list} className="min-h-0 flex-1 overflow-y-auto px-4 py-3 text-sm">{shown?<div className="space-y-2"><p role="note" className="pb-1 text-center text-xs text-muted-foreground">{note}</p>{replies.map(row=>{
   const mine=row.sender==='You'
   return <div key={row.message_id} data-testid={!mine ? TID.TEAM_ASK_ANSWER : undefined} data-status={!mine ? 'done' : undefined} className={cn('flex',mine?'justify-end':'justify-start')}>
    <div className={cn('max-w-[85%] min-w-0 break-words rounded-2xl px-3 py-2',mine?'bg-primary/10':'bg-muted')}>
     {!mine&&<p className="mb-0.5 text-xs font-medium text-muted-foreground">{row.sender||sender}</p>}
     {mine?<>{row.message&&<p className="whitespace-pre-wrap">{row.message}</p>}{!!row.files?.length&&<p className="mt-1 flex flex-wrap gap-1">{row.files.map((name,index)=><span key={index} className="rounded-md border border-border bg-background px-1.5 py-0.5 text-xs">📎 {name}</span>)}</p>}</>:<MarkdownRenderer content={row.message} untrustedContent disablePathLinking copyableCode />}
    </div>
   </div>})}</div>:<p role="note" className="flex h-full items-center justify-center px-2 text-center text-muted-foreground">{note}</p>}</div>
  :shown&&<div ref={list} className="max-h-72 space-y-2 overflow-y-auto border-t border-border px-4 py-3 text-sm">{replies.map(row=>{
   const mine=row.sender==='You'
   return <div key={row.message_id} data-testid={!mine ? TID.TEAM_ASK_ANSWER : undefined} data-status={!mine ? 'done' : undefined} className={cn('flex',mine?'justify-end':'justify-start')}>
    <div className={cn('max-w-[85%] min-w-0 break-words rounded-2xl px-3 py-2',mine?'bg-primary/10':'bg-muted')}>
     {!mine&&<p className="mb-0.5 text-xs font-medium text-muted-foreground">{row.sender||sender}</p>}
     {mine?<>{row.message&&<p className="whitespace-pre-wrap">{row.message}</p>}{!!row.files?.length&&<p className="mt-1 flex flex-wrap gap-1">{row.files.map((name,index)=><span key={index} className="rounded-md border border-border bg-background px-1.5 py-0.5 text-xs">📎 {name}</span>)}</p>}</>:<MarkdownRenderer content={row.message} untrustedContent disablePathLinking copyableCode />}
    </div>
   </div>})}</div>}
  {above}
  <ChatComposerBand product className="border-t-0 shadow-none">
   <ChatComposerArea product className="px-3">
    {error&&<p role="alert" className="mb-1 px-1 text-xs text-destructive">{error}</p>}
    {status&&!error&&!offline&&<p role="status" className="mb-1 px-1 text-xs text-muted-foreground">{status}</p>}
    {offline&&<div role="alert" className="mb-1 flex flex-wrap items-center gap-x-2 gap-y-1 px-1 text-xs text-muted-foreground">
     <span className="min-w-0">{offline.line}{offline.readable?' Its earlier conversation may already have the answer.':''}</span>
     <Button type="button" variant="outline" size="xs" disabled={busy||(!draft.trim()&&!files.length)} onClick={()=>void send(true)}>Send when it's back</Button>
     {onQuick&&offline.readable&&<Button type="button" variant="outline" size="xs" onClick={()=>{setOffline(null);onQuick()}}>Quick answer now</Button>}
    </div>}
    {top}
    <ChatComposerForm product onSubmit={event=>{event.preventDefault();if(copy)void copyOut();else if(running)void stop();else void send()}}>
     {files.length>0&&<ChatComposerAttachmentTiles files={files} onRemove={index=>setFiles(old=>old.filter((_,at)=>at!==index))}/>}
     <ChatComposerTextarea product data-testid={TID.TEAM_ASK_INPUT} name="team-ask-input" className="!min-h-[52px]" ref={box} aria-label={label} placeholder={placeholder||`${label}…`} value={value} disabled={copy?!address:!admitted||busy}
      onChange={event=>{setDraft(event.target.value);if(offline)setOffline(null)}}
      onPaste={event=>{const images=getClipboardImageFiles(event.clipboardData);if(images.length&&admitted){event.preventDefault();addFiles(images)}}}
      onKeyDown={event=>{if(event.key==='Enter'&&!event.shiftKey&&!event.nativeEvent.isComposing){event.preventDefault();if(copy)void copyOut();else if(!running)void send()}}}/>
     <ChatComposerControls>
      <span className="flex min-w-0 max-w-full flex-wrap items-center gap-1">
       {!copy&&<ComposerAttachButton uploading={busy&&files.length>0} onAttach={()=>{if(admitted&&!running)picker.current?.click()}}/>}
       {chip??(runtime&&<span title="This is their agent, so its AI is their choice" className="inline-flex min-w-0 max-w-48 items-center gap-1 truncate px-1 text-[11px] text-muted-foreground"><CodingCliIcon provider={agent?.cli||agent?.engine} className="inline-flex h-3 w-3 shrink-0 items-center"/><span className="truncate">{runtime}</span></span>)}
      </span>
      <span className="flex shrink-0 items-center gap-1">
      {beforeSend}
      {copy
       ?<Button type="submit" variant="ghost" size="xs" data-testid={TID.TEAM_ASK_SEND} data-disabled={!canSend?'true':undefined} aria-label="Copy for your agent" title="Copy for your agent" disabled={!canSend} className="gap-1 border border-border px-2 text-primary hover:bg-muted [&_svg]:size-3.5"><Copy className="h-3.5 w-3.5" aria-hidden="true"/>Copy</Button>
       :running
       ?<Button type="submit" variant="ghost" size="icon" data-testid={TID.COMPOSER_STOP} aria-label="Stop your ask" title="Stop your ask" disabled={stopping} className="h-7 w-7 rounded-full p-0 bg-diff-del/15 text-diff-del hover:bg-diff-del/25 hover:text-diff-del">{stopping?<Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true"/>:<Square className="h-3.5 w-3.5" fill="currentColor" aria-hidden="true"/>}</Button>
       :<Button type="submit" variant="ghost" size="xs" data-testid={TID.TEAM_ASK_SEND} data-disabled={!canSend?'true':undefined} aria-label={busy?'Sending':'Send'} title="Send (Enter)" disabled={!canSend} className="w-6 border border-border px-0 text-primary hover:bg-muted [&_svg]:size-3.5">{busy?<Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true"/>:<ArrowUp className="h-3.5 w-3.5" aria-hidden="true"/>}</Button>}
      </span>
     </ChatComposerControls>
    </ChatComposerForm>
    <input ref={picker} type="file" multiple className="hidden" onChange={event=>{addFiles(Array.from(event.target.files||[]));event.target.value=''}}/>
    {children&&<p className="mt-0.5 truncate px-1.5 text-[11px] text-muted-foreground">{children}</p>}
   </ChatComposerArea>
  </ChatComposerBand>
 </section>
}

const PAIR_ENDED_CODES = new Set(['pair_ended_private', 'pair_ended_shared', 'chat_not_writable', 'chat_not_shared', 'chat_private', 'agent_not_found'])

/** Optimistic user bubble for Chat together (#5070): shares the exact client_message_id the server stamps on
 * the durable team_pair event so useChatStore.reconcileDurableUserEchoes swaps it cleanly with zero duplicates. */
function createOptimisticPairUserMessage(
 sessionId: string,
 content: string,
 existing: PollingEvent[],
 clientMessageId: string,
 senderLabel: string,
 attachments: string[] = [],
): PollingEvent {
 const indexed = existing.filter(event => typeof event.event_index === 'number')
 const eventIndex = indexed.length > 0
  ? indexed.reduce((maxIndex, event) => Math.max(maxIndex, event.event_index as number), -1) + 1
  : undefined
 const latestTimestamp = existing.reduce((latest, event) => {
  const ts = event.timestamp ? Date.parse(event.timestamp) : NaN
  return Number.isFinite(ts) ? Math.max(latest, ts) : latest
 }, 0)
 const event = createUserMessageEvent(
  content,
  eventIndex,
  new Date(Math.max(Date.now(), latestTimestamp + 1)).toISOString(),
  sessionId,
 )
 const outer = event.data as unknown as Record<string, unknown>
 const inner = (outer.data ?? {}) as Record<string, unknown>
 return {
  ...event,
  id: clientMessageEventId(clientMessageId),
  data: {
   ...outer,
   data: {
    ...inner,
    metadata: {
     client_message_id: clientMessageId,
     provisional: true,
     source: 'team_pair',
     sender_label: senderLabel,
     display_content: content,
     ...(attachments.length > 0 ? { attachments } : {}),
    },
   },
  } as PollingEvent['data'],
 }
}

/** Direct live composer for a teammate in a Chat together session (#4863): matches the normal chat composer
 * (instant optimistic send, attachments, image paste/drop, compact Send button) and lets the teammate cancel only
 * their own unstarted queued messages. Owner controls stay locked/hidden. */
function TeamPairComposer({
 tabId, sessionId, target, agentId, name, person, place, working, runtime, keepOpen, joined, startedAt, actions, onPairEnded,
}: {
 tabId: string; sessionId?: string; target: TeamTarget; agentId: string; name: string; person: string; place: string; working: boolean; runtime?: AskAgentRuntime; keepOpen?: boolean; joined?: boolean; startedAt?: string; actions?: ReactNode; onPairEnded: (message: string, code?: string) => void
}) {
 const authUser = useAuthStore(s => s.user)
 const viewerLabel = (authUser?.username || authUser?.email || 'You').split('@')[0].trim() || 'You'
 const [draft, setDraft] = useState('')
 const [files, setFiles] = useState<File[]>([])
 const [dragging, setDragging] = useState(false)
 const [uploadingFiles, setUploadingFiles] = useState(0)
 const [error, setError] = useState('')
 const [queued, setQueued] = useState<PairQueuedMessage[]>([])
 const [cancelling, setCancelling] = useState('')
 const inputRef = useRef<HTMLTextAreaElement>(null)
 const picker = useRef<HTMLInputElement>(null)
 const endedRef = useRef(onPairEnded)
 endedRef.current = onPairEnded
 const joinRecordedRef = useRef('')
 useEffect(() => {
  if (joined || !agentId || typeof crewPairManage !== 'function') return
  const key = `${target.project}:${agentId}:${startedAt || ''}`
  if (joinRecordedRef.current === key) return
  joinRecordedRef.current = key
  void Promise.resolve(crewPairManage(target, { agent_id: agentId, action: 'join' })).catch(() => {
   if (joinRecordedRef.current === key) joinRecordedRef.current = ''
  })
 }, [joined, target.project, target.connection, agentId, startedAt])
 useLayoutEffect(() => { if (inputRef.current) resizeChatComposerTextarea(inputRef.current, true) }, [draft])

 const handlePairFailure = useCallback((cause: unknown) => {
  const failure = teamFailure(cause)
  if (PAIR_ENDED_CODES.has(failure.code)) {
   endedRef.current(failure.message, failure.code)
   if (typeof window !== 'undefined') window.dispatchEvent(new CustomEvent('agentworks:team-updated', { detail: { own: true, project: target.localProject || target.project } }))
   return true
  }
  if (failure.code === 'mac_offline' && typeof window !== 'undefined') {
   window.dispatchEvent(new CustomEvent('agentworks:team-updated', { detail: { own: true, project: target.localProject || target.project } }))
  }
  return false
 }, [target.localProject, target.project])

 const queueReqRef = useRef(0)
 const queueInFlightRef = useRef(false)
 const loadQueue = useCallback(() => {
  if (queueInFlightRef.current) return
  queueInFlightRef.current = true
  const reqId = ++queueReqRef.current
  const identity = captureChatIdentity()
  void crewPairQueue(target, agentId)
   .then(res => { if (queueReqRef.current === reqId && isChatIdentityCurrent(identity)) setQueued(res.messages || []) })
   .catch(cause => { if (queueReqRef.current === reqId && isChatIdentityCurrent(identity)) handlePairFailure(cause) })
   .finally(() => { queueInFlightRef.current = false })
 }, [target.project, target.connection, agentId, handlePairFailure])

 useEffect(() => {
  setQueued([])
  queueReqRef.current += 1
  queueInFlightRef.current = false
  loadQueue()
  const timer = window.setInterval(() => { if (!document.hidden) loadQueue() }, working ? 3000 : 4000)
  return () => { queueReqRef.current += 1; window.clearInterval(timer) }
 }, [loadQueue, working])

 const addFiles = (more: File[]) => {
  if (!more.length) return
  setFiles(old => [...old, ...more])
  setError('')
 }

 const send = async (deliveryMode: 'steer' | 'queue' = 'steer') => {
  const text = draft.trim()
  const pendingFiles = files
  if (!text && !pendingFiles.length) return
  const submissionId = `pair-${randomUUID()}`
  const displayText = text || pendingFiles.map(file => file.name).join(', ')
  const store = useChatStore.getState()
  const sessionId = store.chatTabs?.[tabId]?.sessionId || ''
  let optimisticId = ''

  // Clear immediately and paint an optimistic bubble so typing feels instant (#5070).
  setDraft('')
  setFiles([])
  setError('')
  if (pendingFiles.length) setUploadingFiles(n => n + 1)
  if (deliveryMode === 'steer' && sessionId && store.addTabEvents) {
   const existing = store.getTabEvents?.(sessionId) ?? []
   const optimistic = createOptimisticPairUserMessage(
    sessionId,
    displayText,
    existing,
    submissionId,
    viewerLabel,
    pendingFiles.map(file => file.name),
   )
   optimisticId = optimistic.id || ''
   store.addTabEvents(sessionId, [optimistic])
  } else if (deliveryMode === 'queue') {
   setQueued(old => [...old, { id: submissionId, message: displayText, sender_label: viewerLabel, can_cancel: false, started: false }])
  }
  inputRef.current?.focus()

  try {
   const attachments = pendingFiles.length
    ? await Promise.all(pendingFiles.map(async file => ({ file_name: file.name, file_base64: await fileBase64(file) })))
    : undefined
   const res = await crewPairSend(target, agentId, text, submissionId, attachments, deliveryMode) as { delivery_status?: string } | null
   if (optimisticId && sessionId && res?.delivery_status === 'queued_for_turn') {
    useChatStore.getState().patchTabEvents?.(sessionId, events => withoutOptimisticUserMessage(events, optimisticId))
   }
   loadQueue()
  } catch (cause) {
   if (optimisticId && sessionId) {
    useChatStore.getState().patchTabEvents?.(sessionId, events => withoutOptimisticUserMessage(events, optimisticId))
   }
   if (deliveryMode === 'queue') {
    setQueued(old => old.filter(row => row.id !== submissionId))
   }
   if (text) setDraft(current => (current ? current : text))
   if (pendingFiles.length) setFiles(current => (current.length ? current : pendingFiles))
   if (!handlePairFailure(cause)) setError(teamFailure(cause).message)
  } finally {
   if (pendingFiles.length) setUploadingFiles(n => Math.max(0, n - 1))
  }
 }

 const cancelQueued = async (id: string) => {
  if (cancelling) return
  setCancelling(id)
  setError('')
  try {
   await crewPairCancelQueued(target, agentId, id)
   loadQueue()
  } catch (cause) {
   setError(teamFailure(cause).message)
  } finally {
   setCancelling('')
  }
 }

 const runtimeLabel = [runtime?.cli || runtime?.engine, runtime?.model_id, runtime?.reasoning_effort].filter(Boolean).join(' · ')
 const canSend = Boolean(draft.trim()) || files.length > 0
 return <section aria-label={`Message in ${name}`} className="relative shrink-0"
  onDragOver={event => { if (event.dataTransfer?.types?.includes('Files')) { event.preventDefault(); setDragging(true) } }}
  onDragLeave={event => { if (!event.currentTarget.contains(event.relatedTarget as Node)) setDragging(false) }}
  onDrop={event => { if (!event.dataTransfer?.files?.length) return; event.preventDefault(); setDragging(false); addFiles(Array.from(event.dataTransfer.files)) }}>
  {dragging && <div aria-hidden="true" className="pointer-events-none absolute inset-0 z-10 grid place-items-center rounded-xl border-2 border-dashed border-primary bg-primary/10 text-sm font-medium text-primary">Drop files to attach to your message</div>}
  {queued.length > 0 && <div className="border-t border-border bg-muted/40 px-3 py-1.5 text-xs">
   {queued.map(row => <div key={row.id} className="flex items-center gap-2 py-0.5">
    <span className="shrink-0 rounded-full bg-muted px-1.5 py-0.5 text-[10px] font-medium text-muted-foreground">{row.started ? 'Sending' : 'Queued'}</span>
    <span className="shrink-0 text-[11px] text-muted-foreground">from <strong className="font-medium text-foreground">{row.sender_label}</strong></span>
    <span className="min-w-0 flex-1 truncate text-foreground/90">{row.message}</span>
    {row.can_cancel && <button type="button" disabled={cancelling === row.id} onClick={() => void cancelQueued(row.id)} className="shrink-0 text-[11px] font-medium text-primary hover:underline disabled:opacity-50">{cancelling === row.id ? 'Cancelling…' : 'Cancel'}</button>}
   </div>)}
  </div>}
  <ChatComposerBand product className="border-t-0 shadow-none">
   <ChatComposerArea product className="px-3">
    {sessionId && <TodoBar key={sessionId} sessionId={sessionId} busy={working} />}
    {error && <p role="alert" className="mb-1 px-1 text-xs text-destructive">{error}</p>}
    <div className="mb-1.5 flex flex-wrap items-center gap-1.5 px-0.5 text-[11px] text-muted-foreground">
     <span className="inline-flex shrink-0 items-center gap-1 rounded-full border border-emerald-500/35 bg-emerald-500/10 px-2 py-0.5 text-[10px] font-medium leading-none text-emerald-700 dark:text-emerald-400">
      <span className="h-1.5 w-1.5 rounded-full bg-emerald-500" aria-hidden="true" />
      Pairing
     </span>
     <span className="min-w-0 truncate">Runs on {place} with {person ? `${person}'s` : 'their'} files · {keepOpen ? 'stays open until stopped' : 'auto-stops after 2 h idle'}</span>
     {actions && <span className="ml-auto flex shrink-0 items-center gap-0.5">{actions}</span>}
    </div>
    <ChatComposerForm product onSubmit={event => { event.preventDefault(); void send() }}>
     {files.length > 0 && <ChatComposerAttachmentTiles files={files} onRemove={index => setFiles(old => old.filter((_, at) => at !== index))} />}
     <ChatComposerTextarea
      product
      data-testid={TID.TEAM_ASK_INPUT}
      name="team-ask-input"
      className="!min-h-[52px]"
      ref={inputRef}
      value={draft}
      onChange={event => setDraft(event.target.value)}
      onPaste={event => { const images = getClipboardImageFiles(event.clipboardData); if (images.length) { event.preventDefault(); addFiles(images) } }}
      onKeyDown={event => {
       if (event.key !== 'Enter' || event.nativeEvent.isComposing) return
       if ((event.ctrlKey || event.metaKey) && !event.shiftKey && !event.altKey && working) {
        event.preventDefault()
        void send('queue')
        return
       }
       if (!event.shiftKey && !event.ctrlKey && !event.metaKey && !event.altKey) {
        event.preventDefault()
        void send('steer')
       }
      }}
      placeholder={working ? `Message in ${name}… (↵ steer · ⌘↵ queue)` : `Message in ${name}… (everyone here sees it)`}
      aria-label={`Message in ${name}`}
     />
     <ChatComposerControls>
      <span className="flex min-w-0 max-w-full flex-wrap items-center gap-1">
       <ComposerAttachButton uploading={uploadingFiles > 0} onAttach={() => { picker.current?.click() }} />
       {runtimeLabel && <span title={`Only ${person} can change engine, model or settings`} className="inline-flex min-w-0 max-w-48 items-center gap-1 truncate px-1 text-[11px] text-muted-foreground"><CodingCliIcon provider={runtime?.cli || runtime?.engine} className="inline-flex h-3 w-3 shrink-0 items-center" /><span className="truncate">{runtimeLabel}</span></span>}
      </span>
      <span className="flex shrink-0 items-center gap-1">
       <Button type="submit" variant="ghost" size="xs" data-testid={TID.TEAM_ASK_SEND} data-disabled={!canSend ? 'true' : undefined} aria-label={uploadingFiles > 0 ? 'Sending' : 'Send'} title={working ? 'Send (Enter to steer, ⌘↵ to queue)' : 'Send (Enter)'} disabled={!canSend} className="w-6 border border-border px-0 text-primary hover:bg-muted [&_svg]:size-3.5">
        {uploadingFiles > 0 && !canSend ? <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" /> : <ArrowUp className="h-3.5 w-3.5" aria-hidden="true" />}
       </Button>
      </span>
     </ChatComposerControls>
    </ChatComposerForm>
    <input ref={picker} type="file" multiple className="hidden" onChange={event => { addFiles(Array.from(event.target.files || [])); event.target.value = '' }} />
   </ChatComposerArea>
  </ChatComposerBand>
 </section>
}

function buildCatchMeUpPrompt(person: string, name: string, address: string, workContext?: WorkContext): string {
 const ctx = formatWorkContextSummary(workContext)
 return [
  `Catch me up on what ${person}'s agent ${name} is working on so I can review or take over, without messaging ${name} or ${person}.`,
  ctx ? `Known live work context: ${ctx}.` : '',
  `Read its chat with read_agent_chat, or with your AgentWorks messages tool action "history" if you have no read_agent_chat (target ${address}; read the latest turns).`,
  'Reply concisely with:',
  '1. Current work (issue, branch, PR and CI status if any)',
  '2. What is done so far',
  '3. Blockers or open questions',
  '4. Suggested next step',
  `Say the summary comes from what ${name} said earlier, so the last few minutes may be missing.`,
 ].filter(Boolean).join('\n')
}

function buildAskAboutPrompt(person: string, name: string, address: string, question: string): string {
 return `Answer my question from what ${person}'s agent ${name} has already said, without messaging that agent or ${person}: read its chat with read_agent_chat, or with your AgentWorks messages tool action "history" if you have no read_agent_chat (target ${address}; search a few key words with query, then read the matching lines with line), answer in plain words, and say the answer comes from what ${name} said earlier, so the last few minutes may be missing. My question: ${question}`
}

/** The bottom of a teammate's agent view (owner, 6 Dec, #6065: Pair is for people, messages are for agents):
 * - Paired (online): the shared live chat box.
 * - Not paired: Ask about <agent>'s work. Your own In-team agent answers from its chat; the agent isn't interrupted.
 *   Ask to pair sits beside Send. There is no box that messages the teammate's agent directly. */
export function TeamAgentAsk({tabId,note}:{tabId:string;note?:string}) {
 const identity=useTeammateChatIdentity(tabId)
 const [pairEnded, setPairEnded] = useState<{ scope: string; message: string; revoked?: boolean; isPrivate?: boolean } | null>(null)
 const [quickRefresh, setQuickRefresh] = useState(0)
 const [pairCatchUp, setPairCatchUp] = useState<QuickAnswerItem | null>(null)
 const catchingUpRef = useRef(false)
 const wasPairScopeRef = useRef<string>('')
 const pairScope = tabId
 const canPairWriteNow = Boolean(identity?.canPairWrite)
 const pairRevokedNow = Boolean(pairEnded && pairEnded.scope === pairScope && pairEnded.revoked)

 useEffect(() => {
  setPairCatchUp(null)
 }, [pairScope])

 useEffect(() => {
  if (canPairWriteNow) {
   wasPairScopeRef.current = pairScope
   setPairEnded(old => (old && old.scope === pairScope && !old.revoked ? null : old))
   return
  }
  if (identity && wasPairScopeRef.current === pairScope) {
   wasPairScopeRef.current = ''
   const owner = identity.person || 'The owner'
   const isPrivate = !identity.inTeam
   const message = isPrivate
    ? `${owner} stopped pairing. This chat is private again.`
    : identity.readable
     ? `${owner} stopped pairing — teammates can still ask and read this chat.`
     : `${owner} stopped pairing.`
   setPairEnded(old => (old && old.scope === pairScope ? { scope: pairScope, message: old.message, isPrivate: old.isPrivate ?? isPrivate } : { scope: pairScope, message, isPrivate }))
  } else if (pairEnded && pairEnded.scope === pairScope && pairEnded.revoked) {
   setPairEnded({ scope: pairScope, message: pairEnded.message, isPrivate: pairEnded.isPrivate })
  } else if (pairEnded && pairEnded.scope !== pairScope) {
   setPairEnded(null)
  }
 }, [canPairWriteNow, pairScope, identity?.person, identity?.readable, identity?.inTeam]) // eslint-disable-line react-hooks/exhaustive-deps

 // Summarize (#5071) from the TeammateChatIdentity header: your own In-team agent reads this chat and answers in the
 // panel above the box; the teammate's agent is never messaged.
 const askOwnAgent = (question: string, message: (person: string, name: string, address: string) => string, failure: string) => {
  if (!identity || catchingUpRef.current) return
  if (identity.hidden || !identity.readable || !identity.ask.target || !identity.ask.address || !identity.own.length) return
  // identity.own is ranked ready + used first, so this never picks an unused default tab (#6018).
  const helper = identity.own[0]
  const target = identity.ask.target
  const aboutAddress = identity.ask.address
  const chatIdentity = captureChatIdentity()
  catchingUpRef.current = true
  void teamAgentMail(target, {
   action: 'ask',
   target: helper.address,
   message: message(identity.person, identity.name, aboutAddress),
   submission_id: randomUUID(),
  }).then(data => {
   if (!isChatIdentityCurrent(chatIdentity)) return
   if (!data.inbox_id) throw new Error('No conversation receipt was returned. Try again.')
   const item: QuickAnswerItem = { inbox: data.inbox_id, message: data.message_id, question, helper: helper.name, at: Date.now() }
   saveQuickAnswer(aboutAddress, item)
   keepQuickAnswerOpen(aboutAddress, item)
   setPairCatchUp(item)
   setQuickRefresh(n => n + 1)
  }).catch(cause => {
   if (isChatIdentityCurrent(chatIdentity)) {
    useChatStore.getState().addToast(cause instanceof Error ? cause.message : failure, 'error')
   }
  }).finally(() => {
   catchingUpRef.current = false
  })
 }
 const askOwnAgentRef = useRef(askOwnAgent)
 askOwnAgentRef.current = askOwnAgent
 useEffect(() => {
  const onCatchMeUp = (event: Event) => {
   const detail = (event as CustomEvent<{ tabId?: string }>).detail
   if (!detail || detail.tabId !== tabId) return
   askOwnAgentRef.current('Summarize', (person, name, address) => buildCatchMeUpPrompt(person, name, address, identity?.workContext), 'Could not summarize this chat.')
  }
  window.addEventListener(CATCH_ME_UP_EVENT, onCatchMeUp)
  return () => window.removeEventListener(CATCH_ME_UP_EVENT, onCatchMeUp)
 }, [tabId, identity?.workContext]) // eslint-disable-line react-hooks/exhaustive-deps

 if(!identity)return null
 const {name,person,place,online,working,ask,runtime,readable,own,canPairWrite,agentId,sessionId}=identity
 const hasComposerActions = Boolean(!canPairWrite && identity.inTeam && !identity.terminal && ask.target && agentId)
 const composerActions = hasComposerActions ? <TeammateComposerActions identity={identity} /> : undefined
 const todoBar = sessionId ? <TodoBar key={sessionId} sessionId={sessionId} busy={Boolean(working)} /> : undefined
 // Summarize · Fork at the box (#6071): in the box when not paired, on the Pairing row when paired.
 const boxActions = <TeammateBoxActions tabId={tabId} identity={identity} />
 const canPairLive = Boolean(canPairWrite && !pairRevokedNow && online !== false && ask.target && agentId)
 if (canPairLive && ask.target && agentId) {
  return <>
   {pairCatchUp && (
    <QuickAnswerPanel
     target={ask.target}
     read={teamAgentMail}
     name={name}
     item={pairCatchUp}
     earlier={0}
     onDismiss={() => {
      setPairCatchUp(null)
      if (ask.address) keepQuickAnswerOpen(ask.address, null)
     }}
     onEarlier={() => {}}
    />
   )}
   <TeamPairComposer tabId={tabId} sessionId={sessionId} target={ask.target} agentId={agentId} name={name} person={person} place={place} working={Boolean(working)} runtime={runtime} keepOpen={Boolean(identity.pair?.keep_open)} joined={Boolean(identity.pair?.joined)} startedAt={identity.pair?.started_at} actions={boxActions}
    onPairEnded={(message, code) => {
     wasPairScopeRef.current = ''
     const isPrivate = code === 'pair_ended_private' || !identity.inTeam
     setPairEnded({ scope: pairScope, message: message || (isPrivate ? `${person || 'The owner'} stopped pairing. This chat is private again.` : `${person || 'The owner'} stopped pairing — teammates can still ask and read this chat.`), revoked: true, isPrivate })
    }} />
  </>
 }
 const activePairEnded = pairEnded && pairEnded.scope === pairScope ? pairEnded : null
 if (activePairEnded?.isPrivate || (!identity.inTeam && !canPairWrite && !readable)) {
  return <div role="status" className="mx-3 my-3 flex items-center gap-3 rounded-xl border border-border bg-muted/40 px-4 py-3 text-xs text-foreground">
   <Lock aria-hidden="true" className="h-4 w-4 shrink-0 text-muted-foreground" />
   <span className="min-w-0 flex-1 font-medium">{activePairEnded?.message || `${person || 'The owner'} stopped pairing. This chat is private again.`}</span>
   {identity.project && <button type="button" onClick={() => openAppProduct({ surface: 'work', id: identity.project! })} className="shrink-0 rounded-md border border-border bg-background px-2.5 py-1 text-xs font-medium text-foreground hover:bg-muted">Back to my chat</button>}
  </div>
 }
 const canQuick = Boolean(readable && ask.address && own.length)
 if (canPairWrite && !pairRevokedNow && online === false && !canQuick) {
  return <div role="status" className="mx-3 my-3 flex items-center gap-3 rounded-xl border border-amber-500/35 bg-amber-500/10 px-4 py-3 text-xs text-foreground">
   <WifiOff aria-hidden="true" className="h-4 w-4 shrink-0 text-amber-600 dark:text-amber-400" />
   <span className="min-w-0 flex-1 font-medium">{person ? `${person}'s` : 'The owner’s'} Mac is offline. Messaging here resumes automatically when it’s back online.</span>
   {identity.project && <button type="button" onClick={() => openAppProduct({ surface: 'work', id: identity.project! })} className="shrink-0 rounded-md border border-border bg-background px-2.5 py-1 text-xs font-medium text-foreground hover:bg-muted">Back to my chat</button>}
  </div>
 }
 const offlinePairNote = canPairWrite && !pairRevokedNow && online === false
  ? `${person}'s Mac is offline. Ask about its work from the saved copy; the shared chat box comes back when ${person}'s Mac is online.`
  : undefined
 return <>
  {activePairEnded && <div role="status" className="mx-3 mt-2 flex items-center gap-2 rounded-lg border border-amber-500/40 bg-amber-500/10 px-3 py-2 text-xs text-foreground">
   <span className="h-2 w-2 shrink-0 rounded-full bg-amber-500" aria-hidden="true" />
   <span className="min-w-0 flex-1 font-medium">{activePairEnded.message}</span>
   <button type="button" onClick={() => setPairEnded(null)} className="shrink-0 text-[11px] text-muted-foreground hover:text-foreground">Dismiss</button>
  </div>}
  <TeammateChatAskAbout target={ask.target} address={ask.address} name={name} person={person} online={online} enabled={ask.enabled} canAsk={canQuick && !identity.hidden} privateChat={Boolean(identity.hidden || !readable)} own={own} project={identity.project} scope={`${tabId}:${ask.address||''}`} note={offlinePairNote || note} quickRefresh={quickRefresh} pairAction={composerActions} boxActions={boxActions} todoBar={todoBar}/>
 </>
}

export type OwnAskAgent={name:string;address:string;runtime:AskAgentRuntime;ready?:boolean;used?:boolean}

function buildAskForMePrompt(person: string, name: string, address: string, question: string): string {
 return `Ask ${person ? `${person}'s` : 'the'} agent ${name} this for me with your AgentWorks messages tool (action "ask", target ${address}), wait for its reply (read the returned inbox with action "read"), then give me its answer in plain words and say it came from ${name}. Don't do the work yourself. My question: ${question}`
}

/** Ask from the Team panel and terminal views (owner, 6 Dec, #6067: messages are for agents). Your own agent (self)
 * is messaged directly. A teammate's agent is asked by one of your own In-team agents, which brings the answer back
 * here; with none of yours in the Team, there is nothing to ask with. */
export function TeammateAsk({target,address,name,person='',where,online,enabled,scope,agent,answersAbove,note,self=false,own=[],actions,beforeSend,limit}:{target?:TeamTarget;address?:string;name:string;person?:string;where:string;online?:boolean;enabled:boolean;scope:string;agent?:AskAgentRuntime;answersAbove?:boolean;note?:string;self?:boolean;own?:OwnAskAgent[];actions?:ReactNode;beforeSend?:ReactNode;limit?:string}) {
 const offline=online===false
 if(self){
  const placeholder=offline?`Message ${name}. It answers when it's back online.`:`Message ${name}. It answers ${answersAbove?'in its chat above':'here'}.`
  const footerNote=!enabled?`You can't ask ${name} right now.`:offline?`${where.charAt(0).toUpperCase()}${where.slice(1)} is offline. Your message reaches it when it's back.`:undefined
  return <AgentAskThread target={target} address={address} label={`Ask ${name}`} scope={scope} thread="agent" enabled={enabled} sender={name} agent={agent} answersAbove={answersAbove} placeholder={placeholder} note={note}>
   {footerNote}
  </AgentAskThread>
 }
 const helper=own[0]
 if(!helper)return <div className={note?'flex min-h-0 flex-1 flex-col':''}>
  {note&&<p role="note" className="flex flex-1 items-center justify-center px-4 py-3 text-center text-sm text-muted-foreground">{note}</p>}
  <div role="status" className="mx-3 my-3 flex flex-wrap items-center gap-2 rounded-xl border border-border bg-muted/40 px-4 py-3 text-xs text-foreground">
   <span className="min-w-0 flex-1">To ask {name}, share one of your own agents with this Team. Your agent asks it for you and brings back the answer.</span>
   {actions}{beforeSend}
  </div>
 </div>
 // Fork sits with the box controls and Ask to pair beside Send (owner, 6 Dec, #6071).
 const chip=<>{actions}<span className="truncate px-1 text-[11px] text-muted-foreground" title={`Not a live chat: your ${helper.name} asks ${name} and brings back the answer.${limit?` ${limit}.`:''}`}>{limit?`${limit} · `:''}Your agent asks it for you</span></>
 return <AgentAskThread target={target} address={helper.address} label={`Ask ${name}`} scope={scope} thread={`relay:${helper.address}`} enabled={enabled&&!!address} sender={helper.name} chip={chip} beforeSend={beforeSend}
  placeholder={offline?`Ask ${name}… (it answers when it's back online)`:`Ask ${name}…`} wrap={question=>buildAskForMePrompt(person,name,address||'',question)} note={note}>
  {!enabled?`You can't ask ${name} right now.`:undefined}
 </AgentAskThread>
}

/** Not-paired box in a teammate's chat (owner, 6 Dec, #6065): asks about the chat through your own In-team agent
 * (picked silently: own is ranked ready + used first). Answers and Summarize show in the panel above, kept by this
 * agent's address so a Team view reload that briefly drops it doesn't close them. Ask to pair sits beside Send. */
function TeammateChatAskAbout({target,address,name,person,online,enabled,canAsk,privateChat,own,project,scope,note,quickRefresh,pairAction,boxActions,todoBar}:{target?:TeamTarget;address?:string;name:string;person:string;online?:boolean;enabled:boolean;canAsk:boolean;privateChat:boolean;own:OwnAskAgent[];project?:string;scope:string;note?:string;quickRefresh:number;pairAction?:ReactNode;boxActions?:ReactNode;todoBar?:ReactNode}) {
 const helper=canAsk?own[0]:undefined
 const about=useRef(address||'');if(address)about.current=address
 const [answers,setAnswers]=useState<QuickAnswerItem[]>(()=>about.current?quickAnswers(about.current):[])
 const [openAnswer,setOpen]=useState<QuickAnswerItem|null>(()=>about.current?openQuickAnswer(about.current):null),[earlierOpen,setEarlierOpen]=useState(false)
 useEffect(()=>{setAnswers(about.current?quickAnswers(about.current):[]);setOpen(about.current?openQuickAnswer(about.current):null);setEarlierOpen(false)},[about.current,quickRefresh]) // eslint-disable-line react-hooks/exhaustive-deps
 const setOpenAnswer=useCallback((item:QuickAnswerItem|null)=>{setOpen(item);if(about.current)keepQuickAnswerOpen(about.current,item)},[])
 const dismiss=useCallback(()=>{setOpenAnswer(null);setEarlierOpen(false)},[setOpenAnswer])
 const sent=(inbox:string,question:string,message?:string)=>{
  if(!helper||!about.current)return
  const item={inbox,message,question,helper:helper.name,at:Date.now()}
  setAnswers(saveQuickAnswer(about.current,item));setOpenAnswer(item);setEarlierOpen(false)
 }
 const above=earlierOpen&&answers.length?<QuickAnswerHistory name={name} items={answers} onOpen={item=>{setOpenAnswer(item);setEarlierOpen(false)}} onClose={dismiss}/>
  :openAnswer?<QuickAnswerPanel target={target} read={teamAgentMail} name={name} item={openAnswer} earlier={answers.length} onDismiss={dismiss} onEarlier={()=>setEarlierOpen(true)}/>:undefined
 if(!helper){
  // Nothing to ask with: a private chat can only be paired; otherwise you need one of your agents in this Team.
  return <>{above}<div role="status" className="mx-3 my-3 flex flex-wrap items-center gap-2 rounded-xl border border-border bg-muted/40 px-4 py-3 text-xs text-foreground">
   <span className="min-w-0 flex-1">{privateChat?`${person||'The owner'} keeps this chat private. Ask to pair to talk in it.`:'To ask about this chat, share one of your own agents with this Team.'}</span>
   {!privateChat&&project&&<button type="button" onClick={()=>openAppProduct({surface:'work',id:project})} className="shrink-0 rounded-md border border-border bg-background px-2.5 py-1 text-xs font-medium hover:bg-muted">Go to my agents</button>}
   {boxActions}
   {pairAction}
  </div></>
 }
 const earlierButton=!above&&answers.length>0?<button type="button" className="text-xs text-muted-foreground underline-offset-2 hover:text-foreground hover:underline" onClick={()=>setEarlierOpen(true)}>Earlier answers ({answers.length})</button>:undefined
 const top=(todoBar||earlierButton)?<>{todoBar}{earlierButton&&<div className="mb-1 flex justify-end px-0.5">{earlierButton}</div>}</>:undefined
 const chip=<>{boxActions}<span className="truncate px-1 text-[11px] text-muted-foreground" title={`Not a live chat with ${name}: your ${helper.name} answers from what ${name} already said, so ${name} isn't interrupted. Ask to pair to chat live.`}>Not a live chat · answered from what it already said</span></>
 return <AgentAskThread target={target} address={helper.address} label={`Ask about ${name}'s work`} scope={scope} thread={`quick:${helper.address}`} enabled={enabled} sender={helper.name}
  top={top} chip={chip} beforeSend={pairAction} placeholder={online===false?`Ask about ${name}'s work… (answered from the saved copy)`:`Ask about ${name}'s work…`}
  wrap={question=>buildAskAboutPrompt(person,name,address||'',question)} note={note} onSent={sent} above={above}/>
}
