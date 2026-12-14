import { sidebarCode, sidebarEvent } from './sidebarEvent'
import { bindLinkedTarget, SidebarListNotice, useSidebarList, useSidebarSectionKey, type SidebarSectionProps } from './sidebarData'
import { useLiveRefetch } from '../../hooks/useLiveRefetch'
import { SidebarPlace } from './SidebarPlace'
import { useProjectDisclosure, sidebarPreferenceScope, type SidebarPreferenceScope } from './useProjectDisclosure'
import { useState } from 'react'
import { ChevronRight, CirclePlay, LayoutGrid, Plus } from 'lucide-react'
import api from '../../services/api'
import { crewDashboardsTab, crewTerminalTarget } from '../../products/work/teamApi'
import { projectDashboardKey, useProjectDashboardPage, type ProjectDashboardPage } from '../../products/work/projectDashboardOpen'
import { useCompanyPageStore } from '../../products/work/company/companyPageStore'
import { sidebarAgentDisclosureClass, sidebarNestedAgentRowClass } from './sidebarAgentLayout'
import { startSidebarProjectCreateDraft } from './sidebarProjectCreateDraft'

type Row = ProjectDashboardPage & { motion?: boolean; space?: string }

const INLINE_DASHBOARD_LIMIT = 5

async function loadSidebarDashboardsTab(target: Parameters<typeof crewDashboardsTab>[0]) {
  const combined = await crewDashboardsTab(target, 'sidebar')
  if (combined.filter === 'sidebar') return [combined]
  // Backwards-compatible fallback for older servers that map unknown kind=sidebar to "all" (artifacts).
  return Promise.all([crewDashboardsTab(target, 'dashboard'), crewDashboardsTab(target, 'motion')])
}

/** A project's dashboards in the left menu (owner, 29 Nov): a quiet footer disclosure matching Archived/Offline,
 * capped to 5 inline rows with an "All N dashboards…" toggle so large lists never flood the sidebar. Live and motion
 * dashboards both count. A project on another connection (an online project seen from the Mac, owner 4 Dec: "online
 * same as mac") is listed through that connection and opens full width the same way. */
export function SidebarProjectDashboards({ projectId, connection, preferences = sidebarPreferenceScope(connection) }: { projectId: string; connection?: string; preferences?: SidebarPreferenceScope }) {
  const props = { projectId, connection, preferences }
  return <ProjectDashboards key={useSidebarSectionKey(props)} {...props} />
}

function ProjectDashboards({ projectId, connection, preferences }: SidebarSectionProps) {
  const [refresh, setRefresh] = useState(0)
  const retry = () => setRefresh(n => n + 1)
  const { open, toggle } = useProjectDisclosure('apps', projectId, preferences)
  const [showAll, setShowAll] = useState(false)
  useLiveRefetch(retry, {
    kinds: ['report'], connection, enabled: open, refreshOnFocus: true,
    fallbackMs: 60_000, safetyMs: 120_000, minIntervalMs: 5_000,
  })
  const current = useProjectDashboardPage(state => state.page ? projectDashboardKey(state.page) : undefined)
  const own = useSidebarList<Row>(projectId, preferences.connection, 'apps', refresh, async () => {
    const lists = await loadSidebarDashboardsTab({ project: projectId, connection })
    const out: Row[] = []
    for (const list of lists) for (const item of list.items) if ((item.kind === 'dashboard' || item.kind === 'motion') && !item.from_team) {
      const workspace = item.workspace || list.workspace
      out.push({ projectId, connection, title: item.title, workspace, path: item.path, removableId: item.can_delete && workspace === list.workspace ? item.id : undefined, motion: item.kind === 'motion' })
    }
    return out
  })
  const workflows = useSidebarList<Row>(projectId, preferences.connection, 'apps-workflows', connection ? null : refresh, async () => {
    const result = await api.get<{ dashboards: { workspace_path: string; name: string }[] }>('/api/crew-dashboards', { params: { crew_id: projectId } })
    return (result.data.dashboards || []).map(item => ({ projectId, connection, title: item.name, workspace: item.workspace_path }))
  })
  const online = useSidebarList<Row>(projectId, preferences.connection, 'apps-linked', connection ? null : refresh, async bind => {
    const team = await crewTerminalTarget(projectId)
    if (!bindLinkedTarget(team, bind)) return []
    const lists = await loadSidebarDashboardsTab(team)
    const out: Row[] = []
    for (const list of lists) for (const item of list.items) if (item.workspace && (item.kind === 'dashboard' || item.kind === 'motion')) out.push({ projectId, title: item.title, workspace: item.workspace, path: item.path, connection: team.connection, motion: item.kind === 'motion', space: item.space })
    return out
  })
  const lists = connection ? [own] : [own, workflows, online]
  const unique = new Map<string, Row>()
  for (const list of lists) for (const row of list.rows) {
    const key = projectDashboardKey(row)
    if (!unique.has(key)) unique.set(key, row)
  }
  const rows = [...unique.values()]
  const loaded = lists.every(list => list.state === 'ready' || list.state === 'empty' || list.state === 'refreshing')
  const show = (row: Row) => {
    const closing = current === projectDashboardKey(row)
    sidebarEvent(`app=${closing ? 'close' : 'open'}`, row.projectId, row.connection ?? preferences.connection, sidebarCode(projectDashboardKey(row)))
    if (closing) {
      useProjectDashboardPage.getState().close()
      return
    }
    useCompanyPageStore.getState().setOpen(false)
    useProjectDashboardPage.getState().open(row)
    window.dispatchEvent(new Event('close-app-sidebar'))
  }
  const visibleRows = showAll ? rows : rows.slice(0, INLINE_DASHBOARD_LIMIT)
  const hasMore = rows.length > INLINE_DASHBOARD_LIMIT
  return <div role="group" aria-label="Apps" className="-mt-1 mb-2">
    <button type="button" aria-expanded={open} onClick={() => { if (!open) retry(); toggle() }} className={sidebarAgentDisclosureClass}>
      <LayoutGrid aria-hidden="true" className="h-3 w-3 shrink-0" />
      <span className="truncate">{rows.length > 0 ? `Apps · ${rows.length}` : 'Apps'}</span>
      <ChevronRight aria-hidden="true" className={`ml-auto h-3 w-3 shrink-0 transition-transform ${open ? 'rotate-90' : ''}`} />
    </button>
    {open && <div role="list" className="pl-3">
      {visibleRows.map(row => {
        const key = projectDashboardKey(row)
        return <button key={key} role="listitem" type="button" title={row.title} onClick={() => show(row)} aria-current={current === key ? 'page' : undefined} className={`${sidebarNestedAgentRowClass} gap-1.5 pr-2 hover:bg-muted hover:text-foreground ${current === key ? 'bg-muted text-foreground' : 'text-muted-foreground'}`}>
          {/* Motion pages live only here (owner, 9 Dec), marked with a play icon. */}
          {row.motion && <CirclePlay aria-label="Motion" className="h-3 w-3 shrink-0" />}
          <span className="truncate">{row.title}</span><SidebarPlace connection={row.connection} space={row.space}/>
        </button>
      })}
      {hasMore && <button type="button" onClick={() => setShowAll(value => !value)} className={`${sidebarNestedAgentRowClass} font-medium text-primary hover:bg-muted`}>
        <span>{showAll ? 'Show fewer' : `All ${rows.length} apps…`}</span>
      </button>}
      <SidebarListNotice lists={lists} retry={retry} />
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
