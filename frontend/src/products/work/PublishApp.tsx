import { useRef, useState } from 'react'
import { CloudUpload, X } from 'lucide-react'
import api from '../../services/api'
import { isLocalDeployment } from '../productSurfaceConfig'
import type { ProjectDashboardPage } from './projectDashboardOpen'

type Choice = { id: string; name: string }
type Review = {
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
type Selection = Record<'tables' | 'workflows' | 'timers' | 'assets', string[]>
const empty: Selection = { tables: [], workflows: [], timers: [], assets: [] }
const field = 'mt-1 w-full rounded-md border border-border bg-background px-3 py-2 text-sm'

export function PublishApp({ page }: { page: ProjectDashboardPage }) {
  const modal = useRef<HTMLDialogElement>(null)
  const [project, setProject] = useState('')
  const [review, setReview] = useState<Review>({})
  const [agent, setAgent] = useState('')
  const [selected, setSelected] = useState<Selection>(empty)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  if (!isLocalDeployment() || page.connection || !page.path?.startsWith('db/reports/managed/')) return null

  async function request(target: string, publish = false) {
    if (busy) return
    setBusy(true)
    setError('')
    if (!publish) {
      setProject(target)
      setReview(target ? { projects: review.projects } : {})
      setSelected(empty)
      setAgent('')
    }
    try {
      const { data } = await api.post<Review>('/api/dashboards', {
        action: 'publish_online', mode: publish ? 'publish' : 'review', workspace: page.workspace,
        dashboard_id: page.path!.split('/')[3], online_project: target,
        ...(publish ? { ...selected, online_agent: agent, revision: review.revision, expected_revision: review.target_revision } : {}),
      }, { timeout: 120000 })
      setReview(data)
      if (!data.url && !data.projects?.length) setError('Add an online project to this Team first.')
    } catch (cause) {
      const response = (cause as { response?: { data?: { message?: string; error?: string | { message?: string } } } }).response?.data
      const detail = typeof response?.error === 'string' ? response.error : response?.error?.message
      setError(response?.message || detail || (publish ? 'Could not confirm publication. Check the online project before retrying.' : 'Could not load the Team. Check your server connection.'))
    } finally { setBusy(false) }
  }

  function choices(key: keyof Selection, title: string, items?: Choice[]) {
    if (!items?.length) return null
    return <fieldset className="space-y-1" disabled={busy}>
      <legend className="mb-1 font-medium">{title}</legend>
      {items.map(item => <label key={item.id} className="flex cursor-pointer items-center gap-2 py-1">
        <input type="checkbox" checked={selected[key].includes(item.id)} onChange={event => {
          const next = event.target.checked ? [...selected[key], item.id] : selected[key].filter(id => id !== item.id)
          setSelected({ ...selected, [key]: next })
        }} />
        <span className="break-all">{item.name}</span>
      </label>)}
    </fieldset>
  }
  const names = (values?: string[]) => values?.map(id => ({ id, name: id }))
  return <>
    <button type="button" className="inline-flex h-8 items-center gap-1.5 rounded-md border border-border px-2 text-xs hover:bg-muted" title="Publish to Team" aria-label="Publish to Team" onClick={() => { modal.current?.showModal(); void request('') }}>
      <CloudUpload className="h-4 w-4" /><span className="hidden sm:inline">Publish to Team</span>
    </button>
    <dialog ref={modal} aria-labelledby="publish-app-heading" onCancel={event => { if (busy) event.preventDefault() }}
      className="m-auto max-h-[85dvh] w-[min(30rem,94vw)] overflow-auto rounded-xl border border-border bg-background p-5 text-sm text-foreground shadow-xl backdrop:bg-overlay/40">
      <header className="flex items-center justify-between gap-4">
        <h2 id="publish-app-heading" className="text-base font-semibold">{review.url ? 'Published online' : 'Publish to Team'}</h2>
        <button type="button" aria-label="Close" disabled={busy} onClick={() => modal.current?.close()}><X className="h-4 w-4" /></button>
      </header>
      <p className="mb-4 mt-1 truncate text-muted-foreground">{page.title}</p>
      {review.url ? <div className="space-y-3">
        <p>{review.audience}</p>
        {!!Object.keys(review.moved || {}).length && <p>Schedules moved online · {Object.keys(review.moved || {}).length}</p>}
        <a href={review.url} target="_blank" rel="noreferrer" className="block break-all text-primary underline">Open online app</a>
      </div> : <div className="space-y-4">
        <label className="block">Online project
          <select className={field} value={project} disabled={busy} onChange={event => void request(event.target.value)}>
            <option value="">Select a project</option>
            {review.projects?.map(p => <option key={p.id} value={p.id}>{p.name}</option>)}
          </select>
        </label>
        {review.revision && <>
          <p className="rounded-md bg-muted p-3 text-xs">{review.audience}. Saving makes the app live immediately. {review.target_revision ? 'This replaces the app code and keeps online data.' : 'Select only the data and background work this app needs.'}</p>
          {choices('tables', 'Copy all rows from selected tables', names(review.tables))}
          {choices('assets', 'Copy referenced files', names(review.assets))}
          {choices('workflows', 'Create Python workflows online', review.workflows)}
          {choices('timers', 'Move message schedules off this Mac', review.timers)}
          {!!selected.timers.length && <label className="block">Deliver scheduled messages to
            <select className={field} disabled={busy} value={agent} onChange={event => setAgent(event.target.value)}>
              <option value="">Select an online agent</option>
              {review.agents?.map(a => <option key={a.id} value={a.id}>{a.name}</option>)}
            </select>
          </label>}
          <p className="text-xs text-muted-foreground">Bundled files and scripts travel with the app. Set up external connections, project functions, Watchers and webhooks online separately. Check dynamic file paths before publishing.</p>
        </>}
        {error && <p role="alert" className="text-destructive">{error}</p>}
        <footer className="flex items-center justify-end gap-3">
          {busy && <span role="status">Working…</span>}
          {error && <button type="button" disabled={busy} onClick={() => void request(project)}>Refresh review</button>}
          <button type="button" className="rounded-md bg-primary px-3 py-2 text-primary-foreground disabled:opacity-50" disabled={busy || !!error || !review.revision || (!!selected.timers.length && !agent)} onClick={() => void request(project, true)}>{review.target_revision ? 'Update online app' : 'Publish'}</button>
        </footer>
      </div>}
    </dialog>
  </>
}
