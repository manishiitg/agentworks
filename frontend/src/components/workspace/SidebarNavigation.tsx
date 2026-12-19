import { ServerSignInNotice } from './ServerSignInNotice'
import { sidebarEvent } from './sidebarEvent'
import { markSidebarInteraction } from '../../utils/sidebarProjectOrder'
import { openAppPage, useProjectsPage } from '../../utils/appNavigation'
import { useCompanyPageStore } from '../../products/work/company/companyPageStore'
import { useMobileViewport } from '../../hooks/useMobileViewport'
import { useState, type ReactNode } from 'react'
import { ArrowLeftRight, LayoutGrid, ListPlus, X } from 'lucide-react'
import { SidebarSectionBlock, hasDraggedProject, readDraggedProjectKey } from './SidebarSectionBlock'
import { TID } from '../../testids'
import { runtimeNeedsUserInput } from '../../utils/runtimeActivity'
import { hasActiveSessionWork } from '../../utils/activitySessions'
import { SidebarThreadsView, readSidebarViewMode, writeSidebarViewMode, type SidebarViewMode } from './SidebarThreadsView'
import type { SidebarInventory } from './useSidebarInventory'
import type { MenuProjects } from '../../products/work/onlineAgents'
import { SidebarClaudeSessions } from './SidebarClaudeSessions'
import { SidebarOnlineAgents } from '../../products/work/OnlineAgentsSection'

type Section = SidebarInventory['resolvedSections'][number]
type Project = SidebarInventory['rows'][number]

