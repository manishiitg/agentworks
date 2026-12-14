import { useShownTerminalConversation } from './terminalConversationSelection'
import { AddSetupStep, ReadingStep } from './TeamReading'
import { randomUUID } from '../../utils/randomUUID'
import { useEffect, useMemo, useRef, useState } from 'react'
import type { Components } from 'react-markdown'
import { teamRequest, type TeamTarget } from './teamApi'
import { captureChatIdentity, isChatIdentityCurrent } from '../../utils/chatIdentity'
import { fillOwnTabDraft, ownWritableTabs } from '../../utils/agentPurposeDraft'
import { useChatStore } from '../../stores/useChatStore'
import { PlainMarkdown } from '../../components/ui/PlainMarkdown'
import { TID } from '../../testids'

export type SetupNeed = { name:string; provider?:string; kind?:string; state:string; source?:string }
export type SetupPerson = { person_id:string; name:string; done:number; total:number; skipped?:boolean; needs?:SetupNeed[] }
export type TeamSetupSummary = { reading?:boolean; id:string; title:string; shared_by?:string; revision:number; instruction_revision:number; instructions_available:boolean; done:number; total:number; for_you:boolean; pending:boolean; skipped?:boolean; assigned_to:string[]; people:SetupPerson[] }
export type TeamSetupList = { setups:TeamSetupSummary[]; to_do:number }
type Detail = TeamSetupSummary & { instruction:{path:string;revision:number}; instructions:string; shared_by:string; items:{id:string;label:string}[]; my_items:Record<string,boolean>; key_status:SetupNeed[] }
type Target = {id:string;name:string;online:boolean;current?:boolean}
const progress = (person:{done:number;total:number}) => `${person.done} of ${person.total}`
const finished = (person:{done:number;total:number}) => person.total>0&&person.done>=person.total
/** Everyone's progress as small chips: initial, name, a tick when finished or "2 of 4". */
const People = ({rows}:{rows:SetupPerson[]}) => <ul className="divide-y divide-border">
 {rows.map(person=><li key={person.person_id} className="flex min-w-0 items-center gap-2 py-1.5 text-xs">
  <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">{person.name}</span>
  <span className={`shrink-0 whitespace-nowrap ${finished(person)?'text-success':'text-muted-foreground'}`}>
   {finished(person)?'Done':person.skipped?'Skipped':progress(person)}
  </span>
 </li>)}
</ul>
const needLabels:Record<string,string> = {added:'Added',connected:'Connected',installed:'Installed',missing:'Missing',unreported:'Not reported yet',unavailable:'Unknown'}
/** What a setup step needs, in the words a person uses: a key, a sign-in, an MCP tool or a skill. A key the Team holds is "Available" (nobody sees its value). */
const needKind = (need:SetupNeed) => need.kind==='mcp'?'MCP tool':need.kind==='skill'?'Skill':need.provider?'Sign-in':need.source==='team'?'Shared key':'Key'
const needLabel = (need:SetupNeed) => need.source==='team'&&need.state==='added'?'Available':needLabels[need.state]||'Unknown'
const needTone = (state:string) => state==='missing'?'border-amber-500/50 text-amber-500':state==='unreported'||state==='unavailable'?'border-border text-muted-foreground':'border-emerald-500/50 text-emerald-500'
const NeedPill = ({need}:{need:SetupNeed}) => <span className={`rounded-full border px-2 py-px text-[10.5px] ${needTone(need.state)}`}>{needLabel(need)}</span>
const button = 'rounded-lg border border-border bg-muted/40 px-3 py-1.5 text-xs hover:bg-muted disabled:opacity-50'
const primary = 'rounded-lg bg-primary px-3 py-1.5 text-xs font-semibold text-primary-foreground hover:opacity-90 disabled:opacity-50'
const heading = 'mb-1.5 mt-3 text-[11px] font-semibold uppercase tracking-wide text-muted-foreground'

