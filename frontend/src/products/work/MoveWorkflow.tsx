import { useRef, useState } from 'react'
import api from '../../services/api'
import { externalCallPath } from '../../api/externalCall'
import { isLocalDeployment } from '../productSurfaceConfig'
import type { ProjectWorkflowPage } from './projectWorkflowOpen'

import { ShareDashboardButton } from '../../components/workflow/ShareDashboardButton'
import { getRawActiveWorkspaceId } from '../../utils/desktopConnection'
import { useConnectedWorkStore } from '../../stores/useConnectedWorkStore'

type Placement = 'team' | 'machine'
type Choice = { id: string; name: string }
type Review = {
  projects?: Choice[]; blocked?: string[]; audience?: string
  timers?: Choice[]; setup_pending?: boolean; saved?: boolean; pending?: string[]
  revision?: string; target_revision?: string; review_key?: string
}

export function MoveWorkflow({page}: {page: ProjectWorkflowPage}) {
  const modal = useRef<HTMLDialogElement>(null)
  const [review, setReview] = useState<Review>({})
  const [destination, setDestination] = useState('')
  const [timers, setTimers] = useState<string[]>([])
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [placement, setPlacement] = useState<Placement>('team')
  const connectionId = page.connection || getRawActiveWorkspaceId()
  const connection = useConnectedWorkStore(state => state.connections.find(c => c.id === connectionId))
  if (connectionId !== 'local' && (!connection || connection.kind === 'ssh')) return null
  if (!isLocalDeployment() || connectionId !== 'local') {
    return <ShareDashboardButton workspacePath={page.workspacePath} />
  }

  function open(next: Placement) {
    setPlacement(next)
    modal.current?.showModal()
    void request('', false, next)
  }

  async function request(target:string, publish=false, scope=placement) {
    if (busy) return
    setBusy(true)
    setError('')
    if (!publish) {
      setTimers([])
      setDestination(target)
      setReview(target ? {projects:review.projects,blocked:review.blocked} : {})
    }
    try {
      const {data} = await api.post<Review>(externalCallPath, {
        name:'dashboard', arguments:{
          action:'publish_online',
          crew_id:page.projectId, dashboard_id:'workflow:'+page.workflowId,
          placement:scope, mode:publish ? 'publish' : 'review', online_project:target || undefined,
          ...(publish ? {timers,revision:review.revision,expected_revision:review.target_revision || undefined,review_key:review.review_key} : {}),
        },
      },{timeout:210000})
      setReview(target ? {...data,projects:review.projects,blocked:review.blocked} : data)
      if (!target && !data.projects?.length) setError(scope === 'team' ? 'Connect a Team online project first.' : 'Link a personal dev box first.')
    } catch (cause) {
      const detail=(cause as {response?:{data?:{error?:{message?:string}}}}).response?.data?.error?.message
      setError(detail || 'Could not confirm setup. Check the destination and its schedules before retrying.')
    } finally { setBusy(false) }
  }

  return <>
    <button type="button" className="rounded-md border px-3 py-1.5 text-sm hover:bg-muted" onClick={()=>open('team')}>Share</button>
    <button type="button" className="rounded-md px-3 py-1.5 text-sm hover:bg-muted" onClick={()=>open('machine')}>Send to dev box</button>
    <dialog ref={modal} aria-label={placement === 'team' ? 'Share workflow' : 'Send workflow to dev box'} onCancel={e=>{if(busy)e.preventDefault()}} className="m-auto max-h-[85dvh] w-[min(30rem,94vw)] space-y-4 overflow-auto rounded-xl border bg-background p-5 text-sm text-foreground shadow-xl backdrop:bg-overlay/40">
      <h2 className="font-semibold">{page.title}</h2>
      <label className="block">{placement === 'team' ? 'Team online project' : 'Personal dev box'}
        <select disabled={busy||review.saved} value={destination} onChange={e=>void request(e.target.value)} className="mt-1 w-full rounded-md border bg-background p-2">
          <option value="">Choose a project</option>
          {review.projects?.map(p=><option key={p.id} value={p.id} disabled={review.blocked?.includes(p.id)}>{p.name}</option>)}
        </select>
      </label>
      {review.audience && <p className="break-words rounded bg-muted p-3">{review.audience}</p>}
      {review.saved ? <p>Workflow installed. {review.setup_pending ? 'Setup verification is pending. Check the destination assistant’s chat for the result. No schedules moved.' : 'The receiving agent checked setup. See its chat for details.'}</p> : <>
        <p>The receiving agent checks the saved Python code and inputs without running it. Apps, data, logins and the original workflow stay here.</p>
        {!!review.timers?.length && <fieldset disabled={busy}><legend>Move schedules after setup passes</legend>
          {review.timers.map(t=><label className="block py-1" key={t.id}><input type="checkbox" checked={timers.includes(t.id)} onChange={e=>setTimers(e.target.checked?[...timers,t.id]:timers.filter(id=>id!==t.id))}/> {t.name}</label>)}
        </fieldset>}
      </>}
      {!!review.pending?.length && <p role="alert">Unconfirmed: {review.pending.join(', ')}. Check both locations.</p>}
      {busy && <div role="status">Checking setup…</div>}
      {error && <p role="alert" className="text-destructive">{error}</p>}
      <footer className="flex justify-end gap-3">
        <button type="button" disabled={busy} onClick={()=>modal.current?.close()}>Close</button>
        {!review.saved && !error && <button type="button" disabled={busy||!review.review_key} onClick={()=>void request(destination,true)} className="rounded-md bg-primary px-3 py-2 text-primary-foreground disabled:opacity-50">{placement === 'team' ? 'Share workflow' : 'Send with my agent'}</button>}
      </footer>
    </dialog>
  </>
}
