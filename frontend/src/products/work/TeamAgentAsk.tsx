import { randomUUID } from '../../utils/randomUUID'
import { Suspense, lazy, useCallback, useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { ArrowUp, Loader2, Square, WifiOff } from 'lucide-react'
import { openAppProduct } from '../../utils/appNavigation'
import { fillAskFromMyAgentDraft } from '../../utils/agentPurposeDraft'
import { Button } from '../../components/ui/Button'
import { ChatComposerArea, ChatComposerAttachmentTiles, ChatComposerBand, ChatComposerControls, ChatComposerForm, ChatComposerTextarea, resizeChatComposerTextarea } from '../../components/chat/ChatComposer'
import { ComposerAttachButton } from '../../components/chat/ComposerActionsMenu'
import { getClipboardImageFiles } from '../../components/clipboardImages'
import { CodingCliIcon } from '../../components/chat/CodingCliIcon'
import { TodoBar, TranscriptTodoBar } from '../../components/chat/TodoBar'
import { NextStepsCard, NextStepsSlot, useNextSteps } from '../../components/chat/NextStepsCard'
import type { NextOption } from '../../utils/nextSteps'
import { MarkdownRenderer } from '../../components/ui/MarkdownRenderer'
import { cn } from '../../lib/utils'
import axios from 'axios'
import api, { getAuthToken, getDesktopApiBaseUrl } from '../../services/api'
import type { PollingEvent } from '../../services/api-types'
import { useAuthStore } from '../../stores/useAuthStore'
import { useCapabilitiesStore } from '../../stores/useCapabilitiesStore'
import { useChatDisplayStore } from '../../stores/useChatDisplayStore'
import { useChatStore } from '../../stores/useChatStore'
import { MicButton, type MicButtonHandle, type MicState, type VoiceDeliveryMode } from '../../voice/MicButton'
import { markNextSubmissionVoice } from '../../voice/voiceMessages'
import { captureChatIdentity, isChatIdentityCurrent } from '../../utils/chatIdentity'
import { createUserMessageEvent, withoutOptimisticUserMessage } from '../../utils/chatSubmitHelpers'
import { clientMessageEventId } from '../../utils/clientMessageIdentity'
import { crewPairAction, crewPairCancelQueued, crewPairQueue, crewPairRefs, crewPairSend, teamFailure, type PairQueuedMessage, type TeamTarget } from './teamApi'
import type { CrewReference, CrewReferencePickerHandle, CrewReferenceSource } from '../../components/CrewReferencePicker'
import type { NativeSkillCatalog, NativeSkillChoice } from '../../api/skills'
import { getComposerTrigger, replaceComposerTrigger, type ComposerTrigger } from '../../utils/composerReferences'
import { agentContextRefs, referenceTag, textMentionsReference, workflowContextRefs, type ReferenceContextItem } from '../../utils/referenceTags'
import { useTeammateChatIdentity } from './TeammateChatIdentity'
import { ClaudeAIMirrorControl } from './ClaudeAILinkMenuItem'
import { QuickAnswerHistory, QuickAnswerPanel, keepQuickAnswerOpen, openQuickAnswer, quickAnswers, saveQuickAnswer, type QuickAnswerItem } from './QuickAnswerPanel'
import { TID } from '../../testids'
import { useMobileViewport } from '../../hooks/useMobileViewport'
import { ModeStrip, modeBoxClass, type TeammateChatMode } from './TeammateChatMode'
import { openAskAgent } from './terminalConversationSelection'
import { isPairDowngradedToViewCode, isPairExpiredCode, isPairRevokedCode, PAIR_SESSION_ENDED_CODES, usePairCountdown } from './unifiedShareReceiver'

type Reply = { reply_status?:string; message_id:string; message:string; sender?:string; files?:string[] }
/** What the teammate's agent runs, as its Team row says; shown, never changeable (it is their agent). */
export type AskAgentRuntime = { cli?:string; engine?:string; model_id?:string; reasoning_effort?:string }
type StopResult = { stopped?:boolean; line?:string }
type Mail = { message_id?:string; inbox_id?:string; delivery?:string; messages?:Reply[]; next_cursor?:number } & StopResult
/** The server's refusal as it sent it: code offline_choice carries line and readable for the Ask box (#3194). */
export type MailRefusal = { code?:string; message?:string; line?:string; readable?:boolean }
export class TeamAgentMailError extends Error {
  readonly refusal:MailRefusal
  constructor(refusal:MailRefusal) { super(refusal.message||'Could not reach this agent.'); this.refusal=refusal }
}
/** The Mac answers an unreachable server with a plain string, not the server's refusal object: keep its words. */
const mailRefusal=(error:unknown):MailRefusal=>typeof error==='string'?{message:error}:error&&typeof error==='object'?error as MailRefusal:{}
/** The same AgentBridge calls as an external person, never a turn in the watched native session. */
export async function teamAgentMail(target: TeamTarget, args: Record<string,unknown>): Promise<Mail> {
  const body={name:'messages',arguments:args}
  if (!target.connection) {
    try { return (await api.post<Mail>('/api/external/v1/call',body,{skipSessionContext:true})).data }
    catch(cause){ const refusal=axios.isAxiosError(cause)?cause.response?.data?.error:undefined; if(refusal)throw new TeamAgentMailError(mailRefusal(refusal)); throw cause }
  }
  const response=await fetch(`${getDesktopApiBaseUrl()}/api/connections/${encodeURIComponent(target.connection)}/api/external/v1/call`,{method:'POST',headers:{Authorization:`Bearer ${getAuthToken()||''}`,'Content-Type':'application/json'},body:JSON.stringify(body)})
  const data=await response.json().catch(()=>null)
  if(!response.ok||!data) throw new TeamAgentMailError(mailRefusal(data?.error))
  return data as Mail
}

const fileBase64=(file:File)=>new Promise<string>((resolve,reject)=>{const reader=new FileReader();reader.onload=()=>resolve(String(reader.result).split(',')[1]||'');reader.onerror=()=>reject(new Error(`${file.name} could not be read.`));reader.readAsDataURL(file)})

/** One AgentBridge ask thread to an admitted address over the Team's saved connection; never a navigation or a turn in someone's own chat. */
// thread: which conversation the box is in (who is asked); changing it starts a new one but keeps what you typed.
// wrap: the words actually sent (Quick answer sends your question inside an instruction to your own agent).
// onSent: every send starts its own conversation and its answer is shown by the caller (Quick answer's panel, in above).
export function AgentAskThread({target,address,label,scope,thread='',enabled,sender,agent,children,top,chip,beforeSend,placeholder,wrap,note,onSent,above,mode,sendLabel,questions,questionsOnly,lockFreeText=false,initialDraft='',functionChips,onRefusal,intro}:{target?:TeamTarget;address?:string;label:string;scope:string;thread?:string;enabled:boolean;sender?:string;agent?:AskAgentRuntime;children?:ReactNode;top?:ReactNode;chip?:ReactNode;beforeSend?:ReactNode;placeholder?:string;wrap?:(text:string)=>string;note?:string;onSent?:(inbox:string,text:string,message?:string)=>void;above?:ReactNode;mode?:TeammateChatMode;sendLabel?:string;questions?:string[];questionsOnly?:boolean;lockFreeText?:boolean;initialDraft?:string;functionChips?:ReactNode;onRefusal?:(refusal:MailRefusal)=>void;/** Shown instead of note until the first message. */intro?:ReactNode}) {
 const [threadScope,setThreadScope]=useState(scope)
 const [draft,setDraft]=useState(()=>lockFreeText?'':initialDraft),[error,setError]=useState(''),[status,setStatus]=useState(''),[busy,setBusy]=useState(false)
 const [replies,setReplies]=useState<Reply[]>([]),[inbox,setInbox]=useState('')
 // The server's offline choice for this draft (#3194): nothing was sent; Wait sends it again for the real agent.
 const [offline,setOffline]=useState<(MailRefusal & {pendingText?:string})|null>(null)
 // When free text is locked (questions_only), only a preset with a fill-in blank unlocks an inline edit for that preset.
 const [blankPreset,setBlankPreset]=useState<string|null>(null)
 // Files in the box, sent with the ask; the ask still running (its Stop), cleared when the agent answers or it stops.
 const [files,setFiles]=useState<File[]>([]),[dragging,setDragging]=useState(false),[running,setRunning]=useState<{inbox:string;message:string}|null>(null),[stopping,setStopping]=useState(false)
 const picker=useRef<HTMLInputElement>(null)
 // Replies are read only while an answer is awaited: the first answer or a refusal stops the 5s reads.
 const [waiting,setWaiting]=useState(false)
 const cursor=useRef(0)
 const currentScope=useRef(scope);currentScope.current=scope
 useEffect(()=>{setThreadScope(scope);setDraft(lockFreeText?'':initialDraft);setBlankPreset(null);setInbox('');setReplies([]);setError('');setStatus('');setBusy(false);setOffline(null);setFiles([]);setRunning(null);setWaiting(false);cursor.current=0},[scope,lockFreeText,initialDraft])
 const firstThread=useRef(true)
 useEffect(()=>{if(firstThread.current){firstThread.current=false;return}setInbox('');setReplies([]);setError('');setStatus('');setOffline(null);setBlankPreset(null);setRunning(null);setWaiting(false);cursor.current=0},[thread])
 useEffect(()=>{
  if(!enabled||!inbox||!address||!target||!waiting) return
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
    if(fresh.length){setRunning(null);setStatus('');setWaiting(false)}
    setReplies(old=>[...old,...fresh.filter(row=>!old.some(item=>item.message_id===row.message_id))]);setError('')
   }catch(cause){if(active&&isChatIdentityCurrent(identity)){setError(cause instanceof Error?cause.message:'Could not read replies.');if(cause instanceof TeamAgentMailError)setWaiting(false)}}
   finally{reading=false}
  }
  void read(); const timer=window.setInterval(()=>{if(!document.hidden)void read()},5000)
  return()=>{active=false;window.clearInterval(timer)}
 },[scope,inbox,enabled,waiting]) // eslint-disable-line react-hooks/exhaustive-deps
 const admitted=enabled&&!!address&&!!target
 const box=useRef<HTMLTextAreaElement>(null),list=useRef<HTMLDivElement>(null)
 const value=threadScope===scope?draft:''
 const draftRef=useRef(value);draftRef.current=value
 const voiceAvailable=useCapabilitiesStore(s=>Boolean(s.capabilities?.voice?.available))
 const showMicrophone=useChatDisplayStore(s=>s.showMicrophone)
 const micRef=useRef<MicButtonHandle>(null)
 const [micState,setMicState]=useState<MicState>('idle')
 const [micBannerHost,setMicBannerHost]=useState<HTMLDivElement|null>(null)
 const micMounted=voiceAvailable&&(showMicrophone||micState!=='idle')
 const canHoldSpaceForVoice=useCallback(()=>document.activeElement===box.current&&!draftRef.current.trim(),[])
 useLayoutEffect(()=>{if(box.current)resizeChatComposerTextarea(box.current,true)},[value])
 useEffect(()=>{list.current?.scrollTo({top:list.current.scrollHeight})},[replies.length])
 const send=async(wait=false,overrideText?:string)=>{
  const text=(overrideText??draft).trim()
  if(!admitted||busy||running||(!text&&!files.length)||!target||!address)return
  const identity=captureChatIdentity(),sendScope=scope,sending=files
  setBusy(true);setError('');setOffline(null)
  try{
   const attachments=await Promise.all(sending.map(async file=>({file_name:file.name,file_base64:await fileBase64(file)})))
   const data=await teamAgentMail(target,{action:'ask',...(inbox?{inbox_id:inbox}:{target:address}),message:wrap?wrap(text):text,submission_id:randomUUID(),...(attachments.length?{attachments}:{}),...(wait?{offline:'wait'}:{})})
   if(!isChatIdentityCurrent(identity)||currentScope.current!==sendScope)return
   if(!data.inbox_id)throw new Error('No conversation receipt was returned. Check delivery before sending again.')
   if(onSent){onSent(data.inbox_id,text,data.message_id);setDraft('');setBlankPreset(null);setFiles([]);setStatus('');return}
   const id=data.message_id||randomUUID()
   setInbox(data.inbox_id);setWaiting(true);setReplies(old=>[...old,{message_id:id,sender:'You',message:text,files:sending.map(file=>file.name)}]);setDraft('');setBlankPreset(null);setFiles([]);if(data.message_id)setRunning({inbox:data.inbox_id,message:data.message_id})
   setStatus(wait?'Sent. It answers here when it is back online.':data.delivery==='delivered'?'Delivered.':'Sent; waiting for delivery. Replies appear here.')
  }catch(cause){if(isChatIdentityCurrent(identity)&&currentScope.current===sendScope){
   if(cause instanceof TeamAgentMailError&&cause.refusal.code==='offline_choice')setOffline({...cause.refusal,pendingText:text})
   else {
    if(cause instanceof TeamAgentMailError)onRefusal?.(cause.refusal)
    setError(cause instanceof Error?cause.message:'Could not send this message.')
   }
  }}
  finally{if(isChatIdentityCurrent(identity)&&currentScope.current===sendScope){setBusy(false);box.current?.focus()}}
 }
 const sendRef=useRef(send);sendRef.current=send
 const handleVoiceText=useCallback((spoken:string,autoSubmit=false)=>{
  const base=draftRef.current
  const joined=base&&!base.endsWith(' ')&&!base.endsWith('\n')?`${base} ${spoken}`:`${base}${spoken}`
  const autoSendPhone=useChatDisplayStore.getState().voiceAutoSendPhone
  const isTouch=typeof window!=='undefined'&&typeof window.matchMedia==='function'&&window.matchMedia('(max-width: 767px), (pointer: coarse)').matches
  if(spoken.trim()&&(autoSubmit||(autoSendPhone&&isTouch))){
   setDraft(joined)
   void sendRef.current(false,joined)
   return
  }
  setDraft(joined)
  box.current?.focus()
 },[])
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
 const canSend=admitted&&!busy&&(!!draft.trim()||files.length>0)
 const shown=admitted&&threadScope===scope&&replies.length>0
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
   </div>})}</div>:intro||<p role="note" className="flex h-full items-center justify-center px-2 text-center text-muted-foreground">{note}</p>}</div>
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
    {offline&&<div role="alert" data-testid="ask-offline-choice" className="mb-1 flex flex-wrap items-center gap-x-2 gap-y-1 px-1 text-xs text-muted-foreground">
     <span className="min-w-0">{offline.line}{offline.readable?' Its earlier conversation may already have the answer.':''}</span>
     <Button type="button" variant="outline" size="xs" disabled={busy||(!(offline.pendingText||draft).trim()&&!files.length)} onClick={()=>void send(true,offline.pendingText||undefined)}>Send when back online</Button>
     <Button type="button" variant="ghost" size="xs" disabled={busy} onClick={()=>setOffline(null)}>Cancel</Button>
    </div>}
    {top}
    {!!questions?.length&&<div role="group" aria-label="Questions you can ask" className="mb-1 flex flex-wrap items-center gap-1 px-0.5">
     {questionsOnly&&<span className="text-[11px] text-muted-foreground">{sender||'It'} answers only these:</span>}
     {questions.map(question=><button key={question} type="button" disabled={!admitted||busy||Boolean(running)} onClick={()=>{
      // A question with a blank (___) goes into the box for its value; any other is sent as it is.
      if(/_{3,}|…/.test(question)){setBlankPreset(question);setDraft(question);window.setTimeout(()=>{const at=question.search(/_{3,}|…/);box.current?.focus();box.current?.setSelectionRange(at,at+(question.match(/_{3,}|…/)?.[0].length||0))},0)}
      else void send(false,question)
     }} className="max-w-full truncate rounded-full border border-border bg-background px-2 py-0.5 text-xs text-foreground hover:bg-muted disabled:opacity-50">{question}</button>)}
    </div>}
    {functionChips}
    {lockFreeText&&!blankPreset?(
     <div data-testid="ask-presets-only" className="flex items-center justify-between gap-2 rounded-lg border border-border bg-muted/30 px-3 py-2 text-xs text-muted-foreground">
      <span>{questions?.length||functionChips?`${sender||'This agent'} answers listed questions only — pick one above to ask.`:`${sender||'This agent'} has no preset questions listed yet.`}</span>
      {running&&<Button type="button" variant="ghost" size="xs" data-testid={TID.COMPOSER_STOP} aria-label="Stop your ask" disabled={stopping} onClick={()=>void stop()} className="shrink-0 text-diff-del hover:bg-diff-del/15">{stopping?'Stopping…':'Stop'}</Button>}
     </div>
    ):(
     <>
      {lockFreeText&&blankPreset&&<div className="mb-1 flex items-center justify-between px-1 text-[11px] text-muted-foreground"><span>Fill in the blank to ask:</span><button type="button" onClick={()=>{setBlankPreset(null);setDraft('')}} className="text-foreground hover:underline">Cancel</button></div>}
      <div ref={setMicBannerHost} className="relative" />
      <ChatComposerForm product className={mode?modeBoxClass(mode):undefined} onSubmit={event=>{event.preventDefault();if(running)void stop();else void send()}}>
       {files.length>0&&<ChatComposerAttachmentTiles files={files} onRemove={index=>setFiles(old=>old.filter((_,at)=>at!==index))}/>}
       <ChatComposerTextarea product data-testid={TID.TEAM_ASK_INPUT} name="team-ask-input" className="!min-h-[52px]" ref={box} aria-label={label} placeholder={placeholder||`${label}…`} value={value} disabled={!admitted||busy}
        onChange={event=>{setDraft(event.target.value);if(offline)setOffline(null)}}
        onPaste={event=>{const images=getClipboardImageFiles(event.clipboardData);if(images.length&&admitted){event.preventDefault();addFiles(images)}}}
        onKeyDown={event=>{if(event.key==='Enter'&&!event.shiftKey&&!event.nativeEvent.isComposing){event.preventDefault();if(micState==='recording'){micRef.current?.stopDictation();return}if(!running)void send()}}}/>
       <ChatComposerControls>
        <span className="flex min-w-0 max-w-full flex-wrap items-center gap-1">
         {!lockFreeText&&<ComposerAttachButton uploading={busy&&files.length>0} onAttach={()=>{if(admitted&&!running)picker.current?.click()}}/>}
         {chip??(runtime&&<span title="This is their agent, so its AI is their choice" className="inline-flex min-w-0 max-w-48 items-center gap-1 truncate px-1 text-[11px] text-muted-foreground"><CodingCliIcon provider={agent?.cli||agent?.engine} className="inline-flex h-3 w-3 shrink-0 items-center"/><span className="truncate">{runtime}</span></span>)}
        </span>
        <span className="flex shrink-0 items-center gap-1">
        {beforeSend}
        {micMounted&&!lockFreeText&&<MicButton ref={micRef} profileId="" onText={handleVoiceText} onStateChange={setMicState} bannerHost={micBannerHost} shortcutEnabled={admitted&&!running} takesShortcuts disabled={!admitted||busy||Boolean(running)} canHoldSpace={canHoldSpaceForVoice}/>}
        {running
         ?<Button type="submit" variant="ghost" size="icon" data-testid={TID.COMPOSER_STOP} aria-label="Stop your ask" title="Stop your ask" disabled={stopping} className="h-7 w-7 rounded-full p-0 bg-diff-del/15 text-diff-del hover:bg-diff-del/25 hover:text-diff-del">{stopping?<Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true"/>:<Square className="h-3.5 w-3.5" fill="currentColor" aria-hidden="true"/>}</Button>
         :<Button type="submit" variant="ghost" size="xs" data-testid={TID.TEAM_ASK_SEND} data-disabled={!canSend?'true':undefined} aria-label={busy?'Sending':sendLabel||'Send'} title={`${sendLabel||'Send'} (Enter)`} disabled={!canSend} className="w-6 border border-border px-0 text-primary hover:bg-muted [&_svg]:size-3.5">{busy?<Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true"/>:<ArrowUp className="h-3.5 w-3.5" aria-hidden="true"/>}</Button>}
        </span>
       </ChatComposerControls>
      </ChatComposerForm>
     </>
    )}
    <input ref={picker} type="file" multiple className="hidden" onChange={event=>{addFiles(Array.from(event.target.files||[]));event.target.value=''}}/>
    {children&&<p className="mt-0.5 truncate px-1.5 text-[11px] text-muted-foreground">{children}</p>}
   </ChatComposerArea>
  </ChatComposerBand>
 </section>
}

// Loaded when first opened, so the pair box stays light until someone types # or !.
const CrewReferencePicker = lazy(() => import('../../components/CrewReferencePicker'))
const NativeSkillPicker = lazy(() => import('../../components/skills/NativeSkillPicker'))
const EMPTY_PAIR_SKILLS: NativeSkillCatalog = { skills: [], provider: '', prepared: false, supported: false, message: '' }
const noActiveOption = () => {}
const PAIR_ENDED_CODES = PAIR_SESSION_ENDED_CODES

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
export function SharedChatComposer({
 tabId, sessionId, target, agentId, name, person, place, working, runtime, joined, startedAt, onPairEnded, sendProject, projectEvents, projectQueue,
}: {
 projectQueue?: PairQueuedMessage[]
 projectEvents?: import('../../services/api-types').PollingEvent[]
 sendProject?: (text: string, files: File[], submission: string, mode: 'steer' | 'queue') => Promise<void>
 tabId: string; sessionId?: string; target: TeamTarget; agentId: string; name: string; person: string; place: string; working: boolean; runtime?: AskAgentRuntime; joined?: boolean; startedAt?: string; onPairEnded: (message: string, code?: string) => void
}) {
 const authUser = useAuthStore(s => s.user)
 const viewerLabel = (authUser?.username || authUser?.email || 'You').split('@')[0].trim() || 'You'
 const [draft, setDraft] = useState('')
 const [files, setFiles] = useState<File[]>([])
 const [dragging, setDragging] = useState(false)
 const [uploadingFiles, setUploadingFiles] = useState(0)
 const [error, setError] = useState('')
 const [pairQueue, setQueued] = useState<PairQueuedMessage[]>([])
 const queued = projectQueue ?? pairQueue
 const [cancelling, setCancelling] = useState('')
 const [stopping, setStopping] = useState(false)
 const inputRef = useRef<HTMLTextAreaElement>(null)
 const picker = useRef<HTMLInputElement>(null)
 const isMobile = useMobileViewport()
 const draftRef = useRef(draft)
 draftRef.current = draft
 const voiceAvailable = useCapabilitiesStore(s => Boolean(s.capabilities?.voice?.available))
 const showMicrophone = useChatDisplayStore(s => s.showMicrophone)
 const micRef = useRef<MicButtonHandle>(null)
 const [micState, setMicState] = useState<MicState>('idle')
 const [micBannerHost, setMicBannerHost] = useState<HTMLDivElement | null>(null)
 const micMounted = voiceAvailable && (showMicrophone || micState !== 'idle')
 const canHoldSpaceForVoice = useCallback(
  () => document.activeElement === inputRef.current && !draftRef.current.trim(),
  [],
 )
 // # tags and one ! skill like the owner's composer (#6275). The server lists what the owner's turn can reach and
 // checks every tag again on send; the browser only shows that list and sends what was picked.
 const [refs, setRefs] = useState<ReferenceContextItem[]>([])
 const [skill, setSkill] = useState<NativeSkillChoice | null>(null)
 const [trigger, setTrigger] = useState<ComposerTrigger | null>(null)
 const [pickerPosition, setPickerPosition] = useState({ bottom: 0, left: 0 })
 const [refSource, setRefSource] = useState<CrewReferenceSource>({ status: 'loading' })
 const [skills, setSkills] = useState({ catalog: EMPTY_PAIR_SKILLS, loading: false, error: '' })
 const [showSkills, setShowSkills] = useState(false)
 const refPicker = useRef<CrewReferencePickerHandle>(null)
 const dismissedTriggerRef = useRef('')
 const refsKey = `${target.project}:${target.connection || ''}:${agentId}`
 const refsLoadedRef = useRef('')
 const loadRefs = useCallback((force = false) => {
  if (!force && refsLoadedRef.current === refsKey) return
  refsLoadedRef.current = refsKey
  const identity = captureChatIdentity()
  setRefSource({ status: 'loading' })
  setSkills(old => ({ ...old, loading: true, error: '' }))
  void crewPairRefs(target, agentId).then(res => {
   if (!isChatIdentityCurrent(identity) || refsLoadedRef.current !== refsKey) return
   setRefSource({ status: 'ready', data: { projects: res.projects || [], agents: res.agents || [], this_project_id: res.this_project_id } })
   setSkills({ catalog: res.skills || EMPTY_PAIR_SKILLS, loading: false, error: '' })
  }).catch(cause => {
   if (!isChatIdentityCurrent(identity) || refsLoadedRef.current !== refsKey) return
   refsLoadedRef.current = ''
   setRefSource({ status: 'error' })
   setSkills({ catalog: EMPTY_PAIR_SKILLS, loading: false, error: teamFailure(cause).message || 'Could not load the skills you can use here.' })
  })
 }, [refsKey, target, agentId])
 const updateTrigger = (box: HTMLTextAreaElement) => {
  if (sendProject) return
  const next = getComposerTrigger(box.value, box.selectionStart, box.selectionEnd)
  if (next?.kind === '!') {
   // ! opens this chat's skills, as in the owner's composer; the typed ! is not part of the message.
   setDraft(replaceComposerTrigger(box.value, next, '').text)
   setTrigger(null)
   setShowSkills(true)
   loadRefs()
   return
  }
  if (next?.kind !== '#' || `${next.start}:${next.query}` === dismissedTriggerRef.current) {
   if (next?.kind !== '#') dismissedTriggerRef.current = ''
   setTrigger(null)
   return
  }
  const rect = box.getBoundingClientRect()
  const left = Math.max(8, Math.min(rect.left, window.innerWidth - Math.min(420, window.innerWidth - 16) - 8))
  setPickerPosition({ bottom: Math.max(8, Math.min(window.innerHeight - rect.top + 8, window.innerHeight - 80)), left })
  setTrigger(next)
  loadRefs()
 }
 const closeRefPicker = useCallback(() => {
  setTrigger(current => { if (current) dismissedTriggerRef.current = `${current.start}:${current.query}`; return null })
 }, [])
 const selectRef = (item: CrewReference) => {
  const box = inputRef.current
  if (!box || !trigger) return
  const replacement = replaceComposerTrigger(draft, trigger, referenceTag(item) + ' ')
  setDraft(replacement.text)
  setRefs(old => old.some(row => row.presetId === item.presetId) ? old : [...old, {
   presetId: item.presetId, label: item.label, workspacePath: item.workspacePath,
   ...(item.target ? { target: item.target } : {}), ...(item.projectId ? { projectId: item.projectId } : {}),
   ...(item.projectName ? { projectName: item.projectName } : {}), ...(item.agentId ? { agentId: item.agentId } : {}),
  }])
  setTrigger(null)
  setTimeout(() => { if (inputRef.current === box) { box.focus(); box.setSelectionRange(replacement.caret, replacement.caret) } }, 0)
 }
 const endedRef = useRef(onPairEnded)
 endedRef.current = onPairEnded
 useLayoutEffect(() => { if (inputRef.current) resizeChatComposerTextarea(inputRef.current, true) }, [draft])

 const offlineNotifiedRef = useRef(false)
 const handlePairFailure = useCallback((cause: unknown) => {
  const failure = teamFailure(cause)
  if (PAIR_ENDED_CODES.has(failure.code)) {
   endedRef.current(failure.message, failure.code)
   if (typeof window !== 'undefined') window.dispatchEvent(new CustomEvent('agentworks:team-updated', { detail: { own: true, project: target.localProject || target.project } }))
   return true
  }
  // Refresh the Team once when the owner's Mac goes offline, not on every queue poll (review, 7 Dec).
  const offline = failure.code === 'mac_offline'
  if (offline && !offlineNotifiedRef.current && typeof window !== 'undefined') {
   window.dispatchEvent(new CustomEvent('agentworks:team-updated', { detail: { own: true, project: target.localProject || target.project } }))
  }
  offlineNotifiedRef.current = offline
  return false
 }, [target.localProject, target.project])

 // Anyone pairing may stop the running turn (owner, 7 Dec); the server runs it as the chat's own Stop.
 const stopTurn = async () => {
  setStopping(true); setError('')
  try { await crewPairAction(target, agentId, 'stop') }
  catch (cause) { if (!handlePairFailure(cause)) setError(teamFailure(cause).message || 'Could not stop this turn.') }
  finally { setStopping(false) }
 }

 const queueReqRef = useRef(0)
 const queueInFlightRef = useRef(false)
 const loadQueue = useCallback(() => {
  if (queueInFlightRef.current) return
  queueInFlightRef.current = true
  const reqId = ++queueReqRef.current
  const identity = captureChatIdentity()
  void crewPairQueue(target, agentId)
   .then(res => { if (queueReqRef.current === reqId && isChatIdentityCurrent(identity)) { offlineNotifiedRef.current = false; setQueued(res.messages || []) } })
   .catch(cause => { if (queueReqRef.current === reqId && isChatIdentityCurrent(identity)) handlePairFailure(cause) })
   .finally(() => { queueInFlightRef.current = false })
 }, [target.project, target.connection, agentId, handlePairFailure])

 useEffect(() => {
  if (sendProject) return
  setQueued([])
  queueReqRef.current += 1
  queueInFlightRef.current = false
  loadQueue()
  const timer = window.setInterval(() => { if (!document.hidden) loadQueue() }, working ? 3000 : 4000)
  return () => { queueReqRef.current += 1; window.clearInterval(timer) }
 }, [loadQueue, working, sendProject])

 const addFiles = (more: File[]) => {
  if (!more.length) return
  setFiles(old => [...old, ...more])
  setError('')
 }

 const send = async (deliveryMode: 'steer' | 'queue' = 'steer', overrideText?: string) => {
  const text = (overrideText ?? draft).trim()
  const pendingFiles = files
  const sentRefs = refs.filter(item => textMentionsReference(text, item))
  const sentSkill = skill
  if (!text && !pendingFiles.length && !sentSkill) return
  const submissionId = `pair-${randomUUID()}`
  const displayText = text || pendingFiles.map(file => file.name).join(', ') || (sentSkill ? `Skill: ${sentSkill.name}` : '')
  const store = useChatStore.getState()
  const sessionId = sendProject ? '' : store.chatTabs?.[tabId]?.sessionId || ''
  let optimisticId = ''

  // Clear immediately and paint an optimistic bubble so typing feels instant (#5070).
  setDraft('')
  setFiles([])
  setRefs([])
  setSkill(null)
  setTrigger(null)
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
  } else if (deliveryMode === 'queue' && !sendProject) {
   setQueued(old => [...old, { id: submissionId, message: displayText, sender_label: viewerLabel, can_cancel: false, started: false }])
  }
  inputRef.current?.focus()

  try {
   if (sendProject) {
    await sendProject(text, pendingFiles, submissionId, deliveryMode)
    return
   }
   const attachments = pendingFiles.length
    ? await Promise.all(pendingFiles.map(async file => ({ file_name: file.name, file_base64: await fileBase64(file) })))
    : undefined
   const pairRefs = { workflow_context_refs: workflowContextRefs(sentRefs), agent_context_refs: agentContextRefs(sentRefs), requested_skill_id: sentSkill?.id }
   const res = (sentRefs.length || sentSkill
    ? await crewPairSend(target, agentId, text, submissionId, attachments, deliveryMode, pairRefs)
    : await crewPairSend(target, agentId, text, submissionId, attachments, deliveryMode)) as { delivery_status?: string } | null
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
   if (sentRefs.length) setRefs(current => (current.length ? current : sentRefs))
   if (sentSkill) setSkill(current => current ?? sentSkill)
   if (sendProject || !handlePairFailure(cause)) setError(teamFailure(cause).message)
  } finally {
   if (pendingFiles.length) setUploadingFiles(n => Math.max(0, n - 1))
  }
 }
 const sendRef = useRef(send)
 sendRef.current = send

 const handleVoiceText = useCallback((spoken: string, autoSubmit = false, deliveryMode?: VoiceDeliveryMode) => {
  const base = draftRef.current
  const joined = base && !base.endsWith(' ') && !base.endsWith('\n') ? `${base} ${spoken}` : `${base}${spoken}`
  const autoSendPhone = useChatDisplayStore.getState().voiceAutoSendPhone
  const shouldAutoSend = Boolean(spoken.trim()) && (autoSubmit || (autoSendPhone && isMobile))
  if (shouldAutoSend) {
   markNextSubmissionVoice()
   void sendRef.current(deliveryMode === 'queue' && working ? 'queue' : 'steer', joined)
   return
  }
  setDraft(joined)
  inputRef.current?.focus()
 }, [isMobile, working])

 const cancelQueued = async (id: string) => {
  if (cancelling) return
  setCancelling(id)
  setError('')
  try {
   await crewPairCancelQueued(target, agentId, id)
   loadQueue()
  } catch (cause) {
   if (!handlePairFailure(cause)) setError(teamFailure(cause).message)
  } finally {
   setCancelling('')
  }
 }

 const runtimeLabel = [runtime?.cli || runtime?.engine, runtime?.model_id, runtime?.reasoning_effort].filter(Boolean).join(' · ')
 const canSend = Boolean(draft.trim()) || files.length > 0 || Boolean(skill)
 const storeSessionId = useChatStore(s => s.chatTabs?.[tabId]?.sessionId)
 const nextSessionId = sendProject ? null : (storeSessionId || sessionId || null)
 // Show the clickable Next steps card in live paired chats (matching the left-menu Pick badge);
 // keep owner-only Goal/Plan modes, Turn off, and Dismiss out of the paired view.
 const nextSteps = useNextSteps(nextSessionId, !working && !sendProject)
 const nextShortcut = Boolean(nextSteps.steps && !working && !draft && files.length === 0 && !skill && !trigger && !showSkills && micState === 'idle')
 const pickNextOption = (option: NextOption) => {
  const text = (option.text || option.goal || option.plan || '').trim()
  if (!text) return
  nextSteps.clear()
  void send('steer', text)
 }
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
    {projectEvents ? <TranscriptTodoBar events={projectEvents} busy={working} /> : sessionId && <TodoBar key={sessionId} sessionId={sessionId} busy={working} />}
    {nextSteps.steps && !sendProject && <NextStepsSlot tabId={tabId} sessionId={nextSessionId}><NextStepsCard steps={nextSteps.steps} shortcut={nextShortcut} modes={{}} onPick={pickNextOption} /></NextStepsSlot>}
    {error && <p role="alert" className="mb-1 px-1 text-xs text-destructive">{error}</p>}
    <div ref={setMicBannerHost} className="relative" />
    <ChatComposerForm product className={modeBoxClass('pairing')} onSubmit={event => { event.preventDefault(); void send() }}>
     {files.length > 0 && <ChatComposerAttachmentTiles files={files} onRemove={index => setFiles(old => old.filter((_, at) => at !== index))} />}
     {skill && <div className="flex px-2 pt-1"><span className="inline-flex max-w-full items-center gap-1 truncate rounded-full bg-muted px-2 py-0.5 text-[11px] text-foreground">Skill: {skill.name}<button type="button" aria-label={`Remove skill ${skill.name}`} onClick={() => setSkill(null)} className="text-muted-foreground hover:text-foreground">×</button></span></div>}
     <ChatComposerTextarea
      product
      data-testid={TID.TEAM_ASK_INPUT}
      name="team-ask-input"
      className="!min-h-[52px] max-md:!min-h-[38px]"
      ref={inputRef}
      value={draft}
      onChange={event => {
       const value = event.target.value
       setDraft(value)
       setRefs(old => old.filter(item => textMentionsReference(value, item)))
       updateTrigger(event.target)
      }}
      onBlur={() => setTrigger(null)}
      onPaste={event => { const images = getClipboardImageFiles(event.clipboardData); if (images.length) { event.preventDefault(); addFiles(images) } }}
      onKeyDown={event => {
       if (trigger && refPicker.current?.handleKeyDown(event.nativeEvent)) { event.preventDefault(); return }
       if (event.key !== 'Enter' || event.nativeEvent.isComposing) return
       if (nextShortcut && nextSteps.steps && (event.ctrlKey || event.metaKey) && !event.shiftKey && !event.altKey) {
        event.preventDefault()
        pickNextOption(nextSteps.steps.options[0])
        return
       }
       if ((event.ctrlKey || event.metaKey) && !event.shiftKey && !event.altKey && working) {
        event.preventDefault()
        if (micState === 'recording') { micRef.current?.stopDictation('queue'); return }
        void send('queue')
        return
       }
       if (!event.shiftKey && !event.ctrlKey && !event.metaKey && !event.altKey) {
        event.preventDefault()
        if (micState === 'recording') { micRef.current?.stopDictation(); return }
        void send('steer')
       }
      }}
      placeholder={!isMobile && working ? `Message ${name}… (↵ steer · ⌘↵ queue)` : `Message ${name}…`}
      aria-label={`Message in ${name}`}
     />
     <ChatComposerControls>
      <span className="flex min-w-0 flex-1 flex-wrap items-center gap-1 max-md:flex-nowrap max-md:overflow-hidden">
       <ComposerAttachButton uploading={uploadingFiles > 0} onAttach={() => { picker.current?.click() }} />
       {runtimeLabel && <span title={sendProject ? 'Project model: ' + runtimeLabel : `Only ${person} can change engine, model or settings`} className="inline-flex min-w-0 max-w-48 items-center gap-1 truncate px-1 text-[11px] text-muted-foreground max-md:max-w-[130px] max-md:text-xs"><CodingCliIcon provider={runtime?.cli || runtime?.engine} className="inline-flex h-3 w-3 shrink-0 items-center" /><span className="truncate">{isMobile ? (runtime?.model_id || runtime?.cli || runtime?.engine) : runtimeLabel}</span></span>}
       {!sendProject && sessionId && <ClaudeAIMirrorControl sessionId={sessionId} projectId={target.project} connection={target.connection} compact />}
      </span>
      <span className="flex shrink-0 items-center gap-1 max-md:gap-1.5">
       {micMounted && <MicButton ref={micRef} profileId="" onText={handleVoiceText} onStateChange={setMicState} chatBusy={working} bannerHost={micBannerHost} shortcutEnabled takesShortcuts canHoldSpace={canHoldSpaceForVoice} />}
       {working && !sendProject && <Button type="button" variant="ghost" size="icon" data-testid={TID.COMPOSER_STOP} aria-label={`Stop ${name}`} title={`Stop ${name}'s current turn`} disabled={stopping} onClick={() => void stopTurn()} className="h-6 w-6 rounded-full p-0 bg-diff-del/15 text-diff-del hover:bg-diff-del/25 hover:text-diff-del max-md:h-10 max-md:w-10 max-md:bg-destructive max-md:text-destructive-foreground max-md:hover:bg-destructive/90 max-md:hover:text-destructive-foreground max-md:[&_svg]:!h-4 max-md:[&_svg]:!w-4">{stopping ? <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" /> : <Square className="h-3 w-3" fill="currentColor" aria-hidden="true" />}</Button>}
       <Button type="submit" variant="ghost" size="xs" data-testid={TID.TEAM_ASK_SEND} data-disabled={!canSend ? 'true' : undefined} aria-label={uploadingFiles > 0 ? 'Sending' : `Send to ${name}`} title={working ? `Send to ${name} (Enter to steer, ⌘↵ to queue)` : `Send to ${name} (Enter)`} disabled={!canSend} className={cn('w-6 border border-border px-0 text-primary hover:bg-muted [&_svg]:size-3.5 max-md:h-10 max-md:w-10 max-md:rounded-full max-md:border-0 max-md:bg-primary max-md:text-primary-foreground max-md:hover:bg-primary/90 max-md:hover:text-primary-foreground max-md:disabled:bg-muted max-md:disabled:text-muted-foreground', working && !sendProject && !canSend && 'max-md:hidden')}>
        {uploadingFiles > 0 && !canSend ? <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" /> : <ArrowUp className="h-3.5 w-3.5" aria-hidden="true" />}
       </Button>
      </span>
     </ChatComposerControls>
    </ChatComposerForm>
    <input ref={picker} type="file" multiple className="hidden" onChange={event => { addFiles(Array.from(event.target.files || [])); event.target.value = '' }} />
    {trigger?.kind === '#' && <Suspense fallback={null}><CrewReferencePicker ref={refPicker} isOpen onClose={closeRefPicker} onSelectCrew={selectRef} listId={`pair-refs-${agentId}`} onActiveOptionChange={noActiveOption} searchQuery={trigger.query} position={pickerPosition} source={refSource} /></Suspense>}
    {showSkills && <Suspense fallback={null}><NativeSkillPicker catalog={skills.catalog} loading={skills.loading} error={skills.error} refresh={() => loadRefs(true)} close={() => { setShowSkills(false); inputRef.current?.focus() }} choose={choice => { setSkill(choice); setShowSkills(false); inputRef.current?.focus() }} /></Suspense>}
   </ChatComposerArea>
  </ChatComposerBand>
 </section>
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
 const [pairEnded, setPairEnded] = useState<{ scope: string; message: string; revoked?: boolean; expired?: boolean; isPrivate?: boolean; viewOnly?: boolean } | null>(null)
 const wasPairScopeRef = useRef<string>('')
 const wasViewOnlyScopeRef = useRef<string>('')
 const sawNonWritableAfterRevokeRef = useRef(false)
 const expiredDispatchedRef = useRef('')
 const pairScope = tabId
 const unifiedShare = Boolean(identity?.unifiedShare)
 const countdown = usePairCountdown(unifiedShare ? identity?.pairExpiresAt : undefined)
 const sessionExpired = Boolean(countdown?.expired)
 const canPairWriteNow = Boolean(identity?.canPairWrite) && !sessionExpired
 const pairViewOnlyNow = Boolean(identity?.pairViewOnly) && !sessionExpired
 const pairRevokedNow = Boolean(pairEnded && pairEnded.scope === pairScope && pairEnded.revoked) || sessionExpired

 useEffect(() => {
  if (!sessionExpired || !identity?.ask.target) return
  const key = `${pairScope}:${identity.pairExpiresAt || ''}`
  if (expiredDispatchedRef.current === key) return
  expiredDispatchedRef.current = key
  if (typeof window !== 'undefined') {
   window.dispatchEvent(new CustomEvent('agentworks:team-updated', { detail: { own: true, project: identity.ask.target.localProject || identity.ask.target.project } }))
  }
 }, [sessionExpired, pairScope, identity?.pairExpiresAt, identity?.ask.target])

 useEffect(() => {
  if (pairViewOnlyNow) wasViewOnlyScopeRef.current = pairScope
  else if (wasViewOnlyScopeRef.current && wasViewOnlyScopeRef.current !== pairScope) wasViewOnlyScopeRef.current = ''
  if (canPairWriteNow) {
   wasPairScopeRef.current = pairScope
   wasViewOnlyScopeRef.current = ''
   if (sawNonWritableAfterRevokeRef.current) {
    sawNonWritableAfterRevokeRef.current = false
    setPairEnded(old => (old && old.scope === pairScope ? null : old))
   } else {
    setPairEnded(old => (old && old.scope === pairScope && !old.revoked ? null : old))
   }
   return
  }
  sawNonWritableAfterRevokeRef.current = true
  if (identity && wasPairScopeRef.current === pairScope) {
   wasPairScopeRef.current = ''
   const owner = identity.person || 'The owner'
   const isPrivate = !identity.inTeam && !identity.readable
   const message = sessionExpired
    ? 'This shared session ended.'
    : unifiedShare
     ? isPrivate
      ? `${owner} ended this shared session. This chat is private again.`
      : identity.pairViewOnly
       ? `${owner} changed your access to View only.`
       : identity.projectBuilderRead && !identity.ask.address
        ? `${owner} ended this shared session — you can still read this chat.`
        : `${owner} ended this shared session.`
     : isPrivate
      ? `${owner} stopped pairing. This chat is private again.`
      : identity.pairViewOnly
       ? `${owner} changed your access to View only.`
       : identity.projectBuilderRead && !identity.ask.address
        ? `${owner} stopped pairing — you can still read this chat.`
        : identity.readable
         ? `${owner} stopped pairing — teammates can still ask and read this chat.`
         : `${owner} stopped pairing.`
   setPairEnded(old => (old && old.scope === pairScope
    ? { scope: pairScope, message: old.message, expired: old.expired ?? sessionExpired, isPrivate: old.isPrivate ?? isPrivate, viewOnly: old.viewOnly ?? identity.pairViewOnly }
    : { scope: pairScope, message, expired: sessionExpired, isPrivate, viewOnly: identity.pairViewOnly }))
  } else if (pairEnded && pairEnded.scope === pairScope) {
   const isPrivate = identity ? (!identity.inTeam && !identity.readable) : pairEnded.isPrivate
   if (isPrivate && pairEnded.viewOnly) {
    setPairEnded(null)
   } else if (pairEnded.expired && !sessionExpired && pairViewOnlyNow) {
    // Owner granted a fresh, unexpired View-only share after an earlier timed session expired.
    setPairEnded(null)
   } else if (pairEnded.revoked) {
    const viewOnly = identity?.pairViewOnly ? true : isPrivate ? false : pairEnded.viewOnly
    if (isPrivate !== pairEnded.isPrivate || viewOnly !== pairEnded.viewOnly) {
     setPairEnded({ ...pairEnded, isPrivate, viewOnly })
    }
   }
  } else if (pairEnded && pairEnded.scope !== pairScope) {
   setPairEnded(null)
  }
 }, [canPairWriteNow, pairViewOnlyNow, pairScope, sessionExpired, unifiedShare, identity?.person, identity?.readable, identity?.inTeam]) // eslint-disable-line react-hooks/exhaustive-deps

 if(!identity)return null
 const {name,person,place,online,working,ask,runtime,readable,own,canPairWrite,agentId,sessionId}=identity
 const composerActions = undefined
 const todoBar = sessionId ? <TodoBar key={sessionId} sessionId={sessionId} busy={Boolean(working)} /> : undefined
 const openSwitchToAsk = () => {
  if (ask.target && identity.directAskAgent) {
   openAskAgent(identity.project || '', ask.target, identity.directAskAgent)
  }
 }
 const canSwitchToAsk = Boolean(unifiedShare && identity.canAskSeparately && ask.target && identity.directAskAgent)
 const switchToAskButton = canSwitchToAsk ? (
  <button type="button" data-testid="switch-to-ask-button" onClick={openSwitchToAsk} className="shrink-0 rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground hover:bg-primary/90">Switch to Ask</button>
 ) : null
 const canPairLive = Boolean(canPairWrite && !pairRevokedNow && online !== false && ask.target && agentId)
 if (canPairLive && ask.target && agentId) {
  return <>
   <SharedChatComposer tabId={tabId} sessionId={sessionId} target={ask.target} agentId={agentId} name={name} person={person} place={place} working={Boolean(working)} runtime={runtime} joined={Boolean(identity.pair?.joined)} startedAt={identity.pair?.started_at}
    onPairEnded={(message, code) => {
     wasPairScopeRef.current = ''
     sawNonWritableAfterRevokeRef.current = false
     const expired = isPairExpiredCode(code)
     const downgradedToView = isPairDowngradedToViewCode(code)
     const revokedCode = isPairRevokedCode(code)
     const isPrivate = !downgradedToView && (revokedCode || (!identity.readable && !identity.inTeam))
     setPairEnded({
      scope: pairScope,
      message: expired
       ? 'This shared session ended.'
       : message || (unifiedShare
        ? isPrivate
         ? `${person || 'The owner'} ended this shared session. This chat is private again.`
         : downgradedToView
          ? `${person || 'The owner'} changed your access to View only.`
          : `${person || 'The owner'} ended this shared session.`
        : isPrivate
         ? `${person || 'The owner'} stopped pairing. This chat is private again.`
         : downgradedToView
          ? `${person || 'The owner'} changed your access to View only.`
          : identity.projectBuilderRead && !identity.ask.address
           ? `${person || 'The owner'} stopped pairing — you can still read this chat.`
           : `${person || 'The owner'} stopped pairing — teammates can still ask and read this chat.`),
      revoked: true,
      expired,
      isPrivate,
      viewOnly: downgradedToView,
     })
    }} />
  </>
 }
 const activePairEnded = pairEnded && pairEnded.scope === pairScope ? pairEnded : null
 const endedViewOnly = wasViewOnlyScopeRef.current === pairScope
 if (sessionExpired || activePairEnded?.expired) {
  return <div role="status" data-testid="shared-session-ended" className="mx-3 my-3">
   <ModeStrip mode="private" title={activePairEnded?.message || 'This shared session ended.'} actions={<span className="flex flex-wrap items-center gap-1.5">
    {switchToAskButton}
    {identity.project && <button type="button" onClick={() => openAppProduct({ surface: 'work', id: identity.project! })} className="shrink-0 rounded-md border border-border bg-background px-2.5 py-1 text-xs font-medium text-foreground hover:bg-muted">Back to my chat</button>}
   </span>}>
    {canSwitchToAsk ? 'You can still ask this agent separately without reading its chat history.' : 'Your access to this live chat has ended.'}
   </ModeStrip>
  </div>
 }
 if (activePairEnded?.isPrivate || (!identity.inTeam && !canPairWrite && !readable)) {
  const defaultPrivateTitle = endedViewOnly
   ? (unifiedShare ? `Access ended. Ask ${person || 'the owner'} to share this chat again.` : `Access ended. Ask ${person || 'the owner'} to pair with you again.`)
   : `${person || 'The owner'} keeps this chat private.`
  return <div role="status" className="mx-3 my-3"><ModeStrip mode="private" title={activePairEnded?.message || defaultPrivateTitle} actions={<span className="flex flex-wrap items-center gap-1.5">
   {switchToAskButton}
   {identity.project && <button type="button" onClick={() => openAppProduct({ surface: 'work', id: identity.project! })} className="shrink-0 rounded-md border border-border bg-background px-2.5 py-1 text-xs font-medium text-foreground hover:bg-muted">Back to my chat</button>}
  </span>}>{canSwitchToAsk ? 'You can still ask this agent separately.' : 'You see its card only.'}</ModeStrip></div>
 }
 const canQuick = Boolean(readable && ask.address && own.length)
 if (canPairWrite && !pairRevokedNow && online === false && (unifiedShare || !canQuick)) {
  return <div role="status" data-testid="full-chat-offline-notice" className="mx-3 my-3 flex items-center gap-3 rounded-xl border border-amber-500/35 bg-amber-500/10 px-4 py-3 text-xs text-foreground">
   <WifiOff aria-hidden="true" className="h-4 w-4 shrink-0 text-amber-600 dark:text-amber-400" />
   <span className="min-w-0 flex-1 font-medium">{unifiedShare ? `${person ? `${person}'s` : 'The owner’s'} Mac is offline — can't reply right now.` : `${person ? `${person}'s` : 'The owner’s'} Mac is offline. Messaging here resumes automatically when it’s back online.`}</span>
   {identity.project && <button type="button" onClick={() => openAppProduct({ surface: 'work', id: identity.project! })} className="shrink-0 rounded-md border border-border bg-background px-2.5 py-1 text-xs font-medium text-foreground hover:bg-muted">Back to my chat</button>}
  </div>
 }
 // Private (owner, 7 Dec): the server keeps the chat private. A chat whose copy is only briefly unreadable (a Team view
 // reload) stays in Ask so open answers aren't lost.
 if (!canPairWrite && identity.hidden) {
  return <TeammateAsk target={ask.target} address={ask.address} name={name} person={person} where={place} online={online} enabled={ask.enabled} agent={runtime} own={own} beforeSend={composerActions} share="private" scope={`${tabId}:${ask.address||''}`} questions={identity.questions} questionsOnly={identity.questionsOnly}/>
 }
 // View-only flow (#8491 co-owner read & #8510 invited View only): no direct composer.
 // Only explicitly invited View-only teammates with server can_message=true get Ask; co-owners without an invitation stay read-only.
 const viewOnlyFlow = Boolean(
  identity.pairViewOnly ||
  (identity.projectBuilderRead && !canPairWrite && !ask.address) ||
  (pairRevokedNow && !activePairEnded?.isPrivate && activePairEnded?.viewOnly)
 )
 if (viewOnlyFlow) {
  const canAskViaOwnAgent = Boolean(identity.pairViewOnly && identity.canMessage && !identity.teamState.error)
  const askThroughOwnAgent = (question = '') => {
   const project = identity.project || ''
   const drafted =
    (project && fillAskFromMyAgentDraft(project, person, name, ask.address, question)) ||
    fillAskFromMyAgentDraft('', person, name, ask.address, question)
   if (!drafted) {
    useChatStore.getState().addToast('Open one of your own agents first.', 'info')
    if (project) openAppProduct({ surface: 'work', id: project })
   }
  }
  const openSeparateAsk = (question = '') => {
   if (unifiedShare && ask.target && identity.directAskAgent) {
    openAskAgent(identity.project || '', ask.target, question ? { ...identity.directAskAgent, initialQuestion: question } : identity.directAskAgent)
    return
   }
   askThroughOwnAgent(question)
  }
  return <>
   {activePairEnded && <div role="status" className="mx-3 mt-2 flex items-center gap-2 rounded-lg border border-amber-500/40 bg-amber-500/10 px-3 py-2 text-xs text-foreground">
    <span className="h-2 w-2 shrink-0 rounded-full bg-amber-500" aria-hidden="true" />
    <span className="min-w-0 flex-1 font-medium">{activePairEnded.message}</span>
    <button type="button" onClick={() => setPairEnded(null)} className="shrink-0 text-[11px] text-muted-foreground hover:text-foreground">Dismiss</button>
   </div>}
   {canAskViaOwnAgent && !unifiedShare && !!identity.questions?.length && <div role="group" aria-label="Questions you can ask" className="mx-3 mt-2 flex flex-wrap items-center gap-1">
    {identity.questionsOnly && <span className="text-[11px] text-muted-foreground">{name} answers only these:</span>}
    {identity.questions.map(question => <button key={question} type="button" onClick={() => askThroughOwnAgent(question)}
     className="max-w-full truncate rounded-full border border-border bg-background px-2 py-0.5 text-xs text-foreground hover:bg-muted">{question}</button>)}
   </div>}
   <div role="status" className="mx-3 my-3">
    <ModeStrip mode="view" title={`View only · ${person || 'Teammate'}’s chat`} actions={<span className="flex flex-wrap items-center gap-1.5">
     {!unifiedShare && sessionId && <ClaudeAIMirrorControl sessionId={sessionId} projectId={identity.project} connection={ask.target?.connection} compact />}
     {canAskViaOwnAgent
      ? unifiedShare
       ? <button type="button" data-testid="ask-separately-button" onClick={() => openSeparateAsk()} className="shrink-0 rounded-md border border-border bg-background px-2.5 py-1 text-xs font-medium text-foreground hover:bg-muted">Ask separately</button>
       : <button type="button" onClick={() => askThroughOwnAgent()} className="shrink-0 rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground hover:bg-primary/90">Ask through my agent</button>
      : identity.project && <button type="button" onClick={() => openAppProduct({ surface: 'work', id: identity.project! })} className="shrink-0 rounded-md border border-border bg-background px-2.5 py-1 text-xs font-medium text-foreground hover:bg-muted">Back to my chat</button>}
    </span>}>
     {canAskViaOwnAgent
      ? (unifiedShare ? `Keeps your Q&A outside ${person || 'the owner'}'s chat.` : 'No typing in this chat. Ask through your own agent.')
      : (unifiedShare ? `You can read this chat. Replying needs Read & reply access from ${person || 'its owner'}.` : `You can read this chat. Typing needs Pairing from ${person || 'its owner'}.`)}
    </ModeStrip>
   </div>
  </>
 }
 const offlinePairNote = canPairWrite && !pairRevokedNow && online === false
  ? `${person}'s Mac is offline. Ask about its work from the saved copy; the shared chat box comes back when ${person}'s Mac is online.`
  : undefined
 return <>
  {activePairEnded && <div role="status" className="mx-3 mt-2 flex items-center gap-2 rounded-lg border border-amber-500/40 bg-amber-500/10 px-3 py-2 text-xs text-foreground">
   <span className="h-2 w-2 shrink-0 rounded-full bg-amber-500" aria-hidden="true" />
   <span className="min-w-0 flex-1 font-medium">{activePairEnded.message}</span>
   {switchToAskButton}
   <button type="button" onClick={() => setPairEnded(null)} className="shrink-0 text-[11px] text-muted-foreground hover:text-foreground">Dismiss</button>
  </div>}
  <TeammateChatAskAbout target={ask.target} address={ask.address} name={name} person={person} online={online} enabled={ask.enabled} canAsk={canQuick && !identity.hidden} own={own} project={identity.project} scope={`${tabId}:${ask.address||''}`} note={offlinePairNote || note} pairAction={composerActions} todoBar={todoBar}/>
 </>
}

export type OwnAskAgent={name:string;address:string;runtime:AskAgentRuntime;ready?:boolean;used?:boolean}

export function buildAskForMePrompt(person: string, name: string, address: string, question: string): string {
 return `Ask ${person ? `${person}'s` : 'the'} agent ${name} this for me with your AgentWorks messages tool (action "ask", target ${address}), sending my question word for word, wait for its reply (read the returned inbox with action "read"), then give me its answer in plain words and say it came from ${name}. Don't do the work yourself. My question: ${question}`
}

/** Ask from the Team panel and terminal views (owner, 6 Dec, #6067: messages are for agents). Your own agent (self)
 * is messaged directly. A teammate's agent is asked by one of your own In-team agents, which brings the answer back
 * here; with none of yours in the Team, there is nothing to ask with. */
export function TeammateAsk({target,address,name,person='',where,online,enabled,scope,agent,note,self=false,own=[],actions,beforeSend,share,questions,questionsOnly}:{target?:TeamTarget;address?:string;name:string;person?:string;where:string;online?:boolean;enabled:boolean;scope:string;agent?:AskAgentRuntime;note?:string;self?:boolean;own?:OwnAskAgent[];actions?:ReactNode;beforeSend?:ReactNode;share?:'private';questions?:string[];questionsOnly?:boolean}) {
 const offline=online===false
 if(self){
  const placeholder=offline?`Message ${name}. It answers when it's back online.`:`Message ${name}. It answers here.`
  const footerNote=!enabled?`You can't ask ${name} right now.`:offline?`${where.charAt(0).toUpperCase()}${where.slice(1)} is offline. Your message reaches it when it's back.`:undefined
  return <AgentAskThread target={target} address={address} label={`Ask ${name}`} scope={scope} thread="agent" enabled={enabled} sender={name} agent={agent} placeholder={placeholder} note={note}>
   {footerNote}
  </AgentAskThread>
 }
 const helper=own[0]
 const owner=person||'The owner'
 const privateTitle=share==='private'?`${owner} keeps this chat private.`:`${name}'s chat isn't open to read here.`
 if(!helper)return <div className={note?'flex min-h-0 flex-1 flex-col':''}>
  {note&&<p role="note" className="flex flex-1 items-center justify-center px-4 py-3 text-center text-sm text-muted-foreground">{note}</p>}
  <div className="mx-3 my-3"><ModeStrip mode="private" title={privateTitle} actions={<>{actions}{beforeSend}</>}>To ask {name}, share one of your own agents with this Team. Your agent asks it for you and brings back the answer.</ModeStrip></div>
 </div>
 // Private mode (owner, 7 Dec): grey strip, your agent asks it for you; Fork and Ask to pair sit in the strip.
 const strip=<ModeStrip mode="private" title={privateTitle} actions={<>{actions}{beforeSend}</>}>Your agent “{helper.name}” asks it for you, and {person||'the owner'}'s rules decide the answer.</ModeStrip>
 return <AgentAskThread target={target} address={helper.address} label={`Ask ${name}`} scope={scope} thread={`relay:${helper.address}`} enabled={enabled&&!!address} sender={helper.name} chip={<></>} top={strip} mode="private" sendLabel="Ask for me" questions={questions} questionsOnly={questionsOnly}
  placeholder={offline?`What should your agent ask ${name}? (it answers when it's back online)`:`What should your agent ask ${name}?`} wrap={question=>buildAskForMePrompt(person,name,address||'',question)} note={note}>
  {!enabled?`You can't ask ${name} right now.`:undefined}
 </AgentAskThread>
}

/** Not-paired box in a teammate's chat (owner, 6 Dec, #6065): asks about the chat through your own In-team agent
 * (picked silently: own is ranked ready + used first). Answers show in the panel above, kept by this
 * agent's address so a Team view reload that briefly drops it doesn't close them. Ask to pair sits beside Send. */
function TeammateChatAskAbout({target,address,name,person,online,enabled,canAsk,own,project,scope,note,pairAction,todoBar}:{target?:TeamTarget;address?:string;name:string;person:string;online?:boolean;enabled:boolean;canAsk:boolean;own:OwnAskAgent[];project?:string;scope:string;note?:string;pairAction?:ReactNode;todoBar?:ReactNode}) {
 const helper=canAsk?own[0]:undefined
 const about=useRef(address||'');if(address)about.current=address
 const [answers,setAnswers]=useState<QuickAnswerItem[]>(()=>about.current?quickAnswers(about.current):[])
 const [openAnswer,setOpen]=useState<QuickAnswerItem|null>(()=>about.current?openQuickAnswer(about.current):null),[earlierOpen,setEarlierOpen]=useState(false)
 useEffect(()=>{setAnswers(about.current?quickAnswers(about.current):[]);setOpen(about.current?openQuickAnswer(about.current):null);setEarlierOpen(false)},[about.current]) // eslint-disable-line react-hooks/exhaustive-deps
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
  // Nothing to ask with: you need one of your agents in this Team.
  return <>{above}<div className="mx-3 my-3"><ModeStrip mode="ask" title="View · Ask your own agent privately" actions={<>
   {project&&<button type="button" onClick={()=>openAppProduct({surface:'work',id:project})} className="shrink-0 rounded-md border border-border bg-background px-2.5 py-1 text-xs font-medium hover:bg-muted">Go to my agents</button>}
   {pairAction}
  </>}>To ask about this chat, share one of your own agents with this Team.</ModeStrip></div></>
 }
 const earlierButton=!above&&answers.length>0?<button type="button" className="text-xs text-muted-foreground underline-offset-2 hover:text-foreground hover:underline" onClick={()=>setEarlierOpen(true)}>Earlier answers ({answers.length})</button>:undefined
 // Ask mode (owner, 7 Dec): blue strip; answers come from what the agent already said, so it isn't interrupted.
 const top=<>{todoBar}{earlierButton&&<div className="mb-1 flex justify-end px-0.5">{earlierButton}</div>}<ModeStrip mode="ask" title="View · Ask your own agent privately" actions={<>{pairAction}</>}>Answers come from what {name} has already said. {name} isn't interrupted and doesn't see your question.</ModeStrip></>
 return <AgentAskThread target={target} address={helper.address} label={`Ask about ${name}'s work`} scope={scope} thread={`quick:${helper.address}`} enabled={enabled} sender={helper.name}
  top={top} chip={<></>} mode="ask" sendLabel="Ask" placeholder={online===false?`Ask about ${name}'s work… (answered from the saved copy)`:`Ask about ${name}'s work…`}
  wrap={question=>buildAskAboutPrompt(person,name,address||'',question)} note={note} onSent={sent} above={above}/>
}
