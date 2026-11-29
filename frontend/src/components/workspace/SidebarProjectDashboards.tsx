import { useEffect, useState } from 'react'
import { ChevronRight, LayoutDashboard } from 'lucide-react'
import api from '../../services/api'
import { crewDashboardsTab } from '../../products/work/teamApi'
import { requestProjectDashboard } from '../../products/work/projectDashboardOpen'
import { useProductSurfaceStore } from '../../stores/useProductSurfaceStore'
import { openAppProduct } from '../../utils/appNavigation'
import { sidebarAgentDisclosureClass, sidebarAgentRowClass, sidebarGroupHeaderClass } from './sidebarAgentLayout'

type Row = { key: string; title: string; workspace: string; path?: string }
const shownAtMost = 5

/** A project's dashboards in the left menu (owner, 29 Nov: "dashboards for a project in the left menu itself"): a
 * fold under its agents, closed until opened, listing the project's own published dashboards and its workflows'.
 * Artifacts stay on the Artifacts page. A click opens the project on its Dashboard view with that dashboard. */
export function SidebarProjectDashboards({ projectId }: { projectId: string }) {
  const [open, setOpen] = useState(false)
  const [rows, setRows] = useState<Row[]>([])
  useEffect(() => {
    let active = true
    void Promise.allSettled([
      crewDashboardsTab({ project: projectId }, 'dashboard'),
      api.get<{ dashboards: { workspace_path: string; name: string }[] }>('/api/crew-dashboards', { params: { crew_id: projectId } }),
    ]).then(([own, workflows]) => {
      if (!active) return
      const next: Row[] = []
      if (own.status === 'fulfilled') for (const item of own.value.items) if (item.kind === 'dashboard' && !item.from_team) next.push({ key: item.path, title: item.title, workspace: item.workspace || own.value.workspace, path: item.path })
      if (workflows.status === 'fulfilled') for (const item of workflows.value.data.dashboards || []) next.push({ key: item.workspace_path, title: item.name, workspace: item.workspace_path })
      setRows(next)
    })
    return () => { active = false }
  }, [projectId, open])
  if (!rows.length) return null
  const show = (row?: Row) => {
    if (row) requestProjectDashboard(projectId, row.workspace, row.path)
    if (useProductSurfaceStore.getState().selectedWorkProjectId !== projectId) openAppProduct({ surface: 'work', id: projectId })
    window.dispatchEvent(new Event('close-app-sidebar'))
  }
  // Shown like the project's agent groups (TEAM 6): a small grey heading, here with the dashboard icon.
  return <div role="group" aria-label="Dashboards">
    <button type="button" aria-expanded={open} onClick={() => setOpen(value => !value)} className={sidebarGroupHeaderClass}>
      <LayoutDashboard aria-hidden="true" className="h-3 w-3 shrink-0" />
      <span className="min-w-0 truncate">Dashboards</span><span className="shrink-0 font-normal tracking-normal">{rows.length}</span>
      <span className="flex-1" /><ChevronRight aria-hidden="true" className={`h-3 w-3 shrink-0 transition-transform ${open ? 'rotate-90' : ''}`} />
    </button>
    {open && <div role="list" className="ml-2 border-l border-dashed border-border pl-1">
      {rows.slice(0, shownAtMost).map(row => <button key={row.key} role="listitem" type="button" title={row.title} onClick={() => show(row)} className={`${sidebarAgentRowClass} text-muted-foreground hover:bg-muted hover:text-foreground`}>
        <span className="truncate">{row.title}</span>
      </button>)}
      {rows.length > shownAtMost && <button type="button" onClick={() => show(rows[0])} className={sidebarAgentDisclosureClass}>All dashboards →</button>}
    </div>}
  </div>
}
