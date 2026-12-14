import { useLiveRefetch } from '../../hooks/useLiveRefetch'
import { SidebarPlace } from './SidebarPlace'
import { useProjectDisclosure, sidebarPreferenceScope, type SidebarPreferenceScope } from './useProjectDisclosure'
import { useEffect, useRef, useState } from 'react'
import { ChevronRight, CirclePlay, LayoutGrid, Plus } from 'lucide-react'
import api from '../../services/api'
import { crewDashboardsTab, crewTerminalTarget } from '../../products/work/teamApi'
import { useProjectDashboardPage } from '../../products/work/projectDashboardOpen'
import { useCompanyPageStore } from '../../products/work/company/companyPageStore'
import { sidebarAgentDisclosureClass, sidebarNestedAgentRowClass } from './sidebarAgentLayout'
import { startSidebarProjectCreateDraft } from './sidebarProjectCreateDraft'

type Row = { removableId?: string; key: string; title: string; workspace: string; path?: string; connection?: string; motion?: boolean; space?: string }

const INLINE_DASHBOARD_LIMIT = 5

async function loadSidebarDashboardsTab(target: Parameters<typeof crewDashboardsTab>[0]) {
  const combined = await crewDashboardsTab(target, 'sidebar')
  if (combined.filter === 'sidebar') return [combined]
  // Backwards-compatible fallback for older servers that map unknown kind=sidebar to "all" (artifacts).
  const legacy = await Promise.allSettled([crewDashboardsTab(target, 'dashboard'), crewDashboardsTab(target, 'motion')])
  return legacy.flatMap(res => res.status === 'fulfilled' ? [res.value] : [])
}

/** A project's dashboards in the left menu (owner, 29 Nov): a quiet footer disclosure matching Archived/Offline,
 * capped to 5 inline rows with an "All N dashboards…" toggle so large lists never flood the sidebar. Live and motion
 * dashboards both count. A project on another connection (an online project seen from the Mac, owner 4 Dec: "online
 * same as mac") is listed through that connection and opens full width the same way. */
