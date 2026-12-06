import { useEffect, useState, type ReactNode } from 'react'
import { Loader2, X } from 'lucide-react'
import { MarkdownRenderer } from '../../components/ui/MarkdownRenderer'
import { copyToClipboard } from '../../utils/textUtils'
import { fillLastAgentDraft } from '../../utils/agentPurposeDraft'
import { useChatStore } from '../../stores/useChatStore'
import { type TeamTarget } from './teamApi'
import { TID } from '../../testids'
import { getAccountScopedStorageKey } from '../../utils/chatIdentity'

/** One Quick answer (owner, 29 Nov mockup "Quick answer panel"): your question, which of your agents answers, and the
 * conversation its answer arrives in. The answer itself stays on the server in that conversation; this list only
 * remembers which conversations were Quick answers about this agent, so they survive a reload. */
export type QuickAnswerItem = { inbox:string; message?:string; question:string; helper:string; at:number }
type Mail = { messages?:Array<{ message_id:string; message:string; sender?:string; reply_status?:string }> }
type Read = (target:TeamTarget, args:Record<string,unknown>)=>Promise<Mail>

const KEEP = 20
const storeKey = (about:string) => getAccountScopedStorageKey(`agentworks:quick-answers:${about}`)

export function quickAnswers(about:string): QuickAnswerItem[] {
 try { const saved=JSON.parse(localStorage.getItem(storeKey(about))||'[]'); return Array.isArray(saved)?saved:[] } catch { return [] }
}
export function saveQuickAnswer(about:string, item:QuickAnswerItem): QuickAnswerItem[] {
 const next=[item,...quickAnswers(about).filter(old=>old.inbox!==item.inbox)].slice(0,KEEP)
 try { localStorage.setItem(storeKey(about),JSON.stringify(next)) } catch { /* shown for this view only */ }
 return next
}

// The open answer is kept too, so the panel stays open until dismissed even when the Team view redraws this box.
const openKey = (about:string) => getAccountScopedStorageKey(`agentworks:quick-answer-open:${about}`)
export function openQuickAnswer(about:string): QuickAnswerItem|null {
 try { const inbox=localStorage.getItem(openKey(about)); return inbox?quickAnswers(about).find(item=>item.inbox===inbox)||null:null } catch { return null }
}
export function keepQuickAnswerOpen(about:string, item:QuickAnswerItem|null) {
 try { if(item)localStorage.setItem(openKey(about),item.inbox); else localStorage.removeItem(openKey(about)) } catch { /* shown for this view only */ }
}

const POLL_MS = 4000
const panel = 'mx-3 mb-2 flex max-h-[45vh] flex-col rounded-xl border border-blue-200 bg-blue-50/60 shadow-sm dark:border-blue-900 dark:bg-blue-950/30'
const head = 'flex shrink-0 items-center gap-2 px-3 pb-1 pt-2 text-xs text-blue-700 dark:text-blue-300'
const small = 'rounded-md border border-border bg-background px-2.5 py-0.5 text-xs hover:bg-muted'
const closeButton = 'rounded p-0.5 text-muted-foreground hover:bg-muted'

/** The /btw panel's look above the Ask box: the question, "<helper> is reading <agent>'s chat…", then the answer, which
 * stays until dismissed. Its answer is read from its own conversation, so a Team view reload never hides it. */
