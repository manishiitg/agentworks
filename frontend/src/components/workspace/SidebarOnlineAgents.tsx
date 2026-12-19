import { useEffect, useState } from 'react'
import { Avatar } from '../ui/Avatar'
import { useProductSurfaceStore } from '../../stores/useProductSurfaceStore'
import { useCompanyPageStore } from '../../products/work/company/companyPageStore'
import { closeSidebarToolTab } from '../../products/work/sidebarToolTabs'
import { launchDirectAskAgent, type PinnedAskAgent } from '../../products/work/sharedAgentPins'
import { ONLINE_AGENTS_CHANGED_EVENT, orgAgentsApi, type OrgSharedBot } from '../../api/orgAgents'
import { SidebarPinnedOrgAgents } from './SidebarPinnedOrgAgents'
import { sidebarAgentRowClass } from './sidebarAgentLayout'

const FIRST_ROWS = 5

/** The left menu's agents, in the order the person reaches for them: the ones they maintain, then the ones they pinned. */
export function onlineAgentRows(bots: OrgSharedBot[]): OrgSharedBot[] {
  const maintained = bots.filter(bot => bot.can_maintain)
  const pinned = bots.filter(bot => !bot.can_maintain && bot.pinned)
  return [...maintained, ...pinned]
}

function askTarget(bot: OrgSharedBot): PinnedAskAgent {
  return {
    id: bot.id,
    address: bot.address,
    name: bot.name,
    ownerId: bot.maker_id,
    ownerName: bot.maker_name,
    purpose: bot.purpose || undefined,
    examples: bot.examples,
    questionsOnly: bot.questions_only,
    functions: bot.functions,
    online: bot.online,
    projectId: bot.project_id,
    projectName: bot.project_name,
    connection: bot.connection_id,
    source: 'org',
  }
}

/**
 * Online Agents v1 (#9057): the left menu's "Online agents" section — agents the person maintains, then the ones they
 * pinned (saved on the server, so every device shows the same list). Online spaces never show as extra projects. With
 * the flag off on the server, the older "Pinned agents" section shows instead.
 */
export function SidebarOnlineAgents({ activeServer }: { activeServer: string }) {
  const selectedProjectId = useProductSurfaceStore(state => state?.selectedWorkProjectId) || ''
  const [showAll, setShowAll] = useState(false)
  const [state, setState] = useState<{ v1: boolean; rows: OrgSharedBot[] } | null>(null)

  useEffect(() => {
    let alive = true
    const load = () => {
      orgAgentsApi
        .list()
        .then(resp => {
          if (alive) setState({ v1: resp.online_agents_v1 === true, rows: onlineAgentRows(resp.bots) })
        })
        .catch(() => {
          if (alive) setState(current => current ?? { v1: false, rows: [] })
        })
    }
    load()
    window.addEventListener(ONLINE_AGENTS_CHANGED_EVENT, load)
    return () => {
      alive = false
      window.removeEventListener(ONLINE_AGENTS_CHANGED_EVENT, load)
    }
  }, [])

  if (!state) return null
  if (!state.v1) return <SidebarPinnedOrgAgents activeServer={activeServer} />

  return (
    <section aria-label="Online agents" data-testid="sidebar-online-agents" className="mb-2.5 shrink-0 space-y-0.5">
      <div className="flex items-center justify-between px-2 pb-0.5 pt-1">
        <h2 className="text-xs font-medium text-muted-foreground">Online agents</h2>
        {state.rows.length > 0 && <span className="text-[11px] tabular-nums text-muted-foreground">{state.rows.length}</span>}
      </div>
      {state.rows.length === 0 ? (
        <p className="px-2 text-[11px] text-muted-foreground">None yet. Use the cloud icon on a chat.</p>
      ) : (
        <div role="list" aria-label="Online agents" className="space-y-0.5">
          {(showAll ? state.rows : state.rows.slice(0, FIRST_ROWS)).map(bot => (
            <button
              key={`${bot.connection_id || 'local'}:${bot.id}`}
              type="button"
              role="listitem"
              data-testid="sidebar-online-agent"
              title={[bot.name, bot.project_name ? `In ${bot.project_name}` : '', bot.purpose].filter(Boolean).join('\n')}
              onClick={() => {
                useCompanyPageStore.getState().setOpen(false)
                closeSidebarToolTab()
                const project = bot.project_id || selectedProjectId
                launchDirectAskAgent(selectedProjectId || project, { project, connection: bot.connection_id }, askTarget(bot))
                window.dispatchEvent(new Event('close-app-sidebar'))
              }}
              className={`w-full min-w-0 ${sidebarAgentRowClass} gap-2 rounded-md text-foreground/90 hover:bg-muted hover:text-foreground focus:outline-none focus-visible:ring-2 focus-visible:ring-ring`}
            >
              <Avatar name={bot.maker_name || bot.name} connection={bot.connection_id} className="h-4 w-4 shrink-0 rounded-full text-[8px]" />
              <span className="block min-w-0 truncate">{bot.name}</span>
              <span className="flex-1" />
              {bot.can_maintain && <span className="shrink-0 text-[10px] text-muted-foreground">Maintain</span>}
              {bot.online && <span aria-label="Online" className="h-1.5 w-1.5 shrink-0 rounded-full bg-success" />}
            </button>
          ))}
          {state.rows.length > FIRST_ROWS && (
            <button
              type="button"
              aria-expanded={showAll}
              onClick={() => setShowAll(open => !open)}
              className="w-full rounded-md px-2 py-1 text-left text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground focus:outline-none focus-visible:ring-2 focus-visible:ring-ring"
            >
              {showAll ? 'Show fewer' : `Show all ${state.rows.length}`}
            </button>
          )}
        </div>
      )}
    </section>
  )
}