export function SidebarProjectDashboards({ projectId, connection, preferences = sidebarPreferenceScope(connection) }: { projectId: string; connection?: string; preferences?: SidebarPreferenceScope }) {
  const { open, toggle } = useProjectDisclosure('apps', projectId, preferences)
  const [showAll, setShowAll] = useState(false)
  const [rows, setRows] = useState<Row[]>([])
  const [loadedFor, setLoadedFor] = useState('')
  const [refresh, setRefresh] = useState(0)
  useLiveRefetch(() => setRefresh(n => n + 1), {
    kinds: ['report'], enabled: open, refreshOnFocus: true,
    fallbackMs: 60_000, safetyMs: 120_000, minIntervalMs: 5_000,
  })
  const loadedProjectRef = useRef('')
  const scopeKey = `${connection || ''}|${projectId}`
  const loaded = loadedFor === scopeKey
  const current = useProjectDashboardPage(state => state.page?.projectId === projectId ? `${state.page.workspace}|${state.page.path || ''}` : undefined)
  useEffect(() => {
    // Load on mount / project switch and refresh when opening, but never refetch on collapse.
    if (!open && loadedProjectRef.current === scopeKey) return
    const switched = loadedProjectRef.current !== scopeKey
    loadedProjectRef.current = scopeKey
    if (switched) setRows([])
    let active = true
    const target = { project: projectId, connection }
    // A Mac project whose Team lives online (owner, 4 Dec): the Team's online projects and their dashboards are on that
    // server, so they are read there, through the Mac's binding, and open through it.
    const teamProjects = connection ? Promise.resolve<Row[]>([]) : crewTerminalTarget(projectId).then(async team => {
      if (!team.connection || !team.localProject || team.sshConnection) return []
      const lists = await loadSidebarDashboardsTab(team)
      const out: Row[] = []
      for (const list of lists) for (const item of list.items) if (item.workspace && (item.kind === 'dashboard' || item.kind === 'motion')) out.push({ key: `${item.workspace}|${item.path}`, title: item.title, workspace: item.workspace, path: item.path, connection: team.connection, motion: item.kind === 'motion', space: item.space })
      return out
    }).catch(() => [] as Row[])
    void Promise.allSettled([
      loadSidebarDashboardsTab(target),
      // A workflow's dashboards are read from this window's server only.
      connection ? Promise.reject(new Error('another connection')) : api.get<{ dashboards: { workspace_path: string; name: string }[] }>('/api/crew-dashboards', { params: { crew_id: projectId } }),
      teamProjects,
    ]).then(([ownLists, workflows, team]) => {
      if (!active) return
      const next: Row[] = []
      if (ownLists.status === 'fulfilled') {
        for (const list of ownLists.value) for (const item of list.items) if ((item.kind === 'dashboard' || item.kind === 'motion') && !item.from_team) {
          // A dashboard of an online project in this Team carries that project's workspace (owner, 4 Dec).
          const workspace = item.workspace || list.workspace
          next.push({ key: `${workspace}|${item.path}`, title: item.title, workspace, path: item.path, removableId: item.can_delete && workspace === list.workspace ? item.id : undefined, motion: item.kind === 'motion' })
        }
      }
      if (workflows.status === 'fulfilled') for (const item of workflows.value.data.dashboards || []) next.push({ key: `${item.workspace_path}|`, title: item.name, workspace: item.workspace_path })
      if (team.status === 'fulfilled') for (const row of team.value) if (!next.some(own => own.key === row.key)) next.push(row)
      setRows(next)
      setLoadedFor(scopeKey)
    })
    return () => { active = false }
  }, [projectId, connection, open, scopeKey, refresh])
  const show = (row: Row) => {
    if (current === row.key && useProjectDashboardPage.getState().page?.connection === (row.connection ?? connection)) {
      useProjectDashboardPage.getState().close()
      return
    }
    useCompanyPageStore.getState().setOpen(false)
    useProjectDashboardPage.getState().open({ projectId, workspace: row.workspace, path: row.path, title: row.title, removableId: row.removableId, connection: row.connection ?? connection })
    window.dispatchEvent(new Event('close-app-sidebar'))
  }
  const visibleRows = showAll ? rows : rows.slice(0, INLINE_DASHBOARD_LIMIT)
  const hasMore = rows.length > INLINE_DASHBOARD_LIMIT
  return <div role="group" aria-label="Apps" className="-mt-1 mb-2">
    <button type="button" aria-expanded={open} onClick={toggle} className={sidebarAgentDisclosureClass}>
      <LayoutGrid aria-hidden="true" className="h-3 w-3 shrink-0" />
      <span className="truncate">{rows.length > 0 ? `Apps · ${rows.length}` : 'Apps'}</span>
      <ChevronRight aria-hidden="true" className={`ml-auto h-3 w-3 shrink-0 transition-transform ${open ? 'rotate-90' : ''}`} />
    </button>
    {open && <div role="list" className="pl-3">
      {visibleRows.map(row => <button key={row.key} role="listitem" type="button" title={row.title} onClick={() => show(row)} aria-current={current === row.key ? 'page' : undefined} className={`${sidebarNestedAgentRowClass} gap-1.5 pr-2 hover:bg-muted hover:text-foreground ${current === row.key ? 'bg-muted text-foreground' : 'text-muted-foreground'}`}>
        {/* Motion pages live only here (owner, 9 Dec), marked with a play icon. */}
        {row.motion && <CirclePlay aria-label="Motion" className="h-3 w-3 shrink-0" />}
        <span className="truncate">{row.title}</span><SidebarPlace connection={row.connection ?? connection} space={row.space}/>
      </button>)}
      {hasMore && <button type="button" onClick={() => setShowAll(value => !value)} className={`${sidebarNestedAgentRowClass} font-medium text-primary hover:bg-muted`}>
        <span>{showAll ? 'Show fewer' : `All ${rows.length} apps…`}</span>
      </button>}
      {!loaded && rows.length === 0 && (
        <div className={`${sidebarNestedAgentRowClass} text-xs text-muted-foreground/70`}>Loading…</div>
      )}
      {loaded && (
        <button
          type="button"
          onClick={() => startSidebarProjectCreateDraft(projectId, 'app', connection)}
          className={`${sidebarNestedAgentRowClass} gap-1.5 pr-2 text-xs text-muted-foreground/80 hover:bg-muted hover:text-foreground`}
        >
          <Plus aria-hidden="true" className="h-3 w-3 shrink-0" />
          <span className="truncate">{rows.length === 0 ? 'Add a new app' : 'New app'}</span>
        </button>
      )}
    </div>}
  </div>
}