/** A relative Markdown reference means a file in the Team's shared files, next to the instructions (a leading "/" starts at the folder's top). */
const teamFilePath = (base:string,ref:string) => {
 if(!ref||/^([a-z][a-z0-9+.-]*:|\/\/|#)/i.test(ref)) return ''
 const out:string[]=[]
 try {
  for(const part of [...(ref.startsWith('/')?[]:base.split('/').slice(0,-1)),...ref.split(/[?#]/)[0].split('/')]) {
   if(!part||part==='.') continue
   if(part==='..'){if(!out.length) return '';out.pop()} else out.push(decodeURIComponent(part))
  }
 } catch { return '' }
 return out.join('/')
}
const readTeamFile = (target:TeamTarget,path:string) => teamRequest<Blob>(target,`/file?path=${encodeURIComponent(path)}`,'GET',undefined,'blob')
/** An image saved in Team files, fetched with the person's own access. */
function TeamImage({target,path,alt}:{target:TeamTarget;path:string;alt:string}) {
 const [url,setUrl]=useState('')
 const [failed,setFailed]=useState(false)
 useEffect(()=>{
  let active=true,made=''
  setUrl('');setFailed(false)
  readTeamFile(target,path).then(blob=>{if(active){made=URL.createObjectURL(blob);setUrl(made)}}).catch(()=>{if(active)setFailed(true)})
  return()=>{active=false;if(made)URL.revokeObjectURL(made)}
 },[target.project,target.connection,target.folderId,path])
 if(failed) return <span className="text-muted-foreground">[Image unavailable: {alt||path.split('/').pop()}]</span>
 return url?<img src={url} alt={alt} className="my-1.5 max-h-96 max-w-full rounded-lg border border-border"/>:<span className="text-muted-foreground">Loading image…</span>
}
/** Markdown for a setup's instructions: images show and file links download from the Team's shared files; other links open as usual. */
const teamMarkdown = (target:TeamTarget,base:string,fail:(message:string)=>void):Components => ({
 img:({src,alt})=>{const path=teamFilePath(base,String(src||''));return path?<TeamImage target={target} path={path} alt={alt||''}/>:<span className="text-muted-foreground">[{alt||'Image'}]</span>},
 a:({href,children})=>{
  const path=teamFilePath(base,href||'')
  if(!path) return <a href={href} target="_blank" rel="noreferrer" className="text-primary underline underline-offset-2">{children}</a>
  return <button type="button" className="text-primary underline underline-offset-2" onClick={()=>{
   void readTeamFile(target,path).then(blob=>{const url=URL.createObjectURL(blob),link=document.createElement('a');link.href=url;link.download=path.split('/').pop()||'file';link.click();setTimeout(()=>URL.revokeObjectURL(url),1000)}).catch(()=>fail('That file is not available in the Team files.'))
  }}>{children}</button>
 },
})

/** One row per person, one column per thing the setup step needs: names and states only, never a value. */
const NeedsTable = ({needs,rows}:{needs:SetupNeed[];rows:SetupPerson[]}) => <section aria-label="Who has what">
 <h4 className={heading}>Who has what</h4>
 <div className="overflow-x-auto"><table className="w-full border-collapse text-left text-[12px]"><thead><tr><th className="py-1 pr-2 font-medium text-muted-foreground">Person</th>{needs.map(need=><th key={`${need.kind}:${need.name}:${need.provider}`} className="px-2 py-1 font-medium">{need.provider||need.name}<span className="block text-[10px] font-normal text-muted-foreground">{needKind(need)}</span></th>)}</tr></thead>
 <tbody>{rows.map(person=><tr key={person.person_id} className="border-t border-border"><td className="py-1.5 pr-2">{person.name}</td>{needs.map((need,i)=>{const state=person.needs?.[i];return <td key={`${need.kind}:${need.name}:${need.provider}`} className="px-2 py-1.5">{state?<NeedPill need={state}/>:null}</td>})}</tr>)}</tbody></table></div>
 <p className="mt-1 text-[11px] text-muted-foreground">Keys and sign-ins are read from each person's Vault. MCP tools and skills are what that person's own agent reported.</p>
</section>

/** Count the server's current checklist progress, never sign-ins or private setup details. */
const SetupPeople = ({rows}:{rows:SetupPerson[]}) => <section aria-label="Who is set up">
 <h4 className={heading}>Who is set up · {rows.filter(finished).length} of {rows.length}</h4>
 <People rows={rows}/>
</section>

/** No timer: the parent uses the existing visible Team refresh. Progress is never edited in the browser. */
export function TeamSetups({target,projectId,list,refreshKey,children,progressDetails,pluginActions,optional,optionalCount=0}:{optional?:React.ReactNode;optionalCount?:number;pluginActions?:React.ReactNode;progressDetails?:React.ReactNode;children?:React.ReactNode;target:TeamTarget;projectId:string;list?:TeamSetupList;refreshKey:number}) {
 const rows=list?.setups ?? []
 const pending=rows.filter(row=>row.pending)
 const other=rows.filter(row=>!row.pending)
 const [selected,setSelected]=useState<string>()
 const reading=rows.some(row=>row.id===selected&&row.reading)
 const [showOther,setShowOther]=useState(false)
 const [showPeople,setShowPeople]=useState(false)
 const [detail,setDetail]=useState<Detail>()
 const shown=useShownTerminalConversation(projectId)
 const active=useChatStore(state=>shown ? undefined : state.activeTabId)
 const meta=useChatStore(state=>active ? state.chatTabs[active]?.metadata : undefined)
 const own=active && ownWritableTabs(projectId).some(tab=>tab.tabId===active)
 const conversation=own ? meta?.agentProfileConversationId : undefined
 const chatKey=own ? meta?.agentProfileConversationKey : undefined
 const scope=JSON.stringify([target.connection,target.sshConnection,target.project,shown?.target.project,shown?.agent.id,active,conversation,chatKey])
 const [loaded,setLoaded]=useState<{scope:string;rows:Target[]}>()
 const [choice,setChoice]=useState<{scope:string;id:string}>()
 const targets=loaded?.scope===scope ? loaded.rows : []
 const matches=targets.filter(row=>row.current)
 const automatic=matches.length===1 ? matches[0].id : ''
 const agent=automatic || (choice?.scope===scope && targets.some(row=>row.id===choice.id) ? choice.id : '')
 useEffect(()=>{setChoice(undefined);setNotice('')},[scope])
 const [error,setError]=useState('')
 const [notice,setNotice]=useState('')
 const [busy,setBusy]=useState(false)
 const alive=useRef(false)
 const submission=useRef({key:'',id:''})
 useEffect(()=>{alive.current=true;return()=>{alive.current=false}},[])
 useEffect(()=>{
  let active=true
  const identity=captureChatIdentity()
  if(!selected||reading) {setDetail(undefined);return}
  setError('')
  void teamRequest<Detail>(target,`/checklists?setup_id=${encodeURIComponent(selected)}`).then(value=>{
   if(active&&isChatIdentityCurrent(identity))setDetail(value)
  }).catch(e=>{if(active&&isChatIdentityCurrent(identity)){setDetail(undefined);setError(e instanceof Error?e.message:'This setup is unavailable. Ask the sharer.')}})
  return()=>{active=false}
 },[selected,reading,refreshKey,target.project,target.connection])
 const [agentError,setAgentError]=useState('')
 const agentSteps=pending.filter(row=>!row.reading)
 const hasWork=agentSteps.length>0
 useEffect(()=>{
  if(!hasWork){setLoaded(undefined);return}
  const identity=captureChatIdentity()
  let active=true
  void teamRequest<{agents:Target[]}>(target,'/checklists','POST',{action:'setup_targets',current_conversation:conversation,current_chat:chatKey}).then(result=>{
   if(!active||!isChatIdentityCurrent(identity))return
   const connected=result.agents.filter(row=>row.online)
   setLoaded({scope,rows:connected})
   if(connected.some(row=>row.current))setChoice(undefined)
   setAgentError('')
  }).catch(()=>{
   if(!active||!isChatIdentityCurrent(identity))return
   setLoaded({scope,rows:[]});setChoice(undefined);setAgentError('Could not load agents. Reopen Onboarding to try again.')
  })
  return()=>{active=false}
 },[hasWork,refreshKey,scope,conversation,chatKey])
 const markdown=useMemo(()=>teamMarkdown(target,detail?.instruction.path||'',setError),[target.project,target.connection,target.folderId,detail?.instruction.path])
 const draft=(edit=false)=>{
  const prompt=`${edit?`Edit Team setup ${selected}`:'Share this as a Team setup'} in Team ${target.project}. Use team_sync (crew_team_sync over MCP, crew_id=${target.project}). ${edit?'Read setup_get and current revisions first.':'Ask what instructions and checklist I want to share, and who it is for (everyone, or chosen people from team_sync people).'} Keep instructions in a Markdown file in the existing Team shared folder. Store only its path and revision with setup_share/setup_edit. Required keys are names only. For a skill or command, reference its plugin by name and approved source in the instructions, never copy standalone files. Ask each person to review the plugin before installing it in their project. Do not publish, widen access or transfer credentials; list each MCP or skill by name in the setup's keys with kind mcp or skill. A key or secret never goes in the setup or its files: add it once to the Team vault with way_add (the Team's way of working) and list only its name. Nothing installs by itself; people apply it with their own agent. People never tick boxes; their own agents verify and update setup_checklist.`
  if(!own || !active || !fillOwnTabDraft(active,prompt)) useChatStore.getState().addToast('Open one of your own agent chats in this project, then try again. Nothing was sent.','info')
 }
 const apply=async(step?:Detail)=>{
  if(!agent||busy)return
  const identity=captureChatIdentity()
  const selection=step ? {setup_id:step.id,setup_revision:step.revision,instruction_revision:step.instruction_revision} : {remaining:true}
  const key=JSON.stringify([agent,selection,step?null:pending.map(row=>[row.id,row.revision,row.instruction_revision])])
  if(submission.current.key!==key) submission.current={key,id:randomUUID()}
  setBusy(true);setError('')
  try {
   const result=await teamRequest<{notice:string}>(target,'/checklists','POST',{action:'setup_apply',...selection,target_agent_id:agent,submission_id:submission.current.id})
   if(alive.current&&isChatIdentityCurrent(identity)) setNotice(result.notice||'Queued for your agent. Its reply will arrive in your inbox. The checklist changes only after it checks the work.')
  } catch(e) {if(alive.current&&isChatIdentityCurrent(identity)) setError(e instanceof Error?e.message:'Could not hand this setup to your agent. Try again.')}
  finally {if(alive.current&&isChatIdentityCurrent(identity)) setBusy(false)}
 }
 const toggleSkip=async(setupId:string,skip:boolean)=>{
  if(busy) return
  const identity=captureChatIdentity()
  setBusy(true);setError('')
  try {
   await teamRequest<{setup_id:string;skipped:boolean}>(target,'/checklists','POST',{action:'setup_skip',setup_id:setupId,skip})
   window.dispatchEvent(new CustomEvent('agentworks:team-updated'))
   if(alive.current&&isChatIdentityCurrent(identity)) {
    setSelected(undefined);setShowOther(false)
    setNotice(skip?'Skipped. Removed from your to-do list without marking it done.':'Back on your to-do list.')
   }
  } catch(e) {if(alive.current&&isChatIdentityCurrent(identity)) setError(e instanceof Error?e.message:'Could not update this setup step. Try again.')}
  finally {if(alive.current&&isChatIdentityCurrent(identity)) setBusy(false)}
 }
 const stepRow=(row:TeamSetupSummary)=>{
  const open=selected===row.id
  const current=!row.reading&&open&&detail?.id===row.id&&detail.revision===row.revision&&detail.instruction_revision===row.instruction_revision
  return <li key={row.id} data-testid={TID.TEAM_KIT_STEP} data-id={row.id} data-done={finished(row)?'true':'false'}
    className={`rounded-xl border ${open?'border-primary/50':'border-border'}`}>
   <button type="button" className="flex w-full items-center gap-2 rounded-xl p-2 text-left hover:bg-muted/40" aria-expanded={open}
     onClick={()=>{setSelected(open?undefined:row.id);setDetail(undefined);setError('')}}>
    <span className="min-w-0 flex-1">
     <span className="block text-[13px] font-medium [overflow-wrap:anywhere]">{row.title}</span>
     <span className="block text-xs text-muted-foreground">{row.reading?'Read a guide · ':''}{!row.for_you?'For others':finished(row)?'Done':row.skipped?'Skipped':progress(row)}</span>
    </span>
    <span aria-hidden>{open?'⌃':'⌄'}</span>
   </button>
   {open&&<div className="space-y-2 px-3 pb-3">
    {!row.instructions_available?<p className="text-muted-foreground">Instructions unavailable. Ask the person who shared this step.</p>:
     !row.reading&&!current&&!error&&<p role="status">Loading step…</p>}
    {current&&detail&&<>
     <div className="break-words text-[13px] leading-relaxed"><PlainMarkdown content={detail.instructions} components={markdown}/></div>
     <p className="text-muted-foreground">{detail.shared_by && `Shared by ${detail.shared_by} · `}For {detail.assigned_to.length?detail.assigned_to.join(', '):'everyone'}</p>
    <h4 className={heading}>Agent checklist</h4>
    <ul className="divide-y divide-border">{detail.items.map(item=><li key={item.id} className="flex items-start gap-2.5 py-1.5"><span aria-label={detail.my_items[item.id]?'Done':'Not checked'} className={`mt-0.5 grid h-4 w-4 shrink-0 place-items-center rounded border text-[11px] ${detail.my_items[item.id]?'border-emerald-500 bg-emerald-500 text-background':'border-muted-foreground/60'}`}>{detail.my_items[item.id]?'✓':''}</span><span className="text-[13px]">{item.label}</span></li>)}</ul>
    {!!detail.key_status.length&&<section aria-label="Needed keys"><h4 className={heading}>Needed keys, sign-ins, tools and skills</h4>{detail.key_status.map(need=><p key={`${need.kind}:${need.name}:${need.provider}`} className="flex flex-wrap items-center gap-2 py-0.5 text-[13px]"><span>{need.name}{need.provider?` · ${need.provider}`:''}</span><span className="text-[10.5px] text-muted-foreground">{needKind(need)}</span><NeedPill need={need}/>{need.source==='team'&&<span className="text-muted-foreground">Team (server only)</span>}</p>)}</section>}
    </>}
    <div className="flex flex-wrap items-center gap-2 pt-1">
     {row.reading&&<ReadingStep key={row.id+':'+row.revision+':'+row.instruction_revision} row={row} target={target}/>}
     {row.pending&&current&&detail?.pending&&<button type="button" className={primary} disabled={!agent||busy} onClick={()=>void apply(detail)}>
      {row.done?'Continue with my agent':'Run in chat'}
     </button>}
     {row.for_you&&!finished(row)&&<button type="button" className={button} disabled={busy} onClick={()=>void toggleSkip(row.id,!row.skipped)}>{row.skipped?'Undo skip':'Skip'}</button>}
     {!row.reading&&<button type="button" className="text-muted-foreground hover:underline" onClick={()=>draft(true)}>Edit from chat</button>}
    </div>
    {current&&detail&&!!detail.key_status.length&&detail.people.some(person=>person.needs?.length)&&<details>
     <summary className="cursor-pointer">Who has what</summary>
     <NeedsTable needs={detail.key_status} rows={detail.people}/>
    </details>}
   </div>}
  </li>
 }
 return <div className="space-y-3 text-xs">
  <div className="flex flex-wrap items-center justify-between gap-2">
   <h3 className="text-sm font-semibold">Team onboarding</h3>
   <AddSetupStep pluginActions={pluginActions} target={target} draft={()=>draft()}/>
  </div>
  {!rows.length && list && <p className="text-muted-foreground">Share a guide, walk teammates through a task or recommend a plugin.</p>}
  {!list?<p>Loading setup steps…</p>:!rows.length?null:<>
   {list.to_do > 0
    ? <p className="text-muted-foreground">{list.to_do} {list.to_do === 1 ? 'step' : 'steps'} left for you</p>
    : optionalCount > 0
     ? <p className="text-muted-foreground">No steps left for you · {optionalCount} optional {optionalCount === 1 ? 'plugin' : 'plugins'} to install</p>
     : <p className="text-muted-foreground">No steps left for you</p>}
   {hasWork&&<div className="grid min-w-0 gap-2">
    {!automatic&&targets.length>0&&<select name="team-setup-agent" aria-label="Your connected agent" className="w-full min-w-0 max-w-full rounded-lg border border-border bg-background p-2" value={agent} disabled={busy||!targets.length} onChange={e=>{setChoice({scope,id:e.target.value});setNotice('')}}>
     <option value="">Choose your agent</option>
     {targets.map(row=><option key={row.id} value={row.id}>{row.name}</option>)}
    </select>}
    {agentSteps.length>1&&<button type="button" className={button} disabled={!agent||busy} onClick={()=>void apply()}>Run all remaining</button>}
    {loaded?.scope===scope&&!targets.length&&<p className="w-full text-muted-foreground">{agentError||'Open one of your agent chats in this project to connect.'}</p>}
   </div>}
   {notice&&<p role="status" className="rounded-lg bg-muted p-2">{notice}</p>}
   {error&&<p role="alert" className="text-destructive">{error}</p>}
   {pending.length>0&&<ul className="space-y-2">{pending.map(stepRow)}</ul>}
  </>}
  {optional}
   {!!other.length&&<details open={showOther} onToggle={e=>setShowOther(e.currentTarget.open)} className="border-t border-border pt-3">
    <summary className="cursor-pointer text-sm font-medium">{other.every(row=>row.for_you && (finished(row)||row.skipped))
     ? [other.filter(finished).length + ' done', other.filter(row=>row.skipped).length + ' skipped'].join(' · ')
     : 'Other steps · ' + other.length}</summary>
    <ul className="mt-2 space-y-2">{other.map(stepRow)}</ul>
   </details>}
  {(rows.length > 0 || progressDetails) && <div className="space-y-2">
   <button type="button" className="text-primary hover:underline" aria-expanded={showPeople} onClick={()=>setShowPeople(!showPeople)}>Team progress</button>
   {showPeople&&rows.map(row=><div key={row.id} className="min-w-0 border-t border-border py-2 [overflow-wrap:anywhere]"><b>{row.title}</b><SetupPeople rows={row.people}/></div>)}
   {showPeople && progressDetails}
  </div>}
  {children}
 </div>
}