export function SidebarNavigation({
  model, top, children, renderProject, creatingSection, setCreatingSection, newSectionName, setNewSectionName,
  assignProjectWithLinkPrompt, setPinnedWithLinkPrompt, requestDeleteSection, linkAllInExistingSection,
}: {
  model: SidebarInventory
  top?: ReactNode
  children?: ReactNode
  renderProject: (project: Project, pinnedShortcut: boolean) => ReactNode
  creatingSection: { assignKey?: string } | null
  setCreatingSection: (next: { assignKey?: string } | null) => void
  newSectionName: string
  setNewSectionName: (name: string) => void
  assignProjectWithLinkPrompt: (key: string, sectionId: string | null) => void
  setPinnedWithLinkPrompt: (key: string, pinned: boolean) => void
  requestDeleteSection: (section: Section) => void
  linkAllInExistingSection: (section: Section) => void
}) {
  const { rows, keyFor, activeSessions, resolvedSections, openRow, pinnedRows, recentRows, sectionedKeys, historyScope } = model
  const { canPin, createSection, assignProjectToSection, toggleSectionCollapsed, renameSection, moveSection, setPinned } = model.history
  const isMobile = useMobileViewport()
  const [pinnedDragOver, setPinnedDragOver] = useState(false)
  const [moreDragOver, setMoreDragOver] = useState(false)
  const projectsPageOpen = useProjectsPage()
  const [sidebarMode, setSidebarMode] = useState<SidebarViewMode>(() => readSidebarViewMode(historyScope))
  const selectSidebarMode = (next: SidebarViewMode) => {
    setSidebarMode(next)
    writeSidebarViewMode(historyScope, next)
  }
  const projectIds = new Set(rows.map(project => project.id))
  const runningProjectIds = new Set<string>()
  const waitingProjectIds = new Set<string>()
  for (const session of activeSessions) {
    if (!session.crew_project_id || !projectIds.has(session.crew_project_id)) continue
    if (hasActiveSessionWork(session)) runningProjectIds.add(session.crew_project_id)
    else if (runtimeNeedsUserInput(session)) waitingProjectIds.add(session.crew_project_id)
  }
  const sectionedRows = resolvedSections.flatMap(sec => sec.projects)
  const threadProjects = [
    ...(openRow ? [openRow] : []),
    ...pinnedRows,
    ...sectionedRows,
    ...recentRows,
    ...rows.filter(project => runningProjectIds.has(project.id) || waitingProjectIds.has(project.id)),
    ...(pinnedRows.length === 0 && sectionedRows.length === 0 && recentRows.length === 0 ? rows.slice(0, 8) : []),
  ].filter((project, index, all) => all.findIndex(other => keyFor(other) === keyFor(project)) === index).slice(0, 12)
  const switchButtonClass = 'inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] font-medium text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'
  const switchToThreads = rows.length > 0 && <button type="button" data-testid={TID.SIDEBAR_THREADS_TOGGLE} onClick={() => selectSidebarMode('threads')} aria-label="Switch to Threads view" className={switchButtonClass}>
    <ArrowLeftRight className="h-3 w-3 shrink-0" aria-hidden="true" />
    <span>Threads</span>
  </button>
  const switchToProjects = <button type="button" data-testid={TID.SIDEBAR_THREADS_TOGGLE} onClick={() => selectSidebarMode('projects')} aria-label="Switch to Projects view" className={switchButtonClass}>
    <ArrowLeftRight className="h-3 w-3 shrink-0" aria-hidden="true" />
    <span>Projects</span>
  </button>
  const headerControls = isMobile ? null : switchToThreads
  const commitNewSection = () => {
    const id = createSection(newSectionName)
    if (id && creatingSection?.assignKey) assignProjectToSection(creatingSection.assignKey, id)
    setCreatingSection(null)
    setNewSectionName('')
  }
  const sectionActivity = (projectsInSection: typeof rows): 'running' | 'waiting' | undefined => {
    if (projectsInSection.some(project => runningProjectIds.has(project.id))) return 'running'
    if (projectsInSection.some(project => waitingProjectIds.has(project.id))) return 'waiting'
    return undefined
  }
  // Only activity outside the visible shortcuts belongs on All projects.
  const shortcuts = model.starterRows.length ? model.starterRows : recentRows
  const hiddenMoreRows = rows.filter(project => !pinnedRows.includes(project) && !sectionedKeys.has(keyFor(project)) && !shortcuts.includes(project))
  const moreActivity = sectionActivity(hiddenMoreRows)
  // An online project that belongs to a Mac project lists its agents there (listed_in), else in its own row.
  const onlineAgentMenu: MenuProjects = {
    shown: new Set([...(openRow ? [openRow] : []), ...pinnedRows, ...sectionedRows, ...shortcuts].map(project => project.id)),
    homeOf: bot => {
      const connection = bot.connection_id || model.active
      const projects = model.inventory[connection]?.projects
      if (!projects) return undefined
      const id = projects.find(project => project.id === bot.project_id)?.listed_in || bot.project_id
      const row = rows.find(project => project.id === id)
      return { id, name: row?.name || bot.project_name || 'Online project', connection: row?.connection.id || connection }
    },
  }
  return <div className="flex min-h-0 flex-1 flex-col" aria-label="Connected work">
    <div className="max-h-[35%] shrink-0 overflow-y-auto px-2 empty:hidden"><ServerSignInNotice model={model} /></div>
    <div className="no-scrollbar flex min-h-0 flex-1 flex-col overflow-y-auto px-2 pb-3" data-sidebar-project-scroll onPointerDownCapture={() => markSidebarInteraction()}>
      {top}
      {!isMobile && sidebarMode === 'threads' ? (
        <div data-theme-sidebar-section="threads" className="contents">
          <SidebarThreadsView projects={threadProjects} scope={historyScope} switchControl={switchToProjects} />
        </div>
      ) : <>
        {pinnedRows.length > 0 && <section
          aria-label="Pinned projects"
          data-theme-sidebar-section="pinned"
          onDragOver={event => {
            if (!hasDraggedProject(event)) return
            event.preventDefault()
            event.dataTransfer.dropEffect = 'move'
            if (!pinnedDragOver) setPinnedDragOver(true)
          }}
          onDragLeave={event => { if (!event.currentTarget.contains(event.relatedTarget as Node | null)) setPinnedDragOver(false) }}
          onDrop={event => {
            const dropped = readDraggedProjectKey(event)
            setPinnedDragOver(false)
            if (!dropped) return
            event.preventDefault()
            setPinnedWithLinkPrompt(dropped, true)
          }}
          className={`mb-2.5 shrink-0 space-y-1 rounded-lg border transition-colors ${pinnedDragOver ? 'border-primary/60 bg-primary/10' : 'border-transparent'}`}
        >
          <div className="flex items-center justify-between px-2 pb-1 pt-2">
            <h2 className="text-xs font-medium text-muted-foreground">Pinned</h2>
            {headerControls}
          </div>
          <div className="space-y-1">
            {pinnedRows.map(project => renderProject(project, true))}
          </div>
        </section>}

        {shortcuts.length > 0 && <section aria-label={model.starterRows.length ? 'Projects' : 'Recent projects'} data-theme-sidebar-section="projects" className="mb-2.5 shrink-0 space-y-1">
          <div className="flex items-center justify-between px-2 pb-1 pt-2">
            <h2 className="text-xs font-medium text-muted-foreground">{model.starterRows.length ? 'Projects' : 'Recent'}</h2>
            {pinnedRows.length === 0 && headerControls}
          </div>
          <div className="space-y-1">
            {shortcuts.map(project => renderProject(project, false))}
          </div>
        </section>}

        {shortcuts.length === 0 && pinnedRows.length === 0 && resolvedSections.length > 0 && headerControls && <div className="flex justify-end px-2 pb-1 pt-2">{headerControls}</div>}

        {resolvedSections.map((section, index) => (
          <SidebarSectionBlock
            key={section.id}
            id={section.id}
            name={section.name}
            count={section.projects.length}
            collapsed={Boolean(section.collapsed)}
            activityState={sectionActivity(section.projects)}
            canMoveUp={index > 0}
            canMoveDown={index < resolvedSections.length - 1}
            onToggle={() => toggleSectionCollapsed(section.id)}
            onRename={nextName => renameSection(section.id, nextName)}
            onMoveUp={() => moveSection(section.id, -1)}
            onMoveDown={() => moveSection(section.id, 1)}
            onLinkProjects={() => linkAllInExistingSection(section)}
            onDelete={() => requestDeleteSection(section)}
            onDropProject={droppedKey => assignProjectWithLinkPrompt(droppedKey, section.id)}
          >
            {section.projects.map(project => renderProject(project, false))}
          </SidebarSectionBlock>
        ))}

        {!isMobile && (creatingSection ? (
          <form
            className="mb-2 flex items-center gap-1 px-1 pt-1"
            onSubmit={event => { event.preventDefault(); commitNewSection() }}
            onBlur={event => {
              if (!newSectionName.trim() && !event.currentTarget.contains(event.relatedTarget as Node | null)) {
                setCreatingSection(null)
                setNewSectionName('')
              }
            }}
          >
            <input
              type="text"
              aria-label="New section name"
              autoFocus
              placeholder="Section name (e.g. Clients)"
              value={newSectionName}
              onChange={event => setNewSectionName(event.target.value)}
              onKeyDown={event => { if (event.key === 'Escape') { event.preventDefault(); setCreatingSection(null); setNewSectionName('') } }}
              className="h-7 min-w-0 flex-1 rounded-md border border-primary/50 bg-background px-2 text-xs text-foreground placeholder:text-muted-foreground focus:outline-none focus:ring-2 focus:ring-ring"
            />
            <button type="submit" disabled={!newSectionName.trim()} className="h-7 shrink-0 rounded-md bg-foreground px-2.5 text-xs font-medium text-background disabled:opacity-40">Add</button>
            <button
              type="button"
              aria-label="Cancel new section"
              title="Cancel"
              onClick={() => { setCreatingSection(null); setNewSectionName('') }}
              className="flex h-7 w-7 shrink-0 items-center justify-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
            >
              <X className="h-3.5 w-3.5" aria-hidden="true" />
            </button>
          </form>
        ) : (
          canPin && rows.length > 0 && (
            <div className="mb-1 px-1 pt-0.5">
              <button
                type="button"
                onClick={() => { setCreatingSection({}); setNewSectionName('') }}
                aria-label="New section"
                title="Create a collapsible section"
                className="flex w-full items-center gap-1.5 rounded-md px-1.5 py-1 text-xs font-medium text-muted-foreground transition-colors hover:bg-muted/70 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
              >
                <ListPlus className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
                <span>New section</span>
              </button>
            </div>
          )
        ))}

        <SidebarClaudeSessions projects={(() => {
          const isOwnLocalOrSSH = (project: Project) =>
            (project.connection.id === 'local' || project.connection.kind === 'ssh')
            && project.kind === 'crew'
            && project.mode !== 'run'
          const seen = new Set<string>()
          const out: { id: string; name: string; group: 'pinned' | 'recent' | 'all'; connectionId?: string; machineName?: string; isSSH?: boolean }[] = []
          const add = (list: Project[], group: 'pinned' | 'recent' | 'all') => {
            for (const project of list) {
              if (!isOwnLocalOrSSH(project)) continue
              const isSSH = project.connection.kind === 'ssh'
              const key = `${isSSH ? project.connection.id : 'local'}:${project.id}`
              if (seen.has(key)) continue
              seen.add(key)
              out.push({
                id: project.id,
                name: project.name,
                group,
                connectionId: isSSH ? project.connection.id : undefined,
                machineName: isSSH ? (project.connection.name || project.connection.id) : 'This Mac',
                isSSH,
              })
            }
          }
          add([...(openRow ? [openRow] : []), ...pinnedRows, ...sectionedRows], 'pinned')
          add(recentRows, 'recent')
          add(rows, 'all')
          return out
        })()} />

        <SidebarOnlineAgents activeServer={model.active} menu={model.desktop ? onlineAgentMenu : undefined} />

        {/* Unified All projects entry replaces the nested More projects tree (Design A, #7253); dropping here unpins. */}
        {rows.length > 0 && <section
          aria-label="All projects"
          onDragOver={event => {
            if (!hasDraggedProject(event)) return
            event.preventDefault()
            event.dataTransfer.dropEffect = 'move'
            if (!moreDragOver) setMoreDragOver(true)
          }}
          onDragLeave={event => { if (!event.currentTarget.contains(event.relatedTarget as Node | null)) setMoreDragOver(false) }}
          onDrop={event => {
            const dropped = readDraggedProjectKey(event)
            setMoreDragOver(false)
            if (!dropped) return
            event.preventDefault()
            assignProjectWithLinkPrompt(dropped, null)
            setPinned(dropped, false)
          }}
          className={`mb-2 shrink-0 rounded-lg border transition-colors ${moreDragOver ? 'border-primary/60 bg-primary/10' : 'border-transparent'}`}
        >
          <div className="flex items-center justify-between gap-1 px-1 py-0.5">
            <button
              type="button"
              data-theme-row="navigation"
              aria-current={projectsPageOpen ? 'page' : undefined}
              onClick={() => {
                sidebarEvent(`all=${rows.length},pinned=${pinnedRows.length},sections=${resolvedSections.length}`, undefined, model.active)
                useCompanyPageStore.getState().setOpen(false)
                openAppPage('/projects')
                window.dispatchEvent(new Event('close-app-sidebar'))
              }}
              className={`flex min-w-0 flex-1 items-center gap-2 rounded-lg px-1.5 py-1 text-left text-xs font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring max-md:min-h-11 max-md:rounded-xl max-md:px-2.5 max-md:text-[14.5px] ${projectsPageOpen ? 'bg-muted text-foreground' : 'text-muted-foreground hover:bg-muted/70 hover:text-foreground'}`}
            >
              <LayoutGrid className="h-3.5 w-3.5 shrink-0 max-md:h-4 max-md:w-4" aria-hidden="true" />
              <span className="truncate">All projects</span>
              <span className="ml-auto shrink-0 text-[11px] tabular-nums opacity-75 max-md:text-xs">{rows.length}</span>
              {moreActivity && (
                <span
                  aria-label={moreActivity === 'running' ? 'Running' : 'Needs your input'}
                  title={moreActivity === 'running' ? 'Another project is running' : 'Another project needs your input'}
                  className={`h-1.5 w-1.5 shrink-0 rounded-full ${moreActivity === 'running' ? 'bg-info' : 'bg-[hsl(var(--warning))]'}`}
                />
              )}
            </button>
            {shortcuts.length === 0 && pinnedRows.length === 0 && resolvedSections.length === 0 && headerControls}
          </div>
        </section>}

        {rows.length === 0 && headerControls && <div className="flex justify-end px-2 pt-2">{headerControls}</div>}
      </>}
    </div>
    {children}
  </div>
}
