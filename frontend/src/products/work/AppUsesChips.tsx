import { MessageSquare, Plus, Table2 } from 'lucide-react'
import { dotClass, openAppAgent } from '../../components/workspace/SidebarProjectDashboards'
import { openSidebarWorkflow } from '../../components/workspace/SidebarProjectWorkflows'
import { sidebarGroupKey, useSidebarAppGroups } from '../../components/workspace/sidebarAppGroups'
import { startSidebarDraft } from '../../components/workspace/sidebarProjectCreateDraft'
import type { ProjectDashboardPage } from './projectDashboardOpen'

const chip = 'inline-flex h-6 max-w-[11rem] shrink-0 items-center gap-1 rounded-full border border-border px-2 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground'

/** The app page header's "Uses" chips (#8041, owner-approved mockup): its agent, workflows and tables, from the same
 * saved links the left menu shows. An app opened from another project's list has no links here and shows none. */
export function AppUsesChips({ page }: { page: ProjectDashboardPage }) {
  const key = sidebarGroupKey(page.projectId, page.connection)
  const group = useSidebarAppGroups(state => page.appId ? state.apps[key]?.[page.appId] : undefined)
  const workflows = useSidebarAppGroups(state => state.workflows[key])
  if (!group) return null
  const rows = group.workflows.flatMap(id => workflows?.rows.find(row => row.id === id) ?? [])
  return <div role="group" aria-label="Uses" className="flex min-w-0 items-center gap-1 overflow-hidden max-md:hidden">
    <span className="shrink-0 text-[11px] text-muted-foreground">Uses</span>
    {group.agents.map(agent => <button key={agent.id} type="button" title={`Open ${agent.name}`} className={chip} onClick={() => openAppAgent(page.projectId, agent.id, page.connection)}>
      <MessageSquare aria-hidden="true" className="h-3 w-3 shrink-0" /><span className="truncate">{agent.name}</span>
    </button>)}
    {group.agents.length === 0 && <button type="button" className={chip} onClick={() => startSidebarDraft(page.projectId, 'app-agent', `Connect the "${page.title}" app to an agent in this project, so the agent looks after it.`, page.connection)}>
      <Plus aria-hidden="true" className="h-3 w-3 shrink-0" /><span className="truncate">Connect an agent</span>
    </button>}
    {rows.map(row => {
      const info = workflows?.statuses[row.id]
      return <button key={row.id} type="button" title={info?.subtitle ? `${row.title} — ${info.subtitle}` : `Open ${row.title}`} className={chip} onClick={() => openSidebarWorkflow(row, page.projectId, info?.runFolder)}>
        <span aria-hidden="true" className={`h-1.5 w-1.5 shrink-0 rounded-full ${dotClass(info?.state)}`} /><span className="truncate">{row.title}</span>
      </button>
    })}
    {group.tables > 0 && <span className={chip.replace(' hover:bg-muted hover:text-foreground', '')}>
      <Table2 aria-hidden="true" className="h-3 w-3 shrink-0" />{group.tables === 1 ? '1 table' : `${group.tables} tables`}
    </span>}
  </div>
}
