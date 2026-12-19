import { useEffect, useState } from 'react'
import { Cloud } from 'lucide-react'
import { Avatar } from '../../components/ui/Avatar'
import { useProductSurfaceStore } from '../../stores/useProductSurfaceStore'
import { useCompanyPageStore } from './company/companyPageStore'
import { closeSidebarToolTab } from './sidebarToolTabs'
import { openListedOwnAgent } from './openOwnOnlineAgent'
import { launchDirectAskAgent, type PinnedAskAgent } from './sharedAgentPins'
import { ONLINE_AGENTS_CHANGED_EVENT, orgAgentsApi, type OrgSharedBot } from '../../api/orgAgents'
import { SidebarPinnedOrgAgents } from '../../components/workspace/SidebarPinnedOrgAgents'
import { TeamPanelRow } from './TeamPanelRow'

const FIRST_ROWS = 5

/** The person's online agents: the ones they maintain, most recently used first, then the ones they pinned. Chats with the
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

/** One read of the person's online agents; a failed one is tried again every 30 seconds. */
function useOnlineAgents() {
  const [failed, setFailed] = useState(false)
  const [attempt, setAttempt] = useState(0)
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

  return { state, failed, retry: () => setAttempt(n => n + 1) }
}

/** The left menu keeps the older "Pinned agents" only where Online Agents v1 is off; with it on, online agents are in
 * the right panel (owner, 19 Dec). */
export function SidebarOldPinnedAgents({ activeServer }: { activeServer: string }) {
  const { state } = useOnlineAgents()
  return state && !state.v1 ? <SidebarPinnedOrgAgents activeServer={activeServer} /> : null
}

/**
 * Online Agents v1 (#9057): the right panel's "Online agents" section (owner, 19 Dec; it was in the left menu) — agents
 * the person maintains, then the ones they pinned, saved on the server. This Team's own come first (teamProjects).
 */
export function OnlineAgentsSection({ teamProjects = [] }: { teamProjects?: string[] }) {
  const selectedProjectId = useProductSurfaceStore(store => store?.selectedWorkProjectId) || ''
  const [open, setOpen] = useState(true)
  const [showAll, setShowAll] = useState(false)
  const { state, failed, retry } = useOnlineAgents()
  if (!state?.v1) return null

  const inTeam = (bot: OrgSharedBot) => teamProjects.includes(bot.project_id)
  const rows = [...state.rows.filter(inTeam), ...state.rows.filter(bot => !inTeam(bot))]
  const severalCompanies = new Set(rows.map(bot => bot.connection_id || '')).size > 1

  return (
    <section aria-label="Online agents" data-testid="online-agents" className="min-w-0 space-y-0.5 text-xs">
      <TeamPanelRow icon={Cloud} label="Online agents" count={rows.length || undefined} expanded={open} onClick={() => setOpen(value => !value)} />
      {!open ? null : rows.length === 0 && failed ? (
        <p className="px-1.5 text-[11px] text-muted-foreground">
          Could not load online agents.{' '}
          <button type="button" onClick={retry} className="underline hover:text-foreground">Try again</button>
        </p>
      ) : rows.length === 0 ? (
        <p className="px-1.5 text-[11px] text-muted-foreground">None yet. Use the cloud icon on a chat.</p>
      ) : (
        <div role="list" aria-label="Online agents" className="space-y-0.5">
          {(showAll ? rows : rows.slice(0, FIRST_ROWS)).map(bot => (
            <div key={`${bot.connection_id || 'local'}:${bot.id}`} role="listitem">
              <button
                type="button"
                data-testid="online-agent"
                title={[bot.name, bot.project_name ? `In ${bot.project_name}` : '', bot.purpose].filter(Boolean).join('\n')}
                onClick={() => {
                  useCompanyPageStore.getState().setOpen(false)
                  closeSidebarToolTab()
                  if (!openListedOwnAgent(bot)) {
                    const project = bot.project_id || selectedProjectId
                    launchDirectAskAgent(selectedProjectId || project, { project, connection: bot.connection_id }, askTarget(bot))
                  }
                }}
                className="flex w-full min-w-0 items-center gap-2 rounded-md px-1.5 py-1 text-left hover:bg-background/40 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
              >
                <Avatar name={bot.maker_name || bot.name} connection={bot.connection_id} className="h-5 w-5 shrink-0 rounded-full text-[9px]" />
                <span className="min-w-0 flex-1 truncate font-medium text-foreground">{bot.name}</span>
                {!bot.mine && bot.maker_name && <span className="max-w-[35%] shrink-0 truncate text-[10.5px] text-muted-foreground">{bot.maker_name}</span>}
                {severalCompanies && bot.server_name && <span className="max-w-[35%] shrink-0 truncate text-[10.5px] text-muted-foreground">{bot.server_name}</span>}
              </button>
            </div>
          ))}
          {rows.length > FIRST_ROWS && (
            <button
              type="button"
              aria-expanded={showAll}
              onClick={() => setShowAll(value => !value)}
              className="w-full rounded-md px-1.5 py-1 text-left text-[11px] text-muted-foreground hover:bg-background/40 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
            >
              {showAll ? 'Show fewer' : `Show all ${rows.length}`}
            </button>
          )}
        </div>
      )}
    </section>
  )
}
