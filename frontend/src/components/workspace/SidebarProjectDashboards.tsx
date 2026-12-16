import { sidebarCode, sidebarEvent } from './sidebarEvent'
import { bindLinkedTarget, SidebarListNotice, useSidebarList, useSidebarSectionKey, type SidebarSectionProps } from './sidebarData'
import { useLiveRefetch } from '../../hooks/useLiveRefetch'
import { SidebarPlace } from './SidebarPlace'
import { useProjectDisclosure, sidebarPreferenceScope, type SidebarPreferenceScope } from './useProjectDisclosure'
import { useEffect, useMemo, useRef, useState } from 'react'
import { ChevronRight, CirclePlay, Clock, Cloud, LayoutGrid, MessageSquare, MoreHorizontal, Plus, Trash2, Workflow } from 'lucide-react'
import { describeCron } from '../scheduler/scheduleRuns/cron'
import { useProductSurfaceStore } from '../../stores/useProductSurfaceStore'
import api from '../../services/api'
import { crewDashboardsTab, crewTerminalTarget } from '../../products/work/teamApi'
import { projectDashboardKey, useProjectDashboardPage, type ProjectDashboardPage } from '../../products/work/projectDashboardOpen'
import { useCompanyPageStore } from '../../products/work/company/companyPageStore'
import { sidebarAgentDisclosureClass, sidebarNestedAgentRowClass } from './sidebarAgentLayout'
import { startSidebarDraft, startSidebarProjectCreateDraft } from './sidebarProjectCreateDraft'
import { sidebarGroupKey, useSidebarAppGroups, type AppGroup, type AppUse } from './sidebarAppGroups'
import { openSidebarWorkflow, type SidebarWorkflowRow, type WorkflowRowStatus } from './SidebarProjectWorkflows'
import { openProjectInPlace } from '../../utils/openProjectInPlace'
import { getRawActiveWorkspaceId } from '../../utils/desktopConnection'
import { openAppAgent, startAppMoveOnline } from './appActions'
import { AppMoveHost } from './AppMoveHost'
import { useProjectWorkflowPage } from '../../products/work/projectWorkflowOpen'
import { SidebarAppMenu } from './SidebarAppMenu'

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
      out.push({ projectId, connection, title: item.title, workspace, path: item.path, removableId: item.can_delete && workspace === list.workspace ? item.id : undefined, motion: item.kind === 'motion', appId: workspace === list.workspace ? item.id : undefined })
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
  const listed = [...unique.values()]
  const loaded = lists.every(list => list.state === 'ready' || list.state === 'empty' || list.state === 'refreshing')
  const groups = useAppGroups(projectId, connection, listed, open ? refresh : null)
  // A moved app shows once (#8041): the online copy comes first and this Mac's copy sits behind it until removed.
  const movedTo = new Map<string, string>()
  for (const row of listed) { const online = row.appId ? groups.apps[row.appId]?.online : undefined; if (online) movedTo.set(online.dashboard, projectDashboardKey(row)) }
  const onlineOf = new Map<string, Row>()
  const rows = listed.filter(row => {
    const local = row.connection !== connection ? movedTo.get(row.path?.split('/')[3] ?? '') : undefined
    if (local) onlineOf.set(local, row)
    return !local
  })
  const [expanded, setExpanded] = useState<Set<string>>(() => new Set())
  const toggleGroup = (key: string) => setExpanded(current => {
    const next = new Set(current)
    if (next.has(key)) next.delete(key)
    else next.add(key)
    return next
  })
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
  // One Apps section (owner, 16 Dec: "everything should be an app"): a workflow that feeds no page is its own app here.
  const pageWorkflows = new Set(Object.values(groups.apps).flatMap(app => app.workflows))
  const workflowApps = groups.meta && !connection ? groups.workflowRows.filter(row => !pageWorkflows.has(row.id)) : []
  const items = [...rows.map(row => ({ row, workflow: undefined })), ...workflowApps.map(workflow => ({ row: undefined, workflow }))]
  const visibleItems = showAll ? items : items.slice(0, INLINE_DASHBOARD_LIMIT)
  const visibleRows = visibleItems.flatMap(item => item.row ? [item.row] : [])
  const visibleWorkflows = visibleItems.flatMap(item => item.workflow ? [item.workflow] : [])
  const hasMore = items.length > INLINE_DASHBOARD_LIMIT
  return <div role="group" aria-label="Apps" className="-mt-1 mb-2">
    {!connection && <AppMoveHost projectId={projectId} />}
    <button type="button" aria-expanded={open} onClick={() => { if (!open) retry(); toggle() }} className={sidebarAgentDisclosureClass}>
      <LayoutGrid aria-hidden="true" className="h-3 w-3 shrink-0" />
      <span className="truncate">{items.length > 0 ? `Apps · ${items.length}` : 'Apps'}</span>
      <ChevronRight aria-hidden="true" className={`ml-auto h-3 w-3 shrink-0 transition-transform ${open ? 'rotate-90' : ''}`} />
    </button>
    {open && <div role="list" className="pl-3">
      {visibleRows.map(row => {
        const key = projectDashboardKey(row)
        const group = row.appId ? groups.apps[row.appId] : undefined
        const online = onlineOf.get(key)
        const removeMacCopy = group?.online && row.removableId ? async () => {
          sidebarEvent('app=remove_mac_copy', projectId, preferences.connection, sidebarCode(key))
          try {
            await api.post('/api/dashboards', { action: 'delete', workspace: row.workspace, dashboard_id: row.removableId })
            if (current === key) useProjectDashboardPage.getState().close()
          } catch { sidebarEvent('app=remove_mac_copy reason=delete_failed', projectId, preferences.connection, sidebarCode(key)) }
          retry()
        } : undefined
        return <AppGroupRow key={key} row={row} group={group} statuses={groups.statuses} selected={current === key || (!!online && current === projectDashboardKey(online))} open={expanded.has(key)}
          onToggle={() => toggleGroup(key)} onOpen={() => show(online ?? row)} onOpenMacCopy={online ? () => show(row) : undefined} onRemoveMacCopy={removeMacCopy}
          projectId={projectId} connection={connection} workflowRows={groups.workflowRows} />
      })}
      {visibleWorkflows.map(workflow => <WorkflowAppRow key={workflow.id} row={workflow} status={groups.statuses[workflow.id]} projectId={projectId} canMove={!!groups.meta?.canMove} />)}
      {hasMore && <button type="button" onClick={() => setShowAll(value => !value)} className={`${sidebarNestedAgentRowClass} font-medium text-primary hover:bg-muted`}>
        <span>{showAll ? 'Show fewer' : `All ${items.length} apps…`}</span>
      </button>}
      <SidebarListNotice lists={lists} retry={retry} />
      {loaded && (
        <button
          type="button"
          onClick={() => startSidebarProjectCreateDraft(projectId, 'app', connection)}
          className={`${sidebarNestedAgentRowClass} gap-1.5 pr-2 text-xs text-muted-foreground/80 hover:bg-muted hover:text-foreground`}
        >
          <Plus aria-hidden="true" className="h-3 w-3 shrink-0" />
          <span className="truncate">{items.length === 0 ? 'Add a new app' : 'New app'}</span>
        </button>
      )}
    </div>}
  </div>
}

