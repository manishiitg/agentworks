import api from '../services/api'
import { followAppLink } from '../utils/appNavigation'
import { useCallback, useEffect, useState } from 'react'
import { ArrowUpRight, Globe2, LayoutDashboard, RefreshCw, Search, Users, X } from 'lucide-react'
import { PageIcon, usePageCoverImage } from './workflow/PageIcon'
import { dashboardDisplayName as dashboardTitle, dashboardDirectoryLink, loadDashboardDirectory, type DashboardDirectoryEntry as Dashboard } from '../services/dashboardDirectory'
import { useAuthStore } from '../stores/useAuthStore'
import { useWorkspaceConnectionStore } from '../stores/useWorkspaceConnectionStore'
import { WorkspaceTopToolbar } from './workspace/WorkspaceTopToolbar'
import { ProductSurfaceSwitcher } from './ProductSurfaceSwitcher'
import { WorkspacePageContent } from './workspace/WorkspacePageContent'

const PRODUCT_GROUPS = [
  { id: 'crew', label: 'Project' },
  { id: 'workflow', label: 'Workflows' },
] as const

/** Publication and access are decided by the same discovery service used by MCP. */
/** `embedded`: the Company page's Dashboards tab, under the Company header instead of its own toolbar. */
export function DashboardsPage({ navigationActive = true, embedded = false }: { navigationActive?: boolean; embedded?: boolean } = {}) {
  const account = useAuthStore(state => state.user?.id)
  const workspace = useWorkspaceConnectionStore(state => state.activeWorkspaceId)
  const [query, setQuery] = useState('')
  const [attempt, setAttempt] = useState(0)
  const [rows, setRows] = useState<Dashboard[] | null>(null)
  const [failed, setFailed] = useState(false)
  const [deleting, setDeleting] = useState<string | null>(null)
  const [confirmDelete, setConfirmDelete] = useState<string | null>(null)
  const [deleteError, setDeleteError] = useState('')
  const [partial, setPartial] = useState(false)
  const refresh = useCallback(() => setAttempt(value => value + 1), [])
  useEffect(() => {
    window.addEventListener('focus', refresh)
    return () => window.removeEventListener('focus', refresh)
  }, [refresh])
  useEffect(() => {
    const controller = new AbortController()
    setRows(null); setFailed(false); setPartial(false)
    void (async () => {
      try {
        const result = await loadDashboardDirectory(controller.signal)
        if (controller.signal.aborted) return
        setRows(result.dashboards); setPartial(result.partial)
      } catch {
        if (!controller.signal.aborted) setFailed(true)
      }
    })()
    return () => controller.abort()
  }, [account, workspace, attempt])

  const remove = async (row: Dashboard) => {
    const key = `${row.workspace}/${row.dashboard_id}`
    setDeleting(key); setDeleteError('')
    try {
      await api.post('/api/dashboards', { action: 'delete', workspace: row.workspace, dashboard_id: row.dashboard_id })
      setConfirmDelete(null); refresh()
    } catch { setDeleteError(`Could not delete this ${embedded ? 'app' : 'artifact'}. Try again.`) }
    finally { setDeleting(null) }
  }

  // The Company page's Dashboards tab lists dashboards and motion dashboards only, never Artifacts (owner, 6 Dec 2026).
  const listed = embedded ? rows?.filter(row => !row.artifact) ?? null : rows
  const noun = embedded ? 'app' : 'artifact'
  const search = query.trim().toLocaleLowerCase()
  const visible = listed?.filter(row => [dashboardTitle(row), row.project_title, row.description]
    .some(value => value?.toLocaleLowerCase().includes(search))) ?? []

  return <main className="flex h-full min-h-0 flex-col bg-background text-foreground">
    {!embedded && <WorkspaceTopToolbar navigationKind="page" navigationActive={navigationActive}>
      <ProductSurfaceSwitcher variant="header" menuTitle="Artifacts" menuContent={close => <div role="group" aria-label="Published artifacts" className="p-1">
        <button type="button" role="menuitem" aria-current="page" onClick={close} className="flex min-h-8 w-full items-center gap-2 rounded-md bg-muted/60 px-2 py-1.5 text-left text-xs"><LayoutDashboard className="h-4 w-4" />All artifacts</button>
        {rows?.map(row => <a key={`${row.workspace}/${row.dashboard_id}`} role="menuitem" onClick={event => { close(); followAppLink(event) }} href={dashboardDirectoryLink(row)} className="flex min-h-8 items-center gap-2 rounded-md px-2 py-1.5 text-xs text-muted-foreground hover:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"><Globe2 className="h-4 w-4 shrink-0" /><span className="truncate">{dashboardTitle(row)}</span></a>)}
        {rows === null && <p role="status" className="px-2 py-2 text-xs text-muted-foreground">{failed ? 'Artifacts could not be loaded.' : 'Loading artifacts…'}</p>}
      </div>} />
    </WorkspaceTopToolbar>}
    <div className="min-h-0 flex-1 overflow-y-auto">
      <WorkspacePageContent width="wide">
        <div className="mb-7 flex flex-col gap-5 sm:flex-row sm:items-end sm:justify-between">
          <div>
            <h2 className="text-2xl font-semibold tracking-tight">Your {noun}s</h2>
            <p className="mt-1.5 text-sm text-muted-foreground">Created by you or shared by your team.</p>
          </div>
          <div className="flex w-full items-center gap-2 sm:w-auto">
            <div className="relative min-w-0 flex-1 sm:w-72">
              <Search aria-hidden="true" className="pointer-events-none absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-foreground" />
              <input type="search" aria-label={`Search ${noun}s`} placeholder={`Search ${noun}s…`} value={query} onChange={event => setQuery(event.target.value)} className="h-10 w-full appearance-none rounded-lg border border-border bg-card pl-9 pr-9 text-sm outline-none placeholder:text-muted-foreground focus-visible:ring-2 focus-visible:ring-ring [&::-webkit-search-cancel-button]:hidden" />
              {query && <button type="button" aria-label="Clear search" onClick={() => setQuery('')} className="absolute right-2 top-1/2 -translate-y-1/2 rounded p-1 text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"><X aria-hidden="true" className="h-3.5 w-3.5" /></button>}
            </div>
            <button type="button" onClick={refresh} disabled={rows === null && !failed} aria-label={`Refresh ${noun}s`} title={`Refresh ${noun}s`} className="inline-flex h-10 w-10 shrink-0 items-center justify-center rounded-lg border border-border bg-card text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-50"><RefreshCw aria-hidden="true" className="h-4 w-4" /></button>
          </div>
        </div>
        {failed && <p role="alert" className="rounded-lg border border-border p-4 text-sm">{embedded ? 'Apps' : 'Artifacts'} could not be loaded. Use Refresh to try again.</p>}
        {!failed && rows === null && <p role="status" className="py-8 text-sm text-muted-foreground">Loading {noun}s…</p>}
        {partial && <p role="status" className="mb-5 rounded-lg border border-border p-3 text-sm text-muted-foreground">Some projects could not be loaded. Use Refresh to try again.</p>}
        {listed && search && <p role="status" className="mb-5 text-sm text-muted-foreground">{visible.length} {visible.length === 1 ? noun : `${noun}s`} found</p>}
        {listed && search && visible.length === 0 && <div className="rounded-xl border border-dashed border-border px-5 py-12 text-center">
          <Search aria-hidden="true" className="mx-auto mb-3 h-6 w-6 text-muted-foreground" />
          <h3 className="text-sm font-medium">No matching {noun}s</h3>
          <p className="mt-1 text-sm text-muted-foreground">Try a different name or project.</p>
          <button type="button" onClick={() => setQuery('')} className="mt-4 rounded-md px-3 py-1.5 text-sm font-medium text-primary hover:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">Clear search</button>
        </div>}
        {listed?.length === 0 && !search && <div className="rounded-xl border border-dashed border-border px-5 py-10 text-center">
          <Globe2 aria-hidden="true" className="mx-auto mb-3 h-6 w-6 text-muted-foreground" />
          <h3 className="text-sm font-medium">Your {noun}s will appear here</h3>
          <p className="mt-1 text-sm text-muted-foreground">{embedded ? 'Apps you create or can open through your organization will appear here.' : 'Artifacts you create or your team shares will appear here.'}</p>
        </div>}
        {listed && <div className="space-y-8">{PRODUCT_GROUPS.map(product => {
          const productItems = visible.filter(row => row.product === product.id)
          if (!productItems.length) return null
          const projects = new Map<string, Dashboard[]>()
          for (const row of productItems) {
            const items = projects.get(row.workspace)
            if (items) items.push(row)
            else projects.set(row.workspace, [row])
          }
          return <section key={product.id} aria-label={product.label}>
            <div className="mb-3 flex items-center gap-2">
              <h3 className="text-base font-semibold">{product.label}</h3>
              <span className="rounded-md bg-muted px-1.5 py-0.5 text-xs tabular-nums text-muted-foreground">{productItems.length}</span>
            </div>
            <div className="space-y-5">{Array.from(projects).sort(([, a], [, b]) => Number(b[0].shared_with_me) - Number(a[0].shared_with_me)).map(([workspace, items]) => {
              const projectName = items[0].project_title?.trim() || 'Untitled project'
              // Discovery assigns one audience to every dashboard in a project.
              const shared = items[0].shared_with_me
              const AudienceIcon = shared ? Users : LayoutDashboard
              return <section key={workspace} aria-label={projectName} data-dashboard-project>
                <div className="mb-2 flex flex-wrap items-center gap-x-3 gap-y-1">
                  <h4 className="text-sm font-semibold">{projectName}</h4>
                  <span className="text-xs tabular-nums text-muted-foreground">{items.length}</span>
                  <span className="inline-flex items-center gap-1.5 text-xs text-muted-foreground">
                    <AudienceIcon aria-hidden="true" className="h-3.5 w-3.5" />
                    {shared ? 'Shared with you' : 'Yours'}
                  </span>
                </div>
                <ul className="grid gap-3 sm:grid-cols-2 xl:grid-cols-3">
                  {items.map(row => {
                    const title = dashboardTitle(row)
                    return <li key={`${row.workspace}/${row.dashboard_id}`} className="flex min-w-0 flex-col">
                      <AppCard row={row} title={title} />
                      {row.managed && row.can_edit && <div className="mt-1 px-1 text-xs">
                        {confirmDelete === `${row.workspace}/${row.dashboard_id}` ? <div role="group" aria-label={`Delete ${title}`}>
                          <p className="py-2 text-muted-foreground">Delete this {noun} and disable its links? Files and history stay.</p>
                          <button type="button" disabled={deleting !== null} onClick={() => void remove(row)} className="rounded px-2 py-1 text-destructive hover:bg-destructive/10">{deleting ? 'Deleting…' : 'Delete'}</button>
                          <button type="button" disabled={deleting !== null} onClick={() => { setConfirmDelete(null); setDeleteError('') }} className="rounded px-2 py-1 text-muted-foreground hover:bg-muted">Cancel</button>
                          {deleteError && <p role="alert" className="py-1 text-destructive">{deleteError}</p>}
                        </div> : <button type="button" onClick={() => { setConfirmDelete(`${row.workspace}/${row.dashboard_id}`); setDeleteError('') }} className="rounded px-2 py-1 text-muted-foreground hover:bg-muted hover:text-destructive">Delete</button>}
                      </div>}
                    </li>
                  })}
                </ul>
              </section>
            })}</div>
          </section>
        })}</div>}
      </WorkspacePageContent>
    </div>
  </main>
}

/** One app on the Company page: its cover picture, icon, title and description, as the agent that made it set them (#8960). */
function AppCard({ row, title }: { row: Dashboard; title: string }) {
  const cover = usePageCoverImage(row.resource_id, row.has_image)
  return <a href={dashboardDirectoryLink(row)} onClick={followAppLink} className="group flex flex-1 flex-col overflow-hidden rounded-lg border border-border bg-card transition-colors hover:border-primary/40 hover:bg-muted/50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
    {row.has_image && <div className="aspect-[1200/630] w-full bg-muted">{cover && <img src={cover} alt="" className="h-full w-full object-cover" />}</div>}
    <span className="flex min-h-20 flex-1 items-center gap-3 p-4">
      <PageIcon icon={row.icon} fallback={Globe2} className="h-5 w-5" />
      <span className="min-w-0 flex-1">
        <span className="block break-words text-sm font-medium leading-snug">{title}</span>
        {row.description && <span className="mt-0.5 line-clamp-2 block text-xs text-muted-foreground">{row.description}</span>}
      </span>
      <ArrowUpRight aria-hidden="true" className="h-4 w-4 shrink-0 text-muted-foreground group-hover:text-foreground" />
    </span>
  </a>
}
