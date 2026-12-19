import { useEffect, useState } from 'react'
import { Avatar } from '../ui/Avatar'
import { useProductSurfaceStore } from '../../stores/useProductSurfaceStore'
import { useCompanyPageStore } from '../../products/work/company/companyPageStore'
import { closeSidebarToolTab } from '../../products/work/sidebarToolTabs'
import { openListedOwnAgent } from '../../products/work/openOwnOnlineAgent'
import { launchDirectAskAgent, type PinnedAskAgent } from '../../products/work/sharedAgentPins'
import { ONLINE_AGENTS_CHANGED_EVENT, orgAgentsApi, type OrgSharedBot } from '../../api/orgAgents'
import { SidebarPinnedOrgAgents } from './SidebarPinnedOrgAgents'
import { sidebarAgentRowClass } from './sidebarAgentLayout'

const FIRST_ROWS = 5

/** The left menu's agents: the ones they maintain, most recently used first, then the ones they pinned. Chats with the
 * same name in one project show once, as the latest; the project lists them all. */
export function onlineAgentRows(bots: OrgSharedBot[]): OrgSharedBot[] {
  const maintained = bots.filter(bot => bot.can_maintain).sort((a, b) => (b.last_active_at || '').localeCompare(a.last_active_at || ''))
  const pinned = bots.filter(bot => !bot.can_maintain && bot.pinned)
  const seen = new Set<string>()
  const latest = maintained.filter(bot => {
    const key = [bot.connection_id || '', bot.project_id, bot.maker_id, bot.name.trim().toLowerCase()].join('\n')
    if (seen.has(key)) return false
    seen.add(key)
    return true
  })
  return [...latest, ...pinned]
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

// Whether this screen has shown the section before: only then does a failed load say so instead of staying out of the way.
const SEEN_KEY = 'agentworks:online-agents-seen'
function seenBefore(): boolean {
  try { return localStorage.getItem(SEEN_KEY) === '1' } catch { return false }
}

/**
 * Online Agents v1 (#9057): the left menu's "Online agents" section — agents the person maintains, then the ones they
 * pinned (saved on the server, so every device shows the same list). Online spaces never show as extra projects. With
 * the flag off on the server, the older "Pinned agents" section shows instead.
 */
export function SidebarOnlineAgents({ activeServer }: { activeServer: string }) {
  const selectedProjectId = useProductSurfaceStore(state => state?.selectedWorkProjectId) || ''
  const [showAll, setShowAll] = useState(false)
  const [failed, setFailed] = useState(false)
  const [attempt, retry] = useState(0)
  const [state, setState] = useState<{ v1: boolean; rows: OrgSharedBot[] } | null>(null)

  useEffect(() => {
    let alive = true
    let timer: ReturnType<typeof setTimeout> | undefined
    const load = () => {
      orgAgentsApi
        .list()
        .then(resp => {
          if (!alive) return
          setFailed(false)
          setState({ v1: resp.online_agents_v1 === true, rows: onlineAgentRows(resp.bots) })
          try { localStorage.setItem(SEEN_KEY, resp.online_agents_v1 === true ? '1' : '0') } catch { /* this screen only */ }
        })
        .catch(() => {
          if (!alive) return
          setFailed(true)
          setState(current => current ?? { v1: seenBefore(), rows: [] })
          clearTimeout(timer)
          timer = setTimeout(load, 30000)
        })
    }
    load()
    window.addEventListener(ONLINE_AGENTS_CHANGED_EVENT, load)
    return () => {
      alive = false
      clearTimeout(timer)
      window.removeEventListener(ONLINE_AGENTS_CHANGED_EVENT, load)
    }
  }, [attempt])

  if (!state) return null
  if (!state.v1) return <SidebarPinnedOrgAgents activeServer={activeServer} />

  const severalCompanies = new Set(state.rows.map(bot => bot.connection_id || '')).size > 1

  return (
    <section aria-label="Online agents" data-testid="sidebar-online-agents" className="mb-2.5 shrink-0 space-y-0.5">
      <div className="flex items-center justify-between px-2 pb-0.5 pt-1">
        <h2 className="text-xs font-medium text-muted-foreground">Online agents</h2>
        {state.rows.length > 0 && <span className="text-[11px] tabular-nums text-muted-foreground">{state.rows.length}</span>}
      </div>
      {state.rows.length === 0 && failed ? (
        <p className="px-2 text-[11px] text-muted-foreground">
          Could not load online agents.{' '}
          <button type="button" onClick={() => retry(n => n + 1)} className="underline hover:text-foreground">Try again</button>
        </p>
      ) : state.rows.length === 0 ? (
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
                if (!openListedOwnAgent(bot)) {
                  const project = bot.project_id || selectedProjectId
                  launchDirectAskAgent(selectedProjectId || project, { project, connection: bot.connection_id }, askTarget(bot))
                }
                window.dispatchEvent(new Event('close-app-sidebar'))
              }}
              className={`w-full min-w-0 ${sidebarAgentRowClass} gap-2 rounded-md text-foreground/90 hover:bg-muted hover:text-foreground focus:outline-none focus-visible:ring-2 focus-visible:ring-ring`}
            >
              <Avatar name={bot.maker_name || bot.name} connection={bot.connection_id} className="h-4 w-4 shrink-0 rounded-full text-[8px]" />
              <span className="block min-w-0 truncate">{bot.name}</span>
              <span className="flex-1" />
              {severalCompanies && bot.server_name && <span className="max-w-[40%] shrink-0 truncate text-[10px] text-muted-foreground">{bot.server_name}</span>}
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