/** Reads what each of this project's apps uses (one request per list change, only while Apps is open) and shares it
 * with the Workflows section and agent rows through the app-groups store. */
function useAppGroups(projectId: string, connection: string | undefined, rows: Row[], refresh: number | null) {
  const key = sidebarGroupKey(projectId, connection)
  const ids = useMemo(() => rows.flatMap(row => row.appId ? [row.appId] : []).sort().join(','), [rows])
  const titles = useMemo(() => Object.fromEntries(rows.flatMap(row => row.appId ? [[row.appId, row.title]] : [])), [rows])
  const setApps = useSidebarAppGroups(state => state.setApps)
  const setMeta = useSidebarAppGroups(state => state.setMeta)
  useEffect(() => {
    if (refresh === null) return
    let active = true
    const config = connection ? { params: { crew_id: projectId, apps: ids }, connection } : { params: { crew_id: projectId, apps: ids } }
    void api.get<{ apps?: Record<string, AppUse>; groups?: boolean; can_move?: boolean }>('/api/crew-app-uses', config).then(res => {
      if (!active) return
      if (res.data?.groups) setMeta(key, { canMove: !!res.data.can_move })
      const apps: Record<string, AppGroup> = {}
      for (const [id, use] of Object.entries(res.data?.apps ?? {})) apps[id] = { ...use, title: titles[id] ?? id }
      setApps(key, apps)
    }).catch(() => { /* A group without its parts still opens its page; the next refresh tries again. */ })
    return () => { active = false }
  }, [key, ids, refresh, connection, projectId, setApps]) // eslint-disable-line react-hooks/exhaustive-deps
  const apps = useSidebarAppGroups(state => state.apps[key]) ?? {}
  const workflows = useSidebarAppGroups(state => state.workflows[key])
  const meta = useSidebarAppGroups(state => state.meta[key])
  return { apps, meta, statuses: workflows?.statuses ?? {}, workflowRows: workflows?.rows ?? [] }
}

