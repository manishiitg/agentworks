import { localShareSource, reviewTeamProject } from './teamShareProject'
import { useRef, useState } from 'react'
import { Cloud, Share, X } from 'lucide-react'
import api from '../../services/api'
import { isLocalDeployment } from '../productSurfaceConfig'
import { useProjectDashboardPage, type ProjectDashboardPage } from './projectDashboardOpen'
import { sidebarGroupKey, useSidebarAppGroups } from '../../components/workspace/sidebarAppGroups'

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
  one_step?: boolean
  unavailable?: number
}
type Selection = Record<'linked_agents' | 'linked_functions' | 'tables' | 'workflows' | 'timers' | 'assets', string[]>
const empty: Selection = { linked_agents: [], linked_functions: [], tables: [], workflows: [], timers: [], assets: [] }
const field = 'mt-1 w-full rounded-md border border-border bg-background px-3 py-2 text-sm'
const NEW_PROJECT = '__new_online_project__'

/** Move online in one step (#8041, owner-approved mockup 14 Dec): everything the app's saved links name is chosen,
 * each linked agent gets a new agent online for this app, and a message schedule moves only when it has someone to
 * deliver to. "Change what moves" opens the per-item choices for exceptions. */
export function oneStepDefaults(data: Review, links: Selection, title: string) {
  const routes = { ...(data.agent_routes || {}) }
  const roles: Record<string, string> = {}
  for (const id of links.linked_agents) if (!routes[id]) {
    routes[id] = 'new:' + id
    const name = data.local_agents?.find(agent => agent.id === id)?.name
    roles[id] = `Look after the "${title}" app for the people in this project${name ? `, as ${name} does on the Mac` : ''}.`
  }
  const agentOf = (id: string) => data.timer_agents?.[id] || ''
  const recipient = (id: string) => routes['timer:' + id] || (links.linked_agents.includes(agentOf(id)) && routes[agentOf(id)]) || ''
  const timers = links.timers.filter(id => data.timer_workflows?.[id] ? links.workflows.includes(data.timer_workflows[id]) : !!recipient(id))
  return { routes, roles, selected: { ...links, timers } }
}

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
  const [detail, setDetail] = useState(false)
  const [showRows, setShowRows] = useState(false)
  const [removed, setRemoved] = useState(false)
  const [moving, setMoving] = useState(false)
  // Set while "New online project…" is chosen in the picker: the name the new project gets.
  const [newName, setNewName] = useState<string | null>(null)
  const group = useSidebarAppGroups(state => page.appId ? state.apps[sidebarGroupKey(page.projectId, page.connection)]?.[page.appId] : undefined)
  if (!canPublishLocalApp(page)) return null
  // No Team, no Move online (owner, 15 Dec): the server reports whether this project can move apps online.
  if (share && group && group.can_move === false) return null
  const oneStep = share && !!review.one_step

  async function request(target: string, publish = false, edit = false, projects?: Choice[]) {
    if (busy) return
    setEditing(edit)
    setBusy(true)
    setMoving(publish && !edit)
    setError('')
    if (!publish) {
      setApproved(false)
      setProject(target)
      setReview(target ? { projects: projects ?? review.projects } : {})
      setNewName(null)
      setSelected(empty)
      setRoutes({})
      setRoles({})
      setDetail(false)
      setShowRows(false)
    }
    try {
      const load = (destination: string) => api.post<Review>('/api/dashboards', {
        action: 'publish_online', mode: edit ? (publish ? 'save_links' : 'links') : (publish ? 'publish' : 'review'), workspace: page.workspace,
        dashboard_id: page.path!.split('/')[3], online_project: destination, placement: edit ? undefined : placement,
        ...(publish ? { ...selected, review_key:review.review_key, required_functions: required.split(',').map(v=>v.trim()).filter(Boolean), agent_routes: routes, app_roles:roles, revision: review.revision, expected_revision: review.target_revision } : {}),
      }, { timeout: 210000 })
      let { data } = await load(target)
      let chosen = target
      if (edit && publish) { modal.current?.close(); return }
      if (!edit && !publish && !target) {
        data = await reviewTeamProject(page.projectId, 'app', data, load, id => { chosen = id; setProject(id) })
        // One step: with several online projects the first (the company's Team project) is already chosen; the
        // picker stays to change it.
        const first = data.projects?.[0]?.id
        if (data.one_step && !data.review_key && first && (data.projects?.length ?? 0) > 1) {
          console.info('[APP_PUBLISH] event=team_destination', { project: page.projectId, kind: 'app', count: data.projects?.length, selected: first, reason: 'one_step_first' })
          chosen = first
          setProject(first)
          data = { ...(await load(first)).data, projects: data.projects }
        }
      } else if (target) {
        data.projects = projects ?? review.projects
      }
      initialKey.current = data.review_key
      setReview(data)
      const links = { ...empty }
      for (const key of Object.keys(empty) as (keyof Selection)[]) links[key] = data.links?.[key] ?? []
      setSelected(links)
      setRequired((data.links?.required_functions || []).join(', '))
      setRoutes(data.agent_routes || {})
      if (edit) return
      // No online project takes apps from this person yet: the picker starts on a new one (owner, 15 Dec).
      if (!publish && data.one_step && !data.saved && !data.projects?.length) setNewName(page.title)
      if (!publish && data.one_step && data.review_key) {
        const defaults = oneStepDefaults(data, links, page.title)
        setRoutes(defaults.routes)
        setRoles(defaults.roles)
        setSelected(defaults.selected)
        console.info('[APP_PUBLISH] event=one_step_review', { project: page.projectId, workflows: defaults.selected.workflows.length, agents: defaults.selected.linked_agents.length,
          timers: defaults.selected.timers.length, timers_left: links.timers.length - defaults.selected.timers.length, tables: defaults.selected.tables.length })
        if (defaults.selected.tables.length) await inspectRows(data, defaults.selected.tables, chosen)
      }
      if (!data.saved && !data.projects?.length && !data.one_step) setError('Connect an online Team project to share this app.')
    } catch (cause) {
      const response = (cause as { response?: { data?: { message?: string; error?: string | { message?: string } } } }).response?.data
      const detail = typeof response?.error === 'string' ? response.error : response?.error?.message
      setError(response?.message || detail || (publish ? 'Could not confirm publication. Check the online project before retrying.' : 'Could not load the Team. Check your server connection.'))
    } finally { setBusy(false); setMoving(false) }
  }

  async function inspectRows(base: Review = review, tables: string[] = selected.tables, target: string = project) {
    setBusy(true)
    setApproved(false)
    try {
      const {data} = await api.post<Review>('/api/dashboards', { action:'publish_online', mode:'review', workspace:page.workspace,
        dashboard_id:page.path!.split('/')[3], online_project:target, placement, tables }, {timeout:120000})
      if (data.revision !== base.revision || data.target_revision !== base.target_revision || !data.table_review?.length) throw new Error()
      setReview({...data, projects: base.projects, blocked: base.blocked})
    } catch { setError('Could not read the selected rows. Refresh the review before sending.') }
    finally { setBusy(false) }
  }

  async function createProject() {
    if (busy || newName === null || !newName.trim()) return
    setBusy(true)
    setError('')
    let made: Choice | undefined
    try {
      const { data } = await api.post<Review>('/api/dashboards', { action: 'publish_online', mode: 'new_project', workspace: page.workspace,
        dashboard_id: page.path!.split('/')[3], new_project_name: newName.trim() }, { timeout: 120000 })
      made = data.projects?.[0]
      if (!made) throw new Error()
      console.info('[APP_PUBLISH] event=new_project', { project: page.projectId, target: made.id })
    } catch (cause) {
      const response = (cause as { response?: { data?: { message?: string; error?: string | { message?: string } } } }).response?.data
      setError(response?.message || (typeof response?.error === 'string' ? response.error : response?.error?.message) || 'Could not make the online project. Try again.')
    } finally { setBusy(false) }
    if (made) {
      const projects = [...(review.projects ?? []).filter(item => item.id !== made!.id), made]
      await request(made.id, false, false, projects)
    }
  }

  async function removeMacCopy() {
    setBusy(true)
    setError('')
    try {
      await api.post('/api/dashboards', { action: 'delete', workspace: page.workspace, dashboard_id: page.path!.split('/')[3] })
      console.info('[APP_PUBLISH] event=mac_copy_removed', { project: page.projectId, app: page.appId })
      setRemoved(true)
    } catch { setError('Could not remove the Mac copy. Try again from the left menu.') }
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
  const destination = review.projects?.find(item => item.id === project)?.name || 'the online project'
  const plural = (n: number, one: string) => `${n} ${one}${n === 1 ? '' : 's'}`
  const nameOf = (items: Choice[] | undefined, id: string) => items?.find(item => item.id === id)?.name || id

  function moveSummary() {
    const agentNote = (id: string) => routes[id]?.startsWith('new:') ? 'A new agent there for this app. This chat stays on your Mac.' : `Handled there by ${nameOf(review.agents, routes[id] || '')}.`
    const items: [string, string][] = [['The page', page.title]]
    for (const id of selected.linked_agents) items.push([`Agent: ${nameOf(review.local_agents, id)}`, agentNote(id)])
    if (selected.workflows.length) items.push([plural(selected.workflows.length, 'workflow'), selected.workflows.map(id => nameOf(review.workflows, id)).join(', ')])
    if (selected.timers.length) items.push([plural(selected.timers.length, 'schedule'), 'Turned off here and on there, once the online copy checks out.'])
    if (selected.tables.length) items.push([plural(selected.tables.length, 'table'), selected.tables.join(', ')])
    if (selected.linked_functions.length) items.push([plural(selected.linked_functions.length, 'function'), selected.linked_functions.join(', ')])
    if (selected.assets.length) items.push([plural(selected.assets.length, 'file'), selected.assets.join(', ')])
    return <div className="space-y-3">
      <p className="text-muted-foreground">It keeps working when your Mac is off. Who can open it: {review.audience}.</p>
      <ul aria-label="What moves" className="divide-y divide-border rounded-md border border-border">
        {items.map(([title, note], i) => <li key={i} className="flex items-start gap-2 px-3 py-2">
          <div className="min-w-0 flex-1"><b className="block font-medium">{title}</b><small className="block break-words text-muted-foreground">{note}</small></div>
          {moving && <span className="shrink-0 text-xs text-muted-foreground">Moving…</span>}
        </li>)}
      </ul>
      {items.length === 1 && <p className="text-xs text-muted-foreground">Only the page moves. Use Change what moves to add its workflows, agents or tables.</p>}
      {!!selected.tables.length && (review.table_review ? <div className="space-y-2 rounded-md bg-muted p-3">
        <label className="flex items-start gap-2"><input type="checkbox" checked={approved} disabled={busy} onChange={e => setApproved(e.target.checked)} />
          <span>Send these rows to {destination}. <button type="button" className="text-primary underline" onClick={() => setShowRows(!showRows)}>{showRows ? 'Hide the rows' : 'Look at the rows'}</button></span>
        </label>
        {showRows && review.table_review.map(table => <div key={table.Name} className="max-h-48 overflow-auto rounded-md border border-border bg-background p-2">
          <b>{table.Name} · {table.Columns.join(', ')}</b>
          <pre className="whitespace-pre-wrap break-all text-xs">{table.Rows}</pre>
        </div>)}
      </div> : <button type="button" className="text-primary underline" disabled={busy} onClick={() => void inspectRows()}>Look at the rows</button>)}
    </div>
  }

  function movedOnline() {
    const moved = Object.keys(review.moved || {}).length
    return <div className="space-y-3">
      {review.setup_pending
        ? <p role="status">{page.title} is online in {destination}. Its agent there is still checking it, so the schedules keep running on this Mac for now.</p>
        : <p>{page.title} is online in {destination}.{moved ? ` ${plural(moved, 'schedule')} now run there.` : ''}</p>}
      {page.removableId && <p className="rounded-md bg-muted p-3 text-xs">{removed ? 'The Mac copy is removed.' : <>The Mac copy is kept as a backup. <button type="button" className="text-primary underline" disabled={busy} onClick={() => void removeMacCopy()}>Remove the Mac copy</button></>}</p>}
      {error && <p role="alert" className="text-destructive">{error}</p>}
      <footer className="flex items-center justify-end gap-3">
        <button type="button" disabled={busy} onClick={() => modal.current?.close()}>Close</button>
        {review.url && <a href={review.url} target="_blank" rel="noreferrer" className="rounded-md bg-primary px-3 py-2 text-primary-foreground">Open the online app</a>}
      </footer>
    </div>
  }

  return <>
    {!share && <button type="button" className="h-8 rounded-md px-2 text-xs hover:bg-muted" onClick={()=>{modal.current?.showModal();void request('',false,true)}}>App links</button>}
    {share && <button type="button" className="inline-flex h-8 items-center gap-1.5 rounded-md border border-border px-2 text-xs hover:bg-muted" title={group ? (group.online ? 'Update the online app' : 'Move this app online') : heading} onClick={() => { modal.current?.showModal(); void request('') }}>
      {group ? <Cloud className="h-4 w-4" /> : <Share className="h-4 w-4" />}<span>{group ? (group.online ? 'Update online' : 'Move online') : 'Share'}</span>
    </button>}
    <dialog ref={modal} aria-labelledby={headingId} onCancel={event => { if (busy) event.preventDefault() }}
      onClose={() => { if (removed) useProjectDashboardPage.getState().close() }}
      className="m-auto max-h-[85dvh] w-[min(30rem,94vw)] overflow-auto rounded-xl border border-border bg-background p-5 text-sm text-foreground shadow-xl backdrop:bg-overlay/40">
      <header className="flex items-center justify-between gap-4">
        <h2 id={headingId} className="text-base font-semibold">{editing ? 'App links' : oneStep ? (review.saved ? 'Moved online' : 'Move online') : review.saved ? 'App shared' : heading}</h2>
        <button type="button" aria-label="Close" disabled={busy} onClick={() => modal.current?.close()}><X className="h-4 w-4" /></button>
      </header>
      <p className="mb-4 mt-1 truncate text-muted-foreground">{page.title}</p>
      {!!review.pending?.length && <p role="alert" className="text-destructive">Schedule move unconfirmed: {review.pending.join(', ')}. Check both locations before restarting either schedule.</p>}
      {review.saved && oneStep ? movedOnline() : review.saved ? <div className="space-y-3">
        <p>{review.projects?.find(item=>item.id===project)?.name}</p>
        <p>{review.audience}</p>
        {review.setup_pending && <p role="status">App saved. Setup verification is pending. Check the destination assistant’s chat for the result. No schedules moved.</p>}
        {!!Object.keys(review.moved || {}).length && <p>Schedules moved · {Object.keys(review.moved || {}).length}</p>}
        {review.url && <a href={review.url} target="_blank" rel="noreferrer" className="block break-all text-primary underline">Open online app</a>}
      </div> : <div className="space-y-4">
        {!editing && !review.saved && ((review.projects?.length ?? 0) > 1 || oneStep) && <label className="block">{oneStep ? 'Move to' : 'Online Team project'}
          <select className={field} value={newName !== null ? NEW_PROJECT : project} disabled={busy} onChange={event => {
            if (event.target.value !== NEW_PROJECT) { void request(event.target.value); return }
            setProject('')
            setReview({ projects: review.projects, one_step: review.one_step, unavailable: review.unavailable })
            setNewName(page.title)
          }}>
            {(!oneStep || (!project && newName === null)) && <option value="">Choose an online project</option>}
            {review.projects?.map(p => <option key={p.id} value={p.id}>{p.name}</option>)}
            {oneStep && <option value={NEW_PROJECT}>New online project…</option>}
          </select>
        </label>}
        {oneStep && newName !== null && <div className="flex items-end gap-2">
          <label className="block min-w-0 flex-1">Name of the new online project
            <input className={field} value={newName} maxLength={80} disabled={busy} onChange={event => setNewName(event.target.value)} />
          </label>
          <button type="button" className="h-9 rounded-md bg-primary px-3 text-primary-foreground disabled:opacity-50" disabled={busy || !newName.trim()} onClick={() => void createProject()}>Create</button>
        </div>}
        {oneStep && !!review.unavailable && <p className="text-xs text-muted-foreground">{review.unavailable === 1 ? '1 online project is' : `${review.unavailable} online projects are`} not listed because you can't add apps there yet. Ask its owner to make you a co-owner, or use a new online project.</p>}
        {review.revision && (editing || review.review_key) && oneStep && !detail && moveSummary()}
        {review.revision && (editing || review.review_key) && !(oneStep && !detail) && <>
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
          {oneStep && !editing && !!review.review_key && <button type="button" className="mr-auto text-xs text-primary" disabled={busy} onClick={() => setDetail(!detail)}>{detail ? 'Show summary' : 'Change what moves'}</button>}
          {busy && <span role="status">{moving && oneStep ? 'Your Mac keeps running the schedules until the online copy is ready.' : 'Checking destination and app…'}</span>}
          {error && <button type="button" disabled={busy} onClick={() => void request(project,false,editing)}>Refresh review</button>}
          <button type="button" className="rounded-md bg-primary px-3 py-2 text-primary-foreground disabled:opacity-50" disabled={busy || !!error || !review.revision || (!editing && (!review.review_key || (!!selected.tables.length && !approved) || selected.timers.some(id=>!review.timer_workflows?.[id] && !recipient(id)) || selected.linked_agents.some(id=>!routes[id] || (routes[id]==='new:'+id && !roles[id]?.trim()))))} onClick={() => void request(project, true, editing)}>{editing ? 'Save links' : oneStep ? (moving ? 'Moving…' : review.target_revision ? 'Update online app' : 'Move online') : review.target_revision ? 'Update shared app' : 'Share with Team'}</button>
        </footer>
      </div>}
    </dialog>
  </>
}
