import { SSHMachineBadge } from '../SSHMachineBadge'
import { openConnectedServers } from './ConnectedServersMenuItem'
import { connectedProjectKey } from '../../utils/connectedWorkPresentation'
import { useState, type ReactNode } from 'react'
import type { DesktopConnection } from '../../services/desktopConnections'
import { macCrewStateText } from './macCrews'
import { PinnedCrewOrderMenu } from './PinnedCrewOrderMenu'
import { Cloud, Folder, Pin, Search, Server } from 'lucide-react'
import { runtimeNeedsUserInput } from '../../utils/runtimeActivity'
import { hasActiveSessionWork } from '../../utils/activitySessions'
import { isSharedProject } from './ProjectFilter'
import type { SidebarInventory } from './useSidebarInventory'

type DirectoryProject = SidebarInventory['rows'][number]

export function SidebarProjectDirectory({ model, open, removeOnlineCopy, children }: {
  model: SidebarInventory
  open: (project: DirectoryProject) => void
  removeOnlineCopy: (project: DirectoryProject) => void
  children?: ReactNode
}) {
  const { active, desktop, connections, inventory, directoryError, filterError, activeSessions, activity,
    rows, keyFor, serverLineFor, unreachable, pinnedKeys, refresh } = model
  const { recent, canPin, setPinned } = model.history
  const [needsOnly, setNeedsOnly] = useState(false)
  const [query, setQuery] = useState('')
  const [tab, setTab] = useState('all')
  // A simple Projects page (owner, 24 Nov: "a simplified ui… something better"): yours and shared with you, one grey
  // line per row, no ownership chips. Tabs for easy navigation (owner, 27 Nov, approved mockup): All, Recent, Yours,
  // Shared with you, Teams and one tab per server ("☁ <server>"); a tab with nothing in it is not shown.
  const normalizedQuery = query.trim().toLocaleLowerCase()
  // One row per project name among your own (owner, 24 Nov): a Mac project and its online pairs are one project to
  // you. The row on this Mac wins, so opening it opens your Mac's copy. Only copies on other connections fold in:
  // two projects with the same name on one connection are two projects, and both are listed.
  const ownOrder = (row: typeof rows[number]) => row.connection.id === active ? 0 : 1
  const ownConnectionByName = new Map<string, string>()
  for (const row of [...rows].filter(row => !isSharedProject(row)).sort((a, b) => ownOrder(a) - ownOrder(b))) {
    const name = row.name.toLocaleLowerCase()
    if (!ownConnectionByName.has(name)) ownConnectionByName.set(name, row.connection.id)
  }
  const listed = rows.filter(row => isSharedProject(row) || ownConnectionByName.get(row.name.toLocaleLowerCase()) === row.connection.id)
  const recentOrder = new Map((recent ?? []).map((key, index) => [key, index]))
  const byRecent = (a: typeof rows[number], b: typeof rows[number]) =>
    (recentOrder.get(keyFor(a)) ?? Infinity) - (recentOrder.get(keyFor(b)) ?? Infinity) || a.name.localeCompare(b.name)
  const matches = (row: typeof rows[number]) =>
    row.name.toLocaleLowerCase().includes(normalizedQuery)
    || (desktop && row.connection.id === 'local' ? 'this mac' : row.connection.name.toLocaleLowerCase()).includes(normalizedQuery)
  const shown = listed.filter(matches).sort(byRecent)
  const placeName = (connection: DesktopConnection) => connection.id === 'local' ? '' : connection.name
  // Recent first (owner, 24 Nov): the last five opened, then everything else as yours or shared with you.
  // Recent is what you worked on here, on this Mac (owner, 24 Nov), not projects opened on other networks.
  const recentShown = normalizedQuery ? [] : shown.filter(row => row.connection.id === active && recentOrder.has(keyFor(row))).slice(0, 5)
  const rest = shown.filter(row => !recentShown.includes(row))
  const allGroups = [
    { id: 'recent', name: 'Recent', projects: recentShown },
    { id: 'yours', name: 'Yours', projects: rest.filter(row => !isSharedProject(row)) },
    { id: 'shared', name: 'Shared with you', projects: rest.filter(row => isSharedProject(row)) },
  ]
  const recentRowsAll = listed.filter(row => row.connection.id === active && recentOrder.has(keyFor(row))).sort(byRecent).slice(0, 5)
  // A Team project: a Mac project in a Team, or a Team's project kept on this Mac.
  const inTeam = (row: typeof rows[number]) => Boolean(row.team_live) || (isSharedProject(row) && row.connection.id === active)
  const tabs = [
    { id: 'all', name: 'All', projects: listed },
    { id: 'recent', name: 'Recent', projects: recentRowsAll },
    { id: 'yours', name: 'Yours', projects: listed.filter(row => !isSharedProject(row)) },
    { id: 'shared', name: 'Shared with you', projects: listed.filter(row => isSharedProject(row)) },
    { id: 'teams', name: 'Teams', projects: listed.filter(inTeam) },
    ...(desktop && connections.length > 1 ? [{ id: 'local', name: 'This Mac', projects: rows.filter(row => row.connection.id === 'local') }] : []),
    // Each server's own list, its copy of a same-named project included (All shows this Mac's).
    ...(desktop ? connections.filter(connection => connection.id !== 'local').map(connection => ({ id: `server:${connection.id}`, name: connection.name || 'Server', server: true, isMachine: connection.kind === 'ssh', projects: rows.filter(row => row.connection.id === connection.id) })) : []),
  ].filter(item => item.id === 'all' || item.projects.length > 0)
  const openTab = tabs.find(item => item.id === tab) ?? tabs[0]
  const tabRows = openTab.projects.filter(matches).sort(openTab.id === 'recent' ? byRecent : (a, b) => a.name.localeCompare(b.name))
  // A network is named as in this Mac's connections ("Example Company"), not by its host name.
  const networkName = (value: string) => {
    const host = value.replace(/^https?:\/\//, '').replace(/\/.*$/, '')
    if (!host) return ''
    return connections.find(connection => connection.id !== 'local' && connection.server && connection.server.includes(host))?.name || value
  }
  const teamNetworkOf = (project: typeof rows[number]) =>
    networkName(project.team_live?.network?.trim() || project.shared_line?.split(' · ').slice(1).find(part => /\./.test(part)) || '')
  // A row's owner (shown as an initial and name) and its grey line, without what the open tab already says (owner,
  // 27 Nov mockup v2): no "Team member" in Teams, no network in Teams (its heading names it) or a server's tab.
  const lineFor = (project: typeof rows[number]) => {
    const teams = openTab.id === 'teams'
    // On the Mac a server project's cloud names its server (#4331), so the grey line does not repeat it.
    const network = teams || openTab.id.startsWith('server:') ? '' : teamNetworkOf(project) || (desktop ? '' : placeName(project.connection))
    if (isSharedProject(project)) {
      // A Team copy on this Mac is owned by this Mac's own account ("default"); its share line names the real owner.
      const fromLine = project.shared_line?.startsWith('Shared by ') ? project.shared_line.slice('Shared by '.length).split(' · ')[0]?.trim() : ''
      const owner = project.owner_name?.trim()
      const by = fromLine || (owner && owner !== 'default' ? owner : '')
      const theirMac = project.shared_line?.includes('On their Mac') ? 'their Mac' : ''
      // A shared project kept on this Mac is a Team copy: you joined its Team.
      const member = !teams && (Boolean(project.team_live) || project.connection.id === active)
      return { by, line: [member ? 'Team member' : '', theirMac, network].filter(Boolean).join(' · ') }
    }
    return { by: teams ? 'yours' : '', line: project.team_live && !teams ? ['Team', network].filter(Boolean).join(' · ') : network }
  }
  // The Teams tab groups projects under their Team: its name, where it runs, how many people and projects.
  const teamGroups = () => {
    const byTeam = new Map<string, { id: string; name: string; network: string; people: number; projects: typeof rows }>()
    for (const project of tabRows) {
      const network = teamNetworkOf(project)
      const name = project.team_live?.name?.trim() || (network ? `Teams on ${network}` : 'Your Teams')
      const id = `team:${name}|${network}`
      const group = byTeam.get(id) ?? { id, name, network, people: 0, projects: [] }
      group.people = Math.max(group.people, project.team_live?.people?.length ?? 0)
      group.projects.push(project)
      byTeam.set(id, group)
    }
    return [...byTeam.values()].map(group => ({ ...group, meta: [group.people ? `${group.people} ${group.people === 1 ? 'person' : 'people'}` : '', `${group.projects.length} ${group.projects.length === 1 ? 'project' : 'projects'}`].filter(Boolean).join(' · ') }))
  }
  const directoryGroups: Array<{ id: string; name: string; projects: typeof rows; network?: string; meta?: string }> =
    openTab.id === 'all' ? allGroups : openTab.id === 'teams' ? teamGroups() : [{ id: openTab.id, name: '', projects: tabRows }]
  // Same snapshots as the sidebar, never open a project or load its chats for a row.
  const activityByKey = new Map<string, { waiting: boolean; working: boolean; last: number }>()
  for (const connection of connections) {
    const remote = activity?.[connection.id]
    const sessions = connection.id === active ? activeSessions
      : remote?.status === 'connected' && !unreachable(connection) ? remote.sessions : []
    for (const session of sessions) {
      if (!session.crew_project_id) continue
      const key = connectedProjectKey(connection.id, 'crew', session.crew_project_id)
      const summary = activityByKey.get(key) ?? { waiting: false, working: false, last: 0 }
      summary.waiting ||= runtimeNeedsUserInput(session)
      summary.working ||= hasActiveSessionWork(session)
      summary.last = Math.max(summary.last, Date.parse(session.last_activity || '') || 0)
      activityByKey.set(key, summary)
    }
  }
  const needsInput = (row: typeof rows[number]) => activityByKey.get(keyFor(row))?.waiting
  const needsCount = directoryGroups.reduce((count, group) => count + group.projects.filter(needsInput).length, 0)
  const groups = needsOnly
    ? directoryGroups.map(group => ({ ...group, projects: group.projects.filter(needsInput) }))
    : directoryGroups
  const now = Date.now()
  const unavailable = connections.filter(connection => connection.id !== active && inventory[connection.id]?.status && inventory[connection.id]?.status !== 'connected')
  const loadingPlaces = connections.filter(connection => connection.id !== active && !inventory[connection.id]?.status)
  // No projects anywhere: the welcome card above says so, so no search box or empty list (owner, 7 Dec).
  const nothingYet = rows.length === 0 && !normalizedQuery
  return <div aria-label="Project directory" className="space-y-4">
    {!nothingYet && <div className="flex flex-wrap items-center gap-2">
      <label className="flex min-w-40 flex-1 items-center gap-2 rounded-lg border border-border bg-card px-3 focus-within:ring-2 focus-within:ring-ring">
        <Search className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
        <input type="search" aria-label="Search projects" value={query} onChange={event => setQuery(event.target.value)} placeholder={desktop && connections.length > 1 ? 'Search projects or machines…' : 'Search projects…'} className="h-9 min-w-0 flex-1 bg-transparent text-sm outline-none" />
      </label>
      <button type="button" aria-pressed={needsOnly} onClick={() => {
        console.info('[PROJECTS] event=needs_filter', { enabled: !needsOnly, count: needsCount, connection: active })
        setNeedsOnly(!needsOnly)
      }} className="h-9 rounded-lg border border-border bg-card px-3 text-sm hover:bg-muted aria-pressed:border-primary aria-pressed:text-primary">
        Needs you · {needsCount}
      </button>
    </div>}
    {tabs.length > 2 && <div role="tablist" aria-label="Show projects" className="-mt-1 flex gap-1 overflow-x-auto border-b border-border">
      {tabs.map(item => <button key={item.id} type="button" role="tab" aria-selected={item.id === openTab.id} onClick={() => setTab(item.id)}
        className={`flex shrink-0 items-center gap-1 whitespace-nowrap rounded-t-md border border-b-0 px-2.5 py-1.5 text-xs focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring ${item.id === openTab.id ? 'border-border bg-card font-medium text-foreground' : 'border-transparent text-muted-foreground hover:text-foreground'}`}>
        {'server' in item && item.server && (item.isMachine ? <Server className="h-3.5 w-3.5" aria-hidden="true" /> : <Cloud className="h-3.5 w-3.5" aria-hidden="true" />)}{item.name}<span className="text-muted-foreground">{item.projects.length}</span>
      </button>)}
    </div>}
    {groups.filter(group => group.projects.length > 0).map(group => <section key={group.id} aria-label={group.name || openTab.name}>
      {group.name && (group.meta !== undefined
        ? <h2 className="flex min-w-0 items-center gap-2 px-1 pb-1.5 pt-1 text-sm font-semibold">
            <span className="truncate">{group.name}</span>
            <span className="flex shrink-0 items-center gap-1 text-xs font-normal text-muted-foreground">
              {group.network && <><Cloud className="h-3.5 w-3.5 text-primary/80" aria-hidden="true" />{group.network} · </>}{group.meta}
            </span>
          </h2>
        : <h2 className="px-1 pb-1.5 text-xs font-medium text-muted-foreground">{group.name} <span>· {group.projects.length}</span></h2>)}
      <ul className="divide-y divide-border rounded-xl border border-border bg-card text-card-foreground">
        {group.projects.map(project => {
          const key = keyFor(project)
          const pinned = pinnedKeys.has(key)
          const { by, line: detail } = lineFor(project)
          // The same cloud as the sidebar (#4331): a server project, hover says where it runs and your role.
          const cloud = desktop && project.connection.id !== 'local' ? serverLineFor(project, project.connection) : ''
          const macStatus = project.where === 'mac'
            ? [project.mac?.name || 'On a Mac', project.mac?.online === false ? 'Mac off' : macCrewStateText(project.state)].filter(Boolean).join(' · ')
            : ''
          const summary = activityByKey.get(key)
          const offline = unreachable(project.connection) || project.mac?.online === false
          const status = summary?.waiting ? 'Needs you' : offline ? 'Offline' : summary?.working ? 'Working' : ''
          const minutes = summary?.last ? Math.max(0, Math.floor((now - summary.last) / 60000)) : null
          const elapsed = minutes === null ? '' : minutes < 1 ? 'Just now' : minutes < 60 ? `${minutes}m`
            : minutes < 1440 ? `${Math.floor(minutes / 60)}h` : `${Math.floor(minutes / 1440)}d`
          const place = desktop && project.connection.id === 'local' ? 'This Mac'
            : cloud && project.connection.kind !== 'ssh' ? project.connection.name : ''
          const subtitle = [place, by && by !== 'yours' ? `From ${by}` : by, detail].filter(Boolean).join(' · ')
          return <li key={key} data-theme-row="project" className="group/crew flex min-w-0 items-center gap-1 rounded-lg px-2 hover:bg-muted">
            <button type="button" aria-label={project.name} title={project.name} onClick={() => open(project)} className="flex min-w-0 flex-1 items-center gap-3 rounded-md px-1 py-3 text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
              <Folder aria-hidden="true" className="hidden h-4 w-4 shrink-0 text-muted-foreground sm:block" />
              <span className="min-w-0 flex-1">
                <span className="block truncate text-sm font-semibold">{project.name}</span>
                <span className="flex min-w-0 items-center gap-1 text-xs text-muted-foreground" title={[subtitle, macStatus].filter(Boolean).join(' · ')}>
                  {cloud && (project.connection.kind === 'ssh' ? <SSHMachineBadge name={project.connection.name} title={cloud} color={project.connection.accent_color} size="directory" /> : <span role="img" aria-label={cloud} title={cloud} className="inline-flex shrink-0 text-primary/80"><Cloud className="h-3.5 w-3.5" aria-hidden="true" /></span>)}
                  {subtitle && <span className="truncate">{subtitle}</span>}
                </span>
              </span>
              <span className="flex shrink-0 flex-col items-end gap-0.5 text-xs text-muted-foreground sm:flex-row sm:items-center sm:gap-4">
                {status && <span className={status === 'Needs you' ? 'font-medium text-primary' : status === 'Working' ? 'text-info' : ''}>{status}</span>}
                {summary && elapsed && <time className="tabular-nums" dateTime={new Date(summary.last).toISOString()} title={new Date(summary.last).toLocaleString()}>{elapsed}</time>}
              </span>
            </button>
            {canPin && <button type="button" onClick={() => setPinned(key, !pinned)} title={pinned ? 'Unpin from sidebar' : 'Pin to sidebar'} aria-pressed={pinned} aria-label={`${pinned ? 'Unpin' : 'Pin'} ${project.name}`}
              className={`grid h-8 w-8 shrink-0 place-items-center rounded-md hover:bg-background focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring max-md:h-10 max-md:w-10 ${pinned ? 'text-primary' : 'text-muted-foreground [@media(hover:hover)]:opacity-0 group-hover/crew:opacity-100 group-focus-within/crew:opacity-100'}`}>
              <Pin aria-hidden="true" className={`h-4 w-4 ${pinned ? 'fill-current' : ''}`} />
            </button>}
            {!desktop && project.where === 'mac' && project.owned_by_caller !== false && <PinnedCrewOrderMenu name={project.name} onRemoveOnlineCopy={() => removeOnlineCopy(project)} />}
          </li>
        })}
      </ul>
    </section>)}
    {children}
    {loadingPlaces.length > 0 && <p role="status" className="text-xs text-muted-foreground">Loading {loadingPlaces.map(connection => connection.name).join(', ')}…</p>}
    {unavailable.map(connection => inventory[connection.id]?.status === 'sign_in'
      ? <button key={connection.id} type="button" className="block text-xs text-muted-foreground underline" onClick={() => openConnectedServers(connection.server)}>{connection.name} · Sign in again</button>
      : <button key={connection.id} type="button" className="block text-xs text-muted-foreground underline" onClick={() => void refresh(true)}>{connection.name} unavailable · Retry</button>)}
    {!nothingYet && !groups.some(group => group.projects.length > 0) && !children && loadingPlaces.length === 0 &&
      <div className="space-y-2 rounded-lg border border-border bg-card p-4 text-sm text-muted-foreground">
        <p>{needsOnly ? 'No projects need your input in this view.' : normalizedQuery ? 'No matching projects.' : 'No projects yet.'}</p>
        {normalizedQuery && <button type="button" className="underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring" onClick={() => setQuery('')}>Clear search</button>}
      </div>}
    {(directoryError || filterError) && <p role="alert" className="text-sm text-destructive">{directoryError || filterError}</p>}
  </div>
}