export function dotClass(state: WorkflowRowStatus['state'] | undefined) {
  return state === 'running' ? 'bg-amber-500 animate-pulse' : state === 'failed' ? 'bg-destructive' : state === 'done' ? 'bg-emerald-500' : 'bg-muted-foreground/35'
}

/** A workflow that feeds no page, shown as its own app (owner, 16 Dec: "an app can be just a workflow"). Its name
 *  opens the workflow; its ⋯ moves it online 24/7 with the project's main agent, like any app. */
function WorkflowAppRow({ row, status, projectId, canMove }: { row: SidebarWorkflowRow; status?: WorkflowRowStatus; projectId: string; canMove: boolean }) {
  const page = useProjectWorkflowPage(state => state.page)
  const selected = page?.projectId === projectId && !page.connection && page.workflowId === row.id
  const [menu, setMenu] = useState(false)
  const menuRef = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (!menu) return
    const dismiss = (event: Event) => { if (!menuRef.current?.contains(event.target as Node)) setMenu(false) }
    document.addEventListener('pointerdown', dismiss)
    return () => document.removeEventListener('pointerdown', dismiss)
  }, [menu])
  const mark = status?.state === 'failed' || status?.state === 'running' ? status.state : undefined
  return <div role="listitem">
    <div ref={menuRef} className={`group relative flex min-w-0 items-center rounded-md ${selected ? 'bg-muted text-foreground' : 'text-muted-foreground'}`}>
      <span className="w-1 shrink-0" />
      <button type="button" title={status?.subtitle ? `${row.title} — ${status.subtitle}` : row.title} aria-current={selected ? 'page' : undefined}
        onClick={() => { sidebarEvent('workflow_app=open', projectId, undefined, sidebarCode(row.id)); openSidebarWorkflow(row, projectId, status?.runFolder) }}
        className={`${sidebarNestedAgentRowClass} !pl-1 gap-1.5 pr-2 hover:bg-muted hover:text-foreground`}>
        <Workflow aria-label="Workflow" className="h-3 w-3 shrink-0" />
        <span className="min-w-0 flex-1 truncate text-left">{row.title}</span>
        {mark && <span role="img" aria-label={mark === 'failed' ? 'Last run failed' : 'Running'} title={mark === 'failed' ? 'Last run failed' : 'Running'} className={`h-1.5 w-1.5 shrink-0 rounded-full ${dotClass(mark)}`} />}
      </button>
      {canMove && <button type="button" aria-label={`More for ${row.title}`} aria-expanded={menu} onClick={() => setMenu(value => !value)}
        className={`absolute right-1 top-1/2 h-6 w-6 -translate-y-1/2 place-items-center rounded bg-muted text-muted-foreground hover:text-foreground max-md:h-9 max-md:w-9 ${menu ? 'grid' : 'hidden group-hover:grid group-focus-within:grid max-md:grid [@media(hover:none)]:grid'}`}>
        <MoreHorizontal aria-hidden="true" className="h-3.5 w-3.5" />
      </button>}
      {menu && canMove && <div role="menu" className="absolute right-0 top-full z-50 mt-1 w-56 rounded-xl border border-border bg-popover p-1 shadow-lg">
        <button type="button" role="menuitem" title="The project’s agent moves to the cloud and takes this workflow with it"
          onClick={() => { setMenu(false); startAppMoveOnline({ projectId, appId: `workflow:${row.id}`, title: row.title, workspace: row.workspacePath }) }}
          className="flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-xs text-foreground hover:bg-muted">
          <Cloud aria-hidden="true" className="h-3.5 w-3.5 shrink-0" /><span>Move to cloud</span>
        </button>
      </div>}
    </div>
  </div>
}

/** Open the project's Schedules panel on the right from a schedule under an app (owner, 15 Dec). */
export function openAppSchedules(projectId: string, scheduleId: string, connection?: string) {
  sidebarEvent('app_schedule=open', projectId, connection, sidebarCode(scheduleId))
  useProjectDashboardPage.getState().close()
  openProjectInPlace(connection || getRawActiveWorkspaceId(), { surface: 'work', id: projectId }, 'left_menu_app_schedule')
  useProductSurfaceStore.getState().setPendingWorkView('schedules')
}

