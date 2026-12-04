import { useEffect, useRef, useState } from 'react'
import { ChevronRight, LayoutDashboard } from 'lucide-react'
import api from '../../services/api'
import { crewDashboardsTab, teamDashboardAction, teamFailure } from '../../products/work/teamApi'
import { useChatStore } from '../../stores/useChatStore'
import { useProjectDashboardPage } from '../../products/work/projectDashboardOpen'
import { useBotsPageStore } from '../../products/work/bots/botsPageStore'
import { sidebarAgentDisclosureClass, sidebarAgentRowClass } from './sidebarAgentLayout'

type Row = { key: string; id?: string; title: string; workspace: string; path?: string }

const INLINE_DASHBOARD_LIMIT = 5

/** A project's dashboards in the left menu (owner, 29 Nov): a quiet footer disclosure matching Archived/Offline,
 * capped to 5 inline rows with an "All N dashboards…" toggle so large lists never flood the sidebar. Live and motion
 * dashboards both count. A project on another connection (an online project seen from the Mac, owner 4 Dec) is
 * listed through that connection and opens in the browser, since this window cannot load its pages. */
export function SidebarProjectDashboards({ projectId, connection }: { projectId: string; connection?: string }) {
  const [open, setOpen] = useState(false)
  const [showAll, setShowAll] = useState(false)
  const [rows, setRows] = useState<Row[]>([])
  const loadedProjectRef = useRef('')
  const current = useProjectDashboardPage(state => state.page?.projectId === projectId ? state.page.path || state.page.workspace : undefined)
  useEffect(() => {
    // Load on mount / project switch and refresh when opening, but never refetch on collapse.
    if (!open && loadedProjectRef.current === projectId) return
    loadedProjectRef.current = projectId
    let active = true
    const target = { project: projectId, connection }
    void Promise.allSettled([
      crewDashboardsTab(target, 'dashboard'),
      crewDashboardsTab(target, 'motion'),
      // A workflow's dashboards are read from this window's server only.
      connection ? Promise.reject(new Error('another connection')) : api.get<{ dashboards: { workspace_path: string; name: string }[] }>('/api/crew-dashboards', { params: { crew_id: projectId } }),
    ]).then(([own, motion, workflows]) => {
      if (!active) return
      const next: Row[] = []
      for (const list of [own, motion]) if (list.status === 'fulfilled') for (const item of list.value.items) if ((item.kind === 'dashboard' || item.kind === 'motion') && !item.from_team) next.push({ key: item.path, id: item.id, title: item.title, workspace: item.workspace || list.value.workspace, path: item.path })
      if (workflows.status === 'fulfilled') for (const item of workflows.value.data.dashboards || []) next.push({ key: item.workspace_path, title: item.name, workspace: item.workspace_path })
      setRows(next)
    })
    return () => { active = false }
  }, [projectId, connection, open])
  if (!rows.length) return null
  const show = (row: Row) => {
    if (connection) {
      if (!row.id) return
      void teamDashboardAction({ project: projectId, connection }, row.id, 'link').then(({ url }) => {
        if (!url) { useChatStore.getState().addToast('Publish this dashboard first; then it opens in the browser.', 'info'); return }
        if (window.electronAPI?.openExternal) window.electronAPI.openExternal(url)
        else window.open(url, '_blank', 'noopener,noreferrer')
      }).catch(cause => useChatStore.getState().addToast(teamFailure(cause).message, 'error'))
      return
    }
    useBotsPageStore.getState().setOpen(false)
    useProjectDashboardPage.getState().open({ projectId, workspace: row.workspace, path: row.path, title: row.title })
    window.dispatchEvent(new Event('close-app-sidebar'))
  }
  const visibleRows = showAll ? rows : rows.slice(0, INLINE_DASHBOARD_LIMIT)
  const hasMore = rows.length > INLINE_DASHBOARD_LIMIT
  return <div role="group" aria-label="Dashboards" className="-mt-2 mb-2">
    <button type="button" aria-expanded={open} onClick={() => setOpen(value => !value)} className={sidebarAgentDisclosureClass}>
      <LayoutDashboard aria-hidden="true" className="h-3 w-3 shrink-0" />
      <span className="truncate">Dashboards · {rows.length}</span>
      <ChevronRight aria-hidden="true" className={`ml-auto h-3 w-3 shrink-0 transition-transform ${open ? 'rotate-90' : ''}`} />
    </button>
    {open && <div role="list" className="pl-3">
      {visibleRows.map(row => <button key={row.key} role="listitem" type="button" title={row.title} onClick={() => show(row)} aria-current={current === row.key ? 'page' : undefined} className={`${sidebarAgentRowClass} hover:bg-muted hover:text-foreground ${current === row.key ? 'bg-muted text-foreground' : 'text-muted-foreground'}`}>
        <span className="truncate">{row.title}</span>
      </button>)}
      {hasMore && <button type="button" onClick={() => setShowAll(value => !value)} className={`${sidebarAgentRowClass} font-medium text-primary hover:bg-muted`}>
        <span>{showAll ? 'Show fewer' : `All ${rows.length} dashboards…`}</span>
      </button>}
    </div>}
  </div>
}
