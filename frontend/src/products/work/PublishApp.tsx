import { localShareSource, reviewTeamProject } from './teamShareProject'
import { useRef, useState } from 'react'
import { Share, X } from 'lucide-react'
import api from '../../services/api'
import { isLocalDeployment } from '../productSurfaceConfig'
import type { ProjectDashboardPage } from './projectDashboardOpen'

type Choice = { id: string; name: string }
type Review = {
  review_key?: string
  table_review?: {Name:string; Columns:string[]; Rows:string}[]
  setup_pending?: boolean; saved?: boolean
  pending?: string[]
  blocked?: string[]
  links?: Partial<Selection> & {required_functions?:string[]}
  local_agents?: Choice[]
  functions?: string[]
  agent_routes?: Record<string,string>
  timer_workflows?: Record<string,string>
  timer_agents?: Record<string,string>
  projects?: Choice[]
  revision?: string
  target_revision?: string
  audience?: string
  tables?: string[]
  assets?: string[]
  workflows?: Choice[]
  timers?: Choice[]
  agents?: Choice[]
  url?: string
  moved?: Record<string, string>
}
type Selection = Record<'linked_agents' | 'linked_functions' | 'tables' | 'workflows' | 'timers' | 'assets', string[]>
const empty: Selection = { linked_agents: [], linked_functions: [], tables: [], workflows: [], timers: [], assets: [] }
const field = 'mt-1 w-full rounded-md border border-border bg-background px-3 py-2 text-sm'

export function canPublishLocalApp(page: ProjectDashboardPage) {
  return localShareSource(isLocalDeployment(), page.connection) && page.path?.startsWith('db/reports/managed/')
}