export function QuickAnswerPanel({target,read,name,item,earlier,onDismiss,onEarlier,onAskAgent,askLabel,extraAction}:{target?:TeamTarget;read:Read;name:string;item:QuickAnswerItem;earlier:number;onDismiss:()=>void;onEarlier:()=>void;onAskAgent?:(question:string)=>void;askLabel?:string;extraAction?:ReactNode}) {
 const [answer,setAnswer]=useState(''),[statusLine,setStatusLine]=useState(''),[error,setError]=useState(''),[copied,setCopied]=useState(false)
 const isSummary=item.question==='Summarize'||item.question==='Catch me up'
 useEffect(()=>{setAnswer('');setStatusLine('');setError('');setCopied(false)},[item.inbox])
 useEffect(()=>{
  if(!target||answer||error)return
  let active=true,timer:ReturnType<typeof setTimeout>|undefined
  const tick=async()=>{
   if(document.hidden){if(active)timer=setTimeout(()=>void tick(),POLL_MS);return}
   try{
    const data=await read(target,{action:'read',inbox_id:item.inbox,limit:30})
    if(!active)return
    // The last thing your agent sent back is its answer; Mac delivery notices carry reply_status (#5272, #6018).
    const replies=(data.messages||[]).filter(row=>row.message_id!==item.message&&row.sender!=='You'&&row.message?.trim())
    const latest=replies[replies.length-1]
    if(latest){
     if(latest.reply_status==='blocked'){setError(latest.message);setStatusLine('');return}
     if(latest.reply_status==='in_progress'){setStatusLine(latest.message);setError('')}
     else{setAnswer(latest.message);setStatusLine('');setError('');return}
    }else{setError('')}
   }catch(cause){if(active)setError(cause instanceof Error?cause.message:'Could not read the answer.')}
   if(active)timer=setTimeout(()=>void tick(),POLL_MS)
  }
  const onVisible=()=>{if(!document.hidden&&active){if(timer)clearTimeout(timer);void tick()}}
  document.addEventListener('visibilitychange',onVisible)
  void tick()
  return()=>{active=false;document.removeEventListener('visibilitychange',onVisible);if(timer)clearTimeout(timer)}
 },[target,item.inbox,item.message,answer,error,read])
 useEffect(()=>{
  const onKey=(event:KeyboardEvent)=>{if(event.key==='Escape'&&!event.defaultPrevented)onDismiss()}
  window.addEventListener('keydown',onKey)
  return()=>window.removeEventListener('keydown',onKey)
 },[onDismiss])
 const continueInOwnAgent=()=>{
  const localProject=target?.localProject||target?.project||''
  const prompt=`Following up on ${name}'s chat: `
  if(fillLastAgentDraft(localProject,prompt)||fillLastAgentDraft('',prompt))onDismiss()
  else useChatStore.getState().addToast('Open one of your own agents first.','info')
 }
 return <div data-testid="quick-answer-panel" data-status={answer?'done':error?'error':'answering'} className={panel}>
  <div className={head}>
   <span className="font-semibold" title={`Answered by your ${item.helper}`}>{isSummary?'Summary':'Answer'}</span>
   <span className="min-w-0 truncate text-muted-foreground">· from {name}&apos;s chat · {name} isn&apos;t interrupted</span>
   {earlier>1&&<button type="button" className="ml-auto shrink-0 underline-offset-2 hover:underline" onClick={onEarlier}>Earlier ({earlier})</button>}
   <button type="button" aria-label={isSummary?'Dismiss summary':'Dismiss answer'} title="Dismiss (Esc)" className={`${earlier>1?'':'ml-auto '}${closeButton}`} onClick={onDismiss}><X className="h-3.5 w-3.5"/></button>
  </div>
  {!isSummary&&<div className="shrink-0 px-3 text-[12.5px] text-muted-foreground">{item.question}</div>}
  <div data-testid={TID.TEAM_ASK_ANSWER} data-status={answer?'done':error?'error':'running'} className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-3 pb-2 pt-1.5 text-[13.5px]">
   {answer?<MarkdownRenderer content={answer} untrustedContent disablePathLinking copyableCode/>
    :error?<span className="text-red-600 dark:text-red-400">{error}</span>
    :<span className="inline-flex items-center gap-1.5 text-muted-foreground"><Loader2 className="h-3 w-3 animate-spin"/>{statusLine||`Reading ${name}'s chat…`}</span>}
  </div>
  {answer&&<p className="shrink-0 px-3 pb-1.5 text-[11.5px] text-muted-foreground">From {name}&apos;s chat up to {new Date(item.at).toLocaleTimeString([],{hour:'2-digit',minute:'2-digit'})} · Tip: continue in your own agent for deeper follow-up questions.</p>}
  <div className="flex shrink-0 flex-wrap items-center gap-1.5 border-t border-blue-100 px-3 pb-2.5 pt-2 dark:border-blue-900">
   <button type="button" className={small} onClick={onDismiss}>Dismiss</button>
   {answer&&<button type="button" className={`${small} border-blue-200 text-blue-700 dark:border-blue-900 dark:text-blue-300`} title="Draft a follow-up in your own agent — it knows your context and asks better questions" onClick={continueInOwnAgent}>Continue in my agent</button>}
   {!isSummary&&onAskAgent&&<button type="button" className={`${small} border-blue-200 text-blue-700 dark:border-blue-900 dark:text-blue-300`} onClick={()=>onAskAgent(item.question)}>{askLabel || `Ask ${name} this`}</button>}
   {answer&&<button type="button" className={small} onClick={async()=>setCopied(await copyToClipboard(answer))}>{copied?'Copied':'Copy'}</button>}
   {extraAction}
   <span className="ml-auto text-[11px] text-muted-foreground">Esc to dismiss</span>
  </div>
 </div>
}

/** Earlier Quick answers about this agent, newest first; one click opens it again. */
export function QuickAnswerHistory({name,items,onOpen,onClose}:{name:string;items:QuickAnswerItem[];onOpen:(item:QuickAnswerItem)=>void;onClose:()=>void}) {
 return <div data-testid="quick-answer-history" className={panel}>
  <div className={head}>
   <span className="font-semibold">Your questions about {name}</span>
   <button type="button" aria-label="Close" className={`ml-auto ${closeButton}`} onClick={onClose}><X className="h-3.5 w-3.5"/></button>
  </div>
  <div className="min-h-0 overflow-y-auto">
   {items.map(item=><button key={item.inbox} type="button" onClick={()=>onOpen(item)} className="flex w-full gap-2 border-t border-blue-100 px-3 py-1.5 text-left text-[13px] hover:bg-blue-100/60 dark:border-blue-900 dark:hover:bg-blue-900/30">
    <span className="min-w-0 flex-1 truncate">{item.question}</span>
    <span className="shrink-0 text-[11px] text-muted-foreground">{when(item.at)}</span>
   </button>)}
  </div>
 </div>
}

function when(at:number): string {
 const date=new Date(at)
 return date.toDateString()===new Date().toDateString()?date.toLocaleTimeString([],{hour:'2-digit',minute:'2-digit'}):date.toLocaleDateString([],{month:'short',day:'numeric'})
}
