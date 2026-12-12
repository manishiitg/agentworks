import { useEffect, useState } from 'react'
import { teamError, type TeamTabState } from './teamApi'
import { useTeamActivity, type TeamNeed, type TeamNeedAnswer } from './TeamActivity'
import { TaskAttachments, type TaskFile, type TaskFileContent } from './TaskAttachments'
import { RunProblemCardView, useRunProblems } from './RunProblems'
import { formatRelativeIso } from '../../utils/relativeTime'
import { TID } from '../../testids'

function needButtonTestId(label: string): string | undefined {
 if (/^approve\b/i.test(label)) return TID.NEEDS_YOU_APPROVE
 if (/change/i.test(label)) return TID.NEEDS_YOU_CHANGES
 if (/ask my agent/i.test(label)) return TID.NEEDS_YOU_ASK_AGENT
 return undefined
}

/**
 * The side panel's Needs-you box (owner, 23 Nov, reversing 19 Nov): at the very top, only while something waits on
 * the person. The newest card is open; the rest fold under "Show N more". It also feeds the Team row's count. The same
 * cards stay in the Team monitor; answering in either clears both. Cards come from the Team, so with the Team off
 * there are none.
 */
export function CrewActivitySection({projectId,team,onNeedsCount,onAsk,enabled=true}:{projectId:string;team:TeamTabState;onNeedsCount?:(count:number)=>void;onAsk?:(message:string)=>void;enabled?:boolean}) {
 const on=enabled&&!!team.view?.team.on&&!!team.target&&!team.error
 const activity=useTeamActivity(on?team.target:undefined,projectId,on)
 const mine=(on?activity.view?.needs||[]:[]).filter(need=>need.for_me)
 // Missed and failed workflow runs are the owner's own cards, with or without a Team (#3617).
 const runs=useRunProblems(projectId,enabled)
 const waiting=mine.length+runs.cards.length
 useEffect(()=>{onNeedsCount?.(waiting)},[onNeedsCount,waiting])
 const [open,setOpen]=useState(true)
 const [all,setAll]=useState(false)
 if(!waiting)return null
 const shown=all?mine:mine.slice(0,1)
 return <section aria-label="Needs you" className="mb-2 overflow-hidden rounded-lg border border-amber-500/50 bg-amber-50/60 text-xs dark:bg-amber-500/5">
  <button type="button" aria-expanded={open} onClick={()=>setOpen(!open)} className="flex w-full items-center gap-1.5 px-2.5 py-1.5 text-left text-xs font-semibold text-amber-800 dark:text-amber-300">
   <span aria-hidden>⚠</span><span>Needs you</span><span className="ml-auto text-[11px] font-normal text-amber-700/80 dark:text-amber-300/80">{waiting>1&&`${waiting} waiting `}{open?'▾':'▸'}</span>
  </button>
  {open&&<><ol className="divide-y divide-amber-500/20 border-t border-amber-500/20">{runs.cards.map(card=><RunProblemCardView key={card.id} card={card} press={runs.press} onAsk={onAsk}/>)}{shown.map(need=><NeedCard key={need.id} need={need} onAnswer={activity.answer} openFile={activity.openFile}/>)}</ol>
   {mine.length>1&&!all&&<button type="button" onClick={()=>setAll(true)} className="w-full border-t border-amber-500/20 py-1 text-[11px] text-muted-foreground hover:text-foreground">Show {mine.length-1} more</button>}</>}
 </section>
}

export type NeedAnswer=(need:string,button:string,helper?:string,comment?:string)=>Promise<TeamNeedAnswer>
export type NeedFile=(need:string,file:TaskFile)=>Promise<TaskFileContent>

/** One pinned Needs-you card: who asks, the question in full, then the answer buttons (the first is the main one) and
 * Dismiss. Only the person asked gets buttons; everyone else sees who it waits on. Its links and files (a PR, a plan
 * .md) open on the card. */