/** One app in the left menu as a group (#8041): its name opens the page; the arrow shows the agent, workflows and
 * schedules it uses. Tables stay in its links for Move online but are not shown (owner, 15 Dec: not useful to people). Apps from a linked online project have no saved links here and show as a plain row. */
function AppGroupRow({ row, group, statuses, selected, open, onToggle, onOpen, onOpenMacCopy, onRemoveMacCopy, projectId, connection, workflowRows }: {
  row: Row; group?: AppGroup; statuses: Record<string, WorkflowRowStatus>; selected: boolean; open: boolean
  onToggle: () => void; onOpen: () => void; onOpenMacCopy?: () => void; onRemoveMacCopy?: () => void; projectId: string; connection?: string
  workflowRows: { id: string; title: string; workspacePath: string; connection?: string }[]
}) {
  const workflows = (group?.workflows ?? []).flatMap(id => {
    const wf = workflowRows.find(item => item.id === id)
    return wf ? [wf] : []
  })
  const states = workflows.map(wf => statuses[wf.id]?.state)
  const mark = states.includes('failed') ? 'failed' : states.includes('running') ? 'running' : undefined
  const schedules = group?.schedules ?? []
  const rowClass = `${sidebarNestedAgentRowClass} gap-1.5 pr-2 hover:bg-muted hover:text-foreground`
  const kind = 'shrink-0 text-[10.5px] text-muted-foreground/80'
  // The app's ⋯ in the left menu holds every app action (owner, 16 Dec: the app page stays clean). It mounts on first
  // open and stays mounted, so closing it never cancels a dialog or a video export in progress.
  const [menu, setMenu] = useState(false)
  const [menuMounted, setMenuMounted] = useState(false)
  const menuRef = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (!menu) return
    const dismiss = (event: Event) => { if (!menuRef.current?.contains(event.target as Node)) setMenu(false) }
    document.addEventListener('pointerdown', dismiss)
    return () => document.removeEventListener('pointerdown', dismiss)
  }, [menu])
  return <div role="listitem">
    <div ref={menuRef} className={`group relative flex min-w-0 items-center rounded-md ${selected ? 'bg-muted text-foreground' : 'text-muted-foreground'}`}>
      {group ? <button type="button" aria-expanded={open} aria-label={`${open ? 'Hide' : 'Show'} what ${row.title} uses`} onClick={onToggle}
        className="grid h-[26px] w-5 shrink-0 place-items-center rounded-md hover:bg-muted hover:text-foreground max-md:min-h-10">
        <ChevronRight aria-hidden="true" className={`h-3 w-3 transition-transform ${open ? 'rotate-90' : ''}`} />
      </button> : <span className="w-1 shrink-0" />}
      <button type="button" title={row.title} onClick={onOpen} aria-current={selected ? 'page' : undefined}
        className={`${sidebarNestedAgentRowClass} !pl-1 gap-1.5 pr-2 hover:bg-muted hover:text-foreground`}>
        {/* Motion pages live only here (owner, 9 Dec), marked with a play icon. */}
        {row.motion ? <CirclePlay aria-label="Motion" className="h-3 w-3 shrink-0" /> : <LayoutGrid aria-label="App" className="h-3 w-3 shrink-0" />}
        <span className="min-w-0 flex-1 truncate text-left">{row.title}</span>
        {mark && <span role="img" aria-label={mark === 'failed' ? 'A workflow failed' : 'A workflow is running'} title={mark === 'failed' ? 'A workflow failed' : 'A workflow is running'} className={`h-1.5 w-1.5 shrink-0 rounded-full ${dotClass(mark)}`} />}
        {group?.online && <Cloud role="img" aria-label="Online" className="h-3 w-3 shrink-0 text-primary" />}
        <SidebarPlace connection={row.connection} space={row.space}/>
      </button>
      <button type="button" aria-label={`More for ${row.title}`} aria-expanded={menu} onClick={() => { setMenuMounted(true); setMenu(value => !value) }}
        className={`absolute right-1 top-1/2 h-6 w-6 -translate-y-1/2 place-items-center rounded bg-muted text-muted-foreground hover:text-foreground max-md:h-9 max-md:w-9 ${menu ? 'grid' : 'hidden group-hover:grid group-focus-within:grid max-md:grid [@media(hover:none)]:grid'}`}>
        <MoreHorizontal aria-hidden="true" className="h-3.5 w-3.5" />
      </button>
      {menuMounted && <div role="menu" hidden={!menu} className="absolute right-0 top-full z-50 mt-1 w-56 rounded-xl border border-border bg-popover p-1 shadow-lg">
        <SidebarAppMenu page={row} group={group} onDone={() => setMenu(false)} />
      </div>}
    </div>
    {open && group && <div role="list" aria-label={`${row.title} uses`} className="ml-[15px] border-l border-border pl-1.5">
      <div className="px-2 pb-0.5 pt-1 text-[10px] font-medium uppercase tracking-wide text-muted-foreground/70">Linked to this app</div>
      {group.agents.map(item => <button key={item.id} type="button" role="listitem" onClick={() => openAppAgent(projectId, item.id, connection)} className={`${rowClass} text-muted-foreground`}>
        <MessageSquare aria-hidden="true" className="h-3 w-3 shrink-0" />
        <span className="min-w-0 flex-1 truncate text-left text-foreground">{item.name}</span>
        <span className={kind}>agent</span>
      </button>)}
      {group.agents.length === 0 && <button type="button" role="listitem" onClick={() => startSidebarDraft(projectId, 'app-agent', `Connect the "${row.title}" app to an agent in this project, so the agent looks after it.`, connection)} className={`${rowClass} text-muted-foreground/80`}>
        <Plus aria-hidden="true" className="h-3 w-3 shrink-0" />
        <span className="truncate">Connect an agent</span>
      </button>}
      {workflows.map(wf => {
        const info = statuses[wf.id]
        return <button key={wf.id} type="button" role="listitem" title={info?.subtitle ? `${wf.title} — ${info.subtitle}` : wf.title} onClick={() => openSidebarWorkflow(wf, projectId, info?.runFolder)} className={`${rowClass} text-muted-foreground`}>
          <Workflow aria-hidden="true" className="h-3 w-3 shrink-0" />
          <span className="min-w-0 flex-1 truncate text-left text-foreground">{wf.title}</span>
          <span aria-hidden="true" className={`h-1.5 w-1.5 shrink-0 rounded-full ${dotClass(info?.state)}`} />
          {info?.state === 'failed' ? <span className="shrink-0 text-[10.5px] text-destructive">failed</span>
            : info?.state === 'running' ? <span className={kind}>running</span> : <span className={kind}>workflow</span>}
        </button>
      })}
      {schedules.map(item => {
        const when = item.cron ? describeCron(item.cron) : ''
        return <button key={item.id} type="button" role="listitem" title={`${item.name}${when ? ` — ${when}` : ''}${item.enabled ? '' : ' (off)'}. Opens Schedules.`} onClick={() => openAppSchedules(projectId, item.id, connection)} className={`${rowClass} text-muted-foreground`}>
          <Clock aria-hidden="true" className="h-3 w-3 shrink-0" />
          <span className={`min-w-0 flex-1 truncate text-left ${item.enabled ? 'text-foreground' : 'text-muted-foreground line-through'}`}>{item.name}</span>
          <span className={kind}>{item.enabled ? 'schedule' : 'off'}</span>
        </button>
      })}
      {group.online && onOpenMacCopy && <button type="button" role="listitem" onClick={onOpenMacCopy} className={`${rowClass} text-muted-foreground`}>
        <LayoutGrid aria-hidden="true" className="h-3 w-3 shrink-0" />
        <span className="min-w-0 flex-1 truncate text-left text-foreground">Mac copy</span>
        <span className="shrink-0 text-[10.5px]">backup</span>
      </button>}
      {group.online && !onOpenMacCopy && group.online.url && <a role="listitem" href={group.online.url} target="_blank" rel="noreferrer" className={`${rowClass} text-muted-foreground`}>
        <Cloud aria-hidden="true" className="h-3 w-3 shrink-0" />
        <span className="min-w-0 flex-1 truncate text-left text-foreground">Open the online app</span>
      </a>}
      {onRemoveMacCopy && <button type="button" role="listitem" onClick={onRemoveMacCopy} className={`${rowClass} text-muted-foreground/80`}>
        <Trash2 aria-hidden="true" className="h-3 w-3 shrink-0" />
        <span className="truncate">Remove the Mac copy</span>
      </button>}
    </div>}
  </div>
}