export function PublishApp({ page, share = false }: { page: ProjectDashboardPage; share?: boolean }) {
  const placement = 'team'
  const heading = 'Share with Team'
  const headingId = share ? 'share-app-heading' : 'publish-app-heading'
  const initialKey = useRef<string | undefined>(undefined)
  const modal = useRef<HTMLDialogElement>(null)
  const [project, setProject] = useState('')
  const [review, setReview] = useState<Review>({})
  const [required,setRequired] = useState('')
  const [editing,setEditing] = useState(false)
  const [roles,setRoles] = useState<Record<string,string>>({})
  const [routes,setRoutes] = useState<Record<string,string>>({})
  const [selected, setSelected] = useState<Selection>(empty)
  const [approved, setApproved] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  if (!canPublishLocalApp(page)) return null

  async function request(target: string, publish = false, edit = false) {
    if (busy) return
    setEditing(edit)
    setBusy(true)
    setError('')
    if (!publish) {
      setApproved(false)
      setProject(target)
      setReview(target ? { projects: review.projects } : {})
      setSelected(empty)
      setRoutes({})
      setRoles({})
    }
    try {
      const load = (destination: string) => api.post<Review>('/api/dashboards', {
        action: 'publish_online', mode: edit ? (publish ? 'save_links' : 'links') : (publish ? 'publish' : 'review'), workspace: page.workspace,
        dashboard_id: page.path!.split('/')[3], online_project: destination, placement: edit ? undefined : placement,
        ...(publish ? { ...selected, review_key:review.review_key, required_functions: required.split(',').map(v=>v.trim()).filter(Boolean), agent_routes: routes, app_roles:roles, revision: review.revision, expected_revision: review.target_revision } : {}),
      }, { timeout: 210000 })
      let { data } = await load(target)
      if (edit && publish) { modal.current?.close(); return }
      if (!edit && !publish && !target) {
        data = await reviewTeamProject(page.projectId, 'app', data, load, setProject)
      } else if (target) {
        data.projects = review.projects
      }
      initialKey.current = data.review_key
      setReview(data)
      const links = { ...empty }
      for (const key of Object.keys(empty) as (keyof Selection)[]) links[key] = data.links?.[key] ?? []
      setSelected(links)
      setRequired((data.links?.required_functions || []).join(', '))
      setRoutes(data.agent_routes || {})
      if (edit) return
      if (!data.saved && !data.projects?.length) setError('Connect an online Team project to share this app.')
    } catch (cause) {
      const response = (cause as { response?: { data?: { message?: string; error?: string | { message?: string } } } }).response?.data
      const detail = typeof response?.error === 'string' ? response.error : response?.error?.message
      setError(response?.message || detail || (publish ? 'Could not confirm publication. Check the online project before retrying.' : 'Could not load the Team. Check your server connection.'))
    } finally { setBusy(false) }
  }

  async function inspectRows() {
    setBusy(true)
    setApproved(false)
    try {
      const {data} = await api.post<Review>('/api/dashboards', { action:'publish_online', mode:'review', workspace:page.workspace,
        dashboard_id:page.path!.split('/')[3], online_project:project, placement, tables:selected.tables }, {timeout:120000})
      if (data.revision !== review.revision || data.target_revision !== review.target_revision || !data.table_review?.length) throw new Error()
      setReview({...data, projects: review.projects, blocked: review.blocked})
    } catch { setError('Could not read the selected rows. Refresh the review before sending.') }
    finally { setBusy(false) }
  }

  function choices(key: keyof Selection, title: string, items?: Choice[]) {
    if (!items?.length) return null
    return <fieldset className="space-y-1" disabled={busy}>
      <legend className="mb-1 font-medium">{title}</legend>
      {items.map(item => <label key={item.id} className="flex cursor-pointer items-center gap-2 py-1">
        <input type="checkbox" checked={selected[key].includes(item.id)} onChange={event => {
          const next = event.target.checked ? [...selected[key], item.id] : selected[key].filter(id => id !== item.id)
          if (key === 'tables' && !editing) {
            setApproved(false)
            setReview({...review, table_review:undefined, review_key: initialKey.current})
          }
          const updated = { ...selected, [key]: next }
          if (key === 'workflows' && !event.target.checked) {
            updated.timers = selected.timers.filter(id => review.timer_workflows?.[id] !== item.id)
          }
          const workflow = key === 'timers' && event.target.checked && review.timer_workflows?.[item.id]
          if (workflow && !selected.workflows.includes(workflow)) updated.workflows = [...selected.workflows, workflow]
          setSelected(updated)
        }} />
        <span className="break-all">{item.name}</span>
      </label>)}
    </fieldset>
  }
  const names = (values?: string[]) => values?.map(id => ({ id, name: id }))
  const recipient = (id:string) => routes['timer:'+id] || (selected.linked_agents.includes(review.timer_agents?.[id] || '') && routes[review.timer_agents?.[id] || '']) || ''
  function route(key:string, label:string, value:string) {
    return <label key={key} className="block">{label}
      <select className={field} disabled={busy} value={value} onChange={e=>setRoutes({...routes,[key]:e.target.value})}>
        <option value="">Select an agent</option>
        {(!key.startsWith('timer:') || value.startsWith('new:')) && <option value={key.startsWith('timer:') ? value : 'new:'+key}>Set up an app assistant</option>}
        {review.agents?.map(a=><option value={a.id} key={a.id}>{a.name}</option>)}
      </select>
      {!key.startsWith('timer:') && value==='new:'+key && <textarea className={field} maxLength={2000} disabled={busy} value={roles[key]||''} placeholder="What should the assistant do for this app? Do not include private information." onChange={e=>setRoles({...roles,[key]:e.target.value})}/>}
    </label>
  }
  return <>
    {!share && <button type="button" className="h-8 rounded-md px-2 text-xs hover:bg-muted" onClick={()=>{modal.current?.showModal();void request('',false,true)}}>App links</button>}
    {share && <button type="button" className="inline-flex h-8 items-center gap-1.5 rounded-md border border-border px-2 text-xs hover:bg-muted" title={heading} onClick={() => { modal.current?.showModal(); void request('') }}>
      <Share className="h-4 w-4" /><span>Share</span>
    </button>}
    <dialog ref={modal} aria-labelledby={headingId} onCancel={event => { if (busy) event.preventDefault() }}
      className="m-auto max-h-[85dvh] w-[min(30rem,94vw)] overflow-auto rounded-xl border border-border bg-background p-5 text-sm text-foreground shadow-xl backdrop:bg-overlay/40">
      <header className="flex items-center justify-between gap-4">
        <h2 id={headingId} className="text-base font-semibold">{editing ? 'App links' : review.saved ? 'App shared' : heading}</h2>
        <button type="button" aria-label="Close" disabled={busy} onClick={() => modal.current?.close()}><X className="h-4 w-4" /></button>
      </header>
      <p className="mb-4 mt-1 truncate text-muted-foreground">{page.title}</p>
      {!!review.pending?.length && <p role="alert" className="text-destructive">Schedule move unconfirmed: {review.pending.join(', ')}. Check both locations before restarting either schedule.</p>}
      {review.saved ? <div className="space-y-3">
        <p>{review.projects?.find(item=>item.id===project)?.name}</p>
        <p>{review.audience}</p>
        {review.setup_pending && <p role="status">App saved. Setup verification is pending. Check the destination assistant’s chat for the result. No schedules moved.</p>}
        {!!Object.keys(review.moved || {}).length && <p>Schedules moved · {Object.keys(review.moved || {}).length}</p>}
        {review.url && <a href={review.url} target="_blank" rel="noreferrer" className="block break-all text-primary underline">Open online app</a>}
      </div> : <div className="space-y-4">
        {!editing && (review.projects?.length ?? 0) > 1 && <label className="block">Online Team project
          <select className={field} value={project} disabled={busy} onChange={event => void request(event.target.value)}>
            <option value="">Choose an online project</option>
            {review.projects?.map(p => <option key={p.id} value={p.id}>{p.name}</option>)}
          </select>
        </label>}
        {review.revision && (editing || review.review_key) && <>
          <p className="rounded-md bg-muted p-3 text-xs">{editing ? 'Choose what this app uses. Nothing is sent when you save these links. Leave everything clear for a standalone app.' : 'Who can use it: ' + review.audience + '. Saved links are selected. Uncheck anything to leave it here. Existing online workflows are reused and online data stays in place.'}</p>
          {choices('workflows', 'Python workflows', review.workflows)}
          {choices('linked_functions', 'Project functions', names(review.functions))}
          {(editing || required) && <label className="block">Required online functions
            <input className={field} disabled={busy || !editing} value={required} placeholder="load_orders, save_order" onChange={e=>setRequired(e.target.value)} />
          </label>}
          {editing && <button type="button" className="text-xs text-primary" disabled={busy} onClick={()=>{setSelected(empty); setRequired('')}}>Clear all links</button>}
          {choices('linked_agents', 'Agents', review.local_agents)}
          {!editing && selected.linked_agents.map(id=>route(id,'Destination for '+(review.local_agents?.find(a=>a.id===id)?.name || 'missing agent'),routes[id]||''))}
          {choices('timers', editing ? 'Message schedules' : 'Move message schedules off this computer', review.timers?.filter(t=>!review.timer_workflows?.[t.id]))}
          {choices('timers', editing ? 'Workflow schedules' : 'Move workflow schedules off this computer',
            review.timers?.filter(timer => review.timer_workflows?.[timer.id]).map(timer => {
              const workflow = review.workflows?.find(item => item.id === review.timer_workflows?.[timer.id])
              return { id: timer.id, name: timer.name + ' → ' + (workflow?.name || 'Missing workflow') }
            })
          )}
          {!editing && selected.timers.filter(id=>!review.timer_workflows?.[id]).map(id=>route('timer:'+id,'Deliver '+(review.timers?.find(t=>t.id===id)?.name || 'schedule')+' to',recipient(id)))}
          {choices('tables', 'Tables · all rows on first publish', names(review.tables))}
          {!editing && !!selected.tables.length && (!review.table_review ?
            <button type="button" className="underline" disabled={busy} onClick={()=>void inspectRows()}>Review selected rows</button> :
            <div className="space-y-2">
              {review.table_review.map(table=><div key={table.Name} className="max-h-48 overflow-auto rounded-md border p-2">
                <b>{table.Name} · {table.Columns.join(', ')}</b>
                <pre className="whitespace-pre-wrap break-all text-xs">{table.Rows}</pre>
              </div>)}
              <label><input type="checkbox" checked={approved} disabled={busy} onChange={e=>setApproved(e.target.checked)}/> Include these rows for {review.audience}</label>
            </div>)}
          {choices('assets', 'Referenced files', names(review.assets))}
          <p className="text-xs text-muted-foreground">Linked agents check the installed app before schedules move. Open their destination chats for results. New assistants receive only the app instructions above. Chat history and credentials stay here. Set up connections, Watchers and webhooks separately.</p>
        </>}
        {error && <p role="alert" className="text-destructive">{error} <button type="button" disabled={busy} className="underline" onClick={()=>void request('')}>Refresh review</button></p>}
        <footer className="flex items-center justify-end gap-3">
          {busy && <span role="status">Checking destination and app…</span>}
          {error && <button type="button" disabled={busy} onClick={() => void request(project,false,editing)}>Refresh review</button>}
          <button type="button" className="rounded-md bg-primary px-3 py-2 text-primary-foreground disabled:opacity-50" disabled={busy || !!error || !review.revision || (!editing && (!review.review_key || (!!selected.tables.length && !approved) || selected.timers.some(id=>!review.timer_workflows?.[id] && !recipient(id)) || selected.linked_agents.some(id=>!routes[id] || (routes[id]==='new:'+id && !roles[id]?.trim()))))} onClick={() => void request(project, true, editing)}>{editing ? 'Save links' : review.target_revision ? 'Update shared app' : 'Share with Team'}</button>
        </footer>
      </div>}
    </dialog>
  </>
}