export function NeedCard({need,onAnswer,openFile}:{need:TeamNeed;onAnswer?:NeedAnswer;openFile?:NeedFile}) {
 const [busy,setBusy]=useState('')
 const [note,setNote]=useState('')
 const [full,setFull]=useState(false)
 // The picker remembers which button asked for it: Ask my agent, or a handover's Start with my agent (#7449).
 const [choose,setChoose]=useState<{button:string;agents:NonNullable<TeamNeedAnswer['choose_agent']>}>()
 // A handover's Reply and Not now… open a note box first (#7449 phase 2); the server decides what each does.
 const [writing,setWriting]=useState<''|'Reply'|'Not now'>('')
 const click=async(button:string,helper?:string,comment?:string)=>{
  if(!onAnswer)return
  setBusy(button);setNote('')
  try {const out=await (comment===undefined?onAnswer(need.id,button,helper):onAnswer(need.id,button,helper,comment));setChoose(out.choose_agent?{button,agents:out.choose_agent}:undefined);if(!out.choose_agent){setNote(out.note||'');setWriting('')}}
  catch(e){setNote(teamError(e))}
  finally{setBusy('')}
 }
 // A handover (#7449) offers Start with my agent, Reply, and its own Not now with a reason.
 const handover=need.buttons.some(label=>label.toLowerCase()==='start with my agent')
 const ownAgentTitle=(label:string)=>label==='Ask my agent'?`Hand this to one of your own agents: it handles it and answers ${need.agent} for you`:label==='Start with my agent'?`One of your own agents starts on it and tells ${need.agent} how it goes`:undefined
 const long=(need.message?.length||0)>280
 const answering=need.for_me&&!!onAnswer
 const button='rounded-md px-2.5 py-1 text-xs font-medium disabled:opacity-50'
 const showLink=!need.links&&!need.files&&!!need.link
 return <li data-testid={TID.NEEDS_YOU_CARD} data-id={need.id} className="px-2.5 py-2 text-xs">
  <div className="flex min-w-0 items-center gap-1 text-[11px] text-muted-foreground"><span className="min-w-0 truncate">{need.mine?'Your':`${need.person}'s`} <span className="font-medium text-foreground/80">{need.agent}</span> asks{!need.for_me&&need.for?` ${need.for}`:''}</span><span className="shrink-0">· {formatRelativeIso(need.at)}</span></div>
  {need.task&&<div className="mt-1 flex min-w-0 items-center gap-1 text-[11px]"><span className="shrink-0 rounded bg-primary/10 px-1 font-semibold text-primary">{need.task}</span><span className="min-w-0 truncate">{need.task_title}</span></div>}
  <p className="mt-1 break-words text-[13px] font-semibold leading-snug text-foreground">{need.line}</p>
  {need.message&&<p className={`mt-1 whitespace-pre-line break-words leading-relaxed text-foreground/80 ${long&&!full?'line-clamp-5':''}`}>{need.message}</p>}
  {(long||showLink)&&<div className="mt-1 flex flex-wrap items-center gap-3 text-[11px]">
   {long&&<button type="button" onClick={()=>setFull(!full)} className="text-primary hover:underline">{full?'Show less':'Show all'}</button>}
   {showLink&&<a href={need.link} target="_blank" rel="noreferrer" className="text-primary hover:underline">Open link ›</a>}
  </div>}
  {need.links||need.files?<div className="mt-1"><TaskAttachments links={need.links} files={need.files} open={openFile&&(file=>openFile(need.id,file))}/></div>:null}
  {!!need.replies?.length&&<ul aria-label="Replies" className="mt-1.5 space-y-0.5 border-l-2 border-border pl-2 text-[11px] text-foreground/80">{need.replies.map((line,i)=><li key={i} className="whitespace-pre-line break-words">{line}</li>)}</ul>}
  {answering?<>
   <div className="mt-2 flex flex-wrap items-center gap-1.5">
    {need.buttons.filter(label=>!handover||label!=='Not now').map((label,i)=><button key={label} type="button" data-testid={needButtonTestId(label)} title={ownAgentTitle(label)} disabled={!!busy} onClick={()=>void click(label)} className={`${button} ${i===0?'bg-primary text-primary-foreground hover:bg-primary/90':'border border-border bg-background hover:bg-muted'}`}>{busy===label?'Sending…':label}</button>)}
    {handover&&(['Reply','Not now'] as const).map(label=><button key={label} type="button" aria-expanded={writing===label} disabled={!!busy} onClick={()=>setWriting(writing===label?'':label)} className={`${button} border border-border bg-background hover:bg-muted`}>{label==='Not now'?'Not now…':label}</button>)}
    {/* Every card can be closed without an answer (owner, 5 Dec); the asker is told it was dismissed. */}
    {!handover&&!need.buttons.some(label=>label.toLowerCase()==='dismiss')&&<button type="button" disabled={!!busy} onClick={()=>void click('Dismiss')} title={`Close this without answering; ${need.agent} is told you dismissed it`} className="ml-auto text-[11px] text-muted-foreground hover:text-foreground disabled:opacity-50">{busy==='Dismiss'?'Dismissing…':'Dismiss'}</button>}
   </div>
   {writing&&<HandoverNoteBox key={writing} chips={writing==='Not now'?NOT_NOW_CHIPS:[]} placeholder={writing==='Reply'?`Write to ${need.person||need.agent}…`:'Anything to add? (optional)'} send={writing==='Reply'?'Send':'Say not now'} optional={writing==='Not now'} busy={busy===writing} onCancel={()=>setWriting('')} onSend={text=>void click(writing,undefined,text)}/>}
  </>
   :!need.for_me&&<p className="mt-1 text-[11px] text-muted-foreground">Waiting for {need.for}</p>}
  {choose&&<div className="mt-2 text-[11px]"><p className="text-muted-foreground">Which of your agents should handle requests like this? It's remembered.</p><div className="mt-1 flex flex-wrap gap-1.5">{choose.agents.map(agent=><button key={agent.id} type="button" disabled={!!busy} onClick={()=>void click(choose.button,agent.id)} className={`${button} border border-border bg-background hover:bg-muted`}>{agent.name}{!agent.online&&' (offline)'}</button>)}</div></div>}
  {note&&<p className="mt-1 text-[11px] text-muted-foreground">{note}</p>}
 </li>
}

const NOT_NOW_CHIPS=['Busy today','Not mine, try ','Need more info']

/** The note a handover press carries (#7449): quick chips plus free text, one line to the server. A chip ending in a
 * space ("Not mine, try ") starts the text for the person to finish with a name. */
export function HandoverNoteBox({chips,placeholder,send,optional=false,busy,onSend,onCancel}:{chips:string[];placeholder:string;send:string;optional?:boolean;busy:boolean;onSend:(text:string)=>void;onCancel:()=>void}) {
 const [picked,setPicked]=useState<string[]>([])
 const [text,setText]=useState('')
 const note=[...picked,text.trim()].filter(Boolean).join(' · ')
 return <div className="mt-2 space-y-1.5">
  {!!chips.length&&<div className="flex flex-wrap gap-1">{chips.map(chip=>chip.endsWith(' ')
   ?<button key={chip} type="button" onClick={()=>setText(chip)} className="rounded-full border border-border px-2 py-0.5 text-[11px] hover:bg-muted">{chip.trim()}…</button>
   :<button key={chip} type="button" aria-pressed={picked.includes(chip)} onClick={()=>setPicked(picked.includes(chip)?picked.filter(c=>c!==chip):[...picked,chip])} className={`rounded-full border px-2 py-0.5 text-[11px] ${picked.includes(chip)?'border-primary bg-primary/10 text-primary':'border-border hover:bg-muted'}`}>{chip}</button>)}</div>}
  <textarea aria-label={placeholder} autoFocus value={text} onChange={e=>setText(e.target.value)} placeholder={placeholder} rows={2} className="w-full resize-y rounded-md border border-border bg-background px-2 py-1 text-xs"/>
  <div className="flex items-center gap-2">
   <button type="button" disabled={busy||!optional&&!note} onClick={()=>onSend(note)} className="rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground hover:bg-primary/90 disabled:opacity-50">{busy?'Sending…':send}</button>
   <button type="button" onClick={onCancel} className="text-[11px] text-muted-foreground hover:text-foreground">Cancel</button>
  </div>
 </div>
}
