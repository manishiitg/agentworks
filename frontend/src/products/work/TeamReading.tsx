import { lazy, Suspense, useState, type ReactNode } from 'react'
import ModalPortal from '../../components/ui/ModalPortal'
import { isChatIdentityCurrent, captureChatIdentity } from '../../utils/chatIdentity'
import { teamRequest, type TeamTarget } from './teamApi'
import type { TeamSetupSummary } from './TeamSetups'

const TeamArtifactCopy = lazy(() => import('../../components/TeamArtifactCopy').then(m => ({ default: m.TeamArtifactCopy })))
type Choice = { path: string; revision: number; title: string }
const primary = 'rounded-lg bg-primary px-3 py-2 text-xs font-medium text-primary-foreground disabled:opacity-50'
const link = 'text-xs font-medium text-primary hover:underline'
const changed = () => window.dispatchEvent(new CustomEvent('agentworks:team-updated'))

export function AddSetupStep({target, draft, pluginActions}: {pluginActions?:ReactNode;target:TeamTarget;draft:()=>void}) {
  const [plugin,setPlugin] = useState(false)
  const [menu,setMenu] = useState(false)
  const [choices,setChoices] = useState<Choice[]>()
  const [selected,setSelected] = useState('')
  const [busy,setBusy] = useState(false)
  const [error,setError] = useState('')
  const chosen = choices?.find(item => item.path === selected)
  const request = async (item?:Choice) => {
    const identity = captureChatIdentity()
    setBusy(true)
    setError('')
    try {
      if (!item) {
        const result = await teamRequest<{choices:Choice[]}>(target,'/checklists','POST',{action:'reading_choices'})
        if (isChatIdentityCurrent(identity)) setChoices(result.choices)
      } else {
        await teamRequest(target,'/checklists','POST',{action:'setup_share',setup:{
          title:item.title, instruction:{path:item.path,revision:item.revision},items:[{label:'Read the Artifact'}],
        }})
        if (isChatIdentityCurrent(identity)) {
          setMenu(false)
          changed()
        }
      }
    } catch {
      setError(item ? 'Could not add this step. Reopen the list to check the latest copy.' : 'Could not load Team Artifacts. Try again.')
    } finally { setBusy(false) }
  }
  return <>
    <button type="button" className={link} disabled={busy} aria-expanded={menu} onClick={()=>{setMenu(!menu);setPlugin(false);setChoices(undefined);setSelected('');setError('')}}>{menu?'Cancel':'+ Add a step'}</button>
    {menu && <div className="grid w-full min-w-0 gap-2 rounded-xl border border-border p-3 text-left">
      {plugin ? pluginActions : !choices ? <>
        <button type="button" className={link+' text-left'} disabled={busy} onClick={()=>void request()}>{busy?'Loading…':'Share a guide'}</button>
        <button type="button" className={link+' text-left'} disabled={busy} onClick={()=>{setMenu(false);draft()}}>Guide teammates through a task</button>
        {pluginActions && <button type="button" className={link+' text-left'} disabled={busy} onClick={()=>setPlugin(true)}>Recommend a plugin<span className="block font-normal text-muted-foreground">Give agents skills and commands in one install.</span></button>}
      </> : !choices.length ? <p>No shared guides yet. Open Artifacts and share a page with this Team first.</p> : <>
        <label htmlFor="team-reading-choice">Choose a guide from your Team’s shared Artifacts</label>
        <select id="team-reading-choice" className="w-full min-w-0 rounded-md border border-border bg-background p-2" disabled={busy} value={selected} onChange={e=>setSelected(e.target.value)}>
          <option value="">Choose a guide</option>
          {choices.map(item=><option key={item.path} value={item.path}>{item.title}</option>)}
        </select>
        {chosen && <small className="[overflow-wrap:anywhere]">{chosen.path}</small>}
        <button type="button" className={primary} disabled={!chosen||busy} onClick={()=>void request(chosen)}>Add for everyone in this Team</button>
      </>}
      {error && <p role="alert" className="text-destructive">{error}</p>}
    </div>}
  </>
}

export function ReadingStep({target,row}: {target:TeamTarget;row:TeamSetupSummary}) {
  const [html,setHtml] = useState<string>()
  const [busy,setBusy] = useState(false)
  const [error,setError] = useState('')
  const request = async (mark:boolean) => {
    const identity = captureChatIdentity()
    setBusy(true)
    setError('')
    try {
      const result = await teamRequest<{html:string}>(target,'/checklists','POST',{
        action:mark?'reading_done':'reading_open', setup_id:row.id, setup_revision:row.revision, instruction_revision:row.instruction_revision,
      })
      if (!isChatIdentityCurrent(identity)) return
      if (mark) { setHtml(undefined); changed() }
      else setHtml(result.html)
    } catch { setError('Could not confirm this version. Close and reopen the step to try again.') }
    finally { setBusy(false) }
  }
  const problem = error && <p role="alert" className="text-xs text-destructive">{error}</p>
  return <>
    <button type="button" className={primary} disabled={busy||!row.instructions_available} onClick={()=>void request(false)}>Open Artifact</button>
    {html === undefined ? problem : <ModalPortal>
      <div role="dialog" aria-modal="true" aria-label={row.title} className="fixed inset-0 z-[10000] flex flex-col bg-background text-foreground" onKeyDown={e=>{if(e.key==='Escape') setHtml(undefined)}}>
        <header className="flex flex-wrap items-center gap-3 border-b border-border p-3 text-sm">
          <button autoFocus type="button" className={link} onClick={()=>setHtml(undefined)}>‹ Back to Setup</button>
          <strong className="min-w-0 flex-1 truncate">{row.title}</strong>
          {problem}
          {row.for_you && row.done<row.total && <button type="button" className={primary} disabled={busy} onClick={()=>void request(true)}>Mark as read</button>}
        </header>
        <Suspense fallback={<p role="status">Opening…</p>}><TeamArtifactCopy html={html} header={()=>null} /></Suspense>
      </div>
    </ModalPortal>}
  </>
}
