import { localShareSource, reviewTeamProject } from './teamShareProject'
import { useRef, useState } from 'react'
import api from '../../services/api'
import { externalCallPath } from '../../api/externalCall'
import { isLocalDeployment } from '../productSurfaceConfig'
import type { ProjectWorkflowPage } from './projectWorkflowOpen'

import { ShareDashboardButton } from '../../components/workflow/ShareDashboardButton'
import { getRawActiveWorkspaceId } from '../../utils/desktopConnection'
import { useConnectedWorkStore } from '../../stores/useConnectedWorkStore'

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
  const connectionId = page.connection || getRawActiveWorkspaceId()
  const connection = useConnectedWorkStore(state => state.connections.find(c => c.id === connectionId))
  if (connectionId !== 'local' && (!connection || connection.kind === 'ssh')) return null
  if (!localShareSource(isLocalDeployment(), connectionId)) {
    return <ShareDashboardButton workspacePath={page.workspacePath} />
  }

  async function request(target:string, publish=false) {
    if (busy) return
    setBusy(true)
    setError('')
    if (!publish) {
      setTimers([])
      setDestination(target)
      setReview(target ? {projects:review.projects,blocked:review.blocked} : {})
    }
    try {
      const load = (project: string) => api.post<Review>(externalCallPath, {
        name:'dashboard', arguments:{
          action:'publish_online',
          crew_id:page.projectId, dashboard_id:'workflow:'+page.workflowId,
          placement:'team', mode:publish ? 'publish' : 'review', online_project:project || undefined,
          ...(publish ? {timers,revision:review.revision,expected_revision:review.target_revision || undefined,review_key:review.review_key} : {}),
        },
      },{timeout:210000})
      let { data } = await load(target)
      if (!publish && !target) {
        data = await reviewTeamProject(page.projectId, 'workflow', data, load, setDestination)
        if (!data.projects?.length) setError('Connect an online Team project to share this workflow.')
      } else {
        data.projects = review.projects
      }
      setReview(data)
    } catch (cause) {
      const detail=(cause as {response?:{data?:{error?:{message?:string}}}}).response?.data?.error?.message
      setError(detail || (publish ? 'Could not confirm setup. Check the destination and its schedules before retrying.' : 'Could not load the Team. Check your server connection.'))
    } finally { setBusy(false) }
  }

  return <>
    <button type="button" className="rounded-md border px-3 py-1.5 text-sm hover:bg-muted" onClick={()=>{modal.current?.showModal();void request('')}}>Share</button>
    <dialog ref={modal} aria-label="Share workflow" onCancel={e=>{if(busy)e.preventDefault()}} className="m-auto max-h-[85dvh] w-[min(30rem,94vw)] space-y-4 overflow-auto rounded-xl border bg-background p-5 text-sm text-foreground shadow-xl backdrop:bg-overlay/40">
      <h2 className="font-semibold">{page.title}</h2>
      {(review.projects?.length ?? 0) > 1 && <label className="block">Online Team project
        <select disabled={busy||review.saved} value={destination} onChange={e=>void request(e.target.value)} className="mt-1 w-full rounded-md border bg-background p-2">
          <option value="">Choose an online project</option>
          {review.projects?.map(p=><option key={p.id} value={p.id}>{p.name}</option>)}
        </select>
      </label>}
      {review.audience && <p className="break-words rounded bg-muted p-3"><strong>Who can use it</strong><br />{review.audience}</p>}
      {review.saved ? <p>Workflow installed. {review.setup_pending ? 'Setup verification is pending. Check the destination assistant’s chat for the result. No schedules moved.' : 'The receiving agent checked setup. See its chat for details.'}</p> : <>
        <p>The receiving agent checks the saved Python code and inputs without running it. Runs use the online project’s connections. Apps, data, logins and the original workflow stay here.</p>
        {!!review.timers?.length && <fieldset disabled={busy}><legend>Move schedules after setup passes</legend>
          {review.timers.map(t=><label className="block py-1" key={t.id}><input type="checkbox" checked={timers.includes(t.id)} onChange={e=>setTimers(e.target.checked?[...timers,t.id]:timers.filter(id=>id!==t.id))}/> {t.name}</label>)}
        </fieldset>}
      </>}
      {!!review.pending?.length && <p role="alert">Unconfirmed: {review.pending.join(', ')}. Check both locations.</p>}
      {busy && <div role="status">Checking setup…</div>}
      {error && <p role="alert" className="text-destructive">{error} <button type="button" disabled={busy} className="underline" onClick={()=>void request('')}>Refresh review</button></p>}
      <footer className="flex justify-end gap-3">
        <button type="button" disabled={busy} onClick={()=>modal.current?.close()}>Close</button>
        {!review.saved && !error && <button type="button" disabled={busy||!review.review_key} onClick={()=>void request(destination,true)} className="rounded-md bg-primary px-3 py-2 text-primary-foreground disabled:opacity-50">Share workflow</button>}
      </footer>
    </dialog>
  </>
}
